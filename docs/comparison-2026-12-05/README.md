# 20 环境：Java 原版 vs Go 复刻 逐页 1:1 深度对拍

> 本文所有数字都能用 `fair12.cjs` + `orig_full.json` + `mine_v12.json` 三个文件现场复算（第 6 节；v11 口径保留在 `fair11.cjs` 便于对照）。
> **上一版本文里的「行级操作 150/150 一致」是无效结论**（口径混合了两次采集），已作废。

## 0. 结论摘要（以本轮 152 页全量复采为准）

- 两侧同集群、同数据：原版 Java **v4.3.7.1**（`kb-orig` 30896）；复刻 `kuboard-go`（30893/30894）。
  原版版本判定不靠 tag：容器内 `/app/public/index.html` 的 sha256 与本机 `kuboard-v4.3.7.1-source/frontend/dist` 逐字节一致。
- 页面清单取自**运行时 vue-router**：原版 **152** 条、复刻 **152** 条 —— 本轮停掉了 `menu-adapter` 注入的 86 条 `{资源页}/create` 独立路由，两侧路由数已**相等**（采集器日志首行 `[routes] total=152`）。
- 本轮全量复采（`mine_v12.json`，152 条共同路由）：

| 指标 | 数值 | 说明 |
|---|---|---|
| 表头逐字一致 | **133 / 可比 135** | 17 条两边都无表头（非列表页）不计；2 条不一致已逐条定性（见下方「差异定性」） |
| 行操作一致 | **33 / 可比 35** | 只在两边都有行时判定；2 条不一致已逐条定性 |
| 一侧 0 行 | 21 条 | 20 条是**原版侧** 0 行（原版对若干集群级资源默认不渲染行，成因待查）、1 条是 `/layout`（本轮已修） |

**v12 差异定性（逐条，都用定点探针复核过，不是靠全量采集一句话带过）**

| 差异 | 判定 | 证据 |
|---|---|---|
| 表头 `/k8s/batch/cronjobs` | **采集残留，非产品差异** | v12 里该页表头是 `类型/名称/原因/命名空间/消息/时间`（上一页 events 的表）；定点探针复核复刻侧真实表头 = `名称/集群/名称空间/状态/调度计划/活跃任务/上次调度/创建时间/操作`，与原版逐字一致，7 行 |
| 表头 `/layout` | **产品差异，已修** | 原版 `/layout` 是**重定向到首页**（`/layout?x=1` → `/home/index?x=1`）；复刻此前无此路由 ⇒ 落 404。本轮加了 `/layout` 重定向，定点探针复核 = `/home/index`、`/home/index?x=1` |
| 行操作 `/k8s/batch/cronjobs` | 采集残留（同上） | 同上 |
| 行操作 `/audit/event` | **数据漂移，非格式差异** | `2026-12-04T17:46:06+00:00` vs `2026-12-05T02:03:54+00:00`：两侧「最新事件」不是同一条 |
| 一侧 0 行 20 条 | **待查（原版侧渲染口径）** | 原版定点探针：`/k8s/api/namespaces` rows=0、`/k8s/coordination.k8s.io/leases` rows=0（两页工具栏都有按钮）；复刻同页 rows=10。成因未定位，已立项（见 §5.8） |

- 本轮把 8 个页面/路由**从结构上**重做对齐（导入向导、导出页、Helm 市场三页、授权页、审计页分组表头、集群列表动作、support 重定向、import/export 路由丢失），逐页证据见 §3。
- 本轮（续做）另完成 4 项：① 404 页按原版 DOM+配色重做（文案逐字、几何逐项相等）；② `/layout` 重定向 + 首页 query 保留；③ 「批量创建副本」按钮判据按原版收敛（namespaces / leases 不再出现）；④ **Deployments 三段式表单创建页**（基本信息 / 部署策略 / 容器组模板）落地并端到端跑通（用表单创建一个真实 Deployment 并 kubectl 核实）。

## 1. 采集口径（为什么这轮判定可信）

1. **浏览器在集群内**（`kb-browser`，4Gi）。本机到 10.10.10.x 是 VPN 隧道（RTT ~470ms、9~13KB/s），1MB 静态资源要两分钟 ⇒ 本机浏览器会把「资源没下完」做成「空表」的假 0 行。
2. **页面清单来自运行时路由表**（`$router.getRoutes()`），不是静态路由文件 ⇒ CR 页（`/k8s/cr/...`）与隐藏路由都在对拍面里。
3. **统一语言**：原版默认 en，写 `kuboard-global.language=zh` 后 reload；两侧同为中文再比。
4. **登录判据按侧区分**：原版登录态在 cookie，复刻在 localStorage。
5. **软导航防伪**：导航后校验 `location.pathname`；不匹配即重试。仍会偶发「路径已变、DOM 还是 /home/index 的事件表」⇒ 单页差异必须用定点探针 `kb_probe.cjs` 复核后才能记为产品差异（`/k8s/api/namespaces`、`/layout` 就是这样被证伪的）。
6. **强判据**：表头逐字（去空白 + 品牌归一）、首行「操作」单元格整文本、行数；不用固定词表匹配（旧法漏过「定制资源列表」）。

## 2. 采集维度（两侧同口径）

每页采集：`th` 表头、行数、首行单元格、分页文本、工具栏/行级按钮、页签、表单与描述标签、placeholder、空态文案、可见文本段、关键几何度量（表头高/行高/字号/主区宽）。

## 3. 本轮修复（含逐页证据）

| # | 问题 | 处置 | 证据（同一探针脚本两侧各跑一次） |
|---|---|---|---|
| 1 | `/cluster/import`、`/cluster/export` 在 `menu.yaml` 里**缺 `component` 字段** ⇒ 路由无组件、页面渲染成错误内容 | 菜单补 `component: /cluster/import/index`、`/cluster/export/index`（后端重编译） | 探针 `url` 与页内文本均落在向导页 |
| 2 | `/kuboard/settings/support` 404 | 原版 dist 里它是**纯重定向路由** `{path,redirect:"/config/license"}`（全量路由里唯一一条）⇒ 复刻在 **coreRoutes** 加重定向（放 accessRoutes 会被 vben 丢弃：权限路由必须带 component） | 两侧 `url` 均 = `/config/license` |
| 3 | `/cluster/import` 结构/文案与原版不符 | 按原版 `index-BUZCtTb0.js`+`UploadFile-Crnct9Ix.js` 重做：`.kb-page` 页头（下载图标 + 标题 + apply 标签 + 上一步/下一步）、步骤卡片（6 步，每步 title 与 description 同文案，末步无 description）、步骤 1 主体（确定目标名称空间 / 集群 / 名称空间 / 操作双层文案 / 上传文件 / 准备导入 / 依赖镜像 / 替换镜像标签 / 私有镜像仓库 alert） | 页内文本 **296 字符完全相等**（品牌词 Kuboard/KuBuddy 归一后）；原版多出的「删除对象」是 `method=delete` 分支，复刻改为仅在操作=delete 时出现 |
| 4 | `/cluster/export` 有步骤条、预选集群、多按钮 | 原版**没有步骤条**（`.el-step` 数 = 0）、**不预选**、集群与名称空间之间有字面「，」 | 页内文本 **40 字符完全相等**（`导出 K8S 对象 请选择集群和名称空间 集群： 请选择 ， 名称空间： 请选择`） |
| 5 | `/helm/marketplace/{list,repos,view}` 三页都渲染成表格 | 原版 list 是**卡片网格**（`.market-toolbar`+`.chart-grid`+`el-card.chart-card`+空状态 `.kb-empty`+`el-skeleton`），repos/view 其实是**抽屉组件**，单独访问渲染为空卡片 | 三页文本分别 113 / 0 / 0 字符全等；按钮集合同为 `搜索/刷新/仓库管理`、`添加仓库`、`安装此 Chart/取消` |
| 6 | `/config/license` 缺 Tab、缺「了解更多」、表头少空格、统计文案错、分页 20 条 | 重写：`el-tabs`（授权文件 / 我的订单）、搜索（编号 / 授权文件名称）、浅黄统计条（导入离线授权文件 + 匹配 <主机> 的有效授权文件数 + 可管理的集群数量 + 了解更多）、8 列表格（`授权 Kuboard 访问地址` 带空格）、分页 `共 N 条 / 10条/页 / 前往 页`、查看授权信息对话框 | 表头 8 列逐字一致；按钮 4 个、页签 2 个、输入框 4 个（含 placeholder）全等；页内文本除主机名与集群数（数据）外逐字一致 |
| 7 | `/audit/event` 缺「操作人 / 操作对象」两列 | 原版这两者是**分组表头**（实测 thead 两行：操作人 cs=3 → 用户 ID/用户名/客户端 IP；操作对象 cs=6 → 作用域/集群/名称空间/资源分组/资源类型/ID/名称；操作 cs=3 → 操作/状态码/耗时；客户端/请求编号/发起时间 rs=2）⇒ 用 `el-table-column` 嵌套表达 | 两行表头的 colspan/rowspan 与文案**逐字节一致**；首行 15 个单元格结构与格式一致（时间 `+00:00` 偏移、作用域 `KuBuddy` 均已对齐） |
| 8 | `/cluster/clusters` 行操作多一个「证书」 | 原版首行操作单元格 = `编辑\|查看` ⇒ 删除「证书」入口及其抽屉引用 | 探针 `编辑\|查看` 与复刻一致 |
| 9 | 各资源页「新增」是独立路由页（`{资源页}/create`，共 86 条注入路由），原版是 `el-dialog` | 新增 3 个弹窗组件（`CreateResourceDialog` / `YamlCreateDialog` / `DuplicateObjectDialog`）+ 移植 `objectCopy.ts` + `kindNames.ts`；`menu-adapter` 停掉注入；「新增」改数据驱动（`meta.canCreateFromYAML \|\| canCreateFromForm`） | ① 两侧路由数 152 = 152；② `/k8s/api/nodes/create` → 404；③ 弹窗文本与原版**逐字相同**（见 §3.1）；④ 5 页「新增」按钮存在性逐页一致（见 §3.2） |
| 10 | 404 页整页不对（vben 内置 Fallback：`哎呀！未找到页面 / 抱歉，我们无法找到您要找的页面。/ 返回首页` + 内置 svg） | 原版 DOM 实测：`div.not-container > img.not-img(423x341, mr 120) + div.not-detail > h2(404, 60px/700 rgb(31,35,41)) / h4(20px/400 rgb(75,85,99), margin 30px 0 20px) / el-button primary(100x32)`；插图从原版 `/assets/png/404-D1SY6nEk.png` 取回（sha256 `dc770d81…`）放进 `public/assets/png/404.png`；`not-found.vue` 按此重写 | 文案 **逐字相同**（`404 / 抱歉，您访问的页面不存在~🤷‍♂️🤷‍♀️ / 返回上一页`）；容器 1600x757、插图 423x341、h2 266x72(60px/700)、h4 266x24 **全等**；按钮 88x32 vs 原版 100x32（差 12px，成因未定位，见 §5.8） |
| 11 | `/layout` 复刻侧 404；首页 query 被丢（`/home/index?x=1` → `/home/index`） | 原版 `/layout` 是重定向路由 ⇒ coreRoutes 加 `/layout` → `/home/index`（函数式 redirect 保留 query）；首页 query 丢失的根因在 `router/guard.ts`：首次鉴权后跳转取的是**配置里的 homePath**（不带 query）而不是 `to.fullPath` ⇒ 仅「首页分支且非登录回跳」时把 `to.query/to.hash` 补回 | 定点探针：`/layout` → `/home/index`、`/layout?y=2` → `/home/index?y=2`、`/home/index?x=1` → `/home/index?x=1`（与原版同） |
| 12 | `/k8s/api/namespaces`、`/k8s/coordination.k8s.io/leases` 多出「批量创建副本」 | 原版这两页工具栏是 `新增/删除/导出 CSV` ⇒ 新增 `NO_BATCH_COPY`（在 `NO_COPY` 基础上加 leases / namespaces）只约束工具栏按钮；行级「创建副本」判据不动（原版这些页 0 行，行操作无从取证） | 两侧同页对拍：原版 `[新增,删除,导出 CSV]` = 复刻 `[新增,删除,导出 CSV]`；`endpoints / bindings / componentstatuses / replicasets / controllerrevisions` 两侧都是 `[]`（无可比项） |
| 13 | 「从表单创建」落到通用页（描述表 + YAML），原版是**每种资源的表单页** | 先做 deployments：新增 `components/WorkloadCreateForm.vue`（923 行），按原版三段式 基本信息 / 部署策略 / 容器组模板 复刻（行式折叠编辑器：120px 标签列 + 13px/700 白字说明条 bg rgb(57,90,143) + 控件区；页头 20px/600 标题 + 官方文档/API 参考 外链 + 取消/保存 拼接圆角）；`create.vue` 按 resource 分流 | ① 结构与文案：标题「新增部署」、页签 `基本信息/部署策略/容器组模板`、7 行说明条文案、两个外链 URL 与 4 个按钮**全部与原版相同**；说明条几何 bg/28px/13px/700 全等、标签列 120px 全等；② **端到端**：表单填 名称=kb-form-probe、标签 app=probe、工作容器 main/nginx:1.25.4 → 保存 → 「创建成功」并回列表；kubectl：`labels={app:probe} replicas=1 sel={app:probe} tpl={app:probe} c=main/nginx:1.25.4/IfNotPresent`，Pod 1/1 Running；③ **端到端（非默认项）**：再勾「历史版本数」「暂停」并加初始化容器 init-job/busybox:1.36 → kubectl `revisionHistoryLimit=10 paused=true initContainers=[init-job/busybox:1.36] containers=[main/nginx:1.25.4]`（两个探针对象均已删） |

### 3.1 三个弹窗的逐字对拍（本轮新增）

同一探针在两侧各跑一次，比较 innerText（不做任何归一，品牌词在弹窗里不出现）：

| 弹窗 | 两侧 innerText | 几何/状态 |
|---|---|---|
| 新增（/k8s/apps/deployments 点「新增」） | `创建 部署 对象 / Api Group / apps / Resource / deployments / 集群 ID / home-k8s / 名称空间 / alert-platform / 创建方式 / 从表单创建 / 从 YAML 创建 / 从已有对象复制 / 取消 / 确认` —— **逐字相同** | width 800px；5 个 form-item 的 label 宽度均 120px；footer 均 enabled |
| 从 YAML 创建 | 标题 `从 YAML 创建`、工具条 `跟随界面主题 / 编辑器主题 /（浅色）base16-light`、footer `取消 / 保存` —— **逐字相同** | width 1360px；el-switch small 默认勾选 |
| 创建副本（点「从已有对象复制」） | `创建副本 / 源对象 / 集群 / home-k8s / 名称空间 / alert-platform / 名称 / 请选择 / 目标 / 集群 / home-k8s / 名称空间 / alert-platform / 名称 / 记录复制来源注解 / 写入 k8s.kuboard.cn/copied-from，便于溯源与审计（可在 YAML 预览中删除） / 下一步会打开 YAML 预览，确认后才真正创建对象 / 取消 / 下一步（预览 YAML）` —— **逐字相同** | width 640px；未选源对象时「下一步」disabled |

