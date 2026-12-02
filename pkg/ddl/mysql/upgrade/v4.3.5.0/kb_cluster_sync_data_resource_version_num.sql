-- P14：把「快照外残留清理」的 RV 界从 CAST 改成可走索引的数值列（MySQL / MariaDB 侧）
--
-- ── 问题（docs/sync/known-issues.md P14 / measured-results.md §15.6）────────────
-- 全量同步的残留清理（SyncTaskFullSyncResource#deleteStaleRows）先做一次计数护栏、再删：
--   SELECT COUNT(*) / DELETE FROM kb_cluster_sync_data
--    WHERE cluster_sync_task_id = ?
--      AND ( full_sync_batch_id IS NOT NULL AND full_sync_batch_id <> ?
--         OR (full_sync_batch_id IS NULL
--             AND CAST(k8s_resource_version AS DECIMAL(20,0)) < ?) );
-- 第二个分支对列做函数运算 ⇒ 无论表上有多少索引，MySQL 都无法用它做范围访问；
-- 优化器综合两分支后直接选全表扫描：EXPLAIN `type=ALL / key=NULL / rows≈202,065`。
-- 实测（2026-11-03，186k 行 / data 1.47GB / index 310MB / buffer pool 128MB）：
--   单条 COUNT 在 I/O 争用下跑到 1,891s 仍未返回，且并发堆叠了 3 条相同查询，
--   把整库写入压到 ~20 行/s，直接导致 deployments / events 两轮全量都跑不完。
--
-- ── 修法（与本脚本的四件事一一对应）──────────────────────────────────────────
-- 1) 加数值列 k8s_resource_version_num BIGINT：由 Java 侧与原始 RV 串**同批双写**
--    （全量 buildDataEntity / 增量 processEvent / 对账 / DELETED 搬运，见
--    ClusterSyncDataEntity#k8sResourceVersionNum）。原始串 k8s_resource_version 保持不变
--    （它是字符串游标，增量同步的比较与上报仍用它）。
-- 2) 回填活表存量行：一次性把原始串里**纯数字**的值算成数值。
-- 3) 把清理用的复合索引从 (task_id, batch_id) 扩成 (task_id, batch_id, rv_num) ——
--    不是「再加一条」，而是**替换**：旧的 idx_kb_cluster_sync_data_task_batch 是它的
--    严格前缀（ddl/AGENTS.md §6 的查重约束），留着纯属冗余。二级索引总数仍是 8 条。
-- 4) Java 侧护栏的候选行统计改为「有界采样」（LIMIT allowed+1），不再精确 COUNT
--    （见 SyncTaskFullSyncResource#selectStaleCandidatesUpTo）。
--
-- ── 非数字 RV 的降级语义（刻意如此，别改）─────────────────────────────────────
--   · 写入侧：Java 用 Long.parseLong，解析失败 / 为空 / 溢出（>19 位）⇒ rv_num = NULL；
--   · 回填侧：本脚本只认 `^[0-9]{1,18}$`（18 位，避开 BIGINT 上界 9.22e18 的溢出），
--     其余一律留 NULL；
--   · 读取侧：清理谓词是 `k8s_resource_version_num < ?`，SQL 里 NULL 参与比较恒为
--     UNKNOWN ⇒ 这些行**不会被当作幻影删掉**（保守保留）。
--     这与 SyncStaleRowsCleanupIT 既有用例「RV 未知 → 保留」完全一致；
--     代价是极少数无法判定的行可能滞留，远好于「判定不了就删」。
--   · K8s 的 RV 在标准 apiserver 上恒为 etcd 修订号（纯数字），该分支只是防御
--     「聚合 / 自定义后端返回非数字 RV」的场景。
--
-- ── 只回填活表，不回填 _deleted（刻意的）──────────────────────────────────────
--   活表是唯一需要 rv_num 的地方（清理谓词）。_deleted 上的同名列只是「两张表同形」
--   + DELETED 事件搬运时保留原始信息，没有任何查询读它 —— 而它的回填成本与表大小线性
--   相关（本机 13 万行实测 **1,465s**，活表 18.6 万行 522s）。
--   升级窗口越长，HA 下后到副本等 DDL 锁（默认 300s）超时 CrashLoop 的风险越大，
--   因此这里**只回填活表**：_deleted 的存量行 rv_num 保持 NULL（本变更之后新写入的行
--   由 BeanUtils.copyProperties 自动带上数值，见两处 DELETED 分支）。
--
-- ── 索引替换与键长核算（utf8mb4，InnoDB 上限 3072 字节，含追加的聚簇主键 id）────
--   cluster_sync_task_id varchar(128) = 512 + 2
--   full_sync_batch_id    varchar(36) = 144 + 2
--   k8s_resource_version_num BIGINT   =  8
--   id                    varchar(64) = 256 + 2
--   ≈ 926 字节，远低于上限。
--
-- ── 幂等性 ────────────────────────────────────────────────────────────────
--   · ADD COLUMN 重复执行报 ER 1060「Duplicate column name」，DdlService.isIdempotentSkip
--     白名单命中 → 降级为 trace，不中断启动（与 v4.3.2.0 add_request 同款做法）；
--   · 回填 UPDATE 带 `WHERE k8s_resource_version_num IS NULL`，重复执行是空操作；
--   · DROP / ADD INDEX 各自幂等：重复执行分别报 ER 1091「check that column/key exists」/
--     ER 1061「Duplicate key name」，都在白名单内。**刻意拆成两条**（而不是一条原子
--     `ALTER TABLE ... DROP INDEX ..., ADD INDEX ...`）：万一中间被中断，下次启动
--     「DROP 跳过 + ADD 补建」能自愈；合成一条则会整条失败、永远补不上新索引。
--
-- ── 全新安装路径 ──────────────────────────────────────────────────────────
--   两列刻意**不写进** install/1-create-tables.sql（与 health_value / delete_time /
--   request_* 一致：新列只由升级脚本添加，新装与存量最终收敛到同一 schema）。
--   索引替换在 install 路径上同样走本脚本（先由 v4.3.4.0 建 task_batch，再由本脚本替换）。
--
-- ── 执行代价（一次性）─────────────────────────────────────────────────────
--   本机（22.9 MB/s 慢盘、buffer pool 128MB）实测：ADD COLUMN ×2 + 回填活表 18.6 万行
--   = **522s**，索引重建 ≈ 3 分钟，全脚本 **2,545s**（其中 1,465s 是本轮已去掉的
--   _deleted 回填）。真实环境的代价与表大小、磁盘随机 I/O 成正比，见
--   docs/sync/measured-results.md §16.2。

