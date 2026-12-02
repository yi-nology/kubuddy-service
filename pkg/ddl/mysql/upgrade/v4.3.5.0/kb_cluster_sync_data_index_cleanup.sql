-- 清理 kb_cluster_sync_data 上 4 条冗余二级索引（MySQL / MariaDB 侧）
--
-- 背景与完整证据见 docs/sync/optimization-plan.md §2b（Phase 1b）。
-- 一句话：本表有 12 条二级索引 / 475MB，而 innodb_buffer_pool_size 只有 128MB
-- （覆盖率 6.5%）；每次 REPLACE 要维护 12 棵 B-tree，索引页基本不在内存里，
-- 实测写放大 ~14 倍（800 行 / 3.4MB 逻辑数据对应 +47MB InnoDB 写）。
-- 其中 4 条是「后一版加的宽索引让前一版的窄索引变成前缀」，或同版本内刻意重复，
-- 优化器从不会选中它们 —— 删掉后每写一行要维护的二级索引从 12 条降到 8 条（−33%）。
--
-- 逐条依据（均为线上库实测：mysql.innodb_index_stats 体积 + 13 条真实查询形态的
-- EXPLAIN + IGNORE INDEX 顶替实验）：
--
-- 1) idx_kb_cluster_sync_data_events_2_live (49.5MB)
--    与 idx_kb_cluster_sync_data_events_2 **逐列完全相同**
--    (k8s_api_group, k8s_resource_name, cluster_id_and_k8s_namespace, k8s_owner_uid_1)。
--    它本身是 v4.3.2.0 的「跨库统一命名」占位脚本，注释里自认
--    「MySQL/MariaDB 上是一条冗余索引……仅作命名一致性」。Java 侧零引用。
--    IGNORE INDEX 后列表/搜索的 plan 完全不变（仍走 events_2，rows=1，Using index）。
--    ⚠️ PostgreSQL / openGauss 侧**不能删**：那边索引名是 schema 内全局唯一，
--    v4.1.0.2 的同名索引只建到了 _deleted 表上，活表只有 _live 这一条
--    （见 postgre 同名脚本的说明与 DdlServiceSyncDataIndexIT）。
--
-- 2) kb_cluster_sync_data_k8s_xxx_IDX (44.4MB)
--    MySQL 侧定义为 (k8s_uid, k8s_api_version, k8s_kind)。全代码里 k8s_uid 只与
--    cluster_id 同时出现（SyncTaskFullSyncResource / SyncTaskIncrementalSyncResource
--    处理 DELETED 事件），由 kb_cluster_sync_data_k8s_uid_UN(k8s_uid, cluster_id)
--    以 type=const 命中；k8s_api_version 的独立查询（ClusterCacheService:1002 /
--    McpResourceCatalogBuilder）**首列不是它、用不上**。无任何真实查询形态命中。
--    ⚠️ PostgreSQL 侧定义是 (cluster_id, k8s_uid, k8s_api_version, k8s_kind) 四列、
--    首列 cluster_id，与 MySQL 三列版完全不同，必须单独 EXPLAIN 才能定论。
--
-- 3) idx_kb_cluster_sync_data_pod_count (37.3MB)
--    (cluster_id, k8s_api_group, k8s_resource_name, column_1) 是
--    idx_kb_cluster_sync_data_request (…, column_1, request_cpu_milli, request_memory_byte)
--    的**严格前缀** —— v4.3.2.0 的 request 让它变成冗余。
--    IGNORE 后 total 计数 / 节点 Pod 数 / 节点资源请求三类聚合都改走 request，
--    且仍保留 Using index（覆盖性不丢）。方向别搞反：**删旧的窄索引，不删新的宽索引**。
--
-- 4) idx_kb_cluster_sync_data_task_id (32.2MB)
--    (cluster_sync_task_id) 是 idx_kb_cluster_sync_data_task_batch
--    (cluster_sync_task_id, full_sync_batch_id) 的严格前缀 —— v4.3.4.0 的 task_batch
--    让它变成冗余。IGNORE 后覆盖率护栏 countRowsQuietly 与增量/全量的按任务行过滤
--    都改走 task_batch，仍 Using index。
--
-- 保留的 8 条二级索引（每条都有 EXPLAIN 证据）：
--   kb_cluster_sync_data_k8s_uid_UN         唯一约束 + DELETED 事件（type=const）
--   idx_kb_cluster_sync_data_list_order     列表主查询（covering，无 filesort）
--   idx_kb_cluster_sync_data_events_2       命名空间范围列表 + 全局搜索
--   idx_kb_cluster_sync_data_request        节点请求量聚合（covering；顶替 pod_count）
--   idx_kb_cluster_sync_data_task_batch     覆盖率护栏 / 批次对账（顶替 task_id）
--   kb_cluster_sync_data_k8s_name_IDX       全局搜索 LIKE 'x%'（range）+ CRD 打印列（ref）
--   idx_kb_cluster_sync_data_creation_time  ORDER BY k8s_creation_timestamp DESC LIMIT
--   kb_cluster_sync_data_health_value_IDX   异常过滤（644/202k = 0.3%，分布极偏，选择性真实高）
--
-- 为什么这是一次「秒级」变更：InnoDB 删二级索引是 in-place 元数据操作，不重建聚簇表。
--
-- 幂等性：MySQL 5.7 与 MariaDB 都不支持 `DROP INDEX IF EXISTS`，索引不存在时报
-- ER 1091（MySQL 5.7「check that column/key exists」/ MariaDB「check that it exists」），
-- 由 DdlService.isIdempotentSkip 白名单降级为 trace 日志、不中断启动
-- （与 upgrade/v4.3.2.0/kb_cluster_sync_data_drop_cluster_id_idx.sql 同一做法）。
-- 全新安装路径：install/1-create-tables.sql 已不再建 k8s_xxx_IDX（本变更同步修改），
-- 而 events_2_live / pod_count / task_id 由 v4.3.1.0 / v4.3.2.0 / v4.1.0.1 建立后
-- 在本脚本（列表最末）被删掉，两条路径最终收敛到同一 schema。

DROP INDEX idx_kb_cluster_sync_data_events_2_live ON kb_cluster_sync_data;

DROP INDEX kb_cluster_sync_data_k8s_xxx_IDX ON kb_cluster_sync_data;

DROP INDEX idx_kb_cluster_sync_data_pod_count ON kb_cluster_sync_data;

DROP INDEX idx_kb_cluster_sync_data_task_id ON kb_cluster_sync_data;

-- 回滚（逐条恢复被删索引；列序必须与删除前一致，取自 information_schema.statistics）：
--   CREATE INDEX idx_kb_cluster_sync_data_events_2_live ON kb_cluster_sync_data
--     (k8s_api_group, k8s_resource_name, cluster_id_and_k8s_namespace, k8s_owner_uid_1);
--   CREATE INDEX kb_cluster_sync_data_k8s_xxx_IDX ON kb_cluster_sync_data
--     (k8s_uid, k8s_api_version, k8s_kind);
--   CREATE INDEX idx_kb_cluster_sync_data_pod_count ON kb_cluster_sync_data
--     (cluster_id, k8s_api_group, k8s_resource_name, column_1);
--   CREATE INDEX idx_kb_cluster_sync_data_task_id ON kb_cluster_sync_data
--     (cluster_sync_task_id);