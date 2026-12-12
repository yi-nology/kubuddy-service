# 逐页对拍报告（自动生成）

> ⚠️ 本表的计数是 **2026-12-05 的历史基线**，不是当前值。
> 最新差异计数与逐批明细见 **[6.5.15（2026-12-11）](../comparison-2026-12-11/REPORT.md)**，
> 以及 [6.5.x 系列（2026-12-10）](../comparison-2026-12-10/REPORT.md) 与其证据 `evidence/ab-diff-r9.json`。
>
> 计数口径速查：
>
> | 口径 | origPages | minePages | common | identical | pagesWithDiff | 出处 |
> |---|---|---|---|---|---|---|
> | 12-05 全量结构采集（本表，历史基线） | 152 | 238 | 147 | 1 | 146 | 本文件 |
> | 12-10 r9 语义对拍（上一次全量实测） | 86 | 86 | 86 | 37 | 49 | `../comparison-2026-12-10/evidence/ab-diff-r9.md` |
> | 6.5.15 收口后（**r10 实测值**，2026-12-12 链路恢复后全量复采） | 86 | 86 | 86 | **63** | **23** | `../comparison-2026-12-11/evidence/ab-diff-r10.md` |
>
> ✅ 原「6.5.15 收口后」一行的推算值（identical 39 / pagesWithDiff 47）已被 **r10 实测值**取代：
> 2026-12-12 链路恢复后重采全量 86 页并逐页语义比对，实测 **identical 63 / pagesWithDiff 23**，
> 比推算值更优 4 页。口径与假差剔除说明见 `../comparison-2026-12-11/REPORT.md` §5。

| 指标 | 值 |
| --- | --- |
| origPages | 152 |
| minePages | 238 |
| common | 147 |
| onlyOrigRoutes | 1 |
| onlyMineRoutes | 59 |
| identical | 1 |
| pagesWithDiff | 146 |

## 前 40 个差异页（按结构差异条数排序）

| 路由 | 结构差异 | 原版行/复刻行 | 表头缺/多 | 按钮缺/多 | 页签缺/多 | 标签缺/多 |
| --- | --- | --- | --- | --- | --- | --- |
| /k8s/api/persistentvolumeclaims | 50 | 10/10 | 0/0 | 13/5 | 0/0 | 17/12 |
| /k8s/networking.k8s.io/networkpolicies | 50 | 10/10 | 0/0 | 14/5 | 0/0 | 19/9 |
| /k8s/api/services | 49 | 10/10 | 0/0 | 15/5 | 0/0 | 19/7 |
| /k8s/api/events | 47 | 10/10 | 3/0 | 2/7 | 0/0 | 19/13 |
| /k8s/rbac.authorization.k8s.io/roles | 46 | 10/10 | 0/0 | 14/5 | 0/0 | 18/6 |
| /k8s/api/configmaps | 45 | 10/10 | 0/0 | 13/5 | 0/0 | 18/6 |
| /k8s/batch/jobs | 45 | 10/10 | 0/0 | 8/5 | 0/0 | 18/11 |
| /k8s/rbac.authorization.k8s.io/rolebindings | 45 | 10/10 | 0/0 | 14/5 | 0/0 | 18/5 |
| /k8s/api/serviceaccounts | 44 | 10/10 | 0/0 | 12/5 | 0/0 | 18/6 |
| /k8s/batch/cronjobs | 44 | 7/7 | 0/0 | 10/5 | 0/0 | 16/10 |
| /k8s/apps/deployments | 43 | 10/10 | 0/0 | 14/3 | 0/0 | 18/5 |
| /k8s/autoscaling/horizontalpodautoscalers | 43 | 4/4 | 0/0 | 10/5 | 0/0 | 16/9 |
| /k8s/coordination.k8s.io/leases | 43 | 0/10 | 4/2 | 2/7 | 0/0 | 21/4 |
| /k8s/apps/statefulsets | 41 | 10/10 | 0/0 | 12/3 | 0/0 | 16/7 |
| /k8s/cr/gateway.networking.k8s.io/gateways | 40 | 0/0 | 3/3 | 2/6 | 0/0 | 21/2 |
| /k8s/networking.k8s.io/ingresses | 40 | 3/3 | 0/0 | 7/5 | 0/0 | 18/7 |
| /k8s/api/pods | 39 | 10/10 | 0/0 | 4/6 | 0/0 | 19/7 |
| /k8s/cr/helm.cattle.io/helmcharts | 39 | 0/1 | 0/0 | 2/6 | 0/0 | 21/7 |
| /k8s/gateway.networking.k8s.io/referencegrants | 39 | 0/0 | 3/2 | 2/6 | 0/0 | 21/2 |
| /k8s/policy/poddisruptionbudgets | 39 | 0/5 | 1/4 | 2/6 | 0/0 | 21/2 |
| /k8s/api/secrets | 38 | 10/10 | 0/0 | 4/5 | 0/0 | 20/6 |
| /k8s/cr/gateway.networking.k8s.io/grpcroutes | 38 | 0/0 | 1/3 | 2/6 | 0/0 | 21/2 |
| /k8s/cr/gateway.networking.k8s.io/httproutes | 38 | 0/0 | 1/3 | 2/6 | 0/0 | 21/2 |
| /k8s/cr/k3s.cattle.io/addons | 38 | 0/10 | 0/0 | 2/6 | 0/0 | 21/6 |
| /k8s/apps/daemonsets | 37 | 3/3 | 0/0 | 8/4 | 0/0 | 18/4 |
| /k8s/cr/cert-manager.io/certificaterequests | 37 | 0/1 | 0/0 | 2/6 | 0/0 | 20/6 |
| /k8s/cr/cert-manager.io/certificates | 37 | 0/1 | 0/0 | 2/6 | 0/0 | 20/6 |
| /k8s/cr/gateway.networking.k8s.io/referencegrants | 37 | 0/0 | 1/2 | 2/6 | 0/0 | 21/2 |
| /k8s/cr/gateway.networking.k8s.io/tlsroutes | 37 | 0/0 | 0/3 | 2/6 | 0/0 | 21/2 |
| /k8s/discovery.k8s.io/endpointslices | 37 | 10/10 | 0/0 | 5/6 | 0/0 | 19/4 |
| /k8s/cr/acme.cert-manager.io/challenges | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/acme.cert-manager.io/orders | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/apisix.apache.org/apisixglobalrules | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/apisix.apache.org/apisixpluginconfigs | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/apisix.apache.org/apisixroutes | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/apisix.apache.org/apisixtlses | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/argoproj.io/applications | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/cert-manager.io/issuers | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/gateway.networking.k8s.io/backendtlspolicies | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |
| /k8s/cr/gateway.networking.k8s.io/listenersets | 36 | 0/0 | 0/0 | 2/6 | 0/0 | 21/4 |

