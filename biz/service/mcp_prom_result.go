package service

// 原版 PrometheusTools 的结果辅助与归一化胶水。
//
// 契约（逐行对照 PrometheusTools.java:79-98 / 608-760）：
//   - enabled=false ⇒ 固定文案错误结果，meta 为 null；
//   - data = {raw: <Prometheus 原始响应>, normalized: <归一化结果>}；
//   - meta = {timestamp, clusterId, promUrl}，错误结果另加 errorCode；
//   - 瞬时查询超 maxSeriesPerQuery / 范围查询超 maxPointsPerRangeQuery
//     ⇒ success=false + errorCode=PROM_TOO_LARGE + actualSeries/actualPoints。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// mcpPromDisabled 判定 ConfigMcp.prometheus.enabled（缺省 true，原版同款）。
func mcpPromDisabled() bool {
	c := mcpPromCfg()
	return c != nil && !c.Enabled
}

// mcpPromDisabledResult 对齐原 prometheusDisabledResult（meta=null）。
func mcpPromDisabledResult() *mcpResult {
	r := mcpResultError(
		"Prometheus MCP tools are disabled (system config ConfigMcp.prometheus.enabled=false)", nil)
	r.meta = nil
	return r
}

// mcpPromErrorMeta 构造错误类 meta：timestamp → clusterId → errorCode。
func mcpPromErrorMeta(clusterID, code string) *orderedmap.Map {
	m := orderedmap.New()
	m.Put("timestamp", mcpNow())
	m.Put("clusterId", clusterID)
	m.Put("errorCode", code)
	return m
}

// mcpPromUnreachableResult 对齐原 promUnreachableResult。
func mcpPromUnreachableResult(clusterID, message string) *mcpResult {
	r := mcpResultError("Prometheus not reachable: "+message, nil)
	r.meta = mcpPromErrorMeta(clusterID, "PROM_UNREACHABLE")
	return r
}

// mcpPromQueryErrResult 对齐原 promQueryErrorResult。
func mcpPromQueryErrResult(clusterID, message string) *mcpResult {
	r := mcpResultError("Prometheus query error: "+message, nil)
	r.meta = mcpPromErrorMeta(clusterID, "PROM_QUERY_ERROR")
	return r
}

