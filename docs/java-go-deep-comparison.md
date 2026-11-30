# Kuboard v4：原版 Java vs Go 复刻 深度对比

> 基线：原版 `kuboard-v4-source/server`（反编译还原，652 个 Java 文件，v4.3.3.0）
> 复刻 `kuboard-go`（136 个 .go 文件）+ `kuboard-web`（Vue3 复刻前端）
> 结论性质：**行为级对齐移植**（byte-for-byte 兼容驱动），不是"惯用 Go 重写"。
> 差分验收：168 API 差分 / 819 SPA 黄金矩阵 / 真实集群 52 项 / 66 页 DOM 对打。

---

## 1. 一句话总览

| 维度 | 原版 Java | Go 复刻 |
|---|---|---|
| 框架 | Spring Boot 3.5.13（Servlet MVC）+ Spring Security 6.5.9 + MyBatis-Plus 3.5.16 | cloudwego/hz + Hertz + GORM（自研契约闸中间件） |
| 规模 | 652 文件 / 26 包 | 136 文件 / biz(service 50 文件 ~27.7k 行) + pkg 14 包 |
| K8s 客户端 | **无 K8s 客户端库**，手写 JDK HttpClient（REST + JDK WebSocket） | 同思路：裸 net/http + 指纹缓存；Helm 例外用 Helm SDK + client-go（经自身 /k8s-api 代理） |
| 生成方式 | 手写 | **代码生成管线**：extract_api.py → thrift IDL → hz new → patch_handlers.py → service.Invoke 派发 |
| 兼容策略 | — | 819 例黄金矩阵钉死框架层行为（头形态/Allow 序/白标错误体） |
| 部署形态 | 单机 jar / Docker（支持 Redis 多实例） | 单实例二进制（多实例机制未移植） |

---

## 2. 架构概念映射

| Java 原版 | Go 复刻 | 差异说明 |
|---|---|---|
| `@RestController` + Spring MVC 路由 | `router/kubuddy/model`（hz 生成，168 条）+ `biz/handler`（胶水） | 胶水层统一改写为 `service.Invoke(ctx,c,"Ctrl.method",&req)`，可重生成 |
| Spring Security 过滤器链（两条 chain） | `pkg/middleware/contract.go`（966 行手工契约闸） | 按黄金实测**按表落**行为，不追机制（见 §7） |
| `KuboardResponse<T>` + Jackson NON_NULL | `pkg/response` 信封 + `*string` 表 null + `orderedmap` 保序 | 字段序/charset/chunked 形态全部按样本钉死 |
| `ProblemDetail`（RFC7807） | `pkg/problem` | 静态 404 / 参数缺失 / 类型转换失败分族 |
| Spring 白标错误页 JSON | `response.WhiteLabel` | HttpMessageNotReadableException / NPE 文案逐字复刻 |
| `@Cacheable`（Caffeine/Redis 双轨） | 进程内 map + Mutex/RWMutex | 无 Redis 模式 ⇒ 无多实例一致性 |
| `@Scheduled`（9 个任务） | ticker goroutine（5 类） | leader 门控未移植（单实例假设） |
| `SystemConfigLoader` 反射注入 Environment + `@RefreshScope` 热更新 | `pkg/sysconf` 直读 `kb_system_config` | 无热更新广播；`GetOrCreate` 保留"用户改过的值"语义 |
| logback `AuditLogDbAppender`（审计=日志事件写库） | **未移植写路径**（只有查询） | Go 无 logback 等价物，审计写入缺失 |
| MVC async（30min）+ `ResponseBodyEmitter` 承载 watch 流 | watch 未移植（改 15s 轮询） | 见 §4 增量同步 |
| jakarta WebSocket `@ServerEndpoint`（exec/log/portforward） | `node_shell.go` 等部分实现 | 终端类功能为近似实现 |
| Spring AI MCP server（`spring-ai-starter-mcp-server-webmvc`） | 自研 `/mcp` 端点（JSON-RPC + SSE 帧） | 33 工具 schema 逐字一致；9 个写工具 PlanOnly 不进 tools/list |

---

## 3. 认证与安全

