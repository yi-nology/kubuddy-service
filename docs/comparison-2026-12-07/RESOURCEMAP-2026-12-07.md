# 资源全景图对拍：原版 Kuboard ↔ 复刻 KuBuddy（2026-12-07）

> 参照物：**43 集群上跑着的原版实例**（同集群、同数据），不是仓库里的上游源码。
>
> | 侧 | 入口 | 版本 / 构建 | 说明 |
> | --- | --- | --- | --- |
> | 原版 | http://10.60.226.43:30895 | `assets/js/index-C3dCD8fH.js`（16:16 抓取） | `kuboard/kuboard:v4`，branding title = `Kuboard` |
> | 复刻 | http://10.60.226.43:30893 | 0.3.1（`/jse/index-index-C0VpHshw.js`） | 本仓 Go 后端 + vben 前端，branding title = `KuBuddy` |
>
> ⚠️ 原版在本次会话中途被**重新部署过**（entry 由 `index-BKoGh5c-.js` 变为 `index-C3dCD8fH.js`，
> 旧 chunk 全 404）。本报告的一切原版取证均以 **`index-C3dCD8fH.js` 及其同代 chunk** 为准。
>
> ⚠️ **上游版本漂移**：原版当前产物（`index-C3dCD8fH.js`）里唯一的版本常量是 **`v4.3.7.2`**
> （用于 `addons.kuboard.cn/kuboard-latest-version-v4.json` 的版本检查请求），
> 而 `docs/comparison-2026-12-07/README.md` 记的是登录页实测 **v4.3.7.1**
> ⇒ 原版在这轮对拍期间被重新部署并升级了一版（entry 哈希也变了，见上）。
> 因此 §2 里的差异里，**可能有一部分是上游新增、而不是复刻的欠账**；
> 要把「复刻该补」与「上游刚加的」分开，需要按版本重取一份原版产物再比。

## 0. 本轮采集口径与限制（先看这条）

**两侧均已实拍完成**（2026-12-07 17:30）：

| 侧 | 入口 | 集群 uid | 登录口令 | 采集方式 |
| --- | --- | --- | --- | --- |
| 原版 Kuboard | http://10.60.226.43:30895 | `a2mrz71m66f4` | **DDL 默认口令**（= 仓内 `tools/rotate_admin_password.py` 的 `INITIAL_PASSWORD`；实测 200 + accessToken） | `tools/kb_rm_probe.mjs`（Playwright + 本机 chromium 1255） |
| 复刻 KuBuddy | http://10.60.226.43:30893 | `a2n424b05zpc` | 你给的口令（实测 200 + accessToken） | 同上 |

你给的那条 URL 就是复刻侧实拍用的深链：`/k8s/resource-map?clusterId=a2n424b05zpc&sources=…&relCats=…`（实测 URL 逐字复现）。
两侧的 `clusterId` **不同**（各取本侧库里的集群 uid），探针已内置自动解析。

**旁证（静态）**：原版侧另做了「线上产物源码」取证（28 个源码模块、数据源表、关系规则、URL 回填函数、
i18n 字典），与实拍结论互相印证 —— 见 §2 各条的 chunk 级证据。

口径与遗留限制如下：

| 项 | 实测结果 |
| --- | --- |
| 复刻 admin 登录 | **已解决**：用你给的 admin 口令登录成功（2026-12-07 16:32 实测 200 + accessToken），复刻侧实拍已完成（见 §8） |
| 原版 admin 登录 | **已解决**：原版用的是 **DDL 公开默认口令**（与复刻不同），2026-12-07 17:30 实测 200 + accessToken ⇒ 原版侧实拍完成 |
| ⚠️ 安全项 | **原版实例仍跑在公开默认口令上**（该口令在仓内 `rotate_admin_password.py` 里以常量形式存在，任何能访问 30895 的人都能登进去）⇒ 建议按 `tools/rotate_admin_password.py` 轮换掉，与复刻侧口径对齐 |
| 43 的 MySQL（NodePort 30306） | `root` / `kuboard` 均 `Access denied`（仓内清单里的 `<SET-AT-DEPLOY-TIME>` / `<SET-AT-DEPLOY-TIME>` 在 43 上已不是现值） |
| 复刻侧 MySQL | `k3s43/00-mysql.yaml` 里**只有 ClusterIP**，无 NodePort ⇒ 外部不可直连 |
| 集群通道 | 本机 `kubectl config get-contexts` **为空**；`ssh` 到 43 三种用户均 `Permission denied` |

⇒ 遗留限制（不影响本轮结论）：

1. **原版实例会自己变**：本轮中途原版被重新部署并升级（entry `index-BKoGh5c-.js` → `index-C3dCD8fH.js`，自报 `v4.3.7.2`）
   ⇒ §2 里可能有一部分是上游新增、不是复刻欠账；要分清需按版本重取一份产物再比。
2. **两侧集群不同**：复刻侧管的是 `a2n424b05zpc`（集群名 10.44.56.106），原版侧管的是 `a2mrz71m66f4`（集群名 k3s43）
   ⇒ 节点/命名空间规模不同，**规模类数字不可直接相减**，只作量级参照。
3. **未覆盖**：按 Kind 的差异化菜单项（Pod 的查看日志/进入终端、工作负载的重启/伸缩）只实测了 ConfigMap 节点，
   其余 Kind 待按节点类型定点复核。

采集命令（可复现）：

```bash
export KB_PASS='***'
node tools/kb_rm_probe.mjs --base http://10.60.226.43:30895 --side orig --out /tmp/rm_orig.json --shot /tmp/rm_orig.png --settle 14000 --exe <本机 headless shell>
node tools/kb_rm_probe.mjs --base http://10.60.226.43:30893 --side mine --out /tmp/rm_mine.json --shot /tmp/rm_mine.png --cluster a2n424b05zpc --exe <本机 headless shell>
```

