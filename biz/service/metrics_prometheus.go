package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/model/model"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// 集群缓存域里与「监控 / 组件能力」相关的 7 条路由。
//
// 对应原：
//
//	MetricsServerController.nodes/pods/dashboard
//	PrometheusController.location/queryRange
//	IngressControllerRegistryController.listIngressControllers
//	K8sCapabilityController.getCapabilities
func init() {
	Register("MetricsServerController.nodes", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().metricsServerNodes(ctx, c, req)
	})
	Register("MetricsServerController.pods", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().metricsServerPods(ctx, c, req)
	})
	Register("MetricsServerController.dashboard", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().metricsServerDashboard(ctx, c, req)
	})
	Register("PrometheusController.location", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().prometheusLocation(ctx, c, req)
	})
	Register("PrometheusController.queryRange", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().prometheusQueryRange(ctx, c, req)
	})
	Register("IngressControllerRegistryController.listIngressControllers", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listIngressControllers(ctx, c, req)
	})
	Register("K8sCapabilityController.getCapabilities", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getCapabilities(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// MetricsServerController
// ---------------------------------------------------------------------------

// metricsServerNodes 实现 GET .../cluster-cache/metrics-server/nodes。
//
// 对应原 MetricsServerController.nodes：把 metrics-server 的节点用量透传给前端。
func (s *Services) metricsServerNodes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.MetricsServerControllerNodesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	version := s.resolvePreferredVersion(r.ClusterId, "Node")
	path := "/apis/metrics.k8s.io/" + version + "/nodes"
	s.proxyMetricsServer(c, r.ClusterId, path, version)
}

// metricsServerPods 实现 GET .../cluster-cache/metrics-server/pods。
func (s *Services) metricsServerPods(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.MetricsServerControllerPodsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if r.Namespace == "" {
		response.Fail(c, http.StatusBadRequest, "namespace is required for metrics-server pods query")
		return
	}
	version := s.resolvePreferredVersion(r.ClusterId, "Pod")
	path := "/apis/metrics.k8s.io/" + version + "/namespaces/" + r.Namespace + "/pods"
	if r.Name != "" {
		path += "/" + r.Name
	}
	s.proxyMetricsServer(c, r.ClusterId, path, version)
}

// metricsServerDashboard 实现 GET .../cluster-cache/metrics-server/dashboard。
//
// 对应原 MetricsServerController.dashboard：走 kuboard/metrics-scraper 的 30 分钟曲线。
func (s *Services) metricsServerDashboard(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.MetricsServerControllerDashboardReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	targetType := r.TargetType
	if targetType == "" {
		targetType = "pod"
	}
	metric := r.Metric
	if metric == "" {
		metric = "cpu"
	}

	path := "/api/v1/namespaces/kuboard/services/http:metrics-scraper:8000/proxy/api/v1/dashboard"
	if targetType == "node" {
		path += "/nodes/" + r.Name
	} else {
		path += "/namespaces/" + r.Namespace + "/pod-list/" + r.Name
	}
	path += "/metrics/" + metric + "/" + strconv.FormatInt(time.Now().UnixMilli(), 10)

	s.proxyMetricsDashboard(c, r.ClusterId, path, targetType, metric)
}

// proxyMetricsServer 对应原 MetricsServerController.proxy。
func (s *Services) proxyMetricsServer(c *app.RequestContext, clusterID, path, version string) {
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		writeKBError(c, err)
		return
	}
	body, err := clusterGet(cli, path)
	if err != nil {
		response.OK(c, metricsServerError(clusterID, cli.Host+path, err, "metrics-server not installed or metrics.k8s.io not available"))
		return
	}
	var raw any
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		writeKBError(c, newKBError(http.StatusBadGateway, err.Error()))
		return
	}
	out := orderedmap.New().
		Put("clusterId", clusterID).
		Put("apiVersion", version).
		Put("response", raw)
	response.OK(c, out)
}

