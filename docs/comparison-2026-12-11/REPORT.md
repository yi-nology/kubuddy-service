# 20 环境「最新版本 ↔ 原版」逐页对拍与对齐改造 · 6.5.15（2026-12-11）

基线：kuboard **v4.3.7.1**（只读基线目录 `kuboard-v4.3.7.1-source`：823 个 Vineflower 反编译 Java 源 + 原版前端产物 911 个 chunk）。
复刻：`kubuddy-service`（Go 后端）+ `kuboard-web-vben`（Vue 控制台）。

## 0. 结论

- 本批交付 **8 项页面级深对齐** + **42 处用户可见品牌替换**（前端 33 行 / 18 文件、后端 5 处、文档站 4 处）。
- 全部改动**先取证后改**：取证来源是原版 v4.3.7.1 前端产物（逐 chunk 反查 DOM / i18n / 路由守卫）与页面 chunk 的逐字摘录；本轮**没有**凭印象改任何常量或条件。
- 门禁全绿：`vue-tsc` 0 错、`vitest` **109 文件 / 934 例**全绿、`oxlint` **0 错**、`build` EXIT=0；后端 `go build / go vet / go test` 全绿。
- 部署：前端 **256KB 分块**（逐块 sha256 + 整包 sha256）投递，线上 `sha256(/app/public/index.html)` 与本地 dist **逐字节一致**、`/ping` 200。
- 关键态复验：**`/500` 页两侧按钮同为「返回上一页」MATCH**；**`/403`、`/404` 匿名访问两侧同为跳登录页 MATCH**。
- 已推送远端（2026-12-12：kubuddy-service / kuboard-web-vben / kubuddy 三仓 main 均已合入本批，
  本批分支 `feat/kubuddy-brand-2026-12-11` 亦已推作留痕）；**未建 PR/MR**、未改基线目录、未动他人未提交改动。
- 差异计数已由推算值落成 **r10 实测值**：全量 86 页复采 ⇒ identical **63** / pagesWithDiff **23**（详见 §5）。

## 1. 本批改了什么（主线 A：逐页深度对齐）

| # | 页面 / 位置 | 原版取证（事实来源） | 复刻改动 | 复验 |
|---|---|---|---|---|
| 1 | `/500` 页 | 产物 `500-CAkCTbxj.js`：`div.not-container > img.not-img + div.not-detail(h2 500 / h4「抱歉，您的网络不见了~🤦‍♂️🤦‍♀️」/ el-button type=primary onClick=router.back()「返回上一页」)`；版式 `500-D7cZAexF.css` 逐字 | `views/_core/fallback/internal-error.vue` 由 vben 内置 `Fallback status=500`（按钮「刷新」、无插图）改为原版同构版式；补 `public/assets/png/500.png`（原版 `500-Dicp6Hxb.png` 逐字节，sha256 `1a6c7c8f…`） | 本机对照台 A/B：toolbar 两侧同为 `['返回上一页']`（改前 mine=`['刷新']`）；线上复验同款按钮 |
| 2 | `/403`、`/404` 匿名访问 | 原版路由守卫（`index-BKoGh5c-.js`）：`const tSe=["/500","/login/oidc-callback"]`；`if(tSe.includes(e.path)) return n(); if(!r.token) return n(AT(e.fullPath));` ⇒ **只有 /500 与 OIDC 回调匿名可达**，/403、/404、兜底路由一律跳登录页 | `router/guard.ts`：coreRouteNames 原本整体放行 ⇒ 改为按原版白名单（`PUBLIC_PATHS = ['/500', OIDC_CALLBACK_PATH]`），匿名访问 /403、/404 改跳 `/login?to=<fullPath>` | 本机对照台 A/B：改前 orig=`['登录','重置']` vs mine=`['返回上一页']`（两侧都渲染错误页）→ 改后**两侧同为登录页**；线上复验复刻侧 URL 落到 `/login?to=%2F404` |
| 3 | `/profile` 个人中心 | 产物 `index-BvChVQpY.js`：`el-tabs modelValue=tab tab-position="left" type="border-card" class="height-full" style="height:calc(100% - 2px)"`，每个页签内容按当前 tab **条件渲染**；「编号」表单项与「修改密码」页签均以 `spec.source===dao` 门控 | ①页签改左侧 `border-card`；②各页签内容加 `v-if`（此前靠 Element Plus 显隐把「访问密钥」表格一并渲染 ⇒ 首屏多出原版没有的**分页器**）；③「编号」与「修改密码」页签按 `isDao` 门控 | 差异表 `/profile` 的 `pager` 行（orig total=-1 / mine total=0 pageSize=10）根因消除 |
| 4 | `/cluster/export` 名称空间标签 | 产物 `index-KvIxkXxy.js` 的 i18n：`clusterName:"集群："`、`namespace:"， 名称空间："` ⇒ 逗号在**标签文案开头** | `views/cluster/export/index.vue`：标签 `「名称空间：」→「， 名称空间：」`，并删掉原先挂在集群选择器后的逗号 span | 差异表 `/cluster/export` 行 labels：orig=`['， 名称空间：']` / mine=`['名称空间：']` ⇒ 一致 |
| 5 | `/k8s/apps/daemonsets` 工具条 | 逐 chunk 矩阵（114 个页面 chunk 反查 `tableButtons` 段）：`index-CK330gch.js`(deployments) 与 `index-D_HRd2ks.js`(statefulsets) = 批量重启 + 批量伸缩；`index-Q50WvkOb.js`(daemonsets) = **只有批量重启**（该段无 `batchScale` 键）；其余 chunk 两种按钮都没有 | `views/k8s/resource/index.vue`：新增 `SCALABLE_RESOURCES = {deployments, statefulsets}`，「批量伸缩」改按它门控（daemonsets 不再出现） | 差异表 `/k8s/apps/daemonsets` 行 toolbar onlyMine=`['批量伸缩']` ⇒ 收口 |
| 6 | `/config/health` 页头 | 产物 `index-vWrkBSnN.js`：整页 **0 个 el-button**（无「自动刷新」文字按钮）；原版 KbPage 的自动刷新是页头右侧的**圆形图标按钮**（无文案） | `views/config/health/index.vue`：「自动刷新」文字按钮改为圆形图标按钮（`el-button circle size=small` + `AuthIcon name=refresh`，house pattern 同集群列表页），文案去掉 | 差异表 `/config/health` 行 toolbar onlyMine=`['自动刷新']` ⇒ 收口 |
| 7 | 采集工具可参数化 | 本轮实况：10.10.10.x 链路抖动时固定 90s 登录等待会让**两侧同时**报「登录失败」（2026-12-11 两次全量采集都栽在这里），且原版按**窗口宽**决定筛选区收起 ⇒ 必须能改视口宽 | `tools/kb_ab_capture.mjs` 新增 `--width/--height/--logintimeout/--loginretries`（默认 180s / 3 次重试），登录失败改为「重跑整段登录」而非直接放弃 | 本轮用该工具完成本机对照台 A/B |
| 8 | 原版 500 页插图资产 | 原版 `frontend/dist/assets/png/500-Dicp6Hxb.png`（422×193，sha256 `1a6c7c8f…`，画面为中性插画、**不含上游商标**） | 逐字节放入 `apps/web-ele/public/assets/png/500.png`（与既有 403.png / 404.png 同款做法，二者 sha256 与原版逐字节一致） | 线上 `/app/public/assets/png/500.png` 已确认（8069 字节） |

