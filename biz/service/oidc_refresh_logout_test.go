package service

// OIDC 续期 / 登出撤销 / 发现校验 / 主体绑定 单测。
//
// 覆盖：
//
//	① silent-refresh 真换票（Zeus 风格：刷新响应无 id_token ⇒ 校验 access_token），
//	   会话行轮换（旧 jti 删除、新 jti 落库、refresh_token 更新、sub 保留）；
//	② silent-refresh 被 IdP 拒绝（4xx）⇒ 丢弃会话、data 不出现；
//	③ logout 向 IdP revocation_endpoint 撤销 refresh_token（best-effort）；
//	④ discovery 返回的 issuer 与配置不一致 ⇒ 拒绝；
//	⑤ 已有绑定其它 sub 的 OIDC 账号不得被不同 sub 复用。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	pkgauth "github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// TestOidcSilentRefreshZeusStyleRotatesSession：登录 → silent-refresh。
// 假 IdP 的 refresh 响应不含 id_token（Zeus 标准 §4.3），只有 at+jwt 访问令牌与轮换后的 refresh_token。
func TestOidcSilentRefreshZeusStyleRotatesSession(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-refresh-1"
	idp.refreshToken = "rt-initial"
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-refresh-1", "st-refresh-1")
	oldJti := oidcJTIOf(t, svc, raw)
	var before db.TableOidcSession
	if err := svc.DB.Where("id = ?", oldJti).First(&before).Error; err != nil {
		t.Fatalf("登录未落会话行: %v", err)
	}
	if before.IdpRefreshToken == nil {
		t.Fatal("登录会话行缺 idp_refresh_token")
	}

	ctx := pkgauth.WithUser(context.Background(), &pkgauth.User{Source: pkgauth.SourceOIDC, TokenID: oldJti})
	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcSilentRefresh(ctx, c, nil)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", c.Response.StatusCode())
	}
	body := string(c.Response.Body())
	if !strings.Contains(body, "accessToken") {
		t.Fatalf("续期成功应返回新 accessToken: %s", body)
	}
	if idp.refreshCalls.Load() != 1 {
		t.Fatalf("IdP refresh grant 调用次数 = %d，期望 1", idp.refreshCalls.Load())
	}
	if n := oidcCountSessionRows(t, svc, oldJti); n != 0 {
		t.Fatalf("旧会话行应被轮换删除，实际 %d 行", n)
	}
	if n := oidcCountSessionRows(t, svc, ""); n != 1 {
		t.Fatalf("轮换后应只有 1 个会话行，实际 %d 行", n)
	}
	var after db.TableOidcSession
	if err := svc.DB.First(&after).Error; err != nil {
		t.Fatalf("查轮换后的会话行失败: %v", err)
	}
	if after.ID == oldJti {
		t.Fatal("会话行 jti 未轮换")
	}
	if after.UserID != before.UserID {
		t.Errorf("轮换后 user_id = %q，期望 %q", after.UserID, before.UserID)
	}
	if after.IdpSub == nil || *after.IdpSub != "oidc-sub-1" {
		t.Errorf("轮换后 idp_sub = %v，期望 oidc-sub-1", after.IdpSub)
	}
	if after.IdpRefreshToken == nil {
		t.Fatal("轮换后会话行缺 idp_refresh_token")
	}
	plain, err := sysconf.NewOidcFieldCipher(svc.Conf).Decrypt(*after.IdpRefreshToken)
	if err != nil {
		t.Fatalf("解密新 refresh_token 失败: %v", err)
	}
	if plain != "rt-rotated" {
		t.Errorf("新 refresh_token = %q，期望 rt-rotated", plain)
	}
	if !strings.Contains(body, `"tokenId":"`+after.ID+`"`) {
		t.Errorf("响应 tokenId 应等于新会话主键 %q: %s", after.ID, body)
	}
}

// TestOidcSilentRefreshIdPRejectedDropsSession：IdP 4xx 拒绝 ⇒ 丢会话且 data 不出现。
func TestOidcSilentRefreshIdPRejectedDropsSession(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-refresh-2"
	idp.refreshToken = "rt-initial"
	idp.refreshRejectStatus = http.StatusBadRequest
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-refresh-2", "st-refresh-2")
	jti := oidcJTIOf(t, svc, raw)

	ctx := pkgauth.WithUser(context.Background(), &pkgauth.User{Source: pkgauth.SourceOIDC, TokenID: jti})
	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcSilentRefresh(ctx, c, nil)
	body := string(c.Response.Body())
	if strings.Contains(body, `"data"`) {
		t.Errorf("被拒绝时不得出现 data 键: %s", body)
	}
	if n := oidcCountSessionRows(t, svc, jti); n != 0 {
		t.Errorf("IdP 拒绝 refresh_token 后会话行应被丢弃，实际 %d 行", n)
	}
}

