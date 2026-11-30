package service

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
)

// ISSUE-023：RBAC 分析面必须剥掉 query（原版 getRequestURI() 不含 query）。
func TestK8sRBACAnalyzePathDropsQuery(t *testing.T) {
	cases := []struct {
		name      string
		clusterID string
		subPath   string
		want      string
	}{
		{"带 limit", "c1", "/api/v1/pods?limit=10", "/k8s-api/c1/api/v1/pods"},
		{"带 labelSelector", "c1", "/api/v1/namespaces/ns/pods?labelSelector=a%3Db", "/k8s-api/c1/api/v1/namespaces/ns/pods"},
		{"带多个 query", "c1", "/api/v1/pods?limit=10&continue=t", "/k8s-api/c1/api/v1/pods"},
		{"无 query", "c1", "/api/v1/pods", "/k8s-api/c1/api/v1/pods"},
		{"根路径", "c1", "/", "/k8s-api/c1/"},
	}
	for _, tc := range cases {
		if got := k8sRBACAnalyzePath(tc.clusterID, tc.subPath); got != tc.want {
			t.Errorf("%s: k8sRBACAnalyzePath(%q,%q) = %q, want %q",
				tc.name, tc.clusterID, tc.subPath, got, tc.want)
		}
	}
}

// ISSUE-023 根因判据：带 query 与不带 query 解析出的 resource 必须完全相同。
// 修复前：带 query 时 resource = "pods?limit=10" ⇒ 规则表查不中 ⇒ 受限用户误拒 403。
func TestK8sRBACResourceIdenticalWithAndWithoutQuery(t *testing.T) {
	paths := []struct {
		name string
		path string
	}{
		{"带 query", k8sRBACAnalyzePath("c1", "/api/v1/pods?limit=10")},
		{"无 query", k8sRBACAnalyzePath("c1", "/api/v1/pods")},
	}
	var want *authz.ApiResource
	for _, p := range paths {
		res, err := authz.AnalyzeK8sRuntime("GET", p.path)
		if err != nil {
			t.Fatalf("%s: AnalyzeK8sRuntime(%q): %v", p.name, p.path, err)
		}
		if res.Resource != "pods" {
			t.Fatalf("%s: resource = %q, want %q（query 泄漏进了 resource）", p.name, res.Resource, "pods")
		}
		if want == nil {
			want = res
			continue
		}
		if res.Resource != want.Resource || res.Group != want.Group ||
			res.Verb != want.Verb || res.ScopeType != want.ScopeType {
			t.Fatalf("带 query 与不带 query 判出的资源不一致: %+v vs %+v", want, res)
		}
	}
}

// 命名空间级资源同样不能被 query 污染（resource = "pods"，namespace = "ns"）。
func TestK8sRBACNamespacedResourceIgnoresQuery(t *testing.T) {
	res, err := authz.AnalyzeK8sRuntime("GET",
		k8sRBACAnalyzePath("c1", "/api/v1/namespaces/ns/pods?fieldSelector=metadata.name%3Dx"))
	if err != nil {
		t.Fatalf("AnalyzeK8sRuntime: %v", err)
	}
	if res.Resource != "pods" || res.Namespace != "ns" {
		t.Fatalf("resource/namespace = %q/%q, want pods/ns", res.Resource, res.Namespace)
	}
}
