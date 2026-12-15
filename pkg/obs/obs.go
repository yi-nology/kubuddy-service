// Package obs 是 kubuddy 的**可观测面**：指标定义（挂 oekit/metrics.Registry）
// 与链路初始化（issue #17）。
//
// 口径（平台对齐）：
//   - 指标注册到 oekit/metrics 的**自定义 Registry**（metrics.Registry）⇒ 与
//     平台 5 服务同款抓取面（kube-prometheus-stack 抓 /metrics）；
//   - 命名一律 kubuddy_* 前缀（与本仓既有的 5 个指标名**逐字保留**，见
//     sseActiveConnections 等的注释）⇒ 平台既有看板 / 告警不破。
//
// ⚠ 抓取面**只在 19095 独立端口**（/metrics）：主端口不能新增路径
//
//	（任何新路径都会落进契约闸的 precheck/spaKind 判定 ⇒ 与原版不一致的 URL
//	⇒ 破坏 819 例黄金对拍矩阵）——见 biz/service/logstream_server.go 的注释。
package obs

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/oekit/metrics"
)

const (
	// ServiceName 是本服务在指标面（app_build_info{service}）与链路面
	// （resource service.name）上的名字。
	//
	// ⚠ 与平台其它服务同款：**短名**（argus / octopus / kubuddy）⇒ 平台按
	// service 聚合的看板与告警口径一致。
	ServiceName = "kubuddy"
)

var (
	// sseActiveConnections 当前 SSE 连接数。
	//
	// ⚠ 指标名**逐字沿用**本仓此前手写 /metrics 的口径（kubuddy_sse_active_connections）
	// ⇒ 平台既有的看板 / 告警不破（只是从手写文本迁到正规 Gauge）。
	sseActiveConnections = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "kubuddy_sse_active_connections", Help: "当前 SSE 连接数",
	})
	// sseActiveSubscriptions 当前 SSE topic 订阅数（同名沿用）。
	sseActiveSubscriptions = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "kubuddy_sse_active_subscriptions", Help: "当前 SSE topic 订阅数",
	})
	// incrementalSyncLoops 当前增量同步循环数（同名沿用）。
	incrementalSyncLoops = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "kubuddy_incremental_sync_loops", Help: "当前增量同步循环数",
	})
	// schedulerLeader 本实例是否为调度 leader（同名沿用）。
	schedulerLeader = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "kubuddy_scheduler_leader", Help: "本实例是否为调度 leader（1=是）",
	})
	// workersStopping 后台 worker 是否正在关停（同名沿用）。
	workersStopping = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "kubuddy_workers_stopping", Help: "后台 worker 是否正在关停（1=是）",
	})

	// httpRequestsTotal 入站请求计数（method/route/status）。
	httpRequestsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "kubuddy_http_requests_total", Help: "入站请求计数（method/route/status）",
	}, []string{"method", "route", "status"})

	// httpRequestDuration 入站请求耗时分布（**分位由此 histogram 派生**：
	// histogram_quantile(0.95, sum(rate(..._bucket[5m])) by (le, route))）。
	//
	// ⚠ route 用**注册路由模板**（不是原始路径）⇒ 避免 pod 名 / 集群 ID 这类
	// 高基数字段把时间序列打散。
	httpRequestDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "kubuddy_http_request_duration_seconds",
		Help:    "入站请求耗时分布（分位由此派生）",
		Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
	}, []string{"method", "route"})

	// dbPoolConnections 数据库连接池水位（state=open/idle/max/wait_count）。
	dbPoolConnections = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kubuddy_db_pool_connections", Help: "数据库连接池水位（open/idle/max/wait_count）",
	}, []string{"state"})

	// redisPoolConnections Redis 连接池水位（state=total/idle/wait_count）。
	redisPoolConnections = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kubuddy_redis_pool_connections", Help: "Redis 连接池水位（total/idle/wait_count）",
	}, []string{"state"})

	// clusterSyncClusters 集群缓存水位（按健康状态分桶）。
	clusterSyncClusters = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kubuddy_cluster_sync_clusters", Help: "集群缓存水位（按健康状态分桶）",
	}, []string{"status"})

	// clusterSyncLastSuccess 集群同步最近一次成功的时间戳（秒）。
	clusterSyncLastSuccess = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "kubuddy_cluster_sync_last_success_timestamp_seconds",
		Help: "集群同步最近一次成功的时间戳（Unix 秒）",
	})

	// apiserverRequestsTotal 出站 apiserver 调用计数（cluster/result）。
	//
	// ⚠ result 取值：success（2xx/3xx）/ client_error（4xx）/ server_error（5xx）/
	// io_error（传输层错误）/ circuit_open（熔断快速失败）⇒ 平台可直接按
	// result 做失败率与熔断观测。
	apiserverRequestsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "kubuddy_apiserver_requests_total", Help: "出站 apiserver 调用计数（cluster/result）",
	}, []string{"cluster", "result"})
)

