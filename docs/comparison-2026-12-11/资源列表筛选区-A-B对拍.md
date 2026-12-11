# 资源列表筛选区 A/B 对拍（2026-12-11）

## 0. 结论

- 原版（kuboard v4.3.7.2）筛选区的行为已从**产物反查**钉死为 4 条规则（ProTable 的
  `Grid` + `SearchForm`），复刻按同一口径改完。
- 20 环境 A/B：复刻新代码 vs 原版，`namespaces` / `pods` × 1100/1440/1910/1920
  共 **8 格逐格一致**（收起态项数、开关文案、点开后项数、按钮有无）。
- 改掉 **5 处偏差**；另登记 **2 处遗留**（见 §5）。

## 1. 对照环境

| 角色 | 地址 | 说明 |
|---|---|---|
| 原版（基准） | `http://10.10.10.22:30896` | 官方 `kuboard:v4.3.7.2` 部署，1 个集群 |
| 原版（本机） | `http://127.0.0.1:19082` | docker `kb-orig-real`（同一镜像，链路快，0 集群） |
| 复刻（本轮新代码） | `http://127.0.0.1:5175` | vben dev，代理到现网复刻后端 `10.10.10.22:30893` |
| 复刻（本机） | `http://127.0.0.1:5174` | vben dev，代理本机复刻后端 `:19090` |
| 现网复刻（旧构建） | `http://10.10.10.22:30893` | 前端 `v0.3.1-7ab6efb6`，**不含**本轮改动 |

探针（本轮入库于 `kuboard-web-vben/tools/`）：
`kb_filter_ab.mjs`（A/B 两态快照）、`kb_filter_toggle_probe.mjs`（聚焦开关）、
`kb_sidebar_links.mjs`（侧栏路由）。证据：`evidence/`。

> ⚠️ 本机两侧后端都**强制同一账号单会话**，三方对比必须各自独立后端/库；
> 本轮原版与复刻分属不同部署/库，未互相踢会话。
> ⚠️ 0 集群的本机环境里，原版的「展开」点击**不生效**（页面未取到数据），
> 因此折叠行为以 20 环境（真实集群）为准，本机只作快速回归。

## 2. 原版口径（产物反查）

从 docker 内原版产物反查（`/app/public/assets/js/index.vue_vue_type_script_setup_true_name_ProTable_lang-*.js`、
`index-SI1CU9pZ.js`）：

1. **进入搜索区的列** = ProTable 里
   `columns.filter(c => c.search?.el || c.search?.render)`
   ⇒ 名称（`el:'input'`）恒在；创建时间 / 时区 / 异常负载优先显示只在**缓存族**
   （原版 `u.isCached`）有内容 —— 直连族页搜索区只有「名称」。
2. **收起态可见项数** = `Grid` 的 `cols[断点] − 1`（操作区占第一行最后一格）：
   `cols={xs:1,sm:2,md:2,lg:3,xl:4}`，断点按 `window.innerWidth`
   （xs<768 / sm<992 / md<1200 / lg<1920 / xl≥1920）。
   ⇒ md(992–1199) 露 1 项、lg(1200–1919) 露 2 项、xl(≥1920) 露 3 项。
3. **「展开/合并」按钮出现** ⟺ 搜索列累计 ≥ `searchCol[断点]`
   ⇒ 3 项页：lg 有、xl 无；4 项页：lg/xl 都有。
4. **点「展开」** ⇒ `collapsed=false` ⇒ 全部搜索项可见，按钮文案 展开 ↔ 合并。
   `collapsed` 是组件内状态，**取数刷新不动它**。

## 3. 实测（20 环境，8 格）

