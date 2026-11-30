# oekit 深度替换现有代码逻辑 —— 设计方案 v5（方案 B · 契约零破坏）

- 日期：2026-11-06（v1 11-02 初版 → v2 扩到 biz/service → v3 按最新快照重做 → v4 采纳「全面破坏契约」→ **v5 依 11-06 新约束回摆「契约零破坏」**）
- 主体：`kuboard-go`（Kuboard v4.3.3.0 的 Go/hz 复刻版）
- 上游：`~/oekit/*`（oekit 家族仓，24 个模块）
- 快照基准：2026-11-03 23:2x（`pkg/middleware/contract.go` 落盘于 11-03 19:25）

> **决策记录（v5，2026-11-06）**：用户下达新硬约束——「**尽可能使用 oekit 家族，不改数据库，不改接口返回值**」。
> 该约束推翻 v4 的「全面破坏契约」前提，v3 的「契约零破坏」结论重新生效。
> 本 v5 据此划定本轮范围（Batch A，契约零破坏替换）；v4 中所有以契约破坏为前提的项
> （§1 契约终态、#15 删 Java 序复刻、1c/1d 契约迁移、P3/P4/P5）**作废或延后**，见 §v5.2/§v5.3。
> 用户同时批准：U1/U2/U3 **走上游 PR + 发版列车**（已获 push 授权）。
>
> （v4 决策记录保留作历史：v3 曾建议「契约零破坏」……用户在知悉理由后曾重申「全面破坏」——已被 v5 取代。）

---

## 0. 与 v1/v2 的差异（保留 v3 的全部事实修正）

仓库在 11-03 的大幅改动，使 v1/v2 的审计前提失效。三处结论性修正（v3 已确立，v4 沿用）：

| | v1/v2 看到 | v3/v4 实测 |
|---|---|---|
| `pkg/response/` | 108 行 | **339 行**（`render.go` 188 + `response.go` 133 + `render_util.go` 18），`Shape` 模型含传输形态/头序/CT变体/AcceptP/NoSec |
| `pkg/middleware/` | 301 行 | **1176 行**（`contract.go` **899 行** 框架契约闸 + `contract_util.go` 27） |
| 复刻基线 | diff 逐字段比 | **819 例黄金矩阵**（`/tmp/spa-golden.json` 429KB） |
| `biz/service/` | 12637 行 / 43 文件 | **25602 行 / 46 文件** |
| `pkg/` | 15 包 | 16 包（新增 `pkg/routemeta`） |
| 手写总量 | ≈ 17800 行 | **32748 行** |

---

## 1. 契约终态（方案 C）

### 1.1 单一响应信封

```json
成功：   {"code":0,    "data":{...}, "message":"success", "trace_id":"..."}
业务错误：{"code":400,  "data":null,  "message":"...",    "trace_id":"..."}
```

- `code`：`0` = 成功；`100–599` 直通为 HTTP 状态码（沿用 oekit `defaultStatusMapper` 语义，已核实）
- HTTP 状态码与 `body.code` 同步
- **错误体单一形态**：原 `ProblemDetail`（RFC7807）与 `WhiteLabel`（Spring 白标）两套**取消**，统一为本形态

### 1.2 保留的少数「非信封」形态（逐条列明，避免误伤）

| 形态 | 处置 | 理由 |
|---|---|---|
| 200 空体（OPTIONS 预检 / 200 logout） | **保留** | HTTP 语义（预检必须无体），不是复刻怪癖 |
| 安全 6 头（`nosniff` / `X-Frame-Options` / `Cache-Control` / `Pragma` / `Expires` / `X-XSS-Protection`） | **保留** | 安全属性。oekit **无对应中间件**（`mw` 只有 `DefaultCSP`）⇒ 本仓 `response.SecHeaders` 改造后保留 |
| MCP 401 仅 `Content-Type`、不发安全 6 头 | **保留** | MCP 协议面。用 `mw.ResponseMiddleware` 的 `WithSkipPrefixes("/mcp")` 或 handler 级 `mw.SkipResponseWrap(c)` 豁免 |
| `Kb-Request-Id`（12 位小写随机） | **保留** | 前端与运维工具链依赖；已是通用形状 |
| `Kb-Auth-Time`（`<ts>#<md5>#<md5>`） | **保留** | 前端签名契约 |
| **传输形态**（ModeClose / ModeChunked / ModeCL） | **丢弃** | 纯逐字节对齐产物 |
| **头序 / CT 大小写变体**（`charset=utf-8` vs `charset=UTF-8`） | **丢弃** | 同上 |
| `timestamp` / `exception` 字段 | **取消** | 由 `trace_id` 取代；`exception` 回传属信息泄漏 |

