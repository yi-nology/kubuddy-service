# 资源全景图复刻（第二轮）：剩余 6 项的设计分析

> 顺序按你的要求：**先看原版为什么这么做**（附代码证据），**再定我们怎么做**。
> 所有原版结论取自 30895 线上产物 chunk（本轮新抓：`ScaleDialog` / `NodeContextMenu` / `DetailsDrawer` /
> `components/status/*` 14 个 / `SourcePicker` / `Toolbar`），不引上游 Java 源码。

## 0. 一句话总览

| # | 项 | 原版的关键设计选择 | 我们的结论 |
| --- | --- | --- | --- |
| 1 | 伸缩 | 读-改-写**整个对象**（GET→改 spec.replicas→PUT），无专用 scale 端点 | 照做，但**不照抄 DaemonSet 分支**（原版那里是假成功） |
| 2 | 状态摘要 | 16 个 2–4KB 的**纯展示**小组件 + Generic 兜底 | 抽成纯函数 `statusDetails()`，先补 6 个高频 Kind |
| 3 | 能力探测 | 缓存查一次 → 直连再查 → **只有 404 才算没有** | 照做（一次并发，结果按集群缓存） |
| 4 | v1beta1 回退 | 只回退网络组，**403 绝不回退** | 照做 + 错误分型 |
| 5 | 「空」的三态 | 区分 未缓存 / 无权限 / 真的空，工具条横幅 + 源项禁用 | 照做（我们只做了「未缓存」一半） |
| 6 | Debug Container | ephemeral container，不重启 Pod 排障 | **几乎白捡**：后端控制器 + 前端对话框都已存在 |
| 7 | （自查）源计数 | 用**已加载节点数**，不调服务端计数接口 | 改掉我上轮用 `cache-data-count` 的做法 |

## 1. 伸缩：为什么是「读-改-写整对象」

### 原版怎么做（代码证据）

`ScaleDialog-DzGSDxUM.js`（3,188 B）与 `NodeContextMenu-gZItx2y2.js`（3,666 B）：

```
菜单（仅 Deployment/StatefulSet/DaemonSet）：
  scale 项是否出现 = checkAuth({authScopeType:'namespace', authApiGroup:'apps',
                                authResource: deployments|statefulsets|daemonsets,
                                authVerb:'update', authCluster, authNamespace})
弹窗：
  打开时 replicas = node.kubeObject.spec.replicas ?? 1；el-input-number min=0 max=999
  提交：GET  (clusterId, apiVersion, resource, ns, name)   ← 取整个对象
        obj.spec.replicas = replicas
        PUT  (同路径, obj)                                ← 写回整个对象
  成功：toast「{kind} {name} 的副本数已更新为 {replicas}」+ emit confirm
  权限：确认按钮 disabled + title=noAuthTip「您没有此资源的更新权限」
```

### 为什么这么做（动机）

1. **没有更便宜的端点**。K8s 的 `scale` 子资源要走 `/.../{name}/scale`，后端代理只暴露通用对象路径 ⇒ 用整对象 PUT 是唯一能复用的通道。
2. **和 YAML 编辑同一条链路**。同一个 GET/PUT 代理既服务「编辑 YAML」也服务伸缩 ⇒ 权限、审计、错误处理全部复用一份。
3. **权限前置**。原版先查 authority 再渲染菜单项/禁用按钮，避免用户点进去才 403 —— 这是它比「点了再说」更好的地方。
4. **`confirm` 事件**。写完只 emit，由页面决定是否重新取数（不在这里硬刷新）。

### 原版自己的坑（**不要照抄**）