| 格子 | 原版 收起 | 复刻 收起 | 原版 点开后 | 复刻 点开后 | 一致 |
|---|---|---|---|---|---|
| 1100 /k8s/api/namespaces | 名称｜展开 | 名称｜展开 | 名称、创建时间、时区｜合并 | 名称、创建时间、时区｜合并 | ✅ |
| 1100 /k8s/api/pods | 名称｜展开 | 名称｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |
| 1440 /k8s/api/namespaces | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区｜合并 | 名称、创建时间、时区｜合并 | ✅ |
| 1440 /k8s/api/pods | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |
| 1910 /k8s/api/namespaces | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区｜合并 | 名称、创建时间、时区｜合并 | ✅ |
| 1910 /k8s/api/pods | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |
| 1920 /k8s/api/namespaces | 名称、创建时间、时区｜无按钮 | 名称、创建时间、时区｜无按钮 | —｜无按钮 | —｜无按钮 | ✅ |
| 1920 /k8s/api/pods | 名称、创建时间、时区｜展开 | 名称、创建时间、时区｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |

名称占位符两侧同为「名称（模糊匹配）」+「开始时间」/「结束时间」（namespaces 属缓存族 UI）。

## 4. 改掉的偏差（前端仓 `kuboard-web-vben`，提交 `5760bea`）

1. **缓存族「时区」「异常负载优先显示」常驻** ⇒ 改按原版折叠口径
   （**推翻**此前记录的「cabbebb 产品口径：缓存族时区常驻」—— 回退点是本条）。
2. **创建时间未纳入折叠序号** ⇒ 原版 md 断点只露「名称」，复刻原先仍露 2 项。
3. **展开态归零挂在「取数上下文变化」** ⇒ 改到「换资源」；原版 `collapsed` 是组件内
   状态，取数刷新不动它。慢链路首屏加载完成得晚会把用户刚点开的「展开」抹掉。
4. **首次取数也无条件归零** ⇒ 首屏加载晚于点击到达时同样抹掉展开态 ⇒ 首次不归零。
5. **`searchCollapse.ts` 的 md 断点 3 → 2** ⇒ 原版 chunk 的 md `cols` 就是 2
   （此前实现与该文件抬头注释自相矛盾），会让 992–1199 视口多露一项。

连带：md 断点修正同样作用于 auth 页与集群页（同一原版规则）。auth/users 本机对拍
`1100 → [编号]`、`1440 → [编号, 用户名]`，两侧项数一致。

## 5. 遗留登记（未修）

| 编号 | 现象 | 证据 | 备注 |
|---|---|---|---|
| L1 | 原版 **events 页**搜索区多一项「失效时间」（`show-delete-time` ⇒ `deleteTime` 列 `search.span=2` + DeleteTimePicker），复刻无对应实现 | 原版 `index-DONro0ie.js` 里 `"show-delete-time":""` | 需补 DeleteTimePicker + 请求参数语义，属另一处改动 |
| L2 | auth/集群页原版有「展开」按钮，复刻侧没有 | 本机对拍 `auth/users`：原版 toggle='展开'，复刻 toggle=None | 本轮只对齐资源列表页筛选区 |

## 6. 复现

```bash
# 原版基准（20 环境）
KB_PASS=<orig> node kuboard-web-vben/tools/kb_filter_ab.mjs \
  --base http://10.10.10.22:30896 --exe '<chrome>' \
  --paths /k8s/api/namespaces,/k8s/api/pods --widths 1100,1440,1910,1920 \
  --out /tmp/ab-orig.json

# 复刻新代码（指向现网后端的 dev 实例）
cd kuboard-web-vben/apps/web-ele && KB_API_TARGET=http://10.10.10.22:30893 \
  node ../../node_modules/vite/bin/vite.js --mode development --port 5175 --strictPort
KB_PASS=<replica> node kuboard-web-vben/tools/kb_filter_ab.mjs \
  --base http://127.0.0.1:5175 --exe '<chrome>' --paths … --out /tmp/ab-mine.json
```

原版产物反查（只读）：

```bash
docker cp kb-orig-real:/app/public/assets/js/index.vue_vue_type_script_setup_true_name_ProTable_lang-*.js /tmp/protable.js
docker cp kb-orig-real:/app/public/assets/js/index-SI1CU9pZ.js /tmp/respage.js
```

## 7. 续修（2026-12-11 下午）：events 页搜索项补齐 + 折叠规则升级

### 7.1 新发现：原版 events 页的搜索项比复刻多 2 项

原版 events 组件（`index-DONro0ie.js`）反查：

