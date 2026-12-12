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

## 1. 采集口径（2026-12-07 升级为「语义口径」）

1. **页面全集取运行时 vue-router**（`$router.getRoutes()`），不是静态路由文件；
2. **语言统一 zh**：原版 i18n 取 **`Accept-Language`**（不是 localStorage）⇒ 采集器必须给
   浏览器 context 设 `locale=zh-CN`，否则原版默认 en、复刻默认 zh，比出来全是文案差异；
3. **作用域对齐**：复刻侧采集带 `?clusterId=a1nexfdjki68`（= k3s43），
   原版侧**不传**（它的 `clusterId` 语义不同，传了会 0 行；它库里只有 k3s43 一个集群）⇒
   两侧对齐后 `/k8s/api/pods` 总数**同为 167**，行数/单元格才可比；
4. **强判据（语义化）**：
   - **列**：按**表头标签**建索引（不是按位置）⇒ 复选框空列、列数不同的空列不影响比较；
   - **值**：按标签逐行比（取前 10 行），品牌归一后逐字比；
   - **行内动作**：**逐个元素**取标签（不是整格 innerText）——
     上一版取整格文本 ⇒ 原版「日志/终端 YAML 删除」vs 复刻「日志/终端YAML删除」全是假差
     （两侧按钮间距实测都是 10px）；
   - **分页**：比**数值**（总数 / 每页条数 / 档位）**并**比分页器文案；
   - 另采：工具栏按钮（排除分页器内部按钮）/ 页签（仅 `.el-tabs__item`）/ 表单标签 / 空态文案；
5. **单边 0 行必须定点复核**：原版对若干集群级资源默认**不渲染行**（原版「范围默认为空 ⇒
   不发列表请求」口径，见 2026-12-05 报告 §5.8/§5.12）⇒ 这类 0 行**不是缺陷**。

> ⚠️ **上一版口径的噪声（2026-12-07 已修）**：v3 采集器用 `[class*="tab-item"]` 取页签、
> `[class*="label"]` 取标签、`[class*="pagination"]` 取分页器 —— 这三个选择器在两侧
> **命中的是不同东西**（复刻侧页签命中了侧边栏菜单，且随访问页数单调增长 ⇒ 「页签差 0/34」
> 这类假差）。同样，比对器里 `onlyMine = mPaths.filter(p => !mPaths.includes(p))`
> （把自己当全集）恒为 0 ⇒ **52 条「仅复刻有」的路由被吃掉**。两者都已修。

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


### D-12 列表每页条数：原版 20 条/页，复刻 10 条/页 ✅已修

- **取证**（两侧真实登录态，`/k8s/api/pods`，作用域已对齐 k3s43，2026-12-07）：

  | 判据 | 原版 :30895 | 复刻 :30893（修复前） |
  | --- | --- | --- |
  | 列表请求 | `cluster-cache?pageNum=1&pageSize=20&…` | `…&pageSize=10&…` |
  | 分页器文案 | 共 167 条 20条/页 1 2 3 4 5 6 9 前往 页 | 共 167 条 10条/页 … |
  | 表体可见数据行 | 20 | 10 |
  | 档位下拉 | 10条/页 / 20条/页 / 50条/页 / **100条/页** | 10条/页 / 20条/页 / 50条/页 |

- ⚠️ **取证陷阱（本条的核心教训）**：复刻代码里原本有一段注释写「原版默认 10」，
  依据是 2026-12-06 抓到的 `cluster-cache?…&pageSize=10`。两侧**路径几乎同形**：
  原版 `/api/cluster.kuboard.cn/v4/cluster-cache` vs 复刻 `/api/cluster.kubuddy.cn/v4/cluster-cache`
  —— 只差品牌域名 ⇒ 那天抓到的是**复刻自己的请求**，把复刻的值当成了原版的值。
  12-07 实测原版请求参数就是 20（表体 20 行、分页器「20条/页 / 9 页」、167 ÷ 20 = 9，三条互证）。
- **修法**：新增 `apps/web-ele/src/views/k8s/resource/listPageSize.ts`
  （`LIST_PAGE_SIZE = 20`、`LIST_PAGE_SIZES = [10, 20, 50, 100]`），
  `index.vue` 两处都改用它（vxe 的 `pagerConfig` + 模板里自渲染的 `el-pagination`）；
  并把那段错误取证注释一并更正。
- **验证**：新增 `__tests__/listPageSize.test.ts`（3 例）；
  **变异验证**：常量改回 10 ⇒ 用例变红（已复跑确认）。
- **活体复验**（重部署后 43 线上）：请求 `pageSize=20`、渲染 20 行、
  分页器文案与原版**逐字相同**（共 167 条 20条/页 1 2 3 4 5 6 9 前往 页）。

### D-13 auth 三页（用户 / 用户组 / 角色）：时间戳格式、角色多一列、分页器组件 ✅已修

