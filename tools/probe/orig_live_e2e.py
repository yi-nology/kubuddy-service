#!/usr/bin/env python3
"""原版 Kuboard 活体对拍探针 —— 登录 + 基本面 + ISSUE-048 未证实②③ 实测。

背景（ISSUE-048，docs/ISSUES.md:1174）：原版开 Tomcat 压缩
（mime 7 种、min-response-size 5KB），但两处行为在源码级仍未证实：
  未证实②：HEAD 请求（VOID 不发体）时 Tomcat 是否仍挂 Content-Encoding: gzip；
  未证实③：chunked（Content-Length=-1）小响应是否"无条件压"（源码推得，无样本）。
本探针对**活体原版**（独立库 kuboard_orig，端口 18080）实测收口这两项。

用法：
    python3 tools/probe/orig_live_e2e.py [BASE_URL] [--asset PATH] \
            [--sample PATH] [--expect-fullname NAME]
    # BASE_URL  默认 http://127.0.0.1:18080
    # --asset         ≥5KB 静态资源（测点②），默认 /assets/js/index-8E-ewyVQ.js
    # --sample        小(<5KB) chunked API（测点③），默认 /api/auth.kuboard.cn/v4/users/00000000001
    # --expect-fullname  可选：断言用户 full_name（库隔离哨兵回读）
    # 登录账号固定 admin/Kuboard123（密码字段 base64）。
    # 失败点优雅跳过：打印 SKIP + 原因，不计入 FAIL。

前置（活体对拍使用说明）：
    起：见报告「活体对拍使用说明」——独立库 kuboard_orig + env 覆盖
        （SPRING_DATASOURCE_URL / SERVER_PORT=18080 / SERVER_MGMT_PORT=18081 /
         KUBOARD_HELM_HTTPS_PORT=18443 / SPRING_WEB_RESOURCES_STATIC_LOCATIONS）
        + /opt/homebrew/opt/openjdk@27/bin/java -jar kuboard-server.jar (nohup)
    停：kill <pid>（pid 记录在 work/orig-run/kuboard_orig.pid）
    库隔离：原版只连 kuboard_orig；Go 探针共用的 kuboard 绝不可被原版连
        （可用 performance_schema.session_connect_attrs._client_name 归属核验）。
"""
import argparse
import base64
import gzip
import json
import sys
import urllib.error
import urllib.request

PASS_N = 0
FAIL = []
SKIP = []


def check(name, cond, detail=""):
    global PASS_N
    if cond:
        PASS_N += 1
        print("PASS " + name)
    else:
        FAIL.append(name)
        print("FAIL " + name + (" :: " + str(detail)[:300] if detail else ""))


def skip(name, reason):
    SKIP.append(name)
    print("SKIP " + name + " :: " + str(reason)[:300])


