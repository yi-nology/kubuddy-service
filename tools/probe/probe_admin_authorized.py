#!/usr/bin/env python3
"""两侧「内置管理员是否仍有 auth 域权限」自检 —— 对拍门的前置条件闸。

为什么需要这道闸（ISSUE-119 的探针副作用治理）：

  · 上游的权限对象是 @Cacheable("KuboardUserAuthority") 缓存的**内容**（TTL 30 分钟，
    键 = source + userId），且 ClusterService.deleteClusterById **不驱逐**该缓存；
  · query 语义探针的预热轮会打 DELETE /api/cluster.kuboard.cn/v4/cluster?uid= ⇒
    上游物理删除 scope_cluster='' 的内置绑定（admin 的 kuboard 作用域权限）；
  · 若某侧的缓存是在绑定缺失期间写入的（负缓存），它在 TTL 内持续 403，而对侧可能
    仍放行 ⇒ 整轮差分结论不可信（这是**状态不同**，不是实现差异）。
    负缓存只能靠**重启实例**消除（启动时重播种子 + 权限缓存冷启）。

⇒ 本闸 fail-fast 并给出可执行指引，而不是让差分结果被误读成「实现有 bug」。

用法:
  python3 tools/probe/probe_admin_authorized.py http://127.0.0.1:19080 http://127.0.0.1:19090

退出码: 0 = 两侧都有权限；1 = 有侧缺权限（打印是哪一侧 + 修复指引）。
"""
import base64
import json
import sys
import urllib.error
import urllib.request

LOGIN_PATH = "/api/login.kuboard.cn/v4/login"
ROLE_PATH = "/api/auth.kuboard.cn/v4/role"
PASS_B64 = base64.b64encode(b"Kuboard123").decode()


def http(method, url, body=None, headers=None, timeout=20):
    req = urllib.request.Request(url, data=body, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")
    except Exception as e:  # noqa: BLE001
        return 0, str(e)


def check(base):
    """返回 (状态码, 简短说明)。200 = 该侧 admin 仍能列出角色。"""
    payload = json.dumps({
        "username": "admin",
        "password": PASS_B64,
        "userSource": "dao",
    }).encode()
    st, body = http("POST", base + LOGIN_PATH, payload,
                   {"Content-Type": "application/json"})
    if st != 200:
        return st, "登录失败: %s" % body[:200]
    try:
        token = json.loads(body)["data"]["accessToken"]
    except Exception:  # noqa: BLE001
        return st, "登录响应里没有 accessToken: %s" % body[:200]
    st2, body2 = http("GET", base + ROLE_PATH, None, {"Authorization": "Bearer " + token})
    if st2 == 200:
        return 200, "admin 可列出角色"
    return st2, body2[:200]


def main():
    bases = sys.argv[1:]
    if not bases:
        print(__doc__)
        return 2
    bad = 0
    for base in bases:
        st, note = check(base)
        flag = "OK  " if st == 200 else "FAIL"
        print("[%s] %-28s %s %s" % (flag, base, st, note))
        if st != 200:
            bad += 1
    if bad:
        print("", file=sys.stderr)
        print("⇒ 有侧的内置管理员权限缓存处于「负缓存」状态（内置绑定缺失期间写入的缓存）",
              file=sys.stderr)
        print("⇒ 修复：**重启该侧实例**（启动时重放 install 种子 + 权限缓存冷启）后重跑。",
              file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())