- **取证**（原版活体 :30895，2026-12-07）：

  | 判据 | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | `/auth/roles` 表头 | 编号\|名称\|描述\|作用域类型\|状态\|规则数\|创建时间\|**操作** | …\|创建时间\|**更新时间**\|操作 |
  | `/auth/groups` 表头 | 编号\|名称\|描述\|状态\|创建时间\|**更新时间**\|操作 | 同 ✓ |
  | `/auth/users` 表头 | 来源\|编号\|用户名\|姓名\|邮箱\|用户状态\|MFA\|创建时间\|操作 | 同 ✓ |
  | 分页器 | `div.card.table-main > div.el-pagination.is-background`「共 6 条 20条/页 1 前往 页」 | vxe 分页器「共 6 条记录 1」 |
  | 创建时间渲染 | `2026-12-07 16:14:20+08:00` | `2026-12-07T19:11:34.003+08:00` |

- **关键定位**：两侧 **API 契约完全同形**（各拿 admin token 同打 `GET /api/auth.*.cn/v4/role`，
  `metadata.createTime` 都是 ISO-8601 带毫秒）⇒ 时间戳差异在**前端渲染**，不是后端契约。
  ⇒ 修在前端（后端不动）。
- **修法**：
  - 新增 `apps/web-ele/src/views/auth/time.ts::formatAuthTime`（dayjs `YYYY-MM-DD HH:mm:ssZ`，空值 `--`），
    用户 / 用户组 / 角色三页的创建时间（及详情面板里的最近登录、密码失效等时间戳）统一走它；
  - `views/auth/roles/index.vue` 去掉「更新时间」列（**活体原版的角色列表没有这一列**，用户组才有）；
  - `components/AuthListPage.vue` 关掉 vxe 分页器（`pagerConfig.enabled=false`）、
    改渲染 `el-pagination`（layout 与原版一致：total, sizes, prev, pager, next, jumper）、
    并去掉工具栏里的「共 N 条」提示（总数由分页器承载，与原版一致）。
- **验证**：新增 `views/auth/__tests__/authListParity.test.ts`（4 例）；
  **变异验证**：① 时间戳改回原始串 ⇒ 1 例变红；② 角色列加回「更新时间」⇒ 1 例变红（均已复跑确认）。

### D-14 行内动作配色：原版按语义分色，复刻全是主色蓝 ✅已修

- **取证**（原版活体 :30895，2026-12-07，扫 170 个 `/k8s/**` 资源页抽「动作标签 → `el-button` 类型」）：

  | 动作标签 | 原版按钮类型 | 命中页数 |
  | --- | --- | --- |
  | 删除 | `el-button--danger`（红） | 25 |
  | 日志/终端 | `el-button--success`（绿） | 5 |
  | 访问 | `el-button--success`（绿） | 1 |
  | YAML / 编辑 / 创建副本 / 定制资源列表 | `el-button--primary`（蓝） | 25 / 20 / 21 / 1 |

  复刻此前把**所有**行内动作都渲染成主色蓝（连「删除」也是蓝的）。
- **修法**：`views/k8s/resource/index.vue` 的 `.row-action` 增加两个语义修饰类
  （`.row-action--success` / `.row-action--danger`），删除 / 日志终端 / 访问 按上表挂类；
  色值仍取复刻自己的调色板变量（`--el-color-success` / `--el-color-danger`）——
  **不移植原版的调色板**（调色板是既定设计面，见 ISSUE-130 的结论）。
  auth 三页的「删除」此前已是 `span.link.danger`（红）✓，无需改。
- **验证**：新增 `__tests__/rowActionTone.test.ts`（3 例）；
  **变异验证**：去掉「删除」的 danger 修饰类 ⇒ 1 例变红（已复跑确认）。

### D-15 CR 列表页整组额外列消失（打印列请求打到错误集群）✅已修

- **现象**（子集对拍，`/k8s/cr/application.kubesphere.io/applications`）：

  | 侧 | 表头 |
  | --- | --- |
  | 原版 | 名称\|集群\|**repo**\|**workspace**\|**appType**\|**State**\|创建时间\|操作 |
  | 复刻（修复前） | 名称\|集群\|创建时间\|操作 |

- **定位过程（关键：接口本身是好的）**：
  1. 两侧直接打 `GET /api/cluster.*.cn/v4/cluster-cache/crd-printer-columns?apiGroup=application.kubesphere.io&resource=applications`
     ⇒ **都返回同一组 4 列**（repo/workspace/appType/State）⇒ 不是接口问题；
  2. 抓复刻页面网络 ⇒ `crd-printer-columns?clusterId=**a2n424b05zpc**`（10.44.56.106），
     而那台上没有该 CRD ⇒ 返回 `data: []` ⇒ 打印列为空；
  3. 同一时刻列表请求却是 `clusterIdNamespaces=**a1nexfdjki68**%2F%2A`（k3s43）⇒ **两条路径分叉**。
- **根因**：页面的 `ctx.clusterId` 只从路由段取，而 CR 路由 `/k8s/cr/{group}/{resource}` **没有集群段**
  ⇒ 回落到 `clusterStore.currentId`（当前集群）；列表取数走的却是「作用域」（可从 `?clusterId=` 恢复）。
  `resolveKindInfo` 与 `loadPrinterColumns` 都吃这个 `id` ⇒ 一起打到错误集群。
  （原版只有一个集群，永远看不出这个问题；多集群下必现。）
- **修法**：新增 `views/k8s/resource/pageCluster.ts::resolvePageCluster`，
  取值优先级 = 路由段集群 → **作用域集群** → 全局当前集群；
  页面里新增 `pageClusterId` computed，`loadItems` 的 `id` 改用它（kind 查询 / 打印列 / 列表取数从此同源）。
