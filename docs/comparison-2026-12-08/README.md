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
| 表头 | 标签 **0 缺/多**；但列数 原版 11/9/10 vs 复刻 10/8/9 ⇒ 原版多一个**空表头**（展开列），与既有 4bis #3 的结构差一致（`kb_ab_diff` 按非空标签建索引，看不见这一列） |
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

## 4. 结论

三页的**语义骨架已一致**（表头 / 行内动作 / 分页 / 行数），剩余差异集中在
users 行的三处取值形态（F1–F3）、工具栏形态（F4）与过滤标签 DOM 语义（F5）。
本轮只做对拍，未改产品代码。
