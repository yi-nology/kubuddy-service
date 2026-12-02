package service

// /k8s-ws/probe 的 handler 级回归测试（对齐上游 K8sProbeWebSocket 的可观测行为）。
//
// 判据：
//   - 该路径在 permitAll 白名单里 ⇒ **无令牌也握手成功**，首帧 auth=false；
//   - 有效令牌 ⇒ 首帧 auth=true；
//   - 首帧恒为 {"type":"kuboard-probe-ok","auth":<bool>,"ts":<millis>}；
//   - hold=1 ⇒ 约 1 秒后服务端主动关闭（上游 closeDelaySeconds）；
//   - 配额耗尽（并发 64）⇒ 先发 ok 帧，随后以 1013 关闭。
//
// 不依赖数据库/Redis：沿用 ws_authz_test.go 的内存假库脚手架。

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// wsProbeURL 生成探测端点的浏览器侧 URL。
func wsProbeURL(baseURL, query string) string {
	u := "ws" + strings.TrimPrefix(baseURL, "http") + "/k8s-ws/probe"
	if query != "" {
		u += "?" + query
	}
	return u
}

// wsProbeReadFrame 读首帧并断言形态。
func wsProbeReadFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("读探测帧失败: %v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("探测帧不是 JSON: %v (raw=%s)", err, string(raw))
	}
	if frame["type"] != probeMessageType {
		t.Fatalf("type 应为 %q，实际 %v", probeMessageType, frame["type"])
	}
	if _, ok := frame["ts"].(float64); !ok {
		t.Fatalf("ts 应为毫秒数字，实际 %v", frame["ts"])
	}
	if _, ok := frame["auth"].(bool); !ok {
		t.Fatalf("auth 应为布尔，实际 %v", frame["auth"])
	}
	return frame
}

// 无令牌 ⇒ 握手成功（permitAll）且 auth=false。
func TestProbeWSAnonymous_HandshakeAcceptedAuthFalse(t *testing.T) {
	cf := newWSClusterFixture(t)
	svc := wsTestServices(t, &wsFakeDB{clusterID: cf.clusterID})

	mux := http.NewServeMux()
	svc.registerProbeRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsProbeURL(ts.URL, "hold=0"), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("匿名握手应成功（permitAll），实际 %v", err)
	}
	defer func() { _ = conn.Close() }()

	frame := wsProbeReadFrame(t, conn)
	if frame["auth"] != false {
		t.Fatalf("无令牌时 auth 应为 false，实际 %v", frame["auth"])
	}
}

// 有效令牌 ⇒ auth=true。
func TestProbeWSAuthenticated_AuthTrue(t *testing.T) {
	cf := newWSClusterFixture(t)
	svc := wsTestServices(t, &wsFakeDB{clusterID: cf.clusterID})
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerProbeRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(
		wsProbeURL(ts.URL, "hold=0&access_token="+wsTestToken(t, kp, "u-probe")), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("带令牌握手应成功，实际 %v", err)
	}
	defer func() { _ = conn.Close() }()

	frame := wsProbeReadFrame(t, conn)
	if frame["auth"] != true {
		t.Fatalf("有效令牌时 auth 应为 true，实际 %v", frame["auth"])
	}
}

// hold=1 ⇒ 约 1 秒后服务端主动关闭（上游 closeDelaySeconds）。
func TestProbeWSHold_ClosesAfterDelay(t *testing.T) {
	cf := newWSClusterFixture(t)
	svc := wsTestServices(t, &wsFakeDB{clusterID: cf.clusterID})

	mux := http.NewServeMux()
	svc.registerProbeRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsProbeURL(ts.URL, "hold=1"), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("握手失败: %v", err)
	}
	defer func() { _ = conn.Close() }()

	wsProbeReadFrame(t, conn)

	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	for {
		if _, _, readErr := conn.ReadMessage(); readErr != nil {
			var ce *websocket.CloseError
			if !errors.As(readErr, &ce) {
				t.Fatalf("应为关闭帧错误，实际 %v", readErr)
			}
			if ce.Code != websocket.CloseNormalClosure {
				t.Fatalf("关闭码应为 1000，实际 %d", ce.Code)
			}
			break
		}
	}
	elapsed := time.Since(start)
	if elapsed < 500*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("hold=1 应在约 1s 后关闭，实际 %v", elapsed)
	}
}

// 配额耗尽 ⇒ 仍先发 ok 帧，随后 1013 关闭（上游 "probe capacity exhausted"）。
func TestProbeWSQuota_ExhaustedClosesWith1013(t *testing.T) {
	cf := newWSClusterFixture(t)
	svc := wsTestServices(t, &wsFakeDB{clusterID: cf.clusterID})

	mux := http.NewServeMux()
	svc.registerProbeRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// 直接把并发打到上限（重置速率窗口，避免先被速率判据拦掉）。
	probeLimiter.Lock()
	probeLimiter.active = probeMaxConcurrent
	probeLimiter.windowCount = 0
	probeLimiter.windowStart = time.Time{}
	probeLimiter.Unlock()
	defer func() {
		probeLimiter.Lock()
		probeLimiter.active = 0
		probeLimiter.windowCount = 0
		probeLimiter.windowStart = time.Time{}
		probeLimiter.Unlock()
	}()

	conn, resp, err := websocket.DefaultDialer.Dial(wsProbeURL(ts.URL, "hold=0"), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("握手应成功（帧先于配额判定），实际 %v", err)
	}
	defer func() { _ = conn.Close() }()

	wsProbeReadFrame(t, conn)

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, readErr := conn.ReadMessage(); readErr != nil {
			var ce *websocket.CloseError
			if !errors.As(readErr, &ce) {
				t.Fatalf("应为关闭帧错误，实际 %v", readErr)
			}
			if ce.Code != websocket.CloseTryAgainLater {
				t.Fatalf("超配额关闭码应为 1013，实际 %d", ce.Code)
			}
			if !strings.Contains(ce.Text, "probe capacity exhausted") {
				t.Fatalf("关闭原因应为 probe capacity exhausted，实际 %q", ce.Text)
			}
			return
		}
	}
}
