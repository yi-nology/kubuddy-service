#!/usr/bin/env python3
"""OIDC client_secret 加密落盘 —— HTTP 全链路 e2e（ISSUE-006）。

对着**真实运行中的后端**验四件事：
  1. PUT 一条带明文 oidcClientSecret 的 ConfigLogin ⇒ 落库必须是 "ENC:" 密文、库里无明文；
  2. GET 回读 ⇒ 前端看到的也是密文（与原版 Java 行为一致）；
  3. 把已加密的值原样 PUT 回去 ⇒ 库值不变（写入侧幂等）；
  4. 用**原始字节** PUT 还原 ⇒ 库值与原始逐字节一致（证明还原没破坏契约可见面）。

用法：
    python3 tools/probe/oidc_secret_e2e.py [BASE_URL]
    # BASE_URL 默认 http://127.0.0.1:19090
    # 依赖：后端连的是 MySQL 8（库名 kuboard，用户 kuboard/Kuboard123），
    #       因为脚本要直查库确认「落库是密文」。
"""
import base64
import json
import subprocess
import sys
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:19090"
PASS_B64 = base64.b64encode(b"Kuboard123").decode()
UID = "00000000500"
PLAIN = "live-secret-ABC123"
FAIL = []


def call(method, path, body=None, token=None, raw_body=None):
    data = raw_body
    headers = {"Content-Type": "application/json", "X-Forwarded-For": "10.88.7.9"}
    if body is not None:
        data = json.dumps(body).encode()
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=20) as resp:
        return json.loads(resp.read())


def db_value(uid):
    out = subprocess.run(
        ["docker", "exec", "kb-ddl-test-mysql", "mysql", "-ukuboard", "-pKuboard123",
         "kuboard", "-N", "-B", "-e",
         "select value from kb_system_config where id='%s'" % uid],
        capture_output=True, text=True).stdout.strip()
    return out


def check(name, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else " :: " + str(detail)[:400]))
    if not cond:
        FAIL.append(name)


def main():
    token = call("POST", "/api/login.kuboard.cn/v4/login",
                 {"username": "admin", "password": PASS_B64, "userSource": "dao"})["data"]["accessToken"]
    print("== login ok ==")

    origin = db_value(UID)
    check("原始 ConfigLogin 非空", bool(origin), origin[:80])

    payload = {"metadata": {"uid": UID}, "spec": {"data": {
        "enableOidc": True, "oidcClientSecret": PLAIN,
        "oidcClientId": "kuboard", "oidcScopes": "openid,profile,email"}}}
    call("PUT", "/api/config.kuboard.cn/v4/system-config/" + UID, payload, token=token)

    row = db_value(UID)
    check("库里无明文", PLAIN not in row, row[:400])
    check("库里是 ENC: 密文",
          '"oidcClientSecret": "ENC:' in row or '"oidcClientSecret":"ENC:' in row, row[:400])

    got = call("GET", "/api/config.kuboard.cn/v4/system-config/" + UID, token=token)
    sec = got["data"]["spec"]["data"]["oidcClientSecret"]
    check("GET 返回 ENC: 密文", isinstance(sec, str) and sec.startswith("ENC:"), sec)

    # ⚠️ 断言口径 2026-11-21 订正：GET 读路径改为按 targetType 补默认值
    # （对齐原版 SystemConfigService.populate）之后，PUT(GET()) 会把补齐的默认键
    # 一并写回（原版 UI 每次保存提交的也是全量对象）⇒「库值与 PUT 之前逐字节相等」
    # 不再是写入侧幂等的定义。真正的幂等性质：
    #   ① ENC: 密文原样写回 ⇒ **不被二次加密**；
    #   ② 同一份 data 两次写入 ⇒ 结果逐字节稳定。
    payload2 = {"metadata": {"uid": UID}, "spec": {"data": dict(got["data"]["spec"]["data"])}}
    call("PUT", "/api/config.kuboard.cn/v4/system-config/" + UID, payload2, token=token)
    first = db_value(UID)
    try:
        stored_secret = json.loads(first).get("oidcClientSecret")
    except Exception:  # noqa: BLE001
        stored_secret = None
    check("写入侧幂等：密文未被二次加密", stored_secret == sec,
          "stored=%r get=%r" % (str(stored_secret)[:80], str(sec)[:80]))
    call("PUT", "/api/config.kuboard.cn/v4/system-config/" + UID, payload2, token=token)
    check("同一输入两次 PUT ⇒ 库值逐字节稳定", db_value(UID) == first,
          db_value(UID)[:200])

    raw = '{"metadata":{"uid":"%s"},"spec":{"data":%s}}' % (UID, origin)
    call("PUT", "/api/config.kuboard.cn/v4/system-config/" + UID, None, token=token, raw_body=raw.encode())
    now = db_value(UID)
    check("还原后库值与原始逐字节一致", now == origin,
          "orig=%s\nnow =%s" % (origin[:200], now[:200]))

    print("== RESULT:", "ALL PASS" if not FAIL else "FAILED: " + ",".join(FAIL), "==")
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
