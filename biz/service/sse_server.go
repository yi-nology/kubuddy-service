package service

// plan SSE WebSocket 端点（ISSUE-049 L4 后半）。
//
// 原版协议（cn.kuboard.sse.SseWebSocket.java + 前端 frontend/dist/sse.js 实证）：
//
//	浏览器 → 后端 WS：{ws,wss}://{host}/k8s-ws/sse/{clientId}?access_token={JWT}
//	  （clientId = 前端 crypto.randomUUID() 去横线；JWT 走 query——浏览器 WS
//	    无法自定义头，与 exec 终端同款取法）
//	浏览器 TEXT 帧（SseChannelCommand，首字符必须是 '{' 才解析）：
//	  {"instruction":"heartbeat"}                          10s 心跳
//	  {"instruction":"subscribe","topics":[{...topic}]}    订阅
//	  {"instruction":"unsubscribe","topics":[{...topic}]}  退订
//	后端 → 浏览器 TEXT 帧：SseEvent JSON（见 sse_model.go）。
//	服务端心跳看门狗：60s 无入站消息 ⇒ close(1000, "心跳超时")（原版
//	  monitor 线程 2s tick、lastHeartBeat+60000 判超时，逐字对齐）。
//
// 端口：与 exec/logstream 同挂 :19095 标准库 mux——Hertz(netpoll) 下
// Hijack/upgrade 不工作（ISSUE-004 实测，exec 也是因此绕开 Hertz），
// 复用既有 gorilla/websocket + 标准库实现，不引入新依赖。
// 原版（Tomcat 单端口）浏览器连主端口；本仓前端当前无 SSE 客户端（plan 走
// 轮询），将来接入时按 exec 前端先例改连 19095。

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

const (
	// sseHeartbeatTimeout 对齐原版 lastHeartBeat + 60000L 判超时。
	sseHeartbeatTimeout = 60 * time.Second
	// sseMonitorTick 对齐原版 monitor 线程的 Thread.sleep(2000L)。
	sseMonitorTick = 2 * time.Second
	// sseWriteTimeout 是 Go 侧写帧上限（原版 sendText 无超时；这里加界，
	// 防慢客户端让发布 goroutine 永久挂住——写失败即断开，前端自会重连）。
	sseWriteTimeout = 10 * time.Second
)

// registerSseRoute 把 plan SSE 端点挂到 19095 mux（与 exec/logstream 同端口）。
func (s *Services) registerSseRoute(mux *http.ServeMux) {
	mux.HandleFunc("/k8s-ws/sse/{clientId}", s.handleSSEWS)
}

// sseConn 是一条浏览器侧 SSE WebSocket 连接。
type sseConn struct {
	clientID string
	userID   string
	ws       *websocket.Conn
	sendMu   sync.Mutex
	// closing 对齐原版 isClosingWebSocket：置位后不再写帧。
	closing atomic.Bool
	// lastHeartBeat 是最近一次入站消息时间（unix ms，原版同为 long 字段）。
	lastHeartBeat atomic.Int64

	// ---- 断点续传状态（issue #28）----
	//
	// lastSeq 是握手 query 里携带的续传游标（客户端上一次收到的最大 seq）。
	// 客户端在 subscribe 指令里显式带 sinceSeq 时以指令为准。
	lastSeq int64
	// replaying 为真时实时事件只进 pending、不写帧 —— 保证
	// 「补发的历史帧」严格排在「补发期间到达的实时帧」之前。
	replaying bool
	// pending 是补发期间积压的实时事件（补发结束后统一冲刷）。
	pending []SseEvent
	// lastSentSeq 是**按 topic** 的已发序号水位（去重 + 顺序保证）。
	//
	// 为什么按 topic 而不是全局一个数：seq 是 per-topic 分配的，不同 topic
	// 的 seq 会重复 ⇒ 用全局水位会把别的 topic 的事件误判成「已发过」而丢弃。
	lastSentSeq map[string]int64
}

// UserID 返回握手 JWT 的 subject（owner 过滤键，对齐 getUserId()）。
func (c *sseConn) UserID() string { return c.userID }

// SendEvent 同步写一帧（对齐 synchronized sendKuboardEvent）。
//
// 写失败 ⇒ 关连接：读循环随即退出并走 RemoveEmitter 清理注册
// （原版 IOException ⇒ session.close ⇒ @OnClose removeEmitter 同链路）。
func (c *sseConn) SendEvent(e SseEvent) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closing.Load() {
		return
	}
	if c.replaying {
		c.pending = append(c.pending, e)
		return
	}
	c.emitLocked(e)
}

