#!/usr/bin/env python3
"""k8s-api / k8s-proxy 未知集群的路径形态真值表探针。

对打原版(19080)与复刻版(19090)，采集「不同尾段形态 × 方法」下的
状态码 / 关键响应头 / 响应体前 400 字节。

用法:
  python3 tools/probe/probe_k8s_api.py http://127.0.0.1:19080 out.json
  python3 tools/probe/probe_k8s_api.py http://127.0.0.1:19080 golden.json \\
      http://127.0.0.1:19090 mine.json --compare
"""
import base64
import json
import sys
import urllib.error
import urllib.request

PASS_B64 = base64.b64encode(b"Kuboard123").decode()

CLUSTER = "nonexistent-cluster"

# 尾段形态：覆盖「* 尾段兜底」的各种切法
PATHS = [
    f"/k8s-api/{CLUSTER}/**",          # 字面 **（差分探针实际打的就是它）
    f"/k8s-api/{CLUSTER}/*",           # 字面 *
    f"/k8s-api/{CLUSTER}/",            # 尾斜杠
    f"/k8s-api/{CLUSTER}",             # 裸集群
    f"/k8s-api/{CLUSTER}/api",         # api 段
    f"/k8s-api/{CLUSTER}/api/v1",      # api/v1（ConfigSecurity R4 白名单）
    f"/k8s-api/{CLUSTER}/api/v1/pods", # 真实 k8s 路径形态
    f"/k8s-api/{CLUSTER}/apis",        # apis 段
    f"/k8s-api/{CLUSTER}/apis/apps/v1/deployments",
    f"/k8s-api/{CLUSTER}/version",     # ConfigSecurity R3 permitAll
    f"/k8s-api/{CLUSTER}/openapi/v2",  # ConfigSecurity R5 authenticated
    f"/k8s-api/{CLUSTER}/healthz",
    f"/k8s-proxy/{CLUSTER}/api/v1/pods",
    f"/k8s-proxy/{CLUSTER}/**",
    f"/k8s-ws/{CLUSTER}/**",
    f"/k8s-ws/probe",
    f"/k8s-ws/reachability",
    "/k8s-api/**",
]

METHODS = ["GET", "POST", "PUT", "DELETE", "OPTIONS"]

KEEP_HEADERS = ("content-type", "vary", "transfer-encoding", "content-length",
                "allow", "kb-auth-time")


def login(base):
    req = urllib.request.Request(
        base + "/api/login.kuboard.cn/v4/login",
        data=json.dumps({"username": "admin", "password": PASS_B64,
                         "userSource": "dao"}).encode(),
        headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(req, timeout=15) as r:
        return json.loads(r.read())["data"]["accessToken"]


def probe(base, method, path, token):
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    data = b"" if method in ("POST", "PUT", "PATCH", "DELETE") else None
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            status, hdrs, body = r.status, dict(r.headers), r.read()
    except urllib.error.HTTPError as e:
        status, hdrs, body = e.code, dict(e.headers), e.read()
    except Exception as e:  # noqa: BLE001
        return {"error": str(e)}
    keep = {k: v for k, v in hdrs.items() if k.lower() in KEEP_HEADERS}
    return {"status": status, "headers": keep,
            "body": body.decode("utf-8", "replace")[:400]}


def collect(base):
    tok = login(base)
    out = {}
    for path in PATHS:
        for method in METHODS:
            out[f"{method} {path} [token]"] = probe(base, method, path, tok)
    # 匿名形态：只打 GET/POST（写会被 CSRF 闸拦，形态不同）
    for path in PATHS:
        for method in ("GET", "POST"):
            out[f"{method} {path} [anon]"] = probe(base, method, path, "")
    return out


def norm(rec):
    if not rec or "body" not in rec:
        return rec
    out = dict(rec)
    body = rec["body"]
    try:
        obj = json.loads(body)
        if isinstance(obj, dict):
            if "timestamp" in obj:
                obj["timestamp"] = "<ts>"
            out["body"] = json.dumps(obj, sort_keys=True, ensure_ascii=False)
            return out
    except Exception:  # noqa: BLE001
        pass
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
                print(f"  原版: {json.dumps(ra, ensure_ascii=False)[:600]}")
                print(f"  复刻: {json.dumps(rb, ensure_ascii=False)[:600]}")
        print(f"\nTOTAL={len(keys)} MISMATCH={bad} MATCH={len(keys) - bad}")
        return

    base, outfile = sys.argv[1], sys.argv[2]
    data = collect(base)
    json.dump(data, open(outfile, "w"), ensure_ascii=False, indent=1)
    print(f"saved {len(data)} cases -> {outfile}")


if __name__ == "__main__":
    main()
