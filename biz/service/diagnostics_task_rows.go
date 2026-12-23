package service

// ---------------------------------------------------------------------------
// 诊断页同步任务行的读取 —— 对齐上游 buildClusters 的「全量取任务」语义。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/DiagnosticsService.java:605-612
//     （selectList(orderByAsc("create_time")) ⇒ 全量任务，按 create_time 升序）
//   - cn/kuboard/cluster/model/KuboardSyncDegradedInfoAdvisor.java:24-36
//     （of(task, …) 的判据读 task.getSyncDegraded()）
//
// 受限同步四列（sync_degraded 系列）由启动期 DDL 保证存在，不再探测/回退旧库列集。
// ---------------------------------------------------------------------------

import "github.com/yi-nology/kubuddy-service/pkg/db"

// diagTaskColumns 是诊断页需要的任务列（不含上游 v4.3.5.0 才有的受限同步列）。
var diagTaskColumns = []string{
	"id", "cluster_id", "k8s_api_group", "k8s_api_version", "k8s_kind",
	"k8s_resource_name", "k8s_resource_version", "object_count",
	"full_sync_status", "full_sync_start_time", "full_sync_end_time",
	"incremental_sync_status", "incremental_sync_start_time", "incremental_sync_end_time",
	"incremental_sync_cycle_count",
}

// diagTaskDegradedColumns 是上游 v4.3.5.0 新增的受限同步四列。
var diagTaskDegradedColumns = []string{
	"sync_degraded", "sync_degraded_since", "sync_degraded_reason", "sync_degraded_evidence",
}

// diagSyncTaskRows 读取诊断页的任务行（order by create_time asc）。
func (s *Services) diagSyncTaskRows() ([]db.TableClusterSyncTask, error) {
	cols := append(append([]string{}, diagTaskColumns...), diagTaskDegradedColumns...)
	var rows []db.TableClusterSyncTask
	err := s.DB.Table(db.TableClusterSyncTask{}.TableName()).
		Order("create_time asc").
		Select(cols).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}
