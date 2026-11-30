#!/usr/bin/env python3
"""query 参数语义差分探针。

背景（2026-11-29 第十一轮盘点结论）：
  · 168 路由差分探针**只替换路径变量，从不发 query** ⇒
    60 条带 query 参数的路由（239 个参数、45 个必填、25 个带 @Min/@Max、
    23 个日期型、24 个枚举型）的 query 语义**从未被任何门禁比对过**。

本探针对每条带 query 的路由构造多组 query 取值，打到原版与复刻，比对
**HTTP 状态**与**响应指纹**（错误文案 / 信封键 / 分页计数 / 列表长度）。

用法：
    python3 tools/probe/probe_query_semantics.py <base> <out.json>
    python3 tools/probe/probe_query_semantics.py --compare a.json b.json
"""
import argparse, base64, json, re, sys, urllib.error, urllib.request
from pathlib import Path

SPEC = Path(__file__).resolve().parent / "golden" / "query_spec.json"

PATH_VALUES = {
    "clusterId": "nonexistent-cluster",
    "clusterIdOrName": "nonexistent-cluster",
    "uid": "nonexistent-uid",
    "ns": "default",
    "namespace": "default",
    "name": "nonexistent-name",
    "id": "nonexistent-id",
    "podName": "nonexistent-pod",
    "planId": "nonexistent-plan",
    "sessionId": "nonexistent-session",
    "revision": "1",
    "port": "80",
    "protocol": "tcp",
    "repo": "default",
    "resource": "pods",
    "kind": "Pod",
    "path": "nonexistent",
    "proxy": "nonexistent",
}

VOLATILE_KEYS = {"timestamp", "accessToken", "tokenId", "jti", "authTimeAndSign",
                 "createTime", "updateTime", "startTime", "endTime", "exportTime",
                 "sessionId", "ts", "requestTime", "lastLoginTime"}

# 环境性归一：MySQL 报错文案里带**库名**（两库名不同 ⇒ 必然不等）。
# 例："Table 'kuboard_orig.kb_audit_event_202601' doesn't exist"
#     vs "Table 'kb_audit_event_202601' doesn't exist"
# ⇒ 这类差异是部署形态造成的，不是行为差异 ⇒ 比对前归一。
DB_NAME_RE = re.compile(r"'(?:kuboard_orig|kuboard)\.")


def http(method, url, body=None, headers=None, timeout=30):
    hdrs = {"Accept": "application/json"}
    if headers:
        hdrs.update(headers)
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        hdrs.setdefault("Content-Type", "application/json")
    req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read()
            try:
                return resp.status, json.loads(raw)
            except Exception:
                return resp.status, {"__raw__": raw.decode("utf-8", "replace")[:400]}
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {"__raw__": raw.decode("utf-8", "replace")[:400]}
    except Exception as e:
        return 0, {"__err__": str(e)}


def login(base, username="admin", password="Kuboard123"):
    st, body = http("POST", base + "/api/login.kuboard.cn/v4/login",
                    {"username": username,
                     "password": base64.b64encode(password.encode()).decode(),
                     "userSource": "dao"})
    if st == 200 and isinstance(body, dict):
        tok = (body.get("data") or {}).get("accessToken")
        if tok:
            return tok
    print("  !! %s 登录失败: http=%s %s" % (base, st, str(body)[:200]))
    return None


def subst_path(p):
    def rep(m):
        name = m.group(1)
        name = name.split(":")[0]
        return PATH_VALUES.get(name, "nonexistent")
    return re.sub(r"\{([^}]+)\}", rep, p)


def value_for(p, override=None):
    """按 Java 类型给一个「合法但无副作用」的值。"""
    if override is not None:
        return override
    t = p["java_type"]
    if p["enum_values"]:
        return p["enum_values"][0]
    if t == "Date" or "Date" in t:
        # ⚠️ "+" 在 query 里是空格 ⇒ 必须编码成 %2B，否则两侧都拿到
        # "2026-01-01T00:00:00.000 08:00" ⇒ 原版判类型转换失败，
        # 整条路由的用例都被这个假差异淹没。
        return "2026-01-01T00:00:00.000%2B08:00"
    if t in ("int", "long", "Integer", "Long", "int64"):
        return "1"
    if t in ("boolean", "Boolean"):
        return "false"
    if t.startswith("List<") or t.startswith("java.util.List<"):
        return "a"
    return "nonexistent"


