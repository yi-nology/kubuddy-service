# 20 环境「最新版本 ↔ 原版」逐页对拍与对齐改造（2026-12-10）

环境：home-k8s（集群 apiserver `10.10.10.20:6443`，7 节点 arm64）
复刻（最新版本）：`http://10.10.10.22:30893`（kuboard-web-vben + kubuddy-service）
原版（基准）：`http://10.10.10.22:30896`（官方镜像 `kuboard:v4`，活体 bundle 版本常量 **v4.3.7.1**）

## 0. 结论

- 最新版本已编译并部署到 20 环境；线上 `/app/public/index.html` 的 sha256 与本地 `dist` **逐字节一致**。
- 逐页语义对拍：**86 个非 CRD 路由**逐列/逐行/行内动作/分页/工具栏比对，
  定位 **17 类真实口径差异**，本轮全部修完并在**线上复验**通过。
- 差异里最要紧的不是样式，而是**取值层错误**：字段读错位置（roleRef/subjects 在顶层）、
  阈值口径不同（手写相对时间 vs 原版 dayjs）、单位/基数不同（体积、就绪数）
  ⇒ 页面上的数字与文字与原版对不上。
- 工具侧另修掉两个「假差异来源」：vxe 固定列克隆导致行数翻倍；单会话互踢导致采到登录页。

## 1. 部署事实

| 项 | 值 |
|---|---|
| 前端 | `kuboard-web-vben/apps/web-ele/dist`，`pnpm build` EXIT=0 |
| 后端 | `kubuddy-service` → linux/arm64 静态（`go build` EXIT=0），**本轮未投递** |
| 投递 | `deploy/k8s-home/deploy_vben.sh`（1MB 分块 + 逐块 sha256 + 整包 sha256），`CTX=prod-home` 直连 |
| 线上校验 | `sha256(/app/public/index.html)` == 本地 dist；`/ping` → pong；滚动重启后 1/1 Ready |

**后端为什么不投递**：`kubuddy-service` 自上次线上构建（12-09 12:50）之后的提交只有 `docs/`
（8e2158e / 76396d7 / 2a97fac 全是文档），运行行为不变；而本机→集群通道实测只有 ~28KB/s
（1MB 分块一次 36s），76MB 二进制要 ~45min。脚本新增 `SKIP_BACKEND=1` 支持只发前端。

### 本轮修掉的两个「部署脚本自己踩的坑」（脚本不在 git 仓内，仅本机留存）

1. `timeout 120 k cp ...`：`k` 是 shell 函数，`timeout` 只能执行外部程序 ⇒ 每次秒失败
   （`failed to run command 'k'`）。必须展开成 `timeout 120 bash k.sh ...`。
2. 3MB 分块会被通道**静默截断**（本地 3145728 字节到 Pod 只剩 1671168，而 `kubectl cp` 返回成功）
   ⇒ 分块必须 ≤1MB，并且每块逐块 sha256 对账（脚本已按此加固）。

## 2. 对拍方法学

- 采集：`kuboard-web-vben/tools/kb_ab_capture.mjs`（Playwright 逐列/逐行/行内动作/分页数值）、
  `kuboard-web-vben/tools/kb_probe_page.mjs`（**本轮新增**：单页 DOM 取证 = 列文本 + 单元格 HTML + 克隆计数）。
- 比对：`kuboard-web-vben/tools/kb_ab_diff.mjs`（按**列标签**建索引比值，不按位置）。
- 原版规格的两个权威来源：① **活体 DOM**（20 环境 :30896）；② **原版前端产物**
  `kuboard-v4.3.7.1-source/frontend/dist/assets/js/*`（911 个 chunk，含各页 zh 字典）。
- 证据：`evidence/`（改前逐页差异 JSON、原版 DOM 探针、改后 DOM 探针、对拍路径表）。

### 工具侧修正（否则全是假差异）

1. **vxe 固定列克隆**：vxe 会把 fixed 列**再渲染一整份表**（`.vxe-table--fixed-left-wrapper`），
   采集器把两份都数了 ⇒ 复刻侧行数普遍是原版 2 倍（nodes 14 vs 7、pods 40 vs 20）。
   已排除克隆副本。
2. **单会话互踢**：两侧都强制同账号单会话；对比期间任何一次登录都会踢掉对方采集会话
   （表现为原版页面采到登录页 ⇒ 整页差异）。⇒ 采集期间不得再登录任一侧。

## 3. 已修复的 17 类差异（全部线上复验）

