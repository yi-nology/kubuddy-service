package service

// OIDC Generic IdP 闭环（对齐原版 OidcLoginController.loginStart/callback/finish +
// OidcAuthorizationService + OidcTokenExchangeService + OidcIdTokenVerifier +
// OidcUserProvisioningService）：
//
//	login-start：生成 state/nonce/PKCE code_verifier+challenge，存 state，302 到
//	            IdP authorization_endpoint（带 response_type=code & client_id & redirect_uri
//	            & scope & state & nonce & code_challenge & code_challenge_method=S256）。
//	callback：  校验 error → consumeState（origin 白名单）→ token 交换（code→
//	            id_token+access_token）→ JWKS 验签 + issuer/aud/nonce/exp 校验 →
//	            ensureUser 落库（username 取 oidcUsernameClaim，默认 preferred_username）
//	            → createJwtForUser(source=oidc) → 302 frontendOrigin+/login/oidc-callback#token=...
//	finish：    同 callback 但返回 JSON（KuboardLoginResponse 形态，供 SPA 用）。
//
// 与原版差异（记为近似）：① state 存储为进程内 map（原版有 Caffeine/Redis 双实现，
// 单实例等价）；② IdP 专属适配层见 oidc_adapter.go（原版 adapter/ 包已按源码移植：
// flavor 由 issuerUri 子串推断 → registry 选择 → claims 归一接进本文件的
// oidcVerifyIDToken）；③ OIDC 会话行已在登录成功点落库（oidcPersistSession），
// OidcLogoutService 的 end_session 接线见 oidc_silent_refresh.go。
//
// client_secret 已对齐原版：pkg/sysconf.OidcFieldCipher（AES/GCM/NoPadding，
// 12B 随机 IV，128bit tag，base64url 无 padding）+ OidcProviderConfigCipher 的
// "ENC:" 前缀约定（存量明文原样使用，无需迁移）。

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/oekit/logx"
	"github.com/oekit/tracing/httpotel"
	"github.com/redis/go-redis/v9"

	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// oidcStateEntry 对齐 OidcAuthorizationService.StateEntry。
type oidcStateEntry struct {
	Nonce          string
	FrontendOrigin string
	CodeVerifier   string
	ExpiresAt      time.Time
}

const (
	oidcStateTTL         = 10 * time.Minute
	oidcStateLimit       = 1000
	oidcRedisStatePrefix = "kubuddy:oidc:state:"
)

// 单机模式只保留一份有界状态表，避免另建键索引后无法跟随缓存淘汰。
var (
	oidcStateKeyMu  sync.Mutex
	oidcStateKeySet = map[string]oidcStateEntry{}
)

// 调用者持有 oidcStateKeyMu。容量满时淘汰最早到期的那条。
func pruneOIDCStatesLocked(now time.Time, limit int) {
	var oldest string
	var expires time.Time
	for key, state := range oidcStateKeySet {
		if !now.Before(state.ExpiresAt) {
			delete(oidcStateKeySet, key)
		} else if expires.IsZero() || state.ExpiresAt.Before(expires) {
			oldest, expires = key, state.ExpiresAt
		}
	}
	if len(oidcStateKeySet) > limit {
		delete(oidcStateKeySet, oldest)
	}
}

// oidcGenerateRandomURLSafe 生成 n 字节 URL-safe 随机串（对齐 generateState/generateNonce）。
func oidcGenerateRandomURLSafe(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// oidcGenerateCodeVerifier + S256 challenge（对齐 generateCodeVerifier / codeChallengeS256）。
func oidcGenerateCodeVerifier() string { return oidcGenerateRandomURLSafe(32) }

func oidcCodeChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func oidcStoreState(state, nonce, frontendOrigin, codeVerifier string) bool {
	now := time.Now()
	entry := oidcStateEntry{
		Nonce: nonce, FrontendOrigin: frontendOrigin, CodeVerifier: codeVerifier,
		ExpiresAt: now.Add(oidcStateTTL),
	}
	if rdb := runtimeRedis.Load(); rdb != nil {
		payload, err := json.Marshal(entry)
		if err != nil {
			return false
		}
		ctx, cancel := runtimeRedisContext()
		defer cancel()
		if err := rdb.Set(ctx, oidcRedisStatePrefix+state, payload, oidcStateTTL).Err(); err != nil {
			logx.Warn("OIDC 状态写入失败", "err", err)
			return false
		}
		return true
	}
	oidcStateKeyMu.Lock()
	defer oidcStateKeyMu.Unlock()
	oidcStateKeySet[state] = entry
	if len(oidcStateKeySet) > oidcStateLimit {
		pruneOIDCStatesLocked(now, oidcStateLimit)
	}
	return true
}

// GET 与 DEL 必须在同一次操作内完成。Redis 模式绝不另存本地副本，
// 即便回调重试落在发起登录的实例，也不能再次消费已经取走的 state。
var takeOIDCState = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value then redis.call("DEL", KEYS[1]) end
return value
`)

func oidcConsumeState(state string) (oidcStateEntry, bool) {
	var entry oidcStateEntry
	if rdb := runtimeRedis.Load(); rdb != nil {
		ctx, cancel := runtimeRedisContext()
		defer cancel()
		payload, err := takeOIDCState.Run(ctx, rdb, []string{oidcRedisStatePrefix + state}).Text()
		if err != nil || json.Unmarshal([]byte(payload), &entry) != nil {
			if err != nil && !errors.Is(err, redis.Nil) {
				logx.Warn("OIDC 状态读取失败", "err", err)
			}
			return oidcStateEntry{}, false
		}
	} else {
		oidcStateKeyMu.Lock()
		entry = oidcStateKeySet[state]
		delete(oidcStateKeySet, state)
		oidcStateKeyMu.Unlock()
	}
	if !time.Now().Before(entry.ExpiresAt) {
		return oidcStateEntry{}, false
	}
	return entry, true
}

// oidcDiscovery 是 /.well-known/openid-configuration 的响应子集。
//
// EndSessionEndpoint 对齐原版 OidcProviderRegistry 的 Discovery DTO
// （@JsonProperty("end_session_endpoint")）：从 discovery 文档里取，
// 不是固定拼接也不是独立配置；IdP 未公布时为空 ⇒ logout 不拼 idpLogoutUrl。
type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JwksURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
	RevocationEndpoint    string `json:"revocation_endpoint"`
}

const oidcDiscoveryTTL = 10 * time.Minute

var (
	oidcDiscoveryMu    sync.Mutex
	oidcDiscoveryCache = map[string]oidcDiscovery{} // issuer → 缓存
	oidcDiscoveryAt    = map[string]time.Time{}     // issuer → 缓存写入时刻（TTL 10min）
)

// oidcDiscover 拉取 discovery 文档（带 10min TTL 缓存）。
// Zeus 对接标准 §2：客户端从预先信任的 issuer 加载配置并比对返回的 issuer。
func (s *Services) oidcDiscover() (oidcDiscovery, error) {
	cfg := s.oidcLoginConfig()
	issuer := strings.TrimSuffix(strings.TrimSpace(cfg.OidcIssuerURI), "/")
	if issuer == "" {
		return oidcDiscovery{}, errors.New("oidc issuer 未配置")
	}
	oidcDiscoveryMu.Lock()
	if d, ok := oidcDiscoveryCache[issuer]; ok && time.Since(oidcDiscoveryAt[issuer]) < oidcDiscoveryTTL {
		oidcDiscoveryMu.Unlock()
		return d, nil
	}
	oidcDiscoveryMu.Unlock()

	docURL := issuer + "/.well-known/openid-configuration"
	// OTel 链路：出站带 span + traceparent（issue #17 判据 2 的 OIDC 面）。
	// ⚠ 未配置 OTLP 端点时全局 tracer 是 noop ⇒ 零开销跳过。
	client := &http.Client{Timeout: 10 * time.Second, Transport: httpotel.WrapTransport(nil)}
	resp, err := client.Get(docURL)
	if err != nil {
		return oidcDiscovery{}, fmt.Errorf("OIDC discovery 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oidcDiscovery{}, fmt.Errorf("OIDC discovery 返回 %d", resp.StatusCode)
	}
	var doc oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return oidcDiscovery{}, fmt.Errorf("OIDC discovery 解析失败: %w", err)
	}
	if doc.Issuer == "" || strings.TrimSuffix(strings.TrimSpace(doc.Issuer), "/") != issuer {
		return oidcDiscovery{}, fmt.Errorf("OIDC discovery issuer 不匹配: 期望 %s，实际 %q", issuer, doc.Issuer)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JwksURI == "" {
		return oidcDiscovery{}, errors.New("OIDC discovery 缺 authorization/token/jwks 端点")
	}
	oidcDiscoveryMu.Lock()
	oidcDiscoveryCache[issuer] = doc
	oidcDiscoveryAt[issuer] = time.Now()
	oidcDiscoveryMu.Unlock()
	return doc, nil
}

// oidcHTTPClient 是带超时的出站客户端（token 交换 / JWKS 拉取）。
//
// ⚠ Transport 包 otelhttp（issue #17 判据 2）⇒ 出站带 span + traceparent。
var oidcHTTPClient = &http.Client{Timeout: 15 * time.Second, Transport: httpotel.WrapTransport(nil)}

// oidcTokenResponse 对齐 OidcTokenExchangeService.OidcTokenResponse。
type oidcTokenResponse struct {
	IDToken      string `json:"id_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	// RefreshExpiresIn 对齐原版 OidcTokenResponse.refreshExpiresIn（Integer，可空）：
	// refresh_token 的存活秒数，落 kb_u_oidc_session.idp_refresh_expires_at；
	// IdP 未返回（多数实现不带）⇒ 0 ⇒ 该列保持 NULL（原版 null 同形）。
	RefreshExpiresIn int64 `json:"refresh_expires_in"`
}

