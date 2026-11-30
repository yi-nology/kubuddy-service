#!/usr/bin/env python3
"""plan_sse_e2e.py — plan SSE 通道端到端探针（ISSUE-049 L4 后半）。

协议（对齐原版 SseWebSocket + 前端 frontend/dist/sse.js）：
  连接  ws://{host}:19095/k8s-ws/sse/{clientId}?access_token={JWT}
  入站  {"instruction":"heartbeat"|"subscribe"|"unsubscribe","topics":[...]}
  出站  SseEvent JSON（scope/clusterId/kind/id/data/arrivalTime）

前置：本仓 Go 服务可登录（默认 http://127.0.0.1:19090）、19095 SSE 端口可达、
      python websocket-client；造 plan 优先走 MCP（AK akprobe001/skprobe001 活跃时，
      与 plan_rollback_e2e 同前置），AK 不可用时自动降级为 docker mysql 直插
      PENDING plan 行（本探针验证的是 SSE 协议面，触发点 approve/WS 仍是真实链路）。

流程：登录 admin → MCP 造 plan(PENDING) → 属主连接订阅 → 非属主连接订阅
      → REST approve ⇒ 属主收到 plan-approved 帧、非属主收不到（owner 过滤）
      → 心跳/坏帧/无凭据握手负例 → 清理。

退出码：0=全 PASS；1=有 FAIL；2=环境不可用（SKIP）。
"""
import base64
import json
import sys
import time
import urllib.error
import urllib.request
import uuid

try:
    import websocket
except ImportError:  # noqa: BLE001
    print("SKIP: 需要 python 包 websocket-client（pip install websocket-client）")
    sys.exit(2)

MINE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:19090"
SSE_HOST = sys.argv[2] if len(sys.argv) > 2 else "127.0.0.1:19095"
AK_SK = "Bearer akprobe001.skprobe001"
SSE = "text/event-stream, application/json"
ADMIN = base64.b64encode(b"Kuboard123").decode()
DIFFUSER = base64.b64encode(b"Kuboard123").decode()

results = []


def check(name, ok, detail=""):
    results.append((name, ok, detail))
    print(("PASS " if ok else "FAIL ") + name + ((" | " + detail[:260]) if detail and not ok else ""))


def req(method, url, token=None, body=None, headers=None):
    h = {"Content-Type": "application/json"}
    if token:
        h["Authorization"] = token
    if headers:
        h.update(headers)
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(url, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=20) as resp:
            return resp.status, resp.read().decode()
    except urllib.error.HTTPError as e2:
        return e2.code, e2.read().decode()
    except Exception as e:  # noqa: BLE001
        return 0, str(e)


class MCP:
    """最小 MCP 客户端（initialize + tools/call，SSE 传输）。"""

    def __init__(self):
        st, hdr, sid = self._post({"jsonrpc": "2.0", "id": 1, "method": "initialize",
                                   "params": {"protocolVersion": "2025-03-26", "capabilities": {},
                                              "clientInfo": {"name": "sse-probe", "version": "1"}}})
        if not sid:
            raise RuntimeError("no session id: " + str(st))
        self.sid = sid
        self.n = 1

    def _post(self, body):
        h = {"Content-Type": "application/json", "Authorization": AK_SK, "Accept": SSE,
             "X-Forwarded-For": "10.78.1.2"}
        r = urllib.request.Request(MINE + "/mcp", data=json.dumps(body).encode(), headers=h, method="POST")
        try:
            resp = urllib.request.urlopen(r, timeout=15)
            status, hdrs, raw = resp.status, dict(resp.headers), resp.read()
        except urllib.error.HTTPError as e:
            status, hdrs, raw = e.code, dict(e.headers), e.read()
        sid = hdrs.get("Mcp-Session-Id") or hdrs.get("mcp-session-id")
        return status, hdrs, sid

    def call(self, method, params=None):
        self.n += 1
        body = {"jsonrpc": "2.0", "id": self.n, "method": method}
        if params is not None:
            body["params"] = params
        h = {"Content-Type": "application/json", "Authorization": AK_SK, "Accept": SSE,
             "X-Forwarded-For": "10.78.1.2", "Mcp-Session-Id": self.sid}
        r = urllib.request.Request(MINE + "/mcp", data=json.dumps(body).encode(), headers=h, method="POST")
        try:
            resp = urllib.request.urlopen(r, timeout=25)
            status, raw = resp.status, resp.read().decode()
        except urllib.error.HTTPError as e:
            status, raw = e.code, e.read().decode()
        data = None
        for line in raw.splitlines():
            if line.startswith("data:"):
                data = json.loads(line[5:].strip())
        return status, data

    def tool(self, name, args):
        st, data = self.call("tools/call", {"name": name, "arguments": args})
        if data is None:
            return None
        try:
            return json.loads(data["result"]["content"][0]["text"])
        except Exception:  # noqa: BLE001
            return data


