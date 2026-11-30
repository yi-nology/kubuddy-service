#!/usr/bin/env python3
"""双后端全量差分扫描。

把**每一条路由**用同样的请求分别打到原版后端与复刻后端，比对 HTTP 状态与响应体。

用例集直接从 idl/routes.meta.json 生成（168 条），因此**新增路由自动纳入比对**。

用法：
    python3 tools/diff_probe.py --orig http://127.0.0.1:19080 --mine http://127.0.0.1:19090
    python3 tools/diff_probe.py --orig ... --mine ... --only ClusterController
    python3 tools/diff_probe.py --orig ... --mine ... --skip-write     # 跳过写操作
"""
import argparse
import base64
import json
import re
from datetime import datetime
import sys
import urllib.error
import urllib.request
from pathlib import Path

# 每次运行都会变的字段
VOLATILE = {
    "timestamp", "accessToken", "tokenId", "jti", "authTimeAndSign",
    "lastLoginTime", "passwordModifyHistory", "importSecretInfo",
    "authTimeSalt", "jwtTokenPrivateKey", "jwtTokenPublicKey",
    "createTime", "updateTime", "startTime", "endTime", "exportTime",
    # Helm 会话 ID：每次请求新生成
    "sessionId",
    # 探测接口的时间戳（epoch 毫秒）
    "ts",
    # 运行时连接计数（websocket/sse）：随在线连接数变化，只比存在性
    "websocketConnections", "sseConnections", "sseSubscriptions",
    # JVM 运行时指标：线程数/堆随部署形态不同
    "jvmThreadCount", "jvmHeapUsedBytes", "jvmHeapMaxBytes", "jvmProcessorCount",
}

# 环境性字段：两套实例部署形态不同（docker 网络 vs 本地 / 端口不同 / JVM 参数不同），
# 值必然不同，只比存在性。
# 典型：容器 IP、连接池规格、JVM 堆大小/线程数、运行时长、审计事件计数。
ENV_FIELDS = {"lastLoginIp", "remoteIp", "hostName", "host", "port",
               # 增量同步循环计数：原版是 watch 重连次数、复刻是轮询次数
               # ⇒ 两实例的计数天然不同，只比存在性
               "incrementalSyncCycleCount",
               # 增量同步状态：原版调度器把任务 CAS 成 processing、下一轮全量同步
               # 又重置为 null ⇒ 在 null/processing 之间**周期性翻转**；
               # 复刻的伪任务恒为 null ⇒ 只比存在性（键可能在一侧缺席）
               "incrementalSyncStatus",
               # 缓存对象数：含 events 这类**每秒都在变**的活数据；
               # 两实例各自最后一次同步时刻不同 ⇒ 计数天然不同
               "cachedObjectCount",
               # 同步任务上的对象数：events 任务是活数据 ⇒ 同上
               "objectCount",
               "auditEventsWritten", "auditWritesInLastMinute",
               "database", "jvmHeapMaxBytes", "jvmHeapUsedBytes",
               "jvmProcessorCount", "jvmThreadCount", "startedAt",
               "uptimeSeconds", "clientIp", "remoteAddr",
               "plainRequestCount", "idle", "max",
               # 备份导出的 metadata 版本键：原版是 kuboardVersion，
               # KuBuddy 改成 kubuddyVersion 且值是本产品版本 ⇒
               # 键名与值都不同 ⇒ 两侧各缺一个键 ⇒ 靠 PRESENCE_EXEMPT_KEYS
               # 豁免「存在性差异」；这里同时豁免值（万一某天键名对上了）。
               "kuboardVersion", "kubuddyVersion"}

# 历史相关字段：值随本实例的更新历史累积（CAS 递增），跨实例无法相等，只比存在性
# （递增语义本身由专项写路径用例验证：缺版本 500 NPE / 正确版本 +1 / 错版本 500 冲突）
HISTORY_FIELDS = {"resourceVersion"}

# 随机 ID 字段：12 位 base36 风格（如 9zhxi5alhr0g / 9zhyg2cqmby8），
# 两次独立生成必然不同，只比形状
RAND_ID_KEYS = {"uid", "snapshotId"}

