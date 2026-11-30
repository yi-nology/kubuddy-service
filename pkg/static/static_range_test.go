package static

import (
	"net/http"
	"os"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// staticRangeCtx 造一个带 Range/Method 的请求上下文。
func staticRangeCtx(method, rng string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.SetRequestURI("/assets/app.js")
	if rng != "" {
		c.Request.Header.Set("Range", rng)
	}
	return c
}

// TestStaticRange 钉住单段 Range 的解析语义（对齐 Spring HttpRange 单段行为）：
// 可满足 ⇒ 206 + 切片 + Content-Range；不可满足 ⇒ 416 + bytes */size；
// 语法无效 / 多段 / 非 GET ⇒ 忽略（调用方按 200 全量）。
func TestStaticRange(t *testing.T) {
	data := []byte("0123456789") // size=10
	cases := []struct {
		name    string
		method  string
		rng     string
		handled bool
		status  int
		body    string
		cr      string
	}{
		{"无 Range 头", "GET", "", false, 0, "", ""},
		{"普通段", "GET", "bytes=0-4", true, http.StatusPartialContent, "01234", "bytes 0-4/10"},
		{"开区间到尾", "GET", "bytes=5-", true, http.StatusPartialContent, "56789", "bytes 5-9/10"},
		{"后缀段", "GET", "bytes=-3", true, http.StatusPartialContent, "789", "bytes 7-9/10"},
		{"后缀超长取全量", "GET", "bytes=-20", true, http.StatusPartialContent, "0123456789", "bytes 0-9/10"},
		{"end 越界夹取", "GET", "bytes=8-20", true, http.StatusPartialContent, "89", "bytes 8-9/10"},
		{"start 越界 416", "GET", "bytes=10-", true, http.StatusRequestedRangeNotSatisfiable, "", "bytes */10"},
		{"start 超大 416", "GET", "bytes=99-100", true, http.StatusRequestedRangeNotSatisfiable, "", "bytes */10"},
		{"后缀 0 不可满足", "GET", "bytes=-0", true, http.StatusRequestedRangeNotSatisfiable, "", "bytes */10"},
		{"start>end 无效忽略", "GET", "bytes=5-3", false, 0, "", ""},
		{"非数字无效忽略", "GET", "bytes=a-b", false, 0, "", ""},
		{"未知范围单位忽略", "GET", "items=0-4", false, 0, "", ""},
		{"多段不产 multipart 忽略", "GET", "bytes=0-1,5-6", false, 0, "", ""},
		{"POST 不产部分体", "POST", "bytes=0-4", false, 0, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := staticRangeCtx(tc.method, tc.rng)
			status, body, cr, handled := staticRange(c, data)
			if handled != tc.handled {
				t.Fatalf("handled = %v, 期望 %v", handled, tc.handled)
			}
			if !tc.handled {
				return
			}
			if status != tc.status {
				t.Errorf("status = %d, 期望 %d", status, tc.status)
			}
			if tc.status == http.StatusPartialContent && string(body) != tc.body {
				t.Errorf("body = %q, 期望 %q", body, tc.body)
			}
			if cr != tc.cr {
				t.Errorf("Content-Range = %q, 期望 %q", cr, tc.cr)
			}
		})
	}
}

// TestStaticRangeEmptyFile 空文件的任何合法 Range 均不可满足（RFC7233）。
func TestStaticRangeEmptyFile(t *testing.T) {
	c := staticRangeCtx("GET", "bytes=0-")
	status, _, cr, handled := staticRange(c, nil)
	if !handled || status != http.StatusRequestedRangeNotSatisfiable || cr != "bytes */0" {
		t.Errorf("空文件 Range: handled=%v status=%d cr=%q", handled, status, cr)
	}
}

// TestStaticNotModified 钉住 If-Modified-Since 判定（秒级截断）。
func TestStaticNotModified(t *testing.T) {
	fi, err := os.Stat("static_range_test.go")
	if err != nil {
		t.Fatalf("stat 失败: %v", err)
	}
	lm := fi.ModTime().UTC().Format(http.TimeFormat)

	c := app.NewContext(0)
	if staticNotModified(c, fi) {
		t.Error("无 If-Modified-Since ⇒ 不应判 304")
	}
	c.Request.Header.Set("If-Modified-Since", lm)
	if !staticNotModified(c, fi) {
		t.Error("IMS == mtime ⇒ 应判 304（原版秒级截断语义）")
	}
	c.Request.Header.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT")
	if staticNotModified(c, fi) {
		t.Error("IMS 早于 mtime ⇒ 不应判 304")
	}
	c.Request.Header.Set("If-Modified-Since", "not-a-date")
	if staticNotModified(c, fi) {
		t.Error("非法 IMS ⇒ 忽略，不应判 304")
	}
}
