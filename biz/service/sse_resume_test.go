package service

// 断点续传（issue #28）的回归测试。
//
// 判据（对应 issue #28 的五项需求）：
//
//	① seq 单调递增 + eventId 全局唯一（消费侧可幂等入库）；
//	② 重连带游标 ⇒ 补发中断窗口内的事件（语义对齐 MCP 面 planEventLogReplay）；
//	③ 回放缓冲有界 ⇒ **显式**告知缺口区间（truncated + missingFrom/missingTo）；
//	④ 补发与实时重叠的那一条**不双发**（按 topic 的已发水位去重）；
//	⑤ owner 过滤在补发路径同样生效（只补发属主自己的事件）。
//
// 不依赖外部数据库/Redis：沿用 sse_ws_handler_test.go 的内存假库脚手架，
// SSE 用 memory 模式（进程内历史）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// sseTestTopic 是 plan 事件 topic（对齐 change_plan_sse_notifier.go 的口径）。
func sseTestTopic() SseTopicName {
	return SseTopicName{
		Scope:     "kuboard",
		ClusterID: planSseTopicClusterID,
		Kind:      planSseTopicKind,
	}
}

// sseTestPublisher 构造一个历史容量可控的 memory 发布者（挂到指定 manager）。
func sseTestPublisher(mgr *SseManager, capacity int) *MemorySsePublisher {
	pub := &MemorySsePublisher{
		listener: NewMemorySseListener(mgr),
		history:  newMemorySseHistory(capacity),
	}
	return pub
}

// sseTestEvent 构造一条带 owner 的 plan 事件。
func sseTestEvent(owner, event, planID string) SseEvent {
	return SseEvent{
		SseTopicName: sseTestTopic(),
		ID:           "plan-" + event + "-" + planID,
		Data: planSseData{
			Type:   "plan_changed",
			Event:  event,
			PlanID: planID,
			Status: "APPROVED",
			UserID: owner,
		},
		ArrivalTime: nowSseArrivalTime(),
	}
}

// ① seq 单调递增 + eventId 全局唯一。
func TestSsePublisherAssignsMonotonicSeqAndUniqueEventID(t *testing.T) {
	mgr := NewSseManager()
	pub := sseTestPublisher(mgr, 64)
	t.Cleanup(func() { pub.listener.Close() })

	topic := sseTestTopic()
	for i := range 5 {
		pub.Send(sseTestEvent("u-sse", "approved", "p1"))
		_ = i
	}
	events, status := pub.Replay(sseTopicNameOf(topic), 0)
	if len(events) != 5 {
		t.Fatalf("历史应保留 5 条，实际 %d 条", len(events))
	}
	if status.LatestSeq != 5 {
		t.Fatalf("最新序号应为 5，实际 %d", status.LatestSeq)
	}
	ids := map[string]bool{}
	for i, e := range events {
		if want := int64(i + 1); e.Seq != want {
			t.Fatalf("第 %d 条序号应为 %d，实际 %d", i, want, e.Seq)
		}
		if e.EventID == "" {
			t.Fatalf("第 %d 条缺少 eventId（消费侧无法幂等入库）", i)
		}
		if ids[e.EventID] {
			t.Fatalf("eventId 重复：%s", e.EventID)
		}
		ids[e.EventID] = true
	}
}

// ③ 缓冲滚动 ⇒ 缺口必须被显式报出（区间准确）。
func TestSseReplayReportsGapRangeWhenBufferRolledOver(t *testing.T) {
	mgr := NewSseManager()
	pub := sseTestPublisher(mgr, 2)
	t.Cleanup(func() { pub.listener.Close() })

	for range 5 {
		pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	}
	events, status := pub.Replay(sseTopicNameOf(sseTestTopic()), 1)
	if !status.Truncated {
		t.Fatalf("缓冲只留 2 条却未报缺口：status=%+v", status)
	}
	if status.MissingFrom != 2 || status.MissingTo != 3 {
		t.Fatalf("缺口区间应为 [2,3]，实际 [%d,%d]", status.MissingFrom, status.MissingTo)
	}
	if len(events) != 2 {
		t.Fatalf("应补发 2 条，实际 %d 条", len(events))
	}
	if events[0].Seq != 4 || events[1].Seq != 5 {
		t.Fatalf("补发的应是 seq 4/5，实际 %d/%d", events[0].Seq, events[1].Seq)
	}
}

// 游标正好在缓冲边界 ⇒ 不报缺口（无假缺口）。
func TestSseReplayNoGapWhenCursorAtBufferEdge(t *testing.T) {
	mgr := NewSseManager()
	pub := sseTestPublisher(mgr, 2)
	t.Cleanup(func() { pub.listener.Close() })

	for range 5 {
		pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	}
	_, status := pub.Replay(sseTopicNameOf(sseTestTopic()), 3)
	if status.Truncated {
		t.Fatalf("游标 3 紧邻缓冲最老 4，不应报缺口：status=%+v", status)
	}
	if status.Replayed != 2 {
		t.Fatalf("应补发 2 条，实际 %d", status.Replayed)
	}
}

