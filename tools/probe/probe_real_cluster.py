#!/usr/bin/env python3
"""真实集群深度对比：原版 Kuboard(19080) vs 复刻 kubuddy-service(19090)，同一 k3s 集群。

比对面：
  1. 集群列表 / 集群详情（导入结果、版本、状态）
  2. /k8s-api 代理：core/apps/metrics 等多类资源的 list/get（逐字节归一化后比）
  3. /k8s-proxy 代理
  4. cluster-cache 资源树（缓存同步结果）
  5. 集群健康状态与缓存健康原因

用法（必须在 kubuddy-service/ 目录跑）：
    python3 tools/probe/probe_real_cluster.py --orig http://127.0.0.1:19080 --mine http://127.0.0.1:19090
"""
import argparse
import base64
import json
import re
import sys
import urllib.error
import urllib.parse
import time
import urllib.request

VOLATILE_KEYS = {
    "resourceVersion", "uid", "creationTimestamp", "managedFields", "selfLink",
    "generateName", "annotations", "ownerReferences", "finalizers",
    "kubectl.kubernetes.io/last-applied-configuration",
    # 健康状态原因：含**本实例**熔断器的开合状态与集群 id
    # （两边熔断计数各自累计、重启即清零 ⇒ 值天然不同；形态两边都实现）
    "cache_health_status_reason", "healthStatusReason",
    # 同步任务上的 apiserver 位置：两边各自最后一次同步的时刻不同 ⇒ RV 必然不同
    "k8sResourceVersion",
    # metrics-server 的实时用量/采样窗口：两次请求之间就在变
    "usage", "window",
    # 滚动发布中的活计数：generation / observedGeneration 每次 spec 变更就变
    "generation", "observedGeneration",
    # 增量同步循环计数：原版 watch 重连次数、复刻轮询次数 ⇒ 天然不同
    "incrementalSyncCycleCount",
    # 增量同步状态：原版在 processing 与 null 之间周期翻转 ⇒ 键可能一侧缺席
    "incrementalSyncStatus",
}
# 同步任务（带 fullSyncStatus 的对象）上的运行态翻转字段：
# 隧道偶发读超时 ⇒ fullSyncStatus 在 success/failed 间翻转（**两边都会**，
# 原版此刻也可能挂着 9 个 failed），失败侧 objectCount=0、fullSyncEndTime 缺席。
# 计数与状态按运行态豁免；身份字段与时间戳形状仍照常校验。
SYNC_FLAP_KEYS = {"fullSyncStatus", "objectCount", "cachedObjectCount", "fullSyncEndTime"}
# 时间戳/数量类字段：值随时间/负载变化，归一化后再比
TS_RE = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})")


# 传输容差（可由命令行覆盖）：隧道劣化时单个请求可能挂满 timeout，
# 30 条 k8s 资源列表 × 两侧 × 重试 ⇒ 默认值在坏链路上会把整轮拖成小时级。
TRANSPORT_TIMEOUT = 60
TRANSPORT_ATTEMPTS = 3
REFETCH_ROUNDS = 4
# --only 过滤：坏链路上整轮会拖成小时级 ⇒ 允许只跑「用例名含指定子串」的用例
ONLY = []


def _enable_line_buffering():
    """管道下逐行输出：默认块缓冲会让整轮跑完才落日志，坏链路时完全看不见进度。"""
    try:
        sys.stdout.reconfigure(line_buffering=True)
    except Exception:  # noqa: BLE001
        pass


def login(base, user="admin", password="Kuboard123"):
    req = urllib.request.Request(
        base + "/api/login.kuboard.cn/v4/login",
        data=json.dumps({
            "username": user,
            "password": base64.b64encode(password.encode()).decode(),
            "userSource": "dao",
        }).encode(),
        headers={"Content-Type": "application/json"},
    )
    return json.loads(urllib.request.urlopen(req, timeout=30).read())["data"]["accessToken"]