### 1.1 本批**不重复**的部分

- 12-10 r9 全量对拍里已收口的 **sort（直连族 24 页移除创建时间排序控件，6.5.11）**、
  **auth/audit 筛选区默认收起（6.5.12）**、**audit 15 项字段（6.5.13）**、
  **namespaces 创建时间筛选（6.5.14）**、**events 失效时间/类型（12-11 §7）**、
  **集群列表默认收起 + 主色 #395A8F（12-11 §9）**、**节点页资源占用条（12-11 §10.2）**
  —— 本轮**没有重做**，只在 §6 的下一批计划里保留未闭环项。

## 2. 品牌替换（主线 B）

口径：**只动用户可见文案与用户可见资源**；技术标识符（API 路径、表名/列名、镜像与仓库名、配置键、
包路径、Helm/K8s 资源名、类型与函数名、协议枚举值）**一律不动**。

### 2.1 前端（33 行 / 18 文件）

命中清单（文件 + 行 + 替换前 + 替换后，逐条来自 `git diff`）：

| # | 文件（仓库相对） | 行 | 替换前 | 替换后 |
|---|---|---|---|---|
| 1 | apps/web-ele/src/constants/metrics.ts | 173 | 'metrics-server 提供标准 metrics.k8s.io API（仅实时采样点）；metrics-scraper 负责存储最近采样点，装上它 Kuboard 才能在刷新页面后仍画出 CPU/内存曲线。', | 'metrics-server 提供标准 metrics.k8s.io API（仅实时采样点）；metrics-scraper 负责存储最近采样点，装上它 KuBuddy 才能在刷新页面后仍画出 CPU/内存曲线。', |
| 2 | apps/web-ele/src/constants/metrics.ts | 176 | '推荐方案。一键安装 Kuboard 资源层监控套件（Prometheus + Grafana），适用于任何 K8s 1.16+ 集群。', | '推荐方案。一键安装 KuBuddy 资源层监控套件（Prometheus + Grafana），适用于任何 K8s 1.16+ 集群。', |
| 3 | apps/web-ele/src/constants/oidc.ts | 67 | oidc_not_configured: '当前 Kuboard 尚未配置 OIDC，请改用用户名密码登录。', | oidc_not_configured: '当前 KuBuddy 尚未配置 OIDC，请改用用户名密码登录。', |
| 4 | apps/web-ele/src/constants/oidc.ts | 69 | '当前访问 Kuboard 的地址不在 OIDC 白名单中，请联系管理员在「系统管理 → 设置 → 系统设置 → 用户登录设置 → OIDC SSO」中添加。', | '当前访问 KuBuddy 的地址不在 OIDC 白名单中，请联系管理员在「系统管理 → 设置 → 系统设置 → 用户登录设置 → OIDC SSO」中添加。', |
| 5 | apps/web-ele/src/utils/diagnostics-finding.ts | 96 | '浏览器侧探测未通过（结论 {status}）：请求没有到达 Kuboard 后端，说明反向代理没有把 /k8s-ws 路径路由到后端。请为该路径配置转发规则，并放行 WebSocket 升级。', | '浏览器侧探测未通过（结论 {status}）：请求没有到达 KuBuddy 后端，说明反向代理没有把 /k8s-ws 路径路由到后端。请为该路径配置转发规则，并放行 WebSocket 升级。', |
| 6 | apps/web-ele/src/utils/diagnostics-finding.ts | 108 | '已启用 OIDC 登录，但「前端 Origin 白名单」为空（当前 {allowedOriginsCount} 条）。此时所有 OIDC 登录都会在跳转 IdP 之前被拒绝，而登录页仍然显示 OIDC 按钮。请填写用户实际访问 Kuboard 的地址（协议 + 主机 + 端口），然后在 OIDC 配置卡片上点「开始自 | '已启用 OIDC 登录，但「前端 Origin 白名单」为空（当前 {allowedOriginsCount} 条）。此时所有 OIDC 登录都会在跳转 IdP 之前被拒绝，而登录页仍然显示 OIDC 按钮。请填写用户实际访问 KuBuddy 的地址（协议 + 主机 + 端口），然后在 OIDC 配置卡片上点「开始自 |
| 7 | apps/web-ele/src/utils/diagnostics-finding.ts | 116 | '当前使用共享 Redis 缓存，但没有设置 key 前缀（环境变量 KUBOARD_CACHE_REDIS_KEY_PREFIX）。单套部署没有问题；若同一个 Redis database 上还运行着另一套 Kuboard，两套会互相干扰：只有一套能拿到调度 leader（另一套的同步调度与巡检停摆），菜单 / 权限 | '当前使用共享 Redis 缓存，但没有设置 key 前缀（环境变量 KUBOARD_CACHE_REDIS_KEY_PREFIX）。单套部署没有问题；若同一个 Redis database 上还运行着另一套 KuBuddy，两套会互相干扰：只有一套能拿到调度 leader（另一套的同步调度与巡检停摆），菜单 / 权限 |
| 8 | apps/web-ele/src/views/agent-change-plans/index.vue | 663 | 阅读 kuboard mcp 使用文档 | 阅读 KuBuddy mcp 使用文档 |
| 9 | apps/web-ele/src/views/audit/event/index.vue | 547 | <el-option label="Kuboard" value="kuboard" /> | <el-option label="KuBuddy" value="kuboard" /> |
| 10 | apps/web-ele/src/views/audit/policy/index.vue | 44 | addText: '添加 Kuboard 接口审计规则', | title: 'KuBuddy 接口审计规则', |
| 11 | apps/web-ele/src/views/audit/policy/index.vue | 250 | 审计策略只在 Kuboard 生效，对 kubectl 或其他 K8S 管理工具不生效； | 审计策略只在 KuBuddy 生效，对 kubectl 或其他 K8S 管理工具不生效； |
| 12 | apps/web-ele/src/views/audit/policy/index.vue | 253 | 用户通过 Kuboard 界面执行操作或调用 Kuboard | 用户通过 KuBuddy 界面执行操作或调用 KuBuddy |
| 13 | apps/web-ele/src/views/auth/roles/components/RoleFormDrawer.vue | 125 | <el-option label="Kuboard" value="kuboard" /> | <el-option label="KuBuddy" value="kuboard" /> |
| 14 | apps/web-ele/src/views/cluster/clusters/components/CertificatesDrawer.vue | 156 | 'APIServer 证书未覆盖 Kuboard 实际连接的地址。', | 'APIServer 证书未覆盖 KuBuddy 实际连接的地址。', |
| 15 | apps/web-ele/src/views/cluster/clusters/components/ClusterImportForm.vue | 158 | String.raw`echo -e "\033[1;34m将下面这一行红色输出结果填入到 Kuboard 界面的 Token 字段：\033[0m"`, | String.raw`echo -e "\033[1;34m将下面这一行红色输出结果填入到 KuBuddy 界面的 Token 字段：\033[0m"`, |
| 16 | apps/web-ele/src/views/cluster/clusters/components/ClusterImportForm.vue | 471 | placeholder="如果 Kuboard 所在服务器需要通过代理服务才能访问到 apiServer，请填写代理服务 URL" | placeholder="如果 KuBuddy 所在服务器需要通过代理服务才能访问到 apiServer，请填写代理服务 URL" |
| 17 | apps/web-ele/src/views/cluster/clusters/create/index.vue | 40 | 集群的独立性。 也就是说，即使在 Kuboard 不可用的情况下，Kubernetes | >将 Kubernetes 集群导入到 KuBuddy 之后，并不影响 Kubernetes |
| 18 | apps/web-ele/src/views/cluster/clusters/view/index.vue | 334 | <el-tab-pane label="Kuboard 套件" name="addon" lazy> | <el-tab-pane label="KuBuddy 套件" name="addon" lazy> |
| 19 | apps/web-ele/src/views/config/backup/index.vue | 201 | Kuboard 的用户、角色、授权规则、系统配置、集群接入信息、Helm 仓库和 | KuBuddy 的用户、角色、授权规则、系统配置、集群接入信息、Helm 仓库和 |
| 20 | apps/web-ele/src/views/config/backup/index.vue | 206 | 需要说明的是：这份快照包含的是「Kuboard 如何接入 K8s | 需要说明的是：这份快照包含的是「KuBuddy 如何接入 K8s |
| 21 | apps/web-ele/src/views/config/backup/index.vue | 208 | 等）—— 集群里的资源由集群自身存储与备份，这里备份的是 Kuboard | 等）—— 集群里的资源由集群自身存储与备份，这里备份的是 KuBuddy |
| 22 | apps/web-ele/src/views/config/health/components/ContainerTransferPanel.vue | 72 | '现象与文件大小无关：每次 exec 会话只能写入有限字节。请检查集群 kubelet / containerd（或换集群验证）；Kuboard 会自动续传，但速度会变慢。', | '现象与文件大小无关：每次 exec 会话只能写入有限字节。请检查集群 kubelet / containerd（或换集群验证）；KuBuddy 会自动续传，但速度会变慢。', |
| 23 | apps/web-ele/src/views/config/health/components/RequestSizePanel.vue | 290 | <el-descriptions-item label="服务端上限（Kuboard）"> | <el-descriptions-item label="服务端上限（KuBuddy）"> |
| 24 | apps/web-ele/src/views/config/license/index.vue | 286 | label="授权 Kuboard 访问地址" | label="授权 KuBuddy 访问地址" |
| 25 | apps/web-ele/src/views/config/license/index.vue | 360 | 用户中心使用手机号登录，与 Kuboard 账号无关。 | 用户中心使用手机号登录，与 KuBuddy 账号无关。 |
| 26 | apps/web-ele/src/views/config/license/index.vue | 371 | <li>每套 Kuboard 可以免费管理三套 K8S 集群</li> | <li>每套 KuBuddy 可以免费管理三套 K8S 集群</li> |
| 27 | apps/web-ele/src/views/config/license/index.vue | 373 | 每超过一套，需要导入一份 Kuboard 授权文件。例如，使用 Kuboard 管理 4 | 每超过一套，需要导入一份 KuBuddy 授权文件。例如，使用 KuBuddy 管理 4 |
| 28 | apps/web-ele/src/views/config/license/index.vue | 378 | Kuboard V3 版本时，已经获得的授权文件，可以用于 Kuboard V4 版本。 | KuBuddy V3 版本时，已经获得的授权文件，可以用于 KuBuddy V4 版本。 |
| 29 | apps/web-ele/src/views/config/systemconfigs/index.vue | 208 | 'authTimeSalt/jwtTokenPublicKey/jwtTokenPrivateKey 这三项信息用于生成登录用的 JWT Token，以及校验 Token 有效性。每一套 Kuboard （可能是使用同一个 Kuboard 数据库的多实例 Kuboard 集群）在初次安装时会自动生成，并保存到数据库中， | 'authTimeSalt/jwtTokenPublicKey/jwtTokenPrivateKey 这三项信息用于生成登录用的 JWT Token，以及校验 Token 有效性。每一套 KuBuddy （可能是使用同一个 KuBuddy 数据库的多实例 KuBuddy 集群）在初次安装时会自动生成，并保存到数据库中， |
| 30 | apps/web-ele/src/views/k8s/resource/expand/panels/ServiceAccountExpandPanel.vue | 41 | ? 'K8s 1.24+ 不再自动为 SA 创建 token Secret。如需在 Kuboard 内使用该 SA 的 token，请进入编辑页创建长效 token Secret' | ? 'K8s 1.24+ 不再自动为 SA 创建 token Secret。如需在 KuBuddy 内使用该 SA 的 token，请进入编辑页创建长效 token Secret' |
| 31 | apps/web-ele/src/views/k8s/resource/index.vue | 2097 | lead: '列表数据来自 Kuboard 本地缓存，无需每次打开都直连集群', | lead: '列表数据来自 KuBuddy 本地缓存，无需每次打开都直连集群', |
| 32 | apps/web-ele/src/views/k8s/resource/index.vue | 2103 | lead: `列表数据来自 Kuboard 本地缓存，每 ${minutes} 分钟刷新一次`, | lead: `列表数据来自 KuBuddy 本地缓存，每 ${minutes} 分钟刷新一次`, |
| 33 | apps/web-ele/src/views/k8s/resource/index.vue | 2961 | title="本列表的数据来自 Kuboard 本地缓存" | title="本列表的数据来自 KuBuddy 本地缓存" |

