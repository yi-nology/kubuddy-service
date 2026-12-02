package service

// OIDC 背通道登出端点单测（上游 v4.3.7.1 新增）。
//
// 覆盖上游 cn.kuboard.auth.oidc.OidcBackchannelLogoutService + OidcLogoutTokenVerifier
// 的逐条错误分支（文案逐字对齐上游）：
//
//	· 开关未开 ⇒ 404 "OIDC backchannel logout is not enabled"
//	· 没配 provider ⇒ 503 "OIDC is not configured"
//	· logout_token 缺 ⇒ 400 "logout_token is required"
//	· issuer / audience / azp / iat / jti / events / nonce / exp / sub 各条
//	· 成功 ⇒ 200 {"revokedSessions": n}，会话行被删、JWT 进黑名单
//	· query 参数名是 **logout_token**（下划线）
//
// 测试不依赖真实 IdP：复用仓内既有的假 IdP（oidcFakeIdP：discovery/jwks/token 三端点）。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/golang-jwt/jwt/v5"

	"github.com/yi-nology/kubuddy-service/model/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// oidcBackchannelServices 起一套带 OIDC 会话表的服务集合。
func oidcBackchannelServices(t *testing.T, idp *oidcFakeIdP, enabled bool) *Services {
	t.Helper()
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.OidcBackchannelLogoutEnabled = enabled
	svc := newOidcSessionTestServices(t, cfg)
	// 审计表按 DBDriver 选 DDL 分支；仓内 sqlite 只能跑 PG 分支。
	svc.Cfg = &config.Config{DBDriver: "postgres"}
	if err := svc.DB.AutoMigrate(&db.TableJwtBlacklist{}); err != nil {
		t.Fatalf("建 kb_jwt_blacklist 失败: %v", err)
	}
	return svc
}

// oidcBackchannelSign 用假 IdP 的密钥签一枚 logout_token。
func oidcBackchannelSign(t *testing.T, idp *oidcFakeIdP, claims map[string]any) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(claims))
	tok.Header["kid"] = idp.kid
	signed, err := tok.SignedString(idp.key)
	if err != nil {
		t.Fatalf("签发 logout_token 失败: %v", err)
	}
	return signed
}

// oidcBackchannelBaseClaims 一份合法的 logout_token claim。
func oidcBackchannelBaseClaims(idp *oidcFakeIdP) map[string]any {
	now := time.Now()
	return map[string]any{
		"iss": idp.server.URL,
		"aud": oidcTestClientID,
		"sub": "oidc-sub-1",
		"jti": "jti-logout-1",
		"iat": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
		"events": map[string]any{
			"http://schemas.openid.net/event/backchannel-logout": map[string]any{},
		},
	}
}

// oidcBackchannelCall 调一次背通道登出（token 放在 logout_token 查询参数里）。
func oidcBackchannelCall(s *Services, token string) *app.RequestContext {
	c := app.NewContext(0)
	uri := "/api/anonymous.kuboard.cn/v4/oidc/backchannel-logout"
	if token != "" {
		uri += "?logout_token=" + url.QueryEscape(token)
	}
	c.Request.SetRequestURI(uri)
	s.oidcBackchannelLogout(context.Background(), c,
		&auth.OidcBackchannelLogoutControllerBackchannelLogoutReq{})
	return c
}

// oidcBackchannelMessage 取响应信封里的 message。
func oidcBackchannelMessage(t *testing.T, c *app.RequestContext) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(c.Response.Body(), &m); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, string(c.Response.Body()))
	}
	msg, _ := m["message"].(string)
	return msg
}

// TestBackchannelDisabled 开关未开 ⇒ 404 + 原版文案。
func TestBackchannelDisabled(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, false)

	c := oidcBackchannelCall(svc, "whatever")
	if c.Response.StatusCode() != http.StatusNotFound {
		t.Fatalf("状态码 = %d, want 404 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	if got := oidcBackchannelMessage(t, c); got != "OIDC backchannel logout is not enabled" {
		t.Errorf("message = %q, want OIDC backchannel logout is not enabled", got)
	}
}

// TestBackchannelNoProvider 开了开关但没配 provider ⇒ 503。
func TestBackchannelNoProvider(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, true)
	// 关掉 OIDC ⇒ currentProvider() 为空 ⇒ 503。
	cfg := svc.Conf.LoadConfigLogin()
	cfg.EnableOidc = false
	if err := svc.Conf.Set("ConfigLogin", "kuboard", "kuboard", cfg); err != nil {
		t.Fatalf("写 ConfigLogin 失败: %v", err)
	}

	c := oidcBackchannelCall(svc, "whatever")
	if c.Response.StatusCode() != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, want 503 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	if got := oidcBackchannelMessage(t, c); got != "OIDC is not configured" {
		t.Errorf("message = %q, want OIDC is not configured", got)
	}
}

