# 原版「资源全景图」交互取证与复刻方案（2026-12-10）

> 取证对象：`https://demo.kuboard.cn` 公开 demo，**版本 v4.3.7.2**（登录页右下角标注），
> 集群 `1ud3RKl8LG8`（k3s v1.25.7+k3s1），账号 demo/demo123。
> URL：`/k8s/resource-map?clusterId=1ud3RKl8LG8&namespaces=default&sources=…13 种&relCats=owner,selector,reference,rbac,gateway,storage,config`。
>
> ⚠️ **版本对齐提醒**：我们的复刻目标是 **v4.3.7.1**，demo 是 **4.3.7.2**；登录页品牌区都不同（demo 是左右两列能力卡 + 集群卡）。
> 因此本文把结论分成「交互语义」与「版本差异」两类，不把 4.3.7.2 的每个像素都当成 4.3.7.1 的真相。

## 1. 工具栏（从左到右，实测坐标基于 1600×950）

| # | 控件 | 实测 DOM | 点击行为 |
| --- | --- | --- | --- |
| 1 | `Source 13` | `button.source-picker-trigger` + 计数徽标 | 弹出**按中文分类的 Kind 清单**：工作负载（容器组 1、Deployment 1、StatefulSet、DaemonSet、ReplicaSet 2、Job、CronJob、JobSet）、存储（PVC/PV/StorageClass/CSIDriver/CSINode/VolumeAttachment）、网络（Service 2、Endpoints、EndpointSlice、Ingress、IngressClass…）… 每行带 `Not cached` 标记（未同步到缓存的 Kind 灰化） |
| 2 | 集群选择 | `.el-select` #0 | 选项形如 `default 1ud3RKl8LG8 v1.25.7+k3s1`（名称 + uid + K8s 版本） |
| 3 | 名称空间（可关闭标签） | `.el-select` #1 + `el-tag.is-closable` | 选中项以**可关闭标签**呈现；点 × ⇒ **URL 丢掉 `namespaces=`**（等于全名称空间），画布重排 |
| 4 | 视图级别 `Namespace` | `.el-select` #2 | 选项 **Namespace / Instance / Node**；实测节点数变化：Namespace 4 节点 0 边 → **Instance 7 节点 1 边** → **Node 8 节点 4 边** |
| 5 | 状态 `Status` | `.el-select` #3 | 选项 **OK / Warning / Error**；选 Warning 后画布 **0 节点**（demo 无异常对象）⇒ 是**过滤**不是高亮 |
| 6 | `Relation categories 7/8` | `button.toolbar-select` + 计数 | 弹层 8 项：**Owner / Selector / Reference / RBAC / Gateway / Storage / Config ref / Webhook**（URL 的 `relCats` 只有 7 个 ⇒ 计数 7/8 的由来） |
| 7 | `Expand all` | 普通 `el-button` | 点后按钮文字变 **`Collapse all`**；画布节点 4 → **9**、边 0 → **4**（折叠的 connected subgraph 被展开成真实节点，含 `owner` 边） |
| 8 | `Search source` | `input[placeholder=Search source]` | 输入框（本次在折叠态下输入 `Deploy` 未能观察到独立过滤效果 ⇒ **未取证**） |
| 9 | `Refresh` | `el-button` | 重新拉取（数据面请求见第 3 节） |

## 2. 画布（vue-flow）

画布是 **vue-flow**（`.vue-flow__node` / `.vue-flow__edge` / `.vue-flow__controls*` / `.vue-flow__minimap`），背景点阵网格。

### 2.1 分组容器（在画布内，不是左侧树）

* 名称空间分组：**虚线框**，左上角 `⌄ default [3] Namespace`（caret + 名称 + 徽标计数 + 级别标签）；点 caret ⇒ 整组折叠成 1 个节点（节点数 9 → **1**，边 0）。
* 连通子图分组：`⑤ nginx-demo [5] Connected subgraph (5 resources)`（分支图标 + 名称 + 徽标 + 斜体说明）。
* 折叠态替代形态：Kind 汇总 chips —— `ReplicaSet ×2`、`Deployment ×1`、`Pod ×1`、`Service ×1`（`kind-summary-tag`）。

### 2.2 节点卡片

