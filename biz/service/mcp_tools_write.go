package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// MCP 写工具实现（**不进 tools/list**，只能经 plan 审批流调用）。
//
// 逐条对齐原版 cn.kuboard.mcp.tool.{K8sResourceTools,NodeTools,WorkloadExtTools}：
//   - 参数校验 → 授权判定 → apiserver 写操作；
//   - dryRun=true 时透传 ?dryRun=All；
//   - summary/data 形态逐字对齐。
//
// 危险等级：写工具一律 MEDIUM/HIGH（delete collection / drain / evict = HIGH）。
func init() {
	RegisterMCPHandler("apply_k8s", mcpApplyK8s)
	RegisterMCPHandler("patch_k8s", mcpPatchK8s)
	RegisterMCPHandler("delete_k8s", mcpDeleteK8s)
	RegisterMCPHandler("delete_k8s_collection", mcpDeleteK8sCollection)
	RegisterMCPHandler("drain_node", mcpDrainNode)
	RegisterMCPHandler("evict_pod", mcpEvictPod)
	RegisterMCPHandler("scale_workload", mcpScaleWorkload)
	RegisterMCPHandler("rollback_workload", mcpRollbackWorkload)
	RegisterMCPHandler("restart_workload", mcpRestartWorkload)
}

// mcpWriteResult 是写工具的返回值（信封 + 是否成功）。
// mcpApplyK8s 实现 apply_k8s。
//
// 自动探测：GET 200 ⇒ PUT（更新）；GET 404 ⇒ POST（创建）。
// summary = "<kind>/<name> applied"（dryRun 时追加 " (dryRun)"）。
func mcpApplyK8s(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	return mcpWriteApplyK8s(user, args)
}

