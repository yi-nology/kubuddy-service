package service

// OIDC 静默续期 / 登出域（需 JWT）的两条路由：
//
//	POST /api/auth.kuboard.cn/v4/oidc/silent-refresh
//	POST /api/auth.kuboard.cn/v4/oidc/logout
//
// 对齐原版 cn.kuboard.auth.oidc.OidcSilentRefreshController。
//
// 黄金实测（本机未配置 OIDC IdP，原版 127.0.0.1:19080 实测，带 admin 令牌）：
//
//	POST /oidc/silent-refresh ⇒ 200 {"code":200,"timestamp":"..."}（无 data 键）
//	POST /oidc/logout        ⇒ 200 {"code":200,"data":{"jti":"..."},"timestamp":"..."}
//
// ⚠️ 两个形态差异都来自 Jackson 全局 NON_NULL：
//   - silent-refresh 返回 success(null) ⇒ data 为 null ⇒ **整个 data 键不出现**；
//   - logout 返回 record，两个字段都是 null 时 ⇒ data = {}（对象存在、字段省略）。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// oidcLogoutResult 对齐原版 OidcLoginController.OidcLogoutResult（record）。
//
// 原版两个字段都是可空字符串，Jackson NON_NULL ⇒ null 字段不出现在 JSON 里。
type oidcLogoutResult struct {
	// JTI 是本次会话的令牌 ID。
	JTI *string `json:"jti,omitempty"`
	// IdpLogoutURL 是 IdP 的 end_session_endpoint 跳转 URL。
	IdpLogoutURL *string `json:"idpLogoutUrl,omitempty"`
}

// init 注册 OIDC 静默续期 / 登出域的两条路由。
func init() {
	Register("OidcSilentRefreshController.silentRefresh", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().oidcSilentRefresh(ctx, c, req)
	})
	Register("OidcSilentRefreshController.logout", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().oidcLogout(ctx, c, req)
	})
}

// oidcSilentRefresh 实现 POST /api/auth.kuboard.cn/v4/oidc/silent-refresh。
//
// 原版语义：用 IdP refresh_token 换新 id_token 并重签 Kuboard JWT；
// **无法续期时 data=null，不报错**。
func (s *Services) oidcSilentRefresh(ctx context.Context, c *app.RequestContext, req any) {
	u := auth.FromContext(ctx)
	if u == nil || u.Source != auth.SourceOIDC {
		// 原版：reader == null 或 reader.getSource() != oidc ⇒ KuboardResponse.success(null)
		// ⇒ data 为 null ⇒ NON_NULL 下 data 键不出现。
		response.OK(c, nil)
		return
	}

	session, err := s.oidcSessionByJTI(u.TokenID)
	if err != nil {
		logx.Warn("查询 OIDC 会话失败", "jti", u.TokenID, "err", err)
		response.OK(c, nil)
		return
	}
	if session == nil {
		// 原版：findByJti == null ⇒ 返回 null
		response.OK(c, nil)
		return
	}

	if !s.oidcProviderConfigured() {
		// 原版：provider == null ⇒ 丢弃会话（删除）并返回 null
		s.oidcDeleteSession(u.TokenID)
		response.OK(c, nil)
		return
	}

	// 原版这里会用 IdP refresh_token 换新 id_token、验签、重签 Kuboard JWT 并轮换会话。
	// 复刻版没有 IdP 交互实现 ⇒ 保持会话不变、返回 null（不报错，
	// 与原版「无法续期时 data=null，不报错」的对外契约一致）。
	response.OK(c, nil)
}

// oidcLogout 实现 POST /api/auth.kuboard.cn/v4/oidc/logout。
//
// 对齐原版 OidcLogoutService#logout 的顺序与分支：
//
//	jti 为空 ⇒ data={}（record 两字段皆 null，Jackson NON_NULL 省略）；
//	否则「取 id_token hint → 删会话行 → 组 idpLogoutUrl」，
//	返回 {jti, idpLogoutUrl?}——URL 拼不出来时字段省略（与「会话行不存在」
//	分支的既有形态一致：jti 在、idpLogoutUrl 不在）。
func (s *Services) oidcLogout(ctx context.Context, c *app.RequestContext, req any) {
	u := auth.FromContext(ctx)
	if u == nil || u.TokenID == "" {
		// 原版：reader == null 或 jti 为空 ⇒ OidcLogoutResult(null, null) ⇒ data = {}
		response.OK(c, &oidcLogoutResult{})
		return
	}

	// 先取 hint（原版 findIdTokenHintByJti）：查行/解密失败 ⇒ 原版外层 catch 返回
	// (null, null) 且**不删会话行**（deleteByJti 排在取 hint 之后）——这里同序同形。
	hint, err := s.oidcIDTokenHintByJTI(u.TokenID)
	if err != nil {
		logx.Warn("OIDC logout 取 id_token hint 失败，会话行保留", "jti", u.TokenID, "err", err)
		response.OK(c, &oidcLogoutResult{})
		return
	}

	// 原版：删除该 jti 的 OIDC 会话（物理删除），再拼 IdP 登出 URL。
	s.oidcDeleteSession(u.TokenID)

	result := &oidcLogoutResult{JTI: &u.TokenID}
	if logoutURL := s.oidcBuildIDPLogoutURL(c, hint); logoutURL != "" {
		result.IdpLogoutURL = &logoutURL
	}
	response.OK(c, result)
}

