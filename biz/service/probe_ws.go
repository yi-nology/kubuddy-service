package service

// 反向代理探测 WebSocket 端点（对齐上游 V4.3.7.1 的 `K8sProbeWebSocket`）。
//
// 上游真相源：`server/src/cn/kuboard/k8s/websocket/K8sProbeWebSocket.java`
//
//	@ServerEndpoint(value = "/k8s-ws/probe")            // :31-34
//	onOpen：立刻发一帧 {"type":"kuboard-probe-ok","auth":<boolean>,"ts":<millis>}
//	                                                    // :52-55
//	auth = principal instanceof JwtAuthenticationToken  // :121-124
//	hold 查询参数 = 连接保持秒数：<=0 ⇒ 5s，上限 120s   // :67-70 / closeDelaySeconds :137-139
//	配额：并发 64（DEFAULT_MAX_CONCURRENT）、每秒 20 次（MAX_OPEN_PER_SECOND）
//	  —— K8sProbeConnectionLimiter.java:16-18
//	超配额 ⇒ close(1013 TRY_AGAIN_LATER, "probe capacity exhausted")  // :66-70
//	该路径在 `ConfigSecurity` 的 permitAll 白名单里（未认证也能连，auth=false）
//
// ⚠️ 端口：与 exec / logstream / SSE 同挂在 **19095** 标准库 mux 上——
// Hertz(netpoll) 下 Hijack/upgrade 不工作（ISSUE-004 实测），既有三条 WS 通道
// 都因此绕开 Hertz，本端点沿用同一取舍（前端用 `streamWsBaseUrl()` 推导基址）。

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

const (
	// probeMessageType 是上游 `K8sProbeWebSocket.PROBE_MESSAGE_TYPE`（:41）。
	probeMessageType = "kuboard-probe-ok"
	// probeMaxHoldSeconds 对齐上游 MAX_HOLD_SECONDS（:42）。
	probeMaxHoldSeconds = 120
	// probeDefaultIdleCloseSeconds 对齐上游 DEFAULT_IDLE_CLOSE_SECONDS（:43）。
	probeDefaultIdleCloseSeconds = 5
	// probeMaxConcurrent 对齐 K8sProbeConnectionLimiter.DEFAULT_MAX_CONCURRENT。
	probeMaxConcurrent = 64
	// probeMaxOpenPerSecond 对齐 K8sProbeConnectionLimiter.MAX_OPEN_PER_SECOND。
	probeMaxOpenPerSecond = 20
	// probeRateWindow 对齐 RATE_WINDOW_MILLIS = 1000L。
	probeRateWindow = time.Second
)

// probeLimiter 是探测连接的并发 + 速率配额（对齐 K8sProbeConnectionLimiter 的双重判据）。
var probeLimiter = struct {
	sync.Mutex
	active      int
	windowCount int
	windowStart time.Time
}{}

// acquireProbeSlot 取一个探测槽位：先判每秒速率窗口，再判并发上限。
//
// 两个判据的顺序与上游一致（:44-56 先 allowNewConnectionInWindow 再 CAS 并发）。
func acquireProbeSlot() bool {
	probeLimiter.Lock()
	defer probeLimiter.Unlock()
	now := time.Now()
	if probeLimiter.windowStart.IsZero() || now.Sub(probeLimiter.windowStart) >= probeRateWindow {
		probeLimiter.windowStart = now
		probeLimiter.windowCount = 0
	}
	if probeLimiter.windowCount >= probeMaxOpenPerSecond {
		return false
	}
	if probeLimiter.active >= probeMaxConcurrent {
		return false
	}
	probeLimiter.windowCount++
	probeLimiter.active++
	return true
}

// releaseProbeSlot 归还槽位（上游 release 的 CAS 递减，下限 0）。
func releaseProbeSlot() {
	probeLimiter.Lock()
	defer probeLimiter.Unlock()
	if probeLimiter.active > 0 {
		probeLimiter.active--
	}
}

