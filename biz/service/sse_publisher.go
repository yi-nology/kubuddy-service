package service

// SSE 事件发布接缝（对齐原版的接口拆分）：
//
//	cn.kuboard.sse.SsePublisher               发布接口
//	cn.kuboard.sse.memory.MemorySsePublisher  进程内发布（caffeine 分支）
//	cn.kuboard.sse.memory.MemorySseListener   消费 → SseManager.send（@Async）
//
// 本轮只做 memory 模式（Redis 模式另有决策在途、有意不做）；但接口已按原版
// 拆好——将来接 Redis 只需实现同一个 SsePublisher 接口并替换装配点，
// 发布方（notifier）零改动。

import (
	"sync"

	"github.com/oekit/logx"
)

// SsePublisher 对齐原版 cn.kuboard.sse.SsePublisher 接口。
type SsePublisher interface {
	// Send 发布一帧事件。实现方自行吞掉内部错误（原版调用点
	// ChangePlanSseNotifier.publish 也是 try/catch 后仅告警，发布失败
	// 绝不影响 plan 状态变更主流程）。
	Send(event SseEvent)
}

// MemorySseListener 对齐原版 MemorySseListener：把事件交给 SseManager 路由。
//
// 原版方法挂 @EventListener + @Async——发布方不等网络写。这里等价为
// 有界队列 + 单消费 goroutine：同连接帧序不乱；队列满即丢并告警
// （原版 Spring @Async 默认无界队列，此处有意收界，防慢客户端把内存拖大
// ——与本仓「单进程通道缓冲满即丢」的既有口径一致）。
type MemorySseListener struct {
	mgr   *SseManager
	queue chan SseEvent
	once  sync.Once
}

// listenerQueueSize 是事件队列容量（有界：满即丢 + 告警）。
const listenerQueueSize = 1024

// NewMemorySseListener 构造 listener 并启动消费 goroutine。
func NewMemorySseListener(mgr *SseManager) *MemorySseListener {
	l := &MemorySseListener{
		mgr:   mgr,
		queue: make(chan SseEvent, listenerQueueSize),
	}
	go l.loop()
	return l
}

// Handle 对齐原版 @EventListener 方法（事件入队，立即返回）。
func (l *MemorySseListener) Handle(event SseEvent) {
	select {
	case l.queue <- event:
	default:
		// 满即丢 + 告警：不阻塞发布方（plan 主流程绝不因 SSE 卡住）。
		logx.Warn("SSE 事件队列已满，丢弃事件", "id", event.ID)
	}
}

func (l *MemorySseListener) loop() {
	for event := range l.queue {
		l.mgr.Send(event)
	}
}

// Close 关闭队列（测试用；生产进程随进程退出）。
func (l *MemorySseListener) Close() {
	l.once.Do(func() { close(l.queue) })
}

// MemorySsePublisher 对齐原版 MemorySsePublisher：进程内发布到 listener。
type MemorySsePublisher struct {
	listener *MemorySseListener
}

// NewMemorySsePublisher 构造 memory 发布者。
func NewMemorySsePublisher(listener *MemorySseListener) *MemorySsePublisher {
	return &MemorySsePublisher{listener: listener}
}

// Send 对齐 MemorySsePublisher.send：转发给 listener（原版是
// ApplicationEventPublisher.publishEvent，此处直连同一进程内的 listener）。
func (p *MemorySsePublisher) Send(event SseEvent) {
	if p == nil || p.listener == nil {
		return
	}
	p.listener.Handle(event)
}
