# 819 契约黄金基线（spa-golden-orig）

本目录是**框架层行为契约**（SPA 兜底 / 未知方法 / OPTIONS / 写方法 403-405-404 / MCP 401 / 白标 500 …）
的 819 例黄金样本。采集脚本：`tools/probe/probe_spa_contract.py <base> <out.json>`；
比对脚本：`tools/probe/diff_contract.py <base> --golden <file>`（或 `--files A B`）。

## 文件说明

| 文件 | 说明 |
|---|---|
| `spa-golden-orig.json` | **当前滚动基线**（= v4.3.7.1 **2026-12-17 活体重采**；含重新采集的 token/garbage 531 条；4 条原版运行时状态相关条目保留 12-07 规范态，见下）；门禁默认比对它 |
| `spa-golden-orig-v4371-20261217.json` | v4.3.7.1 **2026-12-17 活体重采**快照（与上一行同内容，留版本痕迹） |
| `spa-golden-orig-v4371-20261207.json` | v4.3.7.1 **2026-12-07 活体**快照（历史版本，12-17 之前滚动基线） |
| `spa-golden-orig-v4371-20261202.json` | v4.3.7.1 **健康态**快照（2026-12-02 采集，留版本痕迹；**已被 12-05 那次重建刷掉 34 条**） |
| `spa-golden-orig-v4371-damaged-20261202.json` | v4.3.7.1 **受损态**快照，**仅作证据留档，不要用于比对**（见下） |
| `spa-golden-orig-v4330-20261201.json` | v4.3.3.0 快照（历史版本） |
| `spa-golden-orig-20261114-mcp-enabled.json` | 2026-11-14 快照（历史版本） |
| `query_spec.json` | query 语义用例清单（`tools/probe/probe_query_semantics.py` 用） |
| `SHA256SUMS` | 上述快照的校验和 |

## ⚠ 2026-12-05 原版被重新部署 ⇒ 12-02 快照已过期（2026-12-07 刷新）

原版在 **2026-12-05** 被重新部署（新构建，**版本号仍是 v4.3.7.1**）。证据：

| 观测点 | 12-02 快照 | 12-07 活体 |
| --- | --- | --- |
| SPA 主包 | `assets/js/index-BKoGh5c-.js` | `assets/js/index-C3dCD8fH.js` |
| `GET /` 的 `last-modified` | `Sun, 29 Nov 2026 13:35:27 GMT` | `Sat, 05 Dec 2026 10:57:58 GMT` |

用活体原版重采 [anon] 子集（288 例）后与 12-02 快照比对 ⇒ **漂移 34 例**，已在
2026-12-07 刷新进滚动基线与 `spa-golden-orig-v4371-20261207.json`：

| 类别 | 条数 | 性质 |
| --- | --- | --- |
| `/api/` 域写方法的 **403 权限提示形态**（文案换模板 + 新增 `data.required`） | 20 | **原版代码行为变更** ⇒ 复刻端已同步对齐（`pkg/middleware/permission_deny.go`） |
| `/mcp`、`/mcp-subscriptions/**` ⇒ `404 MCP endpoint is disabled`（原为 401 需 AK.SK） | 14 | **原版运行态**（MCP 被运维关闭）⇒ 复刻端本就一致 |

⚠ **MCP 那 14 条是运行态开关**，不是原版代码变更 ⇒ 原版重新打开 MCP 后需再刷一次。

## ✅ 2026-12-17：token 531 已重采（原 admin 登录已可用）

原版 43（30895）admin 口令经续期后可登录（登录 200 + 取到 accessToken），对 43 原版与复刻（30893）
各用 `probe_spa_contract.py` 重采全量 819 例：**[anon] 288 + [token] 261 + [garbage] 270 = 531 条带凭据样例**。

| 对比 | 531 条带凭据样例结果 |
| --- | --- |
| 原版 12-17 新采 vs 12-07 旧基线 | **527 条一致**；仅 4 条 `/k8s-api/zzz/version [token]` 不同（原版自身运行时状态相关：500 有/无 NPE `message` 两形态，已记档于 `diff_contract.py` 的 `LIVE_VS_LIVE_EXEMPT_PATTERNS`） |
| 复刻 12-17 新采 vs 原版 12-17 新采 | 除上述 4 条状态相关项外全部一致（注：其间发现 43 复刻残留 `ConfigLogin.enableOidc=true` 导致 `login-start [anon/token]` 2 例 302 vs 原版 503，已 PUT 还原为 `false` 并复测 503 `oidc_not_configured` 一致）⇒ 复刻跑 `diff_contract.py --golden`：**TOTAL=819 REAL_MISMATCH=0（豁免 SPA×18 活数据×1）** |

刷新处置：滚动基线与 `spa-golden-orig-v4371-20261217.json` 已用 12-17 活体采集刷新（相对 12-07 仅 18 条 SPA HTML + 1 条 live 集群列表 + 上述 4 条状态相关；**4 条状态相关条目保留 12-07 规范态**以与复刻/门禁一致）。


## 口径补充：品牌名归一（2026-12-07）

`diff_contract.py` 的 body 归一新增：`Kuboard` / `KuBuddy` ⇒ `BRAND`。
依据仓内口径「**品牌名差异**（产品改名，预期不同）| 不改」（`docs/ISSUES.md`）。
只归一**首字母大写**的产品名；小写的 `kuboard`（apiGroup 域名 `cluster.kuboard.cn`、
`scopeType` 取值 `"kuboard"`）保持原样，以免把真实差异一起抹掉。

## ⚠ 受损态快照为什么存在（ISSUE-119）

`spa-golden-orig-v4371-damaged-20261202.json` 是 2026-12-02 03:24 采集的旧基线。
采集时原版实例的**内置 kuboard 作用域绑定已被探针的破坏性用例物理删除**，且权限缓存
尚未命中过期 ⇒ 原版 admin 在 kuboard 域返回 **403** ⇒ 该基线把「admin 被夺权」固化成了
「期望结果」（819 例里 623 例与健康态不同）。

根因与治理见 `docs/ISSUES.md` 的 ISSUE-119：

- 上游 `KuboardUserAuthorityCacheSupport.getCachedKuboardUserAuthority` 是
  `@Cacheable("KuboardUserAuthority")` ⇒ 缓存**整个权限对象**（TTL 30 分钟 / 容量 500），
  而 `ClusterService.deleteClusterById` 物理删除 `scope_cluster=''` 的绑定时**从不驱逐**该缓存；
- 复刻端已对齐该语义（`pkg/auth/authority.go` 缓存权限对象内容 ＋ 按用户精确驱逐）；
- `tools/diff.sh` 新增「复位内置角色绑定」步骤 ＋ `tools/probe/probe_admin_authorized.py`
  前置闸 ⇒ 采集/比对前两侧状态必然一致。

⇒ **采集金文件前必须先过授权自检**（`probe_admin_authorized.py`），否则会再次采到受损态。
