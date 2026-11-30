// Package authz 实现 Kuboard 的授权模型。
//
// 对应原实现的三个类：
//
//	cn.kuboard.security.KuboardUrlAnalyzeUtil      —— URL ⇒ (apiGroup, resource, verb, scope)
//	cn.kuboard.security.KuboardUserAuthority      —— 规则判定
//	cn.kuboard.auth.UserAccessRuleService         —— 由 用户组→角色 推导规则
package authz

import (
	"fmt"
	"strings"
)

// ScopeType 是授权作用域（对应原 KuboardAuthScopeTypeEnum）。
type ScopeType string

const (
	// ScopeKuboard Kuboard 自身资源（如 cluster.kuboard.cn/cluster）。
	ScopeKuboard ScopeType = "kuboard"
	// ScopeCluster 集群级 K8s 资源。
	ScopeCluster ScopeType = "cluster"
	// ScopeNamespace 命名空间级 K8s 资源。
	ScopeNamespace ScopeType = "namespace"
)

// Verb 是动作（对应原 KuboardRoleSpecRuleVerbEnum）。
type Verb string

const (
	VerbGet    Verb = "get"
	VerbList   Verb = "list"
	VerbCreate Verb = "create"
	VerbUpdate Verb = "update"
	VerbDelete Verb = "delete"
)

// ApiResource 是从 URL 解析出来的资源定位（对应原 KuboardUrlApiResourceRuntime）。
type ApiResource struct {
	Path        string
	ScopeType   ScopeType
	Group       string
	Resource    string
	Verb        Verb
	Cluster     string
	Namespace   string
	UID         string
	ContainsUID bool
	// Acceptable 为 false 时表示该 URL 不走 RBAC 判定（原版的 watch 等）。
	Acceptable bool
	// GroupUnset 表示原版里 group 字段为 **null**（Java 的 null，非空串）。
	//
	// 原版 KuboardUserAuthority.evaluate 第一行是
	// `apiResource.getGroup().equals("")` ⇒ group 为 null 时抛 NPE：
	//   Cannot invoke "String.equals(Object)" because the return value of
	//   "cn.kuboard.security.KuboardUrlApiResourceRuntime.getGroup()" is null
	//
	// 触发条件：尾段既非 api 也非 apis（version/healthz/openapi/**/** 等），
	// 或 apis 且只有 3 段（/k8s-api/{c}/apis —— 此时 group 尚未被赋值就 return 了）。
	GroupUnset bool
}

// Key 返回规则的查找键 "{group}->{resource}"。
func (r *ApiResource) Key() string {
	g := r.Group
	if g == "" {
		g = "api"
	}
	return g + "->" + r.Resource
}

// MapMethodToVerb 对齐原 mapKuboardMethodToVerb。
func MapMethodToVerb(method string, containsUID bool) (Verb, error) {
	switch strings.ToUpper(method) {
	case "GET":
		if containsUID {
			return VerbGet, nil
		}
		return VerbList, nil
	case "POST":
		return VerbCreate, nil
	case "PUT", "PATCH":
		return VerbUpdate, nil
	case "DELETE":
		return VerbDelete, nil
	default:
		return "", fmt.Errorf("不支持的 HTTP Method: %s", method)
	}
}
