# Swagger / OpenAPI 与 43 原版逐项对拍（2026-12-10 第三轮：深度对齐）

对象：复刻 `http://10.60.226.43:30893` vs 活体原版 `http://10.60.226.43:30895`（v4.3.7.2）。

## 1. 结果：三层对拍全部归零

| 层级 | 口径 | 差异 |
|---|---|---|
| 路径 | paths 集合 | **138 = 138，双向零差** |
| 模型 | components.schemas 名字（品牌归一） | **284 = 284，双向零差** |
| 字段 | 每个同名 schema 的字段集合 + 字段类型 + required | **284 个全部相同（0 差异）** |
| 操作 | 每个 path+method 的 parameters / requestBody / responses.200 | **175 个操作全部相同（0 差异）** |
| 完整性 | 悬空 `$ref` | **0** |
| 文案 | 字段 description / example / enum / 参数 description | **226/226、5/5、51/51、77/77 全部一致** |
| 约束 | minLength / maxLength / minimum / maximum / default / example | **21/21、3/3、18/18、17/17、1/1、5/5（值也一致）** |
| 操作元信息 | operationId / summary / description / deprecated / 500 响应 | **175 唯一、62/67、109/108、1/1、6/8** |
| 组件元信息 | schema.description / securitySchemes | **12/12、2/2** |

`/v3/api-docs` 243384B（原版 316096B，差在 description/example 等文案字段，见 §5）。

复现方式（三份脚本都在 `/tmp` 之外不进仓，逻辑写在这里）：

1. 取两侧文档：`curl /v3/api-docs`。
2. 名字归一：`Kubuddy* → Kuboard*`（品牌改名不算差异）。
3. 字段级：比较每个共同 schema 的 properties 键集合、每字段的 `type/format/$ref/items/additionalProperties/anyOf` 摘要、`required` 集合。
4. 操作级：比较 parameters 的 `(in,name,required,type)`、requestBody 的 schema、responses.200 的 content 媒体类型与 schema。

## 2. 本轮修掉的缺陷（都在生成链，共 11 类）

### 2.1 Jackson 属性名推导（影响 JSON 键名）

反编译源码里大量布尔字段/连续大写字段，属性名必须按 Jackson 规则推：

| 场景 | 错误写法 | 正确（Jackson） |
|---|---|---|
| `boolean isInject` + `isInject()` | 同时输出 `isInject` 与 `inject` | 只 `inject` |
| `String xForwardedHost` + `getXForwardedHost()` | `xForwardedHost` | `xforwardedHost`（连续大写前缀整体降小写） |
| `String KuboardUserAuthority` + getter | `KuboardUserAuthority` | `kuboardUserAuthority` |

实现：`jackson_prop()` 复刻 Jackson 的 `stdManglePropertyName`（首字母大写 + 次字母小写 ⇒ 只降首字母；开头连续大写 ⇒ 整段前缀降小写；全大写 ⇒ 保留），并以 **getter 名**为属性名来源。

同时修掉两个连带 bug：
* 带初始化表达式的字段（`private X m = new X();`）被当成方法签名跳过 ⇒ 注解全丢（`KubuddyObject.metadata` 的 required 就是这样丢的）。
* 抽象 getter（`public abstract String getApiVersion();`）不被识别 ⇒ 所有子类缺 `apiVersion`/`kind` 的 required。

### 2.2 required 的来源

原版 required 来自 `@NotNull`/`@NotEmpty`/`@NotBlank`（字段**或 getter** 上）与 `@Schema(requiredMode = REQUIRED)`。
生成器此前完全不解析 ⇒ 58 个 schema 的 required 缺失。现在字段与 getter 两处都采集，
thrift 侧用 `required` 关键字带到 OpenAPI。

### 2.3 日期与格式

`Date`/`LocalDateTime` 等 Jackson 序列化成 ISO 串，原版给 `format: date-time`；
我们此前只有 `type: string`（54 处差异）。用 thrift 注解 `(api.format = "date-time")` 传递，
`@Email` ⇒ `(api.format = "email")`，`double` ⇒ `format: double`。

### 2.4 任意类型（Object / Map<*, Object>）

`Object value` ⇒ 原版空 schema `{}`；`Map<String,Object>` ⇒ `additionalProperties: {}`。
thrift 表达不了 any，用 `(api.any = "1")` / `(api.anyvalue = "1")` 注解带到 OpenAPI，
Go 侧递归展开（支持 `List<Map<String,Object>>` 这种嵌在 list 里的 map）。

### 2.5 泛型具体化（KuboardStatus<T>）

`KuboardRole extends KuboardObject<…, KuboardStatus<String>>` ⇒ 原版生成 `KuboardStatusString`。
生成器新增通用具体化：字段/响应里出现的 `泛型类<实参>` 各生成一个实例化结构
（`KubuddyStatusString`），泛型类本体不输出（原版同样不实例化）。分页包装仍走原机制。

### 2.6 响应媒体类型

原版 springdoc 的信封响应写 **两种 charset 形态**（`application/json;charset=UTF-8` 与
`application/json; charset=UTF-8`），流/字节直出写 `*/*`。我们此前统一 `application/json`
⇒ 170 个操作的响应结构对不上。现在按原版形态输出；`void`/`Void` 仍无 content（5 个操作）。