### 1.3 819 例黄金矩阵的处置

| 阶段 | 动作 |
|---|---|
| 改造前 | 原矩阵（原版基线）**归档进仓库** `tools/probe/golden/spa-golden-orig.json`（当前只在 `/tmp`，重启即失，见 §7 R6） |
| 改造中 | 差分维度改为：① **HTTP 状态码**：原版 vs 新版**仍须一致**；② 新契约内部自洽性 |
| 改造后 | 用 `tools/probe/probe_spa_contract.py` 对新复刻版**重新采集**新基线 `tools/probe/golden/spa-golden-new.json`，作为后续回归基线 |
| 工具改造 | `probe_spa_contract.py` 的比对逻辑从「对原版 golden」切成「对新基线自回归」模式（≈40 行） |

⇒ **验收强度不降**：改造期靠「HTTP 状态码与原版一致 + 新基线自回归」，改造完成后新基线长期守住行为不回归。

### 1.4 `contract.go`（899 行）的改造

9 层框架契约闸的**判定逻辑全部保留**（方法闸 / mcp 闸 / 安全 6 头 / CSRF 匿名写闸 / 授权闸 / Kb-Auth-Time / k8s-api 边界 / 405 预检与必填参数校验 / 页面 405 三态分流），**只改输出形态**：

| 现状 | 改造后 |
|---|---|
| `response.Emit(c, Shape{...})` ×40+ | 统一走新的响应写出入口 |
| `response.ProblemDetail(...)` | 统一错误体（`mw.ErrorResp` 形态） |
| `response.WhiteLabel(...)` | 统一错误体 |
| `response.EmptyOK(...)` | 保留 200 空体 |
| `response.SecHeaders(c)` | 保留（安全属性） |
| `response.NewRequestID()` / `NewAuthTime()` | 保留 |

### 1.5 `orderedmap` 271 处 → 强类型 struct

- 80 个 view builder → 80 个 struct
- struct 字段序 = 声明序（保序）；`*T` + `omitempty` 复刻 NON_NULL（nil 跳过、`""`/`0`/`false` 保留）
- **收益**：编译期即可查字段名拼错（现状全是运行时拼 map）
- ⚠️ 与 oekit 无关，属独立的类型安全重构；但因方案 C 要改全部响应体，**在本轮顺带完成**

### 1.6 前端适配（`kuboard-web/src/api/request.ts`）

- `Rc.SUCCESS`：`200` → `0`
- `Rc.OVERDUE`：仍 `401`（HTTP 对齐码直通用）—— **不变**
- `KuboardResponse` 接口：字段集 → `code / data / message / trace_id`
- `requestFull` 零外部调用者 ⇒ 删除
- **视图层零改动**（已核实）：视图读的都是 **Error 对象的 `.message`**（`e?.message`），非信封 `message` 字段；26 个调用点走已封装的 `request<T>()`，契约变化对其透明

---

## 2. 三层替换地图

### 2.1 第 1 层：与契约正交 ⇒ 全量可换（24 项）

