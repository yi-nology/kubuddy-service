-- P14：把「快照外残留清理」的 RV 界从 CAST 改成可走索引的数值列（PostgreSQL / openGauss 侧）
-- 背景、降级语义、为什么只回填活表、执行代价，全部见 mysql 侧同名脚本
-- （mysql/upgrade/v4.3.5.0/kb_cluster_sync_data_resource_version_num.sql），此处只列方言差异。
--
-- ── 与 MySQL 侧的方言差异 ──────────────────────────────────────────────────
--   · 加列：`ALTER TABLE ... ADD COLUMN`。**不写 IF NOT EXISTS** —— openGauss 5.0.1 在
--     sql_compatibility=PG 下不实现该语法（解析即报 syntax error at or near "NOT EXISTS"），
--     与 v4.3.4.0/kb_u_oidc_session_backchannel.sql 同一处理方式：重复执行报
--     `column "..." of relation "..." already exists`，含 "already exists" ⇒ 命中
--     DdlService 的幂等白名单。
--   · 回填：PG 没有 MySQL 的 REGEXP 写法，用 POSIX 正则操作符 `~`；类型转换用 `::bigint`。
--     MySQL 侧 `CAST('abc' AS DECIMAL)` 会静默变 0，PG 侧 `'abc'::bigint` 会直接抛错
--     （整条语句失败 → 启动失败），因此**必须先正则过滤**，不能靠 CAST 兜底。
--   · 索引：PG 索引名在 schema 内全局唯一，且原生支持 IF EXISTS / IF NOT EXISTS，
--     天然幂等，DROP 与 CREATE 天然可以分成两条独立语句。
--   · PG 11+ 的 ADD COLUMN（无默认值）只改元数据、不重写表；openGauss 同源行为。
--
-- ── 回填口径（与 mysql 侧逐字一致）──────────────────────────────────────────
--   只认 `^[0-9]{1,18}$`：18 位上限避开 BIGINT 上界（9223372036854775807，19 位）的溢出；
--   其余（空串 / 负数 / 字母 / 超长）一律留 NULL ⇒ 清理谓词里 `rv_num < ?` 恒为 UNKNOWN
--   ⇒ 保守保留，不当作幻影删。
--
-- ── 索引替换 ──────────────────────────────────────────────────────────────
--   旧的 idx_kb_cluster_sync_data_task_batch (cluster_sync_task_id, full_sync_batch_id)
--   是新索引 (…, k8s_resource_version_num) 的**严格前缀** ⇒ 删旧建新，二级索引总数不变。
--   键长：PG 的 btree 单键上限 2704 字节，本索引最大列宽 128 字符 ×4 字节 ≈ 512 字节量级，
--   远低于上限（PG 不把主键追加进二级索引，比 MySQL 更宽松）。

ALTER TABLE kb_cluster_sync_data
  ADD COLUMN k8s_resource_version_num BIGINT;

ALTER TABLE kb_cluster_sync_data_deleted
  ADD COLUMN k8s_resource_version_num BIGINT;

COMMENT ON COLUMN kb_cluster_sync_data.k8s_resource_version_num IS
  'RV 的数值副本（P14 清理谓词专用）；RV 非纯数字时为 NULL（保守保留，不当作幻影删）';

COMMENT ON COLUMN kb_cluster_sync_data_deleted.k8s_resource_version_num IS
  'RV 的数值副本（与活表同形，DELETED 事件搬运时保留）';

-- 回填活表存量行（WHERE 里的 IS NULL 让重复执行退化为空操作）
UPDATE kb_cluster_sync_data
   SET k8s_resource_version_num = CASE
         WHEN k8s_resource_version ~ '^[0-9]{1,18}$'
           THEN k8s_resource_version::bigint
         ELSE NULL
       END
 WHERE k8s_resource_version_num IS NULL
   AND k8s_resource_version IS NOT NULL;

-- 索引替换：先建新、再删旧（反过来会出现「清理谓词暂时没有可用索引」的窗口）。
CREATE INDEX IF NOT EXISTS idx_kb_cluster_sync_data_task_batch_rv
  ON kb_cluster_sync_data (cluster_sync_task_id, full_sync_batch_id, k8s_resource_version_num);

DROP INDEX IF EXISTS idx_kb_cluster_sync_data_task_batch;

-- 回滚（回滚后 P14 的清理护栏会退回全表扫描范围，需要同时回退 Java 侧谓词）：
--   CREATE INDEX IF NOT EXISTS idx_kb_cluster_sync_data_task_batch
--     ON kb_cluster_sync_data (cluster_sync_task_id, full_sync_batch_id);
--   DROP INDEX IF EXISTS idx_kb_cluster_sync_data_task_batch_rv;
--   ALTER TABLE kb_cluster_sync_data_deleted DROP COLUMN k8s_resource_version_num;
--   ALTER TABLE kb_cluster_sync_data DROP COLUMN k8s_resource_version_num;