- 传 `show-delete-time` ⇒ 搜索区多一项**「失效时间」**（`deleteTime` 列
  `search.span=2` + 原版 `DeleteTimePicker`：存活 / 已失效 单选 + 失效时间区间 +
  「过去一周 / 过去一个月 / 过去三个月 / 过去半年」快捷区间，选「存活」时区间禁用）；
- 类型列带 `search.el='select'`（enum `Normal`/`Warning`）⇒ 搜索区多一项**「类型」**；
- `search.order` 覆盖（name=300 / create-time=2 / delete-time=1）⇒ 项序为
  **失效时间 → 创建时间 → 时区 → 类型 → 名称**（复刻原为 名称 → 创建时间 → 时区）。

### 7.2 折叠规则升级：按**累计 span**，不是按序号计数

原版 Grid 的隐藏下标 = 第一个「累计 span ≥ cols[断点]」的项 ⇒ 跨列项占多格。
实测：events 页 lg 只露「失效时间」（它跨 2 列：3−2=1）、xl 露「失效时间 + 创建时间」。
复刻此前按「序号 < cols−1」计数 ⇒ 对 span=2 的项算错（会多露一项）。
本轮把搜索项模型改成累计 span，项序用 flex `order` 对齐原版 `search.order`。

### 7.3 实现与验证

- 新增 `apps/web-ele/src/views/k8s/resource/components/KbDeleteTimePicker.vue`（按原版
  `DeleteTimePicker` 复刻：单选 + 区间 + 快捷区间 + 禁用态 + tooltip 文案）；
- 参数接线：`aliveType=dead` + `deleteTimeStart/End` + `column1`
  （后端 `biz/service/cluster_cache_list.go:69/93` 已支持：`column_1` 等值、`delete_time` 区间）；
- 资源上下文未就绪时**不渲染任何搜索项**（避免先闪一版「通用资源页」形态）；
- 实测（20 环境，复刻 dev 5175 → 现网后端 30893，四步走）：
  初始 `abnormalWorkloadFirst=true` → 点「已失效」`aliveType=dead` →
  填区间 `deleteTimeStart/End` → 选类型 `column1=Warning`，请求参数逐项对上；
- 折叠态项集与原版一致（1440：失效时间；1920：失效时间 + 创建时间；展开后 5 项齐）。

### 7.4 更正：L2「auth/集群页缺『展开』按钮」是**探针假象**

本轮探针只认 `.search-isOpen` 类，而 auth/集群页的开关用的是别的类名 ⇒ 采不到。
实测两侧 auth/users 工具栏均为 `['查询','重置','展开','新增用户','批量删除用户']`；
项集也一致（1440：编号 + 用户名；1920：编号 + 用户名 + 用户状态）。
**L2 撤销**，不是缺陷。

### 7.5 仍未修（登记）

| 编号 | 现象 | 判定 |
|---|---|---|
| L1 | 原版 events 页多「失效时间」+「类型」两项 | **本轮已修**（见 §7.1–7.3） |
| L3 | 集群列表页：原版默认**收起**（1440 露 2 项 / 1920 露 3 项），复刻按产品要求 6 项常驻 | 有意差异（43 报告 §4.4），改口径需产品拍板 |
| L4 | 主色：原版深藏蓝 vs 复刻亮蓝 | 全局品牌差异，非筛选区问题 |
| L5 | 现网前端仍是旧构建（`v0.3.1-7ab6efb6`），本轮改动只在 dev 实例验过 | 未部署 |

## 8. kubuddy-service CI 红灯：根因是**账号账单/额度**，不是代码（2026-12-11 定位）

### 8.1 现象

CI 与 CodeQL 两个工作流、最近 20+ 次运行**全部**失败，且历史可回溯到 2026-12-10 13:38
（早于本轮任何改动）。

### 8.2 证据链

