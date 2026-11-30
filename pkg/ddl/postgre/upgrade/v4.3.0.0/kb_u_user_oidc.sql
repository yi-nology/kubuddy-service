-- OIDC SSO 接入：确保 kb_u_user.source 列足以容纳 'oidc'（4 字符）。
-- install DDL 已为 VARCHAR(20)，本脚本仅兜底历史库中 source 列短于 20 的环境。
ALTER TABLE kb_u_user ALTER COLUMN source TYPE VARCHAR(20);
ALTER TABLE kb_u_user ALTER COLUMN source SET DEFAULT 'dao';
ALTER TABLE kb_u_user ALTER COLUMN source SET NOT NULL;
