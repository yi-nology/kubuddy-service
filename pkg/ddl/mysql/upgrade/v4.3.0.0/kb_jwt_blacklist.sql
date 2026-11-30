-- H-1 JWT 撤销黑名单（fix-jwt-revocation-blacklist）
-- MySQL 版本，DDL 与 PostgreSQL 兼容（同 DdlService 已为两条 DB 选对应方言）。

CREATE TABLE IF NOT EXISTS kb_jwt_blacklist (
  jti varchar(36) NOT NULL,
  user_id varchar(36) NOT NULL,
  expires_at TIMESTAMP NOT NULL,
  created_at TIMESTAMP DEFAULT current_timestamp NOT NULL,
  CONSTRAINT kb_jwt_blacklist_PK PRIMARY KEY (jti)
);

CREATE INDEX kb_jwt_blacklist_user_id_IDX ON kb_jwt_blacklist (user_id);
CREATE INDEX kb_jwt_blacklist_expires_at_IDX ON kb_jwt_blacklist (expires_at);