| # | 手写实现 | 换成 | 量级 |
|---|---|---|---|
| 1 | `pkg/config/config.go` | `core/config.LoadFile` + `ApplyEnvOverlay` + struct tag | 309 → ~120 行 |
| 2 | 16 文件 `log/slog` | `logx` | 机械替换 |
| 3 | `pkg/db/db.go` 连接池 | `gormx.Open(dialector, gormx.WithConnectionPool(idle, open, life))` | ⚠️ 参数顺序 idle 在前 |
| 4 | `pkg/db/softdelete.go` | 上游 `gormx.IntSoftDelete`（U1） | 150 行；**schema 不动** |
| 5 | `pkg/auth/jwt.go` + `keys.go` | 上游 `kitx/jwt`（U2） | 250 行 |
| 6 | `pkg/ddl/ddl.go` | 上游 `gormx/migrate`（U3） | 314 行 |
| 7 | `main.go` 信号 + 优雅退出 | `core/lifecycle` + `bootstrap` + `hertz.RunServer` | 342 行 |
| 8 | 40 文件裸 `net/http` 出站 | `httpx`（熔断/重试/指标/SSRF/优先级） | |
| 9 | 裸 goroutine | `concurrency.GoSafe`（panic 隔离 + 标签化上报） | |
| 10 | 手写出站 HTTP client（`buildTestClient`） | `httpx` | |
| 11 | helm session 注册表 | `pkg/cache.LocalCache`（TTL + 单飞 + 后台清扫） | |
| 12 | 手写 glob `simpleGlobMatch` | `pkg/pathx.MatchGlob` | |
| 13 | 手写敏感字段打码 | `pkg/stringx.NewMasker`（`Rule` 表驱动 + 首尾线索 + 形态标签） | |
| 14 | 工具函数（md5/base64/deref/随机 token/base36） | `kitx/hash.Md5Hex`、`pkg/encoding.Base64Encode`、`pkg/ptrx.Deref`、`pkg/stringx.GenerateID`、`kitx/uidgen` | |
| 15 | 手写 Java HashSet 迭代序 | **删除** | 契约破坏后无需复刻 Java 输出序 |
| 16 | 参数反射取值 + 校验 | `kitx/validator`（struct tag + `options` 枚举） | |
| 17 | **300 处裸 gorm** | `gormx/crud.NewBaseService[T,ID,Create,Update]` + `gormrepo.NewGormRepository[T,ID]` | 事务 + `FOR UPDATE` 行锁 + scope 装饰器 + fail-closed |
| 18 | `pkg/static` 文件伺服 | `hertz/adaptor.StaticDirHandler` / `NativeStaticFSHandler` | ⚠️ SPA 兜底规则保留 |
| 19 | 链路追踪 | `tracing` + `hmw` | trace_id 贯穿 |
| 20 | 指标 | `metrics` + `mw/prometheus.go` | `/actuator/prometheus` |
| 21 | 健康 / 就绪探针 | `hertz/health` + `bootstrap` 就绪门 | `/actuator/health` |
| 22 | 限流 | `mw.RateLimitMiddleware`（进程内） | 前置削峰，**不替代** DB `password_try_count` |
| 23 | 优雅关停排空 | `core/lifecycle` | 与 #7 配套 |
| 24 | 出站治理 | `httpx` 全面替换 | 与 #8 合并推进 |

### 2.2 第 2 层：可适配（3 项）

| 项 | 做法 |
|---|---|
| 分页 | `gormx.Paginate[T]` 取数（自动补 `Model(new(T))`，规避 GORM "Table not set"；`pkg/pagination.Policy` 限上限），**信封随方案 C 统一**（不再是 `KuboardPage`） |
| SSE | `oekit/hertz/sse`（`NewStream`/`Send`/`SendRaw`/`KeepAlive`/LastEventID） |
| 请求 ID / 签名时间戳 | `hmw.Middleware()` 供 trace_id；`Kb-Request-Id`/`Kb-Auth-Time` 保持原形状 |

### 2.3 第 3 层：**保留**（含硬证据）

