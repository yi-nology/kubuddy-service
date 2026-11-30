package service

// openGauss 方言适配（对齐原版 ClusterSyncDataMapperAdapter 的 openGauss merge 分支）：
//   · 配置/识别见 pkg/config（SQLModeOpenGauss，共用 postgre DDL）
//   · 写路径：saveSyncDataItem 在 openGauss 下用 MERGE INTO 代替 GORM 的
//     ON CONFLICT（openGauss 的 ON CONFLICT 行为与 postgre 有差异，原版用 merge）
//   · 诊断层：SQLMode 名字对齐原版 DatabaseIdConfig.SqlMode().name()

import (
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// syncDataGaussUpsert 用 MERGE INTO 写一行 kb_cluster_sync_data（openGauss 方言）。
// 对齐原版 openGauss 分支：MATCH 主键 id，UPDATE 业务列，NOT MATCHED 则 INSERT。
// 列清单与 TableClusterSyncData 一一对应（无 request_id；delete_time/create_time 不在 UPDATE 集里）。
func syncDataGaussUpsert(tx *gorm.DB, rec *db.TableClusterSyncData) error {
	mergeSQL := `
MERGE INTO kb_cluster_sync_data t
USING (SELECT ? AS id) s
ON (t.id = s.id)
WHEN MATCHED THEN UPDATE SET
  cluster_id = ?, cluster_sync_task_id = ?, full_sync_batch_id = ?,
  k8s_uid = ?, k8s_api_group = ?, k8s_api_version = ?, k8s_kind = ?, k8s_resource_name = ?,
  k8s_namespace = ?, cluster_id_and_k8s_namespace = ?, k8s_name = ?, k8s_resource_version = ?,
  k8s_owner_uid_1 = ?, k8s_owner_uid_2 = ?, k8s_owner_uid_3 = ?, k8s_object_content = ?,
  k8s_creation_timestamp = ?, column_1 = ?, column_2 = ?, column_3 = ?,
  health_value = ?, request_cpu_milli = ?, request_memory_byte = ?
WHEN NOT MATCHED THEN INSERT (
  id, cluster_id, cluster_sync_task_id, full_sync_batch_id,
  k8s_uid, k8s_api_group, k8s_api_version, k8s_kind, k8s_resource_name,
  k8s_namespace, cluster_id_and_k8s_namespace, k8s_name, k8s_resource_version,
  k8s_owner_uid_1, k8s_owner_uid_2, k8s_owner_uid_3, k8s_object_content,
  k8s_creation_timestamp, column_1, column_2, column_3,
  health_value, request_cpu_milli, request_memory_byte
) VALUES (
  ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
)`
	// UPDATE 集（23 列，MATCH 之后）
	updateArgs := []any{
		rec.ClusterID, rec.ClusterSyncTaskID, rec.FullSyncBatchID,
		rec.K8sUID, rec.K8sAPIGroup, rec.K8sAPIVersion, rec.K8sKind, rec.K8sResourceName,
		rec.K8sNamespace, rec.ClusterIDAndK8sNamespace, rec.K8sName, rec.K8sResourceVersion,
		rec.K8sOwnerUID1, rec.K8sOwnerUID2, rec.K8sOwnerUID3, rec.K8sObjectContent,
		rec.K8sCreationTimestamp, rec.Column1, rec.Column2, rec.Column3,
		rec.HealthValue, rec.RequestCPUMilli, rec.RequestMemoryByte,
	}
	// INSERT 集（24 列，含主键）
	insertArgs := []any{
		rec.ID, rec.ClusterID, rec.ClusterSyncTaskID, rec.FullSyncBatchID,
		rec.K8sUID, rec.K8sAPIGroup, rec.K8sAPIVersion, rec.K8sKind, rec.K8sResourceName,
		rec.K8sNamespace, rec.ClusterIDAndK8sNamespace, rec.K8sName, rec.K8sResourceVersion,
		rec.K8sOwnerUID1, rec.K8sOwnerUID2, rec.K8sOwnerUID3, rec.K8sObjectContent,
		rec.K8sCreationTimestamp, rec.Column1, rec.Column2, rec.Column3,
		rec.HealthValue, rec.RequestCPUMilli, rec.RequestMemoryByte,
	}
	args := append([]any{rec.ID}, append(updateArgs, insertArgs...)...)
	return tx.Exec(mergeSQL, args...).Error
}

// isGaussMode 返回当前 SQLMode 是否是 openGauss。
func isGaussMode(s *Services) bool {
	return s.Cfg.SQLMode == config.SQLModeOpenGauss
}

// syncDataWriteByDialect 按方言分发 saveSyncDataItem 的最终写：
// openGauss ⇒ MERGE；否则走 GORM OnConflict（mysql=ON DUP KEY / postgre=ON CONFLICT）。
func (s *Services) syncDataWriteByDialect(rec *db.TableClusterSyncData) error {
	if isGaussMode(s) {
		return syncDataGaussUpsert(s.DB, rec)
	}
	return s.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(rec).Error
}

var _ = fmt.Sprintf
var _ = time.Now
