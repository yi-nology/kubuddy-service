package service

// ---------------------------------------------------------------------------
// 诊断页同步任务的「最近失败日志」富化 —— 对齐上游 DiagnosticsService 的
// resolveIncrementalReplayLogs。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/DiagnosticsService.java:706-748
//     （resolveIncrementalReplayLogs：只取 incremental_sync_status == processing
//      的任务，再取每个任务最近一条失败日志 ⇒ lastFailureSyncType /
//      lastFailureResponseCode / lastFailureAt）
//   - cn/kuboard/cluster/mapper/ClusterSyncLogMapper.java:22-27
//     （selectLatestFailedLogsByTaskIds 的 SQL 语义：response_code >= 400
//      或 exception_message IS NOT NULL，按 cluster_sync_task_id 取 MAX(create_time)）
//
// ⚠️ 上游的 failureInfo（SyncFailureAdvisor，371 行启发式分类）本仓未移植，
//   见 docs/ISSUES.md ISSUE-123 ⇒ 本端只补 lastFailure* 三元组。
// ---------------------------------------------------------------------------

import (
	"strings"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// diagTaskLogMax 是「每个任务的最近失败日志时刻」的中间结果。
type diagTaskLogMax struct {
	ClusterSyncTaskID string
	MaxTime           time.Time
}

// diagLatestFailedLogs 对齐上游 selectLatestFailedLogsByTaskIds。
//
// 返回 taskId ⇒ 最近一条失败日志（同一 create_time 有多行时取第一条，
// 与上游 ORDER BY create_time DESC + putIfAbsent 的口径一致）。
func (s *Services) diagLatestFailedLogs(taskIDs []string) map[string]*db.TableClusterSyncTaskLog {
	out := map[string]*db.TableClusterSyncTaskLog{}
	if len(taskIDs) == 0 {
		return out
	}

	var maxes []diagTaskLogMax
	if err := s.DB.Model(&db.TableClusterSyncTaskLog{}).
		Select("cluster_sync_task_id, MAX(create_time) AS max_time").
		Where("(response_code >= 400 OR exception_message IS NOT NULL)").
		Where("cluster_sync_task_id IN ?", taskIDs).
		Group("cluster_sync_task_id").
		Scan(&maxes).Error; err != nil {
		return out
	}
	if len(maxes) == 0 {
		return out
	}

	// 逐对取值：(cluster_sync_task_id = ? AND create_time = ?) OR …
	// —— 行构造器 IN 在各方言的支持不一，用 OR 组合最稳。
	clauses := make([]string, 0, len(maxes))
	args := make([]any, 0, len(maxes)*2)
	for _, m := range maxes {
		clauses = append(clauses, "(cluster_sync_task_id = ? AND create_time = ?)")
		args = append(args, m.ClusterSyncTaskID, m.MaxTime)
	}
	sql := "SELECT * FROM " + db.TableClusterSyncTaskLog{}.TableName() +
		" WHERE (response_code >= 400 OR exception_message IS NOT NULL)" +
		" AND (" + strings.Join(clauses, " OR ") + ")" +
		" ORDER BY create_time DESC"

	var rows []db.TableClusterSyncTaskLog
	if err := s.DB.Raw(sql, args...).Scan(&rows).Error; err != nil {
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
