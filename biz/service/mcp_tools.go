package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// MCP 只读工具实现。
//
// 逐条对齐原版 cn.kuboard.mcp.tool.* 的语义：
//   - **授权先判**：不通过 ⇒ KuboardMcpResult.error("Forbidden: …", null)；
//   - **summary/data 形态**：见各函数注释（与原版逐字一致）；
//   - **meta**：原版 Map.of("timestamp", Instant.now().toString())，
//     部分工具额外带 clusterId / namespace；
//   - 工具失败**不是** JSON-RPC error，而是 success=false 的信封。
func init() {
	RegisterMCPHandler("list_clusters", mcpListClusters)
	RegisterMCPHandler("list_namespaces", mcpListNamespaces)
	RegisterMCPHandler("list_workloads", mcpListWorkloads)
	RegisterMCPHandler("get_workload", mcpGetWorkload)
	RegisterMCPHandler("get_workload_history", mcpGetWorkloadHistory)
	RegisterMCPHandler("get_pod", mcpGetPod)
	RegisterMCPHandler("get_pod_logs", mcpGetPodLogs)
	RegisterMCPHandler("list_k8s", mcpListK8s)
	RegisterMCPHandler("get_k8s", mcpGetK8s)
	RegisterMCPHandler("list_events", mcpListEvents)
	RegisterMCPHandler("list_custom_resources", mcpListCustomResources)
	RegisterMCPHandler("list_endpoints", mcpListEndpoints)
	RegisterMCPHandler("check_permission", mcpCheckPermission)
	RegisterMCPHandler("get_node_metrics", mcpGetNodeMetrics)
	RegisterMCPHandler("get_pod_metrics", mcpGetPodMetrics)
	RegisterMCPHandler("prometheus_query", mcpPrometheusQuery)
	RegisterMCPHandler("prometheus_query_range", mcpPrometheusQueryRange)
	RegisterMCPHandler("prometheus_label_values", mcpPrometheusLabelValues)
	RegisterMCPHandler("prometheus_buildinfo", mcpPrometheusBuildinfo)
}

// ---------- 公共辅助 ----------

// mcpAuthority 载入用户授权集。
//
// ⚠️ 先跑账号状态闸 auth.CheckAuthority：原版 MCP 工具方法内的
// provider.checkAuthority(...) 经 KuboardUserAuthorityFactory
// .getKuboardUserAuthority() 走权威缓存 ⇒ 触发 [AccountExpired] /
// [AccountDisabled]。本仓 MCP 面用 API Key 认证、不经契约闸的踢出闸 ⇒
// 被禁用/已过期账号此前仍可全量调用 MCP 工具（含 exec_pod 与 plan 审批执行）。
// 失败按 error 返回，由既有调用方渲染成工具失败信封；正常账号行为不变。
func mcpAuthority(user *auth.User) (*authz.Authority, error) {
	if err := auth.CheckMCPAccountStatus(Current().DB, user); err != nil {
		return nil, err
	}
	return auth.GetAuthority(Current().DB, user.Source, user.ID)
}

// mcpCanClusterList 判定用户对某集群是否有 list 权限
// （原版 scopedProvider.checkAuthority(kuboard, cluster.kuboard.cn, cluster, list, clusterId)）。
//
// ⚠️ Acceptable 必须显式置 true：Evaluate 对 !Acceptable 短路放行
// （pkg/authz/authority.go:175，语义=「该 URL 不走 RBAC」），漏掉它
// ⇒ 判定恒 true、授权形同虚设。原版 checkAuthority 一律
// .acceptable(true)（KuboardScopedToolCallbackProvider.java:101）。
func mcpCanClusterList(authority *authz.Authority, clusterID string) bool {
	return authority.Evaluate(&authz.ApiResource{
		ScopeType:  authz.ScopeKubuddy,
		Group:      "cluster.kuboard.cn",
		Resource:   "cluster",
		Verb:       authz.VerbList,
		Cluster:    clusterID,
		Acceptable: true,
	})
}

// mcpCanK8s 判定用户对 K8s 资源是否有权限。
//
// Acceptable=true 的理由同 mcpCanClusterList（原版 .acceptable(true)）。
func mcpCanK8s(authority *authz.Authority, scope authz.ScopeType, apiGroup, resource string, verb authz.Verb, clusterID, namespace string) bool {
	return authority.Evaluate(&authz.ApiResource{
		ScopeType:  scope,
		Group:      apiGroup,
		Resource:   resource,
		Verb:       verb,
		Cluster:    clusterID,
		Namespace:  namespace,
		Acceptable: true,
	})
}

