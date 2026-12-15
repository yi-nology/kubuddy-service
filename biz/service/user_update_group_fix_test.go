package service

// UserController.updateUser 的**校验分组**回归（ISSUE-121 第 3 条的后半段）。
//
// 上游真相源：UserController.java:116 是
//
//	@PutMapping({"/{uid}"})
//	public KuboardResponse<String> updateUser(@PathVariable("uid") String uid,
//	    @Valid @RequestBody KuboardUser user) {
//
// —— **@Valid 不带 groups** ⇒ 只用 Default 组；而 KuboardUserSpec 的 4 条 @NotNull
// 全在 KuboardUserValidationGroups.OnCreate 组（KuboardUserSpec.java:11-46）⇒
// Default 组不生效 ⇒ 缺 spec / spec 为空对象 / 未知键都**不算违规**，请求要进方法体，
// 再撞 KbAssert.MetadataUid（400「请求路径中的 uid 与请求报文体中的 .metadata.uid
// 字段不匹配」）。
//
// ⚠️ 修复前复刻端用的是 authCheckUserBody（Default + OnCreate 两组，对应上游 createUser
// 的 @Validated({Default, OnCreate})）⇒ {"spec":{}} / {} 被提前打成 400
// ProblemDetail「Invalid request content.」⇒ 与原版**响应体不同**。
//
// 实测（2026-12-14，原版 :30895 vs 复刻 :30893，uid 取不存在的 00000009999）：
//
//	{"spec":{}} / {}  ⇒ 原版「请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配」
//	                    复刻（修复前）「Invalid request content.」
//	{"metadata":null} ⇒ 两侧同为「Invalid request content.」（Default 组违规，无差异）
import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/auth"
	pkauth "github.com/yi-nology/kubuddy-service/pkg/auth"
)

// TestUpdateUserDefaultGroupReachesMethodBody 钉住「Default 组不校验 spec 字段」：
// 这两种请求体都必须**进方法体** ⇒ 400（uid 归属校验），而不是绑定层 400。
func TestUpdateUserDefaultGroupReachesMethodBody(t *testing.T) {
	s := newLoginTestServices(t)
	ctx := pkauth.WithUser(context.Background(), &pkauth.User{ID: "00000000001", Username: "admin"})
	for _, body := range []string{"{}", "{\"spec\":{}}"} {
		c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/users/00000009999")
		fixJSONBody(c, body)
		s.updateUser(ctx, c, &auth.UserControllerUpdateUserReq{UID: "00000009999"})
		if got := c.Response.StatusCode(); got != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400 (body=%s)", body, got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), "请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配") {
			t.Fatalf("body=%s 响应不是「进方法体后的 uid 归属校验」文案: %s", body, c.Response.Body())
		}
	}
}

// TestUpdateUserDefaultGroupNullStillInvalid 钉住 Default 组仍然生效的一面：
// metadata / spec / status 显式 null ⇒ KuboardObject 的 @NotNull ⇒ 400 ProblemDetail。
func TestUpdateUserDefaultGroupNullStillInvalid(t *testing.T) {
	s := newLoginTestServices(t)
	ctx := pkauth.WithUser(context.Background(), &pkauth.User{ID: "00000000001", Username: "admin"})
	for _, body := range []string{"{\"metadata\":null}", "{\"spec\":null}", "{\"status\":null}"} {
		c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/users/00000009999")
		fixJSONBody(c, body)
		s.updateUser(ctx, c, &auth.UserControllerUpdateUserReq{UID: "00000009999"})
		if got := c.Response.StatusCode(); got != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400 (body=%s)", body, got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), "Invalid request content.") {
			t.Fatalf("body=%s 响应不是 ProblemDetail: %s", body, c.Response.Body())
		}
	}
}

// TestUpdateUserUnreadableBody 钉住 Jackson 层仍先于一切：不可解析 ⇒ "Failed to read request"。
func TestUpdateUserUnreadableBody(t *testing.T) {
	s := newLoginTestServices(t)
	ctx := pkauth.WithUser(context.Background(), &pkauth.User{ID: "00000000001", Username: "admin"})
	for _, body := range []string{"null", "[]", "{\"metadata\":1}"} {
		c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/users/00000009999")
		fixJSONBody(c, body)
		s.updateUser(ctx, c, &auth.UserControllerUpdateUserReq{UID: "00000009999"})
		if got := c.Response.StatusCode(); got != http.StatusBadRequest {
			t.Fatalf("body=%s status=%d, want 400 (body=%s)", body, got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), "Failed to read request") {
			t.Fatalf("body=%s 响应不是 Jackson 层错误: %s", body, c.Response.Body())
		}
	}
}
