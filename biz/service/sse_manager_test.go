package service

// plan SSE 通道单测（ISSUE-049 L4 后半）：
//
//   - topic 名拼接（SseTopicUtils 等价 + 两侧默认值差异说明）
//   - manager 生命周期（注册/订阅/退订/断开清理/计数）
//   - 事件路由与 owner 过滤（原版 SseManager.send 的 userId 分支）
//   - 出站帧格式（字段序/omitempty=NON_NULL/日期布局）
//   - 入站指令解析（SseChannelCommand 三分支 + 首字符 '{' 判定）

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEmitter 记录收到的事件帧。
type fakeEmitter struct {
	userID string
	mu     sync.Mutex
	got    []SseEvent
}

func (f *fakeEmitter) UserID() string { return f.userID }

func (f *fakeEmitter) SendEvent(e SseEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, e)
}

func (f *fakeEmitter) events() []SseEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SseEvent(nil), f.got...)
}

// planTopic 是 plan 事件的订阅 topic 键（发布方与订阅方同一函数 ⇒ 自洽）。
func planTopic() string {
	return sseTopicNameOf(SseTopicName{
		Scope: "kuboard", ClusterID: "default", Kind: planSseTopicKind,
	})
}

func TestSseTopicNameFormat(t *testing.T) {
	// 对齐 SseTopicUtils：五段四井号、各段 null ⇒ 空串
	// （原版 clusterId==null ? "" : ...；namespace/apiGroup 空 ⇒ 相邻井号相连）。
	got := sseTopicNameOf(SseTopicName{Scope: "kuboard", ClusterID: "default", Kind: "change-plan"})
	if want := "kuboard#default###change-plan"; got != want {
		t.Fatalf("topic = %q, want %q", got, want)
	}
	// 全空段也按 5 段拼（原版无长度校验）。
	if got := sseTopicNameOf(SseTopicName{}); got != "####" {
		t.Fatalf("空 topic = %q, want %q", got, "####")
	}
	// 前端 sse.js 的 getTopicName 用不同默认值（clusterId/namespace 缺省
	// "default"、apiGroup 缺省 ""）——只影响浏览器本地端口分发，与服务端
	// 键无关；这里钉住服务端键 = 发布/订阅两侧一致即可。
	if !strings.HasPrefix(planTopic(), "kuboard#default#") {
		t.Fatalf("plan topic 键异常: %q", planTopic())
	}
}

func TestSseManagerLifecycleAndCounts(t *testing.T) {
	m := NewSseManager()
	e := &fakeEmitter{userID: "u1"}
	m.RegisterEmitter("c1", e)
	if got := m.ActiveConnectionCount(); got != 1 {
		t.Fatalf("连接数 = %d, want 1", got)
	}

	m.AddEmitter("c1", planTopic(), e)
	m.AddEmitter("c1", "other#topic", e)
	if got := m.ActiveSubscriptionCount(); got != 2 {
		t.Fatalf("订阅数 = %d, want 2", got)
	}

	// 退订：topic 桶空了连桶一起删（对齐 removeEmitterFromTopic）。
	m.RemoveEmitterFromTopic("c1", planTopic())
	if got := m.ActiveSubscriptionCount(); got != 1 {
		t.Fatalf("退订后订阅数 = %d, want 1", got)
	}

	// 断开：注册表 + 全部 topic 一并清理（对齐 removeEmitter）。
	m.RemoveEmitter("c1", "test")
	if got := m.ActiveConnectionCount(); got != 0 || m.ActiveSubscriptionCount() != 0 {
		t.Fatalf("断开后 conn=%d subs=%d, want 0/0",
			m.ActiveConnectionCount(), m.ActiveSubscriptionCount())
	}

	// 重复退订 / 未知 topic：静默 no-op（原版 debug 分支）。
	m.RemoveEmitterFromTopic("c1", planTopic())
	m.RemoveEmitter("c1", "again")
	if got := m.ActiveConnectionCount(); got != 0 {
		t.Fatalf("重复清理后连接数 = %d, want 0", got)
	}
}

func TestSseManagerRoutesByTopic(t *testing.T) {
	m := NewSseManager()
	sub := &fakeEmitter{userID: "u1"}
	other := &fakeEmitter{userID: "u1"}
	m.RegisterEmitter("c1", sub)
	m.RegisterEmitter("c2", other)
	m.AddEmitter("c1", planTopic(), sub)
	m.AddEmitter("c2", "noise#x##", other)

	topic := SseTopicName{Scope: "kuboard", ClusterID: "default", Kind: "change-plan"}
	m.Send(SseEvent{SseTopicName: topic, ID: "plan-approved-p1"})
	if got := sub.events(); len(got) != 1 || got[0].ID != "plan-approved-p1" {
		t.Fatalf("订阅者收到 %d 帧 (%+v), want 1 帧 plan-approved-p1", len(got), got)
	}
	if got := other.events(); len(got) != 0 {
		t.Fatalf("非订阅者收到 %d 帧, want 0", len(got))
	}

	// 无订阅者的 topic：静默（原版空集合遍历）。
	ghost := SseTopicName{Scope: "ghost"}
	m.Send(SseEvent{SseTopicName: ghost})
}

