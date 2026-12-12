# 交互级 A/B 差异台账（首轮试点）

- 原版采集：http://10.10.10.22:30896（2026-12-12T18:51:03.796Z）
- 复刻采集：http://10.10.10.22:30893（2026-12-12T18:52:47.060Z）
- 覆盖页面：6 页 ｜ 差异条目：47 条

## 差异分类计数

| 类别 | 条数 |
|---|---|
| toast | 8 |
| requests | 7 |
| base:pageButtons | 4 |
| action-availability | 4 |
| base:headers | 2 |
| base:rows | 2 |
| entry-dialog-fields | 2 |
| entry-dialog-buttons | 2 |
| entry-columns | 2 |
| base:toolbar | 2 |
| dialog:fields | 2 |
| dialog:buttons | 2 |
| dialog:body | 2 |
| base:pager | 1 |
| dialog-count | 1 |
| dialog:title | 1 |
| base:empty | 1 |
| entry-extra | 1 |
| entry-dialog-title | 1 |

## 逐页差异

### /k8s/api/pods

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| base:pager | - | 共 121 条 20条/页 1 2 3 4 5 6 <rel>往 页 | 共 120 条 20条/页 1 2 3 4 5 <rel>往 页 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称空间 / 容器组 IP | 全部（忽略筛选条件） / 命名空间 / Pod IP |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称空间 / 容器组 IP | 命名空间 / Pod IP |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a2os0vi1dzwg&apiGroup=&resource=pods / GET /k8s-api/a2os0vi1dzwg/api/v1/namespaces/alert-platform/pods/ap-dev-alert-platform-api-69d96bc46d-mq6lt / GET /k8s-api/a2os0vi1dzwg/apis/BRAND.cn/v1/BRANDaddons / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a2os0vi1dzwg / GET /api/cluster.BRAND.cn/v4/k8s-capability?clusterId=a2os0vi1dzwg&features=admission.psa%2Capiextensions.crd.v1%2Ccronjob.timeZone%2Cdaemonset.maxSurge%2Cflowcontrol.flowschemas%2Chelm.binary%2Cjob.backoffLimitPerIndex%2Cjob.podFailurePolicy%2Cjob.podReplacementPolicy%2Cmetrics.server.installed%2Cpod.ephemeralContainer%2Cpolicy.eviction%2Cportforward.protocol%2Cprometheus.installed%2Cservice.allocateLoadBalancerNodePorts%2Cservice.appProtocol%2Cservice.healthCheckNodePort%2Cservice.internalTrafficPolicy%2Cservice.ipFamilyPolicy%2Cservice.loadBalancerClass%2Cservice.publishNotReadyAddresses%2Cservice.sessionAffinityConfig%2Cservice.trafficDistribution%2Cstatefulset.ordinals%2Cstatefulset.pvcRetentionPolicy%2Cstorage.readWriteOncePod / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a2os0vi1dzwg&apiVersion=v1&kind=Pod / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg%2Falert-platform&ownerUid1=a01ea815-4882-4159-bd41-<id>&orderBy=creationTimestamp / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a2os0vi1dzwg&namespace=alert-platform&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&targetType=pod&metric=cpu / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a2os0vi1dzwg&namespace=alert-platform&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&targetType=pod&metric=memory / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/pods?clusterId=a2os0vi1dzwg&namespace=alert-platform&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/pods/ap-dev-alert-platform-api-69d96bc46d-mq6lt / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Da01ea815-4882-4159-bd41-<id> / GET /k8s-api/a1epkbpw0buo/apis/apps/v1/namespaces/alert-platform/replicasets/ap-dev-alert-platform-api-69d96bc46d / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/apis/apps/v1/namespaces/alert-platform/deployments/ap-dev-alert-platform-api / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a1epkbpw0buo&metric=cpu&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&namespace=alert-platform&targetType=pod / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a1epkbpw0buo&metric=memory&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&namespace=alert-platform&targetType=pod / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/pods?clusterId=a1epkbpw0buo&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&namespace=alert-platform |
| toast | row-action-first | 信息 | - |
| toast | toolbar-first | 信息 | - |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /cluster/clusters

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 导入集群 |
| base:pageButtons | - | 按 集群名称 排序 / 按 集群版本 排序 / 按 导入状态 排序 / 按 集群状态 排序 / 按 创建时间 排序 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster/a2os0vi1dzwg | GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo |

