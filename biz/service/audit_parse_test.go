package service

import (
	"encoding/json"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// 审计写入的路径解析必须与上游**逐字段**一致，否则审计行会串位。
//
// 上游证据：cn/kuboard/security/KuboardUrlAnalyzeUtil.java:126-215 —— 全程用
// String.split("/") 的**定长下标**取值；cn/kuboard/audit/filter/AuditFilterConfig.java:24
// 只注册 /api/* 与 /k8s-api/*。
//
// 真实缺陷（本次修复）：/k8s-api/{cid}/apis/apps/v1/namespaces/{ns}/deployments
// 曾被解析成 resource="namespaces"、namespace=""（用「前缀+偏移」猜，
// 取了 rest[3]）⇒ revision-history 按 {cluster,namespace,resource,name} 永远查不到
// 命名空间级工作负载的变更。
func TestParseAuditMatchesUpstreamIndexing(t *testing.T) {
	type want struct {
		scope, group, resource, clusterID, namespace, verb string
		instance                                           string // 空串 = 原版 uid 为 null
		hasInstance                                        bool
	}
	cases := []struct {
		name, path, method string
		want               want
	}{
		// ---- /api/ 分支（KuboardUrlAnalyzeUtil:131-176，下标 2/4/5/6）----
		{
			name: "kuboard 列表", path: "/api/cluster.kuboard.cn/v4/cluster", method: "GET",
			want: want{scope: "kuboard", group: "cluster.kuboard.cn", resource: "cluster", verb: "list"},
		},
		{
			name: "kuboard 单取带 uid", path: "/api/cluster.kuboard.cn/v4/cluster/abc", method: "GET",
			want: want{scope: "kuboard", group: "cluster.kuboard.cn", resource: "cluster", verb: "get",
				instance: "abc", hasInstance: true},
		},
		{
			// 段数 >6 ⇒ resource 拼子资源 [4]/[6]，uid 仍是 [5]
			name: "kuboard 子资源", path: "/api/cluster.kuboard.cn/v4/cluster/abc/ping-apiserver", method: "POST",
			want: want{scope: "kuboard", group: "cluster.kuboard.cn", resource: "cluster/ping-apiserver", verb: "create",
				instance: "abc", hasInstance: true},
		},
		{
			// 特例：resource 恒 plans；POST 带 uid ⇒ update（通用口径是 create）
			name: "mcp change-plans 列表", path: "/api/mcp.kuboard.cn/v4/change-plans", method: "POST",
			want: want{scope: "kuboard", group: "mcp.kuboard.cn", resource: "plans", verb: "create"},
		},
		{
			name: "mcp change-plans 带 uid", path: "/api/mcp.kuboard.cn/v4/change-plans/abc", method: "POST",
			want: want{scope: "kuboard", group: "mcp.kuboard.cn", resource: "plans", verb: "update",
				instance: "abc", hasInstance: true},
		},
		{
			// 特例：group 改写、verb 恒 list、**不置 uid**
			name: "cluster-cache", path: "/api/cluster.kuboard.cn/v4/cluster-cache", method: "GET",
			want: want{scope: "kuboard", group: "cluster.kuboard.cn", resource: "cluster-cache", verb: "list"},
		},
		{
			// 短路径：原版先置 scopeType=kuboard 再校验长度 ⇒ 仍落审计行（verb 为 null）
			name: "短 /api 路径", path: "/api/foo", method: "GET",
			want: want{scope: "kuboard"},
		},

		// ---- /k8s-api/ core 组（:189-231）----
		{
			name: "core 命名空间列表", path: "/k8s-api/cid/api/v1/namespaces", method: "GET",
			want: want{scope: "cluster", resource: "namespaces", clusterID: "cid", verb: "list"},
		},
		{
			name: "core 命名空间单取", path: "/k8s-api/cid/api/v1/namespaces/ns1", method: "GET",
			want: want{scope: "cluster", resource: "namespaces", clusterID: "cid", verb: "get",
				instance: "ns1", hasInstance: true},
		},
		{
			name: "core 命名空间级列表", path: "/k8s-api/cid/api/v1/namespaces/ns1/pods", method: "GET",
			want: want{scope: "namespace", resource: "pods", clusterID: "cid", namespace: "ns1", verb: "list"},
		},
		{
			name: "core 命名空间级更新", path: "/k8s-api/cid/api/v1/namespaces/ns1/pods/p1", method: "PUT",
			want: want{scope: "namespace", resource: "pods", clusterID: "cid", namespace: "ns1", verb: "update",
				instance: "p1", hasInstance: true},
		},
		{
			name: "core 命名空间级子资源", path: "/k8s-api/cid/api/v1/namespaces/ns1/pods/p1/log", method: "GET",
			want: want{scope: "namespace", resource: "pods/log", clusterID: "cid", namespace: "ns1", verb: "get",
				instance: "p1", hasInstance: true},
		},
		{
			name: "core 集群级列表", path: "/k8s-api/cid/api/v1/nodes", method: "GET",
			want: want{scope: "cluster", resource: "nodes", clusterID: "cid", verb: "list"},
		},
		{
			name: "core 集群级单取", path: "/k8s-api/cid/api/v1/nodes/n1", method: "GET",
			want: want{scope: "cluster", resource: "nodes", clusterID: "cid", verb: "get",
				instance: "n1", hasInstance: true},
		},
		{
			// 原版 else 分支只判「段数 ==7」⇒ 子资源请求**取不到 uid**
			// （containsUid=false，PUT 的 verb 仍是 update），照抄
			name: "core 集群级子资源取不到 uid", path: "/k8s-api/cid/api/v1/nodes/n1/status", method: "PUT",
			want: want{scope: "cluster", resource: "nodes", clusterID: "cid", verb: "update"},
		},
		{
			name: "core watch 不审计", path: "/k8s-api/cid/api/v1/watch/pods", method: "GET",
			want: want{},
		},
		{
			name: "core 段数不足不审计", path: "/k8s-api/cid/api/v1", method: "GET",
			want: want{},
		},
		{
			// 第 3 段既非 api 也非 apis ⇒ scopeType 未赋值 ⇒ 不审计
			// （复刻端曾为 /k8s-api/{cid}/version 落了一串 scope=cluster 的行）
			name: "非 api/apis 段不审计", path: "/k8s-api/cid/version", method: "HEAD",
			want: want{},
		},

		// ---- /k8s-api/ 分组组（:232-270）----
		{
			name: "apis 命名空间级列表", path: "/k8s-api/cid/apis/apps/v1/namespaces/ns1/deployments", method: "GET",
			want: want{scope: "namespace", group: "apps", resource: "deployments", clusterID: "cid",
				namespace: "ns1", verb: "list"},
		},
		{
			name: "apis 命名空间级更新", path: "/k8s-api/cid/apis/apps/v1/namespaces/ns1/deployments/demo", method: "PATCH",
			want: want{scope: "namespace", group: "apps", resource: "deployments", clusterID: "cid",
				namespace: "ns1", verb: "update", instance: "demo", hasInstance: true},
		},
		{
			name: "apis 命名空间级子资源", path: "/k8s-api/cid/apis/apps/v1/namespaces/ns1/deployments/demo/scale", method: "PUT",
			want: want{scope: "namespace", group: "apps", resource: "deployments/scale", clusterID: "cid",
				namespace: "ns1", verb: "update", instance: "demo", hasInstance: true},
		},
		{
			// 尾随空段必须按 Java split 丢掉，否则 containsUid 的长度判断会翻转
			name: "apis 尾随斜杠等价", path: "/k8s-api/cid/apis/apps/v1/namespaces/ns1/deployments/", method: "GET",
			want: want{scope: "namespace", group: "apps", resource: "deployments", clusterID: "cid",
				namespace: "ns1", verb: "list"},
		},
		{
			name: "apis 集群级列表", path: "/k8s-api/cid/apis/rbac.authorization.k8s.io/v1/clusterroles", method: "GET",
			want: want{scope: "cluster", group: "rbac.authorization.k8s.io", resource: "clusterroles",
				clusterID: "cid", verb: "list"},
		},
		{
			name: "apis 集群级单取", path: "/k8s-api/cid/apis/rbac.authorization.k8s.io/v1/clusterroles/cr1", method: "DELETE",
			want: want{scope: "cluster", group: "rbac.authorization.k8s.io", resource: "clusterroles",
				clusterID: "cid", verb: "delete", instance: "cr1", hasInstance: true},
		},
		{
			name: "apis 段数不足不审计", path: "/k8s-api/cid/apis/apps/v1", method: "GET",
			want: want{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAudit(tc.path, tc.method)
			if got.scope != tc.want.scope {
				t.Fatalf("scope = %q, 期望 %q（path=%s）", got.scope, tc.want.scope, tc.path)
			}
			if tc.want.scope == "" {
				// scope 为空 ⇒ NewAudit 直接返回、不落审计行（原版 scopeType==null
				// 同样跳过）。其余残留字段不参与落库，不必断言。
				return
			}
			if got.group != tc.want.group {
				t.Errorf("group = %q, 期望 %q", got.group, tc.want.group)
			}
			if got.resource != tc.want.resource {
				t.Errorf("resource = %q, 期望 %q", got.resource, tc.want.resource)
			}
			if got.clusterID != tc.want.clusterID {
				t.Errorf("clusterID = %q, 期望 %q", got.clusterID, tc.want.clusterID)
			}
			if got.namespace != tc.want.namespace {
				t.Errorf("namespace = %q, 期望 %q", got.namespace, tc.want.namespace)
			}
			if got.verb != tc.want.verb {
				t.Errorf("verb = %q, 期望 %q", got.verb, tc.want.verb)
			}
			if tc.want.hasInstance {
				if got.instance == nil {
					t.Fatalf("instance = nil, 期望 %q", tc.want.instance)
				}
				if *got.instance != tc.want.instance {
					t.Errorf("instance = %q, 期望 %q", *got.instance, tc.want.instance)
				}
			} else if got.instance != nil {
				t.Errorf("instance = %q, 期望 null（原版 uid 未赋值）", *got.instance)
			}
		})
	}
}

// cd 域（变更下发）必须用请求体覆盖作用域字段，否则 revision-history 查不到。
//
// 上游证据：cn/kuboard/audit/filter/AuditFilter.java:134-141 ——
// cluster = body.cluster、namespace = body.namespace、instance = kind + "/" + name。
// 实测：orig 库 kb_audit_event_202612 的 update-image-tag 行是
// (kuboard, update-image-tag, cluster=kbvm-cluster, ns=default, instance=deployment/nope)，
// 修复前复刻端同一请求落成 (kuboard, update-image-tag, "", "", "")。
func TestAuditCDFillOverridesScopeFromBody(t *testing.T) {
	empty := ""
	row := &db.TableAuditEvent{ClusterID: &empty, Namespace: &empty, Instance: &empty}
	body, _ := json.Marshal(map[string]any{
		"cluster":   "kbvm-cluster",
		"namespace": "default",
		"kind":      "deployment",
		"name":      "nope",
	})
	auditCDFill(row, body)
	if row.ClusterID == nil || *row.ClusterID != "kbvm-cluster" {
		t.Errorf("cluster_id = %v, 期望 kbvm-cluster", row.ClusterID)
	}
	if row.Namespace == nil || *row.Namespace != "default" {
		t.Errorf("namespace = %v, 期望 default", row.Namespace)
	}
	if row.Instance == nil || *row.Instance != "deployment/nope" {
		t.Errorf("instance = %v, 期望 deployment/nope", row.Instance)
	}

	// 请求体缺字段：逐字段不覆盖（原版此处 NPE 丢整条事件，见函数注释）
	keep := "keep"
	row2 := &db.TableAuditEvent{ClusterID: &keep, Namespace: &keep, Instance: &keep}
	body2, _ := json.Marshal(map[string]any{"cluster": "c2"})
	auditCDFill(row2, body2)
	if *row2.ClusterID != "c2" {
		t.Errorf("cluster_id = %q, 期望 c2", *row2.ClusterID)
	}
	if *row2.Namespace != "keep" || *row2.Instance != "keep" {
		t.Errorf("缺字段不应覆盖：namespace=%q instance=%q", *row2.Namespace, *row2.Instance)
	}

	// 非 JSON 请求体：不动字段
	row3 := &db.TableAuditEvent{ClusterID: &keep, Namespace: &keep, Instance: &keep}
	auditCDFill(row3, []byte("not-json"))
	if *row3.ClusterID != "keep" {
		t.Errorf("非 JSON 体不应改动字段，得到 %q", *row3.ClusterID)
	}
}