| 资产 | 硬证据 |
|---|---|
| `pkg/cluster/breaker.go`（143 行） | 逐条对照 Java `ClusterHealthBreaker`：5 分钟窗口累计 3 次失败 ⇒ 打开 5 分钟；打开期间**不记失败**；成功即 reset；**只记传输层 IO 异常，HTTP 非 2xx 不触发**；错误文案逐字 `cluster <id> health circuit is open, fast-fail`；`OnCircuitJustOpened` 写 `kb_cluster` error 状态且 reason **带尾随空格**。<br>与 `concurrency/breaker` 的差异是**行为级**：oekit 是「打开→冷却→半开探测→成功才关闸」，原版是「立即打开 5 分钟、无半开」 ⇒ 换过去就是改熔断行为 |
| `pkg/sysconf`（1392） | oekit `core/config` 是**文件级**；本仓是 **DB 运行期配置**（`kb_system_config` + JSON 值 + `is_current` 版本位）—— 不同层 |
| `pkg/authz`（702） | Kuboard 是「用户→角色→作用域→(apiGroup,resource,verb)」领域权限模型；`mw.Authorizer` 只是回调壳 |
| `pkg/mcp`（620）+ `biz/service/mcp_*.go` | MCP 工具层是 Kuboard 领域特定；推进上游会把通用库变成 Kuboard 定制库 |
| `pkg/auth/hmac.go` | **oekit 全仓 `grep 'hmac\.'` 零命中**；`pkg/encoding` 只有 `Fnv1a64`/`Sha256Hex`/`Sha256`，**无 HMAC**。带密钥的 HMAC ≠ 裸 SHA-256 ⇒ 保留手写（20 行） |
| `pkg/routemeta`（173） | 内嵌 `idl/routes.meta.json`（hz 生成链产物），不手工维护 |
| `pkg/middleware/contract.go` 的**判定逻辑** | 9 层闸的判定保留，只改输出形态（§1.4） |

### 2.4 三处「收敛重复实现」（不是换库）

| 发现 | 动作 |
|---|---|
| **熔断器两套并存**：`pkg/cluster/breaker.go`（逐条对齐 Java，走 RoundTripper）**与** `biz/service/cluster_cache2.go:137-175` 的 `healthCircuitState`（自研简版）**互不调用** | 删自研简版，**收敛到已对齐 Java 的那份**（§2.3 已证不可换通用库） |
| `biz/service/util.go` 微型工具集（74 行） | 换 oekit 原语（#14） |
| `biz/service/system.go` Java HashSet 序复刻 | 删除（#15） |

---

## 3. 上游 oekit 需新增的 3 个通用原语

> 原则：通用且与 Kuboard 无关 ⇒ 推上游；领域特定 ⇒ 留本仓。

### U1｜`oekit/gormx` → `IntSoftDelete`
- `IntSoftDelete int`：`0` 未删 / `1` 已删，列类型 `TINYINT`
- 契约：`schema.QueryClausesInterface` / `UpdateClausesInterface` / `DeleteClausesInterface` + `sql.Scanner` + `driver.Valuer`
- 零值 `0` = 未删；支持 `Unscoped`
- **来源**：把 `kuboard-go/pkg/db/softdelete.go` 现有**已验证**实现上移（含回归测试）
- **为什么不改 schema**：20 张表用 `deleted TINYINT`，oekit 现只有 `gorm.DeletedAt`。改列要写迁移脚本，且**原版既有库就读不进来了**

### U2｜`oekit/kitx` → `jwt` 子包
- RS256 签发与校验；自定义 claims；**JWT header 仅含 `{"alg":"RS256"}`**（不带 `typ`）；`kid` 可选；RSA 密钥对生成 / PEM 加载
- 依赖 `golang-jwt/jwt/v5`（两侧共同依赖）
- **理由**：kitx 定位即「标识与校验」；Kuboard 的 JWT 契约（`iss=self`、`un`、`source`、`mfaVerified`）通用可复用

### U3｜`oekit/gormx` → `migrate` 子包（SQL 脚本执行器）
- 读清单（install + upgrade）→ 按 sqlMode 选目录 → 切分语句逐条执行 → **幂等兜底**（重复键忽略；建表/建索引「已存在」类语法错忽略）→ 执行日志
- **关键约束**：清单**单层平铺**，install / upgrade 共用一份，靠目标前缀选目录
- **不复用 `oekit/pkg/pack`**：pack 是「zip + manifest」容器形态，与「裸 SQL + 清单」不同

---

## 4. 批次与风险分段

**批次 1（减法 + 契约迁移）** —— 按风险从低到高分四段，每段独立可编译可回归：

