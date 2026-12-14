# plan SSE 断点续传协议（issue #28）

> 落点：`/k8s-ws/sse/{clientId}`（WebSocket，端口 19095）。
> 背景单：`kubuddy-service#28`【feat(sse) 变更计划事件补单调序号与断点续传，断连窗口事件当前永久丢失】。

## 为什么需要

平台侧订阅 kubuddy 的变更计划事件时，链路中断（网络抖动、滚动更新、实例切换）后重连，
**中断窗口内的事件永久丢失**，且**没有任何信号**告知平台「你缺了数据」⇒ 平台侧状态可能长期错位。

本协议补三件事：**序号**（判顺序与缺口）、**全局唯一事件 ID**（判同一性，可幂等入库）、**续传**（补发窗口内事件）。

## 帧形态

### 事件帧（`SseEvent`）

在原版帧字段（`scope` / `clusterId` / `namespace` / `apiGroup` / `kind` / `id` / `data` / `arrivalTime`）**之后**
追加两个字段，原版字段的相对顺序与取值完全不变（对拍契约不受影响）：

| 字段 | 类型 | 含义 |
|---|---|---|
| `seq` | int64 | **该 topic 上**的单调递增序号（发布侧分配，从 1 起） |
| `eventId` | string | 事件的**全局唯一**标识（16 字节随机数 hex，跨 topic、跨实例唯一） |

⚠️ 原版 `id`（形如 `plan-{event}-{planId}`）**不唯一**——同一 plan 的同一事件可重复发布
（如多次 `apply_progress`）⇒ 消费侧无法幂等入库。`eventId` 补上这一层：**seq 判顺序与缺口，eventId 判同一性**。

### 补发状态帧（`SseReplayStatus`）

补发**之前**先发一帧状态帧，消费侧据此知道「这次补发有没有缺口」：

```json
{
  "type": "sse_replay_status",
  "topic": "kuboard#default##change-plan",
  "truncated": false,
  "sinceSeq": 1,
  "replayed": 2,
  "fromSeq": 2,
  "toSeq": 3,
  "latestSeq": 3,
  "missingFrom": 0,
  "missingTo": 0
}
```

- `truncated=true` ⇒ `[missingFrom, missingTo]` 区间的 seq **没有**补发（已滚出有界缓冲）
  ⇒ 消费侧应触发一次**全量快照对齐**，而不是继续增量。
- `truncated=false` ⇒ 窗口内事件已全部补齐，可安全继续增量。

## 客户端用法

### 1. 断线重连时携带游标

两种写法等效，**指令里的优先**：

```
# 握手 URL 携带（推荐：客户端只需改 URL）
wss://host:19095/k8s-ws/sse/{clientId}?access_token={JWT}&last_seq=42

# 或订阅指令里显式携带
{"instruction":"subscribe","topics":[{...}],"sinceSeq":42}
```

游标语义 = **「我已收到的最大 seq」**（对齐 MCP 工具面 `planEventLogReplay(planID, sinceSeq)`）。
服务端补发该 topic 上 `seq > 游标` 的事件。

### 2. 订阅后的帧序

```
[sse_replay_status]  ← 补发状态帧（先到，告诉消费侧有无缺口）
[event seq=43]        ← 补发的事件（按 seq 升序）
[event seq=44]
[event seq=45]        ← 补发结束后是实时事件
```

补发期间到达的实时事件**先积压**，补发结束后才冲刷 ⇒ 消费侧看到的 seq **严格递增**，
且「补发与实时重叠的那一条」不会双发（服务端按 topic 的已发水位去重）。

## 约束与限制

| 约束 | 说明 |
|---|---|
| **多副本必须用 Redis 通道** | memory 模式的历史在**进程内** ⇒ 每个副本只有自己那份历史 ⇒ 客户端重连到**另一个**副本时**补不到**事件。Redis 模式的历史在 Redis List（跨实例共享）⇒ 重连到任意副本都能补发同一份。 |
| 内存模式多副本 ⇒ 不可续传 | 同上。单副本部署用 memory 模式无此问题。 |
| 回放缓冲有界 | 每个 topic 保留最近 **512** 条（`defaultSseReplayBuffer`）。超出即滚掉最老的，并在状态帧里**显式告知缺口**。 |
| Redis 故障 ⇒ 该帧无 seq | Redis 不可用时 `INCR` 失败 ⇒ 事件照常发布但**不带 seq**（不编造序号）⇒ 该帧不可续传，失败必告警。 |
| 通道内不跨实例 | memory 通道的事件不跨实例（仅本机）。需要跨实例消费 ⇒ 用 Redis 通道。 |
| owner 过滤 | 补发路径与实时路径**同一套** owner 过滤（只有属主收得到自己的事件）。 |
| 主端口路由 | 不变。本协议只在 19095 端口，**不新增主端口路径**（对拍契约零影响）。 |

## 配置

| 项 | 取值 | 说明 |
|---|---|---|
| 缓存 provider | `redis` / 非 `redis` | 决定通道与历史存储位置（见上表） |
| 回放缓冲条数 | 512（代码常量） | 每 topic 的历史条数上限 |

## 验证

- 单测：`biz/service/sse_resume_test.go`
  （seq 单调 + eventId 唯一 / 断点续传 / 缺口区间 / 不双发 / owner 过滤）
- 既有 SSE handler 回归：`biz/service/sse_ws_handler_test.go`
