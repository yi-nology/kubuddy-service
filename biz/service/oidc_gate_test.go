package service

// OIDC 安全门禁单测（对应两项高危缺陷）：
//
//	① 前端 origin 白名单 fail-open：白名单为空 ⇒ 拒绝；白名单有值 ⇒ 落点必在表内；
//	   origin 参数与 Host 不匹配 ⇒ 不采纳。
//	② MFA 门禁缺失：无 amr + requireMfa ⇒ 不签发 token（oidc_mfa_required）；
//	   amr 含 MFA factor ⇒ mfaVerified=true；auth_time 超龄 ⇒ oidc_mfa_stale。
//
// 测试不依赖外部数据库：sqlite 内存库 + 进程内假 IdP（discovery/token/jwks）。

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/golang-jwt/jwt/v5"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/auth"
	pkgauth "github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

const (
	oidcTestClientID = "kuboard-test-client"
	oidcTestHost     = "kuboard.example.com"
	oidcTestOrigin   = "https://kuboard.example.com"
	oidcEvilOrigin   = "https://evil.com"
)

// ---------------------------------------------------------------------------
// 假 IdP
// ---------------------------------------------------------------------------

// oidcFakeIdP 是一台最小可用的假 IdP：discovery / token / jwks 三个端点，
// id_token 的 claims 可控（extraClaims 用来注入 amr / auth_time）。
type oidcFakeIdP struct {
	server      *httptest.Server
	key         *rsa.PrivateKey
	kid         string
	nonce       string
	extraClaims map[string]any
	// tokenCalls 统计 /token 被调用的次数：用来断言「在 token 交换之前就拒绝」
	//（对齐原版 "OIDC callback rejected before token exchange"）。
	tokenCalls atomic.Int64
	// endSessionEndpoint 非空时 discovery 文档带 end_session_endpoint
	//（logout end-session 接线测试用；缺省为空＝「IdP 未公布该字段」的降级形态）。
	endSessionEndpoint string
	// lastIDToken 记录最近一次 /token 签出的 id_token 原文
	//（会话行 idp_id_token 落库断言：解密后必须与它逐字相等）。
	lastIDToken atomic.Value
	// refreshToken 非空时授权码换票响应带 refresh_token（静默续期测试用）。
	refreshToken string
	// refreshCalls 统计 refresh_token grant 调用次数。
	refreshCalls atomic.Int64
	// refreshRejectStatus 非 0 时 refresh grant 返回该 HTTP 状态码。
	refreshRejectStatus int
	// revocationEndpoint 非空时 discovery 公布 revocation_endpoint。
	revocationEndpoint string
	// revokeToken / revokeHint 记录最近一次 /revoke 收到的参数。
	revokeToken atomic.Value
	revokeHint  atomic.Value
	// issuerOverride 非空时 discovery 文档返回该 issuer（issuer 不一致测试用）。
	issuerOverride string
}

