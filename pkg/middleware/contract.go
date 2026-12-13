// 框架契约闸 —— 复刻原版（Java/Spring Security + MVC）在进入业务路由之前
// 与之后的全部框架层行为，逐字段对齐 819 例黄金矩阵。
//
// 层序（每一步都可能终止）：
//  1. 方法闸：TRACE ⇒ 400+Allow；未知方法 ⇒ 400（均为零头空体）
//  2. mcp 闸：/mcp* ⇒ 401 jsonrpc（仅 Content-Type，无 rid/安全头）
//  3. rid + 安全 6 头；bearer 解析（垃圾令牌 ⇒ 401 长 WWW-Authenticate）
//  4. CSRF 匿名写闸：非豁免匿名写 ⇒ denied 渲染（重跑分析器三分）
//  5. 授权闸：permitAll / login*/** / 分析器（/api/、/k8s-*）
//  6. Kb-Auth-Time（token 且 /api/、/k8s-api/ 前缀）
//  7. k8s-api 边界（未知集群 404kr / 写 NPE500 / OPTIONS 200）
//  8. 真路由 405 预检与 required_query 参数校验（400pd）
//  9. 页面 405 形态分流（root/vue/spa 三种 controller）与 OPTIONS 应答
//
// 「凭空推机制」类行为（TE/CL 交付形态、content-disposition 规则等）按黄金
// 实测值硬编码，不追机制。
package middleware

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/routemeta"
	"github.com/yi-nology/kubuddy-service/pkg/static"
)

const (
	ctJSONLower   = "application/json;charset=utf-8"
	ctProblem     = "application/problem+json"
	ctProblemUTF8 = "application/problem+json;charset=UTF-8"
)

var knownMethods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true,
	"PATCH": true, "DELETE": true, "OPTIONS": true,
}

