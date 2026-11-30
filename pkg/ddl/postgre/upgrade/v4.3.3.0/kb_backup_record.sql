-- kb_backup_record: 配置导出快照的记录表（配置备份提醒）。
-- 幂等（CREATE TABLE IF NOT EXISTS）。
-- 记录「上次配置备份时间」，供待办提醒与平台健康诊断共用。
CREATE TABLE IF NOT EXISTS kb_backup_record (
  id varchar(36) NOT NULL,
  export_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  user_id varchar(36) NULL,
  user_name varchar(120) NULL,
  sections varchar(1000) NULL,
  -- SMALLINT，不能用 TINYINT：PostgreSQL / openGauss 无 TINYINT，建表会失败（42704）
  include_sensitive SMALLINT DEFAULT 0,
  create_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  update_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  resource_version BIGINT DEFAULT 0,
  CONSTRAINT kb_backup_record_PK PRIMARY KEY (id)
);
CREATE INDEX IF NOT EXISTS kb_backup_record_export_time_IDX ON kb_backup_record (export_time);
