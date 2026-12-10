package service

// MCP diagnose_workload（对应原版 cn.kuboard.mcp.tool.DiagnoseTools 与
// cn.kuboard.mcp.tool.diagnose.*）。
//
// 语义（上游 DiagnoseTools.java:79-139）：
//   - 必填校验：clusterId / namespace / name 缺一即 "invalid argument: X is required"；
//   - 逐类找 workload（deployments / statefulsets / daemonsets）：
//     一个都没授权 ⇒ "Forbidden: user has no list permission on workloads in <c>/<ns>"；
//     授权了但没找到 ⇒ "workload not found: <name> in <c>/<ns> (checked deployments / statefulsets / daemonsets)"；
//   - 汇总四类证据：Pod 明细 / Event / 审计变更史 / Prometheus 指标；
//     某类拿不到 ⇒ 记一条 evidenceGap（**不是**失败，工具仍 success=true）；
//   - 输出「结论 + 证据链」：target / state / findings / evidenceGaps。
//
// 判定规则与文案逐字对齐上游 DiagnoseConclusionMapper（9 条规则）。

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------- 常量（对应上游 DiagnoseTools / DiagnoseEvidenceAssembler） ----------

const (
	// diagnoseDefaultLookbackMinutes 是回溯窗口默认值（DiagnoseTools.java:35）。
	diagnoseDefaultLookbackMinutes = 60
	// diagnoseMaxLookbackMinutes 是回溯窗口上限（DiagnoseTools.java:36）。
	diagnoseMaxLookbackMinutes = 1440
	// diagnoseDefaultMaxFindings 是结论条数默认值（DiagnoseTools.java:37）。
	diagnoseDefaultMaxFindings = 20
	// diagnoseMaxFindings 是结论条数上限（DiagnoseTools.java:38）。
	diagnoseMaxFindings = 100
	// diagnoseMaxPods 是 Pod 证据条数上限（DiagnoseEvidenceAssembler.java:42）。
	diagnoseMaxPods = 200
	// diagnoseMaxEvents 是 Event 证据条数上限（:43）。
	diagnoseMaxEvents = 100
	// diagnoseMaxAuditEvents 是审计事件条数上限（:44）。
	diagnoseMaxAuditEvents = 50
	// diagnoseMaxMetricQueries 是 PromQL 条数上限（:45）。
	diagnoseMaxMetricQueries = 20
	// diagnoseMaxMetricSamples 是指标采样条数上限（:46）。
	diagnoseMaxMetricSamples = 100
	// diagnoseTimeout 是单次诊断的总预算（:47，15s）。
	diagnoseTimeout = 15 * time.Second
)

// diagnoseWorkloadKinds 是上游 WORKLOAD_KINDS（DiagnoseTools.java:39-41）。
var diagnoseWorkloadKinds = []string{"deployments", "statefulsets", "daemonsets"}

func init() {
	RegisterMCPHandler("diagnose_workload", mcpDiagnoseWorkload)
}

// ---------- 工具入口 ----------

// mcpDiagnoseWorkload 实现 diagnose_workload。
func mcpDiagnoseWorkload(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	startedAt := time.Now()

	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	if strings.TrimSpace(clusterID) == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if strings.TrimSpace(namespace) == "" {
		return mcpToolContent(mcpResultError("invalid argument: namespace is required", nil)), nil
	}
	if strings.TrimSpace(name) == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}

	lookback := diagnoseNormalizeLookback(mcpArgInt(args, "lookbackMinutes", 0))
	maxFindings := diagnoseNormalizeMaxFindings(mcpArgInt(args, "maxFindings", 0))
	metrics := mcpStringList(args, "metrics")
	baselines := mcpFloatList(args, "metricBaselines")

	workload, resource, forbidden, failure := diagnoseResolveWorkload(user, clusterID, namespace, name)
	if forbidden {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no list permission on workloads in "+clusterID+"/"+namespace, nil)), nil
	}
	if failure != "" {
		return mcpToolContent(mcpResultError(failure, nil)), nil
	}

	canReadPods := diagnoseCanList(user, "", "pods", clusterID, namespace)
	canReadEvents := diagnoseCanList(user, "", "events", clusterID, namespace)

	deadline := time.Now().Add(diagnoseTimeout)
	facts := diagnoseFacts{
		workload:    workload,
		canReadPods: canReadPods,
		canReadEve:  canReadEvents,
	}
	gaps := &diagnoseGapSet{seen: map[string]bool{}}

	facts.pods = diagnoseLoadPods(clusterID, namespace, workload, canReadPods, deadline, gaps)
	facts.events = diagnoseLoadEvents(clusterID, namespace, lookback, canReadEvents, deadline, gaps)
	facts.audits = diagnoseLoadAudits(clusterID, namespace, resource, name, lookback, deadline, gaps)
	facts.samples = diagnoseLoadMetrics(user, clusterID, metrics, baselines, deadline, gaps)

	findings := diagnoseMapFindings(facts, maxFindings)

	// target（上游 DiagnoseTarget，DiagnoseEvidenceAssembler.java:84-92）
	target := orderedmap.New()
	target.Put("clusterId", clusterID)
	target.Put("namespace", namespace)
	target.Put("apiGroup", "apps")
	target.Put("resource", resource)
	target.Put("name", name)
	target.Put("uid", diagnoseStringOrNil(diagnoseValueAt(workload, "metadata", "uid")))
	target.Put("observedAt", mcpNow())

	state := diagnoseMapState(workload)

	report := orderedmap.New()
	report.Put("target", target)
	report.Put("state", state)
	report.Put("findings", findings)
	report.Put("evidenceGaps", gaps.list())

	summary := diagnoseBuildSummary(name, findings, gaps.list())

	meta := orderedmap.New()
	meta.Put("timestamp", mcpNow())
	meta.Put("durationMs", time.Since(startedAt).Milliseconds())
	meta.Put("clusterId", clusterID)
	meta.Put("namespace", namespace)
	meta.Put("resource", resource)
	meta.Put("lookbackMinutes", lookback)
	meta.Put("findingCount", len(findings))
	meta.Put("evidenceGapCount", len(gaps.list()))
	meta.Put("degraded", len(gaps.list()) > 0)

	r := mcpResultOK(summary, report)
	r.meta = meta
	return mcpToolContent(r), nil
}

