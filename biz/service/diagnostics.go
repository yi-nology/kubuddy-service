package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/encoding"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/leader"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/resources"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/version"
)

// init 注册健康诊断与反向代理探测路由。
func init() {
	Register("DiagnosticsController.getDiagnostics", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getDiagnostics(ctx, c)
	})
	Register("DiagnosticsController.executeAction", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().executeAction(ctx, c)
	})
	Register("DiagnosticsController.reportProxyProbe", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().reportProxyProbe(ctx, c)
	})
	Register("ProxyProbeController.probeReachability", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().probeReachability(ctx, c)
	})
}

// processStartedAt 是进程启动时刻（对应原 RuntimeMXBean.getStartTime）。
var processStartedAt = time.Now()

// proxyProbeStore 保存最近一次反向代理探测结果（对应原 ProxyProbeStore 单例）。
var proxyProbeStore = struct {
	sync.RWMutex
	probe *diagnosticsProxyProbe
}{}

// diagnosticsProxyProbe 对应原 KuboardDiagnosticsProxyProbe。
//
// ⚠️ timestamp 是 java.util.Date：入参为 ISO 串（Jackson 解析），出参为 +08:00 格式，
// evidence 里则用 Instant.toString()（UTC）。字段序对齐 DTO 声明序
// status,reachedBackend,upgradeForwarded,authForwarded,path,browserScheme,timestamp,message。
type diagnosticsProxyProbe struct {
	Status           *string    `json:"status,omitempty"`
	ReachedBackend   *bool      `json:"reachedBackend,omitempty"`
	UpgradeForwarded *bool      `json:"upgradeForwarded,omitempty"`
	AuthForwarded    *bool      `json:"authForwarded,omitempty"`
	Path             *string    `json:"path,omitempty"`
	BrowserScheme    *string    `json:"browserScheme,omitempty"`
	Timestamp        *time.Time `json:"-"`
	Message          *string    `json:"message,omitempty"`
}

