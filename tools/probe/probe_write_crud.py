#!/usr/bin/env python3
"""写操作往返（CRUD）契约探针 —— 819 契约 / 168 差分都没覆盖的那一区。

为什么要有这个探针
------------------
* `probe_spa_contract.py`（819 条）的写方法**一律发空体** ⇒ 走的是校验失败分支，
  成功路径零覆盖。
* `diff_probe.py`（168 条）的写路由**一律发 `{"__probe__": true}`** ⇒ 同样是
  「必然校验失败」的 body，只测失败分支。

⇒ 两侧后端**「创建成功 / 更新成功 / 删除成功」的往返语义**从未被任何门禁比对过。
本探针对 Java 原版与 Go 复刻执行**同一条业务脚本**（角色/用户组/绑定关系），
记录每一步的 HTTP 状态与规范化响应体，再逐步比对。

用法
----
    python3 tools/probe/probe_write_crud.py http://127.0.0.1:19080 out.json
    python3 tools/probe/probe_write_crud.py http://127.0.0.1:19080 golden.json \\
            http://127.0.0.1:19090 mine.json --compare

清理说明
--------
本探针在两侧建了角色/用户组/绑定，跑完用 API 删掉。**删除是软删**
（原版与复刻同语义：kb_u_role / kb_u_group 用 `deleted` 标记位）⇒ 行仍在表里，
但对所有 API 与差分不可见（列表查询带 `deleted=0`）。⇒ 每次跑门禁会在表里
留 2 行软删记录（角色 + 用户组）；需要物理清理时按 name 前缀 `kbcrud` 硬删即可。

规范化（两侧可比的前提）
------------------------
* 运行标记 tag → `<TAG>`（两侧同一条逻辑数据，只是 tag 实例不同）
* 本脚本创建出来的 uid → `<uid>`（两侧 uid 必然不同）
* resourceVersion → `<rv>`（CAS 计数器，两实例起点不同；其**语义**单列 facts 比对）
* createTime / updateTime → `<ts>`
"""
import base64
import http.client as httpclient
import json
import random
import string
import sys
import urllib.error
import urllib.request

PASS_B64 = base64.b64encode(b"Kuboard123").decode()

# ---------------------------------------------------------------------------
# 规范化
# ---------------------------------------------------------------------------

VOLATILE_KEYS = {
    "createTime", "updateTime", "lastLoginTime", "expiryDate",
    "healthStatusLastCheckTime",
    # 信封级时间戳（每请求不同）
    "timestamp",
}


def _norm_obj(obj, ctx):
    """递归规范化：uid/tag/rv/时间戳 → 占位符。"""
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if k == "resourceVersion":
                out[k] = "<rv>"
            elif k in VOLATILE_KEYS:
                out[k] = "<ts>"
            elif k == "message" and isinstance(v, str) and "must not be null" in v:
                # 原版的校验消息把多个违规用 ", " 连接，而**顺序是 JVM 哈希序、
                # 逐请求漂移**（同一请求连发两次顺序不同）⇒ 只能按集合比对。
                parts = sorted(p.strip() for p in v.split(", "))
                out[k] = ", ".join(parts)
            else:
                out[k] = _norm_obj(v, ctx)
        return out
    if isinstance(obj, list):
        return [_norm_obj(v, ctx) for v in obj]
    if isinstance(obj, str):
        s = obj.replace(ctx["tag"], "<TAG>")
        for uid in ctx["uids"]:
            if uid and uid in s:
                s = s.replace(uid, "<uid>")
        return s
    return obj


def _norm_body(body, ctx):
    if body is None:
        return None
    try:
        obj = json.loads(body)
    except Exception:  # noqa: BLE001
        return body if body == "" else "<nonjson>"
    return _norm_obj(obj, ctx)


# ---------------------------------------------------------------------------
# HTTP
# ---------------------------------------------------------------------------

def http(method, url, body=None, headers=None, timeout=30):
    data = None
    hdrs = {"Accept": "application/json"}
    if headers:
        hdrs.update(headers)
    if body is not None:
        data = json.dumps(body).encode()
        hdrs["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", "replace")
            try:
                return resp.status, json.loads(raw)
            except json.JSONDecodeError:
                return resp.status, {"__raw__": raw}
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try:
            return e.code, json.loads(raw)
        except json.JSONDecodeError:
            return e.code, {"__raw__": raw}
    except Exception as e:  # noqa: BLE001
        return 0, {"__error__": str(e)}


