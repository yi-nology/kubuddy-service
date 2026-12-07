# 43 集群：原版 Kuboard ↔ 复刻 KuBuddy 逐页对拍（2026-12-07）

> 本轮参照物是 **43 集群上跑着的原版实例**，不是仓库里的上游源码：
>
> | 侧 | 入口 | 版本 | 说明 |
> | --- | --- | --- | --- |
> | 原版 | http://10.60.226.43:30895 | **v4.3.7.1**（登录页右上角版本号实测） | `kb-orig`（`kuboard/kuboard:v4`），与复刻同集群、同数据 |
> | 复刻 | http://10.60.226.43:30893 | 0.3.1（KuBuddy 产品版本） | 本仓 Go 后端 + vben 前端 |
>
> ⚠️ **口径前提**：复刻的对照基准写的是上游 **v4.3.3.0**（反编译产物），
> 而 43 上跑的是 **v4.3.7.1** ⇒ 两者之间**存在上游行为漂移**。
> 本轮发现的两处 API 差异（§2 的 D-2）就是这个漂移的证据，详见该条。

## 0. ⚠️ 参照物在 2026-12-05 被重新部署过（重要）

取证（原版活体，2026-12-07）：

| 观测点 | 2026-12-02 抓的金本 | 2026-12-07 活体 |
| --- | --- | --- |
| SPA 主包 | `assets/js/index-BKoGh5c-.js` | `assets/js/index-C3dCD8fH.js` |
| `GET /` 的 `last-modified` | `Sun, 29 Nov 2026 13:35:27 GMT` | `Sat, 05 Dec 2026 10:57:58 GMT` |
| 登录页版本号 | v4.3.7.1 | v4.3.7.1（**版本号未变**） |

⇒ **12-05 原版被重新部署过（新构建），但版本号仍是 v4.3.7.1** ⇒ 仓内 2026-12-02 抓的
819 例金本对**活体**已过期。实测漂移 **34/288 例（[anon] 子集）**，分两类：

| 类别 | 条数 | 性质 | 本轮处置 |
| --- | --- | --- | --- |
| `/api/` 域写方法的 **403 权限提示形态**变了 | 20 | **代码行为变更** | ✅ 已按活体对齐（D-9） |
| `/mcp`、`/mcp-subscriptions/**` 从「401 需 AK.SK」变成「404 MCP endpoint is disabled」 | 14 | **原版运行态**（MCP 被关） | ✅ 金本随之刷新（复刻本就一致） |

> ⚠️ MCP 那 14 条是**运行态开关**（运维可随时翻转），不是原版代码变更 ⇒ 金本已随之刷新，
> 但这一段在原版重新打开 MCP 后需要再刷一次。
> ⚠️ 另注：原版新构建还多出 `auth.kuboard.cn` 域的用户管理端点
> （`users/{uid}/reset-password`、`users/{uid}/unlock`、`users/{uid}/review-access-rule`），
> 复刻端**没有**这些端点 ⇒ 记为 **D-11（功能缺口，待决策）**，本轮未做。

## 1. 采集口径（沿用 2026-12-05 那轮）

1. **页面全集取运行时 vue-router**（`$router.getRoutes()`），不是静态路由文件；
2. **语言统一 zh**：原版 i18n 取 **`Accept-Language`**（不是 localStorage）⇒ 采集器必须给
   浏览器 context 设 `locale=zh-CN`，否则原版默认 en、复刻默认 zh，比出来全是文案差异；
3. **强判据**：表头逐字（去空白 + 品牌归一 `Kuboard|KuBuddy → BRAND`）、
   首行「操作」单元格整文本、行数；
4. **行操作只在两侧都有行时判**（公平口径，避免单边 0 行造成假差）；
5. 另采：工具栏按钮 / 页签 / 空态文案 / 分页文本 / 描述标签 / 可见文本段；
6. **单边 0 行必须定点复核**：原版对若干集群级资源默认**不渲染行**（原版「范围默认为空 ⇒
   不发列表请求」口径，见 2026-12-05 报告 §5.8/§5.12）⇒ 这类 0 行**不是缺陷**。