| 段 | 内容 | 风险 | 量级 |
|---|---|---|---|
| **1a** | #1–#8、#12–#15、#18（配置/日志/连接池/静态/工具函数/glob/脱敏/出站 client）+ `main.go` 生命周期 | 低（机械替换） | ≈ 1200 行 |
| **1b** | #9、#11、#16、#17、#24（goroutine/cache/validator/gorm 300 处/出站治理）+ §2.4 熔断器收敛 | 中（改运行时行为） | ≈ 3500 行 |
| **1c** | **契约迁移**：统一响应信封 + `contract.go` 899 行输出形态改造 + `pkg/response` 收敛 + 前端 `request.ts` + `probe_spa_contract.py` 改造 + 新基线采集 | **高**（触及每个响应） | ≈ 1200 行 |
| **1d** | **#1.5 `orderedmap` 271 处 → 80 个强类型 struct** | **高**（触及每个 view） | ≈ 2500 行 |

> 1c / 1d 各自独立成段：二者触及面重叠但性质不同（1c 是响应框架，1d 是视图模型），分开可分别定位回归。

**批次 2（加法）**：#19–#23 上线（trace_id / 指标 / 探针 / 限流 / 停机排空）+ 观测面完善 + 限流分档 + 停机压测。

> 上游原语 U1/U2/U3 **不阻塞**：1a/1b 先用本地实现并加 TODO 指向上游，发版后一次性切 import。

---

## 5. 接线要点

### 5.1 `gormx.Open`
```go
d, err := gormx.Open(dialector, gormx.WithConnectionPool(maxIdle, maxOpen, connMaxLifetime))
```
`WithConnectionPool(maxIdleConns, maxOpenConns int, connMaxLifetime time.Duration)` —— ⚠️ **idle 在前**。

### 5.2 配置加载（易错点）
Kuboard 现有优先级 **env > 文件 > 默认**；oekit `core/config` 是 **yaml > env > default**（官方注释要求 12-factor 场景自行 `ApplyEnvOverlay`）。
```go
cfg := &Config{}
config.LoadFile(configFile, cfg)   // yaml + default
config.ApplyEnvOverlay(cfg)        // env 覆盖 yaml（env 非零值才覆盖）
```
- 用 `LoadFile`（任意路径）而非 `LoadBootstrap`（固定 `etc/` 约定）
- **严格模式首批不开**（现有实现只读 2 键，全量盘清前会因未知键拒载）
- `env` tag 沿用原 `application.yaml` 命名 ⇒ 容器化环境变量不变

### 5.3 错误码
沿用「code == HTTP 状态码」。oekit `defaultStatusMapper` 对 100–599 直通（已核实）⇒ 零迁移成本。真业务码演进留口（`mw.SetStatusMapper`），不首批做。

### 5.4 `mw` 包名与导入
包名为 `mw`（**不是** `middleware`）：`import mw "github.com/oekit/middleware"`。

### 5.5 安全 6 头
oekit **无**对应中间件（只有 `DefaultCSP`）⇒ 本仓 `response.SecHeaders` 改造后保留。MCP 401 的「不发安全头」用 `mw.ResponseMiddleware` 的 `WithSkipPrefixes("/mcp")` 或 handler 级 `mw.SkipResponseWrap(c)` 豁免。

---

## 6. 验收

每段/每批必须全绿：

1. `go build ./...`
2. `go vet ./...`
3. `go test ./...`（现有 `test/ddl_e2e_test.go`）
4. **HTTP 状态码一致性**：原版(19080) vs 复刻版(19090) 逐路由状态码一致（`tools/diff.sh`）
5. **新基线自回归**：对 `tools/probe/golden/spa-golden-new.json` 采集回归（`probe_spa_contract.py`）
6. 前端冒烟：登录 → 拉菜单 → 退出

---

## 7. 风险

