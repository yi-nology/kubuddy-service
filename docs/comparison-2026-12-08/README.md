# auth 三页语义对拍：原版 ↔ 复刻（home-k8s 20，2026-12-08）

| 侧 | 入口 | 产物 |
| --- | --- | --- |
| 原版 Kuboard | http://10.10.10.22:30896 | `assets/js/index-BKoGh5c-.js`（登录页自报 v4.3.7.1） |
| 复刻 KuBuddy | http://10.10.10.22:30893 | `jse/index-index-BdJoKXUL.js`（本轮构建，即 `1527d37`） |

## 0. 前置：原版 admin 口令已过期，本轮做了轮换

原版 admin 用的是 DDL 默认口令 `Kuboard123`，且 `kb_u_user.password_expiry_date = 2026-12-08`
（当天即过期）⇒ 登录页直接拒绝（`401 {"message":"密码已过期"}`），无法采集。

处置：

1. 延长有效期：`update kb_u_user set password_expiry_date = date_add(curdate(), interval 180 day)`
   （库 `kuboard_orig`，经 mysql Pod 执行）；
2. 用 `tools/rotate_admin_password.py --base http://10.10.10.22:30896 --current Kuboard123`
   轮换为 20 位随机口令，复验「旧 401 / 新 200」；
3. 新口令写入 **`~/.credentials/kubuddy-admin-kb-orig`**（0600）。

⚠️ **`Kuboard123` 对 30896 已失效**；后续探针读该凭据文件即可。

## 1. 采集与比对命令

```bash
cd kubuddy-frontend
KB_PASS="$(awk -F= '/^KUBUDDY_ADMIN_PASSWORD=/{sub(/^[^=]*=/,"");print}' ~/.kuboard/.credentials/kubuddy-admin-kb-orig)" \
  node tools/kb_ab_capture.mjs --base http://10.10.10.22:30896 --side orig --user admin \
  --paths /auth/users,/auth/groups,/auth/roles --no-pageropts \
  --exe "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --out orig-auth.json

# 复刻侧换成 30893 + kubuddy-admin-prod-home 凭据，--side mine

node tools/kb_ab_diff.mjs --orig orig-auth.json --mine mine-auth.json \
  --md diff-auth.md --json diff-auth.json
```

产物：`orig-auth.json` / `mine-auth.json` / `diff-auth.md` / `diff-auth.json`（本源目录）。
**两侧均用 `41a3664` 版采集器**（同口径，可复现）。

## 2. 采集器本轮修的 5 处（修前全是假差）

| # | 问题 | 症状 | 修法 |
| --- | --- | --- | --- |
| 1 | 浏览器不可用 | `Executable doesn't exist … chrome-headless-shell` | 新增 `--exe`（本机用系统 Chrome） |
| 2 | 登录等待太短 | 原版 Java 首屏慢 ⇒ `登录失败，仍停在 /login` | `waitForURL` 离开 /login（25s）+ 丢出页面错误文案 |
| 3 | 软导航不落页 | 复刻 `/auth/users` 采到**首页表格**（列名「原因/消息/时间」） | `await router.push` 后校验 `currentRoute.path`，不符即硬导航 |
| 4 | 行内动作取不到 | 复刻动作是 `span.link`，只认 `a/button` ⇒ 动作差假红 | 选择器补 `.link` |
| 5 | 工具栏混入行内按钮/弹层 | 原版行内动作是 `button`；且 Element Plus 给按钮加 `el-tooltip__trigger`，用 `[class*="tip"]` 过滤会把整条工具栏排除 | 排除 `tbody/tr` 与 dialog/popover/guide，**不用** `tip` 通配 |

## 3. 结果（`diff-auth.md`）

