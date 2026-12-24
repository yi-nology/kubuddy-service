# KuBuddy 服务端 — Go (cloudwego/hz)

把 Kuboard v4.3.3.0（Spring Boot + Vue 3）复刻成 **Go / Hertz(hz)** 后端。

> **官网与文档**：<https://yi-nology.github.io/kubuddy/>
>
> | 仓 | 内容 |
> | --- | --- |
> | [yi-nology/kubuddy-service](https://github.com/yi-nology/kubuddy-service)（本仓） | 服务端 |
> | [yi-nology/kubuddy-frontend](https://github.com/yi-nology/kubuddy-frontend) | 控制台前端 |
> | [yi-nology/kubuddy](https://github.com/yi-nology/kubuddy) | 官网 · 文档 · 版本页 · K8s 部署清单 |
>
> 三仓**版本同轨**，版本页见 <https://yi-nology.github.io/kubuddy/changelog/>。
> 升级前请阅读 [v0.5.0 迁移说明](docs/upgrade-v0.5.0.md)。

> **命名说明**：本项目代号 **KuBuddy**（KuBuddy 是 Kuboard v4 的 Go 重写，独立品牌）。
> 复刻来源 Kuboard 是上游项目，其**接口契约保持不变**：
> - 路由路径 `*.kuboard.cn`（13 个资源域名段）**保留**并与 `*.kubuddy.cn` **双轨并存**，
>   差分测试台仍以 `*.kuboard.cn` 对打原版；
> - 表前缀 `kb_` **保留**（`tools/sync_test_data.py` 按表名跨库搬数据，改前缀会让差分台失效）；
> - `KuboardResponse` / `cn.kuboard.*` 等**协议符号保留**（源自原版 Java，改了会失配）。
>
> 品牌展示层（产品名、登录页、API 调用路径）已切 KuBuddy。

参考源码来自 `../kuboard-v4-source`（从 Docker 镜像反编译/还原出的 652 个 Java 文件 + 460 个前端模块）。

---

## 1. 为什么要「生成」而不是「手抄」

184 条 REST 路由 + 41 个 MCP 工具 + 80 多个 DTO，手抄必然出错且无法维护。
本工程的做法是**把反编译产物当成可编译的中间表示**，用脚本生成 hz 的 thrift IDL：

```
kuboard-v4-source/server/src/main/java/**/*.java   （652 个 Java 文件）
        │
        │ tools/extract_api.py
        ▼
analysis/api-map.json          168 条路由 + 41 个 MCP 工具（method/path/参数注解/返回类型）
        │
        │ tools/gen_thrift_idl.py
        ▼
idl/<域>.thrift              14 个域级 thrift IDL（合计 316 个结构体 + 37 个 service）
        │
        │ hz new -f
        ▼
model/<域>/  router/<域>/  biz/handler/<域>/   hz 生成的模型 / 路由注册 / 胶水层
        │
        │ tools/patch_handlers.py
        ▼
biz/handler/<域>/**             统一改写成 service.Invoke(ctx, c, "Ctrl.method", &req)
        │
        ▼
biz/service/**                 真正的业务实现（不会被重新生成冲掉）
```

一键重跑：

```bash
./tools/gen.sh          # 抽取 → 生成 IDL → hz new → 改写胶水层 → 编译校验
```

---

## 2. 关键设计决策（含踩过的坑）

### 2.1 响应信封必须手写，不能交给 hz

原系统用 `KuboardResponse<T>` 统一包装： `{code, message?, exception?, data?, timestamp}`，
且 Jackson 全局 `default-property-inclusion = NON_NULL` ⇒ **null 字段不出现**，
但空字符串 / `false` / `0` 仍然出现。

hz 生成的 handler 直接 `c.JSON(200, resp)`（返回负载本体），所以：
`tools/patch_handlers.py` 把 168 个 handler 统一改写成调用 `service.Invoke(...)`，
由 `biz/service` 用 `pkg/response` 手工包信封。

`pkg/response` 用 `*string` 表示可为 null 的字段 —— 普通 `string + omitempty` 会把 `""` 也吞掉，
与 Jackson 语义不符。

### 2.2 Java 枚举在 JSON 里是字符串

初版把 Java 枚举映射成 thrift 结构体（一个常量一个字段），结果前端收到
`{"kubeconfig":"","token":""}` 而不是 `"kubeconfig"`。
Jackson 按 `name()` 序列化枚举 ⇒ **枚举一律映射为 thrift `string`**。

### 2.3 请求体要「内联」，不能嵌套在 `body` 字段下

Hertz 的 `preBindBody` 会把**整个 JSON body** 反序列化进请求结构体。
原系统的请求体就是 DTO 本身（顶层平铺），不是 `{"body":{...}}`。
⇒ `gen_thrift_idl.py` 把结构体类型的请求体**字段内联**进请求结构体。

二进制 / Map / List 类型的请求体（K8s 代理等）保留为单个 `body` 字段，由业务层读原始字节。

### 2.4 Hertz 一个路径段只能有一个参数

Hertz 的 `tree.checkPathValid` 会 panic：
`only one wildcard per path segment is allowed`。
Spring 的 `{protocol}:{name}:{port}` 必须合并成单参数 `:protocol_name_port`，由 handler 再拆。

Spring 的 `/{path:[^\\.]*}`（SPA 兜底，正则可跨 `/`）映射成根 catch-all `/*path`。

### 2.5 hz 会覆盖 main.go

`hz new -f` 会重新生成 `main.go`/`router.go`/`router_gen.go`。
⇒ 真实入口放在 `tools/templates/main.go.tmpl`，`gen.sh` 在生成后拷回。

### 2.6 中间件终止链路必须 `c.Abort()`

Hertz 的引擎是 `ctx.Next(c)` → 内部 for 循环执行**整条链**。
中间件只 `return` 不会拦住后面的路由处理器 ⇒ 必须 `c.Abort()`。
（曾因此出现：静态文件先被正确伺服，随后 SPA 路由处理器把响应覆写成 501。）

### 2.7 MySQL DSN 必须转换 + `parseTime=true`

原配置是 JDBC URL，GORM 两种驱动的 DSN 语法完全不同：

```
jdbc:mysql://host:port/db?opts      → user:pass@tcp(host:port)/db?opts
jdbc:postgresql://host:port/db?opts  → host=… port=… user=… dbname=… sslmode=prefer（值按 libpq 规则引号转义）
```

且 MySQL 驱动默认把 DATE/DATETIME 当字节返回，**必须开 `parseTime=true`**，
否则 GORM 扫进 `*time.Time` 报 `unsupported Scan`。

### 2.8 整型软删除

原库 `deleted TINYINT`，GORM 内置软删除只有 `gorm.DeletedAt`（时间戳列）。
⇒ `pkg/db/softdelete.go` 按 GORM 的字段级子句契约自己实现一套
（`QueryClauses` / `UpdateClauses` / `DeleteClauses`），
语义与 `gorm.DeletedAt` 一致，只是零值/删除值换成 0 / 1。

注意：把 DELETE 改写成 UPDATE 需要 `AddClauseIfNotExists(clause.Update{})` +
用 Update 回调重建 SQL，漏了这两行会变成**真删除**。

---

## 3. 目录结构

```
kubuddy/
├── idl/
│   ├── <域>.thrift            生成的 thrift IDL（**每域一个文件**，hz 逐个消费）
│   └── routes.meta.json        路由元信息（key / 合并段 / 正则段 / raw body）
├── tools/
│   ├── extract_api.py          Java → 路由表 + MCP 工具表
│   ├── gen_thrift_idl.py       路由表 + DTO → thrift IDL（按域拆）
│   ├── dommap.py               类型 → 域 的映射（从**生成物**反查）
│   ├── patch_handlers.py       hz 胶水层 → 统一派发
│   ├── migrate_model_imports.py 手写代码的限定符按域归位
│   ├── gen.sh                  一键全流程
│   └── templates/main.go.tmpl  入口模板（防 hz 覆盖）
├── model/<域>/                hz 生成的模型（14 个域 / 316 个结构体）
├── router/<域>/               hz 生成的路由注册（合计 184 条）
├── biz/
│   ├── handler/<域>/          胶水层（由 patch_handlers.py 改写）
│   └── service/                业务实现（不被重新生成冲掉）
├── pkg/
│   ├── auth/                   JWT(RS256) / HMAC 签名 / 密钥自举
│   ├── config/                 配置（oekit/core/config 严格加载 etc/config.yaml；env 覆盖兼容）
│   ├── db/                     GORM 实体 + 连接 + 整型软删除
│   ├── ddl/                    **原始 DDL 脚本**（mysql/postgre 双轨）+ 执行器
│   ├── errs/                   KuboardException 语义
│   ├── middleware/             请求ID / 恢复 / 跨域 / 认证
│   ├── response/               响应信封
│   ├── static/                 静态资源 + SPA 兜底
│   └── sysconf/                系统配置（kb_system_config）
└── test/                       端到端测试（真实 MySQL / PostgreSQL）
```

---

## 4. 数据层：复用原始 DDL

`pkg/ddl/` 下是**原封不动**的 `mysql/` 与 `postgre/` 脚本 + `script-list.yaml`
（与原 `cn.kuboard.ddl.DdlService` 同一套执行逻辑：按 sqlMode 选目录、
按 `;` 切分语句、重复执行靠幂等白名单跳过）。

最终 schema = install + 32 个 upgrade 脚本 = **20 张表**：

```
kb_system_config  kb_u_user  kb_u_group  kb_u_user_group  kb_u_role  kb_u_group_role
kb_cluster  kb_cluster_sync_task  kb_cluster_sync_task_log  kb_cluster_sync_data
kb_mcp_change_plan  kb_mcp_change_plan_step  kb_u_oidc_session
kb_instance_runtime  kb_backup_record  kb_u_key_secret  kb_license
kb_helm_chart_repo  kb_jwt_blacklist  kb_cluster_sync_data_deleted
```

实测（`go test ./test/ -run TestDDLApply`）：

* MySQL 8 ✅ 20 张表建好，初始 admin 用户/组/角色就位，**二次执行幂等**
* PostgreSQL 15 ✅ 同上

---

## 5. 已验证的功能

| 能力 | 验证方式 | 结果 |
|---|---|---|
| 184 条路由注册 | `router_gen.go` 计数 + 启动日志 | ✅ |
| DDL 建库（MySQL/PG 双轨） | 真实容器 e2e | ✅ 幂等 |
| 整型软删除 | 真实 MySQL | ✅ 默认隐藏 / Unscoped 可见 |
| 登录 | `POST /api/login.kuboard.cn/v4/login`（`*.kubuddy.cn` 双轨等价） | ✅ 签发 RS256 JWT，claims 与原实现一致（`iss=self` `sub` `jti` `un` `source`）|
| 密码错误 | 同上 | ✅ 401 + 累加 `password_try_count` |
| Bearer 认证 | `Authorization: Bearer <JWT>` | ✅ 解析进 context |
| 响应信封 | 所有接口 | ✅ `{code,message?,data?,timestamp}` |
| SPA 兜底 | 深路由 / 静态资源 / 含点号缺失 | ✅ 200 / 200 / 404 |
| 前端构建 | `vue-tsc --noEmit` + `vite build` | ✅ |

---

## 6. 运行

```bash
# 后端：默认读取 etc/config.yaml（完整配置项与默认值见该文件；未知键严格拒载）。
# 既有环境变量注入仍兼容（env 命中即覆盖文件，例：SERVER_PORT=19090）。
go run .

# 或用 -config 指定其它路径
go run . -config /path/to/config.yaml

# 前端（开发）
cd ../kubuddy-frontend && pnpm dev:ele     # :5173，已配 /api 等代理
```

默认管理员：`admin` / `Kuboard123`（来自原始 `2-init-data.sql` 的 BCrypt 口令）。

> ⚠️ **这只是本地/首启默认值，部署到任何可被他人访问的环境后必须立刻轮换**：
> 登录后走 `POST /api/login.kuboard.cn/v4/login-update-password`（口令要是 Base64），
> 或直接用 `tools/rotate_admin_password.py`。轮换后口令只放本机凭据文件
> （`~/kuboard/.credentials/kubuddy-admin-prod-home`，0600），**不要写回仓内**，也不要写进探针脚本 ——
> `tools/_probe_keys.py` 现在从 `KUBUDDY_ADMIN_PASSWORD` 或该凭据文件读。

> **哪些该叫 kubuddy、哪些保持 kuboard**
>
> **对外品牌面**（产品名、仓名、路径、二进制、文档、内部标识符）一律 KuBuddy：
> 三个仓 `kubuddy-service` / `kubuddy-frontend` / `kubuddy`、服务端二进制
> `kubuddy`、前端目录 `../kubuddy-frontend`；**内部代码命名**（Go 标识符、
> 前端类型/组件/i18n 键）也统一为 kubuddy。
>
> **上游派生名与对打取值**保持 kuboard —— 它们是**关于上游的事实**，改了会失配：
> 上游 Java 包与类名（`cn.kuboard.*`、`KuboardResponse`、`KuboardUser` 等生成物
> 类型名）、对打路由段 `*.kuboard.cn`、终端欢迎标记 `[WelcomeKuboard]`、
> `scopeType` 的取值 `kuboard`、Spring 校验对象名（`kuboardUser` 等）。
>
> **运行态与部署事实**保持原样 —— 改了会打断在跑的部署或对打数据：
> K8s namespace `kuboard`、容器内 `/app/bin/kubuddy-service`、**数据库名与库账号 `kuboard`**
> （Deployment 名与镜像内二进制名 2026-12-06 改为 `kubuddy-service`；Service 名仍为 `kuboard`、
> NodePort 30893/30894 不动；PVC 现役名 `kuboard-app-v3`（v1/v2 随节点宕机事故迁移，见部署清单））
> （与 `deploy/*/00-mysql.yaml` 的 `MYSQL_DATABASE`/`MYSQL_USER` 一致）、
> 对打契约里的 `*.kuboard.cn` 路径与 `kb_` 表前缀。
>
> 数据库名/账号是**部署事实**不是品牌面：本地换个别名也能跑，但要与部署清单、
> `pkg/config/config.go` 的默认值对得上，否则「本地能起、部署起不来」。
> 口令同理 —— 上面的 `Kuboard123` 是**本地默认**（config.go 默认值），
> 部署清单里用的是 `<SET-AT-DEPLOY-TIME>`。

---

## 7. 机器凭据（REST 只读面）与健康探针

### 7.1 `<AK>.<SK>` 机器凭据（默认关闭）

平台侧（无人值守）要用机器身份调 REST 只读面。原版对拍契约里「AK.SK 打普通 API
一律 401」是**黄金事实**（819 例黄金矩阵的一部分）⇒ 因此本仓把机器凭据做成
**显式开关**，默认关闭：

| 环境变量 | 取值 | 效果 |
|---|---|---|
| `AUTH_ACCEPT_ACCESS_KEY` | 未设置 / `0` / 其它值 | **默认**：AK.SK 打普通 API 仍 401（与原版逐字节一致） |
| `AUTH_ACCEPT_ACCESS_KEY` | `1` / `true` / `yes` / `on` | 允许 AK.SK 调 **只读** REST 面 |

开关打开后的口径：

- **只放行读方法**（`GET` / `HEAD`）—— 写路径仍必须人类 JWT ⇒ 机器凭据拿不到写能力；
- **只放行资源面**（`/api/**`（登录域除外）与 `/k8s-api/**`）—— 登录域是人类流程；
- 凭据解析复用现成的 `pkg/auth.ResolveAccessKey`：AK 走 id 索引 + SK 常量时间比较 +
  过期校验 + `status='active'` ⇒ **过期 / 吊销 / 秘钥不符一律拒绝**；
- 身份与权限走**同一条链**：解析出的用户进 context，RBAC（`apiRBACGate`）与账号级
  踢出判定照常生效 ⇒ 机器凭据**不获得任何额外权限**；
- 审计按 `access_key_id` 落库（`audit` 表既有字段与解析器，REST 与 MCP 共用）。

```bash
# 打开机器凭据（只读面）
AUTH_ACCEPT_ACCESS_KEY=1 go run .
```

### 7.2 健康探针（落 19095 独立端口）

主端口的路径集合是**对拍契约面**（`/actuator/health` 必须 404、`/healthz` 必须返回
index.html）⇒ 新增任何路径都会落进契约闸的判定 ⇒ 探针落 **19095**（与既有
`/healthz` 同款安全落点）：

| 端点 | 端口 | 语义 | 依赖判定 |
|---|---|---|---|
| `GET /healthz` | 19095 | **存活**（liveness） | 无（静态 `{"status":"ok"}`） |
| `GET /readyz` | 19095 | **就绪**（readiness） | DB 必查；Redis 仅在启用 Redis 通道时查 |

- 依赖不可用 ⇒ `/readyz` 返回 **503**（不进流量，但进程留着 ⇒ 依赖恢复后无需重启
  即自动恢复就绪）；
- liveness 保持静态 ⇒ 依赖故障**不**触发重启（避免重启风暴）；
- `deploy/k8s-home/10-kuboard.yaml` 已接线两个探针（均打 19095 的具名端口）。

`/readyz` 响应体：

```json
{"status":"ready","checks":{"database":"ok","redis":"ok"}}
```

### 7.3 SSE 事件流（断点续传）

`/k8s-ws/sse/{clientId}`（WebSocket，落 19095 独立端口，与探针同端口）推变更计划
事件。事件帧在原版字段**之后**追加两个扩展字段（原版字段的相对顺序与取值不变）：

| 字段 | 语义 |
|---|---|
| `seq` | 该 topic 上的**单调递增**序号（发布侧分配；Redis 通道用 INCR 保证跨实例唯一） |
| `eventId` | 事件的**全局唯一** ID（原版 `id` = `plan-{event}-{planId}` **不唯一** ⇒ 消费侧无法幂等入库） |

客户端断线重连时携带游标（握手 URL `last_seq=N`，或订阅指令带 `sinceSeq`）⇒ 服务端
补发中断窗口内的事件；补发**之前**先发一帧 `sse_replay_status`，其中 `truncated=true`
时带 `missingFrom`/`missingTo` 缺口区间 ⇒ 消费侧据此触发全量快照对齐，而不是静默错位。

⚠️ **多副本部署必须用 Redis 通道**：memory 模式的历史在**进程内** ⇒ 客户端换副本即
补不到事件；Redis 通道的历史在 Redis List ⇒ 任意副本都能补发同一份。

完整协议、缺口语义与约束见 `docs/sse-resume.md`。

---

---

## 8. 差分测试台（与原版对打）

原版后端可直接用 Docker 跑起来（镜像是 arm64 原生）：

```bash
docker run -d --name kuboard-orig -p 19080:80 \
  -e DB_DRIVER=com.mysql.cj.jdbc.Driver \
  -e DB_URL='jdbc:mysql://host.docker.internal:13306/kuboard_orig?serverTimezone=GMT%2B8' \
  -e DB_USERNAME=kuboard -e DB_PASSWORD=Kuboard123 \
  swr.cn-east-2.myhuaweicloud.com/kuboard/kuboard:v4
```

差分扫描（**同一请求打两边，比 HTTP 状态 + 响应体**）：

```bash
./tools/diff.sh                      # 全量只读路由
./tools/diff.sh --only ClusterCacheController
```

用例集直接从 `idl/routes.meta.json` 生成 ⇒ **新增路由自动纳入比对**。

交叉验证（前后端互换）：

```bash
# A：我的前端 + 原版后端
python3 tools/serve_cross.py --static ../kubuddy-frontend/apps/web-ele/dist --api http://127.0.0.1:19080 --port 19101

# B：原版前端 + 我的后端
STATIC_LOCATIONS=/path/to/app-extracted/public SERVER_PORT=19091 ./kubuddy
```

### 差分抓出来的 8 个反直觉契约

这些都是单测/编译**发现不了**的：

| # | 契约 |
|---|---|
| 1 | **登录密码是 Base64 编码的**（原版 `Base64.getDecoder().decode(password)`），传明文必失败 |
| 2 | 登录失败返回 **HTTP 500**（`BadCredentialsException`），不是 401；密码过期时 message 改为「密码已过期」 |
| 3 | Spring **默认不匹配尾斜杠**：`@GetMapping("")` ⇒ 路径无尾斜杠，`/api/x/` 返回 404（Hertz 默认 301 ⇒ 须 `WithRedirectTrailingSlash(false)`） |
| 4 | 参数缺失/静态资源不存在 ⇒ **RFC 7807 ProblemDetail**（`{"type":"about:blank",...}`），不是 KuboardResponse |
| 5 | SPA 正则 `/{path:[^\\.]*}` ⇒ **路径含点即不匹配**（`/api/auth.kuboard.cn/...` ⇒ 404） |
| 6 | 未认证访问 API ⇒ 401 + KuboardResponse + `WWW-Authenticate: Bearer` |
| 7 | 菜单里 K8s 资源默认隐藏由 **`ConfigMenu.disabledResources`**（21 项）决定，不是 `coreResource`；且**无 auth 但有子节点**的菜单项，子节点全隐藏则自己隐藏 |
| 8 | `cluster-cache/cache-resources` 只返回 **32 项**（原版自己的缓存子集），不等于 menu-k8s.yaml 的 56 项 |

---

## 9. 当前进度

| 指标 | 值 |
|---|---|
| 路由总数 | 184（IDL 全量注册；以 `router/routes.golden.txt` 行数为准） |
| 已实现并**逐字段对齐原版** | login / login-menu / login-get-profile / login-password-policy / login-todo-list / login-backup-reminder / cluster-cache（17 个）/ cluster 列表 / anonymous（2 个） |
| 只读路由差分一致率 | 38 / 93（其余为未实现，返回 501） |
| 交叉验证 | 原版前端 + 我的后端：登录成功、菜单一致、待办正确渲染、**控制台零报错** |

未实现的路由统一返回 `501 该接口尚未实现: Ctrl.method`，便于对照 `analysis/api-map.json` 逐条推进。


| 批次 | 内容 | 状态 |
|---|---|---|
| A | Anonymous/login-config、RBAC 权限判定、MFA | 进行中（登录/菜单/资料/待办已完成） |
| B | 用户/用户组/角色/组角色 CRUD | 待办 |
| C | 集群纳管 + client-go 工厂 + 集群缓存 + 同步任务 | 待办 |
| D | `/k8s-api/**` 代理、node/proxy/shell/cd/vue | 待办 |
| E | Helm（28 条）+ Helm Market | 待办 |
| F | MCP 服务端：41 个工具 + 危险等级/dryRun/作用域 + plan 审批流 | 待办 |
| G | system-config、audit、diagnostics、license、backup、SSE | 待办 |

未实现的路由会返回 **501**（`该接口尚未实现: Ctrl.method`），
便于对照 `analysis/api-map.json` 逐条推进。

---

## 10. 列表排序与平台增量拉取语义（ISSUE-25）

**服务端保证**：所有列表排序都追加**唯一 tiebreaker**（主键 `id`）⇒ 列表是**全序**
（同时间戳记录的相对次序确定）。

| 列表 | ORDER BY |
|---|---|
| 变更计划列表 `GET /api/mcp.kuboard.cn/v4/change-plans` | `create_time DESC, id ASC` |
| 审计事件列表 `GET /api/audit.kuboard.cn/v4/audit-event` | `req_time DESC, id ASC`（白名单排序时 `<列> <方向>, id ASC`） |
| 审计修订历史 / 会话汇总 | `req_time DESC, id ASC` / `end_time DESC, session_id ASC` |
| 集群同步任务日志 | `create_time DESC, id ASC` |

**平台侧增量拉取协议**（不漏不重）：

1. 记下上次拉到的**最新一行**作为水位 `(create_time, id)`；
2. 本次从第 1 页往后翻，**遇到水位行即停** ⇒ 停线以上就是本轮增量；
3. 同一 `id` 只认第一次 ⇒ 翻页途中并发写入造成的重复被吃掉。

**为什么不给 REST 加游标参数**：主端口的路径/参数集合是**对拍契约面**（§7.2 首段），
819 例黄金对拍在外部环境跑（本仓无对拍执行器）⇒ 无法在本轮核验新增参数是否破坏契约面；
issue #25 的判据允许「游标翻页接口**或**语义声明」⇒ 本轮走语义声明路线，
**对外参数、响应结构、`pageNum/pageSize` 默认值（1/10）与 `pageSize ≤ 100` 校验全部不变**。

完整契约与边界见 `docs/paging-semantics.md`。

### 10.1 审计对外查询接口（ISSUE-27，落 19095）

审计事件表**按月分表**（`kb_audit_event_<yyyyMM>`）⇒ 平台按单一表名同步会随月份切换而失效。
平台侧专用接口 `GET /audit/events`（**19095 独立端口**，不在 819 例对拍矩阵内）把物理分表
收进服务端：时间范围 + **游标翻页**返回事件，**平台不需要知道表名、不需要知道表何时存在**；
每条事件带**跨月唯一**的 `eventId`（UUID），平台按它幂等入库。

- 端点：`GET http://<host>:19095/audit/events?startTime=...&endTime=...&limit=100&cursor=...`
- 鉴权：`Bearer <JWT>` 或 `Bearer <AK>.<SK>`（后者需 `AUTH_ACCEPT_ACCESS_KEY=1`）+ 审计读权限
- 主端口的审计列表 `GET /api/audit.kuboard.cn/v4/audit-event` **行为不变**（仍是对拍契约面）
- 分表生命周期（月表创建时机 / 跨月写入落哪张表 / 保留期）与游标契约见
  `docs/audit-table-lifecycle.md`

## 11. MCP 机器可读工具清单（ISSUE-26）

平台的「MCP 网关 / 工具注册中心」路线要能**不建立 MCP 会话**就枚举工具面，而运行时的
`tools/list` 是**逐用户裁剪**的（白名单 → RBAC → capability 门 → 审批门，四道）⇒ 没有一份
稳定、机器可读、可按 tag 取的全量清单面。

`docs/mcp-tools.json` 就是这份清单：

- **单一真相**：由 `pkg/mcp/manifest.go` 从**运行时注册表**（`mcp.Tools` + `mcp.PlanOnlyTools`）
  直接构造 ⇒ 每个工具的 `name` / `description` / `inputSchema` 与 `tools/list` **逐字段一致**
  （不是手抄的第二份清单）。
- **逐工具标注**（全部可推导，零手抄表）：

  | 字段 | 含义 | 来源 |
  |---|---|---|
  | `annotations.readOnlyHint` | 是否只读 | 非写工具为 true |
  | `kubuddy.kind` | `read` / `write` | `mcp.Tool.PlanOnly`（本仓对「写工具集合」的定义） |
  | `kubuddy.requiresApproval` | 是否必须经 plan 审批流 | 同上 |
  | `kubuddy.dangerLevel` | `LOW`/`MEDIUM`/`HIGH` | `mcp.ToolMeta.DangerLevel` |
  | `kubuddy.dryRunSupported` | 是否支持 dryRun 预演 | `mcp.ToolMeta.DryRunSupported` |
  | `kubuddy.visibility.*` | 可见性条件（scope/apiGroup/resource/verb/skipRbac） | `mcp.ToolMeta` |
  | `kubuddy.visibility.capabilityFeatureKey` | capability 门判定键 | `mcp.CapabilityFeatureKey`（与运行时门同源） |

- **官方 schema 形态**：`tools[]` + `inputSchema`（JSON Schema）⇒ 通用 MCP 客户端/网关可直接消费。
- **按 tag 取**：`https://raw.githubusercontent.com/yi-nology/kubuddy-service/<tag>/docs/mcp-tools.json`
- **CI 门禁**：改了工具没重生成清单 ⇒ `pkg/mcp` 的 `TestManifestMatchesCommittedFile` 判红
  （入库文件与现算结果按**字节**比对；跑在 `make test` ⇒ CI 门禁）。
  重生成：`make mcp-manifest`（等价于 `go run ./tools/mcpmanifest -out docs/mcp-tools.json`）。

⚠ 清单是**全量**注册表（含被审批门藏起的写工具），运行时 `tools/list` 是它的**逐用户子集**；
平台侧按 `kubuddy.visibility` / `requiresApproval` 自己裁剪，而不是靠试调用去探。

## 12. Nacos 服务注册与发现（ISSUE-15）

平台要按**服务名**发现 kubuddy 实例（滚动更新摘除、换址不改配置），此前本仓零注册发现面。

- **接入面**：`github.com/oekit/bootstrap/nacos`（**嵌套模块** ⇒ 根包保持零 Nacos 依赖，
  nacos-sdk-go v2 的 60+ 三方模块被隔离在嵌套模块内）+ `github.com/oekit/registry/nacos`
  的配置类型；接线是 `nacos.WithNNS(cfg, port, nil)` **一个选项**。
- **零副作用**：未配置 `NACOS_ADDR` ⇒ **不挂 NNS 组件** ⇒ 本地开发 / 无 Nacos 环境
  不连 Nacos、不注册、不反注册。
- **时序由组件保证**：注册等就绪门（`app.Ready()`，本仓由 `hertz.WithOnReady` 触发）；
  关停按**注册逆序**释放 ⇒ **nns-deregister → server.Shutdown**（反注册先于 server 关闭）。
- **配置面**（env tag，仓内既有纪律：env > 文件 > 默认）：

  | env | 默认 | 含义 |
  |---|---|---|
  | `NACOS_ADDR` | 空（= 不启用） | Nacos 地址 host:port |
  | `NACOS_NAMESPACE_ID` | `dev` | namespace，**按环境隔离** |
  | `NACOS_SERVICE_NAME` | `kubuddy-service` | 注册到 NNS 的服务名（平台按此名发现） |
  | `NACOS_GROUP` | `DEFAULT_GROUP` | 注册分组 |
  | `NACOS_CONTEXT_PATH` | 空 | 反代 context path（如 `/nacos`） |
  | `NACOS_GRPC_PORT` | 空 | NodePort 形态下的 gRPC 端口覆写 |
  | `NACOS_USERNAME` / `NACOS_PASSWORD` | 空 | 注册中心凭据（**不进日志**） |

- **数据面边界**：本仓只做**服务注册与发现**；配置中心面（dataId 拉配置 + 热更 +
  prod 强校验）是 issue #16 的范围 ⇒ `NacosBootstrap()` 里 **DataId 刻意留空**，两单不混。

## 13. 对内 RPC 面（Kitex）与 rpcx 客户端包（ISSUE-14 / #29）

平台的服务间调用纪律是「Kitex + oekit NNS 发现名、禁止 HTTP 直连」⇒ 本仓除
HTTP 面外，另开一个**只读**的 Kitex RPC 面，并随仓提供 `rpcx/` 客户端包
（平台侧消费方引它，先例 fuxi_engine/rpcx、octopus/rpcx）。

- **契约**：`idl/rpc/kubuddy.thrift`（`namespace go kubuddyrpc`，service
  `KubuddyRPCService`）—— 集群列表 / 集群详情 / 资源查询 / 变更计划列表 /
  变更计划详情。**只读面**：写操作（导入/删除集群、审批/回滚计划）不在本契约内。
  生成产物 `kitex_gen/kubuddyrpc/**` 入库。
- **载荷口径**：每个对象既有**类型化常用字段**，也有 `payloadJson`（REST 面原文
  JSON，字段序对齐原版 Jackson）⇒ 平台按字段消费，也可在契约跟进 REST 演进前先读
  全量载荷。
- **一份实现，两个面**：REST 与 RPC 调**同一套**业务核（`biz/service/rpc_query.go`）
  ⇒ 不会漂移；REST 面的状态码 / 文案 / 字段序逐字不变，由**逐字节相等**的用例钉住。
- **服务身份**：**机器 API Key（AK.SK）**，与 REST 面同一套凭据表
  （`kb_u_key_secret`）⇒ 不引入第二套身份体系；凭据经 RPC metadata 传递
  （`x-kubuddy-access-key`）；缺/无效 ⇒ 401 业务错误，不静默放行。变更计划类接口
  按**凭据归属的用户**做 owner 校验（与 REST 面同口径）。
- **发现**：NNS **分名注册** —— HTTP 端点 `kubuddy-service`、RPC 端点
  `kubuddy-rpc`（NNS 的 Instance 是单端口模型，两个端点各占一个名字）。
  **端口随实例元数据下发 ⇒ 消费方无须写死端口**。

  | env | 默认 | 含义 |
  |---|---|---|
  | `SERVER_RPC_PORT` | `9091` | Kitex RPC 端点监听端口（**不是** 9090） |
  | `NACOS_RPC_SERVICE_NAME` | `kubuddy-rpc` | RPC 端点的 NNS 服务名 |

- ⚠️ **为什么 RPC 不是 9090**：本仓的 HTTP 主端口**就是 9090**（SERVER_PORT 默认值、
  部署清单、探针口径与 **819 例黄金对拍矩阵**全部锚在 9090）⇒ 同进程不能在 9090
  再起第二个 listener ⇒ RPC 落独立端口 9091，主端口路由与对拍契约**零变化**。
- **客户端包** `rpcx/`：`DiscoveryName` + `DefaultFallbackAddr` +
  `WithNNS` / `WithFallbackAddr` / `WithRPCTimeout` / `WithAccessKey` +
  `NewClient`。服务发现经 oekit NNS；直连仅限本地 / port-forward / 联调冒烟。

## 14. 出站 apiserver 的熔断 / 安全重试 / trace 透传（ISSUE-30）

平台要求 kubuddy 的**出站**调用也有统一的服务治理口径。方向上先划清：
**kubuddy → apiserver 是外部集成面**（apiserver 不是注册到 NNS 的服务，是用户导入的集群）
⇒ 登记 mesh 白名单、**不走 NNS**；**平台 → kubuddy** 才走 NNS（见 §12 / §13）。

- **熔断判据（相对原版 Java 的行为变更）**：原版只把传输层 IO 异常记为失败、
  HTTP 非 2xx 一律不熔断；本单按 issue 口径改为「**4xx 不计失败、5xx/网络错误计失败**」。
  - 网络错误 ⇒ 计失败；5xx ⇒ 计失败（**响应原样交回调用方**，不改写成 error ⇒
    调用方的状态码 / 文案 / 语义逐字不变）；4xx ⇒ **既不计失败、也不复位**；
    2xx / 3xx ⇒ 成功复位。
  - ⚠ **偏离声明**：同一集群 5 分钟内连续 3 次 5xx ⇒ 该集群后续请求 fast-fail 5 分钟
    （此前不会）。819 例黄金对拍矩阵是本地/手工台架（不在 CI）⇒ 对拍需在 apiserver
    健康时进行。
- **换实例重试**：只对**只读请求**（GET/HEAD/OPTIONS）重试，写操作
  （POST/PUT/PATCH/DELETE）**不自动重试**（重放会产生重复副作用）。5xx / 429 /
  网络错误触发；重试用尽后**仍把真实响应交回调用方**。「换实例」= 重新建连
  （重试那次不复用旧连接）⇒ apiserver 是多 IP 域名时自然落到另一个实例。
- **trace 透传**：出站请求起 client span 并注入 traceparent（未初始化 tracing 时
  全局 tracer/propagator 是 noop ⇒ 零开销跳过）。链路层序：
  **熔断 → trace → 重试 → 底层传输**（熔断在最外层 ⇒ 熔断按**逻辑调用**计失败，
  重试不放大计数）。
- **连接池与超时可配**（原先写死在 client.go）：

  | env | 默认 | 含义 |
  |---|---|---|
  | `KUBOARD_OUTBOUND_MAX_IDLE_CONNS_PER_HOST` | `10` | 每 host 最大空闲连接数 |
  | `KUBOARD_OUTBOUND_MAX_CONNS_PER_HOST` | `0` | 每 host 最大连接数（0 = 不限） |
  | `KUBOARD_OUTBOUND_IDLE_CONN_TIMEOUT` | `90s` | 空闲连接回收时间 |
  | `KUBOARD_OUTBOUND_CONNECT_TIMEOUT` | `10s` | 连接建立超时 |
  | `KUBOARD_OUTBOUND_RETRY_MAX` | `1` | 只读请求额外重试次数（0 = 关闭重试） |
  | `KUBOARD_OUTBOUND_RETRY_BACKOFF` | `200ms` | 重试退避基数（线性） |

  ⚠ 默认值与改动前**逐字一致**（除新增的重试能力）⇒ 不配 env 时行为零变化。
  ⚠ `0` 是合法值（关重试 / 不限连接数），「未配置」用**负值**表达。

## 15. 基础设施配置接入 Nacos 配置中心（ISSUE-16）

平台环境配置统一走 Nacos（dataId 口径 + prod 强校验）。本仓把**基础设施配置**
（HTTP 端口 / 日志级别 / 探针端口 / 请求超时 / DB 连接参数 / Redis 连接参数）交给
配置中心托管；**DB 内的业务系统配置**（登录策略、菜单等）**保持现状不动** —— 那是
对齐原版的契约面（sysconf 从 `kb_system_config` 读）。

- **托管面 = 类型白名单**（`pkg/config/nacos_config.go` 的 `InfraOverrides`）：
  远端 YAML 里的 `db_password` / `redis_password` / jwt 密钥等键**不会被解析**
  （yaml.v3 忽略未知键）⇒ 敏感值不可能从配置中心进入进程
  ⇒ 判据 5「敏感值不以明文写入 Nacos」由**类型**保证，不靠约定。
- **dataId 命名**：`<svc>[-prod].yaml` ⇒ `kubuddy.yaml`（非 prod namespace）/
  `kubuddy-prod.yaml`（prod namespace）；可用 `NACOS_DATA_ID` 显式覆盖。
- **prod 强校验**：prod namespace 下 dataId 必须带 `-prod` 后缀，否则**启动
  fail-fast**（不用 dev dataId 起 prod 实例）。
- **热更**：Listen 监听变更 ⇒ 日志级别与 DB 连接池上限**立即生效**；端口 / DSN /
  Redis 节点改了**需重启**（只记 WARN 说明，不静默丢弃）。
- **失败回落**：连不上 / 拉取失败 / 解析失败 ⇒ **保留本地配置**并 WARN，不阻断启动。

  | env | 默认 | 含义 |
  |---|---|---|
  | `NACOS_DATA_ID` | 按 namespace 推导 | 配置中心 dataId |
  | `LOG_LEVEL` | （空） | 日志级别（也可由 Nacos 托管） |
  | `LOGSTREAM_PORT` | `19095` | 独立端口（日志流 / exec / SSE / 探针 / metrics） |

模板：`deploy/nacos/kubuddy.yaml`（dev）、`deploy/nacos/kubuddy-prod.yaml`（prod）。

## 16. 指标与链路面接入平台可观测口径（ISSUE-17）

平台的可观测口径 = **oekit/metrics**（Prometheus）+ **OTel 链路**（OTLP）。本仓
此前只有 19095 端口上的**手写少量计数**，链路为零。

### 指标面

- 指标注册到 `oekit/metrics` 的**自定义 Registry**（与平台 5 服务同款抓取面）；
  通用收集器（go / process / build_info / start_time）由 `metrics.Init("kubuddy")` 补齐。
- ⚠ **既有指标名逐字保留**（`kubuddy_sse_active_connections` 等 5 个）⇒ 平台既有
  看板 / 告警不破（只是从手写文本迁到正规 Collector）。
- 新增平台口径指标面：

  | 指标 | 类型 | 含义 |
  |---|---|---|
  | `kubuddy_http_requests_total` | counter | 入站请求计数（method/route/status） |
  | `kubuddy_http_request_duration_seconds` | histogram | 入站请求耗时（**分位由此派生**） |
  | `kubuddy_db_pool_connections` | gauge | DB 连接池水位（open/idle/max/wait_count） |
  | `kubuddy_redis_pool_connections` | gauge | Redis 连接池水位（total/idle/wait_count） |
  | `kubuddy_cluster_sync_clusters` | gauge | 集群缓存水位（按健康状态分桶） |
  | `kubuddy_cluster_sync_last_success_timestamp_seconds` | gauge | 集群同步最近成功时间 |
  | `kubuddy_apiserver_requests_total` | counter | 出站 apiserver 调用（cluster/result） |

- ⚠ **抓取面只在 19095 独立端口**（主端口不能新增路径 ⇒ 对拍契约零影响）。
- 抓取配置示例：

  ```yaml
  # kube-prometheus-stack 的 ServiceMonitor（等价物）
  apiVersion: monitoring.coreos.com/v1
  kind: ServiceMonitor
  metadata:
    name: kubuddy
    namespace: monitoring
  spec:
    selector:
      matchLabels:
        app: kubuddy
    endpoints:
      - port: metrics        # ⚠ 19095 独立端口（不是主端口 9090）
        interval: 30s
        path: /metrics
  ```

  ```yaml
  # 原生 Prometheus scrape_config
  scrape_configs:
    - job_name: kubuddy
      scrape_interval: 30s
      static_configs:
        - targets: ['kubuddy.kuboard.svc.cluster.local:19095']
  ```

### 链路面

- ⚠ **默认不启用**：未配置 `KUBOARD_OTEL_ENDPOINT` ⇒ 不装 provider、不连 collector
  ⇒ 本地开发零开销（全局 tracer/propagator 仍是 noop ⇒ 出站 span 不产生、
  traceparent 不注入）。
- 启用后：入站 Hertz 走 `hertzotel`（**提取** traceparent ⇒ 跨服务传播的接收端）、
  出站 apiserver/Helm 走 `pkg/cluster` 的 `traceTransport`（**注入**）、
  DB 走 `gormotel`、Redis 走 `redisotel`、OIDC 出站走 `httpotel`。

  | env | 默认 | 含义 |
  |---|---|---|
  | `KUBOARD_OTEL_ENDPOINT` | （空 = 不启用） | OTLP 采集端 |
  | `KUBOARD_OTEL_INSECURE` | `true` | 跳过 TLS（生产设 false） |
  | `KUBOARD_OTEL_SAMPLE_RATE` | `1` | 采样率（0~1） |
  | `KUBOARD_OTEL_SERVICE_NAME` | `kubuddy` | resource 的 service.name |

---

## 17. 服务间对接 SDK（独立仓库 `kubuddy-sdk`）

平台 / 其他 Go 服务对接 kubuddy 的 SDK 在独立仓库：
[`yi-nology/kubuddy-sdk`](https://github.com/yi-nology/kubuddy-sdk)（多语言布局：共享
`spec/` 契约 + `go/`、`python/`、`java/`、`rust/` 语言目录；Go 模块
`github.com/yi-nology/kubuddy-sdk/go`，使用 `go/vX.Y.Z` 标签）。本仓不再内嵌 SDK 代码；
契约面变化时按该仓 `tools/sync-spec.py` 同步（RPC 生成代码内嵌于 `go/rpc/internal/kubuddyrpc/`）。

| 包（导入路径） | 对接面 | 鉴权 |
| --- | --- | --- |
| `github.com/yi-nology/kubuddy-sdk/go` | REST 主端口（9090）`/api/**`、`/k8s-api/**` + 19095 运维查询面（审计 / 探针 / 指标） | `<AK>.<SK>` 只读（需本仓 `AUTH_ACCEPT_ACCESS_KEY=1`）或人类 JWT |
| `github.com/yi-nology/kubuddy-sdk/go/mcp` | MCP `POST /mcp`（同 9090，JSON-RPC 2.0 + SSE，会话自动重建） | 只认 `<AK>.<SK>` |
| `github.com/yi-nology/kubuddy-sdk/go/rpc` | Kitex 只读 RPC（9091，NNS 名 `kubuddy-rpc`） | metadata `x-kubuddy-access-key` = `<AK>.<SK>` |

```bash
go get github.com/yi-nology/kubuddy-sdk/go@latest
```

安装、代码示例、错误 / 重试口径与 RPC 契约同步步骤见该仓
[README](https://github.com/yi-nology/kubuddy-sdk#readme)。

发布中心等服务只需核对特定 Deployment 和 Pod 时，请使用[独立的观察凭据](docs/deployment-observer.md)。
从 v0.5.0 起，可按调用方分别设置有效期和目标范围，并在轮换期间保留新旧两条授权。
