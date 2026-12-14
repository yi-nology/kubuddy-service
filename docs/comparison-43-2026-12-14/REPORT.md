# 43 环境全量页面功能回归（2026-12-14）

环境：k3s43（`kubectl --context k3s43`，10.60.226.43，三台 aarch64 v1.32.5）

- 复刻（被验对象）：`http://10.60.226.43:30893`（kubuddy-service + kubuddy-frontend dist）
- 原版（活体基准）：`http://10.60.226.43:30895`（Kuboard v4.3.7.x，库 `kuboard_orig`）

本轮目标：对 43 环境做**全量页面功能回归**，修掉查实的问题并复测。

## 0. 结论

- 复刻 **266 页**（登录菜单全量）逐页走完；原版 **236 页**同跑作为基准，交集 236 页。
- 三个关键正确性指标全为 0：
  - **复刻渲染 404 页、而原版正常 = 0 条**；
  - **原版有数据行、复刻 0 行 = 0 条**；
  - 菜单树：原版独有路径 **0** 条，标题/组件不一致 **0** 条。
- 查实并修复 **2 处真缺陷**（均补回归测试 + 变异验证，已上线复测）：
  1. 分组子路由顺序 ⇒ `/k8s/workload` 用字面量 `:clusterId` 发请求（404）；
  2. 全局错误兜底把浏览器良性通知（ResizeObserver 循环）当应用错误。
- 其余 22 条 FAIL 判定为**与原版一致**或**环境数据问题**，逐项附证据（§4）。
- 复刻另有 **36 页**原版是 404 页而复刻正常渲染（复刻更全，非缺陷）。

## 1. 回归工具与口径

仓库此前没有 43 环境的全量页面巡检脚本（home 那套未入仓）⇒ 本轮新建
`kubuddy-frontend/tools/kb_full_regression.mjs`（已随修复一起提交）：

```bash
KB_USER=admin KB_PASS=*** node tools/kb_full_regression.mjs \
  --base http://10.60.226.43:30893 --out /tmp/report.json \
  [--paths a,b,c] [--cluster <uid>] [--limit N] [--ready ms] [--settle ms]
```

流程：登录（捕获 `login-menu` 响应取菜单树）→ 逐页访问 → 等表格出数据或空态 →
判级 `PASS / EMPTY / FAIL / SLOW / INFRA / NOTABLE`，退出码 1 = 有 FAIL。

两个口径必须写清楚，否则会把「与原版一致」误判成缺陷：

1. **导航用客户端路由**（`history.pushState` + `popstate`），不用 `page.goto`。
   硬导航会打到后端静态转发规则：`/audit/policy` 这类两段路径**在原版同样是 404**
   （见 §4.1 的 14 条静态路由对拍），用硬导航会把一致行为判成缺陷。
2. **k8s 页要钉住同一个集群**才能比行数：复刻库挂了 23 个集群（前端存
   `localStorage['kubuddy-current-cluster']`），原版只挂了 `k3s43`；默认选中的集群
   不同 ⇒ 行数差异全是环境差。两侧 `k3s43` 的 uid 也不同（复刻
   `a1nexfdjki68` / 原版 `a2mrz71m66f4`），故 `--cluster` 按侧分别传。

⚠️ 另一个坑：巡检脚本**不能对登录做 5 次重试**。口令错时会触发后端账号锁定
（`maxPasswordRetryCount=5` / 锁定 60 分钟，`kb_u_user.password_lock_count`），
反复重试会把 admin 锁死、反而堵住巡检。本轮脚本已改为**只试 2 次**，失败即退出。

## 2. 结果

| | 复刻 30893 | 原版 30895 |
|---|---|---|
| 页面数 | 266（菜单全量） | 236 |
| PASS | 42 | 39 |
| EMPTY（有表格 0 行） | 184 | 139 |
| FAIL | 24 | 44 |
| 无表格（表单/容器页） | 16 | 14 |

`EMPTY` 偏多的原因：所选集群里大量 CR 类资源为 0 实例；复刻菜单还比原版多 30 条
集群新装 CRD（istio / clickhouse / traefik hub 等）动态节点。EMPTY 未逐页用 kubectl
点数，只做了「原版有行而复刻 0 行 = 0」的交叉验证 + 代表性抽样。

