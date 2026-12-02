package service

// 独立日志流式服务（ISSUE-004 根治）：
//
//	Hertz(netpoll) 下 chunked/Hijack 两种流式写法均不工作（实测响应头都不回），
//	因此绕开 Hertz——用标准库 net/http 起独立端口（默认 :19095），完全标准库实现：
//	  GET /k8s-ws/logstream?clusterId&namespace&podName&tailLines
//	  WS  /k8s-ws/{clusterId}/.../exec   （exec 终端，ISSUE-021）
//	  WS  /k8s-ws/sse/{clientId}         （plan SSE 通道，ISSUE-049 L4 后半）
//	行为：JWT 校验（复用 KeyPair.Parse）→ RBAC 授权判定 → 集群客户端 follow 拉流 → chunked 泵出。
//	CORS：浏览器从主后端页面跨端口访问，预检与响应均放行。
//
// RBAC（对齐原版 cn/kuboard/k8s/websocket/K8sLogWebSocket.java:157-186）：
//	原版构造 KuboardUrlApiResourceRuntime（namespace 作用域 / group="" /
//	resource="pods/log" / cluster=clusterId.split(".")[0] / containsUid=true /
//	verb=get）后调 userAuthority.evaluate，**不通过则置 403 + 写审计事件 +
//	closeSession**。此前 Go 侧只做 JWT 认证（只证明"是谁"，不证明"能做什么"），
//	⇒ 任何持合法 JWT 的用户都能读任意命名空间的 Pod 日志（越权）。

import (
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

const logStreamPortDefault = "19095"

// StartLogStreamServer 启动独立日志流端口（幂等，进程内仅一次）。
func (s *Services) StartLogStreamServer() {
	mux := http.NewServeMux()
	mux.HandleFunc("/k8s-ws/logstream", s.handleLogStream)
	s.registerExecWSRoute(mux)
	// plan SSE WebSocket（原版 /k8s-ws/sse/{clientId}，与 exec 同款
	// 标准库 upgrade——Hertz 下 upgrade 不可用）。
	s.registerSseRoute(mux)
	// 反向代理探测 WS（原版 /k8s-ws/probe，permitAll；同端口同标准库 upgrade）。
	s.registerProbeRoute(mux)

	addr := ":" + logStreamPortDefault
	if v := os.Getenv("LOGSTREAM_PORT"); v != "" {
		addr = ":" + v
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !strings.Contains(err.Error(), "Server closed") {
			println("[logstream] server error:", err.Error())
		}
	}()
}

// handleLogStream 是日志流 handler。
//
// 抽成方法（原先是 StartLogStreamServer 内的闭包）是为了让单测能直接把它挂到
// httptest 上——闭包无法在测试里拿到，鉴权分支也就无法被钉住；行为逐字不变。
func (s *Services) handleLogStream(w http.ResponseWriter, r *http.Request) {
	// 原版 K8sLogWebSocket 的 startTime：审计条目的 reqTime/duration 基准。
	logStreamStartTime := time.Now()
	origin := r.Header.Get("Origin")
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// JWT 校验（复用 KeyPair.Parse）
	kp, err := s.Keys.Keys()
	if err != nil {
		http.Error(w, "key error", http.StatusInternalServerError)
		return
	}
	token := auth.BearerToken(r.Header.Get("Authorization"))
	claims, err := kp.Parse(token)
	if err != nil {
		http.Error(w, "未认证", http.StatusUnauthorized)
		return
	}

	clusterID := r.URL.Query().Get("clusterId")
	namespace := r.URL.Query().Get("namespace")
	podName := r.URL.Query().Get("podName")
	if clusterID == "" || podName == "" {
		http.Error(w, "参数缺失", http.StatusBadRequest)
		return
	}

	// ---- RBAC 授权判定（对齐原版 K8sLogWebSocket 的 userAuthority.evaluate）----
	//
	// 为什么必须放在连集群之前：JWT 只证明"是谁"，不证明"能做什么"；
	// 一旦向上游发起 pods/log 请求，任何持合法 JWT 的用户都能读到任意
	// 命名空间的 Pod 日志（越权）。判定不通过 ⇒ 403，且**绝不发上游请求**。
	//
	// cluster 取 clusterId.split(".")[0]（原版 K8sLogWebSocket.java:162
	// 同形）：clusterId 可能带域名后缀，授权模型里存的是第一段。
	authority, err := auth.GetAuthority(s.DB, claims.Source, claims.Subject)
	if err != nil {
		http.Error(w, "计算权限失败", http.StatusInternalServerError)
		return
	}
	if !authority.Evaluate(&authz.ApiResource{
		ScopeType:   authz.ScopeNamespace,
		Group:       "",
		Resource:    "pods/log",
		Verb:        authz.VerbGet,
		Cluster:     strings.Split(clusterID, ".")[0],
		Namespace:   namespace,
		ContainsUID: true,
		Acceptable:  true,
	}) {
		msg := "用户没有权限针对对象 " + clusterID + "/" + namespace + "/" + podName + " 执行 pods/log 操作"
		// 原版 K8sLogWebSocket.logAuditEvent()：拒绝连接时同样落审计。
		s.auditWriteWsDeniedEvent(claims.Subject, claims.Username, claims.Source,
			"pods/log", clusterID, namespace, podName, http.StatusForbidden,
			logStreamStartTime, msg)
		http.Error(w, msg, http.StatusForbidden)
		return
	}

	tailLines := r.URL.Query().Get("tailLines")
	if tailLines == "" {
		tailLines = "2000"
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
	full := cl.Host + "/api/v1/namespaces/" + namespace + "/pods/" + podName + "/log?follow=true&tailLines=" + tailLines
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, full, nil)
	if err != nil {
		http.Error(w, "request error", http.StatusInternalServerError)
		return
	}
	// ⚠ 必须带上集群凭据：apiserver 对匿名请求一律 401（响应体是 K8s Status
	// 而非本服务的错误文案，容易被误判成「RBAC 不通过」）。
	// 写法对齐 biz/service/cluster_sync.go、cluster_cache2.go、cd.go：
	// BearerToken 非空才设头（空则保持匿名，由 apiserver 自行判定）。
	if cl.BearerToken != "" {
		upReq.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(upReq)
	if err != nil {
		http.Error(w, "连接["+clusterID+" - "+cl.Host+"]失败"+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(resp.StatusCode)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	buf := make([]byte, 32*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
