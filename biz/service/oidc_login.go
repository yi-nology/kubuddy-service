package service

// OIDC 登录域（匿名）的三条路由：
//
//	GET  /api/anonymous.kuboard.cn/v4/oidc/callback
//	POST /api/anonymous.kuboard.cn/v4/oidc/finish
//	POST /api/anonymous.kuboard.cn/v4/oidc/logout（已弃用的兼容端点）
//
// 对齐原版 cn.kuboard.auth.oidc.OidcLoginController。
//
// 黄金实测（本机未配置 OIDC IdP，原版 127.0.0.1:19080 实测）：
//
//	GET  /oidc/callback              ⇒ 503 {"message":"oidc_not_configured","code":503,...}
//	POST /oidc/finish?code=&state=   ⇒ 503 同上
//	POST /oidc/finish（缺必填参数）     ⇒ 400 ProblemDetail（胶水层参数校验已处理）
//	POST /oidc/logout                ⇒ 200 {"code":200,"data":{},"timestamp":...}
//
// 「是否配置了 IdP」的判定对齐原版 OidcProviderRegistry#currentProvider：
// 仅当 ConfigLogin.enableOidc = true 且 oidcIssuerUri 非空时才有 provider，
// 否则所有依赖 provider 的分支都落到「未配置」语义（503 oidc_not_configured）。

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// init 注册 OIDC 登录域（匿名）的三条路由。
func init() {
	Register("OidcLoginController.callback", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().oidcCallback(ctx, c, req)
	})
	Register("OidcLoginController.finish", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().oidcFinish(ctx, c, req)
	})
	Register("OidcLoginController.logout", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().oidcLogoutAnonymous(ctx, c, req)
	})
}

// oidcLoginConfig 读取 ConfigLogin（OIDC 相关配置都在这份配置里）。
func (s *Services) oidcLoginConfig() *sysconf.ConfigLogin {
	return s.Conf.LoadConfigLogin()
}

// oidcProviderConfigured 判断当前是否配置了 OIDC IdP。
//
// 对齐原版 OidcProviderRegistry#currentProvider：
//
//	cfg != nil && cfg.isEnableOidc() && notBlank(cfg.getOidcIssuerUri())
func (s *Services) oidcProviderConfigured() bool {
	cfg := s.oidcLoginConfig()
	return cfg != nil && cfg.EnableOidc && strings.TrimSpace(cfg.OidcIssuerURI) != ""
}

// oidcAllowedOrigins 返回配置的允许来源列表。
//
// 对齐原版 OidcProviderRegistry#toTransientProvider 把
// ConfigLogin.oidcAllowedOrigins 装进 provider.effectiveAdvanced().getAllowedOrigins()。
func (s *Services) oidcAllowedOrigins() []string {
	cfg := s.oidcLoginConfig()
	if cfg == nil {
		return nil
	}
	return cfg.OidcAllowedOrigins
}

// oidcCallback 实现 GET /api/anonymous.kuboard.cn/v4/oidc/callback。
//
// 原版流程：state → code → token → JWKS 验签 → 签 Kuboard JWT → 302 落地页。
// 其中第一步（currentProvider）为空时直接 503。
func (s *Services) oidcCallback(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model.OidcLoginControllerCallbackReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	if !s.oidcProviderConfigured() {
		// 原版：currentProvider() 为空 ⇒ KuboardException(503, "oidc_not_configured")
		response.Fail(c, http.StatusServiceUnavailable, "oidc_not_configured")
		return
	}

	// 已配置：走真实闭环（error 分支 → state → token → 验签 → 落库 → 签 JWT → 302 落地页）
	if r.Error != "" {
		// 原版：error 非空 ⇒ redirectLoginError(response, provider, "code_exchange_failed")
		s.oidcRedirectLoginError(c, "code_exchange_failed")
		return
	}
	if r.State == "" || r.Code == "" {
		s.oidcSendStateInvalid(c)
		return
	}
	frontendOrigin, token, err := s.oidcCompleteLogin(c, r.Code, r.State, true)
	if err != nil {
		return // oidcCompleteLogin 已写响应
	}
	// 原版：String landing = entry.frontendOrigin() + "/login/oidc-callback#token=" + resp.getAccessToken()
	c.Redirect(http.StatusFound, []byte(frontendOrigin+"/login/oidc-callback#token="+url.QueryEscape(token)))
	c.Abort()
}

