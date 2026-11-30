-- kb_instance_runtime（P1-1 修复）：多实例检测单槽位。
-- Caffeine 模式启动时 MultiInstanceDetector.claim() 会写入；行锁保证多实例并发启动
-- 只有首个 claim 成功。已存在环境（升级前 install/1-create-tables.sql 还未包含本表）
-- 通过本升级脚本创建，幂等（IF NOT EXISTS）。
CREATE TABLE
  IF NOT EXISTS `kb_instance_runtime` (
    id varchar(36) NOT NULL,
    owner_id varchar(64) NOT NULL,
    owner_host varchar(256) NOT NULL,
    started_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    heartbeat_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_instance_runtime_PK PRIMARY KEY (id)
  );
