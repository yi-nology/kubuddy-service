-- 批次 M / P27：增量 watch 归属 + 续播计数（kb_cluster_sync_task）
-- 说明与取舍见 mysql 侧同名脚本。
--
-- PostgreSQL / openGauss 侧注意：
--   - **不要**写 ALTER TABLE ... ADD COLUMN IF NOT EXISTS：openGauss 5.0.1（sql_compatibility=PG）
--     不认这个语法，直接报 42601 syntax error at or near "NOT EXISTS"（2026-11-07 实测）；
--   - 改成裸 ADD COLUMN，重复执行时靠 DdlService.isIdempotentSkip 的「already exists」白名单兜底；
--   - varchar / int 加列不重写表（只改 catalog），执行代价可忽略。
--
-- 背景（P27）：任务行只记录「何时有过心跳」，不记录「谁持有 watch」。多副本下新 leader 无法
-- 区分「孤儿行」与「别的实例正在服务的行」，只能靠 10 分钟「双冻结」（iend 与心跳都超阈值）
-- 的保守超时来猜 —— 崩溃切换要等 ~22 分钟才恢复新鲜度（10min 兜底 + 必然 410 回放）。
--
-- incremental_sync_owner varchar(128)
--   - 当前 watch 持有者的 instanceId（SchedulerLeaderLease 的 instanceId）；
--   - 由 watch 活性心跳（30s）刷新；轮换交接（写 created）时清空；
--   - 新 leader 拿到租约后据此精确识别「owner 已下线」的行并立即接管。
--
-- incremental_resume_attempts INT DEFAULT 0
--   - 本卡死周期内已续播次数（批次 K / P21-L5 的计数）；
--   - 原先是进程内 map，HA 下各实例各算一份 → 迁到 DB 保持一致；
--   - 进度恢复后清零（判据见 SyncTaskScheduler#resumeProgressObserved）。

ALTER TABLE kb_cluster_sync_task ADD COLUMN incremental_sync_owner varchar(128);

ALTER TABLE kb_cluster_sync_task ADD COLUMN incremental_resume_attempts INT DEFAULT 0;