* 白色圆角大卡（约 600×180），左侧六边形 Kind 图标，右侧两行：eyebrow `Kind / namespace`（灰）+ 名称（黑粗）。
* 实测可见节点：`Service / default kubernetes`、`ConfigMap / default kube-root-ca.crt`、`Deployment / default nginx-demo`、`ReplicaSet / default nginx-demo-84dfb9457f`、`ReplicaSet / default nginx-demo-79bf9bcdbf`、`Service / default nginx-demo`、`Pod / default nginx-demo-84dfb9457f-9f8k8`。
* 边：浅灰曲线 + 关系类型文字标签（实测 `owner`），源节点侧有小三角连接点。
* 节点点击：仅**选中**（`.selected`），未见详情抽屉/面板内容 ⇒ **未取证**（DOM 里存在 1 个 `el-drawer`，但截图未见可见抽屉）。
* 右键：未出现自定义上下文菜单（只命中 vue-flow 节点自身）⇒ **原版 4.3.7.2 大概率没有右键菜单**。

### 2.3 缩放/导航

* 左下：vue-flow 自带 `+` / `−` / `fit` / `lock`（`.vue-flow__controls-*`）。
* 右下：minimap + `Fit to screen` / `100%`（读数标签）/ `Center` 三颗小按钮。
* 缩放真实倍率未读到（`.vue-flow__viewport` 的 `transform` 为 `none`，vue-flow 把 transform 放在别的层）⇒ **未取证**，底部 `100%` 标签不随点击变化。

## 3. 数据面（页面实际打的接口）

```
GET /api/cluster.kuboard.cn/v4/cluster-cache/select-cluster
GET /api/cluster.kuboard.cn/v4/cluster-cache/select-cluster?includeAllImportStatus=true
GET /api/cluster.kuboard.cn/v4/cluster-cache/cache-resources
GET /api/cluster.kuboard.cn/v4/cluster-cache/cache-status?apiGroup=&resource=pods
GET /api/cluster.kuboard.cn/v4/cluster-cache/cache-status?apiGroup=apps&resource=deployments   （按 Kind 逐个）
GET /api/cluster.kuboard.cn/v4/cluster-cache/cache-data-count?clusterId=…
GET /api/cluster.kuboard.cn/v4/cluster-cache/pod-count-on-nodes?clusterId=…
```

要点：

* **没有**用 `cluster-cache/direct` 拉对象全文；对象清单走 `cache-resources`，计数走 `cache-data-count`。
* `cache-status` 是**按 Kind 逐个**请求（pods / namespaces / events / deployments / statefulsets / daemonsets / customresourcedefinitions …）⇒ Source 弹层里 `Not cached` 标记的来源。
* `pod-count-on-nodes` 只在 Node 视图用（节点卡片上的 Pod 数）。

## 4. 与复刻端（apps/web-ele/src/views/k8s/resourceMap）对照

| 原版能力 | 复刻端现状 | 结论 |
| --- | --- | --- |
| vue-flow 画布 + minimap + 缩放 | 有（`index.vue` 用 vue-flow，`zoomBy`、minimap） | ✅ 已对齐 |
| Source 选择器（中文分类 + 计数 + 全选/取消/可用） | 有（`toolbar-select` + `count-tag` + 搜索 + 可用/全选/取消全选 + Kind 标签） | ✅ 基本对齐 |
| Kind 未缓存标记 | **2026-12-10 已改**：弹层打开时按 Kind 打 `cache-status`，`items` 里没有当前集群 ⇒ 标「未缓存」（`sourceMeta.buildCacheStatusFlags` + 5 条单测 + 变异验证） | ✅ 已对齐 |
| 视图级别 Namespace/Instance/Node | 有（`groupBy` namespace/instance/node） | ✅ 已对齐 |
| 状态 OK/Warning/Error | 有（`statusFilter`） | ✅ 已对齐 |
| 关系类别 8 项 + 计数徽标 | 有弹层与全选/清空；`relCats` 已进 URL；`relations.ts:60` 的 `DEFAULT_RELATION_CATEGORIES` **已排除 webhook** | ✅ 已对齐（原版 URL 7 项 = 我们默认 7 项） |
| Expand all ⇄ Collapse all | 有「全部展开/折叠」状态（`index.vue:473`）与分组树折叠 | ⚠️ 形态不同：原版是**画布内分组容器 + 单一按钮切换**；复刻端是**左侧分组树** |
| 画布内名称空间分组容器（虚线框 + caret + 计数） | 复刻端是左侧树 + 画布节点 | ❌ 结构差异（需确认是 4.3.7.1/4.3.7.2 版本差异还是复刻偏差） |
| Connected subgraph 分组（`nginx-demo [5] Connected subgraph (5 resources)`）+ 折叠成 Kind chips | 有 `connectedComponents`（graph.ts:587）与 `graph.ts:745` 的子图逻辑 | ⚠️ 需核对渲染形态是否一致 |
| 节点右键菜单 | 复刻端有 `NodeContextMenu.vue` | ⚠️ **原版 4.3.7.2 未测到右键菜单** ⇒ 可能是复刻端自造；需在 4.3.7.1 环境复核 |
| `pod-count-on-nodes` | 复刻端只在首页/NodeCapacityStrip 用 | ✅ **无需用于徽标**：实测该接口返回全集群 Pod 数（`[{nodeName:k3s,count:22}]`），而原版节点分组徽标显示的是**图上渲染数**（`k3s [1] Node`）⇒ 徽标口径本来就一致，不要拿它去改徽标 |