工具（新增）：

| 文件 | 作用 |
| --- | --- |
| `kubuddy-frontend/tools/kb_ab_capture.mjs` | 逐页结构指纹采集（运行时路由表 → 上表各维度） |
| `kubuddy-frontend/tools/kb_ab_diff.mjs` | 品牌归一后比对，输出 md + json |
| `kubuddy-service/tools/reset_admin_password_db.py` | 直写库重置 admin 口令（绕过「重置接口需 admin token」死循环） |
| `kubuddy-service/tools/probe/framing_cmp.py` | 响应头 / 交付形态矩阵（两实例对拍，20 例） |
| `kubuddy-service/tools/probe/anon_drift.py` | 活体实例 vs 归档金本的漂移量化（[anon] 288 例，无需 token） |

## 2. 差异清单（按本轮实际取证顺序）

### D-1 `login-config` 的 `userRespositoryWebhookUrl`：原版不出现该键，复刻输出空串 ✅已修

- **取证**：`GET /api/anonymous.kuboard.cn/v4/login-config` 两侧逐字段对比。
  原版响应里**没有** `userRespositoryWebhookUrl`；复刻有，且值为 `""`。
- **根因**：原版 Jackson `default-property-inclusion = NON_NULL` ⇒ null 字段不出现；
  复刻的 `ConfigLogin.UserRepositoryWebhookURL` 是普通 `string`（零值 `""`），
  `biz/service/anonymous.go` 直接 Put ⇒ 把 `""` 输出了。
- **修法**：响应层把「未配置」（空串）按 null 处理 ⇒ 键不出现；配了 URL 时照常输出。
  （不动 `ConfigLogin` 结构，避免波及 webhook 客户端与系统配置写回链路。）
- **验证**：新增 `biz/service/anonymous_login_config_test.go` 2 例；
  **变异验证**：去掉 `if` ⇒ 用例必红。

### D-2 登录端点 body 绑定失败：原版是**白标 500**，复刻是 400 ProblemDetail ✅已修

- **取证**（对照原版 v4.3.7.1 逐 body 实测）：

  | body | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | 语法错（`not-json` / `{bad`） | 白标 500 | 400 ProblemDetail |
  | `null` / 数字 / 字符串 / 数组 | 白标 500 | 400 ProblemDetail |
  | 字段类型不符（number 落在 string 字段） | 白标 500 | **401**（还多记一次口令错） |
  | 合法对象但字段值非法（缺 password / username 空） | 400 | 400（一致） |
  | 合法且齐全但口令错 | 401 | 401（一致） |

- **根因**：原版登录端点的 body **解析/类型绑定失败 ⇒ 未受控异常 ⇒ Spring 白标 500**；
  只有 `@Valid` 语义失败才是 400。复刻把 body 绑定失败统一当成
  `HttpMessageNotReadableException` ⇒ 400 ProblemDetail（ISSUE-053 的口径，
  那是按上游 **v4.3.3.0** 测的，对 v4.3.7.1 已漂移）。
  另外复刻的 `jacksonCoerceBody` 把 number 强转成 string，绕过了原版的类型失败。
- **修法**：新增 `biz/service/login_body_gate.go` —— `CheckLoginBody`（body 必须是
  **JSON 对象**且字段类型与 DTO 一致）+ `BindLoginBody`（失败按原版口径写白标 500，
  query 类型转换失败仍走 400 ProblemDetail）；handler 只剩一行转发。
- **验证**：新增 `biz/service/login_body_gate_test.go`（7 个子用例 + 1 正例）；
  **变异验证**：去掉 `CheckLoginBody` 调用 ⇒ 用例必红。

### D-3 Swagger/OpenAPI：原版有，复刻没有 ❌未修（待做）

