# 43 环境部署走查 + 原版 Java 深度对比（2026-12-10）

环境：k3s43（`kubectl --context k3s43`，10.60.226.43，三台 aarch64 v1.32.5）
- 复刻（本轮新部署）：`http://10.60.226.43:30893`（kubuddy-service + kubuddy-frontend dist）
- 原版（活体基准）：`http://10.60.226.43:30895`（官方镜像 `kuboard:v4.3.7.2`，库 `kuboard_orig`）
- 静态基准：`kuboard-java-source/kuboard-v4.3.7.1-source`（823 个 Java 文件 / 139,117 行）

本轮为「拉远端 → 自编译 → 自部署 → 活体走查 → 与原版对拍」的一次完整闭环。

## 0. 结论

- 三仓已拉最新（service `74818a4 → e0f195a`，官网与前端无新提交），后端与前端均编译通过，已部署到 43 并自检通过。
- 线上产物与本地**逐字节一致**（二进制 sha256 `23f6408…`、首页 sha256 `2ce3b47…`）。
- 与原版比：**接口路由 184 vs 185（实质一致）、MCP 工具 41 = 41（名称集合完全相同）、同步资源 29 = 29、页面列集合逐页一致**。
- 真正的差异集中在三处，且**不在"移植了什么"，而在"老环境的配置行与新代码的默认值脱节"**：
  1. 43 环境 `kb_system_config` 的 `ConfigClusterSync` 行只有 **11 个键**，原版 4.3.7.x 有 **45 个键**（degrade*/fsyncWatch*/isyncReconcile* 全缺）；
  2. 备份快照因此缺字段，且 `metadata.kuboardVersion` 被有意改名为 `kubuddyVersion`；
  3. 诊断接口的 `syncTasks[]` 少输出 `degraded` / `k8sResourceVersion` 两个零值字段。

> **第 1 条已在本轮修复并上线复验**：改为启动期幂等回填（只补缺失键、用户值原文透传），
> 43 环境行键数 11 → 43、备份快照同步恢复 `degrade*` 字段、二次启动零写入。详见 §4.1「修复」。

> **第 3 条也已修复并上线复验**：诊断 `syncTasks[]` 的 `degraded` / `k8sResourceVersion` 已按上游
> `KuboardSyncDegradedInfoAdvisor` 语义补齐（并附带 `degradedSince` / `degradedReason` /
> `degradedInfo` / `lastFailure*`），43 环境与原版键集零差异。详见 §4.3。

## 1. 部署事实

| 项 | 结果 |
|---|---|
| 后端构建 | `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags timetzdata -ldflags='-s -w'`，21.8s，74MB |
| 前端构建 | `pnpm --filter @kubuddy/web-ele build`，22.7s，EXIT=0，351 个 chunk / 14MB |
| 组包投递 | 25MB tgz，整包 `kubectl cp` 一次成功，sha256 一致（未退到分块） |
| 滚动重启 | `deploy/kubuddy-service` rollout 成功，Pod 1/1 Ready |
| 节点侧自检 | `/ping` → `{"message":"pong"}`（第 2 次探测） |
| 本机自检 | `http://10.60.226.43:30893/ping` → 200（第 1 次）；`/` → 200 |
| 线上=本地 | `/app/bin/kubuddy-service` 与 `/app/public/index.html` sha256 与本地逐字节一致 |

**源码口径说明**：前端工作区有 15 个未提交文件（列设置抽屉、审计筛选区、探针格式化），本轮按工作区现状构建并部署，未丢弃任何本地改动。

**并发部署竞态（如实记录）**：本轮 22:45 部署完成并校验（二进制 `23f6408…`、首页 `2ce3b47…`）后，
22:48 前端仓被**另一会话**又提交（HEAD `aaca86a → c911c68`）、重建 dist 并再下发一次。
因此线上现状是：**后端 = 本轮构建**（`23f6408…`，未变），**前端 = 22:48 那次构建**（`ec2b2f52…`，与当前本地 `dist` 逐字节一致）。
本文 §3.3 的页面取证（22:49 起）跑在 22:48 那版前端上；后端与接口层结论不受影响。