| # | 差异 | 原版（活体实测） | 修复前 | 修复后 |
|---|---|---|---|---|
| 1 | 相对时间口径 | 3 个月前 | 2 个月前 | dayjs `fromNow`（原版同实现） |
| 2 | 集群列表「导入方式」列 | 9 列含该列 | 8 列 | 恢复该列（kubeconfig 文件导入 / Secret Token 导入） |
| 3 | 节点内部 IP | 10.10.10.32+2408:… | 只 IPv4 | 列出全部 InternalIP（仍不含 Hostname） |
| 4 | PVC 状态 | 已绑定 | Bound | 中文 phase（原版 zh 字典） |
| 5 | PVC 容量 | 5Gi → 5Gi | 5Gi | 请求容量 → 实际容量 |
| 6 | Service 端口 | 8080→http/TCP、5432→5432/TCP [30543] | 8080/TCP | 端口→目标端口/协议 + NodePort |
| 7 | Ingress 入口地址 | - | 空 | 空值兜底「-」 |
| 8 | Ingress 路径→后端 | / → pigeonbox-frontend:http | / → pigeonbox-frontend | 带端口名；>3 条记「还有 N 条」 |
| 9 | NetworkPolicy 策略类型 | 出站 | Egress | 中文 |
| 10 | NetworkPolicy 选择器 | a · b | a, b= | 「 · 」分隔 |
| 11 | ConfigMap/Secret 不可修改 | 可以修改 | 否 | 可以修改 / 不可修改 |
| 12 | ConfigMap/Secret 大小 | 570 B、2.8 KB | 427 B、2.1 KiB | base64 原文长度 + 十进制单位 |
| 13 | Role 权限范围 | applications, applicationsets, appprojects +4 | 命名空间 | 规则资源去重排序取前 3 + 「+N」 |
| 14 | RoleBinding 绑定角色 / 主体数 | Role argocd-application-controller / 1 | 空 / 0 | roleRef、subjects 在**顶层**（此前只读 spec ⇒ 永远空） |
| 15 | DaemonSet 就绪 | 3/3 | 0/0 | status.numberReady / desiredNumberScheduled |
| 16 | Deployment 就绪 | 0/1 | 0/0 | 就绪文案按工作负载类型取数（此前被 Pod 容器口径遮蔽） |
| 17 | CRD Kind/作用范围/状态 | AccessControlPolicy / 集群级 / 已建立 | CustomResourceDefinition / Cluster / 空 | spec.names.kind + 中文 + Established 条件 |

附带修好：**ServiceAccount**「引用的 Secret / 镜像拉取 Secret」原版是**个数**（0），复刻给的是名字列表（空）。

### 回归防护

- 新增 `apps/web-ele/src/views/k8s/resource/__tests__/resourceRowParity.test.ts`（12 条断言）：
  用**真实对象夹具**（`fixtures/real-objects.json`，取自同一集群 home-k8s）逐项断言原版字面文本。
- 全仓单测 `npx vitest run apps/web-ele`：**64 文件 / 567 用例全绿**；`oxlint` 无告警。

## 4. 仍未收口（下一批）

| # | 差异 | 说明 |
|---|---|---|
| A | HPA「状态」列 | 原版「正常」vs 复刻「已到上限」：原版按 conditions 判定，复刻按 currentReplicas/maxReplicas 推算 |
| B | Secret「类型」列 | 原版未知类型渲染成 `typeUnknown <type>`（i18n key 兜底），复刻只给原始类型 |
| C | 节点页工具栏 | 原版有「添加筛选」+ 紧凑占用（CPU0% 内存0% 容器组24%），复刻没有，且多一个「批量打标签」 |
| D | 标签形态 | 原版多处是 el-tag / KbStatusPill（PVC 状态、策略类型、CRD 状态…），复刻多为纯文本（本轮只对齐文本口径） |
| E | 行展开内容 | 复刻展开态多出「存活对象」「时区」等字段 |
| F | 集群列表细节 | 原版有「列设置/搜索」圆钮、空态圆形图标、筛选区响应式 |

## 5. 复现命令

```bash
# 差分台（两侧同集群、独立后端；采集期间不要登录任一侧）
node tools/kb_ab_capture.mjs --base http://10.10.10.22:30896 --side orig \
  --out /tmp/ab-orig.json --paths "$(cat /tmp/abpaths.txt)" --no-pageropts \
  --exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
node tools/kb_ab_capture.mjs --base http://10.10.10.22:30893 --side mine \
  --out /tmp/ab-mine.json --paths "$(cat /tmp/abpaths.txt)" --no-pageropts \
  --exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
node tools/kb_ab_diff.mjs --orig /tmp/ab-orig.json --mine /tmp/ab-mine.json \
  --md /tmp/ab-report.md --json /tmp/ab-report.json

# 单页 DOM 取证（本轮新增工具）
node tools/kb_probe_page.mjs --base http://10.10.10.22:30896 \
  --paths /k8s/api/nodes,/k8s/api/persistentvolumeclaims --wait 30000

# 部署（直连 context；后端未变时只发前端）
SKIP_BACKEND=1 CHUNK_SIZE=1m CTX=prod-home bash deploy/k8s-home/deploy_vben.sh apply
```

## 6. 第二轮：单元格标签形态与 HPA 判定口径（2026-12-10 02:50）

第一轮把**文字口径**对齐后，剩下的是**形态**与**判定**差异。本轮把原版前端产物逐 chunk 反编译，
拿到每个单元格的判定算法、标签类型与文案，再照抄进复刻侧。

### 6.1 HPA 状态：判定口径纠正（此前是错的）

原版 `hpaListStatus-Dx8G90zN.js` 的算法**只看 `status.conditions`**，不看副本数：

| 条件 | 原版判定 | 标签 |
|---|---|---|
| AbleToScale=False 或 ScalingActive=False | 异常 | danger |
| AbleToScale=Unknown 或 ScalingActive=Unknown | 状态待确认 | warning |
| ScalingLimited=True（reason≠TooFewReplicas） | 已达副本上限 | info |
| ScalingLimited=True（reason=TooFewReplicas） | 已缩到下限 | info |
| 其余 / 无条件 | 正常 / 未知 | success / info |

复刻此前按 `currentReplicas ≥ maxReplicas` 推算 ⇒ 没有 ScalingLimited 条件时也报「已到上限」。

> 实测校准：2026-12-10 02:45 同时探两侧，**原版此刻也是「已缩到下限」且同款 info 深色标签**
> （enjoydream/release-public 的 ScalingLimited=True/TooFewReplicas）。
> 第一轮差异表里的「原版=正常」是**采集时点差**（HPA 条件随时间变化），不是口径问题 ——
> 这类会漂移的状态必须**同刻复测**才能定性。

