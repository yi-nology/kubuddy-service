# 为多个服务配置只读部署核对

适合发布中心与运维服务核对 Deployment 缓存和运行中的 Pod。每个调用方持有独立的观察凭据。服务端根据凭据固定一个集群、一个命名空间及每个 Deployment 的目标容器。调用方无法通过参数更改这些范围，也无法用该凭据列举集群、读取任意资源或变更计划。

自 v0.5.3 起，策略可选用 `resources` 把同一观察身份扩展到目标 Deployment 名下的 ReplicaSet、Pod、Event，以及只选择这些 Pod 的 Service。资源树（Deployment → ReplicaSet → Pod）、历史修订、事件与服务入口因此可以从 KuBuddy 读取，不必让只读服务重新绑定集群 RBAC。

## 服务端策略

将 Secret 作为目录只读挂载到 `/var/run/secrets/kubuddy-observer`。服务端每次请求读取 `policy.json`，其中只存令牌指纹、过期时间和授权范围。沿用单个授权对象时文件上限为 8 KiB。自 v0.5.0 起也可使用 1 至 32 项的数组，文件上限为 128 KiB。以下为示意，指纹占位符须替换为真实值。

```json
[
  {
    "tokenSHA256": "<service-a 的令牌摘要>",
    "expires": 1800000000,
    "scope": {
      "clusterId": "cluster-1",
      "apiServer": "https://cluster.example:6443",
      "namespace": "web",
      "targets": {"api": "app", "web": "nginx"},
      "resources": ["replicasets", "pods", "events", "services"]
    }
  },
  {
    "tokenSHA256": "<service-b 的令牌摘要>",
    "expires": 1800000000,
    "scope": {
      "clusterId": "cluster-1",
      "apiServer": "https://cluster.example:6443",
      "namespace": "jobs",
      "targets": {"worker": "worker"}
    }
  }
]
```

- 每个令牌采用 `obs-` 加 16 位小写十六进制随机标识、一个点和 64 位小写十六进制随机秘密。使用密码学安全的随机源。指纹为令牌原始字节的 SHA-256 十六进制值，计算时不含换行。过期时间是 Unix 秒。
- `apiServer` 必须与平台记录完全一致，使用 HTTPS 且通过证书校验。只支持健康的 kubeconfig 导入集群。核对依赖已同步的 Deployment 缓存及服务端对目标命名空间下 ReplicaSet 和 Pod 的只读访问。
- `resources` 可省略。缺省只允许查询 `deployments`（与旧版策略一致）；可选值为 `replicasets`、`pods`、`events`、`services`，`deployments` 写进列表只作显式声明。未知值、重复值或超过五项的列表会让整份策略被拒绝。
- ReplicaSet、Pod、Event 的归属只按 ownerReference / involvedObject 判定：ReplicaSet 必须由目标 Deployment 直接控制，Pod 必须由这些 ReplicaSet 控制，Event 的 involvedObject 必须是 Deployment、ReplicaSet 或 Pod。名字前缀、应用标签与跨命名空间对象一律不算。Event 查询暂不覆盖 Service 对象。
- Service 没有指向 Deployment 的 ownerReference，因此按 Pod 选择器归属。选择器必须非空、命中至少一个属于目标资源树的 live Pod，并且不能命中同命名空间的任何非目标 Pod。空选择器、仅命中其它工作负载的 Service，以及与其它工作负载共享选择器的 Service 都不返回；一个 Service 命中多个已授权目标时在 `deploymentNames` 中列出。Pod 发生变化后，下一次查询会重新判定。
- 扩展查询按 `pageNum` / `pageSize` 分页，`pageSize` 在 1 到 1000 之间，`Total` 是过滤后的总数。`name` 是精确过滤（Event 按 `involvedObject.name`），不是模糊匹配。过滤后总量超过 1000 条按 50001 失败，不返回截断的资源树。分页读取 live 数据，两次请求之间对象可能变化。
- 返回体仍是脱敏视图：ReplicaSet 只含归属、副本数与时间戳；Pod 只含阶段、就绪、重启、节点、目标容器镜像与归属；Event 只含类型、原因、正文（4 KiB 截断）、次数、时间与 involvedObject；Service 只含类型、协议、端口号、名称、归属目标和时间戳。Service 的选择器、ClusterIP、externalIPs 与 targetPort，以及 sidecar、env、volume、secret 引用和原始对象均不外送。
- 每条授权最多包含 32 个 Deployment，每个 Deployment 最多返回 100 个 Pod。返回类型仅包含核对字段。缓存时间与 Pod 采样时间相互独立，缺失行代表未知状态。
- 重复的令牌指纹、未知字段、重复字段、无效范围或格式会导致整份策略被拒绝。已过期的合法条目只影响自身。不可通过给同一令牌再配一条记录来扩大它的权限。
- 将服务端策略交给一个统一的配置管理流程。采用数组后，原有只写单个对象的轮换程序会覆盖其余授权，需先升级相应程序。

## 调用方

只向对应后端挂载自己的 `client.json`，文件示例如下。调用方通过既有 NNS 实例访问 `kubuddy-rpc`，默认端口 9091。无需打开 REST 机器凭据开关。凭据不得出现在前端、URL 或日志中。

```json
{"clusterId":"cluster-1","clusterName":"example","token":"<service-a 的完整令牌>"}
```

[Go SDK](https://github.com/yi-nology/kubuddy-sdk/tree/main/go) 发出 `ListK8sObjects` 请求。Deployment 核对请求指定集群 ID、`apps`、`deployments`、第一页和每页 32 项；资源树按需再发 `apps`/`replicasets`、空组/`pods`、空组/`events`、空组/`services` 请求并按 `Total` 翻页。调用方通过本地配置再次检查集群名、命名空间和工作负载。对比结果仅用于诊断，发布审批、操作和回滚由调用方单独控制。

## 轮换和撤销

1. 为同一范围生成新令牌，先把新指纹追加到数组。等所有服务端实例读取到新策略。
2. 更新该调用方的 Secret，确认使用新令牌能够核对原有目标。使用目录挂载，避免 `subPath` 固定旧文件。
3. 从策略删除旧指纹，验证旧凭据被拒绝，其余服务仍可访问各自的范围。紧急撤销可直接删除对应条目。

业务码 `40101` 表示凭据、有效期或策略无效，`40301` 表示方法或请求超出授权，`50001` 表示同步或运行数据不可用。禁止在失败时自动改用权限更大的凭据。