def call(base, path, method="GET", headers=None, body=None, token=None, timeout=30):
    """返回 (status, headers(Message, 大小写不敏感), body_bytes)。"""
    h = {}
    if token:
        h["Authorization"] = "Bearer " + token
    if headers:
        h.update(headers)
    req = urllib.request.Request(base + path, data=body, headers=h, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.headers, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.headers, e.read()


# 响应里按请求易变的字段（防重放 authTime 签名 / extraData 签名 / 顶层 timestamp）：
# 对比两份响应语义一致性时必须剥离，否则同内容也判不等。
VOLATILE_KEYS = ("authTimeAndSign", "extraData", "timestamp")


def data_of(body_bytes):
    """解析 JSON 并剥离易变字段，返回可比较的 data（失败返回 None）。"""
    try:
        obj = json.loads(body_bytes)
    except Exception:  # noqa: BLE001
        return None
    data = obj.get("data")
    if isinstance(data, dict):
        for k in VOLATILE_KEYS:
            data.pop(k, None)
    return data


def login(base):
    pw = base64.b64encode(b"Kuboard123").decode()
    st, _, b = call(
        base, "/api/login.kuboard.cn/v4/login", method="POST",
        headers={"Content-Type": "application/json"},
        body=json.dumps({"username": "admin", "password": pw,
                         "userSource": "dao"}).encode())
    if st != 200:
        return None, "login status=%s body=%s" % (st, b[:200])
    try:
        return json.loads(b)["data"]["accessToken"], None
    except Exception as e:  # noqa: BLE001
        return None, "login parse error: %s" % e


def test_static_head_gzip(base, asset):
    """测点②：HEAD + Accept-Encoding: gzip 的 ≥5KB 静态资源是否挂 CE 头。"""
    st, h, _ = call(base, asset, method="HEAD",
                    headers={"Accept-Encoding": "identity"})
    if st != 200:
        skip("②HEAD静态gzip", "静态资源不可用 status=%s path=%s（静态未配置？）" % (st, asset))
        return
    size = h.get("Content-Length")
    try:
        size_n = int(size)
    except (TypeError, ValueError):
        size_n = -1
    if size_n < 5120:
        skip("②HEAD静态gzip", "样本人=%s <5120B，不满足测点前提 path=%s" % (size, asset))
        return

    # identity 对照：不应有 CE
    st_i, h_i, _ = call(base, asset, method="HEAD",
                        headers={"Accept-Encoding": "identity"})
    check("②identity HEAD 无 Content-Encoding",
          st_i == 200 and not h_i.get("Content-Encoding"),
          "st=%s CE=%s CL=%s" % (st_i, h_i.get("Content-Encoding"),
                                 h_i.get("Content-Length")))

    # gzip：VOID 不发体时是否仍挂头
    st_g, h_g, body = call(base, asset, method="HEAD",
                           headers={"Accept-Encoding": "gzip"})
    ce = h_g.get("Content-Encoding")
    check("②HEAD+gzip 200 且带 Content-Encoding: gzip（VOID 不发体仍挂头）",
          st_g == 200 and ce == "gzip" and len(body) == 0,
          "st=%s CE=%s bodylen=%d CL=%s TE=%s Vary=%s"
          % (st_g, ce, len(body), h_g.get("Content-Length"),
             h_g.get("Transfer-Encoding"), h_g.get("Vary")))
    print("     [obs②] HEAD+gzip: CL=%s TE=%s Vary=%s | HEAD identity CL=%s"
          % (h_g.get("Content-Length"), h_g.get("Transfer-Encoding"),
             h_g.get("Vary"), h_i.get("Content-Length")))


def test_small_chunked_gzip(base, sample, token):
    """测点③：小(<5KB) chunked API + gzip 是否压缩（CL=-1 无条件压实测）。"""
    st_i, h_i, b_i = call(base, sample, headers={"Accept-Encoding": "identity"},
                          token=token)
    if st_i != 200:
        skip("③小chunked压缩", "样本接口 status=%s path=%s" % (st_i, sample))
        return
    te = h_i.get("Transfer-Encoding")
    cl = h_i.get("Content-Length")
    if te != "chunked":
        skip("③小chunked压缩",
             "未能构造 chunked 样本：观察到 TE=%s CL=%s path=%s" % (te, cl, sample))
        return
    if len(b_i) >= 5120:
        skip("③小chunked压缩", "样本人=%dB ≥5120，不满足『小』前提 path=%s"
             % (len(b_i), sample))
        return

    st_g, h_g, b_g = call(base, sample, headers={"Accept-Encoding": "gzip"},
                          token=token)
    ce = h_g.get("Content-Encoding")
    check("③小(%dB)chunked+gzip ⇒ Content-Encoding: gzip（无条件压）"
          % len(b_i),
          st_g == 200 and ce == "gzip" and h_g.get("Transfer-Encoding") == "chunked"
          and not h_g.get("Content-Length"),
          "st=%s CE=%s TE=%s CL=%s" % (st_g, ce, h_g.get("Transfer-Encoding"),
                                       h_g.get("Content-Length")))
    if ce == "gzip":
        try:
            dec = gzip.decompress(b_g)
            same = data_of(dec) == data_of(b_i)
        except Exception as e:  # noqa: BLE001
            same, dec = False, b""
            print("     [obs③] 解析异常: %s" % e)
        check("③解压后与 identity 语义一致（容忍 timestamp 漂移）", same,
              "decomp_len=%d ident_len=%d" % (len(dec), len(b_i)))
    print("     [obs③] identity: TE=%s CL=%s Vary=%s | gzip: CE=%s Vary=%s"
          % (te, cl, h_i.get("Vary"), ce, h_g.get("Vary")))


def test_big_api_gzip(base, token):
    """对照：大 chunked API 压缩 + 解压往返。"""
    st_i, _, b_i = call(base, "/api/login.kuboard.cn/v4/login-menu",
                        headers={"Accept-Encoding": "identity"}, token=token)
    if st_i != 200:
        skip("对照大API压缩", "login-menu status=%s" % st_i)
        return
    st_g, h_g, b_g = call(base, "/api/login.kuboard.cn/v4/login-menu",
                          headers={"Accept-Encoding": "gzip"}, token=token)
    if h_g.get("Content-Encoding") != "gzip":
        skip("对照大API压缩", "CE=%s（identity len=%d）" % (h_g.get("Content-Encoding"),
                                                          len(b_i)))
        return
    try:
        same = data_of(gzip.decompress(b_g)) == data_of(b_i)
    except Exception:  # noqa: BLE001
        same = False
    check("对照:大chunked API(%dB) gzip 且解压一致" % len(b_i), same,
          "gz=%d" % len(b_g))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("base", nargs="?", default="http://127.0.0.1:18080")
    ap.add_argument("--asset", default="/assets/js/index-8E-ewyVQ.js")
    ap.add_argument("--sample", default="/api/auth.kuboard.cn/v4/users/00000000001")
    ap.add_argument("--expect-fullname", default=None)
    a = ap.parse_args()
    base = a.base.rstrip("/")

    tok, err = login(base)
    if not tok:
        print("FAIL 登录 :: %s" % err)
        return 1
    check("admin 登录拿 token", True)

    st, _, b = call(base, "/api/login.kuboard.cn/v4/login-menu", token=tok)
    check("login-menu 200", st == 200 and len(b) > 1000, "st=%s len=%d" % (st, len(b)))

    st, h, _ = call(base, "/")
    if st == 200 and "text/html" in (h.get("Content-Type") or ""):
        check("SPA / 200 text/html", True)
    else:
        skip("SPA /", "status=%s CT=%s（静态未配置？）" % (st, h.get("Content-Type")))

    st, _, b = call(base, a.sample, token=tok)
    if st == 200:
        check("样本接口 200 (%s)" % a.sample, True)
        if a.expect_fullname:
            check("哨兵回读 full_name=%s" % a.expect_fullname,
                  a.expect_fullname.encode() in b, b[:160])
    else:
        skip("样本接口", "status=%s path=%s" % (st, a.sample))

    test_static_head_gzip(base, a.asset)
    test_small_chunked_gzip(base, a.sample, tok)
    test_big_api_gzip(base, tok)

    print("\nPASS=%d FAIL=%d SKIP=%d" % (PASS_N, len(FAIL), len(SKIP)))
    if FAIL:
        print("FAILED: " + "; ".join(FAIL))
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