| # | 风险 | 缓解 |
|---|---|---|
| R1 | 1c/1d 触及每个响应与每个 view，回归面最大 | 各自独立成段；段内按文件分批，每批跑 §6 四项 |
| R2 | 上游原语未发版前阻塞消费 | 本地实现 + TODO，发版后切 import |
| R3 | 上游发版需同步 oekit BOM | 走 `matrix-tools/release_train.py` |
| R4 | 300 处 gorm 重构可能引入行为回归 | 状态码差分 + 新基线双兜底；按文件分批 |
| R5 | `logx` 改日志格式 | 运维侧确认；保留 `slog` 兼容期开关 |
| R6 | **黄金矩阵只在 `/tmp/spa-golden.json`（429KB），不在仓库** | 改造第一步就把它与新基线一起纳入 `tools/probe/golden/`，加校验和 |
| R7 | `pkg/routemeta` 依赖 `idl/routes.meta.json`（生成链产物） | 不得手工维护 |
| R8 | 上游 API 变更影响本仓 | 锁版本，不随 latest 漂移 |
| R9 | 契约破坏后**原版前端无法直连复刻后端** | README 显式记录「已知偏离」清单；前后端同仓同步发布 |

## 8. 非目标

- 不改 DB schema（20 张表列定义一律不动）
- 不重写 MCP 工具层
- 不做多副本形态改造（连带不引入 Redis 依赖）
- 不改 `tools/gen.sh` 生成链路
- 不引入真业务码体系（`mw.SetStatusMapper` 留口）
- 不把 `pkg/cluster/breaker.go` 换成通用熔断器（改行为 = 破坏复刻）

## 9. 落地顺序

**批次 1**
1. **归档黄金矩阵**：`/tmp/spa-golden.json` → `tools/probe/golden/spa-golden-orig.json` + 校验和（先做，否则随时会丢）
2. 上游 PR 并行：U1 `gormx.IntSoftDelete` → U2 `kitx/jwt` → U3 `gormx/migrate`
3. **1a**：`pkg/config`→`core/config`；`log/slog`→`logx`；`pkg/db`→`gormx.Open`；`pkg/static` 文件伺服→`hertz/adaptor`；`main.go`→`bootstrap`/`lifecycle`；`util.go`→oekit 原语；glob→`pathx`；脱敏→`stringx.Masker`
4. **1b**：裸 goroutine→`concurrency.GoSafe`；helm session 表→`pkg/cache.LocalCache`；validator→`kitx/validator`；**熔断器两套收敛**；300 处 gorm→`gormx/crud`（按文件分批）
5. 上游发版后：切 U1/U2/U3 import，删本地实现
6. **1c**：统一响应信封 → `contract.go` 输出形态改造 → `pkg/response` 收敛 → 前端 `request.ts` → `probe_spa_contract.py` 改造 → 采集新基线
7. **1d**：`orderedmap` → 80 个强类型 struct（按文件分批，先迁无依赖 view）
8. 全量验收（§6 六项）

**批次 2**
9.  trace_id / 指标 / `/actuator/prometheus` / `/actuator/health` / 限流 / 停机排空——v5 下延后（详见 §v5.3）

## v5 修订（2026-11-06 · 契约零破坏）

> v4 全部以契约破坏为前提的项在「不改接口返回值」约束下作废或延后：

- 200 空体 / 安全 6 头 / MCP 401 / `Kb-Request-Id` / `Kb-Auth-Time` / `javaHashSetOrder` / `timestamp`/`exception` 字段——**全部维持原样**（v4 §1.2 的「丢弃」清单不再执行）
- 819 例黄金矩阵继续作为**字节级**回归基线（v4 §1.3 的「重新采集新基线」不再执行，归档动作仍做——见 §v5.1 A0）

## v5.1 本轮范围（Batch A · 契约零破坏）