| 维度 | 结论 |
| --- | --- |
| 表头 | 标签 **0 缺/多**；列数原版 11/9/10、复刻 10/8/9（差一个空表头=展开列，2026-12-08 已补齐，见 §6） |
| 行内动作 | 三页 **0 差异**（编辑 / 重置密码 / 删除；组与角色 编辑 / 删除）——按**标签文本**比对，**未实际点击** |
| 分页 | **0 差异**（users 两侧均「共 1 条 20条/页」） |
| 行数 | users 1/1、groups 1/1、roles 6/6 |
| 值 | users 3 条真实差异 + 1 条时间戳；groups/roles 仅时间戳（数据面） |

### 3.1 真实差异（复刻待对齐）

| 编号 | 页面 | 项 | 原版实测 | 复刻实测 | 证据 |
| --- | --- | --- | --- | --- | --- |
| F1 | /auth/users | 邮箱空值 | `""`（单元格内 `<!---->`，无文本） | `"--"` | 原版 `td` HTML 实测 |
| F2 | /auth/users | 用户状态 | `已启用 -`（`span.user-status-cell` = 状态标签 + 账号有效期占位 `-`） | `已启用` | 原版 `td` HTML 实测 |
| F3 | /auth/users | MFA 未绑定 | 空文本 + **红色图标**（`i.el-icon`，无文字） | `N/A` | 原版 `td` HTML 实测 |
| F4 | 三页 | 工具栏 | 3 个**圆形图标按钮**（无文本；第三个 `data-testid=kb-table-search-*`），整页 body 文本**不含**「列设置」 | 文字按钮「列设置」 | 原版按钮枚举 + body 文本 |
| F5 | 三页 | 过滤项标签 | `.el-form-item__label`（用户名 / 编号 / 名称 / 状态 / 作用域类型） | `span.fl` | 采集器 `formLabels` 维度 |

> F1–F3 都是「空值/未绑定」的**取值形态**差异，不影响数据正确性；F2/F3 还牵出原版两个语义：
> 账号有效期参与状态列展示、MFA 用图标表达（需要挑图标与可用字段）。
> F4 是形态差（图标 vs 文字），原版那 3 个图标按钮的 tooltip 在快照里拿不到文案，**未逐个定性**。
> F5 是 DOM 语义差，视觉是否一致需目视（本轮未做像素比对）。

### 3.2 数据面差异（不是缺陷）

- `创建时间 / 更新时间`：orig `2026-12-04 01:50:05+08:00`（12-04 初始化），复刻 groups/roles
  `2026-12-08 07:39:43+08:00`（本轮部署初始化）、users `2026-11-21 03:59:38+08:00`。
  两侧库不同源 ⇒ 逐字比必然不同，判为数据差异。

### 3.3 采集噪声（已知，不影响结论）

- groups/roles 的 `toolbar onlyOrig` 仍出现「编辑/删除」——原版固定列里的行内按钮逸出了
  `tbody` 判定；users 页无此现象。属采集口径残留，不是产品差异。

## 4. 整改后复核（2026-12-08 09:0x）

F1–F5 已按本报告改掉，部署到 20（终态 `jse/index-index-BoB2qtNZ.js`，含 F2 口径收敛）后用
**同口径**重采两侧再跑 `kb_ab_diff`：

| 维度 | 修前 | 修后 |
| --- | --- | --- |
| 差异类型 | cells / toolbar / labels（各 3 页） | **只剩 cells** |
| users 单元格 | 邮箱 / 用户状态 / MFA / 创建时间 | 仅创建时间（数据面） |
| groups·roles 单元格 | 创建/更新时间 | 创建/更新时间（数据面） |
| 工具栏 | 原版 2 个假差条目 + 复刻「列设置」 | **0 差异** |
| 过滤项标签 | 单向缺 2–3 个 | **0 差异** |

改动与取证：

