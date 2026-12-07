#!/usr/bin/env python3
"""量化「活体原版 vs 归档金本」的漂移面：只采 [anon] 子集（不需要 token）。

为什么只采 [anon]：原版 admin 口令过期时登录返回
``{"message":"密码已过期","code":401,"data":{"accessState":"passwordExpired"}}``
⇒ 采集脚本的 ``login()`` 拿不到 token ⇒ [token] 用例无法采集。
[anon] 子集仍能覆盖框架层契约（403/404/405/500/OPTIONS/未知方法…）。

用法:
  python3 tools/probe/anon_drift.py --base http://10.60.226.43:30895 \
      --golden tools/probe/golden/spa-golden-orig.json
  python3 tools/probe/anon_drift.py --base http://127.0.0.1:19090 --out /tmp/local_anon.json

退出码: 0 = 与金本零漂移; 1 = 有漂移（逐条打印）。
"""
import argparse
import importlib.util
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
sys.path.insert(0, REPO)


def _load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


psc = _load("probe_spa_contract", os.path.join(HERE, "probe_spa_contract.py"))
dc = _load("diff_contract", os.path.join(HERE, "diff_contract.py"))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", required=True, help="活体实例 base URL")
    ap.add_argument("--golden", default=os.path.join(HERE, "golden", "spa-golden-orig.json"),
                    help="金本路径（默认滚动基线）")
    ap.add_argument("--out", default="", help="把采集结果写成 json")
    args = ap.parse_args()

    with open(args.golden) as f:
        golden = json.load(f)

    live = {}
    for path in psc.PATHS:
        for method in psc.METHODS:
            key = "%s %s [anon]" % (method, path)
            if key in golden:
                live[key] = psc.probe(args.base, method, path, "anon")

    diffs = []
    for k in sorted(live):
        ra, rb = golden[k], live[k]
        ha = {x.lower() for x in ra["headers"]} - dc.KNOWN_ARTIFACT_HEADERS
        hb = {x.lower() for x in rb["headers"]} - dc.KNOWN_ARTIFACT_HEADERS
        ba, bb = dc.canon(ra.get("body")), dc.canon(rb.get("body"))
        if ra["status"] == rb["status"] and ha == hb and ba == bb:
            continue
        if dc.is_spa_html(ra.get("body")):
            continue
        diffs.append((k, ra["status"], rb["status"],
                      sorted(ha - hb), sorted(hb - ha), str(ba)[:200], str(bb)[:200]))

    print("采集 [anon] 用例数：%d" % len(live))
    print("=== 漂移用例数：%d / %d ===" % (len(diffs), len(live)))
    for d in diffs:
        print("### %s" % d[0])
        print("  status %s -> %s | hdrOnlyGolden=%s hdrOnlyLive=%s" % (d[1], d[2], d[3], d[4]))
        print("  golden: %s" % d[5])
        print("  live  : %s" % d[6])

    if args.out:
        with open(args.out, "w") as f:
            json.dump(live, f, ensure_ascii=False, indent=1)
        print("\n采集已存 %s" % args.out)
    return 1 if diffs else 0


if __name__ == "__main__":
    sys.exit(main())