# ---------------------------------------------------------------------------
# 剧本执行器
# ---------------------------------------------------------------------------

class Scenario:
    def __init__(self, base, tag):
        self.base = base
        self.tag = tag
        self.token = None
        self.steps = []
        self.facts = {}
        self.uids = set()
        self.cleanup = []      # (method, path) 待清理
        self.last_raw = None

    # -- 基础设施 ---------------------------------------------------------
    def _hdr(self):
        h = {"X-Forwarded-For": "10.66.7.9"}
        if self.token:
            h["Authorization"] = "Bearer " + self.token
        return h

    def login(self):
        st, body = http("POST", self.base + "/api/login.kuboard.cn/v4/login",
                        {"username": "admin", "password": PASS_B64,
                         "userSource": "dao"},
                        {"X-Forwarded-For": "10.66.7.9"})
        if st != 200 or not isinstance(body, dict):
            raise SystemExit(f"登录失败 {self.base}: http={st} {str(body)[:200]}")
        self.token = (body.get("data") or {}).get("accessToken")
        if not self.token:
            raise SystemExit(f"登录无令牌 {self.base}: {str(body)[:200]}")
        return self.token

    def call(self, scenario, step, method, path, body=None, note=None, headers=None):
        hdrs = self._hdr()
        if headers:
            hdrs.update(headers)
        st, raw = http(method, self.base + path, body, hdrs)
        ctx = {"tag": self.tag, "uids": self.uids}
        nb = _norm_body(json.dumps(raw, ensure_ascii=False), ctx) if raw is not None else None
        self.last_raw = raw
        self.steps.append({
            "scenario": scenario, "step": step, "method": method, "path": path,
            "status": st, "body": nb, "note": note or "",
        })
        return st, raw

    def fact(self, key, value):
        self.facts[key] = value

    def new_uid(self, raw_body):
        """从创建响应里取 uid 并登记（供后续步骤占位符替换）。"""
        uid = None
        if isinstance(raw_body, dict):
            d = raw_body.get("data")
            if isinstance(d, str) and d:
                uid = d
            elif isinstance(d, dict):
                uid = ((d.get("metadata") or {}).get("uid"))
        if not uid:
            return None
        self.uids.add(uid)
        # 该 uid 是**这一步响应体**的一部分 ⇒ 回填重算归一化（否则本步会假红）
        if self.steps:
            last = self.steps[-1]
            last["body"] = _norm_body(json.dumps(raw_body, ensure_ascii=False),
                                      {"tag": self.tag, "uids": self.uids})
        return uid

    def register_uid(self, uid):
        """登记一个后端生成的 uid，并把**当前步骤**的响应体重算一遍归一化。

        创建类端点有的只回计数（不回 uid）⇒ uid 只能从随后的查询响应里取；
        那一步的响应体在取 uid 之前就已归一化过 ⇒ 这里回填重算。"""
        if not uid:
            return
        self.uids.add(uid)
        if self.steps:
            last = self.steps[-1]
            last["body"] = _norm_body(json.dumps(self.last_raw, ensure_ascii=False),
                                      {"tag": self.tag, "uids": self.uids})

    def cleanup_all(self):
        """按逆序清理本次创建的测试数据，避免污染对照库。"""
        for method, path in reversed(self.cleanup):
            try:
                http(method, self.base + path, None, self._hdr(), timeout=20)
            except Exception:  # noqa: BLE001
                pass


# ---------------------------------------------------------------------------
# 剧本：角色（Role）完整 CRUD 往返
# ---------------------------------------------------------------------------