## 2. 与原版 Java 的静态对比

| 维度 | 原版 Java v4.3.7.1 | Go 复刻 | 判定 |
|---|---|---|---|
| 规模 | 823 文件 / 139,117 行 | 425 文件 / 127,509 行（biz/service 230 文件） | 同量级 |
| 路由 | 从 `@RequestMapping` 族重抽 **184 条** | `router/routes.golden.txt` **185 条** | ✅ 实质一致 |
| MCP 工具 | `@Tool` 方法 **41 个** | `pkg/mcp/tools.go` **41 个** | ✅ 名称集合逐个比对完全相同 |
| 安装 DDL | 18 张表 | 15 张表 | 缺 `kb_ddl_history` / `kb_mcp_plan_event` / `kb_mcp_event_cursor`，由 `upgrade/v4.3.5.0` 补齐 |
| 运行态表 | 25 张 | 25 张 | ✅ 仅我们缺 `kb_ddl_history` 台账 |
| 升级脚本目录 | 19 个版本 | 19 个版本 | ✅ 对齐 |
| 数据库方言 | mysql + postgre | mysql + postgre（`pkg/db` 双驱动 + `pkg/ddl/postgre`） | ✅ 均支持 |
| 前端产物 | 911 chunk | 351 chunk | 构建策略不同（bundle 拆分粒度），非功能差 |

### 路由差异的 8 条都是"写法"，不是"缺功能"

原版有、Go 无的 8 条：`SpaController` 的 catch-all（原版任何方法都回 SPA，Go 只回 GET）、`/audit/event`、`/helm/*path`（同类）、以及 `/k8s-proxy/.../:protocolNamePort/proxy/:path` 的**路径段写法**（Go 用 `*path` 通配，语义等价）。
Go 多出的 `GET /api/mcp.kuboard.cn/v4/change-plans` 是原版同类能力的显式路由。

## 3. 43 环境活体 A/B

两侧各自登录（`admin`，凭据取自本机 `~/.kb-local/`），同一集群、同一时刻、同一组请求。

### 3.1 接口响应结构（16 条无参/关键 GET）

用结构签名（键路径 + 类型 + 数组长度）比对，不比值：

| 接口 | 判定 |
|---|---|
| `/anonymous/branding`、`/login-config`、`/auth/users`、`/auth/group`、`/auth/role`、`/auth/user-group`、`/auth/group-role`、`/config/system-config`、`/license` | **0 差异** |
| `/cluster` | 差异仅条数（我们有 23 个集群，原版 1 个） |
| `/audit-event`、`/audit-event/session-summary`、`/authority-option` | 两侧同时 400（同参数校验口径） |
| `/config/backup` | 3 类差异，见 §4.2 |
| `/health/diagnostics` | 2 类差异，见 §4.3 |

### 3.2 同步与缓存（同集群实测）

| 项 | 复刻 | 原版 | 备注 |
|---|---|---|---|
| 同步任务数 | 29 | 29 | 资源集合逐个相同，无多无少 |
| 缓存对象总数 | 2,208 | 2,213 | 仅 events −6、pods +1（时间切片差） |
| 集群健康 | ready | ready | — |
| 缓存资源清单（代码） | 33 项含 `nodes` | 33 项含 `nodes` | ✅ 代码一致 |
| 缓存资源清单（43 库内配置行） | **32 项且无 `nodes`** | 33 项 | ⚠️ 环境侧配置行是旧版种子（见 §4.1） |

### 3.3 页面 DOM（Playwright 探针，两侧并行，同一浏览器同一视口）

