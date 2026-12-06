#!/usr/bin/env python3
"""MCP plan 流程对打：原版 vs 复刻，逐场景比对。

用法（必须在 kubuddy-service/ 目录跑）：
    MCP_SK=skprobe001 python3 tools/probe/probe_mcp_plan_diff.py

场景：create_plan → append_step_to_plan → finalize_plan → get_plan_approve_status → apply_plan
比对点：状态码 / isError / 文案骨架（planId、状态、stepCount 等字段名与取值）
"""
import json
import os
import re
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


def run(base):
    hs = {"Authorization": "Bearer %s.%s" % (AK, SK), "Accept": SSE_ACCEPT}
    st, hdr, raw = post(base + "/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize",
                                        "params": {"protocolVersion": "2025-03-26",
                                                   "capabilities": {},
                                                   "clientInfo": {"name": "probe", "version": "1"}}}, hs)
    sid = hdr.get("Mcp-Session-Id") or hdr.get("mcp-session-id")
    if not sid:
        return {"error": "initialize failed: %s %s" % (st, raw[:200])}
    hs["Mcp-Session-Id"] = sid

    out = {}

    def call(name, args, idx):
        st, hdr, raw = post(base + "/mcp", {"jsonrpc": "2.0", "id": idx, "method": "tools/call",
                                            "params": {"name": name, "arguments": args}}, hs)
        p = sse_data(raw)
        if not p:
            return {"http": st, "raw": raw.decode("utf-8", "replace")[:200]}
        res = p.get("result")
        if res is None:
            return {"http": st, "error": p.get("error")}
        item = {"http": st, "isError": res.get("isError")}
        text = (res.get("content") or [{}])[0].get("text", "")
        try:
            item["json"] = json.loads(text)
        except Exception:
            item["text"] = text
        return item

    c = call("create_plan", {"description": "探针：创建一个测试 plan"}, 2)
    out["create_plan"] = c
    plan_id = (c.get("json") or {}).get("planId")

    if plan_id:
        out["append_step_to_plan"] = call("append_step_to_plan", {
            "planId": plan_id,
            "tool": "apply_k8s",
            "args": {"clusterId": "no-such-cluster", "apiGroup": "", "resource": "configmaps",
                     "namespace": "default",
                     "yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: probe\n  namespace: default\n"},
            "description": "探针：追加一个 apply 步骤",
        }, 3)
        out["finalize_plan"] = call("finalize_plan", {"planId": plan_id}, 4)
        out["get_plan_approve_status"] = call("get_plan_approve_status", {"planId": plan_id}, 5)
        out["apply_plan"] = call("apply_plan", {"planId": plan_id, "approvalToken": "at-bogus"}, 6)

    # 白名单外的子工具
    out["append_bad_tool"] = call("append_step_to_plan", {
        "planId": plan_id or "x", "tool": "list_clusters", "args": {}, "description": "越权工具",
    }, 7)
    return out


def normalize(obj):
    """把 planId / 时间戳等易变值归一化。"""
    s = json.dumps(obj, ensure_ascii=False, sort_keys=True)
    s = re.sub(r'"planId":\s*"[0-9a-z]{12}"', '"planId":"<PLANID>"', s)
    s = re.sub(r'"stepId":\s*"[0-9a-z]{12}"', '"stepId":"<STEPID>"', s)
    s = re.sub(r'"createdAt":\s*"[^"]+"', '"createdAt":"<TS>"', s)
    s = re.sub(r'"expiresAt":\s*"[^"]+"', '"expiresAt":"<TS>"', s)
    s = re.sub(r'\\"timestamp\\":\\"[^\\"]+\\"', '\\\\"timestamp\\\\":\\\\"<TS>\\\\"', s)
    # 文案里的裸 planId（如 "plan 9zourfeeuccg has no steps"）也归一化
    s = re.sub(r'\b[0-9a-z]{12}\b', '<ID>', s)
    return s


def main():
    orig = run(os.environ.get("ORIG_BASE", "http://127.0.0.1:19080"))
    mine = run(os.environ.get("MINE_BASE", "http://127.0.0.1:19090"))
    print("=== 场景比对 ===")
    all_ok = True
    for key in sorted(set(orig) | set(mine)):
        o, m = orig.get(key), mine.get(key)
        same = normalize(o) == normalize(m)
        all_ok = all_ok and same
        print("%-24s %s" % (key, "一致" if same else "差异"))
        if not same:
            print("   orig:", json.dumps(o, ensure_ascii=False)[:400])
            print("   mine:", json.dumps(m, ensure_ascii=False)[:400])
    with open("/tmp/mcp_plan_diff.json", "w") as f:
        json.dump({"orig": orig, "mine": mine}, f, ensure_ascii=False, indent=1)
    print("\n结论:", "全一致" if all_ok else "存在差异")
    return 0 if all_ok else 1


if __name__ == "__main__":
    sys.exit(main())
