-- 补齐活表 kb_cluster_sync_data 的 events_2 覆盖索引（MySQL/MariaDB 侧占位+统一命名）。
--
-- 背景：MySQL/MariaDB 的索引名允许跨表重复，v4.1.0.2 中活表与 _deleted 表的同名
-- idx_kb_cluster_sync_data_events_2 都能建成功，活表侧 events_2 本就完好，**不需要**本索引
-- （这是为 openGauss/PostgreSQL 修复的问题，见 postgre 侧同名脚本）。
--
-- 本脚本仅为「跨库统一命名」而建：两库脚本列序一致、名字都用 _live 后缀，便于运维对照。
-- 由于该索引与既有 events_2 列完全相同，MySQL/MariaDB 上是一条冗余索引（InnoDB 允许，
-- 优化器仍会正常选择查询路径），不参与实际查询，仅作命名一致性。
--
-- MySQL 5.7 无 IF NOT EXISTS：重复执行时触发 "Duplicate key name"，
-- 由 DdlService 的 "Duplicate key name" 分支静默吞掉，幂等由无 IF NOT EXISTS 保证。

CREATE INDEX idx_kb_cluster_sync_data_events_2_live ON kb_cluster_sync_data (
    k8s_api_group,
    k8s_resource_name,
    cluster_id_and_k8s_namespace,
    k8s_owner_uid_1
);