// oidcFinish 实现 POST /api/anonymous.kuboard.cn/v4/oidc/finish。
//
// 原版流程：SPA 拿到 code 后调用，用 state 换 token、验签、签发 Kuboard JWT。
func (s *Services) oidcFinish(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model.OidcLoginControllerFinishReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	_ = r

	if !s.oidcProviderConfigured() {
		// 原版：currentProvider() 为空 ⇒ KuboardException(503, "oidc_not_configured")
		response.Fail(c, http.StatusServiceUnavailable, "oidc_not_configured")
		return
	}

	// 已配置：走真实闭环（finish 返回 JSON 形态，供 SPA 用）
	if r.State == "" || r.Code == "" {
		response.Fail(c, http.StatusBadRequest, "state_invalid")
		return
	}
	_, token, err := s.oidcCompleteLogin(c, r.Code, r.State, false)
	if err != nil {
		return // oidcCompleteLogin 已写响应
	}
	policy := s.Conf.LoadConfigLogin()
	_ = policy
	// finish 返回 KuboardLoginResponse 形态（对齐原版 loginService.createJwtForUser 的响应）
	response.OK(c, map[string]any{
		"accessToken":               token,
		"tokenId":                   "", // 复刻的 issueToken 内部生成；保持字段存在对齐形态
		"mfaRecoveryCodesRemaining": 0,
	})
}

// oidcLogoutAnonymous 实现 POST /api/anonymous.kuboard.cn/v4/oidc/logout（已弃用端点）。
//
// 原版 OidcLogoutService#logoutAnonymousFallback 恒返回 (null, null)，
// 且**不再删除任何 OIDC 会话**（已弃用，请改用 POST /api/auth.kuboard.cn/v4/oidc/logout）。
//
// Jackson NON_NULL ⇒ record 的两个字段都是 null ⇒ data = {}（对象存在，字段省略）。
func (s *Services) oidcLogoutAnonymous(ctx context.Context, c *app.RequestContext, req any) {
	response.OK(c, &oidcLogoutResult{})
}

// oidcRedirectLoginError 对齐原版 OidcLoginController#redirectLoginError。
//
// 有允许来源 ⇒ 302 到 <origin>/login?oidcError=<错误码>；
// 没有配置允许来源 ⇒ sendError(502, 错误码)。
//
// ⚠️ 落点只从**白名单**里取（原版：allowed.iterator().next()；Go 侧取配置里的第一项，顺序确定）。
//
//	绝不能用请求参数带来的 origin 回跳 —— 那是开放重定向。
func (s *Services) oidcRedirectLoginError(c *app.RequestContext, errorCode string) {
	origins := oidcUsableOrigins(s.oidcAllowedOrigins())
	if len(origins) == 0 {
		// 原版：log.warn + response.sendError(502, errorCode)
		response.WhiteLabel(c, http.StatusBadGateway, "Bad Gateway",
			string(c.Request.URI().Path()), false, false, response.ModeChunked)
		c.Abort()
		return
	}
	// 原版用 URLEncoder.encode(errorCode, UTF_8)（空格编码为 +）。
	target := origins[0] + "/login?oidcError=" + url.QueryEscape(errorCode)
	c.Redirect(http.StatusFound, []byte(target))
	c.Abort()
}

// oidcSendStateInvalid 对齐原版的 response.sendError(400, "state_invalid")。
//
// Spring 默认错误体（server.error.include-message 未开启 ⇒ 不含 message 字段）：
//
//	{"timestamp":"...","status":400,"error":"Bad Request","path":"..."}
func (s *Services) oidcSendStateInvalid(c *app.RequestContext) {
	response.WhiteLabel(c, http.StatusBadRequest, "Bad Request",
		string(c.Request.URI().Path()), false, false, response.ModeChunked)
}
