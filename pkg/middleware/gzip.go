// gzip 响应压缩中间件 —— ISSUE-048：原版（内嵌 Tomcat）开启 compression，
// Go 复刻侧此前恒明文。
//
// 原版配置（kuboard-v4-source/server/src/main/resources/application.yaml:62-65）：
//
//	compression.enabled=true、min-response-size=5KB、
//	mime-types=text/html,text/xml,text/plain,text/css,text/javascript,
//	          application/javascript,application/json
//
// 判定语义逐条对齐 apache/tomcat 源码 CompressionConfig.useCompression：
//   - 已带 Content-Encoding（非 identity）⇒ 不压（防二次压缩）；
//   - 长度 < min-response-size ⇒ 不压；
//   - Content-Type 属 7 种 mime；
//   - 206 / 带 Content-Range ⇒ 不压（Range 分片的字节语义不可被压缩破坏）；
//   - 强 ETag（非 W/ 前缀）⇒ 不压（压缩后字节变化会让强校验失效）；
//   - Accept-Encoding 解析：仅当显式列出 gzip（忽略大小写）且 q>0 才压；
//     「*」不展开、畸形/越界 q 按 0 丢弃该 token（Tomcat10.1.53 实测，见 acceptsGzip）。
//
// 204/304：原版 Http11Processor.prepareResponse 挂 VOID 过滤器（无实体 ⇒ 不压）。
// HEAD：**不按 VOID 排除**——活体实测（2026-11-23 orig_live 测点②）原版对 ≥5KB
// 静态 HEAD 照样挂 Content-Encoding: gzip（VOID 只跳过实体字节，不挡编码头）；
// 本实现以体长为门槛（静态 HEAD 中间件时刻体是满的）并挂 CE 后清体（防写出
// 回填 CL，活体观察 HEAD+gzip 无 CL）。另注意 Contract 的 precheck/spaPreflight
// 对 HEAD 是**闸内自伺服后 Abort**（不经 Gzip 中间件），两处已就地补跑
// gzipIfEligible。
package middleware

import (
	"bytes"
	"compress/gzip"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol"
)

// gzipMinSize 对齐原版 compression.min-response-size: 5KB。
const gzipMinSize = 5120

// gzipMimeTypes 对齐原版 mime-types 的 7 种（application.yaml:63-64）。
var gzipMimeTypes = []string{
	"text/html", "text/xml", "text/plain", "text/css",
	"text/javascript", "application/javascript", "application/json",
}

// Gzip 返回 gzip 响应压缩中间件。
//
// 挂载位置（main.go）：紧跟 Contract 之后、业务 handler 之前——本中间件的
// c.Next 包住 Auth/审计/静态/路由，后置压缩在业务响应全部成型后执行；
// 而 Hertz 的响应头序列化发生在整条链跑完之后（http1/resp/response.go 的
// Write，按最终 body 长度回填 Content-Length），此时改 CL/编码一定有效。
//
// 契约零影响的前提：819 例黄金矩阵的客户端只发 identity（不接受 gzip）⇒
// 第一道闸（Accept-Encoding）即返回，body 与头一个字节都不碰。
func Gzip() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		// 后置判定：业务 handler 返回后才有完整响应可检查。
		// 被上游 c.Abort 短路的请求不会走到这里（Hertz Abort 直接把链下标
		// 置为 AbortIndex，见 pkg/app/context.go:1085）——短路体均为固定小
		// JSON 或 problem+json（不在 7-mime 列表），无实际可压对象被漏掉。
		c.Next(ctx)
		gzipIfEligible(c)
	}
}

