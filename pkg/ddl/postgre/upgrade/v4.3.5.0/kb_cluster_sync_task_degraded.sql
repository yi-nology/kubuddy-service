-- 批次 Q1 / P34：受限同步（降级）状态 + 实测证据（kb_cluster_sync_task）
-- 语义说明见 mysql 侧同名脚本。
--
-- PostgreSQL / openGauss 侧注意（与 kb_cluster_sync_task_owner.sql 同款）：
--   - **不要**写 ALTER TABLE ... ADD COLUMN IF NOT EXISTS：openGauss 5.0.1（sql_compatibility=PG）
--     不认该语法，直接报 42601 syntax error at or near "NOT EXISTS"（2026-11-07 实测）；
--   - 改成裸 ADD COLUMN，重复执行时靠 DdlService.isIdempotentSkip 的「already exists」白名单兜底；
--   - varchar / int / text 加列不重写表（只改 catalog），执行代价可忽略。
--
-- 四列（全部可空 / 有默认值 → 存量行不受影响）：
--   sync_degraded           SMALLINT DEFAULT 0  1 = 受限同步
--   sync_degraded_since     TIMESTAMP          进入受限同步的时刻
--   sync_degraded_reason    varchar(64)        handoff_expired / fullsync_eta_exceeded / manual
--   sync_degraded_evidence  TEXT               JSON 实测证据

ALTER TABLE kb_cluster_sync_task ADD COLUMN sync_degraded SMALLINT DEFAULT 0;

ALTER TABLE kb_cluster_sync_task ADD COLUMN sync_degraded_since TIMESTAMP;

ALTER TABLE kb_cluster_sync_task ADD COLUMN sync_degraded_reason varchar(64);

ALTER TABLE kb_cluster_sync_task ADD COLUMN sync_degraded_evidence TEXT;