| 坑 | 证据 | 后果 |
| --- | --- | --- |
| **DaemonSet 也走 scale** | 菜单 `t = Deployment\|\|StatefulSet\|\|DaemonSet`；Dialog 里 `s.spec.replicas = i.value` | DaemonSet 的 spec **没有 replicas 字段** ⇒ 服务端静默 prune，前端弹「已更新为 N」，实际什么都没变 |
| ReplicaSet 分支 apiVersion 写死 `v1` | `t = Deployment\|\|StatefulSet\|\|DaemonSet ? 'apps/v1' : 'v1'` | ReplicaSet 在 `apps/v1`；该分支是死代码，真调用会 404（好在菜单不给 ReplicaSet 伸缩） |
| 无 `resourceVersion` 冲突处理 | 直接 GET→改→PUT | 两人同时改会互相覆盖，且 409 只弹原始错误 |

> 结论：**「读-改-写」这个做法要学，「Kind 白名单」这个做法要改**。

### 我们应该怎么做

```
1) Kind 白名单：只留 Deployment / StatefulSet。DaemonSet 不显示「伸缩」
   （若将来要给 DaemonSet 调滚动，那是 maxUnavailable/updateStrategy，不是 replicas）
2) 通道：复用现有 /k8s-api/:clusterId 代理（edit.vue 已在用 PUT）
3) 纯函数抽出来：computeScalePut(obj, replicas) → { body }，便于单测
4) 错误分型：409 ⇒「对象已被修改，请刷新后重试」；403 ⇒「无权限访问 deployments」
5) 权限前置：本轮先不做（我们没有 canI 工具，见 §5 备注），用 403 兜底 + 失败后禁用
6) 成功后：关弹窗 + 局部刷新该节点（重取一个源，不整图重排）
```

工作量约 120 行 + 3 例单测（正常 / 409 / 403）。

## 2. 状态摘要：为什么是「16 个小组件 + 兜底」

### 原版怎么做（代码证据）

`DetailsDrawer-BdUUZ6ul.js` 的分派表：

| Kind | 组件 | 展示的读数 | 体积 |
| --- | --- | --- | --- |
| Pod | PodStatus | 阶段 / 所在节点 / 容器列表 / 重启次数 | 3.3KB |
| Deployment·StatefulSet·DaemonSet·ReplicaSet | WorkloadStatus | 期望·就绪·可用·已更新副本 | 135B(壳) |
| Job | JobStatus | 开始·完成时间 / 并行度 | 2.0KB |
| CronJob | CronJobStatus | 调度 / 时区 / 暂停 / 并发策略 / 最近调度·上次完成 / 活动 Job | 2.3KB |
| Node | NodeStatus | 角色 / 节点地址 | 3.5KB |
| Service·Endpoints·EndpointSlice | ServiceStatus | 端口 / 端点子集 / 端点地址 | 4.1KB |
| PersistentVolumeClaim | PvcStatus | 访问模式 / 请求容量 / 实际容量 | 2.8KB |
| Ingress | IngressStatus | 访问入口（未分配时显示「尚未分配」） | 2.9KB |
| HorizontalPodAutoscaler | HpaStatus | 最小/最大/当前副本 / 指标表（类型·名称·当前值/目标） | 2.9KB |
| Gateway·GatewayClass·HTTPRoute·GRPCRoute | GatewayStatus | 「{kind} 状态」通用块 | 3.1KB |
| Role·RoleBinding·ClusterRole… | RoleStatus | Subjects 详情 | 1.9KB |
| ResourceQuota | QuotaStatus | 资源 / 上限 / 已用 | 3.3KB |
| ConfigMap·Secret | ConfigStorageStatus | 数据项与**长度**；Secret **明确脱敏** | 2.6KB |
| 其他 | GenericStatus | 「该资源类型暂未提供专属摘要，请查看 YAML」 | 1.8KB |

抽屉结构：`元数据`（名称/类型/命名空间/UID/集群/创建时间 + Labels 标签 + Annotations 列表）、
`状态`（**事件时间线 + 上面的 Kind 专属块**）、`YAML`（带复制按钮）、`相关`（入/出两个方向）。

### 为什么这么做（动机）