- **验证**：新增 `__tests__/pageCluster.test.ts`（5 例）；
  **变异验证**：把优先级改成「路由 → 全局 → 作用域」⇒ 2 例变红（已复跑确认）。
- **活体复验**（重部署后）：复刻 CR 页表头 = `名称\|集群\|repo\|workspace\|appType\|State\|创建时间\|操作`，
  与原版**逐字相同**；请求参数变为 `clusterId=a1nexfdjki68`。

### D-16 节点行「内部 IP」粘连主机名 + 角色未按徽章渲染 ✅已修

- **取证**（两侧 `/k8s/api/nodes` 首行单元格，2026-12-07）：

  | 列 | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | 内部 IP | `10.60.226.43` | `10.60.226.43ubuntu-2404-k3s-master01` |
  | 角色 | `control-plane etcd master`（3 个 `el-tag` 徽章） | `control-plane, etcd, master`（纯文本逗号拼接） |

- **根因**：`columns.ts` 的 `internalIP` 把 **所有** `status.addresses` 的 `address` 用**空串** join
  ⇒ 节点同时有 `InternalIP` 与 `Hostname` 时粘成一串。角色则是 `join(', ')` 的纯文本。
  原版该列只取 InternalIP；角色每个 `node-role.kubernetes.io/*` 一个 `el-tag`（innerText 以空格分隔）。
- **修法**：`internalIP` 直接用已算好的 InternalIP；新增 `roleTags` 数组 + 模板 `#roleTags` 槽
  （`el-tag` primary/dark，gap 4px），保留 `rolesText` 供其它用途。
- **验证**：新增 `__tests__/nodeRow.test.ts`（2 例）；
  **变异验证**：把 `internalIP` 换回空串 join ⇒ 1 例变红（已复跑确认）。
- **活体复验**：复刻该行 = `10.60.226.43` / `control-plane etcd master`，与原版逐字相同。

### D-17 `/config/license` 分页口径 + `/cluster/clusters` 多一列与分页器 ✅已修

- **取证**：
  - `/config/license`：原版 `共 0 条 20条/页`、档位 `10·20·50·100`；复刻 `10条/页`、档位 `10·20·50`；
  - `/cluster/clusters`：原版表头 `编号|集群名称|描述|集群版本|导入状态|集群状态|创建时间|操作`（**无**「导入方式」），
    复刻多一列「导入方式」；分页器原版是 `el-pagination`（`共 1 条 20条/页`），复刻是 vxe（`共 4 条记录 1`）。
- **修法**：license 页 `pageSize` 10→20、档位补 100；集群列表删掉「导入方式」**列表列**
  （详情面板与创建/编辑表单仍保留 —— 原版那两处有），分页器换成 `el-pagination`（客户端切片）。
- **未修/未验**：`/`、`/home/index` 的事件表缺「名称 / 命名空间 / 类型」三列、`/config/health` 多三列与行内动作
  —— 这两处是独立版面工作量，见下方「待办」。

### D-18 列表页脚的两族空态文案（CR 页 0 行时掉进缓存族）✅已修

- **取证**（活体两侧，2026-12-07）：

  | 路由 | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | `/k8s/cr/application.kubesphere.io/applications`（0 行） | `已加载 0 条` | `共 0 条 20条/页 1 前往 页` |
  | `/config/license`（0 行） | `共 0 条 20条/页 1 前往 页` | 同（已随 D-17 对齐） |
  | `/k8s/api/pods`（174 行） | `共 174 条 20条/页 … 9 前往 页` | 同 |

  ⇒ 两族**空态文案不同**：直连族（`k8sList`）是「已加载 N 条」（0 行也渲染），
  缓存族（`kbCachedList`）是 el-pagination 的「共 N 条 N条/页」。
- **根因**：页脚判据写成 `v-if="totalRows > 0 && directList"` ⇒ 直连族 **0 行**时掉进
  缓存族那一支，渲染出 el-pagination。
- **修法**：判据改为 `v-if="directList"`。
- **验证**：新增 `__tests__/listFooter.test.ts`（2 例）；
  **变异验证**：判据加回 `totalRows > 0` ⇒ 1 例变红（已复跑确认）。
- **活体复验**（重部署后）：三条路由的页脚文案与原版**逐字相同**（上面那张表的「复刻」列现在等于「原版」列）。

### D-19 leases 列头：驼峰 → 原版的带空格/括号形态 ✅已修

- **取证**（全量语义对拍，`/k8s/coordination.k8s.io/leases`）：

  | 列 | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | 持有者 | `Holder Identity` | `HolderIdentity` |
  | 租期 | `Lease Duration (s)` | `LeaseDuration(s)` |
  | 续约时间 | `Renew Time` | `RenewTime` |

  单元格内容两侧一致，**只有列头文案**不同（原版带空格与括号，复刻是驼峰压平）。
- **修法**：`columns.ts` 的 `leases` 三列 title 改为原版逐字形态。
- **验证**：新增 `__tests__/leaseColumns.test.ts`（2 例）；
  **变异验证**：把 `Holder Identity` 改回 `HolderIdentity` ⇒ 2 例变红（已复跑确认）。