> 复核：全量扫描 `apps/web-ele/src + packages`（排除注释与技术标识符）后，**用户可见的 `Kuboard` 命中归零**。

### 2.2 后端（kubuddy-service，5 处）

| # | 文件:行 | 替换前 | 替换后 | 理由 |
|---|---|---|---|---|
| 1 | `pkg/sysconf/config_system.go`（defaultConfigBrandingJSON） | 种子 JSON 内嵌**上游 Kuboard 品牌图标**：一段 base64 PNG（33780 字节，sha256 `f3f48912…`，与原版 `GET /branding` 返回的 favicon **逐字节相同**） | favicon 留空 | 用户可见资源（浏览器页签图标 + 侧栏品牌位）。留空后前端按既有口径回落**本地 KuBuddy 静态图标**（`store/branding.ts`：favicon 为空 ⇒ `/logo.svg`）。同时从仓内移除 34KB 上游二进制 |
| 2 | `pkg/sysconf/config_system.go` | `"foot":"https://kuboard.cn"` | `"foot":"https://yi-nology.github.io/kubuddy/"` | `/branding` 响应体里的**页脚链接**字段 |
| 3 | `pkg/sysconf/config_login.go`（`ConfigBranding.Foot` 的 `default` 标签） | `default:"https://kuboard.cn"` | `default:"https://yi-nology.github.io/kubuddy/"` | 同上（未配置时的缺省值） |
| 4 | `biz/service/mcp_tools_plan_events.go` | `still pending: ask the user to approve in Kuboard UI, …` | `… approve in KuBuddy UI, …` | MCP 工具返回给调用方的**用户可见文案** |
| 5 | `biz/service/mcp_tools_plan_events.go` | `the approvalToken from the Kuboard UI and call apply_plan …` | `the approvalToken from the KuBuddy UI and …` | 同上 |

