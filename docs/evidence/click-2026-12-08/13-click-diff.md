# 逐页逐按钮点击对拍（43 环境）

| 侧 | 入口 |
| --- | --- |
| 原版 | http://10.60.226.43:30895 |
| 复刻 | http://10.60.226.43:30893 |

- 原版页数：50，复刻页数：50
- 有差异页数：32

## /403 — btn-only-orig, btn-only-mine
- 控件数：orig 1 / mine 1
- 仅原版有：返回上一页
- 仅复刻有：返回首页

## /404 — new-console-error
- 控件数：orig 1 / mine 1
  - 复刻新增控制台错误：返回上一页 → Failed to load resource: the server responded with a status of 404 (Not Found)

## /agent-change-plans — btn-only-orig
- 控件数：orig 9 / mine 10
- 仅原版有：去创建访问密钥

## /audit/event — btn-only-orig
- 控件数：orig 24 / mine 3
- 仅原版有：展开、按 发起时间 排序、按 用户名 排序

## /auth/groups — result-diff
- 控件数：orig 17 / mine 11
  - 「新增用户组」原版=overlay(新增用户组) 复刻=toast

## /auth/roles — result-diff
- 控件数：orig 21 / mine 11
  - 「新增角色」原版=overlay(新增角色) 复刻=toast

## /cluster/clusters — btn-only-orig, btn-only-mine
- 控件数：orig 16 / mine 7
- 仅原版有：按 集群名称 排序
- 仅复刻有：编辑、查看

## /cluster/clusters/create — result-diff
- 控件数：orig 3 / mine 3
  - 「导入集群」原版=noop 复刻=toast

## /cluster/import — result-diff
- 控件数：orig 3 / mine 4
  - 「下一步」原版=disabled 复刻=noop
  - 「将文件拖到此处，或点击上传」原版=disabled 复刻=stale

## /cluster/modify-version — btn-only-orig, btn-only-mine
- 控件数：orig 3 / mine 3
- 仅原版有：查询、按 名称 排序
- 仅复刻有：搜索

## /config/health — btn-only-orig, btn-only-mine, result-diff
- 控件数：orig 11 / mine 12
- 仅原版有：改了角色权限，用户侧没变化
- 仅复刻有：自动刷新
  - 「检测连通性」原版=overlay:检测连通性 集群 a2mrz71m66f4 连通正常 确定 复刻=overlay:检测连通性 集群 a2n424b05zpc 连通正常 确定

## /config/systemconfigs — btn-only-orig, btn-only-mine
- 控件数：orig 13 / mine 2
- 仅原版有：JWT Token、集群缓存设置、日志参数设置、用户登录设置、审计策略设置、界面设置、节点 Shell
- 仅复刻有：重新生成

## /helm/marketplace/list — result-diff
- 控件数：orig 3 / mine 4
  - 「仓库管理」原版=overlay:Chart 仓库管理 添加仓库 暂无仓库 复刻=overlay:Chart 仓库管理 添加仓库 kb-internal ready http://kb-chartrepo.kuboar

## /helm/releases/install — btn-only-orig
- 控件数：orig 6 / mine 5
- 仅原版有：复制

## /helm/releases/list — btn-only-mine
- 控件数：orig 6 / mine 5
- 仅复刻有：仓库管理