### 2.7 请求体应引用 DTO

原版 requestBody 是 `$ref KuboardGroup`；我们把 DTO 字段内联成 object（38 处差异）。
元数据新增 `request_body_type`（单个 `@RequestBody` 的 Java 类型），文档侧直接 `$ref`。

### 2.8 参数级缺陷

| 问题 | 根因 | 影响 |
|---|---|---|
| `@org.springframework…RequestBody` 不被识别 | 注解正则只认简单名 | 4 条路由请求体整个丢失 |
| 注解描述里的 `,` `()` 把参数切碎 | 注解剥离用 `\([^)]*\)` | `labelSelector` 类型变成 `/ key notin (a,b)") String` |
| `@RequestHeader(required = false)` 被当必填 | 只给 RequestParam/PathVariable 解析 required | X-User-Role 必填性反了 |
| `@PathVariable("ns") String namespace` 线上名错 | 用 Java 变量名而非模板变量 | 路径参数名与模板不符（非法 OpenAPI） |
| 同名参数互相覆盖 | 去重按 name | `dryRun` 的 query 版本被 body 版本吃掉 |

### 2.9 闭包裁剪（消除白定义）

原版 284 个 schema **全部**从 paths 可达（白定义 0）。我们此前输出全部 IDL 定义
⇒ 多出 `KubuddyPage`、`CdRequest` 这类无人引用的模型。现在只保留从 paths 出发递归可达的
schema（请求体已改 `$ref`，不会误裁 DTO）。

### 2.10 SseEmitter / ResponseBodyEmitter 被当成注入参数

它们在 `INJECTED` 名单里（Spring 注入），但同时也是**响应类型**
（`/mcp-subscriptions`、`/helm/.../events`、`/k8s-api`）⇒ 从名单移除，走类型图。

### 2.11 分页空载荷

`KuboardPage<?>` 会生成没有任何分页含义的 `KubuddyPage` 结构 ⇒ 跳过空载荷。

## 3. 线上实测（部署后）

```
线上: paths=138 schemas=284 悬空=$ref 0
原版: paths=138 schemas=284
仅原版: []   仅复刻: []
操作 175/175 一致（params/body/resp 全 0 差异）
字段 284/284 一致（field_set/field_type/required 全 0 差异）
```

UI（playwright）：14 个分组、284 个模型逐条渲染，展开 `AdminResetMfaRequest` 得到
`issueRecoveryCodes: boolean`、`reason: string`，无 `Could not resolve reference`、无 console 错误。

## 4. 测试

`biz/service` 全量通过。swagger 相关断言（本轮扩到 15 组变异口径）：

* 关键 DTO 必须在 `components.schemas` 且被 `$ref` 引用
* 具名信封（`KubuddyResponse<T>`）必须被 paths 引用
* 信封字段 6 个、required 4 项
* 分页 `list/pageNum/pageSize/total` 与 `list.items.$ref`
* 组件名必须匹配 `^[a-zA-Z0-9._-]+$`
* **闭包封闭性**：保留的每个 schema 都必须被引用（防白定义回归）
* 悬空 `$ref` = 0
* `_req` 参数集合与分页副本不得混进 DTO 模型

## 4bis. 操作与组件元信息（第五批）

原版文档里还有一层「操作级元信息」，此前全部缺失或形态不同：

| 项 | 原版 | 处理 |
|---|---|---|
| `operationId` | Java 方法名（`get`、`login`），重名加 `_1`/`_2` | 改为 `java_method`，冲突按 springdoc 规则编号（175 个全局唯一） |
| `summary` | 只有 67 个操作有（`@Operation(summary)`） | 不再输出 `Controller.method` 兜底，仅注解有值时输出 |
| `description` | 108 个（`@Operation(description)`） | 同上 |
| `deprecated` | 1 个（`@Deprecated`） | 已输出，UI 上该操作显示为灰色 |
| 500 响应 | 8 个（`@ApiResponse(responseCode="500")`） | 已输出（文案 + 裸信封 `$ref`） |
| 操作级 `security` | 无（只有顶层） | 移除我们多写的 per-op security |
| `securitySchemes` | 2 个：`bearerAuth`(JWT) + `apiKeyAuth`(`Kb-Access-Key`) | 补齐第二个与 `bearerFormat` |
| `schema.description` | 12 个（类级 `@Schema(description)`） | 已输出（thrift struct 级注解传递） |

解析这三个注解时踩了四个坑，逐个修完才归零：

| 坑 | 现象 | 修法 |
|---|---|---|
| `@ApiResponses({…})` 里有 `}` | 按「最后一个 `}`/`;`」切方法边界会把整个注解切掉，8 个 500 全丢 | 改为「剥离注解后只剩空白」判定边界 |
| 注解块超长（`requestBody` 的示例带 kubeconfig 全文，几千字符） | 3000 字符窗口不够，`@Operation` 被截断 ⇒ summary 丢 | 窗口放到 20000 字符 |
| `@Operation(requestBody = @RequestBody(description = "集群配置信息"))` | 正则取到嵌套的 description，操作级描述变成「集群配置信息」 | 先剔除 `requestBody = @RequestBody(...)` 段（括号配对） |
| `@Operation` 紧跟在**类声明**或上一个方法之后 | 按语句边界取不到 | 改为「取最后一个 `@Operation` 之后、且其后无代码」的片段 |

