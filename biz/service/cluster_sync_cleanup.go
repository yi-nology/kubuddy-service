package service

import (
	"context"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/timertask/local"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// syncDeletedCleanupRetentionDays 对齐原 kuboard.sync.deleted-data-ttl-days 默认 30 天。
//
// Java 侧是 @Value 注入 application.yaml（键不在 kb_system_config 里）；Go 侧已把该键
// 收进配置面：etc/config.yaml 的 kuboard.sync.deleted_data_ttl_days，环境变量
// KUBOARD_SYNC_DELETED_DATA_TTL_DAYS 覆盖，缺省与原版 :30 一致。
//
// 未配置/非正数 ⇒ 回落 30：原版 @Value 解析失败会启动即炸，本仓配置面一贯容忍
// 非法值（见 config_test「SERVER_PORT=abc 不阻断启动」），沿用同一取舍，
// 只是这里额外把非法值收敛回默认而非留 0（0 天会把历史行全清掉）。
func (s *Services) syncDeletedCleanupRetentionDays() int {
	if s.Cfg == nil || s.Cfg.SyncDeletedDataTTLDays <= 0 {
		return 30
	}
	return s.Cfg.SyncDeletedDataTTLDays
}

// syncDeletedCleanupRetention 返回归档事件的保留时长（#93）。
//
// 归档表只保留 events 的历史行（见 archiveSyncRows），按 ConfigClusterSync 中
// events 的 keepForHoursAfterDeletedInK8s（上游默认 168h = 7 天）清理；配置行
// 缺失时回落 kuboard.sync.deleted_data_ttl_days（默认 30 天）。
func (s *Services) syncDeletedCleanupRetention() time.Duration {
	if s.Conf != nil {
		if hours, ok := s.Conf.ClusterSyncEventRetentionHours(); ok {
			return time.Duration(hours) * time.Hour
		}
	}
	return time.Duration(s.syncDeletedCleanupRetentionDays()) * 24 * time.Hour
}

// StartSyncDeletedCleanupWorker 对齐 SyncTaskDeletedDataCleanup：
// 每日 3:15 分批清理 kb_cluster_sync_data_deleted 的过期行
// （delete_time < now - 事件保留期，每批 1000、单轮上限 100000）。
func (s *Services) StartSyncDeletedCleanupWorker() {
	sched, err := local.New(local.Config{Concurrency: 1})
	if err != nil {
		logx.Warn("deleted-data 清理调度器创建失败", "err", err)
		return
	}
	if err := sched.Schedule("0 15 3 * * *", func(context.Context, time.Time) error {
		async.RunSafe(s.syncDeletedCleanupOnce)
		return nil
	}); err != nil {
		logx.Warn("deleted-data 清理任务注册失败", "err", err)
		return
	}
	// 关停时 workerCtx 被取消 ⇒ 调度器随之收束（ISSUE-046）。
	s.goWorker(func(ctx context.Context) {
		_ = sched.Start(ctx)
	})
}

// syncDeletedCleanupOnce 单轮清理（对齐 Java cleanup() 的批量分页删除）。
func (s *Services) syncDeletedCleanupOnce() {
	// 调度 leader 才做归档清理（对齐原版 SyncTaskDeletedDataCleanup 的
	// SchedulerLeaderGate.isLeader() 前置判断）
	if !s.isLeader() {
		return
	}
	threshold := time.Now().Add(-s.syncDeletedCleanupRetention())
	const maxPerRun, batchSize = 100000, 1000
	total := 0
	for total < maxPerRun {
		var ids []string
		if err := s.DB.Table("kb_cluster_sync_data_deleted").
			Select("id").Where("delete_time < ?", threshold).
			Limit(batchSize).Pluck("id", &ids).Error; err != nil {
			logx.Warn("deleted-data 清理查询失败", "err", err)
			return
		}
		if len(ids) == 0 {
			break
		}
		res := s.DB.Table("kb_cluster_sync_data_deleted").Where("id IN ?", ids).Delete(&db.TableClusterSyncData{})
		if res.Error != nil {
			logx.Warn("deleted-data 清理删除失败", "err", res.Error)
			return
		}
		total += int(res.RowsAffected)
		if len(ids) < batchSize {
			break
		}
	}
	if total > 0 {
		logx.Info("deleted-data 清理完成", "deleted", total)
	}
}
