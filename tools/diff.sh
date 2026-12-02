#!/usr/bin/env bash
# 双后端差分扫描的一键入口。
#
#   ./tools/diff.sh [额外参数传给 diff_probe.py]
#
# 流程：
#   1. 复位两个对照库的登录锁（探针会用错密码试探，锁号后无法登录）
#   2. 跑全量路由差分（168 条；写路由只测**失败分支**）
#   3. 跑**写操作往返**差分（CRUD 成功路径 + 边界语义）
#
# ⚠️ 第 3 步为什么必须独立存在（2026-11-29 深度测试的结论）：
#   · diff_probe 的写路由一律发 {"__probe__": true} ⇒ 必然校验失败 ⇒ 只覆盖失败分支；
#   · 819 契约的写方法一律发空体 ⇒ 同理。
#   ⇒ 「创建成功 / 更新成功 / 删除成功」的往返语义**从未被任何门禁比对过**，
#     实测因此漏掉了「用户组绑定 / 角色绑定两个写端点在复刻里 100% 不可用」。
#
# 环境变量：
#   ORIG_BASE  原版后端（默认 http://127.0.0.1:19080）
#   MINE_BASE  复刻后端（默认 http://127.0.0.1:19090）
#   MYSQL_CT   测试 MySQL 容器名（默认 kb-ddl-test-mysql）
#   CRUD_DIR   往返探针的中间文件目录（默认 /tmp/kb-crud）
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ORIG_BASE="${ORIG_BASE:-http://127.0.0.1:19080}"
MINE_BASE="${MINE_BASE:-http://127.0.0.1:19090}"
MYSQL_CT="${MYSQL_CT:-kb-ddl-test-mysql}"
CRUD_DIR="${CRUD_DIR:-/tmp/kb-crud}"

echo "==> 复位登录锁"
for db in kuboard kuboard_orig; do
  docker exec "$MYSQL_CT" mysql -uroot -pkuboard -e \
    "USE $db; UPDATE kb_u_user SET password_lock_count=0, password_try_count=0, password_lock_time=NULL, password_try_time=NULL;" \
    >/dev/null 2>&1
done

# 清理探针残留行（**硬删**）。
# ⚠️ 为什么必须硬删：探针的删除走 API ⇒ 原版与复刻同语义都是**软删**
# （行留在表里，deleted=1）⇒ 列表类接口看不见，但
#  ① 唯一索引仍被占着（同名再创建 ⇒ 409，探针变飘）；
#  ② 备份导出（exportSnapshot）会把软删行算进去 ⇒ 差分门出现假差异。
echo "==> 清理探针残留行"
for db in kuboard kuboard_orig; do
  docker exec "$MYSQL_CT" mysql -uroot -pkuboard -e \
    "USE $db;
     DELETE FROM kb_u_user_group WHERE kb_user_id IN (SELECT id FROM kb_u_user WHERE username IS NULL OR username LIKE 'kbvm%' OR username LIKE 'kbcrud%');
     DELETE FROM kb_u_group_role WHERE kb_role_id IN (SELECT id FROM kb_u_role WHERE name LIKE 'kbvm%' OR name LIKE 'kbcrud%' OR name='');
     DELETE FROM kb_u_group_role WHERE kb_group_id IN (SELECT id FROM kb_u_group WHERE name LIKE 'kbvm%' OR name LIKE 'kbcrud%');
     DELETE FROM kb_u_role WHERE name LIKE 'kbvm%' OR name LIKE 'kbcrud%' OR name='987654321' OR name='';
     DELETE FROM kb_u_group WHERE name LIKE 'kbvm%' OR name LIKE 'kbcrud%';
     DELETE FROM kb_u_user WHERE username IS NULL OR username LIKE 'kbvm%' OR username LIKE 'kbcrud%' OR full_name LIKE 'kbvm%' OR full_name LIKE 'kbcrud%';" \
    >/dev/null 2>&1
done

