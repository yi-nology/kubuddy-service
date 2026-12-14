# 现网事故与处置：rpi5-022 宕机致 kubuddy-service 不可调度（2026-12-14）

## 一句话

rpi5-022 整机失联 ⇒ `kuboard-app-v2`（local-path RWO）的 PV node affinity 把卷钉死在该节点
⇒ 新 Pod 调度不上（`6 node(s) didn't match PersistentVolume's node affinity`）、旧 Pod 卡
`Terminating` 不释放卷 ⇒ **kubuddy-service 完全不可用**。已换卷迁移恢复，现役卷 = `kuboard-app-v3`（rpi5-023）。

## 时间线

| 时刻 | 事件 |
|---|---|
| 2026-12-14 06:32:40Z | rpi5-022 节点 `Ready=Unknown (NodeStatusUnknown)`（整机失联，跳板 ping 100% 丢包、SSH 不通） |
| 2026-12-14 06:38:10Z | 旧 Pod `kubuddy-service-dc8f69889-d5qtn` 进入 Terminating 不退出 |
| 2026-12-14 09:47+08 | 发版 v0.3.7（rollout restart）⇒ 新 Pod `gdpvr` 调度失败 Pending |
| 2026-12-14 16:2x | 本轮处置：新建卷迁移到 rpi5-023、切 Deployment、清理 |

## 根因链

```
rpi5-022 整机失联
  └─ local-path PV 的 nodeAffinity: kubernetes.io/hostname In [rpi5-022]
       └─ kuboard-app-v2 (RWO) 只能被该节点的 Pod 挂载
            ├─ 旧 Pod 卡 Terminating（节点没了，kubelet 不在，无法优雅退出）
            └─ 新 Pod: 6 个节点不匹配 affinity + 1 个节点 taint ⇒ Pending forever
```

Deployment 本身没有 nodeSelector（约束全在 PVC 的 PV affinity 上）。

## 为什么难自动恢复

- local-path 是 `WaitForFirstConsumer` + `reclaimPolicy: Delete`：卷在首次被调度到某节点时
  才绑定，之后 PV 的 node affinity 固定 ⇒ **换节点必须换卷**。
- 旧 Pod 在失联节点上卡 Terminating ⇒ 卷不释放（允许挂载的节点只有一个）。
- 节点回来之前无解：卷数据在宕机节点本地盘上，不可远程读取（local-path 非网络存储）。

## 处置（已生效，含复验）

1. 新建 PVC `kuboard-app-v3`（local-path 1Gi），用临时种子 Pod 绑到健康节点 **rpi5-023**；
2. 重新灌入卷内容：`public/`（前端 dist）+ `conf/config.yaml` + `certs/ca-certificates.crt`
   （镜像形态下二进制在镜像里，卷只需这三样；种子内容 index.html sha256 与本地逐字一致）；
3. Deployment `volumes[0]` 改指 `kuboard-app-v3` ⇒ 新 Pod 调度到 rpi5-023；
4. 清理：删 CrashLoop 的探针 Pod、强删死节点上卡 Terminating 的旧 Pod、删临时 probe 卷；
5. 清单对齐：`10-kuboard-image.yaml.tmpl` / `10-kuboard.yaml` 卷名 → v3、bundle 清单
   **移除 nodeSelector**（钉死 hostname 会与 PV 亲和冲突 ⇒ Pod 永远 Pending）；
   顺带修 tmpl 的 `accessMode:`（单数、非合法字段 ⇒ kubectl 校验拒绝，模板从未能被 apply）。

### 复验（真实入口，全部通过）

- `search` / `cluster-cache` 列表 / `node-summary` / `login-menu` / `/` —— 全部 200；
- `search` 的 7 组 `total` 与现网 MySQL 直查真值逐项一致；
- Service endpoints 已指向新 Pod，Pod 0 重启。

## 遗留与根治建议（未做）

1. **旧卷 `kuboard-app-v2` 仍 Bound**（PV 钉死节点、无工作负载引用）：等 rpi5-022 恢复后
   删除 PVC 让 local-path provisioner 清理该节点目录；节点不回来则永远留在 Released/Bound 态，
   不影响服务。
2. **根治方向**：应用卷改用 `nfs-client`（集群内已有该 StorageClass，Immediate 绑定、多节点可挂）
   ⇒ 节点宕机不再阻塞调度与卷释放。local-path 的「卷钉节点」是单节点故障的放大器。
3. **同型事故已第三次**：rpi5-021 宕机（v1 卷）、rpi5-022 宕机（v2 卷，本次）、
   2026-12-11 报告也记过 v2 的 RWO 风险 ⇒ 每次换卷救火不是终局，建议按 (2) 根治。