| 项 | Java | Go | 差异 |
|---|---|---|---|
| JWT | Nimbus RS256，密钥存 `kb_system_config`(id=00000000100)，`KeyRotationService` 自愈弱密钥 | `pkg/auth` RS256，header 无 `typ` 对齐 Nimbus；`KeyManager` GetOrCreate 自举 + 热加载 | 等价；弱密钥自愈未移植 |
| claims | `iss=self, sub, jti, un, source, mfaVerified`，exp=会话+300s 缓冲 | 逐字对齐 | ✅ |
| 密码 | Base64 解码 + BCrypt；锁定策略来自 `ConfigLogin.passwordPolicy` | 同 + 失败一律 HTTP 500（复刻 `CustomSecurityException` 形态） | ✅ |
| MFA | RFC6238 全套 + 登录二段验证 + 恢复码/紧急码 | TOTP 原语齐全、enroll/解绑全有；**登录校验已接线**（login.go：TOTP±1窗口/紧急码/恢复码消费/refresh 降级，13/13 e2e） | ✅ |
| OIDC | 30+ 类：11 个 IdP 适配器（Keycloak/AzureAd/飞书…）、state 存储、静默续期、字段 AES 加密 | **整体未实现**（503 `oidc_not_configured` 形态） | ❌ 只保留"未配置"分支 |
| 用户源 | dao / webhook（外部 SPI jar `kuboard-webhook-v4.3.3.0.jar`）| dao 完整；webhook 未移植 | ⚠️ |
| API Key | `KuboardAccessKeyAuthenticationManager`（JWT 或 `Kb-Access-Key` 头双通道） | 两套实现并存：MCP 路径按 id+常量时间比较；普通路径按 secret 等值查询 | ⚠️ 双轨不一致 |
| RBAC | `KuboardAuthorizationManagerUrl` 全量接管 + `@Cacheable` 权限缓存 + 三条硬编码放行 | `pkg/authz` 三层 map + 同三条硬编码放行 + 进程内 authorityCache（含缓存盾语义） | ✅（含 `GetAuthorizedClusterIdNamespace` 的 TreeSet 折叠 quirk） |
| 权限缓存踢出 | 登录菜单/诊断/组角色变更时 evict | 同（登录不踢出，同原版） | ✅ |
| CSRF | 仅忽略登录/OIDC（匿名写闸） | 同形态复刻 | ✅（语义都薄，两边一致） |

## 4. 集群接入与同步（差异最大的子系统）

### 4.1 客户端构造

- **Java**：`ClusterClientFactory`（synchronized）→ `ClusterBuilderCache` 双层缓存 → 每集群一个 JDK `HttpClient`（HTTP_2，REST 全量同步走 **HTTP_1_1**）；token 导入用 `withUnsafeTrustMaterial()` 跳过 CA 校验，kubeconfig 走 mTLS；支持 `spec.proxyUrl`（含用户名密码代理）。
- **Go**：`BuildClient` 指纹缓存（id+host+importType+secret+skipHostname）；TLS 池 + mTLS 同构；**proxyUrl 未支持**；连接语义对齐（10s connect、无读超时、HTTP/1.1）——见 §9 案例。

### 4.2 全量同步

| 项 | Java | Go |
|---|---|---|
| 调度 | `SyncTaskScheduler` 每 5s 扫任务表 + 状态机派发（线程池可配置、queueCapacity=0、DiscardPolicy） | 20s ticker 全集群轮询：未成功每轮、成功后每 5 分钟 |
| 分页 | limit=500、continue token、≤200 页；410/504 → 重列 1 次 → **watch 重同步兜底** | 同分页参数；无 410 重列兜底、无 watch 兜底 |
| 写库 | 先删旧数据（批次标记）→ 100 行一批 REPLACE/ON CONFLICT；公平锁 + 死锁重试 3×300ms；RC 隔离 | upsert（先查后改+OnConflict）→ 拉完删未见；**无行级锁/死锁重试**（单 goroutine 串行） |
| 任务抢占 | `@Version` 乐观锁 CAS + 哨兵日期 `new Date(100000L)` | 建任务行时写同款哨兵时间；单 worker 无抢占需求 |
| 失败终态 | 删光缓存行（数据洞）+ import_status=failed | **刻意复刻**失败补删（cluster_sync.go:272-285） |

### 4.3 增量同步 —— 最大的语义差异

- **Java**：`?watch=true&timeoutSeconds=N&resourceVersion=V` **长连接**（源码里就是 `&&` 双 & 瑕疵，Go 未复刻此 URL 瑕疵——两者 URL 不同但语义等价）；池线程内无限 while + 30s 心跳线程 + 指数退避（5 次后 60s×2ⁿ 封顶 600s）；DELETED 写入 `kb_cluster_sync_data_deleted` 归档表（每日 3:15 cron 清 30 天 TTL）。
- **Go**：**watch → 15s 轮询 list + resourceVersion 比对**（`cluster_sync.go:585`）；`incremental_sync_status/cycle_count` 任务行字段同形；**不写归档表**（`kb_cluster_sync_data_deleted` 只读不写）；无退避；每 cluster/resource 常驻 goroutine、集群删除后不摘除（轻微泄漏）。

