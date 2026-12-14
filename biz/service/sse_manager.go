package service

// plan SSE 连接管理（对齐原版 cn.kuboard.sse.SseManager 单例语义）：
//
//	emitters       clientId → 连接（注册表）
//	emittersByTopics topic → (clientId → 连接)（订阅路由表）
//
// 事件路由：Send 按事件 topic 取订阅者；data 含非空 userId ⇒ owner 过滤
// （只有 JWT subject == userId 的连接能收到——原版 SseManager.send 的
// ownerUid 分支），plan 事件因此只推给计划属主。

import (
	"sync"

	"github.com/oekit/logx"
)

// sseOwnerData 是事件 data 的可选能力接口：返回 owner 过滤用的 userId。
//
// 原版在 manager 里反射式检查 "data 是 Map 且含非空 userId 字符串"；
// Go 用接口断言等价表达——只有实现了本接口的 data 才参与过滤，
// 空串 owner 等价原版 "isEmpty 不过滤"。
type sseOwnerData interface {
	OwnerUID() string
}

// sseEmitter 是 manager视角的一条连接（*sseConn 实现）。
type sseEmitter interface {
	// UserID 是握手 JWT 的 subject（原版 session.getUserPrincipal().getName()）。
	UserID() string
	// SendEvent 同步推一帧；写失败应自行关闭连接（读循环随后退出并清理注册）。
	SendEvent(e SseEvent)
}

// SseManager 管理连接注册表与订阅路由表（原版 SseManager 的 Go 等价物）。
type SseManager struct {
	mu       sync.RWMutex
	emitters map[string]sseEmitter
	byTopics map[string]map[string]sseEmitter
}

// NewSseManager 构造空管理器。
func NewSseManager() *SseManager {
	return &SseManager{
		emitters: map[string]sseEmitter{},
		byTopics: map[string]map[string]sseEmitter{},
	}
}

// RegisterEmitter 注册连接（对齐 registerEmitter：同 clientId 重连直接覆盖——
// 前端重连生成新 clientId，覆盖分支只是防御）。
func (m *SseManager) RegisterEmitter(clientID string, e sseEmitter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.emitters[clientID] = e
}

// RegisterEmitterIfAbsent 仅在 clientID 未被占用时登记连接，返回是否登记成功。
//
// 为什么需要：clientID 由客户端自报（前端是 crypto.randomUUID()，正常不撞，
// 但客户端可任意指定）。此前 RegisterEmitter 直接覆盖 ⇒ 后注册者顶掉先注册者；
// 先注册者断开时按 clientID 摘除，会把**后注册者**的订阅一起摘掉，事件静默丢失。
func (m *SseManager) RegisterEmitterIfAbsent(clientID string, e sseEmitter) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.emitters[clientID]; exists {
		return false
	}
	m.emitters[clientID] = e
	return true
}

// RemoveEmitterIf 仅当注册表里仍是**同一条连接**时才摘除（幂等）。
//
// 与 RemoveEmitter 的区别：后者按 clientID 无条件删，会被同 ID 的新连接误伤。
func (m *SseManager) RemoveEmitterIf(clientID, reason string, want sseEmitter) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.emitters[clientID]
	if !ok || cur != want {
		// 已被同 ID 的新连接接管 ⇒ 本连接退出时不得摘别人的订阅。
		_ = reason
		return false
	}
	delete(m.emitters, clientID)
	for topic, topicEmitters := range m.byTopics {
		delete(topicEmitters, clientID)
		if len(topicEmitters) == 0 {
			delete(m.byTopics, topic)
		}
	}
	_ = reason
	return true
}

// AddEmitter 把连接挂进 topic（对齐 addEmitter：topic 不存在则新建）。
func (m *SseManager) AddEmitter(clientID, topic string, e sseEmitter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	topicEmitters := m.byTopics[topic]
	if topicEmitters == nil {
		topicEmitters = map[string]sseEmitter{}
		m.byTopics[topic] = topicEmitters
	}
	topicEmitters[clientID] = e
}

// RemoveEmitterFromTopic 摘除单个订阅（对齐 removeEmitterFromTopic：
// topic 空了连桶一起删，避免空 map 常驻）。
func (m *SseManager) RemoveEmitterFromTopic(clientID, topic string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	topicEmitters := m.byTopics[topic]
	if topicEmitters == nil {
		return
	}
	delete(topicEmitters, clientID)
	if len(topicEmitters) == 0 {
		delete(m.byTopics, topic)
	}
}

// RemoveEmitter 断开清理（对齐 removeEmitter：注册表 + 全部 topic 一并摘除，
// 空 topic 桶清掉）。reason 仅入日志（原版同款）。
func (m *SseManager) RemoveEmitter(clientID, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.emitters, clientID)
	for topic, topicEmitters := range m.byTopics {
		delete(topicEmitters, clientID)
		if len(topicEmitters) == 0 {
			delete(m.byTopics, topic)
		}
	}
	_ = reason // 原版 debug 日志参数；留桩以对齐调用点语义
}

// ActiveConnectionCount 对齐 activeConnectionCount。
func (m *SseManager) ActiveConnectionCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.emitters)
}

// ActiveSubscriptionCount 对齐 activeSubscriptionCount（各 topic 订阅数总和）。
func (m *SseManager) ActiveSubscriptionCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := 0
	for _, topicEmitters := range m.byTopics {
		total += len(topicEmitters)
	}
	return total
}

// Send 路由一帧到 topic 的全部订阅者（对齐 SseManager.send）。
//
// 先在锁内取订阅者快照、锁外发送——网络写不能持锁，否则慢客户端会把
// 订阅/断开等管理操作一起拖死（原版在 ConcurrentHashMap 上遍历，等价不持长锁）。
func (m *SseManager) Send(event SseEvent) {
	topic := sseTopicNameOfEvent(event)

	// owner 过滤（原版 data instanceof Map && userId 非空 String 分支）。
	//
	// ⚠️ 用 sseEventOwner 统一取（而不是只认 sseOwnerData 接口）：Redis 通道
	// 与历史回放拿到的 Data 是反序列化后的 map 形态 ⇒ 只认接口会让这两条路径
	// 的 owner 过滤**静默失效**（事件推给非属主连接）。
	owner := sseEventOwner(event.Data)

	m.mu.RLock()
	topicEmitters := m.byTopics[topic]
	targets := make([]sseEmitter, 0, len(topicEmitters))
	for _, e := range topicEmitters {
		if owner != "" && owner != e.UserID() {
			continue // 非属主：跳过（原版 debug 日志后 continue）
		}
		targets = append(targets, e)
	}
	m.mu.RUnlock()

	for _, e := range targets {
		e.SendEvent(event)
	}
	if len(targets) > 0 {
		logx.Debug("SSE 事件已推送", "topic", topic, "targets", len(targets), "owner", owner)
	}
}