def login(username, password_b64):
    st, b = req("POST", MINE + "/api/login.kuboard.cn/v4/login",
                body={"username": username, "password": password_b64, "userSource": "dao"})
    if st != 200:
        return None
    try:
        return json.loads(b)["data"]["accessToken"]
    except Exception:  # noqa: BLE001
        return None


def sse_connect(jwt, client_id=None):
    """建立 SSE WebSocket（对齐前端：clientId=uuid 去横线、token 走 query）。"""
    cid = client_id or uuid.uuid4().hex
    url = "ws://%s/k8s-ws/sse/%s?access_token=%s" % (SSE_HOST, cid, jwt)
    ws = websocket.create_connection(url, timeout=10)
    return ws, cid


def subscribe(ws, scope="kuboard", cluster="default", kind="change-plan"):
    ws.send(json.dumps({"instruction": "subscribe",
                        "topics": [{"scope": scope, "clusterId": cluster, "kind": kind}]}))


def recv_frame(ws, seconds=10):
    """在 seconds 内收一帧 JSON；超时/非 JSON 返回 None。"""
    ws.settimeout(seconds)
    try:
        raw = ws.recv()
    except Exception:  # noqa: BLE001
        return None
    if not isinstance(raw, str) or not raw.startswith('{"'):
        return None
    try:
        return json.loads(raw)
    except Exception:  # noqa: BLE001
        return None


def sql(q):
    """docker mysql 直查（plan_rollback_e2e 同款依赖）。"""
    import subprocess
    out = subprocess.run(
        ["docker", "exec", "kb-ddl-test-mysql", "mysql", "-uroot", "-pkuboard", "-N", "-e", q],
        capture_output=True, text=True)
    return out.stdout.strip()


def seed_plan_via_sql():
    """AK 不可用时的降级：直插 PENDING plan + step（触发点仍是真实 REST approve）。"""
    uid = sql("SELECT id FROM kuboard.kb_u_user WHERE username='admin' AND deleted=0 LIMIT 1")
    if not uid:
        return None, None
    pid = "sse-e2e-" + uuid.uuid4().hex[:20]
    sid = "sse-e2e-step-" + uuid.uuid4().hex[:16]
    sql("INSERT INTO kuboard.kb_mcp_change_plan "
        "(id, user_id, description, status, create_time, expires_at, resource_version) "
        "VALUES ('%s', '%s', 'e2e: plan sse', 'PENDING', NOW(), NOW() + INTERVAL 1 HOUR, 0)" % (pid, uid))
    # dry_run/apply_status_code 必须写 0：原版 toStepEntity 落 primitive int（默认 0），
    # 正常计划恒非空；不写 ⇒ NULL 是原版**造不出来**的脏数据，approve 会按原版
    # Integer 拆箱 NPE 返回 500（ISSUE-058③），探针就永远测不到正常批准流了。
    sql("INSERT INTO kuboard.kb_mcp_change_plan_step "
        "(id, plan_id, seq, tool_name, description, status, approved, "
        " dry_run_status_code, apply_status_code, create_time) "
        "VALUES ('%s', '%s', 1, 'apply_k8s', 'sse probe step', 'PENDING', 1, 0, 0, NOW())" % (sid, pid))
    row = sql("SELECT status FROM kuboard.kb_mcp_change_plan WHERE id='%s'" % pid)
    return (pid if row == "PENDING" else None), uid


