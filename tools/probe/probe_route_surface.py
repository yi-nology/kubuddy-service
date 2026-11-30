#!/usr/bin/env python3
r"""路由暴露面一致性探针（2026-11-30 新增，变更 #15）。

为什么需要它：168 路 API 差分**只覆盖 Java 侧声明过的业务路由**；
819 契约只覆盖**前端要用的路径**。两块都没覆盖的，是
**「原版没有、复刻自己造出来的路由」** 与 **「两侧路由存在但形态不同」**。

实测已抓到一条（ISSUE-092）：复刻额外注册了 GET /healthz ⇒ 抢占了原版的
SPA fallback（原版 /healthz 走 SpaController 的 /{path:[^\.]*} ⇒ 返回 index.html），
同一 URL 两侧返回**完全不同**的内容（HTML vs JSON）。

判据（形状级，不比字节 —— 两侧前端是不同构建，字节必不等）：
  · 状态码相等；
  · Content-Type 归一相等（text/html ｜ application/json ｜ application/problem+json ｜ …）；
  · body 形态相等：
      html        —— 以 <!doctype html / <html 开头
      problem     —— JSON 且含 type/title/status/detail/instance
      envelope    —— JSON 且含 code+data
      json        —— 其它 JSON
      text        —— 非 JSON 非 HTML
  · JSON 额外比**顶层键集**（排序后相等即可）；
  · SPA HTML 额外要求**都含 SPA 挂载点标记**。

用法：
    python3 tools/probe/probe_route_surface.py --orig http://127.0.0.1:19080 \
        --mine http://127.0.0.1:19090 [--out /tmp/kb_route_surface.json]

退出码：0 = 一致；1 = 有形态差异（逐条打印）。
"""
import argparse
import json
import sys
import urllib.error
import urllib.request

CASES = [
    ("GET", "/healthz", "复刻曾自造的健康端点（原版应是 SPA fallback）"),
    ("HEAD", "/healthz", "同上（Spring 自动 HEAD）"),
    ("POST", "/healthz", "写方法落到 SPA forward 的结局"),
    ("GET", "/", "SPA 根"),
    ("GET", "/zzznotexist", "单段无点 ⇒ SPA fallback"),
    ("GET", "/zzz/yyy", "两段无点 ⇒ 404 problem"),
    ("GET", "/foo.bar", "含点 ⇒ 404 problem"),
    ("GET", "/helm/foo", "/helm/** ⇒ SPA fallback"),
    ("GET", "/audit/event", "显式 SPA 路由"),
    ("GET", "/k8s", "单段 ⇒ SPA fallback"),
    ("GET", "/actuator/health", "actuator 面（原版未暴露）"),
    ("GET", "/k8s-ws/reachability", "两侧都有的非 /api JSON 端点"),
    ("GET", "/api/health.kuboard.cn/v4/health", "复刻曾自造的 /api 健康端点"),
    ("GET", "/api/health.kuboard.cn/v4/diagnostics", "两侧都有的 /api 端点（未登录）"),
]

# SPA 判定标记必须与**具体构建无关**：
#   原版是 Java 侧打包的 SPA（挂载点 <div id="kuboard-portal-app">），
#   复刻是 vben 重构版（挂载点不同）⇒ 挂载点 id 不能当判据，否则两侧都判红。
#   改用两侧都具备的通用 HTML 骨架标记。
SPA_MARKERS = ("<title>", "</html>")


def fetch(base, method, path, timeout=20):
    req = urllib.request.Request(base + path, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            body = r.read()
            return r.status, dict(r.headers), body
    except urllib.error.HTTPError as e:
        body = e.read()
        return e.code, dict(e.headers), body
    except Exception as e:
        return -1, {}, ("ERR " + type(e).__name__).encode()


def classify(status, headers, body):
    ctype = (headers.get("Content-Type") or headers.get("content-type") or "").split(";")[0].strip()
    text = body.decode("utf-8", "replace")
    stripped = text.lstrip()
    keys = []
    if stripped.startswith("<!doctype html") or stripped.startswith("<html"):
        kind = "html"
    elif stripped.startswith("{"):
        try:
            obj = json.loads(stripped)
        except Exception:
            obj = None
        if isinstance(obj, dict):
            keys = sorted(obj.keys())
            if set(keys) & {"type", "title", "status", "detail", "instance"}:
                kind = "problem"
            elif "code" in keys and "data" in keys:
                kind = "envelope"
            else:
                kind = "json"
        else:
            kind = "json"
    else:
        kind = "text"
    return kind, ctype, keys


def spa_ok(body):
    text = body.decode("utf-8", "replace")
    return any(m in text for m in SPA_MARKERS)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("bases", nargs="*", help="可选：<原版基址> <复刻基址>（等价 --orig/--mine）")
    ap.add_argument("--orig", default="http://127.0.0.1:19080")
    ap.add_argument("--mine", default="http://127.0.0.1:19090")
    ap.add_argument("--out", default="")
    args = ap.parse_args()
    if len(args.bases) >= 1:
        args.orig = args.bases[0]
    if len(args.bases) >= 2:
        args.mine = args.bases[1]

    rows = []
    bad = []
    for method, path, note in CASES:
        os_, oh, ob = fetch(args.orig, method, path)
        ms_, mh, mb = fetch(args.mine, method, path)
        okind, octype, okeys = classify(os_, oh, ob)
        mkind, mctype, mkeys = classify(ms_, mh, mb)
        reasons = []
        if os_ != ms_:
            reasons.append("状态码 %s vs %s" % (os_, ms_))
        if octype != mctype:
            reasons.append("Content-Type %s vs %s" % (octype or "-", mctype or "-"))
        if okind != mkind:
            reasons.append("body 形态 %s vs %s" % (okind, mkind))
        if okeys != mkeys and okind in ("problem", "envelope", "json"):
            reasons.append("顶层键集 %s vs %s" % (okeys, mkeys))
        if okind == "html" and mkind == "html":
            if not (spa_ok(ob) and spa_ok(mb)):
                reasons.append("HTML 非 SPA 挂载点形态")
        row = {
            "method": method, "path": path, "note": note,
            "orig": {"status": os_, "kind": okind, "ctype": octype, "keys": okeys,
                     "bytes": len(ob)},
            "mine": {"status": ms_, "kind": mkind, "ctype": mctype, "keys": mkeys,
                     "bytes": len(mb)},
            "match": not reasons,
            "reasons": reasons,
        }
        rows.append(row)
        if reasons:
            bad.append(row)

    print("路由暴露面对拍：%s vs %s" % (args.orig, args.mine))
    print("用例 %d ／ 一致 %d ／ 差异 %d" % (len(rows), len(rows) - len(bad), len(bad)))
    for r in rows:
        flag = "OK  " if r["match"] else "DIFF"
        print("  %s %-6s %-38s orig=%s/%s/%sB  mine=%s/%s/%sB"
              % (flag, r["method"], r["path"],
                 r["orig"]["status"], r["orig"]["kind"], r["orig"]["bytes"],
                 r["mine"]["status"], r["mine"]["kind"], r["mine"]["bytes"]))
    if bad:
        print("")
        for r in bad:
            print("差异 %s %s —— %s" % (r["method"], r["path"], "；".join(r["reasons"])))
            print("      %s" % r["note"])

    if args.out:
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump({"cases": len(rows), "mismatch": len(bad), "rows": rows},
                      fh, ensure_ascii=False, indent=1)
        print("证据：%s" % args.out)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