# 运行时态时间戳字段：活 worker（健康检查/熔断/同步）持续改写，跨实例值永不相等。
# 豁免「值」但保留「格式形状」校验（数字掩码逐位一致）——防格式回归（如时区偏移、
# 小数位分组）被整类豁免静默吞掉。
#
# 同步时刻类字段（fullSync*/incrementalSync*/lastFullSyncEndTime）本质是
# 「**本实例**最后一次同步的时刻」⇒ 两个独立实例按构造不可能相等。
RUNTIME_TS_FIELDS = {"healthStatusLastCheckTime",
                     "fullSyncStartTime", "fullSyncEndTime",
                     "incrementalSyncStartTime", "incrementalSyncEndTime",
                     "lastFullSyncEndTime", "cacheLastUpdateTime"}

# 运行时态文案字段：活 worker 按当时状态写不同文案（如熔断 open 时 fast-fail、
# 恢复后真实异常），只比存在性。
RUNTIME_TEXT_FIELDS = {"healthStatusReason"}

# 每次调用随机生成的字段（MFA 注册密钥/恢复码），只比存在性
RANDOM_FIELDS = {"otpauthUri", "recoveryCodes"}

# 口令哈希：两侧 DB 各自 seeded，bcrypt 盐不同 ⇒ 值必然不等 ⇒ 只比**形态**
# （bcrypt 前缀 + cost 位数 + 总长），防「明文回显 / 结构变了」被整类豁免吞掉。
# 场景（第十二轮实测）：exportSnapshot 的 spec.users[].password 两侧哈希不同。
BCRYPT_FIELDS = {"password"}
_BCRYPT_RE = re.compile(r"^\$2[aby]\$\d{2}\$.{53}$")

# 路径级豁免：getEnroll 的 .data.secret 每次调用随机生成；
# 不能按 key 全局豁免（其它接口的 secret 字段需要真比对），按精确路径豁免。
#
# ⚠️ 第十二轮（2026-11-29，真实集群 10.10.10.20）新增：集群**健康态**与
# **同步任务行**是活数据 —— 每一侧都由自己的同步/健康 worker 产生，
# 在劣化的 VPN 隧道上会随各自最后一次同步的时刻翻转：
#   · /cluster 的 .data.list[N].status.status  = cache_health_status
#     （实测同一次差分里原版 'error'、复刻 'ready'：原版 OkHttp connectTimeout=10s
#      在隧道上先超时，复刻客户端容忍度更高 ⇒ 两侧健康态天然不同）
#   · /health/diagnostics 的 .data.clusters[N].healthStatus 同理
#   · /health/diagnostics 的 .data.clusters[N].syncTasks = 各自最后一次全量同步
#     留下的任务行集合（实测 31 vs 2：坏链路下 kind 发现不完整 ⇒ 任务行被
#     按原版同语义「删未发现 kind 的任务行」清空）⇒ 数量与内容都是活数据
#   · /cluster-cache/searchable-types 的 .data[N].clusters = 「当前可达集群集合」，
#     直接由上面的健康态/任务行推导 ⇒ 同样是活数据
# 与 819 契约（diff_contract.py 的 LIVE_PATH_PATTERNS：集群健康=worker 实时数据）
# 同一口径。豁免只针对**这四个字段路径**，端点其余字段照常比对。
PATH_EXEMPT_RE = [re.compile(r"^\.data\.secret$"),
                   re.compile(r"^\.data\.list\[\d+\]\.status\.status$"),
                   re.compile(r"^\.data\.clusters\[\d+\]\.healthStatus$"),
                   re.compile(r"^\.data\.clusters\[\d+\]\.syncTasks$"),
                   re.compile(r"^\.data\[\d+\]\.clusters$"),
                   # /health/diagnostics 的 .data.findings = **本实例**的自诊断结论
                   # （实测同一次差分里原版 9 条、复刻 2 条：原版在劣化隧道上
                   #  一堆同步失败 ⇒ findings 多；内容 action.kind 也随之不同）
                   re.compile(r"^\.data\.findings$"),
                   # /health/diagnostics 的 .data.platform.version = **本产品版本**
                   # （KuBuddy 自己的产品版本）。原版这里是它的上游基线（v4.3.3.0）——
                   # 「本产品是另一个产品」这件事必然导致值不同 ⇒ 路径级豁免。
                   # ⚠️ 为什么不放 ENV_FIELDS：那里按**末段键名**匹配，
                   #    加 "version" 会把全仓所有叫 version 的键一起豁免
                   #    （resourceVersion 之类）⇒ 豁免面失控。
                   re.compile(r"^\.data\.platform\.version$")]

