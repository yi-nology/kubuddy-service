#!/usr/bin/env python3
"""实测原版 /api/login.kuboard.cn/v4/login 对不同 body 的响应形态。

区分「参数绑定失败（400 ProblemDetail）」与「业务异常（500 白标 / KuboardResponse）」。
"""
import json
import sys
import urllib.error
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:19080"

BODIES = [
    ("空对象", "{}"),
    ("探针体", '{"__probe__":true}'),
    ("缺 password", '{"username":"admin","userSource":"dao"}'),
    ("空 password", '{"username":"admin","password":"","userSource":"dao"}'),
    ("非法 base64", '{"username":"admin","password":"!!!not-base64!!!","userSource":"dao"}'),
    ("合法但错密码", '{"username":"admin","password":"S3Vib2FyZDEyMw==","userSource":"dao"}'),
    ("缺 userSource", '{"username":"admin","password":"S3Vib2FyZDEyMw=="}'),
    ("非法 userSource", '{"username":"admin","password":"S3Vib2FyZDEyMw==","userSource":"zzz"}'),
    ("非 JSON", 'not-json'),
    ("JSON 数组", '[]'),
]


def probe(body):
    req = urllib.request.Request(
        BASE + "/api/login.kuboard.cn/v4/login",
        data=body.encode(),
        headers={"Content-Type": "application/json"}, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")
    except Exception as e:  # noqa: BLE001
        return 0, str(e)


for name, body in BODIES:
    st, text = probe(body)
    print(f"{name:16} {st} {text[:150]}")