def scenario_role(sc, defer_delete=False):
    name = sc.tag + "-role"
    api = "/api/auth.kuboard.cn/v4/role"

    body = {
        "metadata": {"name": name},
        "spec": {
            "description": "crud-probe-role-desc-1",
            "scopeType": "kuboard",
            "rules": [{"apiGroup": "", "resource": "cluster", "verbs": ["get", "list"]}],
        },
        "status": {"status": "success"},
        "apiVersion": "auth.kuboard.cn/v4",
        "kind": "Role",
    }
    st, raw = sc.call("role", "01-create", "POST", api, body)
    uid = sc.new_uid(raw)
    sc.cleanup.append(("DELETE", api + "?uid=" + (uid or "")))
    sc.fact("role.create_status", st)
    if not uid:
        sc.fact("role.uid_len", 0)
        return
    sc.fact("role.uid_len", len(uid))
    sc.role_uid = uid

    st, raw = sc.call("role", "02-get", "GET", api + "/" + uid)
    rv1 = None
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        rv1 = (raw["data"].get("metadata") or {}).get("resourceVersion")
    sc.fact("role.get_status", st)
    sc.fact("role.rv_after_create", rv1)

    # name 是 LIKE 匹配（Java: QueryWrapper.like("name", name)）⇒ 用**片段**查
    frag = sc.tag + "-ro"
    st, raw = sc.call("role", "03-list-by-name-like", "GET", api + "?name=" + frag)
    sc.fact("role.list_like_total", _page_total(raw))

    st, raw = sc.call("role", "04-list-by-uid", "GET", api + "?uid=" + uid)
    sc.fact("role.list_uid_total", _page_total(raw))

    # 更新：带 uid + resourceVersion
    upd = {
        "metadata": {"name": name, "uid": uid, "resourceVersion": rv1},
        "spec": {
            "description": "crud-probe-role-desc-2",
            "scopeType": "kuboard",
            "rules": [{"apiGroup": "", "resource": "cluster", "verbs": ["get", "list", "update"]}],
        },
        "status": {"status": "success"},
        "apiVersion": "auth.kuboard.cn/v4",
        "kind": "Role",
    }
    st, raw = sc.call("role", "05-update", "PUT", api + "/" + uid, upd)
    sc.fact("role.update_status", st)

    st, raw = sc.call("role", "06-get-after-update", "GET", api + "/" + uid)
    rv2 = None
    desc2 = None
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        rv2 = (raw["data"].get("metadata") or {}).get("resourceVersion")
        desc2 = ((raw["data"].get("spec") or {}).get("description"))
    sc.fact("role.desc_after_update", desc2)
    sc.fact("role.rv_after_update", rv2)
    sc.fact("role.rv_delta", (rv2 - rv1) if (rv1 is not None and rv2 is not None) else None)

    # 乐观锁：用**过期** resourceVersion 再更新 ⇒ 应失败
    stale = dict(upd)
    stale["metadata"] = dict(upd["metadata"])
    stale["metadata"]["resourceVersion"] = rv1
    st, raw = sc.call("role", "07-update-stale-rv", "PUT", api + "/" + uid, stale)
    sc.fact("role.update_stale_status", st)

    # uid 不匹配 ⇒ 应 400
    mism = dict(upd)
    mism["metadata"] = dict(upd["metadata"])
    mism["metadata"]["uid"] = "someotheruid000"
    st, raw = sc.call("role", "08-update-uid-mismatch", "PUT", api + "/" + uid, mism)
    sc.fact("role.update_mismatch_status", st)

    # 重名创建 ⇒ 看两侧是否都拒
    dup = dict(body)
    st, raw = sc.call("role", "09-create-duplicate", "POST", api, dup)
    sc.fact("role.create_dup_status", st)

    if not defer_delete:
        scenario_role_delete(sc, uid)


def scenario_role_delete(sc, uid):
    api = "/api/auth.kuboard.cn/v4/role"
    frag = sc.tag + "-ro"
    # 删除 ⇒ 返回条数
    st, raw = sc.call("role", "10-delete", "DELETE", api + "?uid=" + uid)
    sc.fact("role.delete_status", st)
    sc.fact("role.delete_count", raw.get("data") if isinstance(raw, dict) else None)

    st, raw = sc.call("role", "11-get-after-delete", "GET", api + "/" + uid)
    sc.fact("role.get_after_delete_status", st)

    # 删除后再查列表 ⇒ 应查不到
    st, raw = sc.call("role", "12-list-after-delete", "GET", api + "?name=" + frag)
    sc.fact("role.list_after_delete_total", _page_total(raw))