// mcpCanK8sScoped 按 namespace 是否为空**动态**选作用域：
// 空 ⇒ 集群级（ScopeCluster），非空 ⇒ 命名空间级（ScopeNamespace）。
//
// 对齐原版 K8sResourceTools.checkAuthority（K8sResourceTools.java:992）：
// namespace 非空 ⇒ namespace scope，否则 cluster scope。
// 早前六处通用 K8s 工具硬编码 ScopeNamespace ⇒ namespace 为空时
// Evaluate 因 Namespace=="" 恒 false ⇒ 集群级操作被全部误拒。
func mcpCanK8sScoped(authority *authz.Authority, apiGroup, resource string, verb authz.Verb, clusterID, namespace string) bool {
	scope := authz.ScopeCluster
	if namespace != "" {
		scope = authz.ScopeNamespace
	}
	return mcpCanK8s(authority, scope, apiGroup, resource, verb, clusterID, namespace)
}

// mcpArg 取字符串参数。
func mcpArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

// mcpArgMsg 取字符串参数用于**文案**；参数缺失时返回字面 "null"
// （对齐 Java：@ToolParam 缺失 ⇒ null ⇒ 字符串拼接出 "null"）。
func mcpArgMsg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return "null"
	}
	s, ok := v.(string)
	if !ok {
		return "null"
	}
	return s
}

// mcpArgInt 取整型参数（缺失返回 def）。
func mcpArgInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return def
}

// mcpArgBool 取布尔参数。
func mcpArgBool(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

// mcpMetaWith 返回带 clusterId/namespace 的 meta（原版部分工具如此）。
func mcpMetaWith(clusterID, namespace string) *orderedmap.Map {
	m := orderedmap.New()
	m.Put("timestamp", mcpNow())
	if clusterID != "" {
		m.Put("clusterId", clusterID)
	}
	if namespace != "" {
		m.Put("namespace", namespace)
	}
	return m
}

// mcpApiserverGet 向 apiserver 发 GET 并取文本响应。
func mcpApiserverGet(cl *cluster.Client, path string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, cl.Host+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", &apiServerError{status: resp.StatusCode, body: string(raw)}
	}
	return string(raw), nil
}

// mcpApiserverGetJSON 向 apiserver 发 GET 并解析 JSON。
func mcpApiserverGetJSON(cl *cluster.Client, path string) (any, error) {
	raw, err := mcpApiserverGet(cl, path)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, err
	}
	return v, nil
}

// MCP 写操作 PATCH 时使用的内容类型。
//
// apiserver 按 Content-Type 判定补丁语义，**不接受** application/json：
// 一律 415 Unsupported Media Type（实测：patch_k8s / scale_workload /
// restart_workload / drain_node 全部 415）。故 PATCH 必须显式带上补丁类型。
const (
	// mcpPatchTypeJSON 是 RFC 6902 JSON Patch（[{op,path,value}] 数组）。
	mcpPatchTypeJSON = "application/json-patch+json"
	// mcpPatchTypeStrategic 是 strategic merge patch（内建类型按字段语义合并）。
	mcpPatchTypeStrategic = "application/strategic-merge-patch+json"
	// mcpPatchTypeMerge 是 JSON merge patch（RFC 7386）。原版对 Node 的 cordon 与
	// /scale 子资源都用它；strategic 对这两处语义不同，不混用。
	mcpPatchTypeMerge = "application/merge-patch+json"
)

// mcpDo 向 apiserver 发一个带 body 的请求（返回 body / 状态码）。
//
// Content-Type 默认 application/json；PATCH 一律用 mcpDoPatch。
func mcpDo(cl *cluster.Client, method, path string, body []byte) ([]byte, int, error) {
	return mcpDoWithContentType(cl, method, path, body, "application/json")
}

// mcpDoPatch 向 apiserver 发 PATCH，contentType 决定补丁语义
// （mcpPatchTypeJSON / mcpPatchTypeStrategic）。
func mcpDoPatch(cl *cluster.Client, path string, body []byte, contentType string) ([]byte, int, error) {
	return mcpDoWithContentType(cl, http.MethodPatch, path, body, contentType)
}