- **取证**：原版 `GET /v3/api-docs` ⇒ 200（270KB，OpenAPI 3.1，title `Kuboard V4`）、
  `/swagger-ui/index.html` ⇒ 200；复刻两个路径都 **404**，
  且 `login-config.swaggerEnabled` 原版 `true` / 复刻 `false`。
- **根因**：`conf/config.yaml` 里 `kuboard.docs.enable-swagger: false`；
  Go 侧**根本没有实现 swagger**（`pkg/config` 只有 `SwaggerOn` 开关，
  没有 `/v3/api-docs` 路由）⇒ 直接翻开关会让接口宣称有 swagger、实际 404，更糟。
- **待做**：① 用 `idl/routes.meta.json` 生成 OpenAPI 文档并挂 `/v3/api-docs`；
  ② 落 `/swagger-ui/**` 静态资源（上游是 webjar 内置，集群内无外网 ⇒ 需随包带）；
  ③ `enable-swagger` 默认改 true，与原版一致。
  ⚠️ 这是一项独立工作量，**不在本轮**。

### D-4 `allowMultipleLogins`：原版 false / 复刻 true ⚠️环境差异，非代码缺陷

- **取证**：两侧 `login-config` 的该字段不同。
- **定性**：43 上复刻侧该值是**运维按部署文档手工改的**（避免多端登录互踢），
  原版侧保持 DDL 默认 false ⇒ **环境数据差异**，产品默认值两边一致，**不修**。

### D-5 登录页外框差异：原版有「顶部工具条 + 架构示意图」，复刻没有 ⏳已定性，待决策

- **取证**（免鉴权 DOM 逐层展开 + 原版产物源码 `assets/js/index-BciWXJO-.js`）：

  | 原版登录页结构 | 复刻 |
  | --- | --- |
  | `div.login-container` | — |
  | ├ `div.login-bg`（背景 SVG） | ❌ 无 |
  | ├ `div.login-toolbar`：版本号 / **主题切换**（system·light·dark 图标 radio）/ **语言下拉**（简体中文·English） | 仅版本号 |
  | ├ `div.login-architecture`：**架构示意图**（SVG 连线 + 卡片「系统 / UI / CI·CD / MCP / OpenAPI」） | ❌ 无 |
  | └ 右侧 `LoginForm`（logo / 标题 / 副标题 / 用户名 / 口令 / 重置 / 登录 / 底部链接） | ✅ 同构 |

  原版登录页共 **16 个 SVG、192KB** 的内联图形。
- **原「系统」那个 label 的真身**：采集时把主题切换的 `auto` 选项（中文「系统」）误读成
  「语言选择项」⇒ 实际是**深浅色主题切换**，不是入口选择器；「UI / MCP / OpenAPI」
  是架构示意图里的卡片标题（装饰），不是可点入口。
- **定性**：
  - 主题切换 + 架构示意图 = **设计面**差异（品牌展示层）。复刻侧登录页的既定形态由
    ISSUE-072 ⑱ 的门禁（`tools/kb_login_check.mjs`）固化：logo + 标题 + 副标题 +
    用户名/口令 + 重置/登录 + 底部链接 + 产品版本号 + **不得**出现 vben 模板广告语。
    ⇒ **本轮不移植 192KB SVG**（且要移植就得连原版的装饰一起搬）。
  - **语言下拉是功能缺口**：原版可在登录页直接切中/英文；复刻只认 `Accept-Language`
    ⇒ 登录页无法手动切语言。**待决策**：是否补。
  - 顺带：本轮采集器把 `Accept-Language` 定为语言来源，正是从这个差异里查出来的
    （原版 i18n 读 header，不读 localStorage）。

### D-6 免鉴权 API 契约抽查：12 条里 11 条逐字节一致 ✅

- `login-config`（除 D-1/D-3/D-4）、`branding`、`users`、`cluster`、
  `cluster-cache`、`list-nodes`、`system-config`、`audit-event`、
  `login-menu`、`helm/charts`、未知域、`cache-resources` ⇒
  状态码 + 信封 + 安全头逐条一致（401 未认证信封、404 ProblemDetail 形状均一致）。