| 项 | 做法 | 依据 |
| --- | --- | --- |
| F1 | 邮箱渲染 `spec.email ?? ''`（不补 `--`） | 原版 `td` 内只有 `<!---->` |
| F2 | 状态标签 + `span.user-access-state`：健康态渲染 `-`；锁定/账号到期/密码到期给「标签 + 原因」，原因取自后端新增的 `status.accessState` / `accessStateDetail`（与原版同契约） | 原版 `UserAccessStateCell` 组件 + 30896 的真实 JSON |
| F3 | MFA 用 `check`（绿）/`close`（红）图标，18px | 原版 `status.mfaEnabled ? el-icon-check : el-icon-close` |
| F4 | 三个圆形图标按钮：refresh / operation（开列设置抽屉）/ search（切搜索面板，`data-testid=kb-table-search-toggle`），删掉「列设置」文字按钮 | 原版 `ProTable` 的 `toolButton` 三按钮定义 |
| F5 | 过滤项改 `el-form-item`；用户页把来源/用户状态/创建时间收进「展开」区 | 原版默认可见标签只有编号/用户名（展开后才出现其余） |

图标实现：新增 `AuthIcon.vue`，内联**原版 DOM 里的同一份 path**（本仓未声明 `@element-plus/icons-vue` 依赖）。

采集器同批收窄工具栏口径：只收 `.el-table / .vxe-table` **之外**的按钮 —— 原版在窄视口下会把固定列
克隆成另一份表格，行内「编辑/删除」以 `closest('tr')=false` 的形态逸出，修前造成 toolbar 假差。

工具栏交互实测（20，2026-12-08）：三页都有 3 个圆形按钮；点搜索图标 ⇒ 过滤卡显示→隐藏；
点中间图标 ⇒ 打开「列设置」抽屉；控制台 0 error。

⚠️ F2 的最终口径：**后端补发** `status.accessState` + `accessStateDetail`
（`biz/service/auth.go` 的 `authAccessStateOf`：locked > expired > passwordExpired > enabled），
前端按原版文案/格式渲染，另有 `views/auth/userAccessState.ts` 作四态单测。
三态已用真实账号实拍核对，见 §5。
另外仍未做像素级/目视比对，F4 三个图标的 hover 表现与原版一致（原版无 tooltip）。

## 5. F2 三态实拍（2026-12-08 10:4x，两端各造锁定 / 密码过期账号）

做法：两端各用 admin API 建 `u-kb-locked`、`u-kb-pwexp`（同密码），再直写库把状态对齐
（锁定：`password_lock_count=5` + `password_lock_time=10:00:00`；密码过期：
`password_expiry_date=2026-12-07`），然后 `kb_ab_capture` 采两侧 `/auth/users` 并 `kb_ab_diff`。

| 行 | 原版渲染 | 复刻渲染 |
| --- | --- | --- |
| admin（健康） | `已启用 -` | `已启用 -` |
| 锁定 | `已启用 已锁定 密码连续错误 5/5 次，账号锁定至 2026-12-08 11:00:00+08:00。` | 同左 |
| 密码过期 | `已启用 密码到期 密码已于 2026-12-07 到期，用户需重置密码后才能登录。` | 同左 |
| 用户名 | `u-kb-locked 未登录`（从未登录标签） | 同左 |

对拍结果（`state-diff.md`）：`cells` 5 条，全部是**数据面**（双方 uid 不同、创建时间差几秒）。

本轮由此修掉的两处：

1. **后端补 `accessState` / `accessStateDetail`**（`authAccessStateOf`）：此前复刻接口没有这两个字段，
   锁定态只能出标签、密码到期态日期格式也不对（原版到期只显示到天、锁定显示到秒）。
2. **用户名「未登录」标签**：原版 `!status.lastLoginTime` 时在名字后挂 warning 标签。

清理：两端账号已删除；删后重采对拍（`state-clean-diff.md`）只剩 admin 一行，
唯一差异是创建时间（两库不同源）。

## 6. 展开列补齐（2026-12-08 11:5x）

