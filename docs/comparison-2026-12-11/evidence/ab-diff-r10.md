# 逐页语义对拍报告（原版 Kuboard ↔ 复刻 KuBuddy）

| 指标 | 值 |
| --- | --- |
| origPages | 86 |
| minePages | 86 |
| common | 86 |
| onlyOrig | 0 |
| onlyMine | 0 |
| pagesWithDiff | 23 |
| pagesIdentical | 63 |

差异类型分布（按受影响页数）：

| 类型 | 页数 |
| --- | --- |
| cells | 14 |
| toolbar | 6 |
| pager | 3 |
| pagerText | 3 |
| cellLink | 3 |
| labels | 3 |
| rowCount | 3 |
| sort | 1 |

| 原版入口 | http://10.10.10.22:30896 |
| 复刻入口 | http://10.10.10.22:30893 |

## 有差异的页（按差异类型数排序）

| 路由 | 类型 | 列缺/多 | 值差异 | 动作差异行 | 分页 | 行数 |
| --- | --- | --- | --- | --- | --- | --- |
| /helm/releases/list | pager,pagerText,toolbar,labels,rowCount | 0/0 | 0 | 0 | total | 0/1 |
| /k8s/api/events | cellLink,cells,pager,pagerText | 0/0 | 57 | 0 | total | 20/20 |
| /k8s/batch/jobs | cells,pager,pagerText | 0/0 | 2 | 0 | total | 20/20 |
| /audit/event | cellLink,cells | 0/0 | 33 | 0 | - | 14/14 |
| /config/health | cells,toolbar | 0/0 | 7 | 0 | - | 34/34 |
| / | cells,rowCount | 0/0 | 13 | 0 | - | 20/19 |
| /layout | cells,rowCount | 0/0 | 17 | 0 | - | 21/19 |
| /k8s/api/nodes | toolbar | 0/0 | 0 | 0 | - | 7/7 |
| /k8s/apps/daemonsets | toolbar | 0/0 | 0 | 0 | - | 1/1 |
| /k8s/batch/cronjobs | cells | 0/0 | 2 | 0 | - | 6/6 |
| /k8s/api/configmaps | cells | 0/0 | 1 | 0 | - | 20/20 |
| /k8s/api/persistentvolumeclaims | cells | 0/0 | 1 | 0 | - | 20/20 |
| /k8s/snapshot.storage.k8s.io/volumesnapshots | toolbar | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/apiextensions.k8s.io/customresourcedefinitions | cellLink | 0/0 | 0 | 0 | - | 20/20 |
| /home/index | cells | 0/0 | 7 | 0 | - | 20/20 |
| /cluster/clusters | cells | 0/0 | 4 | 0 | - | 1/1 |
| /cluster/modify-version | sort | 0/0 | 0 | 0 | - | 0/0 |
| /cluster/export | labels | 0/0 | 0 | 0 | - | 0/0 |
| /k8s/resource-map | toolbar | 0/0 | 0 | 0 | - | 0/0 |
| /auth/users | cells | 0/0 | 1 | 0 | - | 1/1 |
| /auth/groups | cells | 0/0 | 2 | 0 | - | 1/1 |
| /auth/roles | cells | 0/0 | 6 | 0 | - | 6/6 |
| /config/backup | labels | 0/0 | 0 | 0 | - | 0/0 |

## 逐项明细（每类取前 3 条示例）

### /helm/releases/list
- 分页：total 原版=-1 复刻=1
- 分页文案：原版="" / 复刻="共 1 条记录 1"

### /k8s/api/events
- 值（前 3 条）：第0行[名称] 原版="fuxi-git-sync-m2-1797037333-zsdrr .18f05bf4460e0f1f" 复刻="pg-test-6b9ddd5b5-pfx5v .18f058df70a72e95"；第0行[名称空间] 原版="fuxi" 复刻="alert-platform"；第0行[关联对象] 原版="Podfuxi-git-sync-m2-1797037333-zsdrr" 复刻="Pod / pg-test-6b9ddd5b5-pfx5v"
- 首行单元格可点性（判据 a|button）：[名称] 原版=false 复刻=true（原版文本="fuxi-git-sync-m2-1797037333-zsdrr .18f05bf4460e0f1f"）；[关联对象] 原版=true 复刻=false（原版文本="Podfuxi-git-sync-m2-1797037333-zsdrr"）
- 分页：total 原版=660 复刻=659
- 分页文案：原版="共 660 条 20条/页 1 2 3 4 5 6 33 前往 页 | 共 660 条 | 20条/页 | 前往 页 | 前往 | 页" / 复刻="共 659 条 20条/页 1 2 3 4 5 6 33 前往 页 | 共 659 条 | 20条/页 | 前往 页 | 前往 | 页"

