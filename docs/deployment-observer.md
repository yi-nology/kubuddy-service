# 为多个服务配置只读部署核对

适合发布中心与运维服务核对 Deployment 缓存和运行中的 Pod。每个调用方持有独立的观察凭据。服务端根据凭据固定一个集群、一个命名空间及每个 Deployment 的目标容器。调用方无法通过参数更改这些范围，也无法用该凭据列举集群、读取任意资源或变更计划。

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
      "targets": {"api": "app", "web": "nginx"}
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
- 每条授权最多包含 32 个 Deployment，每个 Deployment 最多返回 100 个 Pod。返回类型仅包含核对字段。缓存时间与 Pod 采样时间相互独立，缺失行代表未知状态。
- 重复的令牌指纹、未知字段、重复字段、无效范围或格式会导致整份策略被拒绝。已过期的合法条目只影响自身。不可通过给同一令牌再配一条记录来扩大它的权限。
- 将服务端策略交给一个统一的配置管理流程。采用数组后，原有只写单个对象的轮换程序会覆盖其余授权，需先升级相应程序。

## 调用方

只向对应后端挂载自己的 `client.json`，文件示例如下。调用方通过既有 NNS 实例访问 `kubuddy-rpc`，默认端口 9091。无需打开 REST 机器凭据开关。凭据不得出现在前端、URL 或日志中。

```json
{"clusterId":"cluster-1","clusterName":"example","token":"<service-a 的完整令牌>"}
```

[Go SDK](https://github.com/yi-nology/kubuddy-sdk/tree/main/go) 发出单页 `ListK8sObjects` 请求。请求只指定集群 ID、`apps`、`deployments`、第一页和每页 32 项。调用方通过本地配置再次检查集群名、命名空间和工作负载。对比结果仅用于诊断，发布审批、操作和回滚由调用方单独控制。

## 轮换和撤销

1. 为同一范围生成新令牌，先把新指纹追加到数组。等所有服务端实例读取到新策略。
2. 更新该调用方的 Secret，确认使用新令牌能够核对原有目标。使用目录挂载，避免 `subPath` 固定旧文件。
3. 从策略删除旧指纹，验证旧凭据被拒绝，其余服务仍可访问各自的范围。紧急撤销可直接删除对应条目。

业务码 `40101` 表示凭据、有效期或策略无效，`40301` 表示方法或请求超出授权，`50001` 表示同步或运行数据不可用。禁止在失败时自动改用权限更大的凭据。