func newOidcFakeIdP(t *testing.T) *oidcFakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("生成 RSA 密钥失败: %v", err)
	}
	idp := &oidcFakeIdP{key: key, kid: "test-kid", extraClaims: map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issuer := idp.server.URL
		if idp.issuerOverride != "" {
			issuer = idp.issuerOverride
		}
		doc := map[string]any{
			"issuer":                 issuer,
			"authorization_endpoint": idp.server.URL + "/auth",
			"token_endpoint":         idp.server.URL + "/token",
			"jwks_uri":               idp.server.URL + "/jwks",
		}
		if idp.endSessionEndpoint != "" {
			doc["end_session_endpoint"] = idp.endSessionEndpoint
		}
		if idp.revocationEndpoint != "" {
			doc["revocation_endpoint"] = idp.revocationEndpoint
		}
		_ = json.NewEncoder(w).Encode(doc)
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA",
			"kid": idp.kid,
			"use": "sig",
			"n":   base64.RawURLEncoding.EncodeToString(idp.key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(idp.key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		idp.tokenCalls.Add(1)
		_ = r.ParseForm()
		if r.Form.Get("grant_type") == "refresh_token" {
			idp.refreshCalls.Add(1)
			if idp.refreshRejectStatus != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(idp.refreshRejectStatus)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			// Zeus 刷新响应不带 id_token（对接标准 §4.3）⇒ 用 at+jwt 访问令牌。
			at := idp.signAccessToken(t, "oidc-sub-1")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  at,
				"refresh_token": "rt-rotated",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
			return
		}
		idToken := idp.signIDToken(t)
		idp.lastIDToken.Store(idToken)
		resp := map[string]any{
			"id_token":     idToken,
			"access_token": "test-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		}
		if idp.refreshToken != "" {
			resp["refresh_token"] = idp.refreshToken
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		idp.revokeToken.Store(r.Form.Get("token"))
		idp.revokeHint.Store(r.Form.Get("token_type_hint"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)
	return idp
}

// signIDToken 签发一枚 RS256 id_token（kid 与 JWKS 对齐）。
func (p *oidcFakeIdP) signIDToken(t *testing.T) string {
	t.Helper()
	now := time.Now()
	claims := map[string]any{
		"iss":                p.server.URL,
		"aud":                oidcTestClientID,
		"sub":                "oidc-sub-1",
		"preferred_username": "oidc-user",
		"iat":                now.Unix(),
		"exp":                now.Add(5 * time.Minute).Unix(),
	}
	if p.nonce != "" {
		claims["nonce"] = p.nonce
	}
	maps.Copy(claims, p.extraClaims)
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(claims))
	tok.Header["kid"] = p.kid
	signed, err := tok.SignedString(p.key)
	if err != nil {
		t.Fatalf("签发 id_token 失败: %v", err)
	}
	return signed
}

// signAccessToken 签发一枚 Zeus 风格的访问令牌（header typ=at+jwt，RS256）。
func (p *oidcFakeIdP) signAccessToken(t *testing.T, sub string) string {
	t.Helper()
	now := time.Now()
	claims := map[string]any{
		"iss":   p.server.URL,
		"aud":   oidcTestClientID,
		"sub":   sub,
		"iat":   now.Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"scope": "openid profile email",
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(claims))
	tok.Header["kid"] = p.kid
	tok.Header["typ"] = "at+jwt"
	signed, err := tok.SignedString(p.key)
	if err != nil {
		t.Fatalf("签发 access_token 失败: %v", err)
	}
	return signed
}

// ---------------------------------------------------------------------------
// 测试脚手架
// ---------------------------------------------------------------------------

// oidcTestConfig 造一份 OIDC 已配置的 ConfigLogin。
func oidcTestConfig(issuer string, allowedOrigins []string) *sysconf.ConfigLogin {
	maxAge := int64(300)
	return &sysconf.ConfigLogin{
		EnableOidc:                true,
		OidcIssuerURI:             issuer,
		OidcClientID:              oidcTestClientID,
		OidcClientSecret:          "test-client-secret",
		OidcScopes:                "openid profile email",
		OidcUsernameClaim:         "preferred_username",
		OidcEmailClaim:            "email",
		OidcFullNameClaim:         "name",
		OidcTrustIdpMfa:           true,
		OidcRequireMfa:            false,
		OidcAcrValuesForMfa:       "mfa",
		OidcAuthTimeMaxAgeSeconds: &maxAge,
		OidcAllowedOrigins:        allowedOrigins,
		SessionTimeoutInMinutes:   30,
		OidcSilentRefreshEnabled:  true,
	}
}

// newOidcTestServices 起一套内存库上的服务集合（sqlite 内存库 + 进程内 sysconf）。
func newOidcTestServices(t *testing.T, cfg *sysconf.ConfigLogin) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:oidcgate_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableSystemConfig{}, &db.TableUser{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	store := sysconf.New(d)
	key, err := sysconf.GenerateOidcCipherKey()
	if err != nil {
		t.Fatalf("生成 OIDC cipherKey 失败: %v", err)
	}
	if err := store.Set("ConfigOidc", "kuboard", "kuboard", &sysconf.ConfigOidc{CipherKey: key}); err != nil {
		t.Fatalf("写入 ConfigOidc 失败: %v", err)
	}
	// 明文 client_secret 已不再兼容：夹具统一加密落库。
	if cfg.OidcClientSecret != "" && !strings.HasPrefix(cfg.OidcClientSecret, sysconf.OidcCipherPrefix) {
		enc, err := sysconf.NewOidcProviderConfigCipher(store).Encrypt(cfg.OidcClientSecret)
		if err != nil {
			t.Fatalf("加密测试 client_secret 失败: %v", err)
		}
		cfg.OidcClientSecret = enc
	}
	if err := store.Set("ConfigLogin", "kuboard", "kuboard", cfg); err != nil {
		t.Fatalf("写入 ConfigLogin 失败: %v", err)
	}
	return &Services{DB: d, Conf: store, Keys: pkgauth.NewKeyManager(store)}
}

// newOidcTestContext 造一个带 Host 头的请求上下文。
func newOidcTestContext(host, rawQuery string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/anonymous.kuboard.cn/v4/oidc/callback" + rawQuery)
	c.Request.Header.Set("Host", host)
	return c
}

// resetOidcStateStore 清空进程内 state（保证每个用例只看自己那条）。
func resetOidcStateStore(t *testing.T) {
	t.Helper()
	oidcStateKeyMu.Lock()
	clear(oidcStateKeySet)
	oidcStateKeyMu.Unlock()
}

// oidcStateEntries 列出当前全部 state 条目（测试专用）。
func oidcStateEntries(t *testing.T) map[string]*oidcStateEntry {
	t.Helper()
	oidcStateKeyMu.Lock()
	defer oidcStateKeyMu.Unlock()
	out := map[string]*oidcStateEntry{}
	for k, entry := range oidcStateKeySet {
		if time.Now().Before(entry.ExpiresAt) {
			out[k] = &entry
		}
	}
	return out
}

// oidcOnlyStateEntry 取出 state 库里唯一的一条（用于断言 login-start 落库的 origin）。
func oidcOnlyStateEntry(t *testing.T) oidcStateEntry {
	t.Helper()
	items := oidcStateEntries(t)
	if len(items) != 1 {
		t.Fatalf("state 条目数 = %d，期望 1", len(items))
	}
	for _, e := range items {
		return *e
	}
	return oidcStateEntry{}
}

// TestOidcStateConsumedOnce 钉住 state 的一次性消费语义：同一 state 只能被消费一次。
//
// 背景（本次改动）：state 存储换成 LocalCache 后，「取并删」必须仍是一步 ——
// 若拆成先读后删，两个并发回调可都读到条目 ⇒ 同一 state 被消费两次（凭据可重放）；
// 若拆成先删后读，A 删完自己还没读、B 抢先删 ⇒ A 读不到自己发起的 state。
func TestOidcStateConsumedOnce(t *testing.T) {
	resetOidcStateStore(t)

	oidcStoreState("st-once", "nonce-1", "https://front.example", "verifier-1")

	entry, ok := oidcConsumeState("st-once")
	if !ok {
		t.Fatal("首次消费应成功")
	}
	if entry.Nonce != "nonce-1" || entry.CodeVerifier != "verifier-1" {
		t.Fatalf("消费到的条目内容不符: %+v", entry)
	}

	if _, ok := oidcConsumeState("st-once"); ok {
		t.Fatal("同一 state 第二次消费必须失败（一次性语义）")
	}
}

// oidcCountOidcUsers 统计已落库的 oidc 用户数（MFA 不过时必须是 0）。
func oidcCountOidcUsers(t *testing.T, s *Services) int64 {
	t.Helper()
	var n int64
	if err := s.DB.Model(&db.TableUser{}).Where("source = ?", "oidc").Count(&n).Error; err != nil {
		t.Fatalf("统计 oidc 用户失败: %v", err)
	}
	return n
}

// ---------------------------------------------------------------------------
// ① origin 白名单门禁
// ---------------------------------------------------------------------------

// TestOidcHostMatches 固化 hostMatches 的匹配口径（对齐原版 OidcLoginController#hostMatches）：
// 只比主机名（去端口）、大小写不敏感、IPv6 保留方括号、缺一端即不匹配。
func TestOidcHostMatches(t *testing.T) {
	cases := []struct {
		name       string
		origin     string
		hostHeader string
		want       bool
	}{
		{"同主机名同端口", "https://kuboard.example.com", "kuboard.example.com", true},
		{"同主机名不同端口", "https://kuboard.example.com", "kuboard.example.com:19090", true},
		{"origin 带端口", "https://kuboard.example.com:8443", "kuboard.example.com", true},
		{"大小写不同", "https://Kuboard.Example.COM", "kuboard.example.com", true},
		{"主机名不同", "https://evil.com", "kuboard.example.com", false},
		{"子域不同", "https://a.kuboard.example.com", "kuboard.example.com", false},
		{"Host 带端口且主机名不同", "https://evil.com", "kuboard.example.com:19090", false},
		{"IPv6", "http://[::1]:19090", "[::1]:19090", true},
		{"缺 Host", "https://kuboard.example.com", "", false},
		{"缺 origin", "", "kuboard.example.com", false},
		{"非 http 协议", "javascript:alert(1)", "kuboard.example.com", false},
	}
	for _, tc := range cases {
		if got := oidcHostMatches(tc.origin, tc.hostHeader); got != tc.want {
			t.Errorf("%s: oidcHostMatches(%q,%q) = %v, want %v",
				tc.name, tc.origin, tc.hostHeader, got, tc.want)
		}
	}
}

// TestOidcSelectAllowedOrigin 固化白名单夹取规则：
// 空表 ⇒ 拒绝；候选命中 ⇒ 用候选；候选不命中但有 Host 匹配项 ⇒ 用该项；都没有 ⇒ 拒绝。
func TestOidcSelectAllowedOrigin(t *testing.T) {
	cases := []struct {
		name       string
		allowed    []string
		candidate  string
		hostHeader string
		want       string
		wantOK     bool
	}{
		{"白名单为空", nil, oidcTestOrigin, oidcTestHost, "", false},
		{"白名单为空数组", []string{}, oidcTestOrigin, oidcTestHost, "", false},
		{"候选命中", []string{oidcTestOrigin}, oidcTestOrigin, oidcTestHost, oidcTestOrigin, true},
		{"候选不命中但主机名匹配", []string{oidcTestOrigin}, "https://other.example.com", oidcTestHost, oidcTestOrigin, true},
		{"既不命中也没有主机名匹配项", []string{"https://other.example.com"}, oidcTestOrigin, oidcTestHost, "", false},
		{"配置项带尾斜杠也算命中", []string{oidcTestOrigin + "/"}, oidcTestOrigin, oidcTestHost, oidcTestOrigin, true},
		{"非 http 配置项被忽略", []string{"javascript:alert(1)"}, oidcTestOrigin, oidcTestHost, "", false},
	}
	for _, tc := range cases {
		got, ok := oidcSelectAllowedOrigin(tc.allowed, tc.candidate, tc.hostHeader)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("%s: oidcSelectAllowedOrigin = (%q,%v), want (%q,%v)",
				tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

// TestOidcResolveFrontendOriginIgnoresMismatchedOriginParam：
// origin 参数与 Host 主机名不匹配 ⇒ 候选不采纳（退回 scheme://Host）。
func TestOidcResolveFrontendOriginIgnoresMismatchedOriginParam(t *testing.T) {
	c := newOidcTestContext(oidcTestHost, "")
	got := oidcResolveFrontendOrigin(c, oidcEvilOrigin)
	if got == oidcEvilOrigin {
		t.Fatalf("origin 参数与 Host 不匹配却被采纳: %q", got)
	}
	if got != "http://"+oidcTestHost {
		t.Fatalf("候选 = %q，期望退回 scheme://Host = %q", got, "http://"+oidcTestHost)
	}
	// 主机名一致时才采纳（带端口也算一致）。
	c2 := newOidcTestContext(oidcTestHost, "")
	if got2 := oidcResolveFrontendOrigin(c2, "https://kuboard.example.com:8443"); got2 != "https://kuboard.example.com:8443" {
		t.Fatalf("同主机名的 origin 参数未被采纳: %q", got2)
	}
}

// TestOidcLoginStartIgnoresOriginParamNotMatchingHost：
// 攻击者把 ?origin=https://evil.com 塞进登录链接 ⇒ 落点不能是 evil.com，且必须在白名单内。
func TestOidcLoginStartIgnoresOriginParamNotMatchingHost(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	resetOidcStateStore(t)

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcLoginStartReal(c, oidcEvilOrigin)

	entry := oidcOnlyStateEntry(t)
	if entry.FrontendOrigin == oidcEvilOrigin {
		t.Fatalf("origin 参数与 Host 不匹配却被采纳: %q", entry.FrontendOrigin)
	}
	if !oidcOriginAllowed(svc.oidcAllowedOrigins(), entry.FrontendOrigin) {
		t.Fatalf("落点 %q 不在白名单内", entry.FrontendOrigin)
	}
	if entry.FrontendOrigin != oidcTestOrigin {
		t.Fatalf("落点 = %q，期望 %q", entry.FrontendOrigin, oidcTestOrigin)
	}
}

// TestOidcLoginStartRejectsEmptyAllowedOrigins：
// 白名单为空 ⇒ login-start 直接拒绝（fail-closed），不产生 302 到 IdP。
func TestOidcLoginStartRejectsEmptyAllowedOrigins(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, nil))
	resetOidcStateStore(t)

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcLoginStartReal(c, oidcEvilOrigin)

	loc := c.Response.Header.Get("Location")
	if strings.Contains(loc, "evil.com") {
		t.Fatalf("Location 指向了 evil.com: %s", loc)
	}
	if c.Response.StatusCode() != http.StatusBadGateway {
		t.Fatalf("状态码 = %d，期望 502（白名单为空 ⇒ 原版 sendError(502)）", c.Response.StatusCode())
	}
	n := len(oidcStateEntries(t))
	if n != 0 {
		t.Fatalf("白名单为空时不应落 state，实际落了 %d 条", n)
	}
}

// TestOidcCallbackRejectsWhenAllowedOriginsEmpty：
// 白名单为空 ⇒ callback 拒绝：签不出 token，也不允许把浏览器回跳到 state 里那个未校验的 origin。
func TestOidcCallbackRejectsWhenAllowedOriginsEmpty(t *testing.T) {
	idp := newOidcFakeIdP(t)
	// nonce 要对得上：否则流程会在验签阶段就断掉，测不出「白名单为空却放行」这个缺陷。
	idp.nonce = "nonce-1"
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, nil))
	resetOidcStateStore(t)
	// 模拟「旧实现留下的 state」：落点是攻击者的域名。
	oidcStoreState("st-empty", "nonce-1", oidcEvilOrigin, "verifier-1")

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-1", State: "st-empty",
	})

	loc := c.Response.Header.Get("Location")
	if strings.Contains(loc, "evil.com") {
		t.Fatalf("Location 指向了 evil.com: %s", loc)
	}
	if strings.Contains(loc, "#token=") {
		t.Fatalf("白名单为空时不得签发 token: %s", loc)
	}
	if c.Response.StatusCode() != http.StatusBadGateway {
		t.Fatalf("状态码 = %d，期望 502", c.Response.StatusCode())
	}
	if n := oidcCountOidcUsers(t, svc); n != 0 {
		t.Fatalf("白名单为空时不得落用户行，实际 %d 行", n)
	}
	// 必须在 token 交换之前就拒绝（对齐原版 "rejected before token exchange"）：
	// 否则 IdP 那边已经把授权码换成了 token，攻击者拿到的就更多了。
	if n := idp.tokenCalls.Load(); n != 0 {
		t.Fatalf("token 交换被调用了 %d 次，白名单为空时必须在交换之前就拒绝", n)
	}
}

// TestOidcCallbackRedirectsToWhitelistedOrigin：
// 白名单配了一项 ⇒ 落点必在该表内（且 token 正常签发）。
func TestOidcCallbackRedirectsToWhitelistedOrigin(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-2"
	idp.extraClaims["amr"] = []string{"pwd", "otp"}
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	resetOidcStateStore(t)
	oidcStoreState("st-ok", "nonce-2", oidcTestOrigin, "verifier-2")

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-2", State: "st-ok",
	})

	loc := c.Response.Header.Get("Location")
	if !strings.HasPrefix(loc, oidcTestOrigin+"/login/oidc-callback#token=") {
		t.Fatalf("Location = %q，期望落在白名单 %q 内", loc, oidcTestOrigin)
	}
	if !oidcOriginAllowed(svc.oidcAllowedOrigins(), strings.SplitN(loc, "/login/", 2)[0]) {
		t.Fatalf("Location 的 origin 不在白名单内: %s", loc)
	}
}

