package service

// exec 终端 WebSocket 服务（ISSUE-021）。
//
// 原版协议（orig bundle K8sTerminal-CnEJnsnJ.js 逆向实证）：
//
//	浏览器 → 后端 WS：
//	  {ws,wss}://{host}/k8s-ws/{clusterId}/api/v1/namespaces/{ns}/pods/{pod}/exec
//	    ?stdin=true&stdout=true&stderr=true&tty=true&command=...&charset=...&container=...
//	    &access_token={JWT}&kb_protocol_type=text
//	浏览器 TEXT 帧（首字符为标记）：
//	  '0'+base64(stdin 数据)     普通输入
//	  '0'（空 payload）          30s 心跳
//	  '4'+base64('{"Width":C,"Height":R}')  终端 resize（onopen 后立即发一次）
//	  '9PING{ts}'                10s 测速 → 后端回 '9PONG{ts}'
//	后端 → 浏览器 TEXT 帧：
//	  '0'+base64(stdout 数据)
//	  '9PONG{ts}'
//	  裸文本 '[ExecError]code=N;reason=...'（前端据此渲染错误态）
//	欢迎语：连上后发 '0'+b64("[WelcomeKuboard]") 与 "[WelcomeKuboard2]"
//	  （前端翻译为「欢迎使用 ... 您在此终端中的操作将被记录到审计日志。」横幅）
//	关闭：正常结束 close(1000,"")；前端对 1000/switch 静默，其余按异常断开渲染。
//
// 后端 ↔ 集群 apiserver：k8s exec WebSocket，子协议 v4.channel.k8s.io，
// 二进制帧首字节为通道号（0 stdin / 1 stdout / 2 stderr / 3 error / 4 resize）。
// charset=GBK/GB18030/GB2312 时按 x/text GB18030（EUC-CN 兼容超集）双向转换。

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/oekit/logx"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// k8s exec WS 子协议与通道号（v4.channel.k8s.io）。
const (
	k8sExecSubProtocol = "v4.channel.k8s.io"
	k8sChanStdin       = 0
	k8sChanStdout      = 1
	k8sChanStderr      = 2
	k8sChanError       = 3
	k8sChanResize      = 4
)

// registerExecWSRoute 把 exec 终端路由挂到 19095 mux（与 logstream 同端口）。
func (s *Services) registerExecWSRoute(mux *http.ServeMux) {
	mux.HandleFunc("/k8s-ws/{clusterId}/api/v1/namespaces/{namespace}/pods/{name}/exec", s.handleExecWS)
}

// k8sStatus 对应 v4.channel.k8s.io error 通道的 Status JSON。
type k8sStatus struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	Reason  string `json:"reason"`
	Code    int    `json:"code"`
}

