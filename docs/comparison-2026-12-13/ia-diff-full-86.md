# 交互级 A/B 差异台账（首轮试点）

- 原版采集：http://127.0.0.1:19082（2026-12-12T19:18:09.073Z）
- 复刻采集：http://127.0.0.1:5174（2026-12-12T19:18:10.841Z）
- 覆盖页面：86 页 ｜ 差异条目：624 条

## 差异分类计数

| 类别 | 条数 |
|---|---|
| requests | 95 |
| base:pageButtons | 66 |
| entry-dialog-buttons | 59 |
| entry-dialog-fields | 58 |
| action-availability | 46 |
| base:empty | 39 |
| entry-dialog-title | 37 |
| entry-dialog-count | 36 |
| base:pager | 35 |
| base:headers | 32 |
| base:rows | 32 |
| toast | 23 |
| entry-columns | 21 |
| entry-extra | 12 |
| base:toolbar | 7 |
| dialog:body | 7 |
| dialog-count | 5 |
| dialog:fields | 5 |
| dialog:title | 4 |
| dialog:buttons | 4 |
| columns | 1 |

## 逐页差异

### /kuboard/settings/support

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | - | 编号 / 授权文件名称 / 授权 BRAND 访问地址 / 生成日期 / 到期日期 / 状态 / 导入时间 / 操作 |
| base:empty | - | - | 暂无数据 |
| base:pageButtons | - | - | 查询 / 重置 / 导入离线授权文件 / 了解更多 / 按 授权文件名称 排序 / 按 到期日期 排序 / 按 导入时间 排序 |
| base:pager | - | - | 共 0 条 20条/页 <rel>往 页 |
| entry-extra | entry-buttons | 复刻侧多出「导入离线授权文件」入口 | 导入离线授权文件 |
| entry-extra | entry-buttons | 复刻侧多出「了解更多」入口 | 了解更多 |
| action-availability | sort-first-header | 原版：无可排序表头 / 复刻可执行 | - |
| requests | sort-first-header | - | GET /api/license.BRAND.cn/v4/license?pageNum=1&pageSize=20&sortBy=name&sortOrder=desc |
| action-availability | pager-size | 原版：无分页条数选择器 / 复刻可执行 | - |

### /cluster/clusters/create

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 请将您的 "/etc/kubernetes/admin.conf" 文件粘贴到此处，仅支持使用 kubeadm 安装集群时生成的 kubeconfig 文件（TKE、kubespray 等工具安装的集群也使用 kubeadm）。 您可以在集群控制节点上执行此命令获得 kubeconfig 文件的内容： cat /etc/kubernetes/admin.conf 1 ​ | - |

### /k8s/api/nodes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | CPU9.9% 内存26% 容器组15.6% | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 8 | 15 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 7 行 / 全部 / 调度 / 版本 / 操作系统镜像 / CPU 容量（核） / CPU 可分配（核） / 内存容量（GiB） / 内存可分配（GiB） / 容器组容量（个） / 容器组可分配（个） | 全部（忽略筛选条件） / 调度状态 / Kubelet 版本 / 操作系统 / CPU 容量 / CPU 可分配 / 内存容量 / 内存可分配 / Pods 容量 / Pods 可分配 |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 调度 / 版本 / 操作系统镜像 / CPU 容量（核） / CPU 可分配（核） / 内存容量（GiB） / 内存可分配（GiB） / 容器组容量（个） / 容器组可分配（个） | 调度状态 / Kubelet 版本 / 操作系统 / CPU 容量 / CPU 可分配 / 内存容量 / 内存可分配 / Pods 容量 / Pods 可分配 |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=&resource=nodes / GET /k8s-api/a3kya26pqi9s/api/v1/nodes/rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=&resource=pods / GET /api/cluster.BRAND.cn/v4/node-shell?clusterId=a3kya26pqi9s&node=rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a3kya26pqi9s / GET /api/cluster.BRAND.cn/v4/k8s-capability?clusterId=a3kya26pqi9s&features=admission.psa%2Capiextensions.crd.v1%2Ccronjob.timeZone%2Cdaemonset.maxSurge%2Cflowcontrol.flowschemas%2Chelm.binary%2Cjob.backoffLimitPerIndex%2Cjob.podFailurePolicy%2Cjob.podReplacementPolicy%2Cmetrics.server.installed%2Cpod.ephemeralContainer%2Cpolicy.eviction%2Cportforward.protocol%2Cprometheus.installed%2Cservice.allocateLoadBalancerNodePorts%2Cservice.appProtocol%2Cservice.healthCheckNodePort%2Cservice.internalTrafficPolicy%2Cservice.ipFamilyPolicy%2Cservice.loadBalancerClass%2Cservice.publishNotReadyAddresses%2Cservice.sessionAffinityConfig%2Cservice.trafficDistribution%2Cstatefulset.ordinals%2Cstatefulset.pvcRetentionPolicy%2Cstorage.readWriteOncePod / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=Node / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a3kya26pqi9s%2Fdefault&ownerUid1=c2b5c744-2f32-4f17-8df6-<id>&orderBy=creationTimestamp / GET /k8s-api/a3kya26pqi9s/api/v1/pods?fieldSelector=spec.nodeName%3Drk3566-032 / GET /k8s-api/a3kya26pqi9s/apis/metrics.k8s.io/v1beta1/nodes/rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a3kya26pqi9s&namespace=&name=rk3566-032&targetType=node&metric=cpu / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a3kya26pqi9s&namespace=&name=rk3566-032&targetType=node&metric=memory | - |
| toast | row-action-first | 信息 | - |
| action-availability | toolbar-first | 原版可执行 / 复刻：无工具条按钮 | - |
| toast | toolbar-first | 信息 | - |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /k8s/node.k8s.io/runtimeclasses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 10 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=node.k8s.io&resource=runtimeclasses / GET /k8s-api/a3kya26pqi9s/apis/node.k8s.io/v1/runtimeclasses/crun / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=node.k8s.io%2Fv1&kind=RuntimeClass | GET /k8s-api/a3kya0gwqy9s/apis/node.k8s.io/v1/runtimeclasses/crun / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3D38e89dab-a825-48f1-bdaf-<id> |

### /k8s/api/namespaces

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 namespaces 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 38 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 名称空间 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |

### /k8s/api/limitranges

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 limitranges 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 2 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 限制范围 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/limitranges/alert-platform-defaults / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3D9741dad7-00cc-4217-aa8a-<id> |

### /k8s/api/resourcequotas

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 resourcequotas 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 2 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 资源配额 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/resourcequotas/alert-platform-quota / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Da1dd4153-c2f9-4e89-843d-<id> |

### /k8s/api/serviceaccounts

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 自动挂载 Token / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 自动挂载 Token / 创建时间 | - |
| requests | row-action-first | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=&resource=serviceaccounts / GET /k8s-api/a3kya26pqi9s/api/v1/namespaces/alert-platform/serviceaccounts/default / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=ServiceAccount | GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/serviceaccounts/default / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3D82714e5e-aa04-46cb-94a7-<id> |

### /k8s/apps/deployments

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称空间 / 就绪 / 已更新 / 可用 | 全部（忽略筛选条件） / 命名空间 / 就绪副本 / 已更新副本 / 可用副本 |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称空间 / 就绪 / 已更新 / 可用 | 命名空间 / 就绪副本 / 已更新副本 / 可用副本 |
| requests | entry-buttons | - | GET /api/cluster.BRAND.cn/v4/cluster-cache?apiGroup=&column1=Warning&namespaced=true&orderBy=creationTimestamp&pageSize=50&resource=events |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=apps&resource=deployments / GET /k8s-api/a3kya26pqi9s/apis/apps/v1/namespaces/argus-rpi5/deployments/argus / GET /api/anonymous.BRAND.cn/v4/login-config / GET /k8s-api/a3kya26pqi9s/apis / GET /k8s-api/a3kya26pqi9s/apis/BRAND.cn/v1/namespaces/BRAND/BRANDaddons / GET /k8s-api/a3kya26pqi9s/apis/BRAND.cn/v1/namespaces/argus-rpi5/BRANDaddons / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=apps%2Fv1&kind=Deployment / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a3kya26pqi9s%2Fargus-rpi5&ownerUid1=42b798e7-3f3a-4d2f-bc0f-<id>&orderBy=creationTimestamp / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=apps&resource=replicasets / GET /k8s-api/a3kya26pqi9s/apis/apps/v1/namespaces/argus-rpi5/replicasets?labelSelector=app%253Dargus / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=autoscaling&resource=horizontalpodautoscalers / GET /k8s-api/a3kya26pqi9s/apis/autoscaling/v2/namespaces/argus-rpi5/horizontalpodautoscalers | GET /k8s-api/a3kya0gwqy9s/apis/apps/v1/namespaces/argus-rpi5/deployments/argus / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/argus-rpi5/events?fieldSelector=involvedObject.uid%3D42b798e7-3f3a-4d2f-bc0f-<id> / GET /k8s-api/a3kya0gwqy9s/apis/apps/v1/namespaces/argus-rpi5/replicasets?labelSelector=app%3Dargus / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/argus-rpi5/pods / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/argus-rpi5/services / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/argus-rpi5/endpoints |
| toast | row-action-first | 信息 / 0/7 nodes are available: 1 node(s) had untolerated taint(s), 6 node(s) didn't match Pod's node affinity/selector. preemption: 0/7 nodes are available: 7 Preemption is not helpful for scheduling. | - |
| toast | toolbar-first | 信息 / 0/7 nodes are available: 1 node(s) had untolerated taint(s), 6 node(s) didn't match Pod's node affinity/selector. preemption: 0/7 nodes are available: 7 Preemption is not helpful for scheduling. | - |
| toast | sort-first-header | 信息 / 0/7 nodes are available: 1 node(s) had untolerated taint(s), 6 node(s) didn't match Pod's node affinity/selector. preemption: 0/7 nodes are available: 7 Preemption is not helpful for scheduling. | - |
| toast | pager-size | 信息 / 0/7 nodes are available: 1 node(s) had untolerated taint(s), 6 node(s) didn't match Pod's node affinity/selector. preemption: 0/7 nodes are available: 7 Preemption is not helpful for scheduling. | - |

