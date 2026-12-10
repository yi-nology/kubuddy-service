package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"gopkg.in/yaml.v3"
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
// ---------- 写工具共用判定（对齐原版 K8sResourceTools / NodeTools / WorkloadExtTools） ----------

// mcpClusterScopedKinds 是 cluster-scoped 的内建 Kind 清单
// （逐条照抄原版 K8sResourceTools.CLUSTER_SCOPED_KINDS）。
// mcpClusterScopedResources 是常见的集群级资源（复数），用于 list_k8s 的
// meta.scope 判定（原版 resolveNamespaced 走 discovery，这里用固定集合兜底）。
var mcpClusterScopedResources = map[string]bool{
	"nodes":                           true,
	"namespaces":                      true,
	"persistentvolumes":               true,
	"clusterroles":                    true,
	"clusterrolebindings":             true,
	"customresourcedefinitions":       true,
	"storageclasses":                  true,
	"priorityclasses":                 true,
	"runtimeclasses":                  true,
	"volumeattachments":               true,
	"ingressclasses":                  true,
	"validatingwebhookconfigurations": true,
	"mutatingwebhookconfigurations":   true,
	"apiservices":                     true,
	"componentstatuses":               true,
	"flowschemas":                     true,
	"prioritylevelconfigurations":     true,
	"csidrivers":                      true,
	"csinodes":                        true,
}

var mcpClusterScopedKinds = map[string]bool{
	"Namespace": true, "Node": true, "PersistentVolume": true,
	"StorageClass": true, "ClusterRole": true, "ClusterRoleBinding": true,
	"CustomResourceDefinition": true, "PodSecurityPolicy": true,
	"PriorityClass": true, "RuntimeClass": true, "VolumeAttachment": true,
	"CSIDriver": true, "CSINode": true, "IngressClass": true,
	"APIService": true, "MutatingWebhookConfiguration": true,
	"ValidatingWebhookConfiguration": true, "ValidatingAdmissionPolicy": true,
	"ValidatingAdmissionPolicyBinding": true,
}

// mcpKindResources 是内建 Kind → 复数 resource 的映射，供 apply_k8s 做
// 「参数与 YAML 必须描述同一对象」的一致性校验。
//
// 查不到 ⇒ **跳过**该校验：原版走集群 discovery 解析 Kind，复刻侧没有等价的
// 可靠来源，宁可不判，也不误判（误判会把合法调用挡在门外）。
var mcpKindResources = map[string]string{
	"Pod": "pods", "Service": "services", "ConfigMap": "configmaps",
	"Secret": "secrets", "ServiceAccount": "serviceaccounts",
	"PersistentVolume": "persistentvolumes", "PersistentVolumeClaim": "persistentvolumeclaims",
	"Namespace": "namespaces", "Node": "nodes", "Event": "events",
	"Endpoints": "endpoints", "LimitRange": "limitranges",
	"ResourceQuota": "resourcequotas", "ReplicationController": "replicationcontrollers",
	"Deployment": "deployments", "StatefulSet": "statefulsets",
	"DaemonSet": "daemonsets", "ReplicaSet": "replicasets",
	"Job": "jobs", "CronJob": "cronjobs",
	"Ingress": "ingresses", "IngressClass": "ingressclasses",
	"NetworkPolicy": "networkpolicies", "StorageClass": "storageclasses",
	"HorizontalPodAutoscaler": "horizontalpodautoscalers",
	"PodDisruptionBudget":     "poddisruptionbudgets",
	"Role":                    "roles", "RoleBinding": "rolebindings",
	"ClusterRole": "clusterroles", "ClusterRoleBinding": "clusterrolebindings",
	"CustomResourceDefinition": "customresourcedefinitions",
	"PriorityClass":            "priorityclasses", "RuntimeClass": "runtimeclasses",
	"APIService":                     "apiservices",
	"MutatingWebhookConfiguration":   "mutatingwebhookconfigurations",
	"ValidatingWebhookConfiguration": "validatingwebhookconfigurations",
}