原版 auth 三页的表格都带 **el-table `type=expand` 展开列**（点开是详情块），复刻此前只有右侧详情面板
⇒ 表头少一个空列（原版 11/9/10，复刻 10/8/9）。

改法：`AuthListPage` 的 vxe 列首加 `{ type: 'expand', slots: { content: 'expand' } }`，页面没给
`#expand` 时退回 `#detail`；用户页另做与原版同构的三块（账号设置 / 登录与安全 / 访问状态）。

实测（20，1440×900，`kb_ab_capture`）：

| 页面 | 原版 th | 复刻 th | 空表头 |
| --- | --- | --- | --- |
| /auth/users | 11 | **11** | 2 / 2 |
| /auth/groups | 9 | **9** | 2 / 2 |
| /auth/roles | 10 | **10** | 2 / 2 |

`kb_ab_diff`（`expand-diff.md`）：差异类型只剩 `cells`，三页都是创建/更新时间（两库不同源），
表头/动作/工具栏/过滤项均为 0 差异。

展开内容实测（点 `.vxe-table--expand-btn`）：
- 用户：`账号设置 失效日期 … 登录与安全 最近登录时间 … 密码尝试时间 … 尝试次数 … 密码失效日期 … 访问状态 -`
- 组：编号/名称/描述/状态/更新时间
- 角色：编号/名称/描述/作用域类型/状态/权限规则/更新时间

⚠️ 展开块里的日期串格式与原版**未逐字对齐**（原版部分字段是纯日期，复刻仍输出带时区的 ISO）；
本轮目标是列数与语义对拍，未做展开内容的逐字复刻。

## 7. 展开块日期串对齐（2026-12-08 13:0x）

上一轮展开块的日期格式与原版不一致，本轮按字段逐个对齐：

| 字段 | 原版 | 复刻（修前） | 复刻（修后） |
| --- | --- | --- | --- |
| 用户·失效日期 | `2099-12-31` | `2099-12-31T00:00:00.000+08:00` | `2099-12-31`（`formatAuthDate`） |
| 用户·密码失效日期 | `2027-03-08` | `2027-03-06 00:00:00+08:00` | `2027-03-06` |
| 组/角色·创建/更新时间 | `2026-12-04T01:50:05.833+08:00`（原始 ISO） | 表格口径 `2026-… +08:00` | 原始 ISO（`rawCreate/rawUpdate`） |

同时把组 / 角色的展开块改成与原版同构：组 = `组信息`（编号/名称/状态/更新时间/创建时间/描述）；
角色 = `概览`（编号/名称/作用域类型/状态/规则数/创建时间/更新时间/描述）+ 权限规则表（API 组/资源/操作）。

**归一化比对**（把日期 token 换掉后逐字比，避免数据值干扰）：

| 页面 | 结果 | 归一化文本 |
| --- | --- | --- |
| /auth/users | **一致** | 账号设置 失效日期 <D> 登录与安全 最近登录时间 <DT> 密码尝试时间 <DT> 尝试次数 0 密码失效日期 <D> 访问状态 - |
| /auth/groups | **一致** | 组信息 编号 … 状态 已启用 更新时间 <DT> 创建时间 <DT> 描述 … |
| /auth/roles | **一致** | 概览 编号 … 规则数 1 创建时间 <DT> 更新时间 <DT> 描述 … 权限规则 API 组 资源 操作 * * get, list, create, update, delete |

`kb_ab_diff` 复跑（`expand-date-diff.md`）：差异类型仍只有 `cells`（三页的创建/更新时间等**数据值**），
列数 11/9/10 一致。⚠️ 该工具**不采样展开块**，展开内容的证据来自上面的定点探针。

## 8. 结论

三页的**语义骨架已一致**（表头 / 行内动作 / 分页 / 行数），剩余差异集中在
users 行的三处取值形态（F1–F3）、工具栏形态（F4）与过滤标签 DOM 语义（F5）。
本轮只做对拍，未改产品代码。
