-- 本次变更把 agent 变更待审批 plan 从 Caffeine 内存态迁移到 DB 持久化（DB 为 SSOT）。
-- 新增 kb_mcp_change_plan（plan 主表）+ kb_mcp_change_plan_step（步骤表），
-- 支持 backend 重启后 plan/approvalToken 不丢失，以及 apply 崩溃恢复（PARTIAL_APPLIED / resume）。

CREATE TABLE IF NOT EXISTS kb_mcp_change_plan (
  id varchar(36) NOT NULL,
  user_id varchar(36) NOT NULL,
  agent_session_id varchar(64),
  client_name varchar(64),
  status varchar(32) NOT NULL,
  danger_level varchar(16),
  approval_token varchar(64),
  approver_user_id varchar(36),
  approved_at TIMESTAMP DEFAULT '1970-01-10 00:00:00',
  apply_started_at TIMESTAMP DEFAULT '1970-01-10 00:00:00',
  apply_finished_at TIMESTAMP DEFAULT '1970-01-10 00:00:00',
  current_step_id varchar(64),
  create_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  expires_at TIMESTAMP DEFAULT '1970-01-10 00:00:00',
  resource_version BIGINT DEFAULT 0,
  CONSTRAINT kb_mcp_change_plan_PK PRIMARY KEY (id),
  CONSTRAINT kb_mcp_change_plan_token_UN UNIQUE (approval_token)
);
CREATE INDEX kb_mcp_change_plan_user_status_IDX ON kb_mcp_change_plan (user_id, status);
CREATE INDEX kb_mcp_change_plan_expires_IDX ON kb_mcp_change_plan (expires_at);

CREATE TABLE IF NOT EXISTS kb_mcp_change_plan_step (
  id varchar(64) NOT NULL,
  plan_id varchar(36) NOT NULL,
  seq INT NOT NULL,
  tool_name varchar(64) NOT NULL,
  cluster_id varchar(36),
  namespace varchar(128),
  resource varchar(256),
  danger_level varchar(16),
  approved SMALLINT DEFAULT 1,
  status varchar(32) NOT NULL,
  args_json TEXT,
  dry_run_status_code INT,
  dry_run_resp_body TEXT,
  dry_run_unsupported SMALLINT DEFAULT 0,
  apply_status_code INT,
  apply_resp_body TEXT,
  error_message varchar(1024),
  dry_run_at TIMESTAMP,
  applied_at TIMESTAMP,
  create_time TIMESTAMP DEFAULT current_timestamp NOT NULL,
  CONSTRAINT kb_mcp_change_plan_step_PK PRIMARY KEY (id)
);
CREATE INDEX kb_mcp_change_plan_step_plan_IDX ON kb_mcp_change_plan_step (plan_id);