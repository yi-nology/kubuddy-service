#!/usr/bin/env python3
"""MCP 契约探针：对打原版 /mcp 与复刻 /mcp。

用法（必须在 kubuddy-service/ 目录下跑）：
    python3 tools/probe/probe_mcp_contract.py --orig http://127.0.0.1:19080 --mine http://127.0.0.1:19090

覆盖：
  * initialize：状态码、响应头（Mcp-Session-Id 等）、响应体
  * tools/list：工具名 / description / inputSchema 逐项比对
  * 认证失败形态：JWT 打 /mcp、无 Accept 头、错误 session id
  * 错误形态：未知 method、未知 tool、缺参数

产物：/tmp/mcp_contract_orig.json、/tmp/mcp_contract_mine.json、/tmp/mcp_contract_diff.json
"""
import json
import re
import os
import sys
import urllib.error
import urllib.request

# 探针夹具：akprobe001 是测试库里的 API Key（secret 仅测试用）
AK = os.environ.get("MCP_AK", "akprobe001")
SK = os.environ.get("MCP_SK", "")

SSE_ACCEPT = "text/event-stream, application/json"


def http_post(url, body, headers, read_timeout=6.0, idle=1.5):
    """POST 并增量读取响应。

    原版 /mcp 对某些 method 返回**不关闭**的 SSE 流（chunked）⇒ 必须
    「读到有内容 + 静默一小段时间」就收手，不能等 EOF。
    """
    data = json.dumps(body).encode() if isinstance(body, (dict, list)) else body
    req = urllib.request.Request(url, data=data, method="POST")
    req.add_header("Content-Type", "application/json")
    for k, v in headers.items():
        if v is not None:
            req.add_header(k, v)
    try:
        resp = urllib.request.urlopen(req, timeout=read_timeout)
    except urllib.error.HTTPError as e:
        resp = e
    with resp:
        status = resp.status
        hdr = dict(resp.headers)
        chunks = []
        try:
            while True:
                chunk = resp.read(65536)
                if not chunk:
                    break
                chunks.append(chunk)
                resp.fp.raw._sock.settimeout(idle)  # type: ignore[attr-defined]
        except Exception:
            pass  # 静默超时 = SSE 流未关闭，按已读内容判定
        return status, hdr, b"".join(chunks)


def sse_payload(body_bytes):
    """从 SSE 帧里抽 data: 后的 JSON。"""
    text = body_bytes.decode("utf-8", "replace")
    for line in text.splitlines():
        if line.startswith("data:"):
            return json.loads(line[5:].strip())
    return None


