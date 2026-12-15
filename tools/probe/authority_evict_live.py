#!/usr/bin/env python3
"""ISSUE-159 活体实测：RBAC 写路径的权限缓存驱逐是否实时生效。

背景：pkg/auth/authority.go 的 AuthorityUserRef 缺 gorm column 标签，
AffectedUsersByGroupID/ByRoleID 的 Raw SQL 列名 kb_user_id / kb_user_source
映射不到字段 ⇒ 驱逐打空 ⇒ 组/角色/绑定写路径的权限变更要等缓存 TTL（30 分钟）
才生效。修复后（ISSUE-159）写路径会逐用户驱逐。

本探针在目标实例上建一套临时夹具（自动清理），用「403 → 200 → 403」验证：
  1. 临时用户尚未绑定角色时 GET 管理端点 ⇒ 403，同时把「空权限」放进权威缓存；
  2. admin 创建 group-role 绑定（写路径应驱逐该用户缓存）后**立即**再查 ⇒ 200；
  3. admin 删除该 group-role 绑定后**立即**再查 ⇒ 403。
全程不调用 login-menu（它每次都会驱逐，会掩盖写路径驱逐是否生效）。

用法：
    KB_PROBE_PASSWORD=<admin 口令> python3 tools/probe/authority_evict_live.py [BASE_URL]
    # BASE_URL 默认 http://10.60.226.43:30893
"""
import base64
import json
import random
import string
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

BASE = "http://10.60.226.43:30893"
ADMIN_PASS = ""
PROBE_USER_PASS = "Kb159Probe!23"
PROBE_ENDPOINT = "/api/auth.kuboard.cn/v4/role?pageNum=1&pageSize=5"
EXPIRY = "2030-01-01T00:00:00.000+08:00"
_seq = [0]


def b64(s):
    return base64.b64encode(s.encode()).decode()