// registerProbeRoute 把反向代理探测端点挂到 19095 mux。
func (s *Services) registerProbeRoute(mux *http.ServeMux) {
	mux.HandleFunc("/k8s-ws/probe", s.handleProbeWS)
}

// probeHoldSeconds 解析 hold 查询参数（对齐上游 holdSeconds :126-135）：
// 缺省 / 空串 / 非法 / <=0 都是 0；上限 120。
func probeHoldSeconds(raw string) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	if value <= 0 {
		return 0
	}
	if value > probeMaxHoldSeconds {
		return probeMaxHoldSeconds
	}
	return value
}

// probeCloseDelaySeconds 对齐上游 closeDelaySeconds（:137-139）。
func probeCloseDelaySeconds(holdSeconds int) int {
	if holdSeconds <= 0 {
		return probeDefaultIdleCloseSeconds
	}
	if holdSeconds < probeMaxHoldSeconds {
		return holdSeconds
	}
	return probeMaxHoldSeconds
}

// probeAuthenticated 判定握手是否带有效令牌（对齐 isAuthenticated：principal 是 JwtAuthenticationToken）。
//
// 该端点在 permitAll 白名单里 ⇒ **无令牌也允许连接**，此时 auth=false
// （上游同一语义：匿名握手能连上，只是 auth 为 false）。
func (s *Services) probeAuthenticated(r *http.Request) bool {
	token := r.URL.Query().Get("access_token")
	if token == "" {
		token = auth.BearerToken(r.Header.Get("Authorization"))
	}
	if token == "" || s.Keys == nil {
		return false
	}
	kp, err := s.Keys.Keys()
	if err != nil {
		return false
	}
	if _, err := kp.Parse(token); err != nil {
		return false
	}
	return true
}

// handleProbeWS 是 /k8s-ws/probe 的握手与保持逻辑。
func (s *Services) handleProbeWS(w http.ResponseWriter, r *http.Request) {
	// #97：19095 关停中拒绝新握手。
	if s.streamShuttingDown() {
		http.Error(w, "服务正在关停", http.StatusServiceUnavailable)
		return
	}
	up := websocket.Upgrader{
		CheckOrigin:     func(*http.Request) bool { return true },
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
	}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade 失败时响应已写出
	}
	defer func() { _ = ws.Close() }()
	// #107：入站帧大小上限（对齐原版容器上限 32769；本端点匿名可连，更需要上限兜底）。
	ws.SetReadLimit(wsReadLimit)
	// #97：登记到 19095 连接表，关停时统一断开。
	if !s.storeStreamConn(ws) {
		return
	}
	defer s.removeStreamConn(ws)

	// onOpen：先发探测帧（上游先发帧**再**取配额，超配额时对方已拿到 ok 帧）。
	frame, _ := json.Marshal(map[string]any{
		"type": probeMessageType,
		"auth": s.probeAuthenticated(r),
		"ts":   time.Now().UnixMilli(),
	})
	_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := ws.WriteMessage(websocket.TextMessage, frame); err != nil {
		return
	}

	if !acquireProbeSlot() {
		logx.Debug("反向代理探测连接超过配额",
			"maxConcurrent", probeMaxConcurrent, "maxOpenPerSecond", probeMaxOpenPerSecond)
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "probe capacity exhausted"),
			time.Now().Add(time.Second))
		return
	}
	defer releaseProbeSlot()

	delay := probeCloseDelaySeconds(probeHoldSeconds(r.URL.Query().Get("hold")))
	closed := make(chan struct{})
	go func() {
		select {
		case <-time.After(time.Duration(delay) * time.Second):
			_ = ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "probe finished"),
				time.Now().Add(time.Second))
			_ = ws.Close()
		case <-closed:
		}
	}()
	defer close(closed)

	// onMessage 是空实现（上游 :71-73）⇒ 只读丢弃；读错误即退出（关闭/网络错）。
	for {
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
	}
}
