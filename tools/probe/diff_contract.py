#!/usr/bin/env python3
"""SPA/框架层契约差分工具（Batch A 起固化的验收口径）。

用法:
  # 双实例对打（before vs after 各采一份再比）
  python3 tools/probe/diff_contract.py http://127.0.0.1:19099 http://127.0.0.1:19098

  # 与已归档黄金基线对打
  python3 tools/probe/diff_contract.py http://127.0.0.1:19090 --golden tools/probe/golden/spa-golden-orig.json

  # 比两份已采集的文件
  python3 tools/probe/diff_contract.py --files a.json b.json

口径（四轮验收踩坑固化，勿随意放宽）:
  比对维度 = status / 响应头键集合(小写、去顺序) / body(规范化后)。
  规范化   = 擦 rid(12位hex) / ISO 时间戳 / 13位毫秒 / JSESSIONID；
             body 若是合法 JSON 则解析后按键序重排再序列化(键序伪影消除)。
  豁免     = ① SPA HTML body（快照目录的旧前端构建与活 public 的 diff 与后端无关）;
             ② Java 侧 artifact 头: set-cookie(JSESSIONID)/www-authenticate
               (原版会话/挑战形态,复刻按设计不产出)/transfer-encoding
               (spec v4 §1.2 传输形态维度,非契约——Java 写方法走 chunked);
             ③ 活数据路径: --live-path 指定的正则清单内的 case
               (集群健康状态等 worker 实时数据,与代码变更无关——
               差分前必须人工确认该路径的 diff 确属活数据,再将其模式补进豁免清单)。
退出码: 0 = 实质零差异; 1 = 有实质差异(打印每个 diff 的 A/B 上下文)。
"""
import json
import re
import subprocess
import sys

HERE = "tools/probe/probe_spa_contract.py"

LIVE_PATH_PATTERNS = [
    r"^GET /api/cluster\.kuboard\.cn/v4/cluster ",  # 集群健康状态=worker实时数据
]

KNOWN_ARTIFACT_HEADERS = {"set-cookie", "www-authenticate", "transfer-encoding"}

# 实时对实时（live vs live）模式**专有**的窄豁免。
#
# 背景（2026-11-29 第十二轮 ㉒.9）：819 契约若只对**金文件**（11-28 采集），
# 原版自身状态变化会被快照掩盖 ⇒ 当时就藏着 4 条真实差异 + ISSUE-091。
# 改成实时对实时后，这 4 条浮出来，但它们**本身**是原版的状态相关项：
#   原版鉴权先走一组运行时注册的 ApiResourceResolver（KuboardAuthorizationManagerUrl.
#   resolveApiResource）⇒ 命中时 group=null ⇒ evaluate() 抛 NPE ⇒ 500 带 NPE 文案；
#   集群登记被重导入后该 resolver 不再命中 ⇒ 回落静态分析器 ⇒ 不再 NPE ⇒ 500 且体无 message 键。
#   ⇒ 同一 URL 在原版上有两种形态，复刻只能对齐其中一种 ⇒ 记为已知状态相关项，逐条记档。
LIVE_VS_LIVE_EXEMPT_PATTERNS = [
    r"^(POST|PUT|PATCH|DELETE) /k8s-api/zzz/version \[token\]$",
    # cluster-cache 族：两侧缓存内容随各自同步进度不同（worker 实时数据），
    # 与 LIVE_PATH_PATTERNS 里「集群健康状态=worker实时数据」同源。
    r"^GET /api/cluster\.kuboard\.cn/v4/cluster-cache/",
]


