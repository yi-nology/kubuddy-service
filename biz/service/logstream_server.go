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
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/obs"
)

const logStreamPortDefault = "19095"

// logStreamWriteTimeout 是日志流每次写客户端的截止时间（#109）。
// 与 k8s_proxy.go 的 conn.SetWriteTimeout(10s) / exec sendText / sse 写超时同口径。
const logStreamWriteTimeout = 10 * time.Second

// StartLogStreamServer 启动独立日志流端口（幂等，进程内仅一次）。
func (s *Services) StartLogStreamServer() {
	// 端口来自配置层（Nacos 托管面之一，issue #16）；env 名沿用 LOGSTREAM_PORT
	// ⇒ 行为不变（config.Load 把该 env 读进 Config.LogStreamPort）。
	port := logStreamPortDefault
	if s.Cfg != nil && s.Cfg.LogStreamPort > 0 {
		port = strconv.Itoa(s.Cfg.LogStreamPort)
	}
	addr := ":" + port
	srv := s.newLogStreamServer(addr)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 该端口承载 exec 终端 / 日志流 / plan SSE / probe 四条能力，
			// 启动失败 ⇒ 四条能力同时静默消失，必须进统一日志管道（此前是裸 println）。
			logx.Error("日志流服务启动失败", "addr", addr, "err", err)
		}
	}()
	logx.Info("日志流服务已启动", "addr", addr)
}

// newLogStreamServer 组装 19095 的 *http.Server 并登记关停 ctx（StartLogStreamServer
// 与关停回归测试共用）。
func (s *Services) newLogStreamServer(addr string) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/k8s-ws/logstream", s.handleLogStream)
	s.registerExecWSRoute(mux)
	// plan SSE WebSocket（原版 /k8s-ws/sse/{clientId}，与 exec 同款
	// 标准库 upgrade——Hertz 下 upgrade 不可用）。
	s.registerSseRoute(mux)
	// 反向代理探测 WS（原版 /k8s-ws/probe，permitAll；同端口同标准库 upgrade）。
	s.registerProbeRoute(mux)
	// 审计查询对外接口（ISSUE-27）：平台按时间范围 + 游标拉审计事件，
	// 不需要知道物理分表 ⇒ 落 19095（主端口是对拍契约面，不能加路由）。
	s.registerAuditQueryRoute(mux)

	// 健康探针：部署清单此前**完全没有** liveness/readinessProbe。
	// ⚠️ 不能挂主端口：/actuator/health 必须保持 404、/healthz 必须返回
	// index.html（都是已验证的对拍契约，见 biz/service/routes.go 注释）。
	// 19095 不在对拍矩阵内，原版无对应物 ⇒ 这里是唯一安全的落点。
	// 无需认证、不含任何敏感信息。
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// 就绪探针：带依赖判定（DB 必查；Redis 仅在启用 Redis 通道时查）。
	// 与 /healthz 的分工：/healthz 是**静态存活**探针（依赖故障不该引发重启风暴），
	// /readyz 是**就绪**探针（依赖不可用 ⇒ 503，不进流量但进程留着）。
	mux.HandleFunc("/readyz", s.handleReadyz)

	// 指标端点：Prometheus text 格式，**只暴露进程内既有计数**，不引入新依赖。
	// ⚠️ 同样不能挂主端口（任何新路径都会落进契约闸的 precheck/spaKind 判定，
	// 单段无点路径会被判成 spaAny 返回 index.html ⇒ 新增一个与原版不一致的 URL）。
	mux.HandleFunc("/metrics", s.handleMetrics)

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		// 慢客户端不得长期占住 handler goroutine（logstream 泵只在写失败时退出）。
		IdleTimeout: 120 * time.Second,
	}
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	s.logStreamSrvMu.Lock()
	s.logStreamSrv = srv
	s.logStreamShutdownCtx = shutdownCtx
	s.logStreamShutdownCancel = shutdownCancel
	// 重新启动（单测/重启路径）复位关停标志，避免新连接被误拒。
	s.streamLife.shuttingDown.Store(false)
	s.logStreamSrvMu.Unlock()
	return srv
}