## 3. 修复的两处缺陷

### 3.1 分组子路由顺序 ⇒ `/k8s/workload` 用字面量 `:clusterId` 发请求

**现象**（`tools/kb_probe_page_net.mjs` 实测）：

```
404  /k8s-api/:clusterId/api/v1/namespaces/:namespace/pods/:name
404  /api/cluster.kubuddy.cn/v4/cluster/:clusterId
     {"message":"cluster.kuboard.cn/v4/Cluster/:clusterId is not found.","code":404}
```

**根因**：`/k8s/workload` 是菜单分组（无 component），其前两个子路由恰是隐藏的参数页
（`/k8s/:clusterId/.../pods/:name/log`、`/exec`）。vben 的 `generateAccessible` 会给
「有 children 的分组路由」自动加 `redirect = 第一个子路由` ⇒ 跳到参数模板路径 ⇒
浏览器把 `:clusterId` 当**字面量**段 ⇒ 详情页拿 `clusterId=":clusterId"` 去请求集群详情。
旧前端 `registerMenuRoutes` 专门修过这条（「落点选取跳过带路径参数的子页」），
vben 重写版漏了。

**修法**（`apps/web-ele/src/router/menu-adapter.ts`）：构造分组的 children 时把带 `:`
的子路由**排到最后**，让自动 redirect 落在真实页面上；全参数分组保持原序（不丢路由）。

**回归测试**：`router/__tests__/menu-adapter-collapse.test.ts` 增 2 例
（参数路由沉底、全参数分组保序），均已做变异验证（去掉修复必红）。

### 3.2 全局错误兜底把浏览器良性通知当错误

**现象**：`/config/health` 被判 FAIL，控制台出现
`[kb:app.error] 未捕获的脚本错误 {column:0, error:null, file:.../config/health}`。

**根因**：Chrome 在布局密集页抛
`ResizeObserver loop completed with undelivered notifications.` —— 页面功能不受影响。
原版没有这层兜底、不产生这类噪声 ⇒ 复刻侧不该把它算成 error、更不该弹提示。

**修法**（`apps/web-ele/src/utils/global-errors.ts`）：识别为良性浏览器通知后降级
`debug`，不记 error、不提示。**回归测试**：`utils/__tests__/global-errors.test.ts`
增 2 例（良性通知不提示、真脚本错误仍提示）。

## 4. 判定为「非缺陷」的项（附证据）

### 4.1 静态路由：复刻与原版逐条一致（14/14）

```
PATH                     复刻   原版
/                        200   200
/audit/event             200   200
/audit/policy            404   404   ← 两侧都 404（Spring 静态转发只认 /audit/event）
/auth                    200   200
/auth/users              200   200
/agent-change-plans      200   200
/app-management          200   200
/k8s/api/nodes           200   200
/helm/marketplace/list   200   200
/cluster/clusters        200   200
/profile/mfa             200   200
/nonexistent             200   200
/nonexistent/            404   404
/favicon.ico             404   404
```

### 4.2 分组节点渲染 404 页（13 条）

`/k8s/cluster-resources`、`/k8s/cr/app.k8s.io`、`/k8s/cr/chaosblade.io` 等。
原版**同类分组同样 404**（`/k8s/cluster-resources`、`/k8s/cr/app.k8s.io` 已复现），
且原版共有 36 页此类 404 而复刻正常 —— 属既有设计，非本轮回归。

### 4.3 `resource-name-to-kind` 400（6 条）

`/k8s/admissionregistration.k8s.io/validatingadmissionpolicies` 等页报
`400 不能找到对应的 apiGroup 和 resource`。实测该请求的 apiserver 侧是：

```
404  /k8s-api/a2n424b05zpc/apis/admissionregistration.k8s.io/v1/validatingadmissionpolicies
     the server could not find the requested resource
```

即**所选集群的 k8s 版本没有该资源**（DRA / VAP 类）。把集群钉到 k3s43 后同一接口
返回 **200**（`apiVersion=admissionregistration.k8s.io/v1`），后端 400 是照抄原版语义
（`mapResourceNameToKindByApiGroup` 找不到资源即 400）。页面此时仍渲染 14~16 行，
说明前端已降级。

### 4.4 跨集群预取的 403/401（环境数据）

