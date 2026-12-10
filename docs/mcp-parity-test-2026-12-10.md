# MCP 能力对比测试报告（kubuddy vs 原版 Kuboard）

日期：2026-12-10
被测版本：kubuddy-service 当前工作区（本地构建，端口 19090）
参照对象：集群内原版 Kuboard `kb-orig`（v4 系列，NodePort 30895），临时开启其 MCP 端点做同口径对照
真实集群：k3s43（kubectl context k3s43，server https://10.60.226.43:6443）

## 一、结论

1. **能用**：kubuddy 的 MCP 端点完整实现 Streamable HTTP（initialize / notifications/initialized / tools/list / tools/call）、API Key（Bearer <key>.<secret>）鉴权、MCP 开关（关闭时 404 + `MCP endpoint is disabled`）、强制审批门禁与变更计划审批链路，真实集群上只读工具全部跑通。
2. **能力齐全**：对外声明 41 个工具 = 线上文档《工具清单》的 41 个；在线抓包与原版逐字节一致（名称、description、inputSchema 全等）。
3. **写路径有缺陷**：10 个写工具中至少 5 个存在可复现问题，其中 `apply_k8s` 的**新建资源**能力完全不可用（连 dry-run 都进不了计划），`patch_k8s` / `scale_workload` / `restart_workload` / `drain_node` 因 PATCH 内容类型错误一律 415。同样是这些调用，原版全部成功。

## 二、测试方法

- 本地编译 `kubuddy-service`，指向 e2e MySQL（kb-e2e-mysql:13307），通过 admin 管理 API 打开 `ConfigMcp.enabled`，签发访问密钥后打 `/mcp`。
- 通过 `POST /api/cluster.kuboard.cn/v4/cluster`（importType=token）导入真实 k3s 集群，等 importStatus=success 后跑工具。
- 同一套 MCP 调用（同一份 arguments）分别打到 kubuddy 与原版，逐项比对 success/summary 与集群侧实际结果（kubectl 核对）。
- 测完恢复现场：原版 `ConfigMcp` 恢复 enabled=false / requireApprovalForAgentWrites=true，删除临时密钥，重启 `kb-orig`；删除测试 ConfigMap；本地删除临时访问密钥、导入的集群与测试计划；停止本地进程。

## 三、工具清单对比

| 维度 | 原版 Kuboard | kubuddy |
| --- | --- | --- |
| 声明工具数 | 41（文档口径） | 41（pkg/mcp/tools.go） |
| tools/list（强制审批开） | 31（21 只读 + 10 计划） | 31，名称/描述/schema 逐字节一致 |
| tools/list（强制审批关） | 31（21 只读 + 10 写） | 31，名称/描述/schema 逐字节一致 |
| serverInfo | kuboard-mcp-server / 1.0.0 | kubuddy / 1.0.0（品牌面刻意不同，见第七节） |

## 四、行为对比（同一调用）

| 工具调用 | 原版 | kubuddy | 判定 |
| --- | --- | --- | --- |
| list_clusters / list_namespaces / list_workloads / list_k8s / get_k8s / list_events / list_endpoints / get_node_metrics / check_permission | 成功 | 成功 | 一致 |
| prometheus_query | 成功（自动发现 prometheus-operated） | 成功（477 series） | 一致 |
| exec_pod（字符串命令，只读白名单） | 通过白名单校验 | 成功（stdout 正常） | 一致 |
| apply_k8s 更新已存在对象 | 成功 | 成功 | 一致 |
| **apply_k8s 新建对象** | **成功** | **失败：404 configmaps not found** | **缺陷** |
| **apply_k8s 新建 + dryRun** | **成功** | **失败：404** | **缺陷** |
| **scale_workload（dryRun）** | **成功** | **失败：415 Unsupported Media Type** | **缺陷** |
| **restart_workload（dryRun）** | **成功** | **失败：415** | **缺陷** |
| **drain_node（dryRun）** | **成功（83 pods dry-run）** | **失败：415** | **缺陷** |
| **rollback_workload 省略 revisionToRollback** | **成功（回滚到上一版本）** | **失败：PARAM_INVALID ... got -1** | **缺陷** |
| **evict_pod（按 schema 传 podName）** | 进入 apiserver（404 因 pod 不存在） | **失败：invalid argument: name is required** | **缺陷** |
| patch_k8s | 该集群对测试用户 Forbidden，未能到达 apiserver | 失败：415 | 缺陷（内容类型） |
| delete_k8s（dryRun） | 该集群对测试用户 Forbidden | 成功 | 鉴权口径差异，非缺陷 |
| 变更计划：create → append → finalize → UI 可见 → approve → token → apply | 支持 | 成功（无 taskId 的计划，ConfigMap 落盘校验通过） | 一致 |
| apply_plan_after_approval（plan 带 taskId，传同一 taskId） | 支持 | **恒报 taskId does not match**（同参数改用 apply_plan 成功） | **缺陷** |