def main():
    print("=== plan SSE e2e (ISSUE-049 L4) ===")
    jwt = login("admin", ADMIN)
    if not jwt:
        print("SKIP: 无法登录 admin（服务在 %s？）" % MINE)
        return 2
    diff_jwt = login("diffuser", DIFFUSER)

    # 造 PENDING plan：MCP 优先（create → append → finalize），
    # AK 失效 ⇒ 降级 SQL 直插（S1-S3 合并为一步断言）。
    m = None
    pid = None
    try:
        m = MCP()
    except Exception as e:  # noqa: BLE001
        print("NOTE: MCP 不可用（%s），降级 SQL 造行" % str(e)[:120])
    if m is not None:
        p = m.tool("create_plan", {"description": "e2e: plan sse"})
        pid = (p or {}).get("planId")
        check("S1 create_plan", bool(pid), json.dumps(p)[:200])
        if not pid:
            return 1
        p = m.tool("append_step_to_plan", {
            "planId": pid, "tool": "apply_k8s",
            "args": {"clusterId": "sse-probe-none", "apiGroup": "", "resource": "configmaps",
                     "namespace": "default", "yaml": "apiVersion: v1\nkind: ConfigMap\n"},
            "description": "sse probe step"})
        check("S2 append_step", p is not None and p.get("accepted") is not False, json.dumps(p)[:200])
        p = m.tool("finalize_plan", {"planId": pid})
        check("S3 finalize → PENDING", (p or {}).get("status") == "PENDING", json.dumps(p)[:200])
    else:
        pid, _ = seed_plan_via_sql()
        check("S1-S3 降级造行 PENDING plan", bool(pid), "seed_plan_via_sql 失败")
        if not pid:
            return 1

    # 属主（admin）连接 + 订阅。
    owner_ws = None
    other_ws = None
    try:
        owner_ws, _ = sse_connect(jwt)
        check("S4 属主握手 101", True)
    except Exception as e:  # noqa: BLE001
        check("S4 属主握手 101", False, str(e))
        return 1

    # 心跳帧：服务端应静默接受（不因心跳断开）。
    try:
        owner_ws.send(json.dumps({"instruction": "heartbeat"}))
        check("S5 心跳帧接受", True)
    except Exception as e:  # noqa: BLE001
        check("S5 心跳帧接受", False, str(e))

    # 非 JSON 入站（首字符非 '{'）：服务端静默忽略，会话不断。
    try:
        owner_ws.send("ping-not-json")
        owner_ws.send(json.dumps({"instruction": "heartbeat"}))
        check("S6 非 JSON 入站忽略且会话存活", True)
    except Exception as e:  # noqa: BLE001
        check("S6 非 JSON 入站忽略且会话存活", False, str(e))

    subscribe(owner_ws)

    # 非属主（diffuser）连接同 topic：owner 过滤负例。
    if diff_jwt:
        try:
            other_ws, _ = sse_connect(diff_jwt)
            subscribe(other_ws)
            check("S7 非属主连接+订阅", True)
        except Exception as e:  # noqa: BLE001
            check("S7 非属主连接+订阅", False, str(e))
            other_ws = None

    # 触发 plan 变化：REST approve。
    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/approve" % pid,
                token="Bearer " + jwt, body={})
    d = json.loads(b) if b.startswith("{") else {}
    check("S8 approve 200 + approvalToken", st == 200 and bool(d.get("approvalToken")), b[:220])

    # 断言属主收到帧（异步队列，给 10s）。
    frame = recv_frame(owner_ws, 10)
    if frame is None:
        check("S9 属主收到 plan_approved 帧", False, "10s 内无帧")
    else:
        data = frame.get("data") or {}
        ok = (frame.get("id") == "plan-approved-" + pid
              and frame.get("scope") == "kuboard"
              and frame.get("clusterId") == "default"
              and frame.get("kind") == "change-plan"
              and data.get("type") == "plan_changed"
              and data.get("event") == "approved"
              and data.get("planId") == pid
              and data.get("status") == "APPROVED"
              and "arrivalTime" in frame)
        check("S9 属主收到 plan_approved 帧", ok, json.dumps(frame)[:300])
        # arrivalTime 布局 = 2006-01-02T15:04:05.000+08:00
        at = frame.get("arrivalTime", "")
        check("S10 arrivalTime 布局", len(at) >= 25 and "T" in at and "+" in at, at)

    # 非属主不应收到（owner 过滤）。
    if other_ws:
        stray = recv_frame(other_ws, 3)
        check("S11 非属主收不到（owner 过滤）", stray is None, json.dumps(stray)[:200] if stray else "")

    # 无凭据握手 ⇒ 401。
    try:
        bad_url = "ws://%s/k8s-ws/sse/%s" % (SSE_HOST, uuid.uuid4().hex)
        websocket.create_connection(bad_url, timeout=5)
        check("S12 无凭据握手 401", False, "握手竟成功")
    except Exception as e:  # noqa: BLE001
        check("S12 无凭据握手 401", True, str(e)[:80])

    # 断开清理：属主关闭后，再发事件不应炸（服务端侧计数归零靠单测钉）。
    try:
        owner_ws.close()
        check("S13 属主干净断开", True)
    except Exception as e:  # noqa: BLE001
        check("S13 属主干净断开", False, str(e))

    # 清理：REJECTED 态（reject 允许 APPROVED），再 best-effort 删行。
    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/reject" % pid,
                token="Bearer " + jwt, body={"reason": "e2e cleanup"})
    check("S14 cleanup reject", st == 200, b[:160])
    try:
        sql("DELETE FROM kuboard.kb_mcp_change_plan_step WHERE plan_id='%s'" % pid)
        sql("DELETE FROM kuboard.kb_mcp_change_plan WHERE id='%s'" % pid)
    except Exception:  # noqa: BLE001
        pass

    if other_ws:
        try:
            other_ws.close()
        except Exception:  # noqa: BLE001
            pass

    failed = [r for r in results if not r[1]]
    print("=== %d/%d PASS ===" % (len(results) - len(failed), len(results)))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
