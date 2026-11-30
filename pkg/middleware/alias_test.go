package middleware

import (
	"testing"
)

// TestNormalizeDomain 覆盖品牌域名 → 契约域名的改写。
func TestNormalizeDomain(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"登录域", "/api/login.kubuddy.cn/v4/login", "/api/login.kuboard.cn/v4/login"},
		{"集群域", "/api/cluster.kubuddy.cn/v4/cluster", "/api/cluster.kuboard.cn/v4/cluster"},
		{"MCP 域", "/api/mcp.kubuddy.cn/v4/change-plans", "/api/mcp.kuboard.cn/v4/change-plans"},
		{"契约域不动", "/api/login.kuboard.cn/v4/login", "/api/login.kuboard.cn/v4/login"},
		{"非 API 路径不动", "/k8s-api/cluster/pods", "/k8s-api/cluster/pods"},
		{"SPA 不动", "/", "/"},
		{"静态资源不动", "/assets/index.js", "/assets/index.js"},
		{"无域名段不动", "/api/login/v4/login", "/api/login/v4/login"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := normalizeDomain(c.in); got != c.want {
				t.Fatalf("normalizeDomain(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestNormalizeDomainIdempotent 归一化必须幂等：已是契约域名的路径再过一次不变。
func TestNormalizeDomainIdempotent(t *testing.T) {
	p := "/api/cluster.kuboard.cn/v4/cluster"
	if got := normalizeDomain(normalizeDomain(p)); got != p {
		t.Fatalf("not idempotent: %q", got)
	}
}

// TestNormalizeDomainKeepsQueryPath 改写只动 path 段，尾部斜杠与子路径完整保留。
func TestNormalizeDomainKeepsQueryPath(t *testing.T) {
	cases := map[string]string{
		"/api/cluster.kubuddy.cn/v4/cluster-cache/select-cluster": "/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster",
		"/api/k8s.kubuddy.cn/v4/pods":                             "/api/k8s.kuboard.cn/v4/pods",
		"/api/system-config.kubuddy.cn/v4/system-config":          "/api/system-config.kuboard.cn/v4/system-config",
	}
	for in, want := range cases {
		if got := normalizeDomain(in); got != want {
			t.Fatalf("normalizeDomain(%q) = %q, want %q", in, got, want)
		}
	}
}
