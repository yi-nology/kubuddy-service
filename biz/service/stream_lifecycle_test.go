package service

// 19095 流面关停与 WS 帧上限回归（#97 / #107）。

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// startTest19095 起一台临时 19095 端点（newLogStreamServer + 随机端口 listener）。
// 返回 ws:// 基址；测试结束自动 StopLogStreamServer。
func startTest19095(t *testing.T, s *Services) string {
	t.Helper()
	srv := s.newLogStreamServer("")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听随机端口失败: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.StopLogStreamServer(ctx)
	})
	return "ws://" + ln.Addr().String()
}

// Test19095ShutdownClosesActiveWSAndReturnsPromptly 钉住 #97：
// 在飞的 hijacked WS（此处用匿名可连的 probe 通道）在关停时必须收到 1001 关闭帧并断开，
// 且 StopLogStreamServer 不被它拖到 ctx 超时（Shutdown 本身不管理 hijacked 连接）。
func Test19095ShutdownClosesActiveWSAndReturnsPromptly(t *testing.T) {
	s := &Services{}
	base := startTest19095(t, s)

	ws, resp, err := websocket.DefaultDialer.Dial(base+"/k8s-ws/probe?hold=100", nil)
	if err != nil {
		t.Fatalf("连接 probe WS 失败: %v", err)
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		_ = ws.Close()
	}()
	// 登记在 upgrade 后、写探测帧前完成 ⇒ 读到帧即已登记进连接表。
	if _, _, err := ws.ReadMessage(); err != nil {
		t.Fatalf("读取探测帧失败: %v", err)
	}

	errCh := make(chan error, 1)
	start := time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		errCh <- s.StopLogStreamServer(ctx)
	}()

	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, _, rerr := ws.ReadMessage()
		if rerr == nil {
			continue
		}
		var ce *websocket.CloseError
		if !errors.As(rerr, &ce) || ce.Code != websocket.CloseGoingAway {
			t.Fatalf("客户端应收到 1001 关闭帧，实际错误: %v", rerr)
		}
		break
	}

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("StopLogStreamServer 返回错误: %v", err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("StopLogStreamServer 耗时 %s，疑似被在飞长连接拖到预算超时", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StopLogStreamServer 未在预算内返回")
	}
}

// Test19095ShutdownCancelsLongStreamContext 钉住 #97 的普通长流面：
// 关停时 /k8s-ws/logstream 的上游请求 ctx（经 bindStreamShutdown 派生）必须被取消，
// 否则 Shutdown 仍会等到预算超时。
func Test19095ShutdownCancelsLongStreamContext(t *testing.T) {
	s := &Services{}
	_ = startTest19095(t, s)

	streamCtx, cancel := s.bindStreamShutdown(context.Background())
	defer cancel()
	select {
	case <-streamCtx.Done():
		t.Fatal("关停前流 ctx 不应被取消")
	default:
	}

	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	if err := s.StopLogStreamServer(ctx); err != nil {
		t.Fatalf("StopLogStreamServer 返回错误: %v", err)
	}
	select {
	case <-streamCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("关停后日志流 ctx 未被取消（长流会拖住 Shutdown）")
	}
	// 幂等：重复调用不报错。
	if err := s.StopLogStreamServer(ctx); err != nil {
		t.Fatalf("重复 StopLogStreamServer 应幂等返回 nil，实际: %v", err)
	}
}

// Test19095RejectsNewWSAfterShutdown 钉住 #97：关停开始后新 WS 握手直接 503。
func Test19095RejectsNewWSAfterShutdown(t *testing.T) {
	s := &Services{}
	_ = startTest19095(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.StopLogStreamServer(ctx); err != nil {
		t.Fatalf("StopLogStreamServer 返回错误: %v", err)
	}
	if !s.streamShuttingDown() {
		t.Fatal("关停后 streamShuttingDown 应为 true")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/k8s-ws/probe", nil)
	s.handleProbeWS(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("关停后 probe 握手状态码 = %d, want 503", rec.Code)
	}
}

// Test19095ProbeWSRejectsOversizedFrame 钉住 #107：入站帧超过 32769 字节上限 ⇒
// gorilla 发 1009（Message Too Big）并断开（原版容器上限 32769 同口径）。
func Test19095ProbeWSRejectsOversizedFrame(t *testing.T) {
	s := &Services{}
	base := startTest19095(t, s)

	ws, resp, err := websocket.DefaultDialer.Dial(base+"/k8s-ws/probe?hold=100", nil)
	if err != nil {
		t.Fatalf("连接 probe WS 失败: %v", err)
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		_ = ws.Close()
	}()
	if _, _, err := ws.ReadMessage(); err != nil {
		t.Fatalf("读取探测帧失败: %v", err)
	}

	big := strings.Repeat("a", wsReadLimit+64)
	// 写可能因服务端已关闭而报 broken pipe（超限判定发生在读侧），故忽略写错误。
	_ = ws.WriteMessage(websocket.TextMessage, []byte(big))

	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, rerr := ws.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(rerr, &ce) || ce.Code != websocket.CloseMessageTooBig {
		t.Fatalf("超限帧应收到 1009 关闭帧，实际错误: %v", rerr)
	}
}
