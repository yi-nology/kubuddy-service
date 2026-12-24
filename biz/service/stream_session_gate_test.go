package service

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestStreamSessionGate 钉住 #112：19095 流面的会话生命周期闸必须同时拦
// 1) StaleLogin 踢出（单会话模式下旧 tokenID）；2) kb_jwt_blacklist 吊销；
// 3) 账号禁用；4) 正常会话放行。
func TestStreamSessionGate(t *testing.T) {
	dsn := fmt.Sprintf("file:streamgate_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableUser{}, &db.TableJwtBlacklist{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	now := time.Now()
	mkUser := func(id, username, status, tokenID string) {
		u := username
		if err := d.Create(&db.TableUser{
			ID: id, Username: &u, Source: "dao", Status: status,
			LastLoginTokenID: &tokenID, CreateTime: now, UpdateTime: now,
		}).Error; err != nil {
			t.Fatalf("写入用户失败: %v", err)
		}
	}
	mkUser("u-stale", "stale", "enabled", "token-new")
	mkUser("u-disabled", "disabled", "disabled", "token-d")
	mkUser("u-ok", "ok", "enabled", "token-ok")
	mkUser("u-revoked", "revoked", "enabled", "token-r")
	if err := d.Create(&db.TableJwtBlacklist{
		JTI: "token-r", UserID: "u-revoked", ExpiresAt: now.Add(time.Hour),
	}).Error; err != nil {
		t.Fatalf("写入黑名单失败: %v", err)
	}
	s := &Services{DB: d}

	if code, msg := s.checkStreamSessionGate("u-stale", "stale", "dao", "token-old"); code != http.StatusUnauthorized {
		t.Errorf("StaleLogin 应被拒（401），实际 code=%d msg=%s", code, msg)
	}
	if code, msg := s.checkStreamSessionGate("u-disabled", "disabled", "dao", "token-d"); code != http.StatusUnauthorized {
		t.Errorf("禁用账号应被拒（401），实际 code=%d msg=%s", code, msg)
	}
	if code, msg := s.checkStreamSessionGate("u-revoked", "revoked", "dao", "token-r"); code != http.StatusUnauthorized || msg != "JWT token has been revoked" {
		t.Errorf("黑名单令牌应被拒（401 revoked），实际 code=%d msg=%s", code, msg)
	}
	if code, msg := s.checkStreamSessionGate("u-ok", "ok", "dao", "token-ok"); code != 0 {
		t.Errorf("正常会话应放行，实际 code=%d msg=%s", code, msg)
	}
}
