#!/usr/bin/env python3
"""验证矩阵探针 —— auth 域 Bean 校验语义 + CD 域 Content-Type 语义。

为什么要有这个探针
------------------
* ISSUE-074：各 auth 写端点「缺字段」的结局**各不相同**（400 ProblemDetail /
  400 信封 / 500 数据库错误 / 200 成功），取决于各 DTO 的 @NotNull 约束与
  数据库列约束 ⇒ 必须逐端点实测，不能一刀切。
* ISSUE-075：CD 域的 Content-Type 语义由 **AuditFilter + 消息转换器** 两段决定：
  AuditFilter 只在「CT 缺席 或 CT 含 text/json」时才读体（缺字段 ⇒ NPE ⇒ 500），
  否则跳过 ⇒ 直接落消息转换器的 415 ⇒ CT 门并非恒不可达。

用法
----
    python3 tools/probe/probe_validation_matrix.py http://127.0.0.1:19080 out.json
    python3 tools/probe/probe_validation_matrix.py --compare a.json b.json

占位符
------
    路径与请求体里的 @@CASE_ID@@ 会被替换成该用例返回的 uid
    （成功创建时 data 就是 uid）⇒ 用来做「先建后改」的往返。

清理说明
--------
成功的创建会在库里留下 name 以 kbvm 开头的行（角色/用户组/用户）。
需要物理清理时按 name 前缀 kbvm 硬删 kb_u_role / kb_u_group / kb_u_user
（两侧 kuboard 与 kuboard_orig 库都要清）；标量强转那两档的角色名会变成
数字串 987654321 ⇒ 一并按该名字硬删。
"""
import base64
import http.client as httpclient
import json
import sys
import urllib.parse

PASS_B64 = base64.b64encode(b"Kuboard123").decode()
TAG = "kbvm"

VALID_ROLE_SPEC = {
    "description": "d",
    "scopeType": "kuboard",
    "rules": [],
}
VALID_USER_SPEC = {
    "fullName": "kbvm full",
    "email": "kbvm@example.com",
    "source": "dao",
    "userExpiryDate": "2030-01-01T00:00:00.000+08:00",
}

AUTH = "/api/auth.kuboard.cn/v4"
LOGIN = "/api/login.kuboard.cn/v4"
CD = "/api/cd.kuboard.cn/v4"


def req(base, method, path, body=None, ct="application/json", token=None, timeout=25):
    """发一个请求，Content-Type 头完全可控（absent / 空串 / 具体值）。"""
    u = urllib.parse.urlsplit(base)
    conn = httpclient.HTTPConnection(u.hostname, u.port or 80, timeout=timeout)
    hdrs = {"Accept": "application/json", "X-Forwarded-For": "10.66.7.9"}
    if token:
        hdrs["Authorization"] = "Bearer " + token
    data = None
    if body is not None:
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
    if ct != "absent":
        hdrs["Content-Type"] = ct
    try:
        conn.request(method, path, body=data, headers=hdrs)
        resp = conn.getresponse()
        raw = resp.read().decode("utf-8", "replace")
        return resp.status, raw
    finally:
        conn.close()


def login(base):
    st, raw = req(base, "POST", LOGIN + "/login",
                  {"username": "admin", "password": PASS_B64, "userSource": "dao"})
    if st != 200:
        raise SystemExit("登录失败 " + base + " http=" + str(st) + " " + raw[:200])
    return json.loads(raw)["data"]["accessToken"]


