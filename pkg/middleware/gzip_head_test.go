package middleware

import (
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// HEAD ≥5KB：活体实测（2026-11-23，orig_live_e2e 测点②）推翻「VOID 过滤器⇒
// HEAD 不压」的源码推断——原版对 ≥5KB 静态照样挂 Content-Encoding: gzip
// （body=0、无 CL、无 TE；identity 对照有 CL 无 CE）。静态 HEAD 的中间件时刻
// 体是满的（pkg/static 走 c.Data），体长即资源大小 ⇒ 复用体长闸；挂 CE 后
// 清体防 hertz 写出时按原体回填 CL。
func TestGzipHeadEligibleSetsEncoding(t *testing.T) {
	c := app.NewContext(0)
	c.Request.SetMethod("HEAD")
	c.Request.SetRequestURI("/assets/big.js")
	c.Request.Header.Set("Accept-Encoding", "gzip")
	c.Response.Header.SetStatusCode(200)
	c.Response.Header.Set("Content-Type", "application/javascript")
	c.Response.SetBody([]byte(strings.Repeat("x", 6000)))

	gzipIfEligible(c)

	if got := string(c.Response.Header.Peek("Content-Encoding")); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if v := c.Response.Header.Peek("Content-Length"); len(v) != 0 {
		t.Fatalf("HEAD+gzip 中间件后应无 CL, got %q", v)
	}
	if v := c.Response.Header.Peek("Transfer-Encoding"); len(v) != 0 {
		t.Fatalf("不应有 TE: %q", v)
	}
	vary := strings.ToLower(string(c.Response.Header.Peek("Vary")))
	if !strings.Contains(vary, "accept-encoding") {
		t.Fatalf("Vary 缺 accept-encoding: %q", vary)
	}
	if n := len(c.Response.Body()); n != 0 {
		t.Fatalf("挂 CE 后应清体（防写出回填 CL）, got %d", n)
	}
}

// HEAD 小体（<5KB）：体长门槛不满足 ⇒ 不压、体保留（identity 形态不变）。
func TestGzipHeadSmallBodySkips(t *testing.T) {
	c := app.NewContext(0)
	c.Request.SetMethod("HEAD")
	c.Request.SetRequestURI("/index.html")
	c.Request.Header.Set("Accept-Encoding", "gzip")
	c.Response.Header.SetStatusCode(200)
	c.Response.Header.Set("Content-Type", "text/html")
	body := []byte(strings.Repeat("y", 2285))
	c.Response.SetBody(body)

	gzipIfEligible(c)

	if v := c.Response.Header.Peek("Content-Encoding"); len(v) != 0 {
		t.Fatalf("<5KB 的 HEAD 不应压缩, got CE=%q", v)
	}
	if n := len(c.Response.Body()); n != 2285 {
		t.Fatalf("体应原样保留, got %d", n)
	}
}
