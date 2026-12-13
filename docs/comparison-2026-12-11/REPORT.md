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
| 1 | `/500` 页 | 产物 `500-CAkCTbxj.js`：`div.not-container > img.not-img + div.not-detail(h2 500 / h4「抱歉，您的网络不见了`🤦‍♂️🤦‍♀️」/ el-button type=primary onClick=router.back()「返回上一页」)`；版式 `500-D7cZAexF.css` 逐字 | `views/_core/fallback/internal-error.vue` 由 vben 内置 `Fallback status=500`（按钮「刷新」、无插图）改为原版同构版式；补 `public/assets/png/500.png`（原版 `500-Dicp6Hxb.png` 逐字节，sha256 `1a6c7c8f…`） | 本机对照台 A/B：toolbar 两侧同为 `['返回上一页']`（改前 mine=`['刷新']`）；线上复验同款按钮 |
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
| 后端投递 | 跳板机 HTTP 直投（`deploy/k8s-home/deliver_vben.sh`）：77MB 二进制经 kubectl cp 只有 `12KB/s（实测 1MB/83s）⇒ 107 分钟，不可行；跳板机 scp 约 1MB/s，Pod 集群内 wget 数秒完成 |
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

> ★ **本节已按「固定差报口径 `KB-DIFF-CALIBER/2026-12-13`」重写（2026-12-13）**。
> 此前 r10（63/23）与 r13（11/71）用的是**两套工具 + 两套互不兼容的 schema**
> ⇒ 两个数字**不可相减**。本节先把口径固定下来（口径名称 + 判定规则 + 与历史批次的可比性），
> 再给本轮实测值；此后所有批次的差异计数都按这一套口径出。

### 5.1 固定差报口径（2026-12-13 冻结，工具已入库）

| 口径 | 名称 | 工具（仓内真相源） | 判定规则 | 与历史批次的可比性 |
|---|---|---|---|---|
| **KB-CAL-1（主口径）** | 逐页语义指纹差 v4 | `tools/kb_ab_diff.mjs`（仓内已跟踪，本批**未改动**，sha256 `11e6f9f05e58add9b28d964c795683b98f07eaf57812a88534c1faf550c74efb`） | 品牌归一（Kuboard / KuBuddy ⇒ BRAND）；按**表头标签**建列索引；逐行按标签比值；行内动作**逐个元素**比标签（不取整格文本）；分页比**数值**（total / pageSize / 档位）**不比文案**；工具栏按钮 / 页签 / 表单标签 / 空态 / 展开数 / 首行单元格可点性 / 排序控件 按集合比。逐页差异类型（reason）13 类，reason 数 = 0 ⇒ identical，> 0 ⇒ pagesWithDiff | **与 r9（37/49）、r10（63/23）同工具同 schema ⇒ 直接可比**。本批已用已入库的 r10 快照复跑，**逐字复现 63/23 与同一份 reasonCount** ⇒ r10 那一行本身就是同口径锚点 |
| KB-CAL-2（副口径） | 结构集合差 v1 | `tools/kb_diff_pages_v1.cjs`（本批**冻结入库**，sha256 `f4d8a306250563afe83022e22ba4a3ca5f2092f8e0b55503b3b1ea45c18c4b47`） | 品牌归一 + 活数据剔除（纯数字 / ≥2 位数字串 / 时间戳 / 长 id / http 链接）；表头 / 按钮 / 页签 / 标签 / placeholder 五个集合的「仅原版有 + 仅复刻有」条数求和 = 该页 score；score = 0 ⇒ identical。路由主键 = **path（逻辑路径）** | 与 r13 **只有弱可比**（§8.2 有口径勘误：r13 原文面按 url 主键，且它自己的差报产物与它自己的快照对不上）⇒ r13 的 11/71 只能当参考，不能当基线 |

两套口径由 `tools/kb_diff_caliber.mjs` 统一驱动（差异计数的**唯一入口**）
（三个 `tools/*` 文件都在 **kuboard-web-vben** 仓，本报告在 kubuddy-service 仓，引用时跨仓）：
它同时跑两套口径，并输出口径名 / 工具 sha256 / 判定规则 / 可比性，避免「换工具不换口径名」的老毛病。

### 5.2 本轮实测（r14：全量 86 页，两侧**串行**采集，视口 1920×1080）

| 口径 | origPages | minePages | common | identical | pagesWithDiff | 出处 |
|---|---|---|---|---|---|---|
| 12-05 全量结构采集（历史基线，未变） | 152 | 238 | 147 | 1 | 146 | `docs/comparison-2026-12-05/REPORT.md` |
| 12-10 r9 语义对拍（上一次全量） | 86 | 86 | 86 | 37 | 49 | `docs/comparison-2026-12-10/evidence/ab-diff-r9.md` |
| 12-11 r10 语义对拍（KB-CAL-1） | 86 | 86 | 86 | 63 | 23 | `evidence/ab-diff-r10.md` |
| 12-12 r13 结构集合差（KB-CAL-2，url 主键，原文面） | 86 | 86 | 82 | 11 | 71 | `evidence/ab-diff-r13.md`（⚠️ 不可复现，见 §8.2） |
| **12-13 r14 本轮（KB-CAL-1 主口径）** | **86** | **86** | **86** | **57** | **29** | `evidence/ab-diff-r14.md` |
| **12-13 r14 本轮（KB-CAL-2 副口径，path 主键）** | **86** | **86** | **86** | **16** | **70** | 同上 |