1. **「状态」页回答的是「它现在怎么样」，不是 YAML 的复读**。所以只挑 3–8 个能直接判断健康的读数。
2. **零请求**。所有组件只吃 `node.kubeObject`，抽屉打开不额外打 API（事件除外，走 useK8sEvents）。
3. **可以缺，但不能留白**。未知 Kind 明确回落 GenericStatus 并指路 YAML —— 用户不会以为「页面坏了」。
4. **Secret 脱敏是安全边界**，不是 UI 偏好：只列 key 与长度，正文让用户去 YAML 看（那里有权限控制）。

### 我们应该怎么做

我们已有雏形：`index.vue:895` 的 `kindDetails`（内联 switch，覆盖 ConfigMap/DaemonSet/Deployment/ReplicaSet/StatefulSet/Ingress/Pod/Secret/Service）。改法：

```
1) 抽成 views/k8s/resourceMap/statusDetails.ts，导出 statusDetails(kind, obj) → Array<{label, value}>
   （只吃对象，不碰请求 ⇒ 好测）
2) 本轮补 6 个高频：Job / CronJob / Node / HPA / PVC / Gateway*
3) 其余 Kind 回落一条：该资源类型暂未提供专属摘要，请查看 YAML
4) Secret：只输出 key + 长度（沿用现有「数据项」行，但补长度、去掉任何 value 渲染）
5) 单测：每个 Kind 一例 + 缺字段一例（对象没 status 时不能抛）
```

工作量约 200 行 + 12 例单测。这是剩余项里**用户可感知收益最大**的一项。

## 3. 能力探测：为什么要两次探测、且只认 404

### 原版怎么做（代码证据，`resourceMapSources-4YGRUSp7.js`）

```
ee() 探 Gateway：try 缓存列表(gatewayclasses) ⇒ true
                 catch ⇒ try 直连 v1 ⇒ true
                        catch(err) ⇒ return err.response?.status !== 404   ← 只有 404 算「没有」
se() 探 JobSet：同上（jobset.x-k8s.io/v1，namespace '*'）
```

### 为什么这么做（动机）

- 没装 Gateway API 的集群上，`Gateway (Beta)` 整组永远是空的 —— 展示它只是噪音；
- 但**探测本身可能失败**（网络抖动 / 缓存没同步 / 权限不足）⇒ 把「探测失败」当成「没有」会**藏掉用户真正拥有的资源**；
- 所以判据收紧到「服务端明确 404」才算不存在，其余一律按存在处理（宁可空组，不可误藏）。

### 我们应该怎么做

```
1) probeCapabilities(cid) → { gateway: boolean, jobset: boolean }
   并发两个探测，逻辑照原版；非 404 一律 true
2) 结果按 clusterId 缓存在内存 Map（切集群才重探，不随每次刷新重打）
3) sourceGroups 里对 gateway-beta 组与 JobSet 源做过滤：探测为 false ⇒ 不渲染
4) 探到 false 时不写进 URL（否则深链会带一个不存在的源，读侧还得再过滤）
```

工作量约 60 行 + 2 例单测（探测函数用注入的 mock）。

## 4. v1beta1 回退：为什么只回退网络组、403 不回退

### 原版怎么做（代码证据）

```
直连 r(apiVersion)：403 ⇒ 抛 PermissionError（不再试）
                  其他错误 ⇒ 若 apiVersion 是 networking.k8s.io/v1
                              ⇒ 再试 networking.k8s.io/v1beta1
                              ⇒ 还失败就 []（并 console.warn）
```

### 为什么这么做（动机）

- **老集群**（≤1.21）的 Ingress 还在 `networking.k8s.io/v1beta1` ⇒ 只查 v1 会整组空白；
- **只回退网络组**：其他组的版本漂移罕见，盲目回退会把 404 变成一串无效请求；
- **403 不回退**：没权限换版本还是没权限，回退只会把「权限问题」掩盖成「资源为空」——
  这正是原版把 403 单独抛出来的原因。

### 我们应该怎么做