// TestOidcLogoutRevokesRefreshToken：logout 时向 discovery 的 revocation_endpoint 撤销 refresh_token。
func TestOidcLogoutRevokesRefreshToken(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-logout-revoke"
	idp.refreshToken = "rt-logout-1"
	idp.endSessionEndpoint = "https://idp.example.com/logout"
	idp.revocationEndpoint = idp.server.URL + "/revoke"
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	raw := oidcLoginViaCallback(t, svc, idp, "nonce-logout-revoke", "st-logout-revoke")
	jti := oidcJTIOf(t, svc, raw)

	c := oidcCallLogout(svc, jti)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", c.Response.StatusCode())
	}
	body := string(c.Response.Body())
	if !strings.Contains(body, "idpLogoutUrl") {
		t.Errorf("响应缺 idpLogoutUrl: %s", body)
	}
	tok, _ := idp.revokeToken.Load().(string)
	if tok != "rt-logout-1" {
		t.Errorf("revoke 收到的 token = %q，期望 rt-logout-1", tok)
	}
	hint, _ := idp.revokeHint.Load().(string)
	if hint != "refresh_token" {
		t.Errorf("revoke token_type_hint = %q，期望 refresh_token", hint)
	}
	if n := oidcCountSessionRows(t, svc, jti); n != 0 {
		t.Errorf("logout 后会话行仍存在")
	}
}

// TestOidcDiscoverRejectsIssuerMismatch：discovery 返回的 issuer 与配置不一致 ⇒ 拒绝（Zeus 标准 §2）。
func TestOidcDiscoverRejectsIssuerMismatch(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.issuerOverride = "https://evil.example.com"
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))

	if _, err := svc.oidcDiscover(); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("issuer 不一致应被拒绝，实际 err=%v", err)
	}
}

// TestOidcEnsureUserRejectsForeignBoundSubject：账号已绑定其它 sub 时，不同 sub 的身份不得复用该账号。
func TestOidcEnsureUserRejectsForeignBoundSubject(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := newOidcSessionTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	username := "alice"
	row := db.TableUser{ID: "u-alice", Username: &username, Source: "oidc", Status: UserStatusEnabled, CreateTime: time.Now(), UpdateTime: time.Now()}
	if err := svc.DB.Create(&row).Error; err != nil {
		t.Fatalf("造用户失败: %v", err)
	}
	sub := "sub-old"
	sess := db.TableOidcSession{ID: "jti-old", UserID: "u-alice", IdpSub: &sub}
	if err := svc.DB.Create(&sess).Error; err != nil {
		t.Fatalf("造会话失败: %v", err)
	}

	if _, err := svc.oidcEnsureUser(&oidcClaims{Subject: "sub-new", Username: "alice"}); err == nil {
		t.Fatal("不同 sub 复用已绑定的 OIDC 账号应被拒绝")
	}
	if _, err := svc.oidcEnsureUser(&oidcClaims{Subject: "sub-old", Username: "alice"}); err != nil {
		t.Fatalf("同一 sub 正常登录不应被拒: %v", err)
	}
}

// TestOidcVerifyIDTokenAzpForMultipleAudience：多受众时 azp 必须等于本客户端（OIDC Core §3.1.3.7）。
func TestOidcVerifyIDTokenAzpForMultipleAudience(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.extraClaims["aud"] = []string{oidcTestClientID, "other-client"}
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	discovery, err := svc.oidcDiscover()
	if err != nil {
		t.Fatalf("discovery 失败: %v", err)
	}
	if _, err := svc.oidcVerifyIDToken(idp.signIDToken(t), "", false, discovery); err == nil || !strings.Contains(err.Error(), "azp") {
		t.Fatalf("多受众缺 azp 应被拒，err=%v", err)
	}
	idp.extraClaims["azp"] = "wrong-client"
	if _, err := svc.oidcVerifyIDToken(idp.signIDToken(t), "", false, discovery); err == nil || !strings.Contains(err.Error(), "azp") {
		t.Fatalf("多受众 azp 错误应被拒，err=%v", err)
	}
	idp.extraClaims["azp"] = oidcTestClientID
	if _, err := svc.oidcVerifyIDToken(idp.signIDToken(t), "", false, discovery); err != nil {
		t.Fatalf("多受众 azp 正确不应被拒: %v", err)
	}
}