// ---------------------------------------------------------------------------
// ② MFA 门禁
// ---------------------------------------------------------------------------

// TestOidcMfaGatekeeperDecide 固化门禁判定表（对齐原版 OidcMfaGatekeeper#decide）。
func TestOidcMfaGatekeeperDecide(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name    string
		claims  *oidcClaims
		cfg     oidcMfaConfig
		want    oidcMfaDecision
		wantMfa bool
	}{
		{
			name:    "不信任 IdP 的 MFA 声明 ⇒ 放行但不算已做 MFA",
			claims:  &oidcClaims{},
			cfg:     oidcMfaConfig{TrustIdpMfa: false, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaSatisfied,
			wantMfa: false,
		},
		{
			name:    "无 amr + requireMfa ⇒ 不通过",
			claims:  &oidcClaims{},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaNotSatisfied,
			wantMfa: false,
		},
		{
			name:    "无 amr + 不要求 MFA ⇒ 不通过（但门禁不拦）",
			claims:  &oidcClaims{},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: false, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaNotSatisfied,
			wantMfa: false,
		},
		{
			name:    "amr 不含 MFA factor ⇒ 不通过",
			claims:  &oidcClaims{Amr: []string{"pwd"}},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaNotSatisfied,
			wantMfa: false,
		},
		{
			name:    "amr 含 MFA factor + 有 auth_time ⇒ 通过且 mfaVerified=true",
			claims:  &oidcClaims{Amr: []string{"pwd", "otp"}, AuthTime: &[]time.Time{now.Add(-10 * time.Second)}[0]},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaSatisfied,
			wantMfa: true,
		},
		{
			name:    "amr 含 MFA factor 但缺 auth_time + requireMfa ⇒ 不通过",
			claims:  &oidcClaims{Amr: []string{"mfa"}},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaNotSatisfied,
			wantMfa: false,
		},
		{
			name:    "amr 含 MFA factor 但缺 auth_time + 不要求 MFA ⇒ 通过",
			claims:  &oidcClaims{Amr: []string{"mfa"}},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: false, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaSatisfied,
			wantMfa: true,
		},
		{
			name:    "auth_time 超龄 ⇒ 认证过期",
			claims:  &oidcClaims{Amr: []string{"otp"}, AuthTime: &[]time.Time{now.Add(-10 * time.Minute)}[0]},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaAuthTimeExpired,
			wantMfa: false,
		},
		{
			name:    "auth_time 未超龄 ⇒ 通过",
			claims:  &oidcClaims{Amr: []string{"otp"}, AuthTime: &[]time.Time{now.Add(-10 * time.Second)}[0]},
			cfg:     oidcMfaConfig{TrustIdpMfa: true, RequireMfa: true, AuthTimeMaxAgeSeconds: 300},
			want:    oidcMfaSatisfied,
			wantMfa: true,
		},
	}
	for _, tc := range cases {
		got := oidcMfaGatekeeperDecide(tc.claims, tc.cfg)
		if got.Decision != tc.want || got.MfaVerified != tc.wantMfa {
			t.Errorf("%s: decide = (%v,%v), want (%v,%v) reason=%s",
				tc.name, got.Decision, got.MfaVerified, tc.want, tc.wantMfa, got.Reason)
		}
	}
}

