-- ISSUE-25：列表排序补唯一 tiebreaker（id）后，排序键 + tiebreaker 需要同进索引。
--
-- 背景：变更计划 / 审计列表原先只按时间排序，同值行的相对次序未定义 ⇒ 平台侧
-- 增量同步在并发写入下会漏记录 / 重复记录。补上主键 id（唯一）后列表是**全序**，
-- 平台侧按「水位 + id 去重」协议即可做到不漏不重（语义声明见 README §8）。
--
-- 索引：
--   kb_mcp_change_plan
--     · (user_id, create_time, id)          —— listPlans 不带 status 过滤
--     · (user_id, status, create_time, id)  —— listPlans 带 status 过滤
--   kb_cluster_sync_task_log
--     · (cluster_sync_task_id, create_time, id) —— listSyncTaskLogs
--
-- 幂等：CREATE INDEX 重复名报 1061（MySQL）/ 42P07（PG）⇒ 两者都在 DdlService
-- 的幂等白名单内 ⇒ 重复执行安全（每次启动都会全量跑一遍脚本）。
--
-- ⚠ 历史版本目录不可改 ⇒ 脚本落在 CURRENT 目录（见 pkg/ddl/AGENTS.md）。

CREATE INDEX kb_mcp_change_plan_user_ctime_id_IDX
  ON kb_mcp_change_plan (user_id, create_time, id);

CREATE INDEX kb_mcp_change_plan_user_status_ctime_id_IDX
  ON kb_mcp_change_plan (user_id, status, create_time, id);

CREATE INDEX kb_cluster_sync_task_log_task_ctime_id_IDX
  ON kb_cluster_sync_task_log (cluster_sync_task_id, create_time, id);
