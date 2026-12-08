# 前端调用面对后端口径的缺口扫描 + Pod 日志容器参数修复（2026-12-08）

> 触发：ISSUE-122 的缺口清单已多轮收口，`ISSUES.md` 里部分条目（如「零入口端点 15 条」）
>       已陈旧。先做一次可复现的**扫描**，再对扫描出的真缺口动手。

## 1. 扫描方法（三次修正后可信）

脚本：临时脚本放在 `tools/tmp_route_coverage.py`（跑完即删，未入库）。

| 环节 | 口径 |
| --- | --- |
| 后端路由 | `idl/*.thrift` 里的 `api.(get\|post\|put\|delete\|patch) = "路径"` |
| 前端调用面 | `apps/web-ele/src` 下 `.ts/.tsx/.js/.vue`，**排除** `__tests__` |
| 匹配 | 路由 `:param` ⇒ `[^/\s'"\`]+`，在前端字符串字面量里做子串匹配 |

第一版报出 **128/181 零引用**，含 `/cluster-cache/direct` 这类**明明在用**的路由 ⇒ 匹配器有三处缺陷，逐条修掉后结论才可信：

1. **`${CONST}` 未展开**：前端普遍写成 `const BASE = '/api/…/cluster-cache'` + `` `${BASE}/direct` `` ⇒ 完整路径从不出现在单个字面量里。修法：收集 `const X = '…'` 的值并做 3–5 轮 `${X}` 替换。
2. **注释被当成调用**：`/** 列表 GET /api/helm…/chart-repos */` 这类文档注释会让死路由变「已用」。修法：按字符串状态机剔除 `//` 与 `/* */`。
3. **域名双写**：后端/idl 写 `*.kuboard.cn`，前端写 `*.kubuddy.cn`（同一服务）⇒ 必须归一化，否则 helm/auth 整域假红。

**分母核对**（防止 idl 漏路由）：`idl/*.thrift` 命中 **183** 条，`router/**/*.go` 的 `.GET/.POST/.PUT/.DELETE/.PATCH("` 注册也是 **183** 条 ⇒ 两侧一致。

`docs/ISSUES.md` 写的 **185** 出自 `idl/routes.meta.json`（`[{"routes": …}]`，恰好 185 条）。逐条比对集合后，差 **2** 条来自：

* `HEAD /k8s-download/:clusterId/api/v1/namespaces/:namespace/pods/:pod/files`
* `HEAD /k8s-upload/:clusterId/api/v1/namespaces/:namespace/pods/:pod/files`

——即那两个文件上传/下载端点的 **HEAD 变体**：meta 里有，thrift 与 `router/` 都没有（只注册了 GET/POST）。
另 3 条（`/*path`、`/audit/event`、`/helm/*path`）meta 记作 `ANY`、thrift 记作 `GET`，路径相同、只是方法口径不同，互相抵消。
⇒ 真实分母差 **2 条 HEAD 路由**，本轮扫描面（idl 183 条）不受影响。

## 2. 扫描结果

| 分类 | 条数 | 说明 |
| --- | --- | --- |
| 精确命中 | **159** | 前端有真实调用字面量 |
| 模糊命中 | **5** | 同文件内各静态段齐全，逐条人工确认为真调用 |
| 零引用 | **19** | 见下（另有 1 条被误判成模糊命中，复核后同属零引用）⇒ 真实零引用 **20** 条 |

5 条模糊命中（已逐条确认是真调用）：`oidc/logout`（`constants/oidc.ts`）、`PUT cluster/:uid/config`（其实是误判，见下）、`/k8s-download/*`、`/k8s-upload/*`、`/k8s-proxy/.../proxy-discover/:port`。
其中 `PUT cluster/:uid/config` **经复核是假命中**（该文件只出现了 cluster/config/uid 三个词，并无该调用）⇒ 它属于零引用，见下表。

### 零引用的分类（19 条 + 1 条误判 = 20，关键结论）

| 类别 | 条数 | 判定 |
| --- | --- | --- |
| 通配代理路由（`/k8s-api/:cid/*path` ×5、`/k8s-proxy/.../proxy/*path` ×5、`/k8s/*path`、`/auth/*path`、`/*path`、`/helm/*path`） | 14 | 前端按运行时路径拼，**本来就匹配不到字面量** ⇒ 非缺口 |
| `GET /mcp-subscriptions/:subscriptionId` | 1 | MCP 客户端（外部）消费的 SSE 端点，SPA 不该调 ⇒ 非缺口 |
| `POST cluster/:uid/ping-apiserver` | 1 | **原版 SPA 也不调**（健康页「检测连通性」走 `POST /diagnostics/actions {action:cluster-ping}`，复刻端一致）⇒ 非缺口 |
| `GET cluster/:uid/sync-task-logs` | 1 | 同上，原版 SPA 调用面里没有；且集群详情响应不含 `syncTaskId`，前端无从取得入参 |
| `POST …/releases/:name/sessions/:sessionId/cancel` | 1 | Helm 异步会话取消，原版 SPA 不调 |
| `PUT cluster/:uid/config` | 1 | 脚本把它算成「模糊命中」，复核是同文件里 cluster/config/uid 三个词凑齐造成的**假命中** ⇒ 计入零引用。后端有完整实现 + 单测，但**原版 SPA 也不调**（v4.3.7.1 新增的后端能力）⇒ 若前端改用它保存 NodePort 反而是**偏离**原版，故不动 |
| `GET cluster-cache/searchable-types` | 1 | **唯一真差异**：ISSUE-122 ④ 记「原版调用 search + searchable-types 两条」，复刻端只调 `search`（顶栏搜索面板按 Kind 分组，没有类型筛选）。见第 4 节遗留项 |