// mcpPromClassifyErr 把底层错误归到原版两类结果：
// 连不上（connection refused / dial tcp / no route）⇒ PROM_UNREACHABLE，
// 其它 ⇒ PROM_QUERY_ERROR（原版按异常类型区分，这里按文案近似）。
func mcpPromClassifyErr(clusterID string, err error) *mcpResult {
	if err == nil {
		return mcpPromQueryErrResult(clusterID, "")
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	for _, needle := range []string{"connection refused", "connectex", "dial tcp", "no route to host"} {
		if strings.Contains(lower, needle) {
			return mcpPromUnreachableResult(clusterID, msg)
		}
	}
	return mcpPromQueryErrResult(clusterID, msg)
}

// mcpPromNormalize 把响应体归一化（原版 responseNormalizer.normalize）。
//
// 入参是已解码的响应体，这里回序列化后交给 normalizePrometheusResponse
// （该实现按 resultType 处理 vector/matrix/scalar/string，与上游一致）。
func mcpPromNormalize(body any) []*orderedmap.Map {
	raw, err := json.Marshal(body)
	if err != nil {
		return []*orderedmap.Map{}
	}
	return normalizePrometheusResponse(raw)
}

// mcpPromNormalizedMap 取响应的 data 作为保序对象（buildinfo 用）；
// 缺失或不是对象 ⇒ 空对象（原版 castToMap 后回落 Map.of()）。
func mcpPromNormalizedMap(body any) *orderedmap.Map {
	empty := orderedmap.New()
	raw, err := json.Marshal(body)
	if err != nil {
		return empty
	}
	decoded, err := decodeJSONPreserveOrder(raw)
	if err != nil {
		return empty
	}
	root, ok := decoded.(*orderedmap.Map)
	if !ok {
		return empty
	}
	dataValue, ok := root.Get("data")
	if !ok {
		return empty
	}
	if m, ok := dataValue.(*orderedmap.Map); ok {
		return m
	}
	return empty
}

// mcpPromStringList 取响应的 data 作为字符串数组（label_values 用）。
func mcpPromStringList(body any) []string {
	out := make([]string, 0, 8)
	m, ok := body.(map[string]any)
	if !ok {
		return out
	}
	items, ok := m["data"].([]any)
	if !ok {
		return out
	}
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// mcpPromLimitResult 构造 PROM_TOO_LARGE（meta 顺序对齐 buildMeta+errorCode+actual*）。
func mcpPromLimitResult(clusterID string, loc *serviceLocation, actual, limit, series int, isRange bool) *mcpResult {
	meta := orderedmap.New()
	meta.Put("timestamp", mcpNow())
	meta.Put("clusterId", clusterID)
	if loc != nil {
		meta.Put("promUrl", loc.proxyPath)
	}
	meta.Put("errorCode", "PROM_TOO_LARGE")
	if isRange {
		meta.Put("actualPoints", actual)
		meta.Put("actualSeries", series)
	} else {
		meta.Put("actualSeries", actual)
	}
	summary := fmt.Sprintf("Prometheus query exceeds max series: %d > %d", actual, limit)
	if isRange {
		summary = fmt.Sprintf("Prometheus query range exceeds max points: %d > %d", actual, limit)
	}
	r := mcpResultError(summary, nil)
	r.meta = meta
	return r
}

// ---------- timeout 透传（原版 parseTimeoutMillis） ----------

// mcpPromTimeoutMillis 把 `timeout` 参数解析成毫秒：
//
//	"500ms" ⇒ 500；"2m" ⇒ 120000；"30s"/"30" ⇒ 30000；缺省/非法 ⇒
//	ConfigMcp.prometheus.queryTimeoutSeconds（默认 30s）。
//
// 与上游 PrometheusTools.parseTimeoutMillis（:543-562）同口径，含「解析失败回落默认值」。
func mcpPromTimeoutMillis(timeout string) int {
	cfg := mcpPromCfg()
	defaultSeconds := 30
	if cfg != nil && cfg.QueryTimeoutSeconds > 0 {
		defaultSeconds = cfg.QueryTimeoutSeconds
	}
	trimmed := strings.ToLower(strings.TrimSpace(timeout))
	if trimmed == "" {
		return defaultSeconds * 1000
	}
	parse := func(s string) (int, bool) {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return 0, false
		}
		return n, true
	}
	switch {
	case strings.HasSuffix(trimmed, "ms"):
		if n, ok := parse(strings.TrimSuffix(trimmed, "ms")); ok {
			return n
		}
	case strings.HasSuffix(trimmed, "m"):
		if n, ok := parse(strings.TrimSuffix(trimmed, "m")); ok {
			return n * 60 * 1000
		}
	case strings.HasSuffix(trimmed, "s"):
		if n, ok := parse(strings.TrimSuffix(trimmed, "s")); ok {
			return n * 1000
		}
	default:
		if n, ok := parse(trimmed); ok {
			return n * 1000
		}
	}
	return defaultSeconds * 1000
}

// mcpPromGetWithTimeout 与 clusterGet 等价，但带 per-request 超时
// （对齐上游 PrometheusHttpClient 的 timeout 传递）。
func mcpPromGetWithTimeout(cli *pkgcluster.Client, path string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		return clusterGet(cli, path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cli.Host+path, nil)
	if err != nil {
		return "", err
	}
	if cli.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cli.BearerToken)
	}
	resp, err := cli.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}
	return string(raw), nil
}

// ---------- 聚合查询成功响应的 meta ----------

// mcpPromPolicyName 取复杂查询策略名（缺省 ALLOW_WITH_SCOPE_CHECK，同上游）。
func mcpPromPolicyName() string {
	if cfg := mcpPromCfg(); cfg != nil && strings.TrimSpace(cfg.ComplexQueryPolicy) != "" {
		return cfg.ComplexQueryPolicy
	}
	return "ALLOW_WITH_SCOPE_CHECK"
}

// mcpPromAggregateScopeMeta 对齐上游 buildAggregateScopeMeta：
// 四个维度集合 + dimensionStrategy（缺 scope 时只给 strategy）。
func mcpPromAggregateScopeMeta(parsed *promParsedQuery) *orderedmap.Map {
	scope := orderedmap.New()
	if parsed != nil && parsed.aggregateScope != nil {
		scope.Put("namespaces", promListOrEmpty(parsed.aggregateScope.namespaces))
		scope.Put("pods", promListOrEmpty(parsed.aggregateScope.pods))
		scope.Put("deployments", promListOrEmpty(parsed.aggregateScope.deployments))
		scope.Put("nodes", promListOrEmpty(parsed.aggregateScope.nodes))
	}
	if parsed != nil && parsed.dimensionStrategy != "" {
		scope.Put("dimensionStrategy", parsed.dimensionStrategy)
	}
	return scope
}

// promListOrEmpty 保证序列化成 [] 而不是 null（上游是 ArrayList）。
func promListOrEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// mcpPromApplyAggregationMeta 在成功结果上回填聚合相关 meta，
// 并把 dangerLevel 抬到 MEDIUM（上游 executeQueryInternal 同一分支）。
func mcpPromApplyAggregationMeta(r *mcpResult, parsed *promParsedQuery) {
	if r == nil || parsed == nil || !parsed.isAggregationOrFunc {
		return
	}
	r.meta.Put("aggregationTypes", promListOrEmpty(parsed.aggregationTypes))
	r.meta.Put("aggregateScope", mcpPromAggregateScopeMeta(parsed))
	r.meta.Put("policy", mcpPromPolicyName())
	r.dangerLevel = DangerMedium
}