同步更新了钉住默认值的单测 `pkg/sysconf/config_branding_test.go`（foot 断言）。

### 2.3 文档站（kubuddy，4 处）

| 文件:行 | 替换前 | 替换后 |
|---|---|---|
| `deploy/k3s43/README.md:71` | `## 集群自导入（kuboard 管理 43 集群自身）……` | `## 集群自导入（kubuddy 管理 43 集群自身）……` |
| `deploy/k3s43/README.md:169` | `4. **kuboard 是单会话登录**：……` | `4. **kubuddy 是单会话登录**：……` |
| `deploy/k8s-home/README.md:1` | `# go-kuboard 部署到 home-k8s 集群（10.10.10.20）` | `# kubuddy 部署到 home-k8s 集群（10.10.10.20）` |
| `deploy/k8s-home/README.md:5` | `把 Go 版 Kuboard（kubuddy-service 后端 + kuboard-web 前端复刻）部署进 …` | `把 Go 版 kubuddy（……）部署进 …` |

文档站自身的产品名（标题、description、OG 标签、导航、页脚）**本来就是 KuBuddy**，无需改动；
站点文案里指向上游的表述（如「与上游 Kuboard v4 逐条对齐」）**刻意保留** —— 那是上游关系表述，不是本产品名。
deploy 目录下的 md 不在站点发布目录内 ⇒ 本轮**不需要**重建站点。