// proxyMetricsDashboard 对应原 MetricsServerController.proxyDashboard。
func (s *Services) proxyMetricsDashboard(c *app.RequestContext, clusterID, path, targetType, metric string) {
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		writeKBError(c, err)
		return
	}
	body, err := clusterGet(cli, path)
	if err != nil {
		response.OK(c, metricsServerError(clusterID, cli.Host+path, err, "metrics-scraper not installed or dashboard not available"))
		return
	}

	var rawBody struct {
		Items []struct {
			MetricPoints []struct {
				Timestamp string   `json:"timestamp"`
				Value     *float64 `json:"value"`
			} `json:"metricPoints"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &rawBody); err != nil {
		writeKBError(c, newKBError(http.StatusBadGateway,
			"metrics-scraper dashboard returned non-JSON response: "+err.Error()))
		return
	}

	series := make([]*orderedmap.Map, 0)
	for _, item := range rawBody.Items {
		for _, point := range item.MetricPoints {
			if point.Value == nil {
				continue
			}
			value := *point.Value
			if metric == "cpu" {
				value = value / 1000.0
			}
			series = append(series, orderedmap.New().
				Put("metric", orderedmap.New()).
				Put("ts_ms", parseDashboardTimestamp(point.Timestamp)).
				Put("value", value))
		}
	}

	out := orderedmap.New().
		Put("clusterId", clusterID).
		Put("targetType", targetType).
		Put("metric", metric).
		Put("series", series)
	response.OK(c, out)
}

// metricsServerError 把 metrics-server 访问失败映射成原版的错误对象。
//
// 原版返回的是 KuboardResponse.success(errMap) ⇒ HTTP 200，data 为错误对象。
// 网络层失败（ResourceAccessException）的 message 是 I/O 文案（实测原版）。
func metricsServerError(clusterID, url string, err error, notFoundMessage string) *orderedmap.Map {
	code := "MS_QUERY_ERROR"
	message := ""
	e := &apiServerError{}
	if errors.As(err, &e) {
		switch e.status {
		case http.StatusNotFound:
			code = "MS_NOT_FOUND"
			message = notFoundMessage
		case http.StatusForbidden:
			code = "MS_FORBIDDEN"
			message = e.body
		default:
			message = e.body
		}
	} else {
		message = apiIOFailureMessage(clusterID, url, err)
	}
	out := orderedmap.New().
		Put("errorCode", code).
		Put("clusterId", clusterID)
	if message != "" {
		out.Put("message", message)
	}
	return out
}

// parseDashboardTimestamp 解析 metrics-scraper 的时间戳（失败 ⇒ 0）。
func parseDashboardTimestamp(ts string) int64 {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// resolvePreferredVersion 复刻原 MetricsServerController.resolvePreferredVersion。
func (s *Services) resolvePreferredVersion(clusterID, kind string) string {
	feature := strings.ToLower("metrics.k8s.io." + kind)
	entry := s.resolveCapability(clusterID, feature)
	if entry == nil || entry.Value == nil {
		return "v1beta1"
	}
	value := capabilityValueString(entry.Value)
	_, after, ok := strings.CutLast(value, "/")
	if ok {
		version := after
		if version != "" {
			return version
		}
	}
	return "v1beta1"
}

// ---------------------------------------------------------------------------
// PrometheusController
// ---------------------------------------------------------------------------

// prometheusLocation 实现 GET .../cluster-cache/prometheus/location。
//
// 对应原 PrometheusController.location：解析 Prometheus Service 的位置；
// 找不到时返回 **data 为 null**（字段不出现）的成功信封。
func (s *Services) prometheusLocation(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.PrometheusControllerLocationReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	loc := s.resolvePrometheusLocation(r.ClusterId)
	if loc == nil {
		response.OK(c, nil)
		return
	}
	out := orderedmap.New().
		Put("namespace", loc.namespace).
		Put("name", loc.name).
		Put("port", loc.port).
		Put("proxyPath", loc.proxyPath)
	response.OK(c, out)
}

// prometheusQueryRange 实现 GET .../cluster-cache/prometheus/query-range。
func (s *Services) prometheusQueryRange(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.PrometheusControllerQueryRangeReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	loc := s.resolvePrometheusLocation(r.ClusterId)
	if loc == nil {
		out := orderedmap.New().
			Put("errorCode", "PROM_NOT_FOUND").
			Put("clusterId", r.ClusterId)
		response.OK(c, out)
		return
	}
	step := r.Step
	if step == "" {
		step = "60s"
	}

	series, err := s.queryPrometheusRange(loc, r.ClusterId, r.Query, r.Start, r.End, step)
	if err != nil {
		out := orderedmap.New().
			Put("errorCode", "PROM_QUERY_ERROR").
			Put("clusterId", r.ClusterId).
			Put("message", err.Error())
		response.OK(c, out)
		return
	}

	out := orderedmap.New().
		Put("query", r.Query).
		Put("start", r.Start).
		Put("end", r.End).
		Put("step", step).
		Put("series", series)
	response.OK(c, out)
}

// serviceLocation 对应原 cn.kuboard.mcp.tool.prometheus.ServiceLocation。
type serviceLocation struct {
	namespace string
	name      string
	port      string
	proxyPath string
}

// promDiscoveryEntry 是发现结果缓存条目（5min TTL 对齐 orig Caffeine）。
type promDiscoveryEntry struct {
	loc      *serviceLocation
	findings []string
	at       time.Time
}

var (
	promDiscoMu    sync.Mutex
	promDiscoCache = map[string]*promDiscoveryEntry{}
)

// promHeuristicProbe 对齐原 HeuristicProbe。
type promHeuristicProbe struct {
	description string
	byLabel     bool
	selector    string // labelSelector 或 name
}

// promHeuristicProbes 对齐原 HEURISTIC_PROBES（顺序敏感——findings 顺序=契约）。
var promHeuristicProbes = []promHeuristicProbe{
	{description: "K8s Service labelSelector=operated-prometheus=true", byLabel: true, selector: "operated-prometheus=true"},
	{description: "K8s Service fieldSelector=metadata.name=prometheus-operated（跨命名空间）", selector: "prometheus-operated"},
	{description: "K8s Service fieldSelector=metadata.name=prometheus-k8s（跨命名空间）", selector: "prometheus-k8s"},
	{description: "K8s Service fieldSelector=metadata.name=prometheus-kube-prometheus-prometheus（跨命名空间）", selector: "prometheus-kube-prometheus-prometheus"},
	{description: "K8s Service labelSelector=app.kubernetes.io/name=prometheus", byLabel: true, selector: "app.kubernetes.io/name=prometheus"},
	{description: "K8s Service labelSelector=app.kubernetes.io/name=prometheus-operated", byLabel: true, selector: "app.kubernetes.io/name=prometheus-operated"},
}

// resolvePrometheusLocation 按启发式探测链在集群里找 Prometheus Service。
//
// ISSUE-011 对齐原 PrometheusServiceDiscovery.doResolveByHeuristic：逐 probe 查询
// （labelSelector / fieldSelector）、就绪端点校验（endpoints subsets.addresses 非空）、
// findings 逐 probe 追加（✓命中/△命中未就绪/✗未命中/探测异常）、5min 缓存。
func (s *Services) resolvePrometheusLocation(clusterID string) *serviceLocation {
	promDiscoMu.Lock()
	defer promDiscoMu.Unlock()
	if e, ok := promDiscoCache[clusterID]; ok && time.Since(e.at) < 5*time.Minute {
		return e.loc
	}
	loc, findings := s.promDoResolveByHeuristic(clusterID)
	promDiscoCache[clusterID] = &promDiscoveryEntry{loc: loc, findings: findings, at: time.Now()}
	return loc
}

// promDescribeDiscovery 对齐原 describeDiscovery：{override, probes, probeFindings}。
// （mine 无 per-cluster 覆盖配置面 ⇒ override 恒 null。）
func (s *Services) promDescribeDiscovery(clusterID string) (probes []any, findings []any) {
	promDiscoMu.Lock()
	e, ok := promDiscoCache[clusterID]
	promDiscoMu.Unlock()
	if !ok || time.Since(e.at) >= 5*time.Minute {
		s.resolvePrometheusLocation(clusterID)
		promDiscoMu.Lock()
		e = promDiscoCache[clusterID]
		promDiscoMu.Unlock()
	}
	probes = make([]any, 0, len(promHeuristicProbes))
	for _, p := range promHeuristicProbes {
		probes = append(probes, p.description)
	}
	findings = []any{}
	if ok && e != nil {
		for _, f := range e.findings {
			findings = append(findings, f)
		}
	}
	return probes, findings
}

// promDoResolveByHeuristic 执行探测链（orig doResolveByHeuristic + pickReadyCandidate）。
func (s *Services) promDoResolveByHeuristic(clusterID string) (*serviceLocation, []string) {
	var findings []string
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		if len(findings) == 0 {
			findings = append(findings, "探测异常: "+err.Error())
		}
		return nil, findings
	}

	for _, probe := range promHeuristicProbes {
		var path string
		if probe.byLabel {
			path = "/api/v1/services?labelSelector=" + url.QueryEscape(probe.selector)
		} else {
			path = "/api/v1/services?fieldSelector=metadata.name=" + url.QueryEscape(probe.selector)
		}
		cands, err := s.promQueryServiceItems(cli, path)
		if err != nil {
			findings = append(findings, "探测异常: "+err.Error())
			continue
		}
		if len(cands) == 0 {
			findings = append(findings, "✗ 未命中: "+probe.description)
			continue
		}
		for _, cand := range cands {
			if s.promHasReadyEndpoints(cli, cand.namespace, cand.name) {
				findings = append(findings, fmt.Sprintf(
					"✓ 命中 %s/%s（端点就绪，port=%s）: %s", cand.namespace, cand.name, cand.port, probe.description))
				return cand, findings
			}
			findings = append(findings, "△ 命中 "+cand.namespace+"/"+cand.name+" 但端点未就绪")
		}
	}
	return nil, findings
}

// promSvcLocation 是探测到的候选（port 为 string 形态的服务端口）。
type promSvcLocation = *serviceLocation

// promQueryServiceItems 拉取 Service 列表项并转候选（orig buildLocation：取 spec.ports[0].port，缺省 9090）。
func (s *Services) promQueryServiceItems(cli *pkgcluster.Client, path string) ([]promSvcLocation, error) {
	body, err := clusterGet(cli, path)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Items []struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Spec struct {
				Ports []struct {
					Port int `json:"port"`
				} `json:"ports"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return nil, err
	}
	out := make([]promSvcLocation, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		if it.Metadata.Name == "" {
			continue
		}
		port := "9090"
		if len(it.Spec.Ports) > 0 {
			port = strconv.Itoa(it.Spec.Ports[0].Port)
		}
		out = append(out, &serviceLocation{
			namespace: it.Metadata.Namespace,
			name:      it.Metadata.Name,
			port:      port,
			proxyPath: "/api/v1/namespaces/" + it.Metadata.Namespace +
				"/services/" + it.Metadata.Name + ":" + port + "/proxy",
		})
	}
	return out, nil
}

