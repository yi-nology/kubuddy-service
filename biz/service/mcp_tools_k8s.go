package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// MCP K8s 资源 / 事件 / 指标 / Prometheus 类工具实现。
//
// 语义逐条对齐原版 cn.kuboard.mcp.tool.{K8sResourceTools,EventTools,
// CustomResourceTools,MetricsTools,PrometheusTools}。

// ---------- list_k8s / get_k8s ----------

// mcpListK8s 实现 list_k8s。
//
// 原版：参数校验（clusterId / resource 必填）→ 授权判定 → capability 分流
// （cacheable 走集群缓存、否则直查 apiserver）。
// summary = "Found N <resource> in <cluster>/<ns>"。
func mcpListK8s(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	namespace := mcpArg(args, "namespace")
	fieldSelector := strings.TrimSpace(mcpArg(args, "fieldSelector"))
	labelSelector := strings.TrimSpace(mcpArg(args, "labelSelector"))
	continueToken := strings.TrimSpace(mcpArg(args, "continueToken"))

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: resource is required", nil)), nil
	}
	// limit：缺省 50；显式传入必须为正，超过 500 按 500 截断（原版同款）。
	pageSize := 50
	if _, provided := args["limit"]; provided {
		limit := mcpArgInt(args, "limit", 0)
		if limit <= 0 {
			return mcpToolContent(mcpResultError("invalid argument: limit must be positive", nil)), nil
		}
		if limit > 500 {
			limit = 500
		}
		pageSize = limit
	}

	// M4：按 namespace 动态选 cluster/namespace 作用域（原版 K8sResourceTools.java:992）。
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbList, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks list permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("list failed: "+err.Error(), nil)), nil
	}
	// 作用域：不传 / 传 "*" ⇒ 全部已授权命名空间（原版 allNamespaces 同款）。
	allNamespaces := namespace == "" || strings.TrimSpace(namespace) == "*"
	ns := namespace
	if allNamespaces {
		ns = ""
	}
	scope := "namespaces"
	if ns != "" {
		scope = "namespace"
	} else if mcpClusterScopedResources[resource] {
		scope = "cluster"
	}

	// 直查参数：limit（默认 50、上限 500）+ continue + 两个 selector。
	path := mcpK8sPathV(cl, apiGroup, resource, ns, "")
	query := url.Values{}
	query.Set("limit", strconv.Itoa(pageSize))
	if continueToken != "" {
		query.Set("continue", continueToken)
	}
	if fieldSelector != "" {
		query.Set("fieldSelector", fieldSelector)
	}
	if labelSelector != "" {
		query.Set("labelSelector", labelSelector)
	}
	body, err := mcpApiserverGetJSON(cl, path+"?"+query.Encode())
	if err != nil {
		return mcpToolContent(mcpResultError("list failed: "+err.Error(), nil)), nil
	}

	// 契约（原版 K8sResourceTools.list_k8s 直查分支）：data = **裸数组**；
	// meta = timestamp/cacheable/clusterId/scope/total/returned/truncated
	//        /[continueToken]/[filters]；summary 带 returned 与 truncated。
	items := mcpK8sItems(body)
	nextToken := ""
	if m, ok := body.(map[string]any); ok {
		if md, ok := m["metadata"].(map[string]any); ok {
			nextToken, _ = md["continue"].(string)
		}
	}
	truncated := nextToken != ""

	summary := "Listed " + resource + " in " + clusterID
	switch scope {
	case "namespace":
		summary += "/" + ns
	case "namespaces":
		summary += " (all authorized namespaces)"
	}
	summary += " (returned=" + strconv.Itoa(len(items))
	if truncated {
		summary += ", truncated"
	}
	summary += ")"

	r := mcpResultOK(summary, items)
	r.meta.Put("cacheable", false)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("scope", scope)
	r.meta.Put("total", len(items))
	r.meta.Put("returned", len(items))
	r.meta.Put("truncated", truncated)
	if truncated {
		r.meta.Put("continueToken", nextToken)
	}
	if fieldSelector != "" || labelSelector != "" {
		filters := orderedmap.New()
		if fieldSelector != "" {
			filters.Put("fieldSelector", fieldSelector)
		}
		if labelSelector != "" {
			filters.Put("labelSelector", labelSelector)
		}
		r.meta.Put("filters", filters)
	}
	return mcpToolContent(r), nil
}

// mcpItemName 提取 k8s 对象的 metadata.name（排序键）。
func mcpItemName(item any) string {
	m, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	meta, ok := m["metadata"].(map[string]any)
	if !ok {
		return ""
	}
	name, _ := meta["name"].(string)
	return name
}