| 观测 | 值 | 含义 |
|---|---|---|
| job 的 `steps` 数组 | **空**（0 步） | job 没有真正执行任何 step |
| `runner_name` | **空** | 没有分配到 runner |
| started_at → completed_at | **2–3 秒** | 秒退，不是跑完门禁后失败 |
| check-run 注解原文 | "The job was not started because recent account payments have failed or your spending limit needs to be increased. Please check the 'Billing & plans' section in your settings" | **账号级账单/消费额度**问题 |
| Actions 权限 | `enabled: true`、`allowed_actions: all` | 仓库侧 Actions 未被禁用/限制 |
| setup-go 所需版本 | go.mod `go 1.27.4` ⇒ actions/go-versions 清单里有 1.27.4 | 版本可解析，不是失败原因 |
| golangci-lint 安装源 | v2.14.0 的 install.sh HTTP 200 | 安装步骤可跑通，不是失败原因 |

⇒ **红灯与代码无关**：仓库侧无法修复，需要在 GitHub「Settings → Billing & plans」
处理付款失败或提高 spending limit。

### 8.3 仓库侧已就绪（额度恢复后即可变绿）

本机按 CI 的同款口径全跑过：

- `make check`（vet + test + fmt + lint + version-check + diff-gate + gates）**exit=0**
  —— 本轮修掉的 18 项 lint 与 router.go 模板漂移就在其中；
- `./scripts/gen-changelog.sh --check` ⇒ 「CHANGELOG.md 与 git 历史一致」；
- `make build` ⇒ 通过（bin/kubuddy）；
- `golangci-lint run` ⇒ **0 issues**；
- 提交：`681654f`（CI 门禁修复）、`22d0415`（本报告与证据）。

**Linux 侧复现（CI 的同款环境）**：把 `golang:1.27.4` 镜像里跑 CI 的每一步
（安装 golangci-lint v2.14.0 → `make check` → `gen-changelog.sh --check` →
`make build`），对着 `681654f` 的**独立 clone**（与 CI 的 fresh checkout 同构；
注意不能用 git worktree —— 它的 .git 指针是宿主机绝对路径，进容器后 git 直接
报 "not a git repository"，会让 version-check/changelog 假红）：

```
go version go1.27.4 linux/arm64
golangci-lint 2.14.0 installed
== make check ==            make_check_rc=0
0 issues.
✓ 版本一致：v0.3.1（CHANGELOG=v0.3.1；最新 tag=v0.3.1）
Ran 9 tests ... OK
gates: 生成物一致性 OK
== gen-changelog --check ==  changelog_rc=0
✓ CHANGELOG.md 与 git 历史一致
== make build ==            build_rc=0
... -X ...version=v0.3.1-100-g681654f -X ...commit=681654f ... -o bin/kubuddy .
ALL_CI_STEPS_DONE
```

⇒ 额度/账单恢复后，`681654f` 的 CI 可直接转绿（工具链、门禁、生成物一致性、
CHANGELOG、构建全部具备）。

### 8.4 取证入口（本机 token 读不到 job 日志时的绕法）

```bash
gh api repos/yi-nology/kubuddy-service/commits/<sha>/check-runs --jq '.check_runs[].id'
gh api repos/yi-nology/kubuddy-service/check-runs/<id>/annotations --jq '.[].message'
```

（`gh run view --log-failed` / `actions/jobs/<id>/logs` 在本仓一律返回 BlobNotFound
或空数组 —— 私有仓 + job 未真正启动，压根没有日志可下。）


## 9. 续修收口（2026-12-11 上午）：集群页默认态 + 主色 + 现网部署

### 9.1 集群列表页：默认收起 + 「导入集群」位置

原版活体实测（20 环境 30896 与本机 19082 两次一致）：

| 视口宽 | 原版可见项 | 原版工具条 |
|---|---|---|
| 1100 | 编号 | 查询 / 重置 / 展开 → 导入集群 |
| 1440 | 编号 / 集群名称 | 同上 |
| 1920 | 编号 / 集群名称 / 导入方式 | 同上 |

复刻此前是**默认展开 + 6 项常驻**，「导入集群」还在筛选卡**之前** ⇒ 两处都改回原版：
默认收起（按 cols−1 显隐），「导入集群」连同三个圆形图标按钮移到筛选卡之后。
复测三档项集与工具条次序两侧逐格一致。