## 复刻缺失路由（原版有）

- /k8s/resource-map?clusterId=a2os0vi1dzwg&namespaces=alert-platform,argocd,argus,argus-rpi5,bianque,cert-manager,default,domain-manage,enjoydream,fuxi,kube-node-lease,kube-public,kube-system,kuboard,nfs-provisioner,pigeonbox,rbd-system,rental-platform,vrms,zeus&sources=pods,deployments,statefulsets,daemonsets,replicasets,persistentvolumeclaims,services,ingresses,configmaps,secrets&relCats=owner,selector,reference,rbac,gateway,storage,config

## 复刻多出路由

- /k8s/:clusterId/api/v1/namespaces/:namespace/pods/:name/log
- /k8s/admissionregistration.k8s.io/mutatingwebhookconfigurations/create
- /k8s/admissionregistration.k8s.io/validatingadmissionpolicies/create
- /k8s/admissionregistration.k8s.io/validatingadmissionpolicybindings/create
- /k8s/admissionregistration.k8s.io/validatingwebhookconfigurations/create
- /k8s/api/configmaps/create
- /k8s/api/events/create
- /k8s/api/limitranges/create
- /k8s/api/namespaces/create
- /k8s/api/nodes/create
- /k8s/api/persistentvolumeclaims/create
- /k8s/api/persistentvolumes/create
- /k8s/api/pods/create
- /k8s/api/resourcequotas/create
- /k8s/api/secrets/create
- /k8s/api/serviceaccounts/create
- /k8s/api/services/create
- /k8s/apiextensions.k8s.io/customresourcedefinitions/create
- /k8s/apps/daemonsets/create
- /k8s/apps/deployments/create
- /k8s/apps/statefulsets/create
- /k8s/autoscaling/horizontalpodautoscalers/create
- /k8s/batch/cronjobs/create
- /k8s/batch/jobs/create
- /k8s/coordination.k8s.io/leases/create
- /k8s/discovery.k8s.io/endpointslices/create
- /k8s/flowcontrol.apiserver.k8s.io/flowschemas/create
- /k8s/flowcontrol.apiserver.k8s.io/prioritylevelconfigurations/create
- /k8s/gateway.networking.k8s.io/gatewayclasses/create
- /k8s/gateway.networking.k8s.io/gateways/create
- /k8s/gateway.networking.k8s.io/grpcroutes/create
- /k8s/gateway.networking.k8s.io/httproutes/create
- /k8s/gateway.networking.k8s.io/referencegrants/create
- /k8s/gateway.networking.k8s.io/tcproutes/create
- /k8s/gateway.networking.k8s.io/tlsroutes/create
- /k8s/gateway.networking.k8s.io/udproutes/create
- /k8s/networking.k8s.io/ingressclasses/create
- /k8s/networking.k8s.io/ingresses/create
- /k8s/networking.k8s.io/networkpolicies/create
- /k8s/node.k8s.io/runtimeclasses/create
- /k8s/policy/poddisruptionbudgets/create
- /k8s/rbac.authorization.k8s.io/clusterrolebindings/create
- /k8s/rbac.authorization.k8s.io/clusterroles/create
- /k8s/rbac.authorization.k8s.io/rolebindings/create
- /k8s/rbac.authorization.k8s.io/roles/create
- /k8s/resource-map
- /k8s/resource-map?clusterId=a1epkbpw0buo&namespaces=alert-platform,argocd,argus,argus-rpi5,bianque,cert-manager,default,domain-manage,enjoydream,fuxi,kube-node-lease,kube-public,kube-system,kuboard,nfs-provisioner,pigeonbox,rbd-system,rental-platform,vrms,zeus&sources=pods,deployments,statefulsets,daemonsets,replicasets,persistentvolumeclaims,services,ingresses,configmaps,secrets&relCats=owner,selector,reference,rbac,gateway,storage,config&groupBy=namespace
- /k8s/resource.k8s.io/podschedulingreadiness/create
- /k8s/resource.k8s.io/resourceclaims/create
- /k8s/resource.k8s.io/resourceclaimtemplates/create
- /k8s/resource.k8s.io/resourceslices/create
- /k8s/scheduling.k8s.io/priorityclasses/create
- /k8s/snapshot.storage.k8s.io/volumesnapshotclasses/create
- /k8s/snapshot.storage.k8s.io/volumesnapshots/create
- /k8s/storage.k8s.io/csidrivers/create
- /k8s/storage.k8s.io/csinodes/create
- /k8s/storage.k8s.io/csistoragecapacities/create
- /k8s/storage.k8s.io/storageclasses/create
- /k8s/storage.k8s.io/volumeattachments/create