def probe(base, sk):
    out = {"base": base}
    ak_sk = f"{AK}.{sk}"

    # 1) 无凭据 ⇒ 401
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize"}, {})
    out["no_auth"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")[:400]}

    # 1b) 错 AK.SK ⇒ ?
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize"},
                              {"Authorization": "Bearer akprobe001.wrongsecret", "Accept": SSE_ACCEPT})
    out["bad_secret"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")[:400]}

    # 1c) 不存在的 AK ⇒ ?
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize"},
                              {"Authorization": "Bearer nosuchkey.xxxxxxxx", "Accept": SSE_ACCEPT})
    out["bad_key"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")[:400]}

    # 2) JWT 打 /mcp ⇒ 401（AK.SK 才认）
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize"},
                              {"Authorization": "Bearer eyJhbGciOiJIUzI1NiJ9.fake.fake",
                               "Accept": SSE_ACCEPT})
    out["jwt_auth"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")[:400]}

    # 3) 正确 AK.SK + initialize
    st, hdr, body = http_post(base + "/mcp",
                              {"jsonrpc": "2.0", "id": 1, "method": "initialize",
                               "params": {"protocolVersion": "2025-03-26",
                                          "capabilities": {},
                                          "clientInfo": {"name": "probe", "version": "1"}}},
                              {"Authorization": "Bearer " + ak_sk, "Accept": SSE_ACCEPT})
    sid = hdr.get("Mcp-Session-Id") or hdr.get("mcp-session-id")
    out["initialize"] = {
        "status": st,
        "headers": {k: v for k, v in hdr.items() if k.lower() not in ("date", "server")},
        "body": body.decode("utf-8", "replace")[:1200],
        "session_id": sid,
    }
    if not sid:
        return out

    hs = {"Authorization": "Bearer " + ak_sk, "Accept": SSE_ACCEPT, "Mcp-Session-Id": sid}

    # 4) tools/list
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 2, "method": "tools/list"}, hs)
    payload = sse_payload(body)
    out["tools_list"] = {
        "status": st,
        "content_type": hdr.get("Content-Type") or hdr.get("content-type"),
        "raw_head": body.decode("utf-8", "replace")[:300],
        "tools": (payload or {}).get("result", {}).get("tools", []) if payload else [],
    }

    # 5) 未知 method
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 3, "method": "no/such/method"}, hs)
    out["unknown_method"] = {"status": st, "body": body.decode("utf-8", "replace")[:400]}

    # 6) 未知 tool
    st, hdr, body = http_post(base + "/mcp",
                              {"jsonrpc": "2.0", "id": 4, "method": "tools/call",
                               "params": {"name": "no_such_tool", "arguments": {}}}, hs)
    out["unknown_tool"] = {"status": st, "body": body.decode("utf-8", "replace")[:600]}

    # 7) 缺参数（clusterId 必填）
    st, hdr, body = http_post(base + "/mcp",
                              {"jsonrpc": "2.0", "id": 5, "method": "tools/call",
                               "params": {"name": "list_namespaces", "arguments": {}}}, hs)
    out["missing_arg"] = {"status": st, "body": body.decode("utf-8", "replace")[:600]}

    # 8) 真实调用 list_clusters
    st, hdr, body = http_post(base + "/mcp",
                              {"jsonrpc": "2.0", "id": 6, "method": "tools/call",
                               "params": {"name": "list_clusters", "arguments": {}}}, hs)
    out["list_clusters"] = {"status": st, "body": body.decode("utf-8", "replace")[:800]}

    # 9) 错误 session id
    hs_bad = dict(hs)
    hs_bad["Mcp-Session-Id"] = "00000000-0000-0000-0000-000000000000"
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 7, "method": "tools/list"}, hs_bad)
    out["bad_session"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 10) 缺 Accept 头
    hs_noaccept = {"Authorization": "Bearer " + ak_sk, "Mcp-Session-Id": sid}
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 8, "method": "tools/list"}, hs_noaccept)
    out["no_accept"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 11) 优先级：坏 session + 缺 Accept（哪个先报？）
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 9, "method": "tools/list"}, hs_bad)
    out["bad_session_no_accept"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 12) 优先级：无凭据 + 缺 Accept
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 10, "method": "tools/list"}, {})
    out["no_auth_no_accept"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 13) 无凭据但带 session id
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 11, "method": "tools/list"},
                              {"Mcp-Session-Id": sid, "Accept": SSE_ACCEPT})
    out["no_auth_with_session"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 14) 有凭据但**无 session 头**
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 12, "method": "tools/list"},
                              {"Authorization": "Bearer " + ak_sk, "Accept": SSE_ACCEPT})
    out["no_session_header"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 15) 只 Accept: application/json
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 13, "method": "tools/list"},
                              {"Authorization": "Bearer " + ak_sk, "Accept": "application/json",
                               "Mcp-Session-Id": sid})
    out["accept_json_only"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 16) 只 Accept: text/event-stream
    st, hdr, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 14, "method": "tools/list"},
                              {"Authorization": "Bearer " + ak_sk, "Accept": "text/event-stream",
                               "Mcp-Session-Id": sid})
    out["accept_sse_only"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    # 17) initialize 无 Accept
    st, hdr, body = http_post(base + "/mcp",
                              {"jsonrpc": "2.0", "id": 15, "method": "initialize"},
                              {"Authorization": "Bearer " + ak_sk})
    out["init_no_accept"] = {"status": st, "headers": hdr, "body": body.decode("utf-8", "replace")}

    return out


def diff_tools(orig_tools, mine_tools):
    o = {t["name"]: t for t in orig_tools}
    m = {t["name"]: t for t in mine_tools}
    res = {
        "orig_only": sorted(set(o) - set(m)),
        "mine_only": sorted(set(m) - set(o)),
        "desc_diff": [],
        "schema_diff": [],
    }
    for name in sorted(set(o) & set(m)):
        if o[name].get("description") != m[name].get("description"):
            res["desc_diff"].append({"name": name,
                                     "orig": o[name].get("description"),
                                     "mine": m[name].get("description")})
        if o[name].get("inputSchema") != m[name].get("inputSchema"):
            res["schema_diff"].append({"name": name,
                                       "orig": o[name].get("inputSchema"),
                                       "mine": m[name].get("inputSchema")})
    return res


def normalize(text, sid):
    """归一化易变部分：会话 id、时间戳。"""
    if not text:
        return text
    if sid:
        text = text.replace(sid, "<SID>")
    text = re.sub(r'"timestamp":"[^"]+"', '"timestamp":"<TS>"', text)
    text = re.sub(r"\\\"timestamp\\\":\\\"[^\\\"]+\\\"", r"\\\"timestamp\\\":\\\"<TS>\\\"", text)
    return text


def diff_bodies(orig, mine, sid_o, sid_m):
    res = {}
    for key in orig:
        if key in ("tools_list", "base"):
            continue
        if not isinstance(orig.get(key), dict) or not isinstance(mine.get(key), dict):
            continue
        ob = normalize(orig.get(key, {}).get("body", ""), sid_o)
        mb = normalize(mine.get(key, {}).get("body", ""), sid_m)
        if ob != mb:
            res[key] = {"orig": ob[:900], "mine": mb[:900]}
    return res


def main():
    import argparse
    ap = argparse.ArgumentParser()
    ap.add_argument("--orig", default="http://127.0.0.1:19080")
    ap.add_argument("--mine", default="http://127.0.0.1:19090")
    ap.add_argument("--sk", default=SK)
    args = ap.parse_args()

    if not args.sk:
        print("需要 MCP_SK 环境变量或 --sk 参数（akprobe001 的 secret）")
        return 1

    orig = probe(args.orig, args.sk)
    mine = probe(args.mine, args.sk)
    with open("/tmp/mcp_contract_orig.json", "w") as f:
        json.dump(orig, f, ensure_ascii=False, indent=1)
    with open("/tmp/mcp_contract_mine.json", "w") as f:
        json.dump(mine, f, ensure_ascii=False, indent=1)

    d = diff_tools(orig.get("tools_list", {}).get("tools", []),
                   mine.get("tools_list", {}).get("tools", []))
    with open("/tmp/mcp_contract_diff.json", "w") as f:
        json.dump(d, f, ensure_ascii=False, indent=1)

    print("=== 工具名差异 ===")
    print("原版 %d 个 / 复刻 %d 个" % (len(orig.get("tools_list", {}).get("tools", [])),
                                       len(mine.get("tools_list", {}).get("tools", []))))
    print("orig_only:", d["orig_only"])
    print("mine_only:", d["mine_only"])
    print("desc_diff:", [x["name"] for x in d["desc_diff"]])
    print("schema_diff:", [x["name"] for x in d["schema_diff"]])
    print("\n=== 各场景状态码 ===")
    for key in ("no_auth", "bad_secret", "bad_key", "jwt_auth", "initialize", "tools_list",
                "unknown_method", "unknown_tool", "missing_arg", "list_clusters",
                "bad_session", "no_accept"):
        o = orig.get(key, {})
        m = mine.get(key, {})
        print("%-16s orig=%s mine=%s" % (key, o.get("status"), m.get("status")))

    bd = diff_bodies(orig, mine,
                     orig.get("initialize", {}).get("session_id"),
                     mine.get("initialize", {}).get("session_id"))
    with open("/tmp/mcp_contract_body_diff.json", "w") as f:
        json.dump(bd, f, ensure_ascii=False, indent=1)
    print("\n=== 响应体差异（归一化后） ===")
    print("不一致场景:", sorted(bd))
    return 0


if __name__ == "__main__":
    sys.exit(main())