### D-7 审计中间件遇 JSON `null` body ⇒ panic（复刻侧 500）✅已修

- **取证**：复刻 POST 端点带 body `null` 时返回 500，且日志出现
  `assignment to entry in nil map`（`biz/service/audit_write.go:588`）。
- **根因**：`auditBodies` 把 JSON `null` 解析成 nil map 后仍往里写 ⇒ Go 的
  「assignment to entry in nil map」panic。审计中间件在 handler **之前**执行
  ⇒ panic 变成 500 KuboardResponse，业务端点根本没被调用。
- **修法**：`auditBodies` 增加 `&& obj != nil` 守卫。
- **验证**：新增 `biz/service/audit_null_body_test.go`（2 例）；**变异验证**：去掉守卫 ⇒ 用例必红。

### D-8 业务信封的交付形态：`/api/` 写方法应为 Content-Length + **无 vary** ✅已修

- **取证**（原版活体，2026-12-07，逐条比 `content-type`/`content-length`/
  `transfer-encoding`/`vary`）：

  | 场景 | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | GET/OPTIONS 业务信封 | chunked + `vary: accept-encoding` | 同 |
  | GET 503（oidc） | chunked + `vary: accept-encoding` | 同 |
  | `/api/` 写方法业务错误（口令错 / 口令非 base64 / userSource 非法） | **Content-Length + 无 vary** | chunked + vary ❌ |

  ⇒ 判据是**方法/路径族**，不是状态码（GET 的 503 也带 vary；写方法的 4xx 不带）。
- **修法**：`pkg/response/response.go` 新增 `envelopeMode(c)`，按方法/路径族决定
  `ModeClose`（CL 交付、无 vary）/ `ModeChunked`（chunked + vary）。
- **验证**：新增 `pkg/response/envelope_framing_test.go`（3 例）；
  **变异验证**：去掉 `/api/` 写方法分支 ⇒ 2 例变红（已复跑确认）。
- **活体复验**：本机修复版 vs 43 原版 20 例响应头矩阵 ⇒ 除 HEAD 的 CL 口径（见 D-10）
  外全部一致，且 4 个写方法业务错误的 `content-length` **逐字节相同**（93/108/131/137）。

### D-9 `/api/` 域写方法的 403 权限提示：活体原版已换成新形态 ✅已修

- **取证**（原版活体，2026-12-07 16:24，匿名 POST `/api/cluster.kuboard.cn/v4/cluster`）：

  ```json
  {"message":"你的账号没有执行此操作的权限。需要「Kuboard 作用域」的 cluster.kuboard.cn / cluster / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
   "code":403,
   "data":{"required":{"scopeType":"kuboard","apiGroup":"cluster.kuboard.cn","resource":"cluster","verb":"create"}},
   "timestamp":"2026-12-07T16:24:31.544+08:00"}
  ```

  复刻（修复前）：

  ```json
  {"message":"用户[unkownUser]没有权限对接口分组[cluster.kuboard.cn]中的资源[cluster]执行[create]操作","code":403,"timestamp":…}
  ```

  三处实质变化：① 文案不再带用户名（匿名与登录用户**同形态**）；
  ② 文案模板整体更换；③ 新增 `data.required{scopeType,apiGroup,resource,verb}`。
  （这 20 条即 §0 的漂移项；原版前端 `index-C3dCD8fH.js` 里也有对应的
  `data.required` 渲染逻辑，可反证新形态是原版有意为之。）
- **修法**：新增 `pkg/middleware/permission_deny.go`（文案模板 + `data.required` 结构 +
  渲染入口），`pkg/middleware/contract.go` 的 `/api/` 分支改为调用它；
  `pkg/response/render.go` 新增 `KubuddyJSONData`（`{message,code,data,timestamp}` 形状）。
  品牌口径：原版写「Kuboard 作用域」，复刻写「KuBuddy 作用域」（仓内口径：品牌名差异不算缺陷）。
