package leader

// Package leader 实现调度 leader 租约：多实例部署时决定「哪个实例跑调度类 worker」。
//
// 对齐原实现（三处）：
//
//   - cn.kuboard.config.MultiInstanceDetector：kb_instance_runtime 单槽位抢占
//     （SLOT_ID="default"，HEARTBEAT_TTL=90s，HEARTBEAT_INTERVAL=30s，
//     抢占 SQL 见 KbInstanceRuntimeMapper.claimSingletonSlot）；
//   - cn.kuboard.config.SingleInstanceSchedulerLeader：单实例（caffeine）模式下
//     isLeader() 恒真；
//   - cn.kuboard.config.SchedulerLeaderLease：Redis 模式下的 leader 租约
//     （键 kbd:scheduler:leader，TTL 120s，续租 10s，Redis 异常 ⇒ fail-open）。
//
// ⚠️ 与原版的**有意差异**：原版的 leader 租约只存在于 Redis 模式
// （@ConditionalOnProperty provider=redis），而本仓没有 Redis 客户端
// （go.mod 无 redis 依赖，缓存提供方恒为本地）。因此这里把 leader 租约落到
// **已有的** kb_instance_runtime 单槽位上：
//
//   - 单实例部署：启动即占住槽位 ⇒ 恒为 leader ⇒ 行为与「恒真」完全一致；
//   - 多实例部署：只有槽位持有者跑调度类 worker，其余实例只服务读请求
//     （集群缓存读写都在 kb_* 表里 ⇒ 非 leader 仍能读到正确数据）。
//
// ⚠️ 与原版的**另一处修正**：原版 MultiInstanceDetector 在空库首次启动时，
// 先插入一行（heartbeat=now）再执行 claimSingletonSlot（要求心跳已过期），
// 于是首次启动必然抢不到槽位 ⇒ 误报「检测到多实例」。本实现把
// 「插入即占有」与「心跳过期才接管」合成一条判定：空库 ⇒ 直接占有；
// 行已存在 ⇒ 只有「owner 是我」或「心跳已过期」才接管。
//
// 失败语义与原版一致：DB 异常 ⇒ fail-open（当自己是 leader，原版
// DataAccessException 分支 isHolder=true），避免 DB 抖动导致调度全停。

