package response

// 业务信封（KuboardResponse）的交付形态与 Vary 口径钉测（43 集群对拍差异 D-7）。
//
// 依据（对照原版 kb-orig v4.3.7.1 实测）：
//	GET/OPTIONS   ⇒ chunked + vary: accept-encoding
//	/api/ 写方法  ⇒ Content-Length + **无 vary**
//	HEAD          ⇒ Content-Length + vary
//
// 修复前本族一律 chunked + vary ⇒ 每个 4xx 业务错误的响应头都与原版不符。
// 变异验证：把 envelopeMode 里的 /api/ 写方法分支去掉（或把 vary 改回恒定），本用例必红。

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func newEnvCtx(method, path string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.SetRequestURI(path)
	return c
}

// TestEnvelopeModeByMethodAndPath 方法/路径族决定交付形态与 Vary。
func TestEnvelopeModeByMethodAndPath(t *testing.T) {
	cases := []struct {
		method, path string
		wantMode     int
		wantVary     string
	}{
		{"GET", "/api/anonymous.kuboard.cn/v4/login-config", ModeChunked, "accept-encoding"},
		{"OPTIONS", "/api/anonexistent.kuboard.cn/v4/x", ModeChunked, "accept-encoding"},
		{"POST", "/api/login.kuboard.cn/v4/login", ModeClose, ""},
		{"PUT", "/api/cluster.kuboard.cn/v4/cluster", ModeClose, ""},
		{"DELETE", "/api/cluster.kuboard.cn/v4/cluster", ModeClose, ""},
		{"HEAD", "/api/anonymous.kuboard.cn/v4/login-config", ModeClose, "accept-encoding"},
		{"GET", "/index.html", ModeChunked, "accept-encoding"},
	}
	for _, tc := range cases {
		mode, vary := envelopeMode(newEnvCtx(tc.method, tc.path))
		if mode != tc.wantMode || vary != tc.wantVary {
			t.Errorf("%s %s ⇒ mode=%d vary=%q，期望 mode=%d vary=%q",
				tc.method, tc.path, mode, vary, tc.wantMode, tc.wantVary)
		}
	}
}

// headerLookup 按**不区分大小写**找头（vary 在线上是小写键，render.go 用 SetCanonical 直存）。
func headerLookup(h interface{ VisitAll(f func(k, v []byte)) }, key string) string {
	var out string
	h.VisitAll(func(k, v []byte) {
		if strings.EqualFold(string(k), key) {
			out = string(v)
		}
	})
	return out
}

// TestFailEnvelopeHeadersOnWriteMethod 写方法上的业务错误信封：Content-Length 交付且无 vary。
func TestFailEnvelopeHeadersOnWriteMethod(t *testing.T) {
	c := newEnvCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	Fail(c, http.StatusUnauthorized, "用户名或密码错误")

	if got := headerLookup(&c.Response.Header, "vary"); got != "" {
		t.Fatalf("写方法的业务信封不应带 vary，实际 %q", got)
	}
	// Content-Length 由网络层写出时才落头 ⇒ 这里断言体已就位（ModeClose 走
	// SetBody，体在内存里；ModeChunked 走 SetBodyStream ⇒ 写出时给 TE: chunked）。
	// 交付形态本身由 TestEnvelopeModeByMethodAndPath 钉住。
	if len(c.Response.Body()) == 0 {
		t.Fatal("写方法的业务信封应有响应体")
	}
}

// TestOKEnvelopeHeadersOnGet GET 的业务信封：chunked + vary。
func TestOKEnvelopeHeadersOnGet(t *testing.T) {
	c := newEnvCtx(http.MethodGet, "/api/anonymous.kuboard.cn/v4/login-config")
	OK(c, map[string]string{"k": "v"})

	if got := headerLookup(&c.Response.Header, "vary"); got != "accept-encoding" {
		t.Fatalf("GET 的业务信封 vary = %q，期望 accept-encoding", got)
	}
	if len(c.Response.Body()) == 0 {
		t.Fatal("GET 的业务信封应有响应体")
	}
}