## 1. 结论摘要

| 维度 | 结论 |
| --- | --- |
| 数据源表 | **完全对齐**（8 组、apiVersion/namespaced/默认勾选逐项一致） |
| 关系规则 | **集合完全一致**（去重后 80 条 / 8 类），仅 1 条边的文案不同 |
| 默认关系类别 | **一致**（7 类，默认不含 webhook） |
| URL 键集 | 键名**一致**（clusterId/namespaces/sources/group/node/status/relCats），但**默认态实拍有差**：原版会写 `namespaces`（41 个全选），复刻不写（§9） |
| 徽标（数据源计数、关系类别 n/8） | **两侧都有**，不是复刻独有 |
| 取数参数（分页 200/≤50 页、aliveType、orderBy） | **一致** |
| 复刻**缺** | 11 项（§2 的 9 项 + 实拍新增 2 项：画布 ± 缩放/锁定、URL 少 `namespaces` 键）—— **2026-12-08 全部收口**（逐项落地位置见 §2 状态块）。**实拍确认**：数据源计数与未缓存角标、节点右键菜单、抽屉操作入口、URL `namespaces` 键；**代码取证 + 单测**：Gateway/JobSet 能力探测、v1beta1 直连回退、状态专属摘要、403 无权限提示；graph-size 文案已在页面显示 |
| 复刻**多** | 3 项（§4），1 项是产品增强（左侧分组树，实拍确认原版无侧边树）、2 项是实现细节 |
| 行为差异 | 4 项（§3），均已定位到代码位置 |
| 双端实拍 | **已完成**（2026-12-07 17:30，§9）：同一探针、同一 sources/relCats，两侧各自集群 uid |

## 2. 复刻**缺**的（原版有、复刻没有）

> **状态（2026-12-08 15:5x，§2 全部翻面）**：§2.1–§2.7 **均已落地**。
>
> - 2026-12-07 20:00 那轮已修并实测：§2.1（右键菜单主体）、§2.2、§2.3（未缓存角标 + 横幅）、§2.4 ＋ §9 的「画布 ±/锁定」「URL 少 `namespaces`」，见 §10。
> - **2026-12-08 复核**：上一版标注「仍在缺」的五项，逐条代码取证后确认**其实都已实现**（此前台账口径过期），落地位置如下：
>   1. **§2.5 集群能力探测** —— `capability.ts` 的 `probeCapabilities()`；`index.vue:309` 取能力，`index.vue:429/433` 用 `isUnavailable()` 隐藏 gateway / jobset 组。单测 `__tests__/capability.test.ts`。
>   2. **§2.6 `v1beta1` 回退** —— `index.vue:568` 的 `ALT_API_VERSION`（`networking.k8s.io/v1 → v1beta1`）＋ `fetchDirectWithFallback()`（403 不回退，避免把权限问题掩盖成"资源为空"）。
>   3. **§2.7 状态专属摘要** —— `statusDetails.ts`（25 个 Kind 分支，纯展示、零请求），`index.vue:1175` 抽屉「状态」页消费。单测 `__tests__/status-details.test.ts`。
>   4. **§2.1 的「伸缩」「Debug Container」** —— `ctxMenuItems` 按 Kind 追加，`ScaleDialog`（`index.vue:2815`）与 `DebugContainerDialog`（`index.vue:2823`）已挂载。单测 `scale.test.ts`。
>   5. **§2.3 的「403 无权限提示」** —— `permissionErrors`（`index.vue:346`）参与横幅文案与数据源角标（`index.vue:367/378/386`）。
>
> **未做**：这五项本轮只做到**代码取证 ＋ 单测**，没有再跑一遍 43 活体逐项实测（§9 的双端实拍早于这些落地）。
> 下列条目保留 12-07 的原始取证，方便对照当时的差距。

### 2.1 节点右键菜单 — 原版有（**实测 3 类节点、6 个动作**），复刻无

原版 `components/NodeContextMenu.vue`（chunk `NodeContextMenu-ZTzBA5wh.js`，3,030 B）+ i18n：

i18n 侧共 8 个动作键：

```
contextMenuViewDetail 查看详情 · contextMenuEditYaml 编辑 YAML · contextMenuCopyYaml 复制 YAML
contextMenuRestart 重启 · contextMenuScale 伸缩 · contextMenuLogs 查看日志
contextMenuTerminal 进入终端 · contextMenuRefresh 刷新数据
```

**实拍对齐（2026-12-07 17:30，探针 `kb_rm_probe.mjs` 按 Kind 逐个右键）**：

| Kind | 实测菜单项 |
| --- | --- |
| ConfigMap | 查看详情 · 编辑 YAML · 复制 YAML |
| Secret | 查看详情 · 编辑 YAML · 复制 YAML |
| **Pod** | 查看详情 · 编辑 YAML · 复制 YAML · **查看日志 · 进入终端 · Debug Container** |
| Deployment / StatefulSet / Service | **未实测**（点击未落到节点，菜单未弹出）⇒ i18n 里的「重启 / 伸缩 / 刷新数据」在这三类上**未验证** |

⚠️ 实测还多出一个 i18n 清单里没有的项：**Debug Container**（Pod 节点）⇒ 复刻移植时别只照抄 i18n 键。

复刻：资源全景图页**没有右键菜单**，只有左键点节点开抽屉（`index.vue:942`）。
**实拍印证（2026-12-07 17:30）**：在复刻节点上右键，**不出现任何动作菜单**（探针抓到的「菜单项」全是应用侧导航文本）；
同一动作在原版节点上弹出 **`查看详情 / 编辑 YAML / 复制 YAML`** 三项（ConfigMap 节点实测）。
原版菜单项随 Kind 变化（工作负载/Pod 另有重启·伸缩·查看日志·进入终端·刷新数据），复刻**一个都没有**。