## /home/index — btn-only-orig, btn-only-mine, new-console-error, new-http-error
- 控件数：orig 1 / mine 24
- 仅原版有：k3s43 健康 CPU 25.8% 内存 54.5% v1.32.5+k3s1
- 仅复刻有：10.44.56.106 健康 CPU 5.7% 内存 58.4% v1.28.、10.44.60.130 健康 v1.28.2、10.60.226.15 健康 v1.28.2、k3s43 健康 v1.32.5+k3s1、k3s43-restricted 健康 v1.32.5+k3s1、k8s-10-44-55-38 健康 v1.28.2、k8s-10-44-55-44 健康 v1.29.0
  - 复刻新增控制台错误：k3s43-restricted 健康 v1.32.5+k3s1 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：k3s43-restricted 健康 v1.32.5+k3s1 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/nodes {businessCode: undefined, durationMs: 103, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：k3s43-restricted 健康 v1.32.5+k3s1 → 403 /k8s-api/a3572cfsc2kg/api/v1/nodes

## /k8s/api/configmaps — new-console-error, new-http-error
- 控件数：orig 17 / mine 36
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 71, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/api/namespaces — btn-only-orig, btn-only-mine, new-console-error, new-http-error
- 控件数：orig 15 / mine 58
- 仅原版有：展开
- 仅复刻有：直接查询
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 125, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/api/nodes — btn-only-orig, btn-only-mine, new-console-error, new-http-error
- 控件数：orig 17 / mine 18
- 仅原版有：添加筛选
- 仅复刻有：重置
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 148, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/api/persistentvolumes — new-console-error, new-http-error
- 控件数：orig 15 / mine 70
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 150, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/api/serviceaccounts — new-console-error, new-http-error
- 控件数：orig 17 / mine 31
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 58, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/apiextensions.k8s.io/customresourcedefinitions — btn-only-orig, btn-only-mine
- 控件数：orig 15 / mine 39
- 仅原版有：展开、新增
- 仅复刻有：官方文档、API 参考

## /k8s/apps/daemonsets — new-console-error, new-http-error
- 控件数：orig 18 / mine 29
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 83, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/autoscaling/horizontalpodautoscalers — new-console-error, new-http-error
- 控件数：orig 17 / mine 20
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 26, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/batch/jobs — new-console-error, new-http-error
- 控件数：orig 17 / mine 28
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 149, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/cr/k3s.cattle.io/addons — btn-only-orig, btn-only-mine
- 控件数：orig 13 / mine 32
- 仅原版有：新增、删除
- 仅复刻有：官方文档、API 参考

## /k8s/cr/monitoring.coreos.com/servicemonitors — btn-only-orig, btn-only-mine, new-console-error, new-http-error
- 控件数：orig 13 / mine 35
- 仅原版有：新增、删除
- 仅复刻有：官方文档、API 参考
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 54, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/cr/traefik.io/ingressroutes — btn-only-orig, btn-only-mine, new-console-error, new-http-error
- 控件数：orig 13 / mine 16
- 仅原版有：新增、删除
- 仅复刻有：官方文档、API 参考
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 29, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/rbac.authorization.k8s.io/clusterroles — btn-only-orig, btn-only-mine, new-console-error, new-http-error
- 控件数：orig 13 / mine 115
- 仅原版有：新增、删除
- 仅复刻有：官方文档、API 参考
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 289, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /k8s/resource-map — btn-only-orig, btn-only-mine
- 控件数：orig 45 / mine 12
- 仅原版有：关系类别、ConfigMap kube-root-ca.crt、Secret alert-console-token、Secret KuBuddy-admin-token、Pod argus-migrate-2mchp
- 仅复刻有：关系类别 7/8、缩小、放大、适应屏幕

## /k8s/storage.k8s.io/storageclasses — new-console-error, new-http-error
- 控件数：orig 15 / mine 20
  - 复刻新增控制台错误：多范围 → Failed to load resource: the server responded with a status of 403 (Forbidden)
  - 复刻新增控制台错误：多范围 → [kb:api] 请求失败 GET /k8s-api/a3572cfsc2kg/api/v1/namespaces {businessCode: undefined, durationMs: 88, method: GET, retries: undefined, status: 403}
  - 复刻新增 HTTP 错误：多范围 → 403 /k8s-api/a3572cfsc2kg/api/v1/namespaces

## /profile/mfa — result-diff
- 控件数：orig 6 / mine 7
  - 「编辑」原版=navigate 复刻=overlay(编辑基本信息)
