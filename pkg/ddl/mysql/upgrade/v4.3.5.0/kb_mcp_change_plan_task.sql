-- issue #696 P2：plan 增加「任务 / 会话」归属（kb_mcp_change_plan）
--
-- 背景：`agent_session_id` 恒为 `mcp-{userId}`（McpAuthenticationFilter 的 stableSessionId），
-- 同一用户的所有客户端 / 对话共享同一个值，无法区分「同一用户的多个 Agent 会话」。
-- 要按对话隔离「看到哪些计划」「能否执行某个 token」，必须由调用方显式传 taskId。
--
-- 新增列：
--   client_task_id varchar(64)  —— 调用方提供的任务标识（[A-Za-z0-9._-]{1,64}）；NULL = 未声明
--   task_title     varchar(256) —— 给审批页看的任务名（可选）
--
-- 兼容性：两列均可空 → 历史 plan 不受影响（client_task_id IS NULL 不参与 task 绑定与 task 作用域）。
--
-- 索引 kb_mcp_change_plan_task_IDX (user_id, client_task_id, status)：
--   · 服务「按任务过滤 + 状态统计」（ChangePlanController 的 taskId 过滤）；
--   · 与既有 (user_id, status) 不构成前缀关系（client_task_id 在中间），两者都要保留；
--   · 该索引**不**写在 install/1-create-tables.sql 的独立 CREATE INDEX 里：存量库上建表语句
--     因 IF NOT EXISTS 被整段跳过，而独立 CREATE INDEX 仍会执行 → 此时列还不存在 →
--     "Key column 'client_task_id' doesn't exist"（Error 1070，不在 DdlService 幂等白名单）。
--
-- 幂等：重复 ADD COLUMN 报 ER 1060（Duplicate column name）、重复 CREATE INDEX 报
-- ER 1061（Duplicate key name），两者都在 DdlService.isIdempotentSkip 白名单内。

ALTER TABLE `kb_mcp_change_plan` ADD COLUMN `client_task_id` varchar(64) DEFAULT NULL;

ALTER TABLE `kb_mcp_change_plan` ADD COLUMN `task_title` varchar(256) DEFAULT NULL;

CREATE INDEX kb_mcp_change_plan_task_IDX ON kb_mcp_change_plan (user_id, client_task_id, status);