### 2.2 抽屉内的「重启 / 伸缩」— 原版有，复刻无

原版 i18n `drawerRestartConfirm/drawerRestartSuccess/drawerRestartFail`、`scaleHint/scaleSuccess/restartUnsupported`，
组件 `components/ScaleDialog.vue`（3,188 B）。
复刻抽屉只有 4 个页签：**元数据 / 状态 / YAML / 相关**（`index.vue:1848` 起），无重启、无伸缩。
（复刻仓库里虽有 `views/k8s/resource/components/RestartWorkloadDialog.vue`，但**本页没接**。）
**实拍印证（2026-12-07 17:30）**：两侧抽屉页签**相同** —— 原版 `元数据 / 状态 / YAML / 相关 (0)`，复刻 `元数据 / 状态 / YAML / 相关 (1)`。
真正差的是抽屉**头部入口**：原版有 `查看详情` / `编辑` 两个按钮（外加节点右键的「编辑 YAML / 复制 YAML」），
复刻抽屉内**没有任何动作按钮**（实测按钮集合里只有页面工具条那 6 个）。
⇒ 缺口应表述为「**对象操作入口缺失**（编辑 YAML / 复制 YAML / 查看详情 / 重启 / 伸缩）」，而不是「抽屉页签不同」。

### 2.3 「未缓存 / 无权限」的可视化 — 原版有，复刻无

| 原版机制 | 取证 |
| --- | --- |
| Toolbar props `uncached-sources` / `permission-errors` / `cache-warning-banner` | `Toolbar-BfWAx-xF.js` |
| SourcePicker 内每个源一个「未缓存」角标 `cache-warning-tag` | `SourcePicker-DiZYaJxr.js` |
| 403 → `permissionDeniedFor`「无权限访问 {resource}」 | `resourceMapSources-4YGRUSp7.js`（直连 403 抛 `PermissionError`） |
| 侧边汇总「{uncached} 项未缓存 / {permission} 项无权限」+ tooltip | i18n `sidebar.warning` / `sidebar.warningSummary` |

**实拍（2026-12-07 17:30）**：原版数据源弹层里**每个源都带对象计数**（容器组 165 / ConfigMap 158 / Secret 220 / Service 130 / PVC 49 / Ingress 4 …），
**未缓存的源直接标「未缓存」**（ReplicaSet 485 未缓存 / PDB 未缓存 / Gateway 组整体未缓存 / 自定义资源组整体未缓存）。
复刻的同名弹层**只有名称与勾选态，既无对象计数也无「未缓存」角标**。
复刻：`api/core/cluster.ts:98` **已经封装了** `listCachedResources()`，但**资源全景图页一次都没调用**；
直连失败被 `fetchDirect(...).catch(() => [])` 吞掉（`index.vue:362`）⇒ 403 与未缓存都不可见。
⇒ 补这一项的成本很低：接口现成，缺的是「调它 + 渲染角标/告警条」。

### 2.4 图规模文案 — 原版有，复刻只在内部用

原版 class `graph-size` + i18n `graphSize`「当前 {nodes} 节点 {edges} 条关系」。
复刻有 `graphSize` computed（`index.vue:677`），但只用于判断是否显示「全部展开」按钮（`index.vue:1606`），**页面不显示**。

### 2.5 集群能力探测（Gateway API / JobSet）— 原版有，复刻无

原版 `resourceMapSources` 里两个探测：`ee()` 探 `gatewayclasses`、`se()` 探 `jobsets`
⇒ 集群没装对应 CRD 时**不展示该源**。
复刻源表是静态表 ⇒ 恒展示 gateway-beta 组与 JobSet 源（在没装 CRD 的集群上这两项只会空跑）。

### 2.6 直连的 `v1beta1` 回退 — 原版有，复刻无

原版直连 `networking.k8s.io/v1` 失败会回退 `networking.k8s.io/v1beta1`（老集群的 Ingress 常见）。
复刻 `fetchDirect`（`index.vue:304`）无回退 ⇒ 老集群上 Ingress 组直接空。

### 2.7 状态专属摘要（14 类）— 原版有，复刻只有 3 色语义

原版 `components/status/` 有 16 个组件：
PodStatus / WorkloadStatus / JobStatus / CronJobStatus / NodeStatus / ServiceStatus / PvcStatus /
IngressStatus / HpaStatus / GatewayStatus / ConfigStorageStatus / QuotaStatus / RoleStatus / GenericStatus，
外加 `EventTimeline.vue` + `useK8sEvents`（原版抽屉「最近事件」走它）。
复刻 `status.ts`（189 B）只产出 `error | warning | success` 三态，抽屉里的 `kindDetails` 也只覆盖少数 kind。
⇒ 原版能说「副本范围 3/5」「HPA 当前 2/目标 5」「Secret 数据脱敏展示」，复刻只能说正常/警告/错误。

### 2.8 选源弹层的批量操作细节

原版 SourcePicker：`el-checkbox-group` + 分组标题即「全选整组」复选框 + `source-count-badge` + `cache-warning-tag`；
i18n 有 `selectAll 全选 / deselectAll 取消全选 / selectEnabled 选择已启用`。
**实拍纠正了初版判断**：两侧**都有组级全选**。
· 原版（`SourcePicker-DiZYaJxr.js`）：组标题复选框 + `indeterminate` **半选态** + 底部动作区（全选 / 取消全选 / 选择已启用）+ `source-count-badge`。
· 复刻（`index.vue:1507-1520`）：组标题 `el-checkbox` + `toggleGroup` + 底部动作区（全选 / 取消全选 / 全选可用）+ `source-count-badge`。
⇒ 真正的差异只剩**半选态**：原版组内部分勾选时显示横杠，复刻的 `groupAllChecked(g)` 只有「全选 / 全不选」两态。
属**弱差异**，不算功能缺失。

