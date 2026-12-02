package response

import (
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// TestUpstreamCacheControl 锁定上游 StaticResourceCacheControlFilter.resolveCacheControl
// 的逐条语义（真相源：cn/kuboard/config/StaticResourceCacheControlFilter.java:32-66）。
//
// 判定口径来自原版 v4.3.7.1 活实例 819 例：
//
//	· 「不预置」的路径上原版仍有 Cache-Control/Pragma/Expires（Spring 补写三头）；
//	· 「预置」的路径上原版**没有** Pragma/Expires
//	  （Spring 的 CacheControlHeadersWriter 见 Cache-Control 已存在 ⇒ 三头全不写）。
func TestUpstreamCacheControl(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		// NO_CACHE_HEADER_PREFIXES ⇒ 不预置（交 Spring 写默认三头）
		{"/api/cluster.kuboard.cn/v4/cluster", ""},
		{"/k8s-api/c/api/v1/nodes", ""},
		{"/k8s-proxy/foo", ""},
		{"/k8s-ws/sse/1", ""},
		{"/mcp", ""},
		{"/mcp-subscriptions/123", ""},
		{"/swagger-ui/index.html", ""},
		{"/v3/api-docs", ""},
		{"/actuator/health", ""},
		{"/error", ""},
		// /assets/ ⇒ immutable
		{"/assets/app-abc.js", "public, max-age=31536000, immutable"},
		// html / 无扩展名 ⇒ no-cache, must-revalidate
		{"/index.html", "no-cache, must-revalidate"},
		{"/", "no-cache, must-revalidate"},
		{"/audit/event", "no-cache, must-revalidate"},
		{"/foo/bar", "no-cache, must-revalidate"},
		{"/nonexistent/", "no-cache, must-revalidate"},
		// 已知静态扩展名 ⇒ public, max-age=3600
		{"/favicon.ico", "public, max-age=3600"},
		{"/app.js", "public, max-age=3600"},
		// 未知扩展名 ⇒ 不预置（上游取整条 URI 的最后一个点）
		{"/a.b", ""},
		{"/a/b.c", ""},
	}
	for _, tc := range cases {
		if got := upstreamCacheControl(tc.path); got != tc.want {
			t.Errorf("upstreamCacheControl(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

// wireHeaders 取响应的**线上键集合**（小写键 ⇒ 值）。
// 819 契约门（tools/probe/diff_contract.py）比的正是这一层，
// 故测试必须按同一口径断言，不能只看 Peek（它对大小写敏感）。
func wireHeaders(c *app.RequestContext) map[string]string {
	m := map[string]string{}
	c.Response.Header.VisitAll(func(k, v []byte) {
		m[strings.ToLower(string(k))] = string(v)
	})
	return m
}

// TestSecHeadersUpstreamV4371 锁定安全头集合（上游 v4.3.7.1 活实例实测口径）。
//
// 上游两套安全链：
//
//	· 主链（ConfigSecurity.java:196）⇒ 带 Referrer-Policy: no-referrer；
//	· MCP 链（ConfigSecurity.java:272）⇒ **无** Referrer-Policy。
//
// 且主链前置了静态缓存过滤器 ⇒ 静态类路径上原版没有 Pragma/Expires。
func TestSecHeadersUpstreamV4371(t *testing.T) {
	cases := []struct {
		name   string
		uri    string
		want   map[string]string
		absent []string
	}{
		{
			name: "主链-API：Spring 默认三头齐写 + Referrer-Policy",
			uri:  "/api/cluster.kuboard.cn/v4/cluster",
			want: map[string]string{
				"x-content-type-options": "nosniff",
				"x-xss-protection":       "0",
				"cache-control":          "no-cache, no-store, max-age=0, must-revalidate",
				"pragma":                 "no-cache",
				"expires":                "0",
				"x-frame-options":        "SAMEORIGIN",
				"referrer-policy":        "no-referrer",
			},
		},
		{
			name: "主链-静态资源：预置 Cache-Control ⇒ 无 Pragma/Expires",
			uri:  "/favicon.ico",
			want: map[string]string{
				"x-content-type-options": "nosniff",
				"x-xss-protection":       "0",
				"cache-control":          "public, max-age=3600",
				"x-frame-options":        "SAMEORIGIN",
				"referrer-policy":        "no-referrer",
			},
			absent: []string{"pragma", "expires"},
		},
		{
			name: "主链-SPA 根路径：no-cache, must-revalidate 且无 Pragma/Expires",
			uri:  "/",
			want: map[string]string{
				"cache-control":   "no-cache, must-revalidate",
				"referrer-policy": "no-referrer",
			},
			absent: []string{"pragma", "expires"},
		},
		{
			name: "MCP 链：无 Referrer-Policy，三头齐写",
			uri:  "/mcp",
			want: map[string]string{
				"x-content-type-options": "nosniff",
				"x-xss-protection":       "0",
				"cache-control":          "no-cache, no-store, max-age=0, must-revalidate",
				"pragma":                 "no-cache",
				"expires":                "0",
				"x-frame-options":        "SAMEORIGIN",
			},
			absent: []string{"referrer-policy"},
		},
		{
			name: "MCP 订阅链：同样无 Referrer-Policy",
			uri:  "/mcp-subscriptions/123",
			want: map[string]string{
				"cache-control": "no-cache, no-store, max-age=0, must-revalidate",
			},
			absent: []string{"referrer-policy"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.Request.SetRequestURI(tc.uri)
			if got := string(c.Request.URI().Path()); got != tc.uri {
				t.Fatalf("URI().Path() = %q, want %q", got, tc.uri)
			}
			SecHeaders(c)
			got := wireHeaders(c)
			for k, want := range tc.want {
				v, ok := got[k]
				if !ok {
					t.Errorf("缺少头 %s（实得键集 %v）", k, keysOf(got))
					continue
				}
				if v != want {
					t.Errorf("头 %s = %q, want %q", k, v, want)
				}
			}
			for _, k := range tc.absent {
				if _, ok := got[k]; ok {
					t.Errorf("头 %s 不应存在（实得键集 %v）", k, keysOf(got))
				}
			}
		})
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