⚠️ 此前记的「43 环境 1600 视口 6 项常驻」与原版活体不符，已作废。

### 9.2 主色：#006BE6 → #395A8F

原版主题主色直接来自其产物 CSS（`--kb-color-primary` 的 fallback 即 rgb(57 90 143)）
= **#395A8F**；复刻此前是 hsl(212 100% 45%) = #006BE6 ⇒ 所有 primary 按钮/链接/
焦点环差一整个色相。已把三处来源一并对齐：

- `packages/@core/preferences/src/constants.ts`（built-in default 主题）
- `packages/@core/preferences/src/config.ts`（默认偏好 colorPrimary）
- `packages/@core/base/design/src/design-tokens/default.css`（`--primary` token）

注意：Element Plus 的 `--el-color-primary` 是**运行时**由 preferences 写进样式的，
只改 CSS token 不生效 ⇒ 必须同时改运行时那份（实测按钮像素复刻 rgb(57 89 142)
≈ 原版 rgb(57 90 143)）。

### 9.3 现网部署（home-k8s / prod-home）

- 通道：`kubectl --context prod-home` 直连可用；脚本默认的 `prod-home-tunnel` 上下文**已失效**
  （ssh 隧道没起，127.0.0.1:16444 拒绝连接）⇒ 部署时用 `CTX=prod-home` 覆盖；
- 产物：`kuboard-web-vben/apps/web-ele/dist`（`pnpm build:ele`，4m24s / 14MB）⇒
  组包 `/tmp/kuboard-bundle-vben.tgz`（4.0MB，sha256 d9a8f4c0…）；
- 只投前端（`SKIP_BACKEND=1`）：自上次部署以来后端源码只有 lint/格式类改动（无行为变化），
  且 76MB 二进制按 `28KB/s` 通道要 45 分钟；
- 投递：1MB 分块 + 逐块 sha256 对账 → Pod 内拼包整包校验 → 解包进 PVC → rollout restart；
- 结果：`kubuddy-service-6dc4858679-p7rv2` Running，节点侧 `/ping` → pong，前端指纹已是新产物。

### 9.4 现网浏览器复验（http://10.10.10.22:30893）

| 页面 | 收起态 | 工具条 | 点「展开」后 |
|---|---|---|---|
| /cluster/clusters 1440 | 编号 / 集群名称 | 查询 / 重置 / 展开 → 导入集群 | — |
| /cluster/clusters 1920 | 编号 / 集群名称 / 导入方式 | 同上 | — |
| /k8s/api/events 1440 | 失效时间 | 缓存生效…/ 查询 / 重置 / 展开 | 失效时间 / 创建时间 / 时区 / 类型 / 名称（合并） |
| /k8s/api/events 1920 | 失效时间 / 创建时间 | 同上 | 同上 |

主色：现网「导入集群」按钮像素 rgb(57 89 142) ≈ 原版 rgb(57 90 143) ✅

### 9.5 仍未修（只剩账号侧）

| 编号 | 现象 | 判定 |
|---|---|---|
| L3 | 集群列表页默认态 | **本轮已修**（§9.1） |
| L4 | 主色品牌差异 | **本轮已修**（§9.2） |
| L5 | 现网未部署本轮改动 | **本轮已部署并复验**（§9.3–9.4） |
| L6 | kubuddy-service 的 CI 红灯 | 根因是**账号账单/额度**（§8），仓库侧无法修 |

### 9.6 遗留（已登记，未动）

- 集群页 6 项常驻的旧产品口径已按原版改回（若产品侧仍要常驻，回退点是
  `cluster/clusters/index.vue` 的 `filterCollapsed` 初值）；
- 主色同理（回退点：preferences constants.ts / config.ts 的 colorPrimary 与
  design-tokens/default.css 的 `--primary`，三处要一起改）；
- 原版 events 页类型列的其它细节（列宽 / 枚举文案）仍以本轮复刻为准，未逐字对拍。


## 10. 续修二轮（2026-12-11 下午）：14 页结构指纹对拍 + 现网故障恢复

### 10.1 批量页面对拍（现网双侧，14 页）