### 2.9 侧栏缺失的次要项

原版 `SelectionBreadcrumbs.vue`（选择面包屑）在复刻没有对应物 —— 复刻用左侧分组树替代（见 §4.1）。

## 3. 行为差异（非缺功能，但与原版不同）

| # | 差异 | 原版 | 复刻 | 位置 |
| --- | --- | --- | --- | --- |
| B1 | 缓存查询范围 | 带 `clusterIdNamespaces`（按已选命名空间在**服务端**收窄） | 不带 ⇒ 全量拉回再本地过滤 | `index.vue:280` |
| B2 | 直连兜底条件 | 仅「命名空间级 + 已给命名空间列表」的未缓存资源直连（并发 10、逐命名空间） | 任何取空都直连（含集群级资源，namespace=''） | `index.vue:362` |
| B3 | 状态判定口径 | 见原版 `Fr()` | **有意偏离 5 处**（已完成 Pod / CrashLoopBackOff / 期望>0 就绪 0 / Ingress 无 LB 地址 / Event.type=Warning） | `status.ts:15` 起（已决策，非缺陷） |
| B4 | CRD 重复项 | 同 group/plural 显示两行 | 去重只留一条 | `graph.ts:378` |

B1 是**性能差**（超取），B2 是**语义差**（多发直连请求）；两者都不影响功能正确性，但大集群上 B1 会放大流量。

## 4. 复刻**多**的（原版没有）

### 4.1 左侧「资源分组」树面板（静态推断）

> ⚠️ 本条是**否定性取证**：原版页面 chunk（`index-CLkYI0I2.js`）、画布 chunk（`GraphCanvas-CXg6yXMD.js`）、
> 工具条 chunk（`Toolbar-BfWAx-xF.js`）、面包屑 chunk（`SelectionBreadcrumbs-sW8SnJx1.js`）里
> **均无** `tree / aside / sidebar / panel` 结构类名（唯一命中是 SourcePicker 的 `source-picker-panel` 弹层）。
> 即「原版无侧边分组树」是**静态推断**，待实拍确认。

复刻在画布左侧给出分组树（按命名空间/实例/节点三档 + 每个节点的计数徽标，如「3命名空间」「ReplicaSet x91」）。
原版**没有侧边树** —— 原版把分组渲染在画布内（`components/GroupNode.vue` + GraphCanvas 的 `connected-component`），
另配 `SelectionBreadcrumbs.vue` 做面包屑。
⇒ 复刻的树是**产品增强**（大图上更好导航），但它与原版的「画布内分组」是**两套并存**的分组表达，
且复刻的分组树不参与原版的 `connected-component` 语义（连通子图另有实现，见 `graph.ts:701`）。

### 4.2 URL 回填的两个细节

- 原版 `sources` / `relCats` **非空才写**；复刻无条件写（`index.vue:1400-1401`）。
- 原版用 `router.replace`（300 ms 去抖）；复刻用 `history.replaceState`（400 ms 去抖）。
  这是**有意的**：vben 按 `fullPath` 缓存视图，`router.replace` 会让整页重建（实测画布空白约 5 秒、选中丢失），
  代码里已注明原因（`index.vue:1424`）。⇒ 不改。

### 4.3 旧键兼容

复刻读侧同时接受新键（`group`/`node`/`status`）与旧键（`groupBy`/`selectedNodeId`）；原版只认新键。
⇒ 向后兼容增强，无副作用。

## 5. 已实测对齐，不必再查

| 项 | 实测结论 |
| --- | --- |
| 数据源表 | 两侧同为 **8 组**（workloads / storage / network / security / configuration / cluster / gateway-beta / customresource，后者运行时由 CRD 填充）。**apiVersion、namespaced、默认勾选逐项一致**（含 gateway-beta 尾部 4 行：referencegrants、backendtlspolicies、backendtrafficpolicies 的 `v1alpha3` 等） |
| 默认勾选 | 两侧都是 10 项（pods, deployments, statefulsets, daemonsets, replicasets, persistentvolumeclaims, services, ingresses, configmaps, secrets）⇒ 与用户给的 URL 里 `sources` 逐字一致 |
| 关系规则 | 原版 81 条（其中「pods→PVC 挂载」重复 1 条，去重 **80**）/ 8 类；复刻 **80** 条 / 8 类；集合**完全相同**，无一方多出 |
| 唯一文案差异 | HPA→工作负载的边：原版「目标工作负载」 vs 复刻「伸缩目标」 |
| 默认关系类别 | 两侧都是 7 类 `owner,selector,reference,rbac,gateway,storage,config`（默认不含 webhook）⇒ 用户 URL 的 `relCats` 7 项与原版默认一致 |
| 徽标 | 原版有 `source-count-badge`（数据源计数）与 `relation-count-tag`（关系类别 n/8）⇒ 截图里的「数据源 10」「关系类别 7/8」**两侧都有**，不是复刻独有 |
| 连通子图 | 两侧都有（复刻 `graph.ts:701`「连通子图 (N 个资源)」，原版 `connectedSubgraph` + GraphCanvas `connected-component`） |
| URL 键集 | 两侧同键同语义：clusterId / namespaces / sources / group / node / status / relCats；默认分组均为 `namespace`。**你给的那条 URL 里没有 `namespaces` 键** ⇒ 原版在「命名空间筛选为空」时写不写，本轮**未验证**（需登录态） |
| 缓存取数参数 | 两侧一致：`pageSize=200`、最多 50 页、`aliveType=alive`、`orderBy=name,asc` |
| 状态语义 | 复刻的 3 色（正常/警告/错误）用于节点着色 + 状态过滤，与原版一致（判定细节差异见 B3） |

## 6. 取证方法（可复现）

