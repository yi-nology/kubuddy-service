package service

// OIDC 会话行落库 + logout end-session 接线单测（ISSUE-006 收尾）：
//
//	① 登录成功点落库：列值（jti / user_id / 加密 token / 过期时间）与时机
//	   （签发成功之后；MFA 拒绝、cipherKey 缺失时不落行且不阻断登录）；
//	② POST /oidc/logout 全链：会话行 id_token hint + discovery end_session_endpoint
//	   + adapter 拼 idpLogoutUrl（Generic 全参数 / AzureAd 只带 hint）；
//	③ 降级分支：无会话行 / 无 end_session_endpoint / provider 未配置
//	   ⇒ jti 在、idpLogoutUrl 字段省略（Jackson NON_NULL 同形，防回归）；
//	④ silent-refresh 激活影响：有行 ⇒ 对外形态不变（data 键不出现）且会话保留；
//	   provider 未配置 ⇒ 丢行（原版 OidcSilentRefreshService 同语义）。
//
// 测试不依赖外部数据库：sqlite 内存库 + 进程内假 IdP（复用 oidc_gate_test.go 脚手架）。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/auth"
	pkgauth "github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------------------------------------------------------------------------
// 脚手架
// ---------------------------------------------------------------------------

// newOidcSessionTestServices 在 gate 脚手架上补两件事：
// ConfigOidc.cipherKey（会话行加密落库的前置）与 kb_u_oidc_session 建表。
func newOidcSessionTestServices(t *testing.T, cfg *sysconf.ConfigLogin) *Services {
	t.Helper()
	svc := newOidcTestServices(t, cfg)
	if err := svc.DB.AutoMigrate(&db.TableOidcSession{}); err != nil {
		t.Fatalf("建 kb_u_oidc_session 失败: %v", err)
	}
	return svc
}

// oidcLoginViaCallback 走一遍完整 callback 登录，返回签发的 Kuboard JWT。
func oidcLoginViaCallback(t *testing.T, svc *Services, idp *oidcFakeIdP, nonce, state string) string {
	t.Helper()
	resetOidcStateStore(t)
	oidcStoreState(state, nonce, oidcTestOrigin, "verifier-"+state)
	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-" + state, State: state,
	})
	loc := c.Response.Header.Get("Location")
	_, escaped, ok := strings.Cut(loc, "#token=")
	if !ok {
		t.Fatalf("callback 未落 token: loc=%q status=%d body=%s",
			loc, c.Response.StatusCode(), c.Response.Body())
	}
	raw, err := url.QueryUnescape(escaped)
	if err != nil {
		t.Fatalf("解 token 失败: %v", err)
	}
	return raw
}

// oidcJTIOf 解析 JWT 的 jti —— 它就是会话行主键（issueToken 同值进 jti 与落库 id）。
func oidcJTIOf(t *testing.T, svc *Services, rawToken string) string {
	t.Helper()
	keys, err := svc.Keys.Keys()
	if err != nil {
		t.Fatalf("取 JWT 密钥失败: %v", err)
	}
	claims, err := keys.Parse(rawToken)
	if err != nil {
		t.Fatalf("解析 JWT 失败: %v", err)
	}
	return claims.ID
}

// oidcCallLogout 以给定 jti 调用 logout 处理器，返回响应上下文。
// Origin 头模拟浏览器同源 POST（oidcResolveFrontendOrigin 的首选候选来源）。
func oidcCallLogout(svc *Services, tokenID string) *app.RequestContext {
	ctx := pkgauth.WithUser(context.Background(), &pkgauth.User{Source: pkgauth.SourceOIDC, TokenID: tokenID})
	c := newOidcTestContext(oidcTestHost, "")
	c.Request.Header.Set("Origin", oidcTestOrigin)
	svc.oidcLogout(ctx, c, nil)
	return c
}