// mcpGetK8s 实现 get_k8s。
//
// 原版：clusterId / resource / name 必填 → 授权（get）→ 取对象；
// 不存在 ⇒ "<resource>/<name> not found in <cluster>"。
func mcpGetK8s(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: resource is required", nil)), nil
	}
	if name == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}

	// M4：按 namespace 动态选 cluster/namespace 作用域（原版 K8sResourceTools.java:992）。
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbGet, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks get permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("get failed: "+err.Error(), nil)), nil
	}
	body, err := mcpApiserverGetJSON(cl, mcpK8sPathV(cl, apiGroup, resource, namespace, name))
	if err != nil {
		e := &apiServerError{}
		if errors.As(err, &e) {
			return mcpToolContent(mcpResultError(
				resource+"/"+name+" not found in "+clusterID, nil)), nil
		}
		return mcpToolContent(mcpResultError("get failed: "+err.Error(), nil)), nil
	}

	// orig：summary="Found {resource}/{name}"，meta={timestamp,cacheable,clusterId}
	r := mcpResultOK("Found "+resource+"/"+name, body)
	r.meta.Put("cacheable", true)
	r.meta.Put("clusterId", clusterID)
	return mcpToolContent(r), nil
}

// mcpK8sPath 拼 apiserver 资源路径。
func mcpK8sPath(apiGroup, resource, namespace, name string) string {
	var b strings.Builder
	if apiGroup == "" {
		b.WriteString("/api/v1")
	} else {
		b.WriteString("/apis/" + apiGroup + "/v1")
	}
	if namespace != "" {
		b.WriteString("/namespaces/" + namespace)
	}
	b.WriteString("/" + resource)
	if name != "" {
		b.WriteString("/" + name)
	}
	return b.String()
}

// mcpGroupVersionCache 缓存 cluster|apiGroup → 组版本
// （对齐原版 K8sResourceTools 的 groupVersionCache）。
var mcpGroupVersionCache sync.Map

// mcpGroupVersion 解析 apiGroup 的可用版本。
//
// 对齐原版 resolveGroupVersion / discoverGroupVersion：
//   - core 组（apiGroup=""）恒 v1；
//   - 其它组取 GET /apis/<group> 的 preferredVersion.groupVersion 的版本段
//     （autoscaling ⇒ v2、gateway.networking.k8s.io ⇒ v1 …）；
//   - 发现失败回落 v1（原版同款），并按 cluster|group 缓存。
//
// 不复刻这一步的后果：list_k8s / get_k8s / patch_k8s / delete_k8s 会把
// 所有组都打到 /apis/<group>/v1 —— 只有 v1 的组能用，v2-only、v1beta1-only
// 或没有 v1 的组直接 404。
func mcpGroupVersion(cl *cluster.Client, apiGroup string) string {
	if apiGroup == "" || cl == nil {
		return "v1"
	}
	key := cl.Host + "|" + apiGroup
	if v, ok := mcpGroupVersionCache.Load(key); ok {
		return v.(string)
	}
	version := "v1"
	if raw, err := mcpApiserverGetJSON(cl, "/apis/"+apiGroup); err == nil {
		if m, ok := raw.(map[string]any); ok {
			if pv, ok := m["preferredVersion"].(map[string]any); ok {
				if gv, ok := pv["groupVersion"].(string); ok && gv != "" {
					if _, after, ok := strings.Cut(gv, "/"); ok {
						version = after
					} else {
						version = gv
					}
				}
			}
		}
	}
	mcpGroupVersionCache.Store(key, version)
	return version
}

// mcpK8sPathV 是组版本感知版的 mcpK8sPath
// （对齐原版 "/apis/" + apiGroup + "/" + resolveGroupVersion(...)）。
func mcpK8sPathV(cl *cluster.Client, apiGroup, resource, namespace, name string) string {
	if apiGroup == "" {
		return mcpK8sPath("", resource, namespace, name)
	}
	var b strings.Builder
	b.WriteString("/apis/" + apiGroup + "/" + mcpGroupVersion(cl, apiGroup))
	if namespace != "" {
		b.WriteString("/namespaces/" + namespace)
	}
	b.WriteString("/" + resource)
	if name != "" {
		b.WriteString("/" + name)
	}
	return b.String()
}

// mcpK8sItems 取 K8s 列表响应的 items 数组。
func mcpK8sItems(body any) []any {
	m, ok := body.(map[string]any)
	if !ok {
		return []any{}
	}
	items, ok := m["items"].([]any)
	if !ok {
		return []any{}
	}
	return items
}

// ---------- list_events ----------