- ⚠️ **已知的指向偏差（未改，按 1:1 文案口径保留原版措辞）**：文案结尾的
  「请联系管理员在「认证管理 → 角色」中为你的角色添加」里的**菜单名**在复刻 UI 里
  不存在——复刻的实际菜单是 **「系统管理 → 用户与权限 → 角色」**（`/auth/roles`，
  取自复刻自身的 `login-menu`）。本轮按「文案逐字对齐（除品牌名外）」保留原版措辞，
  代价是这句提示在复刻里指向的菜单名对不上；**若要把提示改成复刻的菜单名，
  会引入非品牌类文案差异**（门禁需再加一处归一），故留待口径决策。
- **未覆盖面**：**cluster / namespace 两种作用域的 403 文案**原版**无法活体观测**
  （匿名请求到 `/k8s/**` 一律是「不支持此类请求URL」，要原版 admin token 才能触发）
  ⇒ 那两条分支**保持旧文案不动**，不臆造。
- **验证**：新增 `pkg/middleware/permission_deny_test.go`（3 例，覆盖 6 组方法/路径 + 匿名义名同形态 + 文案模板）；
  **变异验证**：把 `/api/` 分支换回旧渲染 ⇒ 2 例变红（已复跑确认）。
- **活体复验**：本机修复版 vs 43 原版 5 组写方法 ⇒ 品牌归一后**逐字节一致**，
  `content-length` 也相同（384/384、396/396、364/364）。

### D-10 HEAD 响应的 `Content-Length` 口径 ❌未修（低影响 + 不可干净对齐）

- **取证**：

  | 请求 | 原版 | 复刻 |
  | --- | --- | --- |
  | `HEAD /` | `Content-Length: 3034`（实体真实长度） | `Content-Length: 0` |
  | `HEAD /api/anonymous.kuboard.cn/v4/login-config`（500） | **无** CL、无 TE | `Content-Length: 0` |

- **定性**：Hertz 的 HEAD 交付**必带**长度头（`SetBodyStream(..., 0)` ⇒ CL: 0），
  而原版错误响应**既不带 CL 也不带 TE** ⇒ 在 Hertz 模型内无法逐字对齐
  （设 -1 会变成 `Transfer-Encoding: chunked`，与原版不符）。
- **影响**：仅 HEAD 请求；门禁探针采集时本就丢弃 `content-length`
  （`probe_spa_contract.py` 的 keep 白名单不含它）⇒ **不在门禁口径内**。
  ⇒ 记档不修；若将来要修，取向是「HEAD 200 带真实实体长度、HEAD 错误响应不带长度头」。

### D-11 原版新构建多出 `auth.kuboard.cn` 用户管理端点，复刻没有 ❌未修（功能缺口，待决策）

- **取证**（原版活体 OpenAPI `/v3/api-docs`，2026-12-07）：
  `POST /api/auth.kuboard.cn/v4/users/{uid}/reset-password`、
  `POST /api/auth.kuboard.cn/v4/users/{uid}/unlock`、
  `GET /api/auth.kuboard.cn/v4/users/{uid}/review-access-rule`，
  以及 `auth.kuboard.cn` 的 users / user-group 读写族。
- **定性**：这是 12-05 那次重建带来的**新功能面**（原版 SPA 里也已有对应的
  「立即解锁 / 重置密码 / 延长有效期 / 启用」按钮文案）。
  复刻端**没有**这些端点 ⇒ 属功能缺口，**不是本轮 1:1 对齐的响应形态问题**。
- **待决策**：是否本轮补（工作量 = 后端 3 条端点 + 权限判定 + 前端入口 + 与既有
  `pkg/auth` 账号状态字段对齐），需要单独立项。

## 3. 本轮改动清单