// TestOidcCallbackMfaRequired：claims 无 amr + requireMfa=true ⇒ 不签发 token，错误码 oidc_mfa_required。
func TestOidcCallbackMfaRequired(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-3"
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.OidcRequireMfa = true
	svc := newOidcTestServices(t, cfg)
	resetOidcStateStore(t)
	oidcStoreState("st-mfa", "nonce-3", oidcTestOrigin, "verifier-3")

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-3", State: "st-mfa",
	})

	loc := c.Response.Header.Get("Location")
	if !strings.Contains(loc, "oidcError=oidc_mfa_required") {
		t.Fatalf("Location = %q，期望错误码 oidc_mfa_required", loc)
	}
	if strings.Contains(loc, "#token=") {
		t.Fatalf("MFA 未通过却签发了 token: %s", loc)
	}
	if n := oidcCountOidcUsers(t, svc); n != 0 {
		t.Fatalf("MFA 未通过却落了用户行，实际 %d 行", n)
	}
}

// TestOidcFinishMfaRequired：finish（JSON 流程）MFA 未通过 ⇒ 403 + oidc_mfa_required。
func TestOidcFinishMfaRequired(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-4"
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.OidcRequireMfa = true
	svc := newOidcTestServices(t, cfg)
	resetOidcStateStore(t)
	oidcStoreState("st-mfa-finish", "nonce-4", oidcTestOrigin, "verifier-4")

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcFinish(context.Background(), c, &auth.OidcLoginControllerFinishReq{
		Code: "code-4", State: "st-mfa-finish",
	})

	if c.Response.StatusCode() != http.StatusForbidden {
		t.Fatalf("状态码 = %d，期望 403（原版 finish 抛 KuboardException(403)）", c.Response.StatusCode())
	}
	body := string(c.Response.Body())
	if !strings.Contains(body, "oidc_mfa_required") {
		t.Fatalf("响应体 = %q，期望包含 oidc_mfa_required", body)
	}
	if strings.Contains(body, "accessToken") {
		t.Fatalf("MFA 未通过却返回了 accessToken: %s", body)
	}
}

