package service

// /k8s-ws/sse/{clientId} 的 handler 级回归测试。
//
// 为什么补这一组（2026-11-30）：exec / logstream 两个 handler 都有鉴权级单测
// （ws_authz_test.go），**SSE handler 却是零用例**——而 SSE 正是本次流式修复
// 所在端口（19095）上第三个对外入口。若它哪天把 401 判定挪到 upgrade 之后、
// 或把畸形帧当成致命错误整服务打挂，单测层面不会有任何红灯。
//
// 判据（对应 43 环境深度探针实测到的行为）：
//   - 无令牌 ⇒ 握手 401，且**不注册 emitter**（连接表为空）；
//   - 有效令牌 ⇒ 握手 101，emitter 注册成功；
//   - 以 '{' 开头但非法 JSON ⇒ 服务端主动关闭连接、清理注册表，**服务仍存活**；
//   - 不以 '{' 开头的帧 ⇒ 静默忽略（连接保持存活，仍可继续发合法心跳）。
//
// 不依赖外部数据库/Redis：沿用 ws_authz_test.go 的内存假库脚手架，
// SSE 管理器用内存实现（NewSseManager），不接 Redis。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// wsSSEURL 生成 SSE 端点的浏览器侧 URL。
func wsSSEURL(baseURL, clientID, token string) string {
	u := "ws" + strings.TrimPrefix(baseURL, "http") + "/k8s-ws/sse/" + clientID
	if token != "" {
		u += "?access_token=" + token
	}
	return u
}

// wsSSEServices 装配带内存 SSE 管理器的 Services。
func wsSSEServices(t *testing.T, fake *wsFakeDB) *Services {
	t.Helper()
	svc := wsTestServices(t, fake)
	svc.sseManager = NewSseManager()
	return svc
}

// wsWaitFor 轮询等待条件成立（超时即失败）。
func wsWaitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

// 无令牌 ⇒ 401，且不留下任何 emitter 注册。
func TestSSEWSHandlerUnauthenticated_HandshakeRejected(t *testing.T) {
	cf := newWSClusterFixture(t)
	fake := &wsFakeDB{clusterID: cf.clusterID}
	svc := wsSSEServices(t, fake)

	mux := http.NewServeMux()
	svc.registerSseRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsSSEURL(ts.URL, "c-unauth", ""), nil)
	defer closeWSResp(resp)
	if err == nil {
		_ = conn.Close()
		t.Fatal("无令牌不应握手成功")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		got := 0
		if resp != nil {
			got = resp.StatusCode
		}
		t.Fatalf("无令牌应得 401，实际 %d", got)
	}
	if n := svc.sseManager.ActiveConnectionCount(); n != 0 {
		t.Fatalf("未认证握手不应注册 emitter，实际注册了 %d 条", n)
	}
}

// 有效令牌 ⇒ 握手 101，emitter 注册成功。
func TestSSEWSHandlerAuthenticated_HandshakeAccepted(t *testing.T) {
	cf := newWSClusterFixture(t)
	fake := &wsFakeDB{clusterID: cf.clusterID}
	svc := wsSSEServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerSseRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(
		wsSSEURL(ts.URL, "c-auth", wsTestToken(t, kp, "u-sse")), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("有效令牌应握手成功: %v", err)
	}
	defer func() { _ = conn.Close() }()

	wsWaitFor(t, "emitter 注册", 2*time.Second, func() bool {
		return svc.sseManager.ActiveConnectionCount() == 1
	})
}

// 以 '{' 开头但非法 JSON ⇒ 服务端主动断开、清理注册表，且服务本身仍存活。
//
// 对齐原版：原版 onMessage 里 KbObjectMapper.readObject 抛异常 ⇒ @OnMessage
// 异常 ⇒ onError ⇒ close + removeEmitter（不是静默忽略）。
func TestSSEWSHandlerMalformedJSON_ClosesConnectionAndServiceSurvives(t *testing.T) {
	cf := newWSClusterFixture(t)
	fake := &wsFakeDB{clusterID: cf.clusterID}
	svc := wsSSEServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerSseRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(
		wsSSEURL(ts.URL, "c-bad", wsTestToken(t, kp, "u-sse")), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("握手应成功: %v", err)
	}
	defer func() { _ = conn.Close() }()

	wsWaitFor(t, "emitter 注册", 2*time.Second, func() bool {
		return svc.sseManager.ActiveConnectionCount() == 1
	})

	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"instruction":`)); err != nil {
		t.Fatalf("写入畸形帧失败: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("服务端应因畸形 JSON 断开连接，但客户端读到了数据")
	}

	// 连接断开后注册表必须被清理（否则 emitter 泄漏，连接数只增不减）。
	wsWaitFor(t, "emitter 清理", 3*time.Second, func() bool {
		return svc.sseManager.ActiveConnectionCount() == 0
	})

	// 服务仍存活：第二条连接照常握手。
	conn2, resp2, err := websocket.DefaultDialer.Dial(
		wsSSEURL(ts.URL, "c-after", wsTestToken(t, kp, "u-sse")), nil)
	defer closeWSResp(resp2)
	if err != nil {
		t.Fatalf("畸形帧不应打死服务，后续握手应成功: %v", err)
	}
	_ = conn2.Close()
}

// 不以 '{' 开头的帧 ⇒ 静默忽略：连接不被关闭，且之后仍能发合法心跳。
func TestSSEWSHandlerIgnoresFrameNotStartingWithBrace(t *testing.T) {
	cf := newWSClusterFixture(t)
	fake := &wsFakeDB{clusterID: cf.clusterID}
	svc := wsSSEServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerSseRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(
		wsSSEURL(ts.URL, "c-ignore", wsTestToken(t, kp, "u-sse")), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("握手应成功: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// 非 JSON 帧：原版只在 indexOf("{")==0 时才解析，否则静默忽略。
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	// 随后发一帧合法心跳，证明连接仍活着且读循环仍在跑。
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"instruction":"heartbeat"}`)); err != nil {
		t.Fatalf("写入心跳失败: %v", err)
	}

	// 读超时（而非 close）⇒ 连接未被服务端关闭。
	_ = conn.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
	_, _, err = conn.ReadMessage()
	if err == nil {
		t.Fatal("不应收到服务端下发的数据帧")
	}
	if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
		t.Fatalf("非 '{' 开头的帧不应导致连接关闭: %v", err)
	}
	if ne, ok := err.(interface{ Timeout() bool }); !ok || !ne.Timeout() {
		t.Fatalf("期望读超时（连接仍存活），实际 err=%v", err)
	}
}