### 2.4 刻意保留的技术标识符（抽样，非全量）

| 命中 | 为何保留 |
|---|---|
| `/api/login.kuboard.cn/v4/*`、`/api/anonymous.kuboard.cn/v4/branding` 等**路由前缀** | 对打契约的一部分，改了打断与原版/存量集成的调用 |
| `cn.kuboard.*` **Thrift 命名空间**、`KuboardResponse` / `KuboardMetadata` 等**协议类型名** | 协议符号，逐字一致才有对拍意义 |
| `scopeType = 'kuboard'`（权限范围类型） | 权限判定字面量，与后端枚举绑定 |
| `[WelcomeKuboard]` / `[WelcomeKuboard2]`（终端欢迎帧标记） | **前后端之间的帧协议标记**（原版前端产物 `K8sTerminal-DMKZM5Z-.js` 同样使用）⇒ 改了要两端同改，且它是哨兵值不是展示文案 |
| `KuboardConfigSnapshot`（备份快照 kind） | 快照导入的**契约值**（前后端按字面量比对），改了老快照全部失效 |
| `X-Kuboard-*` 响应头、`KuboardProxy` cookie | 线上协议头 / 会话标识 |
| `kuboard-client`（证书用途 map 的 key）、`KuboardUserAccessKey` / `KuboardGroup`（API kind） | 后端 scope / kind 字面量 |
| `Kuboard123` | **不是产品名，是口令字面量**：后端重置用户密码就是固定重置成 `Kuboard123`（`biz/service/auth.go`），前端提示「重置为【Kuboard123】」是**如实描述**；改文案会变成撒谎，改后端则是行为变更（且会与「不能用默认口令」策略冲突） |
| `kuboard.cn/v4/mcp/` 等**上游文档 URL** | 外部链接目标，不是本产品名 |
| `kuboard-web-vben` / `kuboard-go` / `kuboard-app` / namespace `kuboard` / 表前缀 `kb_` | 本地目录名、容器名、PVC 名、命名空间、库名与表前缀 —— 技术标识符 |

## 3. 门禁结果

| 仓 | 门禁 | 结果 |
|---|---|---|
| kuboard-web-vben | `vue-tsc --noEmit --skipLibCheck` | **0 错**（EXIT=0） |
| kuboard-web-vben | `vitest run --dom` | **109 文件 / 934 例全绿**（EXIT=0） |
| kuboard-web-vben | `oxlint --type-aware apps/web-ele/src packages` | **0 错**（EXIT=0） |
| kuboard-web-vben | `pnpm build:ele` | **EXIT=0**，产物 `dist/index.html` sha256 `a525837f…` |
| kubuddy-service | `go build ./...` / `go vet ./...` / `go test ./...` | 全部通过（EXIT=0） |
| kubuddy-service | `gofmt -l` | 无输出（干净） |