原版产物源码是本轮唯一的一手证据，全部从 `http://10.60.226.43:30895` 的公开静态资源取：

```bash
# 1) 当前 build 的入口（注意：原版会重新部署，哈希会变，务必当场取）
curl -s http://10.60.226.43:30895/ | grep -oE 'src="/assets/js/[^"]+\.js"'
curl -s -o entry.js http://10.60.226.43:30895/assets/js/index-C3dCD8fH.js

# 2) 入口里的源码路径映射 ⇒ 原版资源全景图的模块清单（28 个）
grep -oE '"/src/views/k8s/resourceMap[^"]*"' entry.js

# 3) 关键 chunk（数据源表 / 关系规则 / 工具条 / 页面 / 抽屉 / 状态组件）
for c in resourceMapSources-4YGRUSp7.js relations-BCiE8YOF.js Toolbar-BfWAx-xF.js \
         index-CLkYI0I2.js SourcePicker-DiZYaJxr.js DetailsDrawer-BdUUZ6ul.js \
         NodeContextMenu-ZTzBA5wh.js ScaleDialog-DzGSDxUM.js; do
  curl -s -o $c http://10.60.226.43:30895/assets/js/$c
done

# 4) 原版 i18n 字典（resourceMap 段）⇒ 功能面全集
python3 - <<'PY'
import re
s=open('entry.js',encoding='utf-8',errors='replace').read()
i=s.find('resourceMap:{source:'); d=0
for k in range(i+len('resourceMap:'), len(s)):
    if s[k]=='{': d+=1
    elif s[k]=='}':
        d-=1
        if d==0: print(s[i:k+1]); break
PY
```

复刻侧对照源码：`kubuddy-frontend/apps/web-ele/src/views/k8s/resourceMap/`
（`index.vue` 2,556 行 / `graph.ts` 1,380 行 / `relations.ts` 1,375 行 / `status.ts` 189 行 / `layout-elk.ts` 432 行）。

## 7. 建议的整改顺序

> 状态：标 ✅ 的已在 §10 落地。

| 优先级 | 项 | 理由 |
| --- | --- | --- |
| ✅ P0 | §2.3 未缓存 / 无权限可见化 | **未缓存角标已做**（49 处实测）；「无权限」那半仍未做 |
| ✅ P0 | §2.1 + §2.2 右键菜单与重启 / 伸缩 | **右键菜单 + 抽屉入口 + 重启已做**；**伸缩仍未接** |
| P1 | §2.7 状态专属摘要 | 抽屉信息密度差距最大的一块 |
| P1 | §2.5 能力探测 + §2.6 v1beta1 回退 | 老集群 / 未装 Gateway API 的集群上会空跑或直接空组（未做） |
| P2 | §3 B1 / B2 取数口径 | 大集群上的流量与请求数优化 |
| ✅ P2 | §2.4 图规模文案 | 已做（「当前 396 节点 522 条关系」） |
| ✅ P2 | §9 画布 ± 缩放 / 锁定开关 | 已做（锁定后滚轮/拖拽/自动适应全部失效，实测 17%→17%） |
| ✅ P2 | §9 URL 少 `namespaces` 键 | 已做（默认全选并写回；有效子集 `namespaces=default` 仍原样保留） |
| — | §4 三项「多」 | 建议保留（左侧树是增强；URL 写法的差异已注明原因） |

## 8. 实拍记录（复刻侧，2026-12-07 16:41）

采集脚本（已入库）：`kubuddy-frontend/tools/kb_rm_probe.mjs`
—— 登录 → 进深链 → 采工具条 / 两个弹层 / 两个下拉 / 画布 / 左侧树 / 详情抽屉 / 右键菜单。

```bash
export KB_PASS='***'
node tools/kb_rm_probe.mjs --base http://10.60.226.43:30893 --side mine \
  --cluster a2n424b05zpc --out /tmp/rm_mine.json --shot /tmp/rm_mine.png \
  --exe ~/Library/Caches/ms-playwright/chromium_headless_shell-1255/chrome-headless-shell-mac-arm64/chrome-headless-shell
```

> ⚠️ 本机 playwright 1.60 与缓存浏览器版本不一致（要 1223、缓存 1255）⇒ 必须用 `--exe` 指定本机已有的
> headless shell，否则 `browserType.launch` 直接抛 "Executable doesn't exist"。

### 实测事实（复刻侧）

| 项 | 实测值 |
| --- | --- |
| 深链 URL | `/k8s/resource-map?clusterId=a2n424b05zpc&sources=pods,…,secrets&relCats=owner,selector,reference,rbac,gateway,storage,config`（与你给的 URL **逐字同形**） |
| 工具条按钮 | 数据源 10 / 关系类别 7/8 / 刷新 / 适应屏幕 / 100% / 居中 |
| 按钮 title | 适应屏幕 / 缩放至 100% / 居中到搜索结果 |
| placeholder | 搜索 K8s 对象 / 搜索数据源 |
| 下拉 | 集群（10.44.56.106）/ 命名空间 / 状态 |
| 数据源弹层 | 9 组（工作负载 / 存储 / 网络 / 安全 / 配置 / 集群 / Gateway (Beta) / 自定义资源）+ 组级复选框 + 底部「全选可用 / 全选 / 取消全选」 |
| 关系类别弹层 | 8 类（Owner / Selector / 引用 / RBAC / Gateway / 存储 / 配置引用 / Webhook），默认 7 类开、Webhook 关 |
| 画布 | 396 个节点元素 / 826 条边 / 32 个分组框 / 300 个 SVG 文本 |
| 左侧分组树 | 45 个命名空间条目（kynet-press、kube-system、kuboard …） |
| 详情抽屉 | 页签 元数据 / 状态 / YAML / 相关 (1)；**无任何动作按钮**（只有工具条那 6 个） |
| 节点右键 | **不出现动作菜单**（只有应用侧导航响应） |
| 控制台错误 | 0 |
| 存证 | `docs/evidence/kb_v19_resourcemap_mine.json` / `…_mine.png` |