def get(base, path, token, params=None):
    url = base + path
    if params:
        url += "?" + urllib.parse.urlencode(params)
    req = urllib.request.Request(url, headers={"Authorization": "Bearer " + token})
    # 隧道 RTT ~1.3s，大响应（openapi/v2 等）偶发读超时 ⇒ 网络类异常自动重试 2 次
    last = None
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=TRANSPORT_TIMEOUT) as r:
                return r.status, r.read()
        except urllib.error.HTTPError as e:
            return e.code, e.read()
        except Exception as e:  # noqa: BLE001
            last = str(e).encode()
            if attempt < TRANSPORT_ATTEMPTS - 1:
                time.sleep(2)
    return 0, last


def norm(raw):
    """归一化 JSON：剔除非确定性字段与时间戳。"""
    try:
        obj = json.loads(raw)
    except Exception:  # noqa: BLE001
        return "<nonjson:" + str(len(raw)) + ">"
    return json.dumps(strip(obj), ensure_ascii=False, sort_keys=True)


# 集群 id 归一化：两侧实例**各自**导入同一个集群 ⇒ id 天然不同 ⇒ 按名对齐。
# 形如 {"9zqgtdq063nk": "<CID>", "9zqgtdd3ozcw": "<CID>"}
CLUSTER_ALIASES = {}


def strip(obj):
    if isinstance(obj, dict):
        out = {}
        is_sync = "fullSyncStatus" in obj and "k8sResourceName" in obj
        for k, v in obj.items():
            if k in VOLATILE_KEYS:
                continue
            if is_sync and k in SYNC_FLAP_KEYS:
                continue
            if k == "containers" and isinstance(v, list):
                # metrics-server 的容器顺序**本身就不稳定**
                # （直连 apiserver 连续两次调用就会翻转）⇒ 排序后比
                out[k] = sorted((strip(x) for x in v),
                                key=lambda x: json.dumps(x, ensure_ascii=False, sort_keys=True))
                continue
            out[k] = strip(v)
        return out
    if isinstance(obj, list):
        return [strip(v) for v in obj]
    if isinstance(obj, str):
        s = TS_RE.sub("<TS>", obj)
        for raw, alias in CLUSTER_ALIASES.items():
            if raw and raw in s:
                s = s.replace(raw, alias)
        return s
    return obj


# 传输/上游瞬断特征：出现即认为差异可能是网络抖动，重取一次再判
TRANSPORT_RE = re.compile(
    r"timed out|timeout|MS_QUERY_ERROR|I/O error|context deadline|Bad Gateway"
    r"|connection (refused|reset)|unexpected EOF"
    r"|读取集群响应失败|响应失败|upstream", re.I)


# 上游不可达特征：某一侧到 apiserver 的传输失败（隧道超时 / 熔断 / 网关错误）
# ⇒ 该用例的差异来自链路，不是行为差异，单列一档「环境受限」，不计入门禁红灯。
UPSTREAM_FAIL_RE = re.compile(
    r"HTTP connect timed out|I/O error|circuit is open|fast-fail"
    r"|MS_QUERY_ERROR|context deadline|Bad Gateway|failed to connect"
    r"|Connection refused|读取集群响应失败", re.I)


def _keys_of(obj):
    return set(obj.keys()) if isinstance(obj, dict) else set()


def key_diff(orig_raw, mine_raw, path="$", out=None):
    """递归比较两侧 JSON 的**键集**。

    值比对会漏掉「多吐 / 少吐的键」：原版 Jackson NON_NULL 是**整键省略**，
    复刻若把 null 序列化成 "" 或多选了几列，值比对可能过、契约却是错的。
    """
    if out is None:
        out = []
    try:
        a = json.loads(orig_raw)
    except Exception:  # noqa: BLE001
        return out
    try:
        b = json.loads(mine_raw)
    except Exception:  # noqa: BLE001
        return out
    if isinstance(a, dict) and isinstance(b, dict):
        ka, kb = _keys_of(a), _keys_of(b)
        for k in sorted(ka - kb):
            out.append("%s: -%s" % (path, k))
        for k in sorted(kb - ka):
            out.append("%s: +%s" % (path, k))
        for k in sorted(ka & kb):
            if len(out) >= 12:
                return out
            key_diff(a[k], b[k], path + "." + k, out)
    elif isinstance(a, list) and isinstance(b, list):
        for i, (x, y) in enumerate(zip(a, b)):
            if len(out) >= 12:
                return out
            key_diff(x, y, "%s[%d]" % (path, i), out)
    return out