// oidcInsertSessionRow 直插一行会话（hint 与落库路径同规：OidcFieldCipher 加密）。
func oidcInsertSessionRow(t *testing.T, svc *Services, jti, idTokenHint string) {
	t.Helper()
	var enc *string
	if idTokenHint != "" {
		e, err := sysconf.NewOidcFieldCipher(svc.Conf).Encrypt(idTokenHint)
		if err != nil {
			t.Fatalf("加密 hint 失败: %v", err)
		}
		enc = &e
	}
	row := db.TableOidcSession{ID: jti, UserID: "user-1", IdpIDToken: enc}
	// 与登录落库一致：从 id_token 的 sub/sid claim 填充 idp_sub / idp_sid。
	if parts := strings.Split(idTokenHint, "."); len(parts) == 3 {
		if payload, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var claims map[string]any
			if json.Unmarshal(payload, &claims) == nil {
				if sub, ok := claims["sub"].(string); ok && sub != "" {
					row.IdpSub = &sub
				}
				if sid, ok := claims["sid"].(string); ok && sid != "" {
					row.IdpSid = &sid
				}
			}
		}
	}
	if err := svc.DB.Create(&row).Error; err != nil {
		t.Fatalf("直插会话行失败: %v", err)
	}
}

// oidcCountSessionRows 统计会话行数（jti 为空则统计全表）。
func oidcCountSessionRows(t *testing.T, svc *Services, jti string) int64 {
	t.Helper()
	var n int64
	q := svc.DB.Model(&db.TableOidcSession{})
	if jti != "" {
		q = q.Where("id = ?", jti)
	}
	if err := q.Count(&n).Error; err != nil {
		t.Fatalf("统计会话行失败: %v", err)
	}
	return n
}

// ---------------------------------------------------------------------------
// ① 登录成功点落库
// ---------------------------------------------------------------------------

// TestOidcLoginPersistsSessionRow 钉住会话行的列值与时机（对齐原版
// OidcSessionService#toEntity + OidcLoginController#persistSession）：
// id=jti、user_id 归属 oidc 用户、三个 token 字段加密落盘、过期列按 token 响应换算。
func TestOidcLoginPersistsSessionRow(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-sess-1"
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-sess-1", "st-sess-1")
	jti := oidcJTIOf(t, svc, raw)

	var row db.TableOidcSession
	if err := svc.DB.Where("id = ?", jti).First(&row).Error; err != nil {
		t.Fatalf("会话行未落库: %v", err)
	}
	// user 三元组：行归属 ensureUser 产出的 oidc 用户。
	var user db.TableUser
	if err := svc.DB.Where("source = ?", "oidc").First(&user).Error; err != nil {
		t.Fatalf("查 oidc 用户失败: %v", err)
	}
	if row.UserID != user.ID {
		t.Errorf("user_id = %q，期望 %q", row.UserID, user.ID)
	}

	// idp_id_token：落的是密文（原版 OidcFieldCipher 无 ENC: 前缀），解密后与
	// 假 IdP 签出的 id_token 原文逐字相等——这是 logout id_token_hint 的来源。
	wantIDToken, _ := idp.lastIDToken.Load().(string)
	if wantIDToken == "" {
		t.Fatal("假 IdP 未记录 id_token")
	}
	if row.IdpIDToken == nil {
		t.Fatal("idp_id_token 为 NULL")
	}
	if *row.IdpIDToken == wantIDToken {
		t.Fatal("idp_id_token 以明文落库（原版走 OidcFieldCipher 加密）")
	}
	dec := sysconf.NewOidcFieldCipher(svc.Conf)
	gotIDToken, err := dec.Decrypt(*row.IdpIDToken)
	if err != nil {
		t.Fatalf("解密 idp_id_token 失败: %v", err)
	}
	if gotIDToken != wantIDToken {
		t.Errorf("解密后的 id_token = %q，期望 %q", gotIDToken, wantIDToken)
	}

	// idp_access_token 同规：解密 == 假 IdP 的固定值。
	if row.IdpAccessToken == nil {
		t.Fatal("idp_access_token 为 NULL")
	}
	gotAccess, err := dec.Decrypt(*row.IdpAccessToken)
	if err != nil {
		t.Fatalf("解密 idp_access_token 失败: %v", err)
	}
	if gotAccess != "test-access-token" {
		t.Errorf("解密后的 access_token = %q，期望 test-access-token", gotAccess)
	}

	// 假 IdP 不发 refresh_token ⇒ 该列 NULL（原版 Java null ⇒ 列 NULL 同形）。
	if row.IdpRefreshToken != nil {
		t.Errorf("idp_refresh_token = %q，期望 NULL（IdP 未返回 refresh_token）", *row.IdpRefreshToken)
	}
	// 过期列：expires_in=3600 ⇒ now+1h（原版直接取 token 响应的 expires_in）。
	if row.IdpIDTokenExpiresAt == nil {
		t.Fatal("idp_id_token_expires_at 为 NULL，期望 now+1h")
	}
	if d := time.Until(*row.IdpIDTokenExpiresAt); d < 55*time.Minute || d > 61*time.Minute {
		t.Errorf("idp_id_token_expires_at 偏离 now+1h: 剩余 %v", d)
	}
	// refresh_expires_in 未返回 ⇒ NULL。
	if row.IdpRefreshExpiresAt != nil {
		t.Errorf("idp_refresh_expires_at = %v，期望 NULL（IdP 未返回 refresh_expires_in）", *row.IdpRefreshExpiresAt)
	}
	if row.LastRefreshAt == nil {
		t.Error("last_refresh_at 为 NULL，原版 toEntity 显式置位")
	}
	if row.RefreshLockUntil != nil {
		t.Error("refresh_lock_until 只有 silent-refresh CAS 才写，落库时应为 NULL")
	}
	if row.CreatedAt.IsZero() {
		t.Error("created_at 未置位")
	}
	if n := oidcCountSessionRows(t, svc, ""); n != 1 {
		t.Errorf("会话行数 = %d，期望恰好 1", n)
	}
}