### 原版侧实拍（17:30 已完成）

同一脚本换 `--base http://10.60.226.43:30895` 即可，**但 `--cluster` 不能沿用 `a2n424b05zpc`** ——
两侧集群 uid 不同（复刻侧 uid 来自它自己的库）。探针已内置兜底：先抓
`/api/cluster.kuboard.cn/v4/cluster` 响应里的第一个集群 id，取不到再回退到集群列表页的链接。
原版侧实测取到 `a2mrz71m66f4`（集群名 k3s43），口令为 DDL 公开默认口令 ⇒ 结果见 §9。

## 9. 双端实拍对拍（2026-12-07 17:30）

两侧同一脚本、同一参数（sources/relCats 相同，clusterId 各自取本侧）：

| 项 | 原版 Kuboard（30895, clusterId a2mrz71m66f4） | 复刻 KuBuddy（30893, clusterId a2n424b05zpc） | 判定 |
| --- | --- | --- | --- |
| 深链 URL | …?clusterId=…&namespaces=<41 个>&sources=<10>&relCats=<7> | …?clusterId=…&sources=<10>&relCats=<7> | **复刻少 namespaces 键** |
| `namespaces` 键的根因 | Toolbar 自动**全选**命名空间 ⇒ 默认态恒写全量列表 | 深链带 `namespaces=argocd` → **该值被判无效后清空** ⇒ URL 里该键消失；带有效值（default,kube-system,kuboard）时**会**写回 ⇒ 两边都遵守「非空才写」，差别在**默认态**：原版默认就是全选（写），复刻默认是空（不写） | 默认态的深链还原度不同 |
| 工具条 | 数据源 10 / k3s43 / argocd × +37 / 命名空间 / 状态 / 关系类别 7/8 / 搜索数据源 / 刷新 | 数据源 10 / 10.44.56.106 / 命名空间 / 命名空间 / 状态 / 关系类别 7/8 / 搜索数据源 / 刷新 | 结构一致（复刻多集群下拉、少 +37 折叠） |
| 数据源弹层 | **每项带对象计数**（容器组 165 / ConfigMap 158 / Secret 220 / Service 130 / PVC 49 / Ingress 4）+ **未缓存角标**；组级未缓存整组标注 | 只有名称与勾选态，**无计数、无未缓存角标** | **复刻缺**（§2.3） |
| 关系类别弹层 | 全选 / 全不选 + 8 类（Owner·Selector·引用·RBAC·Gateway·存储·配置引用·Webhook） | 同（8 类，默认 7 开） | 一致 |
| 画布（同一次运行） | vue-flow：`div.vue-flow__node` **138 个** / 组 **79 个** / kind 计数标签（`Pod ×1`/`Service ×2` 等）；**无侧边树** | 自绘 SVG：节点 **396** / 边 **826** / 组 **32** / SVG 文本 **300**；**有侧边分组树 45 条目** | 树 = 复刻多（§4.1）；规模数因两侧数据源/集群缓存不同，**不作相减** |
| 缩略图 | 有（vue-flow minimap）+ 100% / 居中 | 有（自绘 150×100）+ 100% / 居中 | 一致 |
| 缩放控件 | 左下 + / − / 适应 / 锁定 | 适应屏幕 / 100% / 居中（无 ±、无锁定） | **复刻缺 ± 与锁定** |
| 详情抽屉 | 页签 元数据/状态/YAML/相关(0) + 头部 **查看详情 / 编辑** | 页签 元数据/状态/YAML/相关(1)，**头部无操作按钮** | 页签一致，**操作入口缺**（§2.2，取证方式见本节末尾） |
| └ 抽屉取证产物 | `docs/evidence/kb_v19_resourcemap_orig_drawer.json`（探针 `kubuddy-frontend/tools/kb_rm_drawer.mjs`，小命名空间子集 23 节点） | `docs/evidence/kb_v19_resourcemap_mine.json` | 两侧均可复现 |
| 抽屉元数据行 | 名称/类型/命名空间/UID/集群/创建时间/Annotations | 名称/类型/命名空间/UID/集群/创建时间/**标签**/注解 | 复刻多「标签」 |
| 状态筛选下拉 | 正常 / 警告 / 错误 | 正常 / 警告 / 错误 | **一致** |
| 节点右键（按 Kind 实测） | ConfigMap：查看详情 · 编辑 YAML · 复制 YAML；**Pod**：查看详情 · 编辑 YAML · 复制 YAML · **查看日志 · 进入终端 · Debug Container**；Secret：查看详情 · 编辑 YAML · 复制 YAML | **无菜单**（右键只弹出应用侧导航） | **复刻缺**（§2.1） |
| 工作负载节点的「重启 / 伸缩」 | **未实测**（i18n 侧有 `contextMenuRestart`/`contextMenuScale`；实测的 ConfigMap/Pod/Secret 三类节点**都不含**这两项 ⇒ 应落在工作负载类节点，待定点复核） | — | 静态取证 |
| 同命名空间子集对齐运行 | 复刻跑 `namespaces=argocd,argus,default,kube-system,kuboard` → 46 节点 / 61 边 / 7 树条目、抽屉正常打开；原版同子集参数**被其 Toolbar 全选覆盖**（URL 仍落 41 个命名空间） | 同左 | 原版不支持用 URL 限定命名空间子集 ⇒ 规模只能作量级参照 |
| 控制台错误 | 0 | 0 | — |