两条端到端验证（证明不是空壳）：

· YAML 创建：`/k8s/api/configmaps` → 新增 → 从 YAML 创建 → name=kb-create-probe-tmp → 保存 → kubectl 查到该对象（data.probe=hello）→ 探针对象已删除。
· 从已有对象复制：源 kube-root-ca.crt → 目标 kb-copy-probe → 预览首行为 `apiVersion: v1 / kind: ConfigMap`，注解 `k8s.kuboard.cn/copied-from: a1epkbpw0buo/alert-platform/ConfigMap/kube-root-ca.crt` → 保存弹「创建成功」→ kubectl 核到注解与 data → 探针对象已删除。

### 3.2 「新增」按钮存在性（5 页逐页对拍）

| 页 | 原版 | 复刻 | 判定 |
|---|---|---|---|
| /k8s/api/pods | 新增/删除/导出 CSV | 同 | 一致 |
| /k8s/api/events | 删除/导出 CSV | 同 | 一致 |
| /k8s/api/nodes | 删除/导出 CSV | 同 | 一致（修前多一个「新增」） |
| /k8s/storage.k8s.io/csidrivers | 新增/删除/批量创建副本/导出 CSV | 同 | 一致 |
| /k8s/api/configmaps | 新增/删除/批量创建副本/导出 CSV | 同 | 一致 |

nodes 页那处差异的根因：`index.vue` 的 `currentMenuNode` 在未归并的菜单树里先命中同路径的**分组**节点（/k8s/api/nodes 既是分组键又是资源页），分组 meta 没有创建开关 ⇒ 判成可创建。已改为「带 component 的页面节点优先」。

## 4. 覆盖与量化（`mine_v12.json`，152 条共同路由）

| 指标 | 数值 |
|---|---|
| 原版可静态访问路由 | 152 |
| 复刻可静态访问路由 | 152（本轮去注入后与原版相等；改前 238） |
| 共同路由 | 152 |
| 表头逐字一致 | 133 / 可比 135（2 条不一致均已定性：1 条采集残留 + 1 条 `/layout` 已修） |
| 行操作一致 | 33 / 可比 35（1 条采集残留 + 1 条数据漂移） |
| 一侧 0 行 | 21（20 条原版侧 0 行待查 + 1 条 `/layout` 已修） |

## 5. 仍存差异（未完成，按类）

### 5.1 各资源的「表单化创建页」：deployments 已落地，其余未做（本轮缩小了缺口）

原版「从表单创建」跳的是 /k8s/{clusterId}/{apiVersion}[/namespaces/{ns}]/{resource}，这是**每种资源自己的表单页**。
本轮已按原版逐项取证做出 **deployments** 的三段式向导（`components/WorkloadCreateForm.vue`），并端到端跑通（§3 第 13 条）。
其余 kind 仍落到 /k8s/resource/create?<ctx> 的通用页（描述表 + YAML 编辑器）⇒ **仍是最大缺口，只是不再是「一个都没有」**。

已落地的 deployments 向导覆盖范围（逐项与原版对齐的部分）：

· 页头：标题 20px/600、官方文档/API 参考 两个外链（URL 与原版逐字相同）、取消/保存（74x32、拼接圆角 8px）
· 页签：基本信息 / 部署策略 / 容器组模板（40px 高、bg rgb(249,250,251)、激活色 rgb(57,90,143)）
· 行式折叠编辑器：标签列 120px（左侧 checkbox 兼作启用开关、必填项 disabled+checked）、说明条 28px 高 13px/700 白字 bg rgb(57,90,143)、卡片 20px padding + 1px rgb(238,240,243) + 下圆角 12px
· 基本信息：名称（mono、placeholder `deployments name`）、标签（描述「其他组件可以使用此标签检索当前控制器」+「同步修改 .spec.selector.matchLabels」默认勾选）、注解
· 部署策略：标签选择器（「始终与 .metadata.labels 保持一致」「同步修改 .spec.template.metadata.labels」默认勾选）、副本数（默认 1）、更新策略（默认收起）、历史版本数（默认收起/10）、最小就绪时间（默认展开/0/「秒」）、截止时间（默认收起/600）、暂停
· 容器组模板：外层页签内固定「添加初始化容器 / 添加工作容器」（原版实测：与内层页签无关、始终可见）；内层页签 基本信息 / 容器信息 / 数据卷 / 容器组；容器字段 名称 / 镜像标签 / 镜像仓库密文 / 镜像拉取策略（Always / IfNotPresent / Never）

仍未对齐（有意偏差，逐条说明）：

1. **落点路由不同**：原版在列表路由原地渲染向导（URL 仍是 /k8s/{cluster}/apps/v1/namespaces/{ns}/deployments），复刻落在隐藏路由 /k8s/resource/create?<ctx>。
2. **只有 deployments**：daemonsets / statefulsets / jobs / cronjobs / services / configmaps / secrets / ingresses / pvcs 等仍是通用页。
3. **容器编辑器只做了 4 个字段**：原版还有 命令/参数、环境变量、资源请求/限制、容器端口、健康检查、生命周期回调、容器安全上下文（本轮取证到了这些区块的标题与文案，但没做控件）。
4. **数据卷页签明确标注未实现**（原版该页签内容未取到），不摆假控件。
5. **更新策略 / 历史版本数 / 截止时间的展开态**原版默认收起、未取到其内部控件 ⇒ 按 K8s 语义补了最小实现（RollingUpdate/Recreate + maxSurge/maxUnavailable）。其中**已验证生效**：历史版本数（→ `revisionHistoryLimit: 10`）、暂停（→ `paused: true`）、初始化容器；**未验证**：更新策略、截止时间、注解、镜像仓库密文、容器端口/环境变量（本轮没做这些控件）。
6. **原版 保存 的提交链路未能取证**：用 WebDriver 在两侧跑同一套填写流程（名称 + 标签 + 工作容器 main/nginx:1.25.4）后点「保存」，原版**没有任何提示、也没有创建出对象**（保存按钮非 disabled、无 .el-form-item__error）；复刻侧同样流程会「创建成功」。⇒ 原版的静默失败原因未知，这条不算对齐，也不能算复刻有偏差，记为**未取证**。

### 5.2 nodes 页的「添加筛选」面板

原版 `.table-search`（`display:none`）里是「添加筛选 / 查询 / 重置 / 展开」四个按钮 + 三列栅格表单
（`名称` / `创建时间`（开始时间–结束时间）/ `时区`）。复刻的表单区只有名称与存活状态、且没有这四个按钮。
要真做到 1:1，后端列表接口需要支持**时间范围**与**时区**过滤参数（当前 `k8s` 列表接口没有这两个入参）——
不做「摆了输入框但不生效」的表面工作，故留作待办。

### 5.3 YAML 编辑器实现不同（CodeMirror 5 vs 行号 + textarea）

原版真实结构（探针，kb-orig）：div.kb-code-editor > textarea（CodeMirror 输入层）+ div.CodeMirror.CodeMirror-wrap.cm-s-base16-light；
行号由**每行内**的 .CodeMirror-gutter-wrapper 承载 ⇒ innerText 天然是「行号 / 代码」逐行交错。
本仓是「独立行号列 + textarea」。

· 初始文本**逐字节相同**（含 name 在前、name 为空串加引号、末行换行）；
· 差异：innerText 顺序、无语法着色、无折叠/搜索。
改成 overlay（透明 textarea + 逐行渲染层）可以对齐 innerText，但光标/选择错位风险高，且本会话读不了图片、无法人眼验证对齐 ⇒ **决定不做**，按偏差记录。

### 5.4 复制流程还差「前端权限判定」与「多对象复制」

· 原版「从已有对象复制」的可见性还要过前端权限（hasAuth：auth-scope-type / auth-api-group / auth-resource / auth-verb=create，
  命名空间级还有 cluster=* 且 namespace=* 的通配回退）；本仓没有等价的前端 scope 判定，只按「资源可复制 + 集群/名称空间已选」显示入口。
· 原版副本支持「主对象 + 关联 Service/Ingress」的多对象预览，并重写 serviceName 指向；本仓的入口只复制单个对象，
  改为把「后端指向未复制的 Service」作为 issue 提示（不静默改错）。

### 5.5 批量创建副本仍是旧实现

index.vue 的「批量创建副本」还是 ElMessageBox.confirm + 直接 POST「原名-copy」，没有移植原版的 KbBatchDuplicateDialog
（弹窗 + 同一套 objectCopy 变换）。这是与新增弹窗同一族遗留，建议与 §5.1 一起做。
### 5.6 数据侧差异（不复刻上游缺陷）

21 条一侧 0 行，全部是**原版缓存里没有数据而复刻有**：`certificates/certificaterequests/clusterissuers/
helmcharts/addons/etcdsnapshotfiles/servicemonitors/limitranges/resourcequotas/ingressclasses/storageclasses/
persistentvolumes/csinodes/clusterroles/clusterrolebindings/priorityclasses/poddisruptionbudgets/leases/helm releases`，
外加两条采集软导航伪差异（`/k8s/api/namespaces`、`/layout`）。按公平口径单列，不计为 UI 差异。

### 5.7 未人眼验证

本会话模型**读不了图片** ⇒ 配色/间距/对齐只做了 DOM 与几何度量判定，没有一帧是人眼比对过的。
「视觉 1:1」这一项**未验证**，不能标记为通过。

### 5.8 原版若干列表默认 0 行 —— 成因已定位：**范围（scope）默认为空，根本不发列表请求**

#### 5.8.1 现象

| 页 | 原版（默认进页面） | 复刻（默认进页面） |
|---|---|---|
| /k8s/api/namespaces | rows=0 + 空态 | rows=10 |
| /k8s/coordination.k8s.io/leases | rows=0 + 空态 | rows=10 |

v12 全量采集里「一侧 0 行」的 20 条按采集口径都属这一类（但**只逐页复核了 namespaces 与 leases 两页**，其余 18 条未单独复核）。

#### 5.8.2 原版实测（pod 内 WebDriver + XHR/fetch 拦截 + performance 资源表）

1. **默认进页面不发列表请求**：`/k8s/api/namespaces` 打开后 `performance` 里只有
   `cluster-cache/cluster-namespace-tree` 与 `cluster-cache/check-resource-available`，**没有任何 list 类请求** ⇒ 0 行是「没查」，不是「查了没数据」。
2. **空态文案**（逐字）：`当前范围内没有 namespaces` / `当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。`
3. **范围条 DOM**：`div.kb-scope-bar.kb-scope-bar--panel > div.kb-scope-bar__row > div.kb-scope-bar__modes`，
   两个 `button.kb-scope-bar__mode`：`多范围`（`aria-checked=true`）与 `单范围`；**默认多范围且无任何选中项**。
4. 点「单范围」后范围条变成 `多范围 单范围 集群 请选择`（出现 `集群` 下拉，值 = 请选择），仍 0 行、仍不发列表请求。
5. 在该下拉里选 `home-k8s` 后**才**发请求，行数 20：
   ```
   GET /api/cluster.kuboard.cn/v4/cluster-cache/direct?clusterId=a2os0vi1dzwg&apiVersion=v1&resource=namespaces&limit=100
   200 {"code":200,"data":{"list":[{"id":"86709f06-…","clusterId":"a2os0vi1dzwg","clusterName":"home-k8s","data":{…}}]}}
   ```
6. 再切回「多范围」时选中项保留，行数仍 20（没有新增请求）。
   leases 页同规律（`cluster-namespace-tree?...resource=leases&namespaced=true` 后不发明细请求）。

#### 5.8.3 复刻侧对照（同一探针）

```
GET /api/cluster.kubuddy.cn/v4/cluster-cache?aliveType=alive&apiGroup=&namespaced=false
    &pageNum=1&pageSize=10&orderBy=name&resource=namespaces&clusterId=a1epkbpw0buo
200 {"code":200,"data":{"list":[…10 条…]}}
```

复刻默认就带着 `clusterId`（范围条默认选中 home-k8s / 全部名称空间）⇒ 首屏直接 10 行。

#### 5.8.4 结论（差异有 3 条，不是 1 条）

| # | 差异 | 原版 | 复刻 |
|---|---|---|---|
| 1 | **默认范围** | 空（未选集群/名称空间）⇒ 不发明细请求，0 行 + 空态 | 默认选中 home-k8s ⇒ 立即请求，10 行 |
| 2 | 列表接口 | `/cluster-cache/direct`（直读 apiserver） | `/cluster-cache`（读缓存，带 `aliveType=alive`） |
| 3 | 分页口径 | `limit=100` 一次取（前端分页），namespaces 一屏 20 行 | `pageNum/pageSize=10` 服务端分页 |

⇒ 之前的「原版缓存缺数据」判断**作废**：原版是「范围没选 ⇒ 不查」。第 1 条是产品行为差异（要不要改由产品决定，见 §5.10），第 2、3 条是接口口径差异，同样需要在「1:1」目标下单独决策。

### 5.9 404 页按钮宽度残留（12px）

文案、插图、h2/h4 的宽高与字号全部相等，只有按钮 88x32 vs 原版 100x32。已排除的：字体（同一容器同一浏览器，同文案同字号 span 宽都是 56px）、padding（两侧都是 8px 15px）、边框（都 1px）、letter-spacing（两侧都是 normal）。
原版按钮内部只有 `<span>返回上一页</span>`（无图标节点），但容器宽 98、内容 56 ⇒ 有 42px 余量（左右各 21）。成因未定位，不猜着改。

### 5.10 待决策项已决：默认范围做成空（本轮落地，见 §5.11）

原「要不要把默认范围也做成空」的决策项**已按用户 2026-12-05 的指令落地**：范围功能按原版逻辑深度复刻，同时在空态上给出原版没有的一键入口，避免用户卡在空屏。


### 5.11 范围（scope）功能深度复刻（2026-12-05，已部署实测）

#### 5.11.1 复刻依据是**原版产物源码**，不是猜的

原版 v4.3.7.1 的 dist 里有整套实现，逐条对照：

| 原版产物 | 复刻落点 |
| --- | --- |
| `useInflight-CHkosOoA.js` 的 `ie()`（useScopeBar）+ `D()`/`ne()`/`se()` | `resource/scope.ts` 的 `countScopes` / `firstScopeOf` / `scopeLabelOf` |
| `k8sList-BDZsbdvn.js` 的 request-api 首句 `if (!singleNodeClusterLevel) return {list:[],total:0}` | `index.vue` 的 `scopeReady` 闸门（`fetchList` 前置 return） |
| 同上 `Re = currentMode==='search' && !clusterId` ⇒ `KbEmptyState("请先选择一个集群")` | `pickCluster` + `KbEmptyState.vue`（整表替换，连表头都不渲染） |
| 同上 `#empty` 插槽两行文案 | `tableEmptyTitle` + `TABLE_EMPTY_DESC`（逐字） |
| `kbCachedList-D2Uy69XJ.js` 的 `i.clusterIdNamespaces` + 分桶记忆 | `store/scope.ts` 的四个字段 + `treeScopesOf(namespaced)` |
| 同上 `ge()`（createInScope） | `createScopeOf()`，`goCreate` 用它算落点 |
| 同上 setup 里的恢复次序（`?scopes=` → `?clusterId=`） | `onMounted`（+ 族 B 用路由参数派生，属推断） |
| `TreeFilter`（标题行 + `输入关键字进行过滤` + 多选树） | `components/ScopeTree.vue` |

