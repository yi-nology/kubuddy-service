-- MySQL/MariaDB 侧的空操作：kb_cluster_sync_data_deleted 的 k8s_creation_timestamp 索引本就存在。
--
-- 背景与理由见 postgre 侧同名脚本 kb_cluster_sync_data_creation_time_deleted.sql：
-- v4.1.0.2 在 PostgreSQL/openGauss 上因「索引名 schema 内全局唯一、与活表同名」而使
-- _deleted 的这条索引从未建成（与问题1 同源），需另起不冲突的名字补齐。
--
-- MySQL/MariaDB 的索引名按表作用域，同名可共存，v4.1.0.2 给 _deleted 建的 8 条索引全部建成，
-- 其中 idx_kb_cluster_sync_data_creation_time (k8s_creation_timestamp DESC) 已经就在位。
-- 若此处也 CREATE 一个 _deleted 后缀的新名字，只会在 MySQL 上多出一条完全重复的索引
-- （InnoDB 按表存索引，不会互相覆盖），纯属浪费写放大与空间。
--
-- 因此本文件只做说明，不产生任何 schema 变更；末尾的 SELECT 1 是为了让 DdlService
-- 按 ";" 切分后仍有一条可执行语句（executeSqlFile 会跳过空 chunk）。
-- script-list.yaml 是两个方言共用的，每个条目在两边的目录下都必须存在，故保留本占位文件。

SELECT 1;