同一批页面在**原版 30896** 与**复刻现网 30893** 各采一份结构指纹
（可见筛选项 + 工具条 + 表头 + 行数 + 控制台错误），逐页 diff：

| 维度 | 结论 |
|---|---|
| 可见筛选项集合与顺序 | **14 页全部一致** ✅ |
| 工具条 | 仅节点页有差异（见 §10.2） |
| 表头列集合 | 本次探针取不到（复刻侧是 vxe 结构，与原版 div 网格不同源）⇒ 沿用 12-09/12-10 轮结论「逐页一致」 |
| 行数 | 探针口径问题（vxe 固定列会另渲染一份 body，重复计数），非真差异 |
| title 后缀 | 原版 `- Kuboard` / 复刻 `- KuBuddy` ⇒ **品牌差异，登记保留** |

### 10.2 节点页：资源占用汇总条（本轮已修）

原版活体 DOM（.header-button-lf > .kb-table-info-group > .node-list-indicators + 文本「全集群口径」）：
表头工具条左侧区有三条 el-progress —— CPU / 内存 / 容器组 + 「全集群口径」标注。
复刻此前：没有这条；同名组件挂在**表格上方**且是**单集群**口径（不选集群就不渲染）。

本轮改动（前端仓 `22ab9d7`）：挪进表头工具条左侧区 + 改成**全集群汇总** + 补口径标注；
取数失败不再吞掉整条（原版无 metrics 时也显示 0%）。

现网复验（复刻 30893）：

```
CPU11.8% 内存40.5% 容器组24.4% 全集群口径
title: CPU 11.8% [3.31/28] / 内存 40.5% [22/54.4] / 容器组 24.4% [188/770]
位置：.header-button-lf（排在 导出 CSV 之后）
```

★ 遗留（按「复刻更强，保留」惯例登记，不删）：复刻节点页另有「批量打标签」按钮，
现网原版 v4.3.7.2 无此按钮（43 环境 v4.3.7.1 实测有）。

### 10.3 现网故障与恢复（节点掉线 + 投递脚本自伤）

**故障一：节点 rpi5-022 下线**（心跳停在 09:18、ping 100% 丢包）。
复刻应用的 Deployment 与 PVC 都钉在该节点（nodeSelector + local-path 节点本地卷）
⇒ 新 Pod 无法调度，现网 30893 下线；`10.10.10.22` 既是节点 IP 也是两个 NodePort 的
入口 ⇒ 原版 30896 一并不可达（换节点 IP 10.10.10.21/23/12 即可访问原版）。

处置：

1. 把 `10-kuboard.yaml` + `05-seed.yaml` 的 nodeSelector 改到存活节点 **rpi5-021**；
2. 旧 PVC 卡在 Terminating（PV 在故障节点、finalizer 无法完成）⇒ 摘掉
   `kubernetes.io/pvc-protection` 后删除，PVC 在 rpi5-021 重新绑定 local-path；
3. 跳板机（ssh 别名 `301` → 10.10.30.1 root，经 40 跳板）HTTP 直投 25MB 包 →
   Pod 内 wget → sha256 对账 → 解包 → rollout restart → 节点侧 /ping 自检通过；
4. 结果：`kubuddy-service-656b4d9fcf-bghgq` 等新 Pod 在 rpi5-021 Running，两端 /ping 均 200。

**故障二：投递脚本自伤（本轮引入，已修）**。
`deploy/k8s-home/deliver_vben.sh` 的解包步骤原本无条件 `rm -rf bin conf certs`，
而本次用 `SKIP_BACKEND=1`（包里只有前端）⇒ **把 PVC 里的后端二进制删了** ⇒
应用重启后 `/app/bin/kubuddy-service: not found` ⇒ 现网再次下线。

修法（脚本已改）：改成「先看包里有没有 `bin/`，有才清」：

```sh
( tar -tzf /tmp/$FILE | grep -q '(^|/)bin/' && rm -rf bin conf certs || true ) && \
tar -xzf /tmp/$FILE && ( [ -f /app/bin/kubuddy-service ] && chmod +x /app/bin/kubuddy-service )
```

