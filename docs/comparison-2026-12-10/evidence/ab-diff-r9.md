# 逐页语义对拍报告（原版 Kuboard ↔ 复刻 KuBuddy）

| 指标 | 值 |
| --- | --- |
| origPages | 86 |
| minePages | 86 |
| common | 86 |
| onlyOrig | 0 |
| onlyMine | 0 |
| pagesWithDiff | 49 |
| pagesIdentical | 37 |

差异类型分布（按受影响页数）：

| 类型 | 页数 |
| --- | --- |
| sort | 25 |
| cells | 13 |
| toolbar | 12 |
| labels | 9 |
| pager | 5 |
| cellLink | 3 |
| pagerText | 3 |
| rowCount | 3 |

| 原版入口 | http://10.10.10.22:30896 |
| 复刻入口 | http://10.10.10.22:30893 |

## 有差异的页（按差异类型数排序）

| 路由 | 类型 | 列缺/多 | 值差异 | 动作差异行 | 分页 | 行数 |
| --- | --- | --- | --- | --- | --- | --- |
| /helm/releases/list | pager,pagerText,toolbar,labels,rowCount | 0/0 | 0 | 0 | total | 0/1 |
| /k8s/api/events | cellLink,cells,pager,pagerText,labels | 0/0 | 54 | 0 | total | 20/20 |
| /audit/event | cellLink,cells,pager,pagerText,toolbar | 0/0 | 30 | 0 | total | 20/20 |
| /auth/users | cells,toolbar,labels | 0/0 | 1 | 0 | - | 1/1 |
| /auth/groups | cells,toolbar,labels | 0/0 | 2 | 0 | - | 1/1 |
| /auth/roles | cells,toolbar,labels | 0/0 | 6 | 0 | - | 6/6 |
| /config/health | cells,toolbar,rowCount | 0/0 | 23 | 0 | - | 34/33 |
| /k8s/api/namespaces | toolbar,labels | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | sort,toolbar | 0/0 | 0 | 0 | - | 0/0 |
| /cluster/clusters | cells,labels | 0/0 | 4 | 0 | - | 1/1 |
| / | cells,rowCount | 0/0 | 16 | 0 | - | 18/19 |
| /k8s/api/nodes | toolbar | 0/0 | 0 | 0 | - | 7/7 |
| /k8s/api/limitranges | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/api/resourcequotas | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/apps/daemonsets | toolbar | 0/0 | 0 | 0 | - | 3/3 |
| /k8s/batch/cronjobs | cells | 0/0 | 1 | 0 | - | 8/8 |
| /k8s/networking.k8s.io/ingressclasses | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/gatewayclasses | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/gateways | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/httproutes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/tlsroutes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/tcproutes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/udproutes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/grpcroutes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/gateway.networking.k8s.io/referencegrants | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/api/configmaps | cells | 0/0 | 1 | 0 | - | 20/20 |
| /k8s/storage.k8s.io/storageclasses | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/api/persistentvolumes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/api/persistentvolumeclaims | cells | 0/0 | 1 | 0 | - | 20/20 |
| /k8s/snapshot.storage.k8s.io/volumesnapshotclasses | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/storage.k8s.io/csidrivers | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/storage.k8s.io/csinodes | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/storage.k8s.io/csistoragecapacities | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/storage.k8s.io/volumeattachments | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/rbac.authorization.k8s.io/clusterroles | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/rbac.authorization.k8s.io/clusterrolebindings | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/scheduling.k8s.io/priorityclasses | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/policy/poddisruptionbudgets | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/coordination.k8s.io/leases | sort | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | cellLink | 0/0 | 0 | 0 | - | 20/20 |
| /home/index | cells | 0/0 | 14 | 0 | - | 18/18 |
| /cluster/modify-version | sort | 0/0 | 0 | 0 | - | 0/0 |
| /cluster/export | labels | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/resource-map | toolbar | 0/0 | 0 | 0 | - | 0/0 |
| /config/backup | labels | 0/0 | 0 | 0 | - | 0/0 |
| /profile/mfa | pager | 0/0 | 0 | 0 | total/pageSize/pageSizeOptions | 0/0 |
| /profile | pager | 0/0 | 0 | 0 | total/pageSize/pageSizeOptions | 0/0 |
| /layout | cells | 0/0 | 12 | 0 | - | 18/18 |
| /500 | toolbar | 0/0 | 0 | 0 | - | 0/0 |

