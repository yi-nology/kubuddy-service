#!/usr/bin/env python3
"""mcp_output_diff.py — ISSUE-011 MCP 工具输出形态对拍（orig vs mine）。

用法：python3 mcp_output_diff.py
输出：tools/list 差异 + 逐工具输出键集/形态差异（活数据值归一）。
"""
import json, sys, urllib.request, urllib.error

ORIG = "http://127.0.0.1:19080"
MINE = "http://127.0.0.1:19090"
AK = "Bearer akprobe001.skprobe001"
SSE = "text/event-stream, application/json"
CLUSTER = {"orig": "9zqgtdq063nk", "mine": "9zqgtdd3ozcw"}  # k3s-rpi5 各自 uid

class MCP:
    def __init__(self, base):
        self.base = base
        h = {"Content-Type": "application/json", "Authorization": AK, "Accept": SSE,
             "X-Forwarded-For": "10.79.1.1"}
        r = urllib.request.Request(base + "/mcp", data=json.dumps({"jsonrpc": "2.0", "id": 1,
            "method": "initialize", "params": {"protocolVersion": "2025-03-26", "capabilities": {},
            "clientInfo": {"name": "probe", "version": "1"}}}).encode(), headers=h, method="POST")
        resp = urllib.request.urlopen(r, timeout=15)
        self.sid = resp.headers.get("Mcp-Session-Id") or dict(resp.headers).get("mcp-session-id")
        resp.read()
        self.n = 1

    def call(self, method, params=None):
        self.n += 1
        body = {"jsonrpc": "2.0", "id": self.n, "method": method}
        if params is not None:
            body["params"] = params
        h = {"Content-Type": "application/json", "Authorization": AK, "Accept": SSE,
             "X-Forwarded-For": "10.79.1.1", "Mcp-Session-Id": self.sid}
        r = urllib.request.Request(self.base + "/mcp", data=json.dumps(body).encode(), headers=h, method="POST")
        try:
            resp = urllib.request.urlopen(r, timeout=60)
            raw = resp.read().decode()
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
        for line in raw.splitlines():
            if line.startswith("data:"):
                try:
                    return json.loads(line[5:].strip())
                except Exception:
                    return None
        return None

    def tool_text(self, name, args):
        d = self.call("tools/call", {"name": name, "arguments": args})
        if d is None:
            return None
        try:
            return json.loads(d["result"]["content"][0]["text"])
        except Exception:
            return {"_raw": str(d)[:200]}

def shape(obj, depth=0):
    """递归提取结构：dict→键集、list→首元素形态、标量→类型名（活数据值归一）。"""
    if depth > 6:
        return "..."
    if isinstance(obj, dict):
        return {k: shape(v, depth + 1) for k, v in sorted(obj.items())}
    if isinstance(obj, list):
        if not obj:
            return "[]"
        return [shape(obj[0], depth + 1), "...x%d" % len(obj)]
    if isinstance(obj, bool):
        return "bool"
    if isinstance(obj, (int, float)):
        return "num"
    if obj is None:
        return "null"
    return "str"

def main():
    o, m = MCP(ORIG), MCP(MINE)
    tl_o = o.call("tools/list", {})
    tl_m = m.call("tools/list", {})
    names_o = sorted(t["name"] for t in tl_o["result"]["tools"])
    names_m = sorted(t["name"] for t in tl_m["result"]["tools"])
    print("=== tools/list ===")
    print("only orig:", sorted(set(names_o) - set(names_m)))
    print("only mine:", sorted(set(names_m) - set(names_o)))
    print("count: orig=%d mine=%d" % (len(names_o), len(names_m)))

    # schema 形态 diff（inputSchema）
    so = {t["name"]: t.get("inputSchema") for t in tl_o["result"]["tools"]}
    sm = {t["name"]: t.get("inputSchema") for t in tl_m["result"]["tools"]}
    for n in sorted(set(names_o) & set(names_m)):
        if shape(so.get(n)) != shape(sm.get(n)):
            print("SCHEMA DIFF %s:\n  orig=%s\n  mine=%s" % (n, json.dumps(shape(so.get(n)), ensure_ascii=False)[:400], json.dumps(shape(sm.get(n)), ensure_ascii=False)[:400]))

    # 逐读工具输出形态对拍
    cases = [
        ("list_clusters", {}),
        ("list_namespaces", {"clusterId": None}),
        ("list_k8s", {"clusterId": None, "apiGroup": "", "resource": "configmaps", "namespace": "default"}),
        ("list_workloads", {"clusterId": None, "namespace": "default"}),
        ("list_events", {"clusterId": None}),
        ("list_endpoints", {"clusterId": None, "namespace": "default"}),
        ("get_pod", {"clusterId": None, "namespace": "argus", "name": None}),
        ("get_pod_logs", {"clusterId": None, "namespace": "argus", "name": None}),
        ("get_k8s", {"clusterId": None, "apiGroup": "", "resource": "namespaces", "name": "default"}),
        ("check_permission", {"clusterId": None, "apiGroup": "", "resource": "pods", "verb": "list", "namespace": "default"}),
        ("get_node_metrics", {"clusterId": None, "name": None}),
        ("prometheus_buildinfo", {"clusterId": None}),
        ("prometheus_query", {"clusterId": None, "query": "up"}),
        ("prometheus_label_values", {"clusterId": None, "label": "__name__"}),
    ]
    print("\n=== 输出形态对拍 ===")
    for name, args in cases:
        ao = o.tool_text(name, {k: (CLUSTER["orig"] if v is None and k == "clusterId" else v) for k, v in args.items()})
        am = m.tool_text(name, {k: (CLUSTER["mine"] if v is None and k == "clusterId" else v) for k, v in args.items()})
        sho, shm = shape(ao), shape(am)
        if sho != shm:
            print("DIFF %s:\n  orig=%s\n  mine=%s" % (name, json.dumps(sho, ensure_ascii=False)[:500], json.dumps(shm, ensure_ascii=False)[:500]))
        else:
            print("SAME %s" % name)
    return 0

if __name__ == "__main__":
    sys.exit(main())