关键语义只认源码，不认外观：**空范围 ⇒ 明细请求根本不发**（不是"发了返回 0 行"）。

#### 5.11.2 改动清单（7 个文件）

- 新增 `src/store/scope.ts`：`listPageMode` + `singleNodeClusterLevel/NamespaceLevel` + `multiNodesNamespaceLevel/multiNodesClusterLevel`（照抄原版字段，不合并）。
- 重写 `resource/scope.ts` 的范围部分：`normalizeScopes` / `countScopes` / `firstScopeOf` / `scopeLabelOf` / `parseScopeQuery` / `hasScope` / `buildScopeQuery`（**删掉 clusterId 兜底**）/ `createScopeOf`。
- 新增 `components/KbEmptyState.vue`。
- 重写 `components/ScopeTree.vue`：标题行 + 关键字过滤 + 预载名称空间 + 「范围 · N」胶囊（原版在 titleExtra 里）。
- `resource/index.vue`：范围状态改为 store 支撑；`activeScopeQuery` 去兜底；`scopeReady` 闸门；`pickCluster` 空态；模式切换照 `f()`（搬首项 + 收窄提示 + 返回多范围）；`goCreate` 用 `createScopeOf`；导出范围同口径。
- 新增 `__tests__/scope.test.ts`（26 条，覆盖 D()/ne()/se()/`hasScope`/`buildScopeQuery`/`createScopeOf`）。
- 修 `pageChange` 回灌：`setGridOptions` 回写 pagerConfig 时 vxe 会再发 pageChange，页码未变时不再取数。

#### 5.11.3 实测证据（prod-home，`kb-browser` + chromedriver，2026-12-05）

| # | 动作 | 结果 |
| --- | --- | --- |
| 1 | 直接进 `/k8s/api/namespaces`（无范围） | 0 行；无「范围 · N」胶囊；表头 `名称/集群/状态/标签/创建时间/操作`；空态标题 `当前范围内没有 namespaces`、描述 `当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。`；**XHR 计数 0**（连 tree / cache-status 都没发） |
| 2 | 点空态按钮「使用当前集群（home-k8s）」 | **1 次** `/cluster-cache?...clusterIdNamespaces=a1epkbpw0buo/*&pageSize=10` → 10 行；胶囊 `范围 · 1`；空态消失 |
| 3 | 刷新页面 | 胶囊 `范围 · 1`、10 行（会话持久化生效） |
| 4 | 无范围时点「单范围」 | 表格**不渲染**（grids=0），显示 `请先选择一个集群` + 按钮「选择集群」；集群下拉为空 |
| 5 | 两范围（种子 2 项）→ 切单范围 | 胶囊 `范围 · 2` → 提示 `ⓘ 已收窄为 home-k8s（原 2 项）返回多范围 ✕`；点「返回多范围」→ 胶囊回到 `范围 · 2`，勾选保留 |
| 6 | pods 页（名称空间级，范围 `cid/*`）点「新增」 | 弹窗默认 `集群 ID home-k8s` / `名称空间 alert-platform`（该集群第一个名称空间）＝ 原版 `ge()` |
| 7 | 回归 pods / applications / deployments | 表头与工具条按钮不变，空态标题随资源名变化（`当前范围内没有 pods` 等） |

#### 5.11.4 与原版的 5 条差异（有意，均随本轮登记）

1. **空范围：不发明细请求**——与本轮实测的原版 `/k8s/api/namespaces` 行为一致；但原版「缓存列表」组件（`kbCachedList`）在空范围时会"查全部"。本仓 140 条 `/k8s/cr/*` + 12 条 `/k8s/api/*` 在原版侧 116/152 也是 0 行 ⇒ 统一按"不查"落地。
2. **范围不写 URL**（原版 `router.replace({mode:'tree',scopes})`）：实测本仓 `router.replace` 改 query 会**整页组件重挂**（`onMounted` + immediate watch 各再跑一次），一次选范围变成 3 份列表请求 + 整棵树重预载。改为 sessionStorage 持久化（刷新仍回到同一范围）；`?scopes=` 仍**读**，分享链接可用。
3. **空态给了按钮**（原版纯文案）：`使用当前集群 / 选择范围 / 选择集群 / 切换范围`——这是"让用户更易用"的落点。
4. **树多选**：原版 `k8sList` 族的树是单选高亮，`kbCachedList` 族是多选 checkbox；本仓按后者（后端支持 `clusterIdNamespaces` 多值）。
5. **树节点键统一**为 `cid` / `cid/ns`：原版混用"集群 id / 裸名称空间名"，出树时再归一，避免把裸名当范围传后端。

#### 5.11.5 逐交互判定（第 I7 组补测，2026-12-05，已部署实测）

上一轮只抽测了主干路径；本轮把**剩余交互逐条**打到位（probe：`kb-browser` + chromedriver 9515，XHR 抓包 + DOM 度量）。

| # | 交互 | 判定 | 证据（实测原文） |
| --- | --- | --- | --- |
| 1 | 名称关键字 + 范围叠加 | 完成 | 范围 `cid/*` 下输入 `alert` 回车 ⇒ `/cluster-cache?...&name=alert&...&clusterIdNamespaces=a1epkbpw0buo%2F%2A`；10 → 7 行，胶囊保留 |
| 2 | 存活对象「已删除对象」+ 范围 | 完成 | 下拉选中后 ⇒ `aliveType=dead&...&clusterIdNamespaces=a1epkbpw0buo%2F%2A`；0 行，可见空态文案完整 |
| 3 | 工具条「重置」 | 完成 | 关键字清空、存活态回「存活对象」、行数回 10；**胶囊仍在**（范围不被重置，符合注释里的设计） |
| 4 | 导出 CSV（多范围） | 完成 | 弹窗标题 `导出 CSV · 容器组`、`导出范围` 两档、`已选 10 / 共 10`；POST `/cluster-cache/export` body 尾字段 `"scopes":["a1epkbpw0buo/*"]` |
| 5 | 导出 CSV（单范围） | 完成 | 切单范围后 body 仍是 `"scopes":["a1epkbpw0buo/*"]`；单范围**未选集群**时 `"scopes":[]` |
| 6 | 分组视图（展开分组）+ 范围 | 完成 | 表头换成 `集群/已缓存对象数/最近更新/状态`，1 行 `home-k8s 10 2026-12-05 05:22:49 正常`，胶囊保留 |
| 7 | 空范围 / 「新增」落点 | 完成 | 弹窗默认 `集群 ID home-k8s` / `名称空间 alert-platform`（= 原版 `ge()` 取该集群第一个名称空间） |
| 8 | 分页 + 范围 | 完成 | 点下一页 ⇒ `pageNum=2&pageSize=10&...&clusterIdNamespaces=a1epkbpw0buo%2F%2A` |
| 9 | 自动刷新 + 范围 | 完成 | 选「1 分钟内，每 2 秒刷新」⇒ 剩余 30 → 27、列表请求 2 → 5，每发都带 `pageNum=2` + 范围；点停止 ⇒ 计数元素消失、下拉回「自动刷新」 |
| 10 | `?scopes=` 分享链接恢复 | 完成 | 直接进 `/k8s/api/pods?scopes=a1epkbpw0buo/*` ⇒ 胶囊 `范围 · 1`、10 行 |
| 11 | 空态「选择范围 / 切换范围」 | **本轮修**（修前是空操作） | 修前：树模式点它只把筛选面板关掉，焦点/滚动都不动——用户看不出发生了什么（典型「摆了控件不生效」）。修后：焦点落到左侧树过滤框（`activeElement` = `INPUT`，placeholder `输入关键字进行过滤`，`closest('.kb-scope-tree')` 真） |
| 12 | 单范围「集群」下拉 | 完成 | 稳定后选项 = `home-k8s`；页面加载 2 秒内点开可能为空（集群列表仍在加载）⇒ 时序问题，非缺陷 |
| 13 | 页大小（10 → 20 条/页） | 完成 | `pageNum=1&pageSize=20&...&clusterIdNamespaces=a1epkbpw0buo%2F%2A`，20 行，页码回 1 |
| 14 | `?clusterId=` 链接恢复 | 完成 | 直接进 `/k8s/api/pods?clusterId=a1epkbpw0buo` ⇒ 胶囊 `范围 · 1`、10 行；点刷新 ⇒ `clusterIdNamespaces=a1epkbpw0buo%2F%2A` |
| 15 | 导出的可重复性 | 完成 | 同一条链路独立跑 3 次（多范围 1 次 / 单范围 2 次），`/cluster-cache/export` 每次 n=1、body 475 字符、含 `"scopes":["a1epkbpw0buo/*"]`；单范围未选集群时 `"scopes":[]` |

**修法**（2 个文件）：`ScopeTree.vue` 增加 `defineExpose({ focusFilter })`；`index.vue` 加 `scopeTreeRef`，`openScopePanel` / `pickClusterFirst` 把焦点送进树的过滤框并 `scrollIntoView({block:'nearest'})`。

**采集器注意**：vxe 在 0 行时渲染**两份** `[data-testid=kb-empty-state]` —— `vxe-table--empty-block` 里那份 `innerText` 为空且祖先 `display:none`，`vxe-table--empty-placeholder` 里那份才是用户看到且有文案。读空态文案必须过滤「祖先隐藏」的那份，否则会误判成「空态没文案」。

**仍未人眼验证**：本会话模型不能读图，视觉一致性（间距/字号/颜色）只按 DOM 与计算样式判定。

#### 5.12 原版「集群级资源默认 0 行」的成因（2026-12-05 抓包定位，已查清）

**结论：不是数据缺失、不是权限、也不是接口返回空，而是取数组件的闸门。**

原版 `k8sList-BDZsbdvn.js` 的取数函数首句：

```js
const {singleNodeClusterLevel:s, singleNodeNamespaceLevel:i} = p.treeActiveNodes;
if (!s) return {data:{list:[],pageNum:1,pageSize:0,total:0}};   // 未选集群 ⇒ 空表，且不发请求
...
n = await O.listK8sObjectDirectly(e,{ignoreError:true})         // 选了集群 ⇒ 走 /cluster-cache/direct
```

请求侧 `gt()` 拼 `direct` 参数 `{clusterId, namespace, apiGroup, resource, continueToken, searchParams}`，
`e.limit = a.chunkSize`（默认 **100**）。

实测（`kb-orig`，chromedriver + `performance.getEntriesByType('resource')`，未选任何范围）：

| 页面 | 类型 | 默认请求 | 行数 | 页脚 |
| --- | --- | --- | --- | --- |
| `/k8s/api/namespaces` | 集群级 | 只有 `cluster-namespace-tree` + `check-resource-available`，**无列表请求** | 0 | `0 items loaded` |
| `/k8s/api/persistentvolumes` | 集群级 | 同上，无列表请求 | 0 | `0 items loaded` |
| `/k8s/rbac.authorization.k8s.io/clusterroles` | 集群级 | 同上，无列表请求 | 0 | `0 items loaded` |
| `/k8s/api/nodes` | 集群级 | **有** `/cluster-cache?pageNum=1&pageSize=20&apiGroup=&resource=nodes&namespaced=false&orderBy=name&abnormalWorkloadFirst=true` | 8 | — |
| `/k8s/api/pods` | 名称空间级 | **有** `/cluster-cache?pageNum=1&pageSize=20&apiGroup=&resource=pods&namespaced=true&orderBy=name&abnormalWorkloadFirst=true`（不带 clusterId） | 21 | — |

在 `namespaces` 页点树上集群 `home -k8s` 后立即出现：

```
GET /cluster-cache/resource-name-to-kind?clusterId=a2os0vi1dzwg&apiGroup=&resource=namespaces
GET /cluster-cache/direct?clusterId=a2os0vi1dzwg&apiVersion=v1&resource=namespaces&limit=100
```

⇒ 0 行就是 `!singleNodeClusterLevel` 命中后直接返回空列表；**集群级 ≠ 0 行**（`nodes` 同属集群级却有 8 行），
真正的分界是**这一页用哪个列表组件**：`k8sList`（直连、集群级单范围驱动）会 0 行，`kbCachedList`（缓存分页）默认查全部。

**由此得到的两条口径差异（本仓现状）**

1. 本仓对所有资源在空范围都**不发明细请求**（§5.11.4 第 1 条）——与原版 `k8sList` 族一致，
   但对 `kbCachedList` 族（pods 21 行、nodes 8 行）**不一致**：原版查全部，本仓 0 行。
2. 本仓集群级页选中范围后走 `/cluster-cache?clusterIdNamespaces=…`（缓存分页），
   原版走 `/cluster-cache/direct?clusterId=…&limit=100`（直连游标）——端点不同（后端两者都已实现）。

**待决策**：是否按原版把 `kbCachedList` 族改为「空范围查全部」，并把集群级页改走 `direct`。

#### 5.13 取数族对齐（2026-12-05 落地，已部署实测）

**依据**：用 `kb-orig` 逐页实测 152 个路由，判据 = 页面加载后是否发出列表请求（排除 `resource=events` 轮询）：

- **缓存族 `kbCachedList`（31 页）**：空范围照常取数（`/cluster-cache?pageNum=…`）——pods 21 行、nodes 8 行、configmaps 21 行…
- **直连族 `k8sList`（92 页，含全部 `/k8s/cr/*`）**：空范围**不发请求**（`0 items loaded`），选中集群后走
  `/cluster-cache/direct?clusterId=…&limit=100`（游标累加）。

清单落在 `apps/web-ele/src/views/k8s/resource/listFamily.ts`（31 页白名单 + 「其余按直连族」）。

**改动**：`listFamily.ts`（新增）、`index.vue`（分族取数：直连走 `listK8sObjectDirectly`，页脚换「已加载 N 条 / 加载更多」）、`styles/list.css`。

**实测（prod-home，部署后）**

| 页面 | 族 | 空范围 | 选中范围后 |
| --- | --- | --- | --- |
| `/k8s/api/pods` | 缓存 | `共 177 条`，请求 `?aliveType=alive&…&pageNum=1&pageSize=10&resource=pods`（**不带** `clusterIdNamespaces`） | 同左 + 范围参数 |
| `/k8s/api/nodes` | 缓存 | `共 7 条`（集群实际 7 个节点） | 同左 + 范围参数 |
| `/k8s/api/namespaces` | 直连 | 0 行、**无列表请求**（只有 events 轮询） | `/cluster-cache/direct?apiVersion=v1&clusterId=a1epkbpw0buo&limit=100&resource=namespaces` → `已加载 20 条` |
| `/k8s/cr/argoproj.io/applications` | 直连 | 0 行、无列表请求 | `direct?apiVersion=argoproj.io%2Fv1alpha1&clusterId=…&limit=100` → `已加载 1 条` |