## 五、缺陷定位

1. **apply_k8s 无法新建资源**（P0）`biz/service/mcp_tools_write.go:100-106`
   存在性探测 GET 打的是**集合路径**（`.../configmaps`，不带 name），集合 GET 恒 200 ⇒ 永远走 PUT 分支；对不存在的对象 PUT 返回 404。应改为按名 GET，或 404 时走 POST。影响：所有“创建新资源”的场景，且 append_step_to_plan 的内部 dry-run 同样失败 ⇒ 无法进入审批计划。

2. **PATCH 系列工具 415**（P0）`biz/service/mcp_tools.go:220`
   `mcpDo` 对所有请求固定 `Content-Type: application/json`。K8s 要求 PATCH 用 `application/json-patch+json` / `application/merge-patch+json` / `application/strategic-merge-patch+json`。受影响：`patch_k8s`（:182）、`scale_workload`（:577）、`restart_workload`、`drain_node`。注：`biz/service/cd.go:766` 已有正确写法（strategic-merge-patch+json）可参照。

3. **rollback_workload 省略 revision 被拒**（P1）`biz/service/mcp_tools_write.go:609,625`
   `mcpArgInt(..., -1)` + `revision < 0 ⇒ PARAM_INVALID`。schema 中 `revisionToRollback` 非必填，原版省略时回滚到上一 revision。

4. **evict_pod 参数名不一致**（P1）`biz/service/mcp_tools_write.go:482`
   handler 读 `name`，而 schema（与原版一致）声明 `podName` 为必填 ⇒ 合法调用永远失败。

5. **apply_plan_after_approval 任务亲和性恒失败**（P1）`biz/service/mcp_tools_plan_events.go:978-1001` + `plan_task_affinity.go:107-120`
   plan 带 client_task_id 时，传相同 taskId 仍报 taskId mismatch；同参数改走 `apply_plan`（带 approvalToken + taskId）成功 ⇒ 该工具内 taskId 未被正确读取/传递。

6. **前端缺少 MCP 配置入口**（P2）
   `systemconfigs/index.vue` 只有通用字段编辑器（ConfigMcp 显示为 “MCP Server” 页签），`profile` 的访问密钥页没有原版“复制 MCP 配置”对话框 ⇒ 用户需自行拼 `mcp` 配置片段。

7. **种子配置行偏旧**（P2）
   e2e 库里 `ConfigMcp` 只有 8 个键，缺 `autoContinueAfterApproval`、`planBatchWait*`、`planEvent*`、`planTaskAffinityEnabled`、`podExec`（原版行有）。`pkg/sysconf/config_mcp.go` 结构体已具备这些字段并带 default tag，属数据快照未更新，不是结构体缺失。

## 六、未覆盖项

- `delete_k8s_collection`、`force` 驱逐、PDB 场景下的 `drain_node` 实跑。
- `prometheus_query_range` / `prometheus_label_values` / `prometheus_buildinfo` 的边界（限流、复杂查询策略）。
- 限流（rateLimitPerUser）、CORS、资源订阅与 SSE 断线续传。
- 多用户 RBAC 交叉验证（本次以 admin 为主体，原版侧部分写操作因其 RBAC 判定 Forbidden，未能形成对照）。

## 七、修复与复测（同日）

已修复缺陷 1、2（其余 3 处未改，保持原样）：