> 影响面：事件粒度（轮询拿不到中间态）、apiserver 负载（每 15s 全量 list watch 类资源）、延迟窗口 ≤15s。对 Kuboard 的大盘查询语义等价（查询侧只看终态）。

### 4.4 健康与熔断

- 两边同构：30s 健康检查（`/healthz`=="ok" ⇒ ready）、失败时间戳滑动窗口熔断（5min 窗 3 次 ⇒ open 5min，fast-fail 文案逐字含尾随空格 quirk）。
- 差异：Java 熔断开 → 广播其它实例 evict 客户端缓存（Redis 模式）；Go 单实例无此路径。

### 4.5 K8s 代理

- `/k8s-api/{clusterId}/**`：两边都做 RBAC + 字节流透传；Go 复刻了 GET 与写方法**鉴权时机不同**、group 为 null 时复刻 Java NPE 的 500（连文案都一致）。
- `/k8s-proxy` 集群内 UI 代理：HMAC TTL cookie、gzip 解压、HTML 重写（1MB 上限）、clusterName→ID 解析 quirk（同名 409）均对齐；Java 侧上游 2 次重试未移植。

## 5. MCP 子系统

| 项 | Java（Spring AI 1.1.0） | Go（自研） |
|---|---|---|
| 端点 | `/mcp` STREAMABLE 协议（框架托管） | `/mcp` 手写 JSON-RPC + SSE 帧（帧 id=会话 id；未知 method ⇒ 200 空体） |
| 工具 | `@Tool` + `@KuboardToolMeta` 反射扫描 → `MethodToolCallbackProvider` | gen_mcp_tools.py 生成 33 工具元数据 + `mcpHandlers` 注册表，33/33 有实现 |
| RBAC | `KuboardScopedToolCallbackProvider` 每调用 checkAuthority | 每工具 handler 内同款检查 |
| 变更计划 | `McpChangePlanService` 状态机 + `McpChangePlanRecoveryTask` 定时恢复卡死计划 | 状态机全量移植（CREATED→PENDING→APPROVED→APPLYING→APPLIED/PARTIAL/FAILED + REJECTED/ROLLED_BACK/SKIPPED）；**恢复任务未移植**；**rollback 只改状态不回滚资源**（change_plan.go:263） |
| 订阅 | `McpResourceSubscriptionManager` + `/mcp-subscriptions` SSE + Redis pub/sub | SSE 登记表存在但**无创建入口** ⇒ 恒 403/心跳 |
| 限流 | Caffeine/Redis | 进程内固定窗口 + prometheus 查询 ×5 权重（-32002 JSON-RPC 429） |

## 6. 数据层

| 项 | Java | Go |
|---|---|---|
| ORM | MyBatis-Plus（注解 SQL、无 XML、动态表名/乐观锁/分页拦截器链） | GORM（mysql/postgres 双驱动、JDBC→DSN 转换、parseTime=true） |
| 方言 | `ClusterSyncDataMapperAdapter`：MySQL REPLACE / PG ON CONFLICT / openGauss merge | 统一 GORM `OnConflict UpdateAll`（MySQL=ON DUPLICATE KEY / PG=ON CONFLICT）；openGauss 仅在诊断/配置层识别，**写库无 merge 方言** |
| 软删除 | `deleted TINYINT`（MyBatis-Plus @TableLogic 语义） | 自实现 GORM 子句契约（`pkg/db/softdelete.go`，漏两行会变真删除） |
| 乐观锁 | `@Version resource_version` 拦截器 | `authVersionedUpdate` 手写 WHERE+自增（auth.go:2420） |
| 事务 | 稀疏 `@Transactional`（import/delete/restart-sync 等）；同步批量写**故意不开事务**（RC+幂等+重试） | **全仓无显式事务**；多步写非原子 |
| 隔离 | BeanPostProcessor 强制 Hikari READ COMMITTED（防 RR next-key 死锁） | 未设置（依赖默认） |
| DDL | `DdlService` 同一套脚本幂等执行 | `pkg/ddl` go:embed **同一套脚本** + 多列 ALTER 拆分补丁；20 表 e2e 幂等验证 ✅ |
| 审计分表 | `kb_audit_event_YYYYMM` 每小时预建+滚动删 | 实体+查询有；**建表运维与写入未移植** |
| 雪花 ID | SnowFlake + Redis 槽位租约（多实例唯一） | 沿用表内 id 生成逻辑（导入 uid 12 位等）；多实例租约未移植 |

