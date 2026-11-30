#!/usr/bin/env python3
"""把 k8s-api 探针结果压成对照表（人读）。"""
import json
import sys

o = json.load(open(sys.argv[1]))
m = json.load(open(sys.argv[2])) if len(sys.argv) > 2 else {}

print(f"{'CASE':56} {'ORIG':>5} {'MINE':>5}  ORIG-BODY")
for k in sorted(o):
    ro = o[k]
    rm = m.get(k, {})
    b = (ro.get("body") or "").replace("\n", " ")
    print(f"{k[:56]:56} {ro.get('status', '?'):>5} {rm.get('status', '?'):>5}  {b[:100]}")