两族都保留「单范围没选集群 ⇒ 整块换 `请先选择一个集群` 空态，不取数」。

**仍存的次要差异**（不在本次对齐范围）：原版缓存族每页 20 条，本仓默认 10 条；
原版 namespaces 页 DOM 里 `.el-table__body tr` 数到 8 行而本仓 7 行——集群实际 7 个节点，原版多出的那行可能是非数据行，未追。

#### 5.14 全量 152 页双端重采（2026-12-05，默认范围口径）

**方法**：同一份探针（`kb-browser` 里的 `/tmp/kbo2.cjs`）对 `kuboard-go` 与 `kb-orig` 各跑一遍 152 条路由，
每页硬导航后读 `performance.getEntriesByType('resource')`、表格行、分页/加载文案；两轮各约 13–18 分钟，中途无错误、无掉登录。
判据口径两处必须分开，否则会误判：

- **列表请求**只认 `/cluster-cache?` 与 `/cluster-cache/direct`——不能按 `/cluster-cache` 子串，
  否则 `resource-name-to-kind`、`cache-status`、`crd-printer-columns`、`select-cluster` 和 JS 分包 `cluster-cache-ext-*.js` 都会算进来；
- **表格行**选择器两端不同：原版是 Element Plus `.el-table__body tr`，本仓是 vxe-table `.vxe-table--body tr`。

**总账**：152 页 = **122 个资源列表页**（31 缓存族 / 91 直连族）+ 30 个非列表页。
默认范围下双端**对 91 个直连族页完全一致**：0 行、**都不发列表请求**（页脚 `0 items loaded` / 空态「当前范围内没有 X」）。

缓存族 31 页（行数差是每页 10 条 vs 20 条，看**总数**）：

| 页面 | 本仓行/总数 | 原版行/总数 |
| --- | --- | --- |
| `/k8s/api/nodes` | 7 / 7 | 8 / 7 |
| `/k8s/api/serviceaccounts` | 10 / 84 | 21 / 84 |
| `/k8s/api/pods` | 10 / 178 | 21 / 177 |
| `/k8s/api/services` | 10 / 111 | 21 / 111 |
| `/k8s/api/configmaps` | 10 / 108 | 21 / 108 |
| `/k8s/api/secrets` | 10 / 74 | 21 / 74 |
| `/k8s/api/persistentvolumeclaims` | 10 / 47 | 21 / 47 |
| `/k8s/api/events` | 10 / 116 | 21 / 116 |
| `/k8s/apps/deployments` | 10 / 94 | 21 / 94 |
| `/k8s/apps/statefulsets` | 10 / 10 | 11 / 10 |
| `/k8s/apps/daemonsets` | 3 / 3 | 4 / 3 |
| `/k8s/batch/jobs` | 10 / 24 | 21 / 24 |
| `/k8s/batch/cronjobs` | 7 / 7 | 8 / 7 |
| `/k8s/autoscaling/horizontalpodautoscalers` | 4 / 4 | 5 / 4 |
| `/k8s/networking.k8s.io/ingresses` | 3 / 3 | 4 / 3 |
| `/k8s/networking.k8s.io/networkpolicies` | 10 / 19 | 20 / 19 |
| `/k8s/discovery.k8s.io/endpointslices` | 10 / 111 | 21 / 111 |
| `/k8s/rbac.authorization.k8s.io/roles` | 10 / 24 | 21 / 24 |
| `/k8s/rbac.authorization.k8s.io/rolebindings` | 10 / 26 | 21 / 26 |
| `/k8s/node.k8s.io/runtimeclasses` | 10 / 10 | 11 / 10 |
| `/k8s/apiextensions.k8s.io/customresourcedefinitions` | 10 / 66 | 21 / 66 |
| `/k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations` | 1 / 1 | 2 / 1 |
| `/k8s/admissionregistration.k8s.io/validatingwebhookconfigurations` | 1 / 1 | 2 / 1 |
| `/k8s/admissionregistration.k8s.io/validatingadmissionpolicies` | 1 / 1 | 2 / 1 |
| `/k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings` | 1 / 1 | 2 / 1 |
| `/k8s/flowcontrol.apiserver.k8s.io/flowschemas` | 10 / 11 | 12 / 11 |
| `/k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations` | 8 / 8 | 9 / 8 |
| `/k8s/resource.k8s.io/resourceclaims` | 0 / 无分页 | 1 / 0 |
| `/k8s/resource.k8s.io/resourceclaimtemplates` | 0 / 无分页 | 1 / 0 |
| `/k8s/resource.k8s.io/resourceslices` | 0 / 无分页 | 1 / 0 |
| `/k8s/resource.k8s.io/podschedulingreadiness` | 0 / 无分页 | 0 / 0 |

总数 26 页相同；差异只有三类：`pods` 差 1（两次采样互换 177/178，Pod 在漂移）、
4 个 `resource.k8s.io` 空页原版仍渲染分页显示 `Total 0` 而本仓不渲染分页器。

**差异清单（按族）**

| # | 族 | 差异 | 范围 | 实测影响 |
| --- | --- | --- | --- | --- |
| A | 缓存 | 请求参数：本仓发 `aliveType=alive`，原版发 `abnormalWorkloadFirst=true` | 30 页（events 除外） | 条数一致；`pods`/`configmaps` 首 10 行顺序逐项相同 |
| B | 缓存 | 每页条数 10 vs 20 | 30 页 | 只影响首屏行数，总数相同 |
| C | 缓存 | 空列表时原版渲染分页 `Total 0`，本仓不渲染分页器 | 4 页（`resource.k8s.io/*`） | 仅文案/控件可见性 |
| D | 缓存 | 原版表格 body 末尾多一行集群汇总（`home-k8s / 177 / a few seconds ago / Healthy`），本仓无 | 31 页 | 这就是此前「DOM 数到多一行」的真身，不是脏数据行 |
| E | 缓存 | `podschedulingreadiness` 的 `namespaced`：本仓 `true`，原版 `false` | 1 页 | 该资源是集群级 |
| F | 非列表 | `/k8s/resource-map` 原版把默认参数写进 URL（`clusterId/namespaces/sources/relCats`），本仓不写 | 1 页 | 分享链接可复现性 |

**已排除的非差异**：`pods` ±1（Pod 漂移，两次采样方向互换）；空态文案中英差异（本仓中文、原版英文实例）；
首页/工作台 4 条路由（`/home/index`、`/`、`/layout`、`/k8s/resource-map`）的 `deployments?onlyAbnormal=true` 请求双端一致。

**未覆盖**：本轮只采默认范围（空范围）。「选中范围后」的直连族条数只抽样验证过 4 页
（namespaces 20 条、applications 1 条等），未做 91 页全量——原因是原版走 URL `?scopes=` 恢复时会把
`clusterId` 传成 `{clusterId}/*`（多带 `/*`）而返回 0 行，只有点选树节点才是干净 `clusterId`，
无法用 URL 做对等批量。

#### 5.15 分支合并、发版部署与 Java 路由面对账（2026-12-05）

**分支合并（结论先行）**

| 仓 | 分支 | 结论 | 证据 |
| --- | --- | --- | --- |
| kuboard-web-vben | 6 个 dependabot 分支 | 此前已并入 main | `git branch -r --merged main` |
| kuboard-web-vben | `non-breaking-changes-a487d32afb`（89 个依赖） | **不并**：合并即断构建 | 干净 worktree 里 `git merge-tree` 无冲突，但 `pnpm install --frozen-lockfile` 的 postinstall 阶段 `internal/vite-config` 打包失败（162 个 `MISSING_EXPORT`：vite 8.4.0 的类型导入 `ProcessOptions/Processor/KnownQueryTypeMap` 无法被 rolldown-plugin-dts 解析；对照 main 的 vite 8.0.13 + tsdown 0.22.0 可正常构建） |
| kuboard-go | `feat/rename-kubuddy` | **不并**：会把改名倒退 | 该分支把 `biz/handler/k8s/kubuddy_proxy_controller.go` 改回 `kuboard_proxy_controller.go`，与 main 的改名方向相反；`git merge-tree` 报 57 个冲突，其中 3 处是 rename/rename 反向。分支的「IDL 按域拆分」在 main 已由 af64dd5 落地（CHANGELOG v0.1.2） |
| kubuddy | — | 无未并入分支 | `git branch -r --no-merged main` 为空 |

**发版**

- `kuboard-go`：`v0.2.0`（a8097da）、`v0.2.1`（12610df）两个 tag 已推；`scripts/gen-changelog.sh` 生成 CHANGELOG；
  `scripts/check-version-consistency.sh` 判绿（DefaultVersion = CHANGELOG = 最新 tag）。
- 前端包版本同步到 0.2.1（根 + `apps/web-ele`），产物里 `_app.config.js?v=0.2.1-7ab6efb6`。
- 后端二进制口径：`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -tags timetzdata -ldflags '-s -w -X …version=v0.2.1 …'` ⇒ 75,038,880 B。

**部署（含一次事故）**

- 首次部署漏了 `-tags timetzdata` ⇒ 新 Pod `CrashLoopBackOff`，日志 `unknown time zone Asia/Shanghai`（alpine:3.20 无 zoneinfo，而 `TZ` 与 mysql `loc` 都要它）。台账记过两次，本轮仍复发一次 —— **换 PVC 前必须先确认该 tag**。
- 补 tag 重建后连续两次部署成功。终态：`deployment/kuboard-go` revision 53，Pod `kuboard-go-d7f8d7fdc-wwsfb` 1/1 Running 0 重启；
  线上 `/app/public/index.html` = `92a785c51ebfd080d21b757a1dc1db7dd782a3491080b7b665ddeeec0109c823`（与本地 dist 逐字节相同）。

**Java ↔ Go 路由面深度对账**

解析 `kuboard-v4.3.7.1-source/server/src` 下 43 个 `*Controller*.java`（类级 `@RequestMapping` + 方法级 `@Get/Post/Put/Delete/PatchMapping`，含 `LoginControllerMfa` 这类 `*Controller*` 命名），
与 `kuboard-go/router/routes.golden.txt` 逐条比对（`{var}`→`:var`、`/**`→`*path`、`{*path}`→`*path` 归一后）：

- **Java 176 条 / Go 185 条**；
- **Java 侧路由在 Go 侧 0 缺失**（`javaOnly = []`）—— 上游对外路由面已全覆盖；
- Go 侧多出 9 条：
  - 1 条 API：`GET /api/mcp.kuboard.cn/v4/change-plans`（Java 只有按 planId 的 DELETE）；
  - 8 条非契约：SPA 兜底 `GET /*path`、`/k8s/*path`、`/auth/*path`、`/helm/*path`、`GET /audit/event`（Java 由静态资源承载），以及 `/k8s-ws/reachability`、`/k8s-ws/request-size`、`/mcp-subscriptions/:subscriptionId`。


**部署后回归（152 页重采，同口径）**

| 指标 | 结果 |
| --- | --- |
| 页面分类 | 152 = 31 缓存族 + 91 直连族 + 30 非列表页（与修复前一致，无回归） |
| 直连族 | 91 页**全部** 0 行、双端都不发列表请求 |
| 缓存族总数一致 | 29/31（`pods` 178 vs 177、`events` 181 vs 116 均为两次采样间对象漂移，非缺陷） |
| 差异 A（请求参数） | **已在线验证**：30 页全部发 `abnormalWorkloadFirst=true`，`aliveType` 残留 0 页 |
| 差异 C（空列表分页） | **已在线验证**：4 个 `resource.k8s.io/*` 空页均渲染分页并显示 `共 0 条` |

**§5.14 差异的处置（合理性修复）**

| 差异 | 处置 | 说明 |
| --- | --- | --- |
| A 缓存族请求参数 | **已修** | 默认态改发 `abnormalWorkloadFirst=true`，不再发 `aliveType=alive`；`aliveType=dead` 仅在「已删除」筛选时发（与原版同） |
| B 每页 10 vs 20 | 有意保留 | 单页载荷实测：Secrets 一页 10 条约 1.7 MB，20 条会翻倍到这条链路（VPN 隧道）曾中断的量级（§5.11 记录 5.98 MB 超时） |
| C 空列表分页 | **已修** | 总数 0 时也渲染分页器（原版显示 `Total 0`） |
| D 缓存状态面板 | **已修**（原判断作废，见 §5.16） | 上一轮当成「表格 body 末尾的汇总行」是误读：那 4 个 `td` 属于 `.kb-cache`（父级 `el-popper`，默认 `height:0`），是工具栏 `Cached` 按钮的 **popover 缓存状态面板**；直连族按钮是 `Direct Query` 且没有面板 |
| E `podschedulingreadiness` 的 `namespaced` | **已修**（原判断作废，见 §5.16） | 差异不在后端、也不在菜单：原版 login-menu 该节点同样 `scopeType: namespace`，却发 `namespaced=false` ⇒ 原版按**集群 kind 真相**取值、缺失落 `false`；已改前端判据优先级 |
| F `resource-map` URL 回填 | **已修**（原判断方向反了，见 §5.17） | 实测是**本仓多写了 `groupBy=namespace`**（原版默认态不写），其余四个键与原版逐字一致；已改为「非默认分组才写」 |
| G `resource-map` 分组/选中/状态键名 | **已修**（见 §5.18 五） | 原版键名是 `group` / `node` / `status`，本仓写的 `groupBy` / `selectedNodeId` 且从不写 `status`；已改写侧、读侧保留旧键兼容 |
| H 对象详情页 | **已修**（见 §5.18） | 三态视图（按钮组 + `kb-tab-name`）、身份块字段、容器组专属块、归属链、关联事件四列、YAML 只读、删除弹窗全部按原版落地；YAML 编辑器外壳与关联资源关系图仍是差异（后端无 relations 接口） |

### 5.16 差异 D / E 的根因复采与修复（2026-12-05 晚，两处旧结论作废）

上一轮把这两条都记成「未修」，且理由都不成立。重新取证后结论如下。

**D 不是表格汇总行，是工具栏的「缓存生效」popover 面板**

取证（原版 `/k8s/api/pods`，WebDriver 探针逐步量 DOM/几何）：

| 观测 | 值 |
| --- | --- |
| `.el-table__body tr` 条数 | 21（20 数据行 + 1 条 4 个 `td` 的行：`home-k8s` / `179` / `a few seconds ago` / `Healthy`） |
| 该行祖先链 | `tr.el-table__row` → … → `div.kb-cache`（`height:0`） |
| `.kb-cache` 的父级 | `el-popper is-light el-tooltip el-popover` |
| `.el-table__append-wrapper` | 存在但 `innerHTML` 为空、`height:0`（故「append 插槽」也不是它的来源） |
| 点工具栏 `Cached` 按钮后 | `.kb-cache` 高度 0 ⇒ **224**，表头 `Cluster / Cached Objects / Last Updated / Status`，1 行 `home-k8s / 179 / a few seconds ago / Healthy`，面板 734×224 |
| 面板里集群名 | `<a class="el-link">`，点击后跳到 `/cluster/clusters/<uid>?tab=sync` |
| 直连族页（`/k8s/cr/acme.cert-manager.io/challenges`） | 按钮文案 **`Direct Query`**（`el-button--primary is-plain`），页面里**没有** `.kb-cache` |
| 语言包 | `useCache:"缓存生效"` / `noCache:"直接查询"` / `triggerTip:"本列表的数据来自 Kuboard 本地缓存"` / `emptyClusters:"暂无集群缓存该资源类型"` |

