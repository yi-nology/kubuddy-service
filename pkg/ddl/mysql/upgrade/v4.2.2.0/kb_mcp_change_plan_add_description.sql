-- 为 kb_mcp_change_plan / kb_mcp_change_plan_step 增加 description 列，
-- 用于承载 plan 级 / step 级操作目的描述（agent-mutation-approval 显式生命周期）。
-- 注意：v4.2.2.0 尚未发布，与首次引入 change-plan 的 DDL 一起发布；这里用 ALTER TABLE
-- 兼容已运行的 dev 环境。

ALTER TABLE `kb_mcp_change_plan` ADD COLUMN `description` varchar(512) NOT NULL DEFAULT '' AFTER `client_name`;
ALTER TABLE `kb_mcp_change_plan_step` ADD COLUMN `description` varchar(512) NOT NULL DEFAULT '' AFTER `tool_name`;
