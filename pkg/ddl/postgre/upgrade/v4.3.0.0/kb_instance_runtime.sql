-- kb_instance_runtime（P1-1 修复）：多实例检测单槽位。
-- 幂等（CREATE TABLE IF NOT EXISTS）。
CREATE TABLE IF NOT EXISTS kb_instance_runtime (
  id varchar(36) NOT NULL,
  owner_id varchar(64) NOT NULL,
  owner_host varchar(256) NOT NULL,
  started_at TIMESTAMP DEFAULT current_timestamp NOT NULL,
  heartbeat_at TIMESTAMP DEFAULT current_timestamp NOT NULL,
  create_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  update_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  resource_version BIGINT DEFAULT 0,
  CONSTRAINT kb_instance_runtime_PK PRIMARY KEY (id)
);
