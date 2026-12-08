package service

// accessState / accessStateDetail 的口径固化（2026-12-08 在 30896 用真实账号实测）。
//
//	locked（password_lock_count ≥ 上限且在锁定窗口内）
//	  > expired（user_expiry_date 已过）
//	  > passwordExpired（password_expiry_date 已过）
//	  > enabled
//
// detail 只在非 enabled 时出现；锁定态带 failedAttempts / maxAttempts / lockUntil。

import (
	"fmt"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

func newAccessStateServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:accessstate_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableSystemConfig{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Conf: sysconf.New(d)}
}

func ptr[T any](v T) *T { return &v }

func TestAuthAccessStateOf(t *testing.T) {
	s := newAccessStateServices(t)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	enabled := "enabled"
	future := now.Add(24 * time.Hour)
	past := now.Add(-24 * time.Hour)

	t.Run("健康", func(t *testing.T) {
		state, detail := s.authAccessStateOf(&db.TableUser{
			Status:             enabled,
			PasswordExpiryDate: &future,
			UserExpiryDate:     &future,
		}, now)
		if state != "enabled" || detail != nil {
			t.Fatalf("state=%q detail=%v", state, detail)
		}
	})

	t.Run("锁定：锁计数达上限且在窗口内", func(t *testing.T) {
		lockTime := now.Add(-10 * time.Minute)
		state, detail := s.authAccessStateOf(&db.TableUser{
			Status:            enabled,
			PasswordLockCount: ptr(5),
			PasswordLockTime:  &lockTime,
		}, now)
		if state != "locked" || detail == nil {
			t.Fatalf("state=%q detail=%v", state, detail)
		}
		if v, _ := detail.Get("failedAttempts"); v != 5 {
			t.Fatalf("failedAttempts=%v", v)
		}
		if v, _ := detail.Get("maxAttempts"); v != int32(5) {
			t.Fatalf("maxAttempts=%v", v)
		}
		if _, ok := detail.Get("lockUntil"); !ok {
			t.Fatal("缺少 lockUntil")
		}
	})

	t.Run("锁定窗口已过 ⇒ 不算锁定", func(t *testing.T) {
		lockTime := now.Add(-6 * time.Hour)
		state, _ := s.authAccessStateOf(&db.TableUser{
			Status:            enabled,
			PasswordLockCount: ptr(5),
			PasswordLockTime:  &lockTime,
		}, now)
		if state != "enabled" {
			t.Fatalf("state=%q", state)
		}
	})

	t.Run("账号到期优先于密码到期", func(t *testing.T) {
		state, detail := s.authAccessStateOf(&db.TableUser{
			Status:             enabled,
			PasswordExpiryDate: &past,
			UserExpiryDate:     &past,
		}, now)
		if state != "expired" || detail == nil {
			t.Fatalf("state=%q", state)
		}
		if _, ok := detail.Get("expiredAt"); !ok {
			t.Fatal("缺少 expiredAt")
		}
	})

	t.Run("密码到期", func(t *testing.T) {
		state, detail := s.authAccessStateOf(&db.TableUser{
			Status:             enabled,
			PasswordExpiryDate: &past,
		}, now)
		if state != "passwordExpired" || detail == nil {
			t.Fatalf("state=%q", state)
		}
		if _, ok := detail.Get("passwordExpiredAt"); !ok {
			t.Fatal("缺少 passwordExpiredAt")
		}
	})
}