// oidcExchangeToken 对齐 OidcTokenExchangeService.exchange：
// POST token_endpoint，grant_type=authorization_code + code + redirect_uri
// (+ code_verifier PKCE)。client 认证走 client_secret_post（client_id/client_secret 表单）。
func (s *Services) oidcExchangeToken(tokenEndpoint, code, redirectURI, codeVerifier string) (*oidcTokenResponse, error) {
	cfg := s.oidcLoginConfig()
	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirectURI},
		"client_id":    {cfg.OidcClientID},
	}
	if codeVerifier != "" {
		form.Set("code_verifier", codeVerifier)
	}
	// client_secret 落盘是密文（ENC: 前缀），使用前解密——对齐原实现
	// OidcProviderRegistry 里 providerConfigCipher.decrypt(cfg.getOidcClientSecret())。
	// 存量明文（无前缀）原样使用。
	clientSecret, err := s.Conf.OidcProviderCipher().Decrypt(cfg.OidcClientSecret)
	if err != nil {
		return nil, fmt.Errorf("解密 OIDC client_secret 失败: %w", err)
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequest(http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token 交换请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token 交换返回 %d: %s", resp.StatusCode, string(body))
	}
	var out oidcTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("token 响应解析失败: %w", err)
	}
	if out.IDToken == "" {
		return nil, errors.New("token 响应缺 id_token")
	}
	return &out, nil
}

// oidcRefreshTokenExchange 用 refresh_token 换新令牌（POST token_endpoint）。
// 与授权码换票同样的 client_secret_post 认证；rejected=true 表示 IdP 明确拒绝（4xx）。
// 与授权码换票的差异：Zeus 刷新响应不带 id_token（对接标准 §4.3），因此只要求 access_token 非空。
func (s *Services) oidcRefreshTokenExchange(tokenEndpoint, refreshToken string) (out *oidcTokenResponse, rejected bool, err error) {
	cfg := s.oidcLoginConfig()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {cfg.OidcClientID},
	}
	clientSecret, err := s.Conf.OidcProviderCipher().Decrypt(cfg.OidcClientSecret)
	if err != nil {
		return nil, false, fmt.Errorf("解密 OIDC client_secret 失败: %w", err)
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequest(http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("refresh 换票请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode >= 400 && resp.StatusCode < 500, fmt.Errorf("refresh 换票返回 %d", resp.StatusCode)
	}
	var tok oidcTokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return nil, false, fmt.Errorf("refresh 响应解析失败: %w", err)
	}
	if tok.AccessToken == "" {
		return nil, false, errors.New("refresh 响应缺 access_token")
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken // IdP 未轮换时沿用旧 refresh_token
	}
	return &tok, false, nil
}