// diagnoseBuildSummary 构造 summary（对应 DiagnoseTools.buildSummary，:234-250）。
func diagnoseBuildSummary(name string, findings []any, gapList []any) string {
	var sb strings.Builder
	if len(findings) == 0 {
		sb.WriteString("工作负载 ")
		sb.WriteString(name)
		sb.WriteString(" 未发现明显异常")
	} else {
		codes := make([]string, 0, 4)
		seen := map[string]bool{}
		for _, f := range findings {
			item, ok := f.(*orderedmap.Map)
			if !ok {
				continue
			}
			code, _ := item.Get("code")
			s, _ := code.(string)
			if seen[s] {
				continue
			}
			seen[s] = true
			codes = append(codes, s)
			if len(codes) >= 4 {
				break
			}
		}
		sb.WriteString("工作负载 ")
		sb.WriteString(name)
		sb.WriteString(" 发现 ")
		sb.WriteString(strconv.Itoa(len(findings)))
		sb.WriteString(" 项异常（")
		sb.WriteString(strings.Join(codes, ", "))
		sb.WriteString("）")
	}
	if len(gapList) > 0 {
		sources := make([]string, 0, len(gapList))
		seen := map[string]bool{}
		for _, g := range gapList {
			item, ok := g.(*orderedmap.Map)
			if !ok {
				continue
			}
			src, _ := item.Get("source")
			s, _ := src.(string)
			if seen[s] {
				continue
			}
			seen[s] = true
			sources = append(sources, s)
		}
		sb.WriteString("；部分证据缺失：")
		sb.WriteString(strings.Join(sources, "/"))
	}
	return sb.String()
}

// ---------- 工作负载解析 ----------

// diagnoseResolveWorkload 定位 workload（对应 DiagnoseTools.resolveWorkload，:141-170）。
func diagnoseResolveWorkload(user *auth.User, clusterID, namespace, name string) (
	workload map[string]any, resource string, forbidden bool, failure string) {
	anyAuthorized := false
	for _, kind := range diagnoseWorkloadKinds {
		if !diagnoseCanList(user, "apps", kind, clusterID, namespace) {
			continue
		}
		anyAuthorized = true
		obj, err := diagnoseFindWorkload(clusterID, namespace, kind, name)
		if err != nil {
			failure = "failed to read workload " + name + ": " + err.Error()
			continue
		}
		if obj != nil {
			return obj, kind, false, ""
		}
	}
	if !anyAuthorized {
		return nil, "", true, ""
	}
	if failure != "" {
		return nil, "", false, failure
	}
	return nil, "", false, "workload not found: " + name + " in " + clusterID + "/" +
		namespace + " (checked deployments / statefulsets / daemonsets)"
}

// diagnoseFindWorkload 先查集群缓存，再直查 apiserver
// （对应 DiagnoseTools.findWorkload，:172-175）。
func diagnoseFindWorkload(clusterID, namespace, resource, name string) (map[string]any, error) {
	if obj := diagnoseWorkloadFromCache(clusterID, namespace, resource, name); obj != nil {
		return obj, nil
	}
	return diagnoseWorkloadDirect(clusterID, namespace, resource, name)
}

// diagnoseWorkloadFromCache 从集群同步缓存里取 workload。
func diagnoseWorkloadFromCache(clusterID, namespace, resource, name string) map[string]any {
	var rows []db.TableClusterSyncData
	q := Current().DB.
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ? AND k8s_name = ?",
			clusterID, "apps", resource, name)
	if namespace != "" {
		q = q.Where("k8s_namespace = ?", namespace)
	}
	if err := q.Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil
	}
	if rows[0].K8sObjectContent == nil || *rows[0].K8sObjectContent == "" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(*rows[0].K8sObjectContent), &obj); err != nil {
		return nil
	}
	return obj
}

// diagnoseWorkloadDirect 直查 apiserver。
func diagnoseWorkloadDirect(clusterID, namespace, resource, name string) (map[string]any, error) {
	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return nil, err
	}
	raw, err := mcpApiserverGet(cl,
		"/apis/apps/v1/namespaces/"+namespace+"/"+resource+"/"+name)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return nil, err
	}
	return obj, nil
}

// diagnoseCanList 判定 namespace 作用域下的 list 权限
// （对应 DiagnoseTools.checkAuthority，:266-270）。
func diagnoseCanList(user *auth.User, apiGroup, resource, clusterID, namespace string) bool {
	authority, err := mcpAuthority(user)
	if err != nil {
		return false
	}
	return mcpCanK8s(authority, authz.ScopeNamespace, apiGroup, resource,
		authz.VerbList, clusterID, namespace)
}

// ---------- 证据收集 ----------

// diagnoseFacts 是一次诊断的事实集合（对应上游 DiagnoseFacts）。
type diagnoseFacts struct {
	workload    map[string]any
	pods        []map[string]any
	events      []map[string]any
	audits      []map[string]any
	samples     []diagnoseMetricSample
	canReadPods bool
	canReadEve  bool
}

// diagnoseMetricSample 对应上游 DiagnoseMetricSample。
type diagnoseMetricSample struct {
	query    string
	metric   map[string]any
	value    float64
	tsMs     int64
	baseline *float64
}

// diagnoseGapSet 收集证据缺口（上游 addGap：同 source+reason 只记一次）。
type diagnoseGapSet struct {
	seen  map[string]bool
	items []any
}

func (g *diagnoseGapSet) add(source, reason, impact string) {
	key := source + "|" + reason
	if g.seen[key] {
		return
	}
	g.seen[key] = true
	item := orderedmap.New()
	item.Put("source", source)
	item.Put("reason", reason)
	item.Put("impact", impact)
	g.items = append(g.items, item)
}

func (g *diagnoseGapSet) list() []any {
	if g.items == nil {
		return []any{}
	}
	return g.items
}

// diagnoseLoadPods 收集 Pod 证据（对应 DiagnoseEvidenceAssembler.loadPods，:114-176）。
func diagnoseLoadPods(clusterID, namespace string, workload map[string]any,
	canRead bool, deadline time.Time, gaps *diagnoseGapSet) []map[string]any {
	if !canRead {
		gaps.add("pod", "无 pods list 权限，跳过 Pod 证据", "无法判断 Pod 级故障")
		return nil
	}
	if time.Now().After(deadline) {
		gaps.add("pod", "诊断超出 15s 预算，Pod 证据缺失", "无法判断 Pod 级故障")
		return nil
	}
	pods, err := diagnoseListPods(clusterID, namespace)
	if err != nil {
		gaps.add("pod", "直查 Pod 列表失败: "+err.Error(), "Pod 证据可能不完整")
		return nil
	}
	filtered := diagnoseFilterPods(pods, workload)
	if len(filtered) > diagnoseMaxPods {
		gaps.add("pod", "Pod 数量超过上限 200，已截断", "超出部分的 Pod 未参与诊断")
		filtered = filtered[:diagnoseMaxPods]
	}
	return filtered
}