### 6.2 单元格标签形态（此前复刻是纯文本）

| 列 | 原版形态 | 依据 chunk |
|---|---|---|
| PVC 状态 | el-tag effect=dark（已绑定 success / 等待中 warning / 已丢失 danger） | index-CidEVpdl.js |
| NetworkPolicy 策略类型 | el-tag effect=dark（双向·入站 primary / 出站 warning） | index-rES2Wrbq.js |
| CRD 状态 | el-tag effect=dark（已建立 success / 终止中 warning / 未建立 danger / 无状态条件 info） | index-D2fqRGxU.js |
| CRD 作用范围 | el-tag effect=dark（集群级 warning / 命名空间级 primary） | index-D2fqRGxU.js |
| ConfigMap/Secret「不可修改」 | el-tag（不可修改 warning dark / 可以修改 primary plain） | index-DvsWNT0b.js |
| Secret「类型」 | 已知类型 el-tag effect=dark；未知类型 = **「typeUnknown」plain 标签 + 原始类型** | index-DvsWNT0b.js |
| HPA 状态 / 副本 | el-tag effect=dark（正常 success / 副本 success，伸缩中 primary） | index-DkGnlP7H.js |
| 节点「内部 IP」 | 每个地址一个 span（IPv4 / IPv6 并排） | index-DSCu8BNq.js |

⚠️ Secret「类型」那条是**原版自己的兜底写法**：未知类型时它把 i18n **key 原文**「typeUnknown」
当文案渲染（没走翻译），再并排显示原始 type ⇒ 活体 DOM 就是「typeUnknown helm.sh/release.v1」。
复刻要一致就得照抄这个 key 文本（已加注释说明，避免后人当 bug 改掉）。

### 6.3 DOM 结构与排版类也一并对齐

- PVC「容量」：原版是 `<span class="pvc-storage-cell">` 里两段（次级色「请求 → 」+ 实际容量），
  复刻此前是一整串纯文本 ⇒ 本轮改成同构 DOM。
- 补齐原版排版类（逐字取自原版 CSS）：`.secret-type-wrap` / `.secret-type-raw`（Secret 类型标签 +
  原始类型并排，flex gap 6px）、`.np-selector`（选择器单行省略）、`.pvc-storage-cell`
  （inline-flex / gap 4px / baseline）。

### 6.4 落地方式

- 新增 `apps/web-ele/src/views/k8s/resource/cellFormat.ts`：集中承载原版口径（判定 + 文案 + 标签类型），
  页面插槽只负责渲染 ⇒ 口径与视图分离，改口径不动模板。
- 新增 `cellFormat.test.ts`（10 条断言，逐条写死原版字面文案与标签类型）。
- 全仓单测 **65 文件 / 574 用例全绿**；oxlint 仅剩 2 处 HEAD 就存在的告警。
- 线上复验（NodePort 30893）：HPA 状态/副本、PVC 状态、Secret 类型、CRD 状态与作用范围、
  NetworkPolicy 策略类型、ConfigMap 不可修改、节点内部 IP 的 DOM 与原版逐项一致。

### 6.5 第三轮：节点页「添加筛选」+ 紧凑资源占用（2026-12-10 08:20）

规格来源（原版产物）：`FilterBar-CBAJqDzA.js`（筛选条）、`LabelFilterChip` / `TaintFilterChip` /
`StatusFilterChip`（三个编辑器）、`Indicator.vue`（占用条）、`zh-DSLMAh6f.js`（中文词条）、
`Indicator-DsZwTfha.css`（占用条配色与隐藏规则）。

#### 6.5.1 「添加筛选」（原版节点页有、复刻没有的功能）

原版结构（活体 DOM：`.kb-filter-bar`，parent=`table-box`，位置在**筛选表单上方**）：
标题「筛选」/ 空态「未设置筛选条件」/ 条件标签（类型 + 值 + 编辑）/「清空筛选」/
编辑器 / 「添加筛选」下拉（标签·污点·状态）/ 右侧计数。

| 项 | 原版 | 复刻（本轮前 → 本轮后） |
|---|---|---|
| 工具条 | 有「添加筛选」 | 无 → **有** |
| 条件类型 | 标签 / 污点 / 状态 | 无 → **三类齐全** |
| 标签操作符 | 等于/不等于/存在/不存在/属于/不属于 | 无 → 齐全 |
| 状态选项 | 就绪/未就绪/已封禁/可调度 | 无 → 齐全 |
| 计数 | 无条件「共 N 条」/ 有条件「命中 X / 总 Y」 | 无 → 齐全 |

复刻是**客户端**匹配（原版走服务端 query），语义一致（`nodeFilters.ts`）。
实测交互：点「添加筛选」→ 选「标签」→ 填 `kubernetes.io/hostname=rpi5-022` → 应用 ⇒
行数 7→1、标签条出现「标签 kubernetes.io/hostname=rpi5-022 编辑」、计数「命中 1 / 总 7」。

#### 6.5.2 紧凑资源占用（CPU / 内存 / 容器组）

原版是表格上方的三条 `el-progress`（活体实测同一时刻两侧）：

| | 原版 | 复刻 |
|---|---|---|
| 可见文本 | `CPU12.5% 内存44.9% 容器组24.2%` | `CPU13.2% 内存44.9% 容器组25.3%` |
| title（含明细） | `CPU 13.2% [3.705/28]` 形态 | `CPU 13.2% [3.705/28]` 形态 |