// writeJSONLocked 写一帧（调用方须持 sendMu）。
func (c *sseConn) writeJSONLocked(v any) {
	_ = c.ws.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	if err := c.ws.WriteJSON(v); err != nil {
		_ = c.ws.Close()
	}
}

// emitLocked 发出一个事件帧，并推进该 topic 的已发水位。
//
// 去重口径：seq ≤ 该 topic 已发水位 ⇒ 这条已经发过（多半是补发时已补齐，
// 实时路由又把同一事件送来）⇒ 跳过，**不重复发**。
//
// 为什么需要它：补发快照与实时路由之间存在窗口 —— 事件可能先被补发、
// 后才被实时路由送到（发布侧入历史早于路由到订阅者）⇒ 不去重就会双发。
func (c *sseConn) emitLocked(e SseEvent) {
	if e.Seq > 0 {
		topic := sseTopicNameOfEvent(e)
		if e.Seq <= c.lastSentSeq[topic] {
			return
		}
		c.lastSentSeq[topic] = e.Seq
	}
	c.writeJSONLocked(e)
}

// beginReplay 标记进入补发状态（此后的实时事件只进 pending）。
func (c *sseConn) beginReplay() {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.replaying = true
}

// flushReplayTopic 写补发状态帧 + 补发该 topic 的历史事件。
//
// 状态帧**先写** ⇒ 消费侧先知道「这次补发有没有缺口」，再收事件帧。
func (c *sseConn) flushReplayTopic(status SseReplayStatus, history []SseEvent) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.writeJSONLocked(status)
	for _, e := range history {
		c.emitLocked(e)
	}
}

// endReplay 结束补发：冲刷积压的实时事件并退出补发状态。
func (c *sseConn) endReplay() {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	for _, e := range c.pending {
		c.emitLocked(e)
	}
	c.pending = nil
	c.replaying = false
}