### /k8s/apps/statefulsets

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 4 行 / 全部 / 名称 / 集群 / 名称空间 / 就绪 / 策略 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 就绪 / 策略 / 创建时间 | - |
| requests | entry-buttons | - | GET /api/cluster.BRAND.cn/v4/cluster-cache?apiGroup=&column1=Warning&namespaced=true&orderBy=creationTimestamp&pageSize=50&resource=events |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=apps&resource=statefulsets / GET /k8s-api/a3kya26pqi9s/apis/apps/v1/namespaces/alert-platform/statefulsets/ap-dev-alert-platform-edge / GET /k8s-api/a3kya26pqi9s/apis / GET /k8s-api/a3kya26pqi9s/apis/BRAND.cn/v1/namespaces/BRAND/BRANDaddons / GET /k8s-api/a3kya26pqi9s/apis/BRAND.cn/v1/namespaces/alert-platform/BRANDaddons / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=apps%2Fv1&kind=StatefulSet / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a3kya26pqi9s%2Falert-platform&ownerUid1=40b79c35-c116-4dd9-910f-<id>&orderBy=creationTimestamp / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=50&apiGroup=&resource=pods&namespaced=true&clusterIdNamespaces=a3kya26pqi9s%2Falert-platform&ownerUid1=40b79c35-c116-4dd9-910f-<id>&orderBy=creationTimestamp / GET /api/cluster.BRAND.cn/v4/cluster-cache/direct?clusterId=a3kya26pqi9s&apiVersion=apps%2Fv1&resource=controllerrevisions&namespace=alert-platform&limit=50 / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=autoscaling&resource=horizontalpodautoscalers / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a3kya26pqi9s | GET /k8s-api/a3kya0gwqy9s/apis/apps/v1/namespaces/alert-platform/statefulsets/ap-dev-alert-platform-edge / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3D40b79c35-c116-4dd9-910f-<id> / GET /k8s-api/a3kya0gwqy9s/apis/apps/v1/namespaces/alert-platform/replicasets?labelSelector=app.kubernetes.io%2Fcomponent%3Dedge%2Capp.kubernetes.io%2Finstance%3Dap-dev%2Capp.kubernetes.io%2Fname%3Dalert-platform / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/pods / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/services / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/endpoints |
| toast | row-action-first | 信息 | - |
| toast | toolbar-first | 信息 | - |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /k8s/autoscaling/horizontalpodautoscalers

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 4 | 7 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 3 行 / 全部 / 名称 / 集群 / 名称空间 / Reference / 副本 / 范围 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / Reference / 副本 / 范围 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=autoscaling&resource=horizontalpodautoscalers / GET /k8s-api/a3kya26pqi9s/apis/autoscaling/v2/namespaces/enjoydream/horizontalpodautoscalers/release-public / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=apps&resource=deployments / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=&resource=events&namespaced=true&clusterId=a3kya26pqi9s&clusterIdNamespaces=a3kya26pqi9s%2Fenjoydream&ownerUid1=53e4444a-c349-461c-b911-<id>&aliveType=alive&orderBy=lastTimestamp%2Cdesc / GET /api/cluster.BRAND.cn/v4/k8s-capability?clusterId=a3kya26pqi9s&features=admission.psa%2Capiextensions.crd.v1%2Ccronjob.timeZone%2Cdaemonset.maxSurge%2Cflowcontrol.flowschemas%2Chelm.binary%2Cjob.backoffLimitPerIndex%2Cjob.podFailurePolicy%2Cjob.podReplacementPolicy%2Cmetrics.server.installed%2Cpod.ephemeralContainer%2Cpolicy.eviction%2Cportforward.protocol%2Cprometheus.installed%2Cservice.allocateLoadBalancerNodePorts%2Cservice.appProtocol%2Cservice.healthCheckNodePort%2Cservice.internalTrafficPolicy%2Cservice.ipFamilyPolicy%2Cservice.loadBalancerClass%2Cservice.publishNotReadyAddresses%2Cservice.sessionAffinityConfig%2Cservice.trafficDistribution%2Cstatefulset.ordinals%2Cstatefulset.pvcRetentionPolicy%2Cstorage.readWriteOncePod / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=autoscaling%2Fv2&kind=HorizontalPodAutoscaler / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a3kya26pqi9s%2Fenjoydream&ownerUid1=53e4444a-c349-461c-b911-<id>&orderBy=creationTimestamp / GET /k8s-api/a3kya26pqi9s/apis/apps/v1/namespaces/enjoydream/deployments/release-public | GET /k8s-api/a3kya0gwqy9s/apis/autoscaling/v1/namespaces/enjoydream/horizontalpodautoscalers/release-public / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/enjoydream/events?fieldSelector=involvedObject.uid%3D53e4444a-c349-461c-b911-<id> |
| toast | row-action-first | 信息 | - |
| toast | toolbar-first | 信息 | - |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /k8s/apps/daemonsets

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 1 行 / 全部 / 名称 / 集群 / 名称空间 / 就绪 / 策略 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 就绪 / 策略 / 创建时间 | - |
| requests | entry-buttons | - | GET /api/cluster.BRAND.cn/v4/cluster-cache?apiGroup=&column1=Warning&namespaced=true&orderBy=creationTimestamp&pageSize=50&resource=events |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=apps&resource=daemonsets | GET /k8s-api/a3kya0gwqy9s/apis/apps/v1/namespaces/kube-system/daemonsets/kube-vip-ds / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/kube-system/events?fieldSelector=involvedObject.uid%3D8353e4c2-f4cd-40c5-ac68-<id> / GET /k8s-api/a3kya0gwqy9s/apis/apps/v1/namespaces/kube-system/replicasets?labelSelector=name%3Dkube-vip-ds / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/kube-system/pods / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/kube-system/services / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/kube-system/endpoints |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /k8s/batch/jobs

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 1 | 41 |
| base:pager | - | 共 0 条 20条/页 <rel>往 页 | 共 20 条 20条/页 <rel>往 页 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 任务 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/batch/v1/namespaces/alert-platform/jobs/ap-dev-alert-platform-migrate / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Db6ace86b-56a6-4164-bdfc-<id> |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=batch&resource=jobs&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /k8s/batch/cronjobs

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 1 | 13 |
| base:pager | - | 共 0 条 20条/页 <rel>往 页 | 共 6 条 20条/页 <rel>往 页 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 定时任务 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/apis/batch/v1/namespaces/enjoydream/cronjobs/vrms-backup / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/enjoydream/events?fieldSelector=involvedObject.uid%3Dc7fb2983-ca92-4646-b4a1-<id> |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=batch&resource=cronjobs&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /k8s/api/pods

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 1 | 41 |
| base:pager | - | 共 0 条 20条/页 <rel>往 页 | 共 121 条 20条/页 1 2 3 4 5 6 <rel>往 页 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 0 行 / 全部 / 名称空间 / 容器组 IP | 全部（忽略筛选条件） / 命名空间 / Pod IP |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称空间 / 容器组 IP | 命名空间 / Pod IP |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/pods/ap-dev-alert-platform-api-69d96bc46d-mq6lt / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Da01ea815-4882-4159-bd41-<id> / GET /k8s-api/a1epkbpw0buo/apis/apps/v1/namespaces/alert-platform/replicasets/ap-dev-alert-platform-api-69d96bc46d / GET /api/cluster.BRAND.cn/v4/cluster-cache/prometheus/location?clusterId=a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/apis/apps/v1/namespaces/alert-platform/deployments/ap-dev-alert-platform-api / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a1epkbpw0buo&metric=cpu&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&namespace=alert-platform&targetType=pod / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/dashboard?clusterId=a1epkbpw0buo&metric=memory&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&namespace=alert-platform&targetType=pod / GET /api/cluster.BRAND.cn/v4/cluster-cache/metrics-server/pods?clusterId=a1epkbpw0buo&name=ap-dev-alert-platform-api-69d96bc46d-mq6lt&namespace=alert-platform |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=&resource=pods&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /k8s/api/services

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 1 | 41 |
| base:pager | - | 共 0 条 20条/页 <rel>往 页 | 共 77 条 20条/页 1 2 3 <rel>往 页 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 服务 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/services/ap-dev-alert-platform-api / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Ded82c654-d641-4ad7-a5ef-<id> |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=&resource=services&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /k8s/networking.k8s.io/ingresses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 1 | 5 |
| base:pager | - | 共 0 条 20条/页 <rel>往 页 | 共 2 条 20条/页 <rel>往 页 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 路由 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/apis/networking.k8s.io/v1/namespaces/pigeonbox/ingresses/pigeonbox / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/pigeonbox/events?fieldSelector=involvedObject.uid%3D020efe44-30b1-458c-abbc-<id> |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=networking.k8s.io&resource=ingresses&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /k8s/networking.k8s.io/ingressclasses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 ingressclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 2 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · Ingress 类 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=networking.k8s.io&authResource=ingressclasses&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/networking.k8s.io/v1/ingressclasses/traefik / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3Dc28de4b5-e0f6-40ba-96d5-<id> |

### /k8s/gateway.networking.k8s.io/gatewayclasses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 gatewayclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 控制器 描述 创建时间 操作 当前范围内没有 gatewayclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 gatewayclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 网关类 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=gateway.networking.k8s.io&authResource=gatewayclasses&authVerb=create&readyStatusOnly=true | - |

### /k8s/gateway.networking.k8s.io/gateways

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 gateways 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 网关类 监听器 地址 创建时间 操作 当前范围内没有 gateways 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 gateways 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 网关 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/gateway.networking.k8s.io/httproutes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 httproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 主机名 父引用 规则数 创建时间 操作 当前范围内没有 httproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 httproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · HTTP 路由 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/gateway.networking.k8s.io/tlsroutes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 tlsroutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 主机名 父引用 规则数 创建时间 操作 当前范围内没有 tlsroutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 tlsroutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · TLS 路由 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/gateway.networking.k8s.io/tcproutes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 tcproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 父引用 规则数 创建时间 操作 当前范围内没有 tcproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 tcproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · TCP 路由 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/gateway.networking.k8s.io/udproutes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 udproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 父引用 规则数 创建时间 操作 当前范围内没有 udproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 udproutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · UDP 路由 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/gateway.networking.k8s.io/grpcroutes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 grpcroutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 主机名 父引用 规则数 创建时间 操作 当前范围内没有 grpcroutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 grpcroutes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · gRPC 路由 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/gateway.networking.k8s.io/referencegrants

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 referencegrants 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 来源 目标 创建时间 操作 当前范围内没有 referencegrants 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 referencegrants 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 跨命名空间引用授权 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/networking.k8s.io/networkpolicies

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 1 | 39 |
| base:pager | - | 共 0 条 20条/页 <rel>往 页 | 共 19 条 20条/页 <rel>往 页 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 网络策略 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/apis/networking.k8s.io/v1/namespaces/alert-platform/networkpolicies/ap-dev-alert-platform-api-np / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3D1e1acdf1-6d8f-4127-9e32-<id> |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=networking.k8s.io&resource=networkpolicies&namespaced=true&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /k8s/discovery.k8s.io/endpointslices

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | - | 名称 / 集群 / 名称空间 / 创建时间 / 操作 / 已缓存对象 / 最近同步 / 状态 |
| base:pageButtons | - | - | 缓存生效 / 多范围 / 单范围 / 查询 / 重置 / 展开 / 新增 / 删除 / 导出 CSV / 收起筛选 / 展开分组 / 列设置 / 刷新 / 按 创建时间 排序 |
| base:rows | - | 0 | 21 |
| base:pager | - | - | 共 77 条 20条/页 1 2 3 <rel>往 页 |
| entry-extra | entry-buttons | 复刻侧多出「展开」入口 | 展开 |
| entry-extra | entry-buttons | 复刻侧多出「删除」入口 | 删除 |
| entry-extra | entry-buttons | 复刻侧多出「导出 CSV」入口 | 导出 CSV |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a3kya0gwqy9s/apis/discovery.k8s.io/v1/namespaces/alert-platform/endpointslices/ap-dev-alert-platform-api-fr7hq / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Da221d439-4eb3-4f3e-8e7f-<id> / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/services/ap-dev-alert-platform-api |

### /k8s/api/configmaps

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=&resource=configmaps / GET /k8s-api/a3kya26pqi9s/api/v1/namespaces/alert-platform/configmaps/kube-root-ca.crt / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=ConfigMap | GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/configmaps/kube-root-ca.crt / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3D6e3b1f65-e406-468c-9fbe-<id> |

### /k8s/api/secrets

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 类型 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 类型 / 创建时间 | - |
| requests | row-action-first | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=&resource=secrets / GET /k8s-api/a3kya26pqi9s/api/v1/namespaces/alert-platform/secrets/sh.helm.release.v1.ap-dev.v10 / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=Secret | GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/secrets/sh.helm.release.v1.ap-dev.v10 / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3Db74f80f0-171a-468c-9e1b-<id> |

### /k8s/storage.k8s.io/storageclasses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 storageclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 4 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 存储类 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=storage.k8s.io&authResource=storageclasses&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/storage.k8s.io/v1/storageclasses/local-path / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3Ddcee2100-188c-4247-9e36-<id> |

### /k8s/api/persistentvolumes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 persistentvolumes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 84 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 存储卷 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=&authResource=persistentvolumes&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/api/v1/persistentvolumes/argus-data-pv / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3D2d617ca2-7fc3-4937-a3f0-<id> |

### /k8s/api/persistentvolumeclaims

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 状态 / 存储类 / 容量 / 存储卷 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 状态 / 存储类 / 容量 / 存储卷 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=&resource=persistentvolumeclaims / GET /k8s-api/a3kya26pqi9s/api/v1/namespaces/alert-platform/persistentvolumeclaims/dev-pg-data / GET /k8s-api/a3kya26pqi9s/api/v1/persistentvolumes/pvc-e4a0ab7b-f706-42ed-a444-<id> / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=PersistentVolumeClaim / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=10&apiGroup=&resource=events&namespaced=true&clusterIdNamespaces=a3kya26pqi9s%2Falert-platform&ownerUid1=e4a0ab7b-f706-42ed-a444-<id>&orderBy=creationTimestamp / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=PersistentVolume | GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/persistentvolumeclaims/dev-pg-data / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3De4a0ab7b-f706-42ed-a444-<id> |
| toast | row-action-first | 信息 | - |
| toast | toolbar-first | 信息 | - |
| toast | sort-first-header | 信息 | - |
| toast | pager-size | 信息 | - |

### /k8s/snapshot.storage.k8s.io/volumesnapshotclasses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 volumesnapshotclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 创建时间 操作 当前范围内没有 volumesnapshotclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 volumesnapshotclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 存储快照类 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=snapshot.storage.k8s.io&authResource=volumesnapshotclasses&authVerb=create&readyStatusOnly=true | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?apiGroup=snapshot.storage.k8s.io&clusterId=a1epkbpw0buo&resource=volumesnapshotclasses |

### /k8s/snapshot.storage.k8s.io/volumesnapshots

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 暂无数据 / 当前范围内没有 volumesnapshots 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 创建时间 操作 当前范围内没有 volumesnapshots 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 volumesnapshots 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 新增 / 删除 / 批量创建副本 / 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 存储快照 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| entry-extra | entry-buttons | 复刻侧多出「新增」入口 | 新增 |
| entry-extra | entry-buttons | 复刻侧多出「删除」入口 | 删除 |
| entry-extra | entry-buttons | 复刻侧多出「批量创建副本」入口 | 批量创建副本 |
| requests | entry-buttons | - | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?apiGroup=snapshot.storage.k8s.io&clusterId=a1epkbpw0buo&resource=volumesnapshots / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/storage.k8s.io/csidrivers

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 csidrivers 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 创建时间 操作 当前范围内没有 csidrivers 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 csidrivers 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · CSI 驱动程序 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=storage.k8s.io&authResource=csidrivers&authVerb=create&readyStatusOnly=true | - |

### /k8s/storage.k8s.io/csinodes

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 csinodes 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 7 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · CSI 节点 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=storage.k8s.io&authResource=csinodes&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/storage.k8s.io/v1/csinodes/rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3Dfa5e3940-0520-4aad-8407-<id> / GET /k8s-api/a1epkbpw0buo/api/v1/nodes/rk3566-032 |

### /k8s/storage.k8s.io/csistoragecapacities

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 csistoragecapacities 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 名称空间 创建时间 操作 当前范围内没有 csistoragecapacities 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 csistoragecapacities 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · CSI 存储容量 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |

### /k8s/storage.k8s.io/volumeattachments

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 volumeattachments 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | 名称 集群 创建时间 操作 当前范围内没有 volumeattachments 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 volumeattachments 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 卷挂载 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=storage.k8s.io&authResource=volumeattachments&authVerb=create&readyStatusOnly=true | - |