| 文件 | 改动 |
| --- | --- |
| `biz/service/mcp_tools.go` | 新增补丁内容类型常量与 `mcpDoPatch`；`mcpDo` 改为委托 `mcpDoWithContentType`（默认 application/json 不变） |
| `biz/service/mcp_tools_write.go` | `apply_k8s` 存在性探测改为按名 GET 单个对象（200 ⇒ PUT，否则 POST）；`patch_k8s`（JSON Patch）/ `scale_workload` / `restart_workload` / `rollback_workload` / `drain_node`（cordon）改走 `mcpDoPatch` 并带正确补丁类型 |

复测（同一套调用，真实 k3s 集群，修复后二进制）：

| 用例 | 修复前 | 修复后 | 集群侧核对 |
| --- | --- | --- | --- |
| apply_k8s 新建对象 | 404 | **成功** | ConfigMap 已创建 |
| apply_k8s 新建 + dryRun | 404 | **成功** | 对象未被创建（dryRun 生效） |
| apply_k8s 更新已有对象 | 成功 | 成功 | data.patched=yes |
| patch_k8s | 415 | **成功** | 补丁已写入 |
| scale_workload dryRun | 415 | **成功** | replicas 未变 |
| restart_workload dryRun | 415 | **成功** | 未产生新 revision |
| drain_node dryRun | 415 | **成功**（83 pods dry-run） | 节点未被 cordon |
| 审批流创建：create→append→finalize→approve→apply | append 被拒（dry-run 404） | **全链路通过** | ConfigMap 已创建，planStatus=APPLIED |
| 只读工具（cluster/ns/workloads/k8s/events/check_permission/node metrics/exec_pod） | 通 | 通 | — |
| tools/list（审批开/关） | 31/31 | 31/31 | 未受影响 |
| 审批门禁（审批开时直接写） | 拦截 | 拦截 | 未受影响 |
| rollback_workload 省略 revision | PARAM_INVALID | PARAM_INVALID（未改） | — |
| evict_pod 按 schema 传 podName | name is required | 同（未改） | — |

另：`serverInfo.name` 已按品牌口径改为 `kubuddy`（`biz/service/mcp.go:33`，实测 initialize 返回 `{"name":"kubuddy","version":"1.0.0"}`）。该字段仅供客户端展示，不参与协议判定。

补充观察：集群刚导入、命名空间同步数据尚未落库时，`list_namespaces` 会返回 `cluster <id> not found`（其实现从 `kb_cluster_sync_data` 取 namespaces，缺失则回落 pods 推导，再空即报“集群不存在”）。同步完成后 40 个命名空间正常返回；这是同步预热期的报错措辞问题，与本次改动无关。

## 八、第二轮修复：剩余缺陷（同日 15:30–16:05）

| # | 缺陷 | 修复 |
| --- | --- | --- |
| 3 | `rollback_workload` 省略 `revisionToRollback` 直接 PARAM_INVALID | 省略时解析「上一版本」：读 Deployment 当前 revision 注释，取历史 RS 里小于它的最大 revision |
| 3b | **更深一层**：RS 名是 `<deploy>-<podTemplateHash>`，原实现按 `<name>-<n>` 猜名 ⇒ 真实集群上即使显式传 revision 也必然 "revision N not found" | 新增 `mcpReplicaSetByRevision`，按 `deployment.kubernetes.io/revision` 注释定位 RS |
| 3c | 回滚输出与原版不一致（summary 语序、dangerLevel=HIGH、data 字段） | 对齐为 `rolled back deployment <ns>/<name> to revision N` + LOW + `{kind,name,namespace,rollbackRevision,newGeneration}` |
| 4 | `evict_pod` 读 `name` 而 schema 声明 `podName` | 优先 `podName`，兼容旧 `name` |
| 5 | `apply_plan_after_approval` 对带 taskId 的计划恒报 task-mismatch | 根因：内层复用 `apply_plan` 时未透传 taskId（外层已校验通过，错误由内层抛出）⇒ 补传 |
| 6 | **新发现**：`get_workload_history` 恒返回 0 条 —— 它从 `kb_cluster_sync_data` 取 replicasets，而集群同步清单里**没有** replicasets | 改为直查 apiserver，并按原版实测契约输出：`data{kind,name,history[{revision,replicas,image,createdAt}]}`（倒序、createdAt 为 epoch 秒一位小数）、summary `Found N revisions for <kind> <ns>/<name>`、不存在时 `<kind> <ns>/<name> not found` |
| 7 | **新发现**：`TestPermissionDeniedNoUsername` 断言两次渲染的完整 403 体，含毫秒 `timestamp` ⇒ 随机红 | 比较前归一化 timestamp；`-count=30` 稳定通过 |