## 逐项明细（每类取前 3 条示例）

### /helm/releases/list
- 分页：total 原版=-1 复刻=1
- 分页文案：原版="" / 复刻="共 1 条记录 1"

### /k8s/api/events
- 值（前 3 条）：第0行[名称] 原版="fuxi-git-sync .18efcf0e21c4550a" 复刻="ap-dev-alert-platform-api-69d96bc46d-mq6lt .18efcd34e3c3de5b"；第0行[名称空间] 原版="fuxi" 复刻="alert-platform"；第0行[类型] 原版="Normal" 复刻="Warning"
- 首行单元格可点性（判据 a|button）：[名称] 原版=false 复刻=true（原版文本="fuxi-git-sync .18efcf0e21c4550a"）；[关联对象] 原版=true 复刻=false（原版文本="CronJobfuxi-git-sync"）
- 分页：total 原版=639 复刻=642
- 分页文案：原版="共 639 条 20条/页 1 2 3 4 5 6 32 前往 页 | 共 639 条 | 20条/页 | 前往 页 | 前往 | 页" / 复刻="共 642 条 20条/页 1 2 3 4 5 6 33 前往 页 | 共 642 条 | 20条/页 | 前往 页 | 前往 | 页"

### /audit/event
- 值（前 3 条）：第0行[请求编号] 原版="a3c1x9fgzxfk" 复刻="a3bxgup2mcqo"；第0行[资源类型] 原版="224ms" 复刻="129ms"；第0行[ID/名称] 原版="2026-12-10 14:26:49+08:00" 复刻="2026-12-10 13:36:52+08:00"
- 首行单元格可点性（判据 a|button）：[请求编号] 原版=true 复刻=false（原版文本="a3c1x9fgzxfk"）
- 分页：total 原版=41 复刻=66
- 分页文案：原版="共 41 条 20条/页 1 2 3 前往 页 | 共 41 条 | 20条/页 | 前往 页 | 前往 | 页" / 复刻="共 66 条 20条/页 1 2 3 4 前往 页 | 共 66 条 | 20条/页 | 前往 页 | 前往 | 页"

### /auth/users
- 值（前 3 条）：第0行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-11-21 03:59:38+08:00"

### /auth/groups
- 值（前 3 条）：第0行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-10 12:59:59+08:00"；第0行[更新时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-10 12:59:59+08:00"

### /auth/roles
- 值（前 3 条）：第0行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-10 12:59:59+08:00"；第1行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-10 12:59:59+08:00"；第2行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-10 12:59:59+08:00"

### /config/health
- 值（前 3 条）：第0行[集群名称] 原版="home-k8s a2os0vi1dzwg" 复刻="home-k8s a1epkbpw0buo"；第0行[K8s 版本] 原版="v1.37.2+k3s1" 复刻="v1.37.0+k3s1"；第0行[缓存对象] 原版="1668" 复刻="1821"

### /k8s/api/namespaces

### /k8s/snapshot.storage.k8s.io/volumesnapshots
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /cluster/clusters
- 值（前 3 条）：第0行[编号] 原版="a2os0vi1dzwg" 复刻="a1epkbpw0buo"；第0行[描述] 原版="home-k8s 对拍" 复刻="--"；第0行[集群版本] 原版="v1.37.2+k3s1" 复刻="v1.37.0+k3s1"