def _page_total(raw):
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        return raw["data"].get("total")
    return None


# ---------------------------------------------------------------------------
# 剧本：用户组（Group）完整 CRUD 往返
# ---------------------------------------------------------------------------

def scenario_group(sc, defer_delete=False):
    name = sc.tag + "-group"
    api = "/api/auth.kuboard.cn/v4/group"

    body = {
        "metadata": {"name": name},
        "spec": {"description": "crud-probe-group-desc-1"},
        "status": {"status": "enabled"},
        "apiVersion": "auth.kuboard.cn/v4",
        "kind": "Group",
    }
    st, raw = sc.call("group", "01-create", "POST", api, body)
    uid = sc.new_uid(raw)
    sc.cleanup.append(("DELETE", api + "?uid=" + (uid or "")))
    sc.fact("group.create_status", st)
    if not uid:
        sc.fact("group.uid_len", 0)
        return
    sc.fact("group.uid_len", len(uid))
    sc.group_uid = uid

    st, raw = sc.call("group", "02-get", "GET", api + "/" + uid)
    rv1 = None
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        rv1 = (raw["data"].get("metadata") or {}).get("resourceVersion")
    sc.fact("group.get_status", st)
    sc.fact("group.rv_after_create", rv1)

    st, raw = sc.call("group", "03-list-by-name", "GET", api + "?name=" + sc.tag)
    sc.fact("group.list_name_total", _page_total(raw))

    upd = {
        "metadata": {"name": name, "uid": uid, "resourceVersion": rv1},
        "spec": {"description": "crud-probe-group-desc-2"},
        "status": {"status": "enabled"},
        "apiVersion": "auth.kuboard.cn/v4",
        "kind": "Group",
    }
    st, raw = sc.call("group", "04-update", "PUT", api + "/" + uid, upd)
    sc.fact("group.update_status", st)

    st, raw = sc.call("group", "05-get-after-update", "GET", api + "/" + uid)
    rv2 = None
    desc2 = None
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        rv2 = (raw["data"].get("metadata") or {}).get("resourceVersion")
        desc2 = ((raw["data"].get("spec") or {}).get("description"))
    sc.fact("group.desc_after_update", desc2)
    sc.fact("group.rv_delta", (rv2 - rv1) if (rv1 is not None and rv2 is not None) else None)

    if not defer_delete:
        scenario_group_delete(sc, uid)


def scenario_group_delete(sc, uid):
    api = "/api/auth.kuboard.cn/v4/group"
    st, raw = sc.call("group", "06-delete", "DELETE", api + "?uid=" + uid)
    sc.fact("group.delete_status", st)
    sc.fact("group.delete_count", raw.get("data") if isinstance(raw, dict) else None)

    st, raw = sc.call("group", "07-get-after-delete", "GET", api + "/" + uid)
    sc.fact("group.get_after_delete_status", st)


# ---------------------------------------------------------------------------
# 剧本：用户组-角色绑定（GroupRole）
# ---------------------------------------------------------------------------

def scenario_group_role(sc, group_uid, role_uid):
    api = "/api/auth.kuboard.cn/v4/group-role"
    body = [{"roleId": role_uid, "groupId": group_uid}]
    st, raw = sc.call("group-role", "01-create-binding", "POST", api, body)
    sc.fact("grouprole.create_status", st)
    sc.fact("grouprole.create_count", raw.get("data") if isinstance(raw, dict) else None)

    st, raw = sc.call("group-role", "02-list-by-group", "GET", api + "?groupUid=" + group_uid)
    sc.fact("grouprole.list_group_total", _page_total(raw))
    sc.fact("grouprole.list_group_has_binding", _has_binding(raw, role_uid, group_uid))

    st, raw = sc.call("group-role", "03-list-by-role", "GET", api + "?roleUid=" + role_uid)
    sc.fact("grouprole.list_role_total", _page_total(raw))

    # 绑定 id：从列表里取
    bid = None
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        for it in raw["data"].get("list") or []:
            if isinstance(it, dict) and it.get("id"):
                bid = it["id"]
                break
    if bid:
        sc.register_uid(bid)
        sc.cleanup.append(("DELETE", api + "?uid=" + bid))
        st, raw = sc.call("group-role", "04-delete-binding", "DELETE", api + "?uid=" + bid)
        sc.fact("grouprole.delete_status", st)
        sc.fact("grouprole.delete_count", raw.get("data") if isinstance(raw, dict) else None)

    st, raw = sc.call("group-role", "05-list-after-delete", "GET", api + "?roleUid=" + role_uid)
    sc.fact("grouprole.list_after_delete_total", _page_total(raw))


