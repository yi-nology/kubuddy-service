-- 添加健康程度字段到 kb_cluster_sync_data 表
ALTER TABLE `kb_cluster_sync_data` ADD COLUMN `health_value` TINYINT DEFAULT 0 COMMENT '健康程度（0：正常，1：异常）';

-- 添加健康程度字段到 kb_cluster_sync_data_deleted 表
ALTER TABLE `kb_cluster_sync_data_deleted` ADD COLUMN `health_value` TINYINT DEFAULT 0 COMMENT '健康程度（0：正常，1：异常）';

-- 为健康程度字段添加索引
CREATE INDEX `kb_cluster_sync_data_health_value_IDX` ON `kb_cluster_sync_data` (`health_value`) USING BTREE;
CREATE INDEX `kb_cluster_sync_data_deleted_health_value_IDX` ON `kb_cluster_sync_data_deleted` (`health_value`) USING BTREE;
