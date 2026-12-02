-- 放宽缓存表的「对象名」类定长列：k8s_name 128 → 253，column_1 128 → 253
--
-- 背景（issue：导入大集群时 RoleBinding 名称超过 128 字符导致导入卡住）：
--   kb_cluster_sync_data.k8s_name 原本是 varchar(128)，而 Kubernetes 的对象名
--   允许到 253 字符（DNS Subdomain 上限；RBAC 的 Role/RoleBinding/ClusterRoleBinding
--   走 Path Segment 校验，apiserver 侧甚至不设长度上限，只禁 "." / ".." / "/" / "%"）。
--   真实集群里存在 >128 字符的 RoleBinding 名（如 Helm/ArgoCD 拼接的长前缀）。
--
-- 故障链：
--   1. 全量同步把 metadata.name 写入 k8s_name（SyncTaskFullSyncResource#buildDataEntity）；
--   2. 批量 REPLACE INTO 命中 "Data too long for column 'k8s_name'"（ER 1406）
--      → 整批 100 行回滚；
--   3. 同步任务失败 → SyncTaskScheduler 按退避无限重试 → 集群导入状态在
--      failed / importing 之间反复，表现为「导入卡住」。
--
-- 253 = Kubernetes 官方文档给出的对象名上限（Object Names and IDs → DNS Subdomain
-- Names: "contain no more than 253 characters"），覆盖所有按 DNS Subdomain 校验的资源，
-- 也覆盖 RBAC 的实际取值范围。
--
-- column_1 同步放宽的理由：pods 场景下 column_1 存的是 spec.nodeName（节点名同样是
-- 253 字符上限），events 场景存 type、CRD 场景存 spec.scope（都很短），放宽对它们无影响。
--
-- 两张表都要改：kb_cluster_sync_data_deleted 不是由 install 脚本建的（由已冻结的
-- upgrade/v4.1.0.2 脚本创建，列宽仍是 128），只能在这里 ALTER。
--
-- 幂等性：MODIFY COLUMN 重复执行结果一致，MySQL 在列定义未变时不会重建表 / 索引，
-- 因此每次启动重放全量脚本（cn.kuboard.ddl.DdlService 的既定行为）不会带来额外开销。
--
-- 索引键长核算（utf8mb4，InnoDB 上限 3072 字节，含追加的聚簇主键 id varchar(64)）：
--   idx_kb_cluster_sync_data_list_order(cluster_id, k8s_api_group, k8s_resource_name,
--     k8s_namespace, k8s_name, health_value) = 144+512+512+512+1012+4 + 256 = 2952
--   idx_kb_cluster_sync_data_pod_count(cluster_id, k8s_api_group, k8s_resource_name,
--     column_1) = 144+512+512+1012 + 256 = 2436
--   kb_cluster_sync_data_k8s_name_IDX(k8s_name) = 1012 + 256 = 1268
-- 均在 3072 以内；DdlSchemaCompletenessTest 在 MySQL 5.7（最老的支持版本）上实测校验，
-- 超限会直接报 ER 1071 阻断启动。

ALTER TABLE `kb_cluster_sync_data` MODIFY COLUMN `k8s_name` varchar(253) NOT NULL;

ALTER TABLE `kb_cluster_sync_data` MODIFY COLUMN `column_1` varchar(253) DEFAULT NULL;

ALTER TABLE `kb_cluster_sync_data_deleted` MODIFY COLUMN `k8s_name` varchar(253) NOT NULL;

ALTER TABLE `kb_cluster_sync_data_deleted` MODIFY COLUMN `column_1` varchar(253) DEFAULT NULL;