复测（真实 k3s，一次性命名空间 `kb-mcp-verify`，服务用**当前工作区**源码重建）：

| 用例 | 结果 |
| --- | --- |
| `get_workload_history` | 通过：`Found 2 revisions for deployment kb-mcp-verify/d1`，history 倒序、镜像/时间正确（与原版同场景逐字段一致） |
| `rollback_workload` 省略 revision | 通过：回滚到上一版本，summary/data 与原版同形 |
| `rollback_workload` 指定 revision | 通过：镜像回到目标版本（`nginx:1.25`） |
| `rollback_workload` 指定不存在 revision | `rollback failed: revision 99 not found`（合理报错） |
| `evict_pod`（按 schema 传 podName） | 通过：`pod kuboard/kb-chartrepo evicted (apiVersion policy/v1) (dryRun)` |
| 带 taskId 的审批执行：create→append→finalize→approve→apply_after_approval | 通过：planStatus=APPLIED，ConfigMap 落盘 |
| 第一轮修复回归（create / patch / scale dryRun / drain dryRun / 只读工具 / 门禁） | 全部仍通过 |

单元测试：`go build ./...` 与 `go vet` 通过；`go test ./biz/... ./pkg/...` 除下述两项外全绿。

### 施工并发提示（重要）

本轮修复期间，工作区被**另一个进程/会话**并发修改（`swagger.go`、`swagger_test.go`、`router.go`、`idl/embed.go`、以及 `mcp_tools_write.go` 的 evict/dryRun 相关实现，文件在 15:58 后仍有写入）。当前两个用例因此变红，**与本次修复无关**：

- `TestMcpEvictApiVersionFromGate`：期望 eviction body 仅 `{apiVersion,kind}`，现实现附加了 `metadata{name,namespace}`（可能还有 deleteOptions）。
- `TestMcpEvictApiVersionDryRunProbesGate`：期望 dryRun 不发请求，现实现会发一把带 `?dryRun=All` 的探测请求。

HEAD 版本的 `mcpEvictPodOn` 是 4 参数旧签名，说明这两处属于工作区**在途未提交改动**，需与其作者确认后再决定是改实现还是改断言。

## 九、前端：补齐「复制 MCP 配置」（缺陷 6，已修复）

原版访问密钥页有「复制 MCP 配置」对话框；本仓此前只能用 `Kb-Access-Key` 手拼片段。现补上：

| 改动 | 位置 |
| --- | --- |
| 新增配置生成纯函数（opencode / Claude Code·Desktop / Cursor / VS Code 四套形态，统一 `Authorization: Bearer <编号>.<密钥>`） | `apps/web-ele/src/views/profile/components/mcp-config.ts` |
| 访问密钥「查看」对话框新增「MCP 配置」区：客户端下拉 + 生成的 JSON + 一键复制 + 使用提示（先开总开关、写操作需审批） | `KeySecretShowDialog.vue` |
| 「系统配置 → MCP Server」页签顶部提示 MCP 端点、默认关闭、审批口径、去哪复制 | `views/config/systemconfigs/index.vue` |
| 单元测试：四种客户端形态、全部预设可解析、非法客户端返回空串 | `mcp-config.test.ts`（6 条） |

验证分三层：

1. `vitest run` 6/6 通过；`vue-tsc --noEmit` 通过；`eslint` / `oxlint` 无告警。
2. 内置浏览器实测（起后端 19090 + 前端 dev 5173，admin 登录；mcode-browser 需 Chrome，本机未装，改用应用内 Browser）：
   - 「个人设置 → 访问密钥 → 查看密钥」对话框新增「MCP 配置」区正常渲染：客户端下拉 + JSON + 「复制 MCP 配置」+ 使用提示；
   - 生成片段正确：`url = http://localhost:5173/mcp`，`Authorization: Bearer <编号>.<明文密钥>`；
   - 切到 VS Code 后结构变为 `{ servers: { kubuddy: { type: "http", … } } }`；
   - 点击「复制 MCP 配置」后按钮变为「已复制」；
   - 「系统配置 → MCP Server」顶部提示显示 `端点：http://localhost:5173/mcp`、默认关闭与审批口径，下方通用字段编辑器列出 `enabled / toolsWhiteList / … / prometheus`。
