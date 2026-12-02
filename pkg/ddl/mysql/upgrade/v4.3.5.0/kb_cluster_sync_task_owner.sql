-- 批次 M / P27：增量 watch 归属 + 续播计数（kb_cluster_sync_task）
--
-- 背景：任务行只记录「何时有过心跳」，不记录「谁持有 watch」。多副本下新 leader 无法区分
-- 「孤儿行」与「别的实例正在服务的行」，只能靠 10 分钟「双冻结」（iend 与心跳都超阈值）
-- 的保守超时来猜 —— 崩溃切换要等 ~22 分钟才恢复新鲜度（10min 兜底 + 必然 410 回放）。
--
-- incremental_sync_owner varchar(128)
--   - 当前 watch 持有者的 instanceId（SchedulerLeaderLease 的 instanceId）；
--   - 由 watch 活性心跳（30s）刷新；轮换交接（写 created）时清空；
--   - 新 leader 拿到租约后据此精确识别「owner 已下线」的行并立即接管。
--
-- incremental_resume_attempts INT DEFAULT 0
--   - 本卡死周期内已续播次数（批次 K / P21-L5 的计数）；
--   - 原先是进程内 map（INCREMENTAL_RESUME_STATES），HA 下各实例各算一份 → 迁到 DB 保持一致；
--   - 进度恢复后清零（判据见 SyncTaskScheduler#resumeProgressObserved）。
--
-- 兼容性：两列都有默认值 / 可空 → 存量行不受影响（owner 为 NULL = 无持有者）。
--
-- 幂等：重复 ADD COLUMN 报 ER 1060（Duplicate column name），在 DdlService.isIdempotentSkip
-- 白名单内。**不要**把这两列只写进 install 建表语句：存量库上建表语句因 IF NOT EXISTS 被整段
-- 跳过，新增列必须由本 upgrade 脚本补齐（install 侧仍需同步改，供全新库使用）。

ALTER TABLE `kb_cluster_sync_task`
  ADD COLUMN `incremental_sync_owner` varchar(128) DEFAULT NULL;

ALTER TABLE `kb_cluster_sync_task`
  ADD COLUMN `incremental_resume_attempts` INT DEFAULT 0;
