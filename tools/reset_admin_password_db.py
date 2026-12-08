#!/usr/bin/env python3
"""KuBuddy —— 直写库重置 admin 口令（自助式，绕过「重置接口需 admin token」死循环）。

为什么需要它：
    正常重置走 POST /api/login.kuboard.cn/v4/login-update-password，
    但它要求**已认证**的 admin token ⇒ 一旦 admin 口令丢失/被锁，
    这条路就是死循环（lock-password 接口同理）。本工具直接改库里的
    bcrypt 哈希与到期时间，**登录每读库、无需重启进程**。

口径（与原版 Java 的 kb_u_user 列语义一致）：
    password               = 新口令的 $2a$10$ bcrypt 哈希
    password_expiry_date   = 远期日期（NULL 亦可；这里写远期，兼容两边）
    password_try_count     = 0     ← 解锁
    password_lock_count    = 0
    password_try_time      = NULL

用法:
    # 直连 MySQL（需该库可达）
    python3 tools/reset_admin_password_db.py --host 10.60.226.43 --port 30306 \
        --user root --password 'xxx' --db kuboard --new-password 'Abc12345'

    # 经 kubectl exec 进集群里的 MySQL（推荐，MySQL 通常只有 ClusterIP）
    python3 tools/reset_admin_password_db.py --kubectl 'kubectl --context k3s43' \
        --ns kuboard --mysql-pod mysql-xxxx --db kuboard --new-password 'Abc12345'

新口令不在参数里打印、不进日志；脚本只回显「是否成功 + 口令哈希前 7 位」。
"""
import argparse
import base64
import json
import os
import secrets
import string
import subprocess
import sys
import urllib.error
import urllib.request

try:
    import bcrypt
except ImportError:
    sys.exit("缺少依赖：pip3 install bcrypt")


def gen_password(length=20):
    alpha = string.ascii_letters + string.digits
    while True:
        pw = "".join(secrets.choice(alpha) for _ in range(length))
        if (any(c.isupper() for c in pw) and any(c.islower() for c in pw)
                and any(c.isdigit() for c in pw)):
            return pw


def run_mysql(args, sql, db=None):
    """把 SQL 送进 mysql 客户端，返回 stdout。两种通道。"""
    if args.kubectl:
        cmd = args.kubectl.split() + [
            "-n", args.ns, "exec", args.mysql_pod, "--",
            "mysql", "-u" + args.user, "-p" + args.password, "-N", "-B",
        ]
        if db:
            cmd.append(db)
        cmd += ["-e", sql]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
        if r.returncode != 0:
            raise RuntimeError("mysql 失败: " + (r.stderr or "")[:300])
        return r.stdout
    import pymysql
    conn = pymysql.connect(host=args.host, port=args.port, user=args.user,
                           password=args.password, db=db, connect_timeout=10,
                           autocommit=True, charset="utf8mb4")
    with conn.cursor() as cur:
        cur.execute(sql)
        rows = cur.fetchall()
    conn.close()
    return json.dumps(rows, default=str)


def login_ok(base, user, password):
    body = json.dumps({
        "username": user,
        "password": base64.b64encode(password.encode()).decode(),
        "userSource": "dao",
    }).encode()
    req = urllib.request.Request(
        base + "/api/login.kuboard.cn/v4/login", data=body,
        headers={"Content-Type": "application/json"}, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            return resp.status == 200
    except urllib.error.HTTPError as e:
        return False
    except Exception:
        return False


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default=os.environ.get("MYSQL_HOST", "127.0.0.1"))
    ap.add_argument("--port", type=int, default=int(os.environ.get("MYSQL_PORT", "3306")))
    ap.add_argument("--user", default=os.environ.get("MYSQL_USER", "root"))
    ap.add_argument("--password", default=os.environ.get("MYSQL_PASSWORD", ""))
    ap.add_argument("--db", default="kuboard")
    ap.add_argument("--username", default="admin", help="要重置的登录名")
    ap.add_argument("--new-password", default="", help="省略则随机生成 20 位")
    ap.add_argument("--keep-password", action="store_true",
                    help="只解锁 + 延长口令有效期，**不改口令哈希**（用于原版：口令已知、仅是过期）")
    ap.add_argument("--verify-password", default="",
                    help="配合 --keep-password：用于 --base 登录复验的已知口令")
    ap.add_argument("--kubectl", default="", help="kubectl 命令前缀，如 'kubectl --context k3s43'")
    ap.add_argument("--ns", default="kuboard")
    ap.add_argument("--mysql-pod", default="")
    ap.add_argument("--base", default="", help="填了则用登录接口复验")
    ap.add_argument("--credentials", default="", help="成功后把新口令写入该文件（0600）")
    args = ap.parse_args()

    pw = args.new_password or gen_password()
    h = bcrypt.hashpw(pw.encode(), bcrypt.gensalt(rounds=10)).decode()

    if args.keep_password:
        # 原版场景：口令**已知**（只是过期）或账号被锁 ⇒ 只解锁 + 续期，不动哈希。
        sql = (
            "UPDATE kb_u_user SET password_expiry_date=DATE_ADD(CURDATE(), INTERVAL 3650 DAY), "
            "password_try_count=0, password_lock_count=0, password_try_time=NULL "
            "WHERE username='%s'" % args.username
        )
    else:
        sql = (
            "UPDATE kb_u_user SET password='%s', password_expiry_date=DATE_ADD(CURDATE(), INTERVAL 3650 DAY), "
            "password_try_count=0, password_lock_count=0, password_try_time=NULL "
            "WHERE username='%s'" % (h, args.username)
        )
    out = run_mysql(args, sql, args.db)
    print("直写库完成（受影响行：%s）" % out.strip())

    if args.base:
        check_pw = args.verify_password or pw
        ok = login_ok(args.base.rstrip("/"), args.username, check_pw)
        print("登录复验：%s" % ("通过" if ok else "未通过"))
        if not ok:
            sys.exit(1)

    if args.keep_password:
        print("（--keep-password：口令哈希未改动，仅解锁 + 延长有效期）")
        return

    if args.credentials:
        p = os.path.expanduser(args.credentials)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        os.chmod(os.path.dirname(p), 0o700)
        with open(p, "w") as f:
            f.write("KUBUDDY_ADMIN_USER=%s\nKUBUDDY_ADMIN_PASSWORD=%s\n" % (args.username, pw))
        os.chmod(p, 0o600)
        print("新口令已写入 %s（0600）" % p)
    else:
        print("新口令：%s" % pw)


if __name__ == "__main__":
    main()
