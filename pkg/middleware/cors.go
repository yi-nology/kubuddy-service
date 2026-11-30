package middleware

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// McpCORS 对齐原版 Spring Security 的 CorsFilter 行为。
//
// 原版只在 **MCP 安全链**上注册 CORS（ConfigSecurity.mcpCorsConfigurationSource：
//
//	source.registerCorsConfiguration("/mcp/**", cfg);
//	source.registerCorsConfiguration("/mcp-subscriptions/**", cfg);
//
// 且主链 securityFilterChain **从不调 .cors()**）⇒ 非 MCP 路径
// **一个 Access-Control-* 头都不发**（819 例原版抓包：access-control-* 出现 0 次）。
//
// ⚠️ 2026-11-21 修（高危）：此前 Go 侧用全局 CORS() 中间件**反射任意 Origin**
// 且带 Access-Control-Allow-Credentials: true，覆盖所有路径与状态码
// ⇒ 任意第三方页面都能带凭据读取已登录用户的 API 响应。
//
// 白名单语义（ConfigSecurity.mcpCorsConfigurationSource:229-249）：
//
//   - allowed 为空 ⇒ cfg.setAllowedOrigins(emptyList())，且 methods/headers/
//     credentials/maxAge **都不设** ⇒ Spring 的 checkOrigin 恒返回 null
//     ⇒ 任何带 Origin 的 MCP 请求一律 403 "Invalid CORS request"。
//   - allowed 非空 ⇒ allowedOrigins=list、methods=GET,POST,OPTIONS,DELETE、
//     headers=Authorization,Content-Type,Accept,Kb-Access-Key、
//     expose=Mcp-Session-Id、allowCredentials=true、maxAge=3600。
//
// 过滤器次序（Spring Security 6 默认链）：
// SecurityContextHolderFilter → HeaderWriterFilter → **CorsFilter** → …
// ⇒ CORS 拒绝的响应**带安全 6 头**；MdcFilter 在 SecurityContextHolderFilter
// 之前 ⇒ 仍带 Kb-Request-Id。
func McpCORS(store *sysconf.Store) app.HandlerFunc {
	return mcpCORS(func() []string {
		if store == nil {
			return nil
		}
		return store.LoadMcp().CorsAllowedOrigins
	})
}

// mcpCORS 是纯逻辑内核（白名单由调用方注入）⇒ 可脱离 DB 单测。
func mcpCORS(origins func() []string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !isMcpChainPath(string(c.Request.URI().Path())) {
			c.Next(ctx)
			return
		}
		origin := string(c.GetHeader("Origin"))
		if origin == "" {
			// 非跨域请求 ⇒ 原版 CorsFilter 直接放行，不加任何 CORS 头。
			c.Next(ctx)
			return
		}
		var allowed []string
		if origins != nil {
			allowed = origins()
		}
		if !corsOriginAllowed(allowed, origin) {
			corsReject(c)
			return
		}
		h := &c.Response.Header
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
		for _, v := range response.CorsVary {
			h.Add("Vary", v)
		}
		if isCorsPreflight(c) {
			h.Set("Access-Control-Allow-Methods", "GET,POST,OPTIONS,DELETE")
			h.Set("Access-Control-Allow-Headers", "Authorization,Content-Type,Accept,Kb-Access-Key")
			h.Set("Access-Control-Max-Age", "3600")
			// 原版 CorsFilter 对预检请求**不再往下走**（不调用 filterChain）。
			c.Response.SetStatusCode(200)
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}

// isMcpChainPath 判定是否落在原版 MCP 安全链的 URL 空间内。
//
// 对齐 ConfigSecurity.mcpSecurityFilterChain 的 securityMatcher：
// {"/mcp", "/mcp/**", "/mcp-subscriptions/**"}。
func isMcpChainPath(path string) bool {
	return path == "/mcp" ||
		strings.HasPrefix(path, "/mcp/") ||
		path == "/mcp-subscriptions" ||
		strings.HasPrefix(path, "/mcp-subscriptions/")
}

// isCorsPreflight 判定是否为 CORS 预检请求
// （Spring CorsUtils.isPreFlightRequest：带 Origin + OPTIONS + Access-Control-Request-Method）。
func isCorsPreflight(c *app.RequestContext) bool {
	return string(c.Request.Method()) == "OPTIONS" &&
		string(c.GetHeader("Access-Control-Request-Method")) != ""
}

// corsOriginAllowed 对齐 Spring CorsConfiguration.checkOrigin：
// allowedOrigins 非空且不含 "*" ⇒ 精确匹配（大小写敏感）。
//
// ⚠️ allowedOrigins 为空 ⇒ 原版 setAllowedOrigins(emptyList()) ⇒ 恒拒绝。
//
//	这正是原版「未配置即全拒」的 fail-closed 默认。
func corsOriginAllowed(allowed []string, origin string) bool {
	for _, o := range allowed {
		if o == "*" {
			return true
		}
		if o == origin {
			return true
		}
	}
	return false
}

// corsReject 是 Spring CorsFilter.rejectRequest 的等价物：
// 403 + 纯文本 "Invalid CORS request"。
//
// 必须 Abort：原版 CorsFilter 拒绝后不调用 filterChain ⇒ 请求根本到不了
// MCP 认证过滤器。不 Abort 的话下游的 MCP 闸会把响应覆盖成 401。
func corsReject(c *app.RequestContext) {
	response.Emit(c, response.Shape{
		Status: 403, CT: "text/plain",
		Body: []byte("Invalid CORS request"),
		Mode: response.ModeClose,
	})
	c.Abort()
}