# 复位内置角色绑定（ISSUE-119 的探针副作用治理）。
#
# 为什么必须复位：query 语义探针的**预热轮**会打
#   DELETE /api/cluster.kuboard.cn/v4/cluster?uid=
# 上游 ClusterService.deleteClusterById（ClusterService.java:492-494）会**物理删除**
#   scope_cluster = '' 的组角色绑定 —— 那正是内置管理员的 kuboard 作用域绑定
#   ⇒ admin 失去 kuboard 域权限。
# 而上游的权限对象是 @Cacheable("KuboardUserAuthority") 缓存的**内容**（TTL 30 分钟），
# 且 deleteClusterById **不驱逐**该缓存 ⇒ 原版在缓存过期前仍放行。复刻端已对齐该
# 语义，但两侧缓存的**写入时刻**不同（实例启动时刻不同）⇒ TTL 边界上会出现
# 「一侧放行、另一侧 403」⇒ 整轮不可比。
#
# 复位动作 = 重放内置绑定（等价于上游每次启动的 install 重放，见 ddl/AGENTS.md:69）：
#   REPLACE INTO kb_u_group_role ... 三条内置绑定。
# 两侧缓存此时仍持有删除前的权限对象 ⇒ 行为一致 ⇒ 可比；且门禁结束后环境仍是
# 完好态（下一轮不必先重启实例）。
reset_builtin_bindings() {
  for db in kuboard kuboard_orig; do
    docker exec "$MYSQL_CT" mysql -uroot -pkuboard -e \
      "USE $db;
       REPLACE INTO kb_u_group_role (id,kb_group_id,kb_role_id,scope_cluster,scope_namespace) VALUES
         ('00000000001','00000000001','00000000001','',''),
         ('00000000002','00000000001','00000000002','*',''),
         ('00000000003','00000000001','00000000003','*','*');" \
      >/dev/null 2>&1
  done
}

echo "==> 复位内置角色绑定"
reset_builtin_bindings

cd "$ROOT"
rc=0

# 前置条件闸：两侧内置管理员都必须仍有 auth 域权限。
#
# 权限缓存是**内容缓存 + 进程级**（键 = source + userId）⇒ 若某侧的缓存是在内置
# 绑定缺失期间写入的（负缓存），它会在 TTL 内持续 403，而对侧可能放行 ⇒ 差分结论
# 不可信（状态不同 ≠ 实现差异）。负缓存只能靠**重启实例**消除（启动时重播种子 +
# 权限缓存冷启）⇒ 这里 fail-fast 并给出修复指引。
echo "==> 两侧授权自检"
if ! python3 tools/probe/probe_admin_authorized.py "$ORIG_BASE" "$MINE_BASE"; then
  echo "授权自检未通过 ⇒ 终止差分（请先重启缺权限那一侧的实例）" >&2
  exit 2
fi

echo "==> 差分扫描 ($ORIG_BASE vs $MINE_BASE)"
python3 tools/diff_probe.py --orig "$ORIG_BASE" --mine "$MINE_BASE" "$@" || rc=1

echo "==> 写操作往返差分（CRUD 成功路径 + 边界语义）"
mkdir -p "$CRUD_DIR"
python3 tools/probe/probe_write_crud.py "$ORIG_BASE" "$CRUD_DIR/orig.json" || rc=1
python3 tools/probe/probe_write_crud.py "$MINE_BASE" "$CRUD_DIR/mine.json" || rc=1
python3 tools/probe/probe_write_crud.py --compare \
  "$ORIG_BASE" "$CRUD_DIR/orig.json" "$MINE_BASE" "$CRUD_DIR/mine.json" || rc=1

# ⚠️ 第 4 步为什么必须独立存在（2026-11-29 深度测试 ISSUE-074/075/077 的结论）：
#   · 写往返探针用的是「合法业务体」⇒ 比的是成功路径；
#   · 但「缺字段 / 缺 name / 标量强转 / 各种 Content-Type」这类**语义边界**
#     两套探针都没覆盖 ⇒ 实测因此漏掉了
#     「POST /role 缺 metadata.name 复刻返回 200、原版返回 500」
#     与「CD 域 Content-Type 语义两边不一致」。
echo "==> 验证矩阵差分（auth 校验语义 + 标量强转 + CT 语义 + login/CD 域）"
python3 tools/probe/probe_validation_matrix.py "$ORIG_BASE" "$CRUD_DIR/vm_orig.json" || rc=1
python3 tools/probe/probe_validation_matrix.py "$MINE_BASE" "$CRUD_DIR/vm_mine.json" || rc=1
python3 tools/probe/probe_validation_matrix.py --compare \
  "$CRUD_DIR/vm_orig.json" "$CRUD_DIR/vm_mine.json" || rc=1