// oidcPersistSession 落一行 OIDC 会话（对齐原版 OidcSessionService#saveSession 的
// toEntity 列语义，由 OidcLoginController#persistSession 在登录成功点调用）：
//
//	id                     = jti（本次签发的 Kuboard tokenId）
//	user_id                = 用户 ID
//	idp_id_token           = encrypt(本次 IdP id_token)——logout 的 id_token_hint 来源
//	idp_refresh_token      = encrypt(refresh_token)（IdP 未给 ⇒ NULL）
//	idp_access_token       = encrypt(access_token)
//	idp_id_token_expires_at = now + expires_in（原版直接取 token 响应的 expires_in）
//	idp_refresh_expires_at  = now + refresh_expires_in（未返回 ⇒ NULL）
//	created_at             = now（GORM autoCreateTime）
//	last_refresh_at        = now（原版 toEntity 显式置位）
//
// 三个 token 字段与原版一样走 OidcFieldCipher（AES/GCM，无 "ENC:" 前缀——
// 前缀是 OidcProviderConfigCipher 的约定，不适用于会话行）。
//
// 任一加密失败（ConfigOidc.cipherKey 缺失/损坏）或写库失败 ⇒ 只告警、不落行、
// **不阻断登录**——对齐原版 persistSession 的 try/catch：登录成功优先，会话行可缺
// （缺行时 logout 退化为「只删本地、不给 idpLogoutUrl」，silent-refresh 返回 null）。
//
// subject 是 IdP 侧的 subject（上游 v4.3.4.0 起落 kb_u_oidc_session.idp_sub）：
// 背通道登出按 (idp_sub, idp_sid) 定位会话 ⇒ 没有它就退不干净。
func (s *Services) oidcPersistSession(jti, userID, subject string, tokens *oidcTokenResponse) {
	if jti == "" {
		// 原版：resp.getTokenId() 为空 ⇒ log.warn + skip（不落行）。
		logx.Warn("OIDC 登录成功但 tokenId 为空，跳过会话行落库")
		return
	}
	cipher := sysconf.NewOidcFieldCipher(s.Conf)
	// 空值映射为 NULL 列：Go 的 token 响应结构里「字段缺失」与「空串」不可分，
	// 原版 Java 缺失为 null ⇒ encrypt(null) 返回 null ⇒ 列 NULL，这里同形。
	encryptField := func(v string) (*string, error) {
		if v == "" {
			return nil, nil
		}
		enc, err := cipher.Encrypt(v)
		if err != nil {
			return nil, err
		}
		return &enc, nil
	}
	idToken, err := encryptField(tokens.IDToken)
	if err != nil {
		logx.Warn("OIDC 会话 idp_id_token 加密失败，跳过会话行落库", "err", err)
		return
	}
	refreshToken, err := encryptField(tokens.RefreshToken)
	if err != nil {
		logx.Warn("OIDC 会话 idp_refresh_token 加密失败，跳过会话行落库", "err", err)
		return
	}
	accessToken, err := encryptField(tokens.AccessToken)
	if err != nil {
		logx.Warn("OIDC 会话 idp_access_token 加密失败，跳过会话行落库", "err", err)
		return
	}

	now := time.Now()
	row := db.TableOidcSession{
		ID:              jti,
		UserID:          userID,
		IdpIDToken:      idToken,
		IdpRefreshToken: refreshToken,
		IdpAccessToken:  accessToken,
		LastRefreshAt:   &now,
	}
	if subject != "" {
		row.IdpSub = &subject
	}
	if tokens.ExpiresIn > 0 {
		expiresAt := now.Add(time.Duration(tokens.ExpiresIn) * time.Second)
		row.IdpIDTokenExpiresAt = &expiresAt
	}
	if tokens.RefreshExpiresIn > 0 {
		refreshExpiresAt := now.Add(time.Duration(tokens.RefreshExpiresIn) * time.Second)
		row.IdpRefreshExpiresAt = &refreshExpiresAt
	}
	if err := s.DB.Create(&row).Error; err != nil {
		logx.Warn("OIDC 会话行落库失败", "jti", jti, "err", err)
	}
}