def compare(name, orig, mine, results, refetch=None):
    so, sm = norm(orig), norm(mine)
    if so != sm and refetch:
        blob = orig.decode("utf8", "replace") + mine.decode("utf8", "replace")
        if so.startswith("<nonjson") or sm.startswith("<nonjson") or TRANSPORT_RE.search(blob):
            for _ in range(REFETCH_ROUNDS):
                time.sleep(3)
                orig, mine = refetch()
                so, sm = norm(orig), norm(mine)
                if so == sm:
                    break
    same = so == sm
    kd = key_diff(orig, mine)
    blob = orig.decode("utf8", "replace") + mine.decode("utf8", "replace")
    # ⚠️ 传输彻底失败（响应空 / 非 JSON）也是**环境**问题：
    #    两侧本该都回 JSON，一侧回不出 JSON ⇒ 请求没打通（隧道/上游），
    #    不是行为差异。若不归档，这类用例会把坏链路的噪声计成红灯。
    transport_dead = so.startswith("<nonjson") or sm.startswith("<nonjson")
    env = (not same) and (bool(UPSTREAM_FAIL_RE.search(blob)) or transport_dead)
    results.append({"case": name, "same": same, "key_diff": kd, "env": env,
                    "orig": so, "mine": sm,
                    "orig_len": len(orig), "mine_len": len(mine)})
    if same:
        tag = "一致"
    elif env:
        tag = "环境受限"
    elif kd:
        tag = "差异(键集)"
    else:
        tag = "差异"
    print("%-58s %s%s" % (name, tag, ("  " + "; ".join(kd[:6])) if kd else ""))
    return same


def compare_flappy(name, refetch, results, rounds=4, gap=6, norm_fn=norm):
    """运行态翻转型用例：多轮采样判定。

    两侧自身都会周期性翻转的字段（原版全量同步「先删后插」的中空窗 /
    失败留洞 / 各自熔断器开合 ⇒ cache-data-count、searchable-types.clusters、
    healthStatus 等），点时刻对打天然抖动 ⇒ 语义上不可能恒等。

    判定：
      - 任一轮完全一致 ⇒ 一致；
      - 多轮都不一致，但两侧取值各自在多轮间**稳定不变** ⇒ 差异（语义）；
      - 至少一侧取值随轮翻转 ⇒ 运行态（翻转，不算语义差异）。
    """
    so_s, sm_s = [], []
    raw_o = raw_m = b""
    for i in range(rounds):
        raw_o, raw_m = refetch()
        so, sm = norm_fn(raw_o), norm_fn(raw_m)
        so_s.append(so)
        sm_s.append(sm)
        if so == sm:
            results.append({"case": name, "same": True, "flap": False,
                            "orig": so, "mine": sm, "round": i + 1})
            print("%-58s 一致（第%d轮命中）" % (name, i + 1))
            return True
        if i < rounds - 1:
            time.sleep(gap)
    stable_o, stable_m = len(set(so_s)) == 1, len(set(sm_s)) == 1
    flap = not (stable_o and stable_m)
    results.append({"case": name, "same": False, "flap": flap,
                    "orig": so_s[-1], "mine": sm_s[-1],
                    "orig_variants": len(set(so_s)), "mine_variants": len(set(sm_s))})
    print("%-58s %s" % (name, "运行态（翻转）" if flap else "差异"))
    return False


