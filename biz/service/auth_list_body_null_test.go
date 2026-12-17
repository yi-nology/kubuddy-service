package service

import (
	"net/http"
	"testing"
)

// TestAuthListBodyRejectsNull 顶层 JSON null ⇒ 不可读（400 Failed to read request），
// 与 [] 区分（[] 仍是合法空列表）。2026-12-17 43 双侧实测（user-group / group-role）。
func TestAuthListBodyRejectsNull(t *testing.T) {
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
	fixJSONBody(c, "null")
	if _, ok := authListBody(c); ok {
		t.Fatal("body=null 应判不可读")
	}
	c2 := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
	fixJSONBody(c2, "[]")
	arr, ok := authListBody(c2)
	if !ok || len(arr) != 0 {
		t.Fatalf("body=[] 应为合法空列表，got ok=%v len=%d", ok, len(arr))
	}
}