KB-CAL-1 本轮差异类型分布（按受影响页数）：

| 类型 | 页数 |
|---|---|
| cells | 24 |
| header | 5 |
| labels | 4 |
| pager | 3 |
| pagerText | 3 |
| toolbar | 2 |
| tabs | 1 |
| rowCount | 1 |

### 5.3 可比性口径（数字必须连着这三条一起读）

1. **主口径与 r9 / r10 直接可比**：同一工具、同一 schema、同一判定规则。本轮用**已入库的 r10 快照**
   复跑 `tools/kb_diff_caliber.mjs`，**逐字复现 63/23 + 同一份 reasonCount**
   ⇒ 「r10 = 63/23」这一行与本轮数字是同一把尺子量出来的。
2. **副口径与 r13 只有弱可比**：r13 原文面按 url 主键，而 `/k8s/resource-map` 两侧的 clusterId 不同
   （原版 `a2os0vi1dzwg` / 复刻 `a1epkbpw0buo` —— 两个环境本就不是同一集群）
   ⇒ 同一个逻辑页被拆成「仅原版有 / 仅复刻有」两条路由缺失。更进一步，**r13 已入库的差报产物
   与它自己的快照对不上**（详见 §8.2 口径勘误）⇒ r13 的 11/71 不可当基线用。
3. **采集条件不同（这不是口径差异）**：本轮视口 **1920×1080**，r10 是 **1600×900**。
   原版 ProTable 搜索区的展开 / 收起**是窗口宽依赖的** ⇒ 视口变了，两侧「查询 / 重置 / 展开」
   是否渲染也会变。**口径相同 ⇒ 可比，但数字里含视口效应**，不能直接当成「纯代码差异的净变化」。
   （r13 当时也换到 1920×1080，但它是**换工具 + 换 schema**双换 ⇒ 那两个数字才完全不可比。）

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

```bash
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
```

---

**分支与工作树**（本轮全部改动都在独立工作树里，主目录未动）：

| 仓 | 工作树 | 分支 |
|---|---|---|
| kuboard-web-vben | `/Users/zhangyi/kuboard/kuboard-web-vben/.worktrees/brand-batch` | `feat/kubuddy-brand-2026-12-11` |
| kubuddy-service | `/Users/zhangyi/kuboard/kubuddy-service/.worktrees/brand-batch` | `feat/kubuddy-brand-2026-12-11` |
| kubuddy（文档站） | `/Users/zhangyi/kuboard/kubuddy/.worktrees/brand-batch` | `feat/kubuddy-brand-2026-12-11` |

---

## 8. 本批（2026-12-12）：剩余 6 项页面差异闭环

**取证先行**：每一项先从原版前端产物（911 个 chunk）或原版 Java 反编码逐字确认原版行为，再改复制侧；
本批**没有凭印象改**，没有凭“大概似”改。

环境（实测）：原版 `http://10.10.10.23:30896`（集群内 `kb-orig.kuboard.svc.cluster.local`），
复制 `http://10.10.10.23:30893`（`kuboard.kuboard.svc.cluster.local`）。
注：任务书写的 `10.10.10.22:30896/30893` 在本机不可达（ICMP 100% 丢包，两端口超时），
而 `10.10.10.23` 同群可达（实测 5/5 次都 200，单次 2–22s）；两者指同一套服务（原版 kuboard v4.3.7.1 / 复制 kubuddy）。

### 8.1 逐项闭环

#### ① `/helm/releases/list`（已闭环）

| 项 | 内容 |
|---|---|
| 取证 | 原版产物 `index-V_Z4P82Z.js`（逐字）：列集 `B` 的前两项是 `isShow:!1` 的**隐藏列**，只用 `search.render` 把 `KbSelectCluster`/`KbSelectNamespace` 两个选择器渲染到 ProTable 搜索区（带标签「集群」「命名空间」，`i18n: search.cluster/search.namespace`）；**全页无关键字输入框**；`pagination:!1` ⇒ 无分页器；「安装」在 `tableHeader` 槽（type=primary）；名称单元格是 `el-link`（`underline:"never"`，包在 `span[data-testid="release-row"]`）；状态用 `HelmReleaseStatusTag`（`el-tag` effect=dark size=small）；更新时间用原版 `gg()`（`YYYY-MM-DD HH:mm:ssZ`，早于 2000-01-01 显 `--`）；行内操作是「详情」/「升级」两个 `el-button link`；集群/命名空间从 **URL query** 读（缺省 `default`，集群不在可访问列表则取第一个）。 |
| 取证（「仓库管理」归属） | `grep -l '仓库管理' *.js` 全 911 chunk 仅命中全局 i18n + `/helm/marketplace/list` 的页面 chunk（`index-D82FEwsc.js`）→ 「仓库管理」在**市场页**，不在 release 列表页（原版同名页面在 `menu.yaml`：`/helm/marketplace/repos` 是抽屉页）。 |
| 修改点 | `apps/web-ele/src/views/k8s/helm/releases/index.vue` 整页重做：「集群 / 命名空间」带标签搜索卡 + 表头「安装」；删除自加的「请输入 Release 名称」；名称→ `el-link(underline=never)`；状态→ `HelmReleaseStatusTag` 颜色映射；更新时间→ `formatDateTime()`（原版 `gg()` 口径）；行内操作→ `el-button link`；列宽/顺序按原版数组；从 `route.query` 读集群/命名空间；「安装」带 query 进安装页。 |
| 验证（实测） | 现网双侧采集（内网 pod，1920×1080，r13）：原版 buttons = `['查询','重置','安装']`，labels = `['集群 home-k8s','集群','命名空间 default','命名空间']`；复制侧 buttons **完全一致**，搜索卡标签两侧一致（截图目视：两侧都是「集群: [home-k8s] 命名空间: [default] + 查询/重置」的搜索卡）；复制侧 labels 里的其余项是**表行数据**（复制侧该命名空间有 1 条 release、原版 0 条，属数据差而非结构差）。r10 里的差异（缺「命名空间/集群」、多「仓库管理」、有分页器）均已消失（两侧 totalText 均为空）。 |
#### ② events / audit 单元格可点性（已闭环）

