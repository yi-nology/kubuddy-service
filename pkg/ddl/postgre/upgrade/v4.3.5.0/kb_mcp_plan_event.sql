-- issue #696 P2：持久化事件日志 + 每用户游标（kb_mcp_plan_event / kb_mcp_event_cursor）
-- 说明与取舍见 mysql 侧同名脚本 kb_mcp_plan_event.sql。
--
-- PostgreSQL 侧差异：
--   - 主键用 BIGSERIAL（MySQL 是 BIGINT AUTO_INCREMENT）；
--   - payload 用 TEXT（MySQL 是 MEDIUMTEXT）；
--   - 建表与索引全部 IF NOT EXISTS（openGauss 在 sql_compatibility=PG 下兼容）。

CREATE TABLE IF NOT EXISTS kb_mcp_plan_event (
  id BIGSERIAL NOT NULL,
  event_id varchar(40) NOT NULL,
  user_id varchar(36) NOT NULL,
  plan_id varchar(36) NOT NULL,
  client_task_id varchar(64),
  plan_seq BIGINT DEFAULT 0,
  event varchar(32) NOT NULL,
  status varchar(32) NOT NULL,
  payload TEXT,
  create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
  CONSTRAINT kb_mcp_plan_event_PK PRIMARY KEY (id),
  CONSTRAINT kb_mcp_plan_event_event_UN UNIQUE (event_id)
);

CREATE INDEX IF NOT EXISTS kb_mcp_plan_event_user_IDX ON kb_mcp_plan_event (user_id, id);
CREATE INDEX IF NOT EXISTS kb_mcp_plan_event_user_task_IDX ON kb_mcp_plan_event (user_id, client_task_id, id);
CREATE INDEX IF NOT EXISTS kb_mcp_plan_event_create_time_IDX ON kb_mcp_plan_event (create_time);

CREATE TABLE IF NOT EXISTS kb_mcp_event_cursor (
  user_id varchar(36) NOT NULL,
  touched_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
  CONSTRAINT kb_mcp_event_cursor_PK PRIMARY KEY (user_id)
);
