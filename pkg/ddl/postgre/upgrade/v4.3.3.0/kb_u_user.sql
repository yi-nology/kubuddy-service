-- kb_u_user 新增 backup_reminder_muted_until 列（配置备份提醒 · 用户级静音）。
-- 语义：管理员在「待办」里点「知道了」后，把该用户的提醒静音到「当前时间 + 提醒周期」，
-- 静音期内不再产出配置备份待办；静音到期后自动恢复提醒。
-- 幂等：重复执行报「重复添加列」，由 DdlService 的 BadSqlGrammarException 容错跳过。

ALTER TABLE kb_u_user ADD COLUMN backup_reminder_muted_until TIMESTAMP(3) NULL;
