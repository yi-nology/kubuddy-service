#!/usr/bin/env python3
"""响应头 / 交付形态对拍：两个实例之间逐例比 status + 关键响应头 + 归一 body。

用途：验「业务信封的交付形态（Content-Length vs chunked、vary、content-type）」这类
**响应头面**的 1:1 对齐（本轮用它钉住了 D-8 与 D-9）。

用法:
  python3 tools/probe/framing_cmp.py --a http://127.0.0.1:19090 --b http://10.60.226.43:30895
  python3 tools/probe/framing_cmp.py --a http://127.0.0.1:19090 --b http://10.60.226.43:30895 --json out.json

口径:
  · 比 status、content-type、content-length、transfer-encoding、vary 五个头；
  · body 归一：品牌名（Kuboard/KuBuddy）⇒ BRAND、timestamp ⇒ TS，JSON 按键序重排；
  · 登录类用例一律用**不存在的用户名**，避免把真账号试锁。
"""
import argparse
import http.client
import json
import re
import sys
from urllib.parse import urlparse

CASES = [
    ("GET", "/api/anonymous.kuboard.cn/v4/login-config", None, "anonymous 200"),
    ("GET", "/api/anonymous.kuboard.cn/v4/branding", None, "branding 200"),
    ("GET", "/api/cluster.kuboard.cn/v4/cluster", None, "无 token 401"),
    ("POST", "/api/cluster.kuboard.cn/v4/cluster", b"{}", "写方法无 token 403"),
    ("GET", "/api/nonexistent.kuboard.cn/v4/xyz", None, "未知路径"),
    ("OPTIONS", "/api/anonymous.kuboard.cn/v4/login-config", None, "OPTIONS"),
    ("HEAD", "/api/anonymous.kuboard.cn/v4/login-config", None, "HEAD"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"not-json", "登录 body 语法错"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"{\"bad", "登录 body 截断"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"null", "登录 body null"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"123", "登录 body 数字"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"\"s\"", "登录 body 字符串"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"[]", "登录 body 数组"),
    ("POST", "/api/login.kuboard.cn/v4/login",
     b'{"username":123,"password":"eA==","userSource":"dao"}', "登录字段类型不符"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"{}", "登录缺字段"),
    ("POST", "/api/login.kuboard.cn/v4/login", b"", "登录空体"),
    ("POST", "/api/login.kuboard.cn/v4/login",
     b'{"username":"nosuchuser","password":"bm9wYXNz","userSource":"dao"}', "登录 用户不存在"),
    ("POST", "/api/login.kuboard.cn/v4/login",
     b'{"username":"nosuchuser","password":"notbase64!!","userSource":"dao"}', "登录 口令非 base64"),
    ("POST", "/api/login.kuboard.cn/v4/login",
     b'{"username":"nosuchuser","password":"bm9wYXNz","userSource":"@@bad"}', "登录 userSource 非法"),
]

HDRS = ("content-type", "content-length", "transfer-encoding", "vary")


def fetch(base, method, path, body):
    u = urlparse(base)
    conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=20)
    headers = {"Accept-Language": "zh-CN"}
    if body is not None:
        headers["Content-Type"] = "application/json"
    conn.request(method, path, body=body, headers=headers)
    resp = conn.getresponse()
    raw = resp.read()
    hdrs = {}
    for k, v in resp.getheaders():
        if k.lower() in HDRS:
            hdrs[k.lower()] = v
    conn.close()
    return resp.status, hdrs, raw


def norm_body(raw):
    s = raw.decode("utf-8", "replace")
    s = s.replace("Kuboard", "BRAND").replace("KuBuddy", "BRAND")
    s = re.sub(r'"timestamp"\s*:\s*"[^"]*"', '"timestamp":"TS"', s)
    try:
        return json.dumps(json.loads(s), ensure_ascii=False, sort_keys=True)
    except Exception:
        return s[:400]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--a", required=True, help="实例 A（通常是被验的一侧）")
    ap.add_argument("--b", required=True, help="实例 B（通常是原版）")
    ap.add_argument("--json", default="", help="把结果写成 json")
    args = ap.parse_args()

    rows = []
    for method, path, body, label in CASES:
        sa, ha, ba = fetch(args.a, method, path, body)
        sb, hb, bb = fetch(args.b, method, path, body)
        diffs = []
        if sa != sb:
            diffs.append("status %s vs %s" % (sa, sb))
        for k in HDRS:
            if (ha.get(k) or "") != (hb.get(k) or ""):
                diffs.append("%s: a=%r b=%r" % (k, ha.get(k), hb.get(k)))
        rows.append({
            "label": label, "method": method, "path": path,
            "a": {"status": sa, "headers": ha, "body": norm_body(ba)},
            "b": {"status": sb, "headers": hb, "body": norm_body(bb)},
            "diffs": diffs,
        })
        print("== %-22s %s %s" % (label, method, path))
        print("   A(%s): status=%s ct=%s cl=%s te=%s vary=%s" % (
            args.a, sa, ha.get("content-type"), ha.get("content-length"),
            ha.get("transfer-encoding"), ha.get("vary")))
        print("   B(%s): status=%s ct=%s cl=%s te=%s vary=%s" % (
            args.b, sb, hb.get("content-type"), hb.get("content-length"),
            hb.get("transfer-encoding"), hb.get("vary")))
        print("   >>> %s" % ("DIFF: " + " | ".join(diffs) if diffs else "framing OK"))

    bad = [r for r in rows if r["diffs"]]
    print("\n==== %d/%d 例有响应头/状态差异 ====" % (len(bad), len(rows)))
    for r in bad:
        print(" - %s (%s %s): %s" % (r["label"], r["method"], r["path"], "; ".join(r["diffs"])))
    if args.json:
        with open(args.json, "w") as f:
            json.dump(rows, f, ensure_ascii=False, indent=1)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