// gzipIfEligible 在全部判据通过时把响应体换成 gzip 并修正响应头。
func gzipIfEligible(c *app.RequestContext) {
	h := &c.Response.Header

	// 请求侧闸：Accept-Encoding 不含 gzip ⇒ 不压。
	// 黄金矩阵的 urllib 请求自带 identity ⇒ 恒在此返回，契约逐字节不变。
	if !acceptsGzip(c.Request.Header.PeekAll("Accept-Encoding")) {
		return
	}
	status := c.Response.StatusCode()
	// 1xx/204/304 无实体；206 是 Range 分片——压缩会破坏 Content-Range 语义
	// （Tomcat useCompression:351 同款：status==206 || Content-Range != null）。
	if status < 200 || status == 204 || status == 304 || status == 206 {
		return
	}
	// 已带 Content-Encoding ⇒ 不二次压缩（Tomcat noCompressionEncodings 集合）。
	if len(h.Peek("Content-Encoding")) > 0 {
		return
	}
	// Content-Range 与 206 同义排除（Handler 忽略 Range 但回了分片头的兜底）。
	if len(h.Peek("Content-Range")) > 0 {
		return
	}
	// mime 闸：7 种之外一律不压——text/event-stream（SSE）天然被挡住，
	// 也因此**不会**去排干长连接的流式 body。
	if !compressibleMime(string(h.Peek("Content-Type"))) {
		return
	}
	// 强 ETag 不压（Tomcat useCompression:340-346：压缩后字节变化，
	// 强校验值不再对应原始表示）；弱 ETag（W/ 前缀）可压。
	if etag := string(h.Peek("ETag")); etag != "" && !strings.HasPrefix(etag, "W/") {
		return
	}

	// 走到这里才允许动 body。流式响应（ModeChunked 的 SetBodyStream(-1)）
	// 会被 Body() 排干进内存；若未达 5KB 必须原样恢复成同形 chunked 流，
	// 否则写出时会从 Transfer-Encoding: chunked 漂移成 CL 交付（契约对打变红）。
	wasStream := c.Response.IsBodyStream()
	body := c.Response.Body()
	if len(body) < gzipMinSize {
		if wasStream {
			c.Response.SetBodyStream(bytes.NewReader(body), -1)
		}
		return
	}

	// HEAD（活体实测 2026-11-23，orig_live_e2e 测点②，推翻此前「VOID 过滤器⇒
	// HEAD 不压」的源码推断）：原版对 ≥5KB 静态照样挂 Content-Encoding: gzip——
	// VOID 只跳过实体字节，不挡编码头；活体观察 HEAD+gzip 响应**无 CL、无 TE**
	//（identity 对照有 CL、无 CE）。静态 HEAD 在本中间件时刻体是满的
	//（pkg/static 走 c.Data，CL 由 hertz 写出时按体回填）⇒ 体长即资源大小，
	// 直接复用上面的体长闸；挂 CE 后必须清体，防写出时按原体回填 CL。
	if string(c.Request.Method()) == "HEAD" {
		h.SetContentEncoding("gzip")
		h.Del("Content-Length")
		addVaryAcceptEncoding(h)
		c.Response.SetBody(nil)
		return
	}

	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf) // DefaultCompression（原版 Tomcat 亦为默认档）
	_, werr := zw.Write(body)
	if cerr := zw.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		// 理论不可达（写入的是 bytes.Buffer）：失败也必须把流恢复原状，
		// 不能留下「已排干但未压缩」的半状态。
		if wasStream {
			c.Response.SetBodyStream(bytes.NewReader(body), -1)
		}
		return
	}
	gz := buf.Bytes()

	// 以缓冲体交付（SetBody 会 CloseBodyStream 并整体替换）。
	c.Response.SetBody(gz)
	// Hertz 此时**尚未**序列化响应头：真正写出在整条链返回后的
	// http1/resp/response.go Write——它对缓冲体按最终长度再回填一次 CL。
	// 这里显式 SetContentLength 同时满足两条要求：
	//   1. Content-Length = 压缩后长度；
	//   2. 删掉 ModeChunked 预设的 Transfer-Encoding: chunked
	//      （header.go SetContentLength(≥0) 内部 delAllArgsBytes(Transfer-Encoding)）。
	h.SetContentLength(len(gz))
	h.SetContentEncoding("gzip")
	// Vary 追加（已有 accept-encoding token 则不重复）。
	addVaryAcceptEncoding(h)
}

