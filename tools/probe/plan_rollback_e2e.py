#!/usr/bin/env python3
"""plan_rollback_e2e.py — ISSUE-010 变更计划真回滚 e2e（对拍 orig 行为语义）。

前置：mine(19090) + k3s 集群可达；MCP AK akprobe001/skprobe001 活跃。
流程：kubectl 造 ORIGINAL configmap → plan(apply UPDATED) → approve → apply
  ⇒ beforeObj=ORIGINAL、集群=UPDATED → rollback ⇒ 集群恢复 ORIGINAL、step=ROLLED_BACK、
  plan 状态不变 → 负例矩阵 → cleanup。
"""
import base64, json, subprocess, sys, time, urllib.request, urllib.error

MINE = "http://127.0.0.1:19090"
AK_SK = "Bearer akprobe001.skprobe001"
SSE = "text/event-stream, application/json"
ADMIN = base64.b64encode(b"Kuboard123").decode()
CLUSTER = "9zqgtdd3ozcw"  # mine 的 k3s-rpi5 uid
KUBECTL = ["kubectl", "--kubeconfig", "/Users/zhangyi/.kube/rpi5-021"]
CM = "rollback-e2e-probe"

results = []

def check(name, ok, detail=""):
    results.append((name, ok, detail))
    print(("PASS " if ok else "FAIL ") + name + ((" | " + detail[:260]) if detail and not ok else ""))

def sql(q):
    out = subprocess.run(["docker", "exec", "kb-ddl-test-mysql", "mysql", "-uroot", "-pkuboard", "-N", "-e", q],
                         capture_output=True, text=True)
    return out.stdout.strip()

def req(method, url, token=None, body=None, headers=None):
    h = {"Content-Type": "application/json"}
    if token: h["Authorization"] = token
    if headers: h.update(headers)
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(url, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=20) as resp:
            return resp.status, resp.read().decode()
    except urllib.error.HTTPError as e2:
        return e2.code, e2.read().decode()

def kubectl(*args):
    try:
        out = subprocess.run(KUBECTL + ["--request-timeout=30s"] + list(args),
                             capture_output=True, text=True, timeout=45)
        return out.returncode, out.stdout.strip(), out.stderr.strip()
    except subprocess.TimeoutExpired:
        return 1, "", "kubectl timeout"

def wait_for_tunnel(rounds=30, stable=5):
    """隧道就绪门：认证大流量探针连续 stable 轮 OK（历史实证轻量 /version 会给假信号）。"""
    ok_streak = 0
    for i in range(rounds):
        rc, out, err = kubectl("get", "--raw", "/api/v1/namespaces")
        if rc == 0 and out.strip():
            ok_streak += 1
            if ok_streak >= stable:
                return True
        else:
            ok_streak = 0
        time.sleep(10)
    return False

# ---------------------------------------------------------------- MCP 客户端
class MCP:
    def __init__(self):
        st, hdr, sid = self._post("/mcp", {"jsonrpc": "2.0", "id": 1, "method": "initialize",
            "params": {"protocolVersion": "2025-03-26", "capabilities": {},
                       "clientInfo": {"name": "probe", "version": "1"}}})
        if not sid:
            raise RuntimeError("no session id: " + str(st))
        self.sid = sid
        self.n = 1

    def _post(self, path, body):
        h = {"Content-Type": "application/json", "Authorization": AK_SK, "Accept": SSE,
             "X-Forwarded-For": "10.78.1.2"}
        r = urllib.request.Request(MINE + path, data=json.dumps(body).encode(), headers=h, method="POST")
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
        except Exception:
            return data

# ---------------------------------------------------------------- 主流程
def get_cm_data():
    rc, out, _ = kubectl("get", "configmap", CM, "-n", "default", "-o", "jsonpath={.data.role}")
    return out if rc == 0 else None