口径 = **实际用量 ÷ 可分配量**：
用量来自 `metrics-server/nodes`（CPU/内存，量纲是 n/u/m 核与 Ki/Mi/Gi 字节 ⇒ 新增 `quantity.ts` 解析）
+ `pod-count-on-nodes`；可分配量来自 `node-summary`。

两个容易踩的细节（都按原版实现）：
1. `precision` 是**倍数**不是小数位（CPU=1000 三位小数、内存=10、容器组=1）——
   当成小数位会让明细变成 `[0/0]`；
2. 明细在原版是 `display:none`（只留在 title）⇒ 可见文本是「CPU13.2%」而不是「CPU 13.2%」，
   标签与百分比之间**不能有多余空白**（模板里一个换行就会让 innerText 多一个空格）。

#### 6.5.3 第四轮：剩余四项的处置（2026-12-10 09:20）

这一轮把上一轮列的四项一次收掉，**同刻两侧探针**复验。

##### ① 「批量打标签」怎么处置 —— 按原版的**权限规则**收敛，而不是删功能

原版的按钮显示挂在资源级权限上（`index-BQlyqNJs.js`：
`showBatchUpdateButton = le("update")`，`le()` 走用户的「拥有权限」规则）。
活体实测：**admin 的拥有权限为空数组** ⇒ 原版节点页**不显示**该按钮
（探针 `[data-testid="kb-batch-labels"]` 在原版 DOM 里不存在）。

复刻此前无条件显示 ⇒ 与原版不一致。处置：

| | 规则 |
|---|---|
| 显示条件 | 按同一「拥有权限」接口判定当前用户对当前资源是否有 `update` 动词 |
| 取权限失败 | **fail-open**（接口不可用 ≠ 没权限，不能因此把功能藏掉） |
| 未勾选行 | 按钮禁用 + 原版提示「请先勾选节点」（此前是点击后弹 toast） |

复刻后节点页工具条与原版**逐项一致**。

##### ② 筛选区多出的「存活对象 / 时区」—— 更正：只有「存活对象」是多余的

活体实测原版节点页的筛选表单 = **名称 / 创建时间 / 时区**（工作负载页再加「异常负载优先显示」，
全局 4 项；收起态 2 项）。

| 字段 | 原版 | 处置 |
|---|---|---|
| 「时区」 | **有**（默认展开态就有） | 不是多余的，保持不动（此前报告把它记成复刻多出，是记错了） |
| 「存活对象」 | **没有** | 移除该表单项 ⇒ 复刻表单从 5 项变 3 项，与原版一致 |

`aliveType` 仍保留在请求参数里（默认 `alive`，行为不变）；「已删除对象」视图的入口待另找落点
（建议放进「缓存生效」面板，原版该面板展示的是缓存状态明细）。

##### ③ HPA 状态标签的 conditions 悬浮提示（按原版 `index-DkGnlP7H.js` 实现）

`el-tooltip`（placement=top, show-after=200）包住状态标签，提示里逐条列 conditions：
类型标签（`ScalingLimited=True` → info；其余按 True/False → success/danger）+ reason + message。
线上实测已能弹出：`AbleToScale / ReadyForNewScale / recommended size matches current size / …`。

##### ④ ServiceAccount 计数 0 的次级色（按原版 `index-DvsWNT0b.js`）

`0` → `span.text-mono.text-color-secondary`；非 0 → `span.text-mono`。线上 DOM 实测已生效。

##### 6.5.3 同刻复验（两侧同一时刻）

| | 原版（:30896） | 复刻（:30893） |
|---|---|---|
| 节点页筛选表单 | 名称 / 创建时间 / 时区 | 名称 / 创建时间 / 时区 |
| 节点页工具条 | 缓存生效/多范围/单范围/添加筛选/查询/重置/展开/删除/导出 CSV | 同左 |
| 批量打标签 | 不显示（无 update 权限） | 不显示（同一规则判定） |
| 资源占用条 | CPU/内存/容器组 三条 | 同左 |

##### 6.5.4 第五轮：删除节点页原版没有的汇总面板（2026-12-10 09:35）

按决定执行：复刻节点页原先那整块汇总面板
（节点 / 就绪 / 已封禁 / 可分配 CPU / 可分配内存 / 可分配 Pods / CPU 请求 / 内存请求 /
已调度 Pods / 节点池）**全部删除**，只保留原版有的三条资源占用条。

| | 原版（:30896） | 复刻（:30893，改后） |
|---|---|---|
| 占用条 | 3 条（CPU25.7% / 内存49% / 容器组24.3%） | 3 条（CPU24.2% / 内存48.1% / 容器组24.4%） |
| 汇总面板文本 | 无 | 无 |
| 「可分配 CPU / 可分配内存 / CPU 请求 / 内存请求 / 已调度 Pods / 节点池」 | 均不存在 | 均不存在 |
| 筛选表单 | 名称 / 创建时间 / 时区 | 名称 / 创建时间 / 时区 |

实现要点：
- `NodeSummaryBar.vue` 删除，新增 `NodeCapacityStrip.vue`（只含三条 `KbCapacityIndicator`），
  容器去掉边框与底色（原版是三条进度条直接躺在表格上方，没有外框）。
- 不再请求 `request-on-nodes`（只有那块面板用它）；可分配量仍取 `node-summary`，
  实际用量仍取 `metrics-server/nodes` + `pod-count-on-nodes`。

##### 6.5.5 第六轮：集群列表页（三个圆钮 / 列设置 / 自适应可选列）

规格来源：原版产物 `index-Bt92c6iG.js`（集群列表页）+ `index-BQlyqNJs.js`（ProTable 壳）
+ `useAdaptiveColumns-CrVk1_gD.js`、`columnBudget-Cdudr-7b.js`（自适应列预算）。

