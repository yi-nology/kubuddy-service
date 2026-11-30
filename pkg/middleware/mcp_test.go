package middleware

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// TestMcpGuard 钉住 MCP 总开关与请求体上限（2026-11-21 高危修复）。
//
// 原版 McpAuthenticationFilter 的判定顺序：
//
//	未启用 ⇒ 404 + {"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"MCP endpoint is disabled"}}
//	Content-Length 或实读字节超限 ⇒ 413 + "Request body exceeds maximum allowed size (N bytes)"
//	否则 ⇒ 放行（凭据校验在下游的 Contract mcp 闸里）
//
// ⚠️ 此前 Go 侧完全没读 ConfigMcp.enabled ⇒ 默认关闭的 MCP 开关形同虚设。
func TestMcpGuard(t *testing.T) {
	cases := []struct {
		name       string
		path       string
		enabled    bool
		maxBody    int64
		body       string
		wantStatus int
		wantBody   string
		wantNext   bool
	}{
		{
			name: "未启用-404", path: "/mcp", enabled: false, maxBody: 10485760,
			wantStatus: 404, wantBody: "MCP endpoint is disabled", wantNext: false,
		},
		{
			name: "未启用-订阅路径也404", path: "/mcp-subscriptions/abc", enabled: false, maxBody: 10485760,
			wantStatus: 404, wantBody: "MCP endpoint is disabled", wantNext: false,
		},
		{
			name: "启用-放行", path: "/mcp", enabled: true, maxBody: 10485760,
			wantStatus: 0, wantNext: true,
		},
		{
			name: "非MCP路径-不受闸管", path: "/api/cluster.kuboard.cn/v4/cluster", enabled: false, maxBody: 10485760,
			wantStatus: 0, wantNext: true,
		},
		{
			name: "启用-请求体超限-413", path: "/mcp", enabled: true, maxBody: 10,
			body: strings.Repeat("x", 11), wantStatus: 413,
			wantBody: "Request body exceeds maximum allowed size (10 bytes)", wantNext: false,
		},
		{
			name: "启用-请求体未超限-放行", path: "/mcp", enabled: true, maxBody: 10,
			body: strings.Repeat("x", 10), wantStatus: 0, wantNext: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.Request.SetMethod("POST")
			c.Request.SetRequestURI(tc.path)
			if tc.body != "" {
				c.Request.SetBodyString(tc.body)
			}
			nexted := false
			mw := mcpGuard(func() *sysconf.ConfigMcp {
				return &sysconf.ConfigMcp{Enabled: tc.enabled, MaxRequestBodyBytes: tc.maxBody}
			})
			c.SetHandlers(app.HandlersChain{
				mw,
				func(ctx context.Context, rc *app.RequestContext) { nexted = true },
			})
			c.Handlers()[0](context.Background(), c)

			if tc.wantStatus != 0 && c.Response.StatusCode() != tc.wantStatus {
				t.Errorf("状态码 = %d, 期望 %d", c.Response.StatusCode(), tc.wantStatus)
			}
			if tc.wantBody != "" {
				body := string(c.Response.Body())
				if !strings.Contains(body, tc.wantBody) {
					t.Errorf("响应体 = %q, 期望含 %q", body, tc.wantBody)
				}
			}
			if tc.wantNext && !nexted {
				t.Error("应当放行到下游")
			}
			if !tc.wantNext && nexted {
				t.Error("不应放行到下游")
			}
		})
	}
}
