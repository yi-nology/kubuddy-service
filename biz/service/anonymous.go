package service

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册匿名域路由（免认证）。
func init() {
	Register("OidcLoginController.loginStart", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().LoginStart(ctx, c)
	})
	Register("AnonymousController.getLoginConfig", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getLoginConfig(ctx, c)
	})
	Register("AnonymousController.getConfigBranding", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getConfigBranding(ctx, c)
	})
}

// getLoginConfig 实现 GET /api/anonymous.kuboard.cn/v4/login-config。
//
// 原实现返回 Map<String, Object>（LinkedHashMap，字段顺序固定），
// 这里用有序结构体还原同样的键序与「null 即省略」语义。
func (s *Services) getLoginConfig(ctx context.Context, c *app.RequestContext) {
	cfg := s.Conf.LoadConfigLogin()
	policy := cfg.PasswordPolicy

	// 与原版 AnonymousController.getLoginConfig 的 put 顺序一致
	out := newOrderedMap()
	out.Put("enableUserRepositoryWebhook", cfg.EnableUserRepositoryWebhook)
	// 原版是 Jackson 的 default-property-inclusion = NON_NULL ⇒ **null 的字段不出现**。
	// 未配置 webhook 时原版这一键整个不存在；而 Go 的 string 零值是 ""（不是 nil），
	// 直接 Put 会输出 "userRespositoryWebhookUrl":"" ⇒ 与原版逐字节不一致
	// （43 集群对拍实测：原版 login-config 无此键，复刻有且值为空串）。
	// 这里把「未配置」（空串）按 null 处理 ⇒ 键不出现；配了 URL 时照常输出。
	if cfg.UserRepositoryWebhookURL != "" {
		out.Put("userRespositoryWebhookUrl", cfg.UserRepositoryWebhookURL)
	}
	out.Put("hideUserNotFoundExceptions", cfg.HideUserNotFoundExceptions)
	out.Put("initPasswordValidDays", cfg.InitPasswordValidDays)
	out.Put("modifyPasswordValidDays", cfg.ModifyPasswordValidDays)
	out.Put("sessionTimeoutInMinutes", cfg.SessionTimeoutInMinutes)
	out.Put("allowMultipleLogins", cfg.AllowMultipleLogins)
	out.Put("enableMfa", cfg.EnableMfa)
	out.Put("mfaBindRequired", cfg.MfaBindRequired)
	out.Put("mfaRecoveryCodesEnabled", cfg.MfaRecoveryCodesEnabled)
	out.Put("passwordPolicy", policy)
	out.Put("enableOidc", cfg.EnableOidc)
	if cfg.EnableOidc {
		out.Put("oidcDisplayName", cfg.OidcDisplayName)
		out.Put("oidcLoginUrl", "/api/anonymous.kuboard.cn/v4/oidc/login-start")
	}
	out.Put("oidcSilentRefreshEnabled", cfg.OidcSilentRefreshEnabled)
	out.Put("oidcSilentRefreshThresholdSeconds", cfg.OidcSilentRefreshThreshold())
	out.Put("swaggerEnabled", s.Cfg.SwaggerOn)

	response.OK(c, out)
}

// getConfigBranding 实现 GET /api/anonymous.kuboard.cn/v4/branding。
func (s *Services) getConfigBranding(ctx context.Context, c *app.RequestContext) {
	response.OK(c, s.Conf.LoadBranding())
}

// LoginStart 实现 GET /api/anonymous.kuboard.cn/v4/oidc/login-start（OidcLoginController.loginStart）。
//
// 黄金实测（未配置 OIDC 时）：503 {"code":503,"message":"oidc_not_configured"}，
// ct=application/json（无 charset）、chunked、vary: accept-encoding、token 行带 Kb-Auth-Time。
// 原版在 OIDC 未配置时抛 503（CustomSecurityException 族），配置后才 302 到 IdP。
func (s *Services) LoginStart(ctx context.Context, c *app.RequestContext) {
	if !s.oidcProviderConfigured() {
		response.Emit(c, response.Shape{
			Status: 503, CT: "application/json", Vary: "accept-encoding",
			Body: []byte(`{"code":503,"message":"oidc_not_configured","timestamp":"` + response.NowStamp() + `"}`),
			Mode: response.ModeChunked,
		})
		return
	}
	// 已配置：生成 state/nonce/PKCE，302 到 IdP authorization_endpoint
	originParam := c.Query("origin")
	s.oidcLoginStartReal(c, originParam)
}
