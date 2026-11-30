package service

// Prometheus per-query RBAC / 复杂度策略 —— 移植原版
// K8sResourceAuthorityFilter（162 行）+ PrometheusTools 的门序与错误信封。
//
// H4 背景：Go 的四个 Prometheus 工具此前**完全无授权判定** ⇒ 无集群读权限
// 的用户可用 PromQL 拉取全集群 workload/节点指标；rbacPerQuery 原版默认 true。

import (
	"slices"
	"strconv"
	"strings"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------- 配置 ----------

// mcpPromCfg 读 ConfigMcp.prometheus（服务未就绪 ⇒ 字段默认值：
// rbacPerQuery=true、policy=ALLOW_WITH_SCOPE_CHECK、maxScopeExpansion=100）。
func mcpPromCfg() *sysconf.ConfigMcpPrometheus {
	if svc := Current(); svc != nil && svc.Conf != nil {
		if c := svc.Conf.LoadMcp(); c != nil && c.Prometheus != nil {
			return c.Prometheus
		}
	}
	return sysconf.DefaultMcp().Prometheus
}

// ---------- 授权过滤器（K8sResourceAuthorityFilter 移植） ----------

// mcpPromCheckAuthorities 对齐 checkAuthorities：
// parsed==null ⇒ 放行（原版 buildinfo 传 null ⇒ 该门在原版也是空门，照抄）。
func mcpPromCheckAuthorities(authority *authz.Authority, parsed *promParsedQuery, clusterID string) bool {
	if parsed == nil {
		return true
	}
	if parsed.isAggregationOrFunc {
		return mcpPromCheckAggregationAuthorities(authority, parsed, clusterID)
	}
	return mcpPromCheckSimpleAuthorities(authority, parsed, clusterID)
}

// mcpPromCheckAggregationAuthorities 对齐 checkAggregationAuthorities（按策略分派）。
func mcpPromCheckAggregationAuthorities(authority *authz.Authority, parsed *promParsedQuery, clusterID string) bool {
	policy := mcpPromCfg().ComplexQueryPolicy
	switch policy {
	case "REJECT":
		return false
	case "ALLOW_WITH_CLUSTER_SCOPE_ONLY":
		return mcpPromCheckClusterScopeGet(authority, clusterID)
	default: // ALLOW_WITH_SCOPE_CHECK
		return mcpPromCheckAggregationScopeUnion(authority, parsed, clusterID)
	}
}

// mcpPromCheckClusterScopeGet 对齐 checkClusterScopeGet：集群级 nodes get。
func mcpPromCheckClusterScopeGet(authority *authz.Authority, clusterID string) bool {
	return mcpCanK8s(authority, authz.ScopeCluster, "", "nodes", authz.VerbGet, clusterID, "")
}

// mcpPromCheckAggregationScopeUnion 对齐 checkAggregationScopeUnion
// （含原版分支 quirk：scope 全空 / ns 含 ALL ⇒ 退集群级；否则逐 ns 判
// pods/deployments，且「pods 与 deployments 都空」时也判 deployments）。
func mcpPromCheckAggregationScopeUnion(authority *authz.Authority, parsed *promParsedQuery, clusterID string) bool {
	sc := parsed.aggregateScope
	if sc == nil {
		return mcpPromCheckClusterScopeGet(authority, clusterID)
	}
	if len(sc.namespaces) == 0 && len(sc.pods) == 0 && len(sc.deployments) == 0 && len(sc.nodes) == 0 {
		return mcpPromCheckClusterScopeGet(authority, clusterID)
	}
	if promHas(sc.namespaces, "ALL") {
		return mcpPromCheckClusterScopeGet(authority, clusterID)
	}
	for _, ns := range sc.namespaces {
		if len(sc.pods) > 0 &&
			!mcpCanK8s(authority, authz.ScopeNamespace, "", "pods", authz.VerbGet, clusterID, ns) {
			return false
		}
		if len(sc.deployments) > 0 &&
			!mcpCanK8s(authority, authz.ScopeNamespace, "apps", "deployments", authz.VerbGet, clusterID, ns) {
			return false
		}
		if len(sc.pods) == 0 && len(sc.deployments) == 0 &&
			!mcpCanK8s(authority, authz.ScopeNamespace, "apps", "deployments", authz.VerbGet, clusterID, ns) {
			return false
		}
	}
	for range sc.nodes {
		if !mcpPromCheckClusterScopeGet(authority, clusterID) {
			return false
		}
	}
	return true
}

// mcpPromCheckSimpleAuthorities 对齐 checkSimpleAuthorities（逐分支等价）。
func mcpPromCheckSimpleAuthorities(authority *authz.Authority, parsed *promParsedQuery, clusterID string) bool {
	ns := ""
	if len(parsed.namespaces) > 0 {
		ns = parsed.namespaces[0]
	}
	if len(parsed.pods) > 0 && ns != "" &&
		!mcpCanK8s(authority, authz.ScopeNamespace, "", "pods", authz.VerbGet, clusterID, ns) {
		return false
	}
	if len(parsed.deployments) > 0 && ns != "" &&
		!mcpCanK8s(authority, authz.ScopeNamespace, "apps", "deployments", authz.VerbGet, clusterID, ns) {
		return false
	}
	if sts := parsed.labels["statefulset"]; sts != "" && ns != "" &&
		!mcpCanK8s(authority, authz.ScopeNamespace, "apps", "statefulsets", authz.VerbGet, clusterID, ns) {
		return false
	}
	if ds := parsed.labels["daemonset"]; ds != "" && ns != "" &&
		!mcpCanK8s(authority, authz.ScopeNamespace, "apps", "daemonsets", authz.VerbGet, clusterID, ns) {
		return false
	}
	if svc := parsed.labels["service"]; svc != "" && ns != "" &&
		!mcpCanK8s(authority, authz.ScopeNamespace, "", "services", authz.VerbGet, clusterID, ns) {
		return false
	}
	if len(parsed.nodes) == 0 {
		return true
	}
	return mcpPromCheckClusterScopeGet(authority, clusterID)
}

// promHas 判定切片包含（LinkedHashSet.contains 等价）。
func promHas(set []string, v string) bool {
	return slices.Contains(set, v)
}

// ---------- scope 膨胀检查（checkAggregateScopeExpansion 移植） ----------

// mcpPromScopeTooLarge 对齐 checkAggregateScopeExpansion：
// 聚合 scope 的**显式**维度数（排除 "ALL"）任一维超过
// complexQueryMaxScopeExpansion（默认 100）⇒ PROM_SCOPE_TOO_LARGE。
func mcpPromScopeTooLarge(parsed *promParsedQuery, promCfg *sysconf.ConfigMcpPrometheus, clusterID string, loc *serviceLocation) *mcpResult {
	if parsed.aggregateScope == nil {
		return nil
	}
	limit := promCfg.ComplexQueryMaxScopeExpansion
	sc := parsed.aggregateScope
	countExplicit := func(dims []string) int {
		n := 0
		for _, d := range dims {
			if d != "" && d != "ALL" {
				n++
			}
		}
		return n
	}
	nsCount := countExplicit(sc.namespaces)
	podCount := countExplicit(sc.pods)
	deployCount := countExplicit(sc.deployments)
	nodeCount := countExplicit(sc.nodes)
	if nsCount <= limit && podCount <= limit && deployCount <= limit && nodeCount <= limit {
		return nil
	}
	// actual 的键序与 Java LinkedHashMap 插入序一致（namespaces→pods→
	// deployments→nodes）；summary 用 Java Map.toString 形态 {k=v, ...}——
	// Go map 打印序不稳定，手工拼。
	actual := orderedmap.New()
	pairs := make([]string, 0, 4)
	add := func(k string, v int, over bool) {
		if over {
			actual.Put(k, v)
			pairs = append(pairs, k+"="+strconv.Itoa(v))
		}
	}
	add("namespaces", nsCount, nsCount > limit)
	add("pods", podCount, podCount > limit)
	add("deployments", deployCount, deployCount > limit)
	add("nodes", nodeCount, nodeCount > limit)

	r := mcpResultError(
		"Prometheus aggregation query expands to too many dimensions: {"+
			strings.Join(pairs, ", ")+
			"} > limit "+strconv.Itoa(limit)+" (per dimension). "+
			"Increase ConfigMcp.prometheus.complexQueryMaxScopeExpansion or refine the query.",
		nil)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("promUrl", loc.proxyPath)
	r.meta.Put("errorCode", "PROM_SCOPE_TOO_LARGE")
	r.meta.Put("limit", limit)
	r.meta.Put("actual", actual)
	return r
}

// ---------- 错误信封（promAuthFailedResult / promComplexityError 移植） ----------

// mcpPromAuthFailedResult 对齐 promAuthFailedResult：
// meta = {timestamp, clusterId, errorCode:"PROM_AUTH_FAILED"}（无 promUrl）。
func mcpPromAuthFailedResult(clusterID, query string) *mcpResult {
	r := mcpResultError(
		"Forbidden: user has no permission on the requested resources for query: "+query, nil)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("errorCode", "PROM_AUTH_FAILED")
	return r
}

// mcpPromComplexityResult 对齐 promComplexityError（REJECT 策略拒绝）。
func mcpPromComplexityResult(clusterID, query string) *mcpResult {
	r := mcpResultError(
		"Prometheus query rejected: complex PromQL (aggregator/function) detected. "+
			"请简化查询为直接 metric{label=\"value\"} 形态。query="+query, nil)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("errorCode", "PROM_QUERY_ERROR")
	return r
}

// ---------- query/query_range 的门序（executeQueryInternalTracked:282-319 移植） ----------

// mcpPromTrackedGates 依次执行：
//  1. REJECT 策略拒绝聚合查询
//  2. 定位 Prometheus（NOT_FOUND）
//  3. 聚合 scope 膨胀检查（loc.proxyPath 进 meta）
//  4. rbacPerQuery 授权判定
//
// 返回 (nil, loc) 表示放行；(gate, nil) 表示被拦。
func mcpPromTrackedGates(user *auth.User, clusterID, query string) (*mcpResult, *serviceLocation) {
	promCfg := mcpPromCfg()
	parsed := promqlParse(query)
	if parsed.isAggregationOrFunc && promCfg.ComplexQueryPolicy == "REJECT" {
		return mcpPromComplexityResult(clusterID, query), nil
	}
	loc := Current().resolvePrometheusLocation(clusterID)
	if loc == nil {
		return mcpPromNotFoundResult(clusterID), nil
	}
	if parsed.isAggregationOrFunc {
		if too := mcpPromScopeTooLarge(parsed, promCfg, clusterID, loc); too != nil {
			return too, nil
		}
	}
	if promCfg.RBACPerQuery {
		authority, err := mcpAuthority(user)
		if err != nil || !mcpPromCheckAuthorities(authority, parsed, clusterID) {
			return mcpPromAuthFailedResult(clusterID, query), nil
		}
	}
	return nil, loc
}