### /
- 值（前 3 条）：第1行[名称] 原版="node-debugger-rpi4-013-sppw9" 复刻="prometheus-alert-relay-29946959-czrw5"；第1行[命名空间] 原版="default" 复刻="fuxi-monitoring"；第2行[名称] 原版="prometheus-alert-relay-29946744" 复刻="prometheus-alert-relay-29948044"

### /k8s/api/nodes

### /k8s/api/limitranges
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/api/resourcequotas
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/apps/daemonsets

### /k8s/batch/cronjobs
- 值（前 3 条）：第4行[上次调度] 原版="5 分钟前" 复刻="4 分钟前"

### /k8s/networking.k8s.io/ingressclasses
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/gatewayclasses
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/gateways
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/httproutes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/tlsroutes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/tcproutes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/udproutes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/grpcroutes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/gateway.networking.k8s.io/referencegrants
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/api/configmaps
- 值（前 3 条）：第6行[大小] 原版="4.0 KB" 复刻="4.1 KB"

### /k8s/storage.k8s.io/storageclasses
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/api/persistentvolumes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/api/persistentvolumeclaims
- 值（前 3 条）：第2行[存储类] 原版="(default)" 复刻=""

### /k8s/snapshot.storage.k8s.io/volumesnapshotclasses
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/storage.k8s.io/csidrivers
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/storage.k8s.io/csinodes
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/storage.k8s.io/csistoragecapacities
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/storage.k8s.io/volumeattachments
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/rbac.authorization.k8s.io/clusterroles
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/rbac.authorization.k8s.io/clusterrolebindings
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/scheduling.k8s.io/priorityclasses
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/policy/poddisruptionbudgets
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/coordination.k8s.io/leases
- 排序（前 3 条）：[创建时间] sortBtn 原版=false 复刻=true、sortIcon 原版=false 复刻=true、sortLabel 原版="" 复刻="按 创建时间 排序"

### /k8s/apiextensions.k8s.io/customresourcedefinitions
- 首行单元格可点性（判据 a|button）：[名称] 原版=false 复刻=true（原版文本="accesscontrolpolicies.hub.traefik .io"）

## 首屏数据行未落定（需复核后再判行数，E10 / E11）

- /kuboard/settings/support：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /cluster/clusters/create：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/api/namespaces：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/api/limitranges：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/api/resourcequotas：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/networking.k8s.io/ingressclasses：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/gatewayclasses：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/gateways：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/httproutes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/tlsroutes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/tcproutes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/udproutes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/grpcroutes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/gateway.networking.k8s.io/referencegrants：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/storage.k8s.io/storageclasses：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/api/persistentvolumes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/snapshot.storage.k8s.io/volumesnapshotclasses：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/snapshot.storage.k8s.io/volumesnapshots：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/storage.k8s.io/csidrivers：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/storage.k8s.io/csinodes：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/storage.k8s.io/csistoragecapacities：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/storage.k8s.io/volumeattachments：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/rbac.authorization.k8s.io/clusterroles：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/rbac.authorization.k8s.io/clusterrolebindings：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/resource.k8s.io/resourceclaims：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/resource.k8s.io/resourceclaimtemplates：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/resource.k8s.io/resourceslices：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/resource.k8s.io/podschedulingreadiness：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/scheduling.k8s.io/priorityclasses：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/policy/poddisruptionbudgets：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/coordination.k8s.io/leases：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /helm/releases/list：原版 rows=0（超时） / 复刻 rows=1；两侧 rowCount=0/1
- /helm/releases/install：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /helm/marketplace/list：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /helm/marketplace/repos：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /helm/marketplace/view：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /profile/mfa/unbind：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /cluster/modify-version：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /cluster/import：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /cluster/export：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /k8s/resource-map：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /audit/policy：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /config/systemconfigs：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /config/license：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /config/backup：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /profile/mfa：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /agent-change-plans：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /profile：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /403：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0
- /500：原版 rows=0（超时） / 复刻 rows=0（超时）；两侧 rowCount=0/0

## 仅原版有（复刻缺路由）


## 仅复刻有（原版缺路由）

