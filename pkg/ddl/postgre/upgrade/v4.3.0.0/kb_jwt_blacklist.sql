-- H-1 JWT 撤销黑名单（fix-jwt-revocation-blacklist）
--
-- jti (Kuboard JWT 的唯一标识) 写入黑名单后，对应 JWT 在所有实例上立即失效。
-- expires_at 用于定期清理已过期记录（与 JWT TTL 一致，无需保留到永久）。
--
-- 数据来源：cn.kuboard.security.jwt.JwtBlacklistService.revoke(jti, userId, expiresAt)
-- 写入路径：KuboardLogoutHandler.logout() 在用户主动登出时调用。
-- 清理路径：Caffeine 实现内置 TTL；Redis 实现依赖 key 的 EX；DB 实现由
--   cn.kuboard.security.jwt.JwtBlacklistCleanupTask 定时 DELETE。
--
-- 注：与 kb_u_oidc_session 不同，本表存所有 source（dao / webhook / oidc）的
-- 登出记录，是 JWT 维度的全局黑名单。

CREATE TABLE IF NOT EXISTS kb_jwt_blacklist (
  jti varchar(36) NOT NULL,
  user_id varchar(36) NOT NULL,
  expires_at TIMESTAMP NOT NULL,
  created_at TIMESTAMP DEFAULT current_timestamp NOT NULL,
  CONSTRAINT kb_jwt_blacklist_PK PRIMARY KEY (jti)
);

CREATE INDEX kb_jwt_blacklist_user_id_IDX ON kb_jwt_blacklist (user_id);
CREATE INDEX kb_jwt_blacklist_expires_at_IDX ON kb_jwt_blacklist (expires_at);