3. 造数提醒：查看对话框对 `spec.secret` 做一次 `atob`（后端输出时已 base64 一次）。用 SQL 造测试密钥时必须写**明文**，写 base64 会被二次编码，看起来像"密钥没解码"。

验证后清理：测试访问密钥删除、前后端进程停止。

未另做「专属设置页表单」：现有 `ConfigFieldEditor` 已按字段类型渲染 ConfigMcp 的全部键（含 `prometheus` / `podExec` 子对象），再手写一份专属表单只会与其漂移；本次只补端点提示与复制入口。

缺陷 7（种子配置行偏旧）不是代码缺陷：`pkg/ddl` 里没有 ConfigMcp 种子行，e2e 库那行是从原版库同步来的旧快照；`pkg/sysconf/config_mcp.go` 结构体字段齐全并带 default tag，缺键时按默认值生效。




## 七、第三轮修复（2026-12-10 后半场，判据 = kuboard-v4.3.7.1-source）

上一节「施工并发提示」点名的两个红用例，本轮按**原版语义**收敛 —— 改的是断言，不是实现：
eviction body 必须带 `metadata{name,namespace}`，dryRun 必须真发一次 `?dryRun=All`。

| 工具 | 改前（工作区） | 改后（对齐 Java 原版） |
| --- | --- | --- |
| `apply_k8s` | 只校验 namespace；create/update 只判 update；路径写死 `/v1` | 多文档拒绝、metadata 服务端字段拒绝、apiGroup/resource/namespace 三处一致性（`apply_param_yaml_mismatch`）、namespaced 必填 ns、create→update 两次授权、路径按 YAML apiVersion；`data` 改 `action/applied/metadata` |
| `patch_k8s` | 只判 `op`/`path` 存在 | 补 RFC 6902 op 白名单（add/remove/replace/move/copy/test），422 走 dryRunUnsupported |
| `delete_k8s` | 404 仍报 `deleted` | 404 = 幂等成功 `not found (already deleted)` + `data.alreadyDeleted` |
| `delete_k8s_collection` | 请求体为空，propagationPolicy 只是文案 | 发 `DeleteOptions`（含 propagationPolicy / dryRun），补 labelSelector / fieldSelector 透传 |
| `drain_node` | cordon 用 strategic；dryRun 本地假计数；force/grace 丢 | cordon 改 merge-patch；驱逐真打 dryRun；force/grace 逐 Pod 透传 |
| `evict_pod` | body 只有 `{apiVersion,kind}`；dryRun 不发请求 | body 补 `metadata` + `deleteOptions`（force ⇒ Orphan、gracePeriodSeconds）；dryRun 真打 |
| `scale_workload` | PATCH 工作负载本体（非 `/scale`），strategic | PATCH `/scale` 子资源 + merge-patch，data 取响应 `spec.replicas` / `status.observedGeneration` |
| `restart_workload` | 注解键 `kubectl.kuboard.cn/restartedAt`，仅 deployment/statefulset | 改 `kubectl.kubernetes.io/restartedAt`（与 cd.go 同键），补 daemonset，summary/data/danger 对齐 |
| `rollback_workload` | 自定义错误文案 | `NOT_FOUND:` / `NO_REVISION_HISTORY:` 前缀与判据对齐（显式 revision 不存在、等于当前版本、仅一个版本三种分支） |

**新增判据**：`biz/service/mcp_write_parity_test.go`（5 类本地拒绝、新建走 POST、集合删除的
DeleteOptions/selector、scale 的 `/scale` + Content-Type）；`mcp_evict_apiversion_test.go` 按新语义重写。
`go build ./...` / `go vet` / `go test ./biz/service/ ./pkg/...` 全绿。

**仍未闭环**：未连真实 k3s 复跑本轮改动（上一轮的真集群验证针对的是 create/patch/scale dryRun/drain；
本轮新增的 `/scale` merge-patch、eviction `deleteOptions`、集合删除 DeleteOptions 只有单测形态证据）。
本报告早前列的两项 P2 已收口：