// handleSSEWS 是 /k8s-ws/sse/{clientId} 的握手与会话主循环。
func (s *Services) handleSSEWS(w http.ResponseWriter, r *http.Request) {
	clientID := r.PathValue("clientId")
	if clientID == "" {
		http.Error(w, "clientId missing", http.StatusBadRequest)
		return
	}

	// JWT：浏览器 WS 无法自定义头 ⇒ access_token query 优先、Authorization
	// 兜底（exec 终端同款取法；原版 Spring Security 在握手期读同一 query）。
	token := r.URL.Query().Get("access_token")
	if token == "" {
		token = auth.BearerToken(r.Header.Get("Authorization"))
	}
	kp, err := s.Keys.Keys()
	if err != nil {
		http.Error(w, "key error", http.StatusInternalServerError)
		return
	}
	claims, err := kp.Parse(token)
	if err != nil {
		// 握手前给 401（原版未认证握手被 Spring Security 拒绝，等价）。
		http.Error(w, "未认证", http.StatusUnauthorized)
		return
	}
	// #112：补会话生命周期闸（StaleLogin 踢出 / JWT 黑名单 / 账号禁用）。
	if code, msg := s.checkStreamSessionGate(claims.Subject, claims.Username, claims.Source, claims.ID); code != 0 {
		http.Error(w, msg, code)
		return
	}

	// #97：19095 关停中拒绝新握手。
	if s.streamShuttingDown() {
		http.Error(w, "服务正在关停", http.StatusServiceUnavailable)
		return
	}
	// 升级（原版未做 Origin 强校验，凭证即 token——exec 终端同款）。
	up := websocket.Upgrader{
		CheckOrigin:     func(*http.Request) bool { return true },
		ReadBufferSize:  8192,
		WriteBufferSize: 8192,
	}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade 失败时响应已写出
	}
	// #107：入站帧大小上限（对齐原版容器上限 32769）。
	ws.SetReadLimit(wsReadLimit)
	// #97：登记到 19095 连接表，关停时统一断开。
	if !s.storeStreamConn(ws) {
		_ = ws.Close()
		return
	}
	defer s.removeStreamConn(ws)

	conn := &sseConn{
		clientID:    clientID,
		userID:      claims.Subject,
		ws:          ws,
		lastSentSeq: map[string]int64{},
	}
	// 续传游标：握手 query 的 last_seq；未携带 ⇒ 0（= 从头开始，不补发）。
	conn.lastSeq = sseQueryInt64(r, "last_seq")
	conn.lastHeartBeat.Store(time.Now().UnixMilli())
	if !s.sseManager.RegisterEmitterIfAbsent(clientID, conn) {
		// 同一 clientId 已有活跃连接：拒绝新连接，避免顶掉旧订阅 +
		// 旧连接退出时误摘新连接的订阅（事件静默丢失）。
		logx.Warn("SSE 连接被拒绝：clientId 已被占用", "clientId", clientID, "userId", conn.userID)
		_ = conn.ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "clientId already in use"),
			time.Now().Add(time.Second))
		_ = conn.ws.Close()
		return
	}
	logx.Debug("SSE 连接建立", "clientId", clientID, "userId", conn.userID)

	// 心跳看门狗（对齐原版 "sse-wait-…-monitor" 守护线程）。
	stopMonitor := make(chan struct{})
	go func() {
		ticker := time.NewTicker(sseMonitorTick)
		defer ticker.Stop()
		for {
			select {
			case <-stopMonitor:
				return
			case <-ticker.C:
				last := time.UnixMilli(conn.lastHeartBeat.Load())
				if time.Since(last) <= sseHeartbeatTimeout {
					continue
				}
				// 原版：session.isOpen ⇒ close(NORMAL_CLOSURE, "心跳超时")。
				_ = conn.ws.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, "心跳超时"),
					time.Now().Add(time.Second))
				_ = conn.ws.Close()
				return
			}
		}
	}()

	// 会话主循环：读帧 → 刷新心跳 → 解析指令；退出即清理注册。
	reason := "WebSocket 连接关闭"
	for {
		_, msg, err := conn.ws.ReadMessage()
		if err != nil {
			// onClose（1000/1001 正常关闭帧）⇒ "连接关闭"；onError（网络错/
			// 异常关闭码）⇒ "连接异常"——对齐原版两个回调的 reason 分流。
			if ce, ok := errors.AsType[*websocket.CloseError](err); ok {
				if ce.Code != websocket.CloseNormalClosure && ce.Code != websocket.CloseGoingAway {
					reason = "WebSocket 连接异常"
				}
			} else {
				reason = "WebSocket 连接异常"
			}
			break
		}
		conn.lastHeartBeat.Store(time.Now().UnixMilli())
		// 原版 onMessage：message.indexOf("{") == 0 才解析（非 JSON 帧静默忽略）。
		if len(msg) == 0 || msg[0] != '{' {
			continue
		}
		var cmd SseChannelCommand
		if err := json.Unmarshal(msg, &cmd); err != nil {
			// 首字符是 '{' 但解析失败：原版 KbObjectMapper.readObject 抛异常
			// ⇒ @OnMessage 异常 ⇒ onError ⇒ close + removeEmitter——对齐为
			// 直接断开（reason 走异常分流），不是静默忽略。
			reason = "WebSocket 连接异常"
			_ = conn.ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, err.Error()),
				time.Now().Add(time.Second))
			_ = conn.ws.Close()
			break
		}
		s.sseHandleCommand(conn, cmd)
	}

	close(stopMonitor)
	conn.closing.Store(true)
	s.sseManager.RemoveEmitterIf(clientID, reason, conn)
	logx.Debug("SSE 连接断开", "clientId", clientID, "reason", reason)
}

// sseHandleCommand 分派入站指令（对齐 SseWebSocket.handleMessage 的
// heartbeat / subscribe / unsubscribe 三分支，未知指令忽略）。
func (s *Services) sseHandleCommand(conn *sseConn, cmd SseChannelCommand) {
	switch cmd.Instruction {
	case "heartbeat":
		// 心跳已在读循环刷新 lastHeartBeat，这里无动作（原版仅 debug 日志）。
	case "subscribe":
		for _, topic := range cmd.Topics {
			name := sseTopicNameOf(topic)
			s.sseManager.AddEmitter(conn.clientID, name, conn)
			logx.Debug("SSE client subscribed", "clientId", conn.clientID, "topic", name)
		}
		// 断点续传（issue #28）：客户端带游标 ⇒ 补发中断窗口内的事件。
		//
		// 顺序要点：先入订阅表再补发 ⇒ 补发窗口内到达的新事件也会被路由到
		// 本连接（进 pending，flushReplay 后冲刷）⇒ 不漏。
		if since, ok := sseSubscribeSinceSeq(cmd, conn); ok && since > 0 {
			s.sseReplayTopics(conn, cmd.Topics, since)
		}
	case "unsubscribe":
		for _, topic := range cmd.Topics {
			name := sseTopicNameOf(topic)
			s.sseManager.RemoveEmitterFromTopic(conn.clientID, name)
			logx.Debug("SSE client unsubscribed", "clientId", conn.clientID, "topic", name)
		}
	}
}
