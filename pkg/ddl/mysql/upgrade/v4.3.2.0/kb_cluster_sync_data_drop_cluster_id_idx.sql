-- 删除冗余单列索引 kb_cluster_sync_data_cluster_id_IDX (cluster_id)
--
-- 理由与证据见 postgre 侧同名脚本 kb_cluster_sync_data_drop_cluster_id_idx.sql：
-- 该单列索引是 idx_kb_cluster_sync_data_list_order
-- (cluster_id, k8s_api_group, k8s_resource_name, k8s_namespace, k8s_name, health_value)
-- 的严格前缀，任何查询路径都不会因删除它而退化 —— MariaDB 上删除本已安全，
-- openGauss 上经 10 种查询形态的 EXPLAIN 逐一核对后同样确认零计划变化。
--
-- MySQL 5.7 不支持 DROP INDEX IF EXISTS（MariaDB 支持）：索引不存在时报 ER 1091，
-- DdlService 白名单「check that column/key exists」将其降级为 trace 日志、不中断启动。
-- install 脚本总是先建出该索引，故正常路径不会报错。

DROP INDEX kb_cluster_sync_data_cluster_id_IDX ON kb_cluster_sync_data;