# 存在性也豁免的字段：值在 ENV_FIELDS 里（不参与比对），但**在不在**也随运行态翻转。
# incrementalSyncStatus：原版的同步任务状态在 processing / null 之间周期翻转，
# 且落在哪一条 syncTask 上不固定 ⇒ 逐下标比对必然偶发假红（ISSUE-076）。
PRESENCE_EXEMPT_KEYS = {"incrementalSyncStatus",
                          # 备份导出的 metadata 版本键：原版 kuboardVersion、
                          # KuBuddy kubuddyVersion ⇒ 两侧各缺一个键 ⇒
                          # 豁免「存在性差异」（值本来也在 ENV_FIELDS 里）。
                          # ⚠️ platform.version **不走这里**：它是路径级豁免
                          #    （PATH_EXEMPT_RE 的 ^\.data\.platform\.version$），
                          #    因为原版那个键**同名**，只能按路径精确豁免。
                          "kuboardVersion", "kubuddyVersion"}

_TS_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$")


def _parse_ts(v):
    if isinstance(v, str) and _TS_RE.match(v):
        try:
            return datetime.fromisoformat(v.replace("Z", "+00:00"))
        except ValueError:
            return None
    return None


def _key_of(path):
    return path.rsplit(".", 1)[-1].split("[")[0]

# 路径变量取值：刻意用「不存在」的对象，让两边都走到「空结果/未找到」分支
PATH_VALUES = {
    "clusterId": "nonexistent-cluster",
    "clusterIdOrName": "nonexistent-cluster",
    "uid": "nonexistent-uid",
    "ns": "default",
    "namespace": "default",
    "name": "nonexistent-name",
    "port": "80",
    "protocol": "tcp",
    "resource": "pods",
    "repo": "stable",
    "revision": "1",
    "sessionId": "nonexistent-session",
    "planId": "nonexistent-plan",
    "stepId": "nonexistent-step",
    "id": "nonexistent-id",
    "path": "nonexistent",
    "version": "1.0.0",
    "appId": "nonexistent-app",
    "configId": "nonexistent-config",
}

# 写操作（会改数据）默认跳过，避免污染对照库
WRITE_METHODS = {"POST", "PUT", "DELETE", "PATCH"}

# 这些路由天然会返回大结构/随机内容，只比对状态码与信封骨架
SKELETON_KEYS = ("login", "login-menu", "getLoginUserProfile", "login-todo-list",
                 "listTodo", "getLoginConfig", "getConfigBranding",
                 "getPasswordPolicy", "streamEvents", "subscribeSse")


def substitute_path(path: str) -> str:
    """把 {var} 换成测试取值，**/*path 换成固定尾巴。"""
    def repl(m):
        name = m.group(1)
        if name.startswith("*"):
            return "nonexistent"
        return PATH_VALUES.get(name, "nonexistent")
    return re.sub(r"\{([^}]+)\}", repl, path)


def http(method, url, body=None, headers=None, timeout=30):
    data = None
    hdrs = {"Accept": "application/json", "Accept-Language": "zh-CN"}
    if headers:
        hdrs.update(headers)
    if body is not None:
        data = json.dumps(body).encode()
        hdrs["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", "replace")
            try:
                return resp.status, json.loads(raw)
            except json.JSONDecodeError:
                return resp.status, {"__raw__": raw}
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try:
            return e.code, json.loads(raw)
        except json.JSONDecodeError:
            return e.code, {"__raw__": raw}
    except Exception as e:  # noqa: BLE001
        return 0, {"__error__": str(e)}


# 集群 ID 归一化：两侧实例**各自**导入同一个集群 ⇒ 集群 ID 天然不同，
# 直接比 extraData / cluster-cache 永远差 ID。按**集群名**对齐后再比。
CLUSTER_ALIASES: dict[str, str] = {}