// mcpRejectedMetadataFields 是不允许出现在 apply_k8s YAML metadata 里的字段。
// 服务端拥有这些字段，客户端带上必然冲突（原版 REJECTED_METADATA_FIELDS 照抄）。
var mcpRejectedMetadataFields = []string{
	"uid", "resourceVersion", "generation", "creationTimestamp", "selfLink", "managedFields",
}

// mcpParamYAML 构造 apply_k8s 的「参数与 YAML 不一致」失败结果。
//
// 原版判据是 422 语义：不是解析失败，而是调用方把两个不同对象拼在了一起，
// 所以 data 里回带 field / paramValue / yamlValue，让 Agent 能自己纠正参数。
func mcpParamYAML(field, param, yamlValue string) *mcpResult {
	data := orderedmap.New()
	data.Put("field", field)
	data.Put("paramValue", param)
	data.Put("yamlValue", yamlValue)
	return mcpResultError("apply_param_yaml_mismatch: "+field+" (param="+param+", yaml="+yamlValue+
		"). Ensure the LLM's arguments and YAML describe the same resource.", data)
}

// mcpDryRunUnsupported 对应原版对 422 的处置：集群不支持 dryRun 时，
// 它既不是成功、也不是普通失败 —— success=false + dryRunUnsupported=true +
// data.dryRunUnsupported，summary 固定为 "dryRun not supported by the cluster"。
func mcpDryRunUnsupported(danger string, dryRun bool) *mcpResult {
	data := orderedmap.New()
	data.Put("dryRunUnsupported", true)
	r := mcpResultError("dryRun not supported by the cluster", data)
	r.dangerLevel = danger
	r.dryRun = dryRun
	r.dryRunUnsupported = true
	return r
}

// mcpIsDryRunUnsupported 判定一次失败是否属于「集群不支持 dryRun」。
func mcpIsDryRunUnsupported(code int, dryRun bool) bool {
	return dryRun && code == http.StatusUnprocessableEntity
}

// mcpRespMetadata 从 apiserver 响应体里取 metadata（取不到 ⇒ nil）。
func mcpRespMetadata(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m["metadata"]
}