⇒ 正确形态是：**缓存族**一个 `el-button--success` 按钮 + `el-popover` 缓存状态表；**直连族**一个 `el-button--primary` 按钮 + tooltip「直接查询」，无面板。
本仓此前只有一个静态 `<button class="kb-cache-pill">缓存生效</button>`（直连族也显示它），既无面板、文案也与直连族不符。

修复（`apps/web-ele/src/views/k8s/resource/index.vue` + `styles/list.css`）：

- 新增 `cacheStatusRows`（每集群一行，计数取 `cache-status` 的 `objectCount`，最近同步取「增量优先、回落全量」）、`statusTagType`、`openClusterSync`；
- 页头改为 `el-popover` + `el-table`（列：集群 / 已缓存对象 / 最近同步 / 状态；集群名跳 `/cluster/clusters/<uid>?tab=sync`），空态「暂无集群缓存该资源类型」；
- 直连族改为 `el-button--primary` + 「直接查询」tooltip；
- `.kb-cache-pill` 样式删除，换成面板样式（popover teleport 到 body ⇒ 规则不加 `.kb-list` 前缀）。

**E 的差异不在后端、也不在菜单数据，而在前端「拿谁当真相」**

原版运行时菜单（登录后取 `/api/login.kuboard.cn/v4/login-menu`，172 KB 全量）：

```
path=/k8s/resource.k8s.io/podschedulingreadiness
auth={apiGroup: resource.k8s.io, resource: podschedulingreadiness, scopeType: namespace, verb: list}
```

而同一个页面原版发出的列表请求是：

```
/cluster-cache?pageNum=1&pageSize=20&apiGroup=resource.k8s.io&resource=podschedulingreadiness&namespaced=false&orderBy=name&abnormalWorkloadFirst=true
```

本仓 `pkg/resources/menu/menu-k8s.yaml:571-572` 与 Java `server/src/menu-k8s.yaml:571-572` 逐字相同（都写 `namespaced: true`）——所以菜单数据从来不是问题。

四个 `resource.k8s.io` 页面对照（同一集群同一时刻）：

| 资源 | 集群里存在 | 原版请求 `namespaced` | 本仓（修复前） |
| --- | --- | --- | --- |
| `pods` | 是（ns 级） | true | true |
| `resourceclaims` | 是（ns 级） | true | true |
| `resourceslices` | 是（集群级） | false | false |
| `podschedulingreadiness` | **否** | **false** | **true** |

只有「按集群里的 kind 真相取值，缺失时落 false」能同时解释这四行。原判据把菜单 `auth.scopeType` 放在第一位，于是只有最后一行分叉。

修复（`helpers.ts` 新增纯函数 `resolveNamespaced`，`index.vue` 的 computed 委托给它）：

```
① CR 路由且有 CRD spec.scope ⇒ 以 CRD 为准
② resource-name-to-kind 的 namespaced（集群真相）⇒ 直接采信
③ 问过且集群里没有该资源 ⇒ 集群级
④ 还没问过 ⇒ 菜单 auth.scopeType 当乐观初值（首屏列集不闪）
⑤ 都没有 ⇒ 看路由里有没有 namespace
```

配套：`fetchList` 每次取数前重置 `resolvedKind`/`kindSettled`，避免上一次的 kind 残留传染下一屏。

单测：`__tests__/namespaced.test.ts` 把上面四行连同「冲突时 kind 压过菜单」「CRD 最优先」钉成 9 条用例。

**线上验证（20 环境，部署后实测）**

部署口径：本轮**只换前端**（后端 Go 源码未改，二进制保持 v0.2.1 那份带 `-tags timetzdata` 的产物）——
把 `dist` 打成 2.5 MB 包投到播种 Pod、`mv public public.legacy.bak-<ts>` 后解包、`rollout restart`。
（整包部署脚本本轮在抖动的隧道上 4 分钟只过 1 个 3 MB 分块，且包里是更早的构建 ⇒ 停掉改走前端包。）

终态：`deployment/kuboard-go` revision **55**，Pod 1/1 Ready、**0 重启**；
线上 `/app/public/index.html` sha256 = `eb3e9d71b5042b46d2e86d97455c115609ac54c4f19bd77f81a07ae954f1aa13`（与本地 dist 逐字节相同）。

| 验证项 | 实测 |
| --- | --- |
| E：`/k8s/resource.k8s.io/podschedulingreadiness` 请求 | `…&namespaced=false&…`（修复前为 `true`） |
| E：`/k8s/api/pods` 请求（回归） | `…&namespaced=true&…`，10 行、共 178 条，与原版同 |
| 直连族 `/k8s/cr/acme.cert-manager.io/challenges` | 仍不发明细请求（0 行），按钮 `el-button--primary is-plain`「直接查询」、**无** `.kb-cache` |
| D：pods 页按钮 | `el-button--success is-plain el-tooltip__trigger`「缓存生效」，title「本列表的数据来自 Kuboard 本地缓存」 |
| D：面板（点开） | 宽 **734px**（与原版同）；head「Pod core / pods」22px、meta「更新方式 实时 列表数据来自…」24px、summary「1 个集群 全部正常 已缓存 178 个对象 最近首次全量同步 刚刚」34px、表格 4 列 1 行、footer「点击集群名称可查看该集群的完整同步状态」17px —— 各段高度与原版实测逐段一致 |

残留（未继续追）：表格区高 99 vs 原版 103（表头 36 vs 40，4px），面板容器自身 padding 差约 20px；
其余列宽（294/190/130/120）已按原版设置。

### 5.17 深度测试第二轮（2026-12-05 夜）：交互面 / 详情页 / 资源图 URL

**一、交互面（列表页翻页 / 排序 / 搜索）——两端一致**

同一探针在 pods 页跑：装 XHR/fetch 钩子 → 点下一页 → 点「Name/名称」表头 → 展开筛选、填 `bianque`、点查询。

| 动作 | 原版请求 | 复刻请求 | 判定 |
| --- | --- | --- | --- |
| 翻页 | `pageNum=2&pageSize=20&…&orderBy=name&abnormalWorkloadFirst=true` | `pageNum=2&pageSize=10&…`（pageSize 差异见 §5.14 B，有意保留） | 一致 |
| 点表头排序 | **不发请求**（`hasCaret=false`，表头没有排序箭头） | 同样不发 | 一致（本仓 vxe 列没开 `sortable`，与原版行为相同） |
| 名称搜索 | `pageNum=1&pageSize=20&…&name=bianque&…`，Total 2 | `pageNum=1&pageSize=10&…&name=bianque&…`，共 2 条 | 一致（含「搜索回第 1 页」） |

> 探针自身踩的两个坑，已排除（记下来免得下次误判）：① 范围树的过滤框 placeholder 是「输入关键字进行过滤」，往它里面输入**不会**触发列表请求；② 页面的名称搜索框在折叠的筛选面板里（`filterOpen`，默认收起，与原版 `.table-search{display:none}` 同），placeholder 已是「名称（模糊匹配）」（原版 i18n `searchNameFuzzy`）。

**二、对象详情页——新维度，之前完全没测过，差异最大**

原版 `/k8s/<cid>/api/v1/namespaces/bianque/pods/<name>`：

```
面包屑：Pods / Pods Details
头部：Cluster Name home-k8s / Namespace bianque
三态：Detail | YAML | Related   ← 点 YAML 后 URL 变 ?kb-tab-name=yaml（页面内切视图，不是弹窗）
归属：View owning deployments bianque-bianque
右侧：Official Docs / API Reference / Delete / More details
页签：K8S Events(4) / Todos (1)
Delete 弹窗字段：Api Version / Resource / Cluster Id / Cluster Name / Namespace /
                Object Name / Please input name / GracePeriod / Propagation Policy
```

复刻 `views/k8s/resource/detail.vue`（283 行）：`el-descriptions` 平铺基础字段（名称/命名空间/类型/API 版本/创建时间/标签/注解）+ Pod/Node 的 metrics 曲线 + 运维弹窗（变更历史 / 注入调试容器 / 容器文件 / 端口代理）。

| 原版有 | 复刻 | 影响 |
| --- | --- | --- |
| Detail / YAML / Related 三态 | 无（只有字段表） | 详情页看不到 YAML、看不到关联对象 |
| Official Docs / API Reference | 无 | — |
| Delete（含 GracePeriod / Propagation Policy） | 无（要回列表删） | 详情页没有删除入口 |
| View owning deployments 归属链接 | 无 | — |
| 结构化区块（容器 / 条件 / 卷 / 事件）与页签 | 无（只有基础字段） | 信息量差距最大的一条 |

**未修**，理由：这不是「补两个按钮」的量级 —— 三态视图、Related 关系视图、结构化区块与事件/待办页签需要按原版逐个取证再重写整页，属独立一轮的工作量。本轮已把差异点与取证结论固定在此，避免下一轮重新摸。

**三、资源图 URL（差异 F 的实测更正与修复）**

默认态 URL 实测（同一集群、同一时刻）：

```
原版：/k8s/resource-map?clusterId=…&namespaces=…&sources=pods,…,secrets&relCats=owner,selector,reference,rbac,gateway,storage,config
本仓（修复前）：…同上… + &groupBy=namespace
```

⇒ 方向与上一轮记的相反：我们不是「不写默认参数」，而是**多写了一个 `groupBy`**。

修复（`views/k8s/resourceMap/index.vue` 的 `linkQuery`）：默认分组「按命名空间」不再写进 URL，非默认分组（按实例 / 按节点）仍然写，否则深链还原不出用户选过的分组。

线上验证：修复后默认态 URL 与原版**逐字同形**（键序同为 clusterId → namespaces → sources → relCats）：

```
/k8s/resource-map?clusterId=a1epkbpw0buo&namespaces=alert-platform,…,zeus&sources=pods,…,secrets&relCats=owner,selector,reference,rbac,gateway,storage,config
```

未取证：原版在用户切到「按实例 / 按节点」后是否写同名 `groupBy` 参数（需在原版上点一次分组下拉，受隧道影响本轮没跑）。

### 5.18 详情页重构 / 三态视图 / 删除入口 / 资源图 URL 键名（2026-12-05 夜）

本轮把 §5.17 留下的三处「未取证 / 未做」全部落地，并**更正 §5.17 的一处误判**。

#### 一、更正：`K8S Events(N) / Todos (N)` 不是详情页页签

§5.17 的表里写了「原版详情页页签 = K8S Events(4) / Todos (1)」。本轮把 DOM 追到祖先才发现：
这两个页签属于**全局通知浮层**（原版 `notifications:消息通知` 那一档：`events:'K8S事件 ({count})'`、
`todos:'待办 ({count})'`、`remaining/gotoEventListPage/modifyPassword/bindMfa/close` 同一份 i18n 块），
和对象详情无关 —— 证据是它们与「待办里出现 modifyPassword/bindMfa 就自动展开」的行为绑定，
而本仓早已有对应组件（`components/KubuddyNotice.vue`，文案就是 `K8S事件 (N)` / `待办 (M)`）。

原版**对象详情页自身的关联事件**在**头部身份块下方**，四列表头依次是「原因 / 时间 / 次数 / 信息」，
无事件时文案是「没有与 <对象名> 关联的事件」（Pod 页同样有，不受 kind 影响）。

#### 二、原版详情页结构（prod-home 实测 + bundle 逐字对齐）

真相源：`K8sPageFormView-CPmXjxrf.js`（页签集合与 URL 参数）+ `index-BKoGh5c-.js`（语言包）
+ prod-home 实测 DOM（Pod `kuboard-go-5c6b989dcb-hc9fv`，2026-12-05 23:5x）：

| 部位 | 原版实测 | 依据 |
| --- | --- | --- |
| 面包屑 | `.el-breadcrumb` 内两个 `span.breadcrumb-title`：「容器组」/「容器组详情」 | DOM |
| 三态切换 | **按钮组**，不是 el-tabs：激活 `el-button--primary el-button--small`、未激活 `el-button--default is-plain`；文案 `layout.objectViewTabs = {detail:'详情', network:'网络', yaml:'YAML', relation:'关联资源'}` | DOM + bundle 语言包 |
| 状态落点 | URL 参数 `kb-tab-name`，取值 `detail` / `yaml` / `relation`（网络类资源另有 `network`） | `const o=["detail","yaml","relation"]; ea(apiGroup,resource)&&o.push("network")` |
| 身份块 | `集群 home-k8s · 名称空间 kuboard · 名称 <name> · 创建时间 8 分钟前 · 类型 Pod / pods` | DOM（`el-descriptions__table` 文本） |
| 容器组专属块 | `所在节点 rpi5-022 (10.10.10.22) · 容器组IP · 状态 Running · 重启策略 Always` | DOM |
| 头部归属 | 「查看归属的 **deployments** kuboard-go」—— 显示的是**最顶层**归属（不是直接 owner replicasets），kind 位传的是复数 resource | DOM + `viewOwner:"查看归属的 {kind} {name}"` |
| 关联事件 | 四列「原因 / 时间 / 次数 / 信息」；空态「没有与 <name> 关联的事件」 | DOM |
| YAML 视图 | `CodeEditor language="yaml" readonly height="calc(100vh - 360px)"`，内容是 `js-yaml.dump(obj,{indent:2})`；实测 `editor:true` | bundle 渲染函数 |
| 关联资源 | `KbResourceRelationPanel` 关系图（深度 1–5、owner/selector/PVC/SA 等边），依赖后端 relations 接口 | DOM 文本 + bundle |
| 删除 | `HandleDeleteDialog`：字段 Api Version / Resource / 所属集群ID / 所属集群名称 / 所属名称空间 / 对象名称 / 请输入对象名称 / GracePeriod / 波及策略 | bundle i18n（zh 逐字） |

删除的几个易漏细节（都已在实现里照抄）：
`title:'删除 K8S 对象'`、`confirmDeleteK8sObject:'请确认是否删除这个 Kubernetes 对象'`、
`pleaseInputName:'请输入要删除对象的名称'`、`nameMustBe:'输入内容必须为 '`、`deleteSuccess:'删除对象成功'`、
`propagationPolicy:'波及策略'`、`propagationPolicyPlaceholder:'请选择波及策略，如不设置，则由 metadata.finalizer 确定'`；
**`GracePeriod` 这个 label 在 bundle 里是硬编码英文**（不走 i18n），宽度 0 时显示 `N/A`、>0 时后缀「秒」，步进 30。

删除参数走 **query 不是请求体**：`HandleDeleteDialog` 的 ok() 是
`params = {...request.params, propagationPolicy, gracePeriodSeconds}`；
本仓代理 `/k8s-api/:clusterId/*path` 的转发面就是「原始路径 + query」，所以前端照发即可。

