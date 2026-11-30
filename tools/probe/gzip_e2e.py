#!/usr/bin/env python3
"""gzip 响应压缩端到端探针（ISSUE-048）。

用法:
  python3 tools/probe/gzip_e2e.py http://127.0.0.1:19090

断言矩阵（对应 ISSUE 语义要求 1/2 与交付项 7）:
  ① GET / + Accept-Encoding: gzip ⇒ 200；**本仓 public/index.html 仅 1385B <
     5120（语义要求 1 的体长门槛）⇒ 按契约不压缩**，此时断言无 Content-Encoding
     且体与明文一致；若部署里 index.html ≥5120 则反向断言被压（解压一致 +
     Vary 含 accept-encoding）。随后 ①b 用 ≥5KB 的静态 .js 做「静态路径被压缩」
     的端到端证明（解压一致 + Vary + CL=压缩后长度）。
  ② 完全不发 Accept-Encoding 头 ⇒ 无 Content-Encoding、体逐字节等于明文。
  ③ 小资源（<5KB、mime 在 7 种列表内）⇒ 不压（体长门槛生效）。
  ④ API 大响应：GET /api/login.kuboard.cn/v4/login-menu（实测明文 142KB）⇒
     被压：Content-Encoding: gzip、解压==明文、CL==压缩后长度、无 TE、
     Vary 含 accept-encoding（且不重复）。
  ⑤ HEAD（对象为 ≥5KB 资源）⇒ 挂 Content-Encoding: gzip、无 CL、无 TE
     （2026-11-23 活体 orig_live 实测口径：VOID 只跳过实体、不挡编码头；
     identity 对照保持有 CL 无 CE）。
附加: gzip;q=0 明确拒绝；identity 客户端下 API 保持 chunked 明文（契约安全）。

假设: 探针与被测服务同机，静态目录即仓库 ./public（用于挑选大/小资源文件名）。
"""
import base64
import glob
import gzip
import http.client
import json
import os
import re
import sys
import urllib.parse

PASS = []
FAIL = []


def check(cond, label, detail=""):
    if cond:
        PASS.append(label)
        print(f"  PASS  {label}" + (f"  [{detail}]" if detail else ""))
    else:
        FAIL.append(label)
        print(f"  FAIL  {label}" + (f"  [{detail}]" if detail else ""))


def fetch(base, method, path, ae="__OMIT__", headers=None, body=None):
    """ae='__OMIT__' ⇒ 一个 Accept-Encoding 头都不发（skip_accept_encoding）。"""
    u = urllib.parse.urlsplit(base)
    conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=20)
    conn.putrequest(method, path, skip_accept_encoding=True)
    conn.putheader("Host", u.netloc)
    if ae != "__OMIT__":
        conn.putheader("Accept-Encoding", ae)
    for k, v in (headers or {}).items():
        conn.putheader(k, v)
    if body is not None:
        # 低层 putrequest 不会自动补 Content-Length（高层 request() 才会）
        conn.putheader("Content-Length", str(len(body)))
    conn.endheaders(body if body is not None else None)
    r = conn.getresponse()
    data = r.read()
    hdrs = r.getheaders()
    conn.close()
    return r.status, hdrs, data


def hget(hdrs, name):
    return [v for k, v in hdrs if k.lower() == name.lower()]


def vary_tokens(hdrs):
    toks = []
    for line in hget(hdrs, "Vary"):
        toks += [t.strip().lower() for t in line.split(",")]
    return toks


def is_gzip(hdrs):
    return (hget(hdrs, "Content-Encoding") or [""])[0].lower() == "gzip"


def norm_volatile(body):
    """归一 login-menu 的每请求易变字段，否则「解压一致」会被它们误伤。

    实测三次请求间仅这些位置不同：
      - authTimeAndSign: 时间戳#md5#md5（每请求）；
      - timestamp:       信封时间戳（每请求，同 probe_spa_contract 口径）；
      - extraData:       base64 载荷::32hex 签名（随 authTime 变，载荷不动）。
    """
    body = re.sub(rb'"authTimeAndSign":"[^"]*"',
                  b'"authTimeAndSign":"<v>"', body)
    body = re.sub(rb'"timestamp":"[^"]*"', b'"timestamp":"<v>"', body)
    return re.sub(rb'::[0-9a-f]{32}', b'::<sig>', body)