// diagnoseListPods 列 namespace 下的 Pod。
func diagnoseListPods(clusterID, namespace string) ([]map[string]any, error) {
	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return nil, err
	}
	raw, err := mcpApiserverGet(cl, "/api/v1/namespaces/"+namespace+"/pods")
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		return nil, err
	}
	items, _ := body["items"].([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// diagnoseFilterPods 按 owner UID / selector 过滤 Pod
// （对应 DiagnoseEvidenceAssembler.filterPods，:218-241）。
func diagnoseFilterPods(pods []map[string]any, workload map[string]any) []map[string]any {
	workloadUID := diagnoseStringAt(workload, "metadata", "uid")
	selector := diagnoseMapAt(workload, "spec", "selector")
	matched := make([]map[string]any, 0, len(pods))
	for _, pod := range pods {
		if diagnoseHasOwnerUID(pod, workloadUID) || diagnoseMatchesSelector(pod, selector) {
			matched = append(matched, pod)
		}
	}
	return matched
}

// diagnoseHasOwnerUID 判定 Pod 是否由该 workload 拥有。
func diagnoseHasOwnerUID(pod map[string]any, workloadUID string) bool {
	if workloadUID == "" {
		return false
	}
	for _, owner := range diagnoseMapList(diagnoseValueAt(pod, "metadata", "ownerReferences")) {
		if diagnoseStringAt(owner, "uid") == workloadUID {
			return true
		}
	}
	return false
}

// diagnoseMatchesSelector 判定 Pod 是否命中 workload 的 selector
// （对应 DiagnoseEvidenceAssembler.matchesSelector，:243-268）。
func diagnoseMatchesSelector(pod map[string]any, selector map[string]any) bool {
	labels := diagnoseMapAt(pod, "metadata", "labels")
	if labels == nil || selector == nil || len(selector) == 0 {
		return false
	}
	matchLabels := diagnoseMapAt(selector, "matchLabels")
	for k, v := range matchLabels {
		if diagnoseStringAt(labels, k) != fmt.Sprint(v) {
			return false
		}
	}
	expressions := diagnoseMapList(diagnoseValueAt(selector, "matchExpressions"))
	for _, expr := range expressions {
		if !diagnoseMatchesExpression(labels, expr) {
			return false
		}
	}
	return matchLabels != nil || len(expressions) > 0
}

// diagnoseMatchesExpression 判定一条 matchExpression
// （对应 DiagnoseEvidenceAssembler.matchesExpression，:270-292）。
func diagnoseMatchesExpression(labels map[string]any, expression map[string]any) bool {
	key := diagnoseStringAt(expression, "key")
	operator := diagnoseStringAt(expression, "operator")
	values := diagnoseListAt(expression, "values")
	actual := ""
	if labels != nil {
		actual = diagnoseStringAt(labels, key)
	}
	switch operator {
	case "In":
		for _, v := range values {
			if fmt.Sprint(v) == actual {
				return true
			}
		}
		return false
	case "NotIn":
		for _, v := range values {
			if fmt.Sprint(v) == actual {
				return false
			}
		}
		return true
	case "Exists":
		return actual != ""
	case "DoesNotExist":
		return actual == ""
	default:
		return true
	}
}

// diagnoseLoadEvents 收集 Event 证据（对应 DiagnoseEvidenceAssembler.loadEvents，:294-380）。
func diagnoseLoadEvents(clusterID, namespace string, lookback int, canRead bool,
	deadline time.Time, gaps *diagnoseGapSet) []map[string]any {
	if !canRead {
		gaps.add("event", "无 events list 权限，跳过 Event 证据",
			"无法确认调度失败 / 镜像拉取失败 / 重启退避等事件")
		return nil
	}
	if time.Now().After(deadline) {
		gaps.add("event", "诊断超出 15s 预算，Event 证据缺失", "无法确认调度 / 镜像 / 重启类事件")
		return nil
	}
	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		gaps.add("event", "直查 Event 失败: "+err.Error(), "Event 证据可能不完整")
		return nil
	}
	raw, err := mcpApiserverGet(cl, "/api/v1/namespaces/"+namespace+"/events")
	if err != nil {
		gaps.add("event", "直查 Event 失败: "+err.Error(), "Event 证据可能不完整")
		return nil
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		gaps.add("event", "直查 Event 失败: "+err.Error(), "Event 证据可能不完整")
		return nil
	}
	items, _ := body["items"].([]any)
	start := time.Now().Add(-time.Duration(lookback) * time.Minute)
	events := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ts := diagnoseEventTimestamp(m)
		if ts != nil && ts.Before(start) {
			continue
		}
		events = append(events, m)
	}
	if len(events) > diagnoseMaxEvents {
		gaps.add("event", "Event 数量超过上限 100，已截断", "超出部分的事件未参与诊断")
		events = events[:diagnoseMaxEvents]
	}
	return events
}

// diagnoseLoadAudits 收集审计变更史（对应 DiagnoseEvidenceAssembler.loadAuditEvents，:382-450）。
func diagnoseLoadAudits(clusterID, namespace, resource, name string, lookback int,
	deadline time.Time, gaps *diagnoseGapSet) []map[string]any {
	if time.Now().After(deadline) {
		gaps.add("audit", "诊断超出 15s 预算，审计变更史缺失", "无法判断近期是否有人或 agent 修改过该对象")
		return nil
	}
	start := time.Now().Add(-time.Duration(lookback) * time.Minute)
	table := db.AuditEventTableName(start)
	if !Current().auditTableExists(table) {
		return nil
	}
	var rows []db.TableAuditEvent
	q := Current().DB.Table(table).
		Where("cluster_id = ?", clusterID).
		Where("namespace = ?", namespace).
		Where("api_group = ?", "apps").
		Where("resource = ?", resource).
		Where("instance = ?", name).
		Where("verb IN ?", []string{"create", "update", "delete"}).
		Where("req_time >= ?", start).
		Order("req_time DESC").
		Limit(diagnoseMaxAuditEvents)
	if err := q.Find(&rows).Error; err != nil {
		gaps.add("audit", "读取审计变更史失败: "+err.Error(), "无法判断近期是否有人或 agent 修改过该对象")
		return nil
	}
	out := make([]map[string]any, 0, len(rows))
	for i := range rows {
		item := map[string]any{
			"name":       rows[i].ID,
			"verb":       derefStr(rows[i].Verb),
			"method":     derefStr(rows[i].Method),
			"userName":   derefStr(rows[i].UserName),
			"clientKind": derefStr(rows[i].ClientKind),
			"clientName": derefStr(rows[i].ClientName),
			"resource":   derefStr(rows[i].Resource),
			"apiGroup":   derefStr(rows[i].APIGroup),
		}
		if rows[i].ReqTime != nil {
			item["occurredAt"] = rows[i].ReqTime.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
		}
		out = append(out, item)
	}
	return out
}

// diagnoseLoadMetrics 收集指标样本（对应 DiagnoseEvidenceAssembler.loadMetrics，:452-524）。
func diagnoseLoadMetrics(user *auth.User, clusterID string, queries []string,
	baselines []float64, deadline time.Time, gaps *diagnoseGapSet) []diagnoseMetricSample {
	if len(queries) == 0 {
		return nil
	}
	if len(queries) > diagnoseMaxMetricQueries {
		gaps.add("metric", "PromQL 查询数量超过上限 20，已截断", "超出部分的指标未参与诊断")
		queries = queries[:diagnoseMaxMetricQueries]
	}
	samples := make([]diagnoseMetricSample, 0, len(queries))
	for i, query := range queries {
		if strings.TrimSpace(query) == "" {
			continue
		}
		if time.Now().After(deadline) {
			gaps.add("metric", "诊断超出 15s 预算，指标证据缺失", "无法确认资源占用趋势")
			return samples
		}
		var baseline *float64
		if i < len(baselines) {
			b := baselines[i]
			baseline = &b
		}
		series, promErr := diagnoseQueryPrometheus(user, clusterID, query)
		if promErr != nil {
			// 与上游 addMetricGap 一致：查询失败记一条 metric 缺口后继续下一条。
			gaps.add("metric", diagnoseMetricGapReason(promErr), "无法确认资源占用趋势")
			continue
		}
		for _, series := range series {
			if len(samples) >= diagnoseMaxMetricSamples {
				gaps.add("metric", "指标采样数量超过上限 100，已截断", "超出部分的指标未参与诊断")
				return samples
			}
			samples = append(samples, diagnoseMetricSample{
				query:    query,
				metric:   series.metric,
				value:    series.value,
				tsMs:     series.tsMs,
				baseline: baseline,
			})
		}
	}
	return samples
}

