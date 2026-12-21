# kubuddy Go SDK（`sdk/`）

给其他 Go 服务（平台侧）对接 kubuddy-service 的客户端 SDK。三个子包对应三个对接面，
另有 19095 运维查询面（审计事件 / 探针 / 指标）：

| 包 | 对接面 | 入口 | 鉴权 |
| --- | --- | --- | --- |
| `sdk` | REST 主端口（9090）`/api/**`、`/k8s-api/**` | `sdk.NewClient(...)` | `<AK>.<SK>` 只读（需服务端 `AUTH_ACCEPT_ACCESS_KEY=1`）或人类 JWT |
| `sdk/mcp` | MCP `POST /mcp`（同 9090） | `mcp.NewClient(...)` | 只认 `<AK>.<SK>`（JWT 一律 401） |
| `sdk/rpc` | Kitex 只读 RPC（9091，NNS 发现名 `kubuddy-rpc`） | `rpc.NewClient(...)` | RPC metadata `x-kubuddy-access-key` = `<AK>.<SK>` |
| `sdk`（Ops） | 19095 `/audit/events` `/healthz` `/readyz` `/metrics` | `WithOpsBaseURL` | 审计同 Bearer；探针 / 指标匿名 |

已封装：集群列表 / 详情、集群缓存对象列表与缓存资源配置、变更计划列表 / 详情 / 审批 /
拒绝 / 回滚 / 删除、审计事件游标翻页（`IterAuditEvents`）、探针与指标、MCP 工具调用、
RPC 五个只读方法；其余 185 条路由可用 `Do` / `DoOps` 直调。

## 安装

```bash
go get github.com/yi-nology/kubuddy-service/sdk@<version>
```

SDK 与主模块同仓同版本发布，消费方 Go 版本需 ≥ 主模块 `go.mod` 的 go 指令（当前 1.27.4）。
只 import `sdk` 与 `sdk/mcp` 时使用标准库、不引入第三方依赖（消费方 `go mod tidy` 只会多一条
对主模块的 require）；`sdk/rpc` 需要 Kitex / NNS 依赖。

## REST 快速开始

```go
cli, err := sdk.NewClient(
    sdk.WithBaseURL("http://kubuddy.kuboard.svc:9090"),
    sdk.WithAccessKey(os.Getenv("KUBUDDY_AK"), os.Getenv("KUBUDDY_SK")),
    sdk.WithOpsBaseURL("http://kubuddy.kuboard.svc:19095"),
)
if err != nil {
    return err
}
ctx := sdk.WithRequestID(ctx, "req-123") // 可选：请求带 Kb-Request-Id，服务端原样回显

page, err := cli.ListClusters(ctx, sdk.ClusterListQuery{
    PageNum: 1, PageSize: 50, HealthStatus: "ready",
})
cl, err := cli.GetCluster(ctx, uid)
objects, err := cli.ListCachedObjects(ctx, sdk.ClusterCacheQuery{
    APIGroup: "apps", Resource: "deployments", Namespaced: true,
    ClusterID: uid, PageNum: 1, PageSize: 50,
})
resources, err := cli.ListCachedResources(ctx)
```

### 鉴权口径

- `WithAccessKey(ak, sk)` → `Authorization: Bearer <AK>.<SK>`。服务端需显式开启
  `AUTH_ACCEPT_ACCESS_KEY=1`（默认关闭以保住 819 例黄金对拍契约），且**只放行 GET/HEAD**
  与 `/api/**`（登录域除外）、`/k8s-api/**`；机器凭据不获得额外权限（RBAC 照常生效）。
- `WithToken(jwt)` → 人类会话 JWT；与 `WithAccessKey` **互斥**（NewClient 直接报错）。
- 都不设时可调匿名端点（如 `/api/anonymous.kuboard.cn/v4/branding`）。

### 错误模型

HTTP 非 2xx 或信封 `code != 200` 返回 `*sdk.APIError`；HTTP 200 但 `success=false`（变更计划）
返回 `*sdk.OperationError`。`*APIError.Unwrap` 映射哨兵错误，可直接 `errors.Is` 分类：