func TestSseManagerOwnerFilter(t *testing.T) {
	owner := &fakeEmitter{userID: "u1"}
	stranger := &fakeEmitter{userID: "u2"}
	m := NewSseManager()
	m.RegisterEmitter("c1", owner)
	m.RegisterEmitter("c2", stranger)
	m.AddEmitter("c1", planTopic(), owner)
	m.AddEmitter("c2", planTopic(), stranger)

	topic := SseTopicName{Scope: "kuboard", ClusterID: "default", Kind: "change-plan"}
	evt := func(data any) SseEvent {
		return SseEvent{SseTopicName: topic, Data: data}
	}

	// data.userId = u1 ⇒ 只有属主收到（原版 ownerUid 分支）。
	m.Send(evt(planSseData{Type: "plan_changed", UserID: "u1"}))
	if got := owner.events(); len(got) != 1 {
		t.Fatalf("属主收到 %d 帧, want 1", len(got))
	}
	if got := stranger.events(); len(got) != 0 {
		t.Fatalf("非属主收到 %d 帧, want 0", len(got))
	}

	// 空 userId ⇒ 不过滤（原版 isEmpty 不进 owner 分支）：双方都收。
	m.Send(evt(planSseData{Type: "plan_changed", UserID: ""}))
	if got := owner.events(); len(got) != 2 {
		t.Fatalf("空 owner 后属主收到 %d 帧, want 2", len(got))
	}
	if got := stranger.events(); len(got) != 1 {
		t.Fatalf("空 owner 后非属主收到 %d 帧, want 1", len(got))
	}
}

func TestSseEventFrameFormat(t *testing.T) {
	topic := SseTopicName{Scope: "kuboard", ClusterID: "default", Kind: "change-plan"}
	ev := SseEvent{
		SseTopicName: topic,
		ID:           "plan-approved-p1",
		Data: planSseData{
			Type: "plan_changed", Event: "approved", PlanID: "p1",
			Status: "APPROVED", UserID: "u1",
		},
		ArrivalTime: nowSseArrivalTime(),
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal 失败: %v", err)
	}
	s := string(raw)

	// 字段序对齐原版（父类 topic 字段先行 → id → data → arrivalTime）。
	wantPrefix := `{"scope":"kuboard","clusterId":"default","kind":"change-plan","id":"plan-approved-p1","data":{`
	if !strings.HasPrefix(s, wantPrefix) {
		t.Fatalf("帧前缀 = %s, want %s", s[:min(len(s), len(wantPrefix)+8)], wantPrefix)
	}
	// NON_NULL 等价：namespace/apiGroup 空 ⇒ 不进帧（首字符仍是 '{' + '"'，
	// 前端 onmessage 的 indexOf('{"') == 0 判定依赖这一点）。
	if strings.Contains(s, "namespace") || strings.Contains(s, "apiGroup") {
		t.Fatalf("空 topic 段不应进帧: %s", s)
	}
	// data 字段序 = 原版 LinkedHashMap 插入序。
	keys := []string{`"type":`, `"event":`, `"planId":`, `"status":`, `"userId":`}
	dataIdx := strings.Index(s, `"data":{`)
	prev := -1
	for _, key := range keys {
		idx := strings.Index(s[dataIdx:], key)
		if idx < 0 {
			t.Fatalf("data 缺少 %s: %s", key, s)
		}
		if idx < prev {
			t.Fatalf("data 字段序错乱（%s 提前）: %s", key, s)
		}
		prev = idx
	}
	// 日期布局 = yyyy-MM-dd'T'HH:mm:ss.SSSXXX（Asia/Shanghai ⇒ +08:00）。
	if _, err := time.Parse("2006-01-02T15:04:05.000-07:00", ev.ArrivalTime); err != nil {
		t.Fatalf("arrivalTime 布局不符 %q: %v", ev.ArrivalTime, err)
	}
	if !strings.HasSuffix(ev.ArrivalTime, "+08:00") {
		t.Fatalf("arrivalTime 时区 = %q, want +08:00", ev.ArrivalTime)
	}
}

func TestSseChannelCommandParse(t *testing.T) {
	// 心跳（前端 10s 发一次的最小帧）。
	var cmd SseChannelCommand
	if err := json.Unmarshal([]byte(`{"instruction":"heartbeat"}`), &cmd); err != nil {
		t.Fatalf("heartbeat 解析失败: %v", err)
	}
	if cmd.Instruction != "heartbeat" || len(cmd.Topics) != 0 {
		t.Fatalf("heartbeat cmd = %+v", cmd)
	}

	// 订阅：topics 逐段还原（前端 sse.js subscribeTopics 形态）。
	sub := `{"instruction":"subscribe","topics":[{"scope":"kuboard","clusterId":"default","kind":"change-plan"}]}`
	if err := json.Unmarshal([]byte(sub), &cmd); err != nil {
		t.Fatalf("subscribe 解析失败: %v", err)
	}
	if cmd.Instruction != "subscribe" || len(cmd.Topics) != 1 {
		t.Fatalf("subscribe cmd = %+v", cmd)
	}
	if got := sseTopicNameOf(cmd.Topics[0]); got != planTopic() {
		t.Fatalf("订阅 topic = %q, want %q", got, planTopic())
	}

	// 退订。
	unsub := `{"instruction":"unsubscribe","topics":[{"scope":"kuboard","kind":"change-plan"}]}`
	if err := json.Unmarshal([]byte(unsub), &cmd); err != nil {
		t.Fatalf("unsubscribe 解析失败: %v", err)
	}
	if cmd.Instruction != "unsubscribe" || len(cmd.Topics) != 1 {
		t.Fatalf("unsubscribe cmd = %+v", cmd)
	}
}
