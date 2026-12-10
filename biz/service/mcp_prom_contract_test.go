package service

// Prometheus 工具契约（对齐原版 PrometheusTools）：
// data={raw,normalized}、错误码、series/points 上限、disabled 文案。

import (
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

func TestMcpPromNormalizeVectorAndMatrix(t *testing.T) {
	vector := map[string]any{"data": map[string]any{
		"resultType": "vector",
		"result": []any{
			map[string]any{"metric": map[string]any{"__name__": "up"}, "value": []any{1796888512.0, "1"}},
			map[string]any{"metric": map[string]any{"__name__": "up"}, "value": []any{1796888513.0, "0"}},
		},
	}}
	if got := len(mcpPromNormalize(vector)); got != 2 {
		t.Fatalf("vector 归一化条目 = %d, want 2", got)
	}
	matrix := map[string]any{"data": map[string]any{
		"resultType": "matrix",
		"result": []any{map[string]any{
			"metric": map[string]any{"__name__": "up"},
			"values": []any{[]any{1796888512.0, "1"}, []any{1796888522.0, "1"}, []any{1796888532.0, "0"}},
		}},
	}}
	if got := len(mcpPromNormalize(matrix)); got != 3 {
		t.Fatalf("matrix 归一化条目（采样点）= %d, want 3", got)
	}
}

func TestMcpPromStringListAndDataMap(t *testing.T) {
	body := map[string]any{"status": "success", "data": []any{"default", "kube-system"}}
	list := mcpPromStringList(body)
	if len(list) != 2 || list[0] != "default" {
		t.Fatalf("label values = %v", list)
	}
	bi := map[string]any{"data": map[string]any{"version": "2.53.0", "goVersion": "go1.22"}}
	m := mcpPromNormalizedMap(bi)
	if v, ok := m.Get("version"); !ok || v != "2.53.0" {
		t.Fatalf("buildinfo normalized = %v", m)
	}
	if mcpPromNormalizedMap(map[string]any{}).Len() != 0 {
		t.Fatalf("缺失 data 应回落空对象")
	}
}

func TestMcpPromLimitResultEnvelope(t *testing.T) {
	loc := &serviceLocation{proxyPath: "/api/v1/namespaces/monitoring/services/http:prom:9090/proxy"}
	instant := mcpPromLimitResult("c1", loc, 10001, 10000, 10001, false)
	if instant.summary != "Prometheus query exceeds max series: 10001 > 10000" {
		t.Fatalf("series summary = %q", instant.summary)
	}
	if v, _ := instant.meta.Get("errorCode"); v != "PROM_TOO_LARGE" {
		t.Fatalf("errorCode = %v", v)
	}
	if v, _ := instant.meta.Get("actualSeries"); v != 10001 {
		t.Fatalf("actualSeries = %v", v)
	}
	rng := mcpPromLimitResult("c1", loc, 100001, 100000, 42, true)
	if rng.summary != "Prometheus query range exceeds max points: 100001 > 100000" {
		t.Fatalf("range summary = %q", rng.summary)
	}
	if v, _ := rng.meta.Get("actualPoints"); v != 100001 {
		t.Fatalf("actualPoints = %v", v)
	}

	disabled := mcpPromDisabledResult()
	if disabled.meta != nil {
		t.Fatalf("disabled 结果 meta 必须为 null")
	}
	if !strings.Contains(disabled.summary, "ConfigMcp.prometheus.enabled=false") {
		t.Fatalf("disabled summary = %q", disabled.summary)
	}
}

func TestMcpPromTimeoutMillis(t *testing.T) {
	cases := map[string]int{
		"500ms": 500,
		"2m":    120000,
		"30s":   30000,
		"30":    30000,
		"abc":   30000, // 非法 ⇒ 配置默认 30s
		"":      30000,
	}
	for in, want := range cases {
		if got := mcpPromTimeoutMillis(in); got != want {
			t.Fatalf("timeout %q = %d, want %d", in, got, want)
		}
	}
}

func TestPromqlParseAggregationMeta(t *testing.T) {
	parsed := promqlParse("sum by (namespace) (rate(http_requests_total[5m]))")
	if !parsed.isAggregationOrFunc {
		t.Fatalf("应识别为聚合/函数查询")
	}
	// 上游按出现位置倒序、小写去重 ⇒ ["rate", "sum"]
	if len(parsed.aggregationTypes) != 2 || parsed.aggregationTypes[0] != "rate" || parsed.aggregationTypes[1] != "sum" {
		t.Fatalf("aggregationTypes = %v", parsed.aggregationTypes)
	}
	if parsed.dimensionStrategy != "BROADENED" {
		t.Fatalf("dimensionStrategy = %q", parsed.dimensionStrategy)
	}
	// 非聚合表达式 ⇒ 空列表 + INHERITED 默认值。
	plain := promqlParse("up")
	if plain.isAggregationOrFunc || len(plain.aggregationTypes) != 0 || plain.dimensionStrategy != "INHERITED" {
		t.Fatalf("非聚合解析结果 = %+v", plain)
	}
}

func TestMcpPromApplyAggregationMeta(t *testing.T) {
	parsed := promqlParse("avg by (pod) (rate(container_cpu_usage_seconds_total[1m]))")
	r := mcpResultOK("ok", nil)
	r.meta.Put("clusterId", "c1")
	mcpPromApplyAggregationMeta(r, parsed)
	if v, ok := r.meta.Get("policy"); !ok || v != "ALLOW_WITH_SCOPE_CHECK" {
		t.Fatalf("policy = %v", v)
	}
	if v, _ := r.meta.Get("aggregationTypes"); v == nil {
		t.Fatalf("缺 aggregationTypes")
	}
	scope, ok := r.meta.Get("aggregateScope")
	if !ok {
		t.Fatalf("缺 aggregateScope")
	}
	sm, _ := scope.(*orderedmap.Map)
	if sm == nil {
		t.Fatalf("aggregateScope 类型错误: %T", scope)
	}
	if v, _ := sm.Get("dimensionStrategy"); v != "BROADENED" {
		t.Fatalf("dimensionStrategy = %v", v)
	}
	if r.dangerLevel != DangerMedium {
		t.Fatalf("聚合查询 dangerLevel 应为 MEDIUM，实际 %q", r.dangerLevel)
	}

	// 非聚合：不应改写 meta/danger。
	plain := mcpResultOK("ok", nil)
	mcpPromApplyAggregationMeta(plain, promqlParse("up"))
	if _, ok := plain.meta.Get("aggregationTypes"); ok {
		t.Fatalf("非聚合查询不应回填 aggregationTypes")
	}
	if plain.dangerLevel != DangerLow {
		t.Fatalf("非聚合 dangerLevel = %q", plain.dangerLevel)
	}
}