| 文件 | 改动 |
| --- | --- |
| `kubuddy-service/biz/service/anonymous.go` | `userRespositoryWebhookUrl` 空串按 null 处理（键不出现） |
| `kubuddy-service/biz/service/anonymous_login_config_test.go` | 新增：D-1 回归（2 例） |
| `kubuddy-service/biz/service/login_body_gate.go` | 新增：登录 body 判定 + 白标 500 分流 |
| `kubuddy-service/biz/service/login_body_gate_test.go` | 新增：D-2 回归（7 子例 + 1 正例） |
| `kubuddy-service/biz/handler/login/login_controller.go` | 登录端点改走 `service.BindLoginBody` |
| `kubuddy-service/biz/service/audit_write.go` | `auditBodies` 遇 JSON `null` 不再写 nil map（D-7） |
| `kubuddy-service/biz/service/audit_null_body_test.go` | 新增：D-7 回归（2 例） |
| `kubuddy-service/pkg/response/response.go` | 新增 `envelopeMode`：按方法/路径族决定 CL/chunked 与 vary（D-8） |
| `kubuddy-service/pkg/response/envelope_framing_test.go` | 新增：D-8 回归（3 例） |
| `kubuddy-service/pkg/response/render.go` | 新增 `KubuddyJSONData`（`{message,code,data,timestamp}`） |
| `kubuddy-service/pkg/response/render_util.go` | 新增 `jsonValue`（不做 HTML 转义，与 Jackson 一致） |
| `kubuddy-service/pkg/middleware/permission_deny.go` | 新增：403 权限提示新形态（文案 + `data.required`）（D-9） |
| `kubuddy-service/pkg/middleware/permission_deny_test.go` | 新增：D-9 回归（3 例） |
| `kubuddy-service/pkg/middleware/contract.go` | `/api/` 域 403 改走 `renderPermissionDenied`（D-9） |
| `kubuddy-service/tools/probe/golden/spa-golden-orig.json` | 刷新 34 条（20 条 403 新形态 + 14 条 MCP 运行态） |
| `kubuddy-service/tools/reset_admin_password_db.py` | 新增 `--keep-password` / `--verify-password`（原版侧只需解锁 + 续期） |
| `kubuddy/deploy/k3s43/deploy.sh` | 修 4 处「变量后紧跟全角字符」⇒ bash 3.2 + UTF-8 locale 下 `set -u` 致命（组包/部署直接失败） |
| `kubuddy-service/tools/probe/golden/spa-golden-orig-v4371-20261207.json` | 新增：12-07 刷新快照（留版本痕迹） |
| `kubuddy-service/tools/probe/golden/SHA256SUMS` | 更新校验和 |
| `kubuddy-service/tools/probe/diff_contract.py` | 口径补充：品牌名归一（Kuboard/KuBuddy → BRAND） |
| `kubuddy-frontend/tools/kb_ab_capture.mjs` | 新增：逐页结构指纹采集器 |
| `kubuddy-frontend/tools/kb_ab_diff.mjs` | 新增：对拍比对器 |
| `kubuddy-service/tools/reset_admin_password_db.py` | 新增：直写库重置 admin 口令 |

## 4. 本机验证台（不依赖 kubeconfig 的活体验证路径）

43 集群的两侧 admin 都进不去（原版口令**已过期**、复刻口令**已轮换且账号已锁定**），
故本轮用「本机 Docker MySQL + 本机后端」当验证台：

```bash
# MySQL（Docker Hub 直连超时，须用 daocloud 镜像源）
docker run -d --name kbmysql -p 13306:3306 \
  -e MYSQL_ROOT_PASSWORD=Kuboard@Root123 -e MYSQL_DATABASE=kuboard \
  -e MYSQL_USER=kuboard -e MYSQL_PASSWORD=Kuboard@App123 -e TZ=Asia/Shanghai \
  docker.m.daocloud.io/library/mysql:8.0

# 构建 + 运行（本地）
cd kubuddy-service && go build -tags timetzdata -ldflags='-s -w' -o /tmp/kubuddy-local .
cd kubuddy-service && DB_URL='jdbc:mysql://127.0.0.1:13306/kuboard' DB_USERNAME=kuboard \
  DB_PASSWORD=Kuboard@App123 SERVER_PORT=19090 TZ=Asia/Shanghai \
  STATIC_LOCATIONS=/Users/zhangyi/project/kubuddy-project/kubuddy-frontend/apps/web-ele/dist /tmp/kubuddy-local
```