// TestOidcCallbackMfaVerified：amr 含 MFA factor ⇒ 签发的 JWT 带 mfaVerified=true。
func TestOidcCallbackMfaVerified(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-5"
	idp.extraClaims["amr"] = []string{"pwd", "totp"}
	// requireMfa=true 时还必须有 auth_time（原版：缺 auth_time ⇒ 判不通过）。
	idp.extraClaims["auth_time"] = time.Now().Unix()
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.OidcRequireMfa = true
	svc := newOidcTestServices(t, cfg)
	resetOidcStateStore(t)
	oidcStoreState("st-mfa-ok", "nonce-5", oidcTestOrigin, "verifier-5")

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-5", State: "st-mfa-ok",
	})

	loc := c.Response.Header.Get("Location")
	_, escapedToken, hasToken := strings.Cut(loc, "#token=")
	if !hasToken {
		t.Fatalf("Location = %q，期望带 token 的落点", loc)
	}
	rawToken, err := url.QueryUnescape(escapedToken)
	if err != nil {
		t.Fatalf("解 token 失败: %v", err)
	}
	keys, err := svc.Keys.Keys()
	if err != nil {
		t.Fatalf("取 JWT 密钥失败: %v", err)
	}
	claims, err := keys.Parse(rawToken)
	if err != nil {
		t.Fatalf("解析签发的 JWT 失败: %v", err)
	}
	if !claims.MFAVerified {
		t.Fatalf("amr 含 MFA factor 时 JWT 必须带 mfaVerified=true")
	}
	if n := oidcCountOidcUsers(t, svc); n != 1 {
		t.Fatalf("oidc 用户行数 = %d，期望 1", n)
	}
}