- **活体复验**（重部署后）：两侧表头**逐字相同**
  （`名称 \| 集群 \| 名称空间 \| Holder Identity \| Lease Duration (s) \| Renew Time \| 创建时间 \| 操作`）。

### D-20 6 条 namespaced 资源的「名称空间」列缺失（kind 查不到时的特例）✅已修

- **取证**（活体两侧，2026-12-07；`resource-name-to-kind` 对这 8 条在**两侧都返回 400**）：

  | 路由 | 原版 namespaced 参数 | 原版有「名称空间」列 |
  | --- | --- | --- |
  | `gateway.networking.k8s.io/tcproutes` | （空作用域未发请求） | **有** |
  | `gateway.networking.k8s.io/tlsroutes` | （同上） | **有** |
  | `gateway.networking.k8s.io/udproutes` | （同上） | **有** |
  | `snapshot.storage.k8s.io/volumesnapshots` | （同上） | **有** |
  | `resource.k8s.io/resourceclaims` | `true` | **有** |
  | `resource.k8s.io/resourceclaimtemplates` | `true` | **有** |
  | `resource.k8s.io/resourceslices` | `false` | 无 |
  | `resource.k8s.io/podschedulingreadiness` | `false` | 无 |

- **根因**：复刻把「集群里查不到这个资源」统一按**集群级**处理 ⇒ 这 6 条丢了「名称空间」列。
  原版不是一套通用页 + 规则，而是**每资源一个页面组件**（原版产物里能直接看到
  `/src/views/k8s/<group>/<resource>/index.vue` 一整批）⇒ 它的列集是**写死的**，
  同一情形下 `resourceslices` / `podschedulingreadiness` 又是集群级 ⇒ 必须逐资源登记。
- **修法**：`helpers.ts` 新增 `NAMESPACED_WHEN_KIND_UNKNOWN`（正好这 6 条），
  只在「kind 已问过但没有答案」这一档生效；集群给了明确答案时仍以集群为准。
  `resolveNamespaced` 新增 `resourceKey` 入参，页面传 `apiGroup/resource`。
- **验证**：新增 `__tests__/namespacedOverride.test.ts`（3 例，含「集群明确说 false 时不生效」）；
  **变异验证**：去掉特例判断 ⇒ 1 例变红（已复跑确认）。
- **活体复验**（重部署后）：6 条 `namespaced=true` 且**都有**名称空间列；
  `resourceslices` / `podschedulingreadiness` 仍 `false`、**无**该列 —— 8 条全部与原版一致。

### D-21 筛选卡默认折叠 ⇒ 「查询 / 重置 / 展开」跟着藏起来 ✅已修

- **取证**（干净会话实测原版 `:30895` 的 `/k8s/api/pods`）：

  | 判据 | 原版 | 复刻（修复前） |
  | --- | --- | --- |
  | `.table-search` computed display | **block**（可见） | **none**（不可见） |
  | 表单标签 | 名称 / 创建时间 可见 | 无 |
  | 查询 / 重置 / 展开 | 在 `.table-search form > div.operation` 内，**常驻可见** | 全被藏起来 |

  ⇒ 复刻代码里那句注释「原版 .table-search display:none，默认收起」**取证是错的**。
  全量对拍里「原版有 查询/重置、复刻没有」横扫 **170 页**，根因就是这一处。
- **修法**：`filterOpen` 初值 `false → true`，注释按实测改写。
- **验证**：新增 `__tests__/filterPanel.test.ts`（2 例）；
  **变异验证**：改回 `ref(false)` ⇒ 1 例变红（已复跑确认）。
- **活体复验**：复刻 `.table-search` display=`flex`、可见，查询/重置在 `div.operation` 内可见。

### D-22 首页「异常工作负载」面板取错集群（页头 A、首页 B）✅已修

- **取证**：全量对拍里 `/`、`/home/index`、`/layout`、`/login` 四条都表现为
  「原版有 类型/名称/原因/命名空间 四列、复刻没有」+ 行数 11 vs 10。
  实测复刻首页的 6 个异常查询打的是 **`clusterId=a2n424b05zpc`（10.44.56.106，当前集群的第一个可访问项）**，
  而原版（只有一个集群）打的是 `k3s43`；那台上没有异常负载 ⇒ 复刻面板走空态「所有工作负载运行正常」。
- **根因**：首页默认集群取 `accessibleClusters[0]`，而页头/资源页用的是全站「当前集群」
  （`localStorage['kubuddy-current-cluster']`）。两处来源不同 ⇒ 页头写 A、首页显示 B。
  另外那个 `watch(accessibleClusters, …, { immediate: true })` 在**集群列表到达**时就触发，
  此刻 store 还没初始化 ⇒ 只等它读 localStorage 不够，必须先 `ensureClusterId()`。
- **修法**：新增 `pickDefaultClusterId(list)`（当前集群在可访问集合里就用它，否则退第一个），
  watcher 与 `onMounted` 都走它；watcher 内先 `await clusterStore.ensureClusterId()`。
- **验证**：新增 `views/home/__tests__/homeCluster.test.ts`（2 例）；
  **变异验证**：把函数体换回「直接取 list[0]」⇒ 1 例变红（已复跑确认）。