## 7. 行为级兼容工程（Go 侧独有、Java 侧不存在的"层"）

原版行为里大量**框架涌现行为**（Spring/Tomcat/Jackson 的副作用），复刻必须显式重建：

1. `pkg/middleware/contract.go`：方法闸（TRACE⇒400+Allow）、登录域方法矩阵、405 预检两套实测 Allow 序、TE/CL 交付形态、`Kb-Auth-Time` 签名时序（授权通过才写）。
2. `pkg/response`：成功体 `application/json;charset=UTF-8`+chunked vs 失败体无 charset；信封字段序=声明序。
3. `pkg/static` + `biz/service/spa.go`：SPA 正则 `/{path:[^\.]*}` 的规则表模拟（前缀族任意深度、根级单段无点、含点 404）。
4. Java 惯用法复刻：`JavaSplit` 丢尾空串、`HashSet.toString()` 顺序、Spring 异常文案族（`I/O error on GET…`）、MyBatis-Plus updateById 只写非 null、密码宽松 Base64 报错文案、NPE 文案。
5. 尾斜杠 404（`WithRedirectTrailingSlash(false)`）+ 自动 HEAD for GET。

这些是 819 黄金矩阵能保持 819/819 的根本。

## 8. 未移植 / 近似清单（按影响排序）

| 级别 | 项 | Go 现状 |
|---|---|---|
| ✅ 已补齐（2026-11-05） | OIDC 登录全链路（Generic IdP） | oidc_impl.go：login-start→PKCE→302→callback→token 交换→JWKS 验签(iss/aud/nonce/exp)→ensureUser→签 JWT→302 落地页；e2e 7/7（mock IdP） |
| ✅ 已补齐（2026-11-05） | 审计事件**写入** | `biz/service/audit_write.go`：中间件（挂 NewAuth 后）+ isPassed 规则门 + 脱敏（login/backup/cluster/密钥五类）+ zlib 落月表 + 每小时预建；e2e 实测与 orig 行逐字段一致（含 user_source 默认 dao、\<encrpyted\> typo、无 HTML 转义） |
| ❌ 功能缺失 | MCP 资源订阅推送 | 登记表无入口 |
| ❌ 功能缺失 | 多实例/Redis 模式（leader 租约、缓存广播、雪花槽位、SSE pub/sub） | 单实例假设（`impl.go:20` 注释明示） |
| ⚠️ 近似 | watch → 15s 轮询 | 语义等价（终态一致），事件粒度/延迟不同；归档表只读不写 |
| ✅ 已补齐（2026-11-05） | backup importSnapshot | 10 段全实现（backup_import.go：users/userGroups/groupRoles/keySecrets/clusters/helmRepos/licenses 七段按自然键 upsert；clusters 建行顺带 ApiSyncTaskManger 任务行对齐 createApiSyncTaskManagerRow）；e2e 9 段全过含 dryRun/update 分支 |
| ✅ 已补齐（2026-11-06） | 菜单按用户权限过滤 | menu.go：`menuAuthority`（kuboard/cluster/namespace 三映射，对齐 KuboardUserAuthorityCacheSupport 构建）+ `evaluate`（kuboard 分支含 audit-event get 特例）+ `evaluateK8sMenu`（kuboard 前缀匹配 / cluster·ns 任意命中）；`authorizeMenuItems` 递归过滤，无权限节点**整项移除**，无 auth 父节点子全隐藏 ⇒ 自隐藏；verb 缺省按 list |
| ⚠️ 近似 | webhook 用户源 / 外部认证 | 未移植 |
| ⚠️ 近似 | webhook 用户源 / 外部认证 | 未移植 |
| ⚠️ 近似 | 410 Gone 全量重列兜底 / 上游 2 次重试 / 指数退避 | 未移植 |
| ⚠️ 近似 | MCP 变更计划恢复任务 / rollback 真回滚 | 未移植 |
| ⚠️ 近似 | `mcpNodePods` 等输出简化 | mcp_tools_write.go:422 |
| ℹ️ 硬编码 | cachedResourceList 32 项、JVM 诊断字段（Go runtime 模拟）、dbPool pending=0 | 形态对齐、值近似 |
| ℹ️ 双轨 | API Key 认证两套实现（等值查询 vs 常量时间比较） | middleware/auth.go vs mcp.go |