func (s *Services) handleExecWS(w http.ResponseWriter, r *http.Request) {
	// 原版 K8sExecWebSocket 的 startTime：审计条目的 reqTime/duration 基准。
	execWSStartTime := time.Now()
	// JWT：浏览器 WS 无法自定义头，orig 用 access_token query 传（头作兜底）。
	kp, err := s.Keys.Keys()
	if err != nil {
		http.Error(w, "key error", http.StatusInternalServerError)
		return
	}
	token := r.URL.Query().Get("access_token")
	if token == "" {
		token = auth.BearerToken(r.Header.Get("Authorization"))
	}
	claims, err := kp.Parse(token)
	if err != nil {
		http.Error(w, "未认证", http.StatusUnauthorized)
		return
	}
	// #112：补会话生命周期闸（StaleLogin 踢出 / JWT 黑名单 / 账号禁用）。
	if code, msg := s.checkStreamSessionGate(claims.Subject, claims.Username, claims.Source, claims.ID); code != 0 {
		http.Error(w, msg, code)
		return
	}

	clusterID := r.PathValue("clusterId")
	namespace := r.PathValue("namespace")
	podName := r.PathValue("name")
	charset := r.URL.Query().Get("charset")
	container := r.URL.Query().Get("container")

	// ---- RBAC 授权判定（对齐原版 K8sExecWebSocket.java:124-136 的
	// userAuthority.evaluate：namespace 作用域 / group="" / resource="pods/exec" /
	// cluster=clusterId.split(".")[0] / containsUid=true / verb=create）----
	//
	// 为什么必须放在 up.Upgrade 之前：WebSocket 握手一旦完成（101）就无法再改
	// 状态码，403 只能靠 HTTP 响应给出 ⇒ 判定必须发生在握手之前。
	// 为什么必须放在连集群之前：JWT 只证明"是谁"，不证明"能做什么"；
	// 放行即等于允许进入任意 Pod 执行命令（越权）。
	clusterKey, _, _ := strings.Cut(clusterID, ".")
	authority, err := auth.GetAuthority(s.DB, claims.Source, claims.Subject)
	if err != nil {
		http.Error(w, "计算权限失败", http.StatusInternalServerError)
		return
	}
	if !authority.Evaluate(&authz.ApiResource{
		ScopeType:   authz.ScopeNamespace,
		Group:       "",
		Resource:    "pods/exec",
		Verb:        authz.VerbCreate,
		Cluster:     clusterKey,
		Namespace:   namespace,
		ContainsUID: true,
		Acceptable:  true,
	}) {
		msg := "用户没有权限针对对象 " + clusterKey + "/" + namespace + "/" + podName + " 执行 pods/exec 操作"
		// 原版 K8sExecWebSocket.logAuditEvent()：拒绝握手时同样落审计。
		s.auditWriteWsDeniedEvent(claims.Subject, claims.Username, claims.Source,
			"pods/exec", clusterID, namespace, podName, http.StatusForbidden,
			execWSStartTime, msg)
		http.Error(w, msg, http.StatusForbidden)
		return
	}

	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		http.Error(w, "cluster not found", http.StatusNotFound)
		return
	}
	cl, err := cluster.BuildClient(&row)
	if err != nil {
		http.Error(w, "client error", http.StatusInternalServerError)
		return
	}

	// #97：19095 关停中拒绝新握手（Shutdown 已开始的窗口内不再接受新 WS 会话）。
	if s.streamShuttingDown() {
		http.Error(w, "服务正在关停", http.StatusServiceUnavailable)
		return
	}
	// 升级浏览器侧 WebSocket（orig 未做 Origin 强校验，凭证即 token）。
	up := websocket.Upgrader{
		CheckOrigin:     func(*http.Request) bool { return true },
		ReadBufferSize:  8192,
		WriteBufferSize: 8192,
	}
	bws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade 失败时响应已写出
	}
	// #107：入站帧大小上限（对齐原版容器上限 32769，超限 gorilla 直接 1009 断开）。
	bws.SetReadLimit(wsReadLimit)
	// #97：登记到 19095 连接表，关停时统一发关闭帧并断开（hijacked 连接不受 Shutdown 管理）。
	if !s.storeStreamConn(bws) {
		_ = bws.Close()
		return
	}
	defer s.removeStreamConn(bws)

	// 组 apiserver exec URL（command 可多值，url.Values.Encode 会重新转义 %2F 等）。
	kq := url.Values{}
	for _, c := range r.URL.Query()["command"] {
		kq.Add("command", c)
	}
	for _, k := range []string{"stdin", "stdout", "stderr", "tty"} {
		kq.Set(k, r.URL.Query().Get(k))
	}
	if container != "" {
		kq.Set("container", container)
	}
	// gorilla 只认 ws://wss:// scheme；集群登记的是 https://（orig Java 用 wss，
	// 前端拼 URL 时按 location.protocol 换 ws/wss）。
	kubeHost := strings.Replace(strings.Replace(cl.Host, "https://", "wss://", 1), "http://", "ws://", 1)
	kubeURL := kubeHost + "/api/v1/namespaces/" + namespace + "/pods/" + podName + "/exec?" + kq.Encode()

	hdr := http.Header{}
	if cl.BearerToken != "" {
		hdr.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	dialer := websocket.Dialer{
		TLSClientConfig:  cl.TLSConfig,
		HandshakeTimeout: 15 * time.Second,
		Subprotocols:     []string{k8sExecSubProtocol},
	}
	kws, resp, err := dialer.Dial(kubeURL, hdr)
	if err != nil {
		reason := "连接[" + clusterID + " - " + cl.Host + "]失败" + err.Error()
		if resp != nil {
			reason = strings.TrimSpace(respStatusSummary(resp))
		}
		s.auditWriteWsSessionEvent(claims.Subject, claims.Username, claims.Source,
			"pods/exec", clusterID, namespace, podName, http.StatusBadGateway,
			execWSStartTime, reason)
		br := &browserConn{ws: bws}
		execFailAligned(br, reason)
		return
	}
	defer func() { _ = kws.Close() }()

	br := &browserConn{ws: bws}
	// welcome 延迟到首个 pod 输出（对齐 orig：失败会话无 welcome、成功会话 shell 启动即有输出）。
	var welcomeOnce sync.Once
	sendWelcome := func() {
		welcomeOnce.Do(func() {
			// 开场空 stdout 帧（对齐 orig frame#0：'1' len=1）+ 欢迎标记（前端翻译为审计横幅）
			br.sendText("1")
			br.sendText("1" + base64Std([]byte("[WelcomeKuboard]")))
			br.sendText("1" + base64Std([]byte("[WelcomeKuboard2]")))
		})
	}

	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }

	// 泵 A：apiserver → 浏览器。
	go func() {
		defer stop()
		for {
			mt, data, err := kws.ReadMessage()
			if err != nil {
				logx.Debug("exec 会话上游读结束", "cluster", clusterID, "namespace", namespace, "pod", podName, "err", err)
				return
			}
			if len(data) == 0 {
				continue
			}
			// ⚠️ 绝不打印帧内容：data[1:] 是容器输出（含终端回显的用户输入，
			// 可能含口令 / env / 配置文件片段）。此前这里逐帧打 hex 头部 ⇒
			// 凭据以 hex 形式落 stdout，且逐帧无上限撑爆日志。
			// 只记通道号与长度。
			logx.Debug("exec 会话上游帧", "cluster", clusterID, "namespace", namespace,
				"pod", podName, "mt", mt, "len", len(data), "channel", data[0])
			switch data[0] {
			case k8sChanStdout, k8sChanStderr:
				// apiserver 建立通道后先发 len=1 的空通道确认帧——不算真实输出，
				// 不触发 welcome 也不转发（否则失败会话会多渲染欢迎横幅）
				if len(data) > 1 {
					sendWelcome()
					payload := charsetToBrowser(charset, data[1:])
					br.sendText("1" + base64Std(payload))
				}
			case k8sChanError:
				// 对齐 orig Java 收尾帧序（bundle+探针实证）：
				// '3'+b64(错误原文) → '1'+b64(会话已断开横幅) → '1'+b64([ExecError]code=1006;...) → close 1000
				var st k8sStatus
				_ = json.Unmarshal(data[1:], &st)
				msg := st.Message
				if msg == "" {
					msg = string(data[1:])
				}
				execFailAligned(br, msg)
				return
			case k8sChanResize:
				// apiserver 不会下发 resize，忽略。
			default:
				logx.Debug("exec 会话上游未知通道", "cluster", clusterID, "namespace", namespace,
					"pod", podName, "channel", data[0])
			}
		}
	}()

	// 泵 B：浏览器 → apiserver。
	go func() {
		defer stop()
		for {
			_, data, err := bws.ReadMessage()
			if err != nil {
				return
			}
			if len(data) == 0 {
				continue
			}
			switch data[0] {
			case '0':
				payload := b64decode(string(data[1:]))
				if len(payload) == 0 {
					continue // 30s 心跳空帧
				}
				_ = kws.WriteMessage(websocket.BinaryMessage,
					append([]byte{k8sChanStdin}, charsetToPod(charset, payload)...))
			case '4':
				payload := b64decode(string(data[1:]))
				if len(payload) > 0 {
					_ = kws.WriteMessage(websocket.BinaryMessage,
						append([]byte{k8sChanResize}, payload...))
				}
			case '9':
				if strings.HasPrefix(string(data), "9PING") {
					br.sendText("9PONG" + string(data[5:]))
				}
			}
		}
	}()

	<-done
	closeBrowser(br)
	// 原版 K8sExecWebSocket onClose/onError 每会话落一条审计（成功 101）。
	s.auditWriteWsSessionEvent(claims.Subject, claims.Username, claims.Source,
		"pods/exec", clusterID, namespace, podName, http.StatusSwitchingProtocols,
		execWSStartTime, "")
}

