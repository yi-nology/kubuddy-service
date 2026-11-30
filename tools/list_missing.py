#!/usr/bin/env python3
"""列出未实现 handler key 的路由元信息（spring_path / method / 必填 query / 字段）。"""
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

meta = json.loads((ROOT / "idl" / "routes.meta.json").read_text(encoding="utf-8"))

reg = set()
for f in (ROOT / "biz" / "service").glob("*.go"):
    for m in re.findall(r'Register\("([^"]+)"', f.read_text(encoding="utf-8")):
        reg.add(m)

only = sys.argv[1] if len(sys.argv) > 1 else ""
for r in meta["routes"]:
    key = r["controller"] + "." + r["java_method"]
    if key in reg:
        continue
    if only and only not in key:
        continue
    fields = "; ".join(
        f"{f['name']}:{f['java_type']}({f['binding']}{'*' if f.get('required') else ''})"
        for f in r.get("fields", [])
    )
    print(f"{key}\n    {r['http_method']} {r['spring_path']}  -> hertz {r.get('hertz_path')}")
    print(f"    req={r.get('request_struct')} raw_body={r.get('raw_body')} "
          f"req_query={r.get('required_query')}")
    if fields:
        print(f"    fields: {fields}")
    print(f"    java: {r.get('file')}")
    print()
