-- 本次变更把 webhook 相关收纳进 kb_u_user.username 列（webhook 行 username='_wh_+username'）。
-- 升级脚本负责把 webhook_username 列 / UNIQUE 索引下线，给 v4.2.0.x 之前包含该列的环境抹平 schema。
-- 同时给老环境补 source 列（NOT NULL DEFAULT 'dao'），并保证相关列允许 NULL。

ALTER TABLE kb_u_user ADD COLUMN source VARCHAR(20) NOT NULL DEFAULT 'dao';

DROP INDEX IF EXISTS kb_u_user_webhook_username_UN;
ALTER TABLE kb_u_user DROP COLUMN IF EXISTS webhook_username;

ALTER TABLE kb_u_user ALTER COLUMN password DROP NOT NULL;
ALTER TABLE kb_u_user ALTER COLUMN username DROP NOT NULL;
ALTER TABLE kb_u_user ALTER COLUMN full_name DROP NOT NULL;
ALTER TABLE kb_u_user ALTER COLUMN email DROP NOT NULL;
ALTER TABLE kb_u_user ALTER COLUMN password_expiry_date DROP NOT NULL;