// promHasReadyEndpoints 对齐 orig hasReadyEndpoints：endpoints subsets[].addresses 非空 ⇒ true。
func (s *Services) promHasReadyEndpoints(cli *pkgcluster.Client, namespace, name string) bool {
	body, err := clusterGet(cli, "/api/v1/namespaces/"+namespace+"/endpoints/"+name)
	if err != nil {
		return false
	}
	var parsed struct {
		Subsets []struct {
			Addresses []any `json:"addresses"`
		} `json:"subsets"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return false
	}
	for _, sub := range parsed.Subsets {
		if len(sub.Addresses) > 0 {
			return true
		}
	}
	return false
}

// prometheusQueryRange 调 Prometheus 的 /api/v1/query_range 并归一化结果。
func (s *Services) queryPrometheusRange(loc *serviceLocation, clusterID, query, start, end, step string) ([]*orderedmap.Map, error) {
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		return nil, err
	}
	path := loc.proxyPath + "/api/v1/query_range?query=" + query +
		"&start=" + start + "&end=" + end + "&step=" + step
	body, err := clusterGet(cli, path)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Data struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Values [][]any           `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return nil, err
	}
	out := make([]*orderedmap.Map, 0, len(parsed.Data.Result))
	for _, series := range parsed.Data.Result {
		points := make([]*orderedmap.Map, 0, len(series.Values))
		for _, raw := range series.Values {
			if len(raw) < 2 {
				continue
			}
			ts, _ := raw[0].(float64)
			value, _ := raw[1].(float64)
			points = append(points, orderedmap.New().
				Put("ts", int64(ts)*1000).
				Put("value", value))
		}
		metric := orderedmap.New()
		for k, v := range series.Metric {
			metric.Put(k, v)
		}
		out = append(out, orderedmap.New().
			Put("metric", metric).
			Put("points", points))
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// IngressControllerRegistryController
// ---------------------------------------------------------------------------

// listIngressControllers 实现 GET .../cluster-cache/list-ingress-controllers。
//
// 对应原 IngressControllerRegistryController.listIngressControllers（静态清单）。
func (s *Services) listIngressControllers(ctx context.Context, c *app.RequestContext, req any) {
	list := make([]*cluster.IngressControllerOption, 0, len(ingressControllerOptions))
	for i := range ingressControllerOptions {
		opt := &ingressControllerOptions[i]
		list = append(list, &cluster.IngressControllerOption{
			ControllerName: opt.ControllerName,
			DisplayName:    opt.DisplayName,
			InstallCommand: opt.InstallCommand,
			InstallDocUrl:  opt.InstallDocUrl,
			AvailableCheck: &model.AvailableCheck{
				Kinds:          opt.Kinds,
				NamePatterns:   opt.NamePatterns,
				MatchThreshold: int32(opt.MatchThreshold),
			},
		})
	}
	out := orderedmap.New().Put("controllers", list)
	response.OK(c, out)
}

// ---------------------------------------------------------------------------
// K8sCapabilityController
// ---------------------------------------------------------------------------

// getCapabilities 实现 GET /api/cluster.kuboard.cn/v4/k8s-capability。
//
// 对应原 K8sCapabilityController.getCapabilities。
func (s *Services) getCapabilities(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.K8sCapabilityControllerGetCapabilitiesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	features := defaultCapabilityFeatures
	if strings.TrimSpace(r.Features) != "" {
		features = splitCapabilityFeatures(r.Features)
	}

	// 原版 K8sCapabilityService.resolveCapabilities：集群不存在 ⇒ 404 + code 10001
	var row db.TableCluster
	if err := s.DB.Where("id = ?", r.ClusterId).First(&row).Error; err != nil {
		writeCapabilityError(c, http.StatusNotFound, 10001, "cluster not found: "+r.ClusterId)
		return
	}

	capabilities := orderedmap.New()
	allCached := len(features) > 0
	for _, feature := range features {
		entry, cached := s.cachedCapability(r.ClusterId, feature)
		if !cached {
			entry = s.resolveCapability(r.ClusterId, feature)
			s.putCapabilityCache(r.ClusterId, feature, entry)
		}
		capabilities.Put(feature, capabilityEntryPayload(entry))
	}

	version := s.clusterVersionString(r.ClusterId)
	out := orderedmap.New().
		Put("clusterId", r.ClusterId).
		Put("clusterVersion", version).
		Put("capabilities", capabilities).
		Put("timestamp", response.Now())

	// 原版 KuboardResponse.success(K8sCapabilityResponse) ⇒ 外层信封 {code,data,timestamp}
	envelope := response.Success(out)
	body, err := json.Marshal(envelope)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	shape := response.Shape{
		Status: http.StatusOK,
		CT:     "application/json;charset=UTF-8",
		Vary:   "accept-encoding",
		Body:   body,
		Mode:   response.ModeChunked,
	}
	if allCached {
		shape.Extra = [][2]string{{"X-Cache-Hit", "true"}}
	}
	response.Emit(c, shape)
}

// writeCapabilityError 输出 K8sCapabilityController 自己的异常信封。
//
// 原版：ResponseEntity.status(status).body(KuboardResponse.error(code, message))
// ⇒ HTTP 状态码与 body.code 可以不同（集群不存在时是 404 + 10001）。
func writeCapabilityError(c *app.RequestContext, status, code int, message string) {
	msg := message
	payload := response.Response{Code: code, Message: &msg, Timestamp: response.Now()}
	body, err := json.Marshal(payload)
	if err != nil {
		response.Fail(c, status, message)
		return
	}
	response.Emit(c, response.Shape{
		Status: status,
		CT:     "application/json",
		Vary:   "accept-encoding",
		Body:   body,
		Mode:   response.ModeChunked,
	})
}

// defaultCapabilityFeatures 对应原 K8sCapabilityRegistry.DEFAULT_FEATURES。
var defaultCapabilityFeatures = []string{
	"policy.eviction",
	"flowcontrol.flowschemas",
	"portforward.protocol",
	"pod.ephemeralContainer",
	"helm.binary",
	"storage.readWriteOncePod",
	"admission.psa",
	"apiextensions.crd.v1",
	"service.appProtocol",
	"service.publishNotReadyAddresses",
	"service.sessionAffinityConfig",
	"service.internalTrafficPolicy",
	"service.ipFamilyPolicy",
	"service.loadBalancerClass",
	"service.allocateLoadBalancerNodePorts",
	"service.healthCheckNodePort",
	"service.trafficDistribution",
	"prometheus.installed",
	"statefulset.ordinals",
	"statefulset.pvcRetentionPolicy",
	"daemonset.maxSurge",
	"cronjob.timeZone",
	"job.backoffLimitPerIndex",
	"job.podReplacementPolicy",
	"job.podFailurePolicy",
}

// splitCapabilityFeatures 解析 features 参数（逗号分隔）。
func splitCapabilityFeatures(features string) []string {
	out := make([]string, 0)
	seen := map[string]bool{}
	for part := range strings.SplitSeq(features, ",") {
		name := strings.TrimSpace(part)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// capabilityEntry 对应原 K8sCapabilityEntry。
type capabilityEntry struct {
	Name        string
	Value       any
	Decision    string
	DecisionLog string
}

// capabilityEntryPayload 构造 K8sCapabilityEntry 的 JSON。
func capabilityEntryPayload(e *capabilityEntry) *orderedmap.Map {
	if e == nil {
		return nil
	}
	out := orderedmap.New().
		Put("name", e.Name).
		Put("value", e.Value).
		Put("decision", e.Decision)
	if e.DecisionLog != "" {
		out.Put("decisionLog", e.DecisionLog)
	}
	return out
}

// capabilityValueString 把 capability 的 value 转成字符串。
func capabilityValueString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// capabilityRule 对应原 K8sCapabilityRule。
type capabilityRule struct {
	Name          string
	Intro         string
	Sunset        string
	StaticValue   any
	FallbackValue any
	Bands         []versionBand
}

// versionBand 对应原 VersionBand。
type versionBand struct {
	Intro  string
	Sunset string
	Value  any
}

// UNBOUNDED 对应原 K8sVersion.UNBOUNDED。
const UNBOUNDED = "UNBOUNDED"

// lookupCapabilityRule 查规则表。
func lookupCapabilityRule(name string) *capabilityRule {
	for i := range capabilityRules {
		if capabilityRules[i].Name == name {
			return &capabilityRules[i]
		}
	}
	return nil
}

// clusterVersionString 取集群的 k8s 版本串（对应 getClusterVersionString）。
func (s *Services) clusterVersionString(clusterID string) string {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return ""
	}
	if row.CacheK8sVersion == nil || *row.CacheK8sVersion == "" {
		return ""
	}
	var parsed struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal([]byte(*row.CacheK8sVersion), &parsed); err != nil {
		return ""
	}
	return parsed.GitVersion
}

// resolveCapability 复刻原 K8sCapabilityService.resolveCapability 的可离线部分。
func (s *Services) resolveCapability(clusterID, feature string) *capabilityEntry {
	rule := lookupCapabilityRule(feature)
	if rule == nil {
		return &capabilityEntry{
			Name:        feature,
			Decision:    "FALLBACK_UNAVAILABLE",
			DecisionLog: "no rule found for " + feature,
		}
	}

	versionStr := s.clusterVersionString(clusterID)
	version := parseK8sVersion(versionStr)

	if version == nil || (rule.Intro == "" && len(rule.Bands) == 0) {
		// 没有版本信息 ⇒ 走探测；本机无集群时落到 fallback。
		if group := extractCapabilityAPIGroup(rule.Name); group != "" {
			if preferred, ok := s.preflightPreferredVersion(clusterID, group); ok {
				return &capabilityEntry{
					Name:        rule.Name,
					Value:       preferred,
					Decision:    "PREFERRED_VERSION",
					DecisionLog: "preferredVersion from apiserver: " + preferred,
				}
			}
		}
		return &capabilityEntry{
			Name:        rule.Name,
			Value:       rule.FallbackValue,
			Decision:    "FALLBACK_UNAVAILABLE",
			DecisionLog: "unable to resolve capability for " + feature,
		}
	}

	return resolveCapabilityStaticTable(version, rule)
}

// resolveCapabilityStaticTable 复刻原 resolveWithStaticTable / resolveWithBands。
func resolveCapabilityStaticTable(version *k8sVersion, rule *capabilityRule) *capabilityEntry {
	if len(rule.Bands) > 0 {
		for _, band := range rule.Bands {
			meetsIntro := version.isAtLeast(band.Intro)
			belowSunset := band.Sunset == UNBOUNDED || version.compareTo(band.Sunset) < 0
			if meetsIntro && belowSunset {
				return &capabilityEntry{
					Name:        rule.Name,
					Value:       band.Value,
					Decision:    "STATIC_TABLE",
					DecisionLog: "bands match: " + version.original + " in [" + band.Intro + ", " + band.Sunset + ") → " + capabilityValueString(band.Value),
				}
			}
		}
		return &capabilityEntry{
			Name:        rule.Name,
			Value:       rule.FallbackValue,
			Decision:    "STATIC_TABLE",
			DecisionLog: "bands match: " + version.original + " not in any band → fallback",
		}
	}

	meetsIntro := version.isAtLeast(rule.Intro)
	pastSunset := rule.Sunset != "" && rule.Sunset != UNBOUNDED && version.isAtLeast(rule.Sunset)
	if meetsIntro && !pastSunset {
		return &capabilityEntry{
			Name:        rule.Name,
			Value:       rule.StaticValue,
			Decision:    "STATIC_TABLE",
			DecisionLog: "gitVersion '" + version.original + "' >= '" + rule.Intro + "'",
		}
	}
	return &capabilityEntry{
		Name:        rule.Name,
		Value:       rule.FallbackValue,
		Decision:    "STATIC_TABLE",
		DecisionLog: "gitVersion '" + version.original + "' < '" + rule.Intro + "'",
	}
}

// preflightPreferredVersion 调 apiserver /apis/ 找 preferredVersion。
func (s *Services) preflightPreferredVersion(clusterID, apiGroup string) (string, bool) {
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		return "", false
	}
	body, err := clusterGet(cli, "/apis/")
	if err != nil {
		return "", false
	}
	var parsed struct {
		Groups []struct {
			Name             string `json:"name"`
			PreferredVersion struct {
				GroupVersion string `json:"groupVersion"`
			} `json:"preferredVersion"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return "", false
	}
	for _, g := range parsed.Groups {
		if g.Name == apiGroup && g.PreferredVersion.GroupVersion != "" {
			return g.PreferredVersion.GroupVersion, true
		}
	}
	return "", false
}

// extractCapabilityAPIGroup 复刻原 K8sCapabilityService.extractApiGroup。
func extractCapabilityAPIGroup(feature string) string {
	parts := strings.Split(feature, ".")
	if len(parts) == 0 {
		return ""
	}
	switch parts[0] {
	case "policy":
		return "policy"
	case "flowcontrol":
		return "flowcontrol.apiserver.k8s.io"
	case "portforward":
		return ""
	default:
		return parts[0]
	}
}

// k8sVersion 对应原 cn.kuboard.cluster.K8sVersion。
type k8sVersion struct {
	major    int
	minor    int
	original string
}

// parseK8sVersion 解析版本串（失败 ⇒ nil）。
func parseK8sVersion(s string) *k8sVersion {
	if s == "" {
		return nil
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	parts := strings.Split(clean, ".")
	if len(parts) < 2 {
		return nil
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return nil
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return nil
	}
	return &k8sVersion{major: major, minor: minor, original: s}
}

// isAtLeast 判断版本是否 ≥ other。
func (v *k8sVersion) isAtLeast(other string) bool {
	o := parseK8sVersion(other)
	if o == nil {
		return false
	}
	return v.compareTo(other) >= 0
}

// compareTo 比较两个版本。
func (v *k8sVersion) compareTo(other string) int {
	o := parseK8sVersion(other)
	if o == nil {
		return -1
	}
	if v.major != o.major {
		return v.major - o.major
	}
	return v.minor - o.minor
}

// capabilityRules 是原 K8sCapabilityRegistry 的规则表（逐条转写）。
var capabilityRules = []capabilityRule{
	{
		Name:          "policy.eviction",
		Intro:         "v1.25",
		Sunset:        UNBOUNDED,
		StaticValue:   "policy/v1",
		FallbackValue: "policy/v1beta1",
	},
	{
		Name:          "pod.ephemeralContainer",
		Intro:         "v1.23",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "discovery.k8s.io.endpointslice",
		Intro:         "v1.21",
		Sunset:        UNBOUNDED,
		StaticValue:   "discovery.k8s.io/v1",
		FallbackValue: "",
	},
	{
		Name:          "metrics.k8s.io.node",
		Intro:         "v1.8",
		Sunset:        UNBOUNDED,
		StaticValue:   "metrics.k8s.io/v1beta1",
		FallbackValue: "metrics.k8s.io/v1beta1",
	},
	{
		Name:          "metrics.k8s.io.pod",
		Intro:         "v1.8",
		Sunset:        UNBOUNDED,
		StaticValue:   "metrics.k8s.io/v1beta1",
		FallbackValue: "metrics.k8s.io/v1beta1",
	},
	{
		Name:          "flowcontrol.flowschemas",
		Intro:         "v1.30",
		Sunset:        UNBOUNDED,
		StaticValue:   "flowcontrol.apiserver.k8s.io/v1",
		FallbackValue: "flowcontrol.apiserver.k8s.io/v1beta2",
	},
	{
		Name:          "portforward.protocol",
		Intro:         "v1.32",
		Sunset:        UNBOUNDED,
		StaticValue:   "websocket",
		FallbackValue: "spdy",
	},
	{
		Name:          "prometheus.installed",
		Intro:         UNBOUNDED,
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: true,
	},
	{
		Name:          "metrics.server.installed",
		Intro:         UNBOUNDED,
		Sunset:        UNBOUNDED,
		StaticValue:   false,
		FallbackValue: false,
	},
	{
		Name:          "helm.binary",
		Intro:         "v1.0",
		Sunset:        "v1.25",
		StaticValue:   nil,
		FallbackValue: "helm-3.16",
		Bands: []versionBand{
			{Intro: "v1.0", Sunset: "v1.25", Value: "helm-3.13"},
			{Intro: "v1.25", Sunset: "v1.30", Value: "helm-3.16"},
			{Intro: "v1.30", Sunset: UNBOUNDED, Value: "helm-3.18"},
		},
	},
	{
		Name:          "dra.enabled",
		Intro:         "v1.28",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "scheduling.podschedulingreadiness",
		Intro:         "v1.26",
		Sunset:        "v1.30",
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "admission.vap.enabled",
		Intro:         "v1.30",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "runtimeclass.scheduling.ga",
		Intro:         "v1.27",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "storage.readWriteOncePod",
		Intro:         "v1.34",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "admission.psa",
		Intro:         "v1.25",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "apiextensions.crd.v1",
		Intro:         "v1.16",
		Sunset:        UNBOUNDED,
		StaticValue:   "apiextensions.k8s.io/v1",
		FallbackValue: "apiextensions.k8s.io/v1beta1",
	},
	{
		Name:          "service.appProtocol",
		Intro:         "v1.20",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.publishNotReadyAddresses",
		Intro:         "v1.11",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.sessionAffinityConfig",
		Intro:         "v1.6",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.internalTrafficPolicy",
		Intro:         "v1.22",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.ipFamilyPolicy",
		Intro:         "v1.21",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.loadBalancerClass",
		Intro:         "v1.24",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.allocateLoadBalancerNodePorts",
		Intro:         "v1.24",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.healthCheckNodePort",
		Intro:         "v1.8",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "service.trafficDistribution",
		Intro:         "v1.31",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "networkpolicy.ipBlockExceptCidrs",
		Intro:         "v1.25",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "terminal.protocol.closeFrame",
		Intro:         "v1.29",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "statefulset.ordinals",
		Intro:         "v1.27",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "statefulset.pvcRetentionPolicy",
		Intro:         "v1.27",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "daemonset.maxSurge",
		Intro:         "v1.22",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "cronjob.timeZone",
		Intro:         "v1.27",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "job.backoffLimitPerIndex",
		Intro:         "v1.28",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "job.podReplacementPolicy",
		Intro:         "v1.28",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
	{
		Name:          "job.podFailurePolicy",
		Intro:         "v1.31",
		Sunset:        UNBOUNDED,
		StaticValue:   true,
		FallbackValue: false,
	},
}

// capabilityCacheStore 复刻原 K8sCapabilityCache 的条目缓存。
var capabilityCacheStore sync.Map

// cachedCapability 取缓存的 capability 条目。
func (s *Services) cachedCapability(clusterID, feature string) (*capabilityEntry, bool) {
	key := clusterID + "|" + feature
	if v, ok := capabilityCacheStore.Load(key); ok {
		if entry, ok := v.(*capabilityEntry); ok {
			return entry, true
		}
	}
	return nil, false
}

// putCapabilityCache 写入 capability 条目缓存。
func (s *Services) putCapabilityCache(clusterID, feature string, entry *capabilityEntry) {
	capabilityCacheStore.Store(clusterID+"|"+feature, entry)
}
