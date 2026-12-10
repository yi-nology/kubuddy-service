package service

// PromQL 资源解析器 —— 移植原版
// cn.kuboard.mcp.tool.prometheus.PromqlResourceParser（411 行，纯正则实现）。
//
// 用途：H4 —— Prometheus 四工具的 per-query RBAC 需要从 PromQL 里提取
// 资源范围（namespace/pod/deployment/node 标签与聚合维度），授权过滤器
// K8sResourceAuthorityFilter 消费本结构。语义逐条对齐（含原版 quirk：
// 解析不出 metric 时**收敛为聚合 + ns=ALL scope** ⇒ 走集群级判定）。

import (
	"regexp"
	"slices"
	"strings"
)

// 原版 Pattern.compile(x, 2) 的 flag2 = CASE_INSENSITIVE ⇒ Go 用 (?i)。
var (
	promAggCallPat = regexp.MustCompile(
		`(?i)\b(sum|avg|min|max|count|stddev|stdvar|topk|bottomk|quantile|sort|sort_desc|group)\s*(?:by|without)?\s*\(`)
	promFnCallPat = regexp.MustCompile(
		`(?i)\b(rate|increase|irate|delta|deriv|histogram_quantile|predict_linear|holt_winters|(?:sum|avg|min|max|count|stddev|stdvar|last)_over_time|abs|ceil|floor|round|clamp|clamp_min|clamp_max|label_replace|label_join)\s*\(`)
	promByClausePat      = regexp.MustCompile(`(?i)\bby\s*\(([^)]*)\)`)
	promWithoutClausePat = regexp.MustCompile(`(?i)\bwithout\s*\(([^)]*)\)`)
	promMetricPat        = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)\s*(\{([^}]*)\})?.*$`)
	promLabelPat         = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*=\s*"([^"]*)"`)
	promSelectorWithPat  = regexp.MustCompile(`\b([a-zA-Z_:][a-zA-Z0-9_:]*)\s*(\{[^}]*\})`)
	promIdentPat         = regexp.MustCompile(`\b([a-zA-Z_:][a-zA-Z0-9_:]*)\b`)
)

// promNoopConstructors 对齐原版 NOOP_CONSTRUCTORS（命中 ⇒ 不算聚合/函数）。
var promNoopConstructors = map[string]bool{
	"vector": true, "time": true, "pi": true, "timestamp": true,
	"minute": true, "hour": true, "day": true, "week": true,
	"month": true, "year": true,
}

// promDimensionLabels 对齐原版 DIMENSION_LABELS（标签名 → 维度）。
var promDimensionLabels = map[string]string{
	"namespace": "namespace", "pod": "pod", "pod_name": "pod",
	"deployment": "deployment", "node": "node", "instance": "node",
}

// promAggregateScope 对齐原版 AggregateScope record。
type promAggregateScope struct {
	namespaces  []string
	pods        []string
	deployments []string
	nodes       []string
}

// promParsedQuery 对齐原版 ParsedQuery record。
//
// aggregationTypes / dimensionStrategy 原先未搬（上游仅用于日志），但
// prometheus_query(_range) 的**成功响应 meta** 需要回填它们 ⇒ 现已保留。
type promParsedQuery struct {
	labels              map[string]string
	namespaces          []string
	pods                []string
	deployments         []string
	nodes               []string
	isAggregationOrFunc bool
	aggregateScope      *promAggregateScope
	// aggregationTypes 是命中的聚合器/函数名（小写、去重、按出现位置**倒序**）。
	aggregationTypes []string
	// dimensionStrategy 是聚合维度策略（BROADENED/REDUCED/INHERITED/DROPPED）。
	dimensionStrategy string
}

// promPutIfPresent 对齐 putIfPresent：非空才进集合（LinkedHashSet 去重语义）。
func promPutIfPresent(set []string, v string) []string {
	if v == "" || slices.Contains(set, v) {
		return set
	}
	return append(set, v)
}

