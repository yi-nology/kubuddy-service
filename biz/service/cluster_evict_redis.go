package service

// 集群客户端缓存的跨实例驱逐广播（ISSUE-007 后半「缓存广播」，
// 对齐原版 cn.kuboard.cluster.client.ClusterClientEvictPublisher）。
//
// 原版：ClusterService 在集群增删改时 ① 本地 evict 两个缓存
//（evictClientBuilderCacheElementCachedHashCode +
// evictClusterHttpClientBuilderFromSimpleCacheManager）
// ② publish(uid) 到 Redis 频道；其它实例订阅后再 evict 各自的本地缓存。
//
// 本仓对应物是 pkg/cluster.clientCache（配置指纹为键、指纹以 row.ID 开头）
// ⇒ 按 clusterID 前缀驱逐即可覆盖该集群全部配置形态。
//
// 与原版一样，本类**既发布又订阅**（原版 implements MessageListener）。

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
)

// clusterEvictChannel 对齐原版 ClusterClientEvictPublisher.CHANNEL
// （含 Redis hash-tag 语义的花括号，照抄不改）。
const clusterEvictChannel = "{kuboard:cluster}:cluster-events:client-evict"

// ClusterClientEvictPublisher 对齐原版同名类：发布 + 订阅一体。
type ClusterClientEvictPublisher struct {
	rdb    *redis.Client
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// NewClusterClientEvictPublisher 构造并**立即开始订阅**
// （对齐原版 @PostConstruct subscribeToChannel）。
func NewClusterClientEvictPublisher(rdb *redis.Client) *ClusterClientEvictPublisher {
	p := &ClusterClientEvictPublisher{rdb: rdb, done: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	go p.loop(ctx)
	return p
}

// Publish 对齐原版 publish(clusterId)：把 {"clusterId":"..."} 发到频道。
//
// 序列化用 map 而非结构体，字段名与原版 ObjectMapper 写出的
// Map.of("clusterId", uid) 完全一致（只此一个键）。
// 失败**只告警**——原版 catch 后 log.warn，绝不让集群增删改主流程失败。
func (p *ClusterClientEvictPublisher) Publish(clusterID string) {
	if p == nil || p.rdb == nil || clusterID == "" {
		return
	}
	buf, err := json.Marshal(map[string]string{"clusterId": clusterID})
	if err != nil {
		logx.Warn("集群缓存驱逐广播序列化失败", "clusterId", clusterID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), redisCmdTimeout)
	defer cancel()
	if err := p.rdb.Publish(ctx, clusterEvictChannel, buf).Err(); err != nil {
		logx.Warn("集群缓存驱逐广播失败", "clusterId", clusterID, "err", err)
	}
}

func (p *ClusterClientEvictPublisher) loop(ctx context.Context) {
	defer close(p.done)
	sub := p.rdb.Subscribe(ctx, clusterEvictChannel)
	defer func() { _ = sub.Close() }()
	logRedisSubscribe(clusterEvictChannel)
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				// 订阅通道被关闭（go-redis 在重连/Close 路径下会关）⇒ 本实例的
				// 跨实例客户端缓存驱逐**永久停止**。此前零日志 ⇒ 事后改集群
				// 配置，其它实例会一直用旧凭据/TLS 直到重启，且无人知道。
				logx.Error("集群缓存驱逐订阅通道已关闭，本实例不再接收驱逐广播",
					"channel", clusterEvictChannel, "reason", "channel-closed")
				return
			}
			p.onMessage(msg.Payload)
		}
	}
}

// onMessage 对齐原版 onMessage：解出 clusterId → 本地驱逐。
//
// 三档与原版一致：
//
//	· body 不是合法 JSON   ⇒ 告警后忽略（不中断订阅）
//	· 缺 clusterId / 空串  ⇒ 告警后忽略（原版 "received message without clusterId"）
//	· 正常                 ⇒ 驱逐并记 info
func (p *ClusterClientEvictPublisher) onMessage(body string) {
	var ev struct {
		ClusterID string `json:"clusterId"`
	}
	if err := json.Unmarshal([]byte(body), &ev); err != nil {
		logx.Warn("集群缓存驱逐广播反序列化失败", "err", err)
		return
	}
	if ev.ClusterID == "" {
		logx.Warn("集群缓存驱逐广播缺少 clusterId", "body", body)
		return
	}
	n := cluster.Evict(ev.ClusterID)
	logx.Info("集群客户端缓存已按广播驱逐", "clusterId", ev.ClusterID, "evicted", n)
}

// evictClusterClient 本地驱逐该集群的缓存客户端，并（Redis 模式下）广播给其它实例。
//
// 对齐原版 ClusterService 的两处调用形态：**先本地 evict 两个缓存，再
// if (clusterClientEvictPublisher != null) publish(uid)**。
// 本地驱逐无条件做（原版也是——它修的是「改配置后旧指纹条目永不消失」的泄漏）；
// 广播只在 Redis 模式下有 publisher，memory 模式下自然为 no-op。
func (s *Services) evictClusterClient(clusterID string) {
	if n := cluster.Evict(clusterID); n > 0 {
		logx.Debug("集群客户端缓存已本地驱逐", "clusterId", clusterID, "evicted", n)
	}
	if s.clusterEvict != nil {
		s.clusterEvict.Publish(clusterID)
	}
}

// Close 停止订阅（关停钩子与测试用）。
func (p *ClusterClientEvictPublisher) Close() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.cancel()
		<-p.done
	})
}