`403 /k8s-api/a3572cfsc2kg/api/v1/namespaces`
（`User "system:serviceaccount:default:rm-lim" cannot list resource "namespaces"`）、
`401 /k8s-api/a34hv8mco4cg|a34hv91r1l34/api/v1/namespaces`（`Unauthorized`）。

来源：页面加载时对**所有集群**预取命名空间（范围选择器）。据此查库：

| 集群 | uid | 状态 | 原因 |
|---|---|---|---|
| k8s-226-100 | a34hv8mco4cg | error | 401 Unauthorized |
| k8s-226-120 | a34hv91r1l34 | error | 401 Unauthorized |
| （SA 权限） | a3572cfsc2kg | — | rm-lim SA 无 cluster 级 list namespaces |

23 个集群里其余 20 个 ready。属凭据失效/授权不足，不是代码缺陷；未改预取逻辑
（无原版参照，改动风险大于收益）。

### 4.5 `/profile/mfa` 412

`412 /api/login.kubuddy.cn/v4/login-mfa/enroll {"message":"管理员未启用 MFA"}`。
**原版完全一致**（同一路径同一条 412），因为环境 `ConfigLogin.enableMfa=false`。

### 4.6 `/cluster/clusters` 20 行 vs 原版 23 行

复刻库内 23 个集群、页面每页 20 条（`pageSize=20`，原版同样是 20 条/页）⇒ 20 行正确；
原版库只有 1 个集群却显示 23 行，是两侧数据量本身不同，不可直接比。

### 4.7 `/home/index` 行数差异

首页区块标题逐项对拍齐全：集群概览 / 当前集群概览 / 资源用量 / 资源对象计数 /
节点 Pod 分布 / 异常工作负载 / 最近事件 —— 与原版一致。行数差异来自环境（集群数量、
异常工作负载条数）。

### 4.8 `/helm/releases` 0 行

该页**按命名空间**列。实测同一集群：

```
namespace=default  条数=0
namespace=bianque  条数=1  (bianque / deployed)
```

符合原版语义，非缺陷。

## 5. 部署与复测

| 项 | 结果 |
|---|---|
| 前端构建 | `pnpm run build:ele`，vite 9.2s，index.html sha256 `2344f183…` |
| 后端二进制 | 未变（`de5aec28…`，与 12-14 上午构建逐字节一致，可复现） |
| 部署 | `bash deploy/k3s43/deploy.sh apply` 全绿；整包投递 sha 一致 |
| 线上=本地 | `/app/public/index.html` 与本地 dist **逐字节一致** |
| Pod | `kubuddy-service-688cc6f5c-vsnjc` 1/1 Running、0 重启 |
| 探针 | `/ping` 200、首页 200 |
| 日志 | 仅 1 条 Hertz 连接关闭 debug，无 error/panic |
| 复测① | `/config/health` → **PASS**（不再判脚本错误） |
| 复测② | `/k8s/workload` 的 `:clusterId` 请求**消失**，仅剩 §4.4 的 401/403 |
| 抽样复跑 | 40 页：PASS 16 / EMPTY 8 / FAIL 4 / 无表格 12，4 条 FAIL 均为 §4 已判项 |

前端分包清理（覆盖式只增不删的代价）：本轮清掉 592 个 macOS AppleDouble 伴生文件
与 2 个旧代分包，`/app/public` 现 658 个文件 / 15MB，index.html 指纹未变。

## 6. 未做 / 待办

- **未逐页用 kubectl 点数 184 个 EMPTY 页**（只做交叉验证 + 抽样）。
- **3 个集群的凭据/授权未修**（§4.4），需更新 `k8s-226-100`/`k8s-226-120` 的凭据、
  给 `a3572cfsc2kg` 的 SA 补 cluster 级 `list namespaces`。
- 抽样里 `validatingwebhookconfigurations` 曾出现 1 次 404 控制台错误，连跑 3 次
  **未复现**，判定为部署/分包清理窗口期的瞬态（`tools/kb_probe_all_fails.mjs` 可复跑）。
- 未动 `deploy.sh` 的 macOS tar 伴生文件问题（每轮会带进 `._*`）与
  `prune_public.sh` 的两道守卫中止问题 —— 两者仍建议修（见 12-14 部署记录）。
