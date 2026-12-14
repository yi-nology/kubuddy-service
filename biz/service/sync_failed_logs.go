package service

// ---------------------------------------------------------------------------
// 同步任务的「最近失败日志」富化 —— 诊断页与集群详情页共用。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/DiagnosticsService.java:706-748
//     （resolveIncrementalReplayLogs：只取 incremental_sync_status == processing
//      的任务，再取每个任务最近一条失败日志 ⇒ lastFailureSyncType /
//      lastFailureResponseCode / lastFailureAt）
//   - cn/kuboard/cluster/task/SyncFailureEnricher.java:85-100
//     （loadLatestFailedLogs ⇒ failureInfo 的数据来源）
//   - cn/kuboard/cluster/mapper/ClusterSyncLogMapper.java:22-27
//     （selectLatestFailedLogsByTaskIds 的 SQL 语义：response_code >= 400
//      或 exception_message IS NOT NULL，按 cluster_sync_task_id 取最近一条）
//
// ⚠️ 实现口径：上游用「MAX(create_time) 子查询 JOIN」取每个任务的最新行，
//   本仓改成「按 create_time DESC 取全部失败行 + 每个任务取第一条」⇒
//   取值完全等价（同一 create_time 多行时也取第一条，与上游 putIfAbsent 同序），
//   但**不依赖 MAX() 的方言类型推断**（sqlite 下 MAX(create_time) 扫不进
//   time.Time，会报 unsupported Scan）⇒ 单测（sqlite）与生产（MySQL）同一条路径。
// ---------------------------------------------------------------------------

import (
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// latestFailedLogsByTaskIDs 对齐上游 selectLatestFailedLogsByTaskIds。
//
// 返回 taskId ⇒ 最近一条失败日志（同一 create_time 有多行时取第一条，
// 与上游 ORDER BY create_time DESC + putIfAbsent 的口径一致）。
func (s *Services) latestFailedLogsByTaskIDs(taskIDs []string) map[string]*db.TableClusterSyncTaskLog {
	out := map[string]*db.TableClusterSyncTaskLog{}
	if len(taskIDs) == 0 {
		return out
	}

	var rows []db.TableClusterSyncTaskLog
	if err := s.DB.Model(&db.TableClusterSyncTaskLog{}).
		Where("(response_code >= 400 OR exception_message IS NOT NULL)").
		Where("cluster_sync_task_id IN ?", taskIDs).
		Order("create_time DESC").
		Scan(&rows).Error; err != nil {
		return out
	}
	for i := range rows {
		id := rows[i].ClusterSyncTaskID
		if id == "" {
			continue
		}
		if _, ok := out[id]; ok {
			continue
		}
		row := rows[i]
		out[id] = &row
	}
	return out
}