| 项 | 内容 |
|---|---|
| 取证 | 原版列表壳 `index-BQlyqNJs.js`（K8sObjectList）逐字：`name: I(d=>[k(Va,{name:d.row.data.metadata.name,deleting:...,link:Pt(d.row),onOpen:...})])`，且 `const Pt=e=>!!b.meta.hasDetailsPage&&se({..._e,authCluster:e.clusterId,authNamespace:e.data.metadata.namespace,authVerb:"get"})` ⇒ **名称是否可点由「该资源有详情页」（+get 权限）决定**，不是无条件可点。事件页 `index-SEIesUJP.js` 的「关联对象」列则是 `el-tag(kind)` + `el-link(name)`（`onClick` → `routeToInvolvedObject`）。审计页 `index-DnZxYhtB.js`：「请求编号」列是 `el-link`（**无 href / 无 target / 无 onClick**，仅外观），真正的行为是**行点击**→开审计详情弹窗。 |
| 取证（现网对账） | 两侧 login-menu 的 `meta.hasDetailsPage` **完全一致**：`/k8s/api/events` = false、`/k8s/apiextensions.k8s.io/customresourcedefinitions` = false、`/k8s/api/nodes` = true。 |
| 修改点 | `views/k8s/resource/index.vue`：新增 `nameLinkEnabled = currentMenuNode?.meta?.hasDetailsPage === true`，名称单元格的 `KbObjectName` 改为 `:link="nameLinkEnabled"`（不再无条件可点）。「关联对象」链接保持不变（已与原版一致）；「请求编号」与行点击开详情的实现在 r11 批已对齐，本批复采确认。 |
| 验证（实测） | r11 侧已修、r12 复采再确：事件 / CRD 两页的首行「名称」两侧均为**纯文本**（无 `a`/`button`）。 |

#### ③ `config/systemconfigs` 字段（已闭环；另更正一处口径错误）

| 项 | 内容 |
|---|---|
| 取证（口径更正） | **「原版 15 项表单字段」这个数字不对**：原版 `/config/systemconfigs` 是 **11 个页签**，默认页签（JWT Token）**3 个** `el-form-item`（标签是英文字面量 `authTimeSalt` / `jwtTokenPublicKey` / `jwtTokenPrivateKey`，现网双侧采集完全一致）；全页签合计 119 个 `el-form-item` 调用点。「15」应归属 **`/audit/event` 的过滤区 15 项**（6.5.13 已闭环），在本文档族里属**串号**。 |
| 取证（字段集） | 原版页签 chunk 逐个取证：`ConfigLogin-CxBkDbBk.js`（38 项 / 7 分组）、`ConfigLogLevel-C7JA8bn9.js`（5）、`ConfigAudit-CK3funPk.js`（5）、`ConfigBranding-D33uVDpy.js`（11）、`ConfigBackup-0nxF_Apk.js`（3）、`ConfigClusterSync-Dnv6kbB8.js`（11 全局）——每项的**中文标签、控件类型、占位、分组、后端字段名**（包括 i18n key ↔ 后端字段名不同的 5 处：`initPwdValidDays→initPasswordValidDays`、`modifyPasswordValidDays→modifyPasswordValidDays`、`lockAccount→passwordPolicy.maxPasswordRetryCount`、`oidcEnable→enableOidc`、`oidcBackchannelEnabled→oidcBackchannelLogoutEnabled`）。 |
| 修改点 | 新增 `views/config/systemconfigs/components/fieldSpecs.ts`（按上述 chunk 逐项取证的规格表）；`ConfigFieldEditor.vue` 改为**按规格表渲染**（中文标签 + 控件 + 占位 + 分组标题，支持 `a.b` 嵌套路径），不再拿后端键名当标签；表外的后端新字段仍以原键名渲染（不丢数据）；「审计策略设置」页签补回原版页内的 5 个表单项（原先只有一个「前往审计策略」跳转按钮）。 |
| 验证（部分实测） | 现网双侧采集：默认页签 tabs = `JWT Token / 集群缓存设置 / 日志参数设置 / 用户登录设置 / 审计策略设置 / 界面设置 / 节点 Shell / MCP Server / 配置备份 / 节点分池 / 菜单项设置`（两侧逐项一致），formLabels = `authTimeSalt / jwtTokenPublicKey / jwtTokenPrivateKey`（两侧一致），toolbar = `['重新生成']`（两侧一致）。非默认页签的字段集是按 chunk 推宗（采集器不点页签），已在代码里按证据落实。 |
#### ④ 集群列表的 K8s 版本（已闭环；差异在两侧**登记记录**，不是代码路径）