**① 表格右上角三个圆形图标按钮**（原版 ProTable 的 toolButton）：
刷新 / 列设置 / 搜索面板开关。原版这三个按钮**没有文案也没有 tooltip** ⇒ 复刻同样不加 title；
「导入集群」按原版位置挪到工具条左侧（原版放在表格头部）。

**② 列设置抽屉**：勾选列（清空 / 确定），与 auth 三页的列设置抽屉同构；「重置」同时恢复默认列。

**③ 「导入方式」改回原版的自适应可选列**（此前被当成普通列恒显示，是错的）：

| | 原版 | 复刻（改后） |
|---|---|---|
| 列定义 | `isShow:false` + 可选列机制 | 同样按可选列处理 |
| 列宽预算 | 其它列合计 1128 + 可选列 100 = 1228 | 逐列对齐原版后同为 1128 + 100 |
| 表宽量法 | `.el-table .el-scrollbar__wrap` 宽 | `.vxe-table` 元素宽（对应量法） |
| 1440 视口（表宽 1147） | 8 列，**不显示**「导入方式」 | 8 列，**不显示** |
| 1600 视口（表宽 ~1349） | 9 列，**显示**「导入方式」 | 9 列，**显示** |

同刻探针复验：1440 与 1600 两个视口下，两侧的列集与工具条按钮数**完全一致**。

##### 6.5.6 第七轮：资源页的三个口径修正（2026-12-10 13:00）

依据：全量 A/B 重采集（86 页）+ 逐项 DOM 探针（新增 5 个探针脚本，见 evidence/ 说明）。

**① 高级筛选区默认收起**

| | 原版（活体实测） | 复刻（改前 → 改后） |
|---|---|---|
| 默认可见筛选项 | 名称 / 创建时间 | 4 项（多「时区」「异常负载优先显示」）→ 2 项 |
| 工具条按钮 | 「展开」 | 「合并」→ 「展开」 |

探针 `kb_probe_filter_controls.mjs`：原版资源页默认只有「名称 / 创建时间」，点「展开」才出现
「时区」与「异常负载优先显示」。复刻此前按 43 环境首采结论设成默认展开 ⇒ 20 环境下 14+ 页比原版多两项。

**② Pod「就绪」按 spec.containers 逐个看 ready**（分母也是 spec.containers）

此前分子用 `containerStatuses.length` ⇒ ① 注入的 sidecar 被算进去；② 已 Succeeded 的 Pod 仍显示「1/1」。
原版口径下同一个 Pod 是「0/1」（容器不再 ready）——复刻改后已一致。

**③ 移除节点页「批量打标签」**

原版节点页是**平铺列表**形态，「批量打标签」属于它的节点池视图（平铺列表不渲染）；
活体实测原版 DOM 里没有该按钮（`[data-testid="kb-batch-labels"]` 不存在）。
复刻此前无条件显示 ⇒ 连同弹窗与相关状态一并移除（纯计算模块 `labelBatch.ts` 保留，仍有单测）。

**④ Service「端口」空值显示「-」**（此前是空串）。

**⑤ 采集器修正（工具侧假差）**：分页文案不再把外层容器与内层 `el-pagination` 重复计数。

##### 6.5.7 同刻复验（nodes / pods / deployments / cluster-clusters 四页）

- `pods`、`deployments` 两页**完全一致**（含 Succeeded Pod 的就绪「0/1」）；
- `cluster/clusters` 的**表头列集与原版一致**（剩余 cell 差异是两个环境纳管的集群不同所致，非结构差异）；
- `nodes` 只剩原版占用条 title 文本被采集器算进工具条（元素语义差，非可见差异）。

##### 6.5.9 第八轮：全量 A/B 重采集 + 集群列表两项收口（2026-12-10 14:45）

**全量重采集（当前版本）**：86 页 × 两侧（orig / mine），证据 `evidence/ab-diff-r9.{md,json}`。

⚠️ 采集纪律（本轮又踩了一次，已修复）：原版侧采集中途我跑了一个取证探针（登录原版），
**单会话互踢**把采集后半段 21 页打成 `/login?to=...`。处置：定位被踢页清单
（`evidence/r9-orig-kicked-pages.txt`），**补采这 21 页并合并**，重跑差异前校验
「remaining kicked = 0」。教训：全量采集期间两侧都不得再登录。

**重采集结果（修复后）**：86/86 页，37 页完全一致，49 页有差异。差异分类：

| 类 | 页数 | 性质 |
|---|---|---|
| sort（创建时间排序控件 orig 无 / mine 有） | 24 | **真实**：全部是直连族页面 + /cluster/modify-version；缓存族页（pods/services/deployments/nodes 等）无此差 |
| cells | 13 | 大部分是**两套独立库的数据差**（集群 uid/版本、审计 ID、用户创建时间）；含 1 个待查映射差：集群列表 K8s 版本 orig=v1.37.2+k3s1 vs mine=v1.37.0+k3s1 |
| toolbar | 12 | auth 三页 + audit/event：orig=展开 / mine=收起（**原版 20 环境筛选区默认响应式收起**）；其余为单侧按钮（helm 仓库管理、config/health 自动刷新、resource-map 缩放控件等） |
| labels | 9 | 真实：namespaces 缺「创建时间」筛选、events 缺「失效时间」、config/backup 缺 5 个表单字段、cluster/export 标点（「， 名称空间：」）；cluster/clusters 的 4 项多出是**本轮已修**的响应式收起（r9-mine 采于修复前） |
| pager/pagerText/rowCount | ~7 | 数据漂移（events 639→642、audit 41→66、首页 18→19）+ profile/profile-mfa 多渲染了分页器（orig 无） |

