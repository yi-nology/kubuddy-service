package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// gzip 测试矩阵：触发条件 + 每一条排除语义（ISSUE-048 语义要求 1/2）。
//
// 交付形态两种都钉：
//   - 缓冲体（static/ModeCL 的 SetBody）；
//   - 流式 chunked（API/ModeChunked 的 SetBodyStream(-1)）——未压缩时必须
//     保持流形态，否则写出时 TE: chunked 会漂移成 CL（819 契约会红）。

type gzipCase struct {
	name string

	// 请求侧
	method  string // 空 = GET
	accept  string // Accept-Encoding 值；空串 = 不发该头
	rangHdr string // Range 请求头（配合 206 用）

	// 响应侧（下游 handler 写入）
	status int // 0 = 200
	ct     string
	body   []byte
	stream bool   // true = SetBodyStream(-1) 交付（模拟 ModeChunked）
	ce     string // 预置 Content-Encoding
	cr     string // 预置 Content-Range
	etag   string // 预置 ETag
	vary   string // 预置 Vary（单行）
}

// bigJSON 生成结构化可压缩内容，长度精确到字节。
func bigJSON(n int) []byte {
	prefix := []byte("{\"data\":[\"")
	var b bytes.Buffer
	b.Write(prefix)
	for b.Len() < n-20 {
		b.WriteString("item-0123456789,")
	}
	b.WriteString("\"]}")
	out := b.Bytes()
	if len(out) < n {
		out = append(out, bytes.Repeat([]byte("x"), n-len(out))...)
	}
	return out[:n]
}

func runGzipCase(t *testing.T, tc gzipCase) *app.RequestContext {
	t.Helper()
	c := app.NewContext(0)
	method := tc.method
	if method == "" {
		method = "GET"
	}
	c.Request.SetMethod(method)
	c.Request.SetRequestURI("/probe")
	if tc.accept != "" {
		c.Request.Header.Set("Accept-Encoding", tc.accept)
	}
	if tc.rangHdr != "" {
		c.Request.Header.Set("Range", tc.rangHdr)
	}

	nexted := false
	c.SetHandlers(app.HandlersChain{
		Gzip(),
		func(ctx context.Context, rc *app.RequestContext) {
			nexted = true
			h := &rc.Response.Header
			status := tc.status
			if status == 0 {
				status = 200
			}
			h.SetStatusCode(status)
			if tc.ct != "" {
				h.Set("Content-Type", tc.ct)
			} else {
				// 对齐 render.go Emit 的空 CT 形态：Hertz 默认会补
				// text/plain，必须关掉默认值才是「真无 Content-Type」。
				h.Del("Content-Type")
				h.SetNoDefaultContentType(true)
			}
			if tc.ce != "" {
				h.SetContentEncoding(tc.ce)
			}
			if tc.cr != "" {
				h.Set("Content-Range", tc.cr)
			}
			if tc.etag != "" {
				h.Set("ETag", tc.etag)
			}
			if tc.vary != "" {
				h.SetCanonical([]byte("vary"), []byte(tc.vary))
			}
			if tc.stream {
				rc.Response.SetBodyStream(bytes.NewReader(tc.body), -1)
			} else {
				rc.Response.SetBody(tc.body)
			}
		},
	})
	c.Handlers()[0](context.Background(), c)
	if !nexted {
		t.Fatal("Gzip 必须放行到下游 handler")
	}
	return c
}

// varyLines 收集全部 Vary 行的值（键大小写不敏感；render.go 直存小写 "vary"，
// PeekAll 的 bytes.Equal 会漏，必须走 VisitAll）。
func varyLines(c *app.RequestContext) []string {
	var out []string
	c.Response.Header.VisitAll(func(key, value []byte) {
		if strings.EqualFold(string(key), "Vary") {
			out = append(out, string(value))
		}
	})
	return out
}

// varyAECcount 统计所有 Vary 行里 accept-encoding token 的出现次数。
func varyAECcount(c *app.RequestContext) int {
	n := 0
	for _, line := range varyLines(c) {
		for tok := range strings.SplitSeq(line, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "Accept-Encoding") {
				n++
			}
		}
	}
	return n
}

// assertUncompressed 断言响应完全未被触碰（头、体、交付形态）。
func assertUncompressed(t *testing.T, c *app.RequestContext, tc gzipCase) {
	t.Helper()
	// 先断言流形态——Body() 会把流排干，顺序不能反。
	if tc.stream {
		if !c.Response.IsBodyStream() {
			t.Error("流式响应被排干成缓冲体 => TE: chunked 会漂移成 CL")
		}
		if cl := c.Response.Header.ContentLength(); cl != -1 {
			t.Errorf("流式响应 ContentLength=%d, 期望 -1(chunked)", cl)
		}
	}
	if v := string(c.Response.Header.Peek("Content-Encoding")); v != tc.ce {
		t.Errorf("Content-Encoding = %q, 期望保持 %q", v, tc.ce)
	}
	if !bytes.Equal(c.Response.Body(), tc.body) {
		t.Errorf("body 被改动: len=%d, 期望 %d", len(c.Response.Body()), len(tc.body))
	}
	if ae := varyAECcount(c); ae != 0 {
		t.Errorf("未压缩时 Vary 中不应有 accept-encoding, 实际 %d 次", ae)
	}
}