def init_cluster_aliases(pairs):
    """pairs: [(base, token), ...] —— 逐侧取集群列表，建立 id → "<cluster:name>" 映射。"""
    for base, tok in pairs:
        if not tok:
            continue
        st, body = http("GET", base + "/api/cluster.kuboard.cn/v4/cluster", None,
                        {"Authorization": "Bearer " + tok})
        if st != 200 or not isinstance(body, dict):
            continue
        for c in ((body.get("data") or {}).get("list") or []):
            meta = c.get("metadata") or {}
            cid, name = meta.get("uid"), meta.get("name")
            if cid and name:
                CLUSTER_ALIASES[cid] = "<cluster:" + name + ">"


def normalize_ids(text):
    """把字符串里的集群 ID 换成按集群名对齐的占位符。"""
    if not CLUSTER_ALIASES or not isinstance(text, str):
        return text
    for raw, alias in CLUSTER_ALIASES.items():
        if raw and raw in text:
            text = text.replace(raw, alias)
    return text


def scrub(obj):
    """去掉易变字段；extraData 的签名段（md5(json+请求ID)）每请求不同，只比 base64 段。"""
    if isinstance(obj, dict):
        out = {}
        for k, v in obj.items():
            if k in VOLATILE:
                continue
            if k == "__raw__":
                # 非 JSON 体（HTML/静态内容）只比空/非空：
                # 复刻部署自己的前端后 index.html 与原版**字节不同**（bundle 哈希不同），
                # 但「都返回了 SPA 壳」这件事必须一致 ⇒ 同 819 契约探针口径。
                out[k] = "" if v == "" else "<nonjson>"
                continue
            if k == "extraData" and isinstance(v, str) and "::" in v:
                head = v.split("::")[0]
                # base64 段里裹着集群 ID ⇒ 解码归一再编码，否则两边 base64 必然不同
                try:
                    dec = base64.b64decode(head + "=" * (-len(head) % 4)).decode("utf-8")
                    head = base64.b64encode(normalize_ids(dec).encode()).decode()
                except Exception:  # noqa: BLE001
                    pass
                out[k] = head + "::<per-request>"
                continue
            if isinstance(v, str):
                out[k] = normalize_ids(v)
                continue
            out[k] = scrub(v)
        return out
    if isinstance(obj, list):
        return [scrub(v) for v in obj]
    if isinstance(obj, str):
        return normalize_ids(obj)
    return obj


def _shape(s):
    """数字掩码后的形状串：'2026-11-03T13:52:46.153+08:00' → '####-##-##T##:##:##.###+##:##'。"""
    return re.sub(r"\d", "#", s)


# 集合语义数组：原版把这些字段声明成 Set/Collection，落库/导出顺序是
# **JVM Set.of 的 SALT 随机序**（每次全新装机重新摇一次，实测两次全新装机
# 的 disabledResources 与 audit verbs 顺序不同、集合恒定）⇒ 只能按集合比，
# 按序列比会产生**假红**。
#
# 字段类型依据（cn.kuboard.systemconfig.config）：
#   ConfigMenu.disabledResources            Set<String>
#   ConfigAuditRuleKuboard.verbs/resources   Collection<...>
#   ConfigAuditRuleNamespace.verbs/resources/namespaces  Collection<...>
#   ConfigAuditRuleCluster.verbs             Collection<...>
#   ⚠️ ConfigAuditRuleCluster.clusters 是 **List**（有序）⇒ 不在豁免内；
#      KuboardRoleSpecRule.verbs 也是 List（有序）⇒ 不在豁免内。
SET_SEMANTIC_PATTERNS = [
    re.compile(r"^.*\.disabledResources$"),
    re.compile(r"^.*\.(kuboardRules|namespaceRules)\[\d+\]\.(verbs|resources|namespaces)$"),
    re.compile(r"^.*\.clusterRules\[\d+\]\.verbs$"),
    # ⚠️ clusters[*].syncTasks **不要**按集合比（2026-11-29 实测踩过）：集合分支是
    # 「整元素 canonical JSON 逐字比」，而任务元素里带着 per-resource 的运行态
    # 时间戳（fullSyncStartTime 等）⇒ 两侧必然不等 ⇒ 反而制造新的假红。
    # 该字段的既有豁免是 ENV_FIELDS（值不参与比对）；ISSUE-076 的顺序抖动保持「记档」。
]


