// Package auth 实现 Kuboard 的令牌签发与校验。
//
// 原实现：cn.kuboard.login.LoginService + cn.kuboard.security.encoder.DelegateJwtEncoder
//
// 签发表面委托 oekit/authx/jwt（原 kitx/jwt；matrix 决策 U2）：GenerateKeyPair /
// ParsePrivateKey / ParsePublicKey / Issue 四处委托，PEM 错误文案与 kitx 逐字一致，
// Issue 经 WithIssuedAt 透传签发时刻（#64）、iat/exp 同钟源，等价性由
// jwt_test.go 固化（claims 全链路 / omitempty 条件 / header 只含 alg / TTL 边界）。
//
// Parse 保本地（golang-jwt）：其错误文案「令牌无效: <原因>」会进入 401 响应体
// （响应可见），换底层解析器必然改变 <原因> 文本，违反「不改接口返回值」硬约束。
// 上游迁移需以差分验证 401 文案逐字一致为前置条件。
//
// JWT 契约（必须与原前端/原服务互通）：
//
//	alg   = RS256
//	iss   = "self"
//	sub   = 用户 ID
//	jti   = 令牌 ID（同时写入 kb_u_user.last_login_token_id）
//	exp   = iat + sessionTimeoutMinutes*60 + 300
//	un    = 用户名
//	source= 用户来源（dao / oidc / webhook …）
//	mfaVerified = true（仅当已完成 MFA 校验）
//
// 密钥来自系统配置 kb_system_config 中的 ConfigAuthToken：
//
//	jwtTokenPrivateKey / jwtTokenPublicKey（RSA PEM）
package auth

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	authxjwt "github.com/oekit/authx/jwt"
)

// Claims 是 Kuboard 的 JWT 载荷。
type Claims struct {
	jwt.RegisteredClaims
	Username    string `json:"un,omitempty"`
	Source      string `json:"source,omitempty"`
	MFAVerified bool   `json:"mfaVerified,omitempty"`
}

// Issuer 与原实现一致。
const Issuer = "self"

// TokenTTLBuffer 与原实现一致：会话超时之外再放宽 300 秒。
const TokenTTLBuffer = 300 * time.Second

// DefaultTokenTTL 是 API Key 换来的令牌有效期（与默认会话超时一致）。
const DefaultTokenTTL = 120 * time.Minute

// ErrInvalidToken 表示令牌无法解析或校验失败。
var ErrInvalidToken = errors.New("令牌无效")

// KeyPair 持有 RS256 的密钥对。
type KeyPair struct {
	Private *rsa.PrivateKey
	Public  *rsa.PublicKey
}

// ParsePrivateKey 解析 PEM 私钥（PKCS#1 / PKCS#8；委托 authx/jwt，错误文案逐字一致）。
func ParsePrivateKey(pemText string) (*rsa.PrivateKey, error) {
	return authxjwt.ParsePrivateKey([]byte(pemText))
}

// ParsePublicKey 解析 PEM 公钥（PKIX / PKCS#1），也接受证书（委托 authx/jwt）。
func ParsePublicKey(pemText string) (*rsa.PublicKey, error) {
	return authxjwt.ParsePublicKey([]byte(pemText))
}

// GenerateKeyPair 生成一对新的 RSA 密钥（首次部署时自举用；委托 authx/jwt，
// PEM 形态 PKCS#1 私钥 + PKIX 公钥与原实现一致，bits<2048 按 2048 处理）。
func GenerateKeyPair(bits int) (privatePEM, publicPEM string, err error) {
	kp, err := authxjwt.GenerateKeyPair(bits)
	if err != nil {
		return "", "", err
	}
	return authxjwt.MarshalKeyPairPEM(kp)
}

// Issue 签发令牌（委托 authx/jwt 的 RS256 Sign——header 只含 {"alg":"RS256"} 不带 typ，
// 与原 Nimbus 形态一致；业务声明条件式平铺，等价于原 struct omitempty）。
//
// tokenID 即响应里的 tokenId（原实现 KbUid.generateShortUid 12 位短 uid）；
// now 经 WithIssuedAt 显式注入（iat/exp 同钟源）；exp = iat + sessionTimeout + 缓冲。
func (kp *KeyPair) Issue(userID, username, source, tokenID string, mfaVerified bool, sessionTimeout time.Duration, now time.Time) (string, error) {
	opts := []authxjwt.SignOption{
		authxjwt.WithIssuer(Issuer),
		authxjwt.WithSubject(userID),
		authxjwt.WithJTI(tokenID),
		authxjwt.WithIssuedAt(now),
		authxjwt.WithTTL(sessionTimeout + TokenTTLBuffer),
	}
	if username != "" {
		opts = append(opts, authxjwt.WithClaim("un", username))
	}
	if source != "" {
		opts = append(opts, authxjwt.WithClaim("source", source))
	}
	if mfaVerified {
		opts = append(opts, authxjwt.WithClaim("mfaVerified", true))
	}
	return authxjwt.Sign(&authxjwt.KeyPair{Private: kp.Private, Public: kp.Public}, opts...)
}

// Parse 解析并校验令牌（签名 + 有效期 + issuer）。
func (kp *KeyPair) Parse(token string) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("签名算法不是 RSA: %v", t.Header["alg"])
		}
		return kp.Public, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}), jwt.WithIssuer(Issuer))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	return claims, nil
}

// BearerToken 从 Authorization 头里取出 Bearer 令牌。
func BearerToken(authHeader string) string {
	if authHeader == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(authHeader) > len(prefix) && strings.EqualFold(authHeader[:len(prefix)], prefix) {
		return strings.TrimSpace(authHeader[len(prefix):])
	}
	return ""
}