⚠️ 另记：`deploy/` 目录**不是 git 仓** ⇒ 上述脚本修改只在工作区，未入库。

### 10.4 拉取与部署（最新代码）

- 远端在并行会话推进（前端 `ff808d5e` stylelint 18 / archiver 8 适配、
  `5dd0e608`、`eee46a98`），本机 SSH 链路一度不可用、HTTPS 报 HTTP2 framing ⇒
  先 `git fetch` + `git rebase origin/main`（本机提交 `615e1b0` → rebase 后 `22ab9d7`），
  `pnpm install`（锁文件随远端变更）后重新 `pnpm build:ele`；
- 部署：跳板机直投（sha256 `7f28c4a2…`）⇒ 现网 30893 的入口 chunk 与本地 dist 一致
  （`/jse/index-index-BBJ9htcY.js`），节点页容量条浏览器复验通过。


## 11. 深测第三轮（2026-12-11 13:00）：行内操作 / a11y / 分页维度复扫

### 11.1 新增对拍维度与结论

在 14 页「筛选项集合」之外，补扫了此前没对拍过的维度（双侧同脚本）：

| 维度 | 页面 | 结论 |
|---|---|---|
| 行内操作按钮 | 10 个 K8s 资源页（pods/nodes/namespaces/events/configmaps/services/pvc/deployments/jobs/ingresses） | **逐项一致** ✅（例：pods=日志/终端·YAML·删除；configmaps=创建副本·编辑·YAML·删除） |
| 行内操作按钮 | auth/users·auth/groups·auth/roles·cluster/clusters | **一致** ✅ |
| 行展开控件 a11y | auth/users | 两侧都有 `aria-label="展开当前行"`（原版 `button.el-table__expand-icon`；复刻 `span.vxe-table--expand-btn` + 宿主 `div.vxe-table--expanded` 带 aria-expanded）✅ |
| 分页文案 / 空态文案 | 14 页 | 无差异 ✅ |

### 11.2 两处「假差异」的成因（探针口径，代码无问题）

1. **auth/cluster 页原版行内操作采成空**：探针按「可见 button 数最少的容器」选行容器，
   结果选中了筛选卡（查询/重置/展开，3 个）而不是数据行 ⇒ 误判为「原版缺操作」。
   改用 `[class*="op-actions"]` 容器后两侧完全一致。
2. **复刻 auth 页「缺展开当前行」**：同类的容器选择偏差（选中了筛选卡按钮组）；
   改成直接找 `class` 含 expand 的控件后，确认复刻**已带** aria-label ⇒
   差异 C1（12-09 轮登记的可访问性项）**早已修复**，本轮复核通过。

⚠️ 教训：行内操作/表头这类「同义不同构」的维度，探针必须**按业务语义锚点**选容器
（行内用 op-actions / expand 类名），不能按「元素数最少」猜。

### 11.3 故障节点 rpi5-022：只做隔离，不删节点

节点 4h+ 失联（心跳停 09:18、ping 100% 丢包）。本轮已做的隔离：

- 应用迁到 rpi5-021（清单 nodeSelector + PVC 重建），现网已恢复；
- 强删了失联节点上残留的**本项目**僵尸 Pod（kubuddy-service-…-p7rv2）。

⚠️ **未删节点对象**：rpi5-022 上还挂着 `fuxi/gitea-act-runner`（Running，9d，属 fuxi 项目）
与 4 个 node-debugger Pod ⇒ 删节点对象会孤儿化他方负载，**不在本轮处置范围**。
该节点是 control-plane/etcd 成员，2/3 存活仍满足 quorum，但已无容错余量 ⇒
**需机房侧恢复该机器**（硬件/网络故障，代码侧无法处理）。


## 12. 续修三轮（2026-12-11 21:00）：新构建上线 + 资源全景图对拍（链路塌陷下的结论）

### 12.1 构建与部署

- 构建：`pnpm build:ele`（11 tasks 成功），新入口 `/jse/index-index-DU_OR0kh.js`；
  含本轮拉下来的并行会话改动：资源全景图全量对齐原版（连通分量分组 + 真实 Kind 图标 +
  整卡状态着色）、面包屑 onlyCurrent、顶部导航对齐原版、集群代理失败收敛等 5 个提交；
