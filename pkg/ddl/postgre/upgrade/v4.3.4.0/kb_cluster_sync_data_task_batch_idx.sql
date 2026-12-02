-- 为「按批次清理旧行」补复合索引 kb_cluster_sync_data (cluster_sync_task_id, full_sync_batch_id)
-- 说明与取舍见 mysql 侧同名脚本 kb_cluster_sync_data_task_batch_idx.sql。
--
-- PostgreSQL 侧差异：
--   - 原生支持 IF EXISTS，重复执行安全（openGauss 在 sql_compatibility=PG 下同样兼容）；
--   - 索引名在 schema 内全局唯一，无需限定表名。

CREATE INDEX IF NOT EXISTS idx_kb_cluster_sync_data_task_batch
  ON kb_cluster_sync_data (cluster_sync_task_id, full_sync_batch_id);
