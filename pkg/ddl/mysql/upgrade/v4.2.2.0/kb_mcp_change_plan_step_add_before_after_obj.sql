-- 为 kb_mcp_change_plan_step 增加 before_obj_json / after_obj_json 列，
-- 在 apply 前后直连 apiserver 捕获资源快照（执行前 / 执行后），
-- 供「AI 变更审批」详情抽屉做多版本 YAML 对比（执行前 / 期望 / 执行后 / 当前最新）。
-- 注意：v4.2.2.0 尚未发布，与首次引入 change-plan 的 DDL 一起发布；这里用 ALTER TABLE
-- 兼容已运行的 dev 环境。

ALTER TABLE `kb_mcp_change_plan_step`
  ADD COLUMN `before_obj_json` MEDIUMTEXT NULL AFTER `args_json`,
  ADD COLUMN `after_obj_json` MEDIUMTEXT NULL AFTER `before_obj_json`;