// mcpWriteApplyK8s 是 apply_k8s 的内部实现（plan 流复用）。
func mcpWriteApplyK8s(user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	namespace := mcpArg(args, "namespace")
	yamlBody := mcpArg(args, "yaml")
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: resource is required", nil)), nil
	}
	if yamlBody == "" {
		return mcpToolContent(mcpResultError("invalid argument: yaml is required", nil)), nil
	}

	obj, err := mcpParseYAMLObject(yamlBody)
	if err != nil {
		return mcpToolContent(mcpResultError("invalid argument: failed to parse YAML", nil)), nil
	}
	kind, _ := obj["kind"].(string)
	meta, _ := obj["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	if kind == "" || name == "" {
		return mcpToolContent(mcpResultError(
			"invalid argument: apiVersion, kind, and metadata.name are required", nil)), nil
	}
	if namespace != "" && meta["namespace"] != nil {
		if ns, _ := meta["namespace"].(string); ns != namespace {
			return mcpToolContent(mcpResultError(
				"invalid argument: namespace in YAML ("+ns+") does not match namespace parameter ("+namespace+")", nil)), nil
		}
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbUpdate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks update permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("apply failed: "+err.Error(), nil)), nil
	}

	path := mcpK8sPath(apiGroup, resource, namespace, "")
	body, _ := json.Marshal(obj)

	// 探测是否存在：200 ⇒ PUT；404 ⇒ POST
	_, status, _ := mcpDo(cl, http.MethodGet, path, nil)
	method := http.MethodPost
	if status == 200 {
		method = http.MethodPut
		path = mcpK8sPath(apiGroup, resource, namespace, name)
	}
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, method, path, body)
	if err != nil {
		return mcpToolContent(mcpResultError("apply failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("apply failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("kind", kind)
	data.Put("name", name)
	data.Put("namespace", namespace)
	data.Put("statusCode", code)
	data.Put("response", mcpJSONOrString(resp))

	summary := kind + "/" + name + " applied"
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerMedium
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpPatchK8s 实现 patch_k8s（RFC 6902 JSON Patch）。
//
// summary = "<resource>/<name> patched"（dryRun 时追加 " (dryRun)"）。
func mcpPatchK8s(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: resource is required", nil)), nil
	}
	if name == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}
	patches, _ := args["patches"].([]any)
	if len(patches) == 0 {
		return mcpToolContent(mcpResultError("invalid argument: patches must not be empty", nil)), nil
	}
	for i, p := range patches {
		pm, ok := p.(map[string]any)
		if !ok || pm["op"] == nil || pm["path"] == nil {
			return mcpToolContent(mcpResultError(
				fmt.Sprintf("invalid argument: patches[%d] must contain 'op' and 'path'", i), nil)), nil
		}
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbUpdate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks update permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("patch failed: "+err.Error(), nil)), nil
	}
	body, _ := json.Marshal(patches)
	path := mcpK8sPath(apiGroup, resource, namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodPatch, path, body)
	if err != nil {
		return mcpToolContent(mcpResultError("patch failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("patch failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("resource", resource)
	data.Put("name", name)
	data.Put("namespace", namespace)
	data.Put("statusCode", code)
	data.Put("response", mcpJSONOrString(resp))

	summary := resource + "/" + name + " patched"
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerMedium
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpDeleteK8s 实现 delete_k8s（不存在时幂等成功）。
//
// summary = "<resource>/<name> deleted"（dryRun 时追加 " (dryRun)"）。
func mcpDeleteK8s(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: resource is required", nil)), nil
	}
	if name == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbDelete, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks delete permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("delete failed: "+err.Error(), nil)), nil
	}
	path := mcpK8sPath(apiGroup, resource, namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodDelete, path, nil)
	if err != nil {
		return mcpToolContent(mcpResultError("delete failed: "+err.Error(), nil)), nil
	}
	if code >= 400 && code != http.StatusNotFound {
		return mcpToolContent(mcpResultError("delete failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("resource", resource)
	data.Put("name", name)
	data.Put("namespace", namespace)
	data.Put("statusCode", code)

	summary := resource + "/" + name + " deleted"
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerMedium
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpDeleteK8sCollection 实现 delete_k8s_collection（HIGH）。
//
// summary = "<resource> collection deleted from <cluster>[/<ns>][ (dryRun)] [propagationPolicy=X]"。
func mcpDeleteK8sCollection(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	apiGroup := mcpArg(args, "apiGroup")
	resource := mcpArg(args, "resource")
	namespace := mcpArg(args, "namespace")
	dryRun := mcpArgBool(args, "dryRun")

	policy := mcpArg(args, "propagationPolicy")
	if policy == "" {
		policy = "Background"
	}
	switch policy {
	case "Background", "Foreground", "Orphan":
	default:
		return mcpToolContent(mcpResultError(
			"invalid argument: invalid propagationPolicy '"+policy+
				"' (allowed: Background | Foreground | Orphan)", nil)), nil
	}
	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if resource == "" {
		return mcpToolContent(mcpResultError("invalid argument: resource is required", nil)), nil
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbDelete, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks delete permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("delete collection failed: "+err.Error(), nil)), nil
	}
	path := mcpK8sPath(apiGroup, resource, namespace, "")
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodDelete, path, nil)
	if err != nil {
		return mcpToolContent(mcpResultError("delete collection failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError(
			"delete collection failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("resource", resource)
	if namespace != "" {
		data.Put("namespace", namespace)
	}
	data.Put("propagationPolicy", policy)
	data.Put("statusCode", code)

	summary := resource + " collection deleted from " + clusterID
	if namespace != "" {
		summary += "/" + namespace
	}
	if dryRun {
		summary += " (dryRun)"
	}
	summary += " [propagationPolicy=" + policy + "]"

	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerHigh
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpDrainNode 实现 drain_node（HIGH）：cordon 节点 + 驱逐 Pod。
//
// summary = "node <name> drained (N pods evicted)"（dryRun 时追加 " (dryRun)"）。
func mcpDrainNode(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	nodeName := mcpArg(args, "nodeName")
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if nodeName == "" {
		return mcpToolContent(mcpResultError("invalid argument: nodeName is required", nil)), nil
	}

	authority, err := mcpAuthority(user)
	// 对齐原版 NodeTools.java:86：判 policy/Eviction create，且 namespace
	// **硬编码 "default"**（原版 quirk，照抄）；原版没有 nodes/update 附加门。
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "policy", "Eviction",
		authz.VerbCreate, clusterID, "default") {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks create permission on policy/Eviction", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("drain failed: "+err.Error(), nil)), nil
	}

	// 1) cordon
	cordon := orderedmap.New()
	cordon.Put("spec", orderedmap.New().Put("unschedulable", true))
	cbody, _ := json.Marshal(cordon)
	cpath := "/api/v1/nodes/" + nodeName
	if dryRun {
		cpath += "?dryRun=All"
	}
	if _, code, err := mcpDo(cl, http.MethodPatch, cpath, cbody); err != nil {
		return mcpToolContent(mcpResultError("drain failed: "+err.Error(), nil)), nil
	} else if code >= 400 {
		return mcpToolContent(mcpResultError("drain failed: "+mcpHTTPErrorText(code, ""), nil)), nil
	}

	// 2) 列节点上的 Pod 并逐个驱逐。
	// apiVersion 在循环外探测一次（原版 drain_node:141 detectApiVersion 同款：
	// 一次探测、逐 Pod 复用进 eviction body）。
	apiVersion := mcpEvictAPIVersion(clusterID)
	pods := mcpNodePods(cl, nodeName)
	evicted := 0
	names := []any{}
	for _, pod := range pods {
		ns, _ := pod["namespace"].(string)
		pname, _ := pod["name"].(string)
		if ns == "" || pname == "" {
			continue
		}
		if !dryRun {
			if ok := mcpEvictPodOn(cl, ns, pname, apiVersion); ok {
				evicted++
				names = append(names, ns+"/"+pname)
			}
		} else {
			evicted++
			names = append(names, ns+"/"+pname)
		}
	}

	data := orderedmap.New()
	data.Put("nodeName", nodeName)
	data.Put("cordonApplied", true)
	data.Put("podsEvicted", evicted)
	data.Put("podsEvictedNames", names)

	summary := "node " + nodeName + " drained (" + strconv.Itoa(evicted) + " pods evicted)"
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerHigh
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpNodePods 列某节点上的 Pod（简化：名字 + 命名空间）。
func mcpNodePods(cl *cluster.Client, nodeName string) []map[string]any {
	raw, err := mcpApiserverGet(cl, "/api/v1/pods?fieldSelector=spec.nodeName="+nodeName)
	if err != nil {
		return nil
	}
	var parsed struct {
		Items []struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		out = append(out, map[string]any{"name": it.Metadata.Name, "namespace": it.Metadata.Namespace})
	}
	return out
}

// mcpEvictAPIVersion 对应原版 NodeTools.detectApiVersion（NodeTools.java:243-246）：
// capability 门 apiVersion(clusterId,"policy","Eviction") 非空取值，空则 fallback
// policy/v1beta1（原版逐字：apiVersion != null && !apiVersion.isEmpty() ? … : "policy/v1beta1"）。
//
// URL 形态已核对原版 evictPodInternal（NodeTools.java:280）：URL 固定为
// /api/v1/namespaces/{ns}/pods/{pod}/eviction —— apiVersion **只进 body 不进 URL**，
// 本仓现路径与原版逐字一致，无需 /apis/{apiVersion}/ 改造。
func mcpEvictAPIVersion(clusterID string) string {
	apiVersion := Current().mcpCapabilityAPIVersion(clusterID, "policy", "Eviction")
	if apiVersion == "" { // 门 MISS（entry/value 空）⇒ 原版 fallback
		return "policy/v1beta1"
	}
	return apiVersion
}

// mcpEvictPodOn 驱逐一个 Pod（POST eviction）。
//
// eviction body 的 apiVersion 由调用方按 detectApiVersion 语义传入
// （原版 evictPodInternal:259-261 把 apiVersion 写进 body，kind 恒 Eviction）。
func mcpEvictPodOn(cl *cluster.Client, namespace, podName, apiVersion string) bool {
	eviction := orderedmap.New()
	eviction.Put("apiVersion", apiVersion)
	eviction.Put("kind", "Eviction")
	body, _ := json.Marshal(eviction)
	_, code, err := mcpDo(cl, http.MethodPost,
		"/api/v1/namespaces/"+namespace+"/pods/"+podName+"/eviction", body)
	return err == nil && code < 400
}

// mcpEvictPod 实现 evict_pod（HIGH）。
//
// summary = "pod <ns>/<name> evicted (apiVersion <v>)"（dryRun 时追加 " (dryRun)"）。
func mcpEvictPod(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	podName := mcpArg(args, "name")
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if namespace == "" {
		return mcpToolContent(mcpResultError("invalid argument: namespace is required", nil)), nil
	}
	if podName == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}

	authority, err := mcpAuthority(user)
	// 对齐原版 NodeTools.java:212：判 policy/Eviction create @ 实际 namespace
	//（原版两处驱逐类工具同判据；原 pods/delete 是 Go 自造口径）。
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "policy", "Eviction",
		authz.VerbCreate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks create permission on policy/Eviction", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("evict failed: "+err.Error(), nil)), nil
	}
	// 原版 NodeTools:217 在 evictPodInternal 之前 detectApiVersion（dryRun 也探测、
	// 也进 body/summary）⇒ 这里同样先取门值，dryRun 分支共享。
	apiVersion := mcpEvictAPIVersion(clusterID)
	if !dryRun {
		if !mcpEvictPodOn(cl, namespace, podName, apiVersion) {
			return mcpToolContent(mcpResultError("evict failed: eviction rejected", nil)), nil
		}
	}

	data := orderedmap.New()
	data.Put("namespace", namespace)
	data.Put("podName", podName)
	data.Put("apiVersion", apiVersion)
	data.Put("applied", true)

	summary := "pod " + namespace + "/" + podName + " evicted (apiVersion " + apiVersion + ")"
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerHigh
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpScaleWorkload 实现 scale_workload（deployment / statefulset）。
func mcpScaleWorkload(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	kind := mcpArg(args, "kind")
	replicas := mcpArgInt(args, "replicas", -1)
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if namespace == "" {
		return mcpToolContent(mcpResultError("invalid argument: namespace is required", nil)), nil
	}
	if name == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}
	normalized := strings.ToLower(kind)
	if normalized != "deployment" && normalized != "statefulset" {
		return mcpToolContent(mcpResultError(
			"PARAM_INVALID: kind '"+kind+"' is not supported. Supported kinds: deployment, statefulset", nil)), nil
	}
	if replicas < 0 {
		return mcpToolContent(mcpResultError(
			"PARAM_INVALID: replicas must be >= 0, got "+strconv.Itoa(replicas), nil)), nil
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "apps", normalized+"s", authz.VerbUpdate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks update permission on apps/"+normalized+"s", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("scale failed: "+err.Error(), nil)), nil
	}
	patch := orderedmap.New().Put("spec", orderedmap.New().Put("replicas", replicas))
	body, _ := json.Marshal(patch)
	path := mcpK8sPath("apps", normalized+"s", namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodPatch, path, body)
	if err != nil {
		return mcpToolContent(mcpResultError("scale failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("scale failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("clusterId", clusterID)
	data.Put("namespace", namespace)
	data.Put("name", name)
	data.Put("kind", normalized)
	data.Put("replicas", replicas)
	data.Put("statusCode", code)

	summary := normalized + " " + namespace + "/" + name + " scaled to " + strconv.Itoa(replicas)
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerMedium
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpRollbackWorkload 实现 rollback_workload（仅 deployment）。
func mcpRollbackWorkload(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	kind := mcpArg(args, "kind")
	revision := mcpArgInt(args, "revisionToRollback", -1)
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if namespace == "" {
		return mcpToolContent(mcpResultError("invalid argument: namespace is required", nil)), nil
	}
	if name == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}
	if kind != "" && strings.ToLower(kind) != "deployment" {
		return mcpToolContent(mcpResultError(
			"KIND_NOT_SUPPORTED: rollback only supports deployment, got '"+kind+"'", nil)), nil
	}
	if revision < 0 {
		return mcpToolContent(mcpResultError(
			"PARAM_INVALID: revisionToRollback must be >= 0, got "+strconv.Itoa(revision), nil)), nil
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "apps", "deployments", authz.VerbUpdate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks update permission on apps/deployments", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("rollback failed: "+err.Error(), nil)), nil
	}
	// 原版：把目标 revision 的 ReplicaSet 的 pod template 写回 Deployment
	rsName := fmt.Sprintf("%s-%d", name, revision)
	rsRaw, err := mcpApiserverGetJSON(cl, mcpK8sPath("apps", "replicasets", namespace, rsName))
	if err != nil {
		return mcpToolContent(mcpResultError(
			"rollback failed: revision "+strconv.Itoa(revision)+" not found", nil)), nil
	}
	rsMap, _ := rsRaw.(map[string]any)
	spec, _ := rsMap["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)
	if template == nil {
		return mcpToolContent(mcpResultError(
			"rollback failed: revision "+strconv.Itoa(revision)+" has no pod template", nil)), nil
	}
	patch := orderedmap.New().Put("spec", orderedmap.New().Put("template", template))
	body, _ := json.Marshal(patch)
	path := mcpK8sPath("apps", "deployments", namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodPatch, path, body)
	if err != nil {
		return mcpToolContent(mcpResultError("rollback failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("rollback failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("clusterId", clusterID)
	data.Put("namespace", namespace)
	data.Put("name", name)
	data.Put("revision", revision)
	data.Put("statusCode", code)

	summary := "deployment " + namespace + "/" + name + " rolled back to revision " + strconv.Itoa(revision)
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerHigh
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// mcpRestartWorkload 实现 restart_workload（触发滚动重启）。
func mcpRestartWorkload(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	name := mcpArg(args, "name")
	kind := mcpArg(args, "kind")
	dryRun := mcpArgBool(args, "dryRun")

	if clusterID == "" {
		return mcpToolContent(mcpResultError("invalid argument: clusterId is required", nil)), nil
	}
	if namespace == "" {
		return mcpToolContent(mcpResultError("invalid argument: namespace is required", nil)), nil
	}
	if name == "" {
		return mcpToolContent(mcpResultError("invalid argument: name is required", nil)), nil
	}
	normalized := strings.ToLower(kind)
	if normalized == "" {
		normalized = "deployment"
	}
	if normalized != "deployment" && normalized != "statefulset" {
		return mcpToolContent(mcpResultError(
			"invalid argument: kind '"+kind+"' is not supported", nil)), nil
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "apps", normalized+"s", authz.VerbUpdate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks update permission on apps/"+normalized+"s", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("restart failed: "+err.Error(), nil)), nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	patch := orderedmap.New().Put("spec", orderedmap.New().Put(
		"template", orderedmap.New().Put("metadata", orderedmap.New().Put(
			"annotations", orderedmap.New().Put("kubectl.kuboard.cn/restartedAt", now)))))
	body, _ := json.Marshal(patch)
	path := mcpK8sPath("apps", normalized+"s", namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodPatch, path, body)
	if err != nil {
		return mcpToolContent(mcpResultError("restart failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("restart failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("clusterId", clusterID)
	data.Put("namespace", namespace)
	data.Put("name", name)
	data.Put("kind", normalized)
	data.Put("statusCode", code)

	summary := normalized + " " + namespace + "/" + name + " restarted successfully"
	if dryRun {
		summary = normalized + " " + namespace + "/" + name + " restarted in dryRun mode (no change applied)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerMedium
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// ---------- 小工具 ----------

// mcpParseYAMLObject 解析单文档 YAML（仅支持 JSON 兼容的简单 YAML）。
//
// 原版用 snakeyaml 解析多文档；复刻侧用 JSON 解析 + 简单 key:value YAML 兜底。
func mcpParseYAMLObject(y string) (map[string]any, error) {
	trimmed := strings.TrimSpace(y)
	if trimmed == "" {
		return nil, errors.New("empty yaml")
	}
	if strings.HasPrefix(trimmed, "{") {
		var m map[string]any
		if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
			return nil, err
		}
		return m, nil
	}
	// 简单 YAML（key: value 缩进结构）→ 转 JSON 风格解析
	return mcpParseSimpleYAML(trimmed)
}

// mcpParseSimpleYAML 解析极简 YAML（够用于 metadata.name / kind / apiVersion）。
func mcpParseSimpleYAML(src string) (map[string]any, error) {
	root := map[string]any{}
	stack := []map[string]any{root}
	indents := []int{-1}
	for line := range strings.SplitSeq(src, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		content := strings.TrimSpace(line)
		before, after, ok := strings.Cut(content, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(before)
		val := strings.TrimSpace(after)
		for len(indents) > 1 && indent <= indents[len(indents)-1] {
			stack = stack[:len(stack)-1]
			indents = indents[:len(indents)-1]
		}
		cur := stack[len(stack)-1]
		if val == "" {
			child := map[string]any{}
			cur[key] = child
			stack = append(stack, child)
			indents = append(indents, indent)
			continue
		}
		cur[key] = mcpYAMLScalar(val)
	}
	return root, nil
}

// mcpYAMLScalar 把 YAML 标量转成 Go 值。
func mcpYAMLScalar(v string) any {
	if v == "true" {
		return true
	}
	if v == "false" {
		return false
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return strings.Trim(v, `"'`)
}

// mcpHTTPErrorText 组合 HTTP 错误文案。
func mcpHTTPErrorText(code int, body string) string {
	return strconv.Itoa(code) + " " + http.StatusText(code) + ": " + body
}

// mcpJSONOrString 把响应体转成 JSON 值（失败则原样字符串）。
func mcpJSONOrString(raw []byte) any {
	var v any
	if err := json.Unmarshal(raw, &v); err == nil {
		return v
	}
	return string(raw)
}