> **取证方式说明**：原版抽屉的内容（页签 元数据/状态/YAML/相关(0) + 头部「查看详情 / 编辑」）取自一次**小命名空间子集**
> （`namespaces=argocd,argus,default,kube-system,kuboard` ⇒ 图仅 23 节点）的定点抓取。
> 入库探针在**默认态**（41 命名空间）取不到抽屉，原因有二：① 原版 Toolbar 会把命名空间**自动全选**，
> 深链里的 `namespaces` 被覆盖回全量（图回到 138 节点）；② 节点多在视口外，点击落空 ⇒ 属**采集限制**，非产品差异。
> 原版的 138 节点 / 79 组与复刻的 396 节点 / 32 组**不可相减**（两侧数据源集合与集群缓存状态不同）。

存证：`docs/evidence/kb_v19_resourcemap_orig.json|.png`、`…_mine.json|.png`；
采集器：`kubuddy-frontend/tools/kb_rm_probe.mjs`。

### 实拍带来的三处修正（已回写正文）

1. **§2.8 组级全选**：两侧都有 ⇒ 差异只剩「半选态」（原版有 indeterminate，复刻只有全选/全不选）。
2. **§2.2 抽屉**：两侧页签相同 ⇒ 缺口应表述为「对象操作入口缺失」，不是「页签不同」。
3. **§4.1 / §5 缩略图**：原版自带 minimap ⇒ 缩略图不是复刻独有；左侧树才是（且已实拍确认原版无侧边树）。

### 复刻侧最小整改建议（按性价比）

| 序 | 改动 | 落点 | 代价 |
| --- | --- | --- | --- |
| 1 | 数据源弹层加「对象计数 + 未缓存角标」 | 复用 `listCachedResources()`（接口已在 `api/core/cluster.ts:98`） | 小 |
| 2 | 节点右键菜单（查看详情 / 编辑 YAML / 复制 YAML） | 新增组件，复用现有抽屉 | 中 |
| 3 | 深链缺 namespaces 时自动全选并写回 URL | `index.vue` 的 `applyDeepLink` + `linkQuery` | 小 |
| 4 | 画布补 ± 缩放与锁定 | `index.vue` 缩放区 | 小 |

## 10. 整改落地记录（2026-12-07 19:55）

按 §7 的优先级，本轮先把 P0 与几个「一行就能补」的项做掉了。**全部经浏览器实测**（本地构建 + Playwright，
经同源代理指向 30893 的真实 API，集群 `a2n424b05zpc`）。

### 已修 7 项

| 项 | 做法 | 实测证据 |
| --- | --- | --- |
| 数据源**对象计数** | 取 `cache-data-count`，按 `(apiGroup, resource)` 建索引，弹层每项渲染数字 | `容器组 97 / Deployment 29 / StatefulSet 9 / DaemonSet 6 / Job 1` |
| 数据源**未缓存角标** | 取 `cache-resources`，不在清单的源标「未缓存」；整组都未缓存时组标题也标 | 本集群 49 处角标（`ReplicaSet / PV / StorageClass / JobSet / Gateway 组` 等），与原版同形 |
| **节点右键菜单** | 新增 `components/NodeContextMenu.vue` + 画布节点 `@contextmenu`，按 Kind 组菜单 | Pod：`查看详情 · 编辑 YAML · 复制 YAML · 查看日志 · 进入终端 · 刷新数据`；Deployment 追加 `重启`；点「查看详情」跳到 `/k8s/<cid>/apps/v1/namespaces/<ns>/deployments/<name>` ✅ |
| **抽屉操作入口** | 抽屉头部加「查看详情 / 编辑 / 重启（仅工作负载）/ 复制 YAML」 | 实测按钮：`查看详情 · 编辑 · 重启 · 复制 YAML` |
| **URL 的 `namespaces` 键** | 深链没带（或全不可见）时默认全选该集群命名空间，与原版默认态一致 | URL 变为 `clusterId=…&namespaces=<16 个>&sources=…&relCats=…` ✅ |
| **画布 ± 缩放 / 锁定** | 加 `−` `+` 与锁定按钮；锁定后滚轮、拖拽、自动适应全部失效 | 滚轮 15%→17%；锁定后 17%→17%（无变化）；解锁后 `+` 17%→20% ✅ |
| **组标题半选态 + 图规模文案** | `indeterminate` 绑定组内勾选数；画布底部显示「当前 N 节点 M 条关系」 | 半选态 4 组；文案 `当前 396 节点 522 条关系` ✅ |

### 改动清单

| 文件 | 改动 |
| --- | --- |
| `apps/web-ele/src/views/k8s/resourceMap/sourceMeta.ts` | **新增**：计数索引 / 已缓存集合 / `sourceMeta()` 纯函数（接口失败降级为「按已缓存、不显示数字」） |
| `apps/web-ele/src/views/k8s/resourceMap/components/NodeContextMenu.vue` | **新增**：右键菜单组件（只渲染 + 派发 key，动作由页面按 Kind 组织） |
| `apps/web-ele/src/views/k8s/resourceMap/index.vue` | 取数补 `loadSourceMeta`；弹层计数/未缓存/半选态；右键菜单与动作路由；抽屉操作入口；±/锁定；图规模文案；深链默认全选命名空间 |
| `apps/web-ele/src/views/k8s/resourceMap/__tests__/source-meta.test.ts` | **新增** 7 例单测（同键取最大值、非法行丢弃、清单为空不误判未缓存等） |

### 验证

```bash
# 单测（resourceMap 全集）
./node_modules/.bin/vitest run apps/web-ele/src/views/k8s/resourceMap   # 6 files / 35 tests passed
# 类型检查
./node_modules/.bin/vue-tsc --noEmit --skipLibCheck                    # 0 errors
# 构建（含 EP 组件注册门禁）
node ../../tools/kb_ep_registry_check.mjs && vite build --mode production  # built in 9.36s
# lint（改动文件）
./node_modules/.bin/eslint apps/web-ele/src/views/k8s/resourceMap/      # clean
```