### /k8s/batch/jobs
- 值（前 3 条）：第9行[完成] 原版="0/1 失败 1 个" 复刻=""；第9行[时长] 原版="1d13h42m" 复刻="2263m16s"
- 分页：total 原版=22 复刻=23
- 分页文案：原版="共 22 条 20条/页 1 2 前往 页 | 共 22 条 | 20条/页 | 前往 页 | 前往 | 页" / 复刻="共 23 条 20条/页 1 2 前往 页 | 共 23 条 | 20条/页 | 前往 页 | 前往 | 页"

### /audit/event
- 值（前 3 条）：第0行[请求编号] 原版="a3ibstquuio1" 复刻="a3ibusnqkoow"；第0行[资源类型] 原版="185ms" 复刻="103ms"；第0行[ID/名称] 原版="2026-12-12 08:38:55+08:00" 复刻="2026-12-12 08:39:32+08:00"
- 首行单元格可点性（判据 a|button）：[请求编号] 原版=true 复刻=false（原版文本="a3ibstquuio1"）

### /config/health
- 值（前 3 条）：第0行[集群名称] 原版="home-k8s a2os0vi1dzwg" 复刻="home-k8s a1epkbpw0buo"；第0行[K8s 版本] 原版="v1.37.2+k3s1" 复刻="v1.37.0+k3s1"；第0行[缓存对象] 原版="1553" 复刻="1566"

### /
- 值（前 3 条）：第1行[名称] 原版="prometheus-alert-relay-29949801-bswcp" 复刻="prometheus-alert-relay-29950550-2vzt7"；第2行[名称] 原版="fuxi-git-sync-29950610" 复刻="fuxi-git-sync-29950630"；第3行[名称] 原版="prometheus-alert-relay-29950550-2vzt7" 复刻="prometheus-alert-relay-29949801-bswcp"

### /layout
- 值（前 3 条）：第1行[名称] 原版="fuxi-engine-586dc46bd5-2448x" 复刻="prometheus-alert-relay-29950550-2vzt7"；第1行[原因] 原版="Pending · ContainerCreating" 复刻="Failed · Error"；第1行[命名空间] 原版="fuxi" 复刻="fuxi-monitoring"

### /k8s/api/nodes

### /k8s/apps/daemonsets

### /k8s/batch/cronjobs
- 值（前 3 条）：第3行[上次调度] 原版="13 分钟前" 复刻="3 分钟前"；第4行[上次调度] 原版="4 分钟前" 复刻="2 分钟前"

### /k8s/api/configmaps
- 值（前 3 条）：第6行[大小] 原版="4.0 KB" 复刻="4.1 KB"

### /k8s/api/persistentvolumeclaims
- 值（前 3 条）：第2行[存储类] 原版="(default)" 复刻=""

### /k8s/snapshot.storage.k8s.io/volumesnapshots

### /k8s/apiextensions.k8s.io/customresourcedefinitions
- 首行单元格可点性（判据 a|button）：[名称] 原版=false 复刻=true（原版文本="accesscontrolpolicies.hub.traefik .io"）

### /home/index
- 值（前 3 条）：第1行[名称] 原版="prometheus-alert-relay-29949801-bswcp" 复刻="prometheus-alert-relay-29950550-2vzt7"；第2行[名称] 原版="fuxi-git-sync-29950600" 复刻="fuxi-git-sync-m2-1797037333"；第3行[名称] 原版="prometheus-alert-relay-29950550-2vzt7" 复刻="prometheus-alert-relay-29949801-bswcp"

### /cluster/clusters
- 值（前 3 条）：第0行[编号] 原版="a2os0vi1dzwg" 复刻="a1epkbpw0buo"；第0行[描述] 原版="home-k8s 对拍" 复刻="--"；第0行[集群版本] 原版="v1.37.2+k3s1" 复刻="v1.37.0+k3s1"

### /cluster/modify-version
- 排序（前 3 条）：[名称] sortBtn 原版=true 复刻=false、sortIcon 原版=true 复刻=false、sortLabel 原版="按 名称 排序" 复刻=""

### /cluster/export

### /k8s/resource-map

### /auth/users
- 值（前 3 条）：第0行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-11-21 03:59:38+08:00"

### /auth/groups
- 值（前 3 条）：第0行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-12 00:14:55+08:00"；第0行[更新时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-12 00:14:55+08:00"

### /auth/roles
- 值（前 3 条）：第0行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-12 00:14:55+08:00"；第1行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-12 00:14:55+08:00"；第2行[创建时间] 原版="2026-12-04 01:50:05+08:00" 复刻="2026-12-12 00:14:55+08:00"

### /config/backup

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