def _has_binding(raw, role_uid, group_uid):
    if not (isinstance(raw, dict) and isinstance(raw.get("data"), dict)):
        return None
    for it in raw["data"].get("list") or []:
        if not isinstance(it, dict):
            continue
        if it.get("kbRoleId") == role_uid and it.get("kbGroupId") == group_uid:
            return True
    return False


# ---------------------------------------------------------------------------
# 剧本：用户-用户组绑定（UserGroup）
# ---------------------------------------------------------------------------

def scenario_user_group(sc, group_uid, user_uid):
    api = "/api/auth.kuboard.cn/v4/user-group"
    body = [{
        "userSource": "dao",
        "userId": user_uid,
        "groupId": group_uid,
        "expiryDate": "2030-01-01T00:00:00.000Z",
    }]
    st, raw = sc.call("user-group", "01-create-binding", "POST", api, [body[0]])
    sc.fact("usergroup.create_status", st)
    sc.fact("usergroup.create_count", raw.get("data") if isinstance(raw, dict) else None)

    st, raw = sc.call("user-group", "02-list-by-group", "GET", api + "?groupUid=" + group_uid)
    sc.fact("usergroup.list_group_total", _page_total(raw))
    sc.fact("usergroup.list_group_has_binding", _has_user_binding(raw, user_uid, group_uid))

    bid = None
    if isinstance(raw, dict) and isinstance(raw.get("data"), dict):
        for it in raw["data"].get("list") or []:
            if isinstance(it, dict) and it.get("id"):
                bid = it["id"]
                break
    if bid:
        sc.register_uid(bid)
        sc.cleanup.append(("DELETE", api + "?uid=" + bid))
        st, raw = sc.call("user-group", "03-delete-binding", "DELETE", api + "?uid=" + bid)
        sc.fact("usergroup.delete_status", st)
        sc.fact("usergroup.delete_count", raw.get("data") if isinstance(raw, dict) else None)

    st, raw = sc.call("user-group", "04-list-after-delete", "GET", api + "?groupUid=" + group_uid)
    sc.fact("usergroup.list_after_delete_total", _page_total(raw))


def _has_user_binding(raw, user_uid, group_uid):
    if not (isinstance(raw, dict) and isinstance(raw.get("data"), dict)):
        return None
    for it in raw["data"].get("list") or []:
        if not isinstance(it, dict):
            continue
        if it.get("kbUserId") == user_uid and it.get("kbGroupId") == group_uid:
            return True
    return False


# http_ct 用 http.client 发请求：**能真正不发 Content-Type 头**。
#
# ⚠️ urllib 陷阱：只要 body 非空且未显式指定，urllib 会自动补
#    "Content-Type: application/x-www-form-urlencoded" ⇒ 「无 CT」这个用例
#    根本测不出来（2026-11-29 踩过：矩阵第一版把「无 CT」测成了「表单 CT」）。
def http_ct(method, url, body=None, headers=None, timeout=30):
    from urllib.parse import urlsplit
    parts = urlsplit(url)
    conn = httpclient.HTTPConnection(parts.hostname, parts.port or 80, timeout=timeout)
    hdrs = {"Accept": "application/json"}
    if headers:
        for k, v in headers.items():
            if v is None:
                continue  # None ⇒ 这个头**不下发**
            hdrs[k] = v
    data = None
    if body is not None:
        data = json.dumps(body).encode()
    conn.request(method, parts.path or "/", body=data, headers=hdrs)
    resp = conn.getresponse()
    raw = resp.read().decode("utf-8", "replace")
    status = resp.status
    conn.close()
    try:
        return status, json.loads(raw)
    except json.JSONDecodeError:
        return status, {"__raw__": raw}