```
1) fetchDirect(src) 增加 FALLBACK: Record<string, string> = { 'networking.k8s.io/v1': 'networking.k8s.io/v1beta1' }
2) 仅当错误不是 403 时才尝试回退；两次都失败 ⇒ 抛出（交给 §5 的分类）
3) 回退成功要 console.warn 一行（便于排障时知道走了降级）
```

## 5. 「空」要分三种：为什么原版要 banner + 禁用态

### 原版怎么做（代码证据）

| 机制 | 位置 | 语义 |
| --- | --- | --- |
| `isCached = cachedResources.has(group/resource)` | SourcePicker | 集群**没同步**这个资源 |
| `disabled: !checkAuth(...)` + `permissionError` | SourcePicker | 当前用户**没权限**读这个资源 |
| `permissionErrors[]` → 工具条 `el-alert type=error` + tooltip 明细 | Toolbar | 取数时 403 的汇总 |
| `uncachedSources[]` → 工具条 `el-alert type=warning` | Toolbar | 「以下资源未缓存（性能提示）：…」 |
| `loadError` / `layoutError` → 同一条 banner，type=error | Toolbar | 加载/布局失败 |
| 每个源右侧角标：`count`（已加载数）、`未缓存` | SourcePicker | 一眼看出哪项是空的、为什么空 |

### 为什么这么做（动机）

同一张「空图」，用户要做的事完全不同：

| 现象 | 真相 | 用户该做什么 |
| --- | --- | --- |
| 源标「未缓存」 | 集群同步没覆盖 | 去集群同步页勾上 / 等同步 |
| 源被禁用、提示无权限 | RBAC 没给 list | 找管理员授权 |
| 源有 count 但画布没有边 | 真的没有关系对象 | 换筛选，不是故障 |

原版把这三件事**在打开弹层的第一眼**就分开，而不是让用户猜「为什么我的 Pod 看不到」。

### 我们应该怎么做

我们上轮只做了「未缓存角标」（第一种）。补齐：

```
1) 取数抛错分型：fetchFromCache / fetchDirect 抛 {code:'forbidden'|'notcached'|'error', resource}
2) 页面收集 permissionErrors / uncachedSources（现在被 catch(() => []) 吞掉了）
3) Toolbar 加一条 banner：warning=未缓存列表，error=无权限列表/加载失败（可折叠 tooltip）
4) 源项：无权限 ⇒ disabled + title「无权限访问 X」
5) 备注：原版的 menu 级 authority 检查（canI）我们暂时没有等价物 ——
   后端有 auth_authority_data.go 的权限表，但前端没有消费它的工具；
   本轮先用「403 兜底」，canI 单独立项
```

## 6. Debug Container：为什么我们「几乎白捡」

### 原版怎么做（代码证据）

`NodeContextMenu` 的 Pod 分支：`logs` → `terminal` → `debug-container`（依次带分隔线），图标 `ElIconTools`。
后端端点：`POST /api/cluster.kuboard.cn/v4/pods/ephemeral-containers`。

### 为什么这么做（动机）

镜像坏了 / 容器起不来时，`kubectl exec` 进不去；ephemeral container 能挂一个调试容器进同一个 Pod 的命名空间，
**不重启、不改 spec**（写进 `ephemeralContainers`，只影响运行态）——这是 K8s 官方给的排障通道。

### 我们应该怎么做

```
后端：kubuddy-service/biz/handler/k8s/pod_debug_container_controller.go 已实现该端点 ✅
前端：views/k8s/resource/components/DebugContainerDialog.vue 已存在 ✅
⇒ 只需：右键菜单加一项 + 一个 ref + 打开对话框（约 30 行）
```

这是剩余项里**成本最低、收益明确**的一项。

## 7. 自查：我们上轮的数据源计数选错了口径

原版 SourcePicker 的计数（代码证据）：

```
count: sourceData[o.id]?.nodes?.length ?? 0      ← 已加载的节点数
渲染：r.count > 0 才显示                          ← 没加载就不显示数字
isCached: o.isCached ?? cachedResources.has(...)  ← 未缓存另算
```

