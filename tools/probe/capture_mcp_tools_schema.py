#!/usr/bin/env python3
"""从**原版运行实例**抓 MCP tools/list，产出 analysis/mcp-tools-schema.json。

用法（必须在 kubuddy-service/ 目录下跑）：
    python3 tools/probe/capture_mcp_tools_schema.py --base http://127.0.0.1:19080 \
        --ak akprobe001 --sk <secret> [--out analysis/mcp-tools-schema.json]

为什么需要它
------------
pkg/mcp/tools.go 的 inputSchema 有两个来源：
  1) analysis/api-map.json —— 从**当前**上游 Java 源码抽取的 @ToolParam；
  2) analysis/mcp-tools-schema.json —— 某次运行实例 tools/list 的**快照**。

上游 v4.3.7.1 给 create_plan / apply_plan / list_k8s 加了参数。若第 2 份
快照停在上一个版本，生成器就会拿**过期快照**覆盖**新鲜抽取**，于是复刻端
少了 taskId / taskTitle —— 而 apply_plan_after_approval 的 taskId 亲和性
校验正依赖 create_plan 能写进 client_task_id。

本脚本把第 2 份真相源刷新到与第 1 份同版本。

认证
----
原版 /mcp 只认 API Key（Authorization: Bearer <AK>.<SK>），不认 JWT。
上游 kb_u_key_secret.secret 是**明文**存储（MessageDigest.isEqual 比对），
因此可以直接在库里种一条测试 key。

MCP 开关
--------
ConfigMcp.enabled 默认 false ⇒ /mcp 返回 404 "MCP endpoint is disabled"。
需先把该配置置为 enabled（改完等 Caffeine 缓存过期，5s）。
"""
import argparse
import json
import sys
import urllib.error
import urllib.request

SSE_ACCEPT = "text/event-stream, application/json"


def http_post(url, body, headers, read_timeout=10.0, idle=2.0):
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
            pass
        return status, hdr, b"".join(chunks)


def sse_payload(body_bytes):
    """从 SSE 帧里抽 data: 后的 JSON。"""
    text = body_bytes.decode("utf-8", "replace")
    for line in text.splitlines():
        if line.startswith("data:"):
            try:
                return json.loads(line[5:].strip())
            except Exception:
                return None
    return None


def capture(base, ak, sk):
    creds = {"Authorization": "Bearer %s.%s" % (ak, sk), "Accept": SSE_ACCEPT}
    st, hdr, body = http_post(
        base + "/mcp",
        {"jsonrpc": "2.0", "id": 1, "method": "initialize",
         "params": {"protocolVersion": "2025-03-26", "capabilities": {},
                    "clientInfo": {"name": "capture", "version": "1"}}},
        creds)
    if st != 200:
        raise SystemExit("initialize 失败：HTTP %s %s" % (st, body[:300].decode("utf-8", "replace")))
    sid = hdr.get("Mcp-Session-Id") or hdr.get("mcp-session-id")
    if not sid:
        raise SystemExit("initialize 没返回 Mcp-Session-Id：%s" % hdr)

    hs = dict(creds)
    hs["Mcp-Session-Id"] = sid
    st, _, body = http_post(base + "/mcp", {"jsonrpc": "2.0", "id": 2, "method": "tools/list"}, hs)
    if st != 200:
        raise SystemExit("tools/list 失败：HTTP %s %s" % (st, body[:300].decode("utf-8", "replace")))
    payload = sse_payload(body)
    if not payload:
        raise SystemExit("tools/list 没解析出 SSE 负载：%s" % body[:400].decode("utf-8", "replace"))
    tools = payload.get("result", {}).get("tools", [])
    if not tools:
        raise SystemExit("tools/list 返回 0 个工具")
    out = []
    for t in tools:
        out.append({
            "name": t.get("name"),
            "description": t.get("description") or "",
            "inputSchema": t.get("inputSchema") or {},
        })
    out.sort(key=lambda x: x["name"])
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default="http://127.0.0.1:19080")
    ap.add_argument("--ak", default="akprobe001")
    ap.add_argument("--sk", required=True)
    ap.add_argument("--out", default="analysis/mcp-tools-schema.json")
    args = ap.parse_args()

    tools = capture(args.base.rstrip("/"), args.ak, args.sk)
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(tools, f, ensure_ascii=False, indent=1)
        f.write("\n")
    print("抓到 %d 个工具 → %s" % (len(tools), args.out))
    for t in tools:
        props = list((t.get("inputSchema") or {}).get("properties", {}).keys())
        print("  %-34s %s" % (t["name"], ",".join(props)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