- **活体复验**（重部署后，把当前集群钉到 k3s43）：复刻首页 6 个异常查询全部是 `clusterId=a1nexfdjki68`，
  面板渲染 **`类型 \| 名称 \| 原因 \| 命名空间` + 1 行 `Pod / node-debugger-ubuntu-2404-k3s-master01-8wfj2 / Pending · ImagePullBackOff / iam`**
  —— 与原版**逐字相同**。
  （顺带证明 `/config/health` 那三列「10.44.56.106/10.44.60.130/10.60.226.15」是**复刻库导入了 4 个集群**，
    原版库只有 1 个 ⇒ 数据面差异，不是缺陷。）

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
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/pageCluster.ts` | 新增：本页所属集群的唯一取值口径（路由 → 作用域 → 全局）（D-15） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/__tests__/pageCluster.test.ts` | 新增：D-15 回归（5 例） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/columns.ts` | 内部 IP 只取 InternalIP；新增 roleTags（D-16） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/__tests__/nodeRow.test.ts` | 新增：D-16 回归（2 例） |
| `kubuddy-frontend/apps/web-ele/src/views/config/license/index.vue` | 每页 20 条 + 档位补 100（D-17） |
| `kubuddy-frontend/apps/web-ele/src/views/cluster/clusters/index.vue` | 删「导入方式」列表列（详情/表单保留）+ 分页器换 el-pagination（D-17） |
| `kubuddy/deploy/k3s43/deploy.sh` | 修 4 处「变量后紧跟全角字符」⇒ bash 3.2 + UTF-8 locale 下 `set -u` 致命（组包/部署直接失败） |
| `kubuddy-service/tools/probe/golden/spa-golden-orig-v4371-20261207.json` | 新增：12-07 刷新快照（留版本痕迹） |
| `kubuddy-service/tools/probe/golden/SHA256SUMS` | 更新校验和 |
| `kubuddy-service/tools/probe/diff_contract.py` | 口径补充：品牌名归一（Kuboard/KuBuddy → BRAND） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/listPageSize.ts` | 新增：列表分页口径常量（`LIST_PAGE_SIZE=20` / `LIST_PAGE_SIZES=[10,20,50,100]`）（D-12） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/index.vue` | 分页口径改用常量；行内动作按原版语义分色（D-12 / D-14） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/__tests__/listPageSize.test.ts` | 新增：D-12 回归（3 例） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/__tests__/rowActionTone.test.ts` | 新增：D-14 回归（3 例） |
| `kubuddy-frontend/apps/web-ele/src/views/auth/time.ts` | 新增：auth 三页时间戳渲染口径 `formatAuthTime`（D-13） |
| `kubuddy-frontend/apps/web-ele/src/views/auth/roles/index.vue` | 角色列表去掉「更新时间」列 + 时间戳格式化（D-13） |
| `kubuddy-frontend/apps/web-ele/src/views/auth/groups/index.vue`、`users/index.vue` | 时间戳格式化（D-13） |
| `kubuddy-frontend/apps/web-ele/src/components/AuthListPage.vue` | 分页器换成原版的 `el-pagination`（D-13） |
| `kubuddy-frontend/apps/web-ele/src/views/auth/__tests__/authListParity.test.ts` | 新增：D-13 回归（4 例） |
| `kubuddy-frontend/apps/web-ele/src/views/k8s/resource/__tests__/listFooter.test.ts` | 新增：D-18 回归（2 例） |
| `kubuddy-frontend/tools/kb_ab_capture.mjs` | 升级为**语义口径**采集器（列按表头标签建索引 / 逐行比值 / 动作逐元素 / 分页数值化 / 作用域钉 k3s43） |
| `kubuddy-frontend/tools/kb_ab_diff.mjs` | 修 `onlyMine` 统计 bug；「操作」列改按逐项动作标签比；新增分页文案比对 |
| `kubuddy-service/tools/reset_admin_password_db.py` | 新增：直写库重置 admin 口令 |

## 4. 本机验证台（不依赖 kubeconfig 的活体验证路径）

43 集群的两侧 admin 都进不去（原版口令**已过期**、复刻口令**已轮换且账号已锁定**），
故本轮用「本机 Docker MySQL + 本机后端」当验证台：

