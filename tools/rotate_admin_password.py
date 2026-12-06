#!/usr/bin/env python3
"""轮换 KuBuddy 管理员口令（部署后必做的一步）。

为什么需要它：DDL 内置的初始口令（Kuboard123）是**公开的默认值**，任何能访问入口的人
都能用它登录。曾经就这样在一个可从外部 NodePort 直达的环境上跑了几天 —— 每次「能登录、
页面正常」的验收反而掩盖了它。所以把轮换做成脚本，而不是靠记得。

用法：
    python3 tools/rotate_admin_password.py --base http://10.10.10.22:30893
    KUBUDDY_ADMIN_PASSWORD=<当前口令> python3 tools/rotate_admin_password.py --base ...

行为：
  1. 用**当前口令**登录（来源优先级：--current > $KUBUDDY_ADMIN_PASSWORD > 凭据文件 > 初始默认值）；
  2. 生成 20 位随机口令（大小写+数字，满足默认策略 6-24 位）；
  3. POST login-update-password（口令按原版约定走 Base64）；
  4. **复验**：旧口令必须非 200、新口令必须 200，否则不写凭据文件并报错退出；
  5. 新口令 + 入口写进凭据文件（0600），供探针与浏览器脚本读取。
口令值不打印、不进日志、不进命令行参数。
"""
import argparse
import base64
import json
import os
import secrets
import string
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

CRED_DEFAULT = Path.home() / "kuboard" / ".credentials" / "kubuddy-admin-prod-home"
INITIAL_PASSWORD = "Kuboard123"   # 仅用于「首启/未轮换」时当作当前口令，不写进凭据文件


def read_cred(path: Path, key: str):
    if not path.is_file():
        return None
    for line in path.read_text().splitlines():
        if line.startswith(key + "="):
            return line.split("=", 1)[1].strip()
    return None


def post(base, path, payload, token=None, timeout=15):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(
        base + path,
        data=json.dumps(payload).encode() if payload is not None else None,
        headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, json.loads(resp.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read().decode() or "{}")
        except Exception:
            return e.code, {}
    except Exception as e:                     # 连接失败与 4xx 要能区分
        return 0, {"error": str(e)}


def login(base, user, password):
    st, body = post(base, "/api/login.kuboard.cn/v4/login", {
        "username": user,
        "password": base64.b64encode(password.encode()).decode(),
        "userSource": "dao",
    })
    token = ((body.get("data") or {}).get("accessToken") or "") if isinstance(body, dict) else ""
    return st, token


def generate(length=20):
    alpha = string.ascii_letters + string.digits
    while True:
        pw = "".join(secrets.choice(alpha) for _ in range(length))
        if (any(c.isupper() for c in pw) and any(c.islower() for c in pw)
                and any(c.isdigit() for c in pw)):
            return pw


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default=os.environ.get("KUBUDDY_BASE", "http://127.0.0.1:9090"))
    ap.add_argument("--user", default="admin")
    ap.add_argument("--current", help="当前口令；省略则读环境变量/凭据文件/初始默认值")
    ap.add_argument("--credentials", default=str(CRED_DEFAULT))
    ap.add_argument("--dry-run", action="store_true", help="只验证当前口令能否登录，不改口令")
    args = ap.parse_args()

    base = args.base.rstrip("/")
    cred = Path(args.credentials)

    current = (args.current
               or os.environ.get("KUBUDDY_ADMIN_PASSWORD")
               or read_cred(cred, "KUBUDDY_ADMIN_PASSWORD")
               or INITIAL_PASSWORD)

    st, token = login(base, args.user, current)
    print("step 1: 当前口令登录 →", st)
    if not token:
        sys.exit("当前口令无效（%s）：用 --current 或 KUBUDDY_ADMIN_PASSWORD 指定" % st)
    if args.dry_run:
        print("dry-run：当前口令有效，未改动")
        return

    new_pw = generate()
    st, body = post(base, "/api/login.kuboard.cn/v4/login-update-password?password="
                    + urllib.parse.quote(base64.b64encode(new_pw.encode()).decode(), safe=""),
                    None, token)
    print("step 2: 更新口令 →", st, (body or {}).get("message") or "")
    if st != 200:
        sys.exit("更新失败，未写凭据文件")

    old_st, _ = login(base, args.user, current)
    new_st, _ = login(base, args.user, new_pw)
    print("step 3: 复验 旧口令=%s 新口令=%s" % (old_st, new_st))
    if not (old_st != 200 and new_st == 200):
        sys.exit("复验不通过，未写凭据文件（请人工确认）")

    cred.parent.mkdir(parents=True, exist_ok=True)
    os.chmod(cred.parent, 0o700)
    cred.write_text(
        "# kubuddy admin 凭据（%s）\n"
        "# 由 tools/rotate_admin_password.py 生成；权限 0600，勿提交进任何仓。\n"
        "KUBUDDY_ADMIN_USER=%s\n"
        "KUBUDDY_ADMIN_PASSWORD=%s\n"
        "KUBUDDY_ADMIN_HOST=%s\n" % (base, args.user, new_pw, base))
    os.chmod(cred, 0o600)
    print("step 4: 凭据已写入", cred)


if __name__ == "__main__":
    main()