// browserConn 封装浏览器侧写（kube 泵与 PONG 应答并发写，gorilla 要求串行化）。
type browserConn struct {
	mu sync.Mutex
	ws *websocket.Conn
}

func (b *browserConn) sendText(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// 写超时：慢客户端（标签页挂后台 / 代理缓冲 / TCP 窗口打满）不读也不关
	// ⇒ WriteMessage 永久阻塞，钉住 goroutine 与上游 exec 会话；
	// closeBrowser 还要抢同一把 mu，无法从另一侧解开。
	// 与 sse_server.go 既有做法同口径（原版无超时，这里加界）。
	_ = b.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = b.ws.WriteMessage(websocket.TextMessage, []byte(s))
}

// execFailAligned 对齐 orig Java 失败收尾帧序（orig 探针实证 frame#1/#2/#3）：
// '3'+b64(错误原文) → '1'+b64("\r\n\r\n[ExecBackendSocketListener]会话已断开 ")
// → '1'+b64("[ExecError]code=1006;reason=同前缀横幅") → close(1000,"")。
// 前端对 '3' 帧原文写进终端、[ExecError] 命中后弹重连对话框。
func execFailAligned(br *browserConn, msg string) {
	br.sendText("3" + base64Std([]byte(msg)))
	tail := "\r\n\r\n[ExecBackendSocketListener]会话已断开 "
	br.sendText("1" + base64Std([]byte(tail)))
	br.sendText("1" + base64Std([]byte("[ExecError]code=1006;reason="+tail)))
	closeBrowser(br)
}

