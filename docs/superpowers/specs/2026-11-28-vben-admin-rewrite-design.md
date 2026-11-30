# 前端全面重构到 vue-vben-admin v5.7.0 —— 设计文档

- 日期：2026-11-28
- 决策人：用户（张易）
- 指令原文：「vbenjs/vue-vben-admin 使用这个框架最新版 全面重构 前端 项目 自测 保证功能无异常 全都可以用」
- 已确认的两个前置决策（用户问卷）：
  1. **壳层方向：全套 vben 化** —— 壳层与表格/表单全部换成 vben 组件，不再追求与原版 Kuboard 的 DOM 逐节点一致；
  2. **框架版本：v5.7.0**（最新 release tag，`63a38dce`，2026-05-21；main 已有更新的未发布提交，本轮不追）。

---

## 1. 背景与现状（活体取证）

### 1.1 现有前端（`kuboard-web/`）

| 项 | 事实 |
|---|---|
| 技术栈 | Vue 3.5 + Vite 6 + Element Plus 2.9 + Pinia + vue-router（**无框架底座**，全部自研） |
| 路由 | **100% 后端菜单驱动**：登录后拉 `/api/login.kuboard.cn/v4/login-menu`（**362 节点 / 325 带 component`），前端 `registerMenuRoutes()` 动态 `addRoute`；静态 `routes.gen.ts` 仅 66 条菜单骨架 |
| 页面文件 | `src/views/**` 共 **380** 个 .vue；但后端菜单实际引用的只有 **183** 个（其余为未引用实现） |
| 规模分布 | **158 个是 k8s 资源列表页**（154 个 `index.vue` + 4 个专属：终端/日志/chart/repo）；业务专属页仅 ~25 个 |
| 共享组件 | 6 个（`ProTable` 320 行、`K8sTable`、`ApiErrorPanel`、`MenuTree`、`MenuIcon`、`ClusterPickerChrome`） |
| 布局 | 自研 `layout/index.vue`（581 行，含顶栏 + 后端菜单树 + 通知浮层） |
| 请求层 | 自研 `api/request.ts`（205 行，axios + 自定义信封/错误 toast 形态） |
| 验收资产 | 66 页 DOM 对拍（当前 **94.3% / 结构 95.5%**）、819 例 SPA 契约（**819/819**）、168 路 API 差分（**168/168**）、五门禁全绿 |

### 1.2 上游 vben-admin v5.7.0（已 clone 探查）

- **pnpm workspace + turbo** 单仓；`apps/web-ele` 即 Element Plus 版应用（本项目对位选择）。
- 核心包：`@vben/request`（axios 封装 RequestClient）、`@vben/access`（前端/后端两种权限模式）、`@vben/preferences`（主题/布局偏好）、`@vben/layouts`（BasicLayout/多标签页/菜单）、`@vben/common-ui`、`@vben/stores`、`@vben/hooks`、`@vben/locales`、`@vben/icons`。
- **关键事实**：`@vben/access`、`@vben/preferences`、`@vben/common-ui` **未发布到 npm**（仅 `@vben/hooks|request|layouts|stores` 有 1.0.1 旧版）⇒ **只能以单仓方式引入**，这是采用 monorepo 的事实依据，不是偏好。
- 构建：`pnpm build:ele` ⇒ turbo 11 tasks；本机实测 **13.7s** 构建成功。
- 安装：pnpm 自动切换到 packageManager 指定的 **pnpm@10.33.4**；npmmirror 源下 **18.6s** 装完。

### 1.3 本机约束

- Node v26.10.0（vben 声明 `^22.18 || ^24` ⇒ 需 `engine-strict=false`，已写入 `.npmrc`）；pnpm 可用；磁盘余 52GiB。
- **`kuboard-web/` 与 `kuboard-go/` 都不是 git 仓** ⇒ 新工程落在新目录 `kuboard-web-vben/`（**带 vben 上游 .git**，有版本控制与回滚），旧前端保留作回滚与对照。

---

## 2. 目标与非目标

### 目标
1. 前端**全面重构**到 vben-admin v5.7.0（工程底座、请求层、状态、权限、布局、表格、表单、国际化、主题、多标签页全部走 vben 体系）。
2. **功能无异常**：66 条路由 + 362 条后端菜单节点可达、可用；后端契约（819 SPA 契约 / 168 路 API 差分）**保持全绿**。
3. **自测可交付**：构建、类型、lint、关键页冒烟脚本化，结论附活体证据。

### 非目标（明确不做）
- 不追求与原版 Kuboard 的 **DOM 逐节点一致**（用户已选「全套 vben 化」）⇒ 原版 DOM 基线**失效**，需在 ISSUES.md 记档口径变更（不是悄悄改判据）。
- 不改 Go 后端行为；后端仅在**前端确有必要**时做最小适配。
- 不追 ISSUE-069（时区清单形态）等旧前端细节。

---

## 3. 架构

### 3.1 工程结构

```
kuboard-web-vben/                    （pnpm workspace，vben v5.7.0，已裁掉 antd/naive/tdesign/playground/docs）
├─ apps/web-ele/src/
│  ├─ api/core/http.ts              vben RequestClient 实例（Kuboard 信封 + 401 语义 + 错误提示）
│  ├─ api/{login,menu,cluster,k8s,auth,audit,config,diagnostics}.ts
│  ├─ router/routes/{core.ts,index.ts,modules/kuboard.ts}
│  ├─ router/menu-adapter.ts        后端菜单节点 → vben 路由/菜单适配
│  ├─ router/{access.ts,guard.ts}
│  ├─ layouts/basic.vue              vben BasicLayout + Kuboard 顶栏/通知浮层/菜单定制
│  ├─ store/{user.ts,menu.ts,cluster.ts}
│  ├─ views/…                       ~30 个页面（vben 组件重建）
│  ├─ adapter/                       Element Plus 组件映射（vben 自带）
│  └─ preferences.ts
└─ tools/deploy_fe.sh                构建部署唯一入口
```

### 3.2 关键适配点（逐条定口径）

| # | 议题 | 口径 |
|---|---|---|
| A1 | 后端菜单 → 路由 | `login-menu` 的 325 个带 component 节点 → 转 vben `RouteRecordRaw`（meta: title / icon / hideInMenu / keepAlive / authority）→ 动态 `addRoute`；**保留旧语义**：原版 view 模块不存在的节点**不注册路由** ⇒ 直达落 404（与原版一致，ISSUE-057 ①） |
| A2 | 侧边菜单 | vben BasicLayout 菜单源自路由表 ⇒ Kuboard 菜单树天然成为 vben 菜单；`meta.isHide` → `hideInMenu`；分组节点（无 component）不注册路由 ⇒ 不出现在菜单（对齐原版） |
| A3 | 全屏页 | `meta.isFull=true` 的页面（resource-map / 终端 / 日志）不套布局 ⇒ vben 路由用独立 layout 变体 |
| A4 | 请求层 | vben `RequestClient` + `responseReturn:'body'`；`responseInterceptor` 把 Kuboard 信封 `code!==200` 转错误；`code===401` ⇒ 清 token + 跳登录（vben 的 `authenticationFail`）；其余错误按 vben `errorMessageMode` 提示 |
| A5 | 权限 | Kuboard `accessRules` + 节点 `auth` ⇒ 映射 vben `meta.authority`（前端模式），后端鉴权仍以 Kuboard 后端为准 |
| A6 | 表格 | **VbenVxeGrid**（vxe-table）替代 el-table：列/筛选/分页/工具栏全部 schema 驱动 |
| A7 | 表单 | **VbenForm**（formily）替代 el-form |
| A8 | 通知浮层 | 原版「待办驱动自动展开」语义保留，但承载在 vben header slot 的 el-popover 内（不再自研 chrome-panel） |
| A9 | 国际化 | 迁入 vben locales 体系（zh-CN / en-US） |
| A10 | 主题 | vben preferences（暗色/亮色/主色/紧凑度）+ Element Plus 主题联动 |

### 3.3 页面策略（把 380 压到 ~30）

- **通用资源页**（1 套 list/detail/edit，VbenVxeGrid + VbenForm，schema 由「资源描述表」按 apiGroup/resource 推导）⇒ 覆盖 **154 个 k8s 列表页 + 54 个原本走兜底的资源**。
- **k8s 专属页** 4 个：K8sTerminal / K8sTerminalLogs / chartDetail / repoManager。
- **业务专属页** ~25 个：cluster(8) / auth(6) / profile(2) / audit(2) / config(1) / home(6) / login(2) / error(3) / agent-change-plans / about。
- 未被后端菜单引用的 ~197 个旧 .vue **不迁移**（旧工程整体保留作对照）。

---

## 4. 分阶段与验收门

| 阶段 | 内容 | 验收（必须全绿才进下一阶段） |
|---|---|---|
| **S0 骨架** | clone v5.7.0 / 裁剪 / pnpm install / 官方 build | ✅ 已完成：install 18.6s，`pnpm build:ele` 成功（11/11 tasks） |
| **S1 基建** | RequestClient/信封/401、user store、access、preferences、locales、**后端菜单→vben 路由适配**、布局骨架、登录页 | 构建+类型通过；复刻 19090 上**能登录、菜单渲染、首页可达**；部署后 HTTP 200 |
| **S2 资源页** | 通用资源页（list/detail/edit）+ 资源描述表 | 抽样 ≥10 类 k8s 资源路由可达且出数据；819 契约保持 819/819 |
| **S3 业务页** | cluster / auth / profile / config / audit / home / error | 66 条静态路由**全部可达**（逐条探测脚本）；168 路 API 差分保持 168/168 |
| **S4 自测与交付** | 冒烟脚本、门禁、部署链路改造 | 五门禁全绿；819 + 168 全绿；冒烟脚本 PASS；交付报告 |

---

## 5. 判据变更（必须显式记档）

原版 **DOM 逐节点对拍**基线在「全套 vben 化」下**必然失效**（壳与表格组件全换）。处置：

1. 在 `kuboard-go/docs/ISSUES.md` 新增一条（ISSUE-072）**显式记档**：原 94.3% 基线作废的原因、新的验收口径、旧的 DOM 基线文件归档位置。
2. **不删判据**：`kuboard-web/tools/page_diff.mjs` 与原版 DOM 报告保留归档，作为「vben 化前后的原版参照」，不作为 vben 版的门禁。
3. **保留硬门禁**：819 例 SPA 契约（框架层行为，与前端壳无关）+ 168 路 API 差分（后端契约）+ 五门禁（Go 侧）+ 新增**功能面自测**（66 路由可达性、关键页关键元素存在性、登录→菜单→页面链路）。

---

## 6. 风险与对策

| 风险 | 影响 | 对策 |
|---|---|---|
| vben 表格/表单组件与 Kuboard 业务语义（K8s 资源字段、RBAC 授权）差距大 | 页面返工 | 先做**通用资源页**（承载 154/183 页），用 schema 描述字段；专属页再逐个 |
| 后端菜单 362 节点 → vben 路由，路径冲突/绝对路径/隐藏节点 | 路由错位 | 沿用旧版已验证的「按 path 归并 + 有 component 才注册 + 移除同名静态路由」三原则（见旧 `router/index.ts`） |
| vben 依赖体量大、Node 版本声明不符 | 安装/构建失败 | `engine-strict=false`；已实测 install+build 通过 |
| Element Plus 与 vxe-table 视觉割裂 | 观感 | vben 官方即如此（web-ele 亦含 vxe 表格），属框架正统形态 |
| 旧前端是唯一可回滚副本（非 git） | 回退无门 | 旧 `kuboard-web/` **原地保留**，不动不改，作为回滚源与对照 |

---

## 7. 交付物

- `kuboard-web-vben/`：新前端工程（vben v5.7.0 单仓 + Kuboard 业务代码）
- `kuboard-go/public/`：新前端构建产物（部署后）
- `kuboard-go/docs/ISSUES.md`：新增 ISSUE-072（判据变更记档）+ S1~S4 进展条目
- 冒烟自测脚本（路由可达性 + 关键页元素 + 登录链路）