// ---------- 结论映射（对应上游 DiagnoseConclusionMapper） ----------

// diagnoseMapState 映射工作负载状态（对应 mapState，:47-95）。
func diagnoseMapState(workload map[string]any) *orderedmap.Map {
	out := orderedmap.New()
	if workload == nil {
		out.PutKeep("replicas", nil)
		out.PutKeep("readyReplicas", nil)
		out.PutKeep("updatedReplicas", nil)
		out.PutKeep("availableReplicas", nil)
		out.PutKeep("unavailableReplicas", nil)
		out.Put("conditions", []any{})
		return out
	}
	kind := diagnoseStringAt(workload, "kind")
	var replicas, ready, updated, available, unavailable *int
	if kind == "DaemonSet" {
		replicas = diagnoseIntPtrAt(workload, "status", "desiredNumberScheduled")
		ready = diagnoseIntPtrAt(workload, "status", "numberReady")
		updated = diagnoseIntPtrAt(workload, "status", "updatedNumberScheduled")
		available = diagnoseIntPtrAt(workload, "status", "numberAvailable")
		unavailable = diagnoseIntPtrAt(workload, "status", "numberUnavailable")
	} else {
		replicas = diagnoseIntPtrAt(workload, "spec", "replicas")
		ready = diagnoseIntPtrAt(workload, "status", "readyReplicas")
		updated = diagnoseIntPtrAt(workload, "status", "updatedReplicas")
		available = diagnoseIntPtrAt(workload, "status", "availableReplicas")
		unavailable = diagnoseIntPtrAt(workload, "status", "unavailableReplicas")
	}
	out.Put("replicas", diagnoseIntOrNil(replicas))
	out.Put("readyReplicas", diagnoseIntOrNil(ready))
	out.Put("updatedReplicas", diagnoseIntOrNil(updated))
	out.Put("availableReplicas", diagnoseIntOrNil(available))
	out.Put("unavailableReplicas", diagnoseIntOrNil(unavailable))

	conditions := []any{}
	for _, cond := range diagnoseMapList(diagnoseValueAt(workload, "status", "conditions")) {
		item := orderedmap.New()
		item.Put("type", diagnoseStringOrNil(diagnoseValueAt(cond, "type")))
		item.Put("status", diagnoseStringOrNil(diagnoseValueAt(cond, "status")))
		item.Put("reason", diagnoseStringOrNil(diagnoseValueAt(cond, "reason")))
		item.Put("message", diagnoseStringOrNil(diagnoseValueAt(cond, "message")))
		item.Put("lastTransitionTime", diagnoseStringOrNil(diagnoseValueAt(cond, "lastTransitionTime")))
		conditions = append(conditions, item)
	}
	out.Put("conditions", conditions)
	return out
}

// ---------- 结论映射（对应上游 DiagnoseConclusionMapper） ----------

// diagnoseFinding 是一条结论（对应上游 DiagnoseFinding）。
type diagnoseFinding struct {
	code     string
	severity string
	title    string
	detail   string
	evidence []*orderedmap.Map
}

// diagnoseSeverityRank 是严重度排序权重（上游 DiagnoseSeverity，:5-19）。
func diagnoseSeverityRank(severity string) int {
	switch severity {
	case "CRITICAL":
		return 4
	case "HIGH":
		return 3
	case "MEDIUM":
		return 2
	case "LOW":
		return 1
	default:
		return 0
	}
}

// diagnoseMapFindings 跑全部判定规则并按严重度排序截断
// （对应 DiagnoseConclusionMapper.map，:21-45）。
func diagnoseMapFindings(facts diagnoseFacts, maxFindings int) []any {
	if facts.workload == nil {
		return []any{}
	}
	findings := make([]diagnoseFinding, 0, 8)
	findings = append(findings, diagnoseMapPodCrashLoop(facts.pods, facts.events)...)
	findings = append(findings, diagnoseMapPodPending(facts.pods, facts.events)...)
	findings = append(findings, diagnoseMapPodEvicted(facts.pods)...)
	findings = append(findings, diagnoseMapImagePullFailed(facts.pods, facts.events)...)
	findings = append(findings, diagnoseMapReplicaMismatch(facts.workload)...)
	findings = append(findings, diagnoseMapRollingUpdateStuck(facts.workload)...)
	findings = append(findings, diagnoseMapNoReadyPods(facts.workload)...)
	findings = append(findings, diagnoseMapRecentChange(facts.audits)...)
	findings = append(findings, diagnoseMapMetricAnomaly(facts.samples)...)

	// 上游用 List.sort(Comparator.comparingInt(severity.rank()).reversed()) ——
	// Java 的 List.sort 是**稳定**排序，同级别保持检测器添加顺序；
	// 这里必须用 SliceStable，直接选择排序会把同级别条目顺序打乱。
	sort.SliceStable(findings, func(i, j int) bool {
		return diagnoseSeverityRank(findings[i].severity) > diagnoseSeverityRank(findings[j].severity)
	})
	limit := maxFindings
	if limit <= 0 {
		limit = diagnoseDefaultMaxFindings
	}
	if limit > diagnoseMaxFindings {
		limit = diagnoseMaxFindings
	}
	if len(findings) > limit {
		findings = findings[:limit]
	}
	out := make([]any, 0, len(findings))
	for i := range findings {
		item := orderedmap.New()
		item.Put("code", findings[i].code)
		item.Put("severity", findings[i].severity)
		item.Put("title", findings[i].title)
		item.Put("detail", findings[i].detail)
		evidence := make([]any, 0, len(findings[i].evidence))
		for _, e := range findings[i].evidence {
			evidence = append(evidence, e)
		}
		item.Put("evidence", evidence)
		out = append(out, item)
	}
	return out
}

// diagnoseEvidence 构造一条证据（对应上游 DiagnoseEvidence）。
func diagnoseEvidence(source, kind, name string, fields *orderedmap.Map, occurredAt any) *orderedmap.Map {
	item := orderedmap.New()
	item.Put("source", source)
	item.Put("kind", kind)
	item.Put("name", name)
	item.Put("fields", fields)
	item.Put("occurredAt", occurredAt)
	return item
}

// diagnoseCapEvidence 截断证据条数（上游 MAX_EVIDENCE_PER_FINDING = 5）。
func diagnoseCapEvidence(evidence []*orderedmap.Map) []*orderedmap.Map {
	if len(evidence) <= 5 {
		return evidence
	}
	return evidence[:5]
}