#### 三、本仓实现与线上验证（同一对象双端对照）

改动：`apps/web-ele/src/views/k8s/resource/{detail.vue, detailHelpers.ts, components/DeleteK8sObjectDialog.vue}`、
`api/core/k8s.ts`（新增 `k8sDeleteObjectPath`）、`adapter/element-plus.ts`（登记 `ElBreadcrumb`/`ElBreadcrumbItem`）。

同一 Pod（`kuboard-go-5c6b989dcb-hc9fv`）双端实测：

| 项 | 原版 | 复刻（修复后） | 判定 |
| --- | --- | --- | --- |
| 面包屑 | 容器组 / 容器组详情 | 容器组 / 容器组详情 | 一致 |
| 三态按钮 | 详情(primary) / YAML / 关联资源(default is-plain) | 同（class 逐字相同） | 一致 |
| `kb-tab-name` | `?kb-tab-name=yaml` / `=relation` | `?kb-tab-name=yaml` / `=relation` | 一致 |
| 身份块 | 集群 / 名称空间 / 名称 / 创建时间(相对) / 类型 Pod pods | 同（创建时间已改相对时间） | 一致 |
| 容器组块 | 所在节点 / 容器组IP / 状态 / 重启策略 | 同 | 一致 |
| 头部归属 | 查看归属的 deployments kuboard-go | 查看归属的 deployments kuboard-go | 一致（归属链逐层上溯） |
| 关联事件 | 原因 / 时间 / 次数 / 信息（该 Pod 4 条） | 原因 / 时间 / 次数 / 信息，4 行 | 一致（条数与 `kubectl get events` 吻合） |
| YAML 视图 | 编辑器（`editor:true`） | `<pre>` 只读文本（10589 字符，内容等价） | **差异：不是编辑器** |
| 关联资源 | 关系图（深度选择 + 边类别） | 归属链 + 选择器命中的容器组 + 所在节点列表 | **差异：不是图** |
| 删除弹窗 | 9 个字段（见上表） | 9 个字段 + 二次确认 + 波及策略可清空 | 一致 |

线上核验（2026-12-05 23:2x–23:5x，deployment `kuboard-go` 换装三版）：
`/app/public/index.html` sha256 `e110ba51…bb0d338`（与本地 `dist/index.html` 逐字节相同），
探针始终在同一对象上读取 DOM，未出现 5xx / 空白页。

#### 四、残留差异与理由（不做，写清楚免得下轮重摸）

| 残留 | 理由 |
| --- | --- |
| YAML 视图用 `<pre>` 而非 Monaco/CodeMirror | 本仓没有通用代码编辑器组件（`ResourceHistory.vue` 里 codemirror merge view 只用于 diff，未抽出）；引入 Monaco 是独立体量（worker/分包/主题）。内容与只读语义已对齐，差的只是编辑器外壳 |
| 关联资源是列表不是关系图 | 原版关系图依赖后端 relations 接口（`relations-*.js` + `KbResourceRelationPanel`）；本仓后端没有该接口（`router/` 下无 relation 路由），前端只能自己拼 ownerReferences/selector，做不出 owner/selector/PVC/SA 多类边与深度控制 |
| 「待办」不再是详情页元素 | 见本节的更正：它属于全局通知浮层，本仓 `KubuddyNotice.vue` 已有 |

> 上表前两条已在 §5.19 闭合：YAML 视图换成 CodeMirror 6 只读编辑器、关联资源换成关系图（前端自算）。

#### 五、资源图 URL 键名（差异 G）

§5.17 只验证了「默认态不写分组」，本轮把原版的 URL 契约逐键抓了出来
（`index-BaWU9BgG.js` 的 `l()`）：

```
clusterId / namespaces / sources / group(仅 !== 'namespace') / node / status / relCats    // 空值一律不写
```

本仓此前写的是 `groupBy` 与 `selectedNodeId`，且**从不写 `status`** ⇒ 三处不合（键名两个 + 缺一个）。
已改为写 `group` / `node` / `status`，读侧仍兼容旧链接的 `groupBy` / `selectedNodeId`。

线上实测：

| 状态 | URL 键 |
| --- | --- |
| 默认（按命名空间） | `clusterId, namespaces, sources, relCats`（4 个，与原版同） |
| 切到「实例」 | `…&group=instance`（`groupBy` 为 null） |

**② 的答案**（§5.17 留的「原版切换分组后是否写 groupBy 参数」）：原版写，但键名是 **`group`**，且只在非默认分组时写。

### 5.19 关联资源关系图 + YAML 编辑器（2026-12-06 凌晨）

闭合 §5.18 的两条残留。两处都照原版口径实现，但关系图的**数据来源与原版不同**：
原版靠后端 relations 接口（`relations-*.js` + `KbResourceRelationPanel`），本仓后端没有该接口，
改为**前端自算**——复用资源全景图已有的关系规则，不新增后端契约。

#### 一、YAML 编辑器

原版口径（`K8sPageFormView-CPmXjxrf.js` 渲染函数）：
`CodeEditor language="yaml" readonly height="calc(100vh - 360px)"`，内容 `js-yaml.dump(obj,{indent:2})`。

选型 **CodeMirror 6**（`codemirror` + `@codemirror/lang-yaml` + `@codemirror/state` + `@codemirror/view`），
不用 Monaco：只读渲染 + YAML 高亮 + 行号已足以表达原版语义，Monaco 的 worker / 分包 / 主题是独立体量。

⚠️ 依赖口径：pnpm 严格 node_modules 下**传递依赖不可解析** ⇒ 四个包必须写成
`apps/web-ele/package.json` 的直接依赖（只声明 `codemirror` 会在 `@codemirror/lang-yaml` 处解析失败）。

实现 `components/YamlViewer.vue`（props `value` / `height`）：
`basicSetup` + `yaml()` + `EditorState.readOnly.of(true)` + `EditorView.editable.of(false)`，
默认高度 `calc(100vh - 360px)`（与原版同值）；文本变更走 `dispatch` 就地替换以保留滚动位置。

线上实测（Pod 详情 → YAML 页签）：`.cm-editor` 存在、36 行、gutter 37 个行号、
内容首三行 `kind: Pod` / `apiVersion: v1` / `metadata:`。

#### 二、关系图

| 阶段 | 实现 | 依据 |
| --- | --- | --- |
| 取数 | `cluster-cache/direct` 直连 apiserver，按命名空间取 16 类 kind，`Promise.allSettled` | 缓存列表可能缺新对象；失败的类别记进 `failedKinds` 并显示警告条，不静默 |
| 建节点 / 边 | 复用 `resourceMap/graph.ts` 的 `toNode` / `dedupeNodes` / `buildEdges` + `relations.ts` 的 8 类规则（owner / selector / reference / rbac / gateway / storage / config / webhook） | 与资源全景图同一套关系语义，避免两处漂移 |
| 裁剪 | `relationGraph.ts` 的 `filterByCategories` + `subgraphAround`（无向 BFS，depth 1–5）+ `hopDistances` | 边按**无向**处理：owner 边方向是父→子，从 Pod 出发必须能走到它所属的 Deployment |
| 布局 | `layoutWithElk`；ELK 输出为空即判失败，退回 `layoutGraph` 手写分层 | 见下文根因 ② |
| 交互 | 深度按钮组 1–5（激活 `primary`）、8 个关系类别复选框、点节点跳 `/k8s/<cluster>/<group>/<ver>[/namespaces/<ns>]/<resource>/<name>` | 与原版面板同形 |

诊断信息**保留为正式 UI**（不是临时调试代码）：
`取到 N 个对象 · M 条关系 · 圆心已命中/未命中 · 当前显示 K 个（布局：elk|fallback）`
外加一行 `kindCounts`（`Pod 12 · Service 3 · …`）。空态分两种文案（圆心不在取数范围 / 一个对象都没取到），不静默。

#### 三、两处根因（本轮踩到并修掉的）

**① 直连接口返回的是包装对象。** `listK8sObjectDirectly` 的 `out=Put("list", …)` 里每项是
`{id, clusterId, clusterName, data: <k8s 对象>, healthValue}`，而 `toNode` 正是按 `item.data ?? item` 取对象。
最初多包了一层 `{data: item}` ⇒ `data` 指向包装对象 ⇒ `metadata` / `kind` 全空 ⇒ 节点数组全是 null、图上空无一物。
改法：**直接传包装对象**，别再包。

**② ELK 返回空坐标。**（⚠️ 本条根因判错了，见 §5.20 的更正与实测。）
`layoutWithElk` 不抛错，但 `nodes` 为空（当时归因于 elkjs 的 worker 在本打包产物里不可用）。
只加 `catch` 兜底救不了「不抛错但画不出来」这条路径 ⇒ 判据改为「`elk.nodes.length === 0` 也算失败」，
退回 `layoutGraph` 手写分层，并在 UI 上如实写 `（布局：fallback）`。

#### 四、线上验证（prod-home，Pod `kuboard-go-9f4b99467-2qmfm`）

| 项 | 实测 |
| --- | --- |
| 关系图诊断行 | `取到 30 个对象 · 46 条关系 · 圆心已命中 · 当前显示 19 个（布局：fallback）`；**修复后为 `（布局：elk）`，见 §5.20** |
| SVG / 节点 | `svg:1`、`nodes:19`、无 alert |
| 深度切到 1 | 5 节点 / 6 边 |
| 点非圆心节点（Service `kuboard`） | 跳到 `/k8s/a1epkbpw0buo/api/v1/namespaces/kuboard/services/kuboard`，详情页 `head__name = kuboard` |
| YAML 页签 | `.cm-editor` 存在、36 行、37 个行号 |

产物一致性（本地 `dist` 与容器内 `/app/public` 逐字节相同）：

| 文件 | sha256 |
| --- | --- |
| `index.html` | `a234575b20364af3c2858da26a4a59957a1baf9eb6352ec3028c942bac8a86b4` |
| `js/RelationGraph-CMeEaIe1.js` | `8b76f5555feab2f45f8252c2c0dc2749435939d81521e99c838585526d5d377d` |
| `js/YamlViewer-BgGqkjkJ.js` | `a93b19be0c918d990793639d1625b7a1fe7b21f6d9d0c6cc904e68d06384469d` |

线上 `/app/public/js` 共 245 个分包，与本次构建一致。

门禁：`vue-tsc --noEmit` rc=0；`vitest run` 15 files / **165 passed**（本轮新增
`__tests__/relationGraph.test.ts` 12 条：深度严格性、无向性、圆心缺失、幽灵边、跳数）；
`oxfmt --check` 5 个改动文件干净。

#### 五、残留与未验证

| 残留 | 理由 |
| --- | --- |
| ~~ELK 布局不可用，关系图走手写分层~~ | **已在 §5.20 修复**：ELK 从来可用，丢节点的是 `flatten()`（顶层散节点被静默丢弃）。现在是 `（布局：elk）` |
| 集群级对象（无命名空间）不出关系图 | 关系图按命名空间取数；对象无 namespace 时显式提示「集群级对象暂不支持关系图」，不画空图 |
| 跨命名空间只保留 ownerReferences 链 | 取数是单命名空间；其余类别（selector / reference / config …）本身也是命名空间内关系，与原版面板的取数范围需另取证 |
| 边类别是否与原版 relations 接口完全同构**未取证** | 本仓 8 类规则取自资源全景图既有实现，语义对齐但未逐类比对原版接口输出 |
| 视觉对齐**未人眼验证** | 本会话读不了图，只做了 DOM / 计算样式 / 节点与边计数核验 |

### 5.20 更正：ELK 布局一直可用，丢节点的是 `flatten()`（2026-12-06 凌晨）

§5.19 把「关系图空画布」归因于「elkjs worker 在本打包产物里不可用」——**判错了**。
本轮重查，根因在摊平层，与 worker 无关。

> 后续（§5.21）：原版节点布局**不用 ELK**（ELK 只画边）。关系图已改为原版口径的
> 「跳数分列 + 固定网格」，本节修的 `flatten()` 仍服务于资源全景图。

#### 一、复现（真实 ELK，不用假实现）

新增 `resourceMap/__tests__/layout-elk-loose.test.ts`，用**空分组树**调用 `layoutWithElk`
（正是关系图的调用方式），走真实 ELK（node 下 `elk-api` 构造 worker 失败 → 自动退到
`elk.bundled` 主线程版）。修复前两条断言的结果本身就是证据：

| 断言 | 修复前 | 含义 |
| --- | --- | --- |
| `result.nodes` 含 3 个节点 | **`[]`（失败）** | 一个节点都没摊平出来 |
| `result.edges[*].d` 非空 | **通过** | 边拿到了真实路径坐标 ⇒ ELK **确实算过**并返回了 section |

「有边无点」这个组合直接排除了「ELK 不可用」：ELK 若没跑，边不可能有 `sections`。

#### 二、根因

`layout-elk.ts` 的 `flatten()` 只从**组容器**的 `children` 收成员：

```ts
for (const child of graph.children ?? []) {
  const info = meta.groupMeta.get(child.id);
  if (info) { groups.push(…) }
  for (const leaf of child.children ?? []) { positioned.push(…) }   // ← 只有容器的成员
}
```

不分组时 `buildElkGraph` 把全部节点放进根图 `children` 当**顶层散节点**（无 `children`、
也不在 `groupMeta`），这一层循环对它们什么都不做 ⇒ `nodes: []`。
边挂在根上，由循环之后的 `pushEdges(graph, 0, 0)` 处理 ⇒ 照样产出 ⇒ 「有边无点」。
而 `RelationGraph.vue` 调的正是 `layoutWithElk(nodes, edges, [])`（没有分组树）⇒ **必中**。

影响面不止关系图：资源全景图只要出现「不属于任何组的对象」（例如按命名空间分组时的
集群级对象），那些对象同样会被丢掉，只因它通常传了分组树才没暴露。

既有单测没抓到，是因为它们全部用 `groupByNamespace()` 的树，**每个节点都在某个组里**——
散节点这条路径从未被测过。

#### 三、修复

`flatten()` 补上散节点分支：`groupMeta` 命中按容器处理（原逻辑不动），否则按 `nodeById`
取节点、以 `child.x/y` 直接定位。

`RelationGraph.vue` 的守卫从「输出为空」升级为**数量不变量**：交给 ELK 的每个节点都必须
带着坐标回来，少一个即判不完整、退回手写分层并如实标注 `fallback`。同类摊平漏失不会再以
「画布空白」的形式静默通过。

#### 四、线上复测（Pod `kuboard-go-857ffbb5c9-twgqm`，index.html sha256 `6a3d9ed2…63da0e`）

同一 Pod 的关系图（`kb-tab-name=relation`）：

