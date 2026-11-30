-- kb_backup_record: 配置导出快照的记录表（配置备份提醒）。
-- 已存在环境（升级前 install/1-create-tables.sql 还未包含本表）通过本升级脚本创建，幂等（IF NOT EXISTS）。
-- 记录「上次配置备份时间」，供待办提醒与平台健康诊断共用。
CREATE TABLE
  IF NOT EXISTS `kb_backup_record` (
    id varchar(36) NOT NULL,
    export_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    user_id varchar(36) NULL,
    user_name varchar(120) NULL,
    sections varchar(1000) NULL,
    include_sensitive TINYINT DEFAULT 0,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_backup_record_PK PRIMARY KEY (id)
  );
CREATE INDEX kb_backup_record_export_time_IDX ON kb_backup_record (export_time);