// StopLogStreamServer 有界关闭 19095 独立端口（#97）。
//
// 此前只调 srv.Shutdown：Shutdown **不取消活跃请求的 r.Context()**（直到连接关闭）、
// 也**不跟踪 / 不等待 / 不关闭 hijacked 连接** ⇒ 在飞的 logstream 长流让 Shutdown
// 固定等到预算超时（随后进程退出硬切 1006），exec / plan SSE / probe 的 WS 连接
// 更是立即失管（同样硬断）。现在按连接类型分别收尾：
//  1. 置关停标志 ⇒ 新 WS 握手直接 503，不进 upgrade；
//  2. 关闭已登记的 hijacked WS 连接（先发 1001 关闭帧再关 socket）；
//  3. 取消 19095 关停 ctx ⇒ 在飞 logstream 的上游请求 ctx 随之取消，handler 立刻返回；
//  4. srv.Shutdown 关 listener 并有界等待剩余活跃请求；超时再用 srv.Close 强制结束。
//
// 幂等；超时只告警、不改退出码（被关闭的长连接本身不该拖住关停）。
func (s *Services) StopLogStreamServer(ctx context.Context) error {
	s.logStreamSrvMu.Lock()
	srv := s.logStreamSrv
	s.logStreamSrv = nil
	cancel := s.logStreamShutdownCancel
	s.logStreamSrvMu.Unlock()
	if srv == nil {
		return nil
	}
	// 1/2. 关停标志（closeActiveStreamConns 内置）+ 断开全部 hijacked WS 连接。
	s.closeActiveStreamConns()
	// 3. 取消普通长流的上游请求 ctx（已启动的 handler 经 bindStreamShutdown 感知）。
	if cancel != nil {
		cancel()
	}
	// 4. 关闭 listener 并等待剩余活跃 HTTP 请求退出；超时强制关闭。
	if err := srv.Shutdown(ctx); err != nil {
		logx.Warn("日志流服务关停未在预算内完成，强制关闭连接", "err", err)
		_ = srv.Close()
		return err
	}
	logx.Info("日志流服务已关停")
	return nil
}

// handleMetrics 输出 Prometheus 文本格式的少量进程内指标。
//
// 覆盖面刻意保守：只报**已经存在、零额外开销**的量（SSE 连接/订阅数、
// 增量同步循环数、本实例是否调度 leader、worker 是否正在关停）。
// 请求级指标由访问日志承担（日志可聚合），这里不重复造计数器。
func (s *Services) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// 运行态 gauge：先刷新再抓取（值来自进程内实时状态）。
	obs.SetSSEConnections(s.sseManager.ActiveConnectionCount())
	obs.SetSSESubscriptions(s.sseManager.ActiveSubscriptionCount())
	obs.SetIncrementalSyncLoops(runningIncrementalCount())
	obs.SetSchedulerLeader(s.isLeader())
	s.workerMu.Lock()
	stopping := s.workerStopping
	s.workerMu.Unlock()
	obs.SetWorkersStopping(stopping)
	s.refreshRuntimeMetrics()
	// 抓取面：oekit/metrics 的 Registry（issue #17 判据 1）。
	//
	// ⚠ 指标名与此前手写口径**逐字一致**（kubuddy_sse_active_connections 等）
	// ⇒ 平台既有看板 / 告警不破；只是从手写文本迁到正规 Collector。
	// ⚠ 19095 不在 819 例黄金对拍矩阵内 ⇒ 抓取面变化不影响对拍契约。
	obs.Handler().ServeHTTP(w, r)
}

