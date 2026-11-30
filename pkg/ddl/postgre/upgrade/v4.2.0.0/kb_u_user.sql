-- 添加 MFA（多因素认证）字段到 kb_u_user 表
ALTER TABLE kb_u_user
  ADD mfa_secret VARCHAR(255) NULL;
ALTER TABLE kb_u_user
  ADD mfa_bound_at TIMESTAMP NULL;
ALTER TABLE kb_u_user
  ADD mfa_recovery_codes TEXT NULL;
ALTER TABLE kb_u_user
  ADD mfa_emergency_codes TEXT NULL;