| 项 | 内容 |
|---|---|
| 取证（代码侧两侧逐字同款） | 原版 `SelectorService.java:137` `clusterItem.setVersion(this.parseGitVersion(item.getCacheK8sVersion()))`（`parseGitVersion`：186-198 行，**catch(Exception) 吞掉异常**）→ 版本值只来自 `kb_cluster.cache_k8s_version` 里的 `gitVersion`；复制侧 `biz/service/cluster_cache.go:152` 同口径 `selectClusterVersion(row.CacheK8sVersion)`。写入端两侧也一致：原版 `ClusterService.importOrUpdateCluster` 先拿 `/version` 再落库（且**只在导入/更新时写**，没有定时刷新）；复制侧 `biz/service/cluster_extra.go` 的 `importOrUpdateCluster` 同款（拿 `/version` → 落 `cache_k8s_version`）。 |
| 取证（现网实测） | 两侧各自的集群登记记录**时间不同**：原版库 `kuboard_orig.kb_cluster` 的 home-k8s 登记于 **2026-12-04**（k3s 已升到 1.37.2）→ `v1.37.2+k3s1`；复制侧库 `kuboard.kb_cluster` 的 home-k8s 登记于 **2026-11-21**（当时还是 1.37.0）→ `v1.37.0+k3s1`。集群当下真实版本是 `v1.37.2+k3s1`（`kubectl get nodes` 四台节点全是）。 |
| 闭环动作 | 走**原版同款入口**：`PUT /api/cluster.kuboard.cn/v4/cluster/{uid}`（原版 `ClusterController.updateCluster` → `importOrUpdateCluster` + `restartSync`；复制侧同路由），用复制侧自己库里已存的 kubeconfig 凭据重新导入，使 `cache_k8s_version` 重新取自活体 apiserver。实测结果：复制侧 `GET /api/cluster.kuboard.cn/v4/cluster` 现回 `gitVersion = v1.37.2+k3s1`（与原版一致）、描述补成与原版相同的「home-k8s 对拍」，`import_status=success` / `cache_health_status=ready`。 |
| 仍存的差异（说明，非本项范围） | ① uid：原版 `a2os0vi1dzwg` / 复制 `a1epkbpw0buo` —— uid 是**导入时在本部署生成**的（原版 `importCluster` 里 `KbUid.generateShortUid()`），两套部署各自生成，不可能相同；② `importType`：原版 token / 复制 kubeconfig ——复制侧沿用自己那套可用凭据，不动认证材料。 |

#### ⑤ `/k8s/resource-map` 缩放控件（已闭环；早前「多 6 个控件」结论被推翻）

| 项 | 内容 |
|---|---|
| 取证（推翻早前结论） | 原版 `GraphCanvas-C2k9xXte.js` 的 VueFlow 默认插槽**无条件**渲染 `U(Y(po))`（vue-flow `Controls`，`style-D7AHmKC4.js`：`showZoom/showFitView/showInteractive` 默认全为 `!0`，位置左下）与 `U(Y(ba),{class:"resource-map-minimap"})`（MiniMap）；右下 `U(Y(Nn),{position:"bottom-right",class:"custom-controls"})` 内 3 个 `el-button`：**第一个就是「适应屏幕」**（`resourceMap.fitToScreen`，纯图标）。原版 CSS 无 `display:none` 隐藏它们。⇒ **原版确实有** `+`/`−`/fit-view/锁 四个画布控件 + MiniMap + 右下 Panel 三钮；早前「复制多出 6 个控件」的成因是**采集时原版画布超时未渲染**（已 REFUTED）。 |
| 取证（原版缩放语义） | 原版：`min-zoom:.1` / `max-zoom:3` / 默认 `zoom:.8`；左下 fit-view = `fitView({padding:.1})`；右下「适应屏幕」 = `fitView({padding:.2,duration:300})`；「100%」 = `zoomTo(1)`（d3 scaleTo，**以视口中心为锚**）；MiniMap `pannable:false` / `zoomable:false`；整个 VueFlow 被 `nodes.length>0` 门控（空图时不渲染控件）。 |
| 修改点 | `views/k8s/resourceMap/index.vue`：① 右下 Panel 补「适应屏幕」**纯图标**钮（Element Plus `Aim` 字形，路径逐字取自原版产物，padding 0.2），左下 fit-view 保持 padding 0.1；② 小地图去掉拖拽/缩放与 `<title>`（原版不可拖）；③ `MIN_ZOOM` 0.02 → **0.1**；④ zoom100 改以**视口中心**为锚；⑤ 空图时不渲染小地图/缩放控件/Panel；⑥ 锁按钮图标换原版 lock/unlock 字形。 |
| 验证（实测） | 现网双侧采集（21920×1080，先点掉原版左下角的「检测到新版本」提示）：两侧 `buttons` 集合**完全相同** = `['数据源 10','关系类别 7/8','刷新','100%','居中']`（图标钮无文字，不进入文字集合）；截图目视：右下三钮位置/顺序一致。 |
| 仍存差异（说明） | ① 锁按钮**语义**：原版是 vue-flow `showInteractive`（切「元素可交互」：节点可拖/可连/可选），复制侧是「锁定视角」；本批**只对齐字形**，未换语义（原版的 interactive 需要节点拖拽能力，复制侧画布无节点拖拽实现，做成空操作会同样失真）。② 页面布局：原版 `/k8s/resource-map` 是**整屏页**（不套主布局），复制侧目前仍套在应用壳内 —— **本项范围外**，两侧菜单都声明 `isFull: true`（`menu.yaml` 逐字一致），差异在前端路由生成环节，已登记为下一批待办。 |