// diagnoseMapPodCrashLoop 判定 CrashLoopBackOff（对应 mapPodCrashLoop，:97-141）。
func diagnoseMapPodCrashLoop(pods, events []map[string]any) []diagnoseFinding {
	evidence := make([]*orderedmap.Map, 0, 8)
	crashPods := 0
	maxRestarts := 0
	lastExitCode := -1
	for _, pod := range pods {
		container := diagnoseFindContainerByWaitingReason(pod, "CrashLoopBackOff")
		if container == nil {
			continue
		}
		crashPods++
		restarts := diagnoseIntAt(container, "restartCount")
		if restarts > maxRestarts {
			maxRestarts = restarts
		}
		exitCode := diagnoseIntAt(container, "lastState", "terminated", "exitCode")
		if exitCode == -1 {
			exitCode = diagnoseIntAt(container, "state", "terminated", "exitCode")
		}
		if exitCode != -1 {
			lastExitCode = exitCode
		}
		fields := orderedmap.New()
		fields.Put("status.phase", diagnoseStringOrNil(diagnoseValueAt(pod, "status", "phase")))
		fields.Put("container", diagnoseStringOrNil(diagnoseValueAt(container, "name")))
		fields.Put("containerStatuses.waiting.reason",
			diagnoseStringOrNil(diagnoseValueAt(container, "state", "waiting", "reason")))
		fields.Put("containerStatuses.restartCount", diagnoseIntOrNilValue(restarts))
		fields.Put("containerStatuses.lastState.terminated.exitCode", diagnoseIntOrNilValue(exitCode))
		evidence = append(evidence, diagnoseEvidence("pod", "Pod",
			diagnoseStringAt(pod, "metadata", "name"), fields,
			diagnoseStringOrNil(diagnoseValueAt(pod, "status", "startTime"))))
		evidence = append(evidence, diagnoseMatchingEvents(pod, events, "BackOff", "")...)
	}
	if crashPods == 0 {
		return nil
	}
	detail := fmt.Sprintf("%d 个 Pod 的容器处于 CrashLoopBackOff", crashPods)
	if maxRestarts > 0 {
		detail += fmt.Sprintf("，最高重启 %d 次", maxRestarts)
	}
	if lastExitCode != -1 {
		detail += fmt.Sprintf("，最近退出码 %d", lastExitCode)
	}
	return []diagnoseFinding{{
		code: "POD_CRASHLOOP", severity: "HIGH",
		title:    fmt.Sprintf("%d 个 Pod 处于 CrashLoopBackOff", crashPods),
		detail:   detail,
		evidence: diagnoseCapEvidence(evidence),
	}}
}

// diagnoseMapPodPending 判定 Pending + FailedScheduling（对应 mapPodPending，:143-172）。
func diagnoseMapPodPending(pods, events []map[string]any) []diagnoseFinding {
	evidence := make([]*orderedmap.Map, 0, 8)
	pendingPods := 0
	for _, pod := range pods {
		if diagnoseStringAt(pod, "status", "phase") != "Pending" {
			continue
		}
		scheduling := diagnoseMatchingEvents(pod, events, "FailedScheduling", "")
		if len(scheduling) == 0 {
			continue
		}
		pendingPods++
		fields := orderedmap.New()
		fields.Put("status.phase", "Pending")
		fields.Put("status.reason", diagnoseStringOrNil(diagnoseValueAt(pod, "status", "reason")))
		evidence = append(evidence, diagnoseEvidence("pod", "Pod",
			diagnoseStringAt(pod, "metadata", "name"), fields,
			diagnoseStringOrNil(diagnoseValueAt(pod, "metadata", "creationTimestamp"))))
		evidence = append(evidence, scheduling...)
	}
	if pendingPods == 0 {
		return nil
	}
	return []diagnoseFinding{{
		code: "POD_PENDING", severity: "MEDIUM",
		title:    fmt.Sprintf("%d 个 Pod 处于 Pending 且调度失败", pendingPods),
		detail:   "存在 FailedScheduling 事件，通常是资源不足、节点亲和性/污点不匹配或 PVC 未绑定",
		evidence: diagnoseCapEvidence(evidence),
	}}
}

// diagnoseMapPodEvicted 判定被驱逐的 Pod（对应 mapPodEvicted，:174-192）。
func diagnoseMapPodEvicted(pods []map[string]any) []diagnoseFinding {
	evidence := make([]*orderedmap.Map, 0, 8)
	evicted := 0
	for _, pod := range pods {
		if diagnoseStringAt(pod, "status", "reason") != "Evicted" {
			continue
		}
		evicted++
		fields := orderedmap.New()
		fields.Put("status.reason", "Evicted")
		fields.Put("status.message", diagnoseStringOrNil(diagnoseValueAt(pod, "status", "message")))
		evidence = append(evidence, diagnoseEvidence("pod", "Pod",
			diagnoseStringAt(pod, "metadata", "name"), fields,
			diagnoseStringOrNil(diagnoseValueAt(pod, "metadata", "creationTimestamp"))))
	}
	if evicted == 0 {
		return nil
	}
	return []diagnoseFinding{{
		code: "POD_EVICTED", severity: "MEDIUM",
		title:    fmt.Sprintf("%d 个 Pod 已被驱逐", evicted),
		detail:   "Pod 因节点资源压力或主动驱逐而终止，需确认是否需要重新调度",
		evidence: diagnoseCapEvidence(evidence),
	}}
}

// diagnoseMapImagePullFailed 判定镜像拉取失败（对应 mapImagePullFailed，:194-233）。
func diagnoseMapImagePullFailed(pods, events []map[string]any) []diagnoseFinding {
	evidence := make([]*orderedmap.Map, 0, 8)
	affected := 0
	for _, pod := range pods {
		container := diagnoseFindContainerByWaitingReason(pod, "ImagePullBackOff")
		if container == nil {
			container = diagnoseFindContainerByWaitingReason(pod, "ErrImagePull")
		}
		if container == nil {
			container = diagnoseFindContainerByWaitingReason(pod, "InvalidImageName")
		}
		if container == nil {
			continue
		}
		affected++
		fields := orderedmap.New()
		fields.Put("container", diagnoseStringOrNil(diagnoseValueAt(container, "name")))
		fields.Put("image", diagnoseStringOrNil(diagnoseValueAt(container, "image")))
		fields.Put("waiting.reason",
			diagnoseStringOrNil(diagnoseValueAt(container, "state", "waiting", "reason")))
		fields.Put("waiting.message",
			diagnoseStringOrNil(diagnoseValueAt(container, "state", "waiting", "message")))
		evidence = append(evidence, diagnoseEvidence("pod", "Pod",
			diagnoseStringAt(pod, "metadata", "name"), fields,
			diagnoseStringOrNil(diagnoseValueAt(pod, "metadata", "creationTimestamp"))))
		evidence = append(evidence, diagnoseMatchingEvents(pod, events, "Failed", "pull")...)
	}
	if affected == 0 {
		return nil
	}
	return []diagnoseFinding{{
		code: "IMAGE_PULL_FAILED", severity: "HIGH",
		title:    fmt.Sprintf("%d 个 Pod 镜像拉取失败", affected),
		detail:   "容器处于 ImagePullBackOff / ErrImagePull，检查镜像地址、镜像仓库凭据与网络连通性",
		evidence: diagnoseCapEvidence(evidence),
	}}
}

