package middleware

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// TestMcpCORS 钉住 CORS 的收敛口径（2026-11-21 高危修复）。
//
// 原版只在 MCP 安全链上注册 CorsFilter（白名单取自
// ConfigMcp.corsAllowedOrigins，空表 ⇒ 全部跨域请求 403）；
// 非 MCP 路径**一个 Access-Control-* 头都不发**。
//
// ⚠️ 此前 Go 侧是全局 CORS()：反射任意 Origin + Allow-Credentials: true，
// 覆盖所有路径与状态码 ⇒ 任意第三方页面可带凭据读已登录用户的 API 响应。
func TestMcpCORS(t *testing.T) {
	const evil = "http://evil.example"
	const good = "http://good.example"

	cases := []struct {
		name       string
		path       string
		method     string
		origin     string
		preflight  bool
		allowed    []string
		wantStatus int
		wantACAO   string
		wantNext   bool
	}{
		{
			name: "非MCP路径带Origin-不发任何CORS头",
			path: "/api/cluster.kuboard.cn/v4/cluster", method: "GET", origin: evil,
			allowed: []string{good}, wantStatus: 0, wantACAO: "", wantNext: true,
		},
		{
			name: "MCP路径无Origin-放行且不发CORS头",
			path: "/mcp", method: "GET", origin: "",
			allowed: []string{good}, wantStatus: 0, wantACAO: "", wantNext: true,
		},
		{
			name: "MCP路径-空白名单一律403",
			path: "/mcp", method: "GET", origin: evil,
			allowed: nil, wantStatus: 403, wantACAO: "", wantNext: false,
		},
		{
			name: "MCP路径-origin不在白名单-403",
			path: "/mcp", method: "GET", origin: evil,
			allowed: []string{good}, wantStatus: 403, wantACAO: "", wantNext: false,
		},
		{
			name: "MCP路径-origin在白名单-放行并带头",
			path: "/mcp", method: "GET", origin: good,
			allowed: []string{good}, wantStatus: 0, wantACAO: good, wantNext: true,
		},
		{
			name: "MCP预检-放行但不再往下走",
			path: "/mcp", method: "OPTIONS", origin: good, preflight: true,
			allowed: []string{good}, wantStatus: 200, wantACAO: good, wantNext: false,
		},
		{
			name: "MCP订阅路径也在CORS域内",
			path: "/mcp-subscriptions/abc", method: "GET", origin: evil,
			allowed: []string{good}, wantStatus: 403, wantACAO: "", wantNext: false,
		},
		{
			name: "非MCP的mcp前缀不算MCP域",
			path: "/mcpfoo", method: "GET", origin: evil,
			allowed: nil, wantStatus: 0, wantACAO: "", wantNext: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.Request.SetMethod(tc.method)
			c.Request.SetRequestURI(tc.path)
			if tc.origin != "" {
				c.Request.Header.Set("Origin", tc.origin)
			}
			if tc.preflight {
				c.Request.Header.Set("Access-Control-Request-Method", "POST")
			}
			nexted := false
			mw := mcpCORS(func() []string { return tc.allowed })
			// 模拟 Hertz 的 handler 链：[中间件, 下游]
			c.SetHandlers(app.HandlersChain{
				mw,
				func(ctx context.Context, rc *app.RequestContext) { nexted = true },
			})
			c.Handlers()[0](context.Background(), c)

			if tc.wantStatus != 0 && c.Response.StatusCode() != tc.wantStatus {
				t.Errorf("状态码 = %d, 期望 %d", c.Response.StatusCode(), tc.wantStatus)
			}
			if tc.wantACAO == "" {
				if v := c.Response.Header.Get("Access-Control-Allow-Origin"); v != "" {
					t.Errorf("不应有 Access-Control-Allow-Origin, 实际 %q", v)
				}
			} else if v := c.Response.Header.Get("Access-Control-Allow-Origin"); v != tc.wantACAO {
				t.Errorf("Access-Control-Allow-Origin = %q, 期望 %q", v, tc.wantACAO)
			}
			if tc.wantNext && !nexted {
				t.Error("应当放行到下游")
			}
			if !tc.wantNext && nexted {
				t.Error("不应放行到下游")
			}
			if tc.wantStatus == 403 {
				if body := string(c.Response.Body()); body != "Invalid CORS request" {
					t.Errorf("拒绝体 = %q, 期望 %q", body, "Invalid CORS request")
				}
			}
		})
	}
}