ALTER TABLE `kb_cluster_sync_data`
  ADD COLUMN `k8s_resource_version_num` BIGINT NULL
  COMMENT 'RV 的数值副本（P14 清理谓词专用）；RV 非纯数字时为 NULL（保守保留，不当作幻影删）';

ALTER TABLE `kb_cluster_sync_data_deleted`
  ADD COLUMN `k8s_resource_version_num` BIGINT NULL
  COMMENT 'RV 的数值副本（与活表同形，DELETED 事件搬运时保留）';

-- 回填活表存量行（只回填纯数字 RV；18 位上限避开 BIGINT 溢出）。
-- WHERE 里的 IS NULL 让重复执行退化为空操作。
UPDATE `kb_cluster_sync_data`
   SET `k8s_resource_version_num` = CASE
         WHEN `k8s_resource_version` REGEXP '^[0-9]{1,18}$'
           THEN CAST(`k8s_resource_version` AS DECIMAL(20,0))
         ELSE NULL
       END
 WHERE `k8s_resource_version_num` IS NULL
   AND `k8s_resource_version` IS NOT NULL;

-- 索引替换：旧 task_batch 是新索引的严格前缀 ⇒ 删旧建新，二级索引总数仍为 8 条。
DROP INDEX `idx_kb_cluster_sync_data_task_batch` ON `kb_cluster_sync_data`;

CREATE INDEX `idx_kb_cluster_sync_data_task_batch_rv`
  ON `kb_cluster_sync_data`
    (`cluster_sync_task_id`, `full_sync_batch_id`, `k8s_resource_version_num`);

-- 回滚（逐条执行；回滚后 P14 的清理护栏会退回全表扫描范围，需要同时回退 Java 侧谓词）：
--   CREATE INDEX `idx_kb_cluster_sync_data_task_batch`
--     ON `kb_cluster_sync_data` (`cluster_sync_task_id`, `full_sync_batch_id`);
--   DROP INDEX `idx_kb_cluster_sync_data_task_batch_rv` ON `kb_cluster_sync_data`;
--   ALTER TABLE `kb_cluster_sync_data_deleted` DROP COLUMN `k8s_resource_version_num`;
--   ALTER TABLE `kb_cluster_sync_data` DROP COLUMN `k8s_resource_version_num`;