反向（Java 有、Go 有意不复刻）：openGauss 支持、springdoc Swagger、i18n messages*.properties、spring-boot-admin、logback 分文件、micrometer 指标端点（9091）。

## 9. 实测行为差异案例（2026-11-04 深夜排障）

**症状**：真实集群 52 项回归 3 项红（cache-data-count、searchable-types、kube-system/configmaps）；mine 侧 configmaps/secrets 缓存计数 0、import_status=failed。

**根因**：`pkg/cluster/client.go` 写死 `http.Client{Timeout: 60s}`（总期限，含 body 读取）；而 Java 原版 JDK HttpClient **只有 10s connect 超时、无读超时**（`ClientBuilderUtils.CONNECT_TIMEOUT_SECONDS=10`）。慢隧道下拉大资源列表（pods/secrets/configmaps 均 >60s）⇒ Go 全量同步必超时 ⇒ 按"失败终态=数据洞"契约删光缓存行 ⇒ 计数归 0 + 熔断开（连坐后续资源 fast-fail）。

**修复**：对齐 Java 语义——`Timeout: 0`（无总期限）+ `net.Dialer{Timeout: 10s}` + `ForceAttemptHTTP2: false`（对齐强制 HTTP/1.1）。附带修掉 proxy 长流（>60s 的 exec/log 转发）会被掐断的隐患。修复后首轮全量同步 0 失败。

> 教训：这类差异单测发现不了，只有"同一请求打两边"的差分台能抓到——这正是本项目方法论的核心。

**案例 2（同晚）：成功登录不重置 lock 计数 ⇒ 自己锁自己**
- 现象：探针每 30s 用**正确密码**登录 mine 侧，第 5 次起 500 "User account is locked"；orig 侧同频率登录计数始终 0/0。
- 根因：Java 两段式——`loadUserByUsername` 每次加载用户**无条件** try+1、窗口内 lock+1（成功登录也算"一次尝试"）；但 `LoginService.java:202-207` 成功签发后把 `password_try_count/password_lock_count` **两组都归零**。Go 复刻了前者（`recordLoginAttempt`），成功路径却只归零 try 组 ⇒ 窗口内连续成功登录 maxRetryCount(5) 次后锁死。
- 修复：login.go 成功 Updates 补 `password_lock_count=0, password_lock_time=now`。验证：6 连登全 200、计数保持 0/0。
- 这类 bug 的隐蔽性：错误密码锁定路径是通的（diff 探针绿），只有**高频成功登录**才触发——真实多用户场景迟早爆。

**案例 3（同晚）：login 空 body 的 400/500 分界**
- 原版：`@RequestBody`(required=true) 的端点收到**空 body** ⇒ JSON 反序列化即抛 `Required request body is missing`（HttpMessageNotReadableException）⇒ **白标 500**；只有 body 能解析但 `@NotEmpty` 失败才是 400 ProblemDetail。
- 复刻：hz 对全可选字段结构体 bind 零值"成功" ⇒ 空 body 一路走进 service 的字段空判 ⇒ 错回 400。
- 修复：`login()` 入口显式分流 `len(c.Request.Body())==0 ⇒ white500`（放在可再生的 service 层，躲开 hz 重新生成）。修后 819 矩阵 819/819。

**案例 4（同晚）：Allow 头顺序是原版的运行期伪影**
- 现象：819 矩阵 4 例 OPTIONS/405 的 `Allow` 顺序不一致。
- 实证：对比原版自己 11-03 与 11-05 两份黄金样本——**原版容器重启后 JVM 反射重排，同一路径的 Allow 顺序自行变化**（`PUT,PATCH,GET,…` ↔ `POST,PATCH,GET,…`）。
- 结论：契约只约束方法**集合**，顺序不可追赶 ⇒ 探针 `norm()` 对 `allow` 做集合归一（`_norm_allow`），服务端维持既有输出。这与 VOLATILE/ENV_FIELDS 的"只比存在性"同类。

---

## 附二：2026-11-05 验收快照（超时/锁号/login 三修后）