也就是说：**原版资源全景图从不调 `cache-data-count`**。
已核实：`entry.js` 里 `cacheDataCount` 只出现在**自动生成的 API 客户端定义**里（三层包装、连续一段），
全文件**没有一个调用点**；`SourcePicker` 里 0 处引用（该接口属于首页/工作台那一族）。

| | 原版（已加载数） | 我们上轮（cache-data-count） |
| --- | --- | --- |
| 请求开销 | 0（数据本来就在） | 每切集群 1 个请求 |
| 与画布一致性 | 完全一致 | **不一致**：服务端计数是集群级，不随命名空间筛选变 |
| 未加载的源 | 不显示数字 | 显示一个画布上没有的数 |

⇒ 改回原版口径：计数取 `sourceData` 的已加载节点数；`cache-resources` 仍用于「未缓存」。
顺带省掉一个接口调用。

## 8. 落地顺序（我的建议）

| 序 | 项 | 收益 | 工作量 | 风险 |
| --- | --- | --- | --- | --- |
| 1 | Debug Container | 排障刚需，链路已通 | ~30 行 | 低（复用现成对话框） |
| 2 | 计数口径纠正 | 与画布一致 + 少一个请求 | ~40 行 | 低（纯展示） |
| 3 | 能力探测 | 去掉永远空的分组 | ~60 行 | 低 |
| 4 | v1beta1 回退 + 403/未缓存三态 | 老集群不再整组空白；「为什么空」可回答 | ~180 行 | 中（要改取数错误流） |
| 5 | 伸缩 | 剩余唯一 P0 | ~120 行 | 中（写操作，需 409/403 处理） |
| 6 | 状态专属摘要 | 抽屉信息密度提升最大 | ~200 行 | 中（16 个 Kind 的字段语义） |

## 9. 需要你拍一下的

1. **伸缩的 Kind 范围**：我建议只给 Deployment / StatefulSet（原版对 DaemonSet 是假成功）。
   如果你要 1:1 连这个行为一起复刻，我照做但会在 UI 上标「DaemonSet 不支持副本数」。
2. **权限前置**：要不要先做 `canI()`（消费后端 `auth_authority_data` 的权限表），
   还是本轮先用「403 兜底 + 失败后禁用」？前者更贴原版体验，但要动权限数据链路。
3. **顺序**：是否按 §8 的顺序全做，还是只先做 1–5（状态摘要留到下一轮）。

---

## 10. 实施后的实测修正（2026-12-07 20:15）

六项都落地后，用真实集群（`a2n424b05zpc`，本地构建 + 同源代理 → 30893）逐项复验。**其中一项的动机判断被实测推翻**，记在这里。

### 10.1 「能力探测」在原版近乎恒为真（我的 §3 动机说错了）

实测（按前端真实调用路径打后端端点）：

```
GET /cluster-cache?apiGroup=gateway.networking.k8s.io&resource=gatewayclasses&pageSize=1
  ⇒ 200 {"list":[],"total":0}          ← 未知资源不是报错，而是「200 + 空列表」
GET /cluster-cache/direct?...&resource=gatewayclasses
  ⇒ 502（后端转发 apiserver 的 404，被包成 502）
```

于是原版 `ee()` 的判定链：第一步 `cached()` **成功** ⇒ 直接 `return true`。
也就是说：**只要缓存接口不报错，「没装 CRD 就隐藏分组」这个效果就永远不会发生**。

这解释了为什么原版线上 `Gateway (Beta)` 与 `JobSet` 明明「未缓存」却仍然展示 ——
§3 里我写的动机（「没装 Gateway API 就不展示那个空组」）是**从代码意图推的，不是实测结果**，实测站不住。

**结论与处置**：