def repo_root():
    return os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))


def pick_assets():
    """挑三类静态资源：≥5KB 大件、1KB~5KB 小件（mime 在列表内的 js/css）。"""
    root = repo_root()
    files = glob.glob(os.path.join(root, "public", "assets", "*"))
    cands = [f for f in files if f.endswith((".js", ".css"))]
    big = max(cands, key=os.path.getsize)
    small = [f for f in cands if 1000 <= os.path.getsize(f) < 5120]
    if not big or not small:
        raise SystemExit("public/assets 里找不到大/小 js|css 资源，无法完成探针")
    return (
        "/" + os.path.relpath(big, os.path.join(root, "public")),
        os.path.getsize(big),
        "/" + os.path.relpath(small[0], os.path.join(root, "public")),
        os.path.getsize(small[0]),
    )


def login(base):
    pw = base64.b64encode(b"Kuboard123").decode()
    st, _, raw = fetch(
        base, "POST", "/api/login.kuboard.cn/v4/login",
        ae="", headers={"Content-Type": "application/json",
                        "X-Forwarded-For": "10.77.255.201"},
        body=json.dumps({"username": "admin", "password": pw,
                         "userSource": "dao"}).encode(),
    )
    if st != 200:
        raise SystemExit(f"登录失败: {st} {raw[:200]!r}")
    return json.loads(raw)["data"]["accessToken"]


