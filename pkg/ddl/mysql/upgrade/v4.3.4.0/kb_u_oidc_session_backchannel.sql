-- kb_u_oidc_session: 新增 Back-Channel Logout 定位列（issue #689）。
--
-- 背景：OIDC Back-Channel Logout 1.0 要求 RP 按 logout_token 的 `sub`（+ `sid`）定位
-- 并注销对应会话。原表只有 `user_id`（Kuboard 本地用户 id），无法按 IdP subject 定位。
--
-- 幂等：DdlService 对 MySQL 的 "Duplicate column name"(ER 1060) /
--       "Duplicate key name"(ER 1061) 视为已执行并跳过（见 DdlService#isIdempotentError）。
-- 存量行的 idp_sub / idp_sid 为 NULL，需用户重新登录一次（会话 rotate 时回填）后
-- 才能被 back-channel logout 命中。
ALTER TABLE `kb_u_oidc_session` ADD COLUMN `idp_sub` VARCHAR(255) NULL;
ALTER TABLE `kb_u_oidc_session` ADD COLUMN `idp_sid` VARCHAR(255) NULL;
CREATE INDEX kb_u_oidc_session_sub_IDX ON kb_u_oidc_session (idp_sub);