- **前端「复制 MCP 配置」对话框**：已在 `kubuddy-frontend` 补齐（`f73ba88`）—— 工具栏入口 +
  14 个 Agent（分 5 组）的模板，与上游 `index-B45zRMUi.js` 的清单逐条对齐；密钥按需拉取并
  Base64 解码、端点取 `window.location.origin + /mcp`；本地起前后端点验通过（弹窗渲染、
  Agent 切换、复制提示）。
- **e2e 库 `ConfigMcp` 种子行缺键**：**判定无需修改**。`pkg/sysconf/load.go` 的
  `decodeSystemConfig` 是「先 `FillDefaults`（default tag）→ `preseed` → 再 unmarshal 行值」，
  缺键必然保留默认值 ⇒ 这行只是库里的文本不完整，运行时行为与完整行一致。

## 八、活体验证（2026-12-10 16:2x，真实 k3s43）

环境：独立库 `kb_mcp_live`（`kb-e2e-mysql`:13307，**不碰**既有 e2e 库）、本地服务 19090、
`ConfigMcp.enabled=true` 且 `requireApprovalForAgentWrites=false`（写工具直接可见，共 31 个）、
集群登记 `k3s43-live`（token 导入）、密钥 `kbverifyak01`、一次性命名空间 `kb-mcp-verify`。

| 用例 | 结果（集群侧复核） |
| --- | --- |
| `apply_k8s` 新建 ConfigMap | `created`，`kubectl get cm live-cm` 可见 —— **P0 修复生效**（修复前恒 404） |
| `apply_k8s` 新建 Deployment（含 `containers` 列表） | `created`，`replicas=2`；换 yaml.v3 前的自写解析器会丢 `containers` ⇒ apiserver 400 |
| `patch_k8s`（JSON Patch `add /metadata/labels`） | `patched`，`kubectl` 看到 `{"app":"live"}` —— 修复前 415 |
| `scale_workload` → 1 | `scaled deployment kb-mcp-verify/live-dep to 1 replicas`，`spec.replicas=1` —— 修复前 415 |
| `restart_workload` | `restarted successfully`，`kubectl.kubernetes.io/restartedAt` 落地、生成新 ReplicaSet |
| `evict_pod` dryRun | `(dryRun)`，Pod 未被驱逐 ⇒ dryRun 真的过了 apiserver |
| `evict_pod` 真驱逐 | Pod 消失，Deployment 立刻补新 Pod |
| `delete_k8s_collection`（`labelSelector=app=live`, `Foreground`） | 只删掉带标签的 ConfigMap；`kube-root-ca.crt` 保留 ⇒ selector 与 DeleteOptions 都生效 |
| `scale_workload` dryRun=5 / `apply_k8s` dryRun 新建 | 集群侧 `replicas` 仍为 1、`dry-cm` 不存在（dryRun 不落地） |

**环境侧观察**：集群拉不到 `nginx:1.25`（`ErrImagePull`），Pod 停在 ContainerCreating / ImagePullBackOff；
不影响本轮写路径判定（驱逐、扩缩、补丁都在对象层生效），但若要复跑**就绪态**相关用例需换本地已有镜像。

**现场清理**：`kubectl delete ns kb-mcp-verify`、停本地服务、`DROP DATABASE kb_mcp_live`、删临时目录；
密钥与集群登记只存在于已删除的临时库中，既有 e2e 库与 k3s43 上无残留对象。

## 十、第三轮：参考 Java 源码的 MCP 能力对齐（同日 18:40–19:10）

参照物：仓库内原版源码 `kuboard-java-source/kuboard-v4.3.7.1-source/server/src/cn/kuboard/mcp/**`。

