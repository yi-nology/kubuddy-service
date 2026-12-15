package service

import (
	"errors"
	"fmt"
	"testing"
)

// ISSUE-155：受限集群的 RBAC 拒绝（401/403）识别口径。
//
// 只有 apiserver 返回的 401/403 才降级日志；其它状态码、传输层错误、非状态错误
// 必须继续走 WARN，避免把真实故障静音。
func TestApiserverDeniedStatus(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantDenied bool
	}{
		{"nil", nil, 0, false},
		{"403", &apiserverStatusError{status: 403, path: "/api/v1/secrets"}, 403, true},
		{"401", &apiserverStatusError{status: 401, path: "/api"}, 401, true},
		{"403 经 noRetryError 包装", noRetryError{&apiserverStatusError{status: 403}}, 403, true},
		{"500 不降级", &apiserverStatusError{status: 500}, 500, false},
		{"404 不降级", &apiserverStatusError{status: 404}, 404, false},
		{"传输层错误", errors.New("dial tcp: i/o timeout"), 0, false},
		{"二次包装", fmt.Errorf("wrap: %w", &apiserverStatusError{status: 403}), 403, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, denied := apiserverDeniedStatus(tc.err)
			if denied != tc.wantDenied || (denied && st != tc.wantStatus) {
				t.Fatalf("apiserverDeniedStatus(%v) = (%d,%v), want (%d,%v)", tc.err, st, denied, tc.wantStatus, tc.wantDenied)
			}
		})
	}
}
