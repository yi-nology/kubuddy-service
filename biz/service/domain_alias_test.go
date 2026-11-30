package service

import (
	"testing"
)

// TestBrandAliasPath 覆盖路由别名路径改写。
func TestBrandAliasPath(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		want   string
		wantOK bool
	}{
		{"api 域名段", "/api/login.kuboard.cn/v4/login", "/api/login.kubuddy.cn/v4/login", true},
		{"带参数段", "/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster", "/api/cluster.kubuddy.cn/v4/cluster-cache/select-cluster", true},
		{"system-config 段", "/api/system-config.kuboard.cn/v4/system-config", "/api/system-config.kubuddy.cn/v4/system-config", true},
		{"无域名段", "/api/login/v4/login", "", false},
		{"SPA 路径", "/k8s/pods", "", false},
		{"k8s-api 路径", "/k8s-api/cluster/pods", "", false},
		{"静态资源", "/assets/index.js", "", false},
		{"根路径", "/", "", false},
		// 含域名段但不在 /api/ 下 ⇒ 不应产生别名（约束 /api/ 前缀的那一条）。
		{"非 api 域但含域名段", "/static/foo.kuboard.cn/bar", "", false},
		{"页面域含域名段", "/k8s/foo.kuboard.cn/bar", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := brandAliasPath(c.in)
			if ok != c.wantOK {
				t.Fatalf("brandAliasPath(%q) ok = %v, want %v", c.in, ok, c.wantOK)
			}
			if ok && got != c.want {
				t.Fatalf("brandAliasPath(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestBrandAliasPathIdempotent 已注册过的品牌域名路径不应被二次改写。
func TestBrandAliasPathIdempotent(t *testing.T) {
	p := "/api/login.kubuddy.cn/v4/login"
	if _, ok := brandAliasPath(p); ok {
		t.Fatalf("brand path should not be re-aliased: %q", p)
	}
}