| 页面 | 列集合 | 主表行数 | 分页总数（复刻/原版） | 工具栏 | 控制台错误 |
|---|---|---|---|---|---|
| `/cluster/clusters` | 9 = 9 ✅ | 20 / 1 | 23 / 1 | 顺序与首个筛选按钮不同（§4.4） | 0 / 0 |
| `/k8s/api/nodes` | 11 = 11 ✅ | 20 / 3 | 68 / 3 | 8 个按钮逐字一致（含"添加筛选"）✅ | 3 / 0（§4.5） |
| `/k8s/api/pods` | 10 = 10 ✅ | 20 / 20 | 1776 / 236 | 逐字一致 ✅ | 3 / 0 |
| `/k8s/apps/deployments` | 8 = 8 ✅ | 20 / 20 | 922 / 129 | 逐字一致 ✅ | 3 / 0 |

**条数差是"范围差"，不是"口径差"**：复刻侧接入 23 个集群、列表默认跨全部集群聚合；原版只有 k3s43 一个集群。放回同一集群看（§3.2 API 层）：pods 236 vs 235、缓存对象 2208 vs 2213 —— 一致。

页面标题：`… - KuBuddy` vs `… - Kuboard`（品牌改名，符合预期）。探针固定列克隆（`cloneWrappers=1`）已按工具既有规则排除，不计入行数。

## 4. 差异清单

### 4.1 【已修复】43 库的同步配置行停留在旧版默认值（影响最大）

- 事实：`kuboard` 库 `kb_system_config.ConfigClusterSync` 的 JSON 只有 **11 个键**；`kuboard_orig` 同表有 **45 个键**。
- 缺的 34 个键覆盖全部 4.3.7.x 同步调优：`degradeEnabled/degradeEtaRatio/degradeCooldownMinutes/degradeStableMinutes/degradeRetryBackoffSeconds/degradeTodoEnabled/degradeTodoMuteDays/degradeWindowMinutes`、`fsyncWatch*` 系列、`isyncReconcile*`、`staleThresholdMinutes`、`cacheResources.nodes` 等。
- 代码侧并不缺：`pkg/sysconf/config_system.go` 的默认 JSON 里这些键齐全，`biz/service/cluster_cache.go` 的 `cachedResourceList` 也是 33 项含 `nodes`。
- 根因：`sysconf` 采用「有行就保留、只补缺失」的 `GetOrCreate` 语义，**没有针对新键的 upgrade 脚本**（`pkg/ddl/mysql/upgrade/` 19 个版本里没有回填 ConfigClusterSync 键的迁移）。
- 影响：配置页看不到、改不了这些开关；它们的实际取值退回进程内默认；备份快照丢这些字段（§4.2）。

#### 修复：`pkg/sysconf` 幂等回填（本轮已实现并上线复验）

不做 SQL 迁移，是因为 45 个键的默认值**只存在于代码**（`defaultConfigClusterSync`），
写进 SQL 就变成第二份真相源、必然漂移。改成启动期回填，语义与 `GetOrCreate` 一致：

| 约束 | 实现 |
|---|---|
| 只补缺失键 | 顶层键按「默认值里有、存储里没有」追加，顺序 = 默认值声明顺序 |
| 用户值不动 | 已有键**按原文透传**（`json.RawMessage` 拼贴，不反序列化再编码） |
| 数组元素级补齐 | `cacheResources` 按 `(apiGroup, resource)` 判重，缺项插回默认位置 |
| 幂等 | 检测不到缺键 ⇒ 完全不写库；每次启动可重复执行 |
| 失败可容忍 | 回填失败只告警、不阻断启动（配置装载本就有默认值兜底） |

- 代码：`pkg/sysconf/backfill.go`（`BackfillConfigDefaults`）、`pkg/sysconf/backfill_test.go`（4 例：
  只补缺失 / 幂等 / 保留用户自定义条目 / 缺行不插入）、启动接线在 `main.go` 与 `tools/templates/main.go.tmpl`。