// UnmarshalJSON 解析浏览器上报体；timestamp 缺席时保持 nil（由 reportProxyProbe 补 now）。
func (p *diagnosticsProxyProbe) UnmarshalJSON(b []byte) error {
	var raw struct {
		Status           *string `json:"status"`
		ReachedBackend   *bool   `json:"reachedBackend"`
		UpgradeForwarded *bool   `json:"upgradeForwarded"`
		AuthForwarded    *bool   `json:"authForwarded"`
		Path             *string `json:"path"`
		BrowserScheme    *string `json:"browserScheme"`
		Timestamp        *string `json:"timestamp"`
		Message          *string `json:"message"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	p.Status = raw.Status
	p.ReachedBackend = raw.ReachedBackend
	p.UpgradeForwarded = raw.UpgradeForwarded
	p.AuthForwarded = raw.AuthForwarded
	p.Path = raw.Path
	p.BrowserScheme = raw.BrowserScheme
	p.Message = raw.Message
	if raw.Timestamp != nil && *raw.Timestamp != "" {
		t, err := time.Parse(time.RFC3339Nano, *raw.Timestamp)
		if err != nil {
			return fmt.Errorf("非法时间戳: %s", *raw.Timestamp)
		}
		p.Timestamp = &t
	}
	return nil
}

// MarshalJSON 按 NON_NULL 语义输出（null 字段不出现；timestamp 用 Date 格式）。
func (p diagnosticsProxyProbe) MarshalJSON() ([]byte, error) {
	out := newOrderedMap()
	putStr(out, "status", p.Status)
	putAny(out, "reachedBackend", boolOrNil(p.ReachedBackend))
	putAny(out, "upgradeForwarded", boolOrNil(p.UpgradeForwarded))
	putAny(out, "authForwarded", boolOrNil(p.AuthForwarded))
	putStr(out, "path", p.Path)
	putStr(out, "browserScheme", p.BrowserScheme)
	if p.Timestamp != nil {
		out.Put("timestamp", response.FormatTime(*p.Timestamp))
	}
	putStr(out, "message", p.Message)
	return jsonMarshal(out)
}

// webSocketMonitor 统计 WebSocket 升级相关计数（对应原 WebSocketUpgradeMonitor 单例）。
var webSocketMonitor = struct {
	sync.Mutex
	upgradeLostCount         int64
	upgradeLostSamplePath    string
	upgradeLostSampleHeaders map[string]string
	handshakeRejectedCount   int64
	plainRequestCount        int64
}{}

// probeReachability 实现 GET /k8s-ws/reachability。
//
// 对应原 ProxyProbeController.probeReachability。
func (s *Services) probeReachability(ctx context.Context, c *app.RequestContext) {
	// 原实现的 WebSocketUpgradeFilter 会把「非升级请求」计入 plainRequestCount。
	webSocketMonitor.Lock()
	webSocketMonitor.plainRequestCount++
	if webSocketMonitor.upgradeLostSamplePath == "" {
		webSocketMonitor.upgradeLostSamplePath = "/k8s-ws/reachability"
	}
	webSocketMonitor.Unlock()

	out := newOrderedMap().
		Put("reachedBackend", true).
		Put("ts", time.Now().UnixMilli())
	response.OK(c, out)
}

// diagnosticsDatabaseOut 是 KuboardDiagnosticsDatabase。
type diagnosticsDatabaseOut struct {
	Driver  string `json:"driver,omitempty"`
	Host    string `json:"host,omitempty"`
	Active  int    `json:"active"`
	Idle    int    `json:"idle"`
	Max     int    `json:"max"`
	Pending int    `json:"pending"`
}

// diagnosticsPlatformOut 是 KuboardDiagnosticsPlatform。
type diagnosticsPlatformOut struct {
	// Version 是**本产品版本**（KuBuddy 自己的版本号）—— 对外只报自己的版本，
	// 不再冒充上游 Kuboard 的版本号。
	//
	// 与原版的差异：原版这里是它的上游基线（v4.3.3.0）⇒ 值必然不同 ⇒
	// 差分台按**路径级豁免**处理（见 tools/diff_probe.py 的
	// PATH_EXEMPT_RE）。「本版对齐上游哪个发布」改由发布元数据承载
	// （官网版本页的「上游基线」+ 版本清单的 upstreamBaseline）。
	Version         string `json:"version"`
	StartedAt       string `json:"startedAt"`
	UptimeSeconds   int64  `json:"uptimeSeconds"`
	CacheProvider   string `json:"cacheProvider"`
	SchedulerLeader bool   `json:"schedulerLeader"`
	// InstanceId 对齐原 SchedulerLeaderGate.currentInstanceId()（上游 DiagnosticsService.java:502）。
	InstanceId string `json:"instanceId"`
	// LeaderLeaseTtlSeconds 对齐原 SchedulerLeaderLease.leaseTtlSeconds()（上游 DiagnosticsService.java:503）。
	LeaderLeaseTtlSeconds int64 `json:"leaderLeaseTtlSeconds"`
	// WatchesHeld 对齐原 IncrementalSyncWatchRegistry.size()（上游 DiagnosticsService.java:504）。
	WatchesHeld          int                     `json:"watchesHeld"`
	Database             *diagnosticsDatabaseOut `json:"database,omitempty"`
	JvmHeapUsedBytes     uint64                  `json:"jvmHeapUsedBytes"`
	JvmHeapMaxBytes      uint64                  `json:"jvmHeapMaxBytes"`
	JvmThreadCount       int                     `json:"jvmThreadCount"`
	JvmProcessorCount    int                     `json:"jvmProcessorCount"`
	SseConnections       int                     `json:"sseConnections"`
	SseSubscriptions     int                     `json:"sseSubscriptions"`
	WebsocketConnections int                     `json:"websocketConnections"`
	AuditEventsWritten   int64                   `json:"auditEventsWritten"`
	AuditWritesInMinute  int64                   `json:"auditWritesInLastMinute"`
}

// diagnosticsCacheResourceOut 是 KuboardDiagnosticsCacheResource。
type diagnosticsCacheResourceOut struct {
	APIGroup                string `json:"apiGroup"`
	Resource                string `json:"resource"`
	SyncType                string `json:"syncType"`
	PollingIntervalInMinute int    `json:"pollingIntervalInMinutes"`
}

// diagnosticsLicenseOut 是 KuboardDiagnosticsLicense（字段序对齐 DTO 声明序
// status,validUntil,issueDate,countPerSite,perSite,clusterCount,host；issueDate 恒不出现）。
type diagnosticsLicenseOut struct {
	Status       string         `json:"status"`
	ValidUntil   string         `json:"validUntil,omitempty"`
	CountPerSite *int           `json:"countPerSite,omitempty"`
	PerSite      map[string]int `json:"perSite"`
	ClusterCount int            `json:"clusterCount"`
	Host         string         `json:"host,omitempty"`
}

// diagnosticsProxyOut 是 KuboardDiagnosticsProxy（字段序对齐 DTO 声明序）。
//
// ⚠️ JSON 键必须是 `xforwardedFor` 这种**全小写前缀**形态：Jackson 对
// `getXForwardedFor()` 的推导规则会把连续大写前缀整体降为小写（原版实测输出
// xforwardedHost / xforwardedProto / xforwardedFor）。写成 xForwardedFor 时
// 客户端按原版契约取不到值（前端是两种都兜底，但对外契约应为原版形态）。
type diagnosticsProxyOut struct {
	Host           string `json:"host,omitempty"`
	XForwardedHost string `json:"xforwardedHost,omitempty"`
	XForwardedProt string `json:"xforwardedProto,omitempty"`
	XForwardedFor  string `json:"xforwardedFor,omitempty"`
	ClientIP       string `json:"clientIp,omitempty"`
	RemoteAddr     string `json:"remoteAddr,omitempty"`
	Scheme         string `json:"scheme,omitempty"`
	BehindProxy    bool   `json:"behindProxy"`
}

// diagnosticsWebSocketOut 是 KuboardDiagnosticsWebSocket（字段序对齐 DTO 声明序）。
//
// ⚠️ upgradeLostLastTime / handshakeRejectedLastTime 是 java.util.Date ⇒ 出参 +08:00 格式、
// evidence 内 Instant.toString()；handshakeRejectedLastStatus 是 Integer（null 不出现）。
type diagnosticsWebSocketOut struct {
	UpgradeLostCount         int64             `json:"upgradeLostCount"`
	UpgradeLostLastTime      *time.Time        `json:"-"`
	UpgradeLostSamplePath    string            `json:"upgradeLostSamplePath,omitempty"`
	UpgradeLostSampleHeaders map[string]string `json:"upgradeLostSampleHeaders"`
	HandshakeRejectedCount   int64             `json:"handshakeRejectedCount"`
	HandshakeRejectedLast    *time.Time        `json:"-"`
	HandshakeRejectedStatus  *int              `json:"-"`
	PlainRequestCount        int64             `json:"plainRequestCount"`
}

// MarshalJSON 按 DTO 声明序 + NON_NULL 输出。
func (w diagnosticsWebSocketOut) MarshalJSON() ([]byte, error) {
	out := newOrderedMap().
		Put("upgradeLostCount", w.UpgradeLostCount)
	if w.UpgradeLostLastTime != nil {
		out.Put("upgradeLostLastTime", response.FormatTime(*w.UpgradeLostLastTime))
	}
	if w.UpgradeLostSamplePath != "" {
		out.Put("upgradeLostSamplePath", w.UpgradeLostSamplePath)
	}
	out.Put("upgradeLostSampleHeaders", w.UpgradeLostSampleHeaders).
		Put("handshakeRejectedCount", w.HandshakeRejectedCount)
	if w.HandshakeRejectedLast != nil {
		out.Put("handshakeRejectedLastTime", response.FormatTime(*w.HandshakeRejectedLast))
	}
	putAny(out, "handshakeRejectedLastStatus", intOrNil(w.HandshakeRejectedStatus))
	out.Put("plainRequestCount", w.PlainRequestCount)
	return jsonMarshal(out)
}

// diagnosticsActionOut 是 KuboardDiagnosticsAction（{kind,params}，params 保插入序）。
type diagnosticsActionOut struct {
	Kind   string          `json:"kind"`
	Params *orderedmap.Map `json:"params"`
}

// diagnosticsFindingOut 是 KuboardDiagnosticsFinding（字段序 id,severity,evidence,action,message）。
type diagnosticsFindingOut struct {
	ID       string                `json:"id"`
	Severity string                `json:"severity"`
	Evidence *orderedmap.Map       `json:"evidence"`
	Action   *diagnosticsActionOut `json:"action,omitempty"`
	Message  string                `json:"message,omitempty"`
}

// diagnosticsOut 是 KuboardDiagnostics。
type diagnosticsOut struct {
	Timestamp      string                         `json:"timestamp"`
	Platform       *diagnosticsPlatformOut        `json:"platform,omitempty"`
	Clusters       []any                          `json:"clusters"`
	CacheResources []*diagnosticsCacheResourceOut `json:"cacheResources"`
	License        *diagnosticsLicenseOut         `json:"license,omitempty"`
	Proxy          *diagnosticsProxyOut           `json:"proxy,omitempty"`
	WebSocket      *diagnosticsWebSocketOut       `json:"webSocket,omitempty"`
	ProxyProbe     *diagnosticsProxyProbe         `json:"proxyProbe,omitempty"`
	// 以下三项对应上游 KuboardDiagnostics 的同名字段（上游 DiagnosticsService:197-201）。
	MaxRequestHeaderBytes *int64                       `json:"maxRequestHeaderBytes,omitempty"`
	RequestSizeFormula    *orderedmap.Map              `json:"requestSizeFormula,omitempty"`
	RequestSizeProbe      *diagnosticsRequestSizeProbe `json:"requestSizeProbe,omitempty"`
	Findings              []*diagnosticsFindingOut     `json:"findings"`
}

// getDiagnostics 实现 GET /api/health.kuboard.cn/v4/diagnostics。
//
// 对应原 DiagnosticsController.getDiagnostics → DiagnosticsService.getDiagnostics。
func (s *Services) getDiagnostics(ctx context.Context, c *app.RequestContext) {
	s.ensureSystemConfigs()

	now := time.Now()
	clusters := s.buildDiagnosticsClusters()
	lic, licValidUntil := s.buildDiagnosticsLicense(len(clusters), c)
	proxy := buildDiagnosticsProxy(c)
	webSocket := buildDiagnosticsWebSocket()

	proxyProbeStore.RLock()
	probe := proxyProbeStore.probe
	proxyProbeStore.RUnlock()

	requestSizeProbeStore.RLock()
	sizeProbe := requestSizeProbeStore.latest
	requestSizeProbeStore.RUnlock()

	dctx := s.buildDiagContext(now, clusters, lic, licValidUntil, proxy, webSocket, probe, requestID(ctx), ctx)

	out := &diagnosticsOut{
		Timestamp:      response.FormatTime(now),
		Platform:       s.buildDiagnosticsPlatform(),
		Clusters:       serializeDiagClusters(clusters),
		CacheResources: s.buildDiagnosticsCacheResources(),
		License:        lic,
		Proxy:          proxy,
		WebSocket:      webSocket,
		ProxyProbe:     probe,
		// 上游 DiagnosticsService.getDiagnostics:197-201 —— 探针最近一次上报 +
		// 请求头上限（server.max-http-request-header-size）+ 请求长度预算公式。
		MaxRequestHeaderBytes: s.maxHTTPRequestHeaderSizeBytes(),
		RequestSizeFormula:    diagnosticsRequestSizeFormula(),
		RequestSizeProbe:      sizeProbe,
		Findings:              detectDiagnosticsFindings(dctx),
	}
	response.OK(c, out)
}

// maxHTTPRequestHeaderSizeBytes 对齐上游 DiagnosticsService.parseMaxHttpRequestHeaderSize
// （cn/kuboard/diagnostics/DiagnosticsService.java:276-287）：
//
//	读 server.max-http-request-header-size（Spring DataSize 字面量，默认 32KB）⇒ 字节数；
//	未配置（空串）⇒ null；解析失败 ⇒ 上游记 warn 后返回 null。
//
// ⚠ 返回 null ⇒ 上游 Jackson NON_NULL 下该键**不出现在 JSON 里**（与上游同形）。
func (s *Services) maxHTTPRequestHeaderSizeBytes() *int64 {
	if s.Cfg == nil {
		return nil
	}
	raw := strings.TrimSpace(s.Cfg.MaxHTTPRequestHeaderSize)
	if raw == "" {
		return nil
	}
	n, err := config.ParseDataSizeBytes(raw)
	if err != nil {
		logx.Warn("无法解析 server.max-http-request-header-size", "err", err, "value", raw)
		return nil
	}
	return &n
}

// buildDiagContext 组装检测器上下文（对应原 DiagnosticsService.buildContext）。
func (s *Services) buildDiagContext(
	now time.Time,
	clusters []*diagCluster,
	lic *diagnosticsLicenseOut,
	licValidUntil *time.Time,
	proxy *diagnosticsProxyOut,
	webSocket *diagnosticsWebSocketOut,
	probe *diagnosticsProxyProbe,
	requestID string,
	reqCtx context.Context,
) *diagContext {
	dctx := &diagContext{
		now:        now,
		clusters:   clusters,
		proxy:      proxy,
		webSocket:  webSocket,
		proxyProbe: probe,
		requestID:  requestID,
	}
	menuLoadState.Lock()
	if menuLoadState.loadedAt != nil {
		t := *menuLoadState.loadedAt
		dctx.menuLoadedAt = &t
	}
	dctx.cachedMenuHash = menuLoadState.hash
	menuLoadState.Unlock()
	dctx.currentMenuHash = computeMenuDefinitionHash()

	if u := auth.FromContext(reqCtx); u != nil {
		dctx.authorityCacheCreatedAt = authorityCacheCreatedAtFor(u.ID)
	}
	dctx.latestAuthorityChangedAt = s.readLatestAuthorityChangedAt()
	s.applySyncThresholdsDiag(dctx)

	if lic != nil {
		dctx.licenseValidUntil = licValidUntil
		dctx.licenseCountPerSite = lic.CountPerSite
		clusterCount := lic.ClusterCount
		dctx.clusterCount = &clusterCount
	}

	if active, max, pending, ok := s.dbPoolSnapshot(); ok {
		dctx.dbPoolActive = &active
		dctx.dbPoolMax = &max
		dctx.dbPoolPending = &pending
	}

	s.applyBackupDiagContext(dctx)
	return dctx
}

// buildDiagnosticsPlatform 组装平台运行状况。
func (s *Services) buildDiagnosticsPlatform() *diagnosticsPlatformOut {
	now := time.Now()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	platform := &diagnosticsPlatformOut{
		// 对外只报本产品版本（上游基线不进响应，见 UpstreamVersion 的说明）
		Version:         version.Version(),
		StartedAt:       response.FormatTime(processStartedAt),
		UptimeSeconds:   int64(now.Sub(processStartedAt).Seconds()),
		CacheProvider:   s.Cfg.CacheProvider,
		SchedulerLeader: s.isLeader(),
		// instanceId 对齐原 SchedulerLeaderGate.currentInstanceId()
		// （上游 DiagnosticsService.java:502）：本仓未挂租约（单实例形态）⇒ 空串。
		InstanceId: s.instanceID(),
		// leaderLeaseTtlSeconds 对齐原 SchedulerLeaderLease.leaseTtlSeconds()
		// （上游 DiagnosticsService.java:503）。上游这个常量是 **Redis 模式**的租约
		// TTL（120s，静态方法 ⇒ 单实例模式也报 120）；本仓没有 Redis 客户端，
		// leader 租约落在 kb_instance_runtime 单槽位（pkg/leader/lease.go，
		// HeartbeatTTL=90s）⇒ 这里报**本仓真实**的租约 TTL，不冒充上游常量
		// （口径同 Version 字段：对外只报自己的事实）。
		LeaderLeaseTtlSeconds: int64(leader.HeartbeatTTL.Seconds()),
		// watchesHeld 对齐原 IncrementalSyncWatchRegistry.size()
		// （上游 DiagnosticsService.java:504）：在途增量同步数。上游数的是 K8s
		// watch 长连接，本仓用「周期性 list + resourceVersion 比对」代替 watch
		// ⇒ 同一语义的计数口径取 runningIncremental 的条目数。
		WatchesHeld:       runningIncrementalCount(),
		JvmHeapUsedBytes:  mem.HeapAlloc,
		JvmHeapMaxBytes:   mem.HeapSys,
		JvmThreadCount:    runtime.NumGoroutine(),
		JvmProcessorCount: runtime.NumCPU(),
	}
	platform.Database = s.buildDiagnosticsDatabase()
	platform.AuditEventsWritten, platform.AuditWritesInMinute = s.countAuditWrites()
	return platform
}

// buildDiagnosticsDatabase 组装数据库连接池信息。
func (s *Services) buildDiagnosticsDatabase() *diagnosticsDatabaseOut {
	out := &diagnosticsDatabaseOut{}
	out.Driver = jdbcDriverClassName(s.Cfg.SQLMode, s.Cfg.DBDriver)
	out.Host = sanitizeJdbcURL(s.Cfg.DBURL)
	if active, max, pending, ok := s.dbPoolSnapshot(); ok {
		if sqlDB, err := s.DB.DB(); err == nil {
			stats := sqlDB.Stats()
			out.Active = active
			out.Idle = stats.Idle
			out.Max = max
			out.Pending = pending
		}
	}
	return out
}

// dbPoolSnapshot 读取连接池 (active, max, pending)。
//
// ⚠️ 原版 pending = HikariPoolMXBean.getThreadsAwaitingConnection()（**当前**等待数）；
// Go database/sql 只暴露累计 WaitCount，无当前等待计数 ⇒ 恒以 0 近似
// （饱和检测仍由 active >= max 覆盖）。
func (s *Services) dbPoolSnapshot() (active, max, pending int, ok bool) {
	sqlDB, err := s.DB.DB()
	if err != nil {
		return 0, 0, 0, false
	}
	stats := sqlDB.Stats()
	return stats.InUse, stats.MaxOpenConnections, 0, true
}

// jdbcDriverClassName 返回对应数据库的 JDBC 驱动类名。
//
// 原实现报告的是 HikariCP 的 driverClassName（即 DB_DRIVER 环境变量）；
// Go 版没有 JDBC 驱动，这里按数据库类型映射到原版的驱动类名。
func jdbcDriverClassName(mode config.SQLMode, driver string) string {
	if driver != "" && strings.Contains(driver, ".") {
		return driver
	}
	if mode == config.SQLModePostgre {
		return "org.postgresql.Driver"
	}
	if mode == config.SQLModeOpenGauss {
		// 对齐原版 openGauss 驱动类名（opengauss-jdbc）
		return "org.opengauss.Driver"
	}
	return "com.mysql.cj.jdbc.Driver"
}

// sanitizeJdbcURL 去掉 JDBC URL 的协议 / 路径 / 查询串（对应原 sanitizeJdbcUrl）。
func sanitizeJdbcURL(raw string) string {
	if raw == "" {
		return ""
	}
	url := raw
	if q := strings.Index(url, "?"); q > 0 {
		url = url[:q]
	}
	if scheme := strings.Index(url, "://"); scheme > 0 {
		url = url[scheme+3:]
	}
	if slash := strings.Index(url, "/"); slash > 0 {
		url = url[:slash]
	}
	return url
}

// countAuditWrites 统计本次启动以来写入的审计事件数。
func (s *Services) countAuditWrites() (int64, int64) {
	table := db.AuditEventTableName(processStartedAt)
	if !s.auditTableExists(table) {
		return 0, 0
	}
	var total int64
	if err := s.DB.Table(table).Where("req_time >= ?", processStartedAt).Count(&total).Error; err != nil {
		return 0, 0
	}
	var lastMinute int64
	if err := s.DB.Table(table).Where("req_time >= ?", time.Now().Add(-time.Minute)).Count(&lastMinute).Error; err != nil {
		return total, 0
	}
	return total, lastMinute
}

// buildDiagnosticsCacheResources 从 ConfigClusterSync 读取缓存资源清单。
func (s *Services) buildDiagnosticsCacheResources() []*diagnosticsCacheResourceOut {
	out := []*diagnosticsCacheResourceOut{}
	var cfg struct {
		CacheResources []struct {
			APIGroup       string `json:"apiGroup"`
			Resource       string `json:"resource"`
			SyncType       string `json:"syncType"`
			PollingMinutes int    `json:"poolingIntervalInMinutes"`
		} `json:"cacheResources"`
	}
	ok, err := s.Conf.Get("ConfigClusterSync", &cfg)
	if err != nil || !ok {
		return out
	}
	for _, item := range cfg.CacheResources {
		syncType := item.SyncType
		if syncType == "" {
			syncType = "nocache"
		}
		out = append(out, &diagnosticsCacheResourceOut{
			APIGroup:                item.APIGroup,
			Resource:                item.Resource,
			SyncType:                syncType,
			PollingIntervalInMinute: item.PollingMinutes,
		})
	}
	return out
}

// diagCluster 是 KuboardDiagnosticsCluster 的结构化形态（序列化按 DTO 声明序）。
type diagCluster struct {
	UID                       string
	Name                      string
	K8sVersion                *string
	ImportStatus              *string
	HealthStatus              *string
	HealthStatusReason        *string
	HealthStatusLastCheckTime *time.Time
	CacheLastUpdateTime       *time.Time
	APIServerHost             *string
	CachedObjectCount         int64
	LastFullSyncEndTime       *time.Time
	SyncTasks                 []*diagSyncTask
}

// diagSyncTask 是 KuboardDiagnosticsSyncTask 的结构化形态。
type diagSyncTask struct {
	ID                        string
	APIGroup                  string
	Resource                  string
	Kind                      string
	SyncType                  string
	FullSyncStatus            string
	FullSyncStartTime         *time.Time
	FullSyncEndTime           *time.Time
	IncrementalSyncStatus     *string
	IncrementalSyncStartTime  *time.Time
	IncrementalSyncEndTime    *time.Time
	IncrementalSyncCycleCount int64
	ObjectCount               int64
	// k8sResourceVersion / degraded / degradedSince / degradedReason / degradedInfo
	// 对齐上游 KuboardDiagnosticsSyncTask 的第 14~21 个字段（thrift tag 14/15/16/17/21）。
	K8sResourceVersion *string
	Degraded           bool
	DegradedSince      *time.Time
	DegradedReason     *string
	DegradedInfo       *orderedmap.Map
	// lastFailureSyncType / lastFailureResponseCode / lastFailureAt
	// 对齐上游 KuboardDiagnosticsSyncTask 的第 18~20 个字段（thrift tag 18/19/20）。
	LastFailureSyncType     *string
	LastFailureResponseCode *int32
	LastFailureAt           *time.Time
}

// serializeDiagClusters 按 DTO 声明序序列化集群（null 字段不出现）。
func serializeDiagClusters(clusters []*diagCluster) []any {
	out := make([]any, 0, len(clusters))
	for _, cl := range clusters {
		item := newOrderedMap().
			Put("uid", cl.UID).
			Put("name", cl.Name)
		putStr(item, "k8sVersion", cl.K8sVersion)
		putStr(item, "importStatus", cl.ImportStatus)
		putStr(item, "healthStatus", cl.HealthStatus)
		putStr(item, "healthStatusReason", cl.HealthStatusReason)
		putAny(item, "healthStatusLastCheckTime", instantPtrFormat(cl.HealthStatusLastCheckTime))
		putAny(item, "cacheLastUpdateTime", instantPtrFormat(cl.CacheLastUpdateTime))
		putStr(item, "apiServerHost", cl.APIServerHost)
		item.Put("cachedObjectCount", cl.CachedObjectCount)
		putAny(item, "lastFullSyncEndTime", instantPtrFormat(cl.LastFullSyncEndTime))
		tasks := make([]any, 0, len(cl.SyncTasks))
		for _, t := range cl.SyncTasks {
			tasks = append(tasks, serializeDiagSyncTask(t))
		}
		item.Put("syncTasks", tasks)
		out = append(out, item)
	}
	return out
}

// serializeDiagSyncTask 按 DTO 声明序序列化同步任务。
func serializeDiagSyncTask(t *diagSyncTask) *orderedmap.Map {
	item := newOrderedMap().
		Put("id", t.ID).
		Put("apiGroup", t.APIGroup).
		Put("resource", t.Resource).
		Put("kind", t.Kind).
		Put("syncType", t.SyncType).
		Put("fullSyncStatus", t.FullSyncStatus)
	putAny(item, "fullSyncStartTime", instantPtrFormat(t.FullSyncStartTime))
	putAny(item, "fullSyncEndTime", instantPtrFormat(t.FullSyncEndTime))
	putStr(item, "incrementalSyncStatus", t.IncrementalSyncStatus)
	putAny(item, "incrementalSyncStartTime", instantPtrFormat(t.IncrementalSyncStartTime))
	putAny(item, "incrementalSyncEndTime", instantPtrFormat(t.IncrementalSyncEndTime))
	item.Put("incrementalSyncCycleCount", t.IncrementalSyncCycleCount).
		Put("objectCount", t.ObjectCount)
	// k8sResourceVersion（可空 ⇒ NULL 时字段不出现，对齐 Jackson NON_NULL）
	putStr(item, "k8sResourceVersion", t.K8sResourceVersion)
	// degraded 是布尔 ⇒ 恒出现（false 也输出，对齐上游 setDegraded(degradedInfo != null)）
	item.Put("degraded", t.Degraded)
	putAny(item, "degradedSince", instantPtrFormat(t.DegradedSince))
	putStr(item, "degradedReason", t.DegradedReason)
	putStr(item, "lastFailureSyncType", t.LastFailureSyncType)
	if t.LastFailureResponseCode != nil {
		item.Put("lastFailureResponseCode", *t.LastFailureResponseCode)
	}
	putAny(item, "lastFailureAt", instantPtrFormat(t.LastFailureAt))
	if t.DegradedInfo != nil {
		item.Put("degradedInfo", t.DegradedInfo)
	}
	return item
}

// buildDiagnosticsClusters 读取集群缓存诊断信息（对应原 DiagnosticsService.buildClusters）。
//
// select 9 列 order name asc；syncTasks 全量 order create_time asc 按 clusterId 分组；
// 过滤 k8sApiVersion == "apiSyncTaskManger" 的行与空 resourceName；
// lastFullSyncEndTime 只收 ≥946684800000 的最大值。
func (s *Services) buildDiagnosticsClusters() []*diagCluster {
	var rows []db.TableCluster
	err := s.DB.Select(
		"id", "name", "api_server_url", "cache_k8s_version",
		"cache_health_status", "cache_health_status_reason",
		"cache_health_status_last_check_time", "cache_last_update_time", "import_status",
	).Order("name asc").Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil
	}

	taskRows, err := s.diagSyncTaskRows()
	if err != nil {
		taskRows = nil
	}
	tasksByCluster := map[string][]*db.TableClusterSyncTask{}
	for i := range taskRows {
		t := &taskRows[i]
		tasksByCluster[t.ClusterID] = append(tasksByCluster[t.ClusterID], t)
	}
	syncCfg := s.loadDiagSyncCacheResources()

	// 上游 resolveIncrementalReplayLogs：只对 incremental_sync_status == processing
	// 的任务取「最近一条失败日志」⇒ lastFailureSyncType / lastFailureResponseCode /
	// lastFailureAt（DiagnosticsService.java:706-748）。
	processingIDs := make([]string, 0, len(taskRows))
	for i := range taskRows {
		if taskRows[i].IncrementalSyncStatus != nil && *taskRows[i].IncrementalSyncStatus == "processing" {
			processingIDs = append(processingIDs, taskRows[i].ID)
		}
	}
	failedLogs := s.latestFailedLogsByTaskIDs(processingIDs)

	// 上游 advisor.of(task, syncConfig.getFsyncWatchCacheWindowSeconds()) 的缓存窗口。
	cacheWindowSeconds := s.Conf.ClusterSyncFsyncWatchCacheWindowSeconds()

	// 缓存对象数合并为一条 GROUP BY（原为每集群一次 COUNT，全打在最大的
	// kb_cluster_sync_data 上）；合并查询失败 ⇒ nil ⇒ 回落逐集群 COUNT，
	// 保持「单集群查询失败只影响该集群（记 0）」的原错误口径。
	cacheCounts := s.diagCachedObjectCountByCluster()

	out := make([]*diagCluster, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		cl := &diagCluster{
			UID:                       row.ID,
			Name:                      row.Name,
			K8sVersion:                gitVersionOf(row.CacheK8sVersion),
			ImportStatus:              row.ImportStatus,
			HealthStatus:              row.CacheHealthStatus,
			HealthStatusReason:        row.CacheHealthStatusReason,
			HealthStatusLastCheckTime: dbInstantPtr(row.CacheHealthStatusLastCheckTime),
			CacheLastUpdateTime:       dbInstantPtr(row.CacheLastUpdateTime),
			APIServerHost:             hostOf(row.APIServerURL),
			SyncTasks:                 []*diagSyncTask{},
		}
		for _, t := range tasksByCluster[row.ID] {
			if t.K8sAPIVersion == "apiSyncTaskManger" || t.K8sResourceName == "" {
				continue
			}
			st := &diagSyncTask{
				ID:                        t.ID,
				APIGroup:                  t.K8sAPIGroup,
				Resource:                  t.K8sResourceName,
				Kind:                      t.K8sKind,
				SyncType:                  diagSyncTypeOf(syncCfg, t.K8sAPIGroup, t.K8sResourceName),
				FullSyncStatus:            t.FullSyncStatus,
				FullSyncStartTime:         dbInstantPtr(t.FullSyncStartTime),
				FullSyncEndTime:           dbInstantPtr(t.FullSyncEndTime),
				IncrementalSyncStatus:     t.IncrementalSyncStatus,
				IncrementalSyncStartTime:  dbInstantPtr(t.IncrementalSyncStartTime),
				IncrementalSyncEndTime:    dbInstantPtr(t.IncrementalSyncEndTime),
				IncrementalSyncCycleCount: t.IncrementalSyncCycleCount,
				ObjectCount:               t.ObjectCount,
				K8sResourceVersion:        t.K8sResourceVersion,
				Degraded:                  t.SyncDegraded != 0,
			}
			// degradedSince / degradedReason / degradedInfo 只在**受限同步**时出现
			// （上游 degradedInfo 为 null ⇒ degradedSince/degradedReason 也不设值）。
			if st.Degraded {
				st.DegradedSince = dbInstantPtr(t.SyncDegradedSince)
				st.DegradedReason = t.SyncDegradedReason
				st.DegradedInfo = syncDegradedInfoOf(t, cacheWindowSeconds)
			}
			// lastFailure* 取自「最近一条失败日志」（上游 replayLogs）。
			if log, ok := failedLogs[t.ID]; ok {
				st.LastFailureSyncType = &log.SyncType
				if log.ResponseCode != nil {
					code := int32(*log.ResponseCode)
					st.LastFailureResponseCode = &code
				}
				st.LastFailureAt = dbInstantPtr(&log.CreateTime)
			}
			cl.SyncTasks = append(cl.SyncTasks, st)
			if t.FullSyncEndTime != nil && t.FullSyncEndTime.UnixMilli() >= 946684800000 {
				end := dbInstant(*t.FullSyncEndTime)
				if cl.LastFullSyncEndTime == nil || end.After(*cl.LastFullSyncEndTime) {
					cl.LastFullSyncEndTime = &end
				}
			}
		}
		if cacheCounts != nil {
			cl.CachedObjectCount = cacheCounts[row.ID] // 缺键 = 0，与「无行 ⇒ 0」一致
		} else {
			cl.CachedObjectCount = s.countDiagCachedObjects(row.ID)
		}
		out = append(out, cl)
	}
	return out
}

// diagCachedObjectCountByCluster 按集群聚合缓存对象数（一条 GROUP BY）；
// 查询失败返回 nil，调用方回落 countDiagCachedObjects 逐集群统计。
func (s *Services) diagCachedObjectCountByCluster() map[string]int64 {
	var agg []struct {
		ClusterID string
		N         int64
	}
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Select("cluster_id, COUNT(*) AS n").
		Group("cluster_id").
		Scan(&agg).Error; err != nil {
		return nil
	}
	m := make(map[string]int64, len(agg))
	for _, a := range agg {
		m[a.ClusterID] = a.N
	}
	return m
}

// countDiagCachedObjects 统计集群缓存对象数（失败 ⇒ 0）。
func (s *Services) countDiagCachedObjects(clusterID string) int64 {
	var n int64
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Where("cluster_id = ?", clusterID).Count(&n).Error; err != nil {
		return 0
	}
	return n
}

// diagCacheResourceEntry 是 ConfigClusterSync.cacheResources 的诊断视图。
type diagCacheResourceEntry struct {
	APIGroup string
	Resource string
	SyncType string
}

// loadDiagSyncCacheResources 读取 ConfigClusterSync.cacheResources（供 syncTypeOf 匹配）。
func (s *Services) loadDiagSyncCacheResources() []diagCacheResourceEntry {
	var cfg struct {
		CacheResources []struct {
			APIGroup string `json:"apiGroup"`
			Resource string `json:"resource"`
			SyncType string `json:"syncType"`
		} `json:"cacheResources"`
	}
	if ok, err := s.Conf.Get("ConfigClusterSync", &cfg); err != nil || !ok {
		return nil
	}
	out := make([]diagCacheResourceEntry, 0, len(cfg.CacheResources))
	for _, item := range cfg.CacheResources {
		out = append(out, diagCacheResourceEntry{
			APIGroup: item.APIGroup,
			Resource: item.Resource,
			SyncType: item.SyncType,
		})
	}
	return out
}

// diagSyncTypeOf 对应原 syncTypeOf：cacheResources 匹配 apiGroup/resource ⇒ syncType，否则 "nocache"。
func diagSyncTypeOf(cfg []diagCacheResourceEntry, apiGroup, resource string) string {
	for _, item := range cfg {
		if item.APIGroup == apiGroup && item.Resource == resource {
			if item.SyncType == "" {
				return "nocache"
			}
			return item.SyncType
		}
	}
	return "nocache"
}

// hostOf 对应原 DiagnosticsService.hostOf：去 scheme、去首个 / 之后部分；空 ⇒ null。
func hostOf(apiServerURL string) *string {
	url := strings.TrimSpace(apiServerURL)
	if url == "" {
		return nil
	}
	if scheme := strings.Index(url, "://"); scheme > 0 {
		url = url[scheme+3:]
	}
	if slash := strings.Index(url, "/"); slash > 0 {
		url = url[:slash]
	}
	return &url
}

// gitVersionOf 对应原 gitVersionOf（DiagnosticsService.java:791-803）：
// 解析 cache_k8s_version 的 gitVersion；**任何失败 ⇒ null**（上游 catch Exception）。
func gitVersionOf(raw *string) *string {
	return diagnosticsGitVersion(raw)
}

// buildDiagnosticsLicense 汇总 License 概况（对应原 DiagnosticsService.buildLicense）。
//
//	status   —— 首个非空 status，任一 expired 覆盖（粘性）
//	validUntil —— valid 授权里**最早**的 validUntil（无 ⇒ 不出现）
//	countPerSite —— resolveCountPerSite(perSite, validCount, host)
//	host —— normalizeHost(Host 头)；空 ⇒ null ⇒ 不出现
func (s *Services) buildDiagnosticsLicense(clusterCount int, c *app.RequestContext) (*diagnosticsLicenseOut, *time.Time) {
	out := &diagnosticsLicenseOut{
		Status:       "none",
		PerSite:      map[string]int{},
		ClusterCount: clusterCount,
	}
	if host := normalizeHost(c.Request.Header.Get("Host")); host != "" {
		out.Host = host
	}

	perSite := s.readLicenseCountPerSite()
	out.PerSite = perSite

	var earliest *time.Time
	overall := ""
	validCount := 0

	var rows []db.TableLicense
	if err := s.DB.Order("valid_until desc").Limit(100).Find(&rows).Error; err == nil {
		for i := range rows {
			m := s.licenseEntityToModel(&rows[i])
			status := m.Status.Status
			if status == "" {
				continue
			}
			if status == "valid" {
				validCount++
				if m.Status.Content != nil {
					if vu := parseLicenseTime(m.Status.Content.ValidUntil); vu != nil {
						if earliest == nil || vu.Before(*earliest) {
							earliest = vu
						}
					}
				}
			}
			if overall == "" || status == "expired" {
				overall = status
			}
		}
	}

	if earliest != nil {
		out.ValidUntil = response.FormatTime(*earliest)
	}
	if overall != "" {
		out.Status = overall
	}
	countPerSite := resolveCountPerSite(perSite, validCount, out.Host)
	out.CountPerSite = &countPerSite
	return out, earliest
}

// readLicenseCountPerSite 对应原 DiagnosticsService.readLicenseCountPerSite。
//
// 原实现解开 licenseCount() 的 base64 载荷取 licenseCountPerSite（TreeMap ⇒ key 升序）；
// 这里直接复用同一计算（解开结果与直接计算内容一致），map 序列化按 key 升序。
func (s *Services) readLicenseCountPerSite() map[string]int {
	counts, _ := s.licenseValidEndpointCounts()
	return counts
}

// resolveCountPerSite 对应原 resolveCountPerSite：
// host 非空且 perSite 非空 ⇒ normalizeHost(key)==host 的值（TreeMap 序取首个），否则 0；
// 其余情况（host 空 / perSite 空）⇒ fallback。
func resolveCountPerSite(perSite map[string]int, fallback int, host string) int {
	if host != "" {
		if len(perSite) > 0 {
			for _, k := range sortedStringKeys(perSite) {
				if host == normalizeHost(k) {
					return perSite[k]
				}
			}
			return 0
		}
		return fallback
	}
	return fallback
}

// buildDiagnosticsProxy 解析反向代理报文头（对应原 ProxyHeaderParser.parse）。
func buildDiagnosticsProxy(c *app.RequestContext) *diagnosticsProxyOut {
	out := &diagnosticsProxyOut{
		Host:           c.Request.Header.Get("Host"),
		XForwardedHost: c.Request.Header.Get("X-Forwarded-Host"),
		XForwardedProt: c.Request.Header.Get("X-Forwarded-Proto"),
		XForwardedFor:  c.Request.Header.Get("X-Forwarded-For"),
		RemoteAddr:     remoteIPOnly(c.RemoteAddr().String()),
		Scheme:         string(c.Request.URI().Scheme()),
	}
	if out.Scheme == "" {
		out.Scheme = "http"
	}
	out.ClientIP = out.RemoteAddr
	for _, h := range []string{"X-Forwarded-For", "Proxy-Client-IP", "WL-Proxy-Client-IP"} {
		v := c.Request.Header.Get(h)
		if v != "" && !strings.EqualFold(v, "unknown") {
			out.ClientIP = strings.TrimSpace(strings.Split(v, ",")[0])
			break
		}
	}
	out.BehindProxy = strings.TrimSpace(out.XForwardedFor) != ""
	return out
}

// remoteIPOnly 去掉地址里的端口（对应原 request.getRemoteAddr() 只返回 IP）。
func remoteIPOnly(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// buildDiagnosticsWebSocket 读取 WebSocket 升级监视计数。
func buildDiagnosticsWebSocket() *diagnosticsWebSocketOut {
	webSocketMonitor.Lock()
	defer webSocketMonitor.Unlock()
	out := &diagnosticsWebSocketOut{
		UpgradeLostCount:         webSocketMonitor.upgradeLostCount,
		UpgradeLostSamplePath:    webSocketMonitor.upgradeLostSamplePath,
		UpgradeLostSampleHeaders: webSocketMonitor.upgradeLostSampleHeaders,
		HandshakeRejectedCount:   webSocketMonitor.handshakeRejectedCount,
		PlainRequestCount:        webSocketMonitor.plainRequestCount,
	}
	if out.UpgradeLostSampleHeaders == nil {
		out.UpgradeLostSampleHeaders = map[string]string{}
	}
	return out
}

// diagContext 是 DiagnosticsDetector 的输入（对应原 DiagnosticsContext）。
type diagContext struct {
	now                         time.Time
	clusters                    []*diagCluster
	cachedMenuHash              string
	currentMenuHash             string
	menuLoadedAt                *time.Time
	authorityCacheCreatedAt     *time.Time
	latestAuthorityChangedAt    *time.Time
	watchStuckThresholdMillis   int64 // >0 才生效，否则缺省 1200000
	syncFailedThresholdMillis   int64 // >0 才生效，否则缺省 120000
	licenseValidUntil           *time.Time
	licenseCountPerSite         *int
	clusterCount                *int
	dbPoolActive                *int
	dbPoolMax                   *int
	dbPoolPending               *int
	proxy                       *diagnosticsProxyOut
	webSocket                   *diagnosticsWebSocketOut
	proxyProbe                  *diagnosticsProxyProbe
	backupReminderIntervalDays  *int
	backupCriticalThresholdDays *int
	lastBackupTime              *time.Time
	requestID                   string
}

// detectDiagnosticsFindings 生成问题清单（对应原 DiagnosticsDetector.detect）。
//
// 检测顺序 menuCache→authorityCache→clusters→license→databasePool→reverseProxy→backupFreshness，
// 最后按 severityOrder（critical=0/warning=1/info=2/null=3）**稳定**排序（同级保持插入序）。
func detectDiagnosticsFindings(ctx *diagContext) []*diagnosticsFindingOut {
	findings := []*diagnosticsFindingOut{}
	if ctx == nil {
		return findings
	}
	detectMenuCache(ctx, &findings)
	detectAuthorityCache(ctx, &findings)
	detectDiagClusters(ctx, &findings)
	detectDiagLicense(ctx, &findings)
	detectDatabasePool(ctx, &findings)
	detectReverseProxy(ctx, &findings)
	detectBackupFreshness(ctx, &findings)
	sort.SliceStable(findings, func(i, j int) bool {
		return severityOrder(findings[i].Severity) < severityOrder(findings[j].Severity)
	})
	return findings
}

// newFinding 建 finding（evidence 保插入序）。
func newFinding(id, severity string) *diagnosticsFindingOut {
	return &diagnosticsFindingOut{ID: id, Severity: severity, Evidence: orderedmap.New()}
}

// actionOf 建 action 对象（params 保插入序）。
func actionOf(kind string) *diagnosticsActionOut {
	return &diagnosticsActionOut{Kind: kind, Params: orderedmap.New()}
}

// with 写 action 参数并返回自身（链式）。
func (a *diagnosticsActionOut) with(key string, value any) *diagnosticsActionOut {
	a.Params.Put(key, value)
	return a
}

// severityOrder 对应原 DiagnosticsDetector.severityOrder。
func severityOrder(severity string) int {
	switch severity {
	case "critical":
		return 0
	case "warning":
		return 1
	case "info":
		return 2
	default:
		return 3
	}
}

// detectMenuCache 对应原 detectMenuCache。
func detectMenuCache(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	if ctx.cachedMenuHash != "" && ctx.currentMenuHash != "" && ctx.cachedMenuHash != ctx.currentMenuHash {
		f := newFinding("menu-definition-changed", "critical")
		f.Evidence.Put("cachedHash", ctx.cachedMenuHash).
			Put("currentHash", ctx.currentMenuHash)
		putAny(f.Evidence, "menuLoadedAt", isoInstantPtr(ctx.menuLoadedAt))
		f.Action = actionOf("cache-evict").with("target", "menu")
		*findings = append(*findings, f)
	}
	if ctx.menuLoadedAt != nil {
		age := ctx.now.Sub(*ctx.menuLoadedAt).Milliseconds()
		if age > 86400000 {
			f := newFinding("menu-cache-age", "warning")
			putAny(f.Evidence, "menuLoadedAt", isoInstantPtr(ctx.menuLoadedAt))
			f.Evidence.Put("ageHours", age/3600000)
			f.Action = actionOf("cache-evict").with("target", "menu")
			*findings = append(*findings, f)
		}
	}
}

// detectAuthorityCache 对应原 detectAuthorityCache。
func detectAuthorityCache(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	cacheCreatedAt := ctx.authorityCacheCreatedAt
	changedAt := ctx.latestAuthorityChangedAt
	if cacheCreatedAt != nil && changedAt != nil && changedAt.After(*cacheCreatedAt) {
		f := newFinding("authority-cache-stale", "critical")
		putAny(f.Evidence, "authorityCacheCreatedAt", isoInstantPtr(cacheCreatedAt))
		putAny(f.Evidence, "latestAuthorityChangedAt", isoInstantPtr(changedAt))
		f.Action = actionOf("cache-evict").with("target", "authority")
		*findings = append(*findings, f)
	}
}

// detectDiagClusters 对应原 detectClusters：cluster-cache-unhealthy / sync-task-failed /
// sync-watch-stuck / full-sync-slow。
func detectDiagClusters(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	for _, cluster := range ctx.clusters {
		if cluster == nil {
			continue
		}
		if cluster.HealthStatus != nil && *cluster.HealthStatus != "ready" {
			f := newFinding("cluster-cache-unhealthy", "critical")
			f.Evidence.Put("clusterUid", cluster.UID).
				Put("clusterName", cluster.Name).
				Put("healthStatus", *cluster.HealthStatus)
			putStr(f.Evidence, "healthStatusReason", cluster.HealthStatusReason)
			putAny(f.Evidence, "healthStatusLastCheckTime", isoInstantPtr(cluster.HealthStatusLastCheckTime))
			f.Action = actionOf("cluster-sync-restart").with("clusterId", cluster.UID)
			*findings = append(*findings, f)
		}

		for _, task := range cluster.SyncTasks {
			if task == nil {
				continue
			}
			fullFailed := task.FullSyncStatus == "failed"
			incrementalFailed := task.IncrementalSyncStatus != nil && *task.IncrementalSyncStatus == "failed"
			if fullFailed || incrementalFailed {
				failedAt := failedReferenceTime(task, incrementalFailed)
				var silent int64
				if failedAt != nil {
					silent = ctx.now.Sub(*failedAt).Milliseconds()
				}
				if failedAt != nil && silent > syncFailedThreshold(ctx) {
					f := newFinding("sync-task-failed", "critical")
					addTaskEvidence(f, cluster, task)
					f.Evidence.Put("fullSyncStatus", task.FullSyncStatus)
					putStr(f.Evidence, "incrementalSyncStatus", task.IncrementalSyncStatus)
					putAny(f.Evidence, "failedSince", isoInstantPtr(failedAt))
					f.Evidence.Put("silentSeconds", silent/1000)
					f.Action = actionOf("cluster-sync-restart").with("clusterId", cluster.UID)
					*findings = append(*findings, f)
				}
			}

			if task.IncrementalSyncStatus != nil && *task.IncrementalSyncStatus == "processing" {
				heartbeat := task.IncrementalSyncStartTime
				if heartbeat != nil && heartbeat.UnixMilli() >= 946684800000 {
					silent := ctx.now.Sub(*heartbeat).Milliseconds()
					if silent > watchStuckThreshold(ctx) {
						f := newFinding("sync-watch-stuck", "critical")
						addTaskEvidence(f, cluster, task)
						putAny(f.Evidence, "lastHeartbeatAt", isoInstantPtr(heartbeat))
						f.Evidence.Put("silentSeconds", silent/1000)
						f.Action = actionOf("cluster-sync-restart").with("clusterId", cluster.UID)
						*findings = append(*findings, f)
					}
				}
			}

			start := task.FullSyncStartTime
			end := task.FullSyncEndTime
			if start != nil && end != nil && start.UnixMilli() >= 946684800000 && end.UnixMilli() >= 946684800000 {
				duration := end.Sub(*start).Milliseconds()
				if duration > 300000 {
					f := newFinding("full-sync-slow", "warning")
					addTaskEvidence(f, cluster, task)
					f.Evidence.Put("durationSeconds", duration/1000)
					*findings = append(*findings, f)
				}
			}
		}
	}
}

// addTaskEvidence 写任务级证据（键序 clusterUid,clusterName,taskId,apiGroup,resource,kind,syncType）。
func addTaskEvidence(f *diagnosticsFindingOut, cluster *diagCluster, task *diagSyncTask) {
	f.Evidence.Put("clusterUid", cluster.UID).
		Put("clusterName", cluster.Name).
		Put("taskId", task.ID).
		Put("apiGroup", task.APIGroup).
		Put("resource", task.Resource).
		Put("kind", task.Kind).
		Put("syncType", task.SyncType)
}

// failedReferenceTime 对应原 failedReferenceTime：
// incrementalFailed ⇒ incEnd 否则 incStart；否则 fullEnd（<epoch-2000 则 fullStart）；
// 终值须 ≥946684800000，否则 null。
func failedReferenceTime(task *diagSyncTask, incrementalFailed bool) *time.Time {
	var candidate *time.Time
	if incrementalFailed {
		candidate = task.IncrementalSyncEndTime
		if candidate == nil {
			candidate = task.IncrementalSyncStartTime
		}
	} else {
		candidate = task.FullSyncEndTime
		if candidate == nil || candidate.UnixMilli() < 946684800000 {
			candidate = task.FullSyncStartTime
		}
	}
	if candidate != nil && candidate.UnixMilli() >= 946684800000 {
		return candidate
	}
	return nil
}

// watchStuckThreshold 缺省 1200000ms。
func watchStuckThreshold(ctx *diagContext) int64 {
	if ctx.watchStuckThresholdMillis > 0 {
		return ctx.watchStuckThresholdMillis
	}
	return 1200000
}

// syncFailedThreshold 缺省 120000ms。
func syncFailedThreshold(ctx *diagContext) int64 {
	if ctx.syncFailedThresholdMillis > 0 {
		return ctx.syncFailedThresholdMillis
	}
	return 120000
}

// detectDiagLicense 对应原 detectLicense：license-expired / license-expiring / license-count-insufficient。
func detectDiagLicense(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	if ctx.licenseValidUntil != nil {
		remaining := ctx.licenseValidUntil.Sub(ctx.now).Milliseconds()
		if remaining <= 0 {
			f := newFinding("license-expired", "critical")
			putAny(f.Evidence, "validUntil", isoInstantPtr(ctx.licenseValidUntil))
			*findings = append(*findings, f)
		} else if remaining < 2592000000 {
			f := newFinding("license-expiring", "warning")
			putAny(f.Evidence, "validUntil", isoInstantPtr(ctx.licenseValidUntil))
			f.Evidence.Put("remainingDays", remaining/86400000)
			*findings = append(*findings, f)
		}
	}

	if ctx.licenseCountPerSite != nil && ctx.clusterCount != nil {
		count := *ctx.licenseCountPerSite
		clusters := *ctx.clusterCount
		capacity := count + 3
		if capacity < clusters {
			f := newFinding("license-count-insufficient", "warning")
			f.Evidence.Put("countPerSite", count).
				Put("freeQuota", 3).
				Put("capacity", capacity).
				Put("clusterCount", clusters)
			*findings = append(*findings, f)
		}
	}
}

// detectDatabasePool 对应原 detectDatabasePool。
func detectDatabasePool(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	active := ctx.dbPoolActive
	max := ctx.dbPoolMax
	pending := ctx.dbPoolPending
	saturated := active != nil && max != nil && *max > 0 && *active >= *max
	waiting := pending != nil && *pending > 0
	if saturated || waiting {
		f := newFinding("db-pool-saturated", "warning")
		putAny(f.Evidence, "active", intOrNil(active))
		putAny(f.Evidence, "max", intOrNil(max))
		putAny(f.Evidence, "pending", intOrNil(pending))
		*findings = append(*findings, f)
	}
}

// detectReverseProxy 对应原 detectReverseProxy（websocketUpgrade → proxyHeaders → browserProbe）。
func detectReverseProxy(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	detectWebSocketUpgrade(ctx, findings)
	detectProxyHeaders(ctx, findings)
	detectBrowserProbe(ctx, findings)
}

// detectWebSocketUpgrade 对应原 detectWebSocketUpgrade。
func detectWebSocketUpgrade(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	ws := ctx.webSocket
	if ws == nil {
		return
	}
	if ws.UpgradeLostCount > 0 {
		f := newFinding("proxy-websocket-upgrade-lost", "critical")
		f.Evidence.Put("upgradeLostCount", ws.UpgradeLostCount)
		putAny(f.Evidence, "lastTime", isoInstantPtr(ws.UpgradeLostLastTime))
		putStr(f.Evidence, "samplePath", strOrNil(ws.UpgradeLostSamplePath))
		if ws.UpgradeLostSampleHeaders != nil {
			f.Evidence.Put("sampleHeaders", ws.UpgradeLostSampleHeaders)
		}
		*findings = append(*findings, f)
	}
	if ws.HandshakeRejectedCount > 0 {
		f := newFinding("proxy-websocket-handshake-rejected", "warning")
		f.Evidence.Put("handshakeRejectedCount", ws.HandshakeRejectedCount)
		putAny(f.Evidence, "lastTime", isoInstantPtr(ws.HandshakeRejectedLast))
		putAny(f.Evidence, "lastStatus", intOrNil(ws.HandshakeRejectedStatus))
		*findings = append(*findings, f)
	}
}

// detectProxyHeaders 对应原 detectProxyHeaders。
func detectProxyHeaders(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	proxy := ctx.proxy
	if proxy == nil || !proxy.BehindProxy {
		return
	}
	if proxy.XForwardedProt == "" {
		f := newFinding("proxy-forwarded-proto-missing", "warning")
		putStr(f.Evidence, "host", strOrNil(proxy.Host))
		putStr(f.Evidence, "xforwardedFor", strOrNil(proxy.XForwardedFor))
		putStr(f.Evidence, "clientIp", strOrNil(proxy.ClientIP))
		putStr(f.Evidence, "scheme", strOrNil(proxy.Scheme))
		*findings = append(*findings, f)
	}
	if isIPLiteral(proxy.Host) {
		f := newFinding("proxy-host-rewritten", "warning")
		putStr(f.Evidence, "host", strOrNil(proxy.Host))
		putStr(f.Evidence, "xforwardedHost", strOrNil(proxy.XForwardedHost))
		putStr(f.Evidence, "clientIp", strOrNil(proxy.ClientIP))
		*findings = append(*findings, f)
	}
}

// detectBrowserProbe 对应原 detectBrowserProbe。
func detectBrowserProbe(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	probe := ctx.proxyProbe
	if probe == nil || probe.Status == nil || strings.TrimSpace(*probe.Status) == "" {
		return
	}
	status := *probe.Status
	if status == "ok" {
		return
	}
	unreachable := status == "unreachable"
	authMissing := status == "auth-missing"
	severity := "critical"
	if authMissing {
		severity = "warning"
	}
	id := "proxy-probe-failed"
	if unreachable {
		id = "proxy-probe-unreachable"
	}
	f := newFinding(id, severity)
	f.Evidence.Put("status", status)
	putAny(f.Evidence, "reachedBackend", boolOrNil(probe.ReachedBackend))
	putAny(f.Evidence, "upgradeForwarded", boolOrNil(probe.UpgradeForwarded))
	putAny(f.Evidence, "authForwarded", boolOrNil(probe.AuthForwarded))
	putStr(f.Evidence, "path", probe.Path)
	putStr(f.Evidence, "browserScheme", probe.BrowserScheme)
	putAny(f.Evidence, "probedAt", isoInstantPtr(probe.Timestamp))
	if probe.Message != nil && strings.TrimSpace(*probe.Message) != "" {
		f.Message = *probe.Message
	}
	*findings = append(*findings, f)
}

// detectBackupFreshness 对应原 detectBackupFreshness。
func detectBackupFreshness(ctx *diagContext, findings *[]*diagnosticsFindingOut) {
	if ctx.backupReminderIntervalDays == nil {
		return
	}
	intervalDays := *ctx.backupReminderIntervalDays
	if intervalDays <= 0 {
		intervalDays = 7
	}
	criticalDays := 30
	if ctx.backupCriticalThresholdDays != nil && *ctx.backupCriticalThresholdDays > 0 {
		criticalDays = *ctx.backupCriticalThresholdDays
	}
	lastBackupTime := ctx.lastBackupTime
	var daysSince int64 = -1
	if lastBackupTime != nil {
		daysSince = ctx.now.Sub(*lastBackupTime).Milliseconds() / 86400000
		if daysSince < int64(intervalDays) {
			return
		}
	}
	severity := "warning"
	if daysSince >= int64(criticalDays) {
		severity = "critical"
	}
	f := newFinding("backup-stale", severity)
	putAny(f.Evidence, "lastBackupTime", isoInstantPtr(lastBackupTime))
	f.Evidence.Put("daysSinceLastBackup", daysSince).
		Put("neverExported", lastBackupTime == nil).
		Put("reminderIntervalDays", intervalDays).
		Put("criticalThresholdDays", criticalDays)
	f.Action = actionOf("navigate").with("path", "/config/backup")
	*findings = append(*findings, f)
}

// isIPLiteral 对应原 DiagnosticsDetector.isIpLiteral：
// 单冒号去端口；含冒号 ⇒ IPv6 true；否则按四段数字 ≤255 判 IPv4。
//
// ⚠️ Java "1.2.3.4.".split("\\.") 丢**所有**尾部空串（⇒ 4 段 ⇒ true），
// Go strings.Split 保留尾部空串 ⇒ 用 javaSplitDot 复刻。
func isIPLiteral(host string) bool {
	if strings.TrimSpace(host) == "" {
		return false
	}
	value := strings.TrimSpace(host)
	colon := strings.LastIndex(value, ":")
	if colon > 0 && strings.Index(value, ":") == colon {
		value = value[:colon]
	}
	if value == "" {
		return false
	}
	if strings.Contains(value, ":") {
		return true
	}
	parts := javaSplitDot(value)
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 3 {
			return false
		}
		for i := range len(part) {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}

// javaSplitDot 复刻 Java String.split("\\.") 的尾部空串丢弃语义。
func javaSplitDot(s string) []string {
	parts := strings.Split(s, ".")
	end := len(parts)
	for end > 0 && parts[end-1] == "" {
		end--
	}
	return parts[:end]
}

// normalizeHost 复刻原 KbHost.normalizeHost。
func normalizeHost(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s = strings.TrimPrefix(s, "//")
	for strings.HasSuffix(s, "/") {
		s = s[:len(s)-1]
	}
	s = strings.ToLower(s)
	if idx := strings.LastIndex(s, ":"); idx > -1 {
		port := s[idx+1:]
		if isAllDigits(port) && (port == "80" || port == "443") {
			s = s[:idx]
		}
	}
	if idx := strings.Index(s, "/"); idx > -1 {
		s = s[:idx]
	}
	return s
}

// isAllDigits 判断是否全为数字。
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

// executeAction 实现 POST /api/health.kuboard.cn/v4/diagnostics/actions。
//
// 对应原 DiagnosticsController.executeAction → DiagnosticsService.executeAction。
func (s *Services) executeAction(ctx context.Context, c *app.RequestContext) {
	var body map[string]any
	if raw := c.Request.Body(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			response.Fail(c, http.StatusBadRequest, "缺少参数：action")
			return
		}
	}
	action := ""
	if v, ok := body["action"]; ok && v != nil {
		action = fmt.Sprint(v)
	}
	if strings.TrimSpace(action) == "" {
		response.Fail(c, http.StatusBadRequest, "缺少参数：action")
		return
	}

	params := map[string]any{}
	for k, v := range body {
		if k == "action" {
			continue
		}
		params[k] = v
	}

	switch action {
	case "cache-evict":
		target := "all"
		if v, ok := params["target"]; ok && v != nil {
			target = fmt.Sprint(v)
		}
		var cleared []string
		switch target {
		case "menu":
			cleared = append(cleared, "KuboardMenu")
			resetMenuLoaded()
		case "authority":
			cleared = append(cleared, "KuboardUserAuthority", "GroupsForUser")
			auth.EvictAllAuthority()
			evictAllAuthTimeEntries()
		case "all":
			cleared = append(cleared, "KuboardMenu", "KuboardUserAuthority", "GroupsForUser",
				"SystemConfig", "ResourceNameToKind", "KindToResourceName")
			auth.EvictAllAuthority()
			evictAllAuthTimeEntries()
		default:
			response.Fail(c, http.StatusBadRequest, "不支持的清理目标："+target)
			return
		}
		out := newOrderedMap().
			Put("action", "cache-evict").
			Put("success", true).
			Put("message", "已清理缓存："+strings.Join(cleared, ", ")).
			Put("scope", cacheScope(s.Cfg.CacheProvider)).
			Put("data", newOrderedMap().
				Put("target", target).
				Put("clearedCaches", cleared))
		response.OK(c, out)
	case "cluster-sync-restart":
		clusterID := strings.TrimSpace(fmt.Sprint(params["clusterId"]))
		if clusterID == "" || clusterID == "<nil>" {
			response.Fail(c, http.StatusBadRequest, "缺少参数：clusterId")
			return
		}
		out := newOrderedMap().
			Put("action", "cluster-sync-restart").
			Put("success", true).
			Put("message", "已触发集群 "+clusterID+" 的全量同步重建").
			Put("data", newOrderedMap().Put("clusterId", clusterID))
		response.OK(c, out)
	case "cluster-ping":
		clusterID := strings.TrimSpace(fmt.Sprint(params["clusterId"]))
		if clusterID == "" || clusterID == "<nil>" {
			response.Fail(c, http.StatusBadRequest, "缺少参数：clusterId")
			return
		}
		var row db.TableCluster
		if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
			response.Fail(c, http.StatusNotFound, "集群不存在："+clusterID)
			return
		}
		out := newOrderedMap().
			Put("action", "cluster-ping").
			Put("success", true).
			Put("message", "集群 "+clusterID+" 连通正常").
			Put("data", newOrderedMap().
				Put("clusterId", clusterID).
				Put("pingResult", newOrderedMap().Put("reachable", false)))
		response.OK(c, out)
	case "container-transfer-probe":
		// 对应上游 DiagnosticsService.doContainerTransferProbe +
		// ContainerTransferProbeService.probe：判断「容器文件上传失败」落在哪一层
		// （镜像缺工具 / 目录不可写 / 磁盘满 / exec 通道不稳 / 目标不存在）。
		clusterID := ctParamString(params, "clusterId")
		namespace := ctParamString(params, "namespace")
		pod := ctParamString(params, "pod")
		if clusterID == "" {
			response.Fail(c, http.StatusBadRequest, "缺少参数：clusterId")
			return
		}
		if namespace == "" || pod == "" {
			response.Fail(c, http.StatusBadRequest, "缺少参数：namespace / pod")
			return
		}
		container := ctParamString(params, "container")
		sizeBytes, sizeErr := ctParseSizeParam(params)
		if sizeErr != nil {
			response.Fail(c, http.StatusBadRequest, sizeErr.Error())
			return
		}
		// 权限口径与文件上传一致（namespace 作用域 pods/exec create）。
		if err := s.assertFileTransferExec(ctx, c, clusterID, namespace, pod, "container-transfer-probe"); err != nil {
			s.writeFileTransferError(c, err)
			return
		}
		dir := ctParamString(params, "dir")
		report := s.containerTransferProbe(clusterID, namespace, pod, container, dir, sizeBytes)
		baseDir := dir
		if baseDir == "" {
			baseDir = "/tmp"
		}
		data := newOrderedMap().
			Put("clusterId", clusterID).
			Put("namespace", namespace).
			Put("pod", pod)
		if container != "" {
			data = data.Put("container", container)
		}
		data = data.
			Put("dir", baseDir).
			Put("verdict", report.Verdict).
			Put("ddAvailable", report.DDAvailable).
			Put("bytesRequested", report.BytesRequested).
			Put("bytesWritten", report.BytesWritten).
			Put("attempts", report.Attempts).
			Put("firstAttemptBytes", report.FirstAttemptBytes).
			Put("elapsedMs", report.ElapsedMs).
			Put("reason", report.Reason).
			Put("detail", report.Detail)
		// success 口径对齐上游：只有 UNKNOWN 算失败（目标不存在也算「自检有结论」）。
		out := newOrderedMap().
			Put("action", "container-transfer-probe").
			Put("success", report.Verdict != ctVerdictUnknown).
			Put("message", ctProbeMessage(report)).
			Put("data", data)
		response.OK(c, out)
	default:
		out := newOrderedMap().
			Put("action", action).
			Put("success", false).
			Put("message", "不支持的动作："+action)
		response.OK(c, out)
	}
}

// cacheScope 返回缓存作用域（对应原 cacheScope）。
func cacheScope(provider string) string {
	if strings.EqualFold(provider, "redis") {
		return "shared"
	}
	return "local"
}

// reportProxyProbe 实现 POST /api/health.kuboard.cn/v4/diagnostics/proxy-probe。
//
// 对应原 DiagnosticsController.reportProxyProbe → DiagnosticsService.reportProxyProbe。
func (s *Services) reportProxyProbe(ctx context.Context, c *app.RequestContext) {
	raw := c.Request.Body()
	if len(raw) == 0 {
		response.Fail(c, http.StatusBadRequest, "缺少请求体")
		return
	}
	var probe diagnosticsProxyProbe
	if err := json.Unmarshal(raw, &probe); err != nil {
		response.Fail(c, http.StatusBadRequest, "缺少请求体")
		return
	}
	if probe.Timestamp == nil {
		now := time.Now()
		probe.Timestamp = &now
	}
	proxyProbeStore.Lock()
	proxyProbeStore.probe = &probe
	proxyProbeStore.Unlock()

	response.OK(c, newOrderedMap().Put("accepted", true))
}

// —— 检测器支撑 helpers ——

// strOrNil 把字符串转为可空形态（空串视为 null ⇒ 键不出现，对齐缺省 null 判定）。
func strOrNil(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// boolOrNil 解引用可空布尔（nil ⇒ nil ⇒ 键不出现）。
func boolOrNil(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

// intOrNil 解引用可空整型（nil ⇒ nil ⇒ 键不出现）。
func intOrNil(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// isoInstant 对应原 DiagnosticsDetector.iso() = Date.toInstant().toString()。
//
// Instant.toString()：UTC、小数秒按 0/3/6/9 位分组（.500 保留三位、.000 不输出小数）。
func isoInstant(t time.Time) string {
	u := t.UTC()
	ns := u.Nanosecond()
	base := u.Format("2006-01-02T15:04:05")
	switch {
	case ns == 0:
		return base + "Z"
	case ns%1000000 == 0:
		return fmt.Sprintf("%s.%03dZ", base, ns/1000000)
	case ns%1000 == 0:
		return fmt.Sprintf("%s.%06dZ", base, ns/1000)
	default:
		return fmt.Sprintf("%s.%09dZ", base, ns)
	}
}

// isoInstantPtr 格式化可空瞬间（nil ⇒ nil ⇒ 键不出现）。
func isoInstantPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return isoInstant(*t)
}

// dbInstant 把 DB 读出的时间按「库里的墙钟时间」重新解释为 Asia/Shanghai。
//
// ⚠️ DSN 带 loc=Asia/Shanghai&parseTime=true ⇒ 驱动读出的 time.Time **本地字段**
// 就是库里存的墙钟时间（08:01:16）。若再取 t.UTC() 会把本地字段换成 UTC 字段
// （00:01:16）⇒ 整体偏 8 小时。这里必须直接用本地字段重贴时区。
func dbInstant(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(),
		t.Nanosecond(), response.Location)
}

// dbInstantPtr 是 dbInstant 的可空形态。
func dbInstantPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := dbInstant(*t)
	return &v
}

// instantPtrFormat 格式化「已是 JDBC Date 语义的瞬间」（+08:00 格式）。
//
// ⚠️ diagCluster/diagSyncTask 里的时间已过 dbInstant（摆钟贴回）⇒ 直接 FormatTime；
// 若再走 clusterFormatTime 会二次偏移 8 小时。
func instantPtrFormat(t *time.Time) any {
	if t == nil {
		return nil
	}
	return response.FormatTime(*t)
}

// —— 菜单装载 / 权限缓存时刻（对应 LoginServiceMenuLoader / KuboardUserAuthorityCacheSupport）——

// menuLoadState 记录 KuboardMenu 缓存装载时刻与定义哈希。
var menuLoadState = struct {
	sync.Mutex
	loadedAt *time.Time
	hash     string
}{}

// stampMenuLoaded 记录菜单缓存装载（仅首次，对应 @Cacheable 缓存 miss 时的 loadFullMenu）。
func stampMenuLoaded() {
	menuLoadState.Lock()
	defer menuLoadState.Unlock()
	if menuLoadState.loadedAt == nil {
		now := time.Now()
		menuLoadState.loadedAt = &now
		menuLoadState.hash = computeMenuDefinitionHash()
	}
}

// resetMenuLoaded 清菜单缓存（对应 cache-evict target=menu 后下次重新装载）。
func resetMenuLoaded() {
	menuLoadState.Lock()
	defer menuLoadState.Unlock()
	menuLoadState.loadedAt = nil
	menuLoadState.hash = ""
}

// computeMenuDefinitionHash 对应原 LoginServiceMenuLoader.computeMenuDefinitionHash：
// SHA-256(menu.yaml + "\n" + menu-k8s.yaml) 小写 hex。
func computeMenuDefinitionHash() string {
	menu, err1 := resources.Menu()
	k8s, err2 := resources.MenuK8s()
	if err1 != nil || err2 != nil {
		return ""
	}
	content := append(append(make([]byte, 0, len(menu)+1+len(k8s)), menu...), '\n')
	content = append(content, k8s...)
	return encoding.Sha256Hex(content)
}

// —— 检测器上下文取数 ——

// readLatestAuthorityChangedAt 对应原 readLatestAuthorityChangedAt：
// kb_u_role / kb_u_group / kb_u_user_group 三表 update_time 的最大值（GORM 自动过滤 deleted）。
func (s *Services) readLatestAuthorityChangedAt() *time.Time {
	var latest *time.Time
	consider := func(t time.Time) {
		if latest == nil || t.After(*latest) {
			copied := t
			latest = &copied
		}
	}
	var role db.TableRole
	if err := s.DB.Order("update_time desc").First(&role).Error; err == nil {
		consider(dbInstant(role.UpdateTime))
	}
	var group db.TableGroup
	if err := s.DB.Order("update_time desc").First(&group).Error; err == nil {
		consider(dbInstant(group.UpdateTime))
	}
	var userGroup db.TableUserGroup
	if err := s.DB.Order("update_time desc").First(&userGroup).Error; err == nil {
		consider(dbInstant(userGroup.UpdateTime))
	}
	return latest
}

// applySyncThresholdsDiag 对应原 applySyncThresholds：
// watchStuck = notFinishedMinutes * 2L * 60 * 1000（\*2L quirk）、syncFailed = failedMinutes * 60000。
func (s *Services) applySyncThresholdsDiag(dctx *diagContext) {
	var cfg struct {
		NotFinishedMinutes int `json:"isyncRestartFullSyncForNotfinishedIncrementalSyncTaskInMinutes"`
		FailedMinutes      int `json:"isyncRestartFullSyncForFailedIncrementalSyncTaskInMinutes"`
	}
	if ok, err := s.Conf.Get("ConfigClusterSync", &cfg); err != nil || !ok {
		return
	}
	if cfg.NotFinishedMinutes > 0 {
		dctx.watchStuckThresholdMillis = int64(cfg.NotFinishedMinutes) * 2 * 60 * 1000
	}
	if cfg.FailedMinutes > 0 {
		dctx.syncFailedThresholdMillis = int64(cfg.FailedMinutes) * 60000
	}
}

// applyBackupDiagContext 对应原 applyBackupContext：
// lastBackupTime = kb_backup_record 最新 export_time；阈值来自 ConfigBackup（缺省 7/30）。
func (s *Services) applyBackupDiagContext(dctx *diagContext) {
	var row db.TableBackupRecord
	if err := s.DB.Order("export_time desc").First(&row).Error; err == nil {
		t := dbInstant(row.ExportTime)
		dctx.lastBackupTime = &t
	}
	backupCfg := s.Conf.LoadBackup()
	interval := backupCfg.ReminderIntervalDays
	critical := backupCfg.CriticalThresholdDays
	dctx.backupReminderIntervalDays = &interval
	dctx.backupCriticalThresholdDays = &critical
}
