#!/usr/bin/env python3
"""SPA/框架层行为契约对打探针。

用法:
  python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19080 out.json   # 采集
  python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19080 golden.json \\
          http://127.0.0.1:19090 mine.json --compare                          # 对打

覆盖: 未知方法/TRACE、OPTIONS 语义、SPA 兜底（单段/多段/带点/尾斜杠）、
VueController 前缀、写方法 403/405/404、/api/** 未匹配、MCP 401、白标 500。
每个实例登录自己取 token（两侧 JWT 密钥不同）。
"""
import json
import os
import ssl
import sys
import urllib.request
import urllib.error
import base64

# 采集用的 admin 口令：默认 Kuboard123（原版默认值），
# 可用环境变量 KB_PROBE_PASSWORD 覆盖（两侧口令不同时用；例：
#   KB_PROBE_PASSWORD='<复刻口令>' python3 tools/probe/probe_spa_contract.py http://127.0.0.1:19090 out.json
# ）
PASS_B64 = base64.b64encode(
    os.environ.get("KB_PROBE_PASSWORD", "Kuboard123").encode()).decode()

PATHS = [
    "/",
    "/nonexistent",
    "/nonexistent/",
    "/foo/bar",
    "/a.b",
    "/a/b.c",
    "/favicon.ico",
    "/cluster/x",
    "/cluster/x/y",
    "/profile",
    "/profile/x/y",
    "/helm/a/b",
    "/audit/event",
    "/k8s/a/b",
    "/api/zzz",
    "/api/a.b",
    "/api/foo.bar.baz",
    "/api/login.kuboard.cn/v4/login",
    "/api/login.kuboard.cn/v4/login/zzz",
    "/api/login.kuboard.cn/v4/logout",
    "/api/login.kuboard.cn/v4/todo",
    "/api/login.kuboard.cn/v4/oidc/zzz",
    "/api/anonymous.kuboard.cn/v4/oidc/login-start",
    "/api/cluster.kuboard.cn/v4/cluster",
    "/api/zzz.kuboard.cn/v4/x",
    "/mcp",
    "/mcp-subscriptions/123",
    "/k8s-proxy/foo",
    "/k8s-api/zzz",
    "/k8s-api/zzz/version",
    "/k8s-ws/zzz",
    "/actuator/health",
]

