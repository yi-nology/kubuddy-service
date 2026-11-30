#!/usr/bin/env python3
"""MCP 总开关 —— 真机 e2e 回归（2026-11-21 高危修复）。

背景：Go 侧此前**完全没读** ConfigMcp.enabled，而原版与 Go 的默认值都是
enabled=false ⇒ "默认关闭"的 MCP 开关实际形同虚设：/mcp 完整可用
（tools/list + tools/call + 资源订阅）。

原版语义（cn/kuboard/mcp/security/McpAuthenticationFilter.java:103-121 与 :296-299）：
  · 未启用 ⇒ 404 + {"jsonrpc":"2.0","id":null,"error":{"code":-32001,
    "message":"MCP endpoint is disabled"}}（**排在凭据校验之前**）
  · 启用   ⇒ 进凭据校验（无凭据 ⇒ 401 "Authentication required: …"）

⚠️ 翻转必须走**管理 API**（PUT system-config）而不是直改 SQL：
   Go 的 sysconf 有进程内读缓存，只有 API 写路径会调 Invalidate()；
   直改 SQL 不会失效 ⇒ 后端仍按旧值服务（第一版探针就栽在这里）。
探针结束前把配置恢复原值（finally 兜底）。

用法：
    python3 tools/probe/mcp_switch_e2e.py [BASE_URL]
    # BASE_URL 默认 http://127.0.0.1:19090
    # 依赖：admin 可登录，且 kb_system_config 存在 ConfigMcp 行（uid 00000001000）。
"""
import base64
import json
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:19090"
MCP_UID = "00000001000"
PASS_B64 = base64.b64encode(b"Kuboard123").decode()
FAIL = []


def call(method, path, body=None, token=None):
    headers = {"Content-Type": "application/json", "X-Forwarded-For": "10.88.9.52"}
    data = json.dumps(body).encode() if body is not None else b""
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")


def login(user):
    st, body = call("POST", "/api/login.kuboard.cn/v4/login",
                    {"username": user, "password": PASS_B64, "userSource": "dao"})
    if st != 200:
        return None
    return json.loads(body)["data"]["accessToken"]


def get_cfg(token):
    st, body = call("GET", "/api/config.kuboard.cn/v4/system-config/" + MCP_UID, token=token)
    if st != 200:
        raise RuntimeError("读 ConfigMcp 失败: %s %s" % (st, body[:200]))
    return json.loads(body)["data"]["spec"]["data"]


def get_cfg_full(token):
    """取完整 SystemConfig 对象（含 metadata.name / spec.targetType 等）。

    ⚠️ 原版 Java 的写接口会读 metadata.name（缺失即 500
    "Cannot invoke String.startsWith(String) because \"name\" is null"），
    只传 uid 写不进去 ⇒ 写路径必须带回原对象除 data 以外的全部字段。
    """
    st, body = call("GET", "/api/config.kuboard.cn/v4/system-config/" + MCP_UID, token=token)
    if st != 200:
        raise RuntimeError("读 ConfigMcp 失败: %s %s" % (st, body[:200]))
    return json.loads(body)["data"]


def put_cfg(token, cfg_full, data):
    spec = cfg_full.get("spec", {})
    payload = {
        "metadata": {
            "name": cfg_full.get("metadata", {}).get("name", "ConfigMcp"),
            "uid": MCP_UID,
        },
        "spec": {
            "data": data,
            "targetService": spec.get("targetService"),
            "targetType": spec.get("targetType"),
            "inject": spec.get("inject", False),
        },
        "kind": cfg_full.get("kind", "SystemConfig"),
        "apiVersion": cfg_full.get("apiVersion", "config.kuboard.cn/v4"),
    }
    st, body = call("PUT", "/api/config.kuboard.cn/v4/system-config/" + MCP_UID,
                    payload, token=token)
    if st != 200:
        raise RuntimeError("写 ConfigMcp 失败: %s %s" % (st, body[:300]))


def probe(path="/mcp"):
    return call("POST", path)


def check(name, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else " :: " + str(detail)[:300]))
    if not cond:
        FAIL.append(name)


def main():
    global BASE
    args = sys.argv[1:]
    if args:
        BASE = args[0]
    token = login("admin")
    if not token:
        print("FAIL admin 登录失败")
        return 1
    cfg_full = get_cfg_full(token)
    orig = dict(cfg_full["spec"]["data"])
    print("== 原 ConfigMcp.enabled =", orig.get("enabled"), "==")
    try:
        off = dict(orig)
        off["enabled"] = False
        put_cfg(token, cfg_full, off)

        st, body = probe("/mcp")
        check("关闭 MCP ⇒ 404", st == 404, st)
        check("关闭 MCP ⇒ 体含 'MCP endpoint is disabled'",
              "MCP endpoint is disabled" in body, body[:200])
        st, _ = probe("/mcp-subscriptions/abc")
        check("关闭 MCP ⇒ 订阅路径也 404", st == 404, st)

        # 显式置 enabled=True（不依赖"原值即开"这一前置假设：
        # 差分台当前原值为 False，若按旧脚本 put(orig) 只会写回 False ⇒ 开启阶段形同虚设）
        on = dict(orig)
        on["enabled"] = True
        put_cfg(token, cfg_full, on)
        st, body = probe("/mcp")
        check("开启 MCP ⇒ 无凭据 401（不是 404）", st == 401, st)
        check("开启 MCP ⇒ 体含 'Authentication required'",
              "Authentication required" in body, body[:200])
        print("   401 体 =", body[:300])
    finally:
        try:
            put_cfg(token, cfg_full, orig)
            now = get_cfg(token)
            print("== 已恢复 ConfigMcp.enabled =", now.get("enabled"), "==")
        except Exception as e:  # noqa: BLE001
            print("!! 恢复 ConfigMcp 失败:", e)
            FAIL.append("恢复原配置")
    print("\nFAIL=%d" % len(FAIL))
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
