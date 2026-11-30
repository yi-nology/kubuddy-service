#!/usr/bin/env python3
"""webhook_e2e.py — ISSUE-005 webhook 用户源 e2e（orig vs mine 对拍）。

前置：mock_webhook_spi.py 已在 127.0.0.1:19099 运行。
流程：备份配置 → PUT 启用 webhook（两侧）→ 对称测试数据 → 对拍矩阵 → 清理还原。
"""
import base64, hashlib, json, re, subprocess, sys, urllib.request, urllib.error

ORIG = "http://127.0.0.1:19080"
MINE = "http://127.0.0.1:19090"
MYSQL = ["docker", "exec", "kb-ddl-test-mysql", "mysql", "-uroot", "-pkuboard", "-N", "-e"]
SECRET = "e2e-wb-secret-2026"
URL_ORIG = "http://host.docker.internal:19099"
URL_MINE = "http://127.0.0.1:19099"
ADMIN = base64.b64encode(b"Kuboard123").decode()

results = []

def sql(query):
    out = subprocess.run(MYSQL + [query], capture_output=True, text=True)
    if out.returncode != 0:
        raise RuntimeError("SQL failed: " + out.stderr[:300])
    return out.stdout.strip()

def req(method, base, path, token=None, body=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as resp:
            return resp.status, resp.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()

def check(name, ok, detail=""):
    results.append((name, ok, detail))
    print(("PASS " if ok else "FAIL ") + name + (("  | " + detail[:220]) if detail and not ok else ""))

def norm(s):
    s = s.replace("http://host.docker.internal:19099", "<wburl>").replace("http://127.0.0.1:19099", "<wburl>")
    s = re.sub(r'"authTimeAndSign":"[^"]*"', '"authTimeAndSign":"<sig>"', s)
    s = re.sub(r'"extraData":"[^"]*"', '"extraData":"<enc>"', s)
    s = re.sub(r'[0-9a-z]{12}', '<uid>', s)
    s = re.sub(r'\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d[^"\s]*', '<ts>', s)
    s = re.sub(r'eyJ[A-Za-z0-9._-]+', '<jwt>', s)
    return s

def first_diff(a, b, ctx=90):
    na, nb = norm(a), norm(b)
    for i, (x, y) in enumerate(zip(na, nb)):
        if x != y:
            return f"@{i} orig[...{na[max(0,i-ctx):i+ctx]}...] mine[...{nb[max(0,i-ctx):i+ctx]}...]"
    if len(na) != len(nb):
        longer, side = (na, "orig") if len(na) > len(nb) else (nb, "mine")
        return f"len {len(na)} vs {len(nb)}; {side} extra: {longer[min(len(na),len(nb)):][:180]}"
    return None

def get_token(base):
    st, body = req("POST", base, "/api/login.kuboard.cn/v4/login",
                   body={"username": "admin", "password": ADMIN, "userSource": "dao"})
    assert st == 200, f"admin login failed on {base}: {st} {body[:300]}"
    d = json.loads(body)
    return d["data"]["accessToken"]

# ---------------------------------------------------------------- 配置
def backup_config():
    for dbn, path in (("kuboard_orig", "/tmp/wb_cfg_orig.txt"), ("kuboard", "/tmp/wb_cfg_mine.txt")):
        v = sql(f"SELECT value FROM {dbn}.kb_system_config WHERE id='00000000500'")
        open(path, "w").write(v)
        print(f"backup {dbn}: md5={hashlib.md5(v.encode()).hexdigest()}")

def restore_config():
    ok_all = True
    # orig：必须走 API PUT（@Cacheable SystemConfig 缓存靠 PUT 驱逐；实测 PUT 回写
    # 与原值字节稳定）。mine：无配置缓存，DB 直写即可（字节精确）。
    v_o = open("/tmp/wb_cfg_orig.txt").read()
    tok_o = get_token(ORIG)
    st, text = req("GET", ORIG, "/api/config.kuboard.cn/v4/system-config/00000000500", token=tok_o)
    full = json.loads(text)["data"]
    full["spec"]["data"] = json.loads(v_o)
    st, text = req("PUT", ORIG, "/api/config.kuboard.cn/v4/system-config/00000000500", token=tok_o, body=full)
    assert st == 200, f"orig restore PUT: {st} {text[:200]}"
    cur_o = sql("SELECT value FROM kuboard_orig.kb_system_config WHERE id='00000000500'")
    ok_o = cur_o == v_o
    print(f"restore kuboard_orig (API): {'OK' if ok_o else 'MISMATCH'} md5={hashlib.md5(cur_o.encode()).hexdigest()}")

    v_m = open("/tmp/wb_cfg_mine.txt").read()
    esc = v_m.replace("\\", "\\\\").replace("'", "\\'")
    sql(f"UPDATE kuboard.kb_system_config SET value='{esc}' WHERE id='00000000500'")
    cur_m = sql("SELECT value FROM kuboard.kb_system_config WHERE id='00000000500'")
    ok_m = cur_m == v_m
    print(f"restore kuboard (DB): {'OK' if ok_m else 'MISMATCH'} md5={hashlib.md5(cur_m.encode()).hexdigest()}")
    return ok_o and ok_m

def apply_webhook_config(base, token, url):
    st, text = req("GET", base, "/api/config.kuboard.cn/v4/system-config/00000000500", token=token)
    assert st == 200, f"get config {base}: {st} {text[:300]}"
    d = json.loads(text)
    full = d["data"]
    data = full["spec"]["data"]
    data["enableUserRepositoryWebhook"] = True
    data["userRespositoryWebhookUrl"] = url
    data["webhookSharedSecret"] = SECRET
    data["enableMfa"] = False
    body = full  # 原版 PUT 需要 metadata.name（name=null ⇒ NPE），回传完整 GET 形态
    st, text = req("PUT", base, "/api/config.kuboard.cn/v4/system-config/00000000500", token=token, body=body)
    assert st == 200, f"put config {base}: {st} {text[:300]}"
    print(f"config applied on {base}: url={url}")

def seed_rows():
    for dbn in ("kuboard_orig", "kuboard"):
        sql(f"""INSERT IGNORE INTO {dbn}.kb_u_role (id, name, description, scope_type, rules, create_time, update_time)
            VALUES ('webhookrole00001', 'webhookrole', '', 'kuboard',
            '{{"rules":[{{"apiGroup":"","resource":"audit-event","verbs":["get","list"]}},{{"apiGroup":"config.kuboard.cn","resource":"backup","verbs":["list"]}}]}}',
            now(), now())""")
        sql(f"""INSERT IGNORE INTO {dbn}.kb_u_group (id, name, description, status, create_time, update_time)
            VALUES ('webhookgrp000001', 'webhookgroup', '', 'enabled', now(), now())""")
        sql(f"""INSERT IGNORE INTO {dbn}.kb_u_group_role (id, kb_group_id, kb_role_id, scope_cluster, scope_namespace, create_time)
            VALUES ('webhookbind00001', 'webhookgrp000001', 'webhookrole00001', '*', '*', now())""")
    print("seed rows inserted (both DBs)")

def cleanup_rows():
    for dbn in ("kuboard_orig", "kuboard"):
        sql(f"DELETE FROM {dbn}.kb_u_group_role WHERE id='webhookbind00001'")
        sql(f"DELETE FROM {dbn}.kb_u_user_group WHERE kb_group_id='webhookgrp000001'")
        sql(f"DELETE FROM {dbn}.kb_u_user WHERE source='webhook' AND username IN ('webhookuser','plainuser','boomuser')")
        sql(f"DELETE FROM {dbn}.kb_u_group WHERE id='webhookgrp000001'")
        sql(f"DELETE FROM {dbn}.kb_u_role WHERE id='webhookrole00001'")
    print("cleanup rows done (both DBs, symmetric)")

def shadow_uid(dbn):
    return sql(f"SELECT id FROM {dbn}.kb_u_user WHERE username='webhookuser' AND source='webhook' LIMIT 1")

# ---------------------------------------------------------------- 对拍矩阵
def run_matrix(tok_o, tok_m):
    wb_pass = base64.b64encode(b"WbPass123").decode()
    plain_pass = base64.b64encode(b"Plain123").decode()
    wrong_pass = base64.b64encode(b"WRONG").decode()

    # T1 登录成功（两侧各自登录 webhook 用户）
    st_o, b_o = req("POST", ORIG, "/api/login.kuboard.cn/v4/login",
                    body={"username": "webhookuser", "password": wb_pass, "userSource": "webhook"})
    st_m, b_m = req("POST", MINE, "/api/login.kuboard.cn/v4/login",
                    body={"username": "webhookuser", "password": wb_pass, "userSource": "webhook"})
    check("T1 webhook 登录 200", st_o == 200 and st_m == 200, f"orig={st_o} mine={st_m} {b_m[:150]}")
    if st_o == 200 and st_m == 200:
        keys_o = set(json.loads(b_o)["data"].keys())
        keys_m = set(json.loads(b_m)["data"].keys())
        check("T1b 响应键集一致", keys_o == keys_m, f"orig_keys={sorted(keys_o)} mine_keys={sorted(keys_m)}")

    # 影子行校验
    uid_o = shadow_uid("kuboard_orig")
    uid_m = shadow_uid("kuboard")
    check("T2 影子行已建（两侧）", bool(uid_o) and bool(uid_m) and len(uid_o) == len(uid_m),
          f"orig='{uid_o}' mine='{uid_m}'")
    row_o = sql(f"SELECT username, full_name, email, source, status, password IS NULL FROM kuboard_orig.kb_u_user WHERE id='{uid_o}'")
    row_m = sql(f"SELECT username, full_name, email, source, status, password IS NULL FROM kuboard.kb_u_user WHERE id='{uid_m}'")
    check("T3 影子行内容一致（密码 NULL）", norm(row_o) == norm(row_m), f"orig={row_o} mine={row_m}")

    # T4 重复登录不重复建行
    req("POST", ORIG, "/api/login.kuboard.cn/v4/login", body={"username": "webhookuser", "password": wb_pass, "userSource": "webhook"})
    req("POST", MINE, "/api/login.kuboard.cn/v4/login", body={"username": "webhookuser", "password": wb_pass, "userSource": "webhook"})
    cnt_o = sql("SELECT COUNT(*) FROM kuboard_orig.kb_u_user WHERE username='webhookuser' AND source='webhook'")
    cnt_m = sql("SELECT COUNT(*) FROM kuboard.kb_u_user WHERE username='webhookuser' AND source='webhook'")
    check("T4 重复登录行数=1（两侧）", cnt_o == "1" and cnt_m == "1", f"orig={cnt_o} mine={cnt_m}")

    # 绑定影子行到 webhookgroup（kb_user_source='webhook'，两侧对称，uid 用各自影子行 id）
    sql(f"INSERT IGNORE INTO kuboard_orig.kb_u_user_group (id, kb_user_id, kb_user_source, kb_group_id, status, expiry_date, create_time, update_time) VALUES ('webhookug000001', '{uid_o}', 'webhook', 'webhookgrp000001', 'enabled', '2099-12-31', now(), now())")
    sql(f"INSERT IGNORE INTO kuboard.kb_u_user_group (id, kb_user_id, kb_user_source, kb_group_id, status, expiry_date, create_time, update_time) VALUES ('webhookug000001', '{uid_m}', 'webhook', 'webhookgrp000001', 'enabled', '2099-12-31', now(), now())")
    print("shadow binding inserted")

    # T5 错密码 → 500 WebhookMsg
    st_o, b_o = req("POST", ORIG, "/api/login.kuboard.cn/v4/login", body={"username": "webhookuser", "password": wrong_pass, "userSource": "webhook"})
    st_m, b_m = req("POST", MINE, "/api/login.kuboard.cn/v4/login", body={"username": "webhookuser", "password": wrong_pass, "userSource": "webhook"})
    ok = st_o == 500 and st_m == 500 and norm(b_o) == norm(b_m)
    check("T5 错密码 500 信封一致", ok, f"orig={st_o}:{b_o[:150]} mine={st_m}:{b_m[:150]}")

    # T6 未知用户（code 2 + hideUserNotFoundExceptions）→ 500 Webhook: BadCredentials
    st_o, b_o = req("POST", ORIG, "/api/login.kuboard.cn/v4/login", body={"username": "noprofile", "password": plain_pass, "userSource": "webhook"})
    st_m, b_m = req("POST", MINE, "/api/login.kuboard.cn/v4/login", body={"username": "noprofile", "password": plain_pass, "userSource": "webhook"})
    ok = st_o == 500 and st_m == 500 and norm(b_o) == norm(b_m)
    check("T6 未知用户 500 一致", ok, f"orig={st_o}:{b_o[:150]} mine={st_m}:{b_m[:150]}")

    # T7 webhook 服务 500 → 502 WebhookError（形态对拍）
    st_o, b_o = req("POST", ORIG, "/api/login.kuboard.cn/v4/login", body={"username": "boomuser", "password": plain_pass, "userSource": "webhook"})
    st_m, b_m = req("POST", MINE, "/api/login.kuboard.cn/v4/login", body={"username": "boomuser", "password": plain_pass, "userSource": "webhook"})
    ok = st_o == st_m == 502 and norm(b_o) == norm(b_m)
    check("T7 webhook 500 → 502 一致", ok, f"orig={st_o}:{b_o[:200]} mine={st_m}:{b_m[:200]} | DIFF: {first_diff(b_o, b_m)}")

    # T8 listUser source=webhook（页信封 + 行形态）
    st_o, b_o = req("GET", ORIG, "/api/auth.kuboard.cn/v4/users?source=webhook&pageNum=1&pageSize=10", token=tok_o)
    st_m, b_m = req("GET", MINE, "/api/auth.kuboard.cn/v4/users?source=webhook&pageNum=1&pageSize=10", token=tok_m)
    ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
    check("T8 listUser 一致", ok, f"DIFF: {first_diff(b_o, b_m)}")

    # T9 excludeGroup 排除绑定用户
    st_o, b_o = req("GET", ORIG, "/api/auth.kuboard.cn/v4/users?source=webhook&pageNum=1&pageSize=10&excludeGroup=webhookgrp000001", token=tok_o)
    st_m, b_m = req("GET", MINE, "/api/auth.kuboard.cn/v4/users?source=webhook&pageNum=1&pageSize=10&excludeGroup=webhookgrp000001", token=tok_m)
    ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
    check("T9 excludeGroup 一致", ok, f"DIFF: {first_diff(b_o, b_m)}")

    # T10 getUserByUid source=webhook（externalGroups）
    st_o, b_o = req("GET", ORIG, f"/api/auth.kuboard.cn/v4/users/{uid_o}?source=webhook", token=tok_o)
    st_m, b_m = req("GET", MINE, f"/api/auth.kuboard.cn/v4/users/{uid_m}?source=webhook", token=tok_m)
    ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
    check("T10 getUserByUid 一致", ok, f"orig={st_o}:{norm(b_o)[:200]} mine={st_m}:{norm(b_m)[:200]}")

    # T11 review-access-rule userSource=webhook（影子行 uid）
    st_o, b_o = req("GET", ORIG, f"/api/auth.kuboard.cn/v4/users/{uid_o}/review-access-rule?userSource=webhook", token=tok_o)
    st_m, b_m = req("GET", MINE, f"/api/auth.kuboard.cn/v4/users/{uid_m}/review-access-rule?userSource=webhook", token=tok_m)
    ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
    check("T11 review-access-rule(webhook) 一致", ok, f"orig={st_o}:{norm(b_o)[:300]} mine={st_m}:{norm(b_m)[:300]}")

    # T12 branch A：uid=webhookuser（username 当 uid 的原版语义）+ userSource=dao
    st_o, b_o = req("GET", ORIG, "/api/auth.kuboard.cn/v4/users/webhookuser/review-access-rule?userSource=dao", token=tok_o)
    st_m, b_m = req("GET", MINE, "/api/auth.kuboard.cn/v4/users/webhookuser/review-access-rule?userSource=dao", token=tok_m)
    ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
    check("T12 branchA(uid=username) 一致", ok, f"orig={st_o}:{norm(b_o)[:300]} mine={st_m}:{norm(b_m)[:300]}")

    # T13 login-menu（webhook JWT → 分支 B 权限合并）
    st_o, b_o = req("POST", ORIG, "/api/login.kuboard.cn/v4/login", body={"username": "webhookuser", "password": wb_pass, "userSource": "webhook"})
    st_m, b_m = req("POST", MINE, "/api/login.kuboard.cn/v4/login", body={"username": "webhookuser", "password": wb_pass, "userSource": "webhook"})
    wt_o = json.loads(b_o).get("data", {}).get("accessToken")
    wt_m = json.loads(b_m).get("data", {}).get("accessToken")
    if wt_o and wt_m:
        st_o, b_o = req("GET", ORIG, "/api/login.kuboard.cn/v4/login-menu", token=wt_o)
        st_m, b_m = req("GET", MINE, "/api/login.kuboard.cn/v4/login-menu", token=wt_m)
        ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
        check("T13 login-menu(webhook) 一致", ok, f"DIFF: {first_diff(b_o, b_m)}")
    else:
        check("T13 login-menu(webhook) 一致", False, f"webhook 登录失败: orig={b_o[:100]} mine={b_m[:100]}")

    # T14 dao 用户 review-access-rule userSource=webhook（非 webhook 用户走分支 B 空结果）
    admin_uid = sql("SELECT id FROM kuboard.kb_u_user WHERE username='admin' LIMIT 1")
    st_o, b_o = req("GET", ORIG, f"/api/auth.kuboard.cn/v4/users/{admin_uid}/review-access-rule?userSource=webhook", token=tok_o)
    st_m, b_m = req("GET", MINE, f"/api/auth.kuboard.cn/v4/users/{admin_uid}/review-access-rule?userSource=webhook", token=tok_m)
    ok = st_o == st_m == 200 and norm(b_o) == norm(b_m)
    check("T14 非webhook用户 userSource=webhook 一致", ok, f"orig={st_o}:{norm(b_o)[:200]} mine={st_m}:{norm(b_m)[:200]}")

def main():
    print("=== ISSUE-005 webhook e2e ===")
    backup_config()
    cleanup_rows()  # 幂等预清理
    tok_o, tok_m = get_token(ORIG), get_token(MINE)
    try:
        apply_webhook_config(ORIG, tok_o, URL_ORIG)
        apply_webhook_config(MINE, tok_m, URL_MINE)
        seed_rows()
        run_matrix(tok_o, tok_m)
    finally:
        cleanup_rows()
        print("=== restore ===")
        restore_ok = restore_config()
        check("T15 配置字节级还原", restore_ok)
    fails = [r for r in results if not r[1]]
    print(f"=== 总计 {len(results)}：PASS {len(results) - len(fails)} / FAIL {len(fails)} ===")
    return 1 if fails else 0

if __name__ == "__main__":
    sys.exit(main())