```go
var apiErr *sdk.APIError
if errors.As(err, &apiErr) {
    log.Printf("http=%d code=%d msg=%s requestID=%s",
        apiErr.StatusCode, apiErr.Code, apiErr.Message, apiErr.RequestID)
}
switch {
case errors.Is(err, sdk.ErrUnauthorized): // 401
case errors.Is(err, sdk.ErrForbidden):    // 403
case errors.Is(err, sdk.ErrNotFound):     // 404
case errors.Is(err, sdk.ErrBadRequest):   // 400 / 422
case errors.Is(err, sdk.ErrRateLimited):  // 429
case errors.Is(err, sdk.ErrServer):       // 5xx
case errors.Is(err, sdk.ErrOperationFailed): // 200 + success=false
}
```

错误信息提取兼容：KuboardResponse 信封、RFC 7807 ProblemDetail（`detail` / `title`）、
变更计划 `{error, reason}`、JSON-RPC `error.message`、纯文本。`APIError.RawBody` 保留原始响应体
（排障用，可能含敏感信息，勿直接写日志）。

### 重试

默认只对 **GET / HEAD / OPTIONS** 重试 2 次（指数退避基数 200ms，上限 5s；覆盖网络错误、
429、500/502/503/504，支持 `Retry-After` 秒数）。**POST / PUT / PATCH / DELETE 永不自动重试**。
调整：`sdk.WithRetry(maxRetries, baseDelay)`（`baseDelay=0` 表示不等待）。

## 变更计划（REST）

```go
plans, err := cli.ListChangePlans(ctx, sdk.ChangePlanQuery{
    Status: sdk.ChangePlanStatusPending, PageNum: 1, PageSize: 20,
})
plan, err := cli.GetChangePlan(ctx, planID)         // 详情比列表多 approvalToken
op, err := cli.ApproveChangePlan(ctx, planID, stepIDs...) // stepIDs 为空 = 全量审批
_, err = cli.RejectChangePlan(ctx, planID, "too risky")
_, err = cli.RollbackChangePlan(ctx, planID)
_, err = cli.DeleteChangePlan(ctx, planID)
```

- 变更计划端点**不走 KuboardResponse 信封**（列表 `{list,...}`、详情/审批 `{success:true,plan}`、
  失败 `{success:false,message}`、未认证 401 `{error,reason}`）——SDK 按端点正确解码。
- 审批 / 拒绝 / 回滚 / 删除在 REST 面需要**人类 JWT**（`WithToken`）；机器身份请走下面
  MCP 的变更计划工具流（`create_plan → append_step_to_plan → finalize_plan → 用户审批 → apply_plan`）。

## 审计事件与探针（19095 端口）

```go
page, err := cli.ListAuditEvents(ctx, sdk.AuditQuery{
    StartTime: "2026-12-01T00:00:00Z", EndTime: "2026-12-02T00:00:00Z",
    ClusterID: uid, Limit: 500,
})
err = cli.IterAuditEvents(ctx, q, func(ev sdk.AuditEvent) error {
    return sink.Upsert(ev.EventID, ev) // eventId 跨月唯一，按它幂等入库
})
h, err := cli.Health(ctx)  // GET /healthz（静态存活）
r, err := cli.Ready(ctx)   // GET /readyz；依赖不可用返回 *APIError(503)，RawBody 为 {status,checks}
m, err := cli.Metrics(ctx) // GET /metrics（Prometheus 文本）
```

`StartTime` 必填（RFC3339 / RFC3339Nano / `2006-01-02`）。翻页期间 `StartTime` / `EndTime` /
过滤条件必须保持不变，`IterAuditEvents` 只更新 `Cursor`，并对「游标不前进」做防死循环保护。

## MCP 客户端（`sdk/mcp`）

```go
mcpCli, err := mcp.NewClient(
    mcp.WithBaseURL("http://kubuddy.kuboard.svc:9090"),
    mcp.WithAccessKey(ak, sk),
    mcp.WithClientInfo("my-service", "1.2.3"), // 写入变更计划 client_name 与审计
    mcp.WithTimeout(2*time.Minute),            // 阻塞型工具（等待审批等）放大超时
)
tools, err := mcpCli.ListTools(ctx)
res, err := mcpCli.CallTool(ctx, "list_clusters", map[string]any{})
if err != nil {
    // 协议 / 传输错误：*mcp.RPCError（JSON-RPC error）或 *mcp.HTTPError（401/400/404）
    return err
}
if res.IsError {
    // 工具级错误（审批门拦截 / 未知工具等）：正文在 res.Text()
    return errors.New(res.Text())
}
fmt.Println(res.Text())
```