| 套件 | 结果 | 备注 |
|---|---|---|
| 168 API 差分 | **168/168**（隧道正常时）；断连窗口 165/168 | 余项 = orig importStatus 僵尸导入态（selectCluster/listClusters/diagnostics 三端点，机器恢复自愈），非代码差异 |
| 819 SPA 黄金矩阵 | 815/819 | 余 4 例（写方法 /k8s-api/zzz/version [token]）为 **orig 运行态伪影**：500 错误体 message 有无随 orig 内部状态翻转（11-03/23:52 带文案、00:33 后无文案；mine 恒为带文案=11-03/23:52 常态），与 Allow 顺序同类 |
| 真实集群 52 项 | 50/52 | 余 2 项为采集撞上同步周期中段的快照伪差异（复验：任务 32/32 全 success、configmaps 75=75、命名空间集合 13=13 完全一致） |
| resource-map DOM | 文本 **100%**（2026-11-06） | 集群可达时渲染完整图谱（vue-flow 带标签边）；不可达时同态渲染失败面板（无可访问的集群/刷新/?），对齐 orig 可达性门控语义 |

---

## 附三：2026-11-05 MFA 登录接线（13/13 e2e 全过）

Java 流程（MfaValidator.validateOnLogin + LoginService.java:135-207）逐分支对齐：

| 分支 | Java | Go 实现 |
|---|---|---|
| 绑定用户 + 无 totpCode | `MfaRequiredException` ⇒ 400 + `data:{mfaRequired:true}` | `response.FailData`（response.go 新增，错误体带 data） |
| 6 位数字码 | TOTP ±1 窗口（RFC6238） | `mfaVerifyCode(secret, code, now, 1)`（已有原语） |
| 紧急码 | `verifyAndConsumeEmergencyCode` 命中即消费 | `mfaVerifyAndConsumeRecoveryCode(mfa_emergency_codes)` |
| 恢复码 | 命中即消费 + 回传剩余数（**消费前**行数） | 同款消费逻辑 + `mfaRecoveryCodesRemaining` |
| 无效码 | `MfaInvalidCodeException` ⇒ 400「MFA 校验码无效」 | 同 |
| 未绑定 + bindRequired | **不抛错**：`resp.mfaBindRequired=true` 照常发 token、mfaVerified=false | 同（bindRequired ⇒ out.Put("mfaBindRequired", true)） |
| 未绑定 + 不强制 | validateOnLogin 正常 ⇒ mfaVerified=true | 同 |
| MFA 关闭 | mfaVerified=false ⇒ 响应无 mfaVerified 字段、claim 不带 | 同（bool omitempty） |

**顺带修复的两个附属差异**（MFA 接线时暴露）：
1. **tokenId 形态**：原版 `KbUid.generateShortUid()` 12 位短 uid（同时进 JWT jti 与响应）；Go 原为 32 位 hex ⇒ 改 `authNextUid()`（auth.go 已有同款生成器）。
2. **refresh-token 语义**：原版复用当前 jti、claims **不带 mfaVerified**（刷新即降级）、响应只有 accessToken/tokenId/mfaRecoveryCodesRemaining(0)；Go 原为新随机 id + 带 mfaVerified ⇒ 逐字对齐（impl.go loginRefreshToken）。

e2e 覆盖：无码 400+mfaRequired、错码 400、对码 200、±1 窗口、恢复码消费+剩余数+一次性、refresh 复用 jti/无 mfaVerified claim、复原后普通登录。13/13。

## 10. 质量与风险

**Go 侧薄弱点**（原版天然有框架兜底）：
- 错误处理双轨：`errs` 体系几乎没人用，大量 `Fail(500, err.Error())` 内部错误文本外泄。
- 内存治理：mcpSessions/mfaPendingSecrets/SSE 登记表只增不清；限流靠 10000 阈值清扫。
- 后台 worker 不吃 context：`h.Shutdown` 停不掉同步 goroutine（进程退出即止）。
- 无事务：importCluster/createUser+组/apply_plan 多步写非原子（原版部分有 @Transactional）。
- 测试面窄：仅 DDL e2e；业务对齐完全依赖差分台（需原版 Docker 在跑）。

**原版本身的坑（复刻时照抄才算对齐）**：
- watch URL 的 `&&` 双 & 瑕疵；全量同步失败=数据洞；登录失败=500；集群名冲突 409；NPE 文案；`HashSet.toString()` 顺序当契约。

---

## 附：规模对照

| | Java | Go |
|---|---|---|
| 代码文件 | 652（.java） | 136（.go） |
| 顶层包 | 26 | biz/{handler,service} + pkg/14 |
| REST 路由 | 168 | 168（全实现，无 501 残留） |
| MCP 工具 | 33（9 个写工具 plan-only） | 33/33 |
| 数据表 | 20 张 kb_* | 同 20 张（同一套 DDL） |
| 外部依赖 | 154 个运行时 jar | ~40 个 Go module |