// TestBackchannelTokenValidationErrors 逐条校验分支（文案逐字对齐上游）。
func TestBackchannelTokenValidationErrors(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, true)
	now := time.Now()

	cases := []struct {
		name    string
		mutate  func(m map[string]any)
		wantMsg string
	}{
		{"issuer 不匹配", func(m map[string]any) { m["iss"] = "https://other.example.com" }, "logout_token issuer mismatch"},
		{"audience 不匹配", func(m map[string]any) { m["aud"] = "other-client" }, "logout_token audience mismatch"},
		{"多 audience 时 azp 不匹配", func(m map[string]any) {
			m["aud"] = []string{oidcTestClientID, "other-client"}
			m["azp"] = "other-client"
		}, "logout_token audience mismatch"},
		{"iat 缺失", func(m map[string]any) { delete(m, "iat") }, "logout_token issued-at is missing"},
		{"iat 太老", func(m map[string]any) { m["iat"] = now.Add(-time.Hour).Unix() }, "logout_token is expired"},
		{"iat 超前", func(m map[string]any) { m["iat"] = now.Add(time.Hour).Unix() }, "logout_token issued-at is invalid"},
		{"jti 缺失", func(m map[string]any) { delete(m, "jti") }, "logout_token jti is missing"},
		{"events 缺失", func(m map[string]any) { delete(m, "events") }, "logout_token events claim is missing"},
		{"events 不是对象", func(m map[string]any) { m["events"] = "not-an-object" }, "logout_token events claim is invalid"},
		{"events 里没有背通道事件", func(m map[string]any) { m["events"] = map[string]any{"other": map[string]any{}} }, "logout_token events claim is missing"},
		{"带 nonce", func(m map[string]any) { m["nonce"] = "n-1" }, "logout_token must not contain a nonce claim"},
		{"exp 已过期", func(m map[string]any) { m["exp"] = now.Add(-time.Hour).Unix() }, "logout_token is expired"},
		{"sub 缺失", func(m map[string]any) { delete(m, "sub") }, "logout_token subject is missing"},
	}

	for _, tc := range cases {
		claims := oidcBackchannelBaseClaims(idp)
		tc.mutate(claims)
		token := oidcBackchannelSign(t, idp, claims)
		c := oidcBackchannelCall(svc, token)
		if c.Response.StatusCode() != http.StatusBadRequest {
			t.Errorf("%s: 状态码 = %d, want 400 (body=%s)", tc.name, c.Response.StatusCode(), string(c.Response.Body()))
			continue
		}
		if got := oidcBackchannelMessage(t, c); got != tc.wantMsg {
			t.Errorf("%s: message = %q, want %q", tc.name, got, tc.wantMsg)
		}
	}
}

// TestBackchannelTokenRequired 缺 logout_token ⇒ 400。
func TestBackchannelTokenRequired(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, true)

	c := oidcBackchannelCall(svc, "")
	if c.Response.StatusCode() != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	if got := oidcBackchannelMessage(t, c); got != "logout_token is required" {
		t.Errorf("message = %q, want logout_token is required", got)
	}
}

// TestBackchannelRevokesSession 校验通过 ⇒ 撤销会话（删会话行 + 拉黑 JWT）。
func TestBackchannelRevokesSession(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, true)
	// 造一条 sub=oidc-sub-1 的会话行（idp_id_token 里带 sub）。
	oidcInsertSessionRow(t, svc, "jti-session-1", idp.signIDToken(t))

	token := oidcBackchannelSign(t, idp, oidcBackchannelBaseClaims(idp))
	c := oidcBackchannelCall(svc, token)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	var env map[string]any
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应体失败: %v", err)
	}
	data, _ := env["data"].(map[string]any)
	if data["revokedSessions"] != float64(1) {
		t.Fatalf("revokedSessions = %v, want 1", data["revokedSessions"])
	}

	// 会话行被删。
	var left int64
	if err := svc.DB.Model(&db.TableOidcSession{}).Where("id = ?", "jti-session-1").Count(&left).Error; err != nil {
		t.Fatalf("查会话行失败: %v", err)
	}
	if left != 0 {
		t.Errorf("会话行仍存在（%d 行），want 0", left)
	}

	// JWT 进黑名单（上游 JwtBlacklistService.revoke）。
	var bl db.TableJwtBlacklist
	if err := svc.DB.Where("jti = ?", "jti-session-1").First(&bl).Error; err != nil {
		t.Fatalf("未写 JWT 黑名单: %v", err)
	}
	if bl.UserID != "user-1" {
		t.Errorf("黑名单 user_id = %q, want user-1", bl.UserID)
	}
	// TTL = 会话时长（30min）+ 300s。
	if d := time.Until(bl.ExpiresAt); d > 36*time.Minute || d < 34*time.Minute {
		t.Errorf("黑名单过期时间 = %s（距今 %s），want ≈ 35min", bl.ExpiresAt, d)
	}
}

// TestBackchannelNoMatchingSession 没有匹配会话 ⇒ 200 + revokedSessions=0。
func TestBackchannelNoMatchingSession(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, true)

	token := oidcBackchannelSign(t, idp, oidcBackchannelBaseClaims(idp))
	c := oidcBackchannelCall(svc, token)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	var env map[string]any
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应体失败: %v", err)
	}
	data, _ := env["data"].(map[string]any)
	if data["revokedSessions"] != float64(0) {
		t.Errorf("revokedSessions = %v, want 0", data["revokedSessions"])
	}
}