// acceptsGzip 判定客户端是否接受 gzip —— 逐字对齐 Tomcat10.1.53
// CompressionConfig.useCompression 的 Accept-Encoding 段（字节码实读 +
// AcceptEncoding/HttpParser 反编译 + work/probe-tails/ProbeGzip 端到端实测）：
//   - AcceptEncoding.parse 逐 token：readToken 读 encoding；有 ';' 则 readWeight
//     读权重；**权重畸形/越界一律 0.0 ⇒ 该 token 丢弃**（q=abc、q=2、q=1.5、
//     q=1e-3、q=.5、q=01、q=0.0001 截断成 0.000… 实测全不压）；
//   - 列表里存在 encoding 与 "gzip" 忽略大小写相等（仅 q>0 的 token 进列表）
//     ⇒ 接受；
//   - **「*」不展开**：Tomcat 只匹配字面 "gzip"（实测 *、*;q=1 均不压）；
//   - 逐 token 判定而非整头短路：「gzip;q=0, gzip」后一个 gzip 仍救回（实测压）。
//
// 台账 ISSUE-048 的未证实①（畸形 q 宽松按 1）已按实测推翻收口。
func acceptsGzip(headerValues [][]byte) bool {
	for _, hv := range headerValues {
		for _, tok := range parseAcceptEncodingTokens(string(hv)) {
			if tok.quality > 0 && strings.EqualFold(tok.encoding, "gzip") {
				return true
			}
		}
	}
	return false
}

// acceptEncodingToken 对应 org.apache.tomcat.util.http.parser.AcceptEncoding
// （quality > 0 的 token 才会出现在 parse 结果里）。
type acceptEncodingToken struct {
	encoding string
	quality  float64
}

// parseAcceptEncodingTokens 移植 AcceptEncoding.parse 及其依赖的
// HttpParser.readToken / skipConstant / skipWhitespace / skipUntil / readWeight
// （tomcat-embed-core-10.1.53 反编译逐行对照；ProbeGzip 实测向量背书）。
// 语义要点：
//   - readToken：跳空白取 isToken 字符串；首字符即非 token ⇒ null（调用方
//     skipUntil 到下一个 ','）；EOF 空串 ⇒ 整体结束；
//   - readWeight：q 语法极严 —— 首位必须 '0'/'1'、小数最多 3 位、q>1 判 0、
//     任何尾随垃圾判 0；';' 后直接结束或紧跟逗号 ⇒ 权重 1。
func parseAcceptEncodingTokens(s string) []acceptEncodingToken {
	b := []byte(s)
	i := 0
	read := func() int {
		if i >= len(b) {
			return -1
		}
		c := int(b[i])
		i++
		return c
	}
	skipWhitespace := func() {
		for i < len(b) && (b[i] == ' ' || b[i] == '\t') {
			i++
		}
	}
	// skipUntil：从**已读**字符 c 起继续读，直到 target（含）或 EOF。
	skipUntil := func(c int, target byte) {
		for c != -1 && byte(c) != target {
			c = read()
		}
	}
	readToken := func() (string, bool) { // (token, isNull)
		skipWhitespace()
		start := i
		for {
			c := read()
			if c == -1 {
				return string(b[start:i]), false // EOF ⇒ ""（Java 同）
			}
			if !isHTTPTokenByte(c) {
				i-- // 非 token 字符回退（Java mark/reset 语义）
				if i == start {
					return "", true // null
				}
				return string(b[start:i]), false
			}
		}
	}
	// skipConstant(";")：跳空白后命中 ';' 则消费，否则游标不动（EOF 同）。
	skipSemi := func() bool {
		skipWhitespace()
		if i < len(b) && b[i] == ';' {
			i++
			return true
		}
		return false
	}
	readWeight := func() float64 {
		skipWhitespace()
		c := read()
		if c == -1 || c == ',' {
			return 1.0
		}
		if c != 'q' {
			skipUntil(c, ',')
			return 0
		}
		skipWhitespace()
		c = read()
		if c != '=' {
			skipUntil(c, ',')
			return 0
		}
		skipWhitespace()
		c = read()
		if c != '0' && c != '1' {
			skipUntil(c, ',')
			return 0
		}
		value := string(rune(c))
		decimalPlaces := -1
		c = read()
		for {
			if decimalPlaces == -1 && c == '.' {
				value += "."
				decimalPlaces = 0
			} else {
				if decimalPlaces <= -1 || c < '0' || c > '9' {
					if c == '\t' || c == ' ' {
						skipWhitespace()
						c = read()
					}
					if c != ',' && c != -1 {
						skipUntil(c, ',')
						return 0
					}
					v, err := strconv.ParseFloat(value, 64)
					if err != nil || v > 1.0 {
						return 0
					}
					return v
				}
				if decimalPlaces < 3 {
					value += string(rune(c))
					decimalPlaces++
				}
			}
			c = read()
		}
	}
	var out []acceptEncodingToken
	for {
		tok, isNull := readToken()
		if isNull {
			skipUntil(0, ',') // 非 token 起始：跳到下一个 ','（Java skipUntil(input,0,',')）
			continue
		}
		if tok == "" {
			return out // EOF
		}
		q := 1.0
		if skipSemi() {
			q = readWeight()
		}
		if q > 0 {
			out = append(out, acceptEncodingToken{encoding: tok, quality: q})
		}
	}
}