// mcpDoWithContentType 是 mcpDo / mcpDoPatch 的共同实现。
func mcpDoWithContentType(cl *cluster.Client, method, path string, body []byte, contentType string) ([]byte, int, error) {
	var rdr io.Reader
	if len(body) > 0 {
		rdr = strings.NewReader(string(body))
	}
	req, err := http.NewRequest(method, cl.Host+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", contentType)
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

// truncate 按 rune 截断并追加省略号（oekit/pkg/stringx.FirstN）。
func truncate(s string, n int) string {
	return stringx.FirstN(s, n, "...")
}

// mcpClusterClient 取集群客户端（失败 ⇒ error 信封）。
func mcpClusterClient(clusterID string) (*cluster.Client, error) {
	s := Current()
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		// 与原版一致：cluster.kuboard.cn/v4/Cluster/<id> is not found.
		return nil, fmt.Errorf("%s", clusterNotFoundMessage(clusterID))
	}
	return cluster.BuildClient(&row)
}

// ---------- list_clusters ----------

// mcpListClusters 实现 list_clusters。
//
// 原版：先判 cluster.kuboard.cn/cluster 的 list 权限；
// data = {"clusters":[{id,name}],"count":N}；summary = "Found N clusters"。
func mcpListClusters(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	authority, err := mcpAuthority(user)
	if err != nil {
		return mcpToolContent(mcpResultError("Forbidden: user has no list permission on clusters", nil)), nil
	}
	if !mcpCanClusterList(authority, "") {
		return mcpToolContent(mcpResultError("Forbidden: user has no list permission on clusters", nil)), nil
	}

	// 原版 selectCluster(..., readyStatusOnly=true) 的过滤：
	// import_status = 'success' AND cache_health_status = 'ready' AND deleted = 0，
	// 按 name 升序。（实测：原版对探针集群返回 0 个 —— 它们是 error 态。）
	var rows []db.TableCluster
	if err := Current().DB.
		Where("deleted = ?", 0).
		Where("import_status = ?", "success").
		Where("cache_health_status = ?", "ready").
		Order("name ASC").Find(&rows).Error; err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}

	list := make([]any, 0, len(rows))
	for i := range rows {
		if !mcpCanClusterList(authority, rows[i].ID) {
			continue
		}
		item := orderedmap.New()
		item.Put("id", rows[i].ID)
		item.Put("name", rows[i].Name)
		list = append(list, item)
	}

	data := orderedmap.New()
	data.Put("clusters", list)
	data.Put("count", len(list))

	summary := fmt.Sprintf("Found %d clusters", len(list))
	return mcpToolContent(mcpResultOK(summary, data)), nil
}

// ---------- list_namespaces ----------

// mcpListNamespaces 实现 list_namespaces。
//
// 原版：判 cluster 权限 → 从集群缓存树里找集群 → 汇总其命名空间；
// data = {"clusterId":id,"namespaces":[...]}；
// summary = "Found N namespaces in cluster <id>"。
func mcpListNamespaces(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	clusterMsg := mcpArgMsg(args, "clusterId")
	authority, err := mcpAuthority(user)
	if err != nil {
		return mcpToolContent(mcpResultError("Forbidden: user has no list permission on cluster "+clusterMsg, nil)), nil
	}
	if !mcpCanClusterList(authority, clusterID) {
		return mcpToolContent(mcpResultError("Forbidden: user has no list permission on cluster "+clusterMsg, nil)), nil
	}

	namespaces := mcpClusterNamespaces(clusterID)
	if namespaces == nil {
		return mcpToolContent(mcpResultError("cluster "+clusterMsg+" not found", nil)), nil
	}

	data := orderedmap.New()
	data.Put("clusterId", clusterID)
	data.Put("namespaces", namespaces)

	summary := fmt.Sprintf("Found %d namespaces in cluster %s", len(namespaces), clusterID)
	return mcpToolContent(mcpResultOK(summary, data)), nil
}

// mcpClusterNamespaces 从集群同步数据里取集群的命名空间列表；
// 集群不存在（无任何同步数据）⇒ nil。
// ISSUE-011 对拍修复：orig = cluster tree children = **namespace 对象列表**
// （kube-public/kube-node-lease 这类无 Pod 的 ns 也必须在列——原实现从 pods
// 推导 ⇒ 漏 2 个 ns，实测 11 vs live 13）。
func mcpClusterNamespaces(clusterID string) []string {
	var rows []db.TableClusterSyncData
	err := Current().DB.
		Where("cluster_id = ? AND k8s_resource_name = ?", clusterID, "namespaces").
		Order("k8s_name ASC").
		Find(&rows).Error
	if err != nil || len(rows) == 0 {
		// 无 namespace 同步数据 ⇒ 回落旧 pods 推导（保底不空）
		return mcpClusterNamespacesFromPods(clusterID)
	}
	out := make([]string, 0, len(rows))
	for i := range rows {
		if rows[i].K8sName != "" {
			out = append(out, rows[i].K8sName)
		}
	}
	if len(out) == 0 {
		return mcpClusterNamespacesFromPods(clusterID)
	}
	return out
}