// TestOidcCallbackMfaStale：amr 含 MFA factor 但 auth_time 超龄 ⇒ 错误码 oidc_mfa_stale。
func TestOidcCallbackMfaStale(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-6"
	idp.extraClaims["amr"] = []string{"otp"}
	idp.extraClaims["auth_time"] = time.Now().Add(-10 * time.Minute).Unix()
	cfg := oidcTestConfig(idp.server.URL, []string{oidcTestOrigin})
	cfg.OidcRequireMfa = true
	svc := newOidcTestServices(t, cfg)
	resetOidcStateStore(t)
	oidcStoreState("st-stale", "nonce-6", oidcTestOrigin, "verifier-6")

	c := newOidcTestContext(oidcTestHost, "")
	svc.oidcCallback(context.Background(), c, &auth.OidcLoginControllerCallbackReq{
		Code: "code-6", State: "st-stale",
	})

	loc := c.Response.Header.Get("Location")
	if !strings.Contains(loc, "oidcError=oidc_mfa_stale") {
		t.Fatalf("Location = %q，期望错误码 oidc_mfa_stale", loc)
	}
	if strings.Contains(loc, "#token=") {
		t.Fatalf("MFA 过期却签发了 token: %s", loc)
	}
	if n := oidcCountOidcUsers(t, svc); n != 0 {
		t.Fatalf("MFA 过期却落了用户行，实际 %d 行", n)
	}
}