#### ⑥ 登录页语言钮（已闭环）

| 项 | 内容 |
|---|---|
| 取证 | 原版 `Version-DGhxC9JW.js`（`Language` 组件）逐字：外层 `el-tooltip`（content=`语言` / `Language`，placement=bottom，show-after=400），内层 `el-dropdown trigger=click`，项 = `简体中文` / `English`，**当前语言项 `disabled`**（置灰不可选），切换后 `locale=l` + `setGlobalState("language",l)` + **`location.reload()`**；触发元素是 `KbHeaderIconButton`，其默认插槽**只渲染 `el-icon`**（无文字节点）、图标 `ElIconSwitch` → **纯图标钮**。语言组件只出现在**页面右上工具条**（`index-BciWXJO-.js`：`div.login-toolbar` = 版本号 + 明暗切换 + 语言）与应用顶栏，**登录卡片内没有**。 |
| 修改点 | ① 共享组件 `packages/effects/layouts/src/widgets/language-toggle.vue` 改成原版形态（纯图标钮 + `ElIconSwitch` svg 字形逐字取自原版产物 + tooltip + 下拉中当前项置灰 + 切换后 `location.reload()`）；② 删掉**登录卡片内**那个带「中文 / EN」文字的多余语言下拉（原版卡片内没有语言钮），语言钮由工具条的共享组件承担。 |
| 验证（部分实测） | 现网复制侧登录页已无「中文」文字钮，右上工具条的语言钮为纯图标（图标字形与原版 `ElIconSwitch` 逐字一致）。下拉项「简体中文 / English」与原版文案一致。 |
### 8.3 本批未闭环 / 登记待办（不属于本批 6 项）

| 项 | 说明 |
|---|---|
| resource-map 页面布局 | 原版 `/k8s/resource-map` 是**整屏页**（不套主布局），复制侧仍套在应用壳内。两侧菜单 `menu.yaml` 都声明 `isFull: true`（逐字一致），复制侧 `menu-adapter.ts:248` 也把 `isFull` 映射成 vben `noBasicLayout`，但路由生成后页面仍套壳 ⇒ 差在前端路由生成环节，需单独排查。 |
| resource-map 锁按钮语义 | 原版 = vue-flow `showInteractive`（元素可交互），复制侧 = 「锁定视角」；本批只对齐字形。 |
| 事件页筛选区展开口径 | 原版 ProTable 的搜索区是**窗口宽依赖**（宽屏展开、窄屏收起）；复制侧的筛选条恒定展开 ⇒ 宽屏下两侧的左右差异（原版 1600 宽时原版收起、复制侧仍展开）。属缩放口径问题，不属本批。 |
| `systemconfigs` 非默认页签 | 原版页签的字段集是按 chunk 推宗（采集器不点页签）；本批已按证据落实，但未做逐页签的活体 DOM 复核。 |
| uid / importType | 两侧集群登记的 uid 与导入凭据类型不同（详见 ④）。 |

### 8.3.1 链路与部署口径（实测记录）

| 项 | 实测结果 |
|---|---|
| 任务书写的入口 `10.10.10.22:30896 / :30893` | 本机**不可达**（ICMP 100% 丢包；四个端口连连超时）。实际可用的是**同一套服务的另一个 IP**：`10.10.10.23:30896`（原版）/ `10.10.10.23:30893`（复制），两者指同一套 kuboard v4.3.7.1 / kubuddy 服务（同一个 prod-home 集群的 `kb-orig` / `kubuddy-service`）。 |
| 前端部署 | `SKIP_BACKEND=1` + 分块投递（256KB）→ `kubuddy-service` 重启；现网 `sha256(/app/public/index.html)` = `3676a4ba43e5aa9b9b4ccd11d2b30b4fda721a2900623f650b013f0c407fafdf` 与本地 dist **逐字节一致**；`/ping` 200。 |
| 部署与分支的时序 | 现网投递的是**本批改动 + rebase 前的 main**；rebase 到并行会话的新 main 只带来了他们的 5 个提交（备份页 YAML 导入 / modify-version 排序 / cspell），**不涉及本批 6 项页面**；当时链路已断（下文 §8.3.2），未重新投递。 |
| 最后实测时链路状态 | 23:4x 后体现办网到集群的通道**再次不可达**（`10.10.10.23:30893/30896` 与 `10.10.10.22:6443` 全部超时），属本机出口链路的日常抖动（历史上反复出现，与应用无关）；因此本轮最后一个活体探针（复制侧首行单元格可点性）未能在链路断开后补拍。 |
### 8.4 分支 / 工作树 / 推送

| 仓 | 工作树 | 分支 |
|---|---|---|
| kuboard-web-vben | `/Users/zhangyi/kuboard/kuboard-web-vben/.worktrees/diff6` | `feat/kubuddy-diff6-2026-12-12` |
| kubuddy-service | `/Users/zhangyi/kuboard/kubuddy-service/.worktrees/diff6` | `feat/kubuddy-diff6-2026-12-12` |

主工作树未动（未 stash / 未覆盖 / 未丢弃并行会话的未提交改动：
`kuboard-web-vben` 主工作树里的 `tools/kb_capture2.cjs` / `kb_diff_pages.cjs` 等 7 个未跟踪脚本**原封不动**，
本批只在 `/tmp` 里做了**副本**并改了窗口/等待参数（不影响原文件）。
### 8.2 全量复采（86 页，实测）

