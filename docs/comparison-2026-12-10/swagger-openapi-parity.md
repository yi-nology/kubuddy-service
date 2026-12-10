# Swagger / OpenAPI 与 43 原版逐项对拍（2026-12-10 第二轮）

对象：复刻 `http://10.60.226.43:30893` vs 活体原版 `http://10.60.226.43:30895`（v4.3.7.2）。

## 1. 口径与结果

| 路径 | 原版 | 复刻 |
|---|---|---|
| `/swagger-ui/index.html` | 200 / 734B | 200 / 733B |
| `/v3/api-docs` | 200 / 316096B | 200 / 228588B |
| `/v3/api-docs/swagger-config` | 200 / 483B | 200 / 924B |
| `/swagger/index.html` | **404** | 404（不制造原版没有的路径） |

| 指标 | 原版 | 复刻 | 本轮起点 |
|---|---|---|---|
| paths | 138 | **138（双向零差）** | 131 |
| components.schemas | 284 | **284（数量相同）** | 0 |
| 具名响应信封 | 82 | **82（逐一对应）** | 0 |
| 悬空 `$ref` | 0 | **0** | — |

schema 名字层面的差异（归一品牌后）：

| 方向 | 数量 | 内容 | 性质 |
|---|---|---|---|
| 仅原版 | 4 | `KuboardStatusString`、`SseEmitter`、`ResponseBodyEmitter`、`StreamingResponseBody` | 泛型具体化 1 个 + Spring 框架类型 3 个（非 DTO） |
| 仅复刻 | 4 | `KuboardObject`、`KuboardPage`、`KuboardStatus`、`CdRequest` | 泛型基类 3 个（原版 springdoc 不实例化）+ 1 个无引用类型 |

## 2. 修掉的六类差异

### 2.1 请求体/响应是空壳 → DTO 模型接上

上一版 `components.schemas = 0`、`$ref = 0`。新增 `biz/service/swagger_thrift.go` 解析
`idl/*.thrift`：364 个 struct 全部解析成功（跳过行 0），191 个业务 DTO 落成 `properties`；
字段形态覆盖 `1: string x,`、`3: model.X y,`、`9: list<string> resources (api.query = "resources");`、
`list<map<string,string>>`、`map<string,K8sCapabilityEntry>`。

### 2.2 185 个 `<Controller>_<method>_req` 空壳排除

生成器给每个路由造的「方法参数集合」（`$ref` 命中 0 次，部分为空结构体）。
`IsGeneratedReqStruct` + `thriftKnownSet` 一处排除、一处同口径。

### 2.3 响应信封：字段缺失 + 未具名

原版 springdoc 把 `KuboardResponse<T>` 反射成具名 schema（82 个），响应体只放 `$ref`。
复刻此前内联且只写 4 字段（`pkg/response` 实际 6 个）。现按原版规则生成
`KubuddyResponse<TypeName>`（`MapStringObject`、`KubuddyPageKubuddyCluster`…），
字段 message/exception/code/data/timestamp/warnings，required 4 项，data 形态与原文一致。

### 2.4 分页、路径与重复模型

* `KuboardPage<T>` / `KuboardContinuePage<T>` 具名化（`list/pageNum/pageSize/total`、`list/continueToken/limit`）。
* 路径收录补齐 `/k8s-api/{clusterId}/**`、`/k8s-download`、`/k8s-upload`、
  `/k8s-proxy/.../proxy-discover/{port}`、`/k8s-ws/*`、`/mcp-subscriptions/{id}`；
  SPA 兜底与 `*path` 通配转发仍排除，Hertz 的 `*path` 转 `**`。
* 生成器为分页造的 IDL 副本（`KubuddyPage_KubuddyCluster`）与 swagger 层的规范名重复
  ⇒ `isGeneratedPageCopy` 排除，schema 数从 295 回到 284（与原版相同）。

### 2.5 IDL 生成器：`ResponseEntity<...>` 没剥壳 ⇒ 整棵类型图丢失

