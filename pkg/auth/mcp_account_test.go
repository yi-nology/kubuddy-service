package auth

// MCP 面账号状态闸的钉测。
//
// 背景：MCP 用 API Key 认证，不经 HTTP 契约闸 ⇒ 「被禁用 / 已过期账号仍可
// 全量调用 MCP 工具」曾是真实缺口。CheckMCPAccountStatus 只判两项（不含
// StaleLogin，也不把「用户行缺失」当拒绝——API Key 认证阶段已保证行存在，
// 单测夹具里则常常没有行）。断言口径是**具体返回值**，不是「没报错」。

import (
	"errors"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestCheckMCPAccountStatus(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(time.Hour)

	cases := []struct {
		name    string
		row     *db.TableUser // nil ⇒ 不落库（模拟「行不存在」）
		wantErr error
	}{
		{
			name:    "enabled 且未过期 ⇒ 放行",
			row:     &db.TableUser{ID: "u1", Source: "dao", Status: "enabled", UserExpiryDate: &future},
			wantErr: nil,
		},
		{
			name:    "disabled ⇒ AccountDisabled",
			row:     &db.TableUser{ID: "u1", Source: "dao", Status: "disabled"},
			wantErr: ErrAccountDisabled,
		},
		{
			name:    "status 非 enabled（如 locked）⇒ AccountExpired",
			row:     &db.TableUser{ID: "u1", Source: "dao", Status: "locked"},
			wantErr: ErrAccountExpired,
		},
		{
			name:    "user_expiry_date 已过 ⇒ AccountExpired",
			row:     &db.TableUser{ID: "u1", Source: "dao", Status: "enabled", UserExpiryDate: &past},
			wantErr: ErrAccountExpired,
		},
		{
			name:    "行不存在 ⇒ 放行（API Key 认证阶段已保证行存在）",
			row:     nil,
			wantErr: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newAuthorityTestDB(t)
			if tc.row != nil {
				if err := d.Create(tc.row).Error; err != nil {
					t.Fatalf("落库失败: %v", err)
				}
			}
			err := CheckMCPAccountStatus(d, &User{ID: "u1", Username: "u1", Source: "dao"})
			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("期望放行，实到 %v", err)
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Fatalf("期望 %v，实到 %v", tc.wantErr, err)
			}
		})
	}
}

// TestCheckMCPAccountStatusNilSafe 钉住 nil 入参不 panic
// （Services 可能以结构体字面量构造，DB/用户都可能为 nil）。
func TestCheckMCPAccountStatusNilSafe(t *testing.T) {
	if err := CheckMCPAccountStatus(nil, nil); err != nil {
		t.Errorf("nil 入参应放行: %v", err)
	}
	d := newAuthorityTestDB(t)
	if err := CheckMCPAccountStatus(d, nil); err != nil {
		t.Errorf("nil 用户应放行: %v", err)
	}
}