| 能力缺口（Java 有、Go 无/错） | Java 依据 | 修复 |
| --- | --- | --- |
| **组版本写死 `/v1`**：`list_k8s` / `get_k8s` / `patch_k8s` / `delete_k8s` / `delete_k8s_collection` 一律打 `/apis/<group>/v1`。只有 v1 的组能用；`metrics.k8s.io`（仅 v1beta1）、`autoscaling/v2`、`gateway.networking.k8s.io` 等直接 404 或打错版本 | `K8sResourceTools.resolveGroupVersion` / `discoverGroupVersion`（读 `/apis/<group>.preferredVersion.groupVersion`，按 cluster\|group 缓存，失败回落 v1） | 新增 `mcpGroupVersion` + `mcpK8sPathV`（带缓存），5 个调用点改走版本感知路径 |
| **`list_k8s` 忽略 `fieldSelector` / `labelSelector` / `limit` / `continueToken`**：schema 声明了四个参数却全部丢弃，结果固定截断 20 条、按名排序；文档主推的「按 Pod IP 定位」实际不过滤 | `K8sResourceTools.list_k8s`：limit 默认 50/上限 500、limit ≤ 0 报错、selector 走 query、continue 透传、meta 带 `scope/total/returned/truncated/continueToken/filters`、summary 带 `returned=N[, truncated]` | 按直查契约重写：真实下发 selector/limit/continue，返回上述 meta 与 summary；`namespace="*"` 等价于全部命名空间；集群级资源 `meta.scope=cluster` |
| **core 组 RBAC 永久不匹配**：角色规则 `apiGroup=""` 在装配时存成 `->pods`，而鉴权查找归一成 `api->pods` ⇒ **所有 core 组资源（pods/configmaps/services…）的授权规则都是死规则** | 原版 `groupOf` / `GetAuthorizedClusterIdNamespace` 均把空组归一为 `api` | 新增 `authz.GroupKey`，装配与 `ApiResource.Key()` 共用；空组统一归一 |

验证：

- 新增单测：`TestMcpK8sPathVUsesPreferredGroupVersion`、`TestMcpGroupVersionFallsBackToV1`、`TestMcpListK8sAppliesSelectorsAndLimit`、`TestMcpListK8sRejectsNonPositiveLimit`、`TestGroupKeyNormalizesEmptyAPIGroup`（`go test ./biz/... ./pkg/...` 除下述在途用例外全绿）。
- 真机（k3s43）：`list_k8s(apiGroup="metrics.k8s.io", resource="nodes")` 返回 3 条、`get_k8s` 同步成功 —— 该组**只有 v1beta1**，修复前必然 404，是版本发现的决定性证据；未知组 `example.com/foos` 仍按 404 报错。`list_k8s(autoscaling, …)` 亦正常。
- 造数注意：同一包内多个用例复用用户名 `u1` 时，authority 会被其它用例的授权影响（串跑失败、单跑通过）⇒ 新用例改用独立用户名。

遗留（非本轮改动）：`TestSwaggerDocsIncludeDTOSchemas` 红 —— 另一个会话正在做 swagger/IDL 的 DTO 落地（工作树里 `swagger_thrift.go`、`idl/*.thrift` 在改），与本轮无关。

## 十一、第四轮：prometheus_* 与 diagnose_workload 契约对齐（同日 20:50–21:05）

参照 `PrometheusTools.java`（79-760）与 `DiagnoseTools.java` + `diagnose/*`。

### prometheus_*

| 契约点 | Java | 修复前 Go | 修复 |
| --- | --- | --- | --- |
| 开关 | 每个工具**先**判 `prometheus.enabled`，false ⇒ 固定文案、**meta=null** | 无开关判断（忽略 disabled 配置） | 四个工具入口统一判，返回 `prometheusDisabledResult` |
| data 形态 | `{raw: 原始响应, normalized: 归一化}` | 直接把原始响应当 data | 统一包 `{raw, normalized}`：query/range 用 `normalizePrometheusResponse`，label_values 用字符串列表，buildinfo 用保序 data 对象 |
| 计数口径 | 瞬时 = series 条数；范围 = **采样点**数 ⇒ summary 用 “points” | 范围查询也写 “series”，且用 series 数 | 按 normalized 长度计数；范围 summary 改 “points” |
| 限额 | 超 `maxSeriesPerQuery` / `maxPointsPerRangeQuery` ⇒ success=false + `errorCode=PROM_TOO_LARGE` + `actualSeries`/`actualPoints` | 无限额检查 | 补上，meta 顺序 = buildMeta + errorCode + actual* |
| 错误码 | `PROM_UNREACHABLE` / `PROM_QUERY_ERROR`，summary 前缀 `Prometheus not reachable: ` / `Prometheus query error: ` | 统一 `Error: <底层错误>` | 按错误文案分类映射两类错误结果 |