# ---------------------------------------------------------------------------
# 剧本：边界语义（列表体 + Content-Type 矩阵）
#
# 这批用例锁住 2026-11-29 深度测试发现的四条语义差异：
#   · 列表体必须是**顶层 JSON 数组**（包裹形态 ⇒ 400）
#   · 列表体的 @NotNull 违规 ⇒ **400 + KuboardResponse 信封**（不是 ProblemDetail）
#   · Jackson 标量强转（number ⇒ 字符串）
#   · 非 JSON 的 Content-Type ⇒ **415**（原版对 @RequestBody 端点一律如此）
# ---------------------------------------------------------------------------

def scenario_edge(sc):
    gr = "/api/auth.kuboard.cn/v4/group-role"
    ug = "/api/auth.kuboard.cn/v4/user-group"
    role = "/api/auth.kuboard.cn/v4/role"

    # ---- 列表体语义 ----
    cases = [
        ("list-empty-array", gr, []),
        ("list-missing-field", gr, [{"roleId": "nonexistent-role"}]),
        ("list-non-object", gr, ["str"]),
        ("list-wrapped-object", gr, {"body": [{"roleId": "x", "groupId": "y"}]}),
        ("list-number-coerce", gr, [{"roleId": 1, "groupId": 2}]),
        ("list-null-element", gr, [None]),
        ("ug-missing-fields", ug, [{"userSource": "dao"}]),
        ("ug-bad-date", ug, [{"userSource": "dao", "userId": "u", "groupId": "g",
                              "expiryDate": "bad-date"}]),
        # ⚠️ epoch 毫秒形态**不进本门**：原版的 Date 解析非线程安全 ⇒
        # 同一请求时通时不通（实测：单独连发 3 次接受、混在批量里连续拒绝）
        # ⇒ 拿它做差分必然假红。实现侧按 Jackson 文档语义接受（见 ISSUE-073 ⑲.10）。
        ("ug-date-no-millis", ug, [{"userSource": "dao", "userId": "u", "groupId": "g",
                                    "expiryDate": "2030-01-01T00:00:00Z"}]),
        ("ug-date-no-zone", ug, [{"userSource": "dao", "userId": "u", "groupId": "g",
                                  "expiryDate": "2030-01-01T00:00:00.000"}]),
        ("ug-second-bad", ug, [{"userSource": "dao", "userId": "u", "groupId": "g",
                                "expiryDate": "2030-01-01T00:00:00.000Z"},
                               {"userSource": "dao"}]),
    ]
    for label, path, body in cases:
        st, raw = sc.call("edge", label, "POST", path, body)
        sc.fact("edge." + label, st)

    # ---- Content-Type 矩阵（原版对 @RequestBody 端点：非 JSON 一律 415）----
    ct_cases = [
        ("ct-absent", None),
        ("ct-empty", ""),
        ("ct-form", "application/x-www-form-urlencoded"),
        ("ct-text", "text/plain"),
        ("ct-json", "application/json"),
    ]
    for label, ct in ct_cases:
        hdrs = dict(sc._hdr())
        if ct is None:
            hdrs["Content-Type"] = None  # ⇒ 真正不发这个头
        else:
            hdrs["Content-Type"] = ct
        st, raw = http_ct("POST", sc.base + role, {}, hdrs)
        sc.steps.append({
            "scenario": "edge", "step": label, "method": "POST", "path": role,
            "status": st, "body": _norm_body(json.dumps(raw, ensure_ascii=False),
                                            {"tag": sc.tag, "uids": sc.uids}),
            "note": "",
        })
        sc.fact("edge." + label, st)


# ---------------------------------------------------------------------------
# 取 admin 用户 uid（绑定场景需要）
# ---------------------------------------------------------------------------

def admin_uid(sc):
    st, raw = http("GET", sc.base + "/api/auth.kuboard.cn/v4/users?name=admin&pageSize=100",
                   None, sc._hdr())
    if not (isinstance(raw, dict) and isinstance(raw.get("data"), dict)):
        return None
    for it in raw["data"].get("list") or []:
        if not isinstance(it, dict):
            continue
        md = it.get("metadata") or {}
        if md.get("name") == "admin":
            return md.get("uid")
    return None


# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------