def _canon(x):
    return json.dumps(x, sort_keys=True, ensure_ascii=False)


def _is_set_semantic(path):
    return any(rx.match(path) for rx in SET_SEMANTIC_PATTERNS)


def diff(a, b, path="", out=None):
    if out is None:
        out = []
    # 路径级豁免（如 getEnroll 的 .data.secret 随机值）
    for rx in PATH_EXEMPT_RE:
        if rx.match(path):
            return out
    # 环境字段：整棵子树跳过（值必然随部署形态变化，如 database/jvm*/proxy/platform 运行时量）
    key = _key_of(path)
    if key in ENV_FIELDS or key in RANDOM_FIELDS or key in RUNTIME_TEXT_FIELDS:
        return out
    if isinstance(a, bool) != isinstance(b, bool):
        out.append(f"{path or '<root>'}: 布尔/非布尔不同 {a!r} vs {b!r}")
        return out
    if isinstance(a, dict) and isinstance(b, dict):
        for k in sorted(set(a) | set(b)):
            if k in PRESENCE_EXEMPT_KEYS:
                # 该字段的**存在性**也豁免（值本来就在 ENV_FIELDS 里不参与比对）。
                # 场景（ISSUE-076，2026-11-29 实测）：incrementalSyncStatus 是
                # 运行态翻转字段 —— 原版调度器把任务 CAS 成 processing、下一轮
                # 全量同步又重置为 null，**落在哪一条 syncTask 上随运行态变** ⇒
                # 同一份代码连跑两次差分，一次红、一次绿 ⇒ 逐下标比对是假红来源。
                # ⚠️ 不能改成「整张 syncTasks 表按集合比」：集合分支是整元素
                # canonical JSON 逐字比，而任务元素带 per-resource 运行态时间戳 ⇒
                # 两侧必然不等 ⇒ 反而制造新的假红（实测踩过）。
                continue
            if k not in a:
                out.append(f"{path}.{k}: 仅复刻有 = {b[k]!r}")
            elif k not in b:
                out.append(f"{path}.{k}: 仅原版有 = {a[k]!r}")
            else:
                diff(a[k], b[k], f"{path}.{k}", out)
    elif isinstance(a, list) and isinstance(b, list):
        if _is_set_semantic(path):
            # 集合语义：比多重集，不比序列（原版顺序是 JVM 随机序，见 SET_SEMANTIC_PATTERNS）
            ca, cb = sorted(_canon(x) for x in a), sorted(_canon(x) for x in b)
            if ca != cb:
                out.append(f"{path}: 集合内容不同 {a!r} vs {b!r}")
            return out
        if len(a) != len(b):
            out.append(f"{path}: 长度不同 {len(a)} vs {len(b)}")
        for i in range(min(len(a), len(b))):
            diff(a[i], b[i], f"{path}[{i}]", out)
    elif a != b:
        if key in ENV_FIELDS or key in HISTORY_FIELDS:
            return out  # 环境/历史字段，只比存在性（dict 比对层已保证同有同无）
        if key in BCRYPT_FIELDS:
            # 口令哈希：只比 bcrypt 形态（前缀 + cost + 长度），不比盐/哈希本身
            if not (isinstance(a, str) and _BCRYPT_RE.match(a)) or \
               not (isinstance(b, str) and _BCRYPT_RE.match(b)):
                out.append(f"{path}: 口令哈希形态不同 {str(a)[:14]!r} vs {str(b)[:14]!r}")
            return out
        if key in RUNTIME_TS_FIELDS:
            # 运行时态时间戳：值随活 worker 漂移豁免，但两边都得是合法时间戳
            # 且格式形状逐位一致（防时区偏移/小数位分组等格式回归被静默吞掉）
            ta, tb = _parse_ts(a), _parse_ts(b)
            if ta is not None and tb is not None and _shape(str(a)) == _shape(str(b)):
                return out
        if key in RAND_ID_KEYS:
            sa, sb = str(a), str(b)
            if len(sa) == len(sb) == 12 and sa.isalnum() and sb.isalnum():
                return out  # 随机 ID，只比形状
        ta, tb = _parse_ts(a), _parse_ts(b)
        if ta is not None and tb is not None and abs((ta - tb).total_seconds()) <= 5:
            return out  # 时间戳写入抖动（各自实例独立落库），5 秒内视为一致
        out.append(f"{path}: 值不同 {a!r} vs {b!r}")
    return out


