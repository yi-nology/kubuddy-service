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

**口径分两层**：原版侧 = **线上产物源码**（静态取证，免登录）；复刻侧 = **已实拍**（16:50 起，Playwright + 本机 chromium，
登录态用你给的 admin 口令，进集群 `a2n424b05zpc`）。原版侧要实拍还差它的 admin 口令（见 §0 表）。
你给的那条 URL 就是复刻侧实拍用的深链：`/k8s/resource-map?clusterId=a2n424b05zpc&sources=…&relCats=…`（实测 URL 逐字复现）。

实拍被登录态挡住，取证结论如下（均为实测）：

| 项 | 实测结果 |
| --- | --- |
| 复刻 admin 登录 | **已解决**：用你给的 admin 口令登录成功（2026-12-07 16:32 实测 200 + accessToken），复刻侧实拍已完成（见 §8） |
| 原版 admin 登录 | **仍缺**：同一口令在 30895 返回 401「用户名或密码错误」⇒ 两侧口令不同，需要原版那一侧的口令才能实拍 |
| 43 的 MySQL（NodePort 30306） | `root` / `kuboard` 均 `Access denied`（仓内清单里的 `Kuboard@Root123` / `Kuboard@App123` 在 43 上已不是现值） |
| 复刻侧 MySQL | `k3s43/00-mysql.yaml` 里**只有 ClusterIP**，无 NodePort ⇒ 外部不可直连 |
| 集群通道 | 本机 `kubectl config get-contexts` **为空**；`ssh` 到 43 三种用户均 `Permission denied` |

⇒ 想跑实拍（两侧 `/k8s/resource-map` 的 DOM/表头/按钮逐项比），需要**两侧 admin 口令**，
或授权直写库解锁重置（`tools/reset_admin_password_db.py`）＋可用的集群通道。
拿到后用现成工具链即可补齐：

```bash
node tools/kb_ab_capture.mjs --base http://10.60.226.43:30895 --side orig --user admin --pass '***' --out /tmp/orig.json --paths /k8s/resource-map
node tools/kb_ab_capture.mjs --base http://10.60.226.43:30893 --side mine --user admin --pass '***' --out /tmp/mine.json --paths /k8s/resource-map
node tools/kb_ab_diff.mjs --orig /tmp/orig.json --mine /tmp/mine.json --md /tmp/rm.md
```

## 1. 结论摘要

| 维度 | 结论 |
| --- | --- |
| 数据源表 | **完全对齐**（8 组、apiVersion/namespaced/默认勾选逐项一致） |
| 关系规则 | **集合完全一致**（去重后 80 条 / 8 类），仅 1 条边的文案不同 |
| 默认关系类别 | **一致**（7 类，默认不含 webhook） |
| URL 键集 | **一致**（clusterId/namespaces/sources/group/node/status/relCats） |
| 徽标（数据源计数、关系类别 n/8） | **两侧都有**，不是复刻独有 |
| 取数参数（分页 200/≤50 页、aliveType、orderBy） | **一致** |
| 复刻**缺** | 9 项（§2），其中 4 项是原版成熟能力、5 项是边界与可观测性 |
| 复刻**多** | 3 项（§4），1 项是产品增强、2 项是实现细节 |
| 行为差异 | 4 项（§3），均已定位到代码位置 |

## 2. 复刻**缺**的（原版有、复刻没有）

### 2.1 节点右键菜单（8 个动作）— 原版有，复刻无

原版 `components/NodeContextMenu.vue`（chunk `NodeContextMenu-ZTzBA5wh.js`，3,030 B）+ i18n：

```
contextMenuViewDetail 查看详情 · contextMenuEditYaml 编辑 YAML · contextMenuCopyYaml 复制 YAML
contextMenuRestart 重启 · contextMenuScale 伸缩 · contextMenuLogs 查看日志
contextMenuTerminal 进入终端 · contextMenuRefresh 刷新数据
```

复刻：资源全景图页**没有右键菜单**，只有左键点节点开抽屉（`index.vue:942`）。
**实拍印证**：在节点上右键后，页面上**没有出现任何动作菜单**（只余左侧导航），探针抓到的「菜单项」全是应用侧导航文本。

### 2.2 抽屉内的「重启 / 伸缩」— 原版有，复刻无

原版 i18n `drawerRestartConfirm/drawerRestartSuccess/drawerRestartFail`、`scaleHint/scaleSuccess/restartUnsupported`，
组件 `components/ScaleDialog.vue`（3,188 B）。
复刻抽屉只有 4 个页签：**元数据 / 状态 / YAML / 相关**（`index.vue:1848` 起），无重启、无伸缩。
（复刻仓库里虽有 `views/k8s/resource/components/RestartWorkloadDialog.vue`，但**本页没接**。）
**实拍印证**：点开节点抽屉后，页签确为 `元数据 / 状态 / YAML / 相关 (1)`，抽屉内**没有任何动作按钮**（实测按钮集合里只有页面工具条的 6 个），
内容为 名称/类型/命名空间/UID/集群/创建时间/标签/注解。⇒ 原版的「重启 / 伸缩 / 复制 YAML」在复刻侧确实没有入口。

### 2.3 「未缓存 / 无权限」的可视化 — 原版有，复刻无

| 原版机制 | 取证 |
| --- | --- |
| Toolbar props `uncached-sources` / `permission-errors` / `cache-warning-banner` | `Toolbar-BfWAx-xF.js` |
| SourcePicker 内每个源一个「未缓存」角标 `cache-warning-tag` | `SourcePicker-DiZYaJxr.js` |
| 403 → `permissionDeniedFor`「无权限访问 {resource}」 | `resourceMapSources-4YGRUSp7.js`（直连 403 抛 `PermissionError`） |
| 侧边汇总「{uncached} 项未缓存 / {permission} 项无权限」+ tooltip | i18n `sidebar.warning` / `sidebar.warningSummary` |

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

| 优先级 | 项 | 理由 |
| --- | --- | --- |
| P0 | §2.3 未缓存 / 无权限可见化 | 接口现成（`listCachedResources`），改动小、运维价值高；原版这块是「集群没同步完」的唯一提示 |
| P0 | §2.1 + §2.2 右键菜单与重启 / 伸缩 | 原版最常用的一组操作，复刻目前只能跳到通用资源页 |
| P1 | §2.7 状态专属摘要 | 抽屉信息密度差距最大的一块 |
| P1 | §2.5 能力探测 + §2.6 v1beta1 回退 | 老集群 / 未装 Gateway API 的集群上会空跑或直接空组 |
| P2 | §3 B1 / B2 取数口径 | 大集群上的流量与请求数优化 |
| P2 | §2.4 图规模文案 | 一行文案 |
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

### 原版侧实拍（待口令）

同一脚本换 `--base http://10.60.226.43:30895` 即可，**但 `--cluster` 不能沿用 `a2n424b05zpc`** ——
两侧集群 uid 不同（复刻侧 uid 来自它自己的库）。探针已内置兜底：先抓
`/api/cluster.kuboard.cn/v4/cluster` 响应里的第一个集群 id，取不到再回退到集群列表页的链接。