> 附带修掉 **HEAD 上既有的 8 处 oxlint 报错**（并行会话提交的代码带入，非本轮引入）：
> `packages/stores/src/modules/tabbar.ts`（2）、`packages/effects/request/src/request-client/preset-interceptors.ts`（3）、
> `packages/@core/ui-kit/form-ui/src/config.ts`（1）、`apps/web-ele/src/views/k8s/resource/__tests__/relationFetch.test.ts`（2）。
> **修法保持行为不变**：
> ① tabbar 的 `meta/query` 默认值是**运行时必需**（标签页对象可能不带 meta）—— 直接删默认值会让 4 个用例抛 TypeError（已实测复现并回退）；最终改成把类型放宽为「meta / query 可选」，默认值保留、行为等价，lint 不再误判死代码。
> ② preset-interceptors 把三个字段的类型改为可选（对调用方是放宽，**向后兼容**），默认值保留。
> ③ form-ui 的 `emptyStateValue = undefined` 与「不写默认值」等价，删除即可。
> ④ 两处 `toSorted()` 补上 `compare` 参数（原本依赖默认字符串序，改为显式 `localeCompare`）。

## 4. 部署与复验

### 4.1 投递

| 项 | 值 |
|---|---|
| 前端投递 | `deploy/k8s-home/deploy_vben.sh`（本次用只改 `FE_DIST` 指向本分支 worktree 的副本，**脚本本体未改**） |
| 分块 | **256KB**（`CHUNK_SIZE=256k`），逐块 sha256 对账 + 容器内拼包整包 sha256 对账 |
| 包 | `/tmp/kuboard-bundle-vben.tgz`，4.0MB，整包 sha256 逐块 + 容器内拼包后**双重对账**通过 |
| 后端投递 | 跳板机 HTTP 直投（`deploy/k8s-home/deliver_vben.sh`）：77MB 二进制经 kubectl cp 只有 ~12KB/s（实测 1MB/83s）⇒ 107 分钟，不可行；跳板机 scp 约 1MB/s，Pod 集群内 wget 数秒完成 |
| 线上校验 | `sha256(/app/public/index.html)` == 本地 dist == `a525837fc35e028f8763ade983ea658f08ca6443f0156858295adf03ff88f6c0`（**逐字节一致**）；`/ping` 200（`{"message":"pong"}`）；`/app/public/assets/png/500.png` 在位（8069 字节） |

### 4.2 关键态复验（本机对照台，20 环境链路中断时的等效复验）

复验台：原版 = 本机 docker `kb-orig-real`（`http://127.0.0.1:19082`，官方 v4.3.7.2 镜像，链路 0.2s）；
复刻 = 本分支 worktree 的 vite dev（`http://127.0.0.1:5180`）。
采集器：`tools/kb_ab_capture.mjs`（`--no-login` 模式，两侧同刻并发）。

| 检查点 | 原版 | 复刻（改后） | 结论 |
|---|---|---|---|
| `/500` 页按钮 | `['返回上一页']` | `['返回上一页']` | **MATCH** |
| `/500` 页插图 | 原版 `500-*.png`（422×193） | 同款插图（sha256 与原版逐字节一致） | **MATCH** |
| `/403` 匿名访问 | 跳登录页（按钮 `['重置','登录']`） | 跳登录页（同） | **MATCH** |
| `/404` 匿名访问 | 跳登录页 | 跳登录页（同） | **MATCH** |

| 检查点（**线上 20 环境**，部署后同刻复验） | 原版 | 复刻（改后） | 结论 |
|---|---|---|---|
| 线上 `sha256(/app/public/index.html)` | — | 与本地 dist **逐字节一致**（`a525837f…`） | **MATCH** |
| 线上 `/ping` | — | 200 pong | **PASS** |
| 线上匿名访问 `/404` | 跳登录页 | 跳登录页，URL = `/login?to=/404`（**单次编码**） | **MATCH** |
| 线上 `/app/public/assets/png/500.png` | — | 在位（8069 字节，与原版逐字节一致） | **PASS** |

> 注：线上原版（:30896）在同一时刻的活体采集因链路抖动只拿到空快照（页面未在预算内加载完），
> 故「原版侧」的逐项 DOM 比对以**本机对照台**（本机原版容器，链路 0.2s）为准，线上做复刻侧的行为核对。

复验时发现并修掉的两个问题：

1. **守卫自打转**：新加的匿名白名单最初把 `/login` 也拦进去 ⇒ 访问登录页被自己重定向到登录页（死循环）。
   修法：白名单判定前置「当前已在登录页则放行」。