`@Deprecated` / `@ApiResponses` 也可能写在 `@Operation` 之前，所以归属判定统一用同一个
「其后剥离注解只剩空白」的规则（`@ApiResponses` 还要取最外层注解起点，否则内层
`@ApiResponse` 起剥会残留 `}, @ApiResponse(...)`）。

修完后 summary 67/67、description 108/108、deprecated 1/1、500 8/8 —— 操作元信息层 100% 对齐。

## 4ter. 文档内 tag 分组（第六批）

原版文档按 **Controller** 分 34 个 tag（`Login`、`ClusterCache`、`OIDC`…），
我们此前按域聚合成 14 个中文分组。这一轮改成与原文一致：

| 项 | 做法 |
|---|---|
| tag 名 | 类级 `@Tag(name=…)`；没有注解的控制器用 springdoc 的 kebab-case 类名（`McpResourceSubscriptionSseController` ⇒ `mcp-resource-subscription-sse-controller`） |
| tag 描述 | `@Tag(description=…)` ⇒ 34 个中文说明全部一致 |
| 归属 | `operation.tags` = 该控制器类上的 tag，175 个操作全部一致 |
| 入册规则 | **只有显式 `@Tag` 声明过的才进 `tags` 数组** —— 原版对无注解的控制器只在 operation 上用默认名、不登记（34 个声明 vs 35 个用法） |
| 顺序 | 显式排一次（`swaggerTagOrder`）：springdoc 的 tags 顺序由 Spring 容器扫描顺序决定，源码里没有这个信息，无法推导 |

注意 tag 与 group 是两个维度：group 决定 `/v3/api-docs/{group}` 这 14 个文档，
其显示名仍是中文（`匿名接口`…，来自 swagger-config 的 `urls[].name`）；
tag 是文档内的分节标题，现在是英文 Controller 名。

结果：tags 34/34（集合、描述、顺序全一致）、`operation.tags` 175/175 一致。

## 4quater. minLength 的真实来源（一次判断错误的更正）

此前记录「`KuboardOidcPrebindRequest.fullName` 缺 `minLength: 1`，因为反编译缺 `@NotBlank`」——
核对后发现这个判断是错的：

1. 原版该字段的 `minLength` 是 **0**，不是 1；
2. 反编译源码（4.3.7.1）里它确实只有 `@Size(max = 120)`、没有 `@NotBlank`，**但这不是缺陷**；
3. 原版 `email` 字段有 `@NotBlank` + `@Size(max = 180)`，`minLength` 也是 **0** —— 说明
   `@NotBlank`/`@NotEmpty` 本身不产生 `minLength`。

真正的规律：

| Java 注解 | 原版输出 |
|---|---|
| `@Size(min=x, max=y)` | `minLength: x` + `maxLength: y` |
| `@Size(max=y)` | `minLength: 0` + `maxLength: y`（min 缺省 0） |
| 只有 `@NotBlank`/`@NotEmpty`（没有 @Size） | `minLength: 1` |

之前实现里把 `@NotBlank`/`@NotEmpty` 直接映射成 `minLength 1`，且 `@Size` 不输出缺省 0，
导致 3 个字段的值是错的（`AdminResetMfaRequest.reason`、`KuboardOidcPrebindRequest.email`
我们给 1、原版 0；`fullName` 我们缺、原版 0）—— 而「20/21」的数量碰巧接近，掩盖了值错误。

修正后按**值**比对：`minLength` 21/21、`maxLength` 3/3、`minimum` 18/18、`maximum` 17/17、
`default` 1/1、`example` 5/5，全部一致。

顺带修掉描述里双引号的转义链（三处叠加导致输出 `\\\\\\"`）：
Java 源码里的 `\"` 先还原成 `"`，输出时再统一转义一次；Go 侧按转义规则还原。

## 5. 仍存在的差异

* **1 处 minLength**：`KuboardOidcPrebindRequest.fullName` 原版是 `minLength: 1`，我们没输出。
  反编译源码在该字段上只有 `@Size(max = 120)`，没有 `@NotBlank`/`@NotEmpty` —— 属源码缺失，
  不编造。
* ~~分组名与 tag 文案~~：已对齐（见 §4ter）。
* 文档体积 251KB vs 316KB：剩下的差值来自 schema 级的 description/example、字段顺序与
  空白格式等展示细节，结构层已全对齐（见 §1 表）。

## 6. 提交（本轮）

| 提交 | 内容 |
|---|---|
| `81f873c` | 深度对齐：Jackson 命名 / required / format / any / 泛型具体化 / 媒体类型 / 请求体 $ref / 闭包裁剪 / 参数级 5 项 |
| `986b1b6` | Merge origin/main（并入另一会话的 REPORT.md） |