`add_type` 只脱一层泛型，遇到 `ResponseEntity<KuboardResponse<X>>` 就把响应类型整个丢掉。
修复后递归剥 `ResponseEntity` / `HttpEntity` / `Optional`（响应类型处理处同样 while 剥壳），
`reachable_types` 180 → 191，补回 10 个 DTO（HelmChart* 6 个、`StartNodeShellResult`、
`NodeShellListItem`、`K8sCapabilityResponse`、`K8sCapabilityEntry`）。

另外生成器注解用了 PEP 604（`str | None`），本机 Python 3.9 直接崩 ⇒ 加
`from __future__ import annotations`。

### 2.6 `extract_api` 不认全限定注解 ⇒ 4 条路由的请求体整个丢失

反编译源码里同一注解有两种写法，`@org.springframework.web.bind.annotation.RequestBody`
此前不被 `PARAM_ANN` 匹配，参数类型里还残留 `.springframework…RequestBody`：

| 路由 | 修复前 | 修复后 |
|---|---|---|
| `POST /cluster` | 类型 `.springframework…RequestBody KuboardCluster`，ann 空 | `KuboardCluster`，RequestBody |
| `PUT /cluster/{uid}` | 同上 | `KuboardCluster`，RequestBody |
| `PUT /cluster/{uid}/config` | 请求体 `config` 完全丢失（只剩 uid） | `KuboardClusterConfigUpdate`，RequestBody |
| `POST /cluster/{uid}/ping-apiserver` | 同第一条 | `KuboardCluster`，RequestBody |

正则改为 `@(?:[\w.]+\.)?(PathVariable|…|RequestBody|…)`，清洗正则同步
`@[\w.]+(\([^)]*\))?`。连带 `KuboardClusterConfigUpdate` 进入 IDL。

### 2.7 `@Schema(anyOf = {…})` 未解析 ⇒ 22 个配置 DTO 缺失

Java 侧 `private Object data;` 带 `@Schema(anyOf = {ConfigAudit.class, …})`，
springdoc 读注解生成 anyOf；生成器把字段当 `Object` → thrift `string`，且不解析注解。

| 修复 | 位置 |
|---|---|
| 解析跨行 `@Schema(anyOf=…)`，记到字段上 | `gen_thrift_idl.py` `parse_fields` |
| 候选类纳入类型图 | need 扩张循环 |
| 写进 thrift 注解 `(api.anyof = "A|B")` | `emit_struct` |
| OpenAPI 侧输出 `anyOf: [$ref…]` | `swagger_thrift.go` `anyOfSchema` |

`reachable_types` 191 → 215，补回 21 个 DTO（ConfigAudit/ConfigAuditRule*/
ConfigAuthToken/ConfigBackup/ConfigCache*/ConfigClusterSync*/ConfigLogLevel/ConfigLogin/
ConfigMcp/ConfigNodePools/NodePool*/PerClusterDiscovery/PodExecConfig/Prometheus*/
KubuddyClusterConfigUpdate）。线上 `KubuddySystemConfigSpec.data` 与原版同形：

```json
{"anyOf": [{"$ref": "#/components/schemas/ConfigAudit"}, …, {"$ref": "#/components/schemas/ConfigNodePools"}]}
```

## 3. 线上实测（部署后）

```
复刻: paths=138 schemas=284 悬空=$ref 0
原版: paths=138 schemas=284 悬空=$ref 0
paths 仅原版: []    paths 仅复刻: []
```

UI（playwright 实测）：14 个分组、Schemas 区 284 个模型逐条渲染，展开
`AdminResetMfaRequest` 得到 `issueRecoveryCodes: boolean`、`reason: string`，
无 `Could not resolve reference` / `Semantic error`，无 console 错误。

业务对拍：两侧各取 40 个免参 GET 接口，状态码分布 `200:13 / 503:2 / 400:25`，0 处不一致。

## 4. 测试与变异

新增 `swagger_thrift_test.go`（5 例）+ 强化 `swagger_test.go`。14 组变异全部被拦：

