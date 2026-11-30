#!/usr/bin/env python3
"""交叉验证用的静态资源 + API 代理服务器。

用途：把「A 的前端产物」与「B 的后端」拼在一起跑，
用于验证「原版前端 ↔ 复刻后端」「复刻前端 ↔ 原版后端」。

用法：
    python3 tools/serve_cross.py --static ../kuboard-web/dist --api http://127.0.0.1:19080 --port 19100
"""
import argparse
import http.client
import os
import socketserver
import sys
import urllib.parse
from http.server import BaseHTTPRequestHandler

STATIC_DIR = "."
API_BASE = ("127.0.0.1", 80)
API_PREFIXES = ("/api/", "/k8s-api/", "/k8s-proxy/", "/mcp", "/k8s-ws/", "/mcp-subscriptions/")

CONTENT_TYPES = {
    ".html": "text/html; charset=utf-8",
    ".js": "text/javascript; charset=utf-8",
    ".mjs": "text/javascript; charset=utf-8",
    ".css": "text/css; charset=utf-8",
    ".json": "application/json; charset=utf-8",
    ".svg": "image/svg+xml",
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".ico": "image/x-icon",
    ".woff": "font/woff",
    ".woff2": "font/woff2",
    ".ttf": "font/ttf",
    ".map": "application/json; charset=utf-8",
}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):  # 静音
        pass

    def _is_api(self, path: str) -> bool:
        return any(path == p or path.startswith(p) for p in API_PREFIXES)

    def _proxy(self, method: str):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length else None
        host, port = API_BASE
        conn = http.client.HTTPConnection(host, port, timeout=60)
        headers = {k: v for k, v in self.headers.items()
                   if k.lower() not in ("host", "connection", "content-length")}
        headers["Host"] = f"{host}:{port}"
        conn.request(method, self.path, body=body, headers=headers)
        resp = conn.getresponse()
        data = resp.read()
        self.send_response(resp.status)
        ctype = resp.getheader("Content-Type")
        if ctype:
            self.send_header("Content-Type", ctype)
        for k, v in resp.getheaders():
            if k.lower() in ("content-length", "transfer-encoding", "connection",
                            "content-encoding", "date", "server"):
                continue
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
        conn.close()

    def _serve_static(self):
        path = urllib.parse.urlparse(self.path).path
        rel = path.lstrip("/") or "index.html"
        target = os.path.normpath(os.path.join(STATIC_DIR, rel))
        if not target.startswith(os.path.abspath(STATIC_DIR)) and not target.startswith(STATIC_DIR):
            target = os.path.join(STATIC_DIR, "index.html")
        if os.path.isdir(target):
            target = os.path.join(target, "index.html")
        if not os.path.isfile(target):
            # SPA 兜底：原版语义是「不含点号的路径 ⇒ index.html」
            if "." in os.path.basename(rel):
                self.send_response(404)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            target = os.path.join(STATIC_DIR, "index.html")
        with open(target, "rb") as f:
            data = f.read()
        ext = os.path.splitext(target)[1].lower()
        self.send_response(200)
        self.send_header("Content-Type", CONTENT_TYPES.get(ext, "application/octet-stream"))
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def _handle(self, method: str):
        path = urllib.parse.urlparse(self.path).path
        if self._is_api(path):
            self._proxy(method)
        else:
            self._serve_static()

    def do_GET(self):
        self._handle("GET")

    def do_POST(self):
        self._handle("POST")

    def do_PUT(self):
        self._handle("PUT")

    def do_DELETE(self):
        self._handle("DELETE")

    def do_PATCH(self):
        self._handle("PATCH")

    def do_OPTIONS(self):
        self._handle("OPTIONS")


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


def main() -> int:
    global STATIC_DIR, API_BASE
    ap = argparse.ArgumentParser()
    ap.add_argument("--static", required=True)
    ap.add_argument("--api", required=True, help="例如 http://127.0.0.1:19080")
    ap.add_argument("--port", type=int, required=True)
    args = ap.parse_args()

    STATIC_DIR = os.path.abspath(args.static)
    u = urllib.parse.urlparse(args.api)
    API_BASE = (u.hostname or "127.0.0.1", u.port or 80)

    with Server(("127.0.0.1", args.port), Handler) as httpd:
        print(f"static={STATIC_DIR} api={API_BASE} listen=:{args.port}", flush=True)
        httpd.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