def collect(base, tag):
    sc = Scenario(base, tag)
    sc.login()
    try:
        scenario_role(sc, defer_delete=True)
        scenario_group(sc, defer_delete=True)
        # 绑定场景需要 role/group uid（各自剧本末尾已删 ⇒ 用创建时留下的引用）
        role_uid = sc.role_uid
        group_uid = sc.group_uid
        user_uid = admin_uid(sc)
        sc.fact("bind.role_uid_found", bool(role_uid))
        sc.fact("bind.group_uid_found", bool(group_uid))
        sc.fact("bind.admin_uid_found", bool(user_uid))
        if role_uid and group_uid:
            scenario_group_role(sc, role_uid, group_uid)
        if group_uid and user_uid:
            scenario_user_group(sc, group_uid, user_uid)
        scenario_edge(sc)
        # 绑定做完后才删角色/组（绑定需要它们存在）
        if role_uid:
            scenario_role_delete(sc, role_uid)
        if group_uid:
            scenario_group_delete(sc, group_uid)
    finally:
        sc.cleanup_all()
    return {"tag": tag, "steps": sc.steps, "facts": sc.facts}


def _find_uid(sc, path, suffix):
    st, raw = http("GET", sc.base + path, None, sc._hdr())
    if not (isinstance(raw, dict) and isinstance(raw.get("data"), dict)):
        return None
    for it in raw["data"].get("list") or []:
        if not isinstance(it, dict):
            continue
        md = it.get("metadata") or {}
        if md.get("name", "").endswith(suffix):
            return md.get("uid")
    return None


def compare(file_a, file_b, base_a, base_b):
    a = json.load(open(file_a))
    b = json.load(open(file_b))
    sa = a.get("steps") or []
    sb = b.get("steps") or []
    ka = {(s["scenario"], s["step"]): s for s in sa}
    kb = {(s["scenario"], s["step"]): s for s in sb}
    keys = sorted(set(ka) | set(kb))
    bad = 0
    for k in keys:
        ra, rb = ka.get(k), kb.get(k)
        if ra is None or rb is None:
            bad += 1
            side = "仅复刻有" if ra is None else "仅原版有"
            print(f"### MISSING {k[0]}/{k[1]}: {side}此步骤")
            continue
        if ra["status"] != rb["status"]:
            bad += 1
            print(f"### MISMATCH {k[0]}/{k[1]}  HTTP {ra['status']} vs {rb['status']}")
            print(f"  A({base_a}) body: {json.dumps(ra['body'], ensure_ascii=False)[:600]}")
            print(f"  B({base_b}) body: {json.dumps(rb['body'], ensure_ascii=False)[:600]}")
        elif ra["body"] != rb["body"]:
            bad += 1
            print(f"### MISMATCH {k[0]}/{k[1]}  状态码相同({ra['status']})但响应体不同")
            print(f"  A({base_a}) body: {json.dumps(ra['body'], ensure_ascii=False)[:600]}")
            print(f"  B({base_b}) body: {json.dumps(rb['body'], ensure_ascii=False)[:600]}")
    fa, fb = a.get("facts") or {}, b.get("facts") or {}
    fkeys = sorted(set(fa) | set(fb))
    fbad = 0
    for k in fkeys:
        va, vb = fa.get(k), fb.get(k)
        if va != vb:
            fbad += 1
            print(f"### FACT-MISMATCH {k}: 原版={va!r} 复刻={vb!r}")
    print(f"\nSTEP_TOTAL={len(keys)} STEP_MISMATCH={bad} FACT_MISMATCH={fbad}")
    return 0 if (bad == 0 and fbad == 0) else 1


def main():
    args = sys.argv[1:]
    if "--compare" in args:
        args = [a for a in args if a != "--compare"]
        base_a, file_a, base_b, file_b = args
        sys.exit(compare(file_a, file_b, base_a, base_b))
    base, outfile = args[0], args[1]
    tag = args[2] if len(args) > 2 else "kbcrud" + "".join(
        random.choice(string.ascii_lowercase) for _ in range(6))
    data = collect(base, tag)
    json.dump(data, open(outfile, "w"), ensure_ascii=False, indent=1)
    print(f"saved {len(data['steps'])} steps -> {outfile}")


if __name__ == "__main__":
    main()
