# 20 环境 · 控件面（list-only）差异

- 原版：http://10.10.10.22:30896　复刻：http://10.10.10.22:30893
- 页数：原版 25 / 复刻 25；有差异页 23

| 页面 | 差异类型 | 仅原版有 | 仅复刻有 | 行内动作差(原/复) | 图标数 原/复 | 禁用 原/复 |
| --- | --- | --- | --- | --- | --- | --- |
| /agent-change-plans | btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /audit/event | btn-only-orig,row-action-diff,icon-count-diff | a36chcuzw2kg、a36dcvhnhxq8、a36e3lu57x1c、a36en1y1p24g、a36fe52kptz4、a36ko8gj8xs0、展开、当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 发起时间 排序、按 | — | a36chcuzw2kg、a36dcvhnhxq8、a36e3lu57x1c、a36en1y1p24g、a36fe52kptz4、a36ko8gj8xs0、按  / — | 3/1 | 0/0 |
| /auth/groups | btn-only-orig,row-action-diff,icon-count-diff,disabled-diff | 00000000001、展开当前行、当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 创建时间 排序、按 名称 排序、按 描述 排序、按 更新时间 排序、按 状态 排序 | — | 00000000001、展开当前行、按 创建时间 排序、按 名称 排序、按 描述 排序、按 更新时间 排序、按 状态 排序 / — | 3/4 | 1/0 |
| /auth/roles | btn-only-orig,row-action-diff,icon-count-diff,disabled-diff | 00000000001、00000000002、00000000003、00000000004、00000000005、00000000006、展开当前行、当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 作用域类型 排序、按 创 | — | 00000000001、00000000002、00000000003、00000000004、00000000005、00000000006、展开当前行、按  / — | 3/4 | 1/0 |
| /auth/users | btn-only-orig,row-action-diff,icon-count-diff,disabled-diff | 00000000001、展开当前行、当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 创建时间 排序、按 姓名 排序、按 用户名 排序、按 用户状态 排序、按 邮箱 排序 | — | 00000000001、展开当前行、按 创建时间 排序、按 姓名 排序、按 用户名 排序、按 用户状态 排序、按 邮箱 排序 / — | 3/4 | 1/0 |
| /cluster/clusters | btn-only-orig,row-action-diff,icon-count-diff | a2os0vi1dzwg、展开当前行、当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 创建时间 排序、按 导入状态 排序、按 集群名称 排序、按 集群版本 排序、按 集群状态 排序 | — | a2os0vi1dzwg、展开当前行、按 创建时间 排序、按 导入状态 排序、按 集群名称 排序、按 集群版本 排序、按 集群状态 排序 / — | 3/1 | 0/0 |
| /cluster/clusters/create | btn-only-orig | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 1/1 | 0/0 |
| /cluster/export | btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /cluster/import | btn-only-orig,icon-count-diff,disabled-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 3/1 |
| /cluster/modify-version | btn-only-orig,btn-only-mine,row-action-diff,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 名称 排序、查询 | 搜索 | 按 名称 排序 / — | 0/1 | 1/1 |
| /config/backup | btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /config/health | btn-only-orig,btn-only-mine | https://KuBuddy.cn/zh/install/reverse-pr、当前最新的版本是 v4.3.7.2，点击此处前往升级。 | 自动刷新 | — / — | 1/1 | 0/0 |
| /config/license | btn-only-orig,row-action-diff,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。、按 到期日期 排序、按 导入时间 排序、按 授权文件名称 排序 | — | 按 到期日期 排序、按 导入时间 排序、按 授权文件名称 排序 / — | 3/1 | 0/0 |
| /config/systemconfigs | btn-only-orig | JWT Token、MCP Server、审计策略设置、当前最新的版本是 v4.3.7.2，点击此处前往升级。、日志参数设置、用户登录设置、界面设置、节点 Shell、节点分池、菜单项设置、配置备份、集群缓存设置 | — | — / — | 1/1 | 0/0 |
| /helm/marketplace/list | btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /helm/marketplace/repos | open-fail,btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /helm/marketplace/view | open-fail,btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /helm/releases/install | btn-only-orig | 复制、当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 1/1 | 0/0 |
| /helm/releases/list | btn-only-orig,btn-only-mine,row-action-diff,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | 仓库管理、升级、详情 | — / 升级、详情 | 3/1 | 0/0 |
| /home/index | btn-only-orig,btn-only-mine,icon-count-diff | home-k8s 健康 CPU 15.8% 内存 45.6% v1.37.2+k、当前最新的版本是 v4.3.7.2，点击此处前往升级。 | home-k8s 健康 CPU 14.2% 内存 48.3% v1.37.0+k | — / — | 0/1 | 0/0 |
| /profile | btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /profile/mfa | btn-only-orig,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | — | — / — | 0/1 | 0/0 |
| /profile/mfa/unbind | open-fail,btn-only-orig,btn-only-mine,icon-count-diff | 当前最新的版本是 v4.3.7.2，点击此处前往升级。 | 取消、解绑 | — / — | 0/1 | 0/0 |