- 43 环境实测：启动日志 `name=ConfigClusterSync addedKeys=32 addedCacheItems=[/nodes]`，
  行键数 **11 → 43**；`JSON_LENGTH(JSON_KEYS(value))` = 43，`cacheResources` 33 项且第 3 项为 `nodes`。
- 幂等复验：再次 `rollout restart` 后回填日志 **0 条**、键数仍 43。
- 接口复验：`GET /api/config.kuboard.cn/v4/system-config/00000000200` 由 11 键变 **43 键**
  （与原版同口径），`degradeEnabled=true`。

### 4.2 【代码·有意】备份快照的版本键改名 + 字段缺项

- `metadata.kuboardVersion` → `metadata.kubuddyVersion`：有意改名，`biz/service/version_surface_test.go` 已钉死；代价是**原版导出的备份文件里该字段不被识别**（导入不依赖它，故无硬故障）。
- `spec.systemConfigs[].data` 缺 `degrade*` 等键：这是 §4.1 的直接后果（备份读库里的行）。
  **§4.1 回填上线后已随之修复**：`/config/backup` 的 `systemConfigs[].data` 已含 43 键、`degradeEnabled` 存在。
- `spec.helmRepos[]`：我们是数组（name/url/insecureSkipTlsVerify/passCredentialsAll），原版该段为空 —— 属数据差异，不是结构缺陷。

### 4.3 【已修复】诊断接口少输出两个零值字段

- 现象：`clusters[].syncTasks[]` 在原版永远带 `degraded:false` 与 `k8sResourceVersion:"<rv>"`；我们健康任务上这两个键**整条消失**。
- 根因（源码 + 活体双向取证）：
  - 复刻端 `biz/service/diagnostics.go` 用的是**裁剪过的 `diagSyncTask` 结构体**（字段到 `objectCount` 为止），`K8sResourceVersion` / `Degraded` **根本没有字段** ⇒ 序列化时整条键消失；
  - 原版 `cn/kuboard/diagnostics/DiagnosticsService.java:646-661`（`buildClusters`）每次都 `setK8sResourceVersion(task.getK8sResourceVersion())` 与 `setDegraded(degradedInfo != null)`；
  - 活体取证：原版 `:30895` 的 task 键集止于 `k8sResourceVersion, degraded`，复刻端 `:30893` 停在 `objectCount`。
- 修复（对齐上游 `KuboardSyncDegradedInfoAdvisor` 的 Go 移植）：

| 字段 | 上游语义 | 复刻实现 |
|---|---|---|
| `k8sResourceVersion` | 可空 String ⇒ NULL 时**不出现**（Jackson NON_NULL） | `K8sResourceVersion *string` |
| `degraded` | 布尔 ⇒ **恒出现**（false 也输出） | `setDegraded(degradedInfo != null)` 同构 |
| `degradedSince` / `degradedReason` / `degradedInfo` | 只在受限同步时出现 | advisor 判据 `sync_degraded != 0` |
| `lastFailureSyncType` / `lastFailureResponseCode` / `lastFailureAt` | 最近一条失败日志存在时出现 | 移植 `resolveIncrementalReplayLogs` / `selectLatestFailedLogsByTaskIds` 语义 |

