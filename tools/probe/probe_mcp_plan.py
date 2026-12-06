#!/usr/bin/env python3
"""原版 /mcp plan 工具实测探针：create_plan → append → finalize → status。

用法（必须在 kubuddy-service/ 目录跑）：
    MCP_SK=skprobe001 python3 tools/probe/probe_mcp_plan.py --base http://127.0.0.1:19080
"""
import json
import os
import sys
import urllib.error
import urllib.request

AK = os.environ.get("MCP_AK", "akprobe001")
SK = os.environ.get("MCP_SK", "")
SSE_ACCEPT = "text/event-stream, application/json"


def post(url, body, headers, idle=1.5):
    data = json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    for k, v in headers.items():
        if v is not None:
            req.add_header(k, v)
    try:
        resp = urllib.request.urlopen(req, timeout=10)
    except urllib.error.HTTPError as e:
        resp = e
    with resp:
        chunks = []
        try:
            while True:
                c = resp.read(65536)
                if not c:
                    break
                chunks.append(c)
                resp.fp.raw._sock.settimeout(idle)
        except Exception:
            pass
        return resp.status, dict(resp.headers), b"".join(chunks)


def sse_data(raw):
    for line in raw.decode("utf-8", "replace").splitlines():
        if line.startswith("data:"):
            return json.loads(line[5:].strip())
    return None


def main():
    base = sys.argv[sys.argv.index("--base") + 1] if "--base" in sys.argv else "http://127.0.0.1:19080"
    ak = "Bearer %s.%s" % (AK, SK)
    hs = {"Authorization": ak, "Accept": SSE_ACCEPT}

    st, hdr, raw = post(base + "/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize",
                                        "params": {"protocolVersion": "2025-03-26",
                                                   "capabilities": {},
                                                   "clientInfo": {"name": "probe", "version": "1"}}}, hs)
    sid = hdr.get("Mcp-Session-Id") or hdr.get("mcp-session-id")
    print("initialize:", st, "sid=", sid, raw[:200])
    if not sid:
        return 1
    hs["Mcp-Session-Id"] = sid

    def call(name, args, idx):
        st, hdr, raw = post(base + "/mcp", {"jsonrpc": "2.0", "id": idx, "method": "tools/call",
                                            "params": {"name": name, "arguments": args}}, hs)
        p = sse_data(raw)
        print("--- %s (%s)" % (name, st))
        print(json.dumps(p, ensure_ascii=False, indent=1)[:1800])
        return p

    p = call("create_plan", {"description": "探针：创建一个测试 plan"}, 2)
    plan_id = None
    try:
        plan_id = p["result"]["content"][0]["text"]
        plan_id = json.loads(plan_id).get("planId")
    except Exception:
        pass
    print("planId =", plan_id)

    if plan_id:
        call("append_step_to_plan", {
            "planId": plan_id,
            "tool": "apply_k8s",
            "args": {"clusterId": "no-such-cluster", "apiGroup": "", "resource": "configmaps",
                     "namespace": "default", "yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: probe\n  namespace: default\n"},
            "description": "探针：追加一个 apply 步骤",
        }, 3)
        call("finalize_plan", {"planId": plan_id}, 4)
        call("get_plan_approve_status", {"planId": plan_id}, 5)
        call("apply_plan", {"planId": plan_id, "approvalToken": "at-bogus"}, 6)
    return 0


if __name__ == "__main__":
    sys.exit(main())