// mcpClusterNamespacesFromPods 旧的 pods 推导（回落保底用）。
func mcpClusterNamespacesFromPods(clusterID string) []string {
	var rows []db.TableClusterSyncData
	err := Current().DB.
		Where("cluster_id = ? AND k8s_namespace IS NOT NULL", clusterID).
		Where("k8s_resource_name = ?", "pods").
		Order("k8s_namespace ASC").
		Find(&rows).Error
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(rows))
	for i := range rows {
		ns := rows[i].K8sNamespace
		if ns == nil || *ns == "" || seen[*ns] {
			continue
		}
		seen[*ns] = true
		out = append(out, *ns)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---------- list_workloads / get_workload ----------

// mcpListWorkloads 实现 list_workloads。
//
// 原版：从集群缓存分别查 deployments / statefulsets / daemonsets（各取名字列表）；
// data = {"clusterId","namespace","deployments","statefulsets","daemonsets"}；
// summary = "Found N workloads in <cluster>/<ns>"。
func mcpListWorkloads(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")

	deployments := mcpWorkloadNames(clusterID, namespace, "apps", "deployments")
	statefulsets := mcpWorkloadNames(clusterID, namespace, "apps", "statefulsets")
	daemonsets := mcpWorkloadNames(clusterID, namespace, "apps", "daemonsets")
	total := len(deployments) + len(statefulsets) + len(daemonsets)

	data := orderedmap.New()
	data.Put("clusterId", clusterID)
	data.Put("namespace", namespace)
	data.Put("deployments", deployments)
	data.Put("statefulsets", statefulsets)
	data.Put("daemonsets", daemonsets)

	summary := fmt.Sprintf("Found %d workloads in %s/%s", total, clusterID, namespace)
	return mcpToolContent(mcpResultOK(summary, data)), nil
}

// mcpWorkloadNames 列出缓存里的某类工作负载名字。
func mcpWorkloadNames(clusterID, namespace, apiGroup, resource string) []string {
	var rows []db.TableClusterSyncData
	q := Current().DB.
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?", clusterID, apiGroup, resource)
	if namespace != "" {
		q = q.Where("k8s_namespace = ?", namespace)
	}
	q = q.Order("k8s_name ASC").Limit(100)
	if err := q.Find(&rows).Error; err != nil {
		return []string{}
	}
	out := make([]string, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].K8sName)
	}
	return out
}

// mcpGetWorkload 实现 get_workload。
//
// 原版：按 kind（Deployment/StatefulSet/DaemonSet）+ namespace + name 查缓存；
// data = 缓存对象内容；summary = "Found <kind> <name> in <cluster>/<ns>"。
func mcpGetWorkload(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	kind := mcpArg(args, "kind")

	apiGroup, resource := mcpWorkloadResource(kind)
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: kind is required", nil)), nil
	}

	// 执行期 RBAC（对齐原版 WorkloadTools.java:160-162 的 checkAuthority：
	// namespace scope + apps/<kind>s + get）。tools/list 的裁剪挡不住
	// tools/call 直调 ⇒ 必须在进函数查库前判定。
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "apps", resource, authz.VerbGet, clusterID, namespace) {
		return mcpToolContent(mcpResultError("Forbidden: user has no get permission on "+kind+" "+name, nil)), nil
	}

	var rows []db.TableClusterSyncData
	q := Current().DB.
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ? AND k8s_name = ?",
			clusterID, apiGroup, resource, name)
	if namespace != "" {
		q = q.Where("k8s_namespace = ?", namespace)
	}
	q = q.Limit(1)
	if err := q.Find(&rows).Error; err != nil || len(rows) == 0 {
		return mcpToolContent(mcpResultError(
			"Workload "+kind+"/"+name+" not found in "+clusterID+"/"+namespace, nil)), nil
	}

	var data any
	if rows[0].K8sObjectContent != nil && *rows[0].K8sObjectContent != "" {
		var v any
		if err := json.Unmarshal([]byte(*rows[0].K8sObjectContent), &v); err == nil {
			data = v
		} else {
			data = *rows[0].K8sObjectContent
		}
	}

	summary := "Found " + kind + " " + name + " in " + clusterID + "/" + namespace
	return mcpToolContent(mcpResultOK(summary, data)), nil
}

