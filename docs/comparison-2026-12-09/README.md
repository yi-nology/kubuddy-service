# 交互 / UI 差距清单：原版 Kuboard（Java）↔ 复刻 KuBuddy（Go + Vue）

**环境**：20 环境（home-k8s，apiserver 10.10.10.20）· **日期**：2026-12-09

| 侧 | 入口 | 版本口径 |
| --- | --- | --- |
| 原版 Kuboard（Java） | http://10.10.10.22:30896 | 登录页自报 v4.3.7.1；每页升级横幅提示 v4.3.7.2 |
| 复刻 KuBuddy（Go + Vue） | http://10.10.10.22:30893 | 20 环境跑的是**旧构建**（`_app.config.js?v=0.3.1-7ab6efb6` 的 `7ab6efb6` 是固定构建后缀，不能当 git SHA） |

两侧各只有 1 个集群 home-k8s（复刻 uid `a1epkbpw0buo` / 原版 uid `a2os0vi1dzwg`），同一 apiserver，作用域天然对齐。

---

## 0. 范围、口径与限制

**路由面**：原版 153 条、复刻 186 条；原版路由被复刻全覆盖；共同路由去掉 `/`、`/403`/`/404`/`/500`、`/layout` 后 **148 条**。
本轮实测 **82 页** = 核心批 25 页 + K8s 内置资源 57 页。CR 抽样 6 页（`evidence/paths-cr.txt`）**本轮未采集**。

**采集口径**（全部为真机浏览器实测，非静态资源比对）：

| 口径 | 产物 | 说明 |
| --- | --- | --- |
| 控件面（list-only） | `*-list-*.json` | 逐页枚举可点元素（按钮/链接/页签/展开按钮/span.link），含行内/禁用/破坏性标记 |
| UI 指纹 | `*-ab-core.json` | 表头 / 行内动作 / 工具栏 / 筛选标签 / 页签 / 分页 / 空态 |
| 逐控件真实点击 | `*-click-core.json` | 10 页 × 最多 12 控件，记录弹窗 / toast / 跳转 / 报错（破坏性控件只登记不点） |
| 定向 DOM | `*-dom.json`、`*-dom-k8s.json` | 9 核心页 + 3 资源页的表头排序 / 行展开 / 单元格链接 / 配置分区 |
| 定点行为探针 | `orig-expand2.json`、`orig-rowexpand.json`、`mine-click2.json` 等 | 展开语义、编号点击、审计对话框、行展开内容 |

**限制**：

1. 43 环境与所有内网 knp 集群不可达；本机无法起原版（jar 为 Java 25 字节码，本机仅 Java 17）⇒ 只能 20 环境真机对拍。
2. 原版是**单会话**：同时开两个原版浏览器会话会被 StaleLogin 互踢。首轮 K8s 批 29 页因此采到登录页，已**串行重采**并覆盖（见 E1）。
3. 20 环境链路慢（RTT ~430ms）：登录约 200 秒、每页 10–36 秒；所有探针超时放宽到 180–240 秒。
4. **20 环境未部署 main** ⇒ 「已修未部署」类结论以 main 源码为证，**未在 20 环境实测**；修复后必须重新部署复验。

---

## 1. 结论摘要

| 分类 | 条数 | 含义 | 处置 |
| --- | --- | --- | --- |
| **A 已修未部署** | 9 | main 已实现，20 环境旧构建缺 | 部署 main 后按同口径复验 |
| **B 真缺口** | 9 | main 也没有 | 需改产品代码 |
| **C 形态差异** | 9 | 功能等价，DOM / 视觉形态不同 | **已修**（C7 撤回为假差；其余 8 条见 §8） |
| **D 复刻更强** | 7 | 原版没有的能力（D1 已撤回：两侧名称都可点） | 保留 |
| **E 假差 / 数据差 / 口径** | 12 | 探针口径或数据面，非缺陷 | **口径已落到可复跑脚本**（见 §8.1），产品不改 |

**页面级差异面**：核心批 25 页中 23 页有差异；K8s 批 57 页**全部**有差异（逐页表见 `evidence/list-diff-k8s-final.md`）。

**K8s 批 57 页的模式统计**（两侧控件面逐页统计）：

| 控件 / 特征 | 原版 | 复刻（20 环境） |
| --- | --- | --- |
| 工具栏「查询」 | 56/57 | **0/57** |
| 工具栏「重置」 | 56/57 | **0/57** |
| 工具栏「展开」（展开高级筛选区） | 32/57 | 0/57（复刻是「展开筛选」图标 56/57） |
| 表头「按 创建时间 排序」 | 32/57 | **0/57** |
| 行内「展开当前行」 | 19/57 | **0/57** |
| 升级横幅 v4.3.7.2 | 57/57 | 0/57 |
| 「官方文档」/「API 参考」 | 26 / 25 | 56 / 56 |
| 「导出 CSV」 | 56 | 56 |
| 「批量创建副本」 | 49 | 50 |
| 「本列表的数据来自 Kuboard 本地缓存」 | 31 | 31 |

原版「排序 / 工具栏展开 / 行展开」与「表格是否有数据行」的关系（交叉表，按合并后控件面 + ab 口径 rowCount 复采）：

| 原版页面形态 | 页数 |
| --- | --- |
| 无数据行 + 无排序 + 无工具栏展开 | 25 |
| 无数据行 + 有排序 + 有工具栏展开（namespaces + resource.k8s.io ×4） | 5 |
| 有数据行 + 排序 + 工具栏展开，无行展开（webhook ×4 / endpointslices / flowcontrol ×2 / runtimeclasses） | 8 |
| 有数据行 + 排序 + 工具栏展开 + **行展开** | 19 |

19 个有行展开的资源：configmaps、events、nodes、persistentvolumeclaims、pods、secrets、serviceaccounts、services、customresourcedefinitions、daemonsets、deployments、statefulsets、horizontalpodautoscalers、cronjobs、jobs、ingresses、networkpolicies、rolebindings、**roles**（roles 由二次补采证出，见 E8）。

两点修正：

1. **表头排序与工具栏「展开」在原版是静态渲染**，不依赖数据行 —— 5 个无数据行的页面照样有「按 创建时间 排序」与「展开」。
2. 早前「有排序 + 工具栏展开但**行内名称不可点**（6 页）」的判断**撤回**：roles 实为有数据行 + 行展开（已移入 19 页组），其余 5 页是**根本没有数据行**（见 E11）。

---

## 2. A 类：已修未部署（main 已实现，20 环境旧构建缺）