**结论**：前端调用面已基本与后端路由、与原版调用面三方对齐；本轮的「缺口」不在端点入口，而在**端点语义/参数**上。

## 3. 本轮修掉的缺陷：日志流丢弃 `container` 参数

### 缺陷形态

`biz/service/logstream_server.go` 只读 `clusterId/namespace/podName/tailLines`，构造上游 URL 时写死
`/api/v1/namespaces/{ns}/pods/{pod}/log?follow=true&tailLines={n}` ⇒ **前端传的 `container` 被静默丢弃**。

后果不是「看起来还能用」：Pod 有多个容器时，apiserver 收到不带 `container` 的 `pods/log` 直接回

```
400 {…,"message":"a container name must be specified for pod kb-log-probe, choose one of: [alpha beta]","reason":"BadRequest"}
```

即多容器 Pod 的日志页只剩一条错误。

### 原版取证（43 上跑着的原版 SPA chunk，primary source）

`/app/public/assets/js/K8sTerminalLogs-eGU7gash.js`：

```js
s.push(`tailLines=${n.tailLines}`),
n.container && s.push(`container=${encodeURIComponent(n.container)}`),
…
container: s.query.container || null
```

`ContainerDetails-DnLtjgHs.js`（容器详情里的「日志」动作）：

```js
t += `/k8s/${u.clusterId}/api/v1/namespaces/${u.namespace}/pods/${u.podName}/log?container=${u.container.name}&kb_charset=${f}`
```

⇒ **原版日志页没有任何容器下拉**，容器一律由调用方通过 `?container=` 指定；上游 handler 必须透传。

### 修法

| 位置 | 改动 |
| --- | --- |
| `biz/service/logstream_server.go` | 读 `container` 并透传；query 改走 `url.Values`（`tailLines`/`container` 都来自浏览器 query，原来直接拼串 ⇒ 可用 `tailLines=10&follow=false` 改写 `follow`）；`namespace`/`podName` 走 `url.PathEscape` |
| `biz/service/logstream_container_test.go`（新增） | 3 个分支：不带 container ⇒ 上游不带该键；`app` 原样透传；`x&follow=false` 只落在 container 里、`follow` 仍是 `true` |
| `apps/web-ele/src/views/k8s/resource/detail.vue` | Pod 详情的「容器」表新增行级「日志」按钮，跳 `/log?container=<容器名>`（对齐原版容器级入口） |
| `apps/web-ele/src/api/core/logstream.ts`、`K8sTerminalLogs.vue` | 注释里「container 会被忽略」的过期口径改成真实行为 |
| `apps/web-ele/src/api/core/__tests__/logstream-url.test.ts`（新增） | URL 构造必须带 `container`；未给时不出现该键 |

### 验证

* 变异验证：把 `upQuery.Set("container", containerName)` 改成 `_ = containerName` ⇒ 新增用例 2 个分支转红；还原后绿。
* 真实集群：在 10.44.56.106 起双容器 Pod（alpha/beta 各写不同日志行），对 43 的 `:30894/k8s-ws/logstream` 直连：
  * 不带 container ⇒ `http=400` + 上述 apiserver 文案（**修复前的形态**）
  * `container=alpha` ⇒ `http=200` + `ALPHA-LINE-n`
  * `container=beta` ⇒ `http=200` + `BETA-LINE-n`
* 浏览器（1440×900，线上 30893）：Pod 详情容器表出现 2 个「日志」按钮 → 点第 2 个（beta）⇒ URL 变 `/log?container=beta`，页面只有 `BETA-LINE-*`、无 `ALPHA-LINE-*`、无 400 错误、控制台零 error。

### 已知偏差（记录，不修）

日志页在**没有** `container` query 时自动取 `spec.containers[0]`。原版此时会传 null ⇒ 多容器 Pod 直接 400。
复刻端这样更可用，且单容器 Pod 与原版等价 ⇒ 记为「优于原版的偏差」。

## 4. 遗留项（本轮未做）

1. `cluster-cache/searchable-types`：原版搜索面板会拉它做类型清单，复刻端只调 `search`。要做必须先从原版 chunk 取证它的消费形态（本轮没有原版搜索面板 chunk 的逐字依据），否则等于自造 UI。
2. 顺带修掉的测试隔离缺陷：`pkg/auth` 的权威缓存是**进程级**、按 `(source, userID)` 复用，而 `biz/service` 里多个用例共用 `u-log` + 各自假库 ⇒ 单独跑绿、一起跑必红（403）。已在 `wsTestServices` 里加 `auth.EvictAllAuthority()`，`go test ./biz/service/` 恢复全绿。
3. `go test ./...` 仍红 5 个用例，全部集中在 `test/` 的 e2e（要求本机 `127.0.0.1:13306` MySQL 与 `127.0.0.1:15432` PG）⇒ **环境依赖，不是代码缺陷**。
4. 前端全仓 `pnpm lint` 仍红：`tools/kb_click_diff.mjs` 等 5 个**别人的未提交探针脚本**格式不合规；本轮改动的 4 个前端文件 `oxfmt --check` 全绿。
