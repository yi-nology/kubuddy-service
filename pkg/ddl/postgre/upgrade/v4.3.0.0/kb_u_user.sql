-- kb_u_user.username 由全局唯一改为 (source, username) 联合唯一：
-- dao / webhook / oidc 三类用户的同名行不再冲突，从根上消除 webhook 行的 _wh_ 前缀机制。
-- 顺序约束：先改约束（此时原 username 仍全局唯一 → 联合唯一后 (source, username) 必然唯一，ALTER 安全），
-- 再执行数据去前缀（UPDATE）：把历史存量 webhook 行的 '_wh_+username' 改写为裸 username。
-- 幂等：无匹配行时影响 0 行；重复执行无副作用。
-- 极端冲突（同 source 下既有 '_wh_x' 又有 'x'，去前缀后撞唯一键）由 DdlService 的 DuplicateKeyException 容错跳过，
-- 运维需按变更文档 Phase 1 前置查重处理。
--
-- 【修复】约束名/索引名在历史库上不统一，原来那句裸 `DROP CONSTRAINT kb_u_user_username_idx` 会让实例起不来：
--   · install/1-create-tables.sql 早期写的是 `username varchar(20) UNIQUE`，PostgreSQL 自动命名为
--     kb_u_user_username_key；openGauss 只建了同名唯一索引 kb_u_user_username_idx，约束名仍是 _key；
--   · v4.2.x 阶段手工 DROP 过 _key 的库，pg_constraint 里反过来没有 _idx。
-- 于是「指名删除 _idx」在多数存量库上抛 `constraint ... does not exist`（SQLState 42704）：
-- 既不是 "already exists" 也不在 DdlService 的幂等白名单里 → ddlService bean 创建失败 → 整个实例起不来
-- （实测：deploy-kv4-ha 的 kuboard-2 每次冷启动 exit=1）。
-- 改法：四类历史形态（_idx 约束 / _key 约束 / _idx 索引 / _key 索引）一律 IF EXISTS 清掉，
-- 再由末尾的 ADD CONSTRAINT 重建为 (source, username) 联合唯一。多副本并发时 ADD 撞名报
-- "already exists"，由 DdlService 幂等跳过（此时对方建好的同样是联合唯一，语义一致）。
ALTER TABLE kb_u_user DROP CONSTRAINT IF EXISTS kb_u_user_username_idx;
ALTER TABLE kb_u_user DROP CONSTRAINT IF EXISTS kb_u_user_username_key;
DROP INDEX IF EXISTS kb_u_user_username_idx;
DROP INDEX IF EXISTS kb_u_user_username_key;
ALTER TABLE kb_u_user ADD CONSTRAINT kb_u_user_username_idx UNIQUE (source, username);

-- 去前缀（_ 需 ESCAPE）
UPDATE kb_u_user SET username = substring(username from 5)
WHERE source='webhook' AND username LIKE '\_wh\_%' ESCAPE '\';