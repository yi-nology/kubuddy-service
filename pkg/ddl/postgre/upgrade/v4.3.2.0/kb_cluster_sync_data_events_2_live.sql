-- 补齐活表 kb_cluster_sync_data 缺失的 events_2 覆盖索引（openGauss/PostgreSQL 侧）。
--
-- 背景：v4.1.0.2/kb_cluster_sync_data.sql 在 kb_cluster_sync_data（活表）与
-- kb_cluster_sync_data_deleted 上创建了**同名**索引 idx_kb_cluster_sync_data_events_2。
-- PostgreSQL/openGauss 的索引名在 schema 内全局唯一，第二个 CREATE 静默失败，
-- 被 DdlService 的 "already exists" 分支吞掉 → 活表至今没有 events_2，只有 _deleted 表有。
--
-- 影响：分页 total 的 count 查询（ClusterCacheService.countByEw）原设计走 events_2 覆盖索引，
-- 现退化为对整个 list_order 索引的全索引扫，随表大小线性增长（150k 行实测 ~66ms/请求）。
--
-- 修复：历史目录不可改，这里在 CURRENT 目录（v4.3.2.0）为**活表**补一条**不同名**的索引
-- （_live 后缀规避 PG schema 全局索引名冲突），列序与 events_2 完全一致、直接匹配 count 查询的
-- WHERE (k8s_api_group, k8s_resource_name) 等值前缀。
--
-- MariaDB/MySQL 侧索引名可跨表重复，活表 events_2 本就完好，不需要本索引；
-- 为跨库统一命名，mysql 侧亦使用 _live 后缀（冗余但无害，见 mysql 侧同名脚本）。
-- PostgreSQL 原生支持 IF NOT EXISTS，保证重复执行安全。

CREATE INDEX IF NOT EXISTS idx_kb_cluster_sync_data_events_2_live ON kb_cluster_sync_data (
    k8s_api_group,
    k8s_resource_name,
    cluster_id_and_k8s_namespace,
    k8s_owner_uid_1
);