// TestOidcLoginNoSessionRowWhenMFARejected：MFA 拒绝发生在签发之前 ⇒ 不落会话行
// （原版 persistSession 排在 createJwtForUser 之后，拒绝路径永远走不到）。
func TestOidcLoginNoSessionRowWhenMFARejected(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-sess-2"
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.OidcRequireMfa = true // 假 IdP 不发 amr ⇒ 门禁拒绝
	svc := newOidcSessionTestServices(t, cfg)

	resetOidcStateStore(t)
	oidcStoreState("st-mfa-norow", "nonce-sess-2", oidcTestOrigin, "verifier-mfa")
	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-mfa", State: "st-mfa-norow",
	})
	if loc := c.Response.Header.Get("Location"); !strings.Contains(loc, "oidcError=oidc_mfa_required") {
		t.Fatalf("Location = %q，期望 oidc_mfa_required", loc)
	}
	if n := oidcCountSessionRows(t, svc, ""); n != 0 {
		t.Fatalf("MFA 拒绝时不得落会话行，实际 %d 行", n)
	}
}

// TestOidcLoginNoSessionRowWhenCipherKeyMissing：cipherKey 缺失 ⇒ 加密失败 ⇒
// 跳过会话行，但登录本身必须成功（原版 persistSession 的 try/catch 同语义）。
func TestOidcLoginNoSessionRowWhenCipherKeyMissing(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-sess-3"
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	svc := newOidcTestServices(t, cfg)
	// 显式去掉 cipherKey 与 client_secret：登录继续（无 secret 的公共客户端形态），会话行跳过。
	if err := svc.Conf.Set("ConfigOidc", "kuboard", "kuboard", &sysconf.ConfigOidc{CipherKey: ""}); err != nil {
		t.Fatalf("清空 ConfigOidc 失败: %v", err)
	}
	loaded := svc.Conf.LoadConfigLogin()
	loaded.OidcClientSecret = ""
	if err := svc.Conf.Set("ConfigLogin", "kuboard", "kuboard", loaded); err != nil {
		t.Fatalf("清空 client_secret 失败: %v", err)
	}
	if err := svc.DB.AutoMigrate(&db.TableOidcSession{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-sess-3", "st-nokey")
	if raw == "" {
		t.Fatal("cipherKey 缺失时登录必须成功（会话行可缺、登录不可断）")
	}
	if n := oidcCountSessionRows(t, svc, ""); n != 0 {
		t.Fatalf("cipherKey 缺失时应跳过会话行，实际 %d 行", n)
	}
}

// ---------------------------------------------------------------------------
// ② logout 全链 + ③ 降级分支
// ---------------------------------------------------------------------------

// TestOidcLogoutReturnsIDPLogoutURL 全链：登录落库 → logout 取 hint →
// discovery 的 end_session_endpoint → Generic adapter 拼 URL，并删会话行。
func TestOidcLogoutReturnsIDPLogoutURL(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-logout"
	idp.endSessionEndpoint = "https://idp.example.com/logout"
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-logout", "st-logout")
	jti := oidcJTIOf(t, svc, raw)

	c := oidcCallLogout(svc, jti)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", c.Response.StatusCode())
	}
	body := string(c.Response.Body())
	wantIDToken, _ := idp.lastIDToken.Load().(string)
	wantURL := idp.endSessionEndpoint +
		"?id_token_hint=" + url.QueryEscape(wantIDToken) +
		"&post_logout_redirect_uri=" + url.QueryEscape(oidcTestOrigin+"/login")
	if !strings.Contains(body, "\"jti\":\""+jti+"\"") {
		t.Errorf("响应缺 jti: %s", body)
	}
	if !strings.Contains(body, wantURL) {
		t.Errorf("响应缺 idpLogoutUrl %q: %s", wantURL, body)
	}
	if n := oidcCountSessionRows(t, svc, jti); n != 0 {
		t.Errorf("logout 后会话行必须删除，实际 %d 行", n)
	}
}

// TestOidcLogoutWithoutSessionRowKeepsExistingShape：会话行不存在（hint 无来源）
// ⇒ jti 在、idpLogoutUrl 字段省略——W1 已确认的既有形态，钉死防回归。
func TestOidcLogoutWithoutSessionRowKeepsExistingShape(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.endSessionEndpoint = "https://idp.example.com/logout" // endpoint 就绪也救不了缺 hint
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	c := oidcCallLogout(svc, "jti-no-row")
	body := string(c.Response.Body())
	if !strings.Contains(body, "\"jti\":\"jti-no-row\"") {
		t.Errorf("响应缺 jti: %s", body)
	}
	if strings.Contains(body, "idpLogoutUrl") {
		t.Errorf("无会话行时不得出现 idpLogoutUrl: %s", body)
	}
}

// TestOidcLogoutWithoutEndSessionEndpoint：IdP 未公布 end_session_endpoint
// ⇒ 本地会话照删、idpLogoutUrl 省略（原版 warn + null 同形）。
func TestOidcLogoutWithoutEndSessionEndpoint(t *testing.T) {
	idp := newOidcFakeIdP(t) // discovery 不带 end_session_endpoint
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	oidcInsertSessionRow(t, svc, "jti-noep", "hint-token-1")

	c := oidcCallLogout(svc, "jti-noep")
	body := string(c.Response.Body())
	if !strings.Contains(body, "\"jti\":\"jti-noep\"") {
		t.Errorf("响应缺 jti: %s", body)
	}
	if strings.Contains(body, "idpLogoutUrl") {
		t.Errorf("无 end_session_endpoint 时不得出现 idpLogoutUrl: %s", body)
	}
	if n := oidcCountSessionRows(t, svc, "jti-noep"); n != 0 {
		t.Errorf("本地会话行仍须删除，实际 %d 行", n)
	}
}

// TestOidcLogoutAzureAdOnlyIDTokenHint：AzureAd flavor 覆写 buildEndSessionURL
// ⇒ 只带 id_token_hint，不带 post_logout_redirect_uri。
func TestOidcLogoutAzureAdOnlyIDTokenHint(t *testing.T) {
	issuer := "https://login.microsoftonline.com/test-tenant/v2.0"
	// discovery 预置进缓存：本用例不跑登录，避免对 Azure 真实外呼。
	oidcDiscoveryMu.Lock()
	oidcDiscoveryCache[issuer] = oidcDiscovery{
		Issuer:                issuer,
		AuthorizationEndpoint: issuer + "/authorize",
		TokenEndpoint:         issuer + "/token",
		JwksURI:               issuer + "/jwks",
		EndSessionEndpoint:    "https://login.microsoftonline.com/test-tenant/oauth2/v2.0/logout",
	}
	oidcDiscoveryAt[issuer] = time.Now()
	oidcDiscoveryMu.Unlock()
	t.Cleanup(func() {
		oidcDiscoveryMu.Lock()
		delete(oidcDiscoveryCache, issuer)
		delete(oidcDiscoveryAt, issuer)
		oidcDiscoveryMu.Unlock()
	})

	svc := newOidcSessionTestServices(t, oidcTestConfig(issuer, []string{oidcTestOrigin}))
	oidcInsertSessionRow(t, svc, "jti-azure", "azure-id-token-hint")

	c := oidcCallLogout(svc, "jti-azure")
	body := string(c.Response.Body())
	wantURL := "https://login.microsoftonline.com/test-tenant/oauth2/v2.0/logout?id_token_hint=" +
		url.QueryEscape("azure-id-token-hint")
	if !strings.Contains(body, wantURL) {
		t.Errorf("响应缺 AzureAd 登出 URL %q: %s", wantURL, body)
	}
	if strings.Contains(body, "post_logout_redirect_uri") {
		t.Errorf("AzureAd 覆写只带 id_token_hint，不得出现 post_logout_redirect_uri: %s", body)
	}
}

// TestOidcLogoutUnconfiguredProviderSkipsIDPURL：provider 未配置 ⇒ 不拼 URL，
// 但本地会话行照删（原版 deleteByJti 排在 provider 判定之前）。
func TestOidcLogoutUnconfiguredProviderSkipsIDPURL(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.endSessionEndpoint = "https://idp.example.com/logout"
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.EnableOidc = false
	svc := newOidcSessionTestServices(t, cfg)
	oidcInsertSessionRow(t, svc, "jti-off", "hint-token-2")

	c := oidcCallLogout(svc, "jti-off")
	body := string(c.Response.Body())
	if !strings.Contains(body, "\"jti\":\"jti-off\"") {
		t.Errorf("响应缺 jti: %s", body)
	}
	if strings.Contains(body, "idpLogoutUrl") {
		t.Errorf("provider 未配置时不得出现 idpLogoutUrl: %s", body)
	}
	if n := oidcCountSessionRows(t, svc, "jti-off"); n != 0 {
		t.Errorf("本地会话行仍须删除，实际 %d 行", n)
	}
}

// ---------------------------------------------------------------------------
// ④ silent-refresh 激活影响
// ---------------------------------------------------------------------------

// TestOidcSilentRefreshWithSessionRowKeepsNullDataShape：落库激活了
// oidcSessionByJTI 查行分支，但对外形态不变——「无法续期 ⇒ data=null ⇒
// data 键不出现」（原版契约），且复刻版不做 IdP 交互 ⇒ 会话行保留不轮换。
func TestOidcSilentRefreshWithSessionRowKeepsNullDataShape(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-sr"
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-sr", "st-sr")
	jti := oidcJTIOf(t, svc, raw)

	ctx := pkgauth.WithUser(context.Background(), &pkgauth.User{Source: pkgauth.SourceOIDC, TokenID: jti})
	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcSilentRefresh(ctx, c, nil)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", c.Response.StatusCode())
	}
	body := string(c.Response.Body())
	if strings.Contains(body, "\"data\"") {
		t.Errorf("silent-refresh 不得出现 data 键（原版 data=null 形态）: %s", body)
	}
	if n := oidcCountSessionRows(t, svc, jti); n != 1 {
		t.Errorf("会话行应保留（不轮换不删），实际 %d 行", n)
	}
}

// TestOidcSilentRefreshUnconfiguredDiscardsSession：provider 被关掉后
// silent-refresh 走「丢弃会话」分支（原版 provider == null ⇒ deleteByJti + null）。
func TestOidcSilentRefreshUnconfiguredDiscardsSession(t *testing.T) {
	cfg := oidcTestConfig("https://idp.example.com", []string{oidcTestOrigin})
	cfg.EnableOidc = false
	svc := newOidcSessionTestServices(t, cfg)
	oidcInsertSessionRow(t, svc, "jti-discard", "hint-token-3")

	ctx := pkgauth.WithUser(context.Background(), &pkgauth.User{Source: pkgauth.SourceOIDC, TokenID: "jti-discard"})
	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcSilentRefresh(ctx, c, nil)
	body := string(c.Response.Body())
	if strings.Contains(body, "\"data\"") {
		t.Errorf("silent-refresh 不得出现 data 键: %s", body)
	}
	if n := oidcCountSessionRows(t, svc, "jti-discard"); n != 0 {
		t.Errorf("provider 未配置时会话行应被丢弃，实际 %d 行", n)
	}
}