def build_cases(route, spec):
    """构造该路由的 query 用例集。"""
    params = spec["params"]
    req = [p for p in params if p["required"]]
    opt = [p for p in params if not p["required"]]
    cases = []

    def q(items):
        return "&".join("%s=%s" % (n, v) for n, v in items if v is not None)

    def q_replace(items, name, value):
        """把 name 的取值**替换**掉（不是追加）。

        ⚠️ 追加会变成多值参数：Spring 对多值绑标量时取第一个 ⇒ 测的就不是
        「坏值」而是「多值」，两边行为不同但与类型转换无关 ⇒ 假差异。
        """
        out = []
        replaced = False
        for n, v in items:
            if n == name:
                if not replaced:
                    out.append((n, value))
                    replaced = True
                continue
            out.append((n, v))
        if not replaced:
            out.append((name, value))
        return out

    base_req = [(p["name"], value_for(p)) for p in req]
    cases.append(("req", q(base_req)))
    cases.append(("req+extra", q(base_req + [("__probe__", "1")])))

    # 必填缺失 / 空串
    if req:
        cases.append(("missing_req", q([])))
        cases.append(("empty_req", q([(p["name"], "") for p in req])))

    # @Min / @Max 越界
    for p in params:
        if p["min"] is not None:
            cases.append(("below_min:" + p["name"], q(q_replace(base_req, p["name"], str(p["min"] - 1)))))
        if p["max"] is not None:
            cases.append(("above_max:" + p["name"], q(q_replace(base_req, p["name"], str(p["max"] + 1)))))

    # 类型错误
    for p in params:
        if p["java_type"] in ("int", "long", "Integer", "Long"):
            cases.append(("bad_int:" + p["name"], q(q_replace(base_req, p["name"], "abc"))))
        if p["enum_values"]:
            cases.append(("bad_enum:" + p["name"], q(q_replace(base_req, p["name"], "__nope__"))))
        if p["date_format"]:
            cases.append(("bad_date:" + p["name"], q(q_replace(base_req, p["name"], "not-a-date"))))
        if p["java_type"] in ("boolean", "Boolean"):
            cases.append(("bad_bool:" + p["name"], q(q_replace(base_req, p["name"], "maybe"))))
    return cases


def _norm_err(err):
    """归一错误文案。

    ① 去掉库名前缀（两库名不同 ⇒ 必然不等）。
    ② MySQL 的 SQL 异常是**多行**文本，两侧长度不同 ⇒ 截断点落在不同位置
       ⇒ 只取第一行（"### Error querying database.  Cause: ..."）比对。
    """
    s = DB_NAME_RE.sub("'", str(err))
    if s.startswith(chr(10) + "### Error querying database."):
        s = s.split(chr(10))[1]
    return s[:300]


def fingerprint(st, body):
    """把响应压成可比指纹。"""
    fp = {"status": st}
    if not isinstance(body, dict):
        fp["raw"] = str(body)[:200]
        return fp
    fp["keys"] = sorted(k for k in body.keys() if k not in VOLATILE_KEYS)
    err = None
    for k in ("message", "detail", "description", "error", "msg"):
        if k in body and isinstance(body[k], (str, int, float)):
            err = body[k]
            break
    if err is None and st >= 400:
        # 去掉易变键（timestamp 等）⇒ 同一语义的两侧仍可比。
        err = json.dumps({k: v for k, v in body.items() if k not in VOLATILE_KEYS},
                         ensure_ascii=False, sort_keys=True)[:300]
    fp["err"] = _norm_err(err) if err is not None else None
    data = body.get("data")
    if isinstance(data, dict):
        fp["data_keys"] = sorted(k for k in data.keys() if k not in VOLATILE_KEYS)
        for k in ("pageNum", "pageSize", "total"):
            if k in data:
                fp[k] = data[k]
        lst = data.get("list")
        if isinstance(lst, list):
            fp["list_len"] = len(lst)
    elif isinstance(data, list):
        fp["list_len"] = len(data)
    return fp


def _run_pass(spec, hdr, base, out, warmup=False):
    for route, sp in sorted(spec.items()):
        if warmup and "/oidc/" in route:
            continue
        method, path = route.split(" ", 1)
        p = subst_path(path)
        body = {"__probe__": True} if method in ("POST", "PUT", "PATCH") else None
        for cname, qs in build_cases(route, sp):
            url = base + p + (("?" + qs) if qs else "")
            st, resp = http(method, url, body, hdr)
            out.setdefault(route, {})[cname] = fingerprint(st, resp)


def run(base, tok):
    spec = json.loads(SPEC.read_text(encoding="utf-8"))
    hdr = {"Authorization": "Bearer " + (tok or "")}
    # 预热轮（不计入）：原版与复刻都有**进程内**缓存（如 kind↔resource 映射的
    # NOT_FOUND 哨兵），冷态与暖态的可观测行为不同 —— 原版生产环境恒为暖态，
    # 复刻重启后是冷态 ⇒ 不预热的话门禁会因「谁刚重启过」而抖动（假红）。
    # 实测：cluster-cache/direct 在冷态两侧都是 404、暖态两侧都是 502。
    #
    # ⚠️ **OIDC 路由不进预热轮**：原版的 OidcRateLimitFilter 是**进程内**
    # 60 秒窗口（login-start 默认 30 次/分）⇒ 多打一轮就会把原版打成 429
    # ⇒ 门禁假红（实测：连续跑两轮探针后原版 /oidc/login-start 返 429）。
    _run_pass(spec, hdr, base, {}, warmup=True),
    out = {}
    _run_pass(spec, hdr, base, out)
    return out