// diagnoseMapReplicaMismatch 判定副本数不一致（对应 mapReplicaMismatch，:235-256）。
func diagnoseMapReplicaMismatch(workload map[string]any) []diagnoseFinding {
	desired, okDesired := diagnoseDesiredReplicas(workload)
	ready, okReady := diagnoseReadyReplicas(workload)
	if !okDesired || !okReady || desired == ready {
		return nil
	}
	fields := orderedmap.New()
	fields.Put("spec.replicas", desired)
	fields.Put("status.readyReplicas", ready)
	evidence := []*orderedmap.Map{diagnoseEvidence("workload", diagnoseStringAt(workload, "kind"),
		diagnoseStringAt(workload, "metadata", "name"), fields,
		diagnoseStringOrNil(diagnoseValueAt(workload, "metadata", "creationTimestamp")))}
	return []diagnoseFinding{{
		code: "REPLICA_MISMATCH", severity: "MEDIUM",
		title:    "期望副本数与就绪副本数不一致",
		detail:   fmt.Sprintf("期望 %d 个副本，实际就绪 %d 个", desired, ready),
		evidence: evidence,
	}}
}

// diagnoseMapRollingUpdateStuck 判定滚动更新卡住（对应 mapRollingUpdateStuck，:258-286）。
func diagnoseMapRollingUpdateStuck(workload map[string]any) []diagnoseFinding {
	desired, okDesired := diagnoseDesiredReplicas(workload)
	updated, okUpdated := diagnoseUpdatedReplicas(workload)
	if !okDesired || !okUpdated || updated >= desired {
		return nil
	}
	progressing := diagnoseFindCondition(workload, "Progressing")
	if progressing == nil || progressing["status"] != "False" {
		return nil
	}
	fields := orderedmap.New()
	fields.Put("spec.replicas", desired)
	fields.Put("status.updatedReplicas", updated)
	fields.Put("condition.Progressing.status", progressing["status"])
	fields.Put("condition.Progressing.reason", progressing["reason"])
	evidence := []*orderedmap.Map{diagnoseEvidence("workload", diagnoseStringAt(workload, "kind"),
		diagnoseStringAt(workload, "metadata", "name"), fields,
		diagnoseStringOrNil(diagnoseValueAt(workload, "metadata", "creationTimestamp")))}
	return []diagnoseFinding{{
		code: "ROLLING_UPDATE_STUCK", severity: "MEDIUM",
		title:    "滚动更新卡住",
		detail:   fmt.Sprintf("已有 %d/%d 个副本更新完成，且 Progressing=False，需检查新 ReplicaSet 的 Pod 状态与 readinessProbe", updated, desired),
		evidence: evidence,
	}}
}

// diagnoseMapNoReadyPods 判定没有任何就绪 Pod（对应 mapNoReadyPods，:288-305）。
func diagnoseMapNoReadyPods(workload map[string]any) []diagnoseFinding {
	desired, okDesired := diagnoseDesiredReplicas(workload)
	ready, okReady := diagnoseReadyReplicas(workload)
	if !okDesired || !okReady || desired <= 0 || ready > 0 {
		return nil
	}
	fields := orderedmap.New()
	fields.Put("spec.replicas", desired)
	fields.Put("status.readyReplicas", ready)
	evidence := []*orderedmap.Map{diagnoseEvidence("workload", diagnoseStringAt(workload, "kind"),
		diagnoseStringAt(workload, "metadata", "name"), fields,
		diagnoseStringOrNil(diagnoseValueAt(workload, "metadata", "creationTimestamp")))}
	return []diagnoseFinding{{
		code: "NO_READY_PODS", severity: "CRITICAL",
		title:    "没有任何就绪 Pod",
		detail:   fmt.Sprintf("期望 %d 个副本，当前 readyReplicas=0，服务完全不可用", desired),
		evidence: evidence,
	}}
}

// diagnoseMapRecentChange 判定回溯窗口内的变更（对应 mapRecentChange，:307-334）。
func diagnoseMapRecentChange(audits []map[string]any) []diagnoseFinding {
	if len(audits) == 0 {
		return nil
	}
	evidence := make([]*orderedmap.Map, 0, len(audits))
	for _, audit := range audits {
		fields := orderedmap.New()
		fields.Put("verb", diagnoseStringOrNil(diagnoseValueAt(audit, "verb")))
		fields.Put("method", diagnoseStringOrNil(diagnoseValueAt(audit, "method")))
		fields.Put("user", diagnoseStringOrNil(diagnoseValueAt(audit, "userName")))
		fields.Put("clientKind", diagnoseStringOrNil(diagnoseValueAt(audit, "clientKind")))
		fields.Put("clientName", diagnoseStringOrNil(diagnoseValueAt(audit, "clientName")))
		fields.Put("resource", diagnoseStringOrNil(diagnoseValueAt(audit, "resource")))
		fields.Put("apiGroup", diagnoseStringOrNil(diagnoseValueAt(audit, "apiGroup")))
		evidence = append(evidence, diagnoseEvidence("audit", "AuditEvent",
			diagnoseStringAt(audit, "name"), fields,
			diagnoseStringOrNil(diagnoseValueAt(audit, "occurredAt"))))
	}
	return []diagnoseFinding{{
		code: "RECENT_CHANGE", severity: "INFO",
		title:    fmt.Sprintf("回溯窗口内存在 %d 次变更", len(audits)),
		detail:   "最近一次变更：" + diagnoseLatestChangeDescription(audits),
		evidence: diagnoseCapEvidence(evidence),
	}}
}

// diagnoseLatestChangeDescription 描述最近一次变更（对应 latestChangeDescription，:336-343）。
func diagnoseLatestChangeDescription(audits []map[string]any) string {
	latest := audits[0]
	verb := diagnoseStringAt(latest, "verb")
	if verb == "" {
		verb = "unknown"
	}
	user := diagnoseStringAt(latest, "userName")
	if user == "" {
		user = "unknown"
	}
	occurredAt := diagnoseStringAt(latest, "occurredAt")
	out := verb + " by " + user
	if occurredAt != "" {
		out += " at " + occurredAt
	}
	return out
}