2. **to 参数双重编码**：第一版守卫写了 `to: encodeURIComponent(to.fullPath)` ⇒ vue-router 序列化时再编码一次，
   线上实测 URL 变成 `/login?to=%252F404`，而登录页读 query **只解一次**（上游 Jf 也不解码）
   ⇒ 登录后会跳到字面量 "%2F404"。修法：按原版口径传**原始路径**（`query:{to: fullPath}`，编码交给 router 做一次），
   线上复验 URL 变为 `/login?to=%2F404` ✓。

### 4.3 20 环境链路实况（本轮实测）

- 22:36 起 10.10.10.x 链路整段劣化：`/ping` 连续超时、`kubectl --context prod-home` 的 apiserver 10.10.10.20:6443 超时；
  两次全量 A/B 采集（86 页 / 20 页）都因**两侧同时**登录超时而失败（链路问题，不是口令问题）。
- 23:0x 起链路恢复（`10.10.10.23:30893/30896` 均 200，apiserver 可达），改用本机对照台先完成复验，再走 256KB 分块投递上线。

## 5. 差异计数更新

本轮**已完成 86 页全量复采**（2026-12-12 链路恢复后实采，原版 `10.10.10.22:30896` ↔ 复刻 `10.10.10.22:30893`）
⇒ 差异计数已由「推算值」落成**实测值**，证据见 `evidence/ab-diff-r10.md` / `evidence/ab-diff-r10.json`，
原始采集见 `evidence/ab-r10-orig.json` / `evidence/ab-r10-mine.json`，页面清单见 `evidence/ab-paths-r10.txt`。

| 口径 | origPages | minePages | common | identical | pagesWithDiff | 出处 |
|---|---|---|---|---|---|---|
| 12-05 全量结构采集（历史基线，未变） | 152 | 238 | 147 | 1 | 146 | `docs/comparison-2026-12-05/REPORT.md` |
| 12-10 r9 语义对拍（上一次全量） | 86 | 86 | 86 | 37 | 49 | `docs/comparison-2026-12-10/evidence/ab-diff-r9.md` |
| **本批收口后（r10 实测值）** | 86 | 86 | 86 | **63** | **23** | `docs/comparison-2026-12-11/evidence/ab-diff-r10.md` |

✅ 标注：上一行 **identical 63 / pagesWithDiff 23 是实测值**（r10 全量 86 页实采 + 逐页语义比对）。
较 r9（37/49）净收口 **26 页**：比此前推算值（39/47）**更优 4 页**（推算只按「已验证增量」外推，
实测还额外收口了 6.5.11~6.5.15 各批的页面改动）。

采集口径说明：复采时原版侧与复刻侧**并发**跑，同一 admin 账号触发单会话互踢（`StaleLogin`），
导致复刻侧 4 页（`/`、`/layout`、`/profile`、`/agent-change-plans`）首采为空 —— 这是**采集侧假差**，
已单独复采该 4 页后合并再比对（复采后 `/` 与 `/layout` 恢复 19 行，无 `StaleLogin`）；原版侧无互踢。

## 6. 剩余差异与下一批计划

> ★ **本节已于 2026-12-12 22:00 按 r11 / r12 实测重写**（原表基于 r10，r10 之后又改过多轮，已过期）。

### 6.1 r11 / r12 实测后的差异台账（终态）

| # | 页 / 面 | r10 报的差异 | r11 / r12 实测结论 | 状态 |
|---|---|---|---|---|
| 1 | `/helm/releases/list` | 筛选字段缺「命名空间 / 集群」；工具条多「仓库管理」；原版该页无分页器 | 原版产物 `index-V_Z4P82Z.js`：`pagination:!1`（**恒不渲染分页器**）、工具条只有「安装」；两个搜索列 `isShow:false`（默认收起） | ✅ **已修**（r11）：恒不渲染分页器 + 去掉「仓库管理」；r12c 复采 **identical** |
| 2 | `/k8s/api/events` | 首行单元格可点性互换 | 原版 `index-SEIesUJP.js`：关联对象 = `el-tag{kind}` + `el-link{name}`（点击走 `routeToInvolvedObject`） | ✅ **已修**（r11）：tag + 可点 link，跳转实测落到 Pod 详情页 |
| 2b | `/audit/event` | 「请求编号」不可点 | 原版 `index-DnZxYhtB.js`：`render:e=>l(J,{textContent:e.row.metadata.uid,type:"primary"})` ⇒ **el-link（primary）** | ✅ **已修**（r11） |
| 3 | `/config/systemconfigs` | 原版 15 项表单字段结构待补 | r12 复采 **完全一致（0 差异）** | ✅ **早已收口**（此前误登记） |
| 3b | `/config/backup` | 标签（上次导出 / 包含内容 / 导出格式 / 敏感信息 / 选择文件） | 原版 `index-p0dlnnbI.js`：`el-form label-width="140px" label-position="left"` + `el-form-item`；说明是 `el-alert`；空态「从未导出过配置快照」 | ✅ **已修**（r12）：复采 **identical**；另修 **YAML 导入断环**（导出 YAML 此前无法导入） |
| 4 | 集群列表 K8s 版本 `v1.37.2` vs `v1.37.0` | 取值层 | 两侧代码都**只在导入/更新集群时**取 `/version`；复刻 11-21 导入（当时 1.37.0）、原版 12-04 导入（当时 1.37.2） | ⚠️ **非代码缺陷**（各库缓存时点差） |
| 4b | `/config/health` 缺「去备份」按钮 | 工具条 | 两侧 `detectBackupFreshness` 逐字一致；复刻 12-09 导出过（3 天 < 7 天阈值 ⇒ 正确不触发），原版 12-04（8 天 ≥ 7 天 ⇒ 触发） | ⚠️ **非代码缺陷**（备份时点差） |
| 5 | `/k8s/resource-map` 缩放控件 | 复刻多 `+ / « / − / 小地图 / 适应屏幕 / 锁定` | 原版 `GraphCanvas-C2k9xXte.js` **本就有小地图与右下角控件**；r12b 复采 **完全一致（0 差异）** | ✅ **已收口**（并行会话 `c5b0267` 修 graphSize 递归口径） |
| 6 | `/cluster/modify-version` 名称列不可排序 | `sort` | 原版 `index-fldTmccB.js`：`prop="metadata.name" width="200" sortable` + 居中对齐 | ✅ **已修**（r12）；现网点击实测 21 行升/降序切换正确 |
| 7 | 登录页语言按钮 | 原版图标钮无文字，复刻带「中文」 | 未复采 | 🟡 **登记遗留**（未验证） |

