#!/usr/bin/env python3
r"""路由清单导出器：从**实时菜单**导出前端路由清单（2026-11-30 新增，变更 #17）。

为什么需要它：
  · 325 页路由可达性探针的清单此前是**静态快照**（/tmp/kb_routes.txt，11-28 生成）；
  · 静态快照会随两件事失效：
      ① 集群重导入 ⇒ uid 变（实测旧快照里全是 a252jvcrvw8w，而现在 uid 是 a29g…）
      ② 集群增删 CRD ⇒ 菜单里的定制资源项随之增减（实测 89 条 CRD 页已失效）
  · ⇒ 实测本次前端门禁里 26 个 /k8s/cr/** 页全 404/空白 —— **假红**（集群里
    那些 CRD 根本没装：apiserver 对 cilium.io/v2beta1/ciliumendpoints 直接 404）。
  · 前端的动态路由表本来就来自**菜单** ⇒ 清单也必须来自菜单。

用法：
    python3 tools/probe/probe_menu_routes.py --base http://127.0.0.1:19090 \
        --out /tmp/kb_routes.txt [--extra tools/kb_routes_extra.txt]

输出：每行一个路径（保留 :clusterId/:namespace/:version/:name/:uid 占位符，
      由前端探针用真实值替换）。
退出码：0 = 成功；1 = 失败（登录/取菜单失败 ⇒ 调用方应保留旧清单并报错）。
"""
import argparse
import base64
import json
import os
import sys
import urllib.error
import urllib.request


def login(base, user="admin", password="Kuboard123"):
    body = json.dumps({
        "username": user,
        "password": base64.b64encode(password.encode()).decode(),
        "userSource": "dao",
    }).encode()
    req = urllib.request.Request(
        base + "/api/login.kuboard.cn/v4/login", data=body,
        headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read().decode())["data"]["accessToken"]


def get_json(base, token, path):
    req = urllib.request.Request(base + path, headers={"Authorization": "Bearer " + token})
    with urllib.request.urlopen(req, timeout=60) as r:
        return json.loads(r.read().decode())


def flat_paths(node, out):
    if isinstance(node, dict):
        for k, v in node.items():
            if k in ("path", "url", "route") and isinstance(v, str) and v.startswith("/"):
                out.add(v)
            flat_paths(v, out)
    elif isinstance(node, list):
        for it in node:
            flat_paths(it, out)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default="http://127.0.0.1:19090")
    ap.add_argument("--out", default="/tmp/kb_routes.txt")
    ap.add_argument("--extra", default="")
    args = ap.parse_args()

    try:
        token = login(args.base)
        menu = get_json(args.base, token, "/api/login.kuboard.cn/v4/login-menu")
    except Exception as e:
        print("取实时菜单失败：%s: %s" % (type(e).__name__, e))
        return 1

    paths = flat_paths(menu, set())
    extras = []
    if args.extra and os.path.exists(args.extra):
        with open(args.extra, encoding="utf-8") as fh:
            extras = [ln.strip() for ln in fh if ln.strip() and not ln.startswith("#")]
        for p in extras:
            paths.add(p)

    ordered = sorted(paths)
    with open(args.out, "w", encoding="utf-8") as fh:
        for p in ordered:
            fh.write(p + "\n")
    print("实时菜单导出：菜单 %d 条 ／ 额外 %d 条 ／ 合计 %d 条 → %s"
          % (len(paths) - len(extras), len(extras), len(ordered), args.out))
    return 0


if __name__ == "__main__":
    sys.exit(main())