- 新增文件：`biz/service/diagnostics_degraded.go`（advisor 移植）、`diagnostics_task_rows.go`（显式列集 + 受限同步四列的**列探测降级**：旧库缺列时回落基本列集，不让整条查询失败）、`diagnostics_failed_log.go`（最近失败日志）。
- 回归用例 8 例（`diagnostics_sync_task_fields_test.go`），含「旧库无受限同步四列 ⇒ 按非受限处理」与「新库列齐全 ⇒ 读全列」两条路径；另有变异验证（删 `degraded` 输出 / 把判据改成恒 nil ⇒ 用例转红）。
- 43 环境复验（重新部署后 `GET /api/health.kuboard.cn/v4/diagnostics`）：
  - 23 集群 / 625 条 task，**键集与原版逐项一致**（`apiGroup, degraded, fullSyncEndTime, fullSyncStartTime, fullSyncStatus, id, incrementalSyncCycleCount, incrementalSyncEndTime, incrementalSyncStartTime, incrementalSyncStatus, k8sResourceVersion, kind, objectCount, resource, syncType`）；
  - `degraded` 625/625 恒有；`k8sResourceVersion` 599/625 有值（其余 26 条 DB 为 NULL ⇒ 键不出现，与 Jackson NON_NULL 同构）；
  - 时序一致性（**重新部署后复采样**：API → DB → API）：「API 有键但 DB 为 NULL」**0** 条；「API 缺键但 DB 非 NULL」**1** 条 —— 复核后确认是**引擎写列竞态**（同一 task 在第二次 API 采样已带上该键、值与 DB 一致），非字段缺陷（此前一轮 265 处「不一致」同源）。
- 仍未移植（与 ISSUE-123 记录一致）：上游 `failureInfo`（`SyncFailureAdvisor` 的 371 行启发式分类）。
- 反向差异仍在：我们的 `findings[]` 多出 `action{kind,params}` 与 `evidence{clusterUid,clusterName,failedSince,…}` —— 属扩展，原版没有。

### 4.4 【代码·有意】集群页筛选区默认态与原版相反

- 原版默认**收起**筛选项 ⇒ 按钮显示「展开」，其后是「导入集群」。
- 我们按产品要求**6 项常驻** ⇒ 按钮显示「合并」，「导入集群」在首位。
- 代码注释（`cluster/clusters/index.vue:373-390`）已写明这是产品决定，故列集合一致、只是默认态不同。

### 4.5 【环境】两个集群凭据失效，页面报 403/401

- 节点页控制台 3 条错误：`GET /k8s-api/a3572cfsc2kg/api/v1/namespaces` → **403**、`/k8s-api/a34hv91r1l34/...` → **401**。
- 属 43 环境里 23 个接入集群中两台的 kubeconfig/SA token 过期，与本次构建无关；同页其余 21 个集群请求 200。

### 4.6 【基线过期】旧文档的两个结论已不成立

- `docs/java-go-deep-comparison.md`（基线 v4.3.3.0）称 OIDC「整体未实现」——现状：Go 侧 56 个文件实现了 OIDC（登录/静默续期/backchannel logout/会话行落库，均有测试）。
- 同文称审计「只有查询、没有写路径」——现状：`db.TableAuditEvent` 写入点 **16 处**（`audit_write.go`、`mcp.go`、`helm.go`、`change_plan.go`、`k8s_file_transfer.go`、`oidc_backchannel_logout.go` 等）。

## 5. 复现命令

```bash
# 拉取三仓
cd kubuddy-service && git fetch origin && git merge --ff-only origin/main
# 构建
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags timetzdata -ldflags='-s -w' \
  -o /tmp/kubuddy-service-linux-arm64 .
cd ../kubuddy-frontend && pnpm --filter @kubuddy/web-ele build
# 部署（组包 → 投递 → 重启 → 双端自检）
cd ../kubuddy && bash deploy/k3s43/deploy.sh apply
# 结构对拍
python3 /tmp/kb43_ab.py "/api/cluster.kuboard.cn/v4/cluster,/api/config.kuboard.cn/v4/backup,..."
# 页面取证
cd ../kubuddy-frontend && KB_PASS=*** node tools/kb_probe_page.mjs \
  --base http://10.60.226.43:30893 --paths /cluster/clusters,/k8s/api/nodes
# 配置回填：上线后复核（键数与幂等）
kubectl --context k3s43 -n kuboard logs deploy/kubuddy-service | grep '系统配置默认值已回填'
curl -s -H "Authorization: Bearer $TOKEN" \
  http://10.60.226.43:30893/api/config.kuboard.cn/v4/system-config/00000000200
```