| # | 替换项 | oekit 原语 | 契约安全性 |
|---|---|---|---|
| A0 | 归档黄金矩阵 `/tmp/spa-golden.json` → `tools/probe/golden/` + SHA256SUMS | — | 防丢失（R6），字节级基线在本约束下愈发关键 |
| A1 | ~~`pkg/config` → `core/config`~~ → **保留本地**（11-06 复核出两处语义冲突：① `ApplyEnvOverlay` 零值歧义——`KUBOARD_MCP_ENABLED=false` 这类 env 布尔零值无法覆盖 default true，而现网部署靠它关 MCP；② `ApplyEnv` 对不可解析 env 直接报错拒载，现行为是静默忽略（`SERVER_PORT=abc` 不应阻断启动）。换库即改部署行为，与硬约束冲突） | core v0.12.2 | 保留手写 loader，行为不变 |
| A2 | 16 文件 `log/slog` → `logx`（经 `pkg/logging` 薄封装，组件归属） | logx v0.8.2 | 日志非接口返回值 |
| A3 | `pkg/db` 连接池 → `gormx.Open` + `WithConnectionPool(idle, open, life)` | gormx v0.9.0 | `New` 签名不变，DSN 逐字保留 |
| A4 | `main.go` 信号+退出 → `bootstrap` + `lifecycle` + `hertz.RunServer`（必须阻塞 `app.Context().Done()`） | bootstrap v0.6.8 | 进程行为非接口返回值 |
| A5 | `util.go`/`system.go` 工具函数 → `kitx/hash.Md5Hex` / `encoding.Base64EncodeBytes` / `ptrx.Deref(p, fallback)` / `uidgen.RandomHex` | kitx / pkg | 输出形状逐一核实等形（crypto/rand + hex，形状一致）|
| A6 | `mcp_sse.go:149` 裸 goroutine → `async.GoSafe` | concurrency v0.23.4 | 仅 panic 路径行为变化 |
| A7 | 熔断器两套并存 → **已证不等价，保留双套**（11-06 复核：`pkg/cluster/breaker.go` 为 Java 源码对齐版（5 分钟滑窗/开 5 分钟/成功复位）；`cluster_cache2.go` 的 `healthCircuitState` 为观测复刻版（无滑窗、**永久打开、无复位路径**——`st.open=true` 是唯一写入者）。收敛即改 map-api-group 路径的返回值（fast-fail 永久 vs 5 分钟自动恢复）⇒ 违反硬约束，双套并存） | — | 等价证明为前置条件，前置不成立 |
| A8 | P1-T10 切上游 import：softdelete→`gormx.IntSoftDelete`（类型别名）、JWT→`kitx/jwt` 委托、DDL→`gormx/migrate` 委托（**对外签名全部不变**；JWT/DDL 错误文案必须逐字保留，有响应可见风险则降级为本地保留 + TODO） | 上游发版后 | 委托层保签名/保文案 |

## v5.2a Batch B 等形替换（2026-11-06 第二轮，用户确认「约束不动」口径）

