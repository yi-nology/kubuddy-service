package service

// ---------------------------------------------------------------------------
// 诊断页同步任务行的读取 —— 对齐上游 buildClusters 的「全量取任务」语义，
// 同时兼容**没有 sync_degraded 系列列**的旧库。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/DiagnosticsService.java:605-612
//     （selectList(orderByAsc("create_time")) ⇒ 全量任务，按 create_time 升序）
//   - cn/kuboard/cluster/model/KuboardSyncDegradedInfoAdvisor.java:24-36
//     （of(task, …) 的判据读 task.getSyncDegraded()）
//
// ⚠️ 上游 v4.3.5.0 才给 kb_cluster_sync_task 加 sync_degraded / sync_degraded_since /
//   sync_degraded_reason / sync_degraded_evidence 四列（DDL
//   kb_cluster_sync_task_degraded.sql）。旧库没有 ⇒ 上游实体字段为 null ⇒
//   advisor.of 返回 null ⇒ degraded=false。复刻端同口径：列不存在 ⇒ 非受限。
// ---------------------------------------------------------------------------

import (
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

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

// diagTaskHasDegradedColumns 探测四列是否齐全（任一缺失即视为旧库）。
func (s *Services) diagTaskHasDegradedColumns() bool {
	for _, col := range diagTaskDegradedColumns {
		if !s.DB.Migrator().HasColumn(&db.TableClusterSyncTask{}, col) {
			return false
		}
	}
	return true
}

// diagSyncTaskRows 读取诊断页的任务行（order by create_time asc）。
//
// 列齐全时连同受限同步四列一起读；旧库缺列时回落为基本列集
// （受限同步按「非受限」处理，语义与上游实体字段为 null 一致）。
func (s *Services) diagSyncTaskRows() ([]db.TableClusterSyncTask, error) {
	build := func(cols []string) *gorm.DB {
		return s.DB.Table(db.TableClusterSyncTask{}.TableName()).
			Order("create_time asc").
			Select(cols)
	}
	cols := diagTaskColumns
	if s.diagTaskHasDegradedColumns() {
		cols = append(append([]string{}, diagTaskColumns...), diagTaskDegradedColumns...)
	}
	var rows []db.TableClusterSyncTask
	if err := build(cols).Scan(&rows).Error; err == nil {
		return rows, nil
	}
	// 探测与实际不一致（列在探测后被删 / 方言差异）⇒ 换基本列集重试。
	rows = nil
	if err := build(diagTaskColumns).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