### /k8s/rbac.authorization.k8s.io/roles

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=rbac.authorization.k8s.io&resource=roles / GET /k8s-api/a3kya26pqi9s/apis/rbac.authorization.k8s.io/v1/namespaces/argocd/roles/argocd-application-controller / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=rbac.authorization.k8s.io%2Fv1&kind=Role | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a3kya0gwqy9s/apis/rbac.authorization.k8s.io/v1/namespaces/argocd/roles/argocd-application-controller / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/argocd/events?fieldSelector=involvedObject.uid%3D8b85f78a-fa80-4ab4-91a3-<id> |

### /k8s/rbac.authorization.k8s.io/rolebindings

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=rbac.authorization.k8s.io&resource=rolebindings / GET /k8s-api/a3kya26pqi9s/apis/rbac.authorization.k8s.io/v1/namespaces/argocd/rolebindings/argocd-application-controller / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=rbac.authorization.k8s.io%2Fv1&kind=RoleBinding | GET /k8s-api/a3kya0gwqy9s/apis/rbac.authorization.k8s.io/v1/namespaces/argocd/rolebindings/argocd-application-controller / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/namespaces/argocd/events?fieldSelector=involvedObject.uid%3Dc4924c56-6c66-45ac-9c7d-<id> |

### /k8s/rbac.authorization.k8s.io/clusterroles

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 clusterroles 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 加载更多 |
| base:rows | - | 0 | 100 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 集群角色 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=rbac.authorization.k8s.io&authResource=clusterroles&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/apis/rbac.authorization.k8s.io/v1/clusterroles/admin / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3De4f2b3d7-2be0-4fda-b46f-<id> |

### /k8s/rbac.authorization.k8s.io/clusterrolebindings

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 clusterrolebindings 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 172 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 集群角色绑定 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=rbac.authorization.k8s.io&authResource=clusterrolebindings&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/rbac.authorization.k8s.io/v1/clusterrolebindings/argocd-application-controller / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3D73890465-4e3d-4d39-b742-<id> |

### /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 1 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=admissionregistration.k8s.io&resource=mutatingwebhookconfigurations / GET /k8s-api/a3kya26pqi9s/apis/admissionregistration.k8s.io/v1/mutatingwebhookconfigurations/cert-manager-webhook / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=admissionregistration.k8s.io%2Fv1&kind=MutatingWebhookConfiguration | GET /k8s-api/a3kya0gwqy9s/apis/admissionregistration.k8s.io/v1/mutatingwebhookconfigurations/cert-manager-webhook / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3D86ff7514-3bbc-46a0-bf58-<id> |

### /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 1 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=admissionregistration.k8s.io&resource=validatingwebhookconfigurations / GET /k8s-api/a3kya26pqi9s/apis/admissionregistration.k8s.io/v1/validatingwebhookconfigurations/cert-manager-webhook / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=admissionregistration.k8s.io%2Fv1&kind=ValidatingWebhookConfiguration | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a3kya0gwqy9s/apis/admissionregistration.k8s.io/v1/validatingwebhookconfigurations/cert-manager-webhook / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3Ddefa3315-2454-46ce-b510-<id> |

### /k8s/admissionregistration.k8s.io/validatingadmissionpolicies

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 1 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=admissionregistration.k8s.io&resource=validatingadmissionpolicies / GET /k8s-api/a3kya26pqi9s/apis/admissionregistration.k8s.io/v1/validatingadmissionpolicies/safe-upgrades.gateway.networking.k8s.io / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=admissionregistration.k8s.io%2Fv1&kind=ValidatingAdmissionPolicy | GET /k8s-api/a3kya0gwqy9s/apis/admissionregistration.k8s.io/v1/validatingadmissionpolicies/safe-upgrades.gateway.networking.k8s.io / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3De240935d-96fa-4d56-8cac-<id> |

### /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 1 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=admissionregistration.k8s.io&resource=validatingadmissionpolicybindings / GET /k8s-api/a3kya26pqi9s/apis/admissionregistration.k8s.io/v1/validatingadmissionpolicybindings/safe-upgrades.gateway.networking.k8s.io / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=admissionregistration.k8s.io%2Fv1&kind=ValidatingAdmissionPolicyBinding | GET /k8s-api/a3kya0gwqy9s/apis/admissionregistration.k8s.io/v1/validatingadmissionpolicybindings/safe-upgrades.gateway.networking.k8s.io / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3D482f7523-f490-4068-b810-<id> |

### /k8s/resource.k8s.io/resourceclaims

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | 名称 集群 名称空间 创建时间 操作 当前范围内没有 resourceclaims 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 使用当前集群（prod-home-local） 选择范围 / 当前范围内没有 resourceclaims 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 使用当前集群（prod-home-local） 选择范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 使用当前集群（prod-home-local） / 选择范围 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 资源声明 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=resource.k8s.io&resource=resourceclaims&namespaced=true&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=resource.k8s.io&resource=resourceclaims / GET /api/cluster.BRAND.cn/v4/cluster-cache?abnormalWorkloadFirst=false&apiGroup=resource.k8s.io&namespaced=true&pageNum=1&pageSize=20&orderBy=creationTime&sortOrder=asc&resource=resourceclaims / GET /k8s-api/a3kya0gwqy9s/apis/resource.k8s.io/v1/resourceclaims |

### /k8s/resource.k8s.io/resourceclaimtemplates

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | 名称 集群 名称空间 创建时间 操作 当前范围内没有 resourceclaimtemplates 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 使用当前集群（prod-home-local） 选择范围 / 当前范围内没有 resourceclaimtemplates 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 使用当前集群（prod-home-local） 选择范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 使用当前集群（prod-home-local） / 选择范围 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 资源声明模板 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | sort-first-header | GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=resource.k8s.io&resource=resourceclaimtemplates&namespaced=true&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=resource.k8s.io&resource=resourceclaimtemplates / GET /api/cluster.BRAND.cn/v4/cluster-cache?abnormalWorkloadFirst=false&apiGroup=resource.k8s.io&namespaced=true&pageNum=1&pageSize=20&orderBy=creationTime&sortOrder=asc&resource=resourceclaimtemplates / GET /k8s-api/a3kya0gwqy9s/apis/resource.k8s.io/v1/resourceclaimtemplates |

### /k8s/resource.k8s.io/resourceslices

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | 名称 集群 创建时间 操作 当前范围内没有 resourceslices 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 使用当前集群（prod-home-local） / 当前范围内没有 resourceslices 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 使用当前集群（prod-home-local） |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 使用当前集群（prod-home-local） |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 资源切片 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=resource.k8s.io&resource=resourceslices&namespaced=false&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=resource.k8s.io&resource=resourceslices / GET /api/cluster.BRAND.cn/v4/cluster-cache?abnormalWorkloadFirst=false&apiGroup=resource.k8s.io&namespaced=false&pageNum=1&pageSize=20&orderBy=creationTime&sortOrder=asc&resource=resourceslices / GET /k8s-api/a3kya0gwqy9s/apis/resource.k8s.io/v1/resourceslices |

### /k8s/resource.k8s.io/podschedulingreadiness

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:empty | - | 暂无数据 | 名称 集群 创建时间 操作 当前范围内没有 podschedulingreadiness 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 / 当前范围内没有 podschedulingreadiness 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 切换范围 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 / 切换范围 |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · Pod 调度就绪 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | sort-first-header | GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=resource.k8s.io&resource=podschedulingreadiness&namespaced=false&clusterIdNamespaces=a2os0vi1dzwg&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?apiGroup=resource.k8s.io&clusterId=a1epkbpw0buo&resource=podschedulingreadiness / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=resource.k8s.io&resource=podschedulingreadiness / GET /api/cluster.BRAND.cn/v4/cluster-cache?abnormalWorkloadFirst=false&apiGroup=resource.k8s.io&namespaced=false&pageNum=1&pageSize=20&orderBy=creationTime&sortOrder=asc&resource=podschedulingreadiness&clusterIdNamespaces=a1epkbpw0buo%2F%2A / GET /k8s-api/a1epkbpw0buo/apis/resource.k8s.io/v1/podschedulingreadiness |
| requests | pager-size | - | GET /api/cluster.BRAND.cn/v4/cluster-cache?apiGroup=&column1=Warning&namespaced=true&orderBy=creationTimestamp&pageSize=50&resource=events |

### /k8s/flowcontrol.apiserver.k8s.io/flowschemas

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 11 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=flowcontrol.apiserver.k8s.io&resource=flowschemas / GET /k8s-api/a3kya26pqi9s/apis/flowcontrol.apiserver.k8s.io/v1/flowschemas/catch-all / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=flowcontrol.apiserver.k8s.io%2Fv1&kind=FlowSchema | GET /k8s-api/a3kya0gwqy9s/apis/flowcontrol.apiserver.k8s.io/v1/flowschemas/catch-all / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3De07e3314-a6b9-4c72-ae01-<id> |

### /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 8 行 / 全部 / 名称 / 集群 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 创建时间 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/resource-name-to-kind?clusterId=a3kya26pqi9s&apiGroup=flowcontrol.apiserver.k8s.io&resource=prioritylevelconfigurations / GET /k8s-api/a3kya26pqi9s/apis/flowcontrol.apiserver.k8s.io/v1/prioritylevelconfigurations/catch-all / GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=flowcontrol.apiserver.k8s.io%2Fv1&kind=PriorityLevelConfiguration | GET /k8s-api/a3kya0gwqy9s/apis/flowcontrol.apiserver.k8s.io/v1/prioritylevelconfigurations/catch-all / GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s / GET /k8s-api/a3kya0gwqy9s/api/v1/events?fieldSelector=involvedObject.uid%3D88fa47c6-283d-4f42-ba65-<id> |

### /k8s/scheduling.k8s.io/priorityclasses

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 priorityclasses 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 2 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 优先级类 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=cluster&authApiGroup=scheduling.k8s.io&authResource=priorityclasses&authVerb=create&readyStatusOnly=true | - |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/scheduling.k8s.io/v1/priorityclasses/system-cluster-critical / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/events?fieldSelector=involvedObject.uid%3D83a201c2-1353-4daa-8520-<id> |

### /k8s/policy/poddisruptionbudgets

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 poddisruptionbudgets 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 13 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · Pod 中断预算 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /k8s-api/a1epkbpw0buo/apis/policy/v1/namespaces/alert-platform/poddisruptionbudgets/ap-dev-alert-platform-api / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/alert-platform/events?fieldSelector=involvedObject.uid%3D962a3441-f842-4991-b465-<id> |

### /k8s/coordination.k8s.io/leases

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 当前范围内没有 leases 当前集群 / 名称空间筛选条件下没有资源。可以切换范围，或先创建对象。 | - |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 0 | 36 |
| base:pager | - | 已加载 0 条 | - |
| entry-dialog-count | entry-buttons | 「导出 CSV」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「导出 CSV」 | 导出 CSV · 租约 |
| entry-dialog-fields | entry-buttons | 入口「导出 CSV」 | 当前筛选结果 / 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 入口「导出 CSV」 | 取消 / 导出 |
| requests | entry-buttons | GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster?authScopeType=namespace&readyStatusOnly=true | GET /k8s-api/a1epkbpw0buo/api/v1/namespaces |
| action-availability | row-action-first | 原版：无行内操作按钮 / 复刻可执行 | - |
| requests | row-action-first | - | GET /k8s-api/a1epkbpw0buo/apis/coordination.k8s.io/v1/namespaces/kube-node-lease/leases/rk3566-032 / GET /api/cluster.BRAND.cn/v4/cluster/a1epkbpw0buo / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/kube-node-lease/events?fieldSelector=involvedObject.uid%3Da963c3c1-8f6a-483d-9c8a-<id> / GET /k8s-api/a1epkbpw0buo/api/v1/namespaces/kube-node-lease/nodes/rk3566-032 |

### /k8s/apiextensions.k8s.io/customresourcedefinitions

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / API 组 / Kind / 作用范围 / 创建时间 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / API 组 / Kind / 作用范围 / 创建时间 | - |
| requests | row-action-first | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache/crd-printer-columns?apiGroup=hub.traefik.io&resource=accesscontrolpolicies / GET /api/cluster.BRAND.cn/v4/cluster-cache/cluster-namespace-tree?apiGroupName=hub.traefik.io&resource=accesscontrolpolicies&namespaced=false / GET /api/cluster.BRAND.cn/v4/cluster-cache/check-resource-available?clusterId=a3kya26pqi9s&apiGroup=hub.traefik.io&resource=accesscontrolpolicies | - |

### /helm/releases/list

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 查询 / 重置 / 安装 |
| base:empty | - | 暂无数据 | - |
| base:rows | - | 0 | 1 |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| requests | toolbar-first | - | GET /api/helm.BRAND.cn/v4/a3kya0gwqy9s/namespaces/alert-platform/releases |

### /helm/releases/install

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 复制 |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |

### /helm/marketplace/list

- ✅ 交互层无差异

### /helm/marketplace/repos

- ✅ 交互层无差异

### /helm/marketplace/view

- ✅ 交互层无差异