**本轮两项收口（已完成 + 线上双视口复验）**：

① **集群列表筛选区响应式收起**：原版 SearchForm collapsed 语义 —— 默认收起、按**筛选卡宽度**
断点（searchCol {xs:1,sm:2,md:2,lg:3,xl:4}，收起显示 cols-1 项）裁可见项、表单「展开/合并」
与工具条搜索圆钮控制同一状态；移除复刻多出的「行全部展开」按钮。
同刻双视口复验：1920 → [编号,集群名称,导入方式]+展开；1280 → [编号,集群名称]+展开；
展开后 6 项+合并 —— 与原版逐项一致。

② **空态圆形图标**：原版 ProTable 默认 empty 槽 = KbEmptyState compact
（48px 圆底 primary-soft + 24px glyph `#icon-empty-state` +「暂无数据」）。
复刻补 `#empty` 插槽 + `.kb-empty` 族样式（逐字对齐原版 CSS），图标三条 path
逐字复刻自主 chunk。复验：复刻空态 DOM 与原版同构。

##### 6.5.11 第九轮：直连族 24 页移除「创建时间」排序控件（2026-12-10 16:10）

**口径（新增 `cachedUi` computed）**：排序控件按**原版 UI 族**给 —— 缓存族有、直连族无；
唯一例外 **namespaces**（原版页 chunk 带 `force-direct`：取数直连但挂缓存族组件 ⇒
界面有排序与「创建时间」筛选）。证据 = r9 全量对拍：直连族 24 页全部 orig 无控件，
而直连族里只有 namespaces 没有 sortDiff。与取数族 `directList` 分开表达，
后续「namespaces 缺创建时间筛选」（6.5.10 第 3 项）可直接复用 `cachedUi`。

**⚠️ 踩坑（TDZ 白屏，已修并注释）**：`buildColumns()` 在 `useVbenVxeGrid` 的
`gridOptions` 初始化时就会被调用（setup 期间），而 `cachedUi` 声明在其后 ⇒
TDZ ReferenceError ⇒ `K8sResourceList` 运行时错误、整页 main 空白
（实测 console: Vue runtime error，th=0）。修复 = 把 `directList` + `cachedUi`
声明前移到 `useVbenVxeGrid` 调用之前。**教训：script setup 里被 gridOptions
初始化同步调用的函数所引用的 const，必须声明在 useVbenVxeGrid 之前。**

**复验（线上 6 页探针 `tools/kb_probe_sort.mjs` vs r9-orig 基线）**：

| 页面 | 族 | orig | 复刻（改后） |
|---|---|---|---|
| limitranges / storageclasses / gateways | 直连 | 无控件 | **无控件** ✓ |
| namespaces | 直连取数 + 缓存 UI | 有控件 | 有控件 ✓ |
| pods | 缓存 | 有控件 | 有控件 ✓ |
| cluster/clusters | 集群页 | 有控件 | 有控件且渲染正常 ✓ |

差异工具 `sortDiffByLabel` 只比 sortBtn/sortIcon/sortLabel（不比 ariaSort），
`none` vs 空不判差 ⇒ 该 24 页的 sortDiff 全部消除。

**跨会话合并说明（重要）**：推送时远端已被另一会话推进 8 个提交，其中两项是
**产品决定**、与本会话按 20 环境原版得出的结论相反，已按产品决定保留、不再翻转：

| 提交 | 内容 | 依据 |
|---|---|---|
| cf03b18 | 集群列表筛选**默认展开**（6 项常驻），收起机制保留在手动「合并」 | 43 原版实测（1600 视口 6 项全见）+ **按产品要求** |
| cabbebb | 恢复「批量打标签」 | 产品要求（本会话第七轮曾按 20 环境移除） |

合并后 HEAD（cfee1d6）已重新构建（EXIT=0）、600 单测全绿、部署 20 环境
（sha `45c6d728…` 与线上一致），并按上表复验 6 页 —— 我的排序修复与上述产品决定共存无冲突。
##### 6.5.12 第十轮：auth/audit 筛选区默认响应式收起（2026-12-10 18:30）

对应 6.5.10 第 2 项（auth 三页 + audit/event 共 4 页）。

**① 断点口径纠正（本轮最重要的技术结论）**：新增 `utils/searchCollapse.ts` 统一三处收起逻辑。

| 口径 | 依据 |
|---|---|
| 断点量**窗口宽**（原版 Grid 量 `window.innerWidth`） | 原版 ProTable 产物反编译 |
| **xl = 1920** | 5 个实测点钉死：win1280/1440/1600/1900 → 收起 2 项；win1920 → 3 项 |
| ❌ 旧口径「卡宽 + xl=1200」 | 被 win1900 点否决：该点卡宽 1649 → 2 项，1920 视口卡宽 1669 → 3 项，
容器模型要求 xl 落在 (1649,1669] 的 20px 缝里 —— 不成立 |

旧口径的现实危害：auth 筛选卡在 1440 视口宽 1203 ≥ 1200 ⇒ 被误判 xl ⇒ 显示 3 项（应 2 项）。
另注明：**列宽自适应**（导入方式可选列）仍按原版 useAdaptiveColumns 量**表格容器宽**，
与筛选收起不是同一口径，别混用（注释里写死）。

**② auth 三页（AuthListPage，users/groups/roles 共用）**：默认收起 + 按窗口断点 first-N
显隐（DOM 直控 slot 提供的 `.el-form-item`，页面无需感知收起态）；filter-extra 表单常驻渲染；
按钮文案对齐原版：收起态「展开」/ 展开态「合并」。

