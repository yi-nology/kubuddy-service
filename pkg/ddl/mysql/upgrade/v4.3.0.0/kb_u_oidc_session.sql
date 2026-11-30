-- M2 Silent SSO 续期：OIDC 会话表（IdP tokens 落库，字段级加密）。
-- id = Kuboard JWT 的 jti；silent refresh 重签 JWT 后通过 rotate 变更主键。
--
-- 本文件是 v4.2.4.0 / v4.2.5.0 / v4.2.6.0 的合并最终态：
--   * 终态不含 provider_id 列（v4.2.6.0 决策 2b1f7e6f，单 IdP 简化）；
--   * 索引直接用 kb_u_oidc_session_user_IDX (user_id)（v4.2.6.0 终态）；
--   * refresh_lock_until 列随建表一次性加好（v4.2.5.0 增量合并到此处）。
-- 合并原因：v4.2.4.0 创建的索引 / 列在 v4.2.6.0 立即被删除，纯中间态冗余，省去迁移脚本来回改动。
-- CREATE TABLE / CREATE INDEX 幂等（IF NOT EXISTS）；重复执行无副作用。

CREATE TABLE
  IF NOT EXISTS `kb_u_oidc_session` (
    id VARCHAR(36) NOT NULL,
    user_id VARCHAR(36) NOT NULL,
    idp_id_token TEXT,
    idp_refresh_token TEXT,
    idp_access_token TEXT,
    idp_id_token_expires_at TIMESTAMP(3),
    idp_refresh_expires_at TIMESTAMP(3) NULL,
    refresh_lock_until TIMESTAMP NULL,
    created_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    last_refresh_at TIMESTAMP(3) NULL,
    CONSTRAINT kb_u_oidc_session_PK PRIMARY KEY (id)
  );

CREATE INDEX kb_u_oidc_session_user_IDX ON kb_u_oidc_session (user_id);