## 5. 复刻方案（建议顺序）

### P0 · 数据口径（2026-12-10 已实施，结论与初稿有修正）

1. ~~Node 视图接入 `pod-count-on-nodes` 显示 `Pod ×N`~~ ⇒ **不成立**：该接口返回全集群 Pod 数（22），原版节点分组徽标显示的是图上渲染数（1）⇒ 徽标口径已一致，不改。
2. ✅ **已改**：未缓存标记改由 `cache-status?apiGroup=&resource=<kind>` 逐 Kind 判定（`buildCacheStatusFlags`：`items` 含当前集群 ⇒ 已缓存；空 items ⇒ 未缓存；请求失败 ⇒ 缺键按已缓存，避免抖动误标）。弹层打开时才拉，6 并发 + 结果缓存。
3. ✅ **已确认无需改**：`relations.ts` 的 `DEFAULT_RELATION_CATEGORIES` 本来就排除 `webhook`，与原版 `7/8` 一致。

### P1 · 交互形态对齐

4. ✅ **已具备**（核对代码）：工具栏已有「全部展开 / 全部折叠」单按钮（`toggleExpandAll`，`index.vue`），作用对象就是画布的 `collapsedGroups`。
5. ✅ **已具备**：画布内已有 `.rm-group-box` 虚线框 + `.group-head` 点击热区 + caret + `label · count`；折叠时分组收敛（原版 9 → 1 的行为我们由 `collapsedGroups` 隐藏成员实现）。本轮补上**级别副标题**（`· 命名空间 / 按实例 / 按节点`）。
6. ✅ **本轮已补**：折叠态在框内渲染 `Kind ×N` chips（`kindSummary()` → `PositionedGroup.chips` → SVG chips，最多 4 个），折叠框最小尺寸由 `(280,96)` 调到 `(300,132)` 以容纳 chips 行；`layout-elk.test.ts` 同步断言 chips 内容。`Connected subgraph (N resources)` 斜体说明**未做**（原版该文案只在连通分量组上，需先确认我们的子图组 id 规则）。
7. `Search source` 的过滤语义补测（在非折叠、多 Kind 状态下重测）后再实现。

### P2 · 存疑项（2026-12-10 已取证收口）

8. **节点点击确实打开抽屉**：`.el-drawer` 可见，内容为 `?Resource`（资源面板，内容懒加载/需更长等待才能取到正文）。⇒ 对齐项，我们复刻端目前只做「选中」，**待实现抽屉**。
9. **原版没有右键上下文菜单**：右键前后 `document.body.children.length` 都是 5，且无任何 `.el-dropdown-menu / [role=menu]` 可见元素。⇒ 我们的 `NodeContextMenu.vue` 是**本复刻端自造扩展**，不是对齐项（是否保留另议，不要当成上游行为去「对齐」）。
10. **缩放倍率可读**：`.vue-flow__transformationpane` 的 `transform` 就是真实倍率 —— 实测基线 `2.31935`、点 `+` 后 `2.78323`、`Fit to screen` 后 `2.42258`。底部那个 `100%` 是独立标签、不随缩放变化。⇒ 若要对齐读数，应把标签绑到该倍率。

## 6. 未取证清单（诚实标注）

* `Search source` 的过滤效果（本次在折叠态下测，无法区分）；
* Relation categories 取消某一项后边数的精确变化（只确认了 8 项名称与 7/8 计数）；
* 节点点击后抽屉内容；右键菜单存在性；缩放倍率读数。