// promqlParse 对齐 PromqlResourceParser.parse。
//
// 关键语义（与原版逐条一致）：
//   - 空表达式 ⇒ emptyParsed（各集合空、非聚合 ⇒ 授权侧走「无范围」放行）；
//   - 聚合/函数表达式 ⇒ 提取内层 selector 的 metric+labels，再按
//     by/without 子句推导聚合 scope（BROADENED/REDUCED/INHERITED/DROPPED）；
//   - **metric 名为空且表达式非空（解析失败）⇒ 收敛为聚合 + ns={ALL}**
//     （原版 converge-to-cluster-scope quirk，授权侧据此走集群级 nodes get 判定）。
func promqlParse(expression string) *promParsedQuery {
	trimmed := ""
	if expression != "" {
		trimmed = trimSpaceASCII(expression)
	}
	if trimmed == "" {
		return &promParsedQuery{
			labels:         map[string]string{},
			aggregateScope: &promAggregateScope{},
		}
	}

	isAgg := promIsAggregationOrFunction(trimmed)
	metricName := ""
	labels := map[string]string{}
	if isAgg {
		metricName = promExtractInnerSelector(trimmed, labels)
	} else if m := promMetricPat.FindStringSubmatch(trimmed); m != nil && m[1] != "" {
		// FindStringSubmatch 对 ^...$ 全匹配语义等价 Java matches()
		metricName = m[1]
		if len(m) > 3 && m[3] != "" {
			for _, lm := range promLabelPat.FindAllStringSubmatch(m[3], -1) {
				labels[lm[1]] = lm[2]
			}
		}
	}

	var namespaces, pods, deployments, nodes []string
	namespaces = promPutIfPresent(namespaces, labels["namespace"])
	pods = promPutIfPresent(pods, labels["pod"])
	pods = promPutIfPresent(pods, labels["pod_name"])
	deployments = promPutIfPresent(deployments, labels["deployment"])
	nodes = promPutIfPresent(nodes, labels["node"])
	nodes = promPutIfPresent(nodes, labels["instance"])

	unparseable := metricName == ""
	scope := &promAggregateScope{}
	aggregationTypes := []string{}
	strategy := "INHERITED" // 原版默认值（:118）
	if isAgg {
		byLabels := promExtractClauseLabels(trimmed, promByClausePat)
		withoutLabels := promExtractClauseLabels(trimmed, promWithoutClausePat)
		strategy = promResolveDimensionStrategy(byLabels, withoutLabels, trimmed)
		scope = promResolveAggregateScope(namespaces, pods, deployments, nodes, byLabels, withoutLabels, strategy)
		aggregationTypes = promExtractAggregationTypes(trimmed)
	} else if unparseable {
		// 原版：converging to cluster-scope
		isAgg = true
		scope = &promAggregateScope{namespaces: []string{"ALL"}}
		strategy = "DROPPED"
	}

	return &promParsedQuery{
		labels:              labels,
		namespaces:          namespaces,
		pods:                pods,
		deployments:         deployments,
		nodes:               nodes,
		isAggregationOrFunc: isAgg,
		aggregateScope:      scope,
		aggregationTypes:    aggregationTypes,
		dimensionStrategy:   strategy,
	}
}

// promExtractAggregationTypes 对齐 extractAggregationTypes：
// 收集聚合器 + 函数调用（排除 noop 构造器），**按位置倒序**、小写去重。
func promExtractAggregationTypes(expr string) []string {
	matches := promAllMatches(expr) // 已按 start 升序
	out := make([]string, 0, len(matches))
	seen := make(map[string]bool, len(matches))
	for _, matche := range slices.Backward(matches) {
		name := strings.ToLower(matche.name)
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// trimSpaceASCII 对齐 Java String.trim()（只剥 <= U+0020 的首尾字符，
// 与 strings.TrimSpace 对 CJK/不换行空格的处理不同）。
func trimSpaceASCII(s string) string {
	i, j := 0, len(s)
	for i < j && s[i] <= ' ' {
		i++
	}
	for j > i && s[j-1] <= ' ' {
		j--
	}
	return s[i:j]
}

// promIsAggregationOrFunction 对齐 isAggregationOrFunction：
// 两个 (?i) 模式依次 find，命中名不在 noop 构造器表里 ⇒ true。
func promIsAggregationOrFunction(expr string) bool {
	for _, re := range []*regexp.Regexp{promAggCallPat, promFnCallPat} {
		for _, m := range re.FindAllStringSubmatch(expr, -1) {
			if !promNoopConstructors[strings.ToLower(m[1])] {
				return true
			}
		}
	}
	return false
}

// promExtractClauseLabels 对齐 extractClauseLabels：抓 by/without 括号内
// 的标签列表（逗号切分、trim、去空、LinkedHashSet 去重）。
func promExtractClauseLabels(expr string, re *regexp.Regexp) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(expr, -1) {
		for _, label := range splitTopComma(m[1]) {
			t := trimSpaceASCII(label)
			if t == "" {
				continue
			}
			out = promPutIfPresent(out, t)
		}
	}
	return out
}

// splitTopComma 按逗号切分（子句内容是纯标签名列表，无需嵌套处理）。
func splitTopComma(s string) []string {
	return regexp.MustCompile(",").Split(s, -1)
}

// promResolveDimensionStrategy 对齐 resolveDimensionStrategy：
// by ⇒ BROADENED；without ⇒ REDUCED；
// 否则最外层聚合器 ∈ {topk,bottomk,sort,sort_desc,group} ⇒ INHERITED，其余 DROPPED。
func promResolveDimensionStrategy(byLabels, withoutLabels []string, expr string) string {
	if len(byLabels) > 0 {
		return "BROADENED"
	}
	if len(withoutLabels) > 0 {
		return "REDUCED"
	}
	outer := promOutermostAggregator(expr)
	switch outer {
	case "topk", "bottomk", "sort", "sort_desc", "group":
		return "INHERITED"
	}
	return "DROPPED"
}

// promAllMatches 聚合两类调用匹配并按位置升序（对应 allMatches）。
type promMatch struct {
	start int
	name  string
}

func promAllMatches(expr string) []promMatch {
	var out []promMatch
	for _, re := range []*regexp.Regexp{promAggCallPat, promFnCallPat} {
		for _, loc := range re.FindAllStringSubmatchIndex(expr, -1) {
			name := expr[loc[2]:loc[3]]
			if !promNoopConstructors[strings.ToLower(name)] {
				out = append(out, promMatch{start: loc[0], name: name})
			}
		}
	}
	sortPromMatches(out)
	return out
}

func sortPromMatches(ms []promMatch) {
	// 插入排序即可（量级为表达式内调用数）；按 start 升序
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0 && ms[j].start < ms[j-1].start; j-- {
			ms[j], ms[j-1] = ms[j-1], ms[j]
		}
	}
}

