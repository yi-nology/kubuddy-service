// Package service 承载 Kuboard 的业务实现。
//
// 分层约定：
//
//	biz/handler/kubuddy/model/**  —— hz 生成的**胶水层**（参数绑定 + 调用本包），会被 gen.sh 重新生成
//	biz/service/**                 —— 真正的业务实现，**不会被**重新生成
//	pkg/**                         —— 基础设施（配置/DB/鉴权/响应信封/中间件）
package service

import (
	"context"
	"sync"

	"github.com/oekit/logx"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/leader"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
	"github.com/yi-nology/kubuddy-service/pkg/version"
)

// Services 汇总全部业务服务。
type Services struct {
	DB   *gorm.DB
	Cfg  *config.Config
	Keys *auth.KeyManager
	Conf *sysconf.Store
	// Leader 是调度 leader 租约（ISSUE-007）：多实例部署时只有租约持有者
	// 执行调度类 worker（健康检查 / 集群同步 / 审计月表 / 归档清理 / 计划恢复）。
	Leader *leader.Lease
	// sseManager 管理 /k8s-ws/sse 的连接与订阅（原版 SseManager 单例的
	// 进程内等价物；经 StartLogStreamServer 的 19095 mux 提供端点）。
	sseManager *SseManager
	// planSse 是 plan 状态变化的 SSE 发布方（原版 ChangePlanSseNotifier
	// @Component；nil ⇒ 全部 no-op，对齐调用点的 null 判定）。
	planSse *ChangePlanSseNotifier

	// clusterEvict 是集群客户端缓存的跨实例驱逐广播（ISSUE-007 Redis 模式）。
	// nil ⇒ memory 模式：只做本地驱逐、不广播——对齐原版
	// @Autowired(required=false) 的 clusterClientEvictPublisher（bean 只在
	// provider=redis 时存在，调用点一律判 null）。
	clusterEvict *ClusterClientEvictPublisher

	// redisClose 释放 Redis 订阅连接（nil ⇒ 未启用 Redis）。
	// 挂在 StopWorkers 末尾：pre-close 钩子①先停 worker（不再有新事件发布），
	// 再断订阅，避免关停中途收到事件往已停的扇出队列里写。
	redisClose func()

	// ---- 后台 worker 停机接缝（ISSUE-046 关停顺序）----
	// Start*Worker 经 goWorker 起的 goroutine 挂在 workerCtx 上；StopWorkers
	//（main.go pre-close 钩子①）取消并有界等待 ⇒ 关停次序「先停 worker →
	// 释放租约 → 关 HTTP」。workerOnce 懒初始化：单测以结构体字面量直接
	// 构造 Services（不经 New）也能安全启动 worker。
	workerOnce     sync.Once
	workerCtx      context.Context
	workerCancel   context.CancelFunc
	workerMu       sync.Mutex
	workerStopping bool
	workerWG       sync.WaitGroup
}

// New 构造服务集合。
func New(d *gorm.DB, cfg *config.Config) *Services {
	store := sysconf.New(d)
	sseMgr := NewSseManager()
	s := &Services{
		DB:   d,
		Cfg:  cfg,
		Conf: store,
		Keys: auth.NewKeyManager(store),
		// 实例标识 = hostname:port:uuid（对齐原版 MultiInstanceDetector.buildInstanceId）
		Leader:     leader.New(d, leader.NewInstanceID(cfg.Port), leader.NewOwnerHost(cfg.Port)),
		sseManager: sseMgr,
	}

	// SSE 通道二选一（对齐原版 @ConditionalOnProperty
	// prefix=kuboard.application.cache name=provider havingValue=redis）：
	//
	//	redis ⇒ RedisSsePublisher 发到频道，RedisSseListener 订阅后扇出本地
	//	其它 ⇒ MemorySsePublisher 进程内直连 listener
	//
	// 两条路都只产出 SsePublisher 接口，发布方（plan notifier 等）零改动——
	// 这正是 sse_publisher.go 当初把接口拆出来的目的。
	var ssePub SsePublisher
	if isRedisCache(cfg) {
		rdb, err := newRedisClient(cfg)
		if err != nil {
			// 构造失败不阻断启动：降级为进程内通道（对齐原版 Redis 异常 fail-open）。
			logx.Error("Redis 客户端构造失败，SSE 降级为进程内通道", "err", err)
			ssePub = NewMemorySsePublisher(NewMemorySseListener(sseMgr))
		} else {
			sseRedisListener := NewRedisSseListener(rdb, sseMgr)
			s.clusterEvict = NewClusterClientEvictPublisher(rdb)
			s.redisClose = func() {
				sseRedisListener.Close()
				s.clusterEvict.Close()
				_ = rdb.Close()
			}
			ssePub = NewRedisSsePublisher(rdb)
			logx.Info("Redis 通道已启用", "addr", rdb.Options().Addr, "db", rdb.Options().DB)
		}
	} else {
		ssePub = NewMemorySsePublisher(NewMemorySseListener(sseMgr))
	}
	s.planSse = NewChangePlanSseNotifier(ssePub)
	return s
}

// isLeader 返回本实例是否是调度 leader。
//
// 未挂租约（Leader == nil）⇒ 恒为 true，对齐原版
// SingleInstanceSchedulerLeader.isLeader() 恒真（单实例形态）。
func (s *Services) isLeader() bool {
	if s.Leader == nil {
		return true
	}
	return s.Leader.IsLeader()
}

// Version 是**被复刻的上游版本基线**（Kuboard v4.3.3.0）。
//
// ⚠️ 这是**接口契约常量**，不是本产品版本：
//
//	· 备份导出的 metadata.kuboardVersion 记的是「产出这份快照的上游基线」，
//	  与原版逐字一致 ⇒ 差分门禁不报差异；
//	· 本产品发版**不改**它。
//
// 本产品的版本号见 ProductVersion（与 pkg/version 是同一真相源）。
const Version = version.UpstreamVersion

// ProductVersion 是本产品（KuBuddy）的版本号，由构建期 ldflags 注入。
const ProductVersion = version.DefaultVersion
