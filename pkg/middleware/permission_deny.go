package middleware

// 403「权限不足」渲染 —— 对齐 43 上活着的原版（kb-orig，登录页版本号 v4.3.7.1）。
//
// 原版 2026-12-05 重建后，403 权限提示统一为新形态（三种作用域同一模板）：
//
//	kuboard   : 需要「Kuboard 作用域」的 G / R / V 权限
//	cluster   : 需要「集群（<cluster>）作用域」的 G / R / V 权限
//	namespace : 需要「名称空间（<cluster> / <namespace>）作用域」的 G / R / V 权限
//
// 响应体：{message, code:403, data:{required:{scopeType,apiGroup,resource,verb,cluster?,namespace?}}, timestamp}
//
// 品牌口径：原版 kuboard 作用域的展示名是「Kuboard 作用域」，复刻端用本产品名
// 「KuBuddy 作用域」（仓内口径：品牌名差异不算缺陷）；cluster / namespace 文案
// 不含品牌词，逐字对齐原版。
//
// 核心组（v1）的 apiGroup 原版写作 "api"（不是空串）—— 由调用侧归一后传入。
//
// 活体样本（2026-12-17，43 原版 30895）：
//
//	POST /k8s-api/<cid>/api/v1/nodes：
//	  你的账号没有执行此操作的权限。需要「集群（<cid>）作用域」的 api / nodes / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。
//	  {"required":{"scopeType":"cluster","apiGroup":"api","resource":"nodes","verb":"create","cluster":"<cid>"}}
//	POST /k8s-api/<cid>/api/v1/namespaces/kuboard/pods：
//	  你的账号没有执行此操作的权限。需要「名称空间（<cid> / kuboard）作用域」的 api / pods / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。
//	  {"required":{"scopeType":"namespace","apiGroup":"api","resource":"pods","verb":"create","cluster":"<cid>","namespace":"kuboard"}}

import (
	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// permissionScopeKuboardLabel 是 kuboard 作用域的展示名（品牌口径：原版 Kuboard，复刻 KuBuddy）。
const permissionScopeKuboardLabel = "KuBuddy 作用域"

// permissionRequired 是原版 403 响应体 data.required 的字段集（键序 = 声明序）。
//
// cluster 作用域：scopeType=cluster + cluster；
// namespace 作用域：scopeType=namespace + cluster + namespace；
// kuboard 作用域：不带 cluster / namespace（omitempty）。
//
// ⚠️ scopeType 取值小写（"kuboard" / "cluster" / "namespace"），与展示名不同层。
type permissionRequired struct {
	ScopeType string `json:"scopeType"`
	APIGroup  string `json:"apiGroup"`
	Resource  string `json:"resource"`
	Verb      string `json:"verb"`
	Cluster   string `json:"cluster,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// permissionDeniedData 是 403 响应体的 data 部分。
type permissionDeniedData struct {
	Required permissionRequired `json:"required"`
}

// permissionScopeLabel 返回文案里的作用域展示名。
func permissionScopeLabel(scopeType, cluster, namespace string) string {
	switch scopeType {
	case "cluster":
		return "集群（" + cluster + "）作用域"
	case "namespace":
		return "名称空间（" + cluster + " / " + namespace + "）作用域"
	default:
		return permissionScopeKuboardLabel
	}
}

// permissionDeniedMessage 拼原版新形态的权限提示文案。
func permissionDeniedMessage(scopeType, group, resource, verb, cluster, namespace string) string {
	return "你的账号没有执行此操作的权限。需要「" +
		permissionScopeLabel(scopeType, cluster, namespace) + "」的 " +
		group + " / " + resource + " / " + verb +
		" 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。"
}

// renderPermissionDenied 渲染 403 权限不足响应（/api/ 与 /k8s-api、/k8s-proxy 共用）。
//
// 交付形态与原版一致：
//   - HTTP 403、Content-Type: application/json;charset=utf-8；
//   - 业务信封 {message, code, data, timestamp}（键序同 KuboardResponse 声明序）；
//   - 写方法 ⇒ Content-Length 交付、不带 vary（见 pkg/response 的 envelopeMode）。
//
// scopeType 传 "kuboard" / "cluster" / "namespace"；kuboard 作用域 cluster/namespace 传空。
func renderPermissionDenied(
	c *app.RequestContext,
	scopeType, group, resource, verb, cluster, namespace string,
) {
	data := permissionDeniedData{
		Required: permissionRequired{
			ScopeType: scopeType,
			APIGroup:  group,
			Resource:  resource,
			Verb:      verb,
			Cluster:   cluster,
			Namespace: namespace,
		},
	}
	response.KubuddyJSONData(c, 403,
		permissionDeniedMessage(scopeType, group, resource, verb, cluster, namespace),
		data, response.ModeClose, false, true)
}
