-- 补齐「列表分页排序」索引：ClusterCacheService.searchByEw 的 orderBy=name 查询
-- 说明与取舍见 mysql 侧同名脚本 kb_cluster_sync_data_list_order.sql。
--
-- PostgreSQL 原生支持 IF NOT EXISTS，故用其保证重复执行安全；
-- MySQL 5.7 不支持，故 mysql 侧改用「重复执行触发 Duplicate key name 并被 DdlService 吞掉」的方式。
-- 另：PostgreSQL 的索引名在 schema 内全局唯一，两张表必须用不同名字
-- （仓库既有脚本 events_2 在两张表上同名，在 PG 上会冲突，此处不沿用）。

CREATE INDEX IF NOT EXISTS idx_kb_cluster_sync_data_list_order ON kb_cluster_sync_data (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    k8s_namespace,
    k8s_name,
    health_value
);

CREATE INDEX IF NOT EXISTS idx_kb_cluster_sync_data_list_order_deleted ON kb_cluster_sync_data_deleted (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    k8s_namespace,
    k8s_name,
    health_value
);