// sseResumeFixture 装配一个可发 SSE 的服务集合（memory 通道 + 回放源）。
func sseResumeFixture(t *testing.T, capacity int) (*Services, *MemorySsePublisher) {
	t.Helper()
	cf := newWSClusterFixture(t)
	fake := &wsFakeDB{clusterID: cf.clusterID}
	svc := wsTestServices(t, fake)
	svc.sseManager = NewSseManager()
	pub := sseTestPublisher(svc.sseManager, capacity)
	svc.planSse = NewChangePlanSseNotifier(pub)
	svc.sseReplay = pub
	t.Cleanup(func() { pub.listener.Close() })
	return svc, pub
}

// sseDialResume 连上 SSE 端点并订阅 plan topic（可带续传游标）。
func sseDialResume(t *testing.T, svc *Services, clientID, token string, lastSeq int64) *websocket.Conn {
	t.Helper()
	mux := http.NewServeMux()
	svc.registerSseRoute(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	u := wsSSEURL(ts.URL, clientID, token)
	if lastSeq > 0 {
		u += "&last_seq=" + strconv.FormatInt(lastSeq, 10)
	}
	conn, resp, err := websocket.DefaultDialer.Dial(u, nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("握手应成功: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// sseSubscribe 发送订阅指令（可带续传游标）。
func sseSubscribe(t *testing.T, conn *websocket.Conn, sinceSeq *int64) {
	t.Helper()
	cmd := map[string]any{
		"instruction": "subscribe",
		"topics": []map[string]any{{
			"scope":     "kuboard",
			"clusterId": planSseTopicClusterID,
			"kind":      planSseTopicKind,
		}},
	}
	if sinceSeq != nil {
		cmd["sinceSeq"] = *sinceSeq
	}
	buf, err := json.Marshal(cmd)
	if err != nil {
		t.Fatalf("指令序列化失败: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, buf); err != nil {
		t.Fatalf("写订阅指令失败: %v", err)
	}
}

// sseReadFrame 读一帧并解析成 map（不判类型）。
func sseReadFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("读帧失败: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("帧解析失败: %v (%s)", err, string(data))
	}
	return out
}

// ② 重连带游标 ⇒ 补发中断窗口内的事件（handler 级端到端）。
func TestSSEWSResumeWithCursor_ReplaysMissedEvents(t *testing.T) {
	svc, pub := sseResumeFixture(t, 64)
	kp := wsTestKeyPair(t)
	token := wsTestToken(t, kp, "u-sse")

	// 断连窗口内发布 3 条（此时无人订阅 ⇒ 只进历史）。
	for range 3 {
		pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	}

	conn := sseDialResume(t, svc, "c-resume", token, 1)
	sseSubscribe(t, conn, nil) // 未显式带 sinceSeq ⇒ 用握手 query 的 last_seq=1

	// 第一帧必须是补发状态帧（显式告知有无缺口）。
	frame := sseReadFrame(t, conn)
	if frame["type"] != sseReplayStatusType {
		t.Fatalf("首帧应为补发状态帧，实际 type=%v", frame["type"])
	}
	if trunc, _ := frame["truncated"].(bool); trunc {
		t.Fatalf("缓冲未滚动，不应报缺口：%v", frame)
	}
	if replayed, _ := frame["replayed"].(float64); replayed != 2 {
		t.Fatalf("应补发 2 条，实际 %v", frame["replayed"])
	}

	// 随后两帧是补发的事件（seq 2 / 3）。
	for _, want := range []float64{2, 3} {
		ev := sseReadFrame(t, conn)
		got, _ := ev["seq"].(float64)
		if got != want {
			t.Fatalf("补发事件序号应为 %v，实际 %v", want, got)
		}
		if ev["eventId"] == nil || ev["eventId"] == "" {
			t.Fatalf("补发事件缺少 eventId：%v", ev)
		}
	}
}

// ② 订阅指令显式带 sinceSeq ⇒ 以指令为准（覆盖握手游标）。
func TestSSEWSResumeUsesCommandCursor(t *testing.T) {
	svc, pub := sseResumeFixture(t, 64)
	kp := wsTestKeyPair(t)
	token := wsTestToken(t, kp, "u-sse")

	for range 3 {
		pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	}

	conn := sseDialResume(t, svc, "c-cmd", token, 0)
	since := int64(2)
	sseSubscribe(t, conn, &since)

	frame := sseReadFrame(t, conn)
	if frame["type"] != sseReplayStatusType {
		t.Fatalf("首帧应为补发状态帧，实际 type=%v", frame["type"])
	}
	if replayed, _ := frame["replayed"].(float64); replayed != 1 {
		t.Fatalf("游标 2 应只补发 1 条，实际 %v", frame["replayed"])
	}
	ev := sseReadFrame(t, conn)
	if got, _ := ev["seq"].(float64); got != 3 {
		t.Fatalf("补发事件序号应为 3，实际 %v", got)
	}
}

// ③ 缓冲滚动 ⇒ 状态帧显式带缺口区间。
func TestSSEWSResumeReportsGapToClient(t *testing.T) {
	svc, pub := sseResumeFixture(t, 2)
	kp := wsTestKeyPair(t)
	token := wsTestToken(t, kp, "u-sse")

	for range 5 {
		pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	}

	conn := sseDialResume(t, svc, "c-gap", token, 1)
	sseSubscribe(t, conn, nil)

	frame := sseReadFrame(t, conn)
	if frame["type"] != sseReplayStatusType {
		t.Fatalf("首帧应为补发状态帧，实际 type=%v", frame["type"])
	}
	if trunc, _ := frame["truncated"].(bool); !trunc {
		t.Fatalf("缓冲滚动应报缺口：%v", frame)
	}
	from, _ := frame["missingFrom"].(float64)
	to, _ := frame["missingTo"].(float64)
	if from != 2 || to != 3 {
		t.Fatalf("缺口区间应为 [2,3]，实际 [%v,%v]", from, to)
	}
}

// ④ 补发与实时重叠 ⇒ 不双发（已发水位去重）。
func TestSSEWSResumeDoesNotDuplicateAlreadyDeliveredEvent(t *testing.T) {
	svc, pub := sseResumeFixture(t, 64)
	kp := wsTestKeyPair(t)
	token := wsTestToken(t, kp, "u-sse")

	conn := sseDialResume(t, svc, "c-dup", token, 0)
	sseSubscribe(t, conn, nil)
	// 等订阅**真正生效**再发布：订阅指令是服务端读循环异步处理的，
	// 不等就会在订阅入表前发布 ⇒ 事件路由不到本连接（测的是竞态不是续传）。
	wsWaitFor(t, "订阅生效", 3*time.Second, func() bool {
		return svc.sseManager.ActiveSubscriptionCount() == 1
	})

	// 先实时收两条（seq 1 / 2）。
	pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	pub.Send(sseTestEvent("u-sse", "approved", "p1"))
	first := sseReadFrame(t, conn)
	second := sseReadFrame(t, conn)
	if s1, _ := first["seq"].(float64); s1 != 1 {
		t.Fatalf("实时首帧序号应为 1，实际 %v", s1)
	}
	if s2, _ := second["seq"].(float64); s2 != 2 {
		t.Fatalf("实时次帧序号应为 2，实际 %v", s2)
	}

	// 再带游标重订阅 ⇒ 会补发 seq>1 的事件（含已实时收过的 seq=2）。
	since := int64(1)
	sseSubscribe(t, conn, &since)

	frame := sseReadFrame(t, conn)
	if frame["type"] != sseReplayStatusType {
		t.Fatalf("首帧应为补发状态帧，实际 type=%v", frame["type"])
	}
	// seq=2 已发过 ⇒ 不应再收到该事件帧。
	_ = conn.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
	_, data, err := conn.ReadMessage()
	if err == nil {
		var got map[string]any
		if err := json.Unmarshal(data, &got); err == nil {
			if seq, ok := got["seq"].(float64); ok {
				t.Fatalf("seq=2 已实时发过，不应重复补发，实际又收到 seq=%v", seq)
			}
		}
	}
}

// ⑤ owner 过滤在补发路径同样生效。
func TestSSEWSResumeFiltersByOwner(t *testing.T) {
	svc, pub := sseResumeFixture(t, 64)
	kp := wsTestKeyPair(t)
	token := wsTestToken(t, kp, "u-sse")

	// 事件属于另一个用户。
	pub.Send(sseTestEvent("u-other", "approved", "p1"))

	conn := sseDialResume(t, svc, "c-owner", token, 1)
	sseSubscribe(t, conn, nil)

	frame := sseReadFrame(t, conn)
	if frame["type"] != sseReplayStatusType {
		t.Fatalf("首帧应为补发状态帧，实际 type=%v", frame["type"])
	}
	if replayed, _ := frame["replayed"].(float64); replayed != 0 {
		t.Fatalf("非属主不该补发到本连接，实际 replayed=%v", frame["replayed"])
	}
	_ = conn.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
	_, data, err := conn.ReadMessage()
	if err == nil {
		var got map[string]any
		if err := json.Unmarshal(data, &got); err == nil {
			if seq, ok := got["seq"].(float64); ok {
				t.Fatalf("非属主事件不应补发，实际收到 seq=%v", seq)
			}
		}
	}
}