import (
	"context"
	"os"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/oekit/authx/uidgen"
	"github.com/oekit/logx"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

const (
	// SlotID 是单槽位 ID（对齐原版 MultiInstanceDetector.SLOT_ID = "default"）。
	SlotID = "default"
	// HeartbeatTTL 是租约有效期（对齐原版 HEARTBEAT_TTL = 90s）。
	HeartbeatTTL = 90 * time.Second
	// HeartbeatInterval 是心跳间隔（对齐原版 HEARTBEAT_INTERVAL = 30s）。
	HeartbeatInterval = 30 * time.Second
)

// Lease 是基于 kb_instance_runtime 单槽位的调度 leader 租约。
type Lease struct {
	db         *gorm.DB
	instanceID string
	ownerHost  string
	// slot 是单槽位 ID（生产用 SlotID="default"；测试用独立 ID，
	// 避免测试清理误删运行中服务的槽位）。
	slot string

	// mu 保护 leader 标志（心跳 goroutine 写、业务读）。
	mu     sync.RWMutex
	leader bool

	stop     chan struct{}
	stopOnce sync.Once
}

// New 创建租约。
//
// instanceID 形态对齐原版 buildInstanceId：hostname:port:uuid；
// ownerHost 形态对齐原版 describeInstance：hostname:port。
func New(database *gorm.DB, instanceID, ownerHost string) *Lease {
	return NewWithSlot(database, instanceID, ownerHost, SlotID)
}

// NewWithSlot 创建使用指定槽位 ID 的租约（测试隔离用）。
func NewWithSlot(database *gorm.DB, instanceID, ownerHost, slot string) *Lease {
	if slot == "" {
		slot = SlotID
	}
	return &Lease{
		db:         database,
		instanceID: instanceID,
		ownerHost:  ownerHost,
		slot:       slot,
		stop:       make(chan struct{}),
	}
}

// Slot 返回本租约使用的槽位 ID。
func (l *Lease) Slot() string { return l.slot }

// 列宽限制（kb_instance_runtime 表定义）：
//
//	owner_id   varchar(64)
//	owner_host varchar(256)
const (
	ownerIDMaxLength   = 64
	ownerHostMaxLength = 256
)

// NewInstanceID 生成本实例标识（hostname:port:随机后缀）。
//
// 对齐原版 buildInstanceId（hostname + server.port + UUID.randomUUID()），
// 但**必须**落在 owner_id 的列宽内（原版直接写 UUID，主机名稍长就会
// Data too long for column 'owner_id'）⇒ 主机名过长时截断，随机后缀保留。
func NewInstanceID(port int) string {
	return buildInstanceID(HostName(), port, uidgen.RandomHex(8))
}

// buildInstanceID 组装实例标识并保证不超过 owner_id 列宽。
func buildInstanceID(host string, port int, suffix string) string {
	portPart := strconv.Itoa(port)
	// 后缀 + 分隔符 + 端口 + 分隔符 是固定开销，主机名拿剩下的额度
	keep := max(ownerIDMaxLength-len(suffix)-len(portPart)-2, 1)
	if len(host) > keep {
		host = truncateBytes(host, keep)
	}
	return host + ":" + portPart + ":" + suffix
}

// NewOwnerHost 生成本实例描述（hostname:port）。
//
// 对齐原版 describeInstance。
func NewOwnerHost(port int) string {
	host := HostName() + ":" + strconv.Itoa(port)
	if len(host) > ownerHostMaxLength {
		host = truncateBytes(host, ownerHostMaxLength)
	}
	return host
}

// truncateBytes 按**字节**上限截断字符串，且不拆开多字节字符
// （截断点回退到合法 UTF-8 边界）。
func truncateBytes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// HostName 返回本机主机名（取不到时回落 "unknown-host"，对齐原版）。
func HostName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "unknown-host"
	}
	return name
}

// InstanceID 返回本实例标识。
func (l *Lease) InstanceID() string { return l.instanceID }

// OwnerHost 返回本实例描述。
func (l *Lease) OwnerHost() string { return l.ownerHost }

// IsLeader 返回本实例当前是否是 leader（= 是否持有单槽位）。
func (l *Lease) IsLeader() bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.leader
}

// Start 抢占单槽位并启动心跳。
//
// 抢占失败 ⇒ TTL 内已有别的实例在跑 ⇒ 本实例降级为非 leader
// （只服务读请求，不跑调度类 worker）。
//
// 返回值：是否持有槽位。DB 异常时按 fail-open 处理（当自己是 leader），
// 并把错误返回给调用方记录（对齐原版「DB 异常 ⇒ fail-open 启动」）。
func (l *Lease) Start(ctx context.Context) (bool, error) {
	held, err := l.TryAcquire()
	if err != nil {
		return true, err
	}
	if !held {
		logx.Warn("[multi-instance] 检测到多实例：当前 instanceId=" + l.instanceID +
			" 无法抢占单槽位（TTL " + strconv.Itoa(int(HeartbeatTTL.Seconds())) +
			"s 内已有别的实例在跑）。本实例降级为非 leader，只服务读请求，不执行调度类任务。")
	} else {
		logx.Info("[multi-instance] 单槽位抢占成功，instanceId=" + l.instanceID)
	}
	go l.loop(ctx)
	return held, nil
}