| 变异 | 被哪条断言拦住 |
|---|---|
| 关掉 thrift 注解清洗 | `TestParseThriftStripsAnnotations` |
| `components.schemas` 清空 | `schemas 只有 0 个` |
| struct 引用退化成 object | `thriftSchema("Foo") 期望 $ref` |
| 品牌替换失效 | `TestResolveStructNameBrandRename` |
| `_req` 判定恒 false | `已知的 _req 参数集合仍留在 DTO 模型里` |
| known 与 schemas 不同口径 | `components.schemas = 353，期望 168` |
| 信封漏 `exception` | `信封缺少字段 exception` |
| required 少一项 | `信封 required 应有 4 项` |
| 响应退回内联信封 | `schemas 超出 [200,320]` |
| 不扫描分页类型 | `缺少分页 schema "KubuddyPageKubuddyCluster"` |
| 组件名带 `?` | `不是合法组件名` |
| thrift map 值类型不解析 | 编译期即失败（`v` 未使用） |
| IDL 里删掉 `HelmChartInfo` | `HelmChartInfo 不在 components.schemas（RE 剥壳回归？）` |
| 新 DTO 没挂到接口 | `… 没有被任何 $ref 引用` / `信封 … 没有被任何接口引用` |

`biz/service` 全量通过；`test` 包 5 个 e2e 失败为既有环境问题（数据库不可达），
基线 HEAD `a48aded` 的独立 worktree 上同样失败。

## 5. 剩余差距（各 4 个，均非缺陷）

**仅原版 4 个**

* `KuboardStatusString`：`KuboardRole extends KuboardObject<KuboardRoleSpec, KuboardStatus<String>>`
  的泛型具体化。要生成它需在生成器里给 `KuboardStatus<T>` 做具体化（类似分页机制），
  收益 1 个 schema，暂缓。
* `SseEmitter` / `ResponseBodyEmitter` / `StreamingResponseBody`：Spring 框架类型，
  对应接口返回的是流；补成 object 反而误导调用方。

**仅复刻 4 个**

* `KuboardObject` / `KuboardPage` / `KuboardStatus`：IDL 里的泛型基类。原版 springdoc 不实例化
  泛型基类，所以不出现；我们保留是因为有字段直接引用它们（如 `KuboardRole.status`）。
  排除它们会让字段退化成 `{type:object}`，比多一个模型更糟。
* `CdRequest`（`cn.kuboard.k8s.cd.model.CdRequest`）：IDL 里无任何引用，原版也没有；
  属生成器的冗余类型，无害。

次要差异：原版 DTO 字段带 `@NotBlank` 推出的 `minLength`，我们 thrift 只有 `required`，
不输出校验约束（不编造）。

## 6. 补充定义：源码缺失的 3 个 DTO

`HelmChartUploadService.UploadResult`、`OidcLoginController.OidcLogoutResult`、
`OidcBackchannelLogoutService.BackchannelLogoutResult` 在路由表里被引用，但
`kuboard-java-source`（823 个 .java）里没有这三个类（反编译缺失）。

处理方式：`tools/extra-dtos.json` 作为生成器的正式兜底数据源，字段来源在注释里写清
（本仓实现 + 原版 `/v3/api-docs` 交叉核对）。不写成手写 `idl/extra.thrift`，因为
`gen.sh` 会清掉 `idl` 下的旧 `.thrift`。

## 7. 提交

| 提交 | 内容 |
|---|---|
| `988c352` | Swagger 接上 DTO 模型（components.schemas / 信封 / 分页 / 路径） |
| `fdc3731` | 本记录初版 |
| `b0b942f` | 生成器剥 `ResponseEntity` 包装 —— 补回 helm/node-shell 的 10 个 DTO |
| `cacc56f` | `tools/extra-dtos.json` + 补充定义 3 个 DTO |
| `0276cff` | 补记提交号 |
| 本轮最后 | `extract_api` 全限定注解 + `@Schema(anyOf)` + 分页副本排除 —— schemas 284/284 |