**③ audit/event**：默认收起（`advancedOpen=false`）+「展开/合并」。
⚠️ 本页完整 first-N 需先补齐字段结构（原版 15 项多数在复刻侧无对应字段、基础区含无标签
裸输入且顺序与原版不同）—— 记入下一批；本轮 r9 验收口径（labels + 按钮）已满足。

**④ 集群列表**：切到同一共享断点口径（机制纠偏）；默认仍按产品决定 cf03b18 保持展开。

**线上复验（部署 sha `4067eaee…` 与本地一致，/ping pong）**：

| 探针点 | r9-orig 基线 | 复刻（改后） |
|---|---|---|
| users@1440 | [编号, 用户名] + 展开 | 同左 ✓ |
| groups@1440 | [名称, 状态] + 展开 | 同左 ✓ |
| roles@1440 | [名称, 作用域类型] + 展开 | 同左 ✓ |
| audit@1440 | [发起时间, 会话 ID] + 展开 | 同左 ✓ |
| users@1920 收起态 | 3 项（响应式） | [编号, 用户名, 用户状态] + 展开 ✓ |
| users@1920 展开态 | — | 4 项 + 合并 ✓ |
| 集群列表收起态 | 1920→3 / 1280→2 | 3 / 2 ✓（默认 6 项 + 合并 = 产品决定） |
| 空态圆形图标 | kb-empty 结构 | 完好 ✓ |

**过程插曲**：部署期间 10.10.10.x 通道整段断约 7 分钟（NodePort 000 / apiserver 超时 /
三跳板全不通），恢复后重跑部署成功；探针等待相应加大（分包冷加载慢链路 30s+、
登录后跳转 4s 避开首跳被重定向）—— 已提交进工具（5c294e3）。
##### 6.5.13 第十一轮：audit 筛选区补齐原版 15 项结构（2026-12-10 21:40）

对应 6.5.10 第 3 项里的 audit 字段结构部分（namespaces/events/config-backup 仍待做）。
取证：4 个新探针（`kb_probe_audit_fields` / `_types` / `_options` / `_bare`）实测原版两态。

**结构（此前 → 现在）**

| 维度 | 此前 | 现在（对齐原版） |
|---|---|---|
| 字段数 | 3 个带标签 + 12 个无标签藏在 advanced 块 | **15 项全部带标签**，同一表单 |
| 顺序 | 用户 ID 在会话 ID 前；作用域/操作打头 | 原版顺序逐项一致 |
| 类型 | 用户 ID/客户端类型/集群/名称空间/资源分组/资源类型/操作 = input | 上述 7 项 = **select**（date/input/select 全对） |
| 占位 | 状态码/ID 名称/客户端类型 与原版不同 | 15 项占位全部 MATCH |
| 裸输入 | 用户 ID、本页过滤（关键字）各一个 | **无裸输入**（用户 ID 入标签；关键字移除——原版没有，ID/名称 已走服务端 name 参数） |
| 枚举选项 | 作用域 label 顺序/文案不同（KuBuddy） | 客户端类型 [browser,mcp,helm,cli,internal]、作用域 [Kuboard,集群,名称空间]、操作 [查看,列表,创建,修改,删除]（值 get/list/create/update/delete）—— 与原版 MATCH |
| 收起 | advancedOpen 固定分块（默认收起） | **first-N 响应式收起**（共享 utils/searchCollapse：1440→2、1920→3），DOM 直控 |

数据驱动下拉（用户 ID / 集群 / 名称空间 / 资源分组 / 资源类型）选项取当前页行去重值 ——
原版同为懒加载/数据驱动（探针里 orig 多为空、mine 有值，属两侧数据差）；
资源分组核心组 'api' 的 value 映射为 `''`（入参 `text('')` → 省略，与原自由文本行为一致）。

**线上复验（合并后 HEAD 部署，sha `9ed8be3f…` 与本地一致，/ping pong）vs 原版同刻探针**：

| 检查点 | 原版 | 复刻 |
|---|---|---|
| 收起态 labels + 按钮 | [发起时间, 会话 ID] + 展开 | 同左 **MATCH** |
| 展开态 15 项 labels 顺序 | 15 项 | 同序 **MATCH** |
| 15 项占位 | 全部 | 全部 **MATCH** |
| 15 项类型 date/input/select | 全部 | 全部 **MATCH** |
| 固定枚举 3 组选项 | 3 组 | 3 组 **MATCH** |
| 按钮文案 | 展开 / 合并 | 展开 / 合并 **MATCH** |

回归：vue-tsc exit=0；600 单测全绿；build EXIT=0；合并远端 2 个新提交后重建部署并复验。
##### 6.5.14 第十二轮：namespaces 补「创建时间」筛选 + 筛选区按原版 ProTable 折叠口径收口（2026-12-11 03:20）

对应 6.5.10 第 3 项的 namespaces 部分（events 缺「失效时间」、config/backup 缺 5 个表单字段仍待做）。

**取证（三层，全部指向同一套口径）**

- r9 原始采集（/tmp/r9-orig.json / r9-mine.json）：原版 namespaces @1440 = labels
  [名称, 创建时间] + 工具栏有「展开」、无缓存/直查横幅；复刻 = [名称] + 「直接查询」
  无「展开」⇒ labels/toolbar 双差（ab-diff-r9 的 /k8s/api/namespaces 行）。