def _is_helpful_npe(text):
    """是否是 Spring 的 helpful NPE 文案（JDK14+ 隐式 NPE 的默认消息）。"""
    return isinstance(text, str) and text.startswith('Cannot invoke "') and text.endswith(" is null")


def _is_constraint(text):
    """是否是方法级约束违规文案（Spring 默认模板）。"""
    return isinstance(text, str) and ": must be " in text


def _constraint_set(text):
    return sorted(p.strip() for p in text.split(", "))


def _orig_lost_message(err_text, keys):
    """原版因 JVM fast-throw 丢掉 message 的形态：响应体里没有 message 键。

    实测：同一请求 GET /audit.../revision-history（apiGroup 缺省 ⇒ 隐式 NPE），
    冷实例 kb-orig2 返回完整文案；热实例 kb-orig 的日志只剩
    `java.lang.NullPointerException`（无文案、无栈帧）⇒ 响应体的 message 整条消失。
    这是 JVM 的 OmitStackTraceInFastThrow 行为，不是语义差异。
    """
    if not isinstance(keys, list) or "message" in keys:
        return False
    return isinstance(err_text, str) and '"message"' not in err_text


def compare(a, b):
    diffs = []
    skipped = []
    keys = sorted(set(a) | set(b))
    for k in keys:
        ca = a.get(k, {})
        cb = b.get(k, {})
        for cname in sorted(set(ca) | set(cb)):
            fa = ca.get(cname)
            fb = cb.get(cname)
            if fa is None or fb is None:
                diffs.append("%s :: %s :: 一侧缺席 orig=%s mine=%s" % (k, cname, fa, fb))
                continue
            if fa.get("status") != fb.get("status"):
                # 原版的 OIDC 限流是**进程内** 60 秒窗口（OidcRateLimitFilter），
                # 探针连打就会把原版打成 429 ⇒ 这是环境态、不是行为差异。
                # 只在原版**自己说**被限流时放行，且要求复刻侧不是 429。
                if fa.get("status") == 429 and fb.get("status") != 429 \
                        and isinstance(fa.get("err"), str) and "rate limit" in fa.get("err", "").lower():
                    skipped.append("%s :: %s :: 原版 OIDC 限流(429)" % (k, cname))
                    continue
                diffs.append("%s :: %s :: 状态 %s vs %s | orig_err=%r mine_err=%r" % (
                    k, cname, fa.get("status"), fb.get("status"), fa.get("err"), fb.get("err")))
                continue
            for f in ("keys", "data_keys", "err", "pageNum", "pageSize", "total", "list_len", "raw"):
                va, vb = fa.get(f), fb.get(f)
                if va == vb:
                    continue
                if f == "err":
                    # ① 原版的隐式 NPE 在热点会被 fast-throw 换成无 message 的
                    #    预分配异常 ⇒ 原版 500 的 message 整条消失。此时只接受
                    #    「复刻给出 helpful NPE 文案」这一种形态。
                    if _orig_lost_message(va, fa.get("keys")) and _is_helpful_npe(vb):
                        continue
                    # ② 多参数同时越界时原版把违规装进 HashSet ⇒ 报文顺序是
                    #    **哈希序**、不可复刻（实测 listAuditEvent=pageNum,pageSize；
                    #    listPlans=pageSize,pageNum）⇒ 按集合比对。
                    if _is_constraint(va) and _is_constraint(vb) and _constraint_set(va) == _constraint_set(vb):
                        continue
                if f == "keys":
                    # ① 的配套：原版少一个 "message" 键。
                    if isinstance(va, list) and isinstance(vb, list) \
                            and sorted(set(vb) - set(va)) == ["message"] \
                            and _orig_lost_message(fa.get("err"), va) \
                            and _is_helpful_npe(fb.get("err")):
                        continue
                diffs.append("%s :: %s :: %s: %r vs %r" % (k, cname, f, va, vb))
    return diffs, skipped


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("base", nargs="?")
    ap.add_argument("out", nargs="?")
    ap.add_argument("--compare", nargs=2, metavar=("A", "B"))
    ap.add_argument("--user", default="admin")
    ap.add_argument("--password", default="Kuboard123")
    args = ap.parse_args()
    if args.compare:
        a = json.loads(Path(args.compare[0]).read_text())
        b = json.loads(Path(args.compare[1]).read_text())
        d, sk = compare(a, b)
        print("QUERY_CASE_TOTAL=%d" % sum(len(v) for v in a.values()))
        print("QUERY_CASE_MISMATCH=%d" % len(d))
        for x in d:
            print("  DIFF", x)
        if sk:
            print("QUERY_CASE_SKIPPED=%d（环境态：原版进程内限流打满）" % len(sk))
            for x in sk:
                print("  SKIP", x)
        return 1 if d else 0
    tok = login(args.base, args.user, args.password)
    res = run(args.base, tok)
    Path(args.out).write_text(json.dumps(res, ensure_ascii=False, indent=1), encoding="utf-8")
    print("已写出 %s（%d 路由 / %d 用例）" % (args.out, len(res), sum(len(v) for v in res.values())))
    return 0


if __name__ == "__main__":
    sys.exit(main())
