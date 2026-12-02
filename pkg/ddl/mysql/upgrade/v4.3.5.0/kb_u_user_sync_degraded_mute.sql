-- kb_u_user 新增 sync_degraded_todo_muted_until 列（受限同步待办 · 用户级静音，批次 Q3 / P36）。
--
-- 为什么需要：受限同步是「持续存在的事实」，不静音就会每次登录都看到同一条待办。
-- 与 backup_reminder_muted_until（配置备份提醒）同一套机制，但**独立一列** ——
-- 复用同一列会让「知道了」互相影响（静音了配置备份，顺带把同步待办也静音）。
--
-- 兼容性：可空、无默认值 → 存量行不受影响（NULL = 从未静音）。
ALTER TABLE kb_u_user ADD COLUMN sync_degraded_todo_muted_until TIMESTAMP(3) NULL DEFAULT NULL;