def cases():
    """返回 [(case_id, method, path, body, ct)]。"""
    out = []

    def add(cid, method, path, body, ct="application/json"):
        out.append((cid, method, path, body, ct))

    # ---- auth 域：role ----
    add("A_ROLE_01_empty", "POST", AUTH + "/role", {})
    add("A_ROLE_02_meta_empty", "POST", AUTH + "/role", {"metadata": {}})
    add("A_ROLE_03_meta_null", "POST", AUTH + "/role", {"metadata": None})
    add("A_ROLE_04_spec_empty", "POST", AUTH + "/role",
        {"metadata": {"name": TAG + "-role-04"}, "spec": {}})
    add("A_ROLE_05_spec_desc", "POST", AUTH + "/role",
        {"metadata": {"name": TAG + "-role-05"}, "spec": {"description": "d"}})
    add("A_ROLE_06_spec_ok", "POST", AUTH + "/role",
        {"metadata": {"name": TAG + "-role-06"},
         "spec": {"description": "d", "scopeType": "kuboard"}})
    add("A_ROLE_07_full", "POST", AUTH + "/role",
        {"metadata": {"name": TAG + "-role-07"}, "spec": VALID_ROLE_SPEC})
    add("A_ROLE_08_status_null", "POST", AUTH + "/role",
        {"metadata": {"name": TAG + "-role-08"}, "spec": VALID_ROLE_SPEC,
         "status": None})
    add("A_ROLE_09_name_null", "POST", AUTH + "/role",
        {"metadata": {"name": None}, "spec": VALID_ROLE_SPEC})
    add("A_ROLE_10_update", "PUT", AUTH + "/role/@@A_ROLE_07_full@@",
        {"metadata": {"name": TAG + "-role-07"}, "spec": VALID_ROLE_SPEC})
    # 更新路径：原版 RoleService.updateRole **不写 name/scope_type**
    # ⇒ 改名不生效 ⇒ 随后 GET 看到的仍是旧名。
    add("A_ROLE_11_update_rename", "PUT", AUTH + "/role/@@A_ROLE_07_full@@",
        {"metadata": {"uid": "@@A_ROLE_07_full@@", "resourceVersion": 0,
                      "name": TAG + "-role-07-renamed"},
         "spec": VALID_ROLE_SPEC})
    add("A_ROLE_12_get_after_rename", "GET", AUTH + "/role/@@A_ROLE_07_full@@", None, "absent")

    # ---- auth 域：group ----
    add("A_GROUP_01_empty", "POST", AUTH + "/group", {})
    add("A_GROUP_02_meta_empty", "POST", AUTH + "/group", {"metadata": {}})
    add("A_GROUP_03_meta_null", "POST", AUTH + "/group", {"metadata": None})
    add("A_GROUP_04_meta_name", "POST", AUTH + "/group",
        {"metadata": {"name": TAG + "-grp-04"}})
    add("A_GROUP_05_spec_desc", "POST", AUTH + "/group",
        {"metadata": {"name": TAG + "-grp-05"}, "spec": {"description": "d"}})
    add("A_GROUP_06_spec_null", "POST", AUTH + "/group",
        {"metadata": {"name": TAG + "-grp-06"}, "spec": None})
    add("A_GROUP_07_status_null", "POST", AUTH + "/group",
        {"metadata": {"name": TAG + "-grp-07"}, "status": None})
    add("A_GROUP_08_update", "PUT", AUTH + "/group/@@A_GROUP_04_meta_name@@",
        {"metadata": {"name": TAG + "-grp-04"}, "spec": {"description": "d2"}})
    add("A_GROUP_09_update_rename", "PUT", AUTH + "/group/@@A_GROUP_04_meta_name@@",
        {"metadata": {"uid": "@@A_GROUP_04_meta_name@@", "resourceVersion": 0,
                      "name": TAG + "-grp-04-renamed"},
         "spec": {"description": "d2"}})
    add("A_GROUP_10_get_after_rename", "GET", AUTH + "/group/@@A_GROUP_04_meta_name@@", None, "absent")

    # ---- auth 域：users ----
    add("A_USER_01_empty", "POST", AUTH + "/users", {})
    add("A_USER_02_meta_empty", "POST", AUTH + "/users", {"metadata": {}})
    add("A_USER_03_meta_null", "POST", AUTH + "/users", {"metadata": None})
    add("A_USER_04_spec_empty", "POST", AUTH + "/users",
        {"metadata": {"name": TAG + "-user-04"}, "spec": {}})
    add("A_USER_05_full", "POST", AUTH + "/users",
        {"metadata": {"name": TAG + "-user-05"}, "spec": VALID_USER_SPEC})
    add("A_USER_06_no_name", "POST", AUTH + "/users",
        {"metadata": {}, "spec": VALID_USER_SPEC})
    add("A_USER_07_name_null", "POST", AUTH + "/users",
        {"metadata": {"name": None}, "spec": VALID_USER_SPEC})
    # Jackson 标量强转：number/boolean ⇒ String（原版 Jackson 宽松绑定）
    add("A_USER_08_email_number", "POST", AUTH + "/users",
        {"metadata": {"name": TAG + "-user-08"},
         "spec": dict(VALID_USER_SPEC, email=987654321)})
    add("A_ROLE_13_name_number", "POST", AUTH + "/role",
        {"metadata": {"name": 987654321}, "spec": VALID_ROLE_SPEC})

    # ---- 重复名（唯一索引冲突）路径 ----
    add("A_ROLE_14_dup_name", "POST", AUTH + "/role",
        {"metadata": {"name": TAG + "-role-07"}, "spec": VALID_ROLE_SPEC})
    add("A_GROUP_09_dup_name", "POST", AUTH + "/group",
        {"metadata": {"name": TAG + "-grp-04"}})
    add("A_USER_09_dup_name", "POST", AUTH + "/users",
        {"metadata": {"name": TAG + "-user-05"}, "spec": VALID_USER_SPEC})

    # ---- auth 域：user-key-secret ----
    add("A_UKS_01_empty", "POST", LOGIN + "/user-key-secret", {})
    add("A_UKS_02_meta_empty", "POST", LOGIN + "/user-key-secret", {"metadata": {}})
    add("A_UKS_03_meta_name", "POST", LOGIN + "/user-key-secret",
        {"metadata": {"name": TAG + "-uk-03"}})

    # ---- login 域：Content-Type 矩阵 ----
    # 凭据必须合法：原版登录失败会计入 password_try_count（5 次/60 分钟锁账号）。
    login_body = {"username": "admin", "password": PASS_B64, "userSource": "dao"}
    add("L_LOGIN_01_no_ct_no_body", "POST", LOGIN + "/login", None, "absent")
    add("L_LOGIN_02_empty_ct_no_body", "POST", LOGIN + "/login", None, "")
    add("L_LOGIN_03_no_ct_body", "POST", LOGIN + "/login", login_body, "absent")
    add("L_LOGIN_04_empty_ct_body", "POST", LOGIN + "/login", login_body, "")
    add("L_LOGIN_05_text_ct_body", "POST", LOGIN + "/login", login_body, "text/plain")
    add("L_LOGIN_06_form_ct_body", "POST", LOGIN + "/login", login_body,
        "application/x-www-form-urlencoded")
    add("L_LOGIN_07_json_body", "POST", LOGIN + "/login", login_body, "application/json")

    # ---- CT 取值矩阵：可解析 / 不可解析 / 大小写 / 参数形态 ----
    for cname, ctval in [
        ("unparsable_word", "empty"),
        ("unparsable_text", "text"),
        ("parsable_custom", "foo/bar"),
        ("json_upper", "APPLICATION/JSON"),
        ("json_space_param", "application/json; charset=utf-8"),
        ("vnd_json_param", "application/vnd.api+json;charset=utf-8"),
        ("json_bad_param", "application/json;;"),
        ("param_no_eq", "application/json;foo"),
        ("param_no_value", "application/json;charset"),
        ("empty_subtype", "application/"),
        ("empty_type", "/json"),
        ("trailing_space", "application/json "),
        ("slash_only", "/"),
    ]:
        add("T_ROLE_CT_" + cname, "POST", AUTH + "/role",
            {"metadata": {"name": TAG + "-ct-" + cname}, "spec": VALID_ROLE_SPEC}, ctval)

    # ---- CD 域：Content-Type × 请求体 矩阵 ----
    cts = [
        ("absent", "absent"),
        ("empty", ""),
        ("json", "application/json"),
        ("json_charset", "application/json;charset=UTF-8"),
        ("vnd_json", "application/vnd.kuboard+json"),
        ("text", "text/plain"),
        ("form", "application/x-www-form-urlencoded"),
        ("octet", "application/octet-stream"),
    ]
    bodies = [
        ("full", {"cluster": TAG + "-cluster", "namespace": "default",
                  "kind": "deployment", "name": "nope"}),
        ("missing", {"cluster": TAG + "-cluster"}),
        ("notjson", b"hello"),
    ]
    for bname, body in bodies:
        for cname, ct in cts:
            add("C_" + bname + "_" + cname, "POST", CD + "/update-image-tag", body, ct)
    return out