def main():
    if len(sys.argv) != 2:
        print(__doc__)
        raise SystemExit(2)
    base = sys.argv[1].rstrip("/")
    big_path, big_size, small_path, small_size = pick_assets()
    print(f"目标 {base} | 大资源 {big_path}({big_size}B) | 小资源 {small_path}({small_size}B)")

    # ---- ① GET / ----
    print("[①] GET / + Accept-Encoding: gzip")
    st1, h1gz, b1gz = fetch(base, "GET", "/", ae="gzip")
    st0, h1pl, b1pl = fetch(base, "GET", "/", ae="")
    check(st1 == 200, "①a GET / 返回 200", f"st={st1}")
    check(b1gz == b1pl, "①a 体与明文一致", f"gzip侧={len(b1gz)}B 明文={len(b1pl)}B")
    if len(b1pl) >= 5120:
        check(is_gzip(h1gz), "①a index.html ≥5KB ⇒ 被压缩")
        if is_gzip(h1gz):
            check(gzip.decompress(b1gz) == b1pl, "①a 解压后与明文一致")
            check("accept-encoding" in vary_tokens(h1gz), "①a Vary 含 accept-encoding")
    else:
        check(not is_gzip(h1gz),
              "①a index.html <5KB ⇒ 按体长门槛不压缩",
              f"{len(b1pl)}B < 5120B")
        check(vary_tokens(h1gz) == vary_tokens(h1pl),
              "①a 未压缩 ⇒ Vary 与明文侧一致（无新增）")

    # ---- ①b ≥5KB 静态资源被压缩（静态路径端到端证明） ----
    print("[①b] ≥5KB 静态资源 + gzip ⇒ 被压缩")
    st, hbgz, bbgz = fetch(base, "GET", big_path, ae="gzip")
    st, hbps, bbps = fetch(base, "GET", big_path, ae="")
    check(st == 200, "①b 大资源 200", f"st={st}")
    check(is_gzip(hbgz), "①b Content-Encoding: gzip")
    check(len(bbgz) < len(bbps), "①b 压缩后更小", f"{len(bbps)}B -> {len(bbgz)}B")
    if is_gzip(hbgz):
        check(gzip.decompress(bbgz) == bbps, "①b 解压后与明文逐字节一致")
        cl = hget(hbgz, "Content-Length")
        check(cl and int(cl[0]) == len(bbgz), "①b Content-Length=压缩后长度", str(cl))
        check(not hget(hbgz, "Transfer-Encoding"), "①b 无 Transfer-Encoding（改 CL 交付）")
        check("accept-encoding" in vary_tokens(hbgz), "①b Vary 含 accept-encoding")
        check(vary_tokens(hbgz).count("accept-encoding") == 1, "①b Vary 不重复追加")

    # ---- ② 完全不发 Accept-Encoding ----
    print("[②] 不发 Accept-Encoding ⇒ 不压")
    st, h, b = fetch(base, "GET", big_path)  # 真正省略该头
    check(st == 200, "② 大资源 200", f"st={st}")
    check(not is_gzip(h), "② 无 Content-Encoding")
    check(b == bbps, "② 体逐字节等于明文")

    # ---- ③ 小资源不压 ----
    print(f"[③] 小资源 {small_size}B <5KB ⇒ 不压")
    st, h, b = fetch(base, "GET", small_path, ae="gzip")
    st2, h2, b2 = fetch(base, "GET", small_path, ae="")
    check(st == 200, "③ 小资源 200", f"st={st}")
    check(not is_gzip(h), "③ 无 Content-Encoding", f"{small_size}B < 5120B")
    check(b == b2, "③ 体与明文一致")

    # ---- ④ API 大响应被压 ----
    print("[④] GET /api/login.kuboard.cn/v4/login-menu（明文 >5KB）⇒ 被压")
    token = login(base)
    ah = {"Authorization": "Bearer " + token}
    st, hgz, bgz = fetch(base, "GET", "/api/login.kuboard.cn/v4/login-menu",
                         ae="gzip", headers=ah)
    st, hpl, bpl = fetch(base, "GET", "/api/login.kuboard.cn/v4/login-menu",
                         ae="", headers=ah)
    check(st == 200, "④ login-menu 200", f"st={st}")
    check(len(bpl) >= 5120, "④ 明文 ≥5KB", f"{len(bpl)}B")
    check(is_gzip(hgz), "④ Content-Encoding: gzip")
    if is_gzip(hgz):
        check(norm_volatile(gzip.decompress(bgz)) == norm_volatile(bpl),
              "④ 解压后与明文一致（authTimeAndSign 归一后比对）")
        cl = hget(hgz, "Content-Length")
        check(cl and int(cl[0]) == len(bgz), "④ CL=压缩后长度", str(cl))
        check(not hget(hgz, "Transfer-Encoding"), "④ 压缩响应无 TE（chunked 已删）")
        check("accept-encoding" in vary_tokens(hgz), "④ Vary 含 accept-encoding")
        check(vary_tokens(hgz).count("accept-encoding") == 1, "④ Vary 不重复")
    # 契约安全抽查：identity 客户端保持明文 chunked（与压缩前一致）
    check(not is_gzip(hpl) and (hget(hpl, "Transfer-Encoding") or [""])[0] == "chunked",
          "④b identity 客户端仍为明文 + chunked（契约不变）")

    # ---- ⑤ HEAD ≥5KB：活体口径（orig_live 测点②）——挂 CE、无 CL、无 TE ----
    print("[⑤] HEAD（≥5KB 对象）⇒ 挂 CE / 无 CL / 无 TE")
    st, h, b = fetch(base, "HEAD", big_path, ae="gzip")
    check(st == 200, "⑤ HEAD 200", f"st={st}")
    check(is_gzip(h), "⑤ HEAD 有 Content-Encoding（活体口径）")
    check(not hget(h, "Content-Length"), "⑤ HEAD+gzip 无 CL", str(hget(h, "Content-Length")))
    check(not hget(h, "Transfer-Encoding"), "⑤ HEAD+gzip 无 TE")
    st2, h2, _ = fetch(base, "HEAD", big_path)  # 不发 AE
    check(not is_gzip(h2), "⑤b identity HEAD 无 CE")
    check(hget(h2, "Content-Length"), "⑤b identity HEAD 有 CL", str(hget(h2, "Content-Length"))) 

    # ---- 附加：gzip;q=0 ----
    print("[附加] gzip;q=0 明确拒绝")
    st, h, b = fetch(base, "GET", big_path, ae="gzip;q=0")
    check(not is_gzip(h), "附加 gzip;q=0 不压")
    check(b == bbps, "附加 体与明文一致")

    print(f"\nTOTAL={len(PASS) + len(FAIL)} PASS={len(PASS)} FAIL={len(FAIL)}")
    return 1 if FAIL else 0


if __name__ == "__main__":
    raise SystemExit(main())
