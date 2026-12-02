-- kb_u_oidc_session: 新增 Back-Channel Logout 定位列（issue #689）。
--
-- 背景：OIDC Back-Channel Logout 1.0 要求 RP 按 logout_token 的 `sub`（+ `sid`）定位
-- 并注销对应会话。原表只有 `user_id`（Kuboard 本地用户 id），无法按 IdP subject 定位。
--
-- **不写 IF NOT EXISTS**：openGauss 5.0.1 在 sql_compatibility=PG 下不实现
-- `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`（实测解析即报
-- `syntax error at or near "NOT EXISTS"`），与本仓库已记录的 openGauss 方言缺口同源
-- （参见 upgrade/v4.3.2.0/kb_cluster_sync_data_add_request.sql 与
-- cn.kuboard.config.DatabaseIdConfig 的 isOpenGauss 注释）。
-- 重复执行的幂等性由 DdlService 保证：重复 ADD COLUMN 报
-- `column "..." of relation "kb_u_oidc_session" already exists`，
-- 该消息含 "already exists"，命中 DdlService.executeSqlFile 的「重复创建」吞异常分支。
-- 重复 CREATE INDEX 同样报 "already exists"，走同一分支。
--
-- 存量行的 idp_sub / idp_sid 为 NULL，需用户重新登录一次（会话 rotate 时回填）后
-- 才能被 back-channel logout 命中。

ALTER TABLE kb_u_oidc_session
  ADD COLUMN idp_sub VARCHAR(255);

ALTER TABLE kb_u_oidc_session
  ADD COLUMN idp_sid VARCHAR(255);

-- Back-Channel Logout 按 sub 定位会话（issue #689）；匿名端点上的定位走此索引，
-- 避免全表扫描 + 逐行解密 id_token（把匿名端点变成解密放大器）。
CREATE INDEX kb_u_oidc_session_sub_IDX ON kb_u_oidc_session (idp_sub);