- 原版前端产物反编译（index-BQlyqNJs.js + ProTable chunk）：
  · 创建时间 / 时区 / 异常负载的筛选门控是 `u.isCached`（服务端 resourceCached），
    **与 forceDirect 取数方式无关** ⇒ namespaces（force-direct + 缓存族组件）也有这些字段；
  · ProTable SearchForm 折叠：收起态可见 = cols[断点] − 1（操作区占第一行最后一格），
    cols={xs:1,sm:2,md:2,lg:3,xl:4}、断点按窗口宽（xl=1920）；
  · 「展开/合并」按钮出现 ⟺ 搜索列数 ≥ cols[断点]（3 项页 lg 有 / xl 无）；
  · 横幅条件 `!forceDirect && isCached != null` ⇒ namespaces 两个横幅分支都不渲染；
  · 名称占位符按 isCached：模糊 vs 精确（namespaces = 模糊匹配）。
- 原版 Java 源码（ClusterCacheController GET /direct）只声明
  name/ownerUid/labelSelector/fieldSelector 等，**无 createTimeStart/End** ⇒ 原版
  namespaces 的创建时间筛选是「不生效的空壳」（前端 searchParams 传了也被 Spring 按
  未声明参数忽略）；复刻直连接口（listK8sObjectDirectly）同样不带该参数 ⇒ 行为等价，无需后端改动。
- 并行会话同轮用 kuboard:v4.3.7.2 的 ProTable chunk 复核同一套口径，并做了
  namespaces/pods × 1100/1440/1910/1920 共 8 格活体实测（kubuddy-service 64d8c85）。

**实现（两段，跨会话协作）**

- 63d0706：创建时间 / 时区 / 展开按钮改按 `cachedUi` 门控；新增 `forceDirect`
  横幅门控（namespaces 不渲染「直接查询」）；advancedOpen 换资源归零；新增探针
  tools/kb_probe_ns_filter.mjs（两态 labels+工具栏+占位符，支持 --width/--wait/--retries）。
- 2f81906（按 ProTable 口径收口）：`searchItemCount` / `searchToggleVisible` /
  `searchItemVisible` 统一折叠模型 —— 缓存族时区/异常负载改回原版折叠口径、
  按钮出现条件改为「搜索列数 ≥ cols[断点]」、名称占位符改按 cachedUi、
  折叠态只在「换资源」归零（修慢链路首屏晚到把用户刚点开的「展开」抹掉的回弹）、
  searchCollapse md 断点 3→2。
- 门禁（对 2f81906）：vue-tsc exit=0；vitest 71 文件 / 610 例全绿；oxlint 0 错；
  pnpm build EXIT=0；**重建 sha 与线上一致**（确定性构建验证）。

**部署**：10.10.10.x 通道退化到有效吞吐 ~8.5KB/s ⇒ 1MB 分块在 kubectl cp 120s
硬超时下连败 6 次（EXIT=1）；根因定位（128KB 手测 19.6s 成功）后改
`CHUNK_SIZE=256k` 重跑成功。线上 /app/public/index.html sha
`be88b43f…` 与本地 dist 一致，/ping 200。

**线上同刻复验（两侧成对并行采集，vs 原版 30896）**：

| 检查点 | 原版 | 复刻（线上 be88b43f） |
|---|---|---|
| @1440 收起 labels | [名称, 创建时间] | 同 **MATCH** |
| @1440 收起工具栏 | 多范围/单范围/查询/重置/展开/新增/删除/导出 CSV | 同 **MATCH**（无「直接查询」横幅） |
| @1440 点展开后 labels | [名称, 创建时间, 时区] | 同 **MATCH** |
| @1440 点展开后按钮 | 合并 | 合并 **MATCH** |
| @1920 收起 labels | [名称, 创建时间, 时区]（3 项） | 同 **MATCH** |
| @1920 「展开」按钮 | 无（无溢出不渲染） | 无 **MATCH** |
| 占位符 | 名称（模糊匹配）/ 开始时间 / 结束时间 | 同 **MATCH** |

**过程踩坑（复用价值）**

- 探针连报「请输入密码」5 轮的根因是 **KB_PASS 没映射**（source 凭据文件给的是
  KUBUDDY_ADMIN_PASSWORD），fill('') 后空值对空值校验自「通过」——不是页面问题。
- 慢链路下完整重载挂载 >150s（branding/login-menu 单请求 10–91s，失败则 #app 空壳、
  body innerText=0）⇒ 探针加「空白重载重试」+「填充→校验→重填」循环。
- 30893 与并行会话互踢（StaleLogin「已在其他窗口登录」）⇒ 复验改为两侧成对并行、
  失败即重跑；单会话互踢期间的空白结果一律作废重采。
- 全局面包头搜索框占位「搜索 K8s 对象」原版侧无对应输入项（非本页筛选区，本轮未动，待查）。

##### 6.5.10 下一批（按页数排序；第 1、2 项已分别于 6.5.11、6.5.12 完成，第 3 项的 audit 部分于 6.5.13 完成、namespaces 部分于 6.5.14 完成，剩 events/config-backup 筛选字段）

1. **直连族页面的「创建时间」排序控件**（24 页）：原版直连族不提供该列排序，复刻无条件给。
2. **auth 三页 + audit/event 筛选区默认收起**（4 页 + labels）：原版 20 环境默认响应式收起（1440 视口 2 项），复刻默认展开。
3. ~~namespaces 缺「创建时间」筛选~~（6.5.14 完成）、events 缺「失效时间」、config/backup 缺 5 个表单字段。
4. 集群列表 K8s 版本映射（orig 记 v1.37.2+k3s1 / mine 记 v1.37.0+k3s1，同一集群）。
5. profile / profile-mfa 多渲染分页器；cluster/export 标点；helm/resource-map/config-health 单侧控件。
