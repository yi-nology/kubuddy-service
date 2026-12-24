package service

import (
	"net/http"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// checkStreamSessionGate 在 19095 流面（exec / logstream / SSE / audit-events）上
// 补齐与主端口一致的会话生命周期判定（#112）：
//   - kb_jwt_blacklist 命中（OIDC 背通道登出等吊销路径写入）⇒ 401 JWT_REVOKED；
//   - auth.CheckAuthority（StaleLogin 踢出 / 账号禁用或过期 / 用户行缺失）⇒ 401。
//
// 返回状态码 0 表示放行；否则返回应回给客户端的状态码与文案。
// 与主端口中间件同口径：黑名单查询出错按未拉黑处理（fail-open）。
func (s *Services) checkStreamSessionGate(userID, username, userSource, tokenID string) (int, string) {
	if s == nil || s.DB == nil || userID == "" {
		return 0, ""
	}
	if tokenID != "" && s.jwtBlacklisted(tokenID) {
		return http.StatusUnauthorized, "JWT token has been revoked"
	}
	u := &auth.User{ID: userID, Username: username, Source: userSource, TokenID: tokenID}
	if err := auth.CheckAuthority(s.DB, u); err != nil {
		return http.StatusUnauthorized, err.Error()
	}
	return 0, ""
}

// jwtBlacklisted 判断 jti 是否在 kb_jwt_blacklist 中且未过期。
func (s *Services) jwtBlacklisted(jti string) bool {
	if jti == "" {
		return false
	}
	var n int64
	if err := s.DB.Model(&db.TableJwtBlacklist{}).
		Where("jti = ? AND expires_at > ?", jti, time.Now()).Count(&n).Error; err != nil {
		return false
	}
	return n > 0
}