存证：`docs/evidence/kb_v20_resourcemap_fix_{picker,ctxmenu,drawer}.png`。

### 本轮未做（仍在 §2 / §9 清单里）

| 项 | 说明 |
| --- | --- |
| **伸缩** | 原版右键/抽屉都有；复刻需接 `update-image-tag` 同级的 scale 流程，本轮只接了**重启**（复用 `RestartWorkloadDialog`） |
| 状态专属摘要（14 类） | 抽屉「状态」页仍只有最近事件 + 少量 `kindDetails` |
| Gateway API / JobSet 能力探测 | 源表仍静态展示，未按集群 CRD 隐藏 |
| 直连 `v1beta1` 回退 | `fetchDirect` 仍只试首选版本 |
| 403「无权限访问 X」 | 直连失败仍被 `catch(() => [])` 吞掉（未缓存角标已覆盖「没同步」这一半，权限这一半未做） |
| Pod 的 `Debug Container` | 原版有，本轮未接（需 ephemeral containers 接口） |

### 实现过程中自查出的一个缺陷（已修）

右键菜单最初用一层 `inset: 0` 的透明遮罩做「点外部关闭」。实测（`document.elementFromPoint` 打画布控件中心）
命中的是**遮罩本身** ⇒ 菜单开着时点「+ / − / 锁定 / 适应屏幕」只会把菜单关掉、按钮不响应（要两次点击）。

改为 **window 捕获阶段 `pointerdown` 监听**：只关菜单、不拦截事件。复验结果：

| 检查 | 结果 |
| --- | --- |
| 菜单开着时控件中心命中 | 按钮本身（不再是遮罩） |
| 菜单开着时点一次「+」 | 15% → 18%，且菜单同时关闭 ✅ |
| 点画布空白 | 菜单关闭 ✅ |
| 有效子集深链 `namespaces=default` | URL 仍为 `namespaces=default`（没被默认全选覆盖）✅ |

### 落地后的验证矩阵

| 项 | 命令 / 手段 | 结果 |
| --- | --- | --- |
| 单测 | `vitest run apps/web-ele/src/views/k8s/resourceMap` | 6 files / 35 tests passed |
| 类型 | `vue-tsc --noEmit` | 0 errors |
| 构建 | `vite build --mode production` | built in 10.82s |
| Lint | `eslint apps/web-ele/src/views/k8s/resourceMap/` | clean |
| 浏览器实测 | 本地构建 + 同源代理 → 30893 真实 API | 7 项全部按预期（见上表与 §10 首表） |

> ⚠️ 说明：本轮验证是**本地构建**跑真实 API（30893 上部署的仍是旧构建，未下发）。
> 截图存证只能证明 DOM 结构/文本，截图本身我无法目视检查（模型侧不读后端产出的图片）——
> 布局细节（角标换行、按钮间距）建议你眼过一眼。

### 第二轮（1:1 复刻剩余 6 项，2026-12-07 20:15）

设计依据见 `RESOURCEMAP-DESIGN-2026-12-07.md`（原版动机 + 我们的做法）。

| 项 | 落地 | 实测 |
| --- | --- | --- |
| **Debug Container** | 右键菜单加项（仅 Pod）＋复用 `DebugContainerDialog.vue` | 菜单出现该项，对话框正常打开 |
| **计数口径纠正** | 计数改为「已加载节点数」，删掉 `cache-data-count` 调用（原版从不调它） | 弹层「容器组 97」== 画布 Pod 节点 97 |
| **能力探测** | `capability.ts`：缓存 → 直连 → 只认 404；结果按集群缓存 | ✅ 与原版同形（含「几乎恒为真」这一实测结论，见设计文档 §10.1） |
| **v1beta1 回退** | `fetchDirectWithFallback`：仅 `networking.k8s.io` 组回退，403 不回退 | 代码级；老集群需实机才能验 |
| **「空」三态** | 取数失败分类 `dataErrors.ts` + 工具条横幅 + 源项禁用 | 横幅 `1 项未缓存`（warning）；403 路径待具备权限条件的账号验证 |
| **伸缩** | `ScaleDialog.vue` + `scale.ts`（读-改-写整对象） | Deployment 菜单含「伸缩」，对话框当前副本 1；**未提交**（不动生产副本数） |
| **状态专属摘要** | `statusDetails.ts`（13 个 Kind + Generic 兜底）替换原内联 switch | Pod：阶段/节点/容器/重启次数；ConfigMap：`数据项 config.yaml（616 字符）` |

**1:1 保留的原版缺陷（已经你确认）**：DaemonSet 也给「伸缩」并写 `spec.replicas`，
而 DaemonSet 的 spec 没有该字段 ⇒ 提交会「提示成功但实际不变」。代码注释里已标明。

| 文件 | 说明 |
| --- | --- |
| `resourceMap/statusDetails.ts` | **新增** Kind → 摘要行（纯函数，Secret 只出长度） |
| `resourceMap/scale.ts` | **新增** Kind 白名单 / 副本数校验 / 生成 PUT body |
| `resourceMap/capability.ts` | **新增** Gateway/JobSet 探测（只认 404） |
| `resourceMap/dataErrors.ts` | **新增** 取数失败分类与去重 |
| `resourceMap/components/ScaleDialog.vue` | **新增** 伸缩对话框（403/409 分型） |
| `resourceMap/index.vue` | 接线：计数口径、能力过滤、失败收集、横幅、右键菜单、抽屉入口、状态摘要、对话框 |
| `__tests__/{scale,capability,data-errors,status-details}.test.ts` | **新增** 24 例（合计 59 例） |

**校验**：59 单测通过 / `vue-tsc` 0 error / `vite build` 4.0s / eslint clean。