真机验证（真实 Prometheus）：query → `data={raw,normalized}`、477 series、meta `{timestamp,clusterId,promUrl}`；label_values → normalized 为字符串数组；buildinfo → normalized 为 buildinfo 对象；range → `Retrieved 5247 points …`；`maxSeriesPerQuery=10` ⇒ `Prometheus query exceeds max series: 477 > 10` + PROM_TOO_LARGE；`enabled=false` ⇒ 固定 disabled 文案且 meta 为 null。

### diagnose_workload

结构（target/state/findings/evidenceGaps、9 个检测器、severity 权重、summary 文案、每结论最多 5 条证据、lookback/maxFindings 归一化）本就逐字对齐；本轮修两处：

1. **指标查询失败不记 evidence gap**：上游 `addMetricGap` 按 `PROM_NOT_FOUND` / disabled / `PROM_UNREACHABLE` / 其它 四类写 `source=metric` 的缺口（影响 `evidenceGaps`、`meta.degraded`、summary 的「部分证据缺失」）；Go 侧失败即静默返回空。已改为返回错误结果并记缺口。
2. **findings 排序不稳定**：上游是 `List.sort(comparingInt(rank).reversed())`（稳定排序），Go 用选择排序会把同级别结论的相对顺序打乱 ⇒ 改 `sort.SliceStable`。

新增单测：`TestMcpPromNormalizeVectorAndMatrix`、`TestMcpPromStringListAndDataMap`、`TestMcpPromLimitResultEnvelope`、`TestDiagnoseMetricGapReason`。`go test ./biz/... ./pkg/...` 全绿。

## 十二、第五轮：prometheus_* 的 timeout 与聚合 meta（同日 21:10–21:20）

补上上一轮记的两处已知差异。

### 1. `timeout` 透传为 HTTP 超时

- 新增 `mcpPromTimeoutMillis`（对齐 `PrometheusTools.parseTimeoutMillis:543-562`）：`500ms`→500、`2m`→120000、`30s`/`30`→30000；缺省或非法 ⇒ `ConfigMcp.prometheus.queryTimeoutSeconds`（默认 30s）。
- 新增 `mcpPromGetWithTimeout`：用 `context.WithTimeout` 建请求，替代原来的无超时 `clusterGet`；`mcpPromGetLoc` 增加 `timeoutMs` 形参，四个工具各传自己的 `timeout`，diagnose 的内部查询传 0（取默认值）。

### 2. 聚合查询成功响应回填 meta

- 解析器补回原先「仅上游日志用、未搬」的两个字段：`aggregationTypes`（聚合器/函数名，小写去重、**按出现位置倒序**，对齐 `extractAggregationTypes:186-202`）与 `dimensionStrategy`（BROADENED/REDUCED/INHERITED/DROPPED，未聚合时默认 INHERITED、解析失败时 DROPPED）。
- 成功分支（`executeQueryInternal:378-392`）在 `meta` 末尾追加 `aggregationTypes` / `aggregateScope`（四维集合 + `dimensionStrategy`）/ `policy`（缺省 `ALLOW_WITH_SCOPE_CHECK`），并把 `dangerLevel` 从 LOW 抬到 **MEDIUM**；非聚合查询保持 LOW 且不加这三项。

验证：

- 新增单测 `TestMcpPromTimeoutMillis`、`TestPromqlParseAggregationMeta`、`TestMcpPromApplyAggregationMeta`（含「非聚合不得改写 meta/dangerLevel」反向断言）。
- 真机（真实 Prometheus）：`sum by (namespace) (rate(...))` ⇒ `dangerLevel=MEDIUM`，meta 追加 `aggregationTypes=["rate","sum"]`、`aggregateScope={"namespaces":["ALL"],…,"dimensionStrategy":"BROADENED"}`、`policy="ALLOW_WITH_SCOPE_CHECK"`；普通 `up` ⇒ LOW 且无这三项；`timeout="1ms"` ⇒ 0.09s 即失败，`PROM_QUERY_ERROR`（`context deadline exceeded`），证明超时确实作用到请求。
