-- issue #696 P2：plan 增加「任务 / 会话」归属（kb_mcp_change_plan）
-- 说明与取舍见 mysql 侧同名脚本 kb_mcp_change_plan_task.sql。
--
-- PostgreSQL 侧差异：
--   - 索引用 CREATE INDEX IF NOT EXISTS；
--   - varchar 加列不重写表，执行代价远低于 MySQL 侧；
--   - **不要**写 ALTER TABLE ... ADD COLUMN IF NOT EXISTS：openGauss 5.0.1（sql_compatibility=PG）
--     不认这个语法，直接报 42601 syntax error at or near "NOT EXISTS"（实测），
--     导致整站启动期 DDL 失败。改成裸 ADD COLUMN，重复执行时靠 DdlService.isIdempotentSkip 的
--     「already exists」白名单兜底（PG / openGauss 的报错措辞都含 already exists）。
ALTER TABLE kb_mcp_change_plan ADD COLUMN client_task_id varchar(64);

ALTER TABLE kb_mcp_change_plan ADD COLUMN task_title varchar(256);

CREATE INDEX IF NOT EXISTS kb_mcp_change_plan_task_IDX
  ON kb_mcp_change_plan (user_id, client_task_id, status);