// loop 心跳循环：每个 HeartbeatInterval 续租一次。
func (l *Lease) loop(ctx context.Context) {
	ticker := time.NewTicker(HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.stop:
			return
		case <-ticker.C:
			held, err := l.TryAcquire()
			if err != nil {
				// fail-open：DB 抖动不应让调度全停（原版 Redis 异常同语义）
				logx.Warn("[multi-instance] 心跳刷新失败（fail-open 继续当 leader）: " + err.Error())
				continue
			}
			if !held {
				logx.Warn("[multi-instance] 心跳未命中（owner_id 不匹配或槽位已被接管），本实例降级为非 leader")
			}
		}
	}
}

// TryAcquire 立即尝试一次抢槽位 / 续租，并更新 leader 状态。
//
// 心跳循环每 HeartbeatInterval 自动调一次；外部也可主动调用
// （例如启动后想立刻确认一次归属）。
func (l *Lease) TryAcquire() (bool, error) {
	held, err := l.ensure()
	if err != nil {
		// fail-open：DB 异常时按 leader 处理（对齐原版 Redis 异常分支）
		l.setLeader(true)
		return true, err
	}
	l.setLeader(held)
	return held, nil
}

// ensure 抢槽位 / 续租：返回本实例当前是否持有槽位。
//
// 三步（对应原版的三条 SQL）：
//
//  1. insertDefaultRow*：行不存在 ⇒ 插入并占有（本实现修正了原版
//     「先插后抢 ⇒ 首次启动必然抢不到」的缺陷）；
//  2. heartbeat：行存在且 owner_id 是我 ⇒ 续租；
//  3. claimSingletonSlot：行存在且心跳已过期 ⇒ 接管。
func (l *Lease) ensure() (bool, error) {
	now := time.Now()

	res := l.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&db.TableInstanceRuntime{
		ID:          l.slot,
		OwnerID:     l.instanceID,
		OwnerHost:   l.ownerHost,
		StartedAt:   now,
		HeartbeatAt: now,
		CreateTime:  now,
		UpdateTime:  now,
	})
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 1 {
		return true, nil
	}

	// 续租（owner_id 仍是我）
	renew := l.db.Model(&db.TableInstanceRuntime{}).
		Where("id = ? AND owner_id = ?", l.slot, l.instanceID).
		Updates(map[string]any{
			"heartbeat_at": now,
			"update_time":  now,
		})
	if renew.Error != nil {
		return false, renew.Error
	}
	if renew.RowsAffected == 1 {
		return true, nil
	}

	// 接管（心跳已过期）
	staleBefore := now.Add(-HeartbeatTTL)
	take := l.db.Model(&db.TableInstanceRuntime{}).
		Where("id = ? AND (heartbeat_at IS NULL OR heartbeat_at < ?)", l.slot, staleBefore).
		Updates(map[string]any{
			"owner_id":     l.instanceID,
			"owner_host":   l.ownerHost,
			"started_at":   now,
			"heartbeat_at": now,
			"update_time":  now,
		})
	if take.Error != nil {
		return false, take.Error
	}
	return take.RowsAffected == 1, nil
}

// Release 释放槽位（把心跳推到过期）并停止心跳 goroutine。
//
// 对齐原版 MultiInstanceDetector.stop → release：把 heartbeat_at 写成
// now-TTL，另一实例即可立即接管（不必等 TTL 自然过期）。
func (l *Lease) Release() error {
	l.stopOnce.Do(func() { close(l.stop) })
	if !l.IsLeader() {
		return nil
	}
	now := time.Now()
	staleBefore := now.Add(-HeartbeatTTL)
	res := l.db.Model(&db.TableInstanceRuntime{}).
		Where("id = ? AND owner_id = ?", l.slot, l.instanceID).
		Updates(map[string]any{
			"heartbeat_at": staleBefore,
			"update_time":  now,
		})
	if res.Error != nil {
		return res.Error
	}
	l.setLeader(false)
	return nil
}

// setLeader 设置 leader 标志。
func (l *Lease) setLeader(v bool) {
	l.mu.Lock()
	l.leader = v
	l.mu.Unlock()
}