// mcpRespField 从 apiserver 响应体里取嵌套字段（取不到 ⇒ nil）。
func mcpRespField(raw []byte, path ...string) any {
	var cur any
	if err := json.Unmarshal(raw, &cur); err != nil {
		return nil
	}
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

// mcpKindTitle 把 kind 首字母大写（原版 WorkloadExtTools.capital 同款）。
func mcpKindTitleOf(kind string) string {
	if kind == "" {
		return kind
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}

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
	// 多文档 YAML 一律拒绝：原版只解第一个文档，其余静默丢弃。
	for _, line := range strings.Split(yamlBody, "\n") {
		if strings.TrimSpace(line) == "---" {
			return mcpToolContent(mcpResultError("invalid argument: multi-doc YAML not supported", nil)), nil
		}
	}

	obj, err := mcpParseYAMLObject(yamlBody)
	if err != nil || len(obj) == 0 {
		return mcpToolContent(mcpResultError("invalid argument: failed to parse YAML", nil)), nil
	}
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		return mcpToolContent(mcpResultError("invalid argument: metadata is required", nil)), nil
	}
	for _, f := range mcpRejectedMetadataFields {
		if v, ok := meta[f]; ok && v != nil {
			return mcpToolContent(mcpResultError(
				"invalid argument: metadata."+f+" must not be specified", nil)), nil
		}
	}
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	name, _ := meta["name"].(string)
	if apiVersion == "" || kind == "" || name == "" {
		return mcpToolContent(mcpResultError(
			"invalid argument: apiVersion, kind, and metadata.name are required", nil)), nil
	}

	// 参数与 YAML 必须描述同一个对象（原版 apply_param_yaml_mismatch）。
	yamlGroup := ""
	if i := strings.Index(apiVersion, "/"); i >= 0 {
		yamlGroup = apiVersion[:i]
	}
	if apiGroup != yamlGroup {
		return mcpToolContent(mcpParamYAML("apiGroup", apiGroup, yamlGroup)), nil
	}
	if want, ok := mcpKindResources[kind]; ok && want != resource {
		return mcpToolContent(mcpParamYAML("resource", resource, want)), nil
	}
	yamlNS, _ := meta["namespace"].(string)
	if yamlNS != namespace {
		return mcpToolContent(mcpParamYAML("namespace", namespace, yamlNS)), nil
	}
	clusterScoped := mcpClusterScopedKinds[kind]
	if !clusterScoped && namespace == "" {
		return mcpToolContent(mcpResultError(
			"invalid argument: namespace required for namespaced resource", nil)), nil
	}

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbCreate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks create permission on "+apiGroup+"/"+resource, nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("apply failed: "+err.Error(), nil)), nil
	}

	// 路径按 **YAML 的 apiVersion** 拼（原版同款）：写死 /v1 会把
	// autoscaling/v2 这类非 v1 组版本打到错误的 API 版本上。
	ver := "v1"
	if i := strings.Index(apiVersion, "/"); i >= 0 && apiVersion[i+1:] != "" {
		ver = apiVersion[i+1:]
	}
	apiPrefix := "/api/v1"
	if apiGroup != "" {
		apiPrefix = "/apis/" + apiGroup + "/" + ver
	}
	base := apiPrefix
	if namespace != "" {
		base += "/namespaces/" + namespace
	}
	objPath := base + "/" + resource + "/" + name

	// 探测是否存在：**必须按名 GET 单个对象**。集合路径（不带 name）恒 200，
	// 会把「不存在」误判成「已存在」而走 PUT ⇒ 对不存在的对象 PUT 被 404 拒绝
	//（新建资源因此完全不可用，dry-run 同样失败 ⇒ 连审批计划都进不去）。
	body, _ := json.Marshal(obj)
	_, status, _ := mcpDo(cl, http.MethodGet, objPath, nil)
	exists := status == http.StatusOK

	// 原版判据分两次授权：create 打头，对象已存在时再要 update。
	method, path := http.MethodPost, base+"/"+resource
	if exists {
		if !mcpCanK8sScoped(authority, apiGroup, resource, authz.VerbUpdate, clusterID, namespace) {
			return mcpToolContent(mcpResultError(
				"forbidden: user lacks update permission on "+apiGroup+"/"+resource, nil)), nil
		}
		method, path = http.MethodPut, objPath
	}
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, method, path, body)
	if err != nil {
		return mcpToolContent(mcpResultError("apply failed: "+err.Error(), nil)), nil
	}
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerMedium, true)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("apply failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("kind", kind)
	data.Put("name", name)
	if namespace != "" {
		data.Put("namespace", namespace)
	}
	if exists {
		data.Put("action", "updated")
	} else {
		data.Put("action", "created")
	}
	data.Put("applied", true)
	if respMeta := mcpRespMetadata(resp); respMeta != nil {
		data.Put("metadata", respMeta)
	}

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
	// RFC 6902 只认这六种 op：拼错的 op 在本地就拒，不漏到 apiserver。
	rfc6902Ops := map[string]bool{
		"add": true, "remove": true, "replace": true, "move": true, "copy": true, "test": true,
	}
	for i, p := range patches {
		pm, ok := p.(map[string]any)
		if !ok || pm["op"] == nil || pm["path"] == nil {
			return mcpToolContent(mcpResultError(
				fmt.Sprintf("invalid argument: patches[%d] must contain 'op' and 'path'", i), nil)), nil
		}
		if op, _ := pm["op"].(string); !rfc6902Ops[op] {
			return mcpToolContent(mcpResultError(fmt.Sprintf(
				"invalid argument: patches[%d] has invalid op '%s' (RFC 6902: add/remove/replace/move/copy/test)", i, op), nil)), nil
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
	path := mcpK8sPathV(cl, apiGroup, resource, namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	// RFC 6902 JSON Patch ⇒ 必须 application/json-patch+json（否则 415）。
	resp, code, err := mcpDoPatch(cl, path, body, mcpPatchTypeJSON)
	if err != nil {
		return mcpToolContent(mcpResultError("patch failed: "+err.Error(), nil)), nil
	}
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerMedium, true)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("patch failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("resource", resource)
	data.Put("name", name)
	if namespace != "" {
		data.Put("namespace", namespace)
	}
	data.Put("applied", true)
	if respMeta := mcpRespMetadata(resp); respMeta != nil {
		data.Put("metadata", respMeta)
	}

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
	path := mcpK8sPathV(cl, apiGroup, resource, namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDo(cl, http.MethodDelete, path, nil)
	if err != nil {
		return mcpToolContent(mcpResultError("delete failed: "+err.Error(), nil)), nil
	}
	// 404 是幂等成功：原版返回 alreadyDeleted，不是错误。
	if code == http.StatusNotFound {
		data := orderedmap.New()
		data.Put("resource", resource)
		data.Put("name", name)
		data.Put("alreadyDeleted", true)
		r := mcpResultOK(resource+"/"+name+" not found (already deleted)", data)
		r.dangerLevel = DangerMedium
		r.dryRun = dryRun
		return mcpToolContent(r), nil
	}
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerMedium, true)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("delete failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("resource", resource)
	data.Put("name", name)
	if namespace != "" {
		data.Put("namespace", namespace)
	}
	data.Put("deleted", true)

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

	labelSelector := strings.TrimSpace(mcpArg(args, "labelSelector"))
	fieldSelector := strings.TrimSpace(mcpArg(args, "fieldSelector"))

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("delete collection failed: "+err.Error(), nil)), nil
	}
	path := mcpK8sPathV(cl, apiGroup, resource, namespace, "")
	query := make([]string, 0, 3)
	if dryRun {
		query = append(query, "dryRun=All")
	}
	if labelSelector != "" {
		query = append(query, "labelSelector="+url.QueryEscape(labelSelector))
	}
	if fieldSelector != "" {
		query = append(query, "fieldSelector="+url.QueryEscape(fieldSelector))
	}
	if len(query) > 0 {
		path += "?" + strings.Join(query, "&")
	}

	// DeleteOptions 必须进 body：propagationPolicy 只认 body 里的那个，
	// 只写进 summary 是没有生效的（删 PVC 用 Foreground 就是靠它）。
	opts := orderedmap.New()
	opts.Put("apiVersion", "v1")
	opts.Put("kind", "DeleteOptions")
	opts.Put("propagationPolicy", policy)
	if dryRun {
		opts.Put("dryRun", []any{"All"})
	}
	optsBody, _ := json.Marshal(opts)
	resp, code, err := mcpDo(cl, http.MethodDelete, path, optsBody)
	if err != nil {
		return mcpToolContent(mcpResultError("delete collection failed: "+err.Error(), nil)), nil
	}
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerHigh, true)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError(
			"delete collection failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	scope := ""
	if labelSelector != "" {
		scope = "labelSelector=" + labelSelector
	}
	if fieldSelector != "" {
		if scope != "" {
			scope += ", "
		}
		scope += "fieldSelector=" + fieldSelector
	}

	data := orderedmap.New()
	data.Put("resource", resource)
	if namespace != "" {
		data.Put("namespace", namespace)
	}
	data.Put("propagationPolicy", policy)
	if labelSelector != "" {
		data.Put("labelSelector", labelSelector)
	}
	if fieldSelector != "" {
		data.Put("fieldSelector", fieldSelector)
	}
	data.Put("deleted", true)

	summary := resource + " collection deleted from " + clusterID
	if namespace != "" {
		summary += "/" + namespace
	}
	if scope != "" {
		summary += " [" + scope + "]"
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

	// 1) cordon：merge-patch（原版 NodeTools 用 application/merge-patch+json）。
	cordon := orderedmap.New()
	cordon.Put("spec", orderedmap.New().Put("unschedulable", true))
	cbody, _ := json.Marshal(cordon)
	cpath := "/api/v1/nodes/" + nodeName
	if dryRun {
		cpath += "?dryRun=All"
	}
	if _, code, err := mcpDoPatch(cl, cpath, cbody, mcpPatchTypeMerge); err != nil {
		return mcpToolContent(mcpResultError("cordon failed: "+err.Error(), nil)), nil
	} else if code >= 400 {
		return mcpToolContent(mcpResultError("cordon failed: "+mcpHTTPErrorText(code, ""), nil)), nil
	}

	// 2) 逐 Pod 驱逐。dryRun 也真打 apiserver：本地跳过会把 PDB / 准入 /
	// 污点容忍全绕过去，「预演」变成假绿。
	apiVersion := mcpEvictAPIVersion(clusterID)
	grace := mcpArgInt(args, "gracePeriodSeconds", -1)
	force := mcpArgBool(args, "force")
	pods := mcpNodePods(cl, nodeName)
	evicted := 0
	names := []any{}
	for _, pod := range pods {
		ns, _ := pod["namespace"].(string)
		pname, _ := pod["name"].(string)
		if ns == "" || pname == "" {
			continue
		}
		if ok, _ := mcpEvictPodOn(cl, ns, pname, apiVersion, grace, force, dryRun); ok {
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

// mcpEvictPodOn 驱逐一个 Pod（POST eviction 子资源）。
//
// 与原版 NodeTools.evictPodInternal 对齐的三处，缺一不可：
//   - body 必须带 metadata.name / metadata.namespace（只带 apiVersion+kind 时
//     apiserver 会按 URL 猜，但审计里对象归属就丢了）；
//   - force = 忽略 PDB：走 deleteOptions.propagationPolicy=Orphan（原版同款）；
//   - dryRun = 真打 apiserver 且带 ?dryRun=All，而不是本地跳过。
//
// 返回 (是否成功, HTTP 状态码)；422 + dryRun 由调用方翻译成 dryRunUnsupported。
func mcpEvictPodOn(cl *cluster.Client, namespace, podName, apiVersion string, grace int, force, dryRun bool) (bool, int) {
	eviction := orderedmap.New()
	eviction.Put("apiVersion", apiVersion)
	eviction.Put("kind", "Eviction")
	meta := orderedmap.New()
	meta.Put("name", podName)
	meta.Put("namespace", namespace)
	eviction.Put("metadata", meta)
	opts := orderedmap.New()
	hasOpts := false
	if force {
		opts.Put("propagationPolicy", "Orphan")
		hasOpts = true
	}
	if grace >= 0 {
		opts.Put("gracePeriodSeconds", grace)
		hasOpts = true
	}
	if hasOpts {
		eviction.Put("deleteOptions", opts)
	}
	body, _ := json.Marshal(eviction)
	path := "/api/v1/namespaces/" + namespace + "/pods/" + podName + "/eviction"
	if dryRun {
		path += "?dryRun=All"
	}
	_, code, err := mcpDo(cl, http.MethodPost, path, body)
	return err == nil && code < 400, code
}

// mcpEvictPod 实现 evict_pod（HIGH）。
//
// summary = "pod <ns>/<name> evicted (apiVersion <v>)"（dryRun 时追加 " (dryRun)"）。
func mcpEvictPod(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	clusterID := mcpArg(args, "clusterId")
	namespace := mcpArg(args, "namespace")
	// tools/list 里声明的是 podName（与原版一致）；name 为兼容旧调用保留。
	podName := mcpArg(args, "podName")
	if podName == "" {
		podName = mcpArg(args, "name")
	}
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
	grace := mcpArgInt(args, "gracePeriodSeconds", -1)
	force := mcpArgBool(args, "force")
	ok, code := mcpEvictPodOn(cl, namespace, podName, apiVersion, grace, force, dryRun)
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerHigh, true)), nil
	}
	if !ok {
		return mcpToolContent(mcpResultError("evict failed: "+mcpHTTPErrorText(code, ""), nil)), nil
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
	// /scale 子资源 + merge-patch（原版 WorkloadExtTools.scale_workload 同款）。
	// 直接 PATCH 工作负载本身会绕开 scale 子资源的并发写语义。
	patch := orderedmap.New().Put("spec", orderedmap.New().Put("replicas", replicas))
	body, _ := json.Marshal(patch)
	path := mcpK8sPath("apps", normalized+"s", namespace, name) + "/scale"
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDoPatch(cl, path, body, mcpPatchTypeMerge)
	if err != nil {
		return mcpToolContent(mcpResultError("scale failed: "+err.Error(), nil)), nil
	}
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerLow, true)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("scale failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	// data 顺序对齐原版：kind,name,namespace,replicas[,observedGeneration]。
	actual := replicas
	if v, ok := mcpRespField(resp, "spec", "replicas").(float64); ok {
		actual = int(v)
	}
	data := orderedmap.New()
	data.Put("kind", mcpKindTitleOf(normalized))
	data.Put("name", name)
	data.Put("namespace", namespace)
	data.Put("replicas", actual)
	if v, ok := mcpRespField(resp, "status", "observedGeneration").(float64); ok {
		data.Put("observedGeneration", int(v))
	}

	summary := "scaled " + normalized + " " + namespace + "/" + name + " to " + strconv.Itoa(actual) + " replicas"
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerLow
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
	// revisionToRollback 可省略：省略时回滚到「上一版本」（见 mcpRollbackTargetRevision）。
	// 解析需要读集群，放在拿到客户端之后。

	authority, err := mcpAuthority(user)
	if err != nil || !mcpCanK8s(authority, authz.ScopeNamespace, "apps", "deployments", authz.VerbUpdate, clusterID, namespace) {
		return mcpToolContent(mcpResultError(
			"forbidden: user lacks update permission on apps/deployments", nil)), nil
	}

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		return mcpToolContent(mcpResultError("rollback failed: "+err.Error(), nil)), nil
	}
	revision, rerr := mcpRollbackTargetRevision(cl, namespace, name, revision)
	if rerr != nil {
		// 原版这几类失败是**结构化前缀**（NOT_FOUND / NO_REVISION_HISTORY），
		// 直接回传，不套 "rollback failed: " —— Agent 靠前缀决定下一步。
		return mcpToolContent(mcpResultError(rerr.Error(), nil)), nil
	}

	// 原版：把目标 revision 的 ReplicaSet 的 pod template 写回 Deployment
	//（RS 名带的是模板哈希，必须按 revision 注释定位，不能拼 <name>-<n>）
	var rsName string
	rsName, rerr = mcpReplicaSetByRevision(cl, namespace, name, revision)
	if rerr != nil {
		return mcpToolContent(mcpResultError("NOT_FOUND: "+rerr.Error(), nil)), nil
	}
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
	resp, code, err := mcpDoPatch(cl, path, body, mcpPatchTypeStrategic)
	if err != nil {
		return mcpToolContent(mcpResultError("rollback failed: "+err.Error(), nil)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("rollback failed: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	// data / summary / dangerLevel 逐字对齐原版实测：
	//   "rolled back deployment <ns>/<name> to revision N" + LOW +
	//   {kind,name,namespace,rollbackRevision,newGeneration}
	newGeneration := 0
	if g, ok := mcpRespField(resp, "status", "observedGeneration").(float64); ok {
		newGeneration = int(g)
	} else if g, ok := mcpRespField(resp, "metadata", "generation").(float64); ok {
		newGeneration = int(g)
	}

	data := orderedmap.New()
	data.Put("kind", "Deployment")
	data.Put("name", name)
	data.Put("namespace", namespace)
	data.Put("rollbackRevision", revision)
	data.Put("newGeneration", newGeneration)

	summary := "rolled back deployment " + namespace + "/" + name + " to revision " + strconv.Itoa(revision)
	if dryRun {
		summary += " (dryRun)"
	}
	r := mcpResultOK(summary, data)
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
	if normalized != "deployment" && normalized != "statefulset" && normalized != "daemonset" {
		return mcpToolContent(mcpResultError(
			"invalid workload kind "+kind+". Supported: Deployment, StatefulSet, DaemonSet", nil)), nil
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
	// 注解键必须是 kubectl.kubernetes.io/restartedAt —— 控制台重启按钮用的是同一个键
	//（cd.go restartWorkload），Agent 与 UI 改出来的对象才收敛到同一形态。
	now := time.Now().Format(time.RFC3339)
	patch := orderedmap.New().Put("spec", orderedmap.New().Put(
		"template", orderedmap.New().Put("metadata", orderedmap.New().Put(
			"annotations", orderedmap.New().Put("kubectl.kubernetes.io/restartedAt", now)))))
	body, _ := json.Marshal(patch)
	path := mcpK8sPath("apps", normalized+"s", namespace, name)
	if dryRun {
		path += "?dryRun=All"
	}
	resp, code, err := mcpDoPatch(cl, path, body, mcpPatchTypeStrategic)
	if err != nil {
		return mcpToolContent(mcpResultError("Error: "+err.Error(), nil)), nil
	}
	if mcpIsDryRunUnsupported(code, dryRun) {
		return mcpToolContent(mcpDryRunUnsupported(DangerLow, true)), nil
	}
	if code >= 400 {
		return mcpToolContent(mcpResultError("Error: "+mcpHTTPErrorText(code, string(resp)), nil)), nil
	}

	data := orderedmap.New()
	data.Put("kind", mcpKindTitleOf(normalized))
	data.Put("namespace", namespace)
	data.Put("name", name)
	data.Put("action", "restart")
	data.Put("applied", !dryRun)
	if rv := mcpRespField(resp, "metadata", "resourceVersion"); rv != nil {
		data.Put("resourceVersion", rv)
	}

	title := mcpKindTitleOf(normalized)
	summary := title + " " + namespace + "/" + name + " restarted successfully"
	if dryRun {
		summary = title + " " + namespace + "/" + name + " restarted in dryRun mode (no change applied)"
	}
	r := mcpResultOK(summary, data)
	r.dangerLevel = DangerLow
	r.dryRun = dryRun
	return mcpToolContent(r), nil
}

// ---------- 小工具 ----------

// mcpParseYAMLObject 解析单文档 YAML。
//
// 原版走 snakeyaml（完整 YAML 1.1/1.2）。复刻侧**必须用真解析器**：早前是自写的
// 「key: value 缩进」解析器，遇到列表（Deployment 的 containers / env / volumes）
// 静默丢字段 —— 对象打到 apiserver 才报错，且错误信息完全指不到 YAML 上。
func mcpParseYAMLObject(y string) (map[string]any, error) {
	trimmed := strings.TrimSpace(y)
	if trimmed == "" {
		return nil, errMCPEmptyYAML
	}
	var m map[string]any
	if err := yaml.Unmarshal([]byte(trimmed), &m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errMCPEmptyYAML
	}
	return m, nil
}

// errMCPEmptyYAML 是空 YAML 的哨兵错误。
var errMCPEmptyYAML = errors.New("empty yaml")

// mcpRollbackTargetRevision 解析回滚目标 revision。
//
//   - 显式传入（>= 0）⇒ 原样使用；
//   - 省略（< 0）    ⇒ 回滚到「上一版本」：Deployment 当前 revision 之前最大的历史 revision
//     （与 kubectl rollout undo 的取法一致：历史版本从该 Deployment 的 ReplicaSet 上
//     的 deployment.kubernetes.io/revision 注释读取）。
func mcpRollbackTargetRevision(cl *cluster.Client, namespace, name string, explicit int) (int, error) {
	depRaw, err := mcpApiserverGetJSON(cl, mcpK8sPath("apps", "deployments", namespace, name))
	if err != nil {
		return 0, fmt.Errorf("NOT_FOUND: deployment %s/%s not found", namespace, name)
	}
	current := mcpObjectRevision(depRaw)

	listRaw, err := mcpApiserverGetJSON(cl, mcpK8sPath("apps", "replicasets", namespace, ""))
	if err != nil {
		return 0, fmt.Errorf("NO_REVISION_HISTORY: no ReplicaSets found for deployment %s/%s", namespace, name)
	}
	revs := make([]int, 0, 8)
	for _, item := range mcpK8sItems(listRaw) {
		m, _ := item.(map[string]any)
		meta, _ := m["metadata"].(map[string]any)
		rsName, _ := meta["name"].(string)
		// 只认本 Deployment 的 RS（名字前缀判定，避免多一次 ownerReferences 读）。
		if !strings.HasPrefix(rsName, name+"-") {
			continue
		}
		if rev := mcpObjectRevision(item); rev > 0 && !slices.Contains(revs, rev) {
			revs = append(revs, rev)
		}
	}
	if len(revs) == 0 {
		return 0, fmt.Errorf("NO_REVISION_HISTORY: no ReplicaSets owned by deployment %s/%s found", namespace, name)
	}
	sort.Ints(revs)
	if current <= 0 {
		current = revs[len(revs)-1]
	}
	if explicit >= 0 {
		if !slices.Contains(revs, explicit) {
			return 0, fmt.Errorf("NOT_FOUND: revision %d not found in history (available: %v)", explicit, revs)
		}
		if explicit == current {
			return 0, fmt.Errorf("NO_REVISION_HISTORY: revision %d is already the current revision", explicit)
		}
		return explicit, nil
	}
	if len(revs) < 2 {
		return 0, fmt.Errorf("NO_REVISION_HISTORY: only one revision (rev=%d), nothing to roll back to", revs[0])
	}
	for i := len(revs) - 1; i >= 0; i-- {
		if revs[i] < current {
			return revs[i], nil
		}
	}
	return 0, fmt.Errorf("NO_REVISION_HISTORY: only one revision (rev=%d), nothing to roll back to", current)
}

// mcpObjectRevision 读取对象 metadata.annotations["deployment.kubernetes.io/revision"]；
// 缺失或非法 ⇒ 0。
func mcpObjectRevision(obj any) int {
	m, _ := obj.(map[string]any)
	meta, _ := m["metadata"].(map[string]any)
	annotations, _ := meta["annotations"].(map[string]any)
	raw, _ := annotations["deployment.kubernetes.io/revision"].(string)
	rev, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	return rev
}

// mcpReplicaSetByRevision 按 revision 注释定位 Deployment 的历史 ReplicaSet。
//
// ReplicaSet 名是 <deploy>-<podTemplateHash>，**不含** revision 序号；
// revision 只存在于注释 deployment.kubernetes.io/revision。
// 旧实现按 <deploy>-<revision> 猜名 ⇒ 真实集群上必然「revision N not found」。
func mcpReplicaSetByRevision(cl *cluster.Client, namespace, name string, revision int) (string, error) {
	listRaw, err := mcpApiserverGetJSON(cl, mcpK8sPath("apps", "replicasets", namespace, ""))
	if err != nil {
		return "", fmt.Errorf("list replicasets in %s failed", namespace)
	}
	for _, item := range mcpK8sItems(listRaw) {
		m, _ := item.(map[string]any)
		meta, _ := m["metadata"].(map[string]any)
		rsName, _ := meta["name"].(string)
		if !strings.HasPrefix(rsName, name+"-") {
			continue
		}
		if mcpObjectRevision(item) == revision {
			return rsName, nil
		}
	}
	return "", fmt.Errorf("revision %d not found", revision)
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