// mcpListEvents 实现 list_events。
//
// 原版：namespace 为空 ⇒ 按集群级权限；否则按命名空间级权限。
// summary = "Found N events in <cluster>[/<ns>]"。
func mcpListEvents(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	limit := mcpArgInt(args, "limit", 50)
	if limit <= 0 {
		limit = 50
	}

	authority, err := mcpAuthority(user)
	if err != nil {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no list permission on events in "+clusterID, nil)), nil
	}
	clusterScope := namespace == ""
	allowed := false
	if clusterScope {
		allowed = mcpCanK8s(authority, authz.ScopeCluster, "", "events", authz.VerbList, clusterID, "")
	} else {
		allowed = mcpCanK8s(authority, authz.ScopeNamespace, "", "events", authz.VerbList, clusterID, namespace)
	}
	if !allowed {
		if clusterScope {
			return mcpToolContent(mcpResultError(
				"Forbidden: user has no cluster-level list permission on events in "+clusterID+" (all namespaces)", nil)), nil
		}
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no list permission on events in "+clusterID+"/"+namespace, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	path := mcpK8sPath("", "events", namespace, "")
	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	path += "?" + q.Encode()
	body, err := mcpApiserverGetJSON(cl, path)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}

	// orig EventTools.list_events：items=[{name}] 投影（每事件只取 metadata.name），
	// data={items,count}，meta={timestamp,clusterId,namespace(集群级⇒null),scope}。
	rawItems := mcpK8sItems(body)
	items := make([]any, 0, len(rawItems))
	for _, it := range rawItems {
		items = append(items, orderedmap.New().Put("name", mcpItemName(it)))
	}

	data := orderedmap.New()
	data.Put("items", items)
	data.Put("count", len(items))

	summary := fmt.Sprintf("Found %d events in %s", len(items), clusterID)
	metaScope := "cluster"
	if !clusterScope {
		summary = fmt.Sprintf("Found %d events in %s/%s", len(items), clusterID, namespace)
		metaScope = "namespace"
	}
	r := mcpResultOK(summary, data)
	r.meta.Put("clusterId", clusterID)
	if clusterScope {
		r.meta.PutKeep("namespace", nil) // orig：集群级 namespace 输出 null（非省略）
	} else {
		r.meta.Put("namespace", namespace)
	}
	r.meta.Put("scope", metaScope)
	return mcpToolContent(r), nil
}

// ---------- list_custom_resources ----------

// mcpListCustomResources 实现 list_custom_resources。
//
// 原版：校验参数 → 授权 → 按 CRD 能力查（依赖集群同步状态）。
// summary = "Found N custom resources in <group>/<resource>"。
func mcpListCustomResources(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, apiGroup, resource, authz.VerbList, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no list permission on "+apiGroup+"/"+resource, nil)), nil
	}

	items := mcpCachedCustomResources(clusterID, namespace, apiGroup, resource)

	data := orderedmap.New()
	data.Put("clusterId", clusterID)
	data.Put("namespace", namespace)
	data.Put("apiGroup", apiGroup)
	data.Put("resource", resource)
	data.Put("count", len(items))
	data.Put("items", items)

	summary := fmt.Sprintf("Found %d custom resources in %s/%s", len(items), apiGroup, resource)
	return mcpToolContent(mcpResultOK(summary, data)), nil
}

// mcpCachedCustomResources 从集群缓存里取自定义资源实例。
func mcpCachedCustomResources(clusterID, namespace, apiGroup, resource string) []any {
	var rows []db.TableClusterSyncData
	q := Current().DB.
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?", clusterID, apiGroup, resource)
	if namespace != "" {
		q = q.Where("k8s_namespace = ?", namespace)
	}
	q = q.Order("k8s_name ASC").Limit(200)
	if err := q.Find(&rows).Error; err != nil {
		return []any{}
	}
	out := make([]any, 0, len(rows))
	for i := range rows {
		item := orderedmap.New()
		item.Put("name", rows[i].K8sName)
		item.Put("namespace", rows[i].K8sNamespace)
		item.Put("kind", rows[i].K8sKind)
		out = append(out, item)
	}
	return out
}

// ---------- list_endpoints ----------

// mcpListEndpoints 实现 list_endpoints（Endpoints 或 EndpointSlice）。
//
// L1：**不设执行期 RBAC**——对齐原版 WorkloadExtTools.java:565-628：方法体内
// 没有 checkAuthority。
//
// ⚠️ 注释纠错（2026-12-07）：此前这里写「授权只由 tools/list 的 RBAC 裁剪把关」，
// **不成立**——Go 的 tools/call 走全量注册表（mcp.Find），**不复用** tools/list
// 的裁剪；原版同样如此（McpToolsetRefresher.refreshTools() 在 clearContext 后
// 注册未认证回调，KuboardScopedToolCallbackProvider.getToolCallbacks() 的未认证
// 分支返回全部工具）⇒ 这是与原版一致的上游弱点，本仓**未加**偏离原版的额外闸
// （加了会破坏对拍）。
//
// 早前这里额外判 ScopeNamespace+"", "endpoints" ⇒ namespace 为空时恒拒，比原版
// 更严且口径不一。
func mcpListEndpoints(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	// orig useSlices = capability gate（discovery.k8s.io/EndpointSlice 可解析且未禁用）；
	// 测试台 disabledResources 默认含 discovery.k8s.io/endpointslices ⇒ 走 /api/v1/endpoints。
	// mine 等价判定：ConfigMenu.disabledResources 是否含 "discovery.kuboard/endpointslices" 同族键。
	useSlices := mcpEndpointSlicesEnabled()
	path := "/api/v1"
	if namespace != "" {
		path += "/namespaces/" + namespace
	}
	if useSlices {
		path = "/apis/discovery.k8s.io/v1"
		if namespace != "" {
			path += "/namespaces/" + namespace
		}
		path += "/endpointslices"
	} else {
		path += "/endpoints"
	}
	body, err := mcpApiserverGetJSON(cl, path)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	rawItems := mcpK8sItems(body)

	// orig 投影：{kind, name, namespace, subsets}（subsets 缺省回落 endpoints 字段）
	summaries := make([]any, 0, len(rawItems))
	defaultKind := "Endpoints"
	if useSlices {
		defaultKind = "EndpointSlice"
	}
	for _, it := range rawItems {
		m, _ := it.(map[string]any)
		kind := defaultKind
		if m != nil {
			if k, ok := m["kind"].(string); ok && k != "" {
				kind = k
			}
		}
		name := mcpItemName(it)
		itemNS := ""
		if m != nil {
			if meta, ok := m["metadata"].(map[string]any); ok {
				if ns, ok := meta["namespace"].(string); ok {
					itemNS = ns
				}
			}
		}
		if itemNS == "" {
			itemNS = namespace
		}
		subsets := any(nil)
		if m != nil {
			if v, ok := m["subsets"]; ok {
				subsets = v
			} else if v, ok := m["endpoints"]; ok {
				subsets = v
			}
		}
		summaries = append(summaries, orderedmap.New().
			Put("kind", kind).
			Put("name", name).
			Put("namespace", itemNS).
			Put("subsets", subsets))
	}

	data := orderedmap.New()
	data.Put("items", summaries)
	data.Put("slicesUsed", useSlices)

	suffix := ""
	if useSlices {
		suffix = " slices"
	}
	r := mcpResultOK(fmt.Sprintf("Found %d endpoints%s in cluster %s", len(summaries), suffix, clusterID), data)
	return mcpToolContent(r), nil
}