// mcpWorkloadResource 把 kind 映射到 apiGroup/resource。
func mcpWorkloadResource(kind string) (string, string) {
	switch strings.ToLower(kind) {
	case "deployment", "deployments":
		return "apps", "deployments"
	case "statefulset", "statefulsets":
		return "apps", "statefulsets"
	case "daemonset", "daemonsets":
		return "apps", "daemonsets"
	}
	return "", ""
}

// ---------- get_workload_history ----------

// mcpGetWorkloadHistory 实现 get_workload_history。
//
// 原版：列该 workload 拥有的 ReplicaSet ⇒ 历史 revision 列表。
func mcpGetWorkloadHistory(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	kind := strings.ToLower(strings.TrimSpace(mcpArg(args, "kind")))
	if kind == "" {
		kind = "deployment"
	}

	// 执行期 RBAC（对齐原版 WorkloadExtTools.java:409-410：
	// checkAuthority("apps","replicasets","list",clusterId,namespace)）。
	// 原版此处先做参数校验再判授权，Go 侧无参数校验（另见新发现台账）。
	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "apps", "replicasets", authz.VerbList, clusterID, namespace) {
		return mcpToolContent(mcpResultError("forbidden: user lacks list permission on apps/replicasets", nil)), nil
	}

	apiGroup, resource := mcpWorkloadResource(kind)
	if resource == "" {
		return mcpToolContent(mcpResultError("KIND_NOT_SUPPORTED: "+kind, nil)), nil
	}
	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError(err.Error(), nil)), nil
	}
	// workload 不存在 ⇒ 原版文案 "<kind> <ns>/<name> not found"
	if _, gerr := mcpApiserverGetJSON(cl, mcpK8sPath(apiGroup, resource, namespace, name)); gerr != nil {
		return mcpToolContent(mcpResultError(kind+" "+namespace+"/"+name+" not found", nil)), nil
	}

	// 只有 Deployment 有 ReplicaSet 历史；StatefulSet 等原版同样返回空 history。
	history := []any{}
	if resource == "deployments" {
		for _, row := range mcpReplicaSetHistory(cl, namespace, name) {
			item := orderedmap.New()
			item.Put("revision", row.revision)
			item.Put("replicas", row.replicas)
			item.Put("image", row.image)
			item.Put("createdAt", row.createdAt)
			history = append(history, item)
		}
	}

	data := orderedmap.New()
	data.Put("kind", mcpKindTitle(kind))
	data.Put("name", name)
	data.Put("history", history)

	summary := fmt.Sprintf("Found %d revisions for %s %s/%s", len(history), kind, namespace, name)
	return mcpToolContent(mcpResultOK(summary, data)), nil
}

// mcpHistoryRow 是 get_workload_history 里 history 数组的一项。
type mcpHistoryRow struct {
	revision int
	replicas int
	image    string
	// createdAt 用 json.Number 保留 "1796888512.0" 这种一位小数形态，
	// 与原版 Jackson 输出的 epoch 秒保持一致（float64 会被 Go 省略 .0）。
	createdAt json.Number
}

// mcpReplicaSetHistory 列 Deployment 的 ReplicaSet 历史（按 revision 倒序）。
//
// 直查 apiserver：ClusterSync 的资源清单里没有 replicasets，
// 读同步缓存永远得到 0 条（原实现即因此恒返回空）。
func mcpReplicaSetHistory(cl *cluster.Client, namespace, name string) []mcpHistoryRow {
	listRaw, err := mcpApiserverGetJSON(cl, mcpK8sPath("apps", "replicasets", namespace, ""))
	if err != nil {
		return nil
	}
	rows := make([]mcpHistoryRow, 0, 8)
	for _, item := range mcpK8sItems(listRaw) {
		m, _ := item.(map[string]any)
		meta, _ := m["metadata"].(map[string]any)
		rsName, _ := meta["name"].(string)
		// 归属判定：优先 ownerReferences（kind=Deployment 且 name 相同），
		// 缺失时退回名字前缀（<deploy>-<hash>）。
		if !mcpOwnedByKind(m, "Deployment", name) && !strings.HasPrefix(rsName, name+"-") {
			continue
		}
		revision := mcpObjectRevision(item)
		if revision <= 0 {
			continue
		}
		spec, _ := m["spec"].(map[string]any)
		replicas := 0
		if v, ok := spec["replicas"].(float64); ok {
			replicas = int(v)
		}
		rows = append(rows, mcpHistoryRow{
			revision:  revision,
			replicas:  replicas,
			image:     mcpTemplateImage(spec),
			createdAt: mcpEpochSeconds(meta),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].revision > rows[j].revision })
	return rows
}