- 首次调用自动完成 `initialize`（JSON 响应 + `Mcp-Session-Id` 头）与 `notifications/initialized`；
  其余方法走 SSE 帧响应（`data:<json>`）。
- 会话在服务端进程内存储：服务重启 / 会话过期时返回 `404 Session not found`，客户端自动
  `ResetSession` 重建会话并重试一次；也可显式 `ResetSession()` / `SessionID()`。
- 鉴权只认 `<AK>.<SK>`（JWT 一律 401）。`tools/list` 是逐用户裁剪后的可见子集；全量 41 个工具
  的机器可读清单见仓库 `docs/mcp-tools.json`。
- 写工具受审批门约束：`apply_plan` 需要用户审批后下发的 `approvalToken`。

## RPC 客户端（`sdk/rpc`，Kitex + NNS）

```go
rpcCli, err := rpc.NewClient(
    rpc.WithNNS(nnsClient),
    rpc.WithAccessKey(ak, sk),
)
resp, err := rpcCli.ListClusters(ctx, &rpc.ListClustersReq{
    PageNum: ptr(int64(1)), PageSize: ptr(int64(20)),
})
```

- 只读 5 方法：`ListClusters` / `GetCluster` / `ListK8sObjects` / `ListChangePlans` / `GetChangePlan`。
- 发现名 `kubuddy-rpc`（与 HTTP 服务名 `kubuddy-service` 分名注册），端口随实例元数据下发；
  `WithFallbackAddr("127.0.0.1:9091")` 仅本地 / port-forward / 联调。
- 视图对象带 `PayloadJson`（REST 原文），可字段消费或自行解全量。
- 生成的请求 / 响应类型以别名 re-export（`rpc.ListClustersReq` 等），无需直接引 `kitex_gen`。
- 业务错误走 Kitex 类型化 biz-status（eKit 桥），调用方可 `errors.As` 到 eKit BizError。

## 任意路由（`Do` / `DoOps`）

未做类型封装的路由可直接调用（返回原始 `*sdk.Response`，非 2xx 仍返回 `*sdk.APIError`）：

```go
resp, err := cli.Do(ctx, http.MethodGet, "/api/k8s.kuboard.cn/v4/list-nodes", query, nil)
if err != nil {
    return err
}
var raw map[string]any
_ = json.Unmarshal(resp.Body, &raw)

var out sdk.Page[sdk.Cluster]
if err := sdk.DecodeEnvelope(resp.Body, &out); err != nil { // 信封 code != 200 -> *APIError
    return err
}
```

`body` 支持 `nil` / `[]byte` / `string` / `io.Reader` / 可 JSON 序列化的值（非上述类型按 JSON 发送并带
`Content-Type: application/json`）。路径段自行 `url.PathEscape`。

## 边界与注意事项

- 三个端口：9090（REST + MCP）、9091（Kitex RPC）、19095（审计 / 探针 / 指标）。
- 主端口路径集合是 819 例黄金对拍契约面，SDK 只消费不改动；新增能力只落 19095 或 SDK 侧。
- 信封遵循 Jackson `NON_NULL`（null 字段不出现）；SDK 结构体建模常用字段，未覆盖字段用 `Do` 取原文。
- 列表接口用 offset 分页且有唯一 tiebreaker；需要严格增量不重不漏时按 README `10 的水位协议。
- `APIError.RawBody` 与变更计划 `beforeObj/afterObj` 可能含集群对象原文，注意脱敏后再落日志。

## 开发与测试

```bash
go test ./sdk/... -count=1
```

测试全部基于 `httptest` 假服务端，断言请求方法 / 路径 / 查询参数 / 鉴权头 / 请求体与响应解析
（含 SSE 帧、会话重建、错误形态、只读重试）。
