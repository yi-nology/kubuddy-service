#!/usr/bin/env python3
"""登出**不吊销**令牌 —— 真机 e2e 回归（2026-11-23 ISSUE-055 订正）。

⚠️ 本探针的断言在 2026-11-23 **整体翻转过**：它原先钉的是「logout ⇒ 写黑名单、
  旧 token ⇒ 401 JWT_REVOKED」，那是 ISSUE-041 的结论——**前提判反**。

原版受控实测（kb-orig@19080，本轮）：
  · logout ⇒ 200 空体；
  · `kuboard_orig.kb_jwt_blacklist` 计数**始终 0**（登出前后各查一次）；
  · 同一 token 后续请求仍 **200**（login-menu / role 均复测）；
  · 容器日志里 KuboardLogoutHandler 自己的成功日志「JWT 撤销成功」命中 **0**。

源码与实测如何统一：KuboardLogoutHandler.logout() 确实会调
`blacklistService.revoke(...)`，但**它从未被执行到**——LogoutFilter 排在
BearerTokenAuthenticationFilter **之前**（过滤器堆栈可证），走到 handler 时
`authentication` 尚未解析 ⇒ 落进源码的 else 分支「非 JwtAuthenticationToken，
跳过 jti 撤销」。

本探针断言四件事（与原版实际行为一致）：
  1. logout ⇒ 200 空体（黄金形态不变）；
  2. `kb_jwt_blacklist` **不新增**该 jti；
  3. 复用同一 token ⇒ **200**（不被吊销）；
  4. 200 响应保留安全头（X-Frame-Options / Kb-Request-Id）。

用法：
    python3 tools/probe/logout_revocation_e2e.py [BASE_URL]
    # BASE_URL 默认 http://127.0.0.1:19090；依赖 admin 可登录 + MySQL 可查。
"""
import base64
import json
import subprocess
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:19090"
PASS_B64 = base64.b64encode(b"Kuboard123").decode()
FAIL = []


def call(method, path, token=None):
    headers = {"Content-Type": "application/json", "X-Forwarded-For": "10.88.13.7"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=b"", headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return r.status, dict(r.headers), r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read().decode("utf-8", "replace")


def login(user):
    headers = {"Content-Type": "application/json", "X-Forwarded-For": "10.88.13.8"}
    req = urllib.request.Request(
        BASE + "/api/login.kuboard.cn/v4/login",
        data=json.dumps({"username": user, "password": PASS_B64, "userSource": "dao"}).encode(),
        headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return json.loads(r.read())["data"]["accessToken"]
    except Exception:  # noqa: BLE001
        return None


def jti_of(token):
    # JWT payload 段（不校验签名，只为取 jti）
    part = token.split(".")[1]
    part += "=" * (-len(part) % 4)
    import base64 as b64
    payload = json.loads(b64.urlsafe_b64decode(part))
    return payload.get("jti"), payload.get("exp")


def blacklist_row(jti):
    out = subprocess.run(
        ["docker", "exec", "-i", "kb-ddl-test-mysql", "mysql", "-ukuboard", "-pKuboard123",
         "kuboard", "-N", "-B", "-e",
         "select expires_at from kb_jwt_blacklist where jti='%s'" % jti],
        capture_output=True, text=True).stdout.strip()
    return out


def check(name, cond, detail=""):
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else " :: " + str(detail)[:300]))
    if not cond:
        FAIL.append(name)


def main():
    global BASE
    args = sys.argv[1:]
    if args:
        BASE = args[0]
    tok = login("admin")
    if not tok:
        print("FAIL admin 登录失败")
        return 1
    jti, exp = jti_of(tok)
    check("token 带 jti/exp", bool(jti and exp), (jti, exp))

    st, hdrs, body = call("POST", "/api/login.kuboard.cn/v4/logout", token=tok)
    check("logout ⇒ 200", st == 200, st)
    check("logout ⇒ 空体", body == "", repr(body[:80]))

    # 原版不写黑名单 ⇒ 这里必须**没有**该 jti 的行（ISSUE-055 订正 ISSUE-041）
    row = blacklist_row(jti)
    check("kb_jwt_blacklist **不新增**该 jti（原版行为）", not row, row or jti)

    st, hdrs, body = call("GET", "/api/cluster.kuboard.cn/v4/cluster", token=tok)
    check("复用同一 token ⇒ 200（不被吊销）", st == 200, (st, body[:160]))
    check("体里没有 JWT_REVOKED", "JWT_REVOKED" not in body, body[:160])
    check("保留安全头 X-Frame-Options",
          any(k.title() == "X-Frame-Options" for k in hdrs), list(hdrs))
    check("保留 Kb-Request-Id", "Kb-Request-Id" in hdrs, list(hdrs))

    st, hdrs, body = call("GET", "/api/login.kuboard.cn/v4/login-menu", token=tok)
    check("login-menu 仍 200", st == 200, (st, body[:160]))

    print("\nFAIL=%d" % len(FAIL))
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())