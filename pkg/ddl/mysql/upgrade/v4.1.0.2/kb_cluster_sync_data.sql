
CREATE TABLE `kb_cluster_sync_data_deleted` (
  `id` varchar(64) NOT NULL,
  `cluster_id` varchar(36) NOT NULL,
  `cluster_sync_task_id` varchar(128) NOT NULL,
  `full_sync_batch_id` varchar(36) DEFAULT NULL,
  `k8s_uid` varchar(36) NOT NULL,
  `k8s_api_group` varchar(128) NOT NULL,
  `k8s_api_version` varchar(512) NOT NULL,
  `k8s_kind` varchar(128) NOT NULL,
  `k8s_resource_name` varchar(128) NOT NULL,
  `k8s_namespace` varchar(128) DEFAULT NULL,
  `cluster_id_and_k8s_namespace` varchar(128) NOT NULL,
  `k8s_name` varchar(128) NOT NULL,
  `k8s_resource_version` varchar(48) DEFAULT NULL,
  `k8s_owner_uid_1` varchar(36) DEFAULT NULL,
  `k8s_owner_uid_2` varchar(36) DEFAULT NULL,
  `k8s_owner_uid_3` varchar(36) DEFAULT NULL,
  `k8s_object_content` MEDIUMTEXT DEFAULT NULL,
  `k8s_creation_timestamp` timestamp(3) NULL DEFAULT NULL,
  `column_1` varchar(128) DEFAULT NULL,
  `column_2` varchar(128) DEFAULT NULL,
  `column_3` varchar(128) DEFAULT NULL,
  `create_time` timestamp(3) NOT NULL DEFAULT current_timestamp(3),
  `delete_time` timestamp(3) NULL DEFAULT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `kb_cluster_sync_data_k8s_uid_UN` (`k8s_uid`,`cluster_id`),
  KEY `kb_cluster_sync_data_cluster_id_IDX` (`cluster_id`) USING HASH,
  KEY `kb_cluster_sync_data_k8s_xxx_IDX` (`k8s_uid`,`k8s_api_version`,`k8s_kind`) USING HASH,
  KEY `kb_cluster_sync_data_k8s_name_IDX` (`k8s_name`) USING BTREE,
  KEY `idx_kb_cluster_sync_data_creation_time` (`k8s_creation_timestamp` DESC),
  KEY `idx_kb_cluster_sync_data_task_id` (`cluster_sync_task_id`),
  KEY `idx_kb_cluster_sync_data_namespace` (`cluster_id_and_k8s_namespace`),
  KEY `idx_kb_cluster_sync_data_events_2` (`k8s_api_group`,`k8s_resource_name`,`cluster_id_and_k8s_namespace`,`k8s_owner_uid_1`),
  KEY `idx_kb_cluster_sync_data_delete_time` (`delete_time`)
);


CREATE INDEX idx_kb_cluster_sync_data_events_2 ON kb_cluster_sync_data (
    k8s_api_group, 
    k8s_resource_name, 
    cluster_id_and_k8s_namespace, 
    k8s_owner_uid_1
);

-- MySQL 5.7 不支持 `DROP INDEX IF EXISTS`（MariaDB 支持）。
--
-- 历史实现用 `DELIMITER ;;` + `CREATE PROCEDURE` 规避，但 `DdlService` 是按 ';' 朴素切分
-- 语句再逐条 execute 的 —— 存储过程体被切碎，实测每次启动都会得到：
--   ER 1064 / ER 1327 Undeclared variable / ER 1305 PROCEDURE ... does not exist
-- 也就是说这个存储过程**从未创建成功**，`CALL` 恒失败，两条 DROP INDEX 从未真正执行。
--
-- 改为直接 DROP INDEX：索引不存在时报 ER 1091
-- （`Can't DROP 'x'; check that column/key exists`），该措辞在 DdlService 的幂等白名单内，
-- 重复执行无副作用。语义与原先的存储过程完全一致，且不依赖任何脚本解析特性。
DROP INDEX idx_kb_cluster_sync_data_events ON kb_cluster_sync_data;
DROP INDEX kb_cluster_sync_data_k8s_uid_IDX ON kb_cluster_sync_data;

insert into kb_cluster_sync_data_deleted select * from kb_cluster_sync_data where delete_time is not null;
delete from kb_cluster_sync_data where delete_time is not null;