var initialized bool

// Init 注册指标并补齐通用收集器（go / process / build_info / start_time）。
//
// 幂等：重复调用只生效一次（metrics.Init 自身是 sync.OnceFunc 语义）。
func Init() {
	if initialized {
		return
	}
	initialized = true
	metrics.Init(ServiceName)
	// RegisterReuse：同名同型复用既有实例（避免与其它模块重复注册时 panic），
	// 同名异型才 panic（真冲突要暴露）。
	metrics.Registry.MustRegister(
		sseActiveConnections,
		sseActiveSubscriptions,
		incrementalSyncLoops,
		schedulerLeader,
		workersStopping,
		httpRequestsTotal,
		httpRequestDuration,
		dbPoolConnections,
		redisPoolConnections,
		clusterSyncClusters,
		clusterSyncLastSuccess,
		apiserverRequestsTotal,
	)
}

// Handler 返回 Prometheus 文本抓取 handler（服务 metrics.Registry）。
//
// ⚠ 抓取面**只在 19095 独立端口**：主端口不能新增路径（见本文件头）。
func Handler() http.Handler {
	return promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{
		// 抓取失败要看得见：注册错误返回 500 而不是吞掉（否则抓取面静默空）。
		ErrorHandling: promhttp.HTTPErrorOnError,
	})
}

// ObserveRequest 记一次入站请求（耗时 + 计数）。
//
// route 必须是**注册路由模板**（不是原始路径）⇒ 指标基数可控。
func ObserveRequest(method, route string, status int, d time.Duration) {
	if route == "" {
		route = "other"
	}
	httpRequestsTotal.WithLabelValues(method, route, statusLabel(status)).Inc()
	httpRequestDuration.WithLabelValues(method, route).Observe(d.Seconds())
}

// statusLabel 把状态码归桶（2xx/3xx/4xx/5xx）。
//
// ⚠ 不按**具体**状态码分桶：具体码基数虽有限但会让面板碎片化；平台按
// 「4xx/5xx 占比」看面更常用 ⇒ 归桶 + 计数仍保留在 requests_total 上。
func statusLabel(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	default:
		return "other"
	}
}

// SetSSEConnections 写 SSE 连接数。
func SetSSEConnections(n int) { sseActiveConnections.Set(float64(n)) }

// SetSSESubscriptions 写 SSE 订阅数。
func SetSSESubscriptions(n int) { sseActiveSubscriptions.Set(float64(n)) }

// SetIncrementalSyncLoops 写增量同步循环数。
func SetIncrementalSyncLoops(n int) { incrementalSyncLoops.Set(float64(n)) }

// SetSchedulerLeader 写本实例是否为调度 leader。
func SetSchedulerLeader(leader bool) {
	if leader {
		schedulerLeader.Set(1)
		return
	}
	schedulerLeader.Set(0)
}

// SetWorkersStopping 写后台 worker 是否正在关停。
func SetWorkersStopping(stopping bool) {
	if stopping {
		workersStopping.Set(1)
		return
	}
	workersStopping.Set(0)
}

// SetDBPool 写数据库连接池水位。
func SetDBPool(open, idle, max int, waitCount int64) {
	dbPoolConnections.WithLabelValues("open").Set(float64(open))
	dbPoolConnections.WithLabelValues("idle").Set(float64(idle))
	dbPoolConnections.WithLabelValues("max").Set(float64(max))
	dbPoolConnections.WithLabelValues("wait_count").Set(float64(waitCount))
}

// SetRedisPool 写 Redis 连接池水位。
func SetRedisPool(total, idle int, waitCount int64) {
	redisPoolConnections.WithLabelValues("total").Set(float64(total))
	redisPoolConnections.WithLabelValues("idle").Set(float64(idle))
	redisPoolConnections.WithLabelValues("wait_count").Set(float64(waitCount))
}

// SetClusterSyncWatermark 写集群缓存水位（按健康状态分桶）。
//
// ⚠ 调用方需传**全量**分布（而不是增量）⇒ 指标是「当前值」而非「累计」。
func SetClusterSyncWatermark(byStatus map[string]int) {
	for status, n := range byStatus {
		clusterSyncClusters.WithLabelValues(status).Set(float64(n))
	}
}

// MarkClusterSyncSuccess 记一次集群同步成功（写最近成功时间戳）。
func MarkClusterSyncSuccess(at time.Time) {
	clusterSyncLastSuccess.Set(float64(at.Unix()))
}

// ObserveAPIServerRequest 记一次出站 apiserver 调用。
func ObserveAPIServerRequest(clusterID, result string) {
	apiserverRequestsTotal.WithLabelValues(clusterID, result).Inc()
}