// Contract 返回框架契约闸。必须注册在所有其它中间件之前。
// staticDir 供 HEAD 闸内按 GET 同形渲染（index/静态/404）使用。
func Contract(keys *auth.KeyManager, staticDir string, d *gorm.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		method := string(c.Request.Method())

		// 1. 方法闸（零头：无 rid、无安全头、空体）
		if method == "TRACE" {
			c.Response.Header.SetStatusCode(400)
			c.Response.Header.Set("Allow", "HEAD, DELETE, POST, GET, OPTIONS, PUT")
			c.Abort()
			return
		}
		if !knownMethods[method] {
			c.Response.Header.SetStatusCode(400)
			c.Abort()
			return
		}

		// 2. mcp 闸：仅 Content-Type 的 jsonrpc 401（HEAD 无体）
		//
		// 无凭据 ⇒ 原版 McpAuthenticationFilter 的 401（黄金形态：仅 Content-Type）；
		// **带凭据 ⇒ 放行**给 MCP 端点自己判（有效 AK.SK ⇒ 200；无效 ⇒ 401
		// "Authentication failed"）。实测原版：AK.SK 打 /mcp ⇒ 200 initialize。
		if isMcp(path) {
			if mcpHasCredential(c) {
				c.Next(ctx)
				return
			}
			body := []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"Authentication required: provide Authorization: Bearer <AK>.<SK> or Kb-Access-Key header"}}`)
			if method == "HEAD" {
				body = nil
			}
			response.Emit(c, response.Shape{
				Status: 401, CT: "application/json;charset=UTF-8", Body: body, Mode: response.ModeClose, NoSec: true,
			})
			// 黄金：mcp 401 仅 Content-Type（RequestID 中间件设的 rid 也摘掉）
			c.Response.Header.Del("Kb-Request-Id")
			c.Abort()
			return
		}

		// 2b. logout 闸：原版 LogoutFilter 在 Bearer 认证**之前**处理
		//     POST /api/login.kuboard.cn/v4/logout ⇒ 200 空体 chunked（任何 auth 态，
		//     含 garbage；黄金 POST /logout [garbage] 也是 200）。
		if method == "POST" && path == "/api/login.kuboard.cn/v4/logout" {
			// ⚠️ ISSUE-055 实测订正（2026-11-23）：**原版 logout 不拉黑**。
			//
			//	受控验证（原版 kb-orig@19080）：logout → 200、`kb_jwt_blacklist`
			//	计数**始终 0**、同一 token 后续请求仍 200；容器日志里
			//	KuboardLogoutHandler 自己的成功日志 "JWT 撤销成功" 命中 **0**。
			//
			//	源码里 handler 确实调 revoke，但 LogoutFilter 排在
			//	BearerTokenAuthenticationFilter **之前**（过滤器堆栈可证）⇒ 走到
			//	handler 时 authentication 未解析 ⇒ 落进 else 分支跳过撤销。
			//
			// ⇒ 这里**不再写黑名单**（ISSUE-041 当年把「复刻 0 行」当缺陷修，
			// 前提判反，已随 ISSUE-055 订正）。响应形态不变：200 空体 chunked。
			// 黄金 POST /logout [anon]/[garbage]：带 kb-request-id + 安全 6、无 ct、TE chunked
			c.Response.Header.Set("Kb-Request-Id", contractRequestID(c))
			response.EmptyOK(c, "", false, response.ModeChunked)
			c.Abort()
			return
		}

		// 3. rid + 安全 6 头；bearer 解析
		c.Response.Header.Set("Kb-Request-Id", contractRequestID(c))

		authState, user := resolveAuth(keys, d, c)
		if authState == authGarbage {
			response.Emit(c, response.Shape{
				Status: 401, CT: ctJSONLower,
				Extra: [][2]string{{"WWW-Authenticate", `Bearer error="invalid_token", error_description="An error occurred while attempting to decode the Jwt: Malformed token", error_uri="https://tools.ietf.org/html/rfc6750#section-3.1"`}},
				Body:  kubuddyMsg(401, "An error occurred while attempting to decode the Jwt: Malformed token"),
				Mode:  response.ModeClose,
			})
			c.Abort()
			return
		}
		if user != nil {
			ctx = auth.WithUser(ctx, user)
		}

		// 4. CSRF 匿名写闸（非豁免匿名写 ⇒ denied 渲染）
		if authState == authNone && isWrite(method) && !csrfExempt(path) {
			deniedRender(c, path, method, "")
			c.Abort()
			return
		}

		// 4b. login 域方法矩阵（黄金 819 例逐格实测；不推机制，按表落）
		if strings.HasPrefix(path, "/api/login.kuboard.cn/v4/") {
			// 入站 Kb-Auth-Time 校验（原版 filter 在安全链通过后、控制器前跑；
			// 精确 login-menu 被 needAuthTime 排除 ⇒ 与 filter 例外一致）。
			if authState == authToken && !validateAuthTime(c, path, user) {
				c.Abort()
				return
			}
			if loginDomain(c, path, method, authState, user) {
				c.Abort()
				return
			}
			// 落到业务（POST login/logout）：设 at 后走 handler
			if authState == authToken && needAuthTime(path) {
				c.Response.Header.Set("Kb-Auth-Time", signedAuthTime(user))
			}
			c.Next(ctx)
			return
		}

		// 5. 授权闸 + 6. Kb-Auth-Time + 7. k8s-api 边界 + 8/9 预检
		if !authorize(c, d, path, method, authState, user) {
			c.Abort()
			return
		}
		// 5b. 踢出闸（StaleLogin/AccountExpired）：对齐原 KuboardUserAuthorityFactory
		//     的调用时机 —— 真路由命中且走授权评估（非 permitAll、非 login 域）。
		//     缓存命中放行（缓存盾）；未命中跑判定。失败渲染
		//     CustomAccessDeniedHandler「[」分支：401 + body code 403（无 at、无 WA）。
		if (authState == authToken || authState == authAccessKey) && user != nil && gateClass(path) {
			if err := auth.CheckAuthority(d, user); err != nil {
				logx.Warn("授权闸拒绝", "user", user.ID, "path", path, "family", authorityErrorFamily(err))
				renderCheckAuthorityError(c, path, err)
				c.Abort()
				return
			}
		}
		if authState == authToken && needAuthTime(path) {
			// 入站校验（filter 位）：原版 filter 调 factory —— 校验先于 addHeader，
			// 失败 ⇒ 400 拒绝、响应无 at。
			if !validateAuthTime(c, path, user) {
				c.Abort()
				return
			}
			c.Response.Header.Set("Kb-Auth-Time", signedAuthTime(user))
		}
		if !k8sBoundary(c, path, method, authState) {
			c.Abort()
			return
		}
		if !precheck(c, path, method, staticDir) {
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}

// contractRequestID 取响应要回显的 Kb-Request-Id：
// 对齐原版 MdcFilter.processFactChain —— RequestID 中间件已把「客户端值
// （sanitize 后）或新生成值」放进 KV，这里同源取出（保证审计 request_id、
// 签名 rid、响应头三者一致）；KV 缺失时退化为新生成。
func contractRequestID(c *app.RequestContext) string {
	if v, ok := c.Get(RequestIDHeader); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return response.NewRequestID()
}

// ---------- 认证解析 ----------

type authStateT int

const (
	authNone authStateT = iota
	authToken
	authGarbage
	// authAccessKey：显式开关下用 <AK>.<SK> 机器凭据通过认证（只读面）。
	authAccessKey
)

func resolveAuth(keys *auth.KeyManager, d *gorm.DB, c *app.RequestContext) (authStateT, *auth.User) {
	raw := string(c.GetHeader("Authorization"))
	token := auth.BearerToken(raw)
	if token == "" {
		return authNone, nil
	}
	claims, err := parseToken(keys, token)
	if err == nil {
		// 复用面：同 token 同 keys 的解析结果必然一致（唯一分叉是 keys 热更的
		// 纳秒级窗口），Auth 中间件据此免掉第二次 RSA 验签（c.Set 请求级暂存）。
		c.Set("kb-jwt-claims", claims)
	}
	if err != nil {
		// 对齐 orig：普通 API 路径的 Bearer 只认 JWT（orig 对 AK.SK 打普通 API 一律
		// 401 Malformed——AK.SK 仅 MCP 过滤器组认（Kb-Access-Key/Bearer 均可，见 mcp.go）。
		// 2026-11-09 对照实验：orig 三路径组（login-todo-list/k8s-api/auth users）AK.SK 全 401。
		//
		// ⚠️ 上面这段是**默认形态**（开关关闭 ⇒ 逐字节不变）。开关打开后额外放行：
		// <AK>.<SK> 机器凭据走 REST 只读面（平台侧无人值守调用，见 accesskey_rest.go）。
		if accessKeyRESTEnabled() &&
			accessKeyRESTAllowedMethod(string(c.Request.Method())) &&
			accessKeyRESTAllowedPath(string(c.Request.URI().Path())) {
			if u, akID, ok := resolveAccessKeyUser(d, token); ok {
				c.Set(accessKeyIDKey, akID)
				return authAccessKey, u
			}
		}
		return authGarbage, nil
	}
	u := &auth.User{
		ID:       claims.Subject,
		Username: claims.Username,
		Source:   claims.Source,
		TokenID:  claims.ID,
		RemoteIP: c.ClientIP(),
	}
	return authToken, u
}

// ---------- 授权闸 ----------

func authorize(c *app.RequestContext, d *gorm.DB, path, method string, st authStateT, user *auth.User) bool {
	// /api/ 且段数 ≥5 的 HEAD/OPTIONS：分析器抛 ⇒ 500 白标（含 permitAll 路径）。
	// 黄金 at 矩阵：permitAll（/api/anonymous…/login-start）的 token 行有 at，其余无。
	if strings.HasPrefix(path, "/api/") && len(pathParts(path)) >= 5 && (method == "HEAD" || method == "OPTIONS") {
		at := ""
		if st == authToken && isPermitAll(path) {
			// 原版：permitAll 过安全链 ⇒ filter 先校验 Kb-Auth-Time 并写 at，其后才 500。
			// 非 permitAll 的同形 500 来自链内分析器（filter 未跑）⇒ 不校验、不带 at。
			if !validateAuthTime(c, path, user) {
				return false
			}
			at = signedAuthTime(user)
		}
		white500At(c, path, at)
		return false
	}

	if isPermitAll(path) {
		return true
	}
	// /api/login.kuboard.cn/v4/**（除精确 login/logout）⇒ .authenticated()
	if strings.HasPrefix(path, "/api/login.kuboard.cn/v4/") {
		if st == authNone {
			full401(c)
			return false
		}
		return true
	}
	if !apiPrefix(path) {
		return true // 非 API 前缀：SPA/静态/代理各自接管
	}

	segs := pathParts(path)
	if strings.HasPrefix(path, "/api/") {
		if len(segs) < 5 { // 分析器 unacceptable（免抛）
			if st == authNone {
				full401(c)
				return false
			}
			unsup403(c, path)
			return false
		}
		if st == authNone {
			full401(c)
			return false
		}
		// ★ kuboard 作用域 RBAC 闸（原版 checkAuthority）。
		// 2026-11-21 补齐 —— 此前 /api/ 域只认证不授权 ⇒ 任意登录用户可调
		// 管理端点（越权）。admin 命中 "*->*" 不受影响。
		return apiRBACGate(c, d, path, method, user)
	}

	// /k8s-ws/probe、/k8s-ws/reachability：ConfigSecurity permitAll 的**真路由**
	// （不是 /k8s-api 代理形态）⇒ 交给路由层，不跑分析器。
	if isPermitAll(path) {
		return true
	}
	// /k8s-api/ /k8s-ws/ /k8s-proxy/：段数不足 ⇒ 分析器抛 ⇒ 500 白标
	if len(segs) < 4 {
		white500(c, path, false, false)
		clearAuthTime(c)
		return false
	}
	// ConfigSecurity 白名单：
	//   /k8s-api/*/version ⇒ permitAll（匿名可访问）
	//   /k8s-api/*/api、/api/v1、/apis、/apis/*/v*、/openapi/** ⇒ authenticated
	if k8sWhitelisted(path) {
		if st == authNone && !k8sPermitAll(path) {
			full401(c)
			return false
		}
		return true
	}
	if st == authNone {
		// 匿名访问非白名单的 /k8s-* ⇒ 401（认证闸先于授权闸）
		full401(c)
		return false
	}
	return true
}

// k8sPermitAll 对齐 ConfigSecurity 中对 /k8s-* 的 permitAll 规则。
//
//	/k8s-api/*/version ⇒ permitAll（匿名可访问）
//
// 其余白名单项是 .authenticated()（需登录，但不跑 RBAC）——见 k8sWhitelisted。
func k8sPermitAll(path string) bool {
	segs := pathParts(path)
	return len(segs) == 4 && segs[1] == "k8s-api" && segs[3] == "version"
}

// ---------- k8s-api 边界 ----------
//
// 原版（Spring Security + KuboardAuthorizationManagerUrl）的判定顺序：
//
//  1. ConfigSecurity 的 requestMatchers 白名单（permitAll / authenticated）
//     —— 命中则**不**走 URL 分析器，也不做 RBAC：
//     permitAll:    /k8s-api/*/version
//     authenticated: /k8s-api/*/api, /k8s-api/*/api/v1, /k8s-api/*/apis,
//     /k8s-api/*/apis/*/v*, /k8s-api/*/openapi/**
//  2. KuboardAuthorizationManagerUrl.check：
//     非 /api/ /k8s-api/ /k8s-ws/ /k8s-proxy/ 前缀 ⇒ 放行给已认证用户；
//     /k8s-api/<alnum>/api 与 /k8s-api/<alnum>/apis/<group> ⇒ 放行；
//     其余 ⇒ checkAuthority（跑分析器 + RBAC）
//  3. 分析器（KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime）：
//     段数不足 ⇒ 抛 ⇒ 500 白标；
//     尾段非 api/apis ⇒ resource=null ⇒ acceptable=false ⇒ 403「不支持此类请求URL」
//
// 本函数只负责**框架层**能判定的部分（白名单 + 分析器抛/不接受）；
// RBAC 与代理转发由 biz/service/k8s_proxy.go 负责。
func k8sBoundary(c *app.RequestContext, path, method string, st authStateT) bool {
	if !k8sPrefix(path) {
		return true
	}
	// ConfigSecurity 的 permitAll 白名单（/k8s-ws/probe、/k8s-ws/reachability）：
	// 命中即放行，**不跑分析器**（原版这两条压根不进 URL 分析）。
	if isPermitAll(path) {
		return true
	}
	// ConfigSecurity 白名单：命中即放行（不跑分析器）
	if k8sWhitelisted(path) {
		return true
	}

	// 分析器：段数不足 ⇒ 抛 ⇒ 500 白标
	res, err := authz.AnalyzeK8sRuntime(method, path)
	if err != nil {
		white500(c, path, false, false)
		clearAuthTime(c)
		return false
	}
	// 尾段非 api/apis ⇒ acceptable=false ⇒ 403「不支持此类请求URL」
	// （原版由 CustomAccessDeniedHandler 渲染：scopeType==null ⇒ 不支持此类请求URL）
	if !res.Acceptable {
		if st == authNone {
			// 匿名 ⇒ 原版先被 Security 拦下（401），不到 denied 渲染
			full401(c)
			clearAuthTime(c)
			return false
		}
		unsup403(c, path)
		clearAuthTime(c)
		return false
	}
	return true
}

// clearAuthTime 去掉 Kb-Auth-Time。
//
// 原版的 KuboardUserAuthHeaderFilter 是 addFilterAfter(AuthorizationFilter)，
// 即**授权闸之后**才写该头；授权闸一旦拒绝（401/403/500），该过滤器根本不会执行 ⇒ 响应无 Kb-Auth-Time。
func clearAuthTime(c *app.RequestContext) {
	c.Response.Header.Del("Kb-Auth-Time")
}

// k8sWhitelisted 对齐 ConfigSecurity 中对 /k8s-* 前缀的白名单。
//
// permitAll:    /k8s-api/*/version
// authenticated: /k8s-api/*/api、/k8s-api/*/api/v1、/k8s-api/*/apis、
//
//	/k8s-api/*/apis/*/v*、/k8s-api/*/openapi/**
//
// Spring 的 PathPattern 语义：* 匹配单段，** 匹配任意段数。
func k8sWhitelisted(path string) bool {
	segs := pathParts(path)
	if len(segs) < 3 {
		return false
	}
	switch segs[1] {
	case "k8s-api":
		// /k8s-api/*/version
		if len(segs) == 4 && segs[3] == "version" {
			return true
		}
		// /k8s-api/*/api、/k8s-api/*/api/v1
		if len(segs) == 4 && segs[3] == "api" {
			return true
		}
		if len(segs) == 5 && segs[3] == "api" && segs[4] == "v1" {
			return true
		}
		// /k8s-api/*/apis
		if len(segs) == 4 && segs[3] == "apis" {
			return true
		}
		// /k8s-api/*/apis/*/v*  （v1/v1beta1 …）
		if len(segs) == 6 && segs[3] == "apis" && strings.HasPrefix(segs[5], "v") {
			return true
		}
		// /k8s-api/*/openapi/**
		if len(segs) >= 5 && segs[3] == "openapi" {
			return true
		}
	}
	return false
}

// ---------- 405 预检 / 参数校验 / 页面形态分流 ----------

// springAllowOrder 把方法集排成原版 Spring 自动 OPTIONS 的 Allow 头顺序。
//
// 原版 Allow 由 Spring 反射收集 Controller 的 @*Mapping 方法后按**声明顺序**输出
// （实测 KubeApiController ⇒ "PUT,PATCH,GET,HEAD,DELETE,POST,OPTIONS"；
//
//	单方法路由 ⇒ "GET,HEAD,OPTIONS"）。
//
// 该顺序依赖 JVM 的方法排列，不可推导 ⇒ 按实测值建表。
func springAllowOrder(methods []string) string {
	has := map[string]bool{}
	for _, m := range methods {
		has[m] = true
	}
	// 实测形态一：KubeApiController 的 5 个映射方法 + HEAD + OPTIONS
	if has["GET"] && has["POST"] && has["PUT"] && has["PATCH"] && has["DELETE"] {
		return "PUT,PATCH,GET,HEAD,DELETE,POST,OPTIONS"
	}
	// 实测形态二：单 GET 路由
	if has["GET"] && !has["POST"] && !has["PUT"] && !has["PATCH"] && !has["DELETE"] {
		return "GET,HEAD,OPTIONS"
	}
	// 其余按仓内 methodWeight 序（黄金权重序）
	return strings.Join(methods, ", ")
}

func precheck(c *app.RequestContext, path, method, staticDir string) bool {
	// 真路由命中：方法不符 ⇒ 405rt；缺必填 query ⇒ 400pd
	if r, ok := routemeta.Match(path); ok {
		// ⚠️ 页面域（Vue 域：/k8s/**、/cluster/**、/profile/**、/auth/**）的路由
		//    是 /k8s/** 这类 catch-all，会被 routemeta 命中 —— 但原版由
		//    VueController 处理，形态与 API 域不同 ⇒ 交给 SPA 分流。
		if spaKind(path) != spaNone && !apiPrefix(path) {
			return spaPreflight(c, path, method, staticDir)
		}
		// OPTIONS 命中 Controller 映射 ⇒ 原版 Spring 的自动 OPTIONS 处理：
		// 200 + Allow 头（方法集）+ 空体。
		if method == "OPTIONS" {
			response.Emit(c, response.Shape{
				Status: 200, Allow: springAllowOrder(r.Methods), AcceptP: true, Mode: response.ModeCL,
			})
			return false
		}
		allowed := slices.Contains(r.Methods, method)
		if !allowed {
			if method == "HEAD" {
				// 黄金特例：真路由方法不匹配的 HEAD ⇒ 500 白标（ct=application/json、
				// vary=accept-encoding、无 TE），at 保留（token 行）。
				// ⚠️ 仅当该路径**不在** GET 方法集合内才如此；
				//    HEAD 命中 GET 的路由（/k8s-api/{c}/** 等）⇒ 走 Controller（与 GET 同形）。
				hasGet := slices.Contains(r.Methods, "GET")
				if !hasGet {
					white500(c, path, false, false)
					return false
				}
				// 有 GET ⇒ 按 GET 同形（交 Controller 处理，HEAD 无体）
				return true
			}
			mode := response.ModeChunked
			if isWrite(method) {
				mode = response.ModeClose
			}
			response.ProblemDetail(c, 405, "Method Not Allowed",
				"Method '"+method+"' is not supported.", path, ctProblem, "", strings.Join(r.Methods, ", "), false, mode)
			return false
		}
		for _, f := range r.RequiredQ[method] {
			// ⚠️ Spring 的 @RequestParam(required=true) 只在参数**不存在**时报 400；
			// 「存在但值为空串」是合法值（原版前端就常传 apiGroup= / namespaced=true）。
			// 这里必须判断**是否存在**，不能判断值是否为空。
			if !c.Request.URI().QueryArgs().Has(f) {
				response.ProblemDetail(c, 400, "Bad Request",
					"Required parameter '"+f+"' is not present.", path, ctProblem, "", "", false, response.ModeClose)
				return false
			}
		}
		// @NotEmpty 的 query 参数：存在但**值为空串** ⇒ 400。
		// 消息形如 "<控制器方法名>.<参数名>: must not be empty"，多个违规用 ", " 连接，
		// 顺序按**参数声明逆序**（对齐 Spring 方法级校验的汇总顺序）。
		// ⚠️ 这里用的是 KuboardResponse 信封（ConstraintViolationException 分支），
		//    不是 ProblemDetail —— 与上面的「参数不存在」分支形态不同。
		if notEmpty := r.NotEmptyQ[method]; len(notEmpty) > 0 {
			methodName := r.MethodNames[method]
			violations := make([]string, 0, len(notEmpty))
			for _, f := range notEmpty {
				if v, _ := c.Request.URI().QueryArgs().PeekExists(f); v == "" {
					violations = append(violations, methodName+"."+f+": must not be empty")
				}
			}
			if len(violations) > 0 {
				response.Fail(c, 400, strings.Join(violations, ", "))
				return false
			}
		}
		return true
	}

	if method == "GET" {
		return true // SPA/静态接管（static.Handler + catch-all + NoRoute）
	}
	if method == "HEAD" {
		// HEAD 无路由树 ⇒ 闸内按 GET 同形渲染。Emit 以空 body stream 清体，
		// 同时躲开 Hertz serveError 对 404 空体的 text/plain "Not Found" 覆盖。
		srv := static.New(staticDir)
		if spaKind(path) != spaNone {
			srv.ServeIndex(c)
		} else if !srv.ServeFile(c, path) {
			static.NotFound(c)
		}
		// 本分支 return false ⇒ Contract Abort ⇒ 链不再推进（Gzip 中间件
		// 不会执行）——压缩判定必须就地补跑：活体实测（orig_live 测点②）
		// 原版对 ≥5KB 静态 HEAD 照样挂 Content-Encoding: gzip。
		gzipIfEligible(c)
		return false
	}

	return spaPreflight(c, path, method, staticDir)
}

// spaPreflight 是 SPA 域（页面域）的 OPTIONS / 写方法形态分流。
//
// 原版页面域由 VueController（/k8s/**、/cluster/** …）与 SpaController
// （catch-all）分别处理，两者的 OPTIONS / 405 形态不同：
//
//	spaVue（/k8s/**、/cluster/**、/profile/**、/auth/**）：
//	  OPTIONS ⇒ 200 Allow="GET,HEAD,OPTIONS" + accept-patch 空头
//	  写方法  ⇒ 405 ProblemDetail（instance=原路径、Allow=GET）
//	spaAny（单段无点、/helm/**、/audit/event）：
//	  OPTIONS ⇒ 200 Allow="GET,HEAD,POST,PUT,PATCH,DELETE,OPTIONS" + accept-patch
//	  写方法  ⇒ 405 ProblemDetail（instance=/index.html、Allow="GET, HEAD"、Content-Language）
//	spaRoot（/）：
//	  OPTIONS ⇒ 200 Allow="GET,HEAD,OPTIONS"（无 accept-patch）
//	  写方法  ⇒ 405 白标 + Allow="GET, HEAD"
func spaPreflight(c *app.RequestContext, path, method, staticDir string) bool {
	kind := spaKind(path)
	if method == "GET" {
		// Vue 域的 GET 由 static 处理器接管（转发 index.html）
		return true
	}
	if method == "HEAD" {
		srv := static.New(staticDir)
		if kind != spaNone {
			srv.ServeIndex(c)
		} else if !srv.ServeFile(c, path) {
			static.NotFound(c)
		}
		// 同 precheck：闸内短路 ⇒ 压缩判定就地补跑（见上）。
		gzipIfEligible(c)
		return false
	}
	if method == "OPTIONS" {
		switch kind {
		case spaRoot:
			response.EmptyOK(c, "GET,HEAD,OPTIONS", false, response.ModeClose)
			return false
		case spaVue:
			response.EmptyOK(c, "GET,HEAD,OPTIONS", true, response.ModeClose)
			return false
		case spaAny:
			if path == "/profile" {
				// 黄金混合形态：/profile 的 OPTIONS 按 VueController 形，
				// 写方法仍按 SpaController 形（405spa）。
				response.EmptyOK(c, "GET,HEAD,OPTIONS", true, response.ModeClose)
			} else {
				response.EmptyOK(c, "GET,HEAD,POST,PUT,PATCH,DELETE,OPTIONS", true, response.ModeClose)
			}
			return false
		}
		return true // 非 SPA ⇒ 静态 404
	}

	// 写方法（token；匿名写已被 CSRF 闸拦截）
	switch kind {
	case spaRoot:
		response.WhiteLabel(c, 405, "Method Not Allowed", path, false, false, response.ModeChunked)
		c.Response.Header.Set("Allow", "GET, HEAD")
		return false
	case spaVue:
		response.ProblemDetail(c, 405, "Method Not Allowed",
			"Method '"+method+"' is not supported.", path, ctProblem, "", "GET", false, response.ModeChunked)
		return false
	case spaAny:
		response.ProblemDetail(c, 405, "Method Not Allowed",
			"Method '"+method+"' is not supported.", "/index.html", ctProblemUTF8, "Origin", "GET, HEAD", false, response.ModeChunked)
		c.Response.Header.Set("Content-Language", "en-US")
		return false
	}
	return true // 非 SPA ⇒ 静态 404（写方法同样 404）
}

// ---------- login 域方法矩阵（黄金实测，不推机制） ----------
//
//	/api/login.kuboard.cn/v4/login（精确，POST 真路由）：
//	  POST⇒业务；GET⇒405 allow=POST chunked；HEAD⇒500 CL；OPTIONS/PUT/PATCH/DELETE⇒500 chunked
//	/api/login.kuboard.cn/v4/logout（精确，POST 真路由）：
//	  POST⇒200 chunked 空；GET⇒405 chunked；HEAD⇒500 CL；OPTIONS⇒500 chunked；PUT/PATCH/DELETE⇒405 close
//	/api/login.kuboard.cn/v4/login/**：
//	  anon 读(HEAD/OPTIONS 含)⇒401full；anon 写⇒CSRF 闸(403unsup)；
//	  token GET⇒404nost chunked；token 写⇒404nost close；token HEAD/OPTIONS⇒500
//	/api/login.kuboard.cn/v4/**（todo/oidc/zzz 等）：
//	  anon GET⇒401full；anon HEAD/OPTIONS⇒500；anon 写⇒CSRF 闸；
//	  token GET⇒404nost chunked；token 写⇒404nost close；token HEAD/OPTIONS⇒500
//
// 返回 true 表示已终止响应。
func loginDomain(c *app.RequestContext, path, method string, st authStateT, user *auth.User) bool {
	at := ""
	if st == authToken {
		at = signedAuthTime(user)
	}
	const pLogin = "/api/login.kuboard.cn/v4/login"
	const pLogout = "/api/login.kuboard.cn/v4/logout"

	if path == pLogin {
		switch method {
		case "POST":
			return false // 业务 handler（无效体 ⇒ 500 白标由 handler 发）
		case "GET":
			response.ProblemDetail(c, 405, "Method Not Allowed",
				"Method 'GET' is not supported.", pLogin, ctProblem, "", "POST", false, response.ModeChunked)
			if at != "" {
				c.Response.Header.Set("Kb-Auth-Time", at)
			}
		case "HEAD":
			white500At(c, pLogin, at)
		default: // OPTIONS/PUT/PATCH/DELETE ⇒ 500 chunked
			white500At(c, pLogin, at)
		}
		return true
	}
	if path == pLogout {
		switch method {
		case "POST":
			response.EmptyOK(c, "", false, response.ModeChunked)
		case "GET":
			response.ProblemDetail(c, 405, "Method Not Allowed",
				"Method 'GET' is not supported.", pLogout, ctProblem, "", "POST", false, response.ModeChunked)
		case "HEAD":
			white500At(c, pLogout, "")
		default: // OPTIONS⇒500；PUT/PATCH/DELETE⇒405 close
			if method == "OPTIONS" {
				white500At(c, pLogout, "")
			} else {
				response.ProblemDetail(c, 405, "Method Not Allowed",
					"Method '"+method+"' is not supported.", pLogout, ctProblem, "", "POST", false, response.ModeClose)
			}
		}
		return true
	}

	// 真实路由且方法匹配 ⇒ 落业务 handler（login-menu/login-get-profile/
	// login-todo-list/user-key-secret 等都是真路由；黄金矩阵只钉了非真路由的兜底形）。
	if r, ok := routemeta.Match(path); ok {
		if slices.Contains(r.Methods, method) {
			// ISSUE-087：**匿名**请求在原版走安全链 —— login 域除 login/logout 外
			// 由 .authenticated() 拦 ⇒ 401「Full authentication is required」；
			// 而 MFA / backup-reminder-mute / user-key-secret 的**写**由
			// 授权管理器判 ⇒ 403 + RBAC 报文（deniedRender）。
			// 此前这里一律放行给 handler ⇒ 匿名即可读到 login-password-policy、
			// login-backup-reminder/status 等数据（越权读）。
			if st == authNone {
				if loginAnonDenyWrite(path, method) {
					deniedRender(c, path, method, "")
					return true
				}
				full401(c)
				return true
			}
			return false
		}
	}

	loginSub := strings.HasPrefix(path, pLogin+"/")
	// anon 写非豁免 ⇒ CSRF 闸已拦（403unsup）；豁免写（oidc）不进这
	if st == authNone {
		switch method {
		case "GET", "HEAD":
			if loginSub {
				full401(c)
				return true
			}
			if method == "GET" {
				full401(c)
				return true
			}
			white500At(c, path, "") // 非 login/ 的 anon HEAD ⇒ 500
		case "OPTIONS":
			if loginSub {
				full401(c)
			} else {
				white500At(c, path, "")
			}
		default: // 写
			full401(c) // （一般到不了：CSRF 闸先拦）
		}
		return true
	}
	// token
	switch method {
	case "GET":
		notFound404At(c, path, response.ModeChunked, at)
	case "HEAD", "OPTIONS":
		// 黄金 at 矩阵：login*/** 的 500 有 at；/todo、/oidc/zzz 等无。
		at5 := ""
		if loginSub {
			at5 = at
		}
		white500At(c, path, at5)
	default: // 写 ⇒ 404nost close
		notFound404At(c, path, response.ModeClose, at)
	}
	return true
}

// loginAnonDenyWrite 判定 login 域里「匿名请求结局是 403（授权管理器判）」的路径。
//
// 原版实测（2026-11-29，kb-orig 冷实例，逐条 GET/POST/PUT/DELETE）：
//
//	401：login-menu / login-password-policy / login-update-password /
//	     login-update-profile / login-get-profile / login-list-user-group /
//	     login-todo-list / login-refresh-token / login-backup-reminder/status /
//	     login-mfa/enroll(GET) / user-key-secret(GET)
//	403：login-mfa/**(写) / login-backup-reminder/mute(POST) / user-key-secret(写)
//
// ⇒ 这三条写路径由授权管理器判（用户[unkownUser]没有权限…），其余走 .authenticated()。
func loginAnonDenyWrite(path, method string) bool {
	if method == "GET" || method == "HEAD" {
		return false
	}
	for _, p := range []string{
		"/api/login.kuboard.cn/v4/login-mfa",
		"/api/login.kuboard.cn/v4/login-backup-reminder/mute",
		"/api/login.kuboard.cn/v4/user-key-secret",
	} {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// white500At 是带 at 的 500 白标。
func white500At(c *app.RequestContext, path, at string) {
	response.WhiteLabel(c, 500, "Internal Server Error", path, false, false, response.ModeChunked)
	if at != "" {
		c.Response.Header.Set("Kb-Auth-Time", at)
	} else {
		c.Response.Header.Del("Kb-Auth-Time")
	}
}

// notFound404At 是 404nost（login 域无路由形态）：ct=problem+json、vary=Origin。
func notFound404At(c *app.RequestContext, path string, mode int, at string) {
	trimmed := strings.Trim(path, "/")
	response.Emit(c, response.Shape{
		Status: 404, CT: "application/problem+json", VaryLines: response.CorsVary, Mode: mode,
		Body: []byte(`{"type":"about:blank","title":"Not Found","status":404,"detail":` +
			mustJSON("No static resource "+trimmed+".") + `,"instance":` + mustJSON(path) + `}`),
	})
	if at != "" {
		c.Response.Header.Set("Kb-Auth-Time", at)
	} else {
		c.Response.Header.Del("Kb-Auth-Time")
	}
}

// ---------- denied 渲染（CSRF 匿名写） ----------

// deniedRender 对齐原 CustomAccessDeniedHandler：重跑分析器，
// 抛 ⇒ 500 白标；unacceptable/scopeType==null ⇒ 403unsup；可解析 ⇒ 403deny。
func deniedRender(c *app.RequestContext, path, method, userName string) {
	segs := pathParts(path)
	// k8s 前缀段数不足 ⇒ 分析器抛
	if k8sPrefix(path) && len(segs) < 4 {
		white500(c, path, true, true)
		return
	}
	// /api/ 前缀段数不足 ⇒ unacceptable
	if strings.HasPrefix(path, "/api/") && len(segs) >= 5 {
		// 原版 CustomAccessDeniedHandler 会**重跑**分析器再拼文案 ⇒ 本处的
		// group/resource/verb 必须与分析器口径一致（mcp.kuboard.cn/change-plans
		// ⇒ 资源[plans]、cluster-cache ⇒ 分组改写为 cluster.kuboard.cn、
		// containsUid 感知的 get/list 动词）。
		group, resource, v := segs[2], segs[4], verb(method)
		if res, err := authz.AnalyzeK8sApi(method, path); err == nil {
			group = res.Group
			resource = res.Resource
			v = string(res.Verb)
		} else if len(segs) > 6 {
			resource = segs[4] + "/" + segs[6]
		}
		// ⚠️ 原版 2026-12-05 重建后，这族 403 的**响应体形态**已变：
		// 文案不再带用户名，且新增 data.required ⇒ 见 permission_deny.go。
		renderPermissionDenied(c, group, resource, v)
		return
	}
	// k8s 前缀：用分析器判定 scopeType ⇒ 决定 403deny 的文案形态。
	//
	// 原版 CustomAccessDeniedHandler 按 apiResource.getScopeType() 分三种：
	//   cluster    ⇒ 用户[X]没有权限对集群[C]接口分组[G]中的资源[R]执行[V]操作
	//   namespace  ⇒ 用户[X]没有权限对集群[C]名称空间[NS]接口分组[G]中的资源[R]执行[V]操作
	//   null/其它  ⇒ 不支持此类请求URL <uri>
	if k8sPrefix(path) {
		res, err := authz.AnalyzeK8sRuntime(method, path)
		if err != nil {
			white500(c, path, true, true)
			return
		}
		if res.Acceptable && res.ScopeType != "" && res.Resource != "" {
			// ⚠️ 原版文案用的是**原始 group**（k8s 的 api 分支是空串 ""），
			// 不是 evaluate 内部归一化后的 "api"（归一化只影响查表，不影响文案）。
			group := res.Group
			var msg string
			if res.ScopeType == authz.ScopeNamespace {
				msg = "用户[" + denyUserName(userName) + "]没有权限对集群[" + res.Cluster + "]名称空间[" + res.Namespace +
					"]接口分组[" + group + "]中的资源[" + res.Resource + "]执行[" + string(res.Verb) + "]操作"
			} else {
				msg = "用户[" + denyUserName(userName) + "]没有权限对集群[" + res.Cluster + "]接口分组[" + group +
					"]中的资源[" + res.Resource + "]执行[" + string(res.Verb) + "]操作"
			}
			response.KubuddyJSON(c, 403, msg, response.ModeClose, false, true)
			return
		}
	}
	// k8s 前缀段数足够但 resource 空（scopeType==null）⇒ 403unsup
	unsup403(c, path)
	c.Response.Header.Set("Set-Cookie", "kb.session="+response.NewRequestID()+"; Path=/; HttpOnly")
}

// ---------- 固定渲染 ----------

// denyUserName 解析 403 拒绝文案里的用户名。
//
// 原版 CustomAccessDeniedHandler 用 authentication.getUserName()：
//   - JWT 主体 ⇒ 取 JWT 的 "un" claim；
//   - 内建用户库/AK.SK ⇒ 取 AK.SK 的 username；
//   - 其它（匿名、Webhook token）⇒ 字面量 "unkownUser"（原版拼写如此）。
//
// Go 侧只有 JWT 一条主体路径 ⇒ 传入 JWT 的 un（= auth.User.Username）；
// 匿名请求传空串 ⇒ 落回 "unkownUser"。
func denyUserName(userName string) string {
	if userName == "" {
		return "unkownUser"
	}
	return userName
}

func full401(c *app.RequestContext) {
	response.Emit(c, response.Shape{
		Status: 401, CT: ctJSONLower,
		Extra: [][2]string{{"WWW-Authenticate", "Bearer"}},
		Body:  kubuddyMsg(401, "Full authentication is required to access this resource"),
		Mode:  response.ModeClose,
	})
}

func unsup403(c *app.RequestContext, path string) {
	response.KubuddyJSON(c, 403, "不支持此类请求URL "+path, response.ModeClose, false, false)
}

func white500(c *app.RequestContext, path string, charsetUTF8, cookie bool) {
	response.WhiteLabel(c, 500, "Internal Server Error", path, charsetUTF8, cookie, response.ModeChunked)
}

// renderCheckAuthorityError 按异常族渲染 CheckAuthority 拒绝：
//
//   - [StaleLogin]/[AccountExpired]（AccessDeniedException）⇒ CustomAccessDeniedHandler
//     "[" 分支：HTTP 401 + body code 403 + ctJSONLower（既有形态，黄金/kick 探针已证）；
//   - UserRowMissingError（原 KbAssert ⇒ KuboardException，**非** AccessDenied）⇒
//     本调用点在 security 链内（decide 位）或 filter 位，异常逃逸到容器错误派发 ⇒
//     **500 白标** —— 与分析器 KuboardException 同型同位（KuboardException 无
//     @ResponseStatus，容器对未捕获异常强制 500；黄金矩阵分析器 500 白标即此族）。
//     controller 位（menu/k8s-proxy）不走本函数，走 @ExceptionHandler ⇒ 401+code401。
func renderCheckAuthorityError(c *app.RequestContext, path string, err error) {
	if errors.Is(err, auth.ErrAccountDisabled) {
		// 原版 AccessDeniedException("[AccountDisabled] 您的账号已被禁用")
		// ⇒ 与 [StaleLogin] / [AccountExpired] 同族：HTTP 401 + body code 403，
		// 文案逐字取原版字符串。
		response.Emit(c, response.Shape{
			Status: 401, CT: ctJSONLower,
			Body: kubuddyMsg(403, "[AccountDisabled] 您的账号已被禁用"),
			Mode: response.ModeClose,
		})
		return
	}
	if _, ok := errors.AsType[*auth.UserRowMissingError](err); ok {
		white500(c, path, false, false)
		return
	}
	response.Emit(c, response.Shape{
		Status: 401, CT: ctJSONLower,
		Body: kubuddyMsg(403, err.Error()),
		Mode: response.ModeClose,
	})
}

func kubuddyMsg(status int, msg string) []byte {
	return []byte(`{"message":` + mustJSON(msg) + `,"code":` + itoa(status) + `,"timestamp":"` + response.NowStamp() + `"}`)
}

// ---------- 判定工具 ----------

func isMcp(path string) bool {
	return path == "/mcp" || strings.HasPrefix(path, "/mcp-subscriptions/")
}

// mcpHasCredential 判断请求是否带了 MCP 凭证（Authorization / Kb-Access-Key）。
//
// 带凭据 ⇒ 放行给 MCP 端点自己判（有效性）；不带 ⇒ 原版 401 形态。
func mcpHasCredential(c *app.RequestContext) bool {
	if strings.TrimSpace(string(c.GetHeader("Kb-Access-Key"))) != "" {
		return true
	}
	return strings.TrimSpace(string(c.GetHeader("Authorization"))) != ""
}

func isWrite(method string) bool {
	return method == "POST" || method == "PUT" || method == "PATCH" || method == "DELETE"
}

func csrfExempt(path string) bool {
	const login = "/api/login.kuboard.cn/v4/login"
	if strings.HasPrefix(path, login) && !strings.HasPrefix(path, login+"/") {
		return true // login*（不跨 /）
	}
	if path == "/api/login.kuboard.cn/v4/logout" {
		return true
	}
	if strings.HasPrefix(path, "/api/anonymous.kuboard.cn/v4/oidc/") {
		return true
	}
	if strings.HasPrefix(path, "/api/auth.kuboard.cn/v4/oidc/") {
		return true
	}
	return false
}

func apiPrefix(path string) bool {
	return strings.HasPrefix(path, "/api/") || k8sPrefix(path)
}

func k8sPrefix(path string) bool {
	return strings.HasPrefix(path, "/k8s-api/") || strings.HasPrefix(path, "/k8s-ws/") || strings.HasPrefix(path, "/k8s-proxy/")
}

// needAuthTime 排除 login-menu（原 KuboardUserAuthHeaderFilter 的例外）。
// ⚠️ 实测：GET /api/login.kuboard.cn/v4/login-menu 的响应（200 与踢出 500）均无
// Kb-Auth-Time；排除前缀必须命中真实路由名 login-menu（旧前缀 /v4/menu 不匹配它）。
func needAuthTime(path string) bool {
	return hasAuthTime(path) && !strings.HasPrefix(path, "/api/login.kuboard.cn/v4/menu") &&
		!strings.HasPrefix(path, "/api/login.kuboard.cn/v4/login-menu")
}

// gateClass 判定该路径是否走原版的授权评估（KuboardUserAuthorityFactory 被调用）：
//
//   - /api/ 域：真路由命中且非 login 域（login 域 .authenticated() 不跑授权评估；
//     login-menu 的踢出由控制器 evict+rebuild 触发 ⇒ 500 advice 形态）
//   - /k8s-api/ 域：非 ConfigSecurity 白名单（checkAuthority 路径）
//   - 其余（页面域、未命中真路由、permitAll、/k8s-proxy/（控制器内鉴权））：不踢
func gateClass(path string) bool {
	if isPermitAll(path) {
		return false
	}
	if strings.HasPrefix(path, "/api/") {
		// ★ 2026-11-21：/api/ 域的踢出闸与 RBAC 判定已合并进 authorize() 的
		// apiRBACGate（顺序对齐原版：踢出在 evaluate 之前），此处不再重复。
		return false
	}
	if strings.HasPrefix(path, "/k8s-api/") {
		if k8sWhitelisted(path) {
			return false
		}
		_, ok := routemeta.Match(path)
		return ok
	}
	return false
}

func hasAuthTime(path string) bool {
	return strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/k8s-api/")
}

// isPermitAll 对齐 ConfigSecurity 的 permitAll 列表。
func isPermitAll(path string) bool {
	switch path {
	case "/api/login.kuboard.cn/v4/login", "/api/login.kuboard.cn/v4/logout",
		"/actuator/health", "/k8s-ws/probe", "/k8s-ws/reachability",
		// /k8s-ws/request-size：上游 v4.3.7.1 起纳入 ConfigSecurity 的 permitAll
		// （浏览器在**未登录**页也要用它量 request line 长度上限）。
		"/k8s-ws/request-size":
		return true
	}
	return strings.HasPrefix(path, "/api/anonymous.kuboard.cn/v4/")
}

// spaKind 判定页面 controller 归属。
type spaKindT int

const (
	spaNone spaKindT = iota // 静态资源域（404nost）
	spaRoot                 // GET / ⇒ index.html；写 ⇒ 405wl
	spaVue                  // /cluster/** /profile/** /k8s/** /auth/**（GET-only）
	spaAny                  // /helm/** /audit/event /{单段无点}（ANY ⇒ forward index）
)

func spaKind(path string) spaKindT {
	if path == "/" {
		return spaRoot
	}
	if strings.HasSuffix(path, "/") {
		return spaNone // 尾斜杠不进 SPA（/nonexistent/ ⇒ 404nost）
	}
	segs := segList(path)
	if len(segs) >= 2 {
		switch segs[0] {
		case "cluster", "profile", "k8s", "auth":
			return spaVue
		case "helm":
			return spaAny
		case "audit":
			if path == "/audit/event" {
				return spaAny
			}
		}
		return spaNone
	}
	// 单段：无点 ⇒ SPA 兜底；有点 ⇒ 静态资源域
	if len(segs) == 1 && !strings.Contains(segs[0], ".") {
		return spaAny
	}
	return spaNone
}

// pathParts 对齐 Java 的 path.split("/")：
//   - 保留前导空串（Java 也保留）
//   - **丢弃尾部空串**（Java 语义；Go 的 strings.Split 会保留）
//
// "/api/zzz" ⇒ ["", "api", "zzz"]（len 3 < 5 ⇒ unacceptable）；
// "/k8s-api/zzz" ⇒ ["", "k8s-api", "zzz"]（len 3 < 4 ⇒ 分析器抛）；
// "/k8s-api/zzz/" ⇒ ["", "k8s-api", "zzz"]（尾部空串被丢 ⇒ 同上）。
func pathParts(path string) []string {
	return authz.JavaSplit(path)
}

func segList(path string) []string {
	p := strings.Trim(path, "/")
	if p == "" {
		return []string{""}
	}
	return strings.Split(p, "/")
}

func verb(method string) string {
	switch method {
	case "POST":
		return "create"
	case "PUT", "PATCH":
		return "update"
	case "DELETE":
		return "delete"
	default:
		return "get"
	}
}