// mcpEndpointSlicesEnabled 对齐 orig useSlices 判定：disabledResources 含
// discovery.k8s.io/endpointslices ⇒ false（ConfigMenu 读取，缺省禁用 ⇒ false）。
func mcpEndpointSlicesEnabled() bool {
	menu := Current().Conf.LoadConfigMenu()
	return !slices.Contains(menu.DisabledResources, "discovery.k8s.io/endpointslices")
}

// ---------- check_permission ----------

// mcpCheckPermission 实现 check_permission（SelfSubjectAccessReview）。
func mcpCheckPermission(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	verb := mcpArg(args, "verb")
	// orig 签名无 name 参数（tools/list schema 一致）；忽略多余入参
	if verb == "" {
		return mcpToolContent(mcpResultError("invalid argument: verb is required", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}

	// orig：spec = {"resourceAttributes": {...}}——mine 原实现漏掉这层嵌套 ⇒
	// SSAR 请求非法恒失败（data=null，ISSUE-011 e2e 实测挖出）。
	attrs := orderedmap.New()
	attrs.Put("group", apiGroup)
	attrs.Put("resource", resource)
	attrs.Put("verb", verb)
	if namespace != "" {
		attrs.Put("namespace", namespace)
	}
	spec := orderedmap.New()
	spec.Put("resourceAttributes", attrs)
	review := orderedmap.New()
	review.Put("apiVersion", "authorization.k8s.io/v1")
	review.Put("kind", "SelfSubjectAccessReview")
	review.Put("spec", spec)

	body, err := json.Marshal(review)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	resp, status, err := mcpDo(cl, http.MethodPost, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", body)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	// orig retrieve() 只抛 4xx/5xx：SSAR POST 返回 **201 Created**（mine 原只认 200 ⇒
	// 恒失败 data=null，ISSUE-011 对拍挖出）
	if status < 200 || status >= 300 {
		return mcpToolContent(mcpResultError(
			fmt.Sprintf("Error: %d %s", status, truncate(string(resp), 500)), nil)), nil
	}

	var v any
	_ = json.Unmarshal(resp, &v)
	allowed := false
	reason := ""
	if m, ok := v.(map[string]any); ok {
		if st, ok := m["status"].(map[string]any); ok {
			allowed, _ = st["allowed"].(bool)
			if rs, ok := st["reason"].(string); ok {
				reason = rs
			}
		}
	}

	// orig data = {allowed, verb, apiGroup, resource, namespace, reason}（无 name/clusterId；
	// reason 缺省输出 null——namespace 字段恒在）
	data := orderedmap.New()
	data.Put("allowed", allowed)
	data.Put("verb", verb)
	data.Put("apiGroup", apiGroup)
	data.Put("resource", resource)
	data.Put("namespace", namespace)
	if reason == "" {
		data.PutKeep("reason", nil)
	} else {
		data.Put("reason", reason)
	}

	r := mcpResultOK(mcpBoolText(allowed)+" "+verb+" on "+apiGroup+"/"+resource, data)
	return mcpToolContent(r), nil
}

// mcpBoolText 布尔转文案。
func mcpBoolText(b bool) string {
	if b {
		return "allowed"
	}
	return "denied"
}

// ---------- metrics ----------

// mcpGetNodeMetrics 实现 get_node_metrics（metrics.k8s.io）。
//
// ISSUE-011 对齐 orig MetricsTools.get_node_metrics：URL 用 ?name=（不是 path），
// data.items 投影 {name, timestamp, usage:{cpuCores,memoryMiB,memoryBytes}, apiVersion}，
// data={items}，meta={timestamp,clusterId,apiVersion}，404 ⇒ metrics-server 文案。
func mcpGetNodeMetrics(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	name := mcpArg(args, "name")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeCluster, "metrics.k8s.io", "nodes", authz.VerbGet, clusterID, "") {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no get permission on metrics.k8s.io/nodes in "+clusterID, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	// orig resolveMetricsApiVersion：gate 缺省回落 metrics.k8s.io/v1beta1
	apiVersion := "metrics.k8s.io/v1beta1"
	path := "/apis/metrics.k8s.io/v1beta1/nodes"
	if name != "" {
		path += "?name=" + url.QueryEscape(name)
	}
	resp, code, err := mcpDo(cl, http.MethodGet, path, nil)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	if code == http.StatusNotFound {
		return mcpToolContent(mcpResultError(
			"metrics-server not installed or metrics.k8s.io unavailable: "+fmt.Sprintf("%d %s", code, truncate(string(resp), 200)), nil)), nil
	}
	if code != 200 {
		return mcpToolContent(mcpResultError("Error: "+fmt.Sprintf("%d %s", code, truncate(string(resp), 200)), nil)), nil
	}

	var parsed struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Timestamp string         `json:"timestamp"`
			Usage     map[string]any `json:"usage"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resp, &parsed); err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	items := make([]any, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		norm := orderedmap.New()
		norm.Put("name", it.Metadata.Name)
		norm.Put("timestamp", it.Timestamp)
		usage := orderedmap.New()
		if it.Usage != nil {
			if v, ok := it.Usage["cpu"]; ok {
				usage.Put("cpuCores", kbParseCpuToCores(fmt.Sprintf("%v", v)))
			}
			if v, ok := it.Usage["memory"]; ok {
				ms := fmt.Sprintf("%v", v)
				usage.Put("memoryMiB", kbParseMemoryToMiB(ms))
				usage.Put("memoryBytes", kbParseMemoryToBytes(ms))
			}
		}
		norm.Put("usage", usage)
		norm.Put("apiVersion", apiVersion)
		items = append(items, norm)
	}

	data := orderedmap.New()
	data.Put("items", items)
	summary := "Retrieved node metrics from " + clusterID
	if name != "" {
		summary += "/" + name
	} else {
		summary += " (all nodes)"
	}
	r := mcpResultOK(summary, data)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("apiVersion", apiVersion)
	return mcpToolContent(r), nil
}

// kbParseCpuToCores 对齐 KbQuantityUtil.parseCpuToCores（n/u/m/k 后缀 + 裸值；负⇒0；解析失败⇒0）。
func kbParseCpuToCores(cpu string) float64 {
	if cpu == "" {
		return 0
	}
	var val float64
	var err error
	switch {
	case strings.HasSuffix(cpu, "n"):
		val, err = atof(cpu[:len(cpu)-1])
		val /= 1e9
	case strings.HasSuffix(cpu, "u"):
		val, err = atof(cpu[:len(cpu)-1])
		val /= 1e6
	case strings.HasSuffix(cpu, "m"):
		val, err = atof(cpu[:len(cpu)-1])
		val /= 1e3
	case strings.HasSuffix(cpu, "k"):
		val, err = atof(cpu[:len(cpu)-1])
		val *= 1e3
	default:
		val, err = atof(cpu)
	}
	if err != nil || val < 0 {
		return 0
	}
	return val
}

// kbParseMemoryToBytes 对齐 KbQuantityUtil.parseMemoryToBytes（Ki/Mi/Gi/Ti/Pi/Ei + k/K/M/G/T/P/E + 裸值）。
func kbParseMemoryToBytes(mem string) int64 {
	if mem == "" {
		return 0
	}
	mul := 1.0
	core := mem
	suffixes := []struct {
		s string
		m float64
	}{
		{"Ki", 1024}, {"Mi", 1048576}, {"Gi", 1073741824}, {"Ti", 1099511627776},
		{"Pi", 1125899906842624}, {"Ei", 1152921504606846976},
		{"k", 1e3}, {"K", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12}, {"P", 1e15}, {"E", 1e18},
	}
	for _, sf := range suffixes {
		if strings.HasSuffix(mem, sf.s) {
			mul = sf.m
			core = mem[:len(mem)-len(sf.s)]
			break
		}
	}
	f, err := atof(core)
	if err != nil {
		return 0
	}
	b := int64(f * mul)
	if b < 0 {
		return 0
	}
	return b
}

// kbParseMemoryToMiB = bytes / 1048576。
func kbParseMemoryToMiB(mem string) float64 {
	return float64(kbParseMemoryToBytes(mem)) / 1048576.0
}

// atof parseFloat 薄封装。
func atof(s string) (float64, error) {
	return strconv.ParseFloat(strings.TrimSpace(s), 64)
}

// mcpGetPodMetrics 实现 get_pod_metrics（metrics.k8s.io）。
//
// ISSUE-011 对齐 orig MetricsTools.get_pod_metrics：URL 用 ?name=、namespace 可空
// （cluster 级），data.items 投影 {namespace,name,timestamp,containers:[{name,cpuCores,
// memoryMiB,memoryBytes}],usage:{pod 汇总}}，404 ⇒ metrics-server 文案。
func mcpGetPodMetrics(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	scope := authz.ScopeCluster
	if namespace != "" {
		scope = authz.ScopeNamespace
	}
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, scope, "metrics.k8s.io", "pods", authz.VerbGet, clusterID, namespace) {
		msg := "Forbidden: user has no get permission on metrics.k8s.io/pods in " + clusterID
		if namespace != "" {
			msg += "/" + namespace
		}
		return mcpToolContent(mcpResultError(msg, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	apiVersion := "metrics.k8s.io/v1beta1"
	path := "/apis/metrics.k8s.io/v1beta1"
	if namespace != "" {
		path += "/namespaces/" + namespace
	}
	path += "/pods"
	if name != "" {
		path += "?name=" + url.QueryEscape(name)
	}
	resp, code, err := mcpDo(cl, http.MethodGet, path, nil)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	if code == http.StatusNotFound {
		return mcpToolContent(mcpResultError(
			"metrics-server not installed or metrics.k8s.io unavailable: "+fmt.Sprintf("%d %s", code, truncate(string(resp), 200)), nil)), nil
	}
	if code != 200 {
		return mcpToolContent(mcpResultError("Error: "+fmt.Sprintf("%d %s", code, truncate(string(resp), 200)), nil)), nil
	}

	items := mcpNormalizePodMetrics(resp, apiVersion)
	data := orderedmap.New()
	data.Put("items", items)
	summary := "Retrieved pod metrics from " + clusterID
	if namespace != "" {
		summary += "/" + namespace
	} else {
		summary += " (all namespaces)"
	}
	if name != "" {
		summary += "/" + name
	}
	r := mcpResultOK(summary, data)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("apiVersion", apiVersion)
	return mcpToolContent(r), nil
}

// mcpNormalizePodMetrics 对齐 orig normalizePodMetrics 投影。
func mcpNormalizePodMetrics(resp []byte, apiVersion string) []any {
	var parsed struct {
		Items []struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Timestamp  string `json:"timestamp"`
			Containers []struct {
				Name  string         `json:"name"`
				Usage map[string]any `json:"usage"`
			} `json:"containers"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resp, &parsed); err != nil {
		return []any{}
	}
	items := make([]any, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		norm := orderedmap.New()
		norm.Put("namespace", it.Metadata.Namespace)
		norm.Put("name", it.Metadata.Name)
		norm.Put("timestamp", it.Timestamp)
		containers := make([]any, 0, len(it.Containers))
		podCpu, podMemMiB, podMemBytes := 0.0, 0.0, int64(0)
		for _, ct := range it.Containers {
			cn := orderedmap.New()
			cn.Put("name", ct.Name)
			if ct.Usage != nil {
				if v, ok := ct.Usage["cpu"]; ok {
					cores := kbParseCpuToCores(fmt.Sprintf("%v", v))
					cn.Put("cpuCores", cores)
					podCpu += cores
				}
				if v, ok := ct.Usage["memory"]; ok {
					ms := fmt.Sprintf("%v", v)
					miB := kbParseMemoryToMiB(ms)
					bts := kbParseMemoryToBytes(ms)
					cn.Put("memoryMiB", miB)
					cn.Put("memoryBytes", bts)
					podMemMiB += miB
					podMemBytes += bts
				}
			}
			containers = append(containers, cn)
		}
		norm.Put("containers", containers)
		usage := orderedmap.New()
		usage.Put("cpuCores", podCpu)
		usage.Put("memoryMiB", podMemMiB)
		usage.Put("memoryBytes", podMemBytes)
		norm.Put("usage", usage)
		items = append(items, norm)
	}
	return items
}

// ---------- prometheus ----------
//
// 原版经**集群 apiserver 的服务代理**访问 Prometheus（不是直连）：
// 先 resolvePrometheusLocation 找 Prometheus Service，再拼
// /api/v1/namespaces/<ns>/services/http:<name>:<port>/proxy/api/v1/...

// mcpPrometheusQuery 实现 prometheus_query（/api/v1/query）。
func mcpPrometheusQuery(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	// 原版门序：enabled 最先判（早于参数校验）。
	if mcpPromDisabled() {
		return mcpToolContent(mcpPromDisabledResult()), nil
	}
	query := mcpArg(args, "query")
	at := mcpArg(args, "time")
	if query == "" {
		return mcpToolContent(mcpResultError("invalid argument: query is required", nil)), nil
	}
	// H4 门序（对齐 executeQueryInternalTracked:282-319）：
	// REJECT 策略 → 定位（NOT_FOUND）→ scope 膨胀 → rbacPerQuery 授权。
	gate, loc := mcpPromTrackedGates(user, clusterID, query)
	if gate != nil {
		return mcpToolContent(gate), nil
	}
	q := url.Values{"query": []string{query}}
	if at != "" {
		q.Set("time", at)
	}
	body, loc, err := mcpPromGetLoc(clusterID, loc, "/api/v1/query", q, mcpPromTimeoutMillis(mcpArg(args, "timeout")))
	if err != nil {
		return mcpToolContent(mcpPromClassifyErr(clusterID, err)), nil
	}
	// orig：data={raw,normalized}；summary="Retrieved N series from {proxyPath} (clusterId=…)"
	normalized := mcpPromNormalize(body)
	if cfg := mcpPromCfg(); cfg != nil && len(normalized) > cfg.MaxSeriesPerQuery {
		return mcpToolContent(mcpPromLimitResult(clusterID, loc, len(normalized), cfg.MaxSeriesPerQuery, mcpPromSeriesCount(body), false)), nil
	}
	data := orderedmap.New()
	data.Put("raw", body)
	data.Put("normalized", normalized)
	r := mcpResultOK(fmt.Sprintf("Retrieved %d series from %s (clusterId=%s)", len(normalized), loc.proxyPath, clusterID), data)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("promUrl", loc.proxyPath)
	// 聚合/函数查询：回填 aggregationTypes / aggregateScope / policy，
	// dangerLevel 抬到 MEDIUM（上游 executeQueryInternal:378-392）。
	mcpPromApplyAggregationMeta(r, promqlParse(query))
	return mcpToolContent(r), nil
}

// mcpPromSeriesCount 提取 data.result 数组长度（orig extractSeriesCount 简化等价）。
func mcpPromSeriesCount(body any) int {
	m, ok := body.(map[string]any)
	if !ok {
		return 0
	}
	data, _ := m["data"].(map[string]any)
	if data == nil {
		return 0
	}
	res, _ := data["result"].([]any)
	return len(res)
}

// mcpPrometheusQueryRange 实现 prometheus_query_range（/api/v1/query_range）。
func mcpPrometheusQueryRange(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	if mcpPromDisabled() {
		return mcpToolContent(mcpPromDisabledResult()), nil
	}
	query := mcpArg(args, "query")
	start := mcpArg(args, "start")
	end := mcpArg(args, "end")
	step := mcpArg(args, "step")
	if query == "" {
		return mcpToolContent(mcpResultError("invalid argument: query is required", nil)), nil
	}
	// H4 门序同 prometheus_query（query_range 共用 executeQueryInternalTracked）。
	gate, loc := mcpPromTrackedGates(user, clusterID, query)
	if gate != nil {
		return mcpToolContent(gate), nil
	}
	q := url.Values{"query": []string{query}}
	if start != "" {
		q.Set("start", start)
	}
	if end != "" {
		q.Set("end", end)
	}
	if step != "" {
		q.Set("step", step)
	}
	body, loc, err := mcpPromGetLoc(clusterID, loc, "/api/v1/query_range", q, mcpPromTimeoutMillis(mcpArg(args, "timeout")))
	if err != nil {
		return mcpToolContent(mcpPromClassifyErr(clusterID, err)), nil
	}
	// orig：范围查询的 normalized 是**采样点**列表 ⇒ summary 用 "points"，
	// 上限判 maxPointsPerRangeQuery（meta 带 actualPoints + actualSeries）。
	normalized := mcpPromNormalize(body)
	if cfg := mcpPromCfg(); cfg != nil && len(normalized) > cfg.MaxPointsPerRangeQuery {
		return mcpToolContent(mcpPromLimitResult(clusterID, loc, len(normalized), cfg.MaxPointsPerRangeQuery, mcpPromSeriesCount(body), true)), nil
	}
	data := orderedmap.New()
	data.Put("raw", body)
	data.Put("normalized", normalized)
	r := mcpResultOK(fmt.Sprintf("Retrieved %d points from %s (clusterId=%s)", len(normalized), loc.proxyPath, clusterID), data)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("promUrl", loc.proxyPath)
	mcpPromApplyAggregationMeta(r, promqlParse(query))
	return mcpToolContent(r), nil
}

// mcpPrometheusLabelValues 实现 prometheus_label_values（/api/v1/label/<name>/values）。
func mcpPrometheusLabelValues(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	if mcpPromDisabled() {
		return mcpToolContent(mcpPromDisabledResult()), nil
	}
	label := mcpArg(args, "label")
	if label == "" {
		return mcpToolContent(mcpResultError("invalid argument: label is required", nil)), nil
	}
	// H4（labelValuesInternal:186-189 的原序）：先定位（NOT_FOUND），
	// 再按 matchSeries 解析做 per-query 授权 —— 失败时 query 字段是字面量
	// "label_values"（原版 promAuthFailedResult(clusterId, "label_values")）。
	loc := Current().resolvePrometheusLocation(clusterID)
	if loc == nil {
		return mcpToolContent(mcpPromNotFoundResult(clusterID)), nil
	}
	ms := mcpArg(args, "matchSeries")
	if mcpPromCfg().RBACPerQuery {
		authority, err := mcpAuthority(user)
		if err != nil || !mcpPromCheckAuthorities(authority, promqlParse(ms), clusterID) {
			return mcpToolContent(mcpPromAuthFailedResult(clusterID, "label_values")), nil
		}
	}
	q := url.Values{}
	if ms != "" {
		q.Set("match[]", ms)
	}
	body, loc, err := mcpPromGetLoc(clusterID, loc, "/api/v1/label/"+url.PathEscape(label)+"/values", q, mcpPromTimeoutMillis(mcpArg(args, "timeout")))
	if err != nil {
		return mcpToolContent(mcpPromClassifyErr(clusterID, err)), nil
	}
	// orig：data={raw, normalized: [取值列表]}（castToStringList）。
	data := orderedmap.New()
	data.Put("raw", body)
	data.Put("normalized", mcpPromStringList(body))
	r := mcpResultOK("Retrieved label values for "+label+" from "+loc.proxyPath+" (clusterId="+clusterID+")", data)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("promUrl", loc.proxyPath)
	return mcpToolContent(r), nil
}

// mcpPrometheusBuildinfo 实现 prometheus_buildinfo（/api/v1/status/buildinfo）。
func mcpPrometheusBuildinfo(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	if mcpPromDisabled() {
		return mcpToolContent(mcpPromDisabledResult()), nil
	}
	// H4（buildInfoInternal:239-244 的原序）：先定位，再 checkAuthorities(nil)
	// —— 过滤器对 parsed==nil 恒放行 ⇒ 该门在**原版也是空门**（照抄结构，
	// 不额外加严）；权限加载失败按 fail-closed 拒绝（原版此处抛异常走
	// queryError，方向一致）。
	loc := Current().resolvePrometheusLocation(clusterID)
	if loc == nil {
		return mcpToolContent(mcpPromNotFoundResult(clusterID)), nil
	}
	if mcpPromCfg().RBACPerQuery {
		authority, err := mcpAuthority(user)
		if err != nil || !mcpPromCheckAuthorities(authority, nil, clusterID) {
			return mcpToolContent(mcpPromAuthFailedResult(clusterID, "buildinfo")), nil
		}
	}
	body, loc, err := mcpPromGetLoc(clusterID, loc, "/api/v1/status/buildinfo", url.Values{}, mcpPromTimeoutMillis(mcpArg(args, "timeout")))
	if err != nil {
		return mcpToolContent(mcpPromClassifyErr(clusterID, err)), nil
	}
	// orig：data={raw, normalized: <data 对象，缺失时为空对象>}。
	data := orderedmap.New()
	data.Put("raw", body)
	data.Put("normalized", mcpPromNormalizedMap(body))
	r := mcpResultOK("Retrieved buildinfo from "+loc.proxyPath+" (clusterId="+clusterID+")", data)
	r.meta.Put("clusterId", clusterID)
	r.meta.Put("promUrl", loc.proxyPath)
	return mcpToolContent(r), nil
}

// mcpPromNotFoundResult 对齐原 promNotFoundResult：
// meta = {timestamp, clusterId, errorCode:"PROM_NOT_FOUND", discovery:{override,probes,probeFindings}}，
// summary = buildNotFoundSummary（mine 无 per-cluster 覆盖 ⇒ 恒 no-override 分支）。
func mcpPromNotFoundResult(clusterID string) *mcpResult {
	probes, findings := Current().promDescribeDiscovery(clusterID)
	discovery := orderedmap.New()
	discovery.PutKeep("override", nil) // orig：无覆盖配置 ⇒ 显式 null
	discovery.Put("probes", probes)
	discovery.Put("probeFindings", findings)

	meta := orderedmap.New()
	meta.Put("timestamp", mcpNow())
	meta.Put("clusterId", clusterID)
	meta.Put("errorCode", "PROM_NOT_FOUND")
	meta.Put("discovery", discovery)

	summary := "Prometheus not found in cluster " + clusterID + ": no prometheus service discovered.\n\n" +
		"未配置 per-cluster 覆盖（ConfigMcp → prometheus → discovery → perCluster），按内置启发式逐项查找，全部未命中：\n"
	var summarySb938 strings.Builder
	for i, p := range probes {
		fmt.Fprintf(&summarySb938, "  %d. %s\n", i+1, p)
	}
	summary += summarySb938.String()
	summary += "\n修复方式：\n" +
		"  · 若已安装 kube-prometheus-stack，内置启发式已覆盖 operated-prometheus=true 以及\n" +
		"    prometheus-operated / prometheus-k8s / prometheus-kube-prometheus-prometheus 名称模式，\n" +
		"    请确认 Prometheus Pod 已就绪（kubectl get pod -A）且 Service 端点非空。\n" +
		"  · 若确为自定义部署且名称 / label 不在内置链中，可在「系统设置 → MCP Server →\n" +
		"    Prometheus 服务发现配置」为集群 " + clusterID + " 添加 per-cluster 覆盖，例如：\n" +
		"      labelSelector: \"app=my-prometheus\"\n" +
		"      # 或 serviceName: \"my-prometheus\", namespace: \"monitoring\", port: 9090\n" +
		"  · 若尚未安装：请先安装 prometheus-operator (kube-prometheus-stack)。"

	r := mcpResultError(summary, nil)
	r.meta = meta
	return r
}

// mcpPromGetLoc 用**已解析**的 loc 取数——H4 门序要求「先定位（NOT_FOUND）
// → scope 膨胀 → RBAC」都在取数之前，复用 loc 避免二次服务发现。
func mcpPromGetLoc(clusterID string, loc *serviceLocation, path string, q url.Values, timeoutMs int) (any, *serviceLocation, error) {
	s := Current()
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		return nil, loc, err
	}
	u := loc.proxyPath + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	// timeout 透传（上游 parseTimeoutMillis ⇒ RestClient 超时）；<=0 ⇒ 取配置默认值。
	if timeoutMs <= 0 {
		timeoutMs = mcpPromTimeoutMillis("")
	}
	body, err := mcpPromGetWithTimeout(cli, u, timeoutMs)
	if err != nil {
		return nil, loc, err
	}
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return body, loc, nil
	}
	return v, loc, nil
}
