-- 为 kb_cluster_sync_data 增加 Pod 资源请求量两列（PostgreSQL / openGauss 侧）
--
-- 用途与字段语义见 mysql 侧同名脚本 kb_cluster_sync_data_add_request.sql。
-- 本文件只写与 mysql 侧有差异的部分（语法）。
--
-- **不写 IF NOT EXISTS**：openGauss 5.0.1 在 sql_compatibility=PG 下不实现
-- `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`（实测解析即报
-- `syntax error at or near "NOT EXISTS"`），与本仓库已记录的 openGauss 方言缺口同源
-- （参见 cn.kuboard.config.DatabaseIdConfig 的 isOpenGauss 注释）。
-- 重复执行的幂等性由 DdlService 保证：重复 ADD COLUMN 报
-- `column "..." of relation "kb_cluster_sync_data" already exists`，
-- 该消息含 "already exists"，命中 DdlService.executeSqlFile 的「重复创建」吞异常分支。
-- 重复 CREATE INDEX 同样报 "already exists"，走同一分支。

ALTER TABLE kb_cluster_sync_data
  ADD COLUMN request_cpu_milli BIGINT;

ALTER TABLE kb_cluster_sync_data
  ADD COLUMN request_memory_byte BIGINT;

-- kb_cluster_sync_data_deleted 同步加两列（**必须加**）。
-- upgrade/v4.1.0.2 有语句
--     INSERT INTO kb_cluster_sync_data_deleted SELECT * FROM kb_cluster_sync_data
-- 属于**位置插入**：源表与目标表的列数必须相等、顺序必须一致。
-- 活表多出两列而 _deleted 没有时，该语句会在每次启动时报
-- `INSERT has more target columns than expressions`，DdlService 记 WARN 后继续，
-- 后果是已删除对象**静默漏存**（表现为「已删除对象」列表数据不全）。
-- ADD COLUMN 只能追加到末尾，而活表的两列同样在末尾（health_value 之后），
-- 因此两张表的列序天然对齐，无需重建表或改写 v4.1.0.2 的历史脚本。
ALTER TABLE kb_cluster_sync_data_deleted
  ADD COLUMN request_cpu_milli BIGINT;

ALTER TABLE kb_cluster_sync_data_deleted
  ADD COLUMN request_memory_byte BIGINT;

-- 聚合查询的覆盖索引：request-on-nodes 的 WHERE 等值前缀为
-- (cluster_id, k8s_api_group, k8s_resource_name)，聚合键为 column_1，
-- 被聚合的两列跟在后面即可由索引直接取数，无需回表读 k8s_object_content。
-- 索引名与 mysql 侧保持一致（PG 的索引名在 schema 内全局唯一，
-- 但 kb_cluster_sync_data_deleted 侧未建同名索引，不存在冲突）。
CREATE INDEX idx_kb_cluster_sync_data_request ON kb_cluster_sync_data (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    column_1,
    request_cpu_milli,
    request_memory_byte
);
