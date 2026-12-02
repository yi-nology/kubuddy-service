-- 批次 Q1 / P34：受限同步（降级）状态 + 实测证据（kb_cluster_sync_task）
--
-- 背景：`KuboardClusterSyncTaskStatusEnum` 只有 created / processing / failed / success 四个值，
-- 没有任何状态能表达「这条资源在本环境下不可能跑完」。极端场景（全量耗时 ≫ watch-cache 窗口）下
-- 全量 → 410 → 回放 → 对账 → 交回全量 → 再 410 形成闭环，每轮白烧 300~1,900s；用户只看到
-- 「同步中」且时间不断刷新，看不出这是死循环。本批次只做「识别 + 标记」（不改同步行为）：
-- 判定结论写进下列 4 列，供 Q2（停止无效重试）与 Q3（用户可见性）消费。
--
-- sync_degraded TINYINT DEFAULT 0
--   - 1 = 本资源处于受限同步（受限 = 保留最后一次成功快照，等待管理员处置）；
--   - 独立的标志位，**刻意不写进** full_sync_status / incremental_sync_status（那两个是轮次级
--     执行状态，混入资源级结论会让调度器的 if-else 状态机全部要改）；
--   - 只由 ClusterSyncTaskStateWriter#markDegraded / clearDegraded 定向写。
--
-- sync_degraded_since TIMESTAMP NULL
--   - 进入受限同步的时刻。
--
-- sync_degraded_reason VARCHAR(64) NULL
--   - 枚举：handoff_expired（事后判据）/ fullsync_eta_exceeded（事前判据）/ manual。
--
-- sync_degraded_evidence TEXT（MySQL 侧 MEDIUMTEXT）
--   - JSON 实测证据：fullSyncCount / cursorExpiredCount / longestStableMillis /
--     projectedMillis / cacheWindowMillis / objectCount 等，供界面直接展示数字。
--
-- 兼容性：四列都可空 / 有默认值 → 存量行不受影响（sync_degraded 为 NULL 视同 0）。
--
-- 幂等：重复 ADD COLUMN 报 ER 1060（Duplicate column name），在 DdlService.isIdempotentSkip
-- 白名单内。**不要**把这四列只写进 install 建表语句：存量库上建表语句因 IF NOT EXISTS 被整段
-- 跳过，新增列必须由本 upgrade 脚本补齐（install 侧仍需同步改，供全新库使用）。

ALTER TABLE `kb_cluster_sync_task`
  ADD COLUMN `sync_degraded` TINYINT DEFAULT 0;

ALTER TABLE `kb_cluster_sync_task`
  ADD COLUMN `sync_degraded_since` TIMESTAMP(3) NULL DEFAULT NULL;

ALTER TABLE `kb_cluster_sync_task`
  ADD COLUMN `sync_degraded_reason` varchar(64) DEFAULT NULL;

ALTER TABLE `kb_cluster_sync_task`
  ADD COLUMN `sync_degraded_evidence` MEDIUMTEXT;