def envelope_skeleton(obj):
    if not isinstance(obj, dict):
        return {"__nonobject__": True}
    return {k: ("<data>" if k == "data" else v) for k, v in obj.items() if k != "timestamp"}


def build_cases(meta_path: Path, skip_write: bool):
    meta = json.loads(meta_path.read_text(encoding="utf-8"))
    cases = []
    for r in meta["routes"]:
        method = r["http_method"]
        if skip_write and method in WRITE_METHODS:
            continue
        path = substitute_path(r["spring_path"])
        body = None
        if method in WRITE_METHODS:
            # 用「必然校验失败」的最小 body：两边都应返回参数校验错误
            body = {"__probe__": True}
        cases.append({
            "name": f"{r['controller']}.{r['java_method']}",
            "method": method,
            "path": path,
            "body": body,
            "skeleton": any(k in r["java_method"] for k in SKELETON_KEYS),
        })
    return cases


def login(base, username="admin", password="Kuboard123"):
    st, body = http("POST", base + "/api/login.kuboard.cn/v4/login",
                    {"username": username,
                     "password": base64.b64encode(password.encode()).decode(),
                     "userSource": "dao"})
    if st == 200 and isinstance(body, dict):
        tok = (body.get("data") or {}).get("accessToken")
        if tok:
            return tok
    print(f"  !! {base} 登录失败: http={st} {str(body)[:200]}")
    return None


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--orig", required=True)
    ap.add_argument("--mine", required=True)
    ap.add_argument("--meta", default="idl/routes.meta.json")
    ap.add_argument("--only", default="", help="按控制器名过滤")
    ap.add_argument("--user", default="admin")
    ap.add_argument("--pass", dest="password", default="Kuboard123")
    ap.add_argument("--skip-write", action="store_true")
    ap.add_argument("--verbose", action="store_true")
    args = ap.parse_args()

    orig_tok = login(args.orig, args.user, args.password)
    mine_tok = login(args.mine, args.user, args.password)
    print(f"原版令牌: {'有' if orig_tok else '无'} / 复刻令牌: {'有' if mine_tok else '无'}\n")

    # 集群 ID 归一化（两侧各自导入 ⇒ ID 不同 ⇒ 按集群名对齐）
    init_cluster_aliases([(args.orig, orig_tok), (args.mine, mine_tok)])
    if CLUSTER_ALIASES:
        print(f"集群 ID 归一化：{len(CLUSTER_ALIASES)} 个\n")

    # 暖机：先各打一次 /k8s-ws/reachability 与 proxy-probe 上报，让两边都记录
    # upgradeLostSamplePath 与 proxyProbe 再扫 diagnostics —— 否则刚重启的实例
    # 「冷启动无样本」，而原版进程积累了历史样本，产生「仅原版有」的假差异
    # （内容本身两边实现一致，已手动复核）。
    for base, tok in ((args.orig, orig_tok), (args.mine, mine_tok)):
        h = {"Authorization": "Bearer " + (tok or "")}
        http("GET", base + "/k8s-ws/reachability", None, h)
        # proxyProbe 只由浏览器上报接口写入（POST），扫描按路由序 diagnostics 可能
        # 先于该 POST ⇒ 裸跑时新实例缺 proxyProbe 键；预写与扫描相同的最小 body。
        http("POST", base + "/api/health.kuboard.cn/v4/diagnostics/proxy-probe",
             {"__probe__": True}, h)
        # ephemeral-containers 的「重启瞬态」：原版**重启后第一次**调用走
        # getClusterVersion(null) ⇒ ConcurrentHashMap.get(null) ⇒ 带 JVM NPE 提示原文；
        # 之后命中 capability 缓存 ⇒ 稳态是无 message 的 NPE（复刻按稳态对齐）。
        # 预热一次消除抖动，否则每次重启后的首轮差分必假红这一条。
        http("POST", base + "/api/cluster.kuboard.cn/v4/pods/ephemeral-containers",
             {"__probe__": True}, h)

    cases = build_cases(Path(args.meta), args.skip_write)
    if args.only:
        cases = [c for c in cases if args.only in c["name"]]

    stats = {"ok": 0, "diff": 0, "err": 0, "status": 0, "env": 0}
    diffs_detail = []

    for c in cases:
        h_o = {"Authorization": "Bearer " + (orig_tok or "")}
        h_m = {"Authorization": "Bearer " + (mine_tok or "")}
        st_o, b_o = http(c["method"], args.orig + c["path"], c["body"], h_o)
        st_m, b_m = http(c["method"], args.mine + c["path"], c["body"], h_m)

        # 令牌被吊销 ⇒ 重登重试一次。
        #
        # 探针全程只登录一次，而路由清单里含 logout：复刻侧 logout 会**吊销当前 JWT**
        # （安全语义，见 pkg/auth 吊销表）⇒ 其后所有路由都变成 401 JWT_REVOKED，
        # 把「令牌失效」放大成几十条假差异（原版 logout 不吊销该 JWT）。
        # ⇒ 判到 401 且响应体含吊销标记就重登重试，让差异回到真实语义。
        def _revoked(st, body):
            if st != 401:
                return False
            txt = body if isinstance(body, str) else json.dumps(body, ensure_ascii=False)
            return ("JWT_REVOKED" in txt) or ("revoked" in txt.lower())
        if _revoked(st_o, b_o):
            orig_tok = login(args.orig, args.user, args.password)
            h_o = {"Authorization": "Bearer " + (orig_tok or "")}
            st_o, b_o = http(c["method"], args.orig + c["path"], c["body"], h_o)
        if _revoked(st_m, b_m):
            mine_tok = login(args.mine, args.user, args.password)
            h_m = {"Authorization": "Bearer " + (mine_tok or "")}
            st_m, b_m = http(c["method"], args.mine + c["path"], c["body"], h_m)

        if st_o == 0 or st_m == 0:
            stats["err"] += 1
            print(f"[ERR ] {c['name']}: orig http={st_o} mine http={st_m}")
            continue

        if st_o != st_m:
            stats["status"] += 1
            diffs_detail.append((c, f"HTTP {st_o} vs {st_m}",
                                 json.dumps(b_o, ensure_ascii=False)[:200],
                                 json.dumps(b_m, ensure_ascii=False)[:200]))
            continue

        if c["skeleton"]:
            so, sm = envelope_skeleton(b_o), envelope_skeleton(b_m)
            if set(so) != set(sm):
                stats["env"] += 1
                diffs_detail.append((c, "信封字段不同",
                                     f"原版={sorted(set(so))}", f"复刻={sorted(set(sm))}"))
            else:
                stats["ok"] += 1
                if args.verbose:
                    print(f"[OK  ] {c['name']} http={st_o}")
            continue

        ds = diff(scrub(b_o), scrub(b_m))
        if ds:
            stats["diff"] += 1
            diffs_detail.append((c, f"{len(ds)} 处内容差异", ds[0], ds[1] if len(ds) > 1 else ""))
        else:
            stats["ok"] += 1
            if args.verbose:
                print(f"[OK  ] {c['name']} http={st_o}")

    print(f"\n{'=' * 78}")
    print(f"总计 {len(cases)} 条：一致 {stats['ok']} / 状态码不同 {stats['status']} / "
          f"内容差异 {stats['diff']} / 信封不同 {stats['env']} / 错误 {stats['err']}")
    print("=" * 78)
    for c, why, a, b in diffs_detail:
        print(f"\n[{c['method']}] {c['name']}  ({why})")
        print(f"   path: {c['path'][:100]}")
        print(f"   原版: {str(a)[:220]}")
        print(f"   复刻: {str(b)[:220]}")

    return 0 if not diffs_detail else 1


if __name__ == "__main__":
    sys.exit(main())
