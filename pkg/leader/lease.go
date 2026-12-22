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
// 单副本和多副本都使用数据库中的同一槽位，调度资格与缓存提供方无关。
//
// ⚠️ 与原版的**另一处修正**：原版 MultiInstanceDetector 在空库首次启动时，
// 先插入一行（heartbeat=now）再执行 claimSingletonSlot（要求心跳已过期），
// 于是首次启动必然抢不到槽位 ⇒ 误报「检测到多实例」。本实现把
// 「插入即占有」与「心跳过期才接管」合成一条判定：空库 ⇒ 直接占有；
// 行已存在 ⇒ 只有「owner 是我」或「心跳已过期」才接管。
//
// 首次申请失败时只启动重试。续租失败不能延长上一次成功申请的有效期。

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

	// opMu 串行化续租和释放；查询调度资格不能被数据库 I/O 阻塞。
	opMu              sync.Mutex
	mu                sync.RWMutex
	validUntil        time.Time
	startOnce         sync.Once
	heartbeatInterval time.Duration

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
		db:                database,
		instanceID:        instanceID,
		ownerHost:         ownerHost,
		slot:              slot,
		stop:              make(chan struct{}),
		heartbeatInterval: HeartbeatInterval,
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
	return time.Now().Before(l.validUntil)
}

// Start 抢占单槽位并启动心跳。
//
// 抢占失败 ⇒ TTL 内已有别的实例在跑 ⇒ 本实例降级为非 leader
// （只服务读请求，不跑调度类 worker）。
//
// 无论首轮成功与否都需要心跳，否则数据库恢复后实例无法重新参与选举。
func (l *Lease) Start(ctx context.Context) (bool, error) {
	held, err := l.TryAcquire()
	l.startOnce.Do(func() { go l.loop(ctx) })
	if err != nil {
		return held, err
	}
	if !held {
		logx.Warn("[multi-instance] 检测到多实例：当前 instanceId=" + l.instanceID +
			" 无法抢占单槽位（TTL " + strconv.Itoa(int(HeartbeatTTL.Seconds())) +
			"s 内已有别的实例在跑）。本实例降级为非 leader，只服务读请求，不执行调度类任务。")
	} else {
		logx.Info("[multi-instance] 单槽位抢占成功，instanceId=" + l.instanceID)
	}
	return held, nil
}

// loop 心跳循环：每个 HeartbeatInterval 续租一次。
func (l *Lease) loop(ctx context.Context) {
	ticker := time.NewTicker(l.heartbeatInterval)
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
				logx.Warn("[multi-instance] 心跳刷新失败，保留原租约到期时间", "err", err)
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
	l.opMu.Lock()
	defer l.opMu.Unlock()
	select {
	case <-l.stop:
		return false, context.Canceled
	default:
	}
	// 以发起数据库操作的时间为准，慢查询不能让本地判断比数据库多出一个往返时间。
	now := time.Now()
	held, err := l.ensure(now)
	if err != nil {
		return l.IsLeader(), err
	}
	until := time.Time{}
	if held {
		until = now.Add(HeartbeatTTL)
	}
	l.mu.Lock()
	l.validUntil = until
	l.mu.Unlock()
	return l.IsLeader(), nil
}

// ensure 抢槽位 / 续租：返回本实例当前是否持有槽位。
//
// 三步（对应原版的三条 SQL）：
//
//  1. insertDefaultRow*：行不存在 ⇒ 插入并占有（本实现修正了原版
//     「先插后抢 ⇒ 首次启动必然抢不到」的缺陷）；
//  2. heartbeat：行存在且 owner_id 是我 ⇒ 续租；
//  3. claimSingletonSlot：行存在且心跳已过期 ⇒ 接管。
func (l *Lease) ensure(now time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), HeartbeatInterval)
	defer cancel()
	database := l.db.WithContext(ctx)

	res := database.Clauses(clause.OnConflict{DoNothing: true}).Create(&db.TableInstanceRuntime{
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
	// MySQL 的 DO NOTHING 会转换成 ON DUPLICATE KEY UPDATE id=id。
	// clientFoundRows=true 时即使槽位归其他实例，也会返回 1，必须再按 owner 续租。
	isMySQL := database.Name() == "mysql"
	if !isMySQL && res.RowsAffected == 1 {
		return true, nil
	}

	// 续租（owner_id 仍是我）
	renew := database.Model(&db.TableInstanceRuntime{}).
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
	take := database.Model(&db.TableInstanceRuntime{}).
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
	if take.RowsAffected == 1 {
		return true, nil
	}
	if !isMySQL {
		return false, nil
	}
	// MySQL 默认只返回实际变更行数。同一毫秒内插入后立即续租，时间戳可能没变。
	var owned int64
	err := database.Model(&db.TableInstanceRuntime{}).
		Where("id = ? AND owner_id = ?", l.slot, l.instanceID).Count(&owned).Error
	return owned == 1, err
}

// Release 释放槽位（把心跳推到过期）并停止心跳 goroutine。
//
// 对齐原版 MultiInstanceDetector.stop → release：把 heartbeat_at 写成
// now-TTL，另一实例即可立即接管（不必等 TTL 自然过期）。
func (l *Lease) Release() error {
	l.opMu.Lock()
	defer l.opMu.Unlock()
	l.stopOnce.Do(func() { close(l.stop) })
	l.mu.Lock()
	l.validUntil = time.Time{}
	l.mu.Unlock()
	// 即使本地已经过期也可安全释放。owner_id 条件防止碰到新持有者。
	now := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return l.db.WithContext(ctx).Model(&db.TableInstanceRuntime{}).
		Where("id = ? AND owner_id = ?", l.slot, l.instanceID).
		Updates(map[string]any{"heartbeat_at": now.Add(-HeartbeatTTL), "update_time": now}).Error
}
