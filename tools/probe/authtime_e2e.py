#!/usr/bin/env python3
"""Kb-Auth-Time 入站校验 + 响应签名 —— 真机 e2e（ISSUE-047）。

对齐原版 KuboardUserAuthorityFactory / KuboardUserAuthHeaderFilter：

  1. 响应头 Kb-Auth-Time = ts#md5(ts+盐)#md5(权限快照)（可回带）；
  2. 缺头 ⇒ 放行；回带合法头 ⇒ 放行；
  3. 格式错 / 签名错 / 授权已变化 ⇒ HTTP 400 + 体 code=403 + BAD_REQUEST 文案，
     CT application/json;charset=utf-8，响应无 kb-auth-time、无 Set-Cookie；
  4. login-menu 响应无 kb-auth-time（原 filter 例外），但其 body 的
     authTimeAndSign 与响应头同源（同一权威缓存条目）。

「授权已变化」用例：临时给 admin 角色追加一条规则 → 调 login-menu 重建权威
缓存条目（hash 变、created 前进）→ 回带旧头 ⇒ hash 不等且 ts 更早 ⇒ 拒绝；
还原规则后再回带旧头 ⇒ hash 相等 ⇒ 放行。SQL 只动 kb_u_role.rules 且
try/finally 还原（buildAccessRules 每次直读库，无缓存失效链问题）。

用法:
    python3 tools/probe/authtime_e2e.py [BASE_URL]
    # BASE_URL 默认 http://127.0.0.1:19090
    # 依赖：后端连 MySQL 8（docker kb-ddl-test-mysql，kuboard/Kuboard123，库 kuboard）
"""
import base64
import json
import re
import subprocess
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:19090"
PASS_B64 = base64.b64encode(b"Kuboard123").decode()
FAIL = []

AT_RE = re.compile(
    r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}(?:[+-]\d{2}:\d{2}|Z)"
    r"#[0-9a-f]{32}#[0-9a-f]{32}$"
)

MSG_FORMAT = "BAD_REQUEST 请求头中的 Kb-Auth-Time 格式不合法"
MSG_SIGN = "BAD_REQUEST 请求头中的 Kb-Auth-Time 签名不合法"
MSG_CHANGED = "BAD_REQUEST 您的授权信息已发生变化"


def call(method, path, token=None, body=None, at=None):
    """返回 (status, headers(dict 小写键), body)。"""
    headers = {"Content-Type": "application/json", "X-Forwarded-For": "10.88.9.31"}
    data = json.dumps(body).encode() if body is not None else None
    if token:
        headers["Authorization"] = "Bearer " + token
    if at is not None:
        headers["Kb-Auth-Time"] = at
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return resp.status, {k.lower(): v for k, v in resp.headers.items()}, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, {k.lower(): v for k, v in e.headers.items()}, e.read().decode("utf-8", "replace")


def login(user):
    st, _, body = call("POST", "/api/login.kuboard.cn/v4/login",
                       body={"username": user, "password": PASS_B64, "userSource": "dao"})
    if st != 200:
        return None
    return json.loads(body)["data"]["accessToken"]


def mysql(sql):
    p = subprocess.run(
        ["docker", "exec", "-i", "kb-ddl-test-mysql", "mysql", "-ukuboard", "-pKuboard123", "kuboard"],
        input=sql, text=True, capture_output=True)
    return p.returncode, p.stdout, p.stderr


def check(name, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else " :: " + str(detail)[:400]))
    if not cond:
        FAIL.append(name)


def check_reject(name, st, hdrs, body, msg_frag):
    """400 拒绝形态：状态码 / CT / 体 code+文案 / 无 at / 无 cookie / 安全头在。"""
    check(name + " ⇒ 400", st == 400, st)
    check(name + " CT 小写 utf-8",
          hdrs.get("content-type") == "application/json;charset=utf-8",
          hdrs.get("content-type"))
    check(name + " 响应无 kb-auth-time", "kb-auth-time" not in hdrs, hdrs.get("kb-auth-time"))
    check(name + " 响应无 Set-Cookie", "set-cookie" not in hdrs, hdrs.get("set-cookie"))
    check(name + " 安全头 nosniff", hdrs.get("x-content-type-options") == "nosniff",
          hdrs.get("x-content-type-options"))
    try:
        j = json.loads(body)
    except Exception as e:  # noqa: BLE001
        check(name + " 体可解析", False, str(e) + " :: " + body[:200])
        return
    check(name + " 体 code=403", j.get("code") == 403, j.get("code"))
    check(name + " 文案", msg_frag in str(j.get("message", "")), str(j.get("message"))[:200])
    check(name + " 时间戳在", bool(j.get("timestamp")), j)