**差报口径**：固定口径 `KB-DIFF-CALIBER/2026-12-13`（口径名 / 判定规则 / 与历史批次的可比性见 §5.1）。
两套口径的计数都由 `tools/kb_diff_caliber.mjs` 一处出，工具文件与 sha256 见 §5.1。

**采集口径**（页面清单与 r10 同一条：`evidence/ab-paths-r10.txt`，86 条，两侧**串行**采集）：

- 采集器：`tools/kb_capture_r14.mjs`（**本批新增**，在 r10 的采集器 `tools/kb_ab_capture.mjs` 基础上改；
  相对 r10 只改五处：① 视口固定 **1920×1080**（原版 ProTable 搜索区的展开/收起是**窗口宽依赖**的，
  1600 宽时原版会把「查询/重置/展开」收起来）、② 采集前点掉原版左下角的「**检测到新版本**」提示
  （它**浮在左下角**，正好盖住 `/k8s/resource-map` 的缩放控件）、③ 追加结构集合抽取（供 KB-CAL-2，
  选择器逐字沿用 r13 的采集器）、④ 口令走 `--creds` 文件、不落命令行、⑤ 采集侧自愈（见下）；
- 一次采集**同时产出两套 schema**：主文件（r10 schema，喂 KB-CAL-1）+ 副文件 `.struct.json`
  （r13 schema，喂 KB-CAL-2）⇒ 两套口径的计数出自**同一次采集**，互相可比，也各自与历史批次可比；
- 基线：原版 `http://10.10.10.23:30896`（集群内 `kb-orig.kuboard.svc.cluster.local`）
  ↔ 复刻 `http://10.10.10.23:30893`（`kuboard.kuboard.svc.cluster.local`）。
  ⚠️ **本轮复采时办公网到集群节点段（10.10.10.x）整段不可达**（ICMP 100% 丢包，两个 IP 的
  30896/30893 与 `10.10.10.22:6443` 全部超时）⇒ 改走 **`prod-home-tunnel`**（`127.0.0.1:16444`
  的既有隧道）做 `kubectl port-forward`，把 `svc/kb-orig:80` / `svc/kuboard:80` 转发到本机
  `127.0.0.1:30896` / `:30893` 后采集。**同一套服务、同一批 Pod**（已核：原版前端产物
  `index-BKoGh5c-.js` 与直连时一致），只是入口路径变了；
- 等待参数：`--settle 12000 --navwait 3000 --rowwait 30000`（原版渲染慢，短等待会采到半成品；
  `rowwait 30000` 与 r10 同值，避免把「慢链路首屏未出」误判成「列表为空」）；
- **两侧串行**采集（r10 是并发采，同一 admin 账号触发单会话互踢 `StaleLogin`；r12 并发采集已废弃）。

**采集侧自愈（本轮踩到的三坑，均已修进采集器）**：

| 坑 | 现象 | 根因 | 处置 |
|---|---|---|---|
| 会话被顶掉 | 复采中整片采到 `rows=0 / th=0` | 原版/复刻 `login-config` 都是 `allowMultipleLogins: false` ⇒ **同一 admin 账号在别处登录一次**（并行会话的活体探针）就把本采集顶回 `/login?to=…` | 采集器检测到路由变成 `/login` 即**重登重采**（最多 4 次/页） |
| 采集期异常 | 单页直接判失败（`Execution context was destroyed`） | 采集中页面被导航掉（重登录 / 路由守卫跳转） | 采集期异常改为**可重试**，不再直接判该页失败 |
| 登录态误判 | `/config/systemconfigs` 连续 7 次采不到 | 判据顺带查了「页面上有没有 password 输入框」，而该页表单里**有口令类输入框** ⇒ 被误判成被踢 | 登录态判据**只认路由**（`/login` 前缀），不用页面内容 |

**实测结果**（r14，2026-12-13T07:36:48.352Z）：

| 口径 | origPages | minePages | common | identical | pagesWithDiff | onlyOrig / onlyMine |
|---|---|---|---|---|---|---|
| **KB-CAL-1 逐页语义指纹差 v4**（主口径，与 r9/r10 同口径） | 86 | 86 | 86 | **57** | **29** | 0 / 0 |
| **KB-CAL-2 结构集合差 v1**（副口径，path 主键） | 86 | 86 | 86 | **16** | **70** | 0 / 0 |

证据：`evidence/ab-diff-r14.md` / `evidence/ab-diff-r14.json`（两套口径的完整明细 + 口径元数据）、
原始采集 `evidence/ab-r14-orig.json` + `evidence/ab-r14-mine.json`（r10 schema）、
`evidence/ab-r14-orig.struct.json` + `evidence/ab-r14-mine.struct.json`（r13 schema）、
页面清单 `evidence/ab-paths-r10.txt`（与 r10 同一条）。

#### 8.2.1 口径勘误：r13 的 11/71 不可复现（此前未发现）

本批为「固定口径」把 r13 的差报工具冻结进仓（`tools/kb_diff_pages_v1.cjs`）后，用**已入库的 r13 快照**
复跑，发现 **r13 自己入库的差报产物与它自己的快照对不上**：

| 复跑方式 | common | identical | pagesWithDiff | onlyOrig / onlyMine |
|---|---|---|---|---|
| r13 已入库的差报产物（`evidence/ab-diff-r13.json`，原文面） | 82 | 11 | 71 | 0 / 0 |
| 同一工具 + r13 快照，按 **url** 主键复跑 | 81 | 11 | 70 | 1 / 1 |
| 同一工具 + r13 快照，按 **path** 主键复跑（本批冻结默认） | 86 | 14 | 72 | 0 / 0 |

