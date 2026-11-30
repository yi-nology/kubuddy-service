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
type SseEvent struct {
	SseTopicName
	ID          string `json:"id,omitempty"`
	Data        any    `json:"data,omitempty"`
	ArrivalTime string `json:"arrivalTime,omitempty"`
}

// SseChannelCommand 对齐原版 SseChannelCommand（浏览器入站指令）。
type SseChannelCommand struct {
	Instruction string         `json:"instruction"`
	Topics      []SseTopicName `json:"topics"`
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

// nowSseArrivalTime 生成 arrivalTime 帧值（上海时区、毫秒定宽）。
func nowSseArrivalTime() string {
	return time.Now().In(sseLocation).Format(sseEventTimeLayout)
}

// sseLogTopic 是原版 ChangePlanSseNotifier 调试日志里的 topic 展示形态
// （"kuboard/default/change-plan" 段拼接），仅用于日志。
func sseLogTopic(t SseTopicName) string {
	return fmt.Sprintf("%s/%s/%s", t.Scope, t.ClusterID, t.Kind)
}
