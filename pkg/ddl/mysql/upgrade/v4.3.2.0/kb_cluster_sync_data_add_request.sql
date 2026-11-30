-- 为 kb_cluster_sync_data 增加 Pod 资源请求量两列（MySQL/MariaDB 侧）
--
-- 用途：节点列表页「按角色分池 + CPU/内存请求量统计」的数据源。
--       端点 GET /api/cluster.kuboard.cn/v4/cluster-cache/request-on-nodes 按
--       column_1(spec.nodeName) 做 GROUP BY SUM 两列即可，无需拉取 k8s_object_content。
--
-- 为什么落成可查询列而不是在 SQL 里 JSON 聚合：
--   1) K8s 资源数量（"100m" / "512Mi" / "2"）必须由 Java 侧按 quantity 语义解析，
--      SQL 无法统一处理 MySQL / MariaDB / PostgreSQL / openGauss 四种方言的 JSON 数组展开；
--   2) column_1/2/3 对 pods 已被占用（nodeName / podIP / 状态分桶），
--      复用会破坏工作负载详情页的「按 IP 过滤」「按状态筛选」；
--   3) 与既有约定一致：SyncTaskFullSyncResource 已用同样手法把 spec.nodeName 落 column_1，
--      注释写明「该过滤必须落到 DB 的可查询列上，否则只能过滤已加载的那一页」。
--
-- 语义（由 cn.kuboard.cluster.task.PodRequestCalculator 计算，仅对 pods 填充）：
--   request_cpu_milli    —— 容器 requests.cpu 之和 + initContainers 取 max + overhead
--   request_memory_byte  —— 容器 requests.memory 之和 + initContainers 取 max + overhead
--   终态（Failed / Succeeded）的 Pod 不计入（调度器已释放其配额）。
--
-- 存量行两列为 NULL：需等该集群 pods 走完一轮全量同步才会回填，属于可接受的渐进收敛；
-- 前端对 NULL 按 0 处理，不会报错。
--
-- 列类型用 BIGINT：CPU 以毫核（milli）计、内存以字节计，单节点内存字节数求和即达 1e10 级别，
-- INT 的 21 亿上限会溢出。
--
-- **为什么不写进 install/1-create-tables.sql**：upgrade/v4.1.0.2 按位置执行
-- `INSERT INTO kb_cluster_sync_data_deleted SELECT * FROM kb_cluster_sync_data`，
-- 全新安装时若活表已含两列而 _deleted 尚未创建，就会报列数不匹配并被 DdlService
-- 吞成 WARN，已删除对象静默漏存。故两列一律只在升级脚本里加——本脚本在
-- script-list.yaml 中位于 v4.1.0.2 之后，新装与存量两条路径最终收敛到同一 schema。
-- 这与本仓库既有做法一致（health_value / delete_time 也都只出现在升级脚本里）。
--
-- 幂等：本仓库的 DdlService 会吞掉「重复创建」的报错（见 postgre 侧
-- kb_cluster_sync_data_creation_time_deleted.sql 的背景说明），故沿用既有脚本的写法，
-- 不使用 ADD COLUMN IF NOT EXISTS —— MySQL 5.7 不支持该语法，而本项目支持 MySQL 5.7+。

ALTER TABLE `kb_cluster_sync_data`
  ADD COLUMN `request_cpu_milli` BIGINT NULL COMMENT 'Pod 资源请求量：CPU 毫核之和（含 initContainers 取 max 与 overhead）';

ALTER TABLE `kb_cluster_sync_data`
  ADD COLUMN `request_memory_byte` BIGINT NULL COMMENT 'Pod 资源请求量：内存字节之和（含 initContainers 取 max 与 overhead）';

-- kb_cluster_sync_data_deleted 同步加两列（**必须加**）。
-- upgrade/v4.1.0.2 有语句
--     INSERT INTO kb_cluster_sync_data_deleted SELECT * FROM kb_cluster_sync_data
-- 属于位置插入：源表与目标表的列数必须相等、顺序必须一致。
-- 活表多出两列而 _deleted 没有时，该语句在 MySQL 上报
-- `Column count doesn't match value count at row 1`，DdlService 记 WARN 后继续，
-- 后果是已删除对象静默漏存。
-- ADD COLUMN 在 MySQL 上可用 AFTER 精确插入到指定位置；这里两列都追加到末尾
-- （与 PostgreSQL 侧保持一致），因为 v4.1.0.3 给 _deleted 追加 health_value 时
-- 也落在末尾，两张表的列序天然对齐。
ALTER TABLE `kb_cluster_sync_data_deleted`
  ADD COLUMN `request_cpu_milli` BIGINT NULL COMMENT 'Pod 资源请求量：CPU 毫核之和（含 initContainers 取 max 与 overhead）';

ALTER TABLE `kb_cluster_sync_data_deleted`
  ADD COLUMN `request_memory_byte` BIGINT NULL COMMENT 'Pod 资源请求量：内存字节之和（含 initContainers 取 max 与 overhead）';

-- 聚合查询的覆盖索引：request-on-nodes 的 WHERE 等值前缀为
-- (cluster_id, k8s_api_group, k8s_resource_name)，聚合键为 column_1，
-- 被聚合的两列跟在后面即可由索引直接取数，无需回表读 MEDIUMTEXT。
-- 与既有的 idx_kb_cluster_sync_data_list_order 前缀重叠但列不同，独立命名。
CREATE INDEX idx_kb_cluster_sync_data_request ON kb_cluster_sync_data (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    column_1,
    request_cpu_milli,
    request_memory_byte
);