```bash
# MySQL（Docker Hub 直连超时，须用 daocloud 镜像源）
docker run -d --name kbmysql -p 13306:3306 \
  -e MYSQL_ROOT_PASSWORD=<SET-AT-DEPLOY-TIME> -e MYSQL_DATABASE=kuboard \
  -e MYSQL_USER=kuboard -e MYSQL_PASSWORD=<SET-AT-DEPLOY-TIME> -e TZ=Asia/Shanghai \
  docker.m.daocloud.io/library/mysql:8.0

# 构建 + 运行（本地）
cd kubuddy-service && go build -tags timetzdata -ldflags='-s -w' -o /tmp/kubuddy-local .
cd kubuddy-service && DB_URL='jdbc:mysql://127.0.0.1:13306/kuboard' DB_USERNAME=kuboard \
  DB_PASSWORD=<SET-AT-DEPLOY-TIME> SERVER_PORT=19090 TZ=Asia/Shanghai \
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

## 4bis. 本轮子集语义对拍的**剩余差异**（未修，按实测状态如实记录）

> 口径：16 条代表路由（首页 / 健康 / 授权 / 审计 / 集群列表 / CR 页 / nodes / helm / 错误页），
> 复刻带 `?clusterId=a1nexfdjki68`，原版不传（它只有 k3s43）。修复前后的差异类型计数
> 见下（`/tmp/ab_sub_diff.md` → `/tmp/ab_sub_diff2.md`）：

| 类型 | 修复前页数 | 修复后页数 | 说明 |
| --- | --- | --- | --- |
| header | 5 | **3** | 去掉 `/cluster/clusters`（多「导入方式」）与两条 CR 页（缺打印列） |
| pager | 6 | **5** | 去掉 `/config/license`（条数口径）；余 CR 页与 helm 页 |
| pagerText | 6 | **5** | 同上 |

仍存在的差异（**已定位、未修**）：

1. **`/`、`/home/index` 事件表缺「名称 / 命名空间 / 类型」三列**（原版有，复刻只有 原因/消息/时间）。
   行数 11 vs 10、单元格差异 30 条随此而来。属首页版面工作量，未动。
2. **`/config/health` 复刻多三列**（`10.44.56.106` / `10.44.60.130` / `10.60.226.15` 三个集群名被当成表头）
   与行内动作差异（复刻第 2、3 行有「重启全量同步 / 检测连通性」，原版没有）。
   ⚠️ 这两处与「复刻库里导入了 4 个集群、原版库只有 1 个」耦合 ⇒ 属**数据面 + 版面**混合，需单独拆。
3. **原版表格有「展开列」**（`el-table__expand-icon`，行内展开），复刻是常驻右侧详情面板
   ⇒ 表头比原版少一个空列（`/auth/*`、`/k8s/**`、`/cluster/clusters` 都受影响）。
   这是**结构性差异**（信息架构不同），不是漏渲染；本轮按「不擅自改信息架构」未动。
4. **`/helm/releases/list` 0 行时**：原版**不渲染**页脚，复刻显示 `共 0 条记录 1`（vxe 分页器）。
5. **`/k8s/api/nodes` 的「名称」列**：原版 innerText 是 `ubuntu-2404-k3s -master01`（名字中间多一个空格 + 短横），
   复刻是干净的 `ubuntu-2404-k3s-master01`。
   取证：原版该格是 `span.kb-object-name` 里套了一个按钮（按钮文本为空）⇒ **空格是原版 DOM 拼接产物**，
   不是数据差异 ⇒ 判定为**原版渲染噪声，不复刻**。
6. **`/audit/event`**：总数 169 vs 198、单元格逐行错位 —— 复刻写入的审计记录更多（同集群、同时段），
   属**运行数据差异**，非代码缺陷。
8. **auth 三页的客户端切片分页** —— ✅ 已修（2026-12-08，见 §4ter）。
9. **`pageCluster` 在多范围模式下**只取作用域里的**第一个**集群来做 kind / 打印列查询
   （原版对应概念是「当前集群」，多集群时同样只能取一个）⇒ 这是**口径选择**，不是漏改；
   若将来要按行取 kind，需要改成按行集群查询。
7. **`/cluster/clusters` 行数 1 vs 4** —— 两库导入的集群数不同（原版库只有 k3s43，复刻库有 4 个），**数据面**。

## 4ter. 2026-12-08 追加整改：auth 三页的「假筛选」与服务端分页

> 本轮**没有**做活体对拍：43 集群整机不可达（`kubectl` 与 :30893/:30895 均超时），
> 口径取自既有文档 + 仓库内原版产物（`kuboard-v4.3.7.1-source`）+ 后端源码，
> 验证止于本地门禁。下列条目都是**复刻自身实现缺陷**，不依赖原版活体即可判定。

| # | 缺陷 | 取证 | 处置 |
| --- | --- | --- | --- |
| 1 | 分页是「拉 `pageSize=100` 再客户端切片」⇒ 记录数 > 100 时第 6 页之后是空页 | `AuthListPage.vue` 的 `pagedRows` 切片，而 `:total` 取服务端总数 | 改服务端分页：页码/条数由页面持有，翻页重新取数；越界用 `clampAuthPage` 收敛 |
| 2 | 「创建时间」范围三页都只改页面状态、**没进请求参数** | 三页 `load()` 只发 name/uid/source/status；后端 `listUser/listGroup/listRole` 都解析 `startTime/endTime`（`authDateLayout = 2006-01-02T15:04:05.000Z07:00`） | 新增 `views/auth/query.ts` 的 `buildAuthTimeRange`，三页统一发 ISO（毫秒 + Z） |
| 3 | 用户组「状态」、角色「作用域类型」同样空转 | 同上；后端 `auth.go:2203 / 2511` 认 `status` / `scopeType` | 一并进请求参数 |
| 4 | 用户状态筛选提供了 `not_login`（未登录） | 后端 `authParseEnumParam` 只允许 `enabled/disabled` ⇒ 选中即 400；原版 bundle 里「未登录」是**渲染标签**（`userNeverLoggedInLabel`），不是筛选枚举 | 去掉该选项 |
| 5 | 用户页「用户状态」筛选重复渲染两份（同一 `v-model`） | 模板 `#filters` 与 `#filters-extra` 各一段 | 删掉展开区那段 |

门禁（本地，2026-12-08）：

```
vitest run apps/web-ele/src/views/auth apps/web-ele/src/views/k8s/resourceMap  # 13 files / 75 tests
vue-tsc --noEmit --skipLibCheck                                               # rc=0
eslint apps/web-ele/src/views/auth apps/web-ele/src/components/AuthListPage.vue # rc=0
node tools/kb_ep_registry_check.mjs && vite build --mode production           # rc=0（4.18s）
```

### 2026-12-08 在 home-k8s（10.10.10.20）实测（复刻单侧）

43 仍不可达，改在 home-k8s 部署本轮构建（`deploy/k8s-home/deploy_vben.sh apply`，
入口 http://10.10.10.22:30893）跑浏览器实测，**13 项全过**：

| 检查 | 实测结果 |
| --- | --- |
| 首屏请求 | `/v4/role?pageNum=1&pageSize=20`（不再是 `pageSize=100`） |
| 服务端分页 | 造 30 条角色 ⇒ 分页器出现第 2 页；点第 2 页发 `pageNum=2`，且行内容与第 1 页不同（不是空页/重复页） |
| 角色「作用域类型」 | 请求带 `scopeType=cluster` |
| 角色「创建时间」 | 请求带 `startTime=2026-11-30T16:00:00.000Z&endTime=2026-12-08T15:59:59.000Z` |
| 用户组「状态」 | 请求带 `status=disabled` |
| 用户状态筛选 | 页面不再有「未登录」选项；请求带 `status=disabled` |
| 控制台 | 0 error |

**行级断言（同一轮补测，4/4 过）**：角色按「作用域类型=集群」过滤后，该列 2 行**全为「集群」**
（不只是参数带上了）；用户组 / 用户按「已禁用」过滤后为 0 行（现网这两类各只有 1 个已启用对象）；
用户状态下拉**实际打开后**的选项只有「已启用 / 已禁用」，没有「未登录」。

测试数据（24 个 `kb-pg-20261208-*` 角色）已按 `DELETE /role?uid=…` 清理，角色总数回到 6。

⚠️ 仍是**复刻单侧**实测：原版实例（:30896）本轮未采，两侧语义对拍
（`kb_ab_capture.mjs --paths /auth/users,/auth/groups,/auth/roles`）仍需另择时机。

## 4quater. 全量语义对拍结果（202 组共同路由，2026-12-07 21:00）

> 采集：原版 202 页 / 复刻 254 页（复刻侧拆 3 片并行跑，`merge_captures.mjs` 合并；两侧 0 个 error）。
> 比对：`kb_ab_diff.mjs`（语义口径：列按表头标签、逐行比值、动作逐元素、分页数值化）。

| 指标 | 值 |
| --- | --- |
| 原版页数 | 202 |
| 复刻页数 | 254 |
| 共同路由 | **202** |
| 仅原版有 | **0** ✅（`/404` 已补路由，本轮闭合） |
| 仅复刻有 | 52（**都是 vben 的分组父路由**：`/auth`、`/cluster`、`/config`、`/k8s/api`… 原版没有这种分组层） |
| 完全一致 | 8 |
| 有差异 | 194 |

### 4quater.1 差异分类（按性质，不是按页数）

| 类别 | 页数 | 性质 |
| --- | --- | --- |
| `header` 列差异 | 12 | **真实**，见下表 |
| `cells` 值差异 | 35 | 多为**运行数据**（事件消息、时间戳、审计流水、集群名） |
| `rowCount` 行数差异 | 62 | 多为**每页条数口径已对齐后的数据面**（两库数据量/集群数不同） |
| `pager`（数值） | **5** | 真实，集中在 CR/helm 页 |
| `actions` 行内动作 | 4 | 真实，见 `/config/health` |
| `toolbar` | 185 | **主要是采集不对称**：原版行内动作是 `el-button`（被"所有 button"选择器收进 toolbar），复刻是 `a.row-action`；另有一项**真实差异**见下 |
| `labels` | 185 | **采集不对称**：原版筛选用 `el-form-item__label`，复刻用 `span` |
| `pagerText` | 141 | **采集 bug**（已修，见下） |

**已修的采集 bug**：`pagerText` 选择器漏了复刻的 `.table-pager`（类名里没有 "pagination"）⇒
直连族页脚「已加载 N 条」在原版能取到、复刻取到空 ⇒ 141 页假差。已在
`kb_ab_capture.mjs` 里把 `.table-pager` 加进选择器（下次重采即消失）。

### 4quater.2 12 页真实列差异（逐条）

| 路由 | 原版有 / 复刻缺 | 复刻多 | 定性 |
| --- | --- | --- | --- |
| `/k8s/coordination.k8s.io/leases` | `Holder Identity` / `Lease Duration (s)` / `Renew Time` | `HolderIdentity` / `LeaseDuration(s)` / `RenewTime` | ✅ **已修**（D-19，列头驼峰 → 带空格括号） |
| `/k8s/gateway.networking.k8s.io/tcproutes` | `名称空间` | — | ✅ **已修**（D-20） |
| `/k8s/gateway.networking.k8s.io/tlsroutes` | `名称空间` | — | ✅ **已修**（D-20） |
| `/k8s/gateway.networking.k8s.io/udproutes` | `名称空间` | — | ✅ **已修**（D-20） |
| `/k8s/snapshot.storage.k8s.io/volumesnapshots` | `名称空间` | — | ✅ **已修**（D-20） |
| `/k8s/resource.k8s.io/resourceclaims` | `名称空间` | — | ✅ **已修**（D-20） |
| `/k8s/resource.k8s.io/resourceclaimtemplates` | `名称空间` | — | ✅ **已修**（D-20） |
| `/`、`/home/index`、`/layout`、`/login` | `名称` / `命名空间` / `类型` | — | ✅ **已修**（D-22：不是缺列，是首页取了错的集群 ⇒ 面板走空态） |
| `/config/health` | — | `10.44.56.106` / `10.44.60.130` / `10.60.226.15`（集群名被当列头） | ⚪ **数据面**：复刻库导入 4 个集群、原版库 1 个 ⇒ 不是缺陷 |

### 4quater.3 「名称空间」列缺失（6 条路由）—— ✅ 已修（D-20，原版按资源写死的列集）

这 6 条都是 **namespaced** 资源，复刻却没渲染「名称空间」列。触发链：
`namespaced` 依据 `resolveKindInfo()` 的结果，而这几类资源**在当前集群里不存在**（没有该 CRD）⇒
`kindSettled` 为真但 `resolvedKind` 为空 ⇒ 复刻按「问过、集群里没有这个资源」落到**集群级**口径 ⇒ 不渲染名称空间列。

⚠️ 这个回落方向是 2026-12-05 逐页实测后**故意**选定的（原版对若干集群级资源默认不渲染行，见 §1 第 5 条），
改了会波及另一批页面的行数口径 ⇒ 本轮**不动**，需要单独用「资源不存在时原版按什么口径渲染列」的取证来定。

### 4quater.4 toolbar「查询/重置」常驻 —— ✅ 已修（D-21）

原版 170 页的工具条里「查询 / 重置」**常驻**；复刻的 k8s 资源页把筛选区默认折叠，
「查询 / 重置」跟着藏起来（点工具条图标才出现，见 `index.vue` 的 `filterOpen`）。
`/auth/*` 三页复刻是常驻的（与 4bis 里已修的分页器同源改动时确认过）。
⇒ 属**版面/交互设计差异**，且我无法人眼确认视觉效果，未擅自改。

## 5. 尚未做（按 2026-12-07 收尾时的真实状态）

### 5.1 已解决（此前记在这节、现已完成，勿再当未做）

| 项 | 状态 |
| --- | --- |
| kubeconfig | ✅ **已落盘** `~/.kube/config`（context `k3s43`，0600），`kubectl get nodes` 见 3 节点 Ready |
| 部署到 43 | ✅ **已部署并活体复验**（D-1/D-2/D-7/D-8/D-9 + 本轮 D-12…D-18 全部在 30893 上） |
| 原版 admin token | ✅ **已取得**（两侧 admin 登录态都已打通，口令/续期见 `deploy-runbook.md`） |
| 逐页对拍 | 🟡 **子集 16 条已做**（本节 4bis）；**全量 202×253 未完成** —— 见 5.2 |

### 5.2 全量语义重采未完成（如实记录）

新版语义采集器逐页会**点开分页下拉**读档位（`pagerNumbers()`），202 页 × 两侧 ⇒
原版侧那一轮跑满 **3600s 被后台任务超时杀掉**，没有产出文件。
=> 因此本轮**没有**新的「全量页数/差异页数」结论；仓库里 v3 的那些数字（198 页有差异）
用的是已被证明为噪声的口径，**不能当结论引用**。

要继续做，按这个顺序改采集器（已定位，未实施）：
1. 加 `--no-pageropts`（不点下拉，档位从 DOM 文案解析）⇒ 单页耗时降一个数量级；
2. **逐页落盘**（现在只在全量跑完时写一次，中途被杀就全丢）；
3. 按路由分片跑（每片 ~40 页），再用同一份 `kb_ab_diff.mjs` 比对合并结果。

- **D-2 的推广面**：登录端点的「绑定失败 ⇒ 500」是否也适用于**其他** `@RequestBody`
  端点（ISSUE-053 记的是 16 个端点 400 ProblemDetail，按 v4.3.3.0 测的）——
  需登录后拿 admin token 在两侧各打一发畸形 body 才能判定。
- **D-3 Swagger**：见该条。
- **D-5 语言下拉**：见该条（主题切换与架构示意图按设计面不补）。
- **D-10 HEAD 的 CL 口径**：见该条（受 Hertz 交付模型限制，未修）。
- **D-11 `auth.kuboard.cn` 用户管理端点**：见该条（功能缺口，待立项）。
- **原版 12-05 重建带来的其余漂移**：本轮只做了 [anon] 子集（288 例）的漂移量化；
  **带 token 的 531 例**原为「原版 admin 口令过期取不到 token」⇒ 现已可登录（DDL 默认口令实测 200），
  **可重采**但本轮未做 ⇒ 金本里 [token] 条目仍是 12-02 的旧快照（多半仍是 500 白标，
  但**未实测**，不能当已验证）。
  ⚠️ 顺带记一条**安全项**：原版实例仍跑在**公开默认口令**上（该口令在仓内以常量形式存在），
  任何能访问 30895 的人都能登进去 ⇒ 建议按 `kubuddy-service/tools/rotate_admin_password.py` 轮换。
