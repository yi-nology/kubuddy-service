package obs

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/oekit/metrics"
)

// metricsRegistry 返回平台的指标 Registry（测试直接采集用）。
func metricsRegistry() *prometheus.Registry { return metrics.Registry }

// counterValue 读某个计数器的当前值（对全部标签求和）。
func counterValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := metricsRegistry().Gather()
	if err != nil {
		t.Fatalf("采集指标失败: %v", err)
	}
	total := 0.0
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			total += m.GetCounter().GetValue()
		}
	}
	return total
}

// legacyMetricNames 是本仓**此前手写 /metrics** 暴露的指标名。
//
// ⚠ 逐字保留的理由：平台既有的看板 / 告警按这些名字抓取 ⇒ 改名即破。
// 迁移到 oekit/metrics 的 Registry 后名字必须一模一样（由本用例钉住）。
var legacyMetricNames = []string{
	"kubuddy_sse_active_connections",
	"kubuddy_sse_active_subscriptions",
	"kubuddy_incremental_sync_loops",
	"kubuddy_scheduler_leader",
	"kubuddy_workers_stopping",
}

// TestInitRegistersLegacyAndNewMetrics 注册面：既有的 5 个指标名逐字保留，
// 且新增的平台口径指标面都在。
func TestInitRegistersLegacyAndNewMetrics(t *testing.T) {
	Init() // 幂等：重复调用不重复注册
	Init()

	// ⚠ Vec 型指标在没有标签取值时**不出现在 Gather 结果里**（Prometheus 语义）
	// ⇒ 先打点再采集，否则会误判「没注册」。
	ObserveRequest("GET", "/api/kuboard.cn/v4/clusters", 200, time.Millisecond)
	SetDBPool(1, 1, 50, 0)
	SetRedisPool(1, 1, 0)
	SetClusterSyncWatermark(map[string]int{"ready": 1})
	ObserveAPIServerRequest("c1", "success")

	families, err := metricsRegistry().Gather()
	if err != nil {
		t.Fatalf("采集指标失败: %v", err)
	}
	got := map[string]bool{}
	for _, f := range families {
		got[f.GetName()] = true
	}
	for _, name := range legacyMetricNames {
		if !got[name] {
			t.Fatalf("指标 %s 未注册（平台既有看板会断）", name)
		}
	}
	for _, name := range []string{
		"kubuddy_http_requests_total",
		"kubuddy_http_request_duration_seconds",
		"kubuddy_db_pool_connections",
		"kubuddy_redis_pool_connections",
		"kubuddy_cluster_sync_clusters",
		"kubuddy_cluster_sync_last_success_timestamp_seconds",
		"kubuddy_apiserver_requests_total",
	} {
		if !got[name] {
			t.Fatalf("指标 %s 未注册", name)
		}
	}
}

// TestObserveRequest 请求计数与耗时分布被记录。
func TestObserveRequest(t *testing.T) {
	Init()
	before := counterValue(t, "kubuddy_http_requests_total")
	ObserveRequest("GET", "/api/kuboard.cn/v4/clusters", 200, 30*time.Millisecond)
	ObserveRequest("GET", "/api/kuboard.cn/v4/clusters", 500, 30*time.Millisecond)
	after := counterValue(t, "kubuddy_http_requests_total")
	if after-before != 2 {
		t.Fatalf("请求计数应 +2，实际 %v → %v", before, after)
	}
}

// TestStatusLabel 状态码归桶。
func TestStatusLabel(t *testing.T) {
	cases := map[int]string{
		200: "2xx",
		204: "2xx",
		301: "3xx",
		404: "4xx",
		500: "5xx",
		503: "5xx",
		100: "other",
		0:   "other",
	}
	for code, want := range cases {
		if got := statusLabel(code); got != want {
			t.Fatalf("statusLabel(%d) 应为 %q，实际 %q", code, want, got)
		}
	}
}

// TestHandlerServesLegacyNames 抓取面吐出既有指标名（平台抓取器不破）。
func TestHandlerServesLegacyNames(t *testing.T) {
	Init()
	SetSSEConnections(3)
	SetSSESubscriptions(2)
	SetSchedulerLeader(true)
	SetDBPool(5, 2, 50, 0)

	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("抓取面应返回 200，实际 %d", rec.Code)
	}
	body := rec.Body.String()
	for _, name := range legacyMetricNames {
		if !strings.Contains(body, name) {
			t.Fatalf("抓取面缺少指标 %s", name)
		}
	}
	if !strings.Contains(body, "kubuddy_sse_active_connections 3") {
		t.Fatalf("SSE 连接数应为 3，实际输出:\n%s", body)
	}
}

// TestSetClusterSyncWatermark 集群水位按状态分桶。
func TestSetClusterSyncWatermark(t *testing.T) {
	Init()
	SetClusterSyncWatermark(map[string]int{"ready": 3, "error": 1})
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "kubuddy_cluster_sync_clusters{status=\"ready\"} 3") {
		t.Fatalf("ready 桶应为 3，实际输出:\n%s", body)
	}
	if !strings.Contains(body, "kubuddy_cluster_sync_clusters{status=\"error\"} 1") {
		t.Fatalf("error 桶应为 1，实际输出:\n%s", body)
	}
}