// oidcRevokeRefreshToken 向 IdP 撤销刷新令牌（RFC 7009，best-effort：失败只告警不影响本地登出）。
// Zeus 标准 §4.3：登出时作废本地会话并向 Zeus 撤销刷新令牌。
func (s *Services) oidcRevokeRefreshToken(revocationEndpoint, refreshToken string) {
	if revocationEndpoint == "" || refreshToken == "" {
		return
	}
	cfg := s.oidcLoginConfig()
	form := url.Values{
		"token":           {refreshToken},
		"token_type_hint": {"refresh_token"},
		"client_id":       {cfg.OidcClientID},
	}
	if clientSecret, err := s.Conf.OidcProviderCipher().Decrypt(cfg.OidcClientSecret); err == nil && clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequest(http.MethodPost, revocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		logx.Warn("OIDC revoke 构造请求失败", "err", err)
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		logx.Warn("OIDC revoke 请求失败（不影响本地登出）", "err", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		logx.Warn("OIDC revoke 返回非 200（不影响本地登出）", "status", resp.StatusCode)
	}
}

// oidcJWK 是 JWKS 响应里的一把 RSA 公钥。
type oidcJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// oidcJWKS 是 /.well-known/jwks.json 的响应。
type oidcJWKS struct {
	Keys []oidcJWK `json:"keys"`
}

const (
	oidcJwksTTL             = 10 * time.Minute
	oidcJwksForceRefreshMin = 30 * time.Second
)

var (
	oidcJwksMu        sync.Mutex
	oidcJwksCache     = map[string]oidcJWKS{}  // jwks_uri → 缓存（TTL 10min）
	oidcJwksFetchedAt = map[string]time.Time{} // jwks_uri → 缓存写入时刻
	oidcJwksForceAt   = map[string]time.Time{} // jwks_uri → 上次因未知 kid 强刷的时刻（限频）
)

// oidcFetchJWKS 拉 JWKS（带 10min TTL 缓存）。
func oidcFetchJWKS(jwksURI string) (oidcJWKS, error) {
	oidcJwksMu.Lock()
	if k, ok := oidcJwksCache[jwksURI]; ok && time.Since(oidcJwksFetchedAt[jwksURI]) < oidcJwksTTL {
		oidcJwksMu.Unlock()
		return k, nil
	}
	oidcJwksMu.Unlock()
	resp, err := oidcHTTPClient.Get(jwksURI)
	if err != nil {
		return oidcJWKS{}, fmt.Errorf("JWKS 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return oidcJWKS{}, fmt.Errorf("JWKS 返回 %d", resp.StatusCode)
	}
	var jwks oidcJWKS
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&jwks); err != nil {
		return oidcJWKS{}, fmt.Errorf("JWKS 解析失败: %w", err)
	}
	oidcJwksMu.Lock()
	oidcJwksCache[jwksURI] = jwks
	oidcJwksFetchedAt[jwksURI] = time.Now()
	oidcJwksMu.Unlock()
	return jwks, nil
}

// oidcForceRefreshJWKS 未知 kid 时强刷 JWKS（对齐 Zeus 标准「未知 kid 限频刷新缓存」）：
// 两次强制刷新至少间隔 oidcJwksForceRefreshMin；限频窗口内直接返回现有缓存（调用方找不到钥 ⇒ 验签失败）。
func oidcForceRefreshJWKS(jwksURI string) (oidcJWKS, error) {
	oidcJwksMu.Lock()
	if last, ok := oidcJwksForceAt[jwksURI]; ok && time.Since(last) < oidcJwksForceRefreshMin {
		k, has := oidcJwksCache[jwksURI]
		oidcJwksMu.Unlock()
		if has {
			return k, nil
		}
		return oidcJWKS{}, errors.New("JWKS 强刷限频中")
	}
	oidcJwksForceAt[jwksURI] = time.Now()
	delete(oidcJwksCache, jwksURI)
	delete(oidcJwksFetchedAt, jwksURI)
	oidcJwksMu.Unlock()
	return oidcFetchJWKS(jwksURI)
}

// oidcJWKToRSAPublicKey 把 JWK 的 n/e（base64url）转成 *rsa.PublicKey。
func oidcJWKToRSAPublicKey(jwk oidcJWK) (*rsa.PublicKey, error) {
	if jwk.Kty != "RSA" {
		return nil, fmt.Errorf("非 RSA 密钥: kty=%s", jwk.Kty)
	}
	nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
	if err != nil {
		return nil, fmt.Errorf("JWK n 解码失败: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
	if err != nil {
		return nil, fmt.Errorf("JWK e 解码失败: %w", err)
	}
	e := 0
	for _, b := range eBytes {
		e = e<<8 | int(b)
	}
	if e == 0 {
		e = 65537 // 默认 AQAB
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}, nil
}

// oidcClaims 是验签后提取的 claims 子集（对齐 OidcIdTokenVerifier.OidcClaims）。
type oidcClaims struct {
	Subject  string
	Username string
	Email    string
	FullName string
	// Sid 是 IdP 的会话标识（OIDC sid claim，背通道登出按 (sub, sid) 精确撤销会话）。
	Sid       string
	ExpiresAt time.Time
	// Amr 是 IdP 声明的「本次登录用了哪些认证方法」（对齐 Java OidcClaims.amr）。
	// MFA 门禁靠它判断「本次登录是否真的做过多因子认证」——没有它就只能相信配置开关。
	Amr []string
	// AuthTime 是 IdP 声明的「本次认证发生的时间」（对齐 Java OidcClaims.authTime，nil = IdP 未声明）。
	// MFA 门禁靠它判断「这次 MFA 认证是不是太久以前的了」。
	AuthTime *time.Time
	// Acr 是 IdP 声明的认证上下文类（对齐 Java OidcClaims.acr）。
	Acr string
}

// oidcVerifyIDToken 对齐 OidcIdTokenVerifier.verifyInternal：
// RS256 验签（JWKS kid 匹配）+ iss/aud/nonce/exp 校验。
// 宽松项（对齐原版 warn 语义）：issuer 允许 oidcIssuerUri 或 oidcIssuerExternalUri。
func (s *Services) oidcVerifyIDToken(idToken, expectedNonce string, checkNonce bool, discovery oidcDiscovery) (*oidcClaims, error) {
	cfg := s.oidcLoginConfig()
	jwks, err := oidcFetchJWKS(discovery.JwksURI)
	if err != nil {
		return nil, err
	}
	// 先解 header 拿 kid
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("id_token 不是三段 JWT")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("id_token header 解码失败: %w", err)
	}
	var header struct {
		Kid string `json:"kid"`
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("id_token header 解析失败: %w", err)
	}
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("id_token 算法不是 RS256: %s", header.Alg)
	}
	// 找 kid 匹配的 RSA 公钥；找不到则刷新一次 JWKS（对齐原版 "refresh and retry"）
	var pub *rsa.PublicKey
	findKey := func() *rsa.PublicKey {
		for _, jwk := range jwks.Keys {
			if jwk.Kid == header.Kid {
				if p, err := oidcJWKToRSAPublicKey(jwk); err == nil {
					return p
				}
			}
		}
		return nil
	}
	pub = findKey()
	if pub == nil {
		if jwks2, err2 := oidcForceRefreshJWKS(discovery.JwksURI); err2 == nil {
			jwks = jwks2
			pub = findKey()
		}
	}
	if pub == nil {
		return nil, fmt.Errorf("OIDC id_token signing key not found in JWKS (kid=%s)", header.Kid)
	}
	// RS256 验签
	signed := parts[0] + "." + parts[1]
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("id_token 签名解码失败: %w", err)
	}
	digest := sha256.Sum256([]byte(signed))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return nil, fmt.Errorf("id_token 验签失败: %w", err)
	}
	// 解析 claims
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("id_token payload 解码失败: %w", err)
	}
	var claims struct {
		Sub   string `json:"sub"`
		Iss   string `json:"iss"`
		Aud   any    `json:"aud"`
		Azp   string `json:"azp"`
		Nonce string `json:"nonce"`
		Exp   int64  `json:"exp"`
		Email string `json:"email"`
		Name  string `json:"name"`
		PrefU string `json:"preferred_username"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("id_token payload 解析失败: %w", err)
	}
	// iss 校验（宽松：issuer 或 externalIssuer）
	iss := strings.TrimSuffix(claims.Iss, "/")
	wantIss := strings.TrimSuffix(strings.TrimSpace(cfg.OidcIssuerURI), "/")
	wantExt := strings.TrimSuffix(strings.TrimSpace(cfg.OidcIssuerExternalURI), "/")
	if iss != wantIss && (wantExt == "" || iss != wantExt) {
		return nil, fmt.Errorf("OIDC id_token issuer mismatch: expected %s (or %s) got %s", wantIss, wantExt, iss)
	}
	// aud 校验（OIDC Core §3.1.3.7）：aud 必须含本客户端；多受众时 azp 必须等于本客户端。
	var audList []string
	switch v := claims.Aud.(type) {
	case string:
		audList = []string{v}
	case []any:
		for _, a := range v {
			if str, ok := a.(string); ok {
				audList = append(audList, str)
			}
		}
	}
	if !slices.Contains(audList, cfg.OidcClientID) {
		return nil, fmt.Errorf("OIDC id_token audience mismatch: expected %s", cfg.OidcClientID)
	}
	if len(audList) > 1 && claims.Azp != cfg.OidcClientID {
		return nil, fmt.Errorf("OIDC id_token azp mismatch: expected %s got %s", cfg.OidcClientID, claims.Azp)
	}
	// nonce 校验
	if checkNonce && expectedNonce != "" && claims.Nonce != expectedNonce {
		return nil, errors.New("OIDC id_token nonce mismatch")
	}
	// exp 校验
	if claims.Exp == 0 {
		return nil, errors.New("OIDC id_token 缺 exp")
	}
	expiresAt := time.Unix(claims.Exp, 0)
	if time.Now().After(expiresAt) {
		return nil, errors.New("OIDC id_token 已过期")
	}
	// 一次性解析原始 claims map：自定义 claim 取值 + MFA 门禁需要的 amr/acr/auth_time 都从这里读。
	var raw map[string]any
	if err := json.Unmarshal(payloadBytes, &raw); err != nil {
		return nil, fmt.Errorf("OIDC id_token payload 解析失败: %w", err)
	}
	username := claims.PrefU
	unameClaim := strings.TrimSpace(cfg.OidcUsernameClaim)
	if unameClaim != "" && unameClaim != "preferred_username" {
		if v, ok := raw[unameClaim].(string); ok && v != "" {
			username = v
		}
	}
	fullName := claims.Name
	if fnClaim := strings.TrimSpace(cfg.OidcFullNameClaim); fnClaim != "" && fnClaim != "name" {
		if v, ok := raw[fnClaim].(string); ok && v != "" {
			fullName = v
		}
	}
	email := claims.Email
	if emClaim := strings.TrimSpace(cfg.OidcEmailClaim); emClaim != "" && emClaim != "email" {
		if v, ok := raw[emClaim].(string); ok && v != "" {
			email = v
		}
	}
	// amr / acr / auth_time：MFA 门禁的输入（对齐 OidcIdTokenVerifier 里同名 claim 的读取）。
	amr := oidcReadStringListClaim(raw, "amr")
	acr, _ := raw["acr"].(string)
	authTime := oidcReadEpochSecondsClaim(raw, "auth_time")
	sid, _ := raw["sid"].(string)
	// 接线 IdpAdapterRegistry（对齐原版 OidcIdTokenVerifier#verifyInternal 尾部三连：
	// adapterRegistry.normalizeAmr → normalizeUsername → postProcessClaims）。
	// flavor 由 issuerUri 推断（对齐 toTransientProvider 的 detectFlavor 装配点）。
	adapter := oidcAdapters.getForConfig(cfg)
	amr = adapter.normalizeAmr(amr)
	username = adapter.normalizeUsername(unameClaim, username, claims.Sub)
	out := &oidcClaims{
		Subject:   claims.Sub,
		Username:  username,
		Email:     email,
		FullName:  fullName,
		Sid:       strings.TrimSpace(sid),
		ExpiresAt: expiresAt,
		Amr:       amr,
		AuthTime:  authTime,
		Acr:       acr,
	}
	adapter.postProcessClaims(out)
	return out, nil
}

// oidcReadStringListClaim 对齐 OidcIdTokenVerifier#readStringListClaim：
// claim 缺失 ⇒ nil；数组 ⇒ 逐项转字符串（空数组 ⇒ nil）；单值 ⇒ 单元素列表。
func oidcReadStringListClaim(raw map[string]any, name string) []string {
	v, ok := raw[name]
	if !ok || v == nil {
		return nil
	}
	if list, ok := v.([]any); ok {
		out := make([]string, 0, len(list))
		for _, item := range list {
			if item == nil {
				continue
			}
			out = append(out, fmt.Sprintf("%v", item))
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return []string{fmt.Sprintf("%v", v)}
}

// oidcReadEpochSecondsClaim 对齐 OidcIdTokenVerifier#readEpochSecondsClaim：
// claim 缺失或不是合法 epoch 秒 ⇒ nil（对齐原版解析失败即视为未声明）。
func oidcReadEpochSecondsClaim(raw map[string]any, name string) *time.Time {
	v, ok := raw[name]
	if !ok || v == nil {
		return nil
	}
	var sec int64
	switch n := v.(type) {
	case float64:
		sec = int64(n)
	case int64:
		sec = n
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return nil
		}
		sec = i
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		if err != nil {
			return nil
		}
		sec = i
	default:
		return nil
	}
	t := time.Unix(sec, 0)
	return &t
}

// oidcEnsureUser 对齐 OidcUserProvisioningService.ensureUser：
//
//  1. trustEmail 且 email 非空 ⇒ 按 email 查**全部**同 email 行，挑合并目标
//     （oidcPickEmailMergeTarget：oidc 占位行 ⇒ 同名 oidc 行 ⇒ 任意 oidc 行 ⇒ 任意非保护账号）；
//  2. 否则按 (username, source=oidc) 查；命中 ⇒ 回填 profile；
//  3. 都没命中 ⇒ 建新行。
//
// ⚠️ 第 1 步是「admin 预绑定占位行」能生效的前提：预建占位行 username 为空，
// 用户首次 OIDC 登录时按 email 合并到该行 ⇒ uid 不变 ⇒ 已绑定的用户组关系无缝生效。
// 缺这一步 ⇒ 每次首次登录都新建一行，用户组绑定全部落空（预绑定形同虚设）。
func (s *Services) oidcEnsureUser(claims *oidcClaims) (*db.TableUser, error) {
	username := claims.Username
	email := oidcNormalizeClaimEmail(claims.Email)
	cfg := s.oidcLoginConfig()
	if cfg != nil && cfg.OidcTrustEmail && email != "" {
		var matches []db.TableUser
		if err := s.DB.Where("email = ?", email).Find(&matches).Error; err == nil {
			if target := oidcPickEmailMergeTarget(matches, username); target != nil {
				if s.oidcSubjectBoundElsewhere(target.ID, claims.Subject) {
					return nil, errors.New("OIDC subject mismatch with existing account")
				}
				if err := s.oidcBackfillUser(target, claims, email); err != nil {
					return nil, err
				}
				return target, nil
			}
		}
	}
	var row db.TableUser
	err := s.DB.Where("username = ? AND source = ?", username, "oidc").First(&row).Error
	if err == nil {
		if s.oidcSubjectBoundElsewhere(row.ID, claims.Subject) {
			return nil, errors.New("OIDC subject mismatch with existing account")
		}
		if err := s.oidcBackfillUser(&row, claims, email); err != nil {
			return nil, err
		}
		return &row, nil
	}
	now := time.Now()
	row = db.TableUser{
		ID:         newShortUID(),
		Username:   &username,
		Source:     "oidc",
		FullName:   &claims.FullName,
		Email:      &email,
		Status:     "enabled",
		CreateTime: now,
		UpdateTime: now,
	}
	if err := s.DB.Create(&row).Error; err != nil {
		return nil, fmt.Errorf("OIDC 用户落库失败: %w", err)
	}
	return &row, nil
}

// oidcNormalizeClaimEmail 对齐 OidcUserProvisioningService.normalizeEmail：
// trim + 小写（Java 用 Locale.ROOT）；空 ⇒ ""（等价上游的 null）。
func oidcNormalizeClaimEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// oidcPickEmailMergeTarget 对齐 OidcUserProvisioningService.pickEmailMergeTarget 的前三轮：
//
//  1. source=oidc 且 username 为空   ⇒ admin 预建的占位行（首选，预绑定依赖于此）
//  2. source=oidc 且 username == preferred_username
//  3. 任意 source=oidc 行
//
// 安全收紧（Zeus 对接标准 §4.1.5「用 (iss, sub) 作为账号身份」）：不再按 email 合并到
// 非 oidc 本地账号（source=dao）。否则任意 IdP 账号只要 email 与某本地账号相同，
// 首次登录即被并入该本地账号（含其角色/权限）——账号接管风险。
// 全是受保护系统账号 ⇒ nil（不合并）。
func oidcPickEmailMergeTarget(matches []db.TableUser, preferredUsername string) *db.TableUser {
	for i := range matches {
		u := &matches[i]
		if !oidcIsProtectedAccount(u) && u.Source == "oidc" && (u.Username == nil || *u.Username == "") {
			return u
		}
	}
	if preferredUsername != "" {
		for i := range matches {
			u := &matches[i]
			if !oidcIsProtectedAccount(u) && u.Source == "oidc" &&
				u.Username != nil && *u.Username == preferredUsername {
				return u
			}
		}
	}
	for i := range matches {
		u := &matches[i]
		if !oidcIsProtectedAccount(u) && u.Source == "oidc" {
			return u
		}
	}
	return nil
}

// oidcSubjectBoundElsewhere 判断已有 OIDC 会话记录里，该 Kuboard 用户是否绑定过其它 IdP 主体。
// 同一本地账号不能被不同 sub 的 IdP 身份反复占用（Zeus 标准：以 (iss, sub) 作为账号身份）。
// 会话表缺失/查询失败时按未绑定处理（与登录主链路的容错口径一致）。
func (s *Services) oidcSubjectBoundElsewhere(userID, subject string) bool {
	if userID == "" || subject == "" {
		return false
	}
	var rows []db.TableOidcSession
	if err := s.DB.Where("user_id = ? AND idp_sub IS NOT NULL AND idp_sub <> ''", userID).Find(&rows).Error; err != nil {
		return false
	}
	for i := range rows {
		if rows[i].IdpSub != nil && *rows[i].IdpSub != "" && *rows[i].IdpSub != subject {
			return true
		}
	}
	return false
}

// oidcIsProtectedAccount 对齐 OidcUserProvisioningService.isProtectedAccount：
// id 以 "000000" 开头，或 username == "admin" ⇒ 系统保护账号（不参与 email 合并）。
func oidcIsProtectedAccount(u *db.TableUser) bool {
	if u == nil {
		return false
	}
	if u.ID != "" && strings.HasPrefix(u.ID, "000000") {
		return true
	}
	return u.Username != nil && *u.Username == "admin"
}

// oidcBackfillUser 对齐 OidcUserProvisioningService.backfill：
//
//   - full_name / email 有变化就写；
//   - username 为空 ⇒ 用 preferred_username 补上（claim 为空 ⇒ 400
//     "OIDC preferred_username claim is empty"，上游 KuboardException(BAD_REQUEST)）。
func (s *Services) oidcBackfillUser(row *db.TableUser, claims *oidcClaims, email string) error {
	upd := map[string]any{}
	if claims.FullName != "" && (row.FullName == nil || *row.FullName != claims.FullName) {
		upd["full_name"] = claims.FullName
	}
	if email != "" && (row.Email == nil || *row.Email != email) {
		upd["email"] = email
	}
	if row.Username == nil || *row.Username == "" {
		if claims.Username == "" {
			return errors.New("OIDC preferred_username claim is empty")
		}
		upd["username"] = claims.Username
	}
	if len(upd) == 0 {
		return nil
	}
	upd["update_time"] = time.Now()
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", row.ID).Updates(upd).Error; err != nil {
		return fmt.Errorf("OIDC 用户资料回填失败: %w", err)
	}
	if v, ok := upd["full_name"]; ok {
		row.FullName = strPtr(fmt.Sprintf("%v", v))
	}
	if v, ok := upd["email"]; ok {
		row.Email = strPtr(fmt.Sprintf("%v", v))
	}
	if v, ok := upd["username"]; ok {
		row.Username = strPtr(fmt.Sprintf("%v", v))
	}
	return nil
}

// oidcBuildRedirectURI 对齐 buildRedirectUri：scheme://host/api/anonymous.kuboard.cn/v4/oidc/callback。
// host 优先 X-Forwarded-Host，其次 Host 头。
func oidcBuildRedirectURI(c *app.RequestContext) string {
	scheme := string(c.GetHeader("X-Forwarded-Proto"))
	if scheme == "" {
		scheme = "http"
	}
	host := string(c.GetHeader("X-Forwarded-Host"))
	if host == "" {
		host = string(c.Request.Host())
	}
	return scheme + "://" + host + "/api/anonymous.kuboard.cn/v4/oidc/callback"
}

// oidcNormalizeOrigin 规整 origin：去空白 + 去尾部 "/"（落点后面还要拼 "/login/oidc-callback"，
// 不去尾斜杠会拼出 "//"）。
//
// 与原版的差异：原版用 Set.contains 做**精确**匹配（配置写 "https://a.com/" 与解析出的
// "https://a.com" 互不相等 ⇒ 直接判为不在白名单）。Go 侧统一去尾斜杠后比较，
// 避免「配置书写差异」被误判成开放重定向。
func oidcNormalizeOrigin(s string) string {
	return strings.TrimSuffix(strings.TrimSpace(s), "/")
}

// oidcIsHTTPOrigin 判断是不是 http(s) 绝对地址（对齐原版 startsWith("http://")/("https://") 判定）。
func oidcIsHTTPOrigin(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// oidcRequestHost 返回本次请求的权威主机（含端口）：X-Forwarded-Host 优先，其次 Host 头。
// 对齐原版 firstHeader(request, "X-Forwarded-Host", request.getHeader("Host")).
func oidcRequestHost(c *app.RequestContext) string {
	if h := strings.TrimSpace(string(c.GetHeader("X-Forwarded-Host"))); h != "" {
		return h
	}
	return strings.TrimSpace(string(c.GetHeader("Host")))
}

// oidcHostOnly 从 host[:port] 里取出主机部分（IPv6 保留方括号，与 Java URI.getHost() 一致）。
func oidcHostOnly(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if strings.HasPrefix(host, "[") {
		if end := strings.Index(host, "]"); end > 0 {
			return host[:end+1]
		}
		return host
	}
	if colon := strings.LastIndex(host, ":"); colon > 0 {
		return host[:colon]
	}
	return host
}

// oidcHostMatches 对齐原版 OidcLoginController#hostMatches：
// origin 的主机名（不含端口）与 Host 头的主机名（去掉端口）相等即算同源，**大小写不敏感**。
//
// 为什么比主机名而不是整串：Host 头带端口（kuboard:19090），origin 也可能带端口，
// 只要主机名一致就算同源；DNS 主机名大小写无关，所以比较不区分大小写。
func oidcHostMatches(origin, hostHeader string) bool {
	if origin == "" || hostHeader == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	originHost := oidcHostOnly(u.Host)
	if originHost == "" {
		return false
	}
	return strings.EqualFold(originHost, oidcHostOnly(hostHeader))
}

// oidcResolveFrontendOrigin 对齐原版 OidcLoginController#resolveFrontendOrigin 的「候选来源」段：
//
//	① Origin 头（浏览器自动带，攻击者无法在受害者浏览器里伪造）；
//	② origin 参数 —— **必须与 Host 头主机名匹配才采纳**（开放重定向防护）;
//	③ 兜底 scheme://Host。
//
// 只产出**候选**；候选能不能用由 oidcSelectAllowedOrigin（白名单夹取）决定。
//
// ⚠️ 原版没有 Referer 这条兜底路径：Referer 是**发起方页面**给的，攻击者可以构造
//
//	"从 evil.com 点进来"的 Referer，一旦采信就会把落点指向 evil.com（JWT 被重定向出去）。
//	Go 侧旧实现正好踩了这个坑，这里按原版删掉。
func oidcResolveFrontendOrigin(c *app.RequestContext, originParam string) string {
	if o := strings.TrimSpace(string(c.GetHeader("Origin"))); oidcIsHTTPOrigin(o) {
		return oidcNormalizeOrigin(o)
	}
	if p := strings.TrimSpace(originParam); oidcIsHTTPOrigin(p) {
		host := oidcRequestHost(c)
		if oidcHostMatches(p, host) {
			return oidcNormalizeOrigin(p)
		}
		// 攻击者可以把 ?origin=https://evil.com 塞进登录链接让受害者点；
		// 主机名对不上 ⇒ 一律不采纳（对齐原版 open-redirect guard）。
		logx.Warn("OIDC origin 参数与 Host 不匹配，已忽略（开放重定向防护）", "origin", p, "host", host)
	}
	scheme := strings.TrimSpace(string(c.GetHeader("X-Forwarded-Proto")))
	if scheme == "" {
		scheme = "http"
	}
	host := oidcRequestHost(c)
	if host == "" {
		return ""
	}
	return oidcNormalizeOrigin(scheme + "://" + host)
}

// oidcSelectAllowedOrigin 把候选落点夹进 oidcAllowedOrigins 白名单
// （对齐原版 resolveFrontendOrigin 的白名单段 + callback 的白名单校验）。
//
// 规则：
//
//	① 候选精确命中白名单 ⇒ 用它（同源部署的常规路径）；
//	② 否则取白名单里与本次请求 Host 主机名匹配的那一项（原版这里是 HashSet 迭代序「任取一项」，
//	   Go 侧改成确定序，且优先取与本次访问地址一致的那一项）；
//	③ 都没有 ⇒ **拒绝**（fail-closed）。
//
// ⚠️ 与原版的差异（原版第 ③ 步是「任取白名单第一项」继续登录）：
//
//	Go 侧改成拒绝，避免把 JWT 送到一个与本次访问地址无关的域名。
//
// ⚠️ 运维约束（fail-closed 的必然结果，不是本次改动引入的行为）：
//
//	白名单必须包含用户实际访问 Kuboard 的地址（主机名与 Host 头一致），
//	否则 OIDC 登录会被拒绝。原版同样 fail-closed —— OidcStartupValidator 明确宣告
//	「oidcAllowedOrigins 未配置 ⇒ 所有 callback 将被拒绝」。
func oidcSelectAllowedOrigin(allowed []string, candidate, hostHeader string) (string, bool) {
	usable := oidcUsableOrigins(allowed)
	if len(usable) == 0 {
		return "", false
	}
	for _, o := range usable {
		if o == candidate {
			return o, true
		}
	}
	for _, o := range usable {
		if oidcHostMatches(o, hostHeader) {
			return o, true
		}
	}
	return "", false
}

// oidcUsableOrigins 规整白名单：去空白、去尾斜杠、只保留 http(s) 绝对地址。
//
// 为什么过滤非 http(s) 项：落点会被写进 Location 头，非 http(s) 的配置项既不是合法落地页，
// 也多半是配置误填 —— 忽略掉比照单全收安全（与 oidcIsHTTPOrigin 的口径一致）。
func oidcUsableOrigins(allowed []string) []string {
	out := make([]string, 0, len(allowed))
	for _, o := range allowed {
		n := oidcNormalizeOrigin(o)
		if n == "" || !oidcIsHTTPOrigin(n) {
			continue
		}
		out = append(out, n)
	}
	return out
}

// oidcOriginAllowed 判断已落库的落点是否仍在白名单内
// （对齐原版 callback 的 allowed.contains(entry.frontendOrigin()) 校验）。
func oidcOriginAllowed(allowed []string, origin string) bool {
	o := oidcNormalizeOrigin(origin)
	if o == "" {
		return false
	}
	return slices.Contains(oidcUsableOrigins(allowed), o)
}

// oidcMfaDecision 对齐 OidcMfaGatekeeper.Decision。
type oidcMfaDecision int

const (
	// oidcMfaSatisfied：判定通过（本次登录可视为已完成 MFA，或根本没要求 MFA）。
	oidcMfaSatisfied oidcMfaDecision = iota
	// oidcMfaNotSatisfied：判定不通过（amr 缺失 / 不含 MFA factor / requireMfa 时缺 auth_time）。
	oidcMfaNotSatisfied
	// oidcMfaAuthTimeExpired：auth_time 超过 authTimeMaxAgeSeconds（认证太久远，需重新认证）。
	oidcMfaAuthTimeExpired
)

// oidcMfaResult 对齐 OidcMfaGatekeeper.Result。
type oidcMfaResult struct {
	Decision    oidcMfaDecision
	MfaVerified bool
	Reason      string
}

// oidcMfaAmrValues 对齐 OidcMfaGatekeeper.MFA_AMR_VALUES：
// IdP 在 amr 里用来表示「本次登录做了多因子认证」的取值集合（大小写敏感，与原版一致）。
var oidcMfaAmrValues = map[string]bool{
	"mfa": true, "otp": true, "totp": true, "hotp": true,
	"sms": true, "smsn": true, "hwk": true, "x509": true,
}

// oidcMfaConfig 对齐 OidcProviderConfig#effectiveMfa
// （由 OidcProviderRegistry#toTransientProvider 从 ConfigLogin 装配）。
type oidcMfaConfig struct {
	// TrustIdpMfa：是否采信 IdP 的 MFA 声明（= oidcTrustIdpMfa）。
	TrustIdpMfa bool
	// RequireMfa：是否强制要求 MFA（= oidcRequireMfa）。
	RequireMfa bool
	// AcrValuesForMfa：请求 IdP 做 MFA 时用的 acr_values（= oidcAcrValuesForMfa）。
	AcrValuesForMfa string
	// AuthTimeMaxAgeSeconds：auth_time 的最大容忍年龄（秒）；<=0 表示不做时效检查
	// （对齐原版 maxAgeSeconds == null || <=0 时不校验）。
	AuthTimeMaxAgeSeconds int64
}

// oidcEffectiveMfaConfig 从 ConfigLogin 装配 effectiveMfa（逐条对齐原版 toTransientProvider）。
func oidcEffectiveMfaConfig(cfg *sysconf.ConfigLogin) oidcMfaConfig {
	out := oidcMfaConfig{AcrValuesForMfa: "mfa", AuthTimeMaxAgeSeconds: 300}
	if cfg == nil {
		return out
	}
	out.TrustIdpMfa = cfg.OidcTrustIdpMfa
	out.RequireMfa = cfg.OidcRequireMfa
	if acr := strings.TrimSpace(cfg.OidcAcrValuesForMfa); acr != "" {
		out.AcrValuesForMfa = acr
	}
	if cfg.OidcAuthTimeMaxAgeSeconds != nil {
		out.AuthTimeMaxAgeSeconds = *cfg.OidcAuthTimeMaxAgeSeconds
	}
	return out
}

// oidcMfaGatekeeperDecide 对齐 OidcMfaGatekeeper#decide。
//
// 语义（逐条对齐原版）：
//   - trustIdpMfa=false ⇒ 直接放行且 mfaVerified=false（原版：不信 IdP 的 MFA 声明 ⇒ 就不看 amr，
//     但门禁本身不拦截）；
//   - trustIdpMfa=true ⇒ amr 必须存在且含 MFA factor，否则不满足；
//     amr 含 MFA factor 时再看 auth_time：缺失且 requireMfa ⇒ 不满足；缺失且不要求 ⇒ 满足；
//     存在但超过 authTimeMaxAgeSeconds ⇒ 认证过期。
func oidcMfaGatekeeperDecide(claims *oidcClaims, mfaCfg oidcMfaConfig) oidcMfaResult {
	if !mfaCfg.TrustIdpMfa {
		return oidcMfaResult{Decision: oidcMfaSatisfied, MfaVerified: false, Reason: "oidcTrustIdpMfa disabled"}
	}
	var amr []string
	if claims != nil {
		amr = claims.Amr
	}
	if len(amr) == 0 {
		return oidcMfaResult{Decision: oidcMfaNotSatisfied, MfaVerified: false, Reason: "amr claim missing or empty"}
	}
	hasMfaFactor := false
	for _, v := range amr {
		if oidcMfaAmrValues[v] {
			hasMfaFactor = true
			break
		}
	}
	if !hasMfaFactor {
		return oidcMfaResult{
			Decision:    oidcMfaNotSatisfied,
			MfaVerified: false,
			Reason:      "amr lacks MFA factor (amr=" + strings.Join(amr, ",") + ")",
		}
	}
	var authTime *time.Time
	if claims != nil {
		authTime = claims.AuthTime
	}
	if authTime == nil {
		if mfaCfg.RequireMfa {
			return oidcMfaResult{
				Decision:    oidcMfaNotSatisfied,
				MfaVerified: false,
				Reason:      "auth_time claim missing while requireMfa=true",
			}
		}
		return oidcMfaResult{
			Decision:    oidcMfaSatisfied,
			MfaVerified: true,
			Reason:      "amr contains MFA factor, auth_time missing",
		}
	}
	if mfaCfg.AuthTimeMaxAgeSeconds > 0 {
		// 与原版 Duration.between(authTime, now).getSeconds() 同口径（截断取整、负数表示未来时间）。
		elapsed := int64(time.Since(*authTime).Seconds())
		if elapsed > mfaCfg.AuthTimeMaxAgeSeconds {
			return oidcMfaResult{
				Decision:    oidcMfaAuthTimeExpired,
				MfaVerified: false,
				Reason: fmt.Sprintf("auth_time expired (elapsed=%ds > maxAge=%ds)",
					elapsed, mfaCfg.AuthTimeMaxAgeSeconds),
			}
		}
	}
	return oidcMfaResult{
		Decision:    oidcMfaSatisfied,
		MfaVerified: true,
		Reason:      "amr contains MFA factor (amr=" + strings.Join(amr, ",") + ")",
	}
}

// oidcBuildAuthorizationURL 对齐 buildAuthorizationUrl：
// authorization_endpoint?response_type=code&client_id&redirect_uri&scope&state&nonce&code_challenge&code_challenge_method=S256。
//
// acrValues 非空时追加 acr_values（对齐原版：要求 MFA 时把 acrValuesForMfa 传给 IdP，
// 让 IdP 真的去做多因子认证 —— 否则 IdP 不会做 MFA，amr 里也就不会有 MFA factor，
// 门禁只会一直判不通过）。
func oidcBuildAuthorizationURL(authEndpoint, clientID, redirectURI, scope, state, nonce, codeChallenge, acrValues string) string {
	u, err := url.Parse(authEndpoint)
	if err != nil {
		return authEndpoint
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scope)
	q.Set("state", state)
	q.Set("nonce", nonce)
	if acrValues != "" {
		q.Set("acr_values", acrValues)
	}
	if codeChallenge != "" {
		q.Set("code_challenge", codeChallenge)
		q.Set("code_challenge_method", "S256")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// oidcSendOIDCError 发 KuboardResponse 形态的 OIDC 错误（对齐原版抛 KuboardException 的分支）。
func oidcSendOIDCError(c *app.RequestContext, status int, msg string) {
	response.Emit(c, response.Shape{
		Status: status, CT: "application/json", Body: []byte(`{"code":` + strconv.Itoa(status) + `,"message":"` + msg + `","timestamp":"` + response.NowStamp() + `"}`),
		Mode: response.ModeChunked,
	})
}

// oidcCompleteLogin 是 callback/finish 共用的闭环：state → token → 验签 → ensureUser → 签 JWT。
// 返回 (frontendOrigin, accessToken, error)；error 时已自行写响应。
func (s *Services) oidcCompleteLogin(c *app.RequestContext, code, state string, wantRedirect bool) (string, string, error) {
	cfg := s.oidcLoginConfig()
	entry, ok := oidcConsumeState(state)
	if !ok {
		s.oidcSendStateInvalid(c)
		return "", "", errors.New("state_invalid")
	}
	// 白名单校验（对齐原版 callback：allowed 为空 ⇒ 拒绝；落点不在白名单 ⇒ 拒绝）。
	//
	// ⚠️ 失败响应只能回到**白名单内**的地址（对齐原版 redirectLoginError：取 allowed 的第一项；
	//    白名单为空 ⇒ sendError(502)）。绝不能回到 state 里那个 origin —— 它来自请求参数，
	//    一旦回跳过去就等于开放重定向（JWT 会随 Location 一起送到攻击者的域名）。
	allowed := cfg.OidcAllowedOrigins
	if len(allowed) == 0 {
		logx.Warn("OIDC callback 拒绝：oidcAllowedOrigins 未配置（开放重定向防护，无法推断可信的前端落地 origin）")
		s.oidcLoginFailed(c, "oidc_internal_error", wantRedirect)
		return "", "", errors.New("frontend_origin_not_allowed")
	}
	if !oidcOriginAllowed(allowed, entry.FrontendOrigin) {
		logx.Warn("OIDC callback 拒绝：frontendOrigin 不在白名单", "origin", entry.FrontendOrigin, "allowed", allowed)
		s.oidcLoginFailed(c, "oidc_internal_error", wantRedirect)
		return "", "", errors.New("frontend_origin_not_allowed")
	}
	discovery, err := s.oidcDiscover()
	if err != nil {
		if wantRedirect {
			s.oidcRedirectLoginError(c, "oidc_internal_error")
		} else {
			oidcSendOIDCError(c, 503, err.Error())
		}
		return "", "", err
	}
	redirectURI := oidcBuildRedirectURI(c)
	tokens, err := s.oidcExchangeToken(discovery.TokenEndpoint, code, redirectURI, entry.CodeVerifier)
	if err != nil {
		if wantRedirect {
			s.oidcRedirectLoginError(c, "code_exchange_failed")
		} else {
			oidcSendOIDCError(c, 400, "code_exchange_failed")
		}
		return "", "", err
	}
	claims, err := s.oidcVerifyIDToken(tokens.IDToken, entry.Nonce, true, discovery)
	if err != nil {
		if wantRedirect {
			s.oidcRedirectLoginError(c, "id_token_invalid")
		} else {
			oidcSendOIDCError(c, 401, err.Error())
		}
		return "", "", err
	}
	// MFA 门禁（对齐原版 callback/finish：先判 MFA，不满足且 requireMfa ⇒ 不签发 token）。
	// 放在 ensureUser 之前 ⇒ MFA 不过时**连用户行都不会写库**（原版同一顺序）。
	mfaCfg := oidcEffectiveMfaConfig(cfg)
	mfa := oidcMfaGatekeeperDecide(claims, mfaCfg)
	logx.Info("OIDC MFA 门禁判定", "decision", mfa.Decision, "mfaVerified", mfa.MfaVerified, "reason", mfa.Reason)
	if mfa.Decision != oidcMfaSatisfied && mfaCfg.RequireMfa {
		errorCode := "oidc_mfa_required"
		if mfa.Decision == oidcMfaAuthTimeExpired {
			errorCode = "oidc_mfa_stale"
		}
		logx.Warn("OIDC MFA 未通过，拒绝签发令牌", "username", claims.Username, "code", errorCode, "reason", mfa.Reason)
		if wantRedirect {
			s.oidcRedirectLoginError(c, errorCode)
		} else {
			oidcSendOIDCError(c, http.StatusForbidden, errorCode)
		}
		return "", "", errors.New(errorCode)
	}
	user, err := s.oidcEnsureUser(claims)
	if err != nil {
		if wantRedirect {
			s.oidcRedirectLoginError(c, "oidc_internal_error")
		} else {
			oidcSendOIDCError(c, 500, err.Error())
		}
		return "", "", err
	}
	policy := s.Conf.LoadConfigLogin()
	tokenID := newShortUID()
	// mfaVerified 用**门禁判定结果**，不是配置开关 oidcTrustIdpMfa：
	// 原版 createJwtForUser(user, "oidc", timeout, mfaResult.mfaVerified())。
	// 旧实现直接把开关当结论传下去 ⇒ 开关为 true 时任何 IdP 登录都被标成「已做 MFA」。
	// ⚠️ user.Username 可能是 nil（上游占位行 username 为空，靠 backfill 补齐；
	// 若 IdP 没给 preferred_username，backfill 会先返回错误 ⇒ 走不到这里）。
	// 仍旧做空值保护：解引用 nil 会 panic 整个进程。
	tokenUsername := ""
	if user.Username != nil {
		tokenUsername = *user.Username
	}
	token, err := s.issueToken(user.ID, tokenUsername, "oidc", tokenID, mfa.MfaVerified, policy)
	if err != nil {
		if wantRedirect {
			s.oidcRedirectLoginError(c, "oidc_internal_error")
		} else {
			oidcSendOIDCError(c, 500, "签发令牌失败")
		}
		return "", "", err
	}
	// 原版 OidcLoginController#persistSession（callback:161 / finish:206 两处调用）：
	// 签发成功后落一行 OIDC 会话（jti=tokenId），供 silent-refresh 查行、logout 取
	// id_token hint。失败只告警不阻断登录（原版 try/catch 同语义）。
	s.oidcPersistSession(tokenID, user.ID, claims.Subject, claims.Sid, tokens)
	return entry.FrontendOrigin, token, nil
}

// oidcLoginFailed 输出 OIDC 登录失败（对齐原版 redirectLoginError）：
// wantRedirect=true（callback 302 流程）⇒ 302 到白名单首项的 /login?oidcError=<code>；
// wantRedirect=false（finish JSON 流程）⇒ 400 + 错误码。
func (s *Services) oidcLoginFailed(c *app.RequestContext, errorCode string, wantRedirect bool) {
	if wantRedirect {
		s.oidcRedirectLoginError(c, errorCode)
		return
	}
	oidcSendOIDCError(c, http.StatusBadRequest, errorCode)
}

// oidcLoginStartReal 是 login-start 的「已配置」分支：生成 state/nonce/PKCE，存，302 到 IdP。
func (s *Services) oidcLoginStartReal(c *app.RequestContext, originParam string) {
	cfg := s.oidcLoginConfig()
	// 落点白名单（对齐原版 resolveFrontendOrigin 的白名单段 + callback 的白名单校验）。
	//
	// ⚠️ 白名单为空 ⇒ 直接拒绝（fail-closed）。原版在 callback 才拒绝（OidcStartupValidator
	//    宣告「未配置 ⇒ 所有 callback 将被拒绝」），这里提前到 login-start：
	//    省掉一次注定失败的 IdP 往返，且不会把 state 落到不可信的 origin 上。
	allowed := cfg.OidcAllowedOrigins
	candidate := oidcResolveFrontendOrigin(c, originParam)
	frontendOrigin, ok := oidcSelectAllowedOrigin(allowed, candidate, oidcRequestHost(c))
	if !ok {
		logx.Warn("OIDC login-start 拒绝：没有可用的前端落点白名单",
			"candidate", candidate, "allowed", allowed, "host", oidcRequestHost(c))
		s.oidcRedirectLoginError(c, "oidc_internal_error")
		return
	}
	discovery, err := s.oidcDiscover()
	if err != nil {
		oidcSendOIDCError(c, 503, err.Error())
		return
	}
	redirectURI := oidcBuildRedirectURI(c)
	state := oidcGenerateRandomURLSafe(24)
	nonce := oidcGenerateRandomURLSafe(24)
	verifier := oidcGenerateCodeVerifier()
	challenge := oidcCodeChallengeS256(verifier)
	if !oidcStoreState(state, nonce, frontendOrigin, verifier) {
		oidcSendOIDCError(c, http.StatusServiceUnavailable, "OIDC 登录状态暂时无法保存，请稍后重试")
		return
	}
	scope := cfg.OidcScopes
	if scope == "" {
		scope = "openid profile email"
	}
	// 要求 MFA 时把 acr_values 传给 IdP（对齐原版 loginStart：requireMfa || effectiveMfa.isRequireMfa()
	// ⇒ 传 MfaConfig ⇒ buildAuthorizationUrl 追加 acr_values）。
	// 不传的话 IdP 不会做多因子认证，amr 里也就没有 MFA factor，门禁会永远判不通过。
	mfaCfg := oidcEffectiveMfaConfig(cfg)
	requireMfa := mfaCfg.RequireMfa
	if v := strings.TrimSpace(c.Query("requireMfa")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			requireMfa = b
		}
	}
	acrValues := ""
	if requireMfa {
		acrValues = mfaCfg.AcrValuesForMfa
		if !mfaCfg.TrustIdpMfa {
			// 对齐原版 OidcStartupValidator 的告警：不信 IdP 的 MFA 声明 ⇒ 门禁直接放行，
			// requireMfa 实际不会被强制执行。
			logx.Warn("OIDC MFA 配置矛盾：oidcRequireMfa=true 但 oidcTrustIdpMfa=false，门禁将直接放行")
		}
	}
	authURL := oidcBuildAuthorizationURL(discovery.AuthorizationEndpoint, cfg.OidcClientID, redirectURI, scope, state, nonce, challenge, acrValues)
	c.Redirect(http.StatusFound, []byte(authURL))
	c.Abort()
}