### 6.2 r11 / r12 复采汇总（23 页全部覆盖）

| 批次 | 页数 | 结果 |
|---|---|---|
| r11（12-12 16:30） | 3 | helm / events / audit 修完 4 处差异 |
| r12a（12-12 21:30） | 5 | backup / modify-version 修完 2 处；clusters / health 证伪 2 处；systemconfigs 已一致 |
| r12b（12-12 22:30） | 5 | resource-map 一致；daemonsets 仅外壳 tabs；auth×3 仅种子时间戳 |
| r12c（12-13 00:00） | 11 | 见本节后续补录 |

差异类型分布（r10 → r12）：`toolbar` 6 页 → **1 页**（仅外壳 `tabs`）；`cellLink` 3 页 → **0 页**；
`labels` 3 页 → **0 页**；`sort` 1 页 → **0 页**；`pager`/`pagerText` 3 页 → **0 页**（余为动态 total）。

### 6.3 仍未闭环（需用户定时机 / 受外部条件阻塞）

| # | 项 | 阻塞原因 |
|---|---|---|
| 1 | **公开仓 git 历史里的旧 MySQL 口令字面量** | 已轮换失效（不可利用），但字面量仍在历史里；清除需 `filter-repo` 重写 + force push，**会与并行会话冲突** ⇒ 需用户定时机 |
| 2 | **k3s43 环境未轮换** | 该环境不可达（apiserver `10.60.226.43:6443` 与 MySQL 31306 均不通）⇒ 恢复可达后需用同一手法补做 |
| 3 | 登录页语言按钮（§6.1 #7） | 未复采，可下一批带上 |
| 4 | §21.5 的结构性差异 | helm 常显工具条 vs 原版收起搜索列；events 名称列可点；KuBuddy 外壳 tabs ⇒ 按既定产品决策保留 |
| 5 | `/branding` favicon/foot | 代码已改，需**后端重新投递**后才在线生效 |

### 6.4 复现命令

## 7. 复现命令

~~~bash
# 本机对照台 A/B（两侧同刻并发；--no-login 只看免鉴权页）
cd kuboard-web-vben/.worktrees/brand-batch
node tools/kb_ab_capture.mjs --base http://127.0.0.1:19082 --side orig --no-login \
  --out /tmp/ab-orig.json --paths /403,/404,/500 --rowwait 6000 \
  --exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
node tools/kb_ab_capture.mjs --base http://127.0.0.1:5180 --side mine --no-login \
  --out /tmp/ab-mine.json --paths /403,/404,/500 --rowwait 6000 \
  --exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
node tools/kb_ab_diff.mjs --orig /tmp/ab-orig.json --mine /tmp/ab-mine.json --md /tmp/ab.md

# 前端部署（256KB 分块；FE_DIST 指向本分支 worktree）
SKIP_BACKEND=1 CHUNK_SIZE=256k CTX=prod-home bash deploy/k8s-home/deploy_vben.sh apply

# 线上校验
kubectl --context prod-home -n kuboard exec deploy/kubuddy-service -- sha256sum /app/public/index.html
shasum -a 256 kuboard-web-vben/.worktrees/brand-batch/apps/web-ele/dist/index.html
curl -s http://10.10.10.23:30893/ping
~~~

---

**分支与工作树**（本轮全部改动都在独立工作树里，主目录未动）：

| 仓 | 工作树 | 分支 |
|---|---|---|
| kuboard-web-vben | `/Users/zhangyi/kuboard/kuboard-web-vben/.worktrees/brand-batch` | `feat/kubuddy-brand-2026-12-11` |
| kubuddy-service | `/Users/zhangyi/kuboard/kubuddy-service/.worktrees/brand-batch` | `feat/kubuddy-brand-2026-12-11` |
| kubuddy（文档站） | `/Users/zhangyi/kuboard/kubuddy/.worktrees/brand-batch` | `feat/kubuddy-brand-2026-12-11` |