def xff():
    _seq[0] += 1
    n = _seq[0]
    return "10.88.%d.%d" % (200 + n // 250, (n % 250) + 1)


def call(method, path, token=None, body=None, timeout=20):
    headers = {"Content-Type": "application/json", "X-Forwarded-For": xff()}
    data = json.dumps(body).encode() if body is not None else None
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")


def jdata(raw):
    try:
        return json.loads(raw).get("data")
    except Exception:
        return None


def login(username, password):
    st, body = call("POST", "/api/login.kuboard.cn/v4/login",
                    body={"username": username, "password": b64(password), "userSource": "dao"})
    if st != 200:
        raise RuntimeError("登录 %s 失败: %s %s" % (username, st, body[:200]))
    return json.loads(body)["data"]["accessToken"]


def admin_call(admin, method, path, body=None):
    """admin 调用；若被并发会话踢出（401）则重新登录一次再试。"""
    st, raw = call(method, path, token=admin["token"], body=body)
    if st == 401:
        admin["token"] = login("admin", ADMIN_PASS)
        st, raw = call(method, path, token=admin["token"], body=body)
    return st, raw


def main():
    global BASE, ADMIN_PASS
    args = sys.argv[1:]
    if args:
        BASE = args[0].rstrip("/")
    import os
    ADMIN_PASS = os.environ.get("KB_PROBE_PASSWORD", "")
    if not ADMIN_PASS:
        print("缺少 KB_PROBE_PASSWORD")
        return 2

    suffix = "".join(random.choice(string.ascii_lowercase + string.digits) for _ in range(4))
    uname = "kb159p" + suffix
    gname = "kb159g" + suffix
    rname = "kb159r" + suffix

    admin = {"token": login("admin", ADMIN_PASS)}
    ids = {"user": "", "group": "", "role": "", "ug": [], "gr": []}
    fails = []

    def check(name, cond, detail=""):
        print(("PASS " if cond else "FAIL ") + name + ("" if cond else " :: " + str(detail)[:300]))
        if not cond:
            fails.append(name)

    print("== 夹具: user=%s group=%s role=%s base=%s" % (uname, gname, rname, BASE))
    try:
        # 1) 建用户 / 用户组 / 角色（角色只授权 auth.kuboard.cn:role:list）
        st, raw = admin_call(admin, "POST", "/api/auth.kuboard.cn/v4/users", {
            "apiVersion": "auth.kuboard.cn/v4", "kind": "User",
            "metadata": {"name": uname},
            "spec": {"fullName": uname, "email": uname + "@example.com", "source": "dao",
                     "userExpiryDate": EXPIRY, "password": b64(PROBE_USER_PASS)},
            "status": {"status": "enabled"},
        })
        ids["user"] = str(jdata(raw) or "")
        check("创建临时用户", st == 200 and bool(ids["user"]), "st=%s body=%s" % (st, raw[:200]))
        if not ids["user"]:
            return 1

        st, raw = admin_call(admin, "POST", "/api/auth.kuboard.cn/v4/group", {
            "apiVersion": "auth.kuboard.cn/v4", "kind": "Group",
            "metadata": {"name": gname},
            "spec": {"description": "ISSUE-159 缓存驱逐实测临时夹具"},
            "status": {"status": "enabled"},
        })
        ids["group"] = str(jdata(raw) or "")
        check("创建临时用户组", st == 200 and bool(ids["group"]), "st=%s body=%s" % (st, raw[:200]))

        st, raw = admin_call(admin, "POST", "/api/auth.kuboard.cn/v4/role", {
            "apiVersion": "auth.kuboard.cn/v4", "kind": "Role",
            "metadata": {"name": rname},
            "spec": {"description": "ISSUE-159 缓存驱逐实测临时角色", "scopeType": "kuboard",
                     "rules": [{"apiGroup": "auth.kuboard.cn", "resource": "role", "verbs": ["list"]}]},
            "status": {"status": "success"},
        })
        ids["role"] = str(jdata(raw) or "")
        check("创建临时角色（仅授 auth.kuboard.cn role list）",
              st == 200 and bool(ids["role"]), "st=%s body=%s" % (st, raw[:200]))
        if not (ids["group"] and ids["role"]):
            return 1

        # 2) 用户入组（此时还没有任何角色绑定）
        st, raw = admin_call(admin, "POST", "/api/auth.kuboard.cn/v4/user-group", [
            {"userSource": "dao", "userId": ids["user"], "groupId": ids["group"], "expiryDate": EXPIRY},
        ])
        check("绑定用户→用户组", st == 200, "st=%s body=%s" % (st, raw[:200]))
        st, raw = admin_call(admin, "GET",
                             "/api/auth.kuboard.cn/v4/user-group?groupUid=" + urllib.parse.quote(ids["group"]))
        for it in ((jdata(raw) or {}).get("list") or []):
            ids["ug"].append(str(it.get("id")))
        check("取得用户组绑定 id", bool(ids["ug"]), "body=%s" % raw[:200])

        # 3) 临时用户登录并首次访问 ⇒ 403，且把「空权限」写进权威缓存
        user_tok = login(uname, PROBE_USER_PASS)
        t0 = time.time()
        st1, raw1 = call("GET", PROBE_ENDPOINT, token=user_tok)
        check("绑定角色前 GET 管理端点 ⇒ 403（空权限进入权威缓存）", st1 == 403, "st=%s body=%s" % (st1, raw1[:200]))

        # 4) admin 新建「组-角色」绑定（写路径应驱逐受影响用户缓存）
        st, raw = admin_call(admin, "POST", "/api/auth.kuboard.cn/v4/group-role", [
            {"roleId": ids["role"], "groupId": ids["group"], "scopeCluster": "", "scopeNamespace": ""},
        ])
        check("创建 组→角色 绑定", st == 200, "st=%s body=%s" % (st, raw[:200]))
        st, raw = admin_call(admin, "GET",
                             "/api/auth.kuboard.cn/v4/group-role?groupUid=" + urllib.parse.quote(ids["group"]))
        for it in ((jdata(raw) or {}).get("list") or []):
            ids["gr"].append(str(it.get("id")))

        # 5) 立刻（不调 login-menu）再查 ⇒ 应 200（驱逐实时生效；未修复则要等 TTL）
        t_bind_done = time.time()
        st2, raw2 = call("GET", PROBE_ENDPOINT, token=user_tok)
        dt_bind = time.time() - t_bind_done
        check("绑定后立刻 GET ⇒ 200（缓存驱逐实时生效，用时 %.3fs）" % dt_bind,
              st2 == 200, "st=%s body=%s" % (st2, raw2[:200]))

        # 6) admin 删除该绑定 ⇒ 立刻再查 ⇒ 应 403
        bid = ids["gr"][0] if ids["gr"] else ""
        if bid:
            st, raw = admin_call(admin, "DELETE",
                                 "/api/auth.kuboard.cn/v4/group-role?uid=" + urllib.parse.quote(bid))
            check("删除 组→角色 绑定", st == 200, "st=%s body=%s" % (st, raw[:200]))
            t_unbind_done = time.time()
            st3, raw3 = call("GET", PROBE_ENDPOINT, token=user_tok)
            dt_unbind = time.time() - t_unbind_done
            check("解绑后立刻 GET ⇒ 403（回收同样实时，用时 %.3fs）" % dt_unbind,
                  st3 == 403, "st=%s body=%s" % (st3, raw3[:200]))
        else:
            check("取得组-角色绑定 id", False, "body=%s" % raw[:200])

        total_elapsed = time.time() - t0
        check("整段 403→200→403 用时 %.2fs（远小于 30min 缓存 TTL）" % total_elapsed,
              total_elapsed < 60, "elapsed=%.2f" % total_elapsed)
    finally:
        # 7) 清理（逆序）：未删的组-角色绑定、用户组绑定、组、角色、用户
        for bid in ids["gr"]:
            admin_call(admin, "DELETE", "/api/auth.kuboard.cn/v4/group-role?uid=" + urllib.parse.quote(bid))
        for ubid in ids["ug"]:
            st, _ = admin_call(admin, "DELETE", "/api/auth.kuboard.cn/v4/user-group?uid=" + urllib.parse.quote(ubid))
            print("cleanup user-group", ubid, "st=", st)
        for key, path in (("group", "/api/auth.kuboard.cn/v4/group"), ("role", "/api/auth.kuboard.cn/v4/role"),
                          ("user", "/api/auth.kuboard.cn/v4/users")):
            if ids[key]:
                st, raw = admin_call(admin, "DELETE", path + "?uid=" + urllib.parse.quote(ids[key]))
                print("cleanup", key, ids[key], "st=", st, raw[:120])

    print("== RESULT:", "PASS" if not fails else "FAIL(%s)" % ",".join(fails))
    return 0 if not fails else 1


if __name__ == "__main__":
    sys.exit(main())