// diagnoseMapMetricAnomaly 判定指标超基线（对应 mapMetricAnomaly，:345-390）。
func diagnoseMapMetricAnomaly(samples []diagnoseMetricSample) []diagnoseFinding {
	order := make([]string, 0, 4)
	grouped := map[string][]diagnoseMetricSample{}
	for _, sample := range samples {
		if sample.baseline == nil || math.IsNaN(sample.value) || sample.value <= *sample.baseline {
			continue
		}
		if _, ok := grouped[sample.query]; !ok {
			order = append(order, sample.query)
		}
		grouped[sample.query] = append(grouped[sample.query], sample)
	}
	out := make([]diagnoseFinding, 0, len(order))
	for _, query := range order {
		items := grouped[query]
		evidence := make([]*orderedmap.Map, 0, len(items))
		maxValue := -math.MaxFloat64
		for _, sample := range items {
			if sample.value > maxValue {
				maxValue = sample.value
			}
			fields := orderedmap.New()
			fields.Put("metric", sample.metric)
			fields.Put("value", sample.value)
			fields.Put("baseline", *sample.baseline)
			fields.Put("unit", "count")
			var occurredAt any
			if sample.tsMs > 0 {
				occurredAt = time.UnixMilli(sample.tsMs).UTC().
					Format("2006-01-02T15:04:05.999999999Z07:00")
			}
			evidence = append(evidence, diagnoseEvidence("metric", "PrometheusSeries",
				sample.query, fields, occurredAt))
		}
		out = append(out, diagnoseFinding{
			code: "METRIC_ANOMALY", severity: "MEDIUM",
			title: "指标超出比较基线: " + query,
			detail: fmt.Sprintf("查询值最高 %s，比较基线 %s",
				diagnoseFormatDouble(maxValue), diagnoseFormatDouble(*items[0].baseline)),
			evidence: diagnoseCapEvidence(evidence),
		})
	}
	return out
}

// diagnoseFormatDouble 按 Java Double.toString 的口径格式化小数。
func diagnoseFormatDouble(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.ContainsAny(s, ".E") {
		s += ".0"
	}
	return s
}

// diagnoseMatchingEvents 找出与 Pod 相关且满足条件的 Event
// （对应 matchingEvents，:392-421）。
func diagnoseMatchingEvents(pod map[string]any, events []map[string]any,
	reason, messageContains string) []*orderedmap.Map {
	podUID := diagnoseStringAt(pod, "metadata", "uid")
	podName := diagnoseStringAt(pod, "metadata", "name")
	matched := make([]*orderedmap.Map, 0, 4)
	for _, event := range events {
		if !diagnoseEventInvolves(event, podUID, podName) {
			continue
		}
		eventReason := diagnoseStringAt(event, "reason")
		eventMessage := diagnoseStringAt(event, "message")
		reasonMatch := reason == "" || eventReason == reason
		messageMatch := messageContains == "" ||
			strings.Contains(strings.ToLower(eventMessage), strings.ToLower(messageContains))
		if !reasonMatch || !messageMatch {
			continue
		}
		matched = append(matched, diagnoseEventEvidence(event))
	}
	return matched
}

// diagnoseEventInvolves 判定 Event 是否涉及该 Pod
// （对应 eventInvolves，:423-441）。
func diagnoseEventInvolves(event map[string]any, uid, name string) bool {
	involved := diagnoseMapAt(event, "involvedObject")
	if involved == nil {
		involved = diagnoseMapAt(event, "regarding")
	}
	if involved == nil {
		return false
	}
	eventUID := diagnoseStringAt(involved, "uid")
	if uid != "" && uid == eventUID {
		return true
	}
	eventName := diagnoseStringAt(involved, "name")
	return name != "" && name == eventName
}

// diagnoseEventEvidence 构造 Event 证据（对应 eventEvidence，:443-451）。
func diagnoseEventEvidence(event map[string]any) *orderedmap.Map {
	fields := orderedmap.New()
	fields.Put("reason", diagnoseStringOrNil(diagnoseValueAt(event, "reason")))
	fields.Put("message", diagnoseStringOrNil(diagnoseValueAt(event, "message")))
	fields.Put("type", diagnoseStringOrNil(diagnoseValueAt(event, "type")))
	fields.Put("involvedObject.name",
		diagnoseStringOrNil(diagnoseValueAt(event, "involvedObject", "name")))
	fields.Put("involvedObject.kind",
		diagnoseStringOrNil(diagnoseValueAt(event, "involvedObject", "kind")))
	return diagnoseEvidence("event", "Event",
		diagnoseStringAt(event, "metadata", "name"), fields,
		diagnoseStringOrNil(diagnoseEventTimestampText(event)))
}

// diagnoseFindContainerByWaitingReason 找处于某 waiting reason 的容器
// （对应 findContainerByWaitingReason，:477-490）。
func diagnoseFindContainerByWaitingReason(pod map[string]any, reason string) map[string]any {
	for _, field := range []string{"containerStatuses", "initContainerStatuses"} {
		for _, container := range diagnoseMapList(diagnoseValueAt(pod, "status", field)) {
			if diagnoseStringAt(container, "state", "waiting", "reason") == reason {
				return container
			}
		}
	}
	return nil
}

// diagnoseFindCondition 找某类型的 condition（对应 findCondition，:492-502）。
func diagnoseFindCondition(workload map[string]any, condType string) map[string]any {
	for _, cond := range diagnoseMapList(diagnoseValueAt(workload, "status", "conditions")) {
		if diagnoseStringAt(cond, "type") == condType {
			return map[string]any{
				"type":   diagnoseStringAt(cond, "type"),
				"status": diagnoseStringAt(cond, "status"),
				"reason": diagnoseStringAt(cond, "reason"),
			}
		}
	}
	return nil
}

// diagnoseDesiredReplicas 取期望副本数（对应 desiredReplicas，:504-512）。
func diagnoseDesiredReplicas(workload map[string]any) (int, bool) {
	if diagnoseStringAt(workload, "kind") == "DaemonSet" {
		return diagnoseIntAt(workload, "status", "desiredNumberScheduled"), true
	}
	v, ok := diagnoseIntAtPtr(workload, "spec", "replicas")
	if !ok {
		return 1, true
	}
	return v, true
}

// diagnoseReadyReplicas 取就绪副本数（对应 readyReplicas，:514-522）。
func diagnoseReadyReplicas(workload map[string]any) (int, bool) {
	if diagnoseStringAt(workload, "kind") == "DaemonSet" {
		return diagnoseIntAt(workload, "status", "numberReady"), true
	}
	v, ok := diagnoseIntAtPtr(workload, "status", "readyReplicas")
	if !ok {
		return 0, true
	}
	return v, true
}

// diagnoseUpdatedReplicas 取已更新副本数（对应 updatedReplicas，:524-528）。
func diagnoseUpdatedReplicas(workload map[string]any) (int, bool) {
	if diagnoseStringAt(workload, "kind") == "DaemonSet" {
		return diagnoseIntAt(workload, "status", "updatedNumberScheduled"), true
	}
	return diagnoseIntAtPtr(workload, "status", "updatedReplicas")
}

// ---------- 小工具 ----------

// diagnoseNormalizeLookback 归一化回溯窗口（对应 normalizeLookback，:272-274）。
func diagnoseNormalizeLookback(v int) int {
	if v > 0 {
		if v > diagnoseMaxLookbackMinutes {
			return diagnoseMaxLookbackMinutes
		}
		return v
	}
	return diagnoseDefaultLookbackMinutes
}

// diagnoseNormalizeMaxFindings 归一化结论条数（对应 normalizeMaxFindings，:276-278）。
func diagnoseNormalizeMaxFindings(v int) int {
	if v > 0 {
		if v > diagnoseMaxFindings {
			return diagnoseMaxFindings
		}
		return v
	}
	return diagnoseDefaultMaxFindings
}