| # | 替换项 | oekit 原语 | 等形证据 |
|---|---|---|---|
| B1 | `simpleGlobMatch` → `pathx.MatchSimpleGlob` 委托 | pkg v0.35.0（[#191](https://github.com/oekit/pkg/pull/191) 上移） | 实现逐字上移；**2,000,000 例差分 fuzz 0 差异** |
| B2 | `maskSensitiveSystemConfig` 掩码段 → `stringx.MaskJSONFields` 委托 | pkg v0.35.0（[#192](https://github.com/oekit/pkg/pull/192) 上移） | 实现逐字上移（含 `\u003c` HTML 转义与错误透传语义） |
| B3 | JWT 签发表面 → `kitx/jwt`（GenerateKeyPair/ParsePrivateKey/ParsePublicKey/Issue→Sign） | kitx v0.4.0 | PEM 错误文案逐字一致；Issue 唯一调用方传 time.Now()（观测等价）；claims 全链路 + omitempty 条件 + 证书公钥 4 项等价测试绿；**Parse 保本地**（401 文案响应可见） |

## v5.2 保留本地（硬证据）

| 资产 | 保留理由 |
|---|---|
| `pkg/auth Parse`（token 校验） | 错误文案「令牌无效: <原因>」进 401 响应体（响应可见）；换底层解析器必改文案。TODO 已注明差分验证前置条件 |
| `javaHashSetOrder/javaStringHash` | 删了就改响应 JSON 元素顺序（v4 #15 作废） |
| `helmSessionRegistry` | 可变事件流形态（TTL+push+invalidate）≠ LocalCache 值语义，强套会改语义 |
| `pkg/static`（11-06 B1 复核） | Java 静态伺服的**逐字节复刻**：index.html 走 close 交付（无 CL/TE，黄金实测形态）、404 ProblemDetail 带content-disposition 嗅探、CT 表含 `charset=UTF-8` 大写——`adaptor.StaticDirHandler` 是标准 Go FileServer（恒 CL 交付、自有 CT 表、Last-Modified 语义不同），换库即改每个静态响应 |
| 出站 `net/http`（11-06 B2 复核） | 出站面 = k8s apiserver 流量：`pkg/cluster/client.go` 挂 breakerTransport（Java 对齐熔断）+ TLS 定制（InsecureSkipVerify/自签 CA/客户端证书）、k8s_proxy/node_shell 走**流式与 WS 升级**（hertz client 30s 读超时直接杀流）——httpx 的增值（端点管理/负载均衡/一致哈希）对单目标无意义，重试/熔断/SSRF 全部必须关闭 ⇒ 中性换库零收益高风险；两处独立 oidc `http.Client{Timeout}` 同理 |
| `pkg/auth/hmac.go`、`pkg/cluster/breaker.go`、`pkg/sysconf`、`pkg/authz`、`pkg/mcp`、`pkg/routemeta`、`contract.go` 判定逻辑、`response` 全部形态 | v4 §2.3 硬证据继续成立，且新约束下更甚 |

## v5.3 延后项处置（2026-11-06 Batch B 复核：全部收敛为「有据保留」）

- **httpx 出站治理（40 文件）→ 保留 net/http**：出站面 = k8s apiserver 流量（breakerTransport/TLS 定制/流式 proxy/WS 升级）；httpx 增值项（端点管理/负载均衡/一致哈希）对单目标无意义，重试/熔断/SSRF 全部必须关闭 ⇒ 中性换库零收益高风险。两处独立 oidc `http.Client{Timeout}` 同理
- **gorm CRUD 重写（461 处，非 v4 估的 300）→ 保留直连 gorm**：调用点是已验证的内联 gorm 链（Model+Where+Updates 部分更新、定制 WHERE、事务/锁 16 处）；gormrepo/crud 的价值（仓储抽象/多租户 scope 注入）本仓无此需求，重写纯增回归风险
- **static → adaptor → 保留 pkg/static**：见 §v5.2 B1 复核
- **kitx/validator → 保留**：自定义错误文案响应可见，换库即改返回值
- **P3/P4/P5**——契约破坏或新增响应面，本约束下作废/另行立项

## v5.2b 上游 issue 反馈应用（2026-11-07 第三轮）

18 个 issue 中 17 个已修复发版（仅 oagentkit/guardx#86 仍 open）。本轮把**零行为风险**的修复落入 kuboard-go：

| 项 | 动作 | 依据 |
|---|---|---|
| gormx v0.11.3 | 升级 + `migrate.Options.LockKey = "kuboard-ddl-"+sqlMode` | #98 多副本 DDL 串行化一等公民（gormx#96 类型化幂等判定同版受益，经核实走反射读 MySQLError 形状，**不依赖** GORM TranslateError——本仓未开启也安全） |
| kitx v0.4.2 | 升级 + `Issue` 委托补 `WithIssuedAt(now)`（#64 去口头前提）+ jwt_test 补 TTL 边界/显式 now 断言 | #64/#65（WithTTL(0) panic，本仓被 +300s 常量吸收不可达，固化边界语义）/#66/#67 Parse 防护 |
| logx v0.8.6 / pkg v0.37.1 | 传递升级（gormx/kitx 的依赖地板） | 版本对齐 |

**本轮不做**：core/config 迁移（#50/#51 虽已修复——v0.13.1 新增 `OverlayMergeExplicit` 零值逃生门 + `WithLenientEnv` 宽容档——但 config 加载是进程启动路径，零值语义切换需一次独立的专项验证 + 差分基线，不应混进依赖升级批）。

**验收**：build/vet/test 全绿（auth 6 测试含 2 个新断言）；DDL E2E 双库过（mysql + postgres 均走通 LockKey 咨询锁路径）；819 矩阵 vs P1T1 批次前基线，非 SPA 差异 1 处且为测试集群健康状态实时数据（error→ready），与代码无关。快照 P1T4；19090 已重建（gormx v0.11.3 + kitx v0.4.2）。
