package auth

// API Key 双态解析（ISSUE-013 双轨统一）。
//
// 原版语义（KuboardBearerTokenResolver + KuboardAccessKeyAuthenticationManager 单套）：
// Bearer 既可能是 JWT 也可能是 `<AK>.<SK>` API Key；AK 走 id 索引查询，
// SK 常量时间比较，过期拒绝。修复记录：旧普通路径
// `WHERE secret=? AND status='enabled'` 双重失效（status 真值是 'active'，
// 且 DB 等值查询非常量时间）⇒ 普通 HTTP 路径的 API Key 认证从未工作过。

import (
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ResolveAccessKey 按 `<AK>.<SK>` 解析 API Key；命中返回用户。
// 未命中（格式不对/查无/秘钥不符/过期）返回 false。
func ResolveAccessKey(d *gorm.DB, token string) (*User, bool) {
	if d == nil {
		return nil, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, false
	}
	key, secret := parts[0], parts[1]
	var row db.TableUserKeySecret
	if err := d.Where("id = ? AND status = ?", key, "active").First(&row).Error; err != nil {
		return nil, false
	}
	if !ConstantTimeEqualsHex(row.Secret, secret) {
		return nil, false
	}
	if row.ExpiryDate != nil && row.ExpiryDate.Before(time.Now()) {
		return nil, false
	}
	var user db.TableUser
	if err := d.Where("id = ?", row.KBUserID).First(&user).Error; err != nil {
		return nil, false
	}
	username := ""
	if user.Username != nil {
		username = *user.Username
	}
	return &User{ID: user.ID, Username: username, Source: row.UserSource}, true
}