// assertCompressed 断言压缩生效：头修正 + 体可还原 + Vary 不重复。
func assertCompressed(t *testing.T, c *app.RequestContext, tc gzipCase) {
	t.Helper()
	if v := string(c.Response.Header.Peek("Content-Encoding")); v != "gzip" {
		t.Fatalf("Content-Encoding = %q, 期望 gzip", v)
	}
	raw := c.Response.Body()
	if len(raw) >= len(tc.body) {
		t.Errorf("压缩后 %d 字节未小于原文 %d 字节", len(raw), len(tc.body))
	}
	// Content-Length 必须等于压缩后长度
	if cl := c.Response.Header.ContentLength(); cl != len(raw) {
		t.Errorf("Content-Length = %d, 期望压缩后长度 %d", cl, len(raw))
	}
	// chunked 预设必须被删（压缩交付改走 CL）
	if te := string(c.Response.Header.Peek("Transfer-Encoding")); te != "" {
		t.Errorf("压缩后不应保留 Transfer-Encoding, 实际 %q", te)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("解压: %v", err)
	}
	_ = zr.Close()
	if !bytes.Equal(plain, tc.body) {
		t.Errorf("解压后与明文不一致: got %d 字节, 期望 %d", len(plain), len(tc.body))
	}
	if ae := varyAECcount(c); ae != 1 {
		t.Errorf("Vary 中 accept-encoding 出现 %d 次, 期望恰 1 次", ae)
	}
}

func TestGzipTrigger(t *testing.T) {
	cases := []gzipCase{
		{
			name: "触发-json带charset后缀-6000B", accept: "gzip",
			ct: "application/json;charset=UTF-8", body: bigJSON(6000),
		},
		{
			name: "触发-html-5120B边界", accept: "gzip",
			ct: "text/html; charset=utf-8", body: bigJSON(5120),
		},
		{
			name: "触发-大小写不敏感GZIP", accept: "GZIP",
			ct: "text/css", body: bigJSON(6000),
		},
		{
			name: "触发-带其他编码并列", accept: "br, gzip;q=0.9, *;q=1",
			ct: "text/plain", body: bigJSON(6000),
		},
		{
			name: "触发-极小q值仍接受", accept: "gzip;q=0.001",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "触发-流式chunked交付", accept: "gzip", stream: true,
			ct: "application/json;charset=UTF-8", body: bigJSON(7000),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := runGzipCase(t, tc)
			assertCompressed(t, c, tc)
		})
	}
}

func TestGzipExclusions(t *testing.T) {
	cases := []gzipCase{
		{
			name: "排除-客户端没发Accept-Encoding",
			ct:   "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-只发identity", accept: "identity",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-gzip;q=0明确拒绝", accept: "gzip;q=0",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-星号q=0", accept: "*;q=0",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			// Tomcat AcceptEncoding.parse 保留 * token，但 useCompression 只匹配
			// 字面 "gzip" ⇒ * 不展开（ProbeGzip 实测不压）。原断言「触发」已按
			// 实测推翻迁入本表。
			name: "排除-通配星号不展开", accept: "*",
			ct: "application/javascript", body: bigJSON(6000),
		},
		{
			name: "排除-gzip;q=0优先于并列的星号", accept: "*;q=1, gzip;q=0",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-体5119字节小于5KB", accept: "gzip",
			ct: "application/json", body: bigJSON(5119),
		},
		{
			name: "排除-流式体5119保持chunked", accept: "gzip", stream: true,
			ct: "application/json", body: bigJSON(5119),
		},
		{
			// HEAD 本身不再排除（活体测点②）：本例体 <5KB 才不压。
			name: "排除-HEAD小体", method: "HEAD", accept: "gzip",
			ct: "text/html", body: bigJSON(100),
		},
		{
			name: "排除-204", status: 204, accept: "gzip",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-304", status: 304, accept: "gzip",
			ct: "text/html", body: bigJSON(6000),
		},
		{
			name: "排除-SSE的text-event-stream", accept: "gzip",
			ct: "text/event-stream", body: bigJSON(6000),
		},
		{
			name: "排除-Range请求的206", accept: "gzip", status: 206,
			rangHdr: "bytes=0-100", cr: "bytes 0-100/6000",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-回了Content-Range但状态200", accept: "gzip",
			cr: "bytes 0-100/6000",
			ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-已带Content-Encoding", accept: "gzip",
			ce: "br", ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-mime不在列表-image-svg", accept: "gzip",
			ct: "image/svg+xml", body: bigJSON(6000),
		},
		{
			name: "排除-mime不在列表-application-xml", accept: "gzip",
			ct: "application/xml", body: bigJSON(6000),
		},
		{
			name: "排除-渲染层空CT形态", accept: "gzip",
			ct: "", body: bigJSON(6000),
		},
		{
			name: "排除-强ETag", accept: "gzip",
			etag: "\"abc123\"", ct: "application/json", body: bigJSON(6000),
		},
		{
			name: "排除-1xx状态", status: 101, accept: "gzip",
			ct: "application/json", body: bigJSON(6000),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := runGzipCase(t, tc)
			assertUncompressed(t, c, tc)
		})
	}
}