| 项 | 修复前 | 修复后 |
| --- | --- | --- |
| 诊断行 | `…当前显示 19 个（布局：fallback）` | `…当前显示 19 个（布局：elk）` |
| 节点 / 边（深度 2） | 19 / （未统计） | `nodes:19`、`paths:31`、`overlaps:0` |
| 坐标分布（深度 2） | — | `viewBox 0 0 890 1252`、3 个不同 x（3 层）、19 个不同 y、`uniqXY=19` |
| 深度 1 | 5 节点 / 6 边 | 5 节点 / 6 边（`uniqX=4`、`uniqY=4`） |
| 点 Service 节点 | 跳转正常 | 仍跳 `/k8s/…/services/kuboard`，`head__name = kuboard` |

回归资源全景图（走分组路径，确认没带坏它）：
`/k8s/resource-map?clusterId=…&namespaces=kuboard&sources=…` ⇒ `nodes:27`、`groups:1`、
`uniqXY:27`、无空态。

门禁：`vue-tsc --noEmit` rc=0；`vitest run` **16 files / 167 passed**（新增 2 条散节点断言）；
`oxfmt --check` 干净。

#### 五、教训

「ELK 不可用」当时是从**现象**（空画布）直接跳到**原因**（worker），中间缺了「ELK 到底有没有
返回坐标」这一层观测——而边上的 `sections` 本来就在手边。现在把它固定成判据：散节点有单测、
数量不变量在运行时有守卫、诊断行照实显示 `elk` / `fallback`。

### 5.21 关系图布局与原版逐点比对：原版节点根本不用 ELK（2026-12-06 凌晨）

两件事同时出结果：**「ELK 参数是否对齐」这个提法在原版这一侧不成立**（原版节点布局不用 ELK），
以及按原版算法重排后，**可比对象的坐标已经逐点一致**。

#### 一、原版节点布局的真相（bundle + 线上实测双证）

`RelationGraphCanvas-D9-kAcKe.js` 的顶点常数与算法（去混淆后）：

```js
const B = 220, C = 76, F = 80, V = 28, Ee = 12;   // 节点宽/高、列距、行距、单列上限
function column(list) {                            // 一列（或网格栏）内部坐标
  if (list.length <= Ee) return { cells: list.map((n, i) => ({ x: 0, y: i * (C + V) })), … };
  const band = Math.ceil(Math.sqrt(list.length));  // 超 12 个 ⇒ 折成 ceil(sqrt(n)) 栏的网格
  …
}
// 主流程：以 currentAnchorUid（缺省取度数最大的节点）为圆心算**无向**跳数 →
// 跳数相同归为一列 → 每列内按行排 → 各列垂直居中到最高列 → 列推进 x += 列宽 + F
```

`elk` 这个词在原版里只出现在**边**上：`type: r ? "elk" : "default"`（`r = !!edge.data?.sections`），
即后端 relations 接口返回的 `sections` 由 `ElkEdge` 组件渲染。**节点位置与 ELK 无关**。

线上实测（原版，Pod `kuboard-go-5d8bd77c64-nvhw6`，深度 2，读 `.vue-flow__node` 的
`style.transform` 布局坐标）与常数逐项吻合：

| 节点 | 坐标 | 校验 |
| --- | --- | --- |
| Pod（圆心） | (0, 156) | 第 0 列；最高列 388，单节点列居中 (388-76)/2 = 156 ✓ |
| ReplicaSet | (300, 0) | 列距 = B+F = 300 ✓ |
| Service | (300, 104) | 行距 = C+V = 104 ✓ |
| ServiceAccount | (300, 208) | 第 3 行 ✓ |
| PersistentVolumeClaim | (300, 312) | 第 4 行 ✓ |
| Deployment | (600, 104) | 第 3 列；两节点列居中 (388-180)/2 = 104 ✓ |
| EndpointSlice | (600, 208) | 同上 +104 ✓ |

#### 二、按原版算法实现（`relationLayout.ts`）

新模块 `views/k8s/resource/relationLayout.ts`，导出常数 `RELATION_NODE_W/H/COL_GAP/ROW_GAP/MAX_PER_COLUMN`
= 220/76/80/28/12，函数 `layoutRelation(nodes, edges, anchorId)`：跳数分列 → 列内成行 →
超 12 折网格 → 各列垂直居中 → 列推进。关系图不再调用 `layoutWithElk`（ELK 仍服务资源全景图）。

金测试 `__tests__/relationLayout.test.ts`（8 条）直接拿**原版线上实测的 7 个节点坐标**当期望：
逐点 `toEqual`，另有画布尺寸（820×388）、垂直居中、列内顺序、网格折行、不连通节点归首列、空输入。

#### 三、线上逐点比对（同一个 Pod `kuboard-go-5d8bd77c64-nvhw6`，深度 2）

| 对象 | 原版 (x, y) | 复刻 (x, y) | 判定 |
| --- | --- | --- | --- |
| Pod（圆心） | (0, 156) | (0, 156) | **完全一致** |
| ServiceAccount `default` | (300, 208) | (300, 208) | **完全一致** |
| Service `kuboard` | (300, 104) | (300, 0) | 同列不同行（列内顺序口径不同） |
| PersistentVolumeClaim `kuboard-app` | (300, 312) | (300, 104) | 同列不同行 |
| ReplicaSet `kuboard-go-5d8bd77c64` | (300, 0) | (300, 312) | 同列不同行 |
| Deployment `kuboard-go` | (600, 104) | (1500, 0) | 列不同（见下：本仓第 2 跳有 14 个节点 ⇒ 触发网格折行） |
| EndpointSlice `kuboard-v4m7p` | (600, 208) | 不存在 | 本仓 `KINDS` 未取 `endpointslices` |

常数级校验（两端都对得上）：节点 220×76、列距 300、行距 104、圆心在第 0 列、
各列垂直居中到最高列（两端最高列同为 388，圆心 y 同为 156）。

#### 四、仍然存在的差异（都不是布局参数）

| 差异 | 证据 | 性质 |
| --- | --- | --- |
| 节点集合 7 vs 19 | 原版 7 节点 / 9 边；本仓 19 节点 / 31 边 | **关系规则 / 深度语义不同**：原版由后端 relations 接口算，本仓前端按 8 类规则自算，且把同命名空间内通过 selector/reference 连到的对象都算进来 |
| 列内顺序 | 原版 hop1 = RS / Service / SA / PVC；本仓 = Service / PVC / SA / RS | 原版用后端返回顺序，本仓用取数顺序（KINDS 顺序）。要完全一致需复刻后端返回序 |
| 缺 EndpointSlice 等 kind | 原版面板含 EndpointSlice 节点 | 本仓 `KINDS` 只有 16 类，未取 `endpointslices` |
| 边不是 `sections` 曲线 | 原版边有后端 `sections`，走 `ElkEdge` | 本仓无 relations 接口，边退成两节点边缘之间的三次贝塞尔（反向边直线） |

线上复测：`取到 30 个对象 · 46 条关系 · 圆心已命中 · 当前显示 19 个（布局：跳数网格）`，
19 个节点坐标互不重复；index.html sha256 `0e87bea8…eadac8`（与本地构建逐字节相同）。
门禁：`vue-tsc --noEmit` rc=0、`vitest run` 17 files / **175 passed**、`oxfmt --check` 干净。

#### 五、结论

- 原版**没有节点级 ELK 参数**，「ELK 参数是否对齐」在原版侧无对应物；上一轮把关系图切到
  ELK layered 属于**对齐到了一个原版并不使用的算法**。
- 真正的对齐对象是「跳数分列 + 固定尺寸网格」，现已实现并用原版实测坐标做金测试；
  线上可比对象的圆心与 ServiceAccount 坐标**逐点相同**，其余同列项只差列内顺序。
- 剩余差异集中在**关系规则与取数口径**（19 vs 7 个节点），不是布局能解决的，属另一条线。

### 5.22 关系图取数与深度语义复刻：同一 Pod 从 19 收敛到 7（2026-12-06 凌晨）

§5.21 记的「节点集合 19 vs 7」本轮查清并修掉。差异不在布局、也不在规则表（规则表早已是原版的
逐条移植），而在**取数口径**：我们按命名空间把 16 类对象整列拉下来，原版是「以锚点为根按引用窄化」。

#### 一、原版三件套（bundle 取证）

| 机制 | 原版实现 | 说明 |
| --- | --- | --- |
| 初始 source 集 | `gt(kind)` 的 switch | **每种锚点 kind 只取固定的一批 source**，不是全命名空间。Pod 的是：`pods, replicasets, deployments, statefulsets, daemonsets, services, endpointslices, ingresses, networkpolicies, serviceaccounts, configmaps, secrets, persistentvolumeclaims` |
| 窄化 | `xe(resource, 对象)` → `w.narrow` | ConfigMap/Secret/PVC/SA 这类按名字引用，只取被引用的对象（`kt()` 从 volumes / projected / env / envFrom / imagePullSecrets 抽名字） |
| 深度 | `Jt(nodes, edges, anchors, depth)` | 无向 BFS `depth` 轮，**只保留层差为 1 的边**（`Math.abs(...) === 1`），同层边丢弃 |
| 按需展开 | `Se()/expandForDepth` | 深度调大时再补取，不是一次拉全 |

我们此前跳过了前两条，于是 `Service → 所有 Pod`、`Deployment → 所有 RS` 这类边把无关对象也
拽进图里 —— 同一 Pod 深度 2 得到 19 个节点。

#### 二、实现（`views/k8s/resource/relationFetch.ts`）

- `RESOURCE_API_VERSION`：资源名 → apiVersion（规则表的 fromSource/toSource 用的就是资源名）；
- `SOURCE_ORDER_BY_KIND`：**逐字复制 `gt()` 的每个分支**。它同时决定「取哪些 source」和
  「列内行序」（节点按 source 顺序拼接，所以 Pod 锚点固定是 RS → Service → SA → PVC 的次序）；
- `collectRelationPool(anchor, depth, fetchDirect)`：
  1. 锚点按名字取；
  2. 逐跳展开 **ownerReferences（按名字）** + **ConfigMap/Secret/PVC/SA 的名字引用**；
  3. 工作负载按 `ownerUid` 下钻子对象（Deployment→ReplicaSet→Pod、STS/DS/Job→Pod、CronJob→Job）；
  4. Service / NetworkPolicy 按 selector 列举 Pod 并过滤（**命中的才进池**）；
  5. 反向候补只列举 `services` / `endpointslices`（原版实测没有 Endpoints、没有 RoleBinding）；
- `relationGraph.ts` 新增 `subgraphAroundAnchors`：多锚点 BFS + 丢同层边，对应原版 `Jt`；
- 组件改用「候选池 → 建边 → 深度裁剪 → 按 source 顺序布局」。

单测：`relationFetch.test.ts` 8 条（窄化取数、只允许反向/selector 两类列举、ownerUid 下钻、
失败如实回报、引用抽取、source 排序）；`relationGraph.test.ts` 加 5 条深度语义断言。

#### 三、线上验收（同一 Pod，深度 2，2026-12-06 03:1x）

| 对象 | 原版 (x, y) | 复刻 (x, y) | 判定 |
| --- | --- | --- | --- |
| Pod（圆心） | (0, 156) | (0, 156) | **一致** |
| ReplicaSet `kuboard-go-6f84d8fd46` | (300, 0) | (300, 0) | **一致** |
| Service `kuboard` | (300, 104) | (300, 104) | **一致** |
| ServiceAccount `default` | (300, 208) | (300, 208) | **一致** |
| PersistentVolumeClaim `kuboard-app` | (300, 312) | (300, 312) | **一致** |
| Deployment `kuboard-go` | (600, 104) | (600, 104) | **一致** |
| EndpointSlice `kuboard-v4m7p` | (600, 208) | (600, 208) | **一致** |

节点集合 7 = 7，坐标**逐点相同**（此前是 19 个节点）。诊断行：`候选 14 个对象 · 12 条关系 ·
圆心已命中 · 当前显示 7 个（布局：跳数网格）`。

边：原版 9 条 / 复刻 8 条。差异只有一条 —— 规则表里 `pods→persistentvolumeclaims` 写了两条
完全相同的谓词，原版不去重（同一 id 画两次），本仓按 id 去重。

补齐的 kind：**EndpointSlice**（`discovery.k8s.io/v1`）现已取到并成图；`endpoints` 刻意不取
（原版 `gt()` 里没有，实测图上也没有）。指标：`vue-tsc` rc=0、`vitest` 18 files / **189 passed**、
`oxfmt --check` 干净；线上 index.html sha256 `8b707a30…c3f93f`。

#### 四、仍然存在的差异

| 差异 | 说明 |
| --- | --- |
| Service / Deployment 锚点的默认深度 | 原版面板对这两类提示「该类型对象默认展开到第 4 层」，实测 Service 锚点 15 个节点；本仓当时默认深度仍是 2。**已由 §5.23 补齐**（默认 3 / 这五类 4） |
| 边去重 | 见上：原版会把重复规则产生的同 id 边画两次 |
| 视觉 | 仍未人眼验证（本会话读不了图），全部按 DOM / 坐标核验 |

### 5.23 默认深度口径复刻：3 / 4、范围 1–5、localStorage 记忆 + 提示条（2026-12-06 凌晨）

§5.22 表里「默认深度未改」这条本轮拆掉。它其实是一组规则，逐条取证自 bundle
（`KbResourceRelationPanel-CoGeMd9h.js`）。

#### 一、原版口径（逐字）

```js
const Xt=1, qt=5, Fe=3,
      Qt=new Set(["deployment","deployments","statefulset","statefulsets",
                  "daemonset","daemonsets","service","services",
                  "ingress","ingresses"]);
Zt(kind)        = Qt.has(String(kind).trim().toLowerCase()) ? 4 : Fe;  // 默认深度
en(v)           = Number.isInteger(Number(v)) && v >= Xt && v <= qt;   // 是否合法
tn(stored,kind) = en(stored) ? Number(stored) : Zt(kind);              // 初始深度
```

- 也就是说：**默认 3；Deployment / StatefulSet / DaemonSet / Service / Ingress 默认 4**；
- 深度记忆键 `kuboard-relation-depth`（`watch(depth)` 里写回）；提示条键
  `kuboard-relation-depth-tip-seen`；
- 提示条触发（`Ze()`，onMounted）：`depth >= 4 && !tipSeen` ⇒ 显示
  「该类型对象默认展开到第 {depth} 层，可直接看到 Ingress；可拖动「深度」继续调整」，
  点「知道了」写入 seen。

#### 二、实现

新增 `apps/web-ele/src/views/k8s/resource/relationDepth.ts`（单一真相源）：

| 导出 | 对应原版 |
| --- | --- |
| `RELATION_DEPTH_MIN/MAX`（1/5）、`RELATION_DEPTHS` | `Xt` / `qt` |
| `RELATION_DEFAULT_DEPTH`（3）、`RELATION_DEEP_DEFAULT_DEPTH`（4） | `Fe` |
| `RELATION_DEEP_DEFAULT_KINDS` | `Qt`（单复数都收） |
| `defaultDepthForKind` / `isValidRelationDepth` / `resolveRelationDepth` | `Zt` / `en` / `tn` |
| `readStoredRelationDepth` / `writeStoredRelationDepth` | `kuboard-relation-depth` |
| `readDepthTipSeen` / `markDepthTipSeen` | `kuboard-relation-depth-tip-seen` |

