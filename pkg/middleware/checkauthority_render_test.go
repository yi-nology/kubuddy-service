package middleware

import (
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// CheckAuthority 拒绝的两族渲染（ISSUE-050 收口）：
//   - missing-row（KbAssert ⇒ KuboardException，非 AccessDenied）⇒ 500 白标
//     （chain/filter 位容器错误派发，与分析器同族）；
//   - [StaleLogin]/[AccountExpired]（AccessDeniedException）⇒ 401 + body code 403。
func TestRenderCheckAuthorityError(t *testing.T) {
	newCtx := func() *app.RequestContext {
		c := app.NewContext(0)
		c.Request.SetMethod("GET")
		c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster")
		return c
	}
	const p = "/api/cluster.kuboard.cn/v4/cluster"

	t.Run("missing-row ⇒ 500 白标且不带原始文案与 at", func(t *testing.T) {
		c := newCtx()
		renderCheckAuthorityError(c, p, &auth.UserRowMissingError{UserID: "u-gone"})
		if got := c.Response.StatusCode(); got != 500 {
			t.Fatalf("status=%d want 500", got)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "\"status\":500") || !strings.Contains(body, "Internal Server Error") {
			t.Fatalf("非白标体: %s", body)
		}
		if strings.Contains(body, "不能根据用户 ID") {
			t.Fatalf("白标不应带原始文案: %s", body)
		}
		if v := c.Response.Header.Peek("Kb-Auth-Time"); len(v) != 0 {
			t.Fatalf("拒绝响应不应带 at: %s", v)
		}
	})

	t.Run("StaleLogin ⇒ 401 + body code 403 + ctJSONLower", func(t *testing.T) {
		c := newCtx()
		renderCheckAuthorityError(c, p, auth.ErrStaleLogin)
		if got := c.Response.StatusCode(); got != 401 {
			t.Fatalf("status=%d want 401", got)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "\"code\":403") {
			t.Fatalf("体 code 应为 403: %s", body)
		}
		if !strings.Contains(body, "[StaleLogin]") {
			t.Fatalf("体应含踢出文案: %s", body)
		}
		if ct := string(c.Response.Header.Peek("Content-Type")); ct != "application/json;charset=utf-8" {
			t.Fatalf("CT=%q", ct)
		}
	})

	t.Run("AccountExpired 同族 401+403", func(t *testing.T) {
		c := newCtx()
		renderCheckAuthorityError(c, p, auth.ErrAccountExpired)
		if got := c.Response.StatusCode(); got != 401 {
			t.Fatalf("status=%d want 401", got)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "\"code\":403") || !strings.Contains(body, "[AccountExpired]") {
			t.Fatalf("体异常: %s", body)
		}
	})
}