### /k8s/api/events

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:headers | - | 已缓存对象数 / 最近更新 | 已缓存对象 / 最近同步 |
| base:pageButtons | - | - | 收起筛选 / 展开分组 / 列设置 / 刷新 |
| base:rows | - | 21 | 41 |
| base:pager | - | 共 492 条 20条/页 1 2 3 4 5 6 <rel>往 页 | 共 487 条 20条/页 1 2 3 4 5 6 <rel>往 页 |
| entry-dialog-fields | entry-buttons | 已选 0 项 / 当前页 20 行 / 全部 / 名称 / 集群 / 名称空间 / 类型 / 关联对象 / 原因 / 次数 / 消息 / 创建时间 / 存活状态 | 全部（忽略筛选条件） |
| entry-dialog-buttons | entry-buttons | 确认 | 导出 |
| entry-columns | entry-buttons | 名称 / 集群 / 名称空间 / 类型 / 关联对象 / 原因 / 次数 / 消息 / 创建时间 / 存活状态 | - |
| dialog-count | row-action-first | 原版 1 个弹窗 / 复刻 0 个 | - |
| dialog:title | row-action-first | 查 / 看 /   / Y / A / M / L | - |
| dialog:fields | row-action-first | 隐藏 ManagedFields / 隐藏 Status | - |
| dialog:buttons | row-action-first | 取消 / 保存 | - |
| dialog:body | row-action-first | 隐藏 ManagedFields 隐藏 Status 跟随界面主题 编辑器主题 （浅色）base16-light 1 apiVersion: v1 2 count: 1 3 firstTimestamp: <ts> 4 involvedObject: 5 apiVersion: batch/v1 6 kind: Job 7 name: prometheus-alert-relay-29951746 8 namespace: fuxi-monitoring 9 resourceVersion: "65810222" 10 uid: 9e63cfe6-ea7b-474b-8f02-<id> 11 kind: Event 12 lastTimestamp: <ts> 13 message: Job completed 14 metadata: 15 creationTimestamp: <ts> 16 name: prometheus-alert-relay-29951746.<id> 17 namespace: fuxi-monitoring 18 resourceVersion: "65810226" 19 uid: db136230-2d34-4500-a976-<id> 20 reason: Completed 21 reportingComponent: job-controller 22 reportingInstance: "" 23 source: 24 component: job-controller 25 type: Normal 26 ​ | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster-cache/kind-to-resource-name?clusterId=a3kya26pqi9s&apiVersion=v1&kind=Event | - |
| action-availability | sort-first-header | 原版可执行 / 复刻：无可排序表头 | - |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=20&apiGroup=&resource=events&namespaced=true&aliveType=alive&orderBy=creationTime&sortOrder=desc&abnormalWorkloadFirst=false | - |
| action-availability | pager-size | 原版可执行 / 复刻：无分页条数选择器 | - |

### /profile/mfa/unbind

- ✅ 交互层无差异

### /home/index

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:pageButtons | - | prod-home-local 健康 CPU 8.2% 内存 | prod-home-local 健康 CPU 9.8% 内存 |

### /cluster/clusters

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 导入集群 |
| base:pageButtons | - | 按 集群名称 排序 / 按 集群版本 排序 / 按 导入状态 排序 / 按 集群状态 排序 / 按 创建时间 排序 | - |
| requests | row-action-first | GET /api/cluster.BRAND.cn/v4/cluster/a3kya26pqi9s | GET /api/cluster.BRAND.cn/v4/cluster/a3kya0gwqy9s |

### /cluster/modify-version

- ✅ 交互层无差异

### /cluster/import

- ✅ 交互层无差异

### /cluster/export

- ✅ 交互层无差异

### /k8s/resource-map

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:pageButtons | - | ConfigMap / fuxi-monitoring ku / Pod / BRAND kb-browser / ConfigMap / BRAND kube-root- / ConfigMap / enjoydream vrms-mi / ConfigMap / enjoydream vrms-co / ConfigMap / enjoydream kube-ro / ConfigMap / argus-rpi5 kube-ro / Secret / argus-rpi5 argus-secr / Service / default kubernetes / Pod / default node-debugger-rp / ConfigMap / default fuxi-argoc / ConfigMap / default kube-root- / Secret / default jumpserver-ex / Secret / default rbd-hub-crede / Service / zeus domain-manage / ConfigMap / zeus taiji-console / ConfigMap / zeus upstream-stub / ConfigMap / zeus kube-root-ca. / Secret / zeus zeus-deployer-to / PersistentVolumeClaim / argus / ConfigMap / argus kube-root-ca / Secret / argus argus-secret / ConfigMap / pigeonbox kube-roo / Secret / pigeonbox pigeonbox-s / Service / domain-manage fake-u / ConfigMap / domain-manage kube / ConfigMap / argocd argocd-rbac / ConfigMap / argocd argocd-noti / ConfigMap / argocd argocd-cm / ConfigMap / argocd kube-root-c / Secret / argocd gitea-repo-cre / Secret / argocd argocd-initial / Secret / argocd argocd-secret / Secret / argocd argocd-notific / ConfigMap / nfs-provisioner ku / Secret / nfs-provisioner sh.he / ConfigMap / cert-manager kube- / Secret / cert-manager sh.helm. / Secret / cert-manager cert-man / ConfigMap / imgload kube-root- / ConfigMap / kube-public kube-r / ConfigMap / kube-node-lease ku | 放大 / 缩小 / 锁定视角 |
| requests | entry-buttons | - | GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=pods / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=apps&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=deployments / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=apps&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=statefulsets / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=apps&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=daemonsets / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=apps&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=replicasets / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=persistentvolumeclaims / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=services / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=networking.k8s.io&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=ingresses / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=configmaps / GET /api/cluster.BRAND.cn/v4/cluster-cache?aliveType=alive&apiGroup=&clusterId=a3kya0gwqy9s&namespaced=true&orderBy=name%2Casc&pageNum=1&pageSize=200&resource=secrets / GET /api/cluster.BRAND.cn/v4/cluster-cache/direct?apiVersion=apps%2Fv1&clusterId=a3kya0gwqy9s&namespace=%2A&resource=replicasets |
| requests | toolbar-first | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-resources / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=200&apiGroup=apiextensions.k8s.io&resource=customresourcedefinitions&namespaced=false&clusterId=a3kya26pqi9s&aliveType=alive&orderBy=name%2Casc / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=200&apiGroup=jobset.x-k8s.io&resource=jobsets&namespaced=true&clusterId=a3kya26pqi9s&aliveType=alive&orderBy=name%2Casc / GET /api/cluster.BRAND.cn/v4/cluster-cache?pageNum=1&pageSize=200&apiGroup=gateway.networking.k8s.io&resource=gatewayclasses&namespaced=false&clusterId=a3kya26pqi9s&aliveType=alive&orderBy=name%2Casc | GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=&resource=pods / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=apps&resource=deployments / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=apps&resource=statefulsets / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=apps&resource=daemonsets / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=apps&resource=replicasets / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=batch&resource=jobs / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=batch&resource=cronjobs / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=jobset.x-k8s.io&resource=jobsets / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=&resource=persistentvolumeclaims / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=&resource=persistentvolumes / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=storage.k8s.io&resource=storageclasses / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-status?apiGroup=storage.k8s.io&resource=csidrivers |

### /audit/event

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 查询 / 重置 / 展开 |
| base:pager | - | 共 27 条 20条/页 1 <rel>往 页 | 共 30 条 20条/页 1 <rel>往 页 |
| action-availability | column-settings | 原版可执行 / 复刻：未找到列设置入口 | - |
| dialog-count | column-settings | 原版 1 个弹窗 / 复刻 0 个 | - |
| dialog:fields | column-settings | 原始内容 / YAML 格式 / JSON 格式 / 用户名 / 用户 ID / 客户端 IP / User Agent / 作用域 / 集群 / 名称空间 / 资源分组 / 资源类型 / ID/名称 / 请求编号 / 操作 / Http Method / 状态码 / 发起时间 / 耗时 | - |
| dialog:body | column-settings | 用户名 admin 用户 ID 00000000001 客户端 IP 172.29.0.1 User Agent Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/158.0.0.0 Safari/537.36 作用域 BRAND 集群 名称空间 资源分组 config.BRAND.cn 资源类型 backup ID/名称 请求编号 a3kz66ppsq2o 操作 列表 Http Method GET 状态码 200 发起时间 <ts> 耗时 1037ms /api/config.BRAND.cn/v4/backup?sections=roles%2Cgroups%2CgroupRoles%2CuserGroups%2CsystemConfigs%2Cusers%2Cclusters%2ChelmRepos%2Clicenses&includeMfa=false&includeClusterSecret=false&includeHelmPassword=false 1 <config-snapshot> 1 <config-snapshot> 关闭 | - |
| requests | column-settings | GET /api/audit.BRAND.cn/v4/audit-event/a3kz66t45r0g?requestTime=2026-12-13T02%3A28%3A02.451%2B08%3A00 | - |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| requests | toolbar-first | - | GET /api/audit.BRAND.cn/v4/audit-event?endTime=2026-12-13T15%3A59%3A59.999Z&startTime=2026-12-12T16%3A00%3A00.000Z&pageNum=1&pageSize=20 |
| requests | sort-first-header | GET /api/audit.BRAND.cn/v4/audit-event?pageNum=1&pageSize=20&startTime=2026-12-13T00%3A00%3A00.000%2B08%3A00&endTime=2026-12-13T23%3A59%3A59.999%2B08%3A00&sortBy=reqTime&sortOrder=desc | GET /api/audit.BRAND.cn/v4/audit-event?endTime=2026-12-13T15%3A59%3A59.999Z&sortBy=reqTime&sortOrder=desc&startTime=2026-12-12T16%3A00%3A00.000Z&pageNum=1&pageSize=20 |

### /audit/policy

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:pageButtons | - | - | 减少数值 / 增加数值 / 导入规则 / 导出规则 / 上移 / 下移 / 删除 / 添加 BRAND 接口审计规则 / 保存 |
| entry-extra | entry-buttons | 复刻侧多出「导入规则」入口 | 导入规则 |
| entry-extra | entry-buttons | 复刻侧多出「导出规则」入口 | 导出规则 |
| entry-extra | entry-buttons | 复刻侧多出「删除」入口 | 删除 |
| entry-extra | entry-buttons | 复刻侧多出「添加 KuBuddy 接口审计规则」入口 | 添加 KuBuddy 接口审计规则 |
| action-availability | column-settings | 原版：未找到列设置入口 / 复刻可执行 | - |
| columns | column-settings | - | 查看 / 列表 / 创建 / 修改 / 删除 |
| requests | column-settings | - | GET /api/cluster.BRAND.cn/v4/cluster-cache?apiGroup=&column1=Warning&namespaced=true&orderBy=creationTimestamp&pageSize=50&resource=events |

### /auth/users

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增用户 / 批量删除用户 |
| base:pageButtons | - | 按 用户名 排序 / 按 姓名 排序 / 按 邮箱 排序 / 按 用户状态 排序 / 按 创建时间 排序 | - |
| dialog:body | row-action-first | 编号 用户名 姓名 邮箱 失效日期 用户状态 启用 最近登录时间 <ts> 密码尝试时间 <ts> 尝试次数 0 最近登录时间 <ts> 创建时间 <ts> 更新时间 <ts> | 编号 用户名 姓名 邮箱 失效日期 用户状态 最近登录时间 <ts> 密码尝试时间 <ts> 尝试次数 0 最近登录时间 <ts> 创建时间 <ts> 更新时间 <ts> |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/users/00000000001?source=dao |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| dialog-count | toolbar-first | 原版 0 个弹窗 / 复刻 1 个 | - |
| dialog:title | toolbar-first | - | 新 / 增 / 用 / 户 |
| dialog:fields | toolbar-first | - | 编号 / 用户名 / 姓名 / 邮箱 / 失效日期 |
| dialog:buttons | toolbar-first | - | 取消 / 确认 |
| dialog:body | toolbar-first | - | 编号 用户名 姓名 邮箱 失效日期 |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token / GET /api/auth.BRAND.cn/v4/users?pageNum=1&pageSize=20&source=dao&sortBy=username&sortOrder=desc | - |

### /auth/groups

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增用户组 / 批量删除用户组 |
| base:pageButtons | - | 按 名称 排序 / 按 描述 排序 / 按 状态 排序 / 按 创建时间 排序 / 按 更新时间 排序 | - |
| dialog:body | row-action-first | ID 名称 描述 状态 启用 创建时间 <ts> 更新时间 <ts> | ID 名称 描述 状态 创建时间 <ts> 更新时间 <ts> |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/group/00000000001 |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| dialog-count | toolbar-first | 原版 0 个弹窗 / 复刻 1 个 | - |
| dialog:title | toolbar-first | - | 新 / 增 / 用 / 户 / 组 |
| dialog:fields | toolbar-first | - | ID / 名称 / 描述 |
| dialog:buttons | toolbar-first | - | 取消 / 确认 |
| dialog:body | toolbar-first | - | ID 名称 描述 |
| requests | sort-first-header | GET /api/auth.BRAND.cn/v4/group?pageNum=1&pageSize=20&sortBy=name&sortOrder=desc | - |

### /auth/roles

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:toolbar | - | - | 新增角色 / 批量删除角色 |
| base:pageButtons | - | 按 名称 排序 / 按 描述 排序 / 按 作用域类型 排序 / 按 创建时间 排序 | - |
| requests | row-action-first | - | GET /api/auth.BRAND.cn/v4/role/00000000002 |
| action-availability | toolbar-first | 原版：无工具条按钮 / 复刻可执行 | - |
| dialog-count | toolbar-first | 原版 0 个弹窗 / 复刻 1 个 | - |
| dialog:title | toolbar-first | - | 新 / 增 / 角 / 色 |
| dialog:fields | toolbar-first | - | ID / 名称 / 描述 / 作用域类型 |
| dialog:buttons | toolbar-first | - | 取消 / 确认 |
| dialog:body | toolbar-first | - | ID 名称 描述 作用域类型 BRAND |
| requests | sort-first-header | GET /api/auth.BRAND.cn/v4/role?pageNum=1&pageSize=20&sortBy=name&sortOrder=desc | - |

