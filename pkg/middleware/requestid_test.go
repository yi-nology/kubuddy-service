package middleware

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// TestSanitizeRequestID 钉住 MdcFilter.sanitizeMdcValue 的语义：
// 剥 CR/LF/NUL，超过 200 字符截断（Java 按 char ⇒ Go 按 rune）。
func TestSanitizeRequestID(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"原样", "abc-123", "abc-123"},
		{"剥 CR/LF", "a\r\nb\nc", "abc"},
		{"剥 NUL", "a\x00b", "ab"},
		{"连续段整体删", "a\r\n\r\nb", "ab"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeRequestID(tc.in); got != tc.want {
				t.Errorf("sanitizeRequestID(%q) = %q, 期望 %q", tc.in, got, tc.want)
			}
		})
	}
	// 超长截断：250 个 rune → 200
	long := strings.Repeat("中", 250)
	got := sanitizeRequestID(long)
	if n := len([]rune(got)); n != 200 {
		t.Errorf("超长截断后 rune 数 = %d, 期望 200", n)
	}
}

// TestRequestIDEcho 钉住回显语义（对齐 MdcFilter.processFactChain:73-78）：
// 客户端带了就回显（sanitize 后），缺省才生成。
func TestRequestIDEcho(t *testing.T) {
	cases := []struct {
		name  string
		input string // "" = 不带该头
		want  string // "" = 生成的12位 hex
	}{
		{"带合法值-原样回显", "my-rid-01", "my-rid-01"},
		{"带脏值-剥控制字符", "evil\r\nrid", "evilrid"},
		{"缺省-生成", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := app.NewContext(0)
			c.Request.SetRequestURI("/")
			if tc.input != "" {
				c.Request.Header.Set(RequestIDHeader, tc.input)
			}
			c.SetHandlers(app.HandlersChain{
				RequestID(),
				func(ctx context.Context, rc *app.RequestContext) {},
			})
			c.Handlers()[0](context.Background(), c)

			v, ok := c.Get(RequestIDHeader)
			if !ok {
				t.Fatal("RequestID 中间件应把值放进 KV")
			}
			got, _ := v.(string)
			if tc.want != "" {
				if got != tc.want {
					t.Errorf("rid = %q, 期望回显 %q", got, tc.want)
				}
				return
			}
			// 生成路径：12 位小写 hex（黄金 Kb-Request-Id 实测形状）
			if len(got) != 12 {
				t.Errorf("生成的 rid = %q, 期望 12 位", got)
			}
			for _, r := range got {
				isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')
				if !isHex {
					t.Errorf("生成的 rid 含非 hex 字符: %q", got)
					break
				}
			}
		})
	}
}