METHODS = ["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "TRACE", "FOO"]

# 写方法一律发空体：
# 1) POST /login 发合法 JSON 会走凭据校验（连试 3 次锁账号）——空体走 AuditFilter
#    解析失败 ⇒ 500 白标，正好是待测行为；
# 2) 其余路径的 403/404/405 与 body 无关。
SAFE_BODY = b""


def login(base):
    req = urllib.request.Request(
        base + "/api/login.kuboard.cn/v4/login",
        data=json.dumps({
            "username": "admin",
            "password": PASS_B64,
            "userSource": "dao",
        }).encode(),
        headers={"Content-Type": "application/json", "X-Forwarded-For": "10.77.255.254"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=15) as r:
        return json.loads(r.read())["data"]["accessToken"]


_CASE_SEQ = [0]


def probe(base, method, path, auth):
    # 每例独立 XFF：LoginRateLimitFilter 按 X-Forwarded-For 首段开 60s 窗口，
    # 共享 IP 会让 /login 的 429 状态污染相邻用例（黄金样本不稳定）。
    idx = _CASE_SEQ[0]
    _CASE_SEQ[0] += 1
    headers = {
        "Content-Type": "application/json",
        "X-Forwarded-For": f"10.77.{(idx // 250) % 250}.{(idx % 250) + 1}",
    }
    if auth == "token":
        headers["Authorization"] = "Bearer " + TOKENS[base]
    elif auth == "garbage":
        headers["Authorization"] = "Bearer garbage"
    data = None
    if method in ("POST", "PUT", "PATCH"):
        data = SAFE_BODY
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            status, hdrs, body = r.status, dict(r.headers), r.read()
    except urllib.error.HTTPError as e:
        status, hdrs, body = e.code, dict(e.headers), e.read()
    except Exception as e:  # noqa: BLE001
        return {"error": str(e)}
    keep = {}
    for k, v in hdrs.items():
        lk = k.lower()
        if lk in ("date", "server", "connection", "content-length", "x-request-id"):
            continue
        keep[lk] = v
    return {
        "status": status,
        "headers": keep,
        "body": body.decode("utf-8", "replace")[:10000],
    }


TOKENS = {}


def collect(base):
    TOKENS[base] = login(base)
    out = {}
    for path in PATHS:
        for method in METHODS:
            for auth in ("anon", "token", "garbage"):
                if path == "/api/login.kuboard.cn/v4/logout" and auth == "token":
                    continue  # 会拉黑当前 token，跳过（行为单独测）
                if path.startswith("/mcp") and auth != "anon":
                    continue  # /mcp 带 token 可能挂 SSE 长连接
                out[f"{method} {path} [{auth}]"] = probe(base, method, path, auth)
    return out


IGNORABLE_BODY_KEYS = ("timestamp",)

# 值随机/环境相关的响应头：保留键（存在性是契约），值归一。
VOLATILE_HEADERS = {
    "kb-request-id": "<rid>",
    "kb-auth-time": "<auth-time>",
    "set-cookie": "<cookie>",
    "last-modified": "<lm>",
    "etag": "<etag>",
}


def _norm_allow(v):
    """Allow 头按**方法集合**比对，忽略顺序。

    实证（2026-11-03 vs 2026-11-05 两份原版黄金样本）：原版容器重启后
    JVM 反射重排，Allow 顺序自行变化（PUT,PATCH,GET,… ↔ POST,PATCH,GET,…；
    GET, DELETE, POST ↔ GET, POST, DELETE）——顺序是运行期伪影，
    契约只约束方法集。"""
    return ",".join(sorted(m.strip() for m in v.split(",")))


VOLATILE_BODY_KEYS = {"timestamp", "uid", "createTime", "updateTime", "resourceVersion", "healthStatusLastCheckTime"}
VOLATILE_BODY_STR_KEYS = {"healthStatusReason"}


def _norm_body(obj):
    """递归归一化 body 中的运行态字段（uid/timestamp/healthStatusReason 等）。"""
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if k in VOLATILE_BODY_KEYS:
                out[k] = "<ts>"
            elif k in VOLATILE_BODY_STR_KEYS:
                out[k] = "<health>"
            else:
                out[k] = _norm_body(v)
        return out
    if isinstance(obj, list):
        return [_norm_body(v) for v in obj]
    return obj


def norm(rec):
    """比较时对易变字段归一化：
    - body 的 timestamp/uid/createTime/updateTime/resourceVersion → 占位（递归）；非 JSON 体只比空/非空；
    - kb-request-id / kb-auth-time / set-cookie / last-modified / etag → 值归一（键保留）；
    - allow → 方法集合归一（顺序随原版 JVM 重启漂移，见 _norm_allow）。
    """
    if not rec or "body" not in rec:
        return rec
    out = dict(rec)
    if "headers" in rec and isinstance(rec["headers"], dict):
        out["headers"] = {
            k: (_norm_allow(v) if k == "allow" else VOLATILE_HEADERS.get(k, v))
            for k, v in rec["headers"].items()
        }
    body = rec["body"]
    try:
        obj = json.loads(body)
        if isinstance(obj, dict):
            obj = _norm_body(obj)
            out["body"] = json.dumps(obj, sort_keys=True, ensure_ascii=False)
            return out
    except Exception:  # noqa: BLE001
        pass
    # 非 JSON 体（index.html / 静态资源 / 空体）：内容归前端，契约只比空/非空
    out["body"] = "" if body == "" else "<nonjson>"
    return out


def main():
    if "--compare" in sys.argv:
        args = [a for a in sys.argv[1:] if a != "--compare"]
        base_a, file_a, base_b, file_b = args
        a = json.load(open(file_a))
        b = json.load(open(file_b))
        keys = sorted(set(a) | set(b))
        bad = 0
        for k in keys:
            ra, rb = norm(a.get(k)), norm(b.get(k))
            if ra != rb:
                bad += 1
                print(f"### MISMATCH {k}")
                print(f"  A({base_a}): {json.dumps(ra, ensure_ascii=False)[:800]}")
                print(f"  B({base_b}): {json.dumps(rb, ensure_ascii=False)[:800]}")
        print(f"\nTOTAL={len(keys)} MISMATCH={bad} MATCH={len(keys)-bad}")
        return

    base, outfile = sys.argv[1], sys.argv[2]
    data = collect(base)
    json.dump(data, open(outfile, "w"), ensure_ascii=False, indent=1)
    print(f"saved {len(data)} cases -> {outfile}")


if __name__ == "__main__":
    main()
