-- 放宽缓存表的「对象名」类定长列：k8s_name 128 → 253，column_1 128 → 253
-- 说明与取舍见 mysql 侧同名脚本 kb_cluster_sync_data_k8s_name_length.sql。
--
-- PostgreSQL 侧差异：
--   - 用 ALTER COLUMN ... TYPE 而非 MySQL 的 MODIFY COLUMN；
--   - ALTER COLUMN ... TYPE 只改类型，不动 NOT NULL 约束与默认值，无需重复声明；
--   - 类型未变时 PG 不会重写表（tab->rewrite 为空），故每次启动重放全量脚本不会重建表。
--
-- openGauss 在 sql_compatibility=PG 下兼容该语法。

ALTER TABLE kb_cluster_sync_data ALTER COLUMN k8s_name TYPE varchar(253);

ALTER TABLE kb_cluster_sync_data ALTER COLUMN column_1 TYPE varchar(253);

ALTER TABLE kb_cluster_sync_data_deleted ALTER COLUMN k8s_name TYPE varchar(253);

ALTER TABLE kb_cluster_sync_data_deleted ALTER COLUMN column_1 TYPE varchar(253);