// diagnoseValueAt 按路径取值（对应上游 valueAt）。
func diagnoseValueAt(src map[string]any, path ...string) any {
	var current any = src
	for _, key := range path {
		m, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current, ok = m[key]
		if !ok {
			return nil
		}
	}
	return current
}

// diagnoseStringAt 按路径取字符串（对应上游 stringAt，缺省 ""）。
func diagnoseStringAt(src map[string]any, path ...string) string {
	v := diagnoseValueAt(src, path...)
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// diagnoseStringOrNil 取字符串或 nil（上游 stringAt 返回 null）。
func diagnoseStringOrNil(v any) any {
	if v == nil {
		return nil
	}
	return fmt.Sprint(v)
}

// diagnoseIntAt 按路径取整数（缺省 -1，对应上游 intAt 返回 null 时的简化）。
func diagnoseIntAt(src map[string]any, path ...string) int {
	v, ok := diagnoseIntAtPtr(src, path...)
	if !ok {
		return -1
	}
	return v
}

// diagnoseIntAtPtr 按路径取整数指针。
func diagnoseIntAtPtr(src map[string]any, path ...string) (int, bool) {
	v := diagnoseValueAt(src, path...)
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i, true
		}
	}
	return 0, false
}

// diagnoseIntPtrAt 按路径取整数指针（对应上游 intAt 的可空语义）。
func diagnoseIntPtrAt(src map[string]any, path ...string) *int {
	v, ok := diagnoseIntAtPtr(src, path...)
	if !ok {
		return nil
	}
	return &v
}

// diagnoseIntOrNil 把 *int 转成可空值。
func diagnoseIntOrNil(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

// diagnoseIntOrNilValue 把 -1 哨兵转成可空值。
func diagnoseIntOrNilValue(v int) any {
	if v == -1 {
		return nil
	}
	return v
}

// diagnoseMapAt 按路径取子对象（对应上游 mapAt）。
func diagnoseMapAt(src map[string]any, path ...string) map[string]any {
	v := diagnoseValueAt(src, path...)
	m, _ := v.(map[string]any)
	return m
}

// diagnoseListAt 按路径取列表（对应上游 listAt）。
func diagnoseListAt(src map[string]any, path ...string) []any {
	v := diagnoseValueAt(src, path...)
	list, _ := v.([]any)
	if list == nil {
		return []any{}
	}
	return list
}

// diagnoseMapList 把任意值转成对象列表（对应上游 mapListAt）。
func diagnoseMapList(v any) []map[string]any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// diagnoseEventTimestamp 取 Event 的时间戳（对应上游 eventTimestamp）。
func diagnoseEventTimestamp(event map[string]any) *time.Time {
	text := diagnoseEventTimestampText(event)
	if text == nil {
		return nil
	}
	s, _ := text.(string)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	return nil
}

// diagnoseEventTimestampText 取 Event 的时间戳文本
// （lastTimestamp → eventTime → metadata.creationTimestamp）。
func diagnoseEventTimestampText(event map[string]any) any {
	ts := diagnoseValueAt(event, "lastTimestamp")
	if ts == nil {
		ts = diagnoseValueAt(event, "eventTime")
	}
	if ts == nil {
		ts = diagnoseValueAt(event, "metadata", "creationTimestamp")
	}
	return ts
}

// mcpStringList 取字符串数组参数。
func mcpStringList(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if item == nil {
			continue
		}
		out = append(out, fmt.Sprint(item))
	}
	return out
}

// mcpFloatList 取浮点数组参数。
func mcpFloatList(args map[string]any, key string) []float64 {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]float64, 0, len(raw))
	for _, item := range raw {
		switch n := item.(type) {
		case float64:
			out = append(out, n)
		case json.Number:
			if f, err := n.Float64(); err == nil {
				out = append(out, f)
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
				out = append(out, f)
			}
		}
	}
	return out
}

// ---------- Prometheus ----------

// diagnosePromSeries 是归一化后的一个时间序列点。
type diagnosePromSeries struct {
	metric map[string]any
	value  float64
	tsMs   int64
}

// diagnoseQueryPrometheus 查一次 PromQL 并归一化
// （对应上游 DiagnoseEvidenceAssembler.loadMetrics 里的 prometheusTools.prometheus_query 调用）。
// diagnoseQueryPrometheus 执行一条指标查询。
//
// 失败时返回原版同形的错误结果（summary + meta.errorCode），由调用方转成
// evidence gap —— 上游 DiagnoseEvidenceAssembler.addMetricGap 按错误码区分
// 「Prometheus 未配置/不可达 / 不可达 / 查询失败」，此前 Go 侧静默返回空，
// 导致 evidenceGaps / degraded / summary 的「部分证据缺失」全部丢失。
func diagnoseQueryPrometheus(user *auth.User, clusterID, query string) ([]diagnosePromSeries, *mcpResult) {
	gate, loc := mcpPromTrackedGates(user, clusterID, query)
	if gate != nil {
		return nil, gate
	}
	q := url.Values{"query": []string{query}}
	body, _, err := mcpPromGetLoc(clusterID, loc, "/api/v1/query", q, 0)
	if err != nil {
		return nil, mcpPromClassifyErr(clusterID, err)
	}
	return diagnoseNormalizePromSeries(body), nil
}

// diagnoseMetricGapReason 对齐上游 addMetricGap 的三种 reason。
func diagnoseMetricGapReason(res *mcpResult) string {
	if res == nil {
		return "Prometheus 未配置或不可达"
	}
	code := ""
	if res.meta != nil {
		if v, ok := res.meta.Get("errorCode"); ok {
			code, _ = v.(string)
		}
	}
	if code == "PROM_NOT_FOUND" || strings.Contains(strings.ToLower(res.summary), "disabled") {
		return "Prometheus 未配置或不可达"
	}
	if code == "PROM_UNREACHABLE" {
		return "Prometheus 不可达"
	}
	return "指标查询失败: " + res.summary
}

// diagnoseNormalizePromSeries 把 Prometheus instant query 响应归一化成序列点。
func diagnoseNormalizePromSeries(body any) []diagnosePromSeries {
	out := make([]diagnosePromSeries, 0, 4)
	root, ok := body.(map[string]any)
	if !ok {
		return out
	}
	data, _ := root["data"].(map[string]any)
	if data == nil {
		return out
	}
	result, _ := data["result"].([]any)
	for _, item := range result {
		series, ok := item.(map[string]any)
		if !ok {
			continue
		}
		metric, _ := series["metric"].(map[string]any)
		value, _ := series["value"].([]any)
		var val float64
		var ts int64
		if len(value) >= 2 {
			if f, err := strconv.ParseFloat(fmt.Sprint(value[1]), 64); err == nil {
				val = f
			}
			if f, err := strconv.ParseFloat(fmt.Sprint(value[0]), 64); err == nil {
				ts = int64(f * 1000)
			}
		}
		out = append(out, diagnosePromSeries{metric: metric, value: val, tsMs: ts})
	}
	return out
}