根因有两层：

1. **url 主键把同一个逻辑页拆成两条路由缺失**：`/k8s/resource-map` 两侧的 clusterId 不同
   （原版 `a2os0vi1dzwg` / 复刻 `a1epkbpw0buo` —— 两个环境本就不是同一集群）⇒ 按 url 去重时，
   这**同一个逻辑页**被拆成「仅原版有 / 仅复刻有」两条，两条都不参与逐页比对；
2. **r13 的快照与它的差报产物不是同一对**：r13 差报产物里 `/k8s/resource-map` 只有 1 行且
   两侧配成了一对，说明出产物时两侧的 resource-map url **相同**；而已入库的两份 r13 快照里
   两侧 url **不同** ⇒ 产物与快照不同源。

⇒ 结论：**r13 的 11/71 不能当基线**。本批把 KB-CAL-2 的主键固定为 `path`（逻辑路径），
并把该工具冻结入库（含 sha256），从此 r13 的 11/71 只作弱参考，**基线改用 KB-CAL-1 的 r10 = 63/23**
（同工具同 schema，本批已复现验证）。

另一次并发采集（r12，两侧同时跑）结果为 identical 8 / pagesWithDiff 68，仍**废弃**：
并发时两侧互相抢资源，复刻侧大量页面被采到「空内容」（如 r12 采集里 `/k8s/api/events` 复刻侧 rows=0），
该数字污染了双侧差异口径 ⇒ 以串行为准（r13、r14 都是串行）。

#### 8.2.2 KB-CAL-1 的 13 类 reason 分两维：结构类 vs 活数据类

KB-CAL-1 的 13 类 reason 里，`cells` / `pager` / `pagerText` 比的是**活数据**（行内取值、分页总数）——
两个环境是两个集群，事件条数、集群列表取值本就不可能逐字相同 ⇒ 这三类**随批次波动**，
不是代码质量指标；其余 `header` / `sort` / `expand` / `cellLink` / `actions` / `toolbar` / `tabs`
/ `labels` / `empty` / `rowCount` 是**结构类**，才是页面实现是否对齐的指标。

按这一拆分做跨批次对账：

| 维度 | r10（KB-CAL-1） | r14（KB-CAL-1） | 变化 |
|---|---|---|---|
| identical | 63 | **57** | -6 |
| pagesWithDiff | 23 | **29** | +6 |
| ├ 仅活数据类差异（cells/pager/pagerText） | 9 | **18** | +9（环境噪声，非代码） |
| └ 含结构类差异 | 14 | **11** | **-3（真实收口）** |

⇒ **可直接比较的数字是「含结构类差异」那一行**：r10 = 14 → r14 = **11**，**净收口 3 页**。
identical 那一行（63 → 57）**不能**当成「退步 6 页」来读：其中 9 页的增加来自
`cells` / `pager` / `pagerText` 的活数据波动，与复刻实现无关。

结构类差异页的逐页去向（r10 → r14）：

| 去向 | 页数 | 页面 |
|---|---|---|
| **已收口**（r10 有结构差、r14 无） | 9 | `/audit/event`、`/cluster/modify-version`、`/config/backup`、`/config/health`、`/helm/releases/list`、`/k8s/api/events`、`/k8s/apiextensions.k8s.io/customresourcedefinitions`、`/k8s/resource-map`、`/layout` |
| **仍存在** | 5 | `/`、`/cluster/export`、`/k8s/api/nodes`、`/k8s/apps/daemonsets`、`/k8s/snapshot.storage.k8s.io/volumesnapshots` |
| **新增** | 6 | `/audit/policy`、`/auth/groups`、`/auth/roles`、`/k8s/apps/deployments`、`/k8s/apps/statefulsets`、`/k8s/rbac.authorization.k8s.io/roles` |

> ⚠️ 「新增」里的 5 页要特别说明，**它们不是复刻把已有列删了，而是原版基线前移**：
> r10（12-11）时原版的工作负载列表**还没有** `镜像` / `策略` 列、RBAC 列表还没有 `操作范围` 列、
> 角色页还没有 `更新时间` 列、`/audit/policy` 也没有那 3 个页签；到 r13（12-12）起原版**自己长出了**
> 这些列/页签（r13、r14 两次复采原版侧都稳定复现，硬导航重采也一致），而复刻侧的列定义
> （`apps/web-ele/src/views/k8s/resource/columns.ts`）仍停在 r10 的形状 ⇒ 这是**待补项**，不是回归。
> 另 `/auth/groups` 是复刻侧多一个 `创建时间` 标签（真实小差异，1 处）。

**复现命令**（本轮；工具在 **kuboard-web-vben** 仓）：

```bash
# 0) 链路：办公网到集群节点段不可达时，走既有隧道做端口转发
export KUBECONFIG=$HOME/.kube/config
kubectl --context prod-home-tunnel -n kuboard port-forward --address 127.0.0.1 svc/kb-orig 30896:80 &
kubectl --context prod-home-tunnel -n kuboard port-forward --address 127.0.0.1 svc/kuboard 30893:80 &

# 1) 两侧串行采集（同一页面清单、同一视口；口令走文件不落命令行）
cd kuboard-web-vben
node tools/kb_capture_r14.mjs --base http://127.0.0.1:30896 --side orig --creds `/.credentials/kubuddy-admin-kb-orig --out /tmp/r14-orig.json --paths-file ../kubuddy-service/docs/comparison-2026-12-11/evidence/ab-paths-r10.txt --settle 12000 --navwait 3000 --rowwait 30000 --logintimeout 300000
node tools/kb_capture_r14.mjs --base http://127.0.0.1:30893 --side mine --creds `/.credentials/kubuddy-admin-prod-home --out /tmp/r14-mine.json --paths-file ../kubuddy-service/docs/comparison-2026-12-11/evidence/ab-paths-r10.txt --settle 12000 --navwait 3000 --rowwait 30000 --logintimeout 300000