### /config/systemconfigs

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| entry-dialog-title | entry-buttons | 温馨提示 | 重新生成 JWT Token 参数 |
| requests | entry-buttons | GET /api/anonymous.BRAND.cn/v4/branding / GET /api/login.BRAND.cn/v4/login-menu / GET /api/login.BRAND.cn/v4/login-get-profile / GET /api/cluster.BRAND.cn/v4/cluster-cache/select-cluster / GET /api/cluster.BRAND.cn/v4/cluster-cache/cache-resources / GET /api/login.BRAND.cn/v4/login-todo-list / GET /api/config.BRAND.cn/v4/system-config / GET /api/config.BRAND.cn/v4/system-config/00000000100 | - |

### /config/license

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| entry-dialog-fields | entry-buttons | 入口「导入离线授权文件」 | 授权内容 / 签名数据 |
| entry-dialog-buttons | entry-buttons | 保存 | 导入 |
| entry-dialog-buttons | entry-buttons | 取消 | 确定 |
| requests | sort-first-header | POST /api/login.BRAND.cn/v4/login-refresh-token | - |

### /config/health

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| toast | row-action-first | BRAND 首页 首页 Agent 变更审批 Agent 变更审批 集群管理 集群管理 工作负载 工作负载 服务与网络 服务与网络 配置与存储 配置与存储 集群 RBAC 集群 RBAC 定制资源 定制资源 应用管理 应用管理 运维与可观测 运维与可观测 系统管理 系统管理 用户与权限 用户与权限 设置 设置 系统设置 系统设置 授权文件 授权文件 平台健康诊断 平台健康诊断 配置备份 配置备份 系 平台健康诊断 自动刷新 综合评分 100 综合评分 可用性 100 同步 100 代理 100 安全 100 评分口径：严重 −40 / 警告 −10 / 提示 −2（单维度下限 0）；平台指标不可用每个维度 −15。未登记的问题类型不计分，仅在下方明细展示。 问题检测 共 0 项问题 未发现已知问题 所有检测项均正常。若后续出现异常，这里会直接给出成因与修复动作。 平台自身 后端版本 v4.3.7.2 已运行 1d 16h 缓存提供者 caffeine 调度 leader 是（本实例执行调度任务） JVM 堆内存（已用 / 上限） 247.7 MiB / 2.0 GiB 线程数 / 处理器数 132 / 10 数据库 com.mysql.cj.jdbc.Driver 连接池（活跃 / 空闲 / 上限 / 等待） 0 / 12 / 40 / 0 SSE 连接（订阅） 1 / 1 WebSocket 连接 0 审计写入（累计 / 近 <rel>） 33 / 0 快照时间 <ts> 反向代理 终端与日志依赖 WebSocket，反向代理配置错误是最常见的故障源 未探测 尚未探测，点击「开始探测」用当前浏览器链路检测反向代理配置。 开始探测 Host（后端所见） 127.0.0.1:19082 客户端 IP 172.29.0.1 X-Forwarded-Proto - X-Forwarded-Host - X-Forwarded-For - 后端所见协议 http 浏览器协议 http 处于反向代理之后 否 升级头丢失（观测次数） 0 握手被拒（观测次数） 0 最近发生时间 - 样本请求路径 - 说明：探测反映的是「当前浏览器 → 当前反向代理 → BRAND」这一条链路；多入口 / 多代理部署时需分别验证。观测次数为后端本实例的计数，多副本部署下每个实例各算各的。 请求长度预算 多选名称空间时，请求行过长会让列表请求发不出去 未检测 尚未检测。点「检测请求长度」用当前浏览器链路实测一次。 检测请求长度 服务端上限（BRAND） 32.0 KiB 链路实测上限 - 可承载名称空间数 - 最近检测时间 - 探测是否带凭据 否 探测入口 - 说明：探测反映的是「当前浏览器 → 当前反向代理 → BRAND」这一条链路能接受的最长请求行，结果只保留最近一次；多入口 / 多代理部署时需分别验证。探测会短暂产生几条超长请求，属正常现象。 容器文件传输自检 用户反馈「上传文件不能用」时先跑一次：判断是镜像缺 dd、目录不可写，还是集群 exec 通道不稳定 自检会向目标目录写入一个临时探测文件并删除，不读取业务文件；结论里会给出「一次 exec 会话能写入多少字节」，用于区分镜像 / 权限 / 集群问题。 集群 选择集群 命名空间 选择命名空间 容器组 选择容器组 容器 留空取默认容器 目标目录 探测大小 256 KB 开始自检 集群 集群名称 K8s 版本 缓存健康 导入状态 同步异常 缓存对象 最近全量同步 apiserver 操作 prod-home-local a3kya26pqi9s v1.37.2+k3s1 正常 ok 导入成功 0 1409 几秒前 10.10.10.22:6443 重启全量同步 检测连通性 缓存资源 资源类型 同步方式 轮询间隔 prod-home-local pods 监听 - 成功 处理中 122 namespaces 轮询 5 min 成功 - 19 nodes 轮询 5 min 成功 - 7 events 监听 - 成功 处理中 497 apps/deployments 监听 - 成功 处理中 68 apps/daemonsets 监听 - 成功 处理中 1 apps/statefulsets 监听 - 成功 处理中 4 apiextensions.k8s.io/customresourcedefinitions 轮询 5 min 成功 - 66 services 监听 - 成功 处理中 77 endpoints 监听 - 成功 处理中 77 discovery.k8s.io/endpointslices 监听 - 成功 处理中 77 configmaps 轮询 5 min 成功 - 88 secrets 轮询 5 min 成功 - 65 persistentvolumeclaims 轮询 5 min 成功 - 32 networking.k8s.io/ingresses 轮询 5 min 成功 - 2 networking.k8s.io/networkpolicies 轮询 5 min 成功 - 19 autoscaling/horizontalpodautoscalers 轮询 5 min 成功 - 3 batch/jobs 轮询 5 min 成功 - 22 batch/cronjobs 轮询 5 min 成功 - 6 rbac.authorization.k8s.io/roles 轮询 5 min 成功 - 22 rbac.authorization.k8s.io/rolebindings 轮询 5 min 成功 - 24 serviceaccounts 轮询 5 min 成功 - 81 admissionregistration.k8s.io/mutatingwebhookconfigurations 轮询 300 min 成功 - 1 admissionregistration.k8s.io/validatingwebhookconfigurations 轮询 300 min 成功 - 1 admissionregistration.k8s.io/validatingadmissionpolicies 轮询 300 min 成功 - 1 admissionregistration.k8s.io/validatingadmissionpolicybindings 轮询 300 min 成功 - 1 flowcontrol.apiserver.k8s.io/flowschemas 轮询 300 min 成功 - 11 flowcontrol.apiserver.k8s.io/prioritylevelconfigurations 轮询 300 min 成功 - 8 node.k8s.io/runtimeclasses 轮询 300 min 成功 - 10 resource.k8s.io/resourceclaims 监听 - 成功 处理中 0 resource.k8s.io/resourceclaimtemplates 监听 - 成功 处理中 0 resource.k8s.io/resourceslices 监听 - 成功 处理中 0 resource.k8s.io/podschedulingreadiness 监听 - - 常见问题 以下问题在团队自用场景下最常出现，处理方式均已内置到本页的「一键修复」中。 左侧「定制资源」下没有新装的 CRD 改了角色权限，用户侧没变化 列表页数据很久没变 整个平台响应变慢 Pod 终端打不开、日志看不到 成因 终端与日志依赖 WebSocket。多数情况下是反向代理没有放行 WebSocket 升级头，或没有把 /k8s-ws 路径路由到后端。 处理 在「反向代理」区块点「开始探测」确认是哪一环断了，再按官方文档修正代理配置。 https://BRAND.cn 重启全量同步 将对集群 prod-home-local（a3kya26pqi9s）重试异常的同步任务：只有失败 / 受限 / 卡死的资源会被重新同步，健康的资源及其缓存不受影响，列表数据不会整体抖动。若当前没有需要重试的任务，会直接提示「无需重试」。确认继续？ 取消 确认重启 / 重启全量同步 将对集群 prod-home-local（a3kya26pqi9s）重试异常的同步任务：只有失败 / 受限 / 卡死的资源会被重新同步，健康的资源及其缓存不受影响，列表数据不会整体抖动。若当前没有需要重试的任务，会直接提示「无需重试」。确认继续？ 取消 确认重启 / 将对集群 prod-home-local（a3kya26pqi9s）重试异常的同步任务：只有失败 / 受限 / 卡死的资源会被重新同步，健康的资源及其缓存不受影响，列表数据不会整体抖动。若当前没有需要重试的任务，会直接提示「无需重试」。确认继续？ | BRAND 首页 Agent 变更审批 集群管理 工作负载 服务与网络 配置与存储 定制资源 应用管理 运维与可观测 系统管理 用户与权限 设置 系统设置 授权文件 平台健康诊断 配置备份 集群 RBAC prod-home-local 平台健康诊断 搜索 ⌘ K 11 平台健康诊断 综合评分 100 综合评分 可用性 100 同步 100 代理 100 安全 100 评分口径：严重 −40 / 警告 −10 / 提示 −2（单维度下限 0）；平台指标不可用每个维度 −15。未登记的问题类型不计分，仅在下方明细展示。 问题检测 共 0 项问题 未发现已知问题 所有检测项均正常。若后续出现异常，这里会直接给出成因与修复动作。 平台自身 后端版本 v0.3.1 已运行 1h 33m 缓存提供者 caffeine 调度 leader 是（本实例执行调度任务） JVM 堆内存（已用 / 上限） 11.5 MiB / 145.8 MiB 线程数 / 处理器数 45 / 10 数据库 com.mysql.cj.jdbc.Driver 连接池（活跃 / 空闲 / 上限 / 等待） 0 / 9 / 50 / 0 SSE 连接（订阅） 0 / 0 WebSocket 连接 0 审计写入（累计 / 近 <rel>） 30 / 0 快照时间 <ts> 反向代理 终端与日志依赖 WebSocket，反向代理配置错误是最常见的故障源 未探测 尚未探测，点击「开始探测」用当前浏览器链路检测反向代理配置。 开始探测 Host（后端所见） 127.0.0.1:19091 客户端 IP 127.0.0.1 X-Forwarded-Proto - X-Forwarded-Host - X-Forwarded-For - 后端所见协议 http 浏览器协议 http 处于反向代理之后 否 升级头丢失（观测次数） 0 握手被拒（观测次数） 0 最近发生时间 - 样本请求路径 - 说明：探测反映的是「当前浏览器 → 当前反向代理 → BRAND」这一条链路；多入口 / 多代理部署时需分别验证。观测次数为后端本实例的计数，多副本部署下每个实例各算各的。 请求长度预算 多选名称空间时，请求行过长会让列表请求发不出去 未检测 尚未检测。点「检测请求长度」用当前浏览器链路实测一次。 检测请求长度 服务端上限（BRAND） 32.0 KiB 链路实测上限 - 可承载名称空间数 - 最近检测时间 - 探测是否带凭据 否 探测入口 - 说明：探测反映的是「当前浏览器 → 当前反向代理 → BRAND」这一条链路能接受的最长请求行，结果只保留最近一次；多入口 / 多代理部署时需分别验证。探测会短暂产生几条超长请求，属正常现象。 容器文件传输自检 用户反馈「上传文件不能用」时先跑一次：判断是镜像缺 dd、目录不可写，还是集群 exec 通道不稳定 自检会向目标目录写入一个临时探测文件并删除，不读取业务文件；结论里会给出「一次 exec 会话能写入多少字节」，用于区分镜像 / 权限 / 集群问题。 集群 选择集群 命名空间 选择命名空间 容器组 选择容器组 容器 留空取默认容器 目标目录 探测大小 256 KB 开始自检 集群 集群名称 K8s 版本 缓存健康 导入状态 同步异常 缓存对象 最近全量同步 apiserver 操作 prod-home-local a3kya0gwqy9s v1.37.2+k3s1 正常 ok 导入成功 0 1401 <rel>前 10.10.10.22:6443 重启全量同步 检测连通性 缓存资源 资源类型 同步方式 轮询间隔 prod-home-local pods 监听 - 成功 处理中 121 namespaces 轮询 5 min 成功 - 19 nodes 轮询 5 min 成功 - 7 events 监听 - 成功 处理中 489 apps/deployments 监听 - 成功 处理中 68 apps/daemonsets 监听 - 成功 处理中 1 apps/statefulsets 监听 - 成功 处理中 4 apiextensions.k8s.io/customresourcedefinitions 轮询 5 min 成功 - 66 services 监听 - 成功 处理中 77 endpoints 监听 - 成功 处理中 77 discovery.k8s.io/endpointslices 监听 - 成功 处理中 77 configmaps 轮询 5 min 成功 - 88 secrets 轮询 5 min 成功 - 65 persistentvolumeclaims 轮询 5 min 成功 - 32 networking.k8s.io/ingresses 轮询 5 min 成功 - 2 networking.k8s.io/networkpolicies 轮询 5 min 成功 - 19 autoscaling/horizontalpodautoscalers 轮询 5 min 成功 - 3 batch/jobs 轮询 5 min 成功 - 20 batch/cronjobs 轮询 5 min 成功 - 6 rbac.authorization.k8s.io/roles 轮询 5 min 成功 - 22 rbac.authorization.k8s.io/rolebindings 轮询 5 min 成功 - 24 serviceaccounts 轮询 5 min 成功 - 81 admissionregistration.k8s.io/mutatingwebhookconfigurations 轮询 300 min 成功 - 1 admissionregistration.k8s.io/validatingwebhookconfigurations 轮询 300 min 成功 - 1 admissionregistration.k8s.io/validatingadmissionpolicies 轮询 300 min 成功 - 1 admissionregistration.k8s.io/validatingadmissionpolicybindings 轮询 300 min 成功 - 1 flowcontrol.apiserver.k8s.io/flowschemas 轮询 300 min 成功 - 11 flowcontrol.apiserver.k8s.io/prioritylevelconfigurations 轮询 300 min 成功 - 8 node.k8s.io/runtimeclasses 轮询 300 min 成功 - 10 resource.k8s.io/resourceclaims 监听 - 成功 处理中 0 resource.k8s.io/resourceclaimtemplates 监听 - 成功 处理中 0 resource.k8s.io/resourceslices 监听 - 成功 处理中 0 resource.k8s.io/podschedulingreadiness 监听 - - 常见问题 以下问题在团队自用场景下最常出现，处理方式均已内置到本页的「一键修复」中。 左侧「定制资源」下没有新装的 CRD 改了角色权限，用户侧没变化 列表页数据很久没变 整个平台响应变慢 Pod 终端打不开、日志看不到 成因 终端与日志依赖 WebSocket。多数情况下是反向代理没有放行 WebSocket 升级头，或没有把 /k8s-ws 路径路由到后端。 处理 在「反向代理」区块点「开始探测」确认是哪一环断了，再按官方文档修正代理配置。 重启全量同步 将对集群 （未知）重试异常的同步任务：只有失败 / 受限 / 卡死的资源会被重新同步，健康的资源及其缓存不受影响，列表数据不会整体抖动。若当前没有需要重试的任务，会直接提示「无需重试」。确认继续？ 取消 确认重启 / 重启全量同步 将对集群 （未知）重试异常的同步任务：只有失败 / 受限 / 卡死的资源会被重新同步，健康的资源及其缓存不受影响，列表数据不会整体抖动。若当前没有需要重试的任务，会直接提示「无需重试」。确认继续？ 取消 确认重启 / 将对集群 （未知）重试异常的同步任务：只有失败 / 受限 / 卡死的资源会被重新同步，健康的资源及其缓存不受影响，列表数据不会整体抖动。若当前没有需要重试的任务，会直接提示「无需重试」。确认继续？ / 取消 确认重启 |