def admin_role_row():
    """取 admin 绑定的某条角色行 (id, rules)。"""
    sql = (
        "select r.id, r.rules from kb_u_role r"
        " join kb_u_group_role gr on gr.kb_role_id = r.id and gr.deleted = 0"
        " join kb_u_user_group ug on ug.kb_group_id = gr.kb_group_id and ug.deleted = 0"
        " join kb_u_user u on u.id = ug.kb_user_id"
        " where u.username = 'admin' and r.deleted = 0 limit 1;"
    )
    rc, out, err = mysql(sql)
    if rc != 0:
        return None, None, err
    lines = [l for l in out.strip().splitlines() if l and not l.startswith("id\t")]
    if not lines:
        return None, None, "no row"
    rid, rules = lines[0].split("\t", 1)
    return rid, rules, None


def main():
    global BASE
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    if args:
        BASE = args[0]

    token = login("admin")
    if not token:
        print("FAIL admin 登录失败")
        return 1

    # —— 1. 响应头是合法签名值 ——
    st, hdrs, _ = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token)
    check("admin cluster ⇒ 200", st == 200, st)
    at1 = hdrs.get("kb-auth-time", "")
    check("响应带 kb-auth-time", bool(at1), hdrs)
    check("kb-auth-time 形态 ts#md5#md5", bool(AT_RE.match(at1)), at1)

    # —— 2. 回带响应头 ⇒ 放行 ——
    st, _, _ = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token, at=at1)
    check("回带响应头 ⇒ 200", st == 200, st)

    # —— 3. 缺头 ⇒ 放行 ——
    st, _, _ = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token)
    check("缺头 ⇒ 200", st == 200, st)

    # —— 4. login-menu：无 at、body authTimeAndSign 合法、回带放行 ——
    st, hdrs, body = call("GET", "/api/login.kuboard.cn/v4/login-menu", token)
    check("login-menu ⇒ 200", st == 200, st)
    check("login-menu 响应无 kb-auth-time", "kb-auth-time" not in hdrs, hdrs.get("kb-auth-time"))
    try:
        menu_at = json.loads(body)["data"]["authTimeAndSign"]
    except Exception as e:  # noqa: BLE001
        menu_at = ""
        check("menu authTimeAndSign 可取", False, str(e) + " :: " + body[:200])
    check("authTimeAndSign 形态合法", bool(AT_RE.match(menu_at)), menu_at)
    if menu_at:
        st, _, _ = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token, at=menu_at)
        check("回带 authTimeAndSign ⇒ 200", st == 200, st)

    # —— 5. 格式错 ——
    st, hdrs, body = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token, at="garbage")
    check_reject("格式错", st, hdrs, body, MSG_FORMAT)

    # —— 6. 签名错（ts 合法、sign 全零） ——
    ts = at1.split("#", 1)[0]
    bad_sign = ts + "#" + "0" * 32 + "#" + at1.split("#", 2)[2]
    st, hdrs, body = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token, at=bad_sign)
    check_reject("签名错", st, hdrs, body, MSG_SIGN)

    # —— 7. 授权已变化：改规则 → menu 重建 → 旧头拒绝 → 还原 → 放行 ——
    rid, orig_rules, err = admin_role_row()
    if rid is None:
        print("SKIP 授权已变化用例（取不到 admin 角色行: %s）" % err)
    else:
        try:
            # 追加到 wrapper 内的 rules 数组（$.rules）：保持 {"rules":[...]} 结构
            # 不被破坏 —— 直接 append 到 '$' 会把文档变成数组 ⇒ ParseRules 整体
            # 解析失败 ⇒ admin 权限清零 ⇒ 探针撞上 RBAC 403 而非校验 400。
            mut = (
                "update kb_u_role set rules = JSON_ARRAY_APPEND(rules, '$.rules',"
                " JSON_OBJECT('apiGroup','probe.e2e','resource','dummy','verbs',JSON_ARRAY('get')))"
                " where id = '%s';" % rid
            )
            rc, _, err = mysql(mut)
            check("变异角色规则", rc == 0, err)

            # 重建权威缓存条目（login-menu 直读库 ⇒ 新 hash、created 前进）
            st, _, _ = call("GET", "/api/login.kuboard.cn/v4/login-menu", token)
            check("变异后 login-menu ⇒ 200", st == 200, st)

            st, hdrs, body = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token, at=at1)
            check_reject("授权已变化", st, hdrs, body, MSG_CHANGED)
        finally:
            restore = "update kb_u_role set rules = '%s' where id = '%s';" % (
                orig_rules.replace("'", "''"), rid)
            rc, _, err = mysql(restore)
            check("还原角色规则", rc == 0, err)

        st, _, _ = call("GET", "/api/login.kuboard.cn/v4/login-menu", token)
        check("还原后 login-menu ⇒ 200", st == 200, st)
        # hash 恢复相等 ⇒ 旧头重新放行（hash 短路，不看 ts 新旧）
        st, _, _ = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token, at=at1)
        check("还原后回带旧头 ⇒ 200", st == 200, st)

    print("\nFAIL=%d" % len(FAIL))
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