- 保留 1:1 行为（探测恒真 ⇒ 组照常展示），不擅自改成「按 CRD 列表判定」；
- 代码注释已改成「防御性探测，正常情况恒为真」；
- 若确实想要「没装就隐藏」，需要换判据（查 `customresourcedefinitions` 里有没有该 group）——
  那属于**超越原版**的增强，不放在本轮。

### 10.2 其余各项的实测结果

| 项 | 实测 |
| --- | --- |
| 计数口径 | 弹层「容器组 97」== 画布 Pod 节点数 97（口径一致）；`ReplicaSet 112 未缓存` 同时出现计数与角标，与原版同形 |
| 三态横幅 | 工具条出现 `1 项未缓存`（warning），tooltip 列出明细 |
| 伸缩 | Deployment 右键菜单含「伸缩」；对话框标题 `伸缩 — gateway-zy`、当前副本 `1`、提示「更新 spec.replicas」；**未提交**（不改生产副本数） |
| Debug Container | Pod 菜单含该项；对话框正常（注入调试容器 / 容器名 / 镜像 / 命令） |
| 状态摘要 | Pod：阶段 Running / 所在节点 / 容器 / 重启次数；ConfigMap：`数据项 config.yaml（616 字符）`（只出长度） |
| 按 Kind 的动作门控 | ConfigMap 抽屉只有 查看详情/编辑/复制 YAML（无伸缩、无调试容器） |
| 校验 | 59 单测通过 / 0 类型错误 / 构建 4.0s / eslint clean |
### 10.3 追加验证（顾问点出的风险项，逐条实测）

| 风险 | 实测 |
| --- | --- |
| `/k8s-api` 读路径是否可用（伸缩全依赖它） | `GET /k8s-api/a2n424b05zpc/apis/apps/v1/namespaces/kylin-insights/deployments/gateway-zy` ⇒ **200**，`spec.replicas=1`、`resourceVersion=13182037` |
| 写路径（不污染生产） | 同路径 `PUT ...?dryRun=All`（副本数不变）⇒ **200**；再 GET 确认 `replicas` 仍是 1 ⇒ 读-改-写全链路通 |
| DaemonSet 是否真的给了「伸缩」（你要的 1:1） | 右键 DaemonSet 菜单：`查看详情 · 编辑 YAML · 复制 YAML · 重启 · 伸缩 · 刷新数据` ✅ |
| 菜单贴边是否被裁 | 右下角 (1596,996) 合成右键 ⇒ 菜单落在 `right=1592 / bottom=992`，**完整在视口内**；左上角 (120,160) 不位移 |
| 无专属摘要的 Kind | Event 节点 ⇒ 状态页显示「该资源类型暂未提供专属摘要，请查看 YAML」 |
| 计数性能 | 计数改为 `loadedCounts` 预聚合（原来模板里每个源每帧过滤一遍 rawNodes） |

> 仍未做：**真正提交一次伸缩**（会改生产副本数）。目前只验到 `dryRun=All` 通过，
> `confirm → load()` 的刷新与 403/409 分支仍属代码级正确、未经实战。
### 10.4 伸缩「真提交」实跑（2026-12-07 20:20）

为验证 `confirm → 刷新` 与真实写链路，在测试命名空间造了一个一次性对象跑完整 UI 流程：

```
POST  /k8s-api/{cid}/apis/apps/v1/namespaces/df-perf-test/deployments   → 201（replicas=1）
UI    右键节点 → 伸缩 → 输入 2 → 确认
      ⇒ toast「Deployment kb-scale-probe 的副本数已更新为 2」，对话框关闭
GET   .../deployments/kb-scale-probe                                    → replicas=2, generation=2
DELETE .../deployments/kb-scale-probe?propagationPolicy=Background      → 200
GET   删除后再查                                                        → 404（删净）
```

⇒ 读-改-写、`emit confirm`、成功后刷新这条链**全部打通**。

仍未验证：**403**（需要一个无 update 权限的账号）与 **409**（需要并发修改制造 resourceVersion 冲突）分支。