### /config/backup

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:empty | - | 尚无预检结果 选择快照文件后点击「差异预检」，这里会列出逐条差异。 / 尚无预检结果 / 选择快照文件后点击「差异预检」，这里会列出逐条差异。 | - |
| requests | entry-buttons | GET /api/config.BRAND.cn/v4/backup?sections=roles%2Cgroups%2CgroupRoles%2CuserGroups%2CsystemConfigs%2Cusers%2Cclusters%2ChelmRepos%2Clicenses&includeMfa=false&includeClusterSecret=false&includeHelmPassword=false | GET /api/config.BRAND.cn/v4/backup?sections=roles%2Cgroups%2CgroupRoles%2CuserGroups%2CsystemConfigs%2Cusers%2Cclusters%2ChelmRepos%2Clicenses%2CuserKeySecrets&includeMfa=false&includeClusterSecret=false&includeHelmPassword=false |

### /profile/mfa

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| entry-dialog-count | entry-buttons | 「编辑」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「编辑」 | 编辑基本信息 |
| entry-dialog-fields | entry-buttons | 入口「编辑」 | 姓名 / Email |
| entry-dialog-buttons | entry-buttons | 入口「编辑」 | 取消 / 保存 |

### /

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:pageButtons | - | prod-home-local 健康 CPU 7.9% 内存 | prod-home-local 健康 CPU 9.2% 内存 |
| base:rows | - | 36 | 34 |

### /agent-change-plans

- ✅ 交互层无差异

### /profile

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| entry-dialog-count | entry-buttons | 「编辑」原版 0 个弹窗 / 复刻 1 个 | - |
| entry-dialog-title | entry-buttons | 入口「编辑」 | 编辑基本信息 |
| entry-dialog-fields | entry-buttons | 入口「编辑」 | 姓名 / Email |
| entry-dialog-buttons | entry-buttons | 入口「编辑」 | 取消 / 保存 |

### /layout

| 类别 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| base:pageButtons | - | prod-home-local 健康 CPU 9.2% 内存 | prod-home-local 健康 CPU 9.9% 内存 |
| base:rows | - | 38 | 34 |

### /403

- ✅ 交互层无差异

### /500

- ✅ 交互层无差异

## 交互覆盖矩阵（orig / mine）

