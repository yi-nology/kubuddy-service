package middleware

import (
	"context"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// Auth 解析并校验请求携带的令牌，把已认证用户放进 context。
//
// 支持两种凭证（对应原实现 KuboardBearerTokenResolver）：
//  1. Authorization: Bearer <JWT>
//  2. Authorization: Bearer <API Key>（kb_u_key_secret）
//
// 未携带凭证时：对需要认证的路径返回 401（原版 CustomBearerTokenAuthenticationEntryPoint
// 的文案 "Full authentication is required to access this resource"），
// 其余路径放行。
type Auth struct {
	keys *auth.KeyManager
	db   *gorm.DB
}

// NewAuth 创建认证中间件。
func NewAuth(keys *auth.KeyManager, d *gorm.DB) *Auth {
	return &Auth{keys: keys, db: d}
}

// Handler 返回处理器。
//
// ⚠️ 认证/授权/401 形态已由 middleware.Contract（契约预检闸）统一接管
// （对齐黄金矩阵 819 例）；这里只做令牌黑名单检查并把用户写进 context。
func (a *Auth) Handler() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		// /mcp 由**自己的**认证过滤器处理（原版 McpAuthenticationFilter 只认
		// API Key <AK>.<SK>，JWT 一律拒绝）。通用 Bearer/JWT 解析在这里会把
		// AK.SK 误判为畸形 JWT ⇒ 401，必须放行。
		if isMcp(string(c.Request.URI().Path())) {
			c.Next(ctx)
			return
		}
		token := auth.BearerToken(string(c.GetHeader("Authorization")))
		if token == "" {
			c.Next(ctx)
			return
		}
		// 机器凭据路径：Contract 闸已用 <AK>.<SK> 完成认证并把用户写进 ctx。
		// 这里绝不能拿 AK 当 JWT 再解析一次（必然失败 ⇒ 会误出 401 invalid_token）。
		if v, ok := c.Get(accessKeyIDKey); ok && v != nil {
			c.Next(ctx)
			return
		}
		var claims *auth.Claims
		if v, ok := c.Get("kb-jwt-claims"); ok && v != nil {
			// Contract 已对同一 token 完成解析（同 keys 同入参 ⇒ 同结果），
			// 复用免掉第二次 RSA 验签；理论兜底分支保留原行为。
			claims = v.(*auth.Claims)
		} else {
			var err error
			claims, err = a.parse(token)
			if err != nil {
				// 畸形令牌已被 Contract 拦下；到此为「格式合法但校验失败」，
				// 按原 Spring Bearer 系 invalid_token 形态（401 + 长 WA）。
				response.Emit(c, response.Shape{
					Status: 401, CT: ctJSONLower,
					Extra: [][2]string{{"WWW-Authenticate", `Bearer error="invalid_token", error_description="An error occurred while attempting to decode the Jwt: Invalid token", error_uri="https://tools.ietf.org/html/rfc6750#section-3.1"`}},
					Body:  kubuddyMsg(401, "An error occurred while attempting to decode the Jwt: Invalid token"),
					Mode:  response.ModeClose,
				})
				c.Abort()
				return
			}
		}
		if a.blacklisted(claims.ID) {
			// 对齐原版 JwtBlacklistFilter（JwtBlacklistFilter.java:34-36）：
			// 过滤器次序 AuthorizationFilter → JwtBlacklistFilter →
			// KuboardUserAuthHeaderFilter ⇒ 该 401 **无 WWW-Authenticate**、
			// **无 Kb-Auth-Time**（auth header 过滤器在它之后，压根没跑），
			// 但保留安全 6 头（HeaderWriterFilter 在其之前）；
			// 体是三键 JSON（无 timestamp），CT application/json;charset=UTF-8。
			// ⚠️ 矩阵盲区：探针显式跳过 logout（会拉黑 token）⇒ 该分支无黄金样本，
			// 交付形态按源码逐字段对齐（TE 取与 entry point 同族的 close）。
			response.Emit(c, response.Shape{
				Status: 401, CT: "application/json;charset=UTF-8",
				Body: []byte("{\"success\":false,\"error\":\"JWT_REVOKED\",\"message\":\"JWT token has been revoked\"}"),
				Mode: response.ModeClose,
			})
			c.Response.Header.Del("Kb-Auth-Time")
			c.Abort()
			return
		}
		u := &auth.User{
			ID:          claims.Subject,
			Username:    claims.Username,
			Source:      claims.Source,
			MFAVerified: claims.MFAVerified,
			TokenID:     claims.ID,
			RemoteIP:    c.ClientIP(),
		}
		ctx = auth.WithUser(ctx, u)
		c.Next(ctx)
	}
}

// parse 解析 JWT。
//
// 对齐 orig：普通 API 路径无 API Key 回退（orig 对 AK.SK 打普通 API 一律 401
// Malformed/Invalid token——AK.SK 仅 MCP 过滤器组认）。旧的 byAPIKey 回退
// （`WHERE secret=? AND status='enabled'`）因 status 真值是 'active' 而从未命中，
// 行为上等价于无回退；此处显式删除以防未来误启用。
func (a *Auth) parse(token string) (*auth.Claims, error) {
	keys, err := a.keys.Keys()
	if err != nil {
		return nil, err
	}
	return keys.Parse(token)
}

// （ISSUE-055 订正 2026-11-23：原版 logout **从不写黑名单**——LogoutFilter 排在
// BearerTokenAuthenticationFilter 之前，KuboardLogoutHandler 拿不到
// JwtAuthenticationToken ⇒ 落进源码的 else 分支跳过撤销。故本文件不再有写入点；
// 读侧 blacklisted 保留，与原版 JwtBlacklistFilter 同样存在但恒查不到行。）

// blacklisted 判断令牌是否已被登出（kb_jwt_blacklist）。
func (a *Auth) blacklisted(jti string) bool {
	if jti == "" {
		return false
	}
	var n int64
	if err := a.db.Model(&db.TableJwtBlacklist{}).
		Where("jti = ? AND expires_at > ?", jti, time.Now()).Count(&n).Error; err != nil {
		logx.Warn("查询令牌黑名单失败", "err", err)
		return false
	}
	return n > 0
}