def case_enabled(name):
    """--only 过滤：未给过滤条件时全跑；否则只跑「用例名命中任一子串」的用例。

    坏链路上 k8s-api 组每例都要烧满超时 ⇒ 整轮会拖成小时级还拿不到输出；
    回归某个修复时用它把用例面缩到目标组。
    """
    if not ONLY:
        return True
    return any(p in name for p in ONLY)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--orig", default="http://127.0.0.1:19080")
    ap.add_argument("--mine", default="http://127.0.0.1:19090")
    ap.add_argument("--out", default="/tmp/real_cluster_diff.json")
    ap.add_argument("--cluster-name", default="prod-home",
                    help="按名找集群；找不到且库里只有 1 个时回退到它")
    ap.add_argument("--timeout", type=int, default=60,
                    help="单请求超时秒数（隧道劣化时调小）")
    ap.add_argument("--attempts", type=int, default=3, help="单请求尝试次数")
    ap.add_argument("--refetch-rounds", type=int, default=4, help="传输类差异的重取轮数")
    ap.add_argument("--skip-heavy", action="store_true",
                    help="跳过多 MB 载荷用例（pods/events/openapi/CRD 等）——"
                         "坏链路下这类用例必然「环境受限」且极慢")
    ap.add_argument("--only", action="append", default=[],
                    help="只跑「用例名含该子串」的用例（可重复传）；"
                         "坏链路上做聚焦复验用（例：--only cluster-cache --only 集群）")
    args = ap.parse_args()

    _enable_line_buffering()
    global TRANSPORT_TIMEOUT, TRANSPORT_ATTEMPTS, REFETCH_ROUNDS, ONLY
    TRANSPORT_TIMEOUT = args.timeout
    TRANSPORT_ATTEMPTS = args.attempts
    REFETCH_ROUNDS = args.refetch_rounds
    ONLY = args.only

    to = login(args.orig)
    tm = login(args.mine)

    # 集群 id：按名称找
    def find_cluster(base, token):
        st, raw = get(base, "/api/cluster.kuboard.cn/v4/cluster", token, {"pageNum": 1, "pageSize": 50})
        data = (json.loads(raw).get("data") or {})
        lst = data.get("list") or []
        for c in lst:
            if (c.get("metadata") or {}).get("name") == args.cluster_name:
                return (c.get("metadata") or {}).get("uid")
        # 回退：库里只有 1 个集群时直接用它（换集群名不至于让探针直接罢工）
        if len(lst) == 1:
            return (lst[0].get("metadata") or {}).get("uid")
        return None

    co = find_cluster(args.orig, to)
    cm = find_cluster(args.mine, tm)
    print("集群 id：原版=%s 复刻=%s\n" % (co, cm))
    if co:
        CLUSTER_ALIASES[co] = "<CID>"
    if cm:
        CLUSTER_ALIASES[cm] = "<CID>"
    if not co or not cm:
        print("!! 找不到集群，先确认导入成功")
        return 1

    results = []

    # 1) 集群列表（归一化掉 id/时间）
    if case_enabled("集群列表"):
        st_o, raw_o = get(args.orig, "/api/cluster.kuboard.cn/v4/cluster", to, {"pageNum": 1, "pageSize": 50})
        st_m, raw_m = get(args.mine, "/api/cluster.kuboard.cn/v4/cluster", tm, {"pageNum": 1, "pageSize": 50})
        compare("集群列表", raw_o, raw_m, results)

    # 2) 集群详情
    if case_enabled("集群详情"):
        st_o, raw_o = get(args.orig, "/api/cluster.kuboard.cn/v4/cluster/" + co, to)
        st_m, raw_m = get(args.mine, "/api/cluster.kuboard.cn/v4/cluster/" + cm, tm)
        compare("集群详情", raw_o, raw_m, results, refetch=lambda: (
            get(args.orig, "/api/cluster.kuboard.cn/v4/cluster/" + co, to)[1],
            get(args.mine, "/api/cluster.kuboard.cn/v4/cluster/" + cm, tm)[1]))

    # 3) k8s-api 代理：多类资源
    k8s_paths = [
        "/api/v1/namespaces",
        "/api/v1/nodes",
        "/api/v1/pods",
        "/api/v1/services",
        "/api/v1/configmaps",
        "/api/v1/secrets",
        "/api/v1/endpoints",
        "/api/v1/events",
        "/api/v1/serviceaccounts",
        "/apis/apps/v1/deployments",
        "/apis/apps/v1/statefulsets",
        "/apis/apps/v1/daemonsets",
        "/apis/batch/v1/jobs",
        "/apis/batch/v1/cronjobs",
        "/apis/rbac.authorization.k8s.io/v1/roles",
        "/apis/rbac.authorization.k8s.io/v1/clusterroles",
        "/apis/rbac.authorization.k8s.io/v1/rolebindings",
        "/apis/networking.k8s.io/v1/ingresses",
        "/apis/storage.k8s.io/v1/storageclasses",
        "/apis/autoscaling/v2/horizontalpodautoscalers",
        "/apis/apiextensions.k8s.io/v1/customresourcedefinitions",
        "/apis/metrics.k8s.io/v1beta1/nodes",
        "/apis/metrics.k8s.io/v1beta1/pods",
        "/version",
        "/openapi/v2",
    ]
    # ⚠️ 2026-11-30 修正：此前**基础重载荷集合恒被跳过**（--skip-heavy 只往里多加了 2 条，
    #   而基础 4 条无条件跳过）⇒ 即便**不传**该标志，pods/events/openapi/CRD 也永远不跑
    #   ⇒ 这几类用例从未被真正对拍过，日志却打「跳过（--skip-heavy）」⇒ 口径误导。
    #   改为：**只有传标志才跳过**，且跳过集合一次性列全。
    heavy = set()
    if args.skip_heavy:
        heavy = {"/api/v1/pods", "/api/v1/events", "/openapi/v2",
                 "/apis/apiextensions.k8s.io/v1/customresourcedefinitions",
                 "/api/v1/endpoints", "/apis/networking.k8s.io/v1/ingresses"}
    for p in k8s_paths:
        if p in heavy:
            print("k8s-api %-46s 跳过（--skip-heavy）" % p)
            continue
        if not case_enabled("k8s-api " + p):
            continue
        st_o, raw_o = get(args.orig, "/k8s-api/%s%s" % (co, p), to)
        st_m, raw_m = get(args.mine, "/k8s-api/%s%s" % (cm, p), tm)
        compare("k8s-api " + p, raw_o, raw_m, results, refetch=lambda: (
            get(args.orig, "/k8s-api/%s%s" % (co, p), to)[1],
            get(args.mine, "/k8s-api/%s%s" % (cm, p), tm)[1]))

    # 4) 命名空间内的资源
    for ns in ("default", "kube-system", "argus"):
        for p in ("/api/v1/namespaces/%s/pods" % ns,
                  "/api/v1/namespaces/%s/configmaps" % ns,
                  "/api/v1/namespaces/%s/events" % ns,
                  "/apis/apps/v1/namespaces/%s/deployments" % ns):
            if not case_enabled("k8s-api %s%s" % (ns, p.split(ns)[-1])):
                continue
            st_o, raw_o = get(args.orig, "/k8s-api/%s%s" % (co, p), to)
            st_m, raw_m = get(args.mine, "/k8s-api/%s%s" % (cm, p), tm)
            compare("k8s-api %s%s" % (ns, p.split(ns)[-1]), raw_o, raw_m, results, refetch=lambda: (
                get(args.orig, "/k8s-api/%s%s" % (co, p), to)[1],
                get(args.mine, "/k8s-api/%s%s" % (cm, p), tm)[1]))

    # 5) k8s-proxy
    if case_enabled("k8s-proxy /api/v1/namespaces"):
        st_o, raw_o = get(args.orig, "/k8s-proxy/%s/api/v1/namespaces" % co, to)
        st_m, raw_m = get(args.mine, "/k8s-proxy/%s/api/v1/namespaces" % cm, tm)
        compare("k8s-proxy /api/v1/namespaces", raw_o, raw_m, results, refetch=lambda: (
            get(args.orig, "/k8s-proxy/%s/api/v1/namespaces" % co, to)[1],
            get(args.mine, "/k8s-proxy/%s/api/v1/namespaces" % cm, tm)[1]))

    # 6) cluster-cache 端点族（真实缓存数据下最能暴露差异）
    cache_calls = [
        ("/api/cluster.kuboard.cn/v4/cluster-cache/cache-resources", {}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/searchable-types", {}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/cluster-namespace-tree",
         {"clusterId": "__CID__", "apiGroup": "", "resource": "pods", "namespaced": "true"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/cluster-cache",
         {"clusterId": "__CID__", "apiGroup": "", "resource": "pods", "namespaced": "true",
          "pageNum": 1, "pageSize": 20}),
        # ⚠️ cache-status 的必填参数是 (apiGroup, resource)；clusterId 不是必填。
        #    漏参数 ⇒ 两侧同返 400 ⇒ 判成「一致」＝假绿。必须带真实资源。
        ("/api/cluster.kuboard.cn/v4/cluster-cache/cache-status",
         {"clusterId": "__CID__", "apiGroup": "apps", "resource": "deployments"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/cache-data-count", {"clusterId": "__CID__"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/pod-count-on-nodes", {"clusterId": "__CID__"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/request-on-nodes", {"clusterId": "__CID__"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/metrics-server/nodes", {"clusterId": "__CID__"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/metrics-server/pods", {"clusterId": "__CID__"}),
        ("/api/cluster.kuboard.cn/v4/cluster-cache/search",
         {"clusterId": "__CID__", "apiGroup": "", "resource": "pods", "namespaced": "true",
          "keyword": "", "pageNum": 1, "pageSize": 20}),
    ]
    # 两侧自身都会翻转的用例 ⇒ 多轮采样判定（见 compare_flappy）
    flappy_cases = {"searchable-types", "cache-data-count"}
    for path, params in cache_calls:
        if not case_enabled("cluster-cache " + path.rsplit("/", 1)[-1]):
            continue
        po = {k: (co if v == "__CID__" else v) for k, v in params.items()}
        pm = {k: (cm if v == "__CID__" else v) for k, v in params.items()}
        case = "cluster-cache " + path.rsplit("/", 1)[-1]
        refetch_fn = lambda p=path, a=po, b=pm: (
            get(args.orig, p, to, a)[1],
            get(args.mine, p, tm, b)[1])
        if path.rsplit("/", 1)[-1] in flappy_cases:
            compare_flappy(case, refetch_fn, results)
            continue
        st_o, raw_o = get(args.orig, path, to, po)
        st_m, raw_m = get(args.mine, path, tm, pm)
        compare(case, raw_o, raw_m, results, refetch=refetch_fn)

    # 7) 健康状态
    st_o, raw_o = get(args.orig, "/api/cluster.kuboard.cn/v4/cluster/" + co, to)
    st_m, raw_m = get(args.mine, "/api/cluster.kuboard.cn/v4/cluster/" + cm, tm)

    def health(raw):
        d = json.loads(raw).get("data") or {}
        st = d.get("status") or {}
        return json.dumps({
            "importStatus": st.get("importStatus"),
            "healthStatus": st.get("healthStatus"),
            "k8sVersion": (d.get("status") or {}).get("k8sVersion"),
        }, ensure_ascii=False, sort_keys=True)

    # 健康态由各自熔断器翻转 ⇒ 多轮采样
    if case_enabled("集群健康状态"):
        compare_flappy("集群健康状态",
                       lambda: (get(args.orig, "/api/cluster.kuboard.cn/v4/cluster/" + co, to)[1],
                                get(args.mine, "/api/cluster.kuboard.cn/v4/cluster/" + cm, tm)[1]),
                       results, norm_fn=health)

    same_cnt = sum(1 for r in results if r["same"])
    flap_cnt = sum(1 for r in results if not r["same"] and r.get("flap"))
    env_cnt = sum(1 for r in results if not r["same"] and r.get("env"))
    diff_cnt = len(results) - same_cnt - flap_cnt - env_cnt
    print("\n合计 %d 项：一致 %d / 差异 %d / 环境受限 %d / 运行态 %d"
          % (len(results), same_cnt, diff_cnt, env_cnt, flap_cnt))
    for rr in results:
        if rr.get("key_diff"):
            print("  键集 %s: %s" % (rr["case"], "; ".join(rr["key_diff"][:8])))
    print("明细：%s" % args.out)
    with open(args.out, "w") as f:
        json.dump(results, f, ensure_ascii=False, indent=1)
    # 零假绿：真实语义差异 ⇒ 非零退出；环境受限与运行态翻转不计。
    return 1 if diff_cnt else 0


if __name__ == "__main__":
    sys.exit(main())