func closeBrowser(br *browserConn) {
	br.mu.Lock()
	defer br.mu.Unlock()
	_ = br.ws.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = br.ws.Close()
}

// respStatusSummary 摘要 apiserver 拒绝时的响应体（Status JSON 或纯文本）。
func respStatusSummary(resp *http.Response) string {
	if resp.Body == nil {
		return http.StatusText(resp.StatusCode)
	}
	defer resp.Body.Close()
	var st k8sStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err == nil && st.Message != "" {
		return st.Message
	}
	return http.StatusText(resp.StatusCode)
}

func b64decode(s string) []byte {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b
	}
	return nil
}

// charsetToBrowser 把 pod 输出转成浏览器侧编码（UTF-8 直通）。
func charsetToBrowser(charset string, b []byte) []byte {
	switch strings.ToUpper(charset) {
	case "", "UTF-8":
		return b
	case "GBK", "GB18030", "GB2312":
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), b)
		if err != nil {
			return b
		}
		return out
	default:
		return b
	}
}

// charsetToPod 把浏览器输入转成 pod 侧编码（UTF-8 直通）。
func charsetToPod(charset string, b []byte) []byte {
	switch strings.ToUpper(charset) {
	case "", "UTF-8":
		return b
	case "GBK", "GB18030", "GB2312":
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), b)
		if err != nil {
			return b
		}
		return out
	default:
		return b
	}
}