| # | 页面 | 原版实测 | 复刻 20 环境实测 | main 证据 |
| --- | --- | --- | --- | --- |
| A1 | /auth/users、/auth/groups、/auth/roles | 表头可排：用户 5 列（用户名/姓名/邮箱/用户状态/创建时间）、组 5 列（名称/描述/状态/创建时间/更新时间）、角色 4 列（名称/描述/作用域类型/创建时间）；DOM `sortBtn`+`sortIcon` 均为 true | 三页 `sortish=[]`（0 列可排）；控件面无「按 X 排序」 | `components/AuthListPage.vue:98`（`sortableFields` → `sortable: true`）、`sortConfig.remote`；`views/auth/users/index.vue:351`、`groups/index.vue:221`、`roles/index.vue:242` 传 `:sortable-fields`；后端 `fcb0634` 已支持服务端排序 |
| A2 | /audit/event | 工具栏 查询/重置/**展开**；筛选项「发起时间 / 会话 ID」；5 列可排（发起时间/用户名/操作/状态码/耗时） | 工具栏只有 查询/重置；`formLabels=[]`；0 列可排 | `views/audit/event/index.vue`：`sortable="custom"` ×5（533/554/560/579/586）、`advancedOpen` 展开（386）、15 项高级过滤 |
| A3 | /config/license | 3 列可排（授权文件名称 / 到期日期 / 导入时间） | 0 列可排（`sortish=[]`） | `views/config/license/index.vue:274/311/318` `sortable="custom"`；后端 `fcb0634` |
| A4 | /config/systemconfigs | 11 个分区页签：JWT Token / 集群缓存设置 / 日志参数设置 / 用户登录设置 / 审计策略设置 / 界面设置 / 节点 Shell / MCP Server / 配置备份 / 节点分池 / 菜单项设置 | 只渲染「JWT Token」+「重新生成」 | `views/config/systemconfigs/index.vue:52` `SECTIONS`（11 项）、`147` 渲染 |
| A5 | /config/backup | 导出表单 5 段：上次导出 / 包含内容 / 敏感信息 / 导出格式 / 选择文件 | 只有「导出配置快照」「选择文件」两个按钮，无表单 | `views/config/backup/index.vue:243/246/253/260/280` |
| A6 | K8s 资源页（57 页） | 工具栏「查询」「重置」常驻；筛选卡默认展开 | **0/57 页有查询/重置**；筛选卡不渲染 | `views/k8s/resource/index.vue:2244-2245`（查询/重置）、`413` `filterOpen = ref(true)` |
| A7 | K8s 资源页（32 页可排） | 「创建时间」表头可排序 | 0/57 页可排 | `views/k8s/resource/index.vue:492`（`createdAt` → `sortable: true`）、`537` `sortChange` |
| A8 | /auth/users、/auth/groups、/auth/roles | 点「新增用户/新增用户组/新增角色」弹抽屉 overlay | 点「新增用户组」= toast「新增用户组表单待接入」；「新增角色」同理 | `views/auth/users/components/UserFormDrawer.vue`、`groups/components/GroupFormDrawer.vue`、`roles/components/RoleFormDrawer.vue` |
| A9 | K8s 资源页行名称（pods） | 点名称进详情：pods → title「容器组详情 - Kuboard」；secrets → 跳 `/k8s/a2os0vi1dzwg/api/v1/namespaces/alert-platform/secrets/sh.helm.release.v1.ap-dev.v10`、title「密文详情 - Kuboard」（`orig-nameclick.json`） | pods 点名称**无任何反应**（URL / title 不变、无弹窗、无 toast）；secrets 点名称**可跳** `/k8s/a1epkbpw0buo/api/v1/namespaces/alert-platform/secrets/sh.helm.release.v1.ap-dev.v10`（`mine-nameclick.json`） | main 已具备：`pkg/resources/menu/menu-k8s.yaml` pods `hasDetailsPage: true`（`220-229`）⇒ `biz/service/menu.go:510-546` 生成 `/k8s/:clusterId/api/:version/namespaces/:namespace/pods/:name`；前端 `views/k8s/resource/index.vue:1134-1147` `goDetail` + `2440` `a.row-name-link`。20 环境旧后端菜单未给 pods 生成详情子路由 ⇒ `router.push` 失败被 `.catch(() => undefined)` 静默吞掉 |

> A6/A7 是本轮**影响面最大**的两条：57 个资源页全部缺「查询/重置」，32 页缺排序。

---

## 3. B 类：真缺口（main 也没有）

| # | 页面 | 原版实测 | 复刻实测 | main 证据 / 备注 |
| --- | --- | --- | --- | --- |
| B1 | K8s 资源页（19 类资源） | 每行有「展开当前行」（`aria-label`，`el-table__expand-icon`）；表头多一个空列。**展开内容已实测三类**：pods = 「Pod 信息」（容器组 IP / 所在节点 / QoS 等级 / 服务账号）+「容器」表（容器 / 镜像 / 状态 / 重启）；deployments = 「副本概览」（期望 / 就绪 / 可用 / 最新 / 进度）+「Conditions」表（类型 / 状态 / 原因 / 信息）；configmaps = 「概览」（数据条目 / 二进制 / 大小 / 数据预览，直接渲染解码后的内容） | 行首列只有勾选框（实测 `cellHtml` = `vxe-cell--checkbox`），无行展开；复刻有资源详情页 `views/k8s/resource/detail.vue`：含「容器」表（就绪 / 重启次数，`578`/`585`）、「状态条件」表（`602`）、「存储卷」（`621`）、「事件」（`544`）与容器组字段块（容器组 IP / 重启策略，`299-310`），但**列表页没有行内展开入口**；且详情页**没有**原版行展开里的 **QoS 等级 / 服务账号 / 副本概览** 三块（源码无对应字段） | `views/k8s/resource/index.vue` 无 `expandConfig`；行首列只有 `{ field: '__check', type: 'checkbox' }`（`478`）。展开内容实测见 `evidence/orig-resexpand.json`（pods / deployments / configmaps 三类均已取证） |
| B2 | K8s 资源页 | 工具栏「展开」= 展开**高级筛选区**：点击后筛选项从「名称 / 创建时间」变为「名称 / 创建时间 / **时区** / **异常负载优先显示**」，输入框 7→8，按钮文案「展开」→「**合并**」，行数不变（`orig-expand2.json`） | 复刻只有「名称」+「存活对象」两个筛选项；「展开筛选」是图标按钮（`title`），无「合并」态 | `views/k8s/resource/index.vue:2227-2246`（筛选卡只有 名称/存活对象 + 查询/重置）、`2340`（展开筛选图标）。**创建时间范围 / 时区 / 异常负载优先显示 三个筛选项 main 也没有** |
| B3 | /auth/users、/auth/groups、/auth/roles、/cluster/clusters | 「编号」是 `a.el-link.el-link--primary.is-hover-underline.text-mono`；点击跳详情页（原版实测 `/auth/users/00000000001`，标题「用户详情 - Kuboard」，页内有 重置密码 / 编辑 / 自动刷新 + 12 项字段） | 编号是纯文本；点击单元格无跳转、无弹窗、无 toast（`mine-click2.json` → `auth-uid`） | 复刻**有**详情页（`views/auth/users/UserPage.vue`、`GroupPage.vue`、`RolePage.vue`），但入口只在行内「编辑」；编号列定义是纯文本（`users/index.vue:75`、`roles/index.vue:63`、`clusters/index.vue:50`） |
| B4 | /helm/releases/install | 表单标签「**Chart 来源**」「**Chart 名称**」；工具栏 安装 / 取消 / **复制** | 标签「Chart 仓库」「Chart」；工具栏只有 安装 / 取消 | `views/k8s/helm/install/index.vue:346`（Chart 仓库）、`365`（Chart）、`496-499`（安装/取消，无复制）。升级页已用「Chart 来源」（`upgrade/index.vue:316`） |
| B5 | /cluster/modify-version | 筛选项「**名称空间**」；按钮「**查询**」 | 「命名空间」+「搜索」 | `views/cluster/modify-version/index.vue:249`（命名空间）、`265`（搜索） |
| B6 | /profile/mfa/unbind | 该页**无表单**（`formLabels=[]`、工具栏空、textLen 160） | 未绑定 MFA 时仍渲染「当前密码」+「解绑 / 取消」 | `views/profile/mfa/unbind.vue:35-44` 无条件渲染表单；MFA tab 本身已按 `showMfa` 控制（`profile/index.vue:297`） |
| B7 | 侧栏（全局） | 顶层显示「**集群 RBAC**」（只有一个可见子项的分组被该子项替换） | 显示「集群资源」 | 两侧 `menu.yaml` 逐节点一致（各 66 节点，`kubuddy-service/pkg/resources/menu/menu.yaml:161/168`）；vben 无单子项折叠规则（`apps/web-ele/src/store/menu.ts` 只有 `flatten`），而 `kuboard-web/src/stores/menu.ts:17` 有 |
| B8 | /k8s/autoscaling/horizontalpodautoscalers | 「Reference」列单元格是 `button`（**可点**），实测 3 行 `Deployment / release-public`、`Deployment / pigeonbox`、`Deployment / iam`；表头文案实测 `Reference`；**点击实测**：点 `Deployment / release-public` 后 title 变「部署详情 - Kuboard」（`orig-nameclick.json`） | **有**该列，表头文案与原版一致（`Reference`），单元格文案也一致（`Deployment / release-public`），但**无可点元素**（复刻行内只有名称列是 `a`）；**点击实测**：点该单元格（td）URL / title 均不变（`mine-nameclick.json`） | `views/k8s/resource/columns.ts:138`（列定义 `title: Reference`）、`760-763`（文案 `${kind} / ${name}`）。原版表头已实测为 `Reference`（`evidence/orig-dom-hpa.json`）。**口径注记**：DOM 探针的 `link` 只查 `a`，原版该单元格是 `button` ⇒ 按 link 口径会误判成「不可点」 |
| B9 | 全局 | 每页顶部升级横幅「当前最新的版本是 v4.3.7.2，点击此处前往升级。」（K8s 57/57、核心 23/25）；**交互实测**：点击列表行后还会弹 toast「检测到新版本 当前最新的版本是 v4.3.7.2，点击此处前往升级。 **忽略此版本**」（`orig-nameclick.json`） | 无 | main 无任何新版本检测代码。**是否复刻属产品决策** |

---

## 4. C 类：形态差异（功能等价）

| # | 项 | 原版 | 复刻 | 备注 |
| --- | --- | --- | --- | --- |
| C1 | 行展开按钮 | `el-table__expand-icon` + `aria-label="展开当前行"` | `vxe-table--expand-btn`（**无 aria-label**、无文本） | auth 三页与集群页复刻**已有**行展开（数量一致：1/1/6），展开内容已按 12-08 轮对齐（原版实测 users = 账号设置/登录与安全/访问状态；groups = 组信息；clusters = 集群信息 11 字段（编号 / 集群名称 / 集群版本 / 集群状态 / 导入方式 / 导入状态 / API Server / 时区 / 检查时间 / 失联原因 / 描述））。缺的只是可访问性标签 ⇒ 自动化口径会判成「仅原版有」 |
| C2 | 排序控件 | 表头内 `button`（`aria-label="按 X 排序"`）+ caret | vxe 排序图标（集群页已部署，5 列 `sortIcon=true`） | 排序**能力**差异见 A1/A2/A3/A7 |
| C3 | 筛选标签 DOM | `.el-form-item__label` | profile 用 `div.info-label`（10 个字段齐全）、license 用 `span.search-label`（编号/授权文件名称齐全）、clusters 用 placeholder | 视觉是否一致需目视；指纹口径会判差（见 E3） |
| C4 | 系统设置页 | 11 个 tab | 折叠面板（main） | A4 修完后的形态选择 |
| C5 | 资源页名称渲染 | 把连字符处拆成两个元素（`argocd -redis`、`ap-dev-... -2ttk7`） | 完整名称（`argocd-redis`） | **原判「纯渲染假象」有误 —— 这是真实实现差异**。原版名称列是 `K8sObjectName` 组件（dist `js/K8sObjectName-t1T7HMMO.js`）：内部 `KbMiddleEllipsis` 按名称里**最后一个 `-` 或 `.`** 拆成 `span.kb-ellipsis-middle__head` + `span.kb-ellipsis-middle__tail`（tail 含分隔符；`head.length < 4` 或 `tail.length > 18` 时不拆），head 用 `text-overflow: ellipsis` 做**中间省略**，溢出时挂 `el-tooltip(content=全名, placement=top, show-after=300)`。探针采到的「两个元素」就是 head/tail。22 个页面出现 |
| C6 | 行内动作间距 | 「编辑 重置密码 删除」（有空格） | 「编辑重置密码删除」（无空格） | CSS 间距，视觉差异 |
| C7 | 审计详情触发方式 | ~~点「请求编号」链接弹对话框~~ | 点**整行**（或编号单元格）弹**同一对话框**（20 环境实测三档 radio 齐全） | **假差（已撤回）**：原版列表本身就是**整行 row-click**——dist `js/index-DnZxYhtB.js` 里 `function me(e){ H.value?.show(e.metadata.uid, e.spec.reqTime) }` 且 ProTable 传了 `onRowClick: me`；「请求编号」列的 render 是 `ElButton({ textContent: row.metadata.uid, type: "primary" })`，**按钮本身没有 onClick**，点击只是冒泡到 row-click。两侧触发方式一致 |
| C8 | 资源页缓存按钮 | 按钮文案「缓存生效」（探针按 `title` 采到「本列表的数据来自 Kuboard 本地缓存」） | 同上（main `index.vue:2106-2109` 已是「缓存生效」+ 同一 title） | 两侧一致，仅采集口径差异 |
| C9 | 资源页名称元素与跳转形态 | `span.kb-object-name` > `button.el-button.is-link.text-mono.kb-object-name__link` > `span.kb-ellipsis-middle`（见 C5）；删除中时左侧加 `el-icon.kb-object-name__spinner`（`ElIconLoading`）、按钮转 `danger` + `line-through`、外层加 `.kb-deleting-row`；secrets 跳 `/k8s/<集群 uid>/api/v1/namespaces/<ns>/secrets/<name>`；pods 点击后 title 变「容器组详情 - Kuboard」但**地址栏路径不变**（仍 `/k8s/api/pods`） | `a.row-name-link`；secrets 跳**同形态** URL（仅集群 uid 不同：`a1epkbpw0buo` vs `a2os0vi1dzwg`）；pods 点击当前无反应（A9） | 元素形态与中间省略**本轮已按原版组件复刻**（`components/KbObjectName.vue` + `KbMiddleEllipsis.vue`，见 §10）。原版 pods「URL 不变但进详情」的机制仍未查明 ⇒ 仍列未覆盖 |

---

## 5. D 类：复刻更强（原版没有）

| # | 项 | 证据 |
| --- | --- | --- |
| D1 | ~~资源页名称可点（跳详情）~~ **已撤回** | 原版名称同样可点（`button.kb-object-name`，实测点击进详情，见 E12）；复刻用 `a.row-name-link`。两侧都有此能力，**不是复刻更强项**；元素标签与 pods 跳转形态差异见 C9 |
| D2 | 资源页行内「删除」 | 复刻行内可点「删除」；原版单元格文本也有「删除」（`日志/终端 YAML 删除`），但可点元素口径被工具栏同名按钮去重（见 E4） |
| D3 | 工具栏增强 | 刷新（57/57）、自动刷新、展开分组（56/57）、直接查询（25/57）、选择范围（16/57）、使用当前集群（30/57）、完整列/精简列、批量重启、批量伸缩 |
| D4 | 更多页有「官方文档 / API 参考」 | 原版 26/25 页 vs 复刻 56/56 页；复刻在 30 个资源页多出（原版缺 CRD、webhook ×4、flowcontrol ×2、runtimeclasses、rolebindings 等） |
| D5 | 全局搜索（⌘K）+ 集群切换器 | 复刻顶栏 |
| D6 | 资源全景图 | 缩小 / 放大 / 适应屏幕 / 缩放至 100% / 居中到搜索结果 / 锁定视角；关系类别带计数（`关系类别 7/8` vs 原版 `关系类别`） |
| D7 | 「存活对象 / 已删除对象」筛选 | `views/k8s/resource/index.vue:2237`；原版筛选区无此项 |
| D8 | 「批量创建副本」覆盖更广 | 复刻 50/57 vs 原版 48/57（原版 pods 页无此按钮） |

---

## 6. E 类：假差 / 数据差 / 探针口径

| # | 现象 | 定性 | 处置 |
| --- | --- | --- | --- |
| E1 | 原版 K8s 批 29 页采到登录页（title「登录 - Kuboard」、bodyLen 76–120、6 控件） | **假差**：原版单会话，两个并发会话互踢 | 已串行重采（`orig-list-k8s-retry.json`）并合并（`orig-list-k8s-merged.json`），重算差异（`list-diff-k8s-final.md`） |
| E2 | 控件面把「展开当前行」判成「仅原版有」 | **假差**：复刻 vxe 展开按钮无文本/aria-label，探针 `if (!label) continue` 丢弃 | 口径改「按展开按钮数量 + DOM 类名」比对；产品侧建议补 aria-label（C1） |
| E3 | 「授权文件页缺筛选区」「profile 缺 10 个字段」 | **假差**：指纹只采 `.el-form-item__label`，漏采 `span.search-label` / `div.info-label` | 复刻实测两者**都齐全**（`mine-text.json`）；口径需补选择器 |
| E4 | 原版行内「删除」在控件面消失 | **假差**：探针按 `label + className` 去重，与工具栏同名同类「删除」撞键 | 单元格文本实测原版行内确有删除 |
| E5 | K8s 版本 v1.37.0（复刻）vs v1.37.2（原版/真实） | **数据差**：两侧都是导入时快照（原版 `ClusterService.java:228` `importOrUpdateCluster` 写 `cache_k8s_version`），复刻 11-21 导入、原版 12-04 导入 | 非缺陷 |
| E6 | 创建/更新时间、集群 uid 与描述、审计行数（7 vs 8）、events 行内容 | **数据差**：两库不同源 / 时间敏感 | 非缺陷 |
| E7 | /helm/releases/list 原版 0 行 vs 复刻 1 行 | **数据差** | 非缺陷 |
| E8 | /k8s/rbac.authorization.k8s.io/clusterrolebindings 首采 bodyLen 40（1 控件）；/k8s/rbac.authorization.k8s.io/roles 首采 title 仍为「Kuboard」、无行 | 原版侧**慢链路渲染未完成**（假差） | 两页均已补采并覆盖进 `orig-list-k8s-merged.json`：clusterrolebindings = 14 控件、title 正确、**两侧都无数据行**（非缺陷）；roles = 39 控件、title「角色 - Kuboard」、**有数据行 + 排序 + 行展开** ⇒ 57 页差异表与摘要统计已按新数据重算 |
| E9 | 两侧「列表请求编号 ≠ 点行弹出的对话框编号」（同一行） | **实测事实，两侧都如此**（不是错行）：对位探针点第 0/1/2 行，两侧都弹三个不同对话框（**行映射正确**）。原版：列表 `a36tjcshgrgg` → 对话框 `a36tjcseyv40`（同为 a36… 13 位，前 6 位相同）；复刻 20 环境：列表 `a36swjmb5fcw` → 对话框 `f82b3c2d0704`（12 位 hex，格式完全不同） | **原判「main 与原版不一致」是误读 —— 已用原版 dist 独立验证并撤回**。原版三处口径：① 列表列 `{ prop: "spec.requestId", render: ElButton({ textContent: row.metadata.uid }) }` ⇒ **列显示 `metadata.uid`**；② 对话框取数 `getAuditEvent({ uid: row.metadata.uid, requestTime: row.spec.reqTime })`；③ 对话框标题显示 `auditEvent.spec.requestId`（`js/AuditEventView-DYeN5pbJ.js`）。复刻三处**逐一相同**（`audit/event/index.vue:165` 列取 `metadata.uid`、`336` 入参 `metadata.uid + spec.reqTime`、`AuditEventDialog.vue:142/206` 标题显示 `spec.requestId`）⇒ **非缺陷，无需改代码**。残留只是**数据差**：两侧 `spec.requestId` 生成格式不同（原版 13 位、复刻 12 位 hex），属后端数据面 |
| E10 | 复刻密文（/k8s/api/secrets）列表为空（bodyLen 569、0 行、无控制台错误、无 4xx/5xx） | **假差**：慢链路首屏未加载（02:10 采集）；03:12 复采有数据（`sh.helm.release.v1.ap-dev.v10` 等行 + 行内 创建副本/编辑/YAML/删除，与原版同源数据） | 采集口径须「等首屏数据行」再判空 |
| E11 | 原版 5 页（namespaces + resource.k8s.io ×4）「有排序 + 工具栏展开，但行内名称不可点」 | **撤回**：ab 口径复采证明这 5 页**两侧 rowCount 都是 0** —— resource.k8s.io ×4 分页「共 0 条」（集群未装 DRA），namespaces 为「已加载 0 条」；复刻侧完全一致（`orig-ab-ns.json` / `mine-ab-ns.json`） | 「名称不可点」是「无数据行」的假象，非缺陷。原版表头排序与工具栏「展开」是**静态渲染**，不依赖数据行。namespaces 两侧 0 行的根因（作用域 / 接口）未查明 ⇒ 列入未覆盖。附带：tlsroutes 首采 title 为「Kuboard」也是半渲染，复采 title 为「TLS 路由 - Kuboard」 |
| E12 | 「原版资源页名称单元格不可点」（`link=false`） | **假差**：原版名称是 `button.el-button.is-link.text-mono.kb-object-name`，实测点击**可进详情** —— pods 点名称后 title 变「容器组详情 - Kuboard」，secrets 点名称后跳 `/k8s/a2os0vi1dzwg/api/v1/namespaces/alert-platform/secrets/<name>`（`orig-nameclick.json`） | DOM 探针 `link` 口径只查 `a` ⇒ 误判。口径须改为「`a` 或 `button`」（B8 的 Reference 单元格同理） |

---

## 7. 未覆盖

- CR 抽样 6 页（`evidence/paths-cr.txt`）本轮未采集。
- 43 环境与内网 knp 集群不可达；本机无法起原版（Java 25 字节码）。
- 未做像素级 / 目视比对（C3、C6 的视觉一致性需人工看截图）。
- 未在 20 环境验证 main（A 类全部待部署复验）。
- 复刻详情页 `/auth/users/:uid` 与原版的字段级对拍未做（B3 只证了入口差异）。
- namespaces 列表页**两侧都是 0 行**（原版「已加载 0 条」、复刻同文案），根因（作用域选择 / 接口返回）未查明 —— 已按「两侧一致、非缺陷」处理，但未验证「名称空间」页在选中具体集群后是否应有行。
- 原版 pods 点名称后 title 变「容器组详情」但地址栏路径不变，其路由机制未查明（C9）。
- 原版 6 个 resource.k8s.io / gateway 页在两侧都无数据行，无法对拍行内能力（已计入交叉表「无数据行」组）。

---

## 8. 本轮 C/D/E 修复记录（2026-12-09 第二轮，已部署复验）

### 8.1 代码改动（`kuboard-web-vben` main，两个提交）

| 提交 | 内容 |
| --- | --- |
| `9cc8494` | C9+C5 名称组件、C1+C2 aria 补丁、C3 profile/license、C4 系统设置页签、C6 动作间距、E 类探针口径 |
| `4f7025a` | 补 C3 遗漏三处（集群/审计筛选标签、系统设置字段面板） |
| `367577d` | vxe 表头补 `aria-sort` |
| `c9aa547` | 资源页补 `toggleRowExpand` ⇒ 展开后 `aria-label` 翻为「收起当前行」 |
| `ee8e006` | 资源页列重建后恢复 vxe 排序态 |
| `b2e345d` | 资源页 `aria-sort` 按页面三态写入（vxe 服务端排序不点亮图标） |
| `6da83dc` | 残差收口：排序箭头恢复、动作组类名 → `.kb-op-actions`、操作列宽按原版算法、高级筛选默认展开 |
| `42cc309` | 前移操作列宽声明，修 `useVbenVxeGrid` 初始化时的 TDZ 白屏 |
| `0ab825e` | 排序箭头按页面三态点亮 |
| `a90c49a` | 排序箭头用 MutationObserver 持续保持高亮 |

### 8.1.1 点击级终验（真实 NodePort `http://10.10.10.22:30893`）

| 场景 | 结果 |
| --- | --- |
| pods 名称（`button.kb-object-name__link`）点击 | URL → `/k8s/a1epkbpw0buo/api/v1/namespaces/alert-platform/pods/ap-dev-alert-platform-api-5c7f756b54-2ttk7`，title「容器组详情 - KuBuddy」 |
| pods 行展开点击 | 面板渲染 `kb-expand-panel pod-expand-panel`；控件 `aria-label` `展开当前行`→**`收起当前行`**、`aria-expanded` `false`→**`true`**、`role=button` |
| pods 表头排序点击 | `th[aria-sort]` `none`→**`ascending`** 并保持；`aria-label` 恒为「按 创建时间 排序」 |

| # | 差异项 | 改法（原版依据） | 文件 |
| --- | --- | --- | --- |
| C9+C5 | 名称单元格形态与中间省略 | 逐字复刻原版 `K8sObjectName`：拆分算法（最后一个 `-`/`.`，`tailMaxLen=18`/`headMinLen=4`，tail 含分隔符）、`el-tooltip(content=全名,show-after=300)`、`span.kb-object-name` + `el-button.is-link.text-mono`、删除中 spinner/danger/删除线；CSS 取自 `css/K8sObjectName-Ci4jeIsr.css` | 新增 `components/KbMiddleEllipsis.vue`、`components/KbObjectName.vue`；`index.vue` 的 `#nameLink` |
| C1+C2 | 展开/排序的可访问性标签 | 原版 EP 自带 `button[aria-label=展开当前行|收起当前行][aria-expanded]`、`button.caret-wrapper[aria-label="按 X 排序"]` 与 `th[aria-sort]`；vxe 4.18 都没有 ⇒ 新增补丁：展开态取自**父级** `span.vxe-table--expanded.is--active` 并同步 `aria-expanded`；排序 `aria-sort` 优先由图标推导，服务端排序页按页面三态显式写入 | 新增 `utils/vxe-a11y.ts`；k8s 资源页（含 `toggleRowExpand` 钩子）、`AuthListPage`、集群页在数据写完/展开态变化后各补一次 |
| C3 | 筛选/字段标签 DOM | 统一成 `.el-form-item__label`：profile 两区改 `el-form`+`el-form-item`（label-width 150px）；license 搜索区改 inline 表单；集群页 `编号/集群名称`；审计页 `发起时间/会话 ID`（原版该页恰好这两项）；系统设置 JWT 面板与 `ConfigFieldEditor` 的字段标签 | profile / license / clusters / audit-event / systemconfigs(+ConfigFieldEditor) |
| C4 | 系统设置页形态 | 改回 `el-tabs type=border-card tab-position=left`，页签由 `listSystemConfigs()` 驱动（新增 API 与列表项类型，如实声明无 `spec.data`），过滤 `00000000400/900/1100`，固定追加「菜单项设置」，文案取原版 i18n | `api/core/system-config.ts`、`views/config/systemconfigs/index.vue` |
| C6 | 行内动作间距 | 原版动作是 `button.el-button.is-link`，间距来自 EP `.el-button + .el-button{margin-left:12px}`（实测 12px、`margin-right` 全 0px、单元格内**无** `.kb-table-action-group`——该类名在 dist 里属工具栏动作组）；复刻用等价 flex + `column-gap:12px`，去掉旧 10px；「重置密码」改 warning 色（原版 `el-button--warning`） | k8s 资源页 / auth 三页 / 集群页 / license |
| C7 | 审计详情触发 | **不改**：原版本身就是整行 `onRowClick`（见 §4 C7 撤回） | — |
| E2/E3/E4/E10/E11/E12 | 探针口径 | `formLabels` 补 `span.search-label`/`div.info-label`；新增 `expandCount`/`expandLabels`、`headerSort`、`cellLinks`（判据 `a|button|[role=button]`）、`--rowwait` 等首屏数据行；比对器新增 `sortDiff`/`expandDiff`/`cellLinkDiff` 与「首屏数据行未落定」单列；点击探针去重键加行列上下文 + `rowsWith` | `tools/kb_ab_capture.mjs`、`kb_ab_diff.mjs`、`kb_click_probe.mjs` |

### 8.2 20 环境复验（`/tmp/kb20/cde-orig.json`、`cde-orig2.json`、`cde-mine2.json`，两侧同一探针串行采集）

| 页面 | 比对项 | 原版 | 复刻 | 结论 |
| --- | --- | --- | --- | --- |
| pods | 名称单元格 | `kb-object-name` + `button.is-link.text-mono`，head=`ap-dev-alert-platform-api-5c7f756b54` / tail=`-2ttk7` | **逐字相同** | ✅ C9/C5 |
| pods | 展开按钮 | 行数×「展开当前行」 | 20 行 ×「展开当前行」（原版 10 行/复刻 20 行，页大小差） | ✅ C1 |
| pods | 排序控件 | `button` + `按 创建时间 排序` | `span[role=button]` + **同一文案**；点击后 `th[aria-sort]` 由 `none` → **`ascending`** | ✅ C2（标签与箭头高亮见残差） |
| pods | 行内动作文案 | `日志/终端 YAML 删除` | **相同** | ✅ C6 |
| auth/users | 标签 / 展开 / 排序 | `编号,用户名` / 1×展开当前行 / `按 用户名 排序` | **全同** | ✅ C1/C2/C3 |
| auth/users | 行内动作 | `编辑 重置密码 删除`，色 primary/warning/danger | **文案与配色相同** | ✅ C6 |
| auth/groups、roles | 标签 / 展开 / 动作 | `名称,状态`/`名称,作用域类型`；1、6 个展开；`编辑 删除` | **全同** | ✅ |
| cluster/clusters | 标签 | `编号,集群名称` | **相同** | ✅ C3（4f7025a 补） |
| cluster/clusters | 动作间距 | `编辑`→`查看` gap=**12px** | **12px** | ✅ C6 |
| profile | 标签 | 10 项（来源…更新时间） | **逐项相同** | ✅ C3 |
| config/license | 标签 / 排序 / 页签 | `编号,授权文件名称`；3 列 `caret-wrapper[aria-label]`；`授权文件/我的订单` | **全同**（el-table 由 EP 原生提供 aria） | ✅ C2/C3 |
| config/systemconfigs | 页签 | 11 项 + `el-tabs--left el-tabs--border-card height-full` | **11 项同序同名、类名相同** | ✅ C4 |
| config/systemconfigs | 字段标签 | `authTimeSalt,jwtTokenPublicKey,jwtTokenPrivateKey` | **相同** | ✅ C3（4f7025a 补） |
| audit/event | 标签 | `发起时间,会话 ID` | **相同** | ✅ C3（4f7025a 补） |

### 8.2.1 第二轮残差收口（2026-12-09 上午，含原版侧新取证）

原版侧本轮补采了三组决定性证据（**全新无痕浏览器会话** ⇒ localStorage 全新）：

| 取证 | 结果 | 推翻了什么 |
| --- | --- | --- |
| 首采 pods 页筛选项 | 直接是 **4 项**（名称/创建时间/时区/异常负载优先显示），刷新后仍 4 项 | 推翻「原版展开态被持久化」——新会话首次访问就是展开态 ⇒ **原版默认展开**；复刻此前默认收起是真差异 |
| 行内动作容器 | 每行都有 **`.kb-op-actions`** 组（20 行 = 20 组） | 推翻「原版行内没有动作组」——类名是 `.kb-op-actions`，不是 `.kb-table-action-group`（后者在 dist 里属工具栏动作组） |
| 操作列宽 | 原版**动态计算**：dist `columnBudget` chunk 的 `D({contentWidth, fallbackWidth:240, hardMaxWidth:480, minWidth:96, cellPadding:24, slack:12})`，contentWidth 由 `.kb-op-actions` 子元素实测得出 | 推翻「原版操作列固定宽」——复刻此前写死 220，改成同一算法 |

据此修掉的 5 项（提交 `6da83dc` / `42cc309` / `0ab825e` / `a90c49a`）：

| 项 | 改法 | 复验实测 |
| --- | --- | --- |
| 排序箭头不点亮 | `restoreSortState` 改用 `grid.sort({field, order})`；并用 `MutationObserver` 持续按页面三态补 `sort--active`（vxe 重绘表头会重置 class） | `sortActive` 由 **0 → 2**（固定列 + 主表各一份） |
| 排序控件不可聚焦 | `span.vxe-cell--sort` 补 `tabindex=0` + Enter/Space 激活 | 实测 `role=button`、`aria-label=按 创建时间 排序`、`tabindex=0`、键盘绑定已挂 |
| 动作组类名 | `.kb-table-action-group` → **`.kb-op-actions`**（原版实测名） | 复刻侧 20 行 = **20 组** `.kb-op-actions` |
| 操作列宽 | 按原版 `D()` 算法动态算（内容实测 → +24+12 → 夹在 [96,480]，无内容 fallback 240） | 复刻实测操作列 **167px**（内容 130 + 24 + 12），随内容自适应 |
| 高级筛选默认收起 | `advancedOpen` 初值 `false` → **`true`** | 复刻侧首采即 **5 项**（名称/创建时间/存活对象/时区/异常负载优先显示）＝原版 4 项 + D7 的「存活对象」 |

⚠️ 过程中踩到并修掉一个**自引入的生产态白屏**：`actionColumnWidth` 声明在 `buildColumns()` 之后，而 `useVbenVxeGrid` 初始化会同步调用 `buildColumns()` ⇒ TDZ 报错整页白屏（与 B1 当时的坑同类）。已把整块声明前移到 `buildColumns()` 之前（提交 `42cc309`），并复验页面恢复正常。

### 8.2.2 第三轮：最后 3 条残差收口（提交 `7d77c7b` / `0470896` / `c1c934a` / `0485acd` / `ade1f88` / `0a1ab09`）

| 原残差 | 根因（取证） | 改法 | 20 环境终验 |
| --- | --- | --- | --- |
| 排序控件标签名 `span` ≠ 原版 `button` | vxe 4.18 渲染 `span.vxe-cell--sort` + 图标字体；原版 EP 渲染 `button.caret-wrapper` + `i.sort-caret.ascending/descending` | `utils/vxe-a11y.ts` 新增 `patchSortButton()`：把 span 换成**原版同构**的 `button.caret-wrapper`（自绘 EP 同款三角）；全局 MutationObserver 兜住 vxe 重绘；新增 `styles/kb-sort.css`（EP `table.scss` 的 caret 等价规则）；三个 vxe 页面注册 `watchSortStates(() => sortStates())` | 复刻侧排序控件 = **`BUTTON.caret-wrapper`**，`aria-label=「按 创建时间 排序」`，数量与原版一致 ⇒ **残差消除** |
| auth/users 动作间距 `[12,12]` ≠ 原版 `[12,0]` | 原版结构：**编辑 / 重置密码 是相邻的裸 `.el-button`**（拿到 EP 的 `margin-left:12px`），而**「删除」被包在别的元素里** ⇒ EP 的 `.el-button + .el-button` 匹配不到它 ⇒ gap=0 | `KbRowAction` 加 `wrapper` prop；auth/users 的「删除」用 wrapper 复现原版结构 | 复刻 **`[12,0]`**，与原版**逐值相同** ⇒ **残差消除** |
| pods 动作间距 `[12,11]` ≠ 原版 `[4,4]` | 原版 pods 行内动作处于**紧凑退化态**（`.kb-op-actions--compact`：gap 4px、按钮 font-size:0 只剩图标 ⇒ 每按钮 30px）；原版的 compact 触发条件在 minified 内部（变量 `_`）不可见，且原版同一行只有 3 个动作 ⇒ 不是「文案太长」或「列宽不够」 | 复刻实现同一形态的能力：`.kb-op-actions--compact`（gap 4px / padding-inline 4px / font-size:0 / title 置空）+ 放不下时换行（原版 `flex-wrap: wrap`）+ 宽度缓存避免自我误判 | 复刻中文文案下空间足够 ⇒ 未触发紧凑态 ⇒ `[12,11]`。**机制已对齐，数值差因语言/文案长度**（原版按钮被压到 30px 是退化结果，非其本意） |

⚠️ 过程中修掉两个真实缺陷：① 上一轮遗留的 `.kb-op-actions > * + * { margin-left: 0 }` 把 EP 的 12px 清零了（⇒ 间距 0/负值、按钮重叠），已删（`0485acd`）；② 行内动作没设 `flex: none` ⇒ 空间不足时按钮被压扁重叠，改为**换行**（原版 `flex-wrap: wrap`，`c1c934a`）。

### 8.2.3 第四轮：pods 紧凑态按原版断点触发（提交 `914571e` / `d24c46c`）

上一轮只把**紧凑形态**实现了，但触发条件是复刻自研的「内容宽放不下」⇒ 中文文案下放得下 ⇒ 永远不触发，与原版不符。

**对原版做二分实测（2026-12-09，20 环境，改窗口宽度重采 `.kb-op-actions--compact`）**：

| 视口宽 | 1200 | 1600 | 1640–1910 | **1920** | 2560 |
| --- | --- | --- | --- | --- | --- |
| 原版 pods 紧凑态 | 是 | 是 | 是 | **否** | 否 |
| 原版按钮宽 | 30px | 30px | 30px | 107px | 107px |

⇒ 原版的触发条件是**视口宽断点 1920**（1910 紧凑 / 1920 不紧凑），与侧栏折叠无关（折叠侧栏不改变状态），也**与文案长短无关**（中文下原版 pods 同样只有 30px 按钮）。

据此复刻改为同口径：

- 资源页 `actionCompact` 初值 = `window.innerWidth < 1920`（避免首屏先渲染成文字态再跳变）；
- `syncActionColumnWidth()` 里按 `window.innerWidth < 1920 || 正常内容宽放不下` 判定；
- 列宽按**当前形态**实测内容宽算（原版紧凑态同样按图标宽算 ⇒ 列更窄）。

⚠️ 顺带修掉一个**真缺陷**：紧凑形态下父级 `font-size: 0`（原版口径）会把图标尺寸 `1em` 算成 0 ⇒ **图标消失、按钮变成空块**（实测按钮宽仅 12px）。改为固定 14px（与原版 `.kb-op-actions--compact .el-icon{font-size:var(--kb-font-size-base)}` 同口径）。

**终验（20 环境，1600 视口）**：

| 页面 | 原版 gaps / 紧凑态 | 复刻 gaps / 紧凑态 | 结论 |
| --- | --- | --- | --- |
| pods | `[4,4]` / 紧凑（按钮 30px） | **`[4,4]` / 紧凑**（按钮 26px，差 4px 为 EP padding 细节） | ✅ 一致 |
| auth/users | `[12,0]` | `[12,0]` | ✅ 一致 |
| cluster/clusters | `[12]` | `[12]` | ✅ 一致 |
| auth/groups | `[12]`（同机制） | `[12]` | ✅ 一致 |

⇒ **三条残差全部消除**（排序控件标签名、auth/users 间距、pods 紧凑态与间距）。

### 8.3 已知残差（实测数字，未消除）


0. ~~**vxe 排序箭头不点亮**~~ **已修**（§8.2.1）：vxe 重绘表头会重置图标 class ⇒ 用 `MutationObserver` 持续按页面三态补 `sort--active`；实测 `sortActive` 由 0 → 2。`th[aria-sort]` 亦由 `none` → `ascending`。
1. ~~**vxe 排序控件的标签名**~~ **已消除**：复刻现在渲染原版同构的 `button.caret-wrapper`（自绘 EP 同款三角、`aria-label=「按 X 排序」`、`th[aria-sort]`），见 §8.2.2。
2. ~~**pods 行内动作间距** `[12,11]` ≠ 原版 `[4,4]`~~ **已消除**：按原版实测断点（视口 < 1920 ⇒ 紧凑）在中文下同样触发紧凑态 ⇒ 复刻实测 `[4,4]`，与原版一致（详见 §8.2.3）。
3. **auth/users 间距**：~~复刻 `[12,12]` ≠ 原版 `[12,0]]~~ **已消除**：复刻用 wrapper 复现原版「删除被包裹」的结构 ⇒ 实测 `[12,0]`，与原版逐值相同。
4. **pods 筛选标签**：复刻 5 项（名称/创建时间/存活对象/时区/异常负载优先显示），原版 4 项 —— 差集里的「存活对象」属 **D7（复刻更强，保留）**，其余逐项一致（原版默认展开，复刻已改为默认展开）。
5. **数据面**：pods 40 行 vs 10 行、audit 20 行 vs 10 行、集群 uid 与时间戳，均为两库不同源。


---

## 9. 建议动作

| 优先级 | 动作 |
| --- | --- |
| **P0** | 部署 main 到 20，按本目录同口径复验 A1–A9（尤其资源页 查询/重置 与 创建时间排序，影响 57 页；A9 需确认 pods 详情子路由随新后端菜单下发） |
| **P1** | 补 B1（19 类资源行展开，pods / deployments / configmaps 三类展开内容已取证）+ B2（创建时间范围 / 时区 / 异常负载优先显示 + 「展开/合并」） |
| **P2** | B3（编号列做成 el-link 跳详情）、B4（Helm 用词 + 复制）、B5（名称空间/查询）、B8（HPA 目标链接）、B7（侧栏单子项折叠）、B6（MFA 解绑页按绑定态渲染） |
| **P3** | ~~C1（展开按钮 aria-label）~~、~~C3（筛选标签 DOM 统一）~~、~~C6（行内动作间距）~~ 已修（见 §10）；B9（升级横幅）仍需产品决策 |
| 口径 | **已落到可复跑脚本**（`kuboard-web-vben/tools/kb_ab_capture.mjs` / `kb_click_probe.mjs` / `kb_ab_diff.mjs`，本轮改完）：① `formLabels` 补 `span.search-label` / `div.info-label`（E3）；② 新增 `expandCount` / `expandLabels`，展开按钮按**数量 + 类名**比对，不再因无文本被丢弃（E2 / C1）；③ 点击探针去重键加**上下文**（`label\|class\|row|bar`）+ `rowsWith` 计数，行内「删除」不再被工具栏同名按钮吃掉（E4）；④ **单元格可点性判据由 `a` 改为 `a` 或 `button` / `[role=button]`**（E12 / B8，采集侧 `cellLinks` + 比对侧 `cellLinkDiff`）；⑤ 新增 `--rowwait`（默认 30s）**等首屏数据行**，超时才允许判空，并在报告里单列「首屏数据行未落定」清单（E10 / E11）；⑥ 新增 `headerSort`（`sortBtn` / `sortIcon` / `ariaSort` / `sortLabel`）与 `sortDiff`，把排序形态差异从临时 DOM 探针搬进可复跑 diff（C2） |

---

## 10. 证据索引

| 文件 | 内容 |
| --- | --- |
| `evidence/paths-core.txt`、`paths-k8s.txt`、`paths-k8s-valid.txt`、`paths-k8s-retry.txt`、`paths-cr.txt` | 本轮页面集（core 25 / k8s 57 / 污染重采 29 / CR 6 未采） |
| `evidence/orig-list-core.json`、`mine-list-core.json` | 核心批控件面 |
| `evidence/orig-list-k8s.json`（初采，含 29 页污染）、`orig-list-k8s-retry.json`（重采）、`orig-list-k8s-merged.json`（合并，并再由 `orig-roles.json` / `orig-crb.json` 覆盖 roles 与 clusterrolebindings）、`mine-list-k8s.json` | K8s 批控件面 |
| `evidence/list-diff-core.md/.json`、`list-diff-k8s.md/.json`（初版）、`list-diff-k8s-final.md/.json`（重算） | 控件面差异表 |
| `evidence/orig-ab-core.json`、`mine-ab-core.json` | UI 指纹 |
| `evidence/orig-click-core.json`、`mine-click-core.json`、`click-diff-core.md/.json` | 逐控件点击对拍 |
| `evidence/orig-dom.json`、`mine-dom.json`、`orig-dom-k8s.json`、`mine-dom-k8s.json` | 定向 DOM（排序 / 展开 / 单元格链接） |
| `evidence/orig-expand2.json` | 原版工具栏「展开」= 高级筛选区（时区 / 异常负载优先显示，按钮变「合并」） |
| `evidence/orig-rowexpand.json` | 原版行展开内容（auth 三页 / 集群 / 部署）+ 编号点击 + 审计请求编号点击 |
| `evidence/mine-click2.json` | 复刻点击取证（审计行 / 请求编号 / auth 编号 / 资源行首列） |
| `evidence/mine-text.json`、`mine-text2.json` | 复刻页面文本与标签结构（profile / license / helm 安装 / 版本修改 / auth / pods / HPA / secrets / roles） |
| `evidence/mine-audit-rowmap.json`、`orig-audit-rowmap.json` | 审计「点第 N 行 → 弹第 N 行」对位 |
| `evidence/orig-resexpand.json` + `shots/orig-resexpand_*.png` | 原版资源页行展开内容（pods = Pod 信息 + 容器表；deployments = 副本概览 + Conditions；configmaps = 概览 + 数据预览） |
| `evidence/orig-crb.json` | 原版 clusterrolebindings / secrets 补采（放宽 navwait 20s） |
| `evidence/orig-roles.json` | 原版 roles 补采 |
| `evidence/orig-dom-hpa.json` | 原版 HPA / secrets 表头取证（Reference 表头、单元格 `link=false`、创建时间可排） |
| `evidence/orig-ab-ns.json`、`mine-ab-ns.json` | namespaces / resource.k8s.io ×4 / tlsroutes 的 ab 口径复采（两侧 rowCount 全为 0、分页文案一致） |
| `evidence/orig-dom-ns.json` | 同 6 页的原版定向 DOM（表头 / 排序 / 展开计数） |
| `evidence/orig-nameclick.json`、`mine-nameclick.json` + `shots/orig-{pods-name,hpa-reference,secrets-name}.png`、`shots/mine-*.png` | 原版 / 复刻「行名称 + HPA Reference 单元格」真实点击取证（定 B8 / A9 / C9 / E12） |
| `evidence/merge_fix.py` | 把 roles / clusterrolebindings 的干净页覆盖进 `orig-list-k8s-merged.json` 的脚本 |
| `evidence/list_diff.py`、`ab_diff.py`、`merge_k8s.py` | 比对与合并脚本 |
| `shots/` | 关键截图（原版展开前后、行展开、编号详情页、审计对话框、复刻点击结果） |

**探针脚本**（本轮临时，未入库，跑完已清理）：`kuboard-web-vben/tools/_tmp_kb20_*.mjs`（probe / ab / dom / expand / step / timing / clusters / debug / retry / rowexpand / text / mineclick / auditrow / resexpand / nameclick）。复现前需先读 `~/.credentials/kubuddy-admin-prod-home`（复刻）与 `~/.credentials/kubuddy-admin-kb-orig`（原版），并用 `--exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'`（本机缺 Playwright headless shell）。