// mcpOwnedByKind 判断对象的 ownerReferences 是否含指定 kind+name。
func mcpOwnedByKind(obj map[string]any, kind, name string) bool {
	meta, _ := obj["metadata"].(map[string]any)
	owners, _ := meta["ownerReferences"].([]any)
	for _, o := range owners {
		om, _ := o.(map[string]any)
		if k, _ := om["kind"].(string); k == kind {
			if n, _ := om["name"].(string); n == name {
				return true
			}
		}
	}
	return false
}

// mcpTemplateImage 取 pod template 第一个容器的 image。
func mcpTemplateImage(spec map[string]any) string {
	tmpl, _ := spec["template"].(map[string]any)
	pspec, _ := tmpl["spec"].(map[string]any)
	containers, _ := pspec["containers"].([]any)
	if len(containers) == 0 {
		return ""
	}
	c0, _ := containers[0].(map[string]any)
	image, _ := c0["image"].(string)
	return image
}

// mcpEpochSeconds 把 creationTimestamp 转成 epoch 秒（一位小数，对齐原版输出）。
func mcpEpochSeconds(meta map[string]any) json.Number {
	raw, _ := meta["creationTimestamp"].(string)
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return json.Number(strconv.FormatFloat(float64(t.Unix()), 'f', 1, 64))
	}
	return json.Number("0")
}

// mcpKindTitle 把资源 kind 的首字母大写（deployment ⇒ Deployment），
// 用于 data.kind（与原版一致）。
func mcpKindTitle(kind string) string {
	if kind == "" {
		return ""
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}

// ---------- get_pod / get_pod_logs ----------

// mcpGetPod 实现 get_pod：直查 apiserver，data = 原始响应文本。
func mcpGetPod(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "", "pods", authz.VerbGet, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no get permission on pods in "+clusterID+"/"+namespace, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	resp, err := mcpApiserverGet(cl, "/api/v1/namespaces/"+namespace+"/pods/"+name)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	// ISSUE-011：orig data = 解析后的对象（不是文本）
	var obj any
	_ = json.Unmarshal([]byte(resp), &obj)

	summary := "Found Pod " + name + " in " + clusterID + "/" + namespace
	r := mcpResultOK(summary, obj)
	r.meta = mcpMetaWith(clusterID, namespace)
	return mcpToolContent(r), nil
}

// mcpGetPodLogs 实现 get_pod_logs。
//
// data = {"podName","namespace","logs","tailLines","container","previous","sinceSeconds"}；
// summary = "Returned logs for Pod <name> in <cluster>/<ns>"。
func mcpGetPodLogs(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	container := mcpArg(args, "container")
	previous := mcpArgBool(args, "previous")
	tailLines := min(mcpArgInt(args, "tailLines", 100), 1000)
	sinceSeconds := mcpArgInt(args, "sinceSeconds", -1)

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "", "pods", authz.VerbGet, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"Forbidden: user has no get permission on pods in "+clusterID+"/"+namespace, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}

	q := url.Values{}
	q.Set("tailLines", strconv.Itoa(tailLines))
	q.Set("timeoutSeconds", "10")
	if container != "" {
		q.Set("container", container)
	}
	if previous {
		q.Set("previous", "true")
	}
	if sinceSeconds >= 0 {
		q.Set("sinceSeconds", strconv.Itoa(sinceSeconds))
	}
	logs, err := mcpApiserverGet(cl, "/api/v1/namespaces/"+namespace+"/pods/"+name+"/log?"+q.Encode())
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	if logs == "" {
		logs = "No logs available for pod " + name
	}

	data := orderedmap.New()
	data.Put("podName", name)
	data.Put("namespace", namespace)
	data.Put("logs", logs)
	data.Put("tailLines", tailLines)
	data.Put("container", container)
	data.Put("previous", previous)
	data.Put("sinceSeconds", sinceSeconds)

	summary := "Returned logs for Pod " + name + " in " + clusterID + "/" + namespace
	r := mcpResultOK(summary, data)
	r.meta = mcpMetaWith(clusterID, namespace)
	return mcpToolContent(r), nil
}
