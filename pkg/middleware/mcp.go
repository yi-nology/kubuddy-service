package middleware

import (
	"context"
	"strconv"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// McpGuard 对齐原版 McpAuthenticationFilter.doFilterInternal 的**前两个分支**
// （总开关与请求体上限）。
//
// 原版顺序（cn/kuboard/mcp/security/McpAuthenticationFilter.java:103-121 与 :296-299）：
//
//  1. configMcp != null && configMcp.isEnabled() ?
//     a. Content-Length > maxRequestBodyBytes ⇒ 413
//     b. 实读字节数 > maxRequestBodyBytes ⇒ 413
//     c. 取凭据 ⇒ 无凭据 401 / 无效凭据 401
//     : 404 + {"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"MCP endpoint is disabled"}}
//
// ⚠️ 2026-11-21 修复（高危）：此前 Go 侧**完全没读 ConfigMcp.enabled**，
// 而原版与 Go 的默认值都是 enabled=false ⇒ "默认关闭"的 MCP 开关
// 实际形同虚设：/mcp 完整可用（tools/list + tools/call + 资源订阅）。
//
// ⚠️ 注册位置：本中间件必须排在 Contract 之前——Contract 的"mcp 闸"
// （无凭据 ⇒ 401）是原版过滤器里**凭据分支**的等价物，而原版的
// "总开关 / 请求体上限"分支排在凭据分支**之前**。
// 同理排在 McpCORS 之前（原版 McpAuthenticationFilter 注册在
// SecurityContextHolderFilter 之后，早于 CorsFilter）。
func McpGuard(store *sysconf.Store) app.HandlerFunc {
	return mcpGuard(func() *sysconf.ConfigMcp { return mcpConfig(store) })
}

// mcpGuard 是纯逻辑内核（配置由调用方注入）⇒ 可脱离 DB 单测。
func mcpGuard(cfg func() *sysconf.ConfigMcp) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !isMcpChainPath(string(c.Request.URI().Path())) {
			c.Next(ctx)
			return
		}
		// TRACE / 未知方法：原版在**容器层**就被拒（400 + Allow，零体空体），
		// 发生在任何过滤器之前 ⇒ MCP 闸不得截胡。
		// 否则 TRACE /mcp 会回 "MCP endpoint is disabled"（404），
		// 与原版的 400 + Allow 不符（819 契约实测差 2 例）。
		method := string(c.Request.Method())
		if method == "TRACE" || !knownMethods[method] {
			c.Next(ctx)
			return
		}
		mc := cfg()
		if mc == nil {
			mc = sysconf.DefaultMcp()
		}
		if !mc.Enabled {
			mcpDisabled(c)
			return
		}
		if mc.MaxRequestBodyBytes > 0 {
			// 原版：先看 Content-Length，再看实读字节数；任一超限即拒。
			limit := mc.MaxRequestBodyBytes
			if cl := int64(c.Request.Header.ContentLength()); cl > limit {
				mcpBodyTooLarge(c, limit)
				return
			}
			if int64(len(c.Request.Body())) > limit {
				mcpBodyTooLarge(c, limit)
				return
			}
		}
		c.Next(ctx)
	}
}

// mcpConfig 取 MCP 配置；store 为 nil 时返回默认值（enabled=false）。
func mcpConfig(store *sysconf.Store) *sysconf.ConfigMcp {
	if store == nil {
		return sysconf.DefaultMcp()
	}
	return store.LoadMcp()
}

// mcpDisabled 是原版"MCP 未启用"分支的逐字复刻。
//
// ⚠️ Content-Type 必须是 **application/json;charset=UTF-8**（原版无空格、大写
// UTF-8）；带空格的 "application/json; charset=UTF-8" 与原版逐字节不同
// （819 契约实测差 16 例）。
func mcpDisabled(c *app.RequestContext) {
	c.Response.SetStatusCode(404)
	c.Response.Header.Set("Content-Type", "application/json;charset=UTF-8")
	c.Response.SetBodyString(
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"MCP endpoint is disabled"}}`)
	c.Abort()
}

// mcpBodyTooLarge 是原版请求体超限分支的逐字复刻（413 + JSON-RPC -32001）。
func mcpBodyTooLarge(c *app.RequestContext, limit int64) {
	c.Response.SetStatusCode(413)
	c.Response.Header.Set("Content-Type", "application/json; charset=UTF-8")
	c.Response.SetBodyString(
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"Request body exceeds maximum allowed size (` +
			strconv.FormatInt(limit, 10) + ` bytes)"}}`)
	c.Abort()
}
