# 零入口端点补齐（2026-12-03 跟进）

承接 `feature-gap-2026-12-03.md`。那份报告按「后端有路由、复刻前端无字面量」统计出 **17 条端点 / 7 个功能块**。
本次用**原版 4.3.7.1 构建产物**（`kuboard-v4.3.7.1-source/frontend/dist/assets/js`）逐块反查后，口径需要收敛。

## 一、口径订正：7 块里 2 块原版前端也没有入口

| 功能块 | 原版是否有前端入口 | 反查依据 |
| --- | --- | --- |
| Pod 容器文件下载/上传 | 有 | `Download-C1mfkNNi.js`、`Upload-C_CKXgW7.js` |
| 端口代理 / Addon 快捷链接 | 有 | `KuboardProxy-4sR22e5z.js`、`kuboard-proxy-DP7Y9RI7.js`、`AddonQuickLinks-Q9_g_NEv.js`、`AddonConfig-Dm-XfMrg.js` |
| 系统设置·禁用 K8s 资源 | 有 | `ConfigResourceDisable-D20yMS_c.js`（页面只用 menu-tree + PUT disabled） |
| 诊断·请求体大小探测 | 有 | `RequestSizePanel-D0Dl24gv.js` |
| K8s 能力探测 | 有（横切，非独立页面） | `k8sCapability-BhsBjZI1.js` store + `useK8sCapability-CNibDYLA.js`；被 Job / CronJob / DaemonSet / NetworkPolicy / VolumeClaimTemplate 等 8+ 表单引用 |
| OIDC `finish` | **无** | 全 dist 0 处命中；原版只走 `callback` → `/login/oidc-callback#token=` |
| MCP 订阅 SSE | **无** | 全 dist 0 处命中 |

另：`k8s-resources/disableable` 在原版只存在于生成层 SDK（`index-BKoGh5c-.js`），没有任何页面调用。

结论：**真缺口 5 块 / 15 条端点**；`oidc/finish` 与 `mcp-subscriptions/{id}` 是上游遗留路由，不计入复刻缺口。

- `oidc/finish` 仍然补了（低成本、真实可用）：落地页新增 `code`+`state` 分支，覆盖「IdP redirect_uri 指向前端」的部署形态；
  原 `#token` 分支保留，两条路径共用收尾逻辑。
- `mcp-subscriptions/{id}` **不补**（用户 2026-12-03 决定，按原版无入口结案）。理由：该端点只认 AK.SK（JWT 一律 401），
  且订阅由 MCP 客户端的 `resources/subscribe` 创建，后端注明「本仓暂无订阅创建入口」；浏览器侧既没有可用凭据、
  也没有可订阅对象，做出来只能是一个「把密钥填进网页」的自检框。

## 二、本次落地（复刻前端）

新增 API 层：`api/core/k8s-capability.ts`、`k8s-files.ts`、`k8s-proxy.ts`、`k8s-resources.ts`；
扩展：`api/core/diagnostics.ts`（`request-size` / `request-size-probe`）、`api/core/oidc.ts`（`finish`）。

新增组件与接线：

| 功能块 | 入口位置 |
| --- | --- |
| 容器文件 | `/k8s/<clusterId>/**/pods/<name>` 详情页「容器文件」按钮 → `PodFilesDialog.vue`（容器选择 + 下载 + 上传 + 两条预检） |
| 端口代理 | Service / Pod 详情页「端口代理」按钮 → `ServiceProxyDialog.vue`（端口列表 + 服务发现 + 5 种方法 + Blob 新窗口渲染） |
| Addon 快捷链接 | Addon 详情页重写：读 `kuboard.cn/v1 kuboardaddons` 的 `spec.quickLinks`，点链接落到端口代理对话框 |
| 禁用 K8s 资源 | 系统设置页「禁用 K8s 资源」→ `ResourceDisablePanel.vue`（menu-tree 树 + disableable 对账 + PUT 全量保存） |
| 集群能力 | 集群详情页 `CapabilityPanel.vue`（26 项能力 value / decision / decisionLog） |
| 请求体大小预算 | 平台健康诊断页 `RequestSizePanel.vue`（1KiB→8MiB 二分 + 上报诊断快照） |
| OIDC finish | `views/_core/authentication/oidc-callback.vue` 新增 `code`+`state` 分支 |

## 三、验证证据

门禁：`vue-tsc --noEmit` 0 错；`eslint` 0 问题；`vitest run --dom` 42 文件 / 364 用例通过；`vite build` 成功。

接口级（本地复刻 19091，admin 会话逐条真打）：

- `GET /api/cluster.kubuddy.cn/v4/k8s-capability` → 200，26 项，字段 `name/value/decision/decisionLog` 与接口声明一致
- `GET /api/system-config.kubuddy.cn/v4/k8s-resources/menu-tree` → 200（76 KB）
- `GET /api/system-config.kubuddy.cn/v4/k8s-resources/disableable` → 200（`total=56`）
- `GET /k8s-proxy/{c}/api/v1/namespaces/{ns}/{res}/{name}/proxy-discover/{port}` → 200
- 代理转发：`GET .../services/http:openresty:80/proxy/` → **200 且返回上游真实 HTML**；`POST` / `DELETE` → 405 且来自上游（证明 5 条同形路由都在转发）
- `GET /k8s-ws/request-size` → 200 `{accepted:true}`；`POST .../diagnostics/request-size-probe` → 200
- `GET /k8s-download/.../files?path=/etc/hostname` → 200、26 字节、`Content-Disposition` 同时给 `filename` 与 `filename*`；目录 → 400「暂不支持下载目录」；不存在 → 404
- `HEAD /k8s-download/...` 与 `HEAD /k8s-upload/...` → 200 + `X-Kuboard-Streaming: 1`
- `POST /api/anonymous.kuboard.cn/v4/oidc/finish?code&state` → 503 `oidc_not_configured`（与上游黄金一致）

43 部署：`FE=vben deploy/k3s43/deploy.sh bundle`（13:11 产物）→ 播种 Pod 解包 → `rollout restart deploy/kubuddy`；
线上 6 个新 chunk 的 md5 与本地 `dist` **全部一致**（`PodFilesDialog-C0-HlliF.js`、`ServiceProxyDialog-CD5UpnnZ.js`、
`CapabilityPanel-BaKHHTiU.js`、`ResourceDisablePanel-gbnzf5NF.js`、`RequestSizePanel-BGE-VZke.js`、`Addon-D7Iv5q2X.js`），首页 200。

## 四、已知未通项（非本次改动引入）

- **上传写盘**：复刻返回 504「检查容器内 dd 命令超时」；同一 Pod 用原版 19080 上传返回 200 但 `elapsedMs=33202`、`bytes=0`，
  随后回读 502 连接超时 ⇒ **两侧都写不进**，根因是本机集群 exec 往返时延远超 15s 探测阈值。下载链路正常。
- **页面级点击验收**：本地 19091 在应用内浏览器里登录未完成（提交后未跳转），43 侧 admin 口令未知 ⇒ 该维度未验收。
  已覆盖的替代证据：`vue-tsc` 对模板做类型检查、新组件与端点字面量确认进入产物、后端接口按预期应答。
