#!/usr/bin/env python3
"""对比原版/复刻的 login-menu（extraData + 菜单树）与 k8s-resources/menu-tree。

用法：
    python3 tools/probe/probe_menu_diff.py --orig http://127.0.0.1:19080 --mine http://127.0.0.1:19090
"""
import argparse
import base64
import json
import urllib.error
import urllib.request


def http(method, url, body=None, token=None):
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")
    except Exception as e:  # noqa: BLE001
        return 0, str(e)


def login(base, username="admin", password="Kuboard123"):
    st, body = http("POST", base + "/api/login.kuboard.cn/v4/login",
                    {"username": username, "password": base64.b64encode(password.encode()).decode(),
                     "userSource": "dao"})
    try:
        j = json.loads(body)
        return j["data"]["accessToken"]
    except Exception:  # noqa: BLE001
        print("LOGIN FAIL", base, st, body[:400])
        return None


def jget(base, path, token):
    st, body = http("GET", base + path, token=token)
    try:
        return json.loads(body)
    except Exception:  # noqa: BLE001
        return {"_raw": body[:800], "_status": st}


def dec_extra(v):
    if not isinstance(v, str):
        return v
    try:
        return json.loads(base64.b64decode(v).decode("utf-8", "replace"))
    except Exception:  # noqa: BLE001
        return "<decode-fail>"


def menu_summary(menus):
    out = []
    for i, m in enumerate(menus or []):
        out.append({
            "idx": i,
            "name": m.get("name"),
            "title": m.get("title"),
            "icon": m.get("icon"),
            "path": m.get("path"),
            "children": len(m.get("children") or []),
            "childNames": [c.get("name") for c in (m.get("children") or [])],
        })
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--orig", default="http://127.0.0.1:19080")
    ap.add_argument("--mine", default="http://127.0.0.1:19090")
    args = ap.parse_args()

    to = login(args.orig)
    tm = login(args.mine)

    for tag, base, tok in (("ORIG", args.orig, to), ("MINE", args.mine, tm)):
        print("=" * 70)
        print(tag, base)
        print("=" * 70)
        lm = jget(base, "/api/login.kuboard.cn/v4/login-menu", tok)
        data = lm.get("data") or {}
        print("-- extraData (decoded) --")
        print(json.dumps(dec_extra(data.get("extraData")), ensure_ascii=False, indent=2))
        print("-- menus summary --")
        print(json.dumps(menu_summary(data.get("menus")), ensure_ascii=False, indent=2))
        print("-- menus[7] full --")
        try:
            print(json.dumps(data["menus"][7], ensure_ascii=False, indent=2)[:6000])
        except Exception:  # noqa: BLE001
            print("no menus[7]")
        mt = jget(base, "/api/system-config.kuboard.cn/v4/k8s-resources/menu-tree", tok)
        print("-- k8s-resources/menu-tree --")
        print(json.dumps(mt.get("data"), ensure_ascii=False, indent=2)[:6000])
        cl = jget(base, "/api/cluster.kuboard.cn/v4/cluster", tok)
        print("-- cluster list --")
        for c in ((cl.get("data") or {}).get("list") or []):
            sp = c.get("spec") or {}
            print("   ", c.get("id"), sp.get("name"), sp.get("apiServerUrl"), "isActive=", c.get("isActive"))


if __name__ == "__main__":
    main()
