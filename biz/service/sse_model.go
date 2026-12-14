package service

// plan SSE 通道的帧模型（ISSUE-049 L4 后半），逐字对齐原版：
//
//	cn.kuboard.sse.model.{SseTopicName, SseEvent, SseChannelCommand}
//	cn.kuboard.sse.SseTopicUtils
//
// 协议事实（原版 SseWebSocket.java + 前端 frontend/dist/sse.js 实证）：
//
//	传输是 **WebSocket**（@ServerEndpoint "/k8s-ws/sse/{clientId}"）而非 SSE-over-HTTP；
//	浏览器 TEXT 帧 = JSON，入站 SseChannelCommand（heartbeat/subscribe/unsubscribe），
//	出站 SseEvent（topic 字段 + id + data + arrivalTime）。
//
// 序列化对齐 KbObjectMapper.writeObjectAsString：
//
//	Include.NON_NULL ⇒ null/空字段省略（json omitempty 等价）；
//	日期 "yyyy-MM-dd'T'HH:mm:ss.SSSXXX" + Asia/Shanghai ⇒ 2026-11-22T18:01:00.000+08:00。

import (
	"fmt"
	"time"
)

// sseEventTimeLayout 对齐原版 SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss.SSSXXX")：
// Go 的 "-07:00" 即 ISO8601 的 +HH:MM 形态（XXX），".000" 毫秒定宽。
const sseEventTimeLayout = "2006-01-02T15:04:05.000-07:00"

// sseLocation 对齐原版 sdf.setTimeZone(Asia/Shanghai)：时间戳按上海时区渲染。
var sseLocation = time.FixedZone("Asia/Shanghai", 8*3600)

