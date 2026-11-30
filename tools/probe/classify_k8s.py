#!/usr/bin/env python3
"""k8s 探针对打结果分类：状态码/体 vs 仅响应头。

输出三档：
  BODY   —— 状态码或响应体不同（真差异，必须修）
  HEADER —— 仅响应头不同（Content-Type 大小写 / Vary / TE 等形态）
  OK     —— 完全一致
"""
import json
import sys

IGNORABLE_HEADER_KEYS = {
    "kb-auth-time",  # 值每请求不同，且形态已单独核对
    "kb-request-id",
    "set-cookie",
    "content-length",  # 长度随体变化
}


def norm_body(body):
    try:
        obj = json.loads(body)
        if isinstance(obj, dict):
            if "timestamp" in obj:
                obj["timestamp"] = "<ts>"
            return json.dumps(obj, sort_keys=True, ensure_ascii=False)
    except Exception:  # noqa: BLE001
        pass
    return "" if body == "" else "<nonjson>"


def main():
    orig = json.load(open(sys.argv[1]))
    mine = json.load(open(sys.argv[2]))
    body_bad, header_bad = [], []
    for k in sorted(orig):
        ro, rm = orig.get(k, {}), mine.get(k, {})
        if ro.get("status") != rm.get("status"):
            body_bad.append((k, f"status {ro.get('status')} vs {rm.get('status')}"))
            continue
        if norm_body(ro.get("body", "")) != norm_body(rm.get("body", "")):
            body_bad.append((k, "body"))
            continue
        ho = {a.lower(): b for a, b in (ro.get("headers") or {}).items()}
        hm = {a.lower(): b for a, b in (rm.get("headers") or {}).items()}
        ho = {a: b for a, b in ho.items() if a not in IGNORABLE_HEADER_KEYS}
        hm = {a: b for a, b in hm.items() if a not in IGNORABLE_HEADER_KEYS}
        if ho != hm:
            header_bad.append((k, {a: (ho.get(a), hm.get(a)) for a in set(ho) | set(hm)
                                   if ho.get(a) != hm.get(a)}))

    print(f"=== 真差异（状态码/体）{len(body_bad)} 项 ===")
    for k, why in body_bad:
        print(f"  {k}\n      {why}")
    print(f"\n=== 仅响应头差异 {len(header_bad)} 项 ===")
    for k, d in header_bad:
        print(f"  {k}\n      {d}")
    print(f"\n总计 {len(orig)}：真差异 {len(body_bad)} / 仅头 {len(header_bad)} / "
          f"完全一致 {len(orig) - len(body_bad) - len(header_bad)}")


if __name__ == "__main__":
    main()