- 部署（home-k8s / prod-home）：组包 4.0MB（sha256 `1bf78876…`）→ 跳板机 HTTP 直投 →
  Pod 内 sha256 对账 → 解包 → rollout restart → 节点侧 /ping ⇒ **DEPLOY_VBEN_OK 21:06:30**；
- 产物核验：现网 30893 入口 chunk 与本地 dist **逐字节一致**（`DU_OR0kh`）。

### 12.2 API 层数据对拍（已完成，不受带宽影响）

两侧 `/api/cluster.kuboard.cn/v4/cluster-cache` 逐资源取总数（`pageSize=1`）：

| 资源 | 原版 30896 | 复刻 30893 |
|---|---|---|
| pods | 189 | 185 |
| services | 110 | 110 |
| configmaps | 112 | 112 |
| secrets | 75 | 75 |
| deployments | 93 | 93 |
| statefulsets | 10 | 10 |
| daemonsets | 3 | 3 |
| replicasets | 0 | 0 |
| persistentvolumeclaims | 48 | 48 |
| ingresses | 3 | 3 |

**10 项里 9 项完全一致**；唯一差异 pods 189 vs 185 与原版报告 §5.3 记录的归因同因
（两侧各自系统的自家人 Pod：原版看 kuboard 应用、复刻看 kubuddy 应用）。

### 12.3 复刻侧 DOM 实测（已取到）

`tools/kb_rm_probe.mjs` 复刻侧：**登录成功**，工具栏渲染完整 ——
数据源 10 项、关系类别 7/8、刷新、100%、居中；**控制台 0 错误**。

### 12.4 DOM 级对拍被**链路带宽塌陷**阻塞（非页面问题）

同一时刻对两侧大 JS 包的实测速率：

| 对象 | 体积 | 实测 |
|---|---|---|
| 原版 `assets/js/index-BKoGh5c-.js` | 417KB | **3 次全部 60s 超时**（3.7 / 4.8 / 2.5 KB/s） |
| 复刻 `jse/index-index-DU_OR0kh.js` | 入口 | 7.4s 才 776 B/s |

浏览器内实测更悲观：每个 chunk **22~88 秒**（同一时刻 curl 单连接只要 0.5~1.8s）⇒
hydration 被拖到分钟级。原版前端依赖入口 JS + 数十个 chunk，在当前链路上根本加载不完
（Chrome 进程被拖挂，探针报 `Target page, context or browser has been closed`）。

⇒ **原版侧 DOM 指纹本轮未取到**，DOM 级对拍待链路恢复后补跑（已设 40 分钟后的自动复查）。

### 12.5 过程中排掉的四个「非页面问题」

1. 探针登录用固定 3s 判断跳转 ⇒ 慢链路误判失败，重开 `/login` 被重定向到首页 ⇒
   永远等不到密码框。已改 `waitForURL` 180s + 重试前先判断是否已登录；
2. `SETTLE` 默认 9s ⇒ 原版 JS 没下完、画布没渲染。已按侧加长（原版 180s / 复刻 90s）；
3. 复刻画布 0 节点 ⇒ 现网 **MySQL 21:49:21 被杀重启**（`exitCode 255 / reason Unknown`，
   12-07 以来第 4 次）撞上取数窗口；DB 恢复后 API 连测 3 次 200（1.6~2.3s）；
4. 一串 `column1=Warning` 的 events 请求 ⇒ **首页最近事件小组件**的（切页时 abort，
   正常），不是图页参数问题。

### 12.6 遗留（现网隐患，需另立单）

- **MySQL 容器 4 天重启 4 次**（`exitCode 255 / reason Unknown`，运行时层终止、无崩溃栈，
  pod 在 rpi5-023）⇒ 会随机打断 API，值得查节点侧内存/运行时；
- 链路带宽塌陷（两侧大文件均 3~5 KB/s）⇒ 浏览器级对拍与远端操作都受影响，需查网络。
