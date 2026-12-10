# Swagger / OpenAPI 与 43 原版逐项对拍（2026-12-10 第二轮）

对象：复刻 `http://10.60.226.43:30893` vs 活体原版 `http://10.60.226.43:30895`（v4.3.7.2）。

## 1. 口径（实测，不是推测）

| 路径 | 原版 | 复刻（本轮后） |
|---|---|---|
| `/swagger-ui/index.html` | 200 / 734B | 200 / 733B |
| `/v3/api-docs` | 200 / 316096B | 200 / 218009B |
| `/v3/api-docs/swagger-config` | 200 / 483B（14 组） | 200 / 924B（14 组） |
| `/swagger/index.html` | **404** | 404（不制造原版没有的路径） |

| 指标 | 原版 | 复刻 | 本轮起点 |
|---|---|---|---|
| paths | 138 | **138（双向零差）** | 131 |
| components.schemas | 284 | **271** | 0 |
| 具名响应信封 | 82 | **82（归一品牌后 82/82 逐一对应）** | 0 |
| 悬空 `$ref` | 0 | **0** | — |

## 2. 本轮修掉的五类差异

### 2.1 请求体/响应是空壳 → DTO 模型接上

上一版 `components.schemas = 0`、`$ref = 0`（只有参数类型）。新增
`biz/service/swagger_thrift.go` 解析 `idl/*.thrift`：14 个文件、**363 个 struct** 全部解析成功，
跳过行 0；字段形态覆盖 `1: string x,` / `3: model.X y,` / `9: list<string> resources (api.query = "resources");` /
`list<map<string,string>>`（复合容器 + 尾随注解）。其中 **178 个业务 DTO** 落成 `properties`。

### 2.2 185 个 `<Controller>_<method>_req` 是空壳，已排除

生成器给每个路由都造了一个参数集合结构体（query/path/header/json 混在一起，
`AnonymousController_getConfigBranding_req` 甚至是空结构体）。实测 `$ref` 命中 **0 次** ——
同一批字段已经由 `parameters` / `requestBody` 表达。⇒ `IsGeneratedReqStruct` +
`thriftKnownSet` 一处排除、一处同口径，防止产出悬空 `$ref`。

### 2.3 响应信封：字段缺失 + 未具名

原版 springdoc 把 `KuboardResponse<T>` 反射成**具名** schema（`KuboardResponseString`、
`KuboardResponseMapStringObject`…，共 82 个），响应体只放 `$ref`。复刻此前把信封内联、
且只写 4 个字段（`pkg/response` 实际有 6 个）。

| 项 | 原版 | 复刻（本轮后） |
|---|---|---|
| 信封 schema 数 | 82 | **82（一一对应）** |
| 信封字段 | message / exception / code / data / timestamp / warnings | 同上 |
| required | [code, data, message, timestamp] | 同上 |
| data 形态 | `Object`→`{}`、`Map<String,Object>`→`{additionalProperties:{}}`、DTO→`$ref` | 同上 |

命名规则：`Map<String, Object>` ⇒ `MapStringObject`、`List<X>` ⇒ `ListX`、
`KuboardResponse<?>` ⇒ 裸 `KubuddyResponse`（品牌随仓改）。

### 2.4 分页与路径

* `KuboardPage<T>` / `KuboardContinuePage<T>` 生成具名 schema（`list/pageNum/pageSize/total`，
  续页 `list/continueToken/limit`，required 与原版同）⇒ 补上原版独有的 10 个分页 schema。
* 路径收录从「只收 `/api/`」改为按原版补齐 `/k8s-api/{clusterId}/**`、`/k8s-download`、
  `/k8s-upload`、`/k8s-proxy/.../proxy-discover/{port}`、`/k8s-ws/*`、`/mcp-subscriptions/{id}`。
  SPA 兜底 `/*path` 与 `*path` 通配转发仍排除。Hertz 的 `*path` 转 `**`（原版同形）。

### 2.5 IDL 生成器：`ResponseEntity<...>` 没剥壳 ⇒ 整棵类型图丢失

IDL 里缺 10 个 DTO，根因**不在文档层，在生成器**：`tools/gen_thrift_idl.py` 只脱一层泛型，
遇到 `ResponseEntity<KuboardResponse<HelmChartInfo>>` 就把整个响应类型丢掉。

| 修复 | 位置 | 效果 |
|---|---|---|
| 递归剥 `ResponseEntity` / `HttpEntity` / `Optional` | `add_type` + 响应类型处理 | `reachable_types` 180 → **191** |
| `from __future__ import annotations`（注解用了 PEP 604，本机 Python 3.9 直接崩） | 文件头 | 生成器可在 3.9 跑通 |
| thrift `map<K,V>` 解析值类型（此前 `additionalProperties: true`） | `swagger_thrift.go` | `K8sCapabilityEntry` 从「白模型」变成被引用 |

重新生成后 **新增 10 个 struct、零删除**（117 行纯新增），`routes.meta.json` 逐字节未变，
14 个 IDL 文件二次生成逐字节一致（可复现）：

`HelmChartInfo`、`HelmChartRepo`、`HelmChartSummary`、`HelmChartVersion`、
`HelmChartDependency`、`HelmChartMaintainer`、`StartNodeShellResult`、`NodeShellListItem`、
`K8sCapabilityResponse`、`K8sCapabilityEntry`。

线上确认：这 10 个都 `schema=Y` 且 `被引用=Y`。

## 3. 线上实测（部署后）

```
/v3/api-docs                   200 218009
/swagger-ui/index.html         200 733
/v3/api-docs/swagger-config    200 924

复刻: paths=138 schemas=271 悬空=$ref 0
原版: paths=138 schemas=284 悬空=$ref 0
paths 仅原版: []    paths 仅复刻: []
```