# 2) 固定口径出计数（两套口径一次出，含口径元数据与工具 sha256）
node tools/kb_diff_caliber.mjs --orig /tmp/r14-orig.json --mine /tmp/r14-mine.json --orig-struct /tmp/r14-orig.json.struct.json --mine-struct /tmp/r14-mine.json.struct.json --json /tmp/ab-diff-r14.json --md /tmp/ab-diff-r14.md

# 3) 口径自检：用已入库的 r10 快照复跑，验证仍逐字复现 63/23
node tools/kb_diff_caliber.mjs --orig ../kubuddy-service/docs/comparison-2026-12-11/evidence/ab-r10-orig.json --mine ../kubuddy-service/docs/comparison-2026-12-11/evidence/ab-r10-mine.json --orig-struct ../kubuddy-service/docs/comparison-2026-12-11/evidence/ab-r13-orig.json --mine-struct ../kubuddy-service/docs/comparison-2026-12-11/evidence/ab-r13-mine.json
```

**6 项的逐项实测证据**（r13 双侧同工具同参数）：

| 项 | 原版 | 复制 | 结论 |
|---|---|---|---|
| `/helm/releases/list` | buttons `['查询','重置','安装']`；labels `['集群 home-k8s','集群','命名空间 default','命名空间']`；th 9 | buttons **完全相同**；labels 同集；th 9 | 闭环 ✅ |
| `/k8s/api/events` | buttons 9 项；th 11；首行「名称」**不可点**（现网 DOM 探针：无 `a`/`button`），「关联对象」**可点**（`el-link el-link--primary is-hover-underline ml5`） | buttons 同集（多一条是行内数据）；th 11 | 名称可点性：原版不可点 → 复制侧改为**不可点**（现网 DOM 探针） | 闭环 ✅ |
| `/audit/event` | buttons `['查询','重置','展开']`；th 17；rows 20 | buttons **完全相同**；th 17；rows 20 | 闭环（r11 批已改，本批复采确认） ✅ |
| `/config/systemconfigs` | buttons `['重新生成']`；labels `['authTimeSalt','jwtTokenPublicKey','jwtTokenPrivateKey']`；tabs 11 项 | buttons **完全相同**；labels **完全相同**；tabs 11 项相同 | 闭环 ✅ |
| `/cluster/clusters` | buttons `['查询','重置','展开','导入集群','编辑','查看']`；版本值 `v1.37.2+k3s1` | buttons **完全相同**；版本值 **`v1.37.2+k3s1`（已同步）** | 闭环 ✅ |
| `/k8s/resource-map` | buttons `['数据源 10','关系类别 7/8','刷新','100%','居中']` | buttons **完全相同**；截图目视右下三钮位置/顺序一致 | 闭环 ✅ |

> 说明：r13 复采的复制侧是「**本批改动 + 2026-12-12 22:1x 之前的 main**」；后续 main 新增 5 个提交（备份页 YAML 导入 / modify-version 排序 / cspell）**不涉及本批 6 项页面**。

#### 8.2.3 六项在 r14 固定口径下的复核（结构维度）

按 **KB-CAL-1**（主口径）复核本批 6 项，**6/6 的结构差异为空**；其中 3 项另有**活数据类**差异
（事件条数 / 总数 / 行内取值 —— 两个环境是两个集群，内容本就不可能逐字相同）：

| 项 | 路由 | r14 KB-CAL-1 结论 | 原版/复刻 关键量 |
|---|---|---|---|
| 1 | /helm/releases/list | **identical**（0 差异） | toolbar 3/3、th 9/9、rows 0/0 |
| 2 | /k8s/api/events | **仍有差异**：cells,pager,pagerText | toolbar 8/8、th 13/13、rows 20/20 |
| 3 | /audit/event | **仍有差异**：cells,pager,pagerText | toolbar 3/3、th 18/18、rows 20/20 |
| 4 | /config/systemconfigs | **identical**（0 差异） | toolbar 1/1、th 0/0、rows 0/0 |
| 5 | /cluster/clusters | **仍有差异**：cells | toolbar 4/4、th 10/10、rows 1/1 |
| 6 | /k8s/resource-map | **identical**（0 差异） | toolbar 5/5、th 0/0、rows 0/0 |

六项里 KB-CAL-1 判 identical 的：3 / 6

> 结论：本批 6 项的**结构**对齐在 r14 口径下全部成立（与 §8.1 的逐项结论一致）；
> 仍报的 3 处差异全部落在 `cells` / `pager` / `pagerText` 这三类**活数据维度**上，
> 不是页面实现差异。
>
> 注：r13 的那张表是**当时**的取证（按钮 / 表头 / 页签 / 标签集合），见上方，作为历史记录；
> 本表是 r14 在**统一口径**下的复核结论，两者不冲突：r13 看集合，r14 看逐单元格 + 分页 + 可点性。
