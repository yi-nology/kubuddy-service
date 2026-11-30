#!/usr/bin/env python3
"""kuboard /api/ 域 RBAC 闸 —— 真机 e2e 回归（2026-11-21 越权修复）。

背景：Go 侧此前对 /api/ 域**只认证不授权**——任意已登录用户（哪怕零角色）
都能调 /api/auth.kuboard.cn/v4/users 等管理端点。真机复现：零权限用户
登录后 GET /api/auth.kuboard.cn/v4/users 返回 200 + 全量用户列表。

原版（cn/kuboard/security/KuboardAuthorizationManagerUrl.java:60-84）对
/api/ 前缀跑 kuboard 作用域的 evaluate，无权限 ⇒ 403 + 权限文案。

本探针断言三件事：
  1. 零权限用户访问管理端点 ⇒ **403**，且响应体是原版同款文案
     （含真实用户名，不是 unkownUser）；
  2. 零权限用户访问 cluster-cache / mcp change-plans ⇒ 200
     （原版管理器层的两条「对已认证用户放行」特例）；
  3. 管理员访问同一批端点 ⇒ **不是 403**（拿到路由层自己的状态码）。

用法：
    python3 tools/probe/api_rbac_e2e.py [BASE_URL] [--create-fixture]
    # BASE_URL 默认 http://127.0.0.1:19090
    # --create-fixture 会在 MySQL 里造一个零权限用户 noperm（口令同 admin）
    # 依赖：后端连的是 MySQL 8（库名 kuboard，用户 kuboard/Kuboard123）。
"""
import base64
import json
import subprocess
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:19090"
CREATE = False
PASS_B64 = base64.b64encode(b"Kuboard123").decode()
NOPERM_UID = "e2e-noperm-uid"
NOPERM_NAME = "noperm"
FAIL = []

# (方法, 路径, 期望状态) —— 前 5 条是管理端点（应 403）
DENY_PATHS = [
    ("GET", "/api/auth.kuboard.cn/v4/users?pageNum=1&pageSize=10"),
    ("GET", "/api/role.kuboard.cn/v4/roles"),
    ("GET", "/api/group.kuboard.cn/v4/groups"),
    ("GET", "/api/config.kuboard.cn/v4/system-config"),
    ("GET", "/api/audit.kuboard.cn/v4/audit-event"),
]
# 原版特判放行（对已认证用户）⇒ 200
ALLOW_PATHS = [
    ("GET", "/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster"),
    ("GET", "/api/mcp.kuboard.cn/v4/change-plans"),
]


def call(method, path, token=None, body=None):
    headers = {"Content-Type": "application/json", "X-Forwarded-For": "10.88.9.31"}
    data = json.dumps(body).encode() if body is not None else None
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return resp.status, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")


def login(user):
    st, body = call("POST", "/api/login.kuboard.cn/v4/login",
                    body={"username": user, "password": PASS_B64, "userSource": "dao"})
    if st != 200:
        return None
    return json.loads(body)["data"]["accessToken"]


def create_fixture():
    """造零权限用户：复制 admin 的口令哈希，且**不**给任何用户组行。"""
    sql = (
        "delete from kb_u_user_group where kb_user_id='%s';"
        "delete from kb_u_user where id='%s';"
        "insert into kb_u_user (id, username, full_name, password, status, create_time, update_time)"
        " select '%s','%s','%s', password, 'enabled', now(), now() from kb_u_user where username='admin';"
        % (NOPERM_UID, NOPERM_UID, NOPERM_UID, NOPERM_NAME, NOPERM_NAME)
    )
    subprocess.run(
        ["docker", "exec", "-i", "kb-ddl-test-mysql", "mysql", "-ukuboard", "-pKuboard123", "kuboard"],
        input=sql, text=True, capture_output=True)


def drop_fixture():
    """删掉零权限夹具（探针**自清理**）。

    ⚠️ 不清理的后果（本轮实测踩过）：夹具行留在共享测试库里 ⇒ 后续门禁的
    「用户列表长度」「快照导出用户数」多出一行 ⇒ 别的门禁假红
    （实测 listUser 5 vs 6、exportSnapshot spec.users 5 vs 6）。
    ⇒ 夹具只应在本次运行期间存在。
    """
    sql = (
        "delete from kb_u_user_group where kb_user_id='%s';"
        "delete from kb_u_user where id='%s';"
        % (NOPERM_UID, NOPERM_UID)
    )
    subprocess.run(
        ["docker", "exec", "-i", "kb-ddl-test-mysql", "mysql", "-ukuboard", "-pKuboard123", "kuboard"],
        input=sql, text=True, capture_output=True)


def check(name, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else " :: " + str(detail)[:400]))
    if not cond:
        FAIL.append(name)


def main():
    global BASE, CREATE
    args = sys.argv[1:]
    if "--create-fixture" in args:
        CREATE = True
        args.remove("--create-fixture")
    if args:
        BASE = args[0]

    if CREATE:
        create_fixture()
        print("== 零权限夹具已创建:", NOPERM_NAME, "==")
    try:
        return run_checks()
    finally:
        if CREATE:
            drop_fixture()
            print("== 零权限夹具已清理 ==")


def run_checks():
    noperm = login(NOPERM_NAME)
    if not noperm:
        print("FAIL 零权限用户登录失败（夹具不存在？加 --create-fixture）")
        return 1
    admin = login("admin")
    if not admin:
        print("FAIL admin 登录失败")
        return 1

    for method, path in DENY_PATHS:
        st, body = call(method, path, noperm)
        check("零权限 %s %s ⇒ 403" % (method, path), st == 403, st)
        # 原版文案：用户[<用户名>]没有权限对接口分组[<组>]中的资源[<资源>]执行[<动词>]操作
        check("  文案含真实用户名",
              ("用户[%s]没有权限对接口分组[" % NOPERM_NAME) in body, body[:200])
        check("  文案含'没有权限'", "没有权限" in body, body[:200])
        st2, _ = call(method, path, admin)
        check("admin %s %s ⇒ 非 403" % (method, path), st2 != 403, st2)

    for method, path in ALLOW_PATHS:
        st, body = call(method, path, noperm)
        check("零权限 %s %s ⇒ 200（原版特判放行）" % (method, path), st == 200, st)

    print("\nFAIL=%d" % len(FAIL))
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