def norm(raw, uids):
    """规范化：tag/uid/时间戳 → 占位符。"""
    try:
        obj = json.loads(raw)
    except Exception:  # noqa: BLE001
        s = raw
        for u in uids:
            s = s.replace(u, "<uid>")
        return s.replace(TAG, "<TAG>") if s else s

    def walk(o):
        if isinstance(o, dict):
            r = {}
            for k, v in o.items():
                if k in ("timestamp", "createTime", "updateTime", "lastLoginTime"):
                    r[k] = "<ts>"
                elif k == "tokenId":
                    # 登录令牌 id 每次随机 ⇒ 两侧必然不同
                    r[k] = "<tokenid>"
                else:
                    r[k] = walk(v)
            return r
        if isinstance(o, list):
            return [walk(x) for x in o]
        if isinstance(o, str):
            s = o.replace(TAG, "<TAG>")
            for u in uids:
                if u and u in s:
                    s = s.replace(u, "<uid>")
            # JWT / 长令牌：两侧必然不同（jti/iat/exp 随机）⇒ 归一
            if len(s) > 100 and s.count(".") >= 2:
                return "<token>"
            return s
        return o

    return walk(obj)


def resolve(text, results):
    """把 @@CASE_ID@@ 替换成该用例返回的 uid。"""
    while "@@" in text:
        ref = text.split("@@")[1].split("@@")[0]
        val = None
        for r in results:
            if r["id"] == ref:
                val = r.get("uid")
        text = text.replace("@@" + ref + "@@", val if val else "missing")
    return text


