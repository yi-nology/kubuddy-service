# 交互级 A/B 差异台账（首轮试点）

- 原版采集：http://10.10.10.22:30896（2026-12-12T19:01:55.021Z）
- 复刻采集：http://10.10.10.22:30893（2026-12-12T19:03:06.065Z）
- 覆盖页面：3 页 ｜ 差异条目：34 条

## 差异分类计数

| 类别 | 条数 |
|---|---|
| requests | 6 |
| action-availability | 6 |
| dialog:body | 4 |
| base:toolbar | 3 |
| base:pageButtons | 3 |
| dialog-count | 3 |
| dialog:title | 3 |
| dialog:fields | 3 |
| dialog:buttons | 3 |

## 逐页差异

### /auth/users

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增用户 / 批量删除用户 |
| base:pageButtons | - | 按 用户名 排序 / 按 姓名 排序 / 按 邮箱 排序 / 按 用户状态 排序 / 按 创建时间 排序 | - |
| dialog:body | row-action-first | 编号 用户名 姓名 邮箱 失效日期 用户状态 启用 最近登录时间 <ts> 密码尝试时间 <ts> 尝试次数 0 最近登录时间 <ts> 创建时间 <ts> 更新时间 <ts> | 编号 用户名 姓名 邮箱 失效日期 用户状态 最近登录时间 <ts> 密码尝试时间 <ts> 尝试次数 0 创建时间 <ts> 更新时间 <ts> |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/users/00000000001?source=dao |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| dialog-count | toolbar-first | 原版 0 个弹窗 / 复刻 1 个 | - |
| dialog:title | toolbar-first | - | 新 / 增 / 用 / 户 |
| dialog:fields | toolbar-first | - | 编号 / 用户名 / 姓名 / 邮箱 / 失效日期 |
| dialog:buttons | toolbar-first | - | 取消 / 确认 |
| dialog:body | toolbar-first | - | 编号 用户名 姓名 邮箱 失效日期 |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | GET /api/auth.BRAND.cn/v4/users?pageNum=1&pageSize=20&source=dao&sortBy=username&sortOrder=asc | - |

### /auth/roles

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增角色 / 批量删除角色 |
| base:pageButtons | - | 按 名称 排序 / 按 描述 排序 / 按 作用域类型 排序 / 按 创建时间 排序 | - |
| dialog-count | row-action-first | 原版 1 个弹窗 / 复刻 0 个 | - |
| dialog:title | row-action-first | 编 / 辑 / 角 / 色 | - |
| dialog:fields | row-action-first | ID / 名称 / 描述 / 作用域类型 / 创建时间 / updateTime | - |
| dialog:buttons | row-action-first | 取消 / 确认 | - |
| dialog:body | row-action-first | ID 名称 描述 作用域类型 集群 创建时间 <ts> updateTime <ts> | - |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/role/00000000002 / GET /api/auth.BRAND.cn/v4/authority-option/catalog?type=BRAND / GET /api/auth.BRAND.cn/v4/authority-option/catalog?type=cluster / GET /api/auth.BRAND.cn/v4/authority-option/catalog?type=namespace / GET /api/auth.BRAND.cn/v4/group-role?pageNum=1&pageSize=100&roleUid=00000000002 |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | GET /api/auth.BRAND.cn/v4/role?pageNum=1&pageSize=20&sortBy=name&sortOrder=asc | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /auth/groups

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增用户组 / 批量删除用户组 |
| base:pageButtons | - | 按 名称 排序 / 按 描述 排序 / 按 状态 排序 / 按 创建时间 排序 / 按 更新时间 排序 | - |
| dialog-count | row-action-first | 原版 1 个弹窗 / 复刻 0 个 | - |
| dialog:title | row-action-first | 编 / 辑 / 用 / 户 / 组 | - |
| dialog:fields | row-action-first | ID / 名称 / 描述 / 状态 / 创建时间 / 更新时间 | - |
| dialog:buttons | row-action-first | 取消 / 确认 | - |
| dialog:body | row-action-first | ID 名称 描述 状态 启用 创建时间 <ts> 更新时间 <ts> | - |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/group/00000000001/review-access-rule / GET /api/auth.BRAND.cn/v4/group/00000000001 / GET /api/auth.BRAND.cn/v4/user-group?groupUid=00000000001&pageNum=1&pageSize=100 / GET /api/auth.BRAND.cn/v4/group-role?groupUid=00000000001&pageNum=1&pageSize=100 / GET /api/auth.BRAND.cn/v4/group?pageNum=1&pageSize=100 |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/auth.BRAND.cn/v4/group?pageNum=1&pageSize=20&sortBy=name&sortOrder=asc | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

## 交互覆盖矩阵（orig / mine）

| 页面 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| /auth/users | entry-buttons | ok | ok |
| /auth/users | filter-expand | skip | skip |
| /auth/users | column-settings | skip | skip |
| /auth/users | row-action-first | ok | ok |
| /auth/users | toolbar-first | skip | ok |
| /auth/users | sort-first-header | ok | skip |
| /auth/users | pager-size | ok | ok |
| /auth/roles | entry-buttons | ok | ok |
| /auth/roles | filter-expand | skip | skip |
| /auth/roles | column-settings | skip | skip |
| /auth/roles | row-action-first | ok | ok |
| /auth/roles | toolbar-first | skip | skip |
| /auth/roles | sort-first-header | ok | skip |
| /auth/roles | pager-size | ok | skip |
| /auth/groups | entry-buttons | ok | ok |
| /auth/groups | filter-expand | skip | skip |
| /auth/groups | column-settings | skip | skip |
| /auth/groups | row-action-first | ok | ok |
| /auth/groups | toolbar-first | skip | skip |
| /auth/groups | sort-first-header | ok | skip |
| /auth/groups | pager-size | ok | skip |