// refreshRuntimeMetrics 刷新连接池与集群水位指标（issue #17 判据 1）。
//
// ⚠ 失败只记日志、**不阻断抓取**：DB 挂了不该让 /metrics 返 500 ⇒ 抓取面
// 本身必须在依赖故障时仍然活着（否则平台会误判「实例已下线」）。
func (s *Services) refreshRuntimeMetrics() {
	if s.DB == nil {
		return
	}
	if sqlDB, err := s.DB.DB(); err == nil && sqlDB != nil {
		st := sqlDB.Stats()
		obs.SetDBPool(st.OpenConnections, st.Idle, st.MaxOpenConnections, st.WaitCount)
	}
	if s.redisProbe != nil {
		st := s.redisProbe.PoolStats()
		obs.SetRedisPool(int(st.TotalConns), int(st.IdleConns), int64(st.WaitCount))
	}
	type statusCount struct {
		Status string `gorm:"column:health_status"`
		N      int64  `gorm:"column:n"`
	}
	var rows []statusCount
	if err := s.DB.Model(&db.TableCluster{}).
		Select("COALESCE(cache_health_status, 'unknown') as health_status, count(*) as n").
		Group("health_status").Scan(&rows).Error; err != nil {
		logx.Debug("刷新集群水位指标失败", "err", err)
		return
	}
	byStatus := map[string]int{}
	for _, row := range rows {
		byStatus[row.Status] += int(row.N)
	}
	obs.SetClusterSyncWatermark(byStatus)
	// ISSUE-153：最近一次集群同步成功时间。此前只注册了 gauge、全仓没有调用方
	// ⇒ 抓取面恒为 0（新指标面「有名字没数据」）。取成功全量同步任务里
	// full_sync_end_time 的最大值；没有成功任务时保持 0（尚未同步过）。
	// 用 ORDER BY ... LIMIT 1 而不是 MAX(...)：sqlite 下 MAX(时间列) 扫不进 time.Time，
	// 且任务表行数只有「集群数 × 资源类型数」量级，走主键外的排序代价可忽略。
	var latest db.TableClusterSyncTask
	if err := s.DB.Where("full_sync_status = ? AND full_sync_end_time IS NOT NULL", "success").
		Order("full_sync_end_time DESC").Limit(1).Find(&latest).Error; err != nil {
		logx.Debug("刷新集群同步最近成功时间失败", "err", err)
	} else if latest.FullSyncEndTime != nil {
		obs.MarkClusterSyncSuccess(*latest.FullSyncEndTime)
	}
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
	// #112：补会话生命周期闸（StaleLogin 踢出 / JWT 黑名单 / 账号禁用）。
	if code, msg := s.checkStreamSessionGate(claims.Subject, claims.Username, claims.Source, claims.ID); code != 0 {
		http.Error(w, msg, code)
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
	// 容器名（可选）：对应上游 pods/log 的 container 查询参数。
	//
	// 为什么必须透传：Pod 有多个容器时，apiserver 拿到不带 container 的
	// pods/log 请求会直接回 400「a container name must be specified for pod
	// <pod>, choose one of: [...]」⇒ 日志页的容器下拉框形同虚设，多容器
	// Pod 的日志整页只剩一条错误。前端 views/k8s/api/pods/terminal/
	// K8sTerminalLogs.vue 早已把 container 放进 query（容器下拉 @change 触发
	// 重连），此前缺的正是这里的一行透传。
	containerName := r.URL.Query().Get("container")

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
	// query 统一走 url.Values：tailLines / container 都来自浏览器 query，
	// 直接拼串会让调用方控制上游 URL 结构（`tailLines=10&follow=false` 之类
	// 的注入会改写 follow 等固定参数）。
	upQuery := url.Values{}
	upQuery.Set("follow", "true")
	upQuery.Set("tailLines", tailLines)
	if containerName != "" {
		upQuery.Set("container", containerName)
	}
	// 路径段同样转义：namespace / podName 也来自浏览器。
	full := cl.Host + "/api/v1/namespaces/" + url.PathEscape(namespace) +
		"/pods/" + url.PathEscape(podName) + "/log?" + upQuery.Encode()
	// #97：上游请求 ctx 绑定 19095 关停信号（关停 ⇒ 读立刻返回，Shutdown 才能
	// 在预算内完成），客户端断开仍由 r.Context() 取消。
	streamCtx, cancelStream := s.bindStreamShutdown(r.Context())
	defer cancelStream()
	upReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet, full, nil)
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
		msg := "连接[" + clusterID + " - " + cl.Host + "]失败" + err.Error()
		s.auditWriteWsSessionEvent(claims.Subject, claims.Username, claims.Source,
			"pods/log", clusterID, namespace, podName, http.StatusBadGateway,
			logStreamStartTime, msg)
		http.Error(w, msg, http.StatusBadGateway)
		return
	}
	// 原版 K8sLogWebSocket 每个会话结束都落一条审计（成功流式响应同样记录）。
	defer s.auditWriteWsSessionEvent(claims.Subject, claims.Username, claims.Source,
		"pods/log", clusterID, namespace, podName, resp.StatusCode,
		logStreamStartTime, "")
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
	// #109：每次写前设写截止时间（与仓内既有 10s 口径一致：k8s_proxy 的
	// SetWriteTimeout、exec sendText、sse 写超时）。客户端 TCP 窗口打满且不发
	// FIN/RST 时 Write 无限阻塞，会钉死 goroutine、上游 follow 会话与连接三者。
	rc := http.NewResponseController(w)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(logStreamWriteTimeout))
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