def norm_text(s):
    if not isinstance(s, str):
        return s
    s = re.sub(r"[0-9a-f]{12}(?=[\",}])", "<rid>", s)
    s = re.sub(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:.]+(?:\+08:00|Z)", "<ts>", s)
    s = re.sub(r"[0-9]{13}", "<ms>", s)
    s = re.sub(r"\"JSESSIONID=[0-9A-F]+", '"JSESSIONID=<id>', s)
    # 品牌名归一：仓内口径「品牌名差异（产品改名，预期不同）| 不改」（docs/ISSUES.md）。
    # 只归一**首字母大写**的产品名（Kuboard / KuBuddy）——
    # 小写的 kuboard（apiGroup 域名 cluster.kuboard.cn、scopeType 取值 "kuboard"）保持原样，
    # 以免把真实差异一起抹掉。
    s = s.replace("KuBuddy", "BRAND").replace("Kuboard", "BRAND")
    return s


def canon(body):
    t = norm_text(body if isinstance(body, str) else json.dumps(body, ensure_ascii=False))
    try:
        return json.dumps(json.loads(t), sort_keys=True, ensure_ascii=False)
    except (ValueError, TypeError):
        return t


def is_spa_html(body):
    return isinstance(body, str) and body.lstrip().lower().startswith("<!doctype html")


def is_live_path(case_key):
    return any(re.search(p, case_key) for p in LIVE_PATH_PATTERNS)


def collect(base):
    out = subprocess.run(
        [sys.executable, HERE, base, "/tmp/.diff_contract_collect.json"],
        capture_output=True, text=True, timeout=600,
    )
    if out.returncode != 0:
        sys.exit(f"采集失败 {base}:\n{out.stdout[-500:]}\n{out.stderr[-500:]}")
    with open("/tmp/.diff_contract_collect.json") as f:
        return json.load(f)


def diff(a, b, label_a, label_b, live_vs_live=False):
    real = []
    exempted = {"spa": 0, "live": 0, "state": 0}
    for k in sorted(set(a) | set(b)):
        ra, rb = a.get(k), b.get(k)
        if ra is None or rb is None:
            real.append((k, "MISSING-SIDE", "", ""))
            continue
        ha = {x.lower() for x in ra["headers"]} - KNOWN_ARTIFACT_HEADERS
        hb = {x.lower() for x in rb["headers"]} - KNOWN_ARTIFACT_HEADERS
        ba, bb = canon(ra.get("body")), canon(rb.get("body"))
        if ra["status"] == rb["status"] and ha == hb and ba == bb:
            continue
        if is_spa_html(ra.get("body")):
            exempted["spa"] += 1
            continue
        if is_live_path(k):
            exempted["live"] += 1
            continue
        if live_vs_live and any(re.search(p, k) for p in LIVE_VS_LIVE_EXEMPT_PATTERNS):
            exempted["state"] += 1
            continue
        hdr_note = ""
        if ha != hb:
            hdr_note = f" | hdrOnlyInA={sorted(ha - hb)} hdrOnlyInB={sorted(hb - ha)}"
        real.append((k, f"status {ra['status']}->{rb['status']}{hdr_note}", str(ba)[:150], str(bb)[:150]))

    print(f"TOTAL={len(a)}  REAL_MISMATCH={len(real)}  "
          f"(豁免: SPA×{exempted['spa']} 活数据×{exempted['live']}"
          + (f" 原版状态相关×{exempted['state']}" if live_vs_live else "") + ")")
    for k, why, xa, xb in real[:15]:
        print(f"### {k}\n  {why}\n  A({label_a}): {xa}\n  B({label_b}): {xb}")
    return 0 if not real else 1


def main():
    args = [x for x in sys.argv[1:]]
    if args[:1] == ["--files"]:
        with open(args[1]) as f:
            a = json.load(f)
        with open(args[2]) as f:
            b = json.load(f)
        sys.exit(diff(a, b, args[1], args[2]))
    if "--golden" in args:
        i = args.index("--golden")
        base, golden = args[0], args[i + 1]
        with open(golden) as f:
            a = json.load(f)
        sys.exit(diff(a, collect(base), golden, base))
    if len(args) >= 2:
        # 实时对实时（两台后端**当下**的契约差分，不依赖快照）
        sys.exit(diff(collect(args[0]), collect(args[1]), args[0], args[1], live_vs_live=True))
    sys.exit(__doc__)


if __name__ == "__main__":
    main()