func TestGzipVary(t *testing.T) {
	t.Run("已有vary含accept-encoding则不重复", func(t *testing.T) {
		tc := gzipCase{
			name: "api形态", accept: "gzip", ct: "application/json",
			body: bigJSON(6000), vary: "accept-encoding",
		}
		c := runGzipCase(t, tc)
		assertCompressed(t, c, tc)
		lines := varyLines(c)
		if len(lines) != 1 || !strings.EqualFold(lines[0], "accept-encoding") {
			t.Errorf("Vary 行 = %q, 期望只有原有 1 行 accept-encoding", lines)
		}
	})
	t.Run("已有CORS行Vary则追加一行", func(t *testing.T) {
		tc := gzipCase{
			name: "静态形态", accept: "gzip", ct: "text/html",
			body: bigJSON(6000), vary: "Origin",
		}
		c := runGzipCase(t, tc)
		assertCompressed(t, c, tc)
		lines := varyLines(c)
		if len(lines) != 2 {
			t.Fatalf("Vary 行 = %q, 期望 Origin + Accept-Encoding 两行", lines)
		}
		if lines[0] != "Origin" {
			t.Errorf("既有 Vary 值被改动: %q", lines[0])
		}
		if !strings.EqualFold(lines[1], "Accept-Encoding") {
			t.Errorf("追加行 = %q, 期望 Accept-Encoding", lines[1])
		}
	})
	t.Run("未压缩时Vary保持原样", func(t *testing.T) {
		tc := gzipCase{
			name: "identity客户端", accept: "identity", ct: "text/html",
			body: bigJSON(6000), vary: "Origin",
		}
		c := runGzipCase(t, tc)
		assertUncompressed(t, c, tc)
		if got := varyAECcount(c); got != 0 {
			t.Errorf("未压缩不应追加 accept-encoding, 实际 %d 次", got)
		}
	})
}

// TestGzipWeakETagCompresses 钉住弱 ETag 不受强 ETag 排除规则影响。
func TestGzipWeakETagCompresses(t *testing.T) {
	tc := gzipCase{
		name: "弱ETag可压", accept: "gzip", etag: "W/\"xyz\"",
		ct: "application/json", body: bigJSON(6000),
	}
	c := runGzipCase(t, tc)
	assertCompressed(t, c, tc)
}

// TestAcceptsGzipDirect 直测解析器边界（Tomcat10.1.53 实测口径，见
// gzip_tomcat_q_test.go 的 ProbeGzip 向量表）。
func TestAcceptsGzipDirect(t *testing.T) {
	cases := []struct {
		in   []string
		want bool
	}{
		{nil, false},
		{[]string{""}, false},
		{[]string{"identity"}, false},
		{[]string{"gzip"}, true},
		{[]string{"GZIP"}, true},
		{[]string{" gzip ; q=0.5 "}, true},
		{[]string{"gzip;q=0"}, false},
		{[]string{"gzip;q=0.0"}, false},
		{[]string{"*"}, false}, // 「*」不展开：Tomcat 只匹配字面 gzip（实测）
		{[]string{"*;q=0"}, false},
		{[]string{"deflate"}, false},
		{[]string{"deflate, gzip"}, true},
		{[]string{"gzip;q=2"}, false},   // 越界 q ⇒ readWeight 判 0（实测）
		{[]string{"gzip;q=abc"}, false}, // 畸形 q ⇒ 0.0 丢弃该 token（未证实①实测收口）
		{[]string{"br", "gzip"}, true},  // 多行头
		{[]string{"x-gzip"}, false},     // 非 RFC token 不认（同 Tomcat AcceptEncoding）
	}
	for _, tc := range cases {
		var vals [][]byte
		for _, s := range tc.in {
			vals = append(vals, []byte(s))
		}
		if got := acceptsGzip(vals); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, 期望 %v", tc.in, got, tc.want)
		}
	}
}