---

## 附四：2026-11-05 审计写入落地 + oekit 硬化（契约零破坏）

**审计写入**（`biz/service/audit_write.go`，对齐 AuditFilter + AuditLogDbAppender 全链路）：
- 中间件挂 NewAuth 后；isPassed 规则门逐条对齐（block=排除、默认审计、resources==null⇒仅 group 通配命中）
- 月表 DDL 同款（mysql/postgre 双轨）+ 每小时预建当月/下月；e2e 实测与 orig 审计行逐字段一致
  （api_group=完整域、匿名默认 user_source=dao / user_name=unkownUser typo、login 查库回填、
  password/accessToken/importSecretInfo 五类脱敏 → `\<encrpyted\>`、zlib 落库无 HTML 转义）
- ⚠️ 踩坑：中间件在 c.Next 后读 `c.Response.Body()` 会**消费 chunked 流** ⇒ 网络层丢
  Transfer-Encoding（819 抓出）⇒ 改为 `response.Emit` 写出点旁路捕获（`AuditRespBodyKey`）
- 已知近似：k8s proxy 等不走 Emit 的响应拿不到 respBody（记空）；审计月表滚动删除未移植

**oekit 硬化**（用户指令：不破坏接口返回值 ⇒ 执行设计文档 v3「契约零破坏」路线，弃 v4 方案 C）：
- `concurrency/async.GoSafe/RunSafe`：4 处后台 worker（health/全量同步/增量同步/审计表）panic 隔离——
  原为裸 go func，worker panic = 进程退出
- `timertask/local.Scheduler`：审计月表 worker 从 ticker 换 @hourly 整点 cron（对齐 Java
  @Scheduled(cron) 整点语义，ticker 会漂移）；退化路径保留 ticker
- 未采纳：concurrency/breaker（连续失败模型 ≠ Java 滑动窗口语义，换了会破坏 fast-fail 行为）、
  gormx 连接池（仓内已有 50/10/1h 配置）、httpx RoundTripper（集群客户端是对齐层）
- 验收：168/168 两轮全绿；819 = 815/819（余 4 例 = /k8s-api/zzz 500-message 翻转的 orig 伪影，与硬化无关）


---

## 附五：2026-11-05 resource-map 图谱补齐（100% 文本对齐）

- 缺口实锤：复刻侧画布只有树视图+手写 minimap，无真图谱；边标签（owner/挂载 PVC/选择器匹配）无处渲染。
- 修正认知：orig 默认态**边标签也不可见**（DOM dump 实证 0 条可见边、40s 稳定）——此前 72% 的差异主因是
  orig 图谱异步渲染的时刻差（竞态），次因才是缺口。
- 实现：index.vue 重建为「左树右图」——树视图（文本形态与图谱节点等价）+ `@vue-flow/core`
  图谱区（组节点 + 对象节点 + 带 label 的关系边，折叠组的孩子与内部边不进图谱，对齐折叠语义）。
  UI chrome 全量对齐（工具条/数据源与关系类别弹层/命名空间与状态下拉/集群三行 option/版本横幅）。
- 排障记录：index.vue 曾在一次文件操作中被写空 ⇒ 以 /tmp/rm_orig_dom.html（orig DOM dump 93KB）
  + page_diff 100% 对齐时的 242 段文本清单为蓝图分段重建；随后修掉 placeholder 文本、
  数据源 tag 拆分、折叠组孩子渲染三处差异。
- 终态：文本 100% / 结构 99%（部署版）；819 = 815/819 无新回归。
- 工程教训：本会话的长文件写入存在输出退化风险（多次混入杂质 token）——大文件一律分段写入并立即编译校验。


---

## 附六：2026-11-05 后续运维任务补齐

1. **审计月表滚动删除**：audit_write.go `auditDropOldTables`——monthsToReserve(6) ⇒ 每小时 DROP
   第 7..18 个月前的月表（对齐 AuditEventTableOperator.createTables 尾部）；
2. **deleted 表每日清理**：`cluster_sync_cleanup.go`——每日 3:15 cron（timertask/local）分批删
   `kb_cluster_sync_data_deleted` 过期行（delete_time < now-30d，批 1000/轮上限 10w，对齐
   SyncTaskDeletedDataCleanup）；时间窗 SQL 等价验证通过（种子 3 行、过期 2、保留 1）。