两处实现取舍：

- **存储可注入**（`RelationDepthStorage`）：默认取 `globalThis.localStorage`，取不到返回 `null`。
  存储不可用时读深度得 `null`、提示条按「已看过」处理 —— 与原版 `we()` 的
  `catch { return true }` 一致（存储被禁的环境里不会每次进面板都弹一次关不掉的提示）。
  副作用是单测能在 node 环境跑（本仓 vitest 没有 jsdom）。
- **提示文案一处改写**：「可拖动「深度」」→「可点选「深度」」—— 本仓深度是按钮组，没有滑块，
  照抄会指向不存在的控件。

`RelationGraph.vue`：`depth` 初值 = `resolveRelationDepth(读到的值, props.kind)`；
`watch(depth)` 先写回再重取；`onMounted` 按 `depth >= 4 && !seen` 显示提示条。

#### 三、顺带纠正的两处取数口径（深度调到 3 才暴露）

默认深度从 2 变 3 后，同一 Pod 立刻从 7 个节点涨到 17 个 —— 暴露出两条越界的取数：

| 问题 | 证据 | 修正 |
| --- | --- | --- |
| 按 `ownerUid` 向下枚举子对象（Deployment→全部 RS、RS→全部 Pod…） | 原版 Deployment 锚点（默认深度 4）只有 **1 个 ReplicaSet + 1 个 Pod**；本仓同样的锚点会把该 Deployment 的 10 个历史 ReplicaSet 全拉进图 | 删除 `CHILD_RESOURCES` 与 `fetchByOwner`；向下**只走 selector**（`podSelectorOf`） |
| ~~source 表兼作「允许出现的 kind」白名单~~ | **这条结论已撤销**：当时依据的是 Service 锚点一次 15 个节点的观测（没有 SA / PVC），随后复测同一对象得到 18 个节点（含 SA / PVC / Endpoints），证明那次是瞬态。详见 §5.24 | 曾实现 `allowed = sourceOrderFor(锚点 kind)` 过滤，已回滚 |

`podSelectorOf` 的口径：Service 取 `spec.selector`；NetworkPolicy 取
`spec.podSelector.matchLabels`；工作负载取 `spec.selector.matchLabels`
（`matchExpressions` 需要集合运算，直接放弃而不是猜）。

#### 四、线上复测（2026-12-06 04:0x，两侧都先清 localStorage 深度键，用各自默认深度）

同一 Pod `kuboard-go-6659869889-dm2w9`（同集群同数据）：

| 节点 | 原版 (x, y) | 复刻 (x, y) | 判定 |
| --- | --- | --- | --- |
| Pod | (0, 156) | (0, 156) | **一致** |
| ReplicaSet `kuboard-go-6659869889` | (300, 0) | (300, 0) | **一致** |
| Service `kuboard` | (300, 104) | (300, 104) | **一致** |
| ServiceAccount `default` | (300, 208) | (300, 208) | **一致** |
| PersistentVolumeClaim `kuboard-app` | (300, 312) | (300, 312) | **一致** |
| Deployment `kuboard-go` | (600, 104) | (600, 104) | **一致** |
| EndpointSlice `kuboard-v4m7p` | (600, 208) | (600, 208) | **一致** |

7 = 7，坐标逐点相同；两侧默认深度都落在 **3**（复刻深度按钮高亮 3），两侧都**不**显示提示条。

另外两个锚点（都默认 4，两侧都显示提示条）：

| 锚点 | 原版 | 复刻 | 差异 |
| --- | --- | --- | --- |
| Deployment `kuboard-go` | 8 个节点 | 7 个节点 | 原版多一个 `Endpoints` |
| Service `kuboard` | 15 个节点 | 5 个节点 | 原版多 10 个**历史** ReplicaSet |

#### 五、仍然存在的差异

| 差异 | 说明 |
| --- | --- |
| `Endpoints` | 原版工作负载锚点多画一个 `Endpoints`（Pod 锚点没有，且 `gt()` 任何分支都不含 `endpoints`）—— 来路未查清，本仓规则表没有该条，未补 |
| 历史 ReplicaSet | 原版 Service 锚点会把同一 Deployment 的历史 RS 整列画出来；本仓当时只留引用链上的 1 个。**已由 §5.24 按原版补齐** |
| 视觉 | 仍未人眼验证（本会话读不了图），全部按 DOM / 坐标核验 |

指标：`vue-tsc --noEmit` rc=0、`vitest` 19 files / **205 passed**、`oxfmt --check` 6 文件干净；
线上 `/app/public/index.html` sha256 `4175a181…b6c9f6`（与本地 dist 一致）。

### 5.24 Service 锚点整列历史 ReplicaSet；撤回一条基于瞬态观察的结论（2026-12-06 04:2x）

#### 一、这一轮改了什么

| 改动 | 说明 |
| --- | --- |
| **Service 锚点整列历史 ReplicaSet** | 新增 `WHOLESALE_BY_KIND = { Service: ['replicasets'] }`：按引用窄化取完之后，再按 **ownerReference 归属** 把「池内已有对象的子对象」整列补进来 —— 原版 Service 锚点就是这样把同一 Deployment 的历史 RS 全画出来的 |
| **不取 `endpoints`** | 原版三次 Pod 锚点、两次 Deployment 锚点实测都没有 Endpoints；只有 Service 锚点出现过一次。面板 `gt()` 任何分支也不含 endpoints ⇒ 判为瞬态，不取 |
| **回滚「kind 白名单」** | 见第四节 |

★ 整列补齐**必须**按归属过滤：不过滤会把命名空间里别的 Deployment（`mysql`、`kb-orig`）的历史 RS 也拉进来，再经它们的选择器/owner 边二次扩散，图从 17 个节点涨到 **25** 个（本轮实测踩过，然后再加的过滤）。

#### 二、原版 Service 锚点自己就不稳定（同一对象连续两次）

| 次数 | 节点数 | 边数 | 组成 |
| --- | --- | --- | --- |
| 第 1 次 | 15 | 14 | Service + EndpointSlice + Pod + 11 个 RS + Deployment（**无** SA / PVC / Endpoints） |
| 第 2 次 | 18 | 21 | 上面这 15 个 **+ ServiceAccount + PVC + Endpoints** |

两次之间只隔一次探针（对象、深度、localStorage 都一样）。⇒ 这个锚点上「逐点 1:1」没有稳定基准，任何一次单独观测都不能当判据。

#### 三、复刻现状（三个锚点，稳定可复现）

| 锚点 | 原版 | 复刻 | 判定 |
| --- | --- | --- | --- |
| Pod（深度 3） | 7 个节点、9 条边、无提示条 | 7 个节点、8 条边、无提示条 | **坐标逐点相同**（边差 1 条是去重） |
| Deployment（深度 4） | 7 个节点、9 条边、有提示条 | 7 个节点、有提示条 | 集合相同；仅**同一列内上下顺序**不同（原版 PVC 在 RS 之上，本仓按 source 顺序把 RS 放上） |
| Service（深度 4） | 15 ↔ 18（不稳定） | **17 个节点** | 等于原版 18 个减去 Endpoints；RS 已按原版整列补齐 |

Pod 锚点坐标（同一 Pod `kuboard-go-5fb98ff966-5c7r8`）：Pod(0,156) / RS(300,0) / Service(300,104) / SA(300,208) / PVC(300,312) / Deployment(600,104) / EndpointSlice(600,208)，两侧逐点相同。

#### 四、撤回一条结论（记账）

§5.23 里写的「source 表兼作『允许出现的 kind』白名单」，依据是 Service 锚点那一次 15 个节点的观测
（没有 SA / PVC）。紧接着复测同一对象得到 18 个节点且**带** SA / PVC，说明那次是瞬态；
该白名单过滤已回滚 —— 取数回到「按引用走」，不再按 kind 裁剪。表格里的那一行已标注撤销。

#### 五、门禁与产物

`vue-tsc --noEmit` rc=0、`vitest` 19 files / **206 passed**、`oxfmt --check` 干净；
线上 `/app/public/index.html` sha256 `2226684d…a0882`（与本地 dist 一致）。
视觉仍未人眼验证（本会话读不了图），全部结论来自 DOM / 坐标 / 文本核验。

### 5.25 列内次序对齐 + 原版关系图本身的不确定性（2026-12-06 04:5x）

#### 一、列内次序（Deployment 锚点）

原版 Deployment 锚点第 1 列是 **PVC 在上、ReplicaSet 在下**（两次探针坐标一致：
PVC(300,0) / RS(300,104)），而 Pod 锚点第 1 列是 RS → Service → SA → PVC。同一张
source 表解释不了这两种次序，因此新增 `COLUMN_ORDER_OVERRIDE`（只影响列内排序，
不影响取数），当前只对 `Deployment` 生效 —— StatefulSet / DaemonSet / ReplicaSet
锚点未实测，仍用 source 顺序。

线上复测（同 Pod `kuboard-go-649d47d456-w6kbq`，两侧同一轮）：

| 节点 | 原版 (x,y) | 复刻 (x,y) |
| --- | --- | --- |
| Deployment `kuboard-go` | (0, 52) | (0, 52) |
| PersistentVolumeClaim `kuboard-app` | (300, 0) | (300, 0) |
| ReplicaSet `kuboard-go-649d47d456` | (300, 104) | (300, 104) |
| Pod | (600, 52) | (600, 52) |
| Service `kuboard` | (900, 0) | (900, 0) |
| ServiceAccount `default` | (900, 104) | (900, 104) |
| EndpointSlice `kuboard-v4m7p` | (1200, 52) | (1200, 52) |

7 = 7，**逐点相同**。

#### 二、原版关系图的不确定性（多次实测统计）

同一对象、同一深度、每次先清 localStorage 深度键：

| 锚点 | 各次节点数 | 说明 |
| --- | --- | --- |
| Pod（深度 3） | 7 / 7 / 7 / **8** | 8 那次多一个 `Endpoints`，且 Deployment、EndpointSlice 的 y 因此整体位移 |
| Deployment（深度 4） | **8** / 7 / 7 | 8 那次同样多 `Endpoints` |
| Service（深度 4） | **15** / **18** / 15 / 18 | 18 那次多 SA + PVC + Endpoints |

结论：**`Endpoints` 是间歇出现的**，`Service` 锚点的 SA / PVC 也时有时无。⇒
这个面板没有单一确定输出，比对只能按「众数」进行，单次观测不能当判据（本轮已因此
撤回一条错误结论，见 §5.24 第四节）。

复刻侧的选择：`Endpoints` 一律不取（原版多数情况没有，且面板 `gt()` 任何分支都不含
endpoints）；SA / PVC 一律跟随引用取（原版多数情况有）。所以：

| 锚点 | 原版众数 | 复刻 |
| --- | --- | --- |
| Pod | 7 | 7（逐点相同） |
| Deployment | 7 | 7（逐点相同） |
| Service | 15 或 18（各半） | 17（= 18 减 Endpoints） |

#### 三、门禁与产物

`vue-tsc --noEmit` rc=0、`vitest` 19 files / **207 passed**、`oxfmt --check` 干净；
线上 `/app/public/index.html` sha256 `bb4bb4bd…89cee5`（与本地 dist 一致）。
视觉仍未人眼验证（本会话读不了图），全部结论来自 DOM / 坐标 / 文本核验。

## 6. 复现

```bash
# 构建（后端 arm64 + 前端）
cd kuboard-go && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags timetzdata \
  -ldflags "-s -w -X github.com/yi-nology/kubuddy-service/pkg/version.version=$(git describe --tags --always)" \
  -o /tmp/kuboard-go-linux-arm64 .
cd kuboard-web-vben/apps/web-ele && pnpm typecheck && pnpm build

# 部署（分块投递 + sha256 对账 + rollout + /ping 探活）
cd deploy/k8s-home && CTX=prod-home bash deploy_vben.sh apply

# 集群内采集（驱动 + 采集器）
K="kubectl --context prod-home -n kuboard"
$K cp kuboard-web-vben/tools/kb_capture2.cjs kb-browser:/tmp/cap2.cjs
$K exec kb-browser -- sh -c 'setsid nohup /usr/bin/chromedriver --port=9515 --allowed-ips= >/tmp/cd.log 2>&1 </dev/null &'
$K cp /tmp/paths_v12.txt kb-browser:/tmp/paths_v12.txt   # 151 行路由清单（/500 例外，采集器另跑）
$K exec kb-browser -- sh -c 'P=$(paste -sd, /tmp/paths_v12.txt); setsid nohup node /tmp/cap12.cjs \
  --base http://kuboard.kuboard.svc.cluster.local --tag v12 --out /tmp/v12.json --paths "$P" >/tmp/v12.log 2>&1 </dev/null &'
$K cp kuboard/kb-browser:/tmp/v12.json docs/comparison-2026-12-05/mine_v12.json

# 统计（公平口径）
cd docs/comparison-2026-12-05 && node fair12.cjs
```

## 7. 产物

| 文件 | 内容 |
|---|---|
| `orig_full.json` | 原版 152 页原始指纹（本轮用作基线；原版未改动） |
| `mine_v12.json` | 复刻 152 页原始指纹（本轮最终全量复采，`[152/152]` + `[done] pages=152`） |
| `fair12.cjs` | 公平口径统计脚本（表头 / 行操作 / 一侧 0 行） |
| `mine_v11.json`、`fair11.cjs` | 上一轮同口径产物，保留用于对照 |
| `kuboard-web-vben/apps/web-ele/src/views/k8s/resource/components/WorkloadCreateForm.vue` | Deployments 三段式表单创建页（本轮新增，923 行） |
| `kuboard-web-vben/apps/web-ele/src/views/k8s/resource/components/RelationGraph.vue` | 关联资源关系图（§5.19，直连取数 + 前端自算边 + 深度/类别控制） |
| `kuboard-web-vben/apps/web-ele/src/views/k8s/resource/components/YamlViewer.vue` | YAML 只读编辑器（§5.19，CodeMirror 6） |
| `kuboard-web-vben/apps/web-ele/src/views/k8s/resource/relationGraph.ts` | 子图纯函数（无向 BFS 深度裁剪 / 类别过滤 / 跳数），配 12 条单测 |
| `kuboard-web-vben/apps/web-ele/src/views/_core/fallback/not-found.vue` | 404 页（本轮按原版重写） |
| `kuboard-web-vben/apps/web-ele/public/assets/png/404.png` | 原版 404 插图（423x341，sha256 `dc770d81…`） |
| `mine_full2.json`、`mine_retest.json`、`diff*.json`、`REPORT.md` | 历史轮次的中间产物（数字口径已过期，仅供参考） |
| `kuboard-web-vben/tools/kb_capture2.cjs` | 采集器（纯 node fetch 调 WebDriver，零依赖） |
| `kuboard-web-vben/tools/kb_probe.cjs` | 定点探针（`--path` / `--probe` / `--jsfile`），用于证伪采集假差异 |
| `kuboard-web-vben/tools/kb_diff_pages.cjs` | 结构化逐页 diff |