### /auth/users

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增用户 / 批量删除用户 |
| base:pageButtons | - | 按 用户名 排序 / 按 姓名 排序 / 按 邮箱 排序 / 按 用户状态 排序 / 按 创建时间 排序 | - |
| dialog:fields | row-action-first | 编号 / 用户名 / 姓名 / 邮箱 / 失效日期 / 用户状态 / 最近登录时间 / 密码尝试时间 / 尝试次数 / 创建时间 / 更新时间 | 编号 : / 用户名 : / 姓名 : / 邮箱 : / 失效日期 : / 用户状态 : / 最近登录时间 : / 密码尝试时间 : / 尝试次数 : / 创建时间 : / 更新时间 : |
| dialog:buttons | row-action-first | 取消 / 确认 | 取 消 / 确 定 |
| dialog:body | row-action-first | 编号 用户名 姓名 邮箱 失效日期 用户状态 启用 最近登录时间 <ts> 密码尝试时间 <ts> 尝试次数 0 最近登录时间 <ts> 创建时间 <ts> 更新时间 <ts> | 编号 : 用户名 : 姓名 : 邮箱 : 失效日期 : 用户状态 : 最近登录时间 : <ts> 密码尝试时间 : <ts> 尝试次数 : 0 创建时间 : <ts> 更新时间 : <ts> |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/users/00000000001?source=dao |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| dialog-count | toolbar-first | 原版 0 个弹窗 / 复刻 1 个 | - |
| dialog:title | toolbar-first | - | 新 / 增 / 用 / 户 |
| dialog:fields | toolbar-first | - | 编号 : / 用户名 : / 姓名 : / 邮箱 : / 失效日期 : |
| dialog:buttons | toolbar-first | - | 取 消 / 确 定 |
| dialog:body | toolbar-first | - | 编号 : 用户名 : 姓名 : 邮箱 : 失效日期 : |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | GET /api/auth.BRAND.cn/v4/users?pageNum=1&pageSize=20&source=dao&sortBy=username&sortOrder=asc | - |

### /config/backup

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 尚无预检结果 选择快照文件后点击「差异预检」，这里会列出逐条差异。 / 尚无预检结果 / 选择快照文件后点击「差异预检」，这里会列出逐条差异。 | - |
| requests | entry-buttons | GET /api/config.BRAND.cn/v4/backup?sections=roles%2Cgroups%2CgroupRoles%2CuserGroups%2CsystemConfigs%2Cusers%2Cclusters%2ChelmRepos%2Clicenses&includeMfa=false&includeClusterSecret=false&includeHelmPassword=false | GET /api/config.BRAND.cn/v4/backup?sections=roles%2Cgroups%2CgroupRoles%2CuserGroups%2CsystemConfigs%2Cusers%2Cclusters%2ChelmRepos%2Clicenses%2CuserKeySecrets&includeMfa=false&includeClusterSecret=false&includeHelmPassword=false |