UI（playwright 实测）：14 个分组、Schemas 区 271 个模型逐条渲染，展开
`AdminResetMfaRequest` 得到 `issueRecoveryCodes: boolean`、`reason: string`，
页面无 `Could not resolve reference` / `Semantic error`，无 console 错误。

业务对拍：两侧各取 40 个免参 GET 接口，状态码分布 `200:13 / 503:2 / 400:25`，
**0 处不一致**（400 是缺必填 query，503 是 OIDC 未配置）。

## 4. 测试与变异

新增 `biz/service/swagger_thrift_test.go`（5 例）+ 强化 `swagger_test.go`。13 组变异全部被拦：

| 变异 | 被哪条断言拦住 |
|---|---|
| 关掉 thrift 注解清洗 | `TestParseThriftStripsAnnotations`（类型里残留括号） |
| `components.schemas` 清空 | `schemas 只有 0 个` |
| 所有 struct 引用退化成 object | `thriftSchema("Foo") 期望 $ref` |
| 品牌替换失效（Kuboard→Kubuddy） | `TestResolveStructNameBrandRename` |
| `_req` 判定恒 false | `已知的 _req 参数集合仍留在 DTO 模型里` |
| known 与 schemas 不同口径 | `components.schemas = 353，期望 168` |
| 信封漏 `exception` | `信封缺少字段 exception` |
| required 少一项 | `信封 required 应有 4 项` |
| 响应退回内联信封 | `schemas 超出 [200,320]`（无信封登记） |
| 不扫描分页类型 | `缺少分页 schema "KubuddyPageKubuddyCluster"` |
| 组件名带 `?` | `不是合法组件名` |
| thrift map 值类型不解析 | 编译期即失败（`v` 未使用），非断言层 |
| IDL 里删掉 `HelmChartInfo` | `HelmChartInfo 不在 components.schemas（RE 剥壳回归？）` |

`biz/service` 全量通过；`test` 包 5 个 e2e 失败为既有环境问题（数据库不可达），
在基线 HEAD `a48aded` 的独立 worktree 上同样失败。

## 5. 剩余差距（25 个 schema）

归一品牌后原版独有 25 个，分两类，都已到底（继续收敛要动实现或提取器）：

**A. 复刻接口不返回（22 个）—— 根因在路由元数据的泛型精度**

`ConfigAudit`、`ConfigAuditRuleCluster/Kuboard/Namespace`、`ConfigAuthToken`、`ConfigBackup`、
`ConfigCache`、`ConfigCacheItem`、`ConfigClusterSync`、`ConfigClusterSyncCacheResource`、
`ConfigLogLevel`、`ConfigLogin`、`ConfigMcp`、`ConfigNodePools`、`KuboardClusterConfigUpdate`、
`KuboardStatusString`、`NodePoolGroup`、`NodePoolRule`、`PerClusterDiscovery`、`PrometheusConfig`、
`PrometheusDiscoveryConfig`、`PodExecConfig`。

这 22 个类型名在 `idl/routes.meta.json` 里**一次都没出现**：原版这些接口的源码返回类型是
通配符（`KuboardResponse<?>`）或 `Map`，springdoc 能从字节码的泛型签名反射出实参
（`KuboardResponseConfigAudit`），而 `tools/extract_api.py` 走源码文本提取，拿不到实参 ⇒
IDL 侧凭空没有这个类型，文档只能落 `KubuddyResponse`（data 为 `{}`）。

补它需要改 `extract_api.py` 的泛型实参推断（或解析 class 文件签名）并重跑整条生成链
（含 `hz update` 重写 model/handler/router），风险与收益要单独评估；
**照抄原版文档字段会让文档替实现撒谎，不做。**

**B. Spring 流式类型（3 个）**

`SseEmitter`、`ResponseBodyEmitter`、`StreamingResponseBody`：原版 springdoc 反射出的框架类型，
不是业务 DTO（对应接口返回的是流）。补成 object 结构反而误导调用方，暂不做。

次要差异：原版 DTO 字段带 `@NotBlank` 推出的 `minLength`，我们 thrift 只有 `required`，
没有输出校验约束（不编造）。

## 6. 补充定义：源码缺失的 3 个 DTO

`HelmChartUploadService.UploadResult`、`OidcLoginController.OidcLogoutResult`、
`OidcBackchannelLogoutService.BackchannelLogoutResult` 在路由表里被引用，但
`kuboard-java-source`（823 个 .java）里没有这三个类（反编译缺失）。

处理方式：新增 `tools/extra-dtos.json` 作为生成器的**正式兜底数据源**
（`add_type` 找不到类时用它），字段来源在两处交叉核对后写进注释：
本仓实现的 `helmChartUploadResultOut` / `oidcLogoutResult` / `revokedSessions`，
以及原版 `/v3/api-docs` 的 `UploadResult` / `OidcLogoutResult` / `BackchannelLogoutResult`。
线上核对字段逐项一致（`revokedSessions` 为 int32）。

补成独立数据源而不是手写 `idl/extra.thrift` 的原因：`gen.sh` 会清掉 `idl` 下的旧
`.thrift`，手写文件下次生成就没了。

## 7. 提交

| 提交 | 内容 |
|---|---|
| `988c352` | Swagger 接上 DTO 模型（components.schemas / 信封 / 分页 / 路径） |
| `fdc3731` | 本记录初版 |
| `b0b942f` | 生成器剥 `ResponseEntity` 包装 —— 补回 helm/node-shell 的 10 个 DTO |
| `cacc56f` | `tools/extra-dtos.json` + 补充定义 3 个 DTO |
