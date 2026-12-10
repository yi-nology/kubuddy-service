# Swagger / OpenAPI 与 43 原版逐项对拍（2026-12-10 第二轮）

对象：复刻 `http://10.60.226.43:30893` vs 活体原版 `http://10.60.226.43:30895`（v4.3.7.2）。

## 1. 口径（实测，不是推测）

| 路径 | 原版 | 复刻（本轮后） |
|---|---|---|
| `/swagger-ui/index.html` | 200 / 734B | 200 / 733B |
| `/v3/api-docs` | 200 / 316096B | 200 / 197565B |
| `/v3/api-docs/swagger-config` | 200 / 483B（14 组） | 200 / 924B（14 组） |
| `/swagger/index.html` | **404** | 404（不制造原版没有的路径） |

原版 `/v3/api-docs`：`openapi 3.1.0`、`info.title = Kuboard`、paths = 138、schemas = 284。
复刻：`openapi 3.1.0`、`info.title = KuBuddy V4`、paths = 138、schemas = 261。

## 2. 本轮修掉的四类差异

### 2.1 请求体/响应是空壳 → DTO 模型接上

上一版 `components.schemas = 0`、`$ref = 0`（只有参数类型）。本轮新增
`biz/service/swagger_thrift.go` 解析 `idl/*.thrift`：

* 14 个 thrift 文件、353 个 struct 全部解析成功，跳过行 0；
* 字段形态覆盖 `1: string x,` / `3: model.X y,` / `9: list<string> resources (api.query = "resources");` /
  `list<map<string,string>>`（复合容器 + 尾随注解）；
* **168 个业务 DTO** 落成 `properties`（353 − 185，见 2.2）。

### 2.2 185 个 `<Controller>_<method>_req` 是空壳，已排除

生成器给每个路由都造了一个参数集合结构体（query/path/header/json 混在一起，
`AnonymousController_getConfigBranding_req` 甚至是空结构体）。实测 `$ref` 命中 **0 次** ——
它在 OpenAPI 里必然冗余：同一批字段已经由 `parameters` / `requestBody` 表达。
⇒ `IsGeneratedReqStruct` + `thriftKnownSet` 一处排除、一处同口径，防止产出悬空 `$ref`。

### 2.3 响应信封：字段缺失 + 未具名

原版 springdoc 把 `KuboardResponse<T>` 反射成**具名** schema（`KuboardResponseString`、
`KuboardResponseMapStringObject`、`KuboardResponseKuboardPageKuboardUser`…，共 82 个），
响应体只放 `$ref`。复刻此前把信封内联、且只写 4 个字段（`pkg/response` 实际有 6 个）。

| 项 | 原版 | 复刻（本轮后） |
|---|---|---|
| 信封 schema 数 | 82 | **82（归一品牌后 82/82 一一对应）** |
| 信封字段 | message / exception / code / data / timestamp / warnings | 同上 |
| required | [code, data, message, timestamp] | 同上 |
| data 形态 | `Object`→`{}`、`Map<String,Object>`→`{additionalProperties:{}}`、DTO→`$ref` | 同上 |

命名规则：`Map<String, Object>` ⇒ `MapStringObject`、`List<X>` ⇒ `ListX`、
`KuboardResponse<?>` ⇒ 裸 `KubuddyResponse`（品牌随仓改）。

### 2.4 分页与路径

* `KuboardPage<T>` / `KuboardContinuePage<T>` 生成具名 schema（`list/pageNum/pageSize/total`，
  续页为 `list/continueToken/limit`，required 与原版同）⇒ 补上原版独有的 10 个分页 schema。
* 路径收录从「只收 `/api/`」改为按原版补齐：`/k8s-api/{clusterId}/**`、`/k8s-download`、
  `/k8s-upload`、`/k8s-proxy/.../proxy-discover/{port}`、`/k8s-ws/*`、`/mcp-subscriptions/{id}`。
  SPA 兜底 `/*path` 与 `*path` 通配转发仍排除（会让 OpenAPI 非法，2026-12-10 首轮踩过 UI 0 个接口块）。
  Hertz 的 `*path` 段转成 `**`（原版同形）。

## 3. 线上实测（部署后）

```
/v3/api-docs                   200 197565
/swagger-ui/index.html         200 733
/v3/api-docs/swagger-config    200 924

复刻: paths=138 schemas=261 信封=82 悬空=$ref 0
原版: paths=138 schemas=284 信封=82 悬空=$ref 0
paths 仅原版: []    paths 仅复刻: []
```

UI（playwright 实测）：14 个分组、Schemas 区 261 个模型逐条渲染，展开
`AdminResetMfaRequest` 得到 `issueRecoveryCodes: boolean`、`reason: string`（与 thrift 定义一致），
页面无 `Could not resolve reference` / `Semantic error`，无 console 错误。

## 4. 测试与变异

新增 `biz/service/swagger_thrift_test.go`（5 例）+ 强化 `swagger_test.go` 信封断言。10 组变异全部被抓住：

| 变异 | 被哪条断言抓住 |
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

`biz/service` 全量通过；`test` 包 5 个 e2e 失败为**既有环境问题**（MySQL/PG 不可达），
在基线 HEAD `a48aded` 的独立 worktree 上同样失败，与本次改动无关。

## 5. 剩余差距（38 个 schema，已分类）

归一品牌后原版独有 38 个，按「我们接口是否真的返回该 DTO」分两类：

**A. 元数据类型里出现过（13 个）—— IDL 未覆盖，可补**

`BackchannelLogoutResult`、`OidcLogoutResult`、`UploadResult`、`StartNodeShellResult`、
`NodeShellListItem`、`K8sCapabilityResponse`、`HelmChartInfo`、`HelmChartRepo`、
`HelmChartSummary`、`HelmChartVersion`，以及 3 个 Spring 流式类型
（`SseEmitter`、`ResponseBodyEmitter`、`StreamingResponseBody`，原版 springdoc 反射所致，非 DTO）。

**B. 元数据里没有（25 个）—— 复刻接口不返回，不该照抄**

`Config*`（14 个：ConfigAudit/ConfigAuditRule*/ConfigAuthToken/ConfigBackup/ConfigCache*/
ConfigClusterSync*/ConfigLogLevel/ConfigLogin/ConfigMcp/ConfigNodePools）、`HelmChartDependency`、
`HelmChartMaintainer`、`K8sCapabilityEntry`、`NodePoolGroup/Rule`、`PrometheusConfig`、
`PrometheusDiscoveryConfig`、`PerClusterDiscovery`、`PodExecConfig`、`KuboardClusterConfigUpdate`、
`KuboardStatusString`。

补 A 类**不能手写 thrift**：`idl/*.thrift` 由 `tools/gen_thrift_idl.py` 从反编译 Java 生成
（文件头 `DO NOT EDIT`），手写会被下次生成覆盖。正确路径是让生成器解析到这些类
（检查反编译源码是否被收录），或给生成器补数据源。

另一个次要差异：原版 DTO 字段带校验约束（如 `cluster string ≥ 1 characters`，来自 `@NotBlank`），
我们的 thrift 字段只有 `required` 没有 `notEmpty`，因此不输出 `minLength` —— 不编造。

## 6. 提交

* `kubuddy-service`：`988c352`（`feat(service): Swagger 接上 DTO 模型`）