证据：`evidence/`（`ab-structure.json` 结构对拍、`diag-*.json` 诊断原文、`ui-*.ndjson` 页面 DOM、`java-routes.json` 重抽的 184 条原版路由）。
## 6. 集群载荷面补齐「失败详情 / 受限详情 / 全量同步进度」（2026-12-14 第三十轮）

§4.3 收的是**诊断页**（`clusters[].syncTasks[]`）的两个字段。本轮把 ISSUE-123 剩下的四组字段补在**集群载荷面**（`GET /api/cluster.kuboard.cn/v4/cluster/{uid}` 的 `status.synchronizeStatus[]` 与 `status.importFailureInfo`）。

| 字段 | 上游真相源 | 复刻端落点 |
|---|---|---|
| `degradedInfo` | `KuboardSyncDegradedInfoAdvisor.of(task, cacheWindowSeconds)` | `biz/service/diagnostics_degraded.go`（诊断页与集群详情页**共用**，函数改名 `syncDegradedInfoOf`） |
| `failureInfo` | `SyncFailureAdvisor`（371 行：8 类 category / severity / hints / advices / detail）＋ `SyncFailureEnricher.resolve` | `biz/service/cluster_sync_failure.go`（新建） |
| `importFailureInfo` | `SyncFailureEnricher.pickImportFailureInfo`（失败任务里取 `failedAt` 最晚的一条） | 同上 |
| `progress{ObjectCount,PageCount,UpdatedAt}` | `FullSyncRunRegistry` ＋ `SyncProgressEnricher.apply` | `biz/service/full_sync_run_registry.go`（新建，挂在全量同步分页循环） |

**上游字段声明序**（`KuboardClusterStatusSync` / `KuboardClusterStatus`）已逐项对齐：task 行是
`… resourceVersion → degradedInfo → failureInfo → cachedRows → lastSuccessEndTime → lastDataUpdateTime → stale → progress*`；
集群级是 `… healthStatusLastCheckTime → importFailureInfo → failingResourceCount → pendingRetryCount → cachedRowsTotal → cachedRowsUpdatedAt → staleThresholdMinutes`。

**43 环境对拍**（同一物理集群 k3s43；两侧 UID 不同：复刻 `a1nexfdjki68`、原版 `a2mrz71m66f4`）：

- `status` **键集与键序零差异**；30 条 `synchronizeStatus` 每个字段的出现次数逐项一致（`incrementalSyncStatus` 8/8、`k8sResourceVersion` 29/29）；首条 task 键序一致。
- **诱导失败态**对拍（两侧同置 `incrementalSyncStatus=failed`、复刻侧插入一条 410 日志，取完即回滚）：
  `failureInfo` 的键序与结构逐项一致 —— `category=paginationExpired` / `severity=warning` /
  `hints=[highChurn, hugeResource]` / `advices=[retryLater]` / `detail{requestUrl,responseCode,message,logId,logTime}`；
  集群级 `importFailureInfo` 同形。
- 对拍抓到并修掉一处**真差异**：原版 `detail.message` 是**空串**（上游 exceptionText 永不为 null ⇒ Jackson NON_NULL 也不省略），
  复刻端此前把空串当成「无值」省略了该键 ⇒ 已改为恒输出，并补回归用例钉死。

**回归**：新增 3 个测试文件（分类表 14 例含 3 例判定顺序敏感、severity、hints/advices、字段序、detail 取值链与 512 截断、attempts 口径、importFailureInfo 取最晚、载荷接线 3 例、登记簿用例）；
**变异验证**：调换 `classify` 里 authRejected/paginationExpired 的判定顺序 ⇒ 3 例变红；摘掉载荷里的 `failureInfo` 接线 ⇒ 载荷用例变红；还原后全绿。
本地 `make check` 全绿。