### /k8s/api/nodes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | CPU7.9% 内存26.2% 容器组15.6% | 批量打标签 / 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 8 | 15 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 7 行 / 全部 / 调度 / 版本 / 操作系统镜像 / CPU 容量（核） / CPU 可分配（核） / 内存容量（GiB） / 内存可分配（GiB） / 容器组容量（个） / 容器组可分配（个） | 全部（忽略筛选条件） / 调度状态 / Kubelet 版本 / 操作系统 / CPU 容量 / CPU 可分配 / 内存容量 / 内存可分配 / Pods 容量 / Pods 可分配 |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 调度 / 版本 / 操作系统镜像 / CPU 容量（核） / CPU 可分配（核） / 内存容量（GiB） / 内存可分配（GiB） / 容器组容量（个） / 容器组可分配（个） | 调度状态 / Kubelet 版本 / 操作系统 / CPU 容量 / CPU 可分配 / 内存容量 / 内存可分配 / Pods 容量 / Pods 可分配 |
| entry-extra | entry-buttons | 复刻侧多出「批量打标签」入口 | 批量打标签 |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a2os0vi1dzwg&apiGroup=&resource=nodes / GET /k8s-api/a2os0vi1dzwg/api/v1/nodes/rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a2os0vi1dzwg&apiGroup=&resource=pods / GET /api/cluster.BRAND.cn/v4/node-shell?clusterId=a2os0vi1dzwg&node=rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a2os0vi1dzwg / GET /api/cluster.BRAND.cn/v4/k8s-capability?clusterId=a2os0vi1dzwg&features=admission.psa%2Capiextensions.crd.v1%2Ccronjob.timeZone%2Cdaemonset.maxSurge%2Cflowcontrol.flowschemas%2Chelm.binary%2Cjob.backoffLimitPerIndex%2Cjob.podFailurePolicy%2Cjob.podReplacementPolicy%2Cmetrics.server.installed%2Cpod.ephemeralContainer%2Cpolicy.eviction%2Cportforward.protocol%2Cprometheus.installed%2Cservice.allocateLoadBalancerNodePorts%2Cservice.appProtocol%2Cservice.healthCheckNodePort%2Cservice.internalTrafficPolicy%2Cservice.ipFamilyPolicy%2Cservice.loadBalancerClass%2Cservice.publishNotReadyAddresses%2Cservice.sessionAffinityConfig%2Cservice.trafficDistribution%2Cstatefulset.ordinals%2Cstatefulset.pvcRetentionPolicy%2Cstorage.readWriteOncePod / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a2os0vi1dzwg&apiVersion=v1&kind=Node / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg%2Fdefault&ownerUid1=c2b5c744-2f32-4f17-8df6-<id>&orderBy=creationTimestamp / GET /k8s-api/a2os0vi1dzwg/api/v1/pods?fieldSelector=spec.nodeName%3Drk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a2os0vi1dzwg&namespace=&name=rk3566-032&targetType=node&metric=cpu / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a2os0vi1dzwg&namespace=&name=rk3566-032&targetType=node&metric=memory / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/nodes?clusterId=a2os0vi1dzwg | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/api/v1/nodes/rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3Dc2b5c744-2f32-4f17-8df6-<id> / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a1epkbpw0buo / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a1epkbpw0buo&metric=cpu&name=rk3566-032&namespace=&targetType=node / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a1epkbpw0buo&metric=memory&name=rk3566-032&namespace=&targetType=node / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/nodes?clusterId=a1epkbpw0buo |
| toast | row-action-first | 信息 | - |
| action-availability | toolbar-first | 原版可执行 / 复刻：无工具条按钮 | - |
| toast | toolbar-first | 信息 | - |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /config/systemconfigs

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| entry-dialog-title | entry-buttons | 温馨提示 | 重新生成 JWT Token 参数 |
| requests | entry-buttons | GET /api/anonymous.BRAND.cn/v4/branding / GET /api/login.BRAND.cn/v4/login-menu / GET /api/login.BRAND.cn/v4/login-get-profile / GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster / GET /api/config.BRAND.cn/v4/system-config/00000000200 / GET /api/login.BRAND.cn/v4/login-todo-list / GET /api/config.BRAND.cn/v4/system-config / GET /api/config.BRAND.cn/v4/system-config/00000000100 | - |

## 交互覆盖矩阵（orig / mine）

| 页面 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| /k8s/api/pods | entry-buttons | ok | ok |
| /k8s/api/pods | filter-expand | skip | skip |
| /k8s/api/pods | column-settings | skip | skip |
| /k8s/api/pods | row-action-first | ok | ok |
| /k8s/api/pods | toolbar-first | skip | skip |
| /k8s/api/pods | sort-first-header | skip | skip |
| /k8s/api/pods | pager-size | skip | skip |
| /cluster/clusters | entry-buttons | ok | ok |
| /cluster/clusters | filter-expand | skip | skip |
| /cluster/clusters | column-settings | skip | skip |
| /cluster/clusters | row-action-first | ok | ok |
| /cluster/clusters | toolbar-first | skip | skip |
| /cluster/clusters | sort-first-header | skip | skip |
| /cluster/clusters | pager-size | skip | skip |
| /auth/users | entry-buttons | ok | ok |
| /auth/users | filter-expand | skip | skip |
| /auth/users | column-settings | skip | skip |
| /auth/users | row-action-first | ok | ok |
| /auth/users | toolbar-first | skip | ok |
| /auth/users | sort-first-header | ok | skip |
| /auth/users | pager-size | ok | ok |
| /config/backup | entry-buttons | ok | ok |
| /config/backup | filter-expand | skip | skip |
| /config/backup | column-settings | skip | skip |
| /config/backup | row-action-first | skip | skip |
| /config/backup | toolbar-first | skip | skip |
| /config/backup | sort-first-header | skip | skip |
| /config/backup | pager-size | skip | skip |
| /k8s/api/nodes | entry-buttons | ok | ok |
| /k8s/api/nodes | filter-expand | skip | skip |
| /k8s/api/nodes | column-settings | skip | skip |
| /k8s/api/nodes | row-action-first | ok | ok |
| /k8s/api/nodes | toolbar-first | ok | skip |
| /k8s/api/nodes | sort-first-header | ok | skip |
| /k8s/api/nodes | pager-size | skip | skip |
| /config/systemconfigs | entry-buttons | ok | ok |
| /config/systemconfigs | filter-expand | skip | skip |
| /config/systemconfigs | column-settings | skip | skip |
| /config/systemconfigs | row-action-first | skip | skip |
| /config/systemconfigs | toolbar-first | skip | skip |
| /config/systemconfigs | sort-first-header | skip | skip |
| /config/systemconfigs | pager-size | skip | skip |