// SseTopicName 对齐原版 SseTopicName（SseEvent 的父类字段）。
// omitempty 对齐 NON_NULL：null 字段不进帧（前端 onmessage 只认 '{"' 开头的帧）。
type SseTopicName struct {
	Scope     string `json:"scope,omitempty"`
	ClusterID string `json:"clusterId,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	APIGroup  string `json:"apiGroup,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

// SseEvent 对齐原版 SseEvent：内嵌 topic 字段在前（原版 Jackson 父类字段先行），
// 再是 id/data/arrivalTime——字段顺序与原版帧一致。
//
// ⚠️ 扩展（issue #28 断点续传）：新增 seq / eventId 两个字段，**追加在原版
// 字段之后** ⇒ 原版字段的相对顺序与取值完全不变（对拍契约不受影响），
// 且扩展字段 omitempty（seq=0 / eventId 空时不进帧）。
type SseEvent struct {
	SseTopicName
	ID          string `json:"id,omitempty"`
	Data        any    `json:"data,omitempty"`
	ArrivalTime string `json:"arrivalTime,omitempty"`
	// Seq 是该 topic 上的单调递增序号（per-topic，**发布侧**分配）。
	//
	// 用途：客户端重连时携带游标 ⇒ 服务端补发中断窗口内的事件。
	// 语义对齐 MCP 工具面的 planEventLogReplay(planID, sinceSeq)。
	Seq int64 `json:"seq,omitempty"`
	// EventID 是事件的**全局唯一**标识（跨 topic、跨实例唯一）。
	//
	// 为什么要它：原版 id = "plan-{event}-{planId}" **不唯一**——同一 plan 的
	// 同一事件可重复发布（如多次 apply_progress）⇒ 消费侧无法幂等入库。
	// EventID 由发布侧生成（16 字节随机数的 hex），与 seq 互补：
	// seq 判**顺序与缺口**，eventId 判**同一性**。
	EventID string `json:"eventId,omitempty"`
}

// SseChannelCommand 对齐原版 SseChannelCommand（浏览器入站指令）。
type SseChannelCommand struct {
	Instruction string         `json:"instruction"`
	Topics      []SseTopicName `json:"topics"`
	// SinceSeq 是客户端在该 topic 上已收到的最大序号（断点续传游标）。
	//
	// 语义对齐 MCP 工具面 planEventLogReplay(planID, sinceSeq)：服务端补发
	// seq > sinceSeq 的事件。指针形态 ⇒ 能区分「未携带」与「显式携带 0
	// （= 从头重放）」两种语义。
	SinceSeq *int64 `json:"sinceSeq,omitempty"`
}

// sseTopicNameOf 对齐 SseTopicUtils.getTopicName：各段 null ⇒ 空串后按 # 拼接。
//
// 服务端两侧（订阅与发布）都用本函数 ⇒ 路由必然自洽。注意前端 sse.js 的
// getTopicName 用不同的默认值（clusterId/namespace 缺省 "default"），但那只影响
// 浏览器本地的端口分发，与服务端 topic 键无关——两侧各自自洽即可。
func sseTopicNameOf(t SseTopicName) string {
	return t.Scope + "#" + t.ClusterID + "#" + t.Namespace + "#" + t.APIGroup + "#" + t.Kind
}

// sseTopicNameOfEvent 发布侧取事件自身的 topic 段。
func sseTopicNameOfEvent(e SseEvent) string {
	return sseTopicNameOf(e.SseTopicName)
}

// sseReplayStatusType 是补发状态帧的 type 值。
//
// 它**不是** SseEvent 帧：SseEvent 是「一条事件」，补发状态帧是「这次补发的
// 元信息」（有无缺口、缺口区间、补了几条）⇒ 单独一个类型，消费侧按 type 分流。
const sseReplayStatusType = "sse_replay_status"

// SseReplayStatus 是补发状态控制帧（issue #28 需求 3：回放缓冲有界时必须
// **显式告知**缺口，否则消费侧无从判断自己缺了数据 ⇒ 只能静默错位）。
//
// 缺口语义：Truncated=true ⇒ [MissingFrom, MissingTo] 区间的 seq **没有**
// 补发（已滚出有界缓冲）⇒ 消费侧应触发一次全量快照对齐，而不是继续增量。
type SseReplayStatus struct {
	Type      string `json:"type"`
	Topic     string `json:"topic"`
	Truncated bool   `json:"truncated"`
	SinceSeq  int64  `json:"sinceSeq"`
	Replayed  int    `json:"replayed"`
	FromSeq   int64  `json:"fromSeq"`
	ToSeq     int64  `json:"toSeq"`
	LatestSeq int64  `json:"latestSeq"`
	// MissingFrom/MissingTo 是缺口区间（Truncated=true 时有效，否则均为 0）。
	MissingFrom int64 `json:"missingFrom"`
	MissingTo   int64 `json:"missingTo"`
}

// sseEventOwner 取事件 data 里的 owner（userId）。
//
// 两种形态都要认：① 发布侧的结构体（实现 sseOwnerData）；② 反序列化后的
// map[string]any（Redis 通道 / 历史回放路径拿到的都是这个形态）。
//
// ⚠️ 为什么不只认接口形态：只认 sseOwnerData ⇒ Redis 通道与回放路径的
// owner 过滤**静默失效**（事件会推给非属主连接）。
func sseEventOwner(data any) string {
	switch v := data.(type) {
	case sseOwnerData:
		return v.OwnerUID()
	case map[string]any:
		if s, ok := v["userId"].(string); ok {
			return s
		}
	}
	return ""
}

// nowSseArrivalTime 生成 arrivalTime 帧值（上海时区、毫秒定宽）。
func nowSseArrivalTime() string {
	return time.Now().In(sseLocation).Format(sseEventTimeLayout)
}

// sseLogTopic 是原版 ChangePlanSseNotifier 调试日志里的 topic 展示形态
// （"kuboard/default/change-plan" 段拼接），仅用于日志。
func sseLogTopic(t SseTopicName) string {
	return fmt.Sprintf("%s/%s/%s", t.Scope, t.ClusterID, t.Kind)
}
