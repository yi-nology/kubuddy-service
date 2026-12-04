package service

// LoginController.updateUserProfile 的**校验分组**回归（ISSUE-121 第 3 条）。
//
// 上游真相源：LoginController.java:129 是 `@Valid @RequestBody KuboardUser`（**不带
// groups**）⇒ 只用 Default 组；而 KuboardUserSpec 的 4 条 @NotNull 全在
// KuboardUserValidationGroups.OnCreate 组（KuboardUserSpec.java:11-46）⇒ Default 组
// 只校验 KuboardObject 的 metadata / spec / status 三条 @NotNull（KuboardObject.java:9-15）。
//
// ⇒ 缺 spec、spec 为空对象、未知键都不算违规，请求要进方法体再撞 uid 归属校验（403）。
// 复用 createUser 的 Default+OnCreate 口径会让这些体全部退回 400（原缺陷形态）。
//
// 上游实测（10.10.10.20:30896，2026-12-04）：
//   {} / {"__probe__":true} / {"spec":{}} / {"metadata":{}} ⇒ 403「只能修改当前登录用户自己的个人信息」
//   {"metadata":null} / {"spec":null} / {"status":null}     ⇒ 400 ProblemDetail "Invalid request content."

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// TestUpdateUserProfileDefaultGroupForbidden 钉住「Default 组不校验 spec 字段」：
// 这四种请求体都必须进方法体 ⇒ 403，而不是绑定层 400。
func TestUpdateUserProfileDefaultGroupForbidden(t *testing.T) {
	s := newLoginTestServices(t)
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "00000000001", Username: "admin"})
	bodies := []string{`{}`, `{"__probe__":true}`, `{"spec":{}}`, `{"metadata":{}}`}
	for _, body := range bodies {
		c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-update-profile")
		fixJSONBody(c, body)
		s.updateUserProfile(ctx, c, &login.LoginControllerUpdateUserProfileReq{})
		if got := c.Response.StatusCode(); got != http.StatusForbidden {
			t.Fatalf("body=%s status=%d, want 403 (body=%s)", body, got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), "只能修改当前登录用户自己的个人信息") {
			t.Fatalf("body=%s 响应缺 403 文案: %s", body, c.Response.Body())
		}
	}
}

// TestUpdateUserProfileDefaultGroupNullStillInvalid 钉住 Default 组仍然生效的一面：
// metadata / spec / status 显式 null ⇒ KuboardObject 的 @NotNull ⇒ 400 ProblemDetail。
func TestUpdateUserProfileDefaultGroupNullStillInvalid(t *testing.T) {
	s := newLoginTestServices(t)
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "00000000001", Username: "admin"})
	for _, body := range []string{`{"metadata":null}`, `{"spec":null}`, `{"status":null}`} {
		c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-update-profile")
		fixJSONBody(c, body)
		s.updateUserProfile(ctx, c, &login.LoginControllerUpdateUserProfileReq{})
		if got := c.Response.StatusCode(); got != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400 (body=%s)", body, got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), "Invalid request content.") {
			t.Fatalf("body=%s 响应不是 ProblemDetail: %s", body, c.Response.Body())
		}
	}
}

// TestUpdateUserProfileUnreadableBody 钉住 Jackson 层仍先于一切：不可解析 ⇒ "Failed to read request"。
func TestUpdateUserProfileUnreadableBody(t *testing.T) {
	s := newLoginTestServices(t)
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "00000000001", Username: "admin"})
	for _, body := range []string{`null`, `[]`, `{"metadata":1}`} {
		c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-update-profile")
		fixJSONBody(c, body)
		s.updateUserProfile(ctx, c, &login.LoginControllerUpdateUserProfileReq{})
		if got := c.Response.StatusCode(); got != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400 (body=%s)", body, got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), "Failed to read request") {
			t.Fatalf("body=%s 响应不是 Jackson 层错误: %s", body, c.Response.Body())
		}
	}
}
