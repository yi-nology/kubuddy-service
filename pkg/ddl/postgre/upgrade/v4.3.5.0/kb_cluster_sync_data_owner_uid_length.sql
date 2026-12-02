-- 放宽缓存表的「事件引用标识」列：k8s_owner_uid_1 36 → 253（issue #695）
-- 说明与取舍见 mysql 侧同名脚本 kb_cluster_sync_data_owner_uid_length.sql。
--
-- PostgreSQL 侧差异：
--   - 用 ALTER COLUMN ... TYPE 而非 MySQL 的 MODIFY COLUMN；
--   - ALTER COLUMN ... TYPE 只改类型，不动 NOT NULL 约束与默认值（本列本来就可空）；
--   - varchar 仅放大长度上限时 PG **不重写表**（9.2+），因此本脚本执行代价远低于 MySQL 侧；
--   - openGauss 在 sql_compatibility=PG 下兼容该语法。

ALTER TABLE kb_cluster_sync_data ALTER COLUMN k8s_owner_uid_1 TYPE varchar(253);

ALTER TABLE kb_cluster_sync_data_deleted ALTER COLUMN k8s_owner_uid_1 TYPE varchar(253);