// isHTTPTokenByte 对应 HttpParser.IS_TOKEN（RFC7230 tchar：DIGIT/ALPHA +
// !#$%&'*+-.^_¤|~；非 ASCII 恒 false —— Java 对 ≥128 走越界分支同样 false）。
func isHTTPTokenByte(c int) bool {
	if c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '\x60', '|', '~':
		return true
	}
	return false
}

// compressibleMime 判定 Content-Type 是否属于可压缩的 7 种 mime。
//
// 先剥掉 `;charset=utf-8` 之类的参数再**全等**比较：覆盖 ISSUE 要求的
// 「含 ;charset=utf-8 后缀」，又不像 Tomcat 的 startsWith 前缀匹配那样把
// `text/htmlfoo` 误判成 text/html。大小写不敏感（mime 类型名不区分大小写）。
func compressibleMime(contentType string) bool {
	base := contentType
	if i := strings.IndexByte(base, ';'); i >= 0 {
		base = base[:i]
	}
	return slices.Contains(gzipMimeTypes, strings.ToLower(strings.TrimSpace(base)))
}

// addVaryAcceptEncoding 追加 `Vary: Accept-Encoding`；已含该 token 则不重复。
// 静态资源已有 CORS 三行 Vary（键 "Vary"）、API 形态已带 vary: accept-encoding
// （render.go 用 SetCanonical 直存小写键 "vary"）——Vary 允许多行，这里用 Add
// 追加独立行，不改动既有值。
//
// ⚠️ 必须走 VisitAll 而不是 PeekAll：PeekAll 的键比较是 bytes.Equal（大小写
// 敏感，args.go:244），会漏掉小写 "vary"，导致「已存在却重复追加」。
func addVaryAcceptEncoding(h *protocol.ResponseHeader) {
	has := false
	h.VisitAll(func(key, value []byte) {
		if has || !strings.EqualFold(string(key), "Vary") {
			return
		}
		for token := range strings.SplitSeq(string(value), ",") {
			if strings.EqualFold(strings.TrimSpace(token), "Accept-Encoding") {
				has = true
				return
			}
		}
	})
	if has {
		return
	}
	h.Add("Vary", "Accept-Encoding")
}
