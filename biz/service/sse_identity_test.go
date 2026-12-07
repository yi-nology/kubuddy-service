package service

// SSE 连接注册/摘除的身份校验钉测。
//
// 背景：clientID 由客户端自报（前端随机 UUID，但可任意指定）。此前
// RegisterEmitter 直接覆盖，先注册者断开时按 clientID 无条件 RemoveEmitter
// ⇒ 会把**后注册者**的订阅一起摘掉，事件静默丢失。
// 现在：RegisterEmitterIfAbsent 冲突即拒绝；RemoveEmitterIf 只摘自己。

import (
	"testing"
)

func TestRegisterEmitterIfAbsentRejectsDuplicate(t *testing.T) {
	m := NewSseManager()
	first := &fakeEmitter{userID: "u1"}
	second := &fakeEmitter{userID: "u2"}

	if !m.RegisterEmitterIfAbsent("c1", first) {
		t.Fatal("首次登记应成功")
	}
	if m.RegisterEmitterIfAbsent("c1", second) {
		t.Fatal("同 clientId 的二次登记应被拒绝（不得顶掉旧连接）")
	}
	if got := m.ActiveConnectionCount(); got != 1 {
		t.Fatalf("活跃连接数 = %d, 期望 1", got)
	}
}

func TestRemoveEmitterIfOnlyRemovesOwnConnection(t *testing.T) {
	m := NewSseManager()
	old := &fakeEmitter{userID: "u1"}
	cur := &fakeEmitter{userID: "u2"}

	// 构造「旧连接遗留、新连接接管」的场景：先登记 old，再用同一 ID 强行
	// 覆盖（模拟历史行为），然后让 old 退出。
	m.RegisterEmitter("c1", old)
	m.RegisterEmitter("c1", cur)

	if m.RemoveEmitterIf("c1", "旧连接退出", old) {
		t.Fatal("旧连接退出不得摘除新连接的登记")
	}
	if got := m.ActiveConnectionCount(); got != 1 {
		t.Fatalf("新连接的登记被误摘：活跃连接数 = %d, 期望 1", got)
	}
	// 新连接自己退出时才应真正摘除。
	if !m.RemoveEmitterIf("c1", "新连接退出", cur) {
		t.Fatal("连接本人退出应摘除登记")
	}
	if got := m.ActiveConnectionCount(); got != 0 {
		t.Fatalf("活跃连接数 = %d, 期望 0", got)
	}
}

func TestRemoveEmitterIfKeepsTopicSubscriptionsOfOtherConnection(t *testing.T) {
	m := NewSseManager()
	old := &fakeEmitter{userID: "u1"}
	cur := &fakeEmitter{userID: "u2"}

	m.RegisterEmitter("c1", old)
	m.RegisterEmitter("c1", cur)
	m.AddEmitter("c1", "topic-a", cur)

	// 旧连接退出：既不能摘登记，也不能摘 topic 订阅。
	m.RemoveEmitterIf("c1", "旧连接退出", old)

	if m.ActiveSubscriptionCount() != 1 {
		t.Fatalf("topic 订阅被误摘：ActiveSubscriptionCount = %d, 期望 1", m.ActiveSubscriptionCount())
	}
}