3. **增量 goroutine 泄漏修复**：cluster_sync.go 循环内检测集群行是否存在，不存在即退出并
   摘除 runningIncremental.keys 的 key（原为只增不删的空转）。
4. **819 余 4 例伪影根因闭环**：orig 侧 /k8s-api/zzz/version 的 500 形态随 zzz 集群的内部
   状态翻转——zzz 处于「能解析资源模型但集群不存在」时走 NPE（带 Cannot invoke 文案），
   zzz 在库但版本探测失败时走 404-KuboardException（无 message 属 KuboardExceptionHandler
   对 ClusterNotFound 的分支）。orig 容器在 11-04 21:14 发生过重启（State.StartedAt 证），
   重建后 zzz 落到后者 ⇒ 两侧 body 差异是 **orig 自己重启导致的状态切换**，非 mine 回归。
   另：顺带实测出 orig 对真实集群 GET /k8s-api/{cid}/version 返 404（mine 返 200 代理正常）——
   这是 orig 侧 zzz/该形态下的另一个观察点，不影响本仓对齐目标（mine 的行为更正确）。


---

## 附七：2026-11-05 backup import 7 段补齐

- **backup_import.go**（新文件，对齐 BackupService.applyUsers/applyUserGroups/applyGroupRoles/
  applyKeySecrets/applyClusters/applyHelmRepos/applyLicenses）：
  · 自然键 upsert（users 按 (username,source) / userGroups 按 (userID,userSource,groupID) /
    groupRoles 按 (groupID,roleID,scope) / clusters/helmRepos/licenses 按 name / keySecrets 按 id）
  · 依赖顺序：users→groups；userGroups→(user,group)；groupRoles→(group,role)
  · clusters 建行顺带 ApiSyncTaskManger 管理任务行（对齐 createApiSyncTaskManagerRow）
  · dryRun 只计数不写；update 分支保留原密码（Java "snapshot password null 则不动"语义）
- **踩坑三处**：① TableKeySecret 实体叫 TableUserKeySecret；② description/sign_data/valid_until
  是 NOT NULL 列需空值默认（valid_until 空 → 2038-01-01 等价"无期限"）；③ 建行失败最初被
  `_ =` 吞掉——补 slog.Warn 才定位到。
- e2e：构造含 9 段的快照 → dryRun 7 create/2 skip → 真导入 9 行 → 二次 dryRun 9 update。
- 回归：168/168 全绿。


---

## 附八：2026-11-05 OIDC 全链路 + openGauss 方言（收尾）

### OIDC（oidc_impl.go，对齐 OidcLoginController + AuthorizationService + TokenExchangeService + IdTokenVerifier + ProvisioningService）
- **login-start**：state/nonce/PKCE(code_verifier+S256 challenge) 存进程内 TTL 存储 → 302 IdP authorization_endpoint
- **callback**：error→redirectLoginError；consumeState(origin 白名单) → discovery → token 交换(client_secret_post)
  → RS256 验签(JWKS kid 匹配+refresh retry) + iss(issuer/external 宽松)/aud/nonce/exp 校验 → ensureUser
  (username 取 oidcUsernameClaim，默认 preferred_username；source=oidc) → createJwtForUser → 302 frontendOrigin+/login/oidc-callback#token=
- **finish**：同 callback 但返回 JSON KuboardLoginResponse
- **e2e（mock IdP，7/7）**：login-start 302→PKCE challenge 存在→callback 302 落地页→JWT claims(un/oidc)→用户落库
- 已知近似：仅 Generic IdP（不读 11 个 adapter）；client_secret 明文（无 OidcFieldCipher AES/GCM 等价物）；
  state 存储进程内 map（原版 Caffeine/Redis 双实现，单实例等价）

### openGauss（cluster_sync_gauss.go + config）
- 新增 `SQLModeOpenGauss`（jdbc:opengauss URL / opengauss driver 识别）；共用 postgre DDL；诊断驱动类名 org.opengauss.Driver
- 写路径：`saveSyncDataItem` 按方言分发——openGauss 用 `MERGE INTO ... USING (...) ON (...) WHEN MATCHED UPDATE / WHEN NOT MATCHED INSERT`
  （对齐原版 ClusterSyncDataMapperAdapter 的 merge 分支；列数与 TableClusterSyncData 逐一对齐 23/24）
- mysql/postgre 路径不变（GORM OnConflict = ON DUP KEY / ON CONFLICT）