// oidcIDTokenHintByJTI 取会话行的 id_token hint（对齐原版 OidcSessionService
// #findIdTokenHintByJti：查行 → 解密 idp_id_token；无行/无值 ⇒ 空串）。
//
// 解密失败返回 error：原版 decrypt 抛异常会被 OidcLogoutService 外层 catch 吞掉，
// 整个 logout 返回 (null, null)——调用方据此短路（且不删会话行，见 oidcLogout）。
func (s *Services) oidcIDTokenHintByJTI(jti string) (string, error) {
	row, err := s.oidcSessionByJTI(jti)
	if err != nil {
		return "", err
	}
	if row == nil || row.IdpIDToken == nil || *row.IdpIDToken == "" {
		return "", nil
	}
	plain, err := sysconf.NewOidcFieldCipher(s.Conf).Decrypt(*row.IdpIDToken)
	if err != nil {
		return "", fmt.Errorf("解密 OIDC 会话 idp_id_token 失败: %w", err)
	}
	return plain, nil
}

// oidcBuildIDPLogoutURL 组 IdP 登出跳转 URL（对齐原版 OidcLogoutService
// #buildIdpLogoutUrl 的四个前置，任一不满足即返回空串＝原版 return null）：
//
//	① provider 已配置（enableOidc + issuerUri 非空）；
//	② idTokenHint 非空（会话行的 idp_id_token）；
//	③ discovery 文档里有 end_session_endpoint（原版 providerRegistry
//	   #getEndSessionEndpoint → getDiscoveryMetadata，拉取失败 ⇒ null）；
//	④ frontendOrigin 可解析（原版 resolveFrontendOrigin(request, null, provider)）。
//
// 拼装走 adapter（原版 adapterRegistry.get(provider)）：Generic 拼全参数、
// AzureAd 只带 id_token_hint。
//
// ⚠️ 与原版的差异（fail-closed 收紧）：落点不在白名单/白名单为空时，原版回退
// 「Host 直拼 / 白名单首项」，Go 侧沿用登录路径的 oidcSelectAllowedOrigin ⇒ 不给
// URL。会话行只可能由登录成功产生，而登录路径本就要求白名单非空且落点在表内，
// 该分支实际不可达（配置事后被改空的场景按收紧处理）。
func (s *Services) oidcBuildIDPLogoutURL(c *app.RequestContext, idTokenHint string) string {
	if idTokenHint == "" {
		return ""
	}
	if !s.oidcProviderConfigured() {
		// 原版：provider == null ⇒ buildIdpLogoutUrl 直接 return null。
		return ""
	}
	discovery, err := s.oidcDiscover()
	if err != nil {
		logx.Warn("OIDC logout: 拉取 end_session_endpoint 失败，仅清理本地会话", "err", err)
		return ""
	}
	if discovery.EndSessionEndpoint == "" {
		// 原版：endPoint 为空 ⇒ warn + return null（本地会话已清、IdP 会话未终止）。
		logx.Warn("OIDC logout: discovery 未公布 end_session_endpoint，仅清理本地会话")
		return ""
	}
	candidate := oidcResolveFrontendOrigin(c, "")
	origin, ok := oidcSelectAllowedOrigin(s.oidcAllowedOrigins(), candidate, oidcRequestHost(c))
	if !ok {
		logx.Warn("OIDC logout: 前端落点不在白名单，不拼 idpLogoutUrl",
			"candidate", candidate, "allowed", s.oidcAllowedOrigins())
		return ""
	}
	adapter := oidcAdapters.getForConfig(s.oidcLoginConfig())
	return adapter.buildEndSessionURL(discovery.EndSessionEndpoint, idTokenHint, origin+"/login", "")
}

// oidcSessionByJTI 按 jti 查 OIDC 会话（对应原版 OidcSessionService#findByJti）。
//
// 返回 (nil, nil) 表示没有该会话。
func (s *Services) oidcSessionByJTI(jti string) (*db.TableOidcSession, error) {
	if jti == "" {
		return nil, nil
	}
	var row db.TableOidcSession
	if err := s.DB.Where("id = ?", jti).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// oidcDeleteSession 删除 OIDC 会话（对应原版 OidcSessionService#deleteByJti）。
//
// kb_u_oidc_session 没有软删除列 ⇒ 原版 MyBatis-Plus deleteById 是物理删除，
// 这里同样走 GORM 的物理删除。
func (s *Services) oidcDeleteSession(jti string) {
	if jti == "" {
		return
	}
	if err := s.DB.Where("id = ?", jti).Delete(&db.TableOidcSession{}).Error; err != nil {
		logx.Warn("删除 OIDC 会话失败", "jti", jti, "err", err)
	}
}
