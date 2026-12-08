# 逐页逐按钮点击对拍（43 环境）

| 侧 | 入口 |
| --- | --- |
| 原版 | http://10.10.10.22:30896 |
| 复刻 | http://10.10.10.22:30893 |

- 原版页数：10，复刻页数：10
- 有差异页数：10

## /audit/event — btn-only-orig, result-diff
- 控件数：orig 22 / mine 3
- 仅原版有：展开、按 发起时间 排序、按 用户名 排序、按 操作 排序、按 状态码 排序、按 耗时 排序、a36oywt258g0
  - 「查询」原版=toast 复刻=noop

## /auth/groups — btn-only-orig, btn-only-mine, result-diff
- 控件数：orig 18 / mine 11
- 仅原版有：按 名称 排序、按 描述 排序、按 状态 排序、按 创建时间 排序
- 仅复刻有：编辑、删除
  - 「查询」原版=toast 复刻=noop
  - 「新增用户组」原版=overlay(新增用户组) 复刻=toast

## /auth/roles — btn-only-orig, btn-only-mine, result-diff
- 控件数：orig 22 / mine 11
- 仅原版有：按 名称 排序、按 描述 排序、按 作用域类型 排序、按 创建时间 排序
- 仅复刻有：编辑、删除
  - 「查询」原版=toast 复刻=noop
  - 「新增角色」原版=overlay(新增角色) 复刻=toast

## /auth/users — btn-only-orig, btn-only-mine, result-diff
- 控件数：orig 19 / mine 12
- 仅原版有：按 用户名 排序、按 姓名 排序、按 邮箱 排序、按 用户状态 排序
- 仅复刻有：编辑、重置密码、删除
  - 「查询」原版=toast 复刻=noop

## /cluster/clusters — btn-only-orig, btn-only-mine, result-diff
- 控件数：orig 17 / mine 7
- 仅原版有：按 集群名称 排序、按 集群版本 排序、按 导入状态 排序、按 集群状态 排序、按 创建时间 排序
- 仅复刻有：编辑、查看
  - 「查询」原版=toast 复刻=noop
  - 「导入集群」原版=noop 复刻=navigate

## /config/backup — btn-only-orig, btn-only-mine
- 控件数：orig 1 / mine 3
- 仅原版有：当前最新的版本是 v4.3.7.2，点击此处前往升级。
- 仅复刻有：导出配置快照、选择文件

## /config/systemconfigs — btn-only-orig, btn-only-mine
- 控件数：orig 14 / mine 2
- 仅原版有：JWT Token、集群缓存设置、日志参数设置、用户登录设置、审计策略设置、界面设置、节点 Shell、MCP Server、配置备份、节点分池、菜单项设置
- 仅复刻有：重新生成

## /helm/releases/list — btn-only-orig, btn-only-mine, result-diff
- 控件数：orig 7 / mine 7
- 仅原版有：当前最新的版本是 v4.3.7.2，点击此处前往升级。
- 仅复刻有：仓库管理、详情、升级
  - 「查询」原版=toast 复刻=noop
  - 「安装」原版=noop 复刻=navigate

## /home/index — btn-only-orig, btn-only-mine
- 控件数：orig 2 / mine 2
- 仅原版有：home-k8s 健康 v1.37.2+k3s1、当前最新的版本是 v4.3.7.2，点击此处前往升级。
- 仅复刻有：home-k8s 健康 CPU 11.9% 内存 46.0% v1.37.0+k

## /profile — btn-only-orig, result-diff
- 控件数：orig 7 / mine 7
- 仅原版有：当前最新的版本是 v4.3.7.2，点击此处前往升级。
  - 「基本信息」原版=toast 复刻=noop
