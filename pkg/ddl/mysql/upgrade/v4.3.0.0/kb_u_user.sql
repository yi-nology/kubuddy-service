-- kb_u_user.username 由全局唯一改为 (source, username) 联合唯一：
-- dao / webhook / oidc 三类用户的同名行不再冲突，从根上消除 webhook 行的 _wh_ 前缀机制。
-- 顺序约束：先改约束（此时原 username 仍全局唯一 → 联合唯一后 (source, username) 必然唯一，ALTER 安全），
-- 再执行数据去前缀（UPDATE）：把历史存量 webhook 行的 '_wh_+username' 改写为裸 username。
-- 幂等：无匹配行时影响 0 行；重复执行无副作用。
-- 极端冲突（同 source 下既有 '_wh_x' 又有 'x'，去前缀后撞唯一键）由 DdlService 的 DuplicateKeyException 容错跳过，
-- 运维需按变更文档 Phase 1 前置查重处理。
--
-- 【修复】索引名在历史库上不统一：install/1-create-tables.sql 建的是 kb_u_username_UN，
-- 更早的库上是 `username varchar(20) UNIQUE` 自动命名的 username。原脚本只删 kb_u_username_UN，
-- 漏删的单列 username 唯一索引会让 (source, username) 联合唯一形同虚设（同名行仍互相冲突）。
-- 逐个删除的幂等性：索引已存在时 DROP 报 ER 1091（check that column/key exists），
-- 已由 DdlService 的幂等白名单覆盖，可重复执行。
ALTER TABLE kb_u_user DROP INDEX kb_u_username_UN;
ALTER TABLE kb_u_user DROP INDEX kb_u_user_username_idx;
ALTER TABLE kb_u_user DROP INDEX username;
ALTER TABLE kb_u_user ADD UNIQUE KEY kb_u_username_UN (source, username);

-- 去前缀（_ 需 ESCAPE）
UPDATE kb_u_user SET username = SUBSTRING(username, 5)
WHERE source='webhook' AND username LIKE '\_wh\_%' ESCAPE '\\';