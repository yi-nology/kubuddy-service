package service

// 审计脱敏对 JSON null body 的健壮性钉测（43 集群对拍差异 D-2 的伴生缺陷）。
//
// 现象：body 是 JSON `null` 时 json.Unmarshal 不报错但 obj 仍为 nil ⇒
// auditBodies 写 obj["password"] 直接 panic（assignment to entry in nil map）。
// 审计中间件跑在 handler **之前** ⇒ 请求在到达登录端点判定前就变成 500
// （恢复中间件的 KuboardResponse 形状），与原版的白标 500 不一致。
//
// 变异验证：把 audit_write.go 里的 `&& obj != nil` 去掉，本用例必红（panic）。

import (
	"net/http"
	"strings"
	"testing"
)

// TestAuditBodiesNullBodyNoPanic JSON null body 不得 panic，且请求体原样保留。
func TestAuditBodiesNullBodyNoPanic(t *testing.T) {
	s := newLoginTestServices(t)
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	c.Request.SetBody([]byte("null"))
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("JSON null body 触发 panic：%v", r)
		}
	}()

	reqBody, _ := s.auditBodies(c, "/api/login.kuboard.cn/v4/login", "", "", "", "")
	if string(reqBody) != "null" {
		t.Fatalf("请求体 = %q，期望原样保留 null（没有 password 可脱敏）", string(reqBody))
	}
}

// TestAuditBodiesRedactsPassword 正常 JSON 对象仍要脱敏 password（回归）。
func TestAuditBodiesRedactsPassword(t *testing.T) {
	s := newLoginTestServices(t)
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	c.Request.SetBody([]byte(`{"username":"admin","password":"c2VjcmV0"}`))
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))

	reqBody, _ := s.auditBodies(c, "/api/login.kuboard.cn/v4/login", "", "", "", "")
	if !strings.Contains(string(reqBody), "<encrpyted>") { //nolint:misspell // 对齐原版 typo 占位串
		t.Fatalf("password 未脱敏：%s", string(reqBody))
	}
}