| 页面 | 动作 | 原版 | 复刻 |
|---|---|---|---|
| /kuboard/settings/support | entry-buttons | ok | ok |
| /kuboard/settings/support | filter-expand | skip | skip |
| /kuboard/settings/support | column-settings | skip | skip |
| /kuboard/settings/support | row-action-first | skip | skip |
| /kuboard/settings/support | toolbar-first | skip | skip |
| /kuboard/settings/support | sort-first-header | skip | ok |
| /kuboard/settings/support | pager-size | skip | ok |
| /cluster/clusters/create | entry-buttons | ok | ok |
| /cluster/clusters/create | filter-expand | skip | skip |
| /cluster/clusters/create | column-settings | skip | skip |
| /cluster/clusters/create | row-action-first | skip | skip |
| /cluster/clusters/create | toolbar-first | skip | skip |
| /cluster/clusters/create | sort-first-header | skip | skip |
| /cluster/clusters/create | pager-size | skip | skip |
| /k8s/api/nodes | entry-buttons | ok | ok |
| /k8s/api/nodes | filter-expand | skip | skip |
| /k8s/api/nodes | column-settings | skip | skip |
| /k8s/api/nodes | row-action-first | ok | ok |
| /k8s/api/nodes | toolbar-first | ok | skip |
| /k8s/api/nodes | sort-first-header | ok | skip |
| /k8s/api/nodes | pager-size | skip | skip |
| /k8s/node.k8s.io/runtimeclasses | entry-buttons | ok | ok |
| /k8s/node.k8s.io/runtimeclasses | filter-expand | skip | skip |
| /k8s/node.k8s.io/runtimeclasses | column-settings | skip | skip |
| /k8s/node.k8s.io/runtimeclasses | row-action-first | ok | ok |
| /k8s/node.k8s.io/runtimeclasses | toolbar-first | skip | skip |
| /k8s/node.k8s.io/runtimeclasses | sort-first-header | skip | skip |
| /k8s/node.k8s.io/runtimeclasses | pager-size | skip | skip |
| /k8s/api/namespaces | entry-buttons | ok | ok |
| /k8s/api/namespaces | filter-expand | skip | skip |
| /k8s/api/namespaces | column-settings | skip | skip |
| /k8s/api/namespaces | row-action-first | skip | ok |
| /k8s/api/namespaces | toolbar-first | skip | skip |
| /k8s/api/namespaces | sort-first-header | ok | skip |
| /k8s/api/namespaces | pager-size | skip | skip |
| /k8s/api/limitranges | entry-buttons | ok | ok |
| /k8s/api/limitranges | filter-expand | skip | skip |
| /k8s/api/limitranges | column-settings | skip | skip |
| /k8s/api/limitranges | row-action-first | skip | ok |
| /k8s/api/limitranges | toolbar-first | skip | skip |
| /k8s/api/limitranges | sort-first-header | skip | skip |
| /k8s/api/limitranges | pager-size | skip | skip |
| /k8s/api/resourcequotas | entry-buttons | ok | ok |
| /k8s/api/resourcequotas | filter-expand | skip | skip |
| /k8s/api/resourcequotas | column-settings | skip | skip |
| /k8s/api/resourcequotas | row-action-first | skip | ok |
| /k8s/api/resourcequotas | toolbar-first | skip | skip |
| /k8s/api/resourcequotas | sort-first-header | skip | skip |
| /k8s/api/resourcequotas | pager-size | skip | skip |
| /k8s/api/serviceaccounts | entry-buttons | ok | ok |
| /k8s/api/serviceaccounts | filter-expand | skip | skip |
| /k8s/api/serviceaccounts | column-settings | skip | skip |
| /k8s/api/serviceaccounts | row-action-first | ok | ok |
| /k8s/api/serviceaccounts | toolbar-first | skip | skip |
| /k8s/api/serviceaccounts | sort-first-header | skip | skip |
| /k8s/api/serviceaccounts | pager-size | skip | skip |
| /k8s/apps/deployments | entry-buttons | ok | ok |
| /k8s/apps/deployments | filter-expand | skip | skip |
| /k8s/apps/deployments | column-settings | skip | skip |
| /k8s/apps/deployments | row-action-first | ok | ok |
| /k8s/apps/deployments | toolbar-first | skip | skip |
| /k8s/apps/deployments | sort-first-header | skip | skip |
| /k8s/apps/deployments | pager-size | skip | skip |
| /k8s/apps/statefulsets | entry-buttons | ok | ok |
| /k8s/apps/statefulsets | filter-expand | skip | skip |
| /k8s/apps/statefulsets | column-settings | skip | skip |
| /k8s/apps/statefulsets | row-action-first | ok | ok |
| /k8s/apps/statefulsets | toolbar-first | skip | skip |
| /k8s/apps/statefulsets | sort-first-header | skip | skip |
| /k8s/apps/statefulsets | pager-size | skip | skip |
| /k8s/autoscaling/horizontalpodautoscalers | entry-buttons | ok | ok |
| /k8s/autoscaling/horizontalpodautoscalers | filter-expand | skip | skip |
| /k8s/autoscaling/horizontalpodautoscalers | column-settings | skip | skip |
| /k8s/autoscaling/horizontalpodautoscalers | row-action-first | ok | ok |
| /k8s/autoscaling/horizontalpodautoscalers | toolbar-first | skip | skip |
| /k8s/autoscaling/horizontalpodautoscalers | sort-first-header | skip | skip |
| /k8s/autoscaling/horizontalpodautoscalers | pager-size | skip | skip |
| /k8s/apps/daemonsets | entry-buttons | ok | ok |
| /k8s/apps/daemonsets | filter-expand | skip | skip |
| /k8s/apps/daemonsets | column-settings | skip | skip |
| /k8s/apps/daemonsets | row-action-first | ok | ok |
| /k8s/apps/daemonsets | toolbar-first | skip | skip |
| /k8s/apps/daemonsets | sort-first-header | skip | skip |
| /k8s/apps/daemonsets | pager-size | skip | skip |
| /k8s/batch/jobs | entry-buttons | ok | ok |
| /k8s/batch/jobs | filter-expand | skip | skip |
| /k8s/batch/jobs | column-settings | skip | skip |
| /k8s/batch/jobs | row-action-first | skip | ok |
| /k8s/batch/jobs | toolbar-first | skip | skip |
| /k8s/batch/jobs | sort-first-header | ok | skip |
| /k8s/batch/jobs | pager-size | ok | skip |
| /k8s/batch/cronjobs | entry-buttons | ok | ok |
| /k8s/batch/cronjobs | filter-expand | skip | skip |
| /k8s/batch/cronjobs | column-settings | skip | skip |
| /k8s/batch/cronjobs | row-action-first | skip | ok |
| /k8s/batch/cronjobs | toolbar-first | skip | skip |
| /k8s/batch/cronjobs | sort-first-header | ok | skip |
| /k8s/batch/cronjobs | pager-size | ok | skip |
| /k8s/api/pods | entry-buttons | ok | ok |
| /k8s/api/pods | filter-expand | skip | skip |
| /k8s/api/pods | column-settings | skip | skip |
| /k8s/api/pods | row-action-first | skip | ok |
| /k8s/api/pods | toolbar-first | skip | skip |
| /k8s/api/pods | sort-first-header | ok | skip |
| /k8s/api/pods | pager-size | ok | skip |
| /k8s/api/services | entry-buttons | ok | ok |
| /k8s/api/services | filter-expand | skip | skip |
| /k8s/api/services | column-settings | skip | skip |
| /k8s/api/services | row-action-first | skip | ok |
| /k8s/api/services | toolbar-first | skip | skip |
| /k8s/api/services | sort-first-header | ok | skip |
| /k8s/api/services | pager-size | ok | skip |
| /k8s/networking.k8s.io/ingresses | entry-buttons | ok | ok |
| /k8s/networking.k8s.io/ingresses | filter-expand | skip | skip |
| /k8s/networking.k8s.io/ingresses | column-settings | skip | skip |
| /k8s/networking.k8s.io/ingresses | row-action-first | skip | ok |
| /k8s/networking.k8s.io/ingresses | toolbar-first | skip | skip |
| /k8s/networking.k8s.io/ingresses | sort-first-header | ok | skip |
| /k8s/networking.k8s.io/ingresses | pager-size | ok | skip |
| /k8s/networking.k8s.io/ingressclasses | entry-buttons | ok | ok |
| /k8s/networking.k8s.io/ingressclasses | filter-expand | skip | skip |
| /k8s/networking.k8s.io/ingressclasses | column-settings | skip | skip |
| /k8s/networking.k8s.io/ingressclasses | row-action-first | skip | ok |
| /k8s/networking.k8s.io/ingressclasses | toolbar-first | skip | skip |
| /k8s/networking.k8s.io/ingressclasses | sort-first-header | skip | skip |
| /k8s/networking.k8s.io/ingressclasses | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/gatewayclasses | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/gatewayclasses | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/gatewayclasses | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/gatewayclasses | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/gatewayclasses | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/gatewayclasses | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/gatewayclasses | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/gateways | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/gateways | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/gateways | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/gateways | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/gateways | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/gateways | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/gateways | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/httproutes | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/httproutes | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/httproutes | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/httproutes | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/httproutes | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/httproutes | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/httproutes | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/tlsroutes | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/tlsroutes | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/tlsroutes | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/tlsroutes | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/tlsroutes | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/tlsroutes | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/tlsroutes | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/tcproutes | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/tcproutes | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/tcproutes | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/tcproutes | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/tcproutes | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/tcproutes | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/tcproutes | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/udproutes | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/udproutes | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/udproutes | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/udproutes | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/udproutes | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/udproutes | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/udproutes | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/grpcroutes | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/grpcroutes | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/grpcroutes | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/grpcroutes | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/grpcroutes | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/grpcroutes | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/grpcroutes | pager-size | skip | skip |
| /k8s/gateway.networking.k8s.io/referencegrants | entry-buttons | ok | ok |
| /k8s/gateway.networking.k8s.io/referencegrants | filter-expand | skip | skip |
| /k8s/gateway.networking.k8s.io/referencegrants | column-settings | skip | skip |
| /k8s/gateway.networking.k8s.io/referencegrants | row-action-first | skip | skip |
| /k8s/gateway.networking.k8s.io/referencegrants | toolbar-first | skip | skip |
| /k8s/gateway.networking.k8s.io/referencegrants | sort-first-header | skip | skip |
| /k8s/gateway.networking.k8s.io/referencegrants | pager-size | skip | skip |
| /k8s/networking.k8s.io/networkpolicies | entry-buttons | ok | ok |
| /k8s/networking.k8s.io/networkpolicies | filter-expand | skip | skip |
| /k8s/networking.k8s.io/networkpolicies | column-settings | skip | skip |
| /k8s/networking.k8s.io/networkpolicies | row-action-first | skip | ok |
| /k8s/networking.k8s.io/networkpolicies | toolbar-first | skip | skip |
| /k8s/networking.k8s.io/networkpolicies | sort-first-header | ok | skip |
| /k8s/networking.k8s.io/networkpolicies | pager-size | ok | skip |
| /k8s/discovery.k8s.io/endpointslices | entry-buttons | ok | ok |
| /k8s/discovery.k8s.io/endpointslices | filter-expand | skip | skip |
| /k8s/discovery.k8s.io/endpointslices | column-settings | skip | skip |
| /k8s/discovery.k8s.io/endpointslices | row-action-first | skip | ok |
| /k8s/discovery.k8s.io/endpointslices | toolbar-first | skip | skip |
| /k8s/discovery.k8s.io/endpointslices | sort-first-header | skip | skip |
| /k8s/discovery.k8s.io/endpointslices | pager-size | skip | skip |
| /k8s/api/configmaps | entry-buttons | ok | ok |
| /k8s/api/configmaps | filter-expand | skip | skip |
| /k8s/api/configmaps | column-settings | skip | skip |
| /k8s/api/configmaps | row-action-first | ok | ok |
| /k8s/api/configmaps | toolbar-first | skip | skip |
| /k8s/api/configmaps | sort-first-header | skip | skip |
| /k8s/api/configmaps | pager-size | skip | skip |
| /k8s/api/secrets | entry-buttons | ok | ok |
| /k8s/api/secrets | filter-expand | skip | skip |
| /k8s/api/secrets | column-settings | skip | skip |
| /k8s/api/secrets | row-action-first | ok | ok |
| /k8s/api/secrets | toolbar-first | skip | skip |
| /k8s/api/secrets | sort-first-header | skip | skip |
| /k8s/api/secrets | pager-size | skip | skip |
| /k8s/storage.k8s.io/storageclasses | entry-buttons | ok | ok |
| /k8s/storage.k8s.io/storageclasses | filter-expand | skip | skip |
| /k8s/storage.k8s.io/storageclasses | column-settings | skip | skip |
| /k8s/storage.k8s.io/storageclasses | row-action-first | skip | ok |
| /k8s/storage.k8s.io/storageclasses | toolbar-first | skip | skip |
| /k8s/storage.k8s.io/storageclasses | sort-first-header | skip | skip |
| /k8s/storage.k8s.io/storageclasses | pager-size | skip | skip |
| /k8s/api/persistentvolumes | entry-buttons | ok | ok |
| /k8s/api/persistentvolumes | filter-expand | skip | skip |
| /k8s/api/persistentvolumes | column-settings | skip | skip |
| /k8s/api/persistentvolumes | row-action-first | skip | ok |
| /k8s/api/persistentvolumes | toolbar-first | skip | skip |
| /k8s/api/persistentvolumes | sort-first-header | skip | skip |
| /k8s/api/persistentvolumes | pager-size | skip | skip |
| /k8s/api/persistentvolumeclaims | entry-buttons | ok | ok |
| /k8s/api/persistentvolumeclaims | filter-expand | skip | skip |
| /k8s/api/persistentvolumeclaims | column-settings | skip | skip |
| /k8s/api/persistentvolumeclaims | row-action-first | ok | ok |
| /k8s/api/persistentvolumeclaims | toolbar-first | skip | skip |
| /k8s/api/persistentvolumeclaims | sort-first-header | skip | skip |
| /k8s/api/persistentvolumeclaims | pager-size | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | entry-buttons | ok | ok |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | filter-expand | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | column-settings | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | row-action-first | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | toolbar-first | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | sort-first-header | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | pager-size | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | entry-buttons | ok | ok |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | filter-expand | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | column-settings | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | row-action-first | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | toolbar-first | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | sort-first-header | skip | skip |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | pager-size | skip | skip |
| /k8s/storage.k8s.io/csidrivers | entry-buttons | ok | ok |
| /k8s/storage.k8s.io/csidrivers | filter-expand | skip | skip |
| /k8s/storage.k8s.io/csidrivers | column-settings | skip | skip |
| /k8s/storage.k8s.io/csidrivers | row-action-first | skip | skip |
| /k8s/storage.k8s.io/csidrivers | toolbar-first | skip | skip |
| /k8s/storage.k8s.io/csidrivers | sort-first-header | skip | skip |
| /k8s/storage.k8s.io/csidrivers | pager-size | skip | skip |
| /k8s/storage.k8s.io/csinodes | entry-buttons | ok | ok |
| /k8s/storage.k8s.io/csinodes | filter-expand | skip | skip |
| /k8s/storage.k8s.io/csinodes | column-settings | skip | skip |
| /k8s/storage.k8s.io/csinodes | row-action-first | skip | ok |
| /k8s/storage.k8s.io/csinodes | toolbar-first | skip | skip |
| /k8s/storage.k8s.io/csinodes | sort-first-header | skip | skip |
| /k8s/storage.k8s.io/csinodes | pager-size | skip | skip |
| /k8s/storage.k8s.io/csistoragecapacities | entry-buttons | ok | ok |
| /k8s/storage.k8s.io/csistoragecapacities | filter-expand | skip | skip |
| /k8s/storage.k8s.io/csistoragecapacities | column-settings | skip | skip |
| /k8s/storage.k8s.io/csistoragecapacities | row-action-first | skip | skip |
| /k8s/storage.k8s.io/csistoragecapacities | toolbar-first | skip | skip |
| /k8s/storage.k8s.io/csistoragecapacities | sort-first-header | skip | skip |
| /k8s/storage.k8s.io/csistoragecapacities | pager-size | skip | skip |
| /k8s/storage.k8s.io/volumeattachments | entry-buttons | ok | ok |
| /k8s/storage.k8s.io/volumeattachments | filter-expand | skip | skip |
| /k8s/storage.k8s.io/volumeattachments | column-settings | skip | skip |
| /k8s/storage.k8s.io/volumeattachments | row-action-first | skip | skip |
| /k8s/storage.k8s.io/volumeattachments | toolbar-first | skip | skip |
| /k8s/storage.k8s.io/volumeattachments | sort-first-header | skip | skip |
| /k8s/storage.k8s.io/volumeattachments | pager-size | skip | skip |
| /k8s/rbac.authorization.k8s.io/roles | entry-buttons | ok | ok |
| /k8s/rbac.authorization.k8s.io/roles | filter-expand | skip | skip |
| /k8s/rbac.authorization.k8s.io/roles | column-settings | skip | skip |
| /k8s/rbac.authorization.k8s.io/roles | row-action-first | ok | ok |
| /k8s/rbac.authorization.k8s.io/roles | toolbar-first | skip | skip |
| /k8s/rbac.authorization.k8s.io/roles | sort-first-header | skip | skip |
| /k8s/rbac.authorization.k8s.io/roles | pager-size | skip | skip |
| /k8s/rbac.authorization.k8s.io/rolebindings | entry-buttons | ok | ok |
| /k8s/rbac.authorization.k8s.io/rolebindings | filter-expand | skip | skip |
| /k8s/rbac.authorization.k8s.io/rolebindings | column-settings | skip | skip |
| /k8s/rbac.authorization.k8s.io/rolebindings | row-action-first | ok | ok |
| /k8s/rbac.authorization.k8s.io/rolebindings | toolbar-first | skip | skip |
| /k8s/rbac.authorization.k8s.io/rolebindings | sort-first-header | skip | skip |
| /k8s/rbac.authorization.k8s.io/rolebindings | pager-size | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterroles | entry-buttons | ok | ok |
| /k8s/rbac.authorization.k8s.io/clusterroles | filter-expand | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterroles | column-settings | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterroles | row-action-first | skip | ok |
| /k8s/rbac.authorization.k8s.io/clusterroles | toolbar-first | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterroles | sort-first-header | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterroles | pager-size | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | entry-buttons | ok | ok |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | filter-expand | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | column-settings | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | row-action-first | skip | ok |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | toolbar-first | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | sort-first-header | skip | skip |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | pager-size | skip | skip |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | entry-buttons | ok | ok |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | filter-expand | skip | skip |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | column-settings | skip | skip |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | row-action-first | ok | ok |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | toolbar-first | skip | skip |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | sort-first-header | skip | skip |
| /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations | pager-size | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | entry-buttons | ok | ok |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | filter-expand | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | column-settings | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | row-action-first | ok | ok |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | toolbar-first | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | sort-first-header | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations | pager-size | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | entry-buttons | ok | ok |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | filter-expand | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | column-settings | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | row-action-first | ok | ok |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | toolbar-first | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | sort-first-header | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicies | pager-size | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | entry-buttons | ok | ok |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | filter-expand | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | column-settings | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | row-action-first | ok | ok |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | toolbar-first | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | sort-first-header | skip | skip |
| /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings | pager-size | skip | skip |
| /k8s/resource.k8s.io/resourceclaims | entry-buttons | ok | ok |
| /k8s/resource.k8s.io/resourceclaims | filter-expand | skip | skip |
| /k8s/resource.k8s.io/resourceclaims | column-settings | skip | skip |
| /k8s/resource.k8s.io/resourceclaims | row-action-first | skip | skip |
| /k8s/resource.k8s.io/resourceclaims | toolbar-first | skip | skip |
| /k8s/resource.k8s.io/resourceclaims | sort-first-header | ok | ok |
| /k8s/resource.k8s.io/resourceclaims | pager-size | ok | ok |
| /k8s/resource.k8s.io/resourceclaimtemplates | entry-buttons | ok | ok |
| /k8s/resource.k8s.io/resourceclaimtemplates | filter-expand | skip | skip |
| /k8s/resource.k8s.io/resourceclaimtemplates | column-settings | skip | skip |
| /k8s/resource.k8s.io/resourceclaimtemplates | row-action-first | skip | skip |
| /k8s/resource.k8s.io/resourceclaimtemplates | toolbar-first | skip | skip |
| /k8s/resource.k8s.io/resourceclaimtemplates | sort-first-header | ok | ok |
| /k8s/resource.k8s.io/resourceclaimtemplates | pager-size | ok | ok |
| /k8s/resource.k8s.io/resourceslices | entry-buttons | ok | ok |
| /k8s/resource.k8s.io/resourceslices | filter-expand | skip | skip |
| /k8s/resource.k8s.io/resourceslices | column-settings | skip | skip |
| /k8s/resource.k8s.io/resourceslices | row-action-first | skip | skip |
| /k8s/resource.k8s.io/resourceslices | toolbar-first | skip | skip |
| /k8s/resource.k8s.io/resourceslices | sort-first-header | ok | ok |
| /k8s/resource.k8s.io/resourceslices | pager-size | ok | ok |
| /k8s/resource.k8s.io/podschedulingreadiness | entry-buttons | ok | ok |
| /k8s/resource.k8s.io/podschedulingreadiness | filter-expand | skip | skip |
| /k8s/resource.k8s.io/podschedulingreadiness | column-settings | skip | skip |
| /k8s/resource.k8s.io/podschedulingreadiness | row-action-first | skip | skip |
| /k8s/resource.k8s.io/podschedulingreadiness | toolbar-first | skip | skip |
| /k8s/resource.k8s.io/podschedulingreadiness | sort-first-header | ok | ok |
| /k8s/resource.k8s.io/podschedulingreadiness | pager-size | ok | ok |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | entry-buttons | ok | ok |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | filter-expand | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | column-settings | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | row-action-first | ok | ok |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | toolbar-first | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | sort-first-header | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/flowschemas | pager-size | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | entry-buttons | ok | ok |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | filter-expand | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | column-settings | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | row-action-first | ok | ok |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | toolbar-first | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | sort-first-header | skip | skip |
| /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations | pager-size | skip | skip |
| /k8s/scheduling.k8s.io/priorityclasses | entry-buttons | ok | ok |
| /k8s/scheduling.k8s.io/priorityclasses | filter-expand | skip | skip |
| /k8s/scheduling.k8s.io/priorityclasses | column-settings | skip | skip |
| /k8s/scheduling.k8s.io/priorityclasses | row-action-first | skip | ok |
| /k8s/scheduling.k8s.io/priorityclasses | toolbar-first | skip | skip |
| /k8s/scheduling.k8s.io/priorityclasses | sort-first-header | skip | skip |
| /k8s/scheduling.k8s.io/priorityclasses | pager-size | skip | skip |
| /k8s/policy/poddisruptionbudgets | entry-buttons | ok | ok |
| /k8s/policy/poddisruptionbudgets | filter-expand | skip | skip |
| /k8s/policy/poddisruptionbudgets | column-settings | skip | skip |
| /k8s/policy/poddisruptionbudgets | row-action-first | skip | ok |
| /k8s/policy/poddisruptionbudgets | toolbar-first | skip | skip |
| /k8s/policy/poddisruptionbudgets | sort-first-header | skip | skip |
| /k8s/policy/poddisruptionbudgets | pager-size | skip | skip |
| /k8s/coordination.k8s.io/leases | entry-buttons | ok | ok |
| /k8s/coordination.k8s.io/leases | filter-expand | skip | skip |
| /k8s/coordination.k8s.io/leases | column-settings | skip | skip |
| /k8s/coordination.k8s.io/leases | row-action-first | skip | ok |
| /k8s/coordination.k8s.io/leases | toolbar-first | skip | skip |
| /k8s/coordination.k8s.io/leases | sort-first-header | skip | skip |
| /k8s/coordination.k8s.io/leases | pager-size | skip | skip |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | entry-buttons | ok | ok |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | filter-expand | skip | skip |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | column-settings | skip | skip |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | row-action-first | ok | ok |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | toolbar-first | skip | skip |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | sort-first-header | skip | skip |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | pager-size | skip | skip |
| /helm/releases/list | entry-buttons | ok | ok |
| /helm/releases/list | filter-expand | skip | skip |
| /helm/releases/list | column-settings | skip | skip |
| /helm/releases/list | row-action-first | skip | skip |
| /helm/releases/list | toolbar-first | skip | ok |
| /helm/releases/list | sort-first-header | skip | skip |
| /helm/releases/list | pager-size | skip | skip |
| /helm/releases/install | entry-buttons | ok | ok |
| /helm/releases/install | filter-expand | skip | skip |
| /helm/releases/install | column-settings | skip | skip |
| /helm/releases/install | row-action-first | skip | skip |
| /helm/releases/install | toolbar-first | skip | ok |
| /helm/releases/install | sort-first-header | skip | skip |
| /helm/releases/install | pager-size | skip | skip |
| /helm/marketplace/list | entry-buttons | ok | ok |
| /helm/marketplace/list | filter-expand | skip | skip |
| /helm/marketplace/list | column-settings | skip | skip |
| /helm/marketplace/list | row-action-first | skip | skip |
| /helm/marketplace/list | toolbar-first | ok | ok |
| /helm/marketplace/list | sort-first-header | skip | skip |
| /helm/marketplace/list | pager-size | skip | skip |
| /helm/marketplace/repos | entry-buttons | ok | ok |
| /helm/marketplace/repos | filter-expand | skip | skip |
| /helm/marketplace/repos | column-settings | skip | skip |
| /helm/marketplace/repos | row-action-first | skip | skip |
| /helm/marketplace/repos | toolbar-first | skip | skip |
| /helm/marketplace/repos | sort-first-header | skip | skip |
| /helm/marketplace/repos | pager-size | skip | skip |
| /helm/marketplace/view | entry-buttons | ok | ok |
| /helm/marketplace/view | filter-expand | skip | skip |
| /helm/marketplace/view | column-settings | skip | skip |
| /helm/marketplace/view | row-action-first | skip | skip |
| /helm/marketplace/view | toolbar-first | skip | skip |
| /helm/marketplace/view | sort-first-header | skip | skip |
| /helm/marketplace/view | pager-size | skip | skip |
| /k8s/api/events | entry-buttons | ok | ok |
| /k8s/api/events | filter-expand | skip | skip |
| /k8s/api/events | column-settings | skip | skip |
| /k8s/api/events | row-action-first | ok | ok |
| /k8s/api/events | toolbar-first | skip | skip |
| /k8s/api/events | sort-first-header | ok | skip |
| /k8s/api/events | pager-size | ok | skip |
| /profile/mfa/unbind | entry-buttons | ok | ok |
| /profile/mfa/unbind | filter-expand | skip | skip |
| /profile/mfa/unbind | column-settings | skip | skip |
| /profile/mfa/unbind | row-action-first | skip | skip |
| /profile/mfa/unbind | toolbar-first | skip | skip |
| /profile/mfa/unbind | sort-first-header | skip | skip |
| /profile/mfa/unbind | pager-size | skip | skip |
| /home/index | entry-buttons | ok | ok |
| /home/index | filter-expand | skip | skip |
| /home/index | column-settings | skip | skip |
| /home/index | row-action-first | skip | skip |
| /home/index | toolbar-first | skip | skip |
| /home/index | sort-first-header | skip | skip |
| /home/index | pager-size | skip | skip |
| /cluster/clusters | entry-buttons | ok | ok |
| /cluster/clusters | filter-expand | skip | skip |
| /cluster/clusters | column-settings | skip | skip |
| /cluster/clusters | row-action-first | ok | ok |
| /cluster/clusters | toolbar-first | skip | skip |
| /cluster/clusters | sort-first-header | skip | skip |
| /cluster/clusters | pager-size | skip | skip |
| /cluster/modify-version | entry-buttons | ok | ok |
| /cluster/modify-version | filter-expand | skip | skip |
| /cluster/modify-version | column-settings | skip | skip |
| /cluster/modify-version | row-action-first | skip | skip |
| /cluster/modify-version | toolbar-first | skip | skip |
| /cluster/modify-version | sort-first-header | ok | ok |
| /cluster/modify-version | pager-size | skip | skip |
| /cluster/import | entry-buttons | ok | ok |
| /cluster/import | filter-expand | skip | skip |
| /cluster/import | column-settings | skip | skip |
| /cluster/import | row-action-first | skip | skip |
| /cluster/import | toolbar-first | skip | skip |
| /cluster/import | sort-first-header | skip | skip |
| /cluster/import | pager-size | skip | skip |
| /cluster/export | entry-buttons | ok | ok |
| /cluster/export | filter-expand | skip | skip |
| /cluster/export | column-settings | skip | skip |
| /cluster/export | row-action-first | skip | skip |
| /cluster/export | toolbar-first | skip | skip |
| /cluster/export | sort-first-header | skip | skip |
| /cluster/export | pager-size | skip | skip |
| /k8s/resource-map | entry-buttons | ok | ok |
| /k8s/resource-map | filter-expand | skip | skip |
| /k8s/resource-map | column-settings | skip | skip |
| /k8s/resource-map | row-action-first | skip | skip |
| /k8s/resource-map | toolbar-first | ok | ok |
| /k8s/resource-map | sort-first-header | skip | skip |
| /k8s/resource-map | pager-size | skip | skip |
| /audit/event | entry-buttons | ok | ok |
| /audit/event | filter-expand | skip | skip |
| /audit/event | column-settings | ok | skip |
| /audit/event | row-action-first | skip | skip |
| /audit/event | toolbar-first | skip | ok |
| /audit/event | sort-first-header | ok | ok |
| /audit/event | pager-size | ok | ok |
| /audit/policy | entry-buttons | ok | ok |
| /audit/policy | filter-expand | skip | skip |
| /audit/policy | column-settings | skip | ok |
| /audit/policy | row-action-first | skip | skip |
| /audit/policy | toolbar-first | skip | skip |
| /audit/policy | sort-first-header | skip | skip |
| /audit/policy | pager-size | skip | skip |
| /auth/users | entry-buttons | ok | ok |
| /auth/users | filter-expand | skip | skip |
| /auth/users | column-settings | skip | skip |
| /auth/users | row-action-first | ok | ok |
| /auth/users | toolbar-first | skip | ok |
| /auth/users | sort-first-header | ok | ok |
| /auth/users | pager-size | ok | ok |
| /auth/groups | entry-buttons | ok | ok |
| /auth/groups | filter-expand | skip | skip |
| /auth/groups | column-settings | skip | skip |
| /auth/groups | row-action-first | ok | ok |
| /auth/groups | toolbar-first | skip | ok |
| /auth/groups | sort-first-header | ok | ok |
| /auth/groups | pager-size | ok | ok |
| /auth/roles | entry-buttons | ok | ok |
| /auth/roles | filter-expand | skip | skip |
| /auth/roles | column-settings | skip | skip |
| /auth/roles | row-action-first | ok | ok |
| /auth/roles | toolbar-first | skip | ok |
| /auth/roles | sort-first-header | ok | ok |
| /auth/roles | pager-size | ok | ok |
| /config/systemconfigs | entry-buttons | ok | ok |
| /config/systemconfigs | filter-expand | skip | skip |
| /config/systemconfigs | column-settings | skip | skip |
| /config/systemconfigs | row-action-first | skip | skip |
| /config/systemconfigs | toolbar-first | skip | skip |
| /config/systemconfigs | sort-first-header | skip | skip |
| /config/systemconfigs | pager-size | skip | skip |
| /config/license | entry-buttons | ok | ok |
| /config/license | filter-expand | skip | skip |
| /config/license | column-settings | skip | skip |
| /config/license | row-action-first | skip | skip |
| /config/license | toolbar-first | skip | skip |
| /config/license | sort-first-header | ok | ok |
| /config/license | pager-size | ok | ok |
| /config/health | entry-buttons | ok | ok |
| /config/health | filter-expand | skip | skip |
| /config/health | column-settings | skip | skip |
| /config/health | row-action-first | ok | ok |
| /config/health | toolbar-first | skip | skip |
| /config/health | sort-first-header | skip | skip |
| /config/health | pager-size | skip | skip |
| /config/backup | entry-buttons | ok | ok |
| /config/backup | filter-expand | skip | skip |
| /config/backup | column-settings | skip | skip |
| /config/backup | row-action-first | skip | skip |
| /config/backup | toolbar-first | skip | skip |
| /config/backup | sort-first-header | skip | skip |
| /config/backup | pager-size | skip | skip |
| /profile/mfa | entry-buttons | ok | ok |
| /profile/mfa | filter-expand | skip | skip |
| /profile/mfa | column-settings | skip | skip |
| /profile/mfa | row-action-first | skip | skip |
| /profile/mfa | toolbar-first | skip | skip |
| /profile/mfa | sort-first-header | skip | skip |
| /profile/mfa | pager-size | skip | skip |
| / | entry-buttons | ok | ok |
| / | filter-expand | skip | skip |
| / | column-settings | skip | skip |
| / | row-action-first | skip | skip |
| / | toolbar-first | skip | skip |
| / | sort-first-header | skip | skip |
| / | pager-size | skip | skip |
| /agent-change-plans | entry-buttons | ok | ok |
| /agent-change-plans | filter-expand | skip | skip |
| /agent-change-plans | column-settings | skip | skip |
| /agent-change-plans | row-action-first | skip | skip |
| /agent-change-plans | toolbar-first | skip | skip |
| /agent-change-plans | sort-first-header | skip | skip |
| /agent-change-plans | pager-size | skip | skip |
| /profile | entry-buttons | ok | ok |
| /profile | filter-expand | skip | skip |
| /profile | column-settings | skip | skip |
| /profile | row-action-first | skip | skip |
| /profile | toolbar-first | skip | skip |
| /profile | sort-first-header | skip | skip |
| /profile | pager-size | skip | skip |
| /layout | entry-buttons | ok | ok |
| /layout | filter-expand | skip | skip |
| /layout | column-settings | skip | skip |
| /layout | row-action-first | skip | skip |
| /layout | toolbar-first | skip | skip |
| /layout | sort-first-header | skip | skip |
| /layout | pager-size | skip | skip |
| /403 | entry-buttons | ok | ok |
| /403 | filter-expand | skip | skip |
| /403 | column-settings | skip | skip |
| /403 | row-action-first | skip | skip |
| /403 | toolbar-first | skip | skip |
| /403 | sort-first-header | skip | skip |
| /403 | pager-size | skip | skip |
| /500 | entry-buttons | ok | ok |
| /500 | filter-expand | skip | skip |
| /500 | column-settings | skip | skip |
| /500 | row-action-first | skip | skip |
| /500 | toolbar-first | skip | skip |
| /500 | sort-first-header | skip | skip |
| /500 | pager-size | skip | skip |