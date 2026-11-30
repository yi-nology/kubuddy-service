package auth

import (
	"context"
	"time"
)

// UserSource 是用户来源（对应 kb_u_user.source 与 JWT 的 source 声明）。
const (
	// SourceDAO 本地账号库。
	SourceDAO = "dao"
	// SourceOIDC OIDC 单点登录。
	SourceOIDC = "oidc"
	// SourceWebhook Webhook  provisioning。
	SourceWebhook = "webhook"
)

// User 是已认证用户。
type User struct {
	ID       string
	Username string
	Source   string
	// MFAVerified 表示本次会话是否已通过 MFA 校验。
	MFAVerified bool
	// TokenID 是本次请求携带的令牌 ID。
	TokenID string
	// RemoteIP 是发起请求的来源 IP。
	RemoteIP string
	// AuthTime 是服务端下发的签名时间戳（响应头 Kb-Auth-Time 的组成部分）。
	AuthTime string
}

// ctxKey 是 context 键类型，避免与其它包冲突。
type ctxKey struct{}

var userKey ctxKey

// WithUser 把用户写入 context。
func WithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, userKey, u)
}

// FromContext 取出已认证用户；未认证时返回 nil。
func FromContext(ctx context.Context) *User {
	u, _ := ctx.Value(userKey).(*User)
	return u
}

// SignHex 计算 HMAC-SHA256 十六进制签名。
//
// 对应原实现 cn.kuboard.utils.KbHmacSigner.signHex。
func SignHex(data, secret string) string {
	return hmacSHA256Hex(data, secret)
}

// ConstantTimeEqualsHex 常量时间比较两个十六进制串（防时序攻击）。
func ConstantTimeEqualsHex(a, b string) bool {
	return constantTimeEqualsHex(a, b)
}

// AuthTimeHeader 是响应头名：服务端下发签名时间戳，前端回带后由服务端校验。
const AuthTimeHeader = "Kb-Auth-Time"

// AuthTimeExpire 是签名时间戳的有效窗口。
const AuthTimeExpire = 5 * time.Minute