// promOutermostAggregator 对齐 outermostAggregator（start 最小者）。
func promOutermostAggregator(expr string) string {
	bestPos := int(^uint(0) >> 1)
	best := ""
	for _, m := range promAllMatches(expr) {
		if m.start < bestPos {
			bestPos = m.start
			best = strings.ToLower(m.name)
		}
	}
	return best
}

// promResolveAggregateScope 对齐 resolveAggregateScope（四策略）。
func promResolveAggregateScope(baseNS, basePods, baseDeps, baseNodes, byLabels, withoutLabels []string, strategy string) *promAggregateScope {
	switch strategy {
	case "INHERITED":
		return &promAggregateScope{
			namespaces: append([]string{}, baseNS...), pods: append([]string{}, basePods...),
			deployments: append([]string{}, baseDeps...), nodes: append([]string{}, baseNodes...),
		}
	case "BROADENED":
		sc := &promAggregateScope{}
		for _, label := range byLabels {
			switch promDimensionOf(label) {
			case "namespace":
				sc.namespaces = promPutIfPresent(sc.namespaces, "ALL")
			case "pod":
				sc.pods = promPutIfPresent(sc.pods, "ALL")
			case "deployment":
				sc.deployments = promPutIfPresent(sc.deployments, "ALL")
			case "node":
				sc.nodes = promPutIfPresent(sc.nodes, "ALL")
			}
		}
		return sc
	case "REDUCED":
		sc := &promAggregateScope{
			namespaces: append([]string{}, baseNS...), pods: append([]string{}, basePods...),
			deployments: append([]string{}, baseDeps...), nodes: append([]string{}, baseNodes...),
		}
		for _, label := range withoutLabels {
			switch promDimensionOf(label) {
			case "namespace":
				sc.namespaces = nil
			case "pod":
				sc.pods = nil
			case "deployment":
				sc.deployments = nil
			case "node":
				sc.nodes = nil
			}
		}
		return sc
	default: // DROPPED
		return &promAggregateScope{}
	}
}

// promDimensionOf 对齐 dimensionOf（大小写不敏感查表，未命中返回 ""）。
func promDimensionOf(label string) string {
	return promDimensionLabels[strings.ToLower(label)]
}

// promExtractInnerSelector 对齐 extractInnerSelector：
// 优先抓最后一个 metric{...}（清空并重建 labels）；没有 selector ⇒
// 取表达式里最后一个标识符。
func promExtractInnerSelector(expr string, labelsOut map[string]string) string {
	metric := ""
	var labelBlock string
	for _, m := range promSelectorWithPat.FindAllStringSubmatch(expr, -1) {
		metric = m[1]
		labelBlock = m[2]
	}
	if metric != "" {
		for k := range labelsOut {
			delete(labelsOut, k)
		}
		for _, lm := range promLabelPat.FindAllStringSubmatch(labelBlock, -1) {
			labelsOut[lm[1]] = lm[2]
		}
		return metric
	}
	last := ""
	for _, m := range promIdentPat.FindAllStringSubmatch(expr, -1) {
		last = m[1]
	}
	return last
}