def main():
    print("=== ISSUE-010 plan rollback e2e ===")
    if not wait_for_tunnel():
        print("SKIP: tunnel not stable, rerun later")
        return 2
    _, adm_jwt_b = req("POST", MINE + "/api/login.kuboard.cn/v4/login",
                       body={"username": "admin", "password": ADMIN, "userSource": "dao"})
    jwt = json.loads(adm_jwt_b)["data"]["accessToken"]
    authz = "Bearer " + jwt

    # 预清理
    kubectl("delete", "configmap", CM, "-n", "default", "--ignore-not-found")

    # R1 真实集群 roundtrip
    rc, _, _ = kubectl("create", "configmap", CM, "-n", "default", "--from-literal=role=ORIGINAL")
    check("R0 造 ORIGINAL configmap", rc == 0)

    m = MCP()
    p = m.tool("create_plan", {"description": "e2e: rollback roundtrip"})
    pid = p.get("planId")
    check("R1 create_plan", bool(pid), json.dumps(p)[:200])
    yaml_body = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s\n  namespace: default\ndata:\n  role: UPDATED\n" % CM
    p = m.tool("append_step_to_plan", {"planId": pid, "tool": "apply_k8s",
        "args": {"clusterId": CLUSTER, "apiGroup": "", "resource": "configmaps",
                 "namespace": "default", "yaml": yaml_body},
        "description": "更新 configmap"})
    check("R2 append_step accepted", p.get("accepted") is True or p.get("planId") == pid, json.dumps(p)[:220])

    p = m.tool("finalize_plan", {"planId": pid})
    check("R3 finalize", p.get("status") == "PENDING" or p.get("success") is not False, json.dumps(p)[:200])

    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/approve" % pid, token=authz, body={})
    d = json.loads(b)
    tok = d.get("approvalToken")
    check("R4 approve", st == 200 and bool(tok), b[:200])

    p = m.tool("apply_plan", {"planId": pid, "approvalToken": tok})
    check("R5 apply_plan APPLIED", p.get("status") == "APPLIED", json.dumps(p)[:250])
    cm_now = get_cm_data()
    check("R6 集群已变 UPDATED", cm_now == "UPDATED", "role=" + str(cm_now))

    row = sql("SELECT before_obj_json IS NOT NULL AND before_obj_json != '' FROM kuboard.kb_mcp_change_plan_step WHERE plan_id='%s'" % pid)
    check("R7 beforeObj 已捕获", row == "1", "before_obj_json present=" + str(row))

    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/rollback" % pid, token=authz, body={})
    d = json.loads(b)
    check("R8 rollback 200 + plan 状态不变(APPLIED)", st == 200 and d.get("status") == "APPLIED",
          b[:220])
    cm_now = get_cm_data()
    check("R9 集群恢复 ORIGINAL", cm_now == "ORIGINAL", "role=" + str(cm_now))
    step_st = sql("SELECT status FROM kuboard.kb_mcp_change_plan_step WHERE plan_id='%s'" % pid)
    check("R10 step=ROLLED_BACK", step_st == "ROLLED_BACK", step_st)

    # R11 重复回滚：step 已非 APPLIED ⇒ skipped 全部，plan 状态仍 APPLIED
    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/rollback-e2e-ignore" % (), token=authz, body={}) if False else req(
        "POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/rollback" % pid, token=authz, body={})
    d = json.loads(b)
    check("R11 二次回滚 no-op", st == 200 and d.get("status") == "APPLIED" and d.get("plan", {}).get("steps", [{}])[0].get("status") == "ROLLED_BACK", b[:200])

    # R12 非回滚态 plan ⇒ 业务错 Map
    p2 = m.tool("create_plan", {"description": "e2e: not rollback-able"})
    pid2 = p2.get("planId")
    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/rollback" % pid2, token=authz, body={})
    d = json.loads(b)
    check("R12 CREATED 态拒绝回滚", st == 200 and d.get("success") is False and "cannot be rolled back" in d.get("message", ""), b[:200])

    # R13 未知 plan ⇒ {success:false,message:plan not found}
    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/no-such-plan/rollback", token=authz, body={})
    d = json.loads(b)
    check("R13 未知 plan", st == 200 and d.get("success") is False and "plan not found" in d.get("message", ""), b[:200])

    # R14 非 owner ⇒ 403 forbidden Map
    _, db_b = req("POST", MINE + "/api/login.kuboard.cn/v4/login",
                  body={"username": "diffuser", "password": base64.b64encode(b"Kuboard123").decode(), "userSource": "dao"})
    djwt = json.loads(db_b)["data"]["accessToken"]
    st, b = req("POST", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s/rollback" % pid, token="Bearer " + djwt, body={})
    d = json.loads(b)
    check("R14 非 owner 403", st == 403 and d.get("error") == "forbidden" and d.get("planId") == pid, b[:200])

    # R15 getPlan 非 owner 同款 403
    st, b = req("GET", MINE + "/api/mcp.kuboard.cn/v4/change-plans/%s" % pid, token="Bearer " + djwt)
    d = json.loads(b)
    check("R15 getPlan 非 owner 403", st == 403 and d.get("error") == "forbidden", b[:200])

    # R16 resources/subscribe 入口
    st, data = m.call("resources/subscribe", {"uri": "k8s://default/pods"})
    sub = (data or {}).get("result", {})
    check("R16 subscribe 返回 subscriptionId/sseEndpoint/expiresAt",
          bool(sub.get("subscriptionId")) and "/mcp-subscriptions/" in sub.get("sseEndpoint", "") and bool(sub.get("expiresAt")),
          json.dumps(sub)[:220])

    # R17 缺 uri ⇒ -32603
    st, data = m.call("resources/subscribe", {})
    err = (data or {}).get("error", {})
    check("R17 subscribe 缺 uri ⇒ -32603", err.get("code") == -32603 and "URI is required" in err.get("message", ""), json.dumps(err)[:200])

    # R18 unsubscribe 空 result
    st, data = m.call("resources/unsubscribe", {"uri": "k8s://default/pods"})
    check("R18 unsubscribe ⇒ {}", (data or {}).get("result") == {}, json.dumps(data)[:160])

    # R19 subscribe 后可打开 SSE 流（owner 校验通过，无 403）
    h = {"Authorization": AK_SK, "Accept": "text/event-stream"}
    r2 = urllib.request.Request(MINE + "/mcp-subscriptions/" + sub.get("subscriptionId", "x"), headers=h)
    try:
        resp = urllib.request.urlopen(r2, timeout=4)
        first = resp.read(120).decode("utf-8", "replace")
        resp.close()
        ok = "connected" in first
    except Exception as ex:
        ok = False
        first = str(ex)
    check("R19 SSE 流 connected", ok, first[:120])

    # cleanup
    kubectl("delete", "configmap", CM, "-n", "default", "--ignore-not-found")
    sql("DELETE FROM kuboard.kb_mcp_change_plan_step WHERE plan_id IN ('%s','%s')" % (pid, pid2))
    sql("DELETE FROM kuboard.kb_mcp_change_plan WHERE id IN ('%s','%s')" % (pid, pid2))
    sql("DELETE FROM kuboard.kb_mcp_change_plan_step WHERE plan_id='%s'" % pid)
    sql("DELETE FROM kuboard.kb_mcp_change_plan WHERE id='%s'" % pid)

    fails = [r for r in results if not r[1]]
    print("=== 总计 %d：PASS %d / FAIL %d ===" % (len(results), len(results) - len(fails), len(fails)))
    return 1 if fails else 0

if __name__ == "__main__":
    sys.exit(main())