- 口令重置：`tools/reset_admin_password_db.py --host 127.0.0.1 --port 13306 …`
  （⚠️ 脚本打印的「受影响行」是 `fetchall()` 的结果，**恒为空**，不能当成功证据 ⇒
  以「登录 200 + 拿到 accessToken」为准；另注意后端会缓存用户行，**改口令后要重启进程**）。
- 本机 admin 口令已重置并复验通过（2026-12-07：登录 200，`accessToken` 可取）。

### 门禁结果（819 例框架层契约）

```bash
cd kubuddy-service && python3 tools/probe/diff_contract.py http://127.0.0.1:19090 \
  --golden tools/probe/golden/spa-golden-orig.json
# ⇒ TOTAL=819  REAL_MISMATCH=0  (豁免: SPA×18 活数据×0)
```

**灵敏度反向验证**：拿 12-02 旧金本（`spa-golden-orig-v4371-20261202.json`）跑同一命令
⇒ 恰报 **34 处**（= 本轮刷新掉的 20 条 403 + 14 条 MCP）⇒ 门禁是敏感的，绿不是假绿。

**品牌归一的遮蔽范围**：把 `diff_contract.py` 里的品牌归一临时去掉再跑同一命令
⇒ 恰报 **20 处**，且**全部**是 403 文案里的产品名（`Kuboard 作用域` vs `KuBuddy 作用域`）
⇒ 该归一只遮品牌、不遮其它用例（恢复后回到 0）。

## 5. 尚未做（等集群访问 / 待决策）

- **逐页全量对拍**：需要两侧 admin 登录态。43 上两侧都进不去
  （复刻 admin 口令已轮换、原版 admin 口令已过期），需 kubeconfig 进集群后
  用 `reset_admin_password_db.py` 直写库重置 ⇒ 再跑全量采集与比对。
  ⚠️ **kubeconfig 至今未落盘**：`~/.kube/config` 不存在，`kubectl config get-contexts` 为空。
  ⇒ **不依赖集群的前置已全部做完**（arm64 产物 / 应用包 / 组包脚本修复 / 口令工具 / runbook），
  详见 `deploy-runbook.md`：kubeconfig 一落地即可按 Step 0→3 连续执行。
- **修复未上 43**：30893 仍是旧构建（D-1/D-2/D-7/D-8/D-9 都还没到线上）。
- **D-2 的推广面**：登录端点的「绑定失败 ⇒ 500」是否也适用于**其他** `@RequestBody`
  端点（ISSUE-053 记的是 16 个端点 400 ProblemDetail，按 v4.3.3.0 测的）——
  需登录后拿 admin token 在两侧各打一发畸形 body 才能判定。
- **D-3 Swagger**：见该条。
- **D-5 语言下拉**：见该条（主题切换与架构示意图按设计面不补）。
- **D-10 HEAD 的 CL 口径**：见该条（受 Hertz 交付模型限制，未修）。
- **D-11 `auth.kuboard.cn` 用户管理端点**：见该条（功能缺口，待立项）。
- **原版 12-05 重建带来的其余漂移**：本轮只做了 [anon] 子集（288 例）的漂移量化；
  **带 token 的 531 例**因原版 admin 口令过期取不到 token，尚未重新采集 ⇒
  金本里 [token] 条目仍是 12-02 的旧快照（原版 admin 有权限时多半仍是 500 白标，
  但**未实测**，不能当已验证）。
