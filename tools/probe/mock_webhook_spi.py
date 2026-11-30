#!/usr/bin/env python3
"""mock_webhook_spi.py — KuboardWebhookUserSpi mock server (ISSUE-005 e2e).

协议（对齐 cn.kuboard.webhook.*）：
  POST /                        authenticate：{"username","password"} → {"code","message","details"}
  GET  /?username=X             findByUsername → KuboardWebhookResponse<KuboardWebhookPage>
  GET  /?pageNum&pageSize&username  list（username 为过滤词）

签名：共享密钥非空时校验请求签名（失败 401），响应带 X-Kuboard-Webhook-Response-Signature。
"""
import hashlib
import hmac
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

SECRET = os.environ.get("WEBHOOK_SECRET", "")

# 测试用户（密码明文存这里，仅测试台 mock）
USERS = {
    "webhookuser": {"username": "webhookuser", "fullName": "Webhook 测试用户", "email": "webhookuser@example.com", "groups": ["webhookgroup"], "createTime": 1731312000000},
    "plainuser": {"username": "plainuser", "fullName": "Plain User", "email": "plain@example.com", "groups": [], "createTime": 1731312001000},
}
PASSWORDS = {"webhookuser": "WbPass123", "plainuser": "Plain123"}


def sign(body: bytes) -> str:
    return "sha256=" + hmac.new(SECRET.encode(), body, hashlib.sha256).hexdigest()


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        sys.stderr.write("mock-webhook: " + fmt % args + "\n")

    def _send(self, status, body: bytes, extra_headers=None):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        if SECRET:
            self.send_header("X-Kuboard-Webhook-Response-Signature", sign(body))
        if extra_headers:
            for k, v in extra_headers.items():
                self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _envelope(self, code, message="", details="", data=None):
        payload = {"code": code, "message": message, "details": details}
        if data is not None:
            payload["data"] = data
        return json.dumps(payload, ensure_ascii=False).encode()

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if SECRET:
            sig = self.headers.get("X-Kuboard-Webhook-Signature", "")
            if sig != sign(raw):
                self._send(401, json.dumps({"error": "bad signature"}).encode())
                return
        try:
            req = json.loads(raw)
        except Exception:
            self._send(400, json.dumps({"error": "bad json"}).encode())
            return
        u, p = req.get("username", ""), req.get("password", "")
        if u == "boomuser":
            self._send(500, json.dumps({"anything": "boom"}).encode())
            return
        if u not in USERS:
            self._send(200, self._envelope(2, "user not found", "username=" + u))
        elif PASSWORDS.get(u) != p:
            self._send(200, self._envelope(1, "authentication failed", "wrong password"))
        else:
            self._send(200, self._envelope(0, "ok", ""))

    def do_GET(self):
        from urllib.parse import urlparse, parse_qs
        qs = parse_qs(urlparse(self.path).query)
        username = (qs.get("username") or [""])[0]

        if "pageNum" in qs:
            # list：username 为过滤词，内存分页
            page_num = int((qs.get("pageNum") or ["1"])[0])
            page_size = int((qs.get("pageSize") or ["10"])[0])
            matched = [u for u in USERS.values() if not username or username in u["username"]]
            total = len(matched)
            start = (page_num - 1) * page_size
            page = {
                "list": matched[start:start + page_size],
                "pageNum": page_num,
                "pageSize": page_size,
                "total": total,
            }
            self._send(200, self._envelope(0, "ok", "", page))
            return

        # findByUsername
        u = USERS.get(username)
        if u:
            self._send(200, self._envelope(0, "ok", "", {"list": [u], "pageNum": 1, "pageSize": 10, "total": 1}))
        else:
            self._send(200, self._envelope(0, "ok", "", {"list": [], "pageNum": 1, "pageSize": 10, "total": 0}))


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", 19099), H).serve_forever()
