package service

// 19095 流面关停协调（#97）。
//
// net/http.Server.Shutdown 的语义：
//   - 关闭 listener、等待**活跃 HTTP 请求**变 idle（不取消 r.Context()，直到连接关闭）；
//   - **不跟踪 / 不等待 / 不关闭 hijacked 连接**（gorilla websocket 升级后的 exec / SSE / probe）。
//
// 因此 19095 上的两类在飞连接需要独立协调：
//  1. 普通长流（/k8s-ws/logstream）：handler 的上游请求 ctx 经 bindStreamShutdown 绑定
//     关停 ctx，关停时取消 ⇒ 上游读立刻返回，Shutdown 才能在预算内完成；
//  2. hijacked WS（exec / sse / probe）：升级后登记到 streamLifecycle，关停时统一
//     发 1001 关闭帧并关闭 socket（Shutdown 管理不到它们）；handler 退出时注销。

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/oekit/logx"
)

// wsReadLimit 是浏览器侧 WS 入站帧大小上限（#107）。
//
// 对齐原版 ConfigWebSocket 对整个容器的 setMaxTextMessageBufferSize(32769) /
// setMaxBinaryMessageBufferSize(32769)：超限会话直接 1009 关闭。gorilla 不设
// SetReadLimit 时单帧不限长，读侧会把整帧累积进堆（64MB 单帧实测 +220MB）。
const wsReadLimit = 32769

// streamShutdownCloseGrace 是关停时给每条 hijacked WS 写关闭帧的等待上限。
const streamShutdownCloseGrace = time.Second

// streamLifecycle 登记 19095 上 hijacked 的 WebSocket 连接，并在关停时统一收尾。
// 零值可用（单测以结构体字面量构造 Services）。
type streamLifecycle struct {
	mu           sync.Mutex
	conns        map[*websocket.Conn]struct{}
	shuttingDown atomic.Bool
}

// storeStreamConn 登记一条已升级的 WS 连接；关停已开始 ⇒ 返回 false（调用方应立即关闭）。
func (s *Services) storeStreamConn(ws *websocket.Conn) bool {
	if s.streamLife.shuttingDown.Load() {
		return false
	}
	s.streamLife.mu.Lock()
	defer s.streamLife.mu.Unlock()
	if s.streamLife.shuttingDown.Load() {
		return false
	}
	if s.streamLife.conns == nil {
		s.streamLife.conns = map[*websocket.Conn]struct{}{}
	}
	s.streamLife.conns[ws] = struct{}{}
	return true
}

// removeStreamConn 注销一条 WS 连接（handler 退出时调用）。
func (s *Services) removeStreamConn(ws *websocket.Conn) {
	s.streamLife.mu.Lock()
	delete(s.streamLife.conns, ws)
	s.streamLife.mu.Unlock()
}

// streamShuttingDown 报告 19095 是否已进入关停（新 WS 握手应拒绝）。
func (s *Services) streamShuttingDown() bool { return s.streamLife.shuttingDown.Load() }

// closeActiveStreamConns 置关停标志并关闭全部已登记的 WS 连接：
// 先发 1001（Going Away）关闭帧，再关 socket。
func (s *Services) closeActiveStreamConns() {
	s.streamLife.shuttingDown.Store(true)
	s.streamLife.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(s.streamLife.conns))
	for ws := range s.streamLife.conns {
		conns = append(conns, ws)
	}
	s.streamLife.conns = nil
	s.streamLife.mu.Unlock()
	deadline := time.Now().Add(streamShutdownCloseGrace)
	for _, ws := range conns {
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutting down"), deadline)
		_ = ws.Close()
	}
	if len(conns) > 0 {
		logx.Info("19095 关停：已断开在飞 WebSocket 连接", "count", len(conns))
	}
}

// streamShutdownContext 返回 19095 的关停 ctx（未启动 ⇒ nil；已关停 ⇒ 已取消的 ctx）。
func (s *Services) streamShutdownContext() context.Context {
	s.logStreamSrvMu.Lock()
	defer s.logStreamSrvMu.Unlock()
	return s.logStreamShutdownCtx
}

// bindStreamShutdown 把请求 ctx 与 19095 关停信号合并：返回的 ctx 在客户端断开
// 或服务关停时取消；返回的 cancel 由调用方 defer。
func (s *Services) bindStreamShutdown(reqCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(reqCtx)
	if sd := s.streamShutdownContext(); sd != nil {
		stop := context.AfterFunc(sd, cancel)
		return ctx, func() {
			stop()
			cancel()
		}
	}
	return ctx, cancel
}