def run(base):
    token = login(base)
    uids = []
    results = []
    for cid, method, path, body, ct in cases():
        real_path = resolve(path, results)
        real_body = body
        if body is not None and not isinstance(body, bytes) and "@@" in json.dumps(body):
            real_body = json.loads(resolve(json.dumps(body), results))
        st, raw = req(base, method, real_path, real_body, ct, token)
        try:
            parsed = json.loads(raw)
        except Exception:  # noqa: BLE001
            parsed = None
        uid = None
        if isinstance(parsed, dict):
            data = parsed.get("data")
            if isinstance(data, str) and data:
                uid = data
        if uid:
            uids.append(uid)
        results.append({
            "id": cid, "method": method, "path": real_path, "ct": ct,
            "status": st, "uid": uid, "body": norm(raw, uids),
        })
        print("%-28s %-4s %-3s %s" % (cid, method, st, str(results[-1]["body"])[:150]))
    return {"base": base, "cases": results}


def compare(pa, pb):
    a = json.load(open(pa))
    b = json.load(open(pb))
    ma = {c["id"]: c for c in a["cases"]}
    mb = {c["id"]: c for c in b["cases"]}
    bad = 0
    for cid in ma:
        ca, cb = ma[cid], mb.get(cid)
        if cb is None:
            print("MISSING " + cid)
            bad += 1
            continue
        if ca["status"] != cb["status"] or ca["body"] != cb["body"]:
            bad += 1
            print("MISMATCH " + cid)
            print("   orig: " + str(ca["status"]) + " " + json.dumps(ca["body"], ensure_ascii=False)[:400])
            print("   mine: " + str(cb["status"]) + " " + json.dumps(cb["body"], ensure_ascii=False)[:400])
    print("CASE_TOTAL=" + str(len(ma)) + " CASE_MISMATCH=" + str(bad))
    return 1 if bad else 0


def main():
    args = sys.argv[1:]
    if args and args[0] == "--compare":
        sys.exit(compare(args[1], args[2]))
    res = run(args[0])
    with open(args[1], "w") as f:
        json.dump(res, f, ensure_ascii=False, indent=1)


if __name__ == "__main__":
    main()