# ⚠️ 第 5 步为什么必须独立存在（2026-11-29 第十一轮盘点 ISSUE-081/082/083 的结论）：
#   · 前四步都**不发 query 参数** ⇒ 60 条带 query 的路由（239 个参数、
#     45 个必填、25 个带 @Min/@Max、23 个日期型、24 个枚举型）的
#     query 语义**从未被任何门禁比对过**；
#   · 实测因此漏掉了三处：List 参数空串语义（?uid= ⇒ 原版空列表/200、
#     复刻 [""]/500 NPE）、query 类型转换失败的 400 形态、以及
#     必填 query 给空串时原版判 missing。
echo "==> query 参数语义差分（60 路由 / 312 用例）"
python3 tools/probe/probe_query_semantics.py "$ORIG_BASE" "$CRUD_DIR/qs_orig.json" || rc=1
python3 tools/probe/probe_query_semantics.py "$MINE_BASE" "$CRUD_DIR/qs_mine.json" || rc=1
python3 tools/probe/probe_query_semantics.py --compare \
  "$CRUD_DIR/qs_orig.json" "$CRUD_DIR/qs_mine.json" || rc=1

# ⚠ 第 5 步的预热轮会物理删除内置 kuboard 作用域绑定（见上方「复位内置角色绑定」）
# ⇒ 此处复位，让第 6/7 步（819 实时对拍、路由暴露面）在两侧状态一致的前提下跑，
# 并让门禁结束后环境回到完好态。
echo "==> 复位内置角色绑定（第 5 步破坏性用例之后）"
reset_builtin_bindings

# ⚠️ 第 6 步为什么必须独立存在（2026-11-29 第十二轮 ㉒.9 的结论）：
#   · 819 契约此前**只对金文件**（11-28 采集，背着旧环境指纹：集群 URL/uid）；
#   · 原版自身状态变化（鉴权 resolver 注册态、集群登记重导入）会被快照**掩盖**；
#   · 实测：把 819 改成**实时对实时**后，立刻浮出 4 条被掩盖的真实差异，
#     并由此挖出 ISSUE-091（代理写方法传输失败的响应体形状差）；
#   · ⇒ 常驻再加一步「实时对实时」，把这类漂移变成可检测项
#     （已知状态相关项走窄豁免，见 diff_contract.py 的 LIVE_VS_LIVE_EXEMPT_PATTERNS）。
echo "==> 819 契约实时对拍（原版 vs 复刻，不依赖快照）"
python3 tools/probe/diff_contract.py "$ORIG_BASE" "$MINE_BASE" || rc=1

# ⚠️ 第 7 步为什么必须独立存在（2026-11-30 ㉒.13 的结论）：
#   · 前六步的比对面都来自**已知清单**（168 业务路由 / 写往返 / 验证矩阵 /
#     query 语义 / 819 契约）⇒ 清单里没有的路径，**没有任何一步会去问**；
#   · 于是「原版没有、复刻自己造出来的路由」是**结构性盲区**——
#     实测因此漏掉了复刻自造的 GET /healthz（抢占了原版的 SPA fallback，
#     同一 URL 两侧形态全反）。
#   ⇒ 新增「路由暴露面」一步：SPA fallback 语义 / actuator 面 / 自造端点等
#     逐条按**形状**对拍（状态码 + Content-Type + body 形态 + JSON 顶层键集）。
echo "==> 路由暴露面对拍（原版 vs 复刻）"
python3 tools/probe/probe_route_surface.py "$ORIG_BASE" "$MINE_BASE" || rc=1

exit $rc
