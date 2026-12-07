// 框架层响应渲染器 —— 与原版（Java/Spring）逐字段对齐的固定形状。
//
// 这里的每一种形状都由 819 例黄金矩阵（/tmp/spa-golden.json）逐字段钉死：
// 状态行、头键集合、头值、体结构。传输形态（TE/CL）也逐形状固定：
//
//   - ModeClose：无 Transfer-Encoding，Content-Length 交付（连接语义随客户端）
//   - ModeChunked：Transfer-Encoding: chunked
//   - ModeCL：由 Content-Length 交付（普通 SetBody）
//
// 归一化对比中 kb-request-id / kb-auth-time / set-cookie 的值只比键存在性，
// 但这里仍输出与原版同形的值，便于人工 diff。
package response

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
)

// 交付形态。
const (
	ModeClose = iota
	ModeChunked
	ModeCL
)

// Shape 描述一个完整响应的可比对形态。
type Shape struct {
	Status    int
	CT        string   // Content-Type；空串表示不设
	Vary      string   // Vary（单行，键为小写 vary，如 accept-encoding）；空串表示不设
	VaryLines []string // Vary 多行（CORS 三行：Origin / Access-Control-Request-Method / Access-Control-Request-Headers）
	Allow     string   // Allow；空串表示不设
	AcceptP   bool     // 是否输出空值 Accept-Patch 头
	Cookie    bool     // 是否输出 Set-Cookie
	At        string   // Kb-Auth-Time 值；空串表示不设
	Body      []byte   // 响应体；nil/空 = 无体
	Mode      int      // 交付形态
	Extra     [][2]string
	NoSec     bool // true ⇒ 不发安全 6 头（mcp 401 仅 Content-Type）
}

// CorsVary 是经 CORS/DispatcherServlet 级响应的三行 Vary（线上逐行真值）。
var CorsVary = []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"}

// NowStamp 当前时间戳字符串（复用 response.go 的 FormatTime/TimeLayout）。
func NowStamp() string { return FormatTime(time.Now()) }

// springDefaultCacheControl 是 Spring Security 的 CacheControlHeadersWriter
// 在「响应尚未带 Cache-Control」时写入的值（上游原版线上真值）。
const springDefaultCacheControl = "no-cache, no-store, max-age=0, must-revalidate"

// upstreamNoCachePrefixes 是上游 StaticResourceCacheControlFilter 的
// NO_CACHE_HEADER_PREFIXES（逐字抄录；命中 ⇒ 该过滤器**不**预置 Cache-Control）。
var upstreamNoCachePrefixes = []string{
	"/api/", "/k8s-api/", "/k8s-proxy/", "/k8s-ws/", "/mcp",
	"/swagger/", "/swagger-ui", "/v3/api-docs", "/actuator", "/error",
}

// upstreamStaticExts 是上游 StaticResourceCacheControlFilter 的
// STATIC_FILE_EXTENSIONS（逐字抄录；命中 ⇒ Cache-Control: public, max-age=3600）。
var upstreamStaticExts = map[string]bool{
	"js": true, "css": true, "png": true, "svg": true, "ico": true,
	"jpg": true, "jpeg": true, "gif": true, "webp": true, "woff": true,
	"woff2": true, "ttf": true, "eot": true, "map": true, "txt": true,
	"xml": true, "webmanifest": true,
}

// upstreamCacheControl 复刻上游 StaticResourceCacheControlFilter.resolveCacheControl
// （cn/kuboard/config/StaticResourceCacheControlFilter.java:32-66）。
//
// 返回值 = 该过滤器**预置**的 Cache-Control 值；空串表示「不预置」⇒
// 交给 Spring Security 的 CacheControlHeadersWriter 写默认三头。
//
// ⚠️ 上游取的是 request.getRequestURI()（整条 URI 的最后一个点），
// 不是「最后一段的扩展名」⇒ 本实现同样按整串取最后一个点。
func upstreamCacheControl(path string) string {
	if path == "" {
		return "no-cache, must-revalidate"
	}
	for _, p := range upstreamNoCachePrefixes {
		if strings.HasPrefix(path, p) {
			return ""
		}
	}
	if strings.HasPrefix(path, "/assets/") {
		return "public, max-age=31536000, immutable"
	}
	dot := strings.LastIndex(path, ".")
	if dot >= 0 && dot < len(path)-1 {
		ext := strings.ToLower(path[dot+1:])
		if ext == "html" {
			return "no-cache, must-revalidate"
		}
		if upstreamStaticExts[ext] {
			return "public, max-age=3600"
		}
		return ""
	}
	return "no-cache, must-revalidate"
}

// isMCPChainPath 判定请求是否落在上游的 **MCP 安全链**
// （ConfigSecurity.java:265 securityMatcher("/mcp", "/mcp/**", "/mcp-subscriptions/**")）。
func isMCPChainPath(path string) bool {
	return path == "/mcp" || strings.HasPrefix(path, "/mcp/") ||
		path == "/mcp-subscriptions" || strings.HasPrefix(path, "/mcp-subscriptions/")
}

// SecHeaders 写安全头（上游 v4.3.7.1 语义）。
//
// 上游有**两套**安全链，差异只有两处：
//
//  1. Referrer-Policy：主链配了（ConfigSecurity.java:196
//     .headers(h -> h.frameOptions(sameOrigin()).referrerPolicy(NO_REFERRER))），
//     MCP 链没配（:272 只配 frameOptions）⇒ MCP 链**无** Referrer-Policy。
//     实测原版活实例：/mcp 成功响应头里没有 referrer-policy，其余域都有。
//
//  2. Pragma/Expires：主链前置了 StaticResourceCacheControlFilter，它按请求
//     路径预置 Cache-Control；而 Spring 的 CacheControlHeadersWriter 在
//     **响应已带 Cache-Control 时三个头（Cache-Control/Pragma/Expires）全不写**
//     ⇒ 静态类路径上原版**没有** Pragma/Expires。
//     MCP 链不含该过滤器 ⇒ Cache-Control/Pragma/Expires 恒由 Spring 写齐。
//
// 判定口径（实测原版 v4.3.7.1 活实例 819 例）：
//
//	623 例走主链：其中 371 例三头齐写、252 例只有 Cache-Control；
//	196 例（TRACE/FOO 未知方法 + /mcp 的 401）在链外早提交 ⇒ 一个安全头都没有。
//
// ⚠️ 键字节走 SetCanonical：hertz 的 Set 会把 X-XSS-Protection 规范成
// X-Xss-Protection，而原版（Spring Security）落线就是全大写 XSS ⇒ 按字节对齐。
func SecHeaders(c *app.RequestContext) {
	h := &c.Response.Header
	path := string(c.Request.URI().Path())

	h.SetCanonical([]byte("X-Content-Type-Options"), []byte("nosniff"))
	h.SetCanonical([]byte("X-XSS-Protection"), []byte("0"))

	if isMCPChainPath(path) {
		// MCP 链：无静态缓存过滤器 ⇒ Spring 默认三头齐写；该链未配 referrerPolicy。
		h.SetCanonical([]byte("Cache-Control"), []byte(springDefaultCacheControl))
		h.SetCanonical([]byte("Pragma"), []byte("no-cache"))
		h.SetCanonical([]byte("Expires"), []byte("0"))
		h.SetCanonical([]byte("X-Frame-Options"), []byte("SAMEORIGIN"))
		return
	}

	if cc := upstreamCacheControl(path); cc != "" {
		// 静态缓存过滤器已预置 ⇒ Spring 的 CacheControlHeadersWriter 三头全不写。
		h.SetCanonical([]byte("Cache-Control"), []byte(cc))
	} else {
		h.SetCanonical([]byte("Cache-Control"), []byte(springDefaultCacheControl))
		h.SetCanonical([]byte("Pragma"), []byte("no-cache"))
		h.SetCanonical([]byte("Expires"), []byte("0"))
	}
	h.SetCanonical([]byte("X-Frame-Options"), []byte("SAMEORIGIN"))
	h.SetCanonical([]byte("Referrer-Policy"), []byte("no-referrer"))
}

// NewRequestID 生成 12 位小写随机 ID（kb-request-id 形状）。
func NewRequestID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewAuthTime 生成 Kb-Auth-Time 值（<ts>#<md5-like>#<md5-like>）。
func NewAuthTime() string {
	a := make([]byte, 16)
	b := make([]byte, 16)
	_, _ = rand.Read(a)
	_, _ = rand.Read(b)
	return NowStamp() + "#" + hex.EncodeToString(a) + "#" + hex.EncodeToString(b)
}

// Emit 按 Shape 渲染响应。
//
// 交付形态（黄金 TE 真值：Transfer-Encoding 参与比较、Content-Length 不参与）：
//   - ModeClose：观察值「Connection: close、无 TE」⇒ 发 Content-Length（比较丢弃）
//   - Connection: close；绝不 chunked。
//   - ModeChunked：Transfer-Encoding: chunked（SetBodyStream(-1)）。
//   - ModeCL：Content-Length 交付。
//
// HEAD 一律无体且按 CL 交付（黄金：凡 HEAD 例 TE 均为无）。
func Emit(c *app.RequestContext, sh Shape) {
	head := string(c.Request.Method()) == "HEAD"
	h := &c.Response.Header
	h.SetStatusCode(sh.Status)
	if !sh.NoSec {
		SecHeaders(c)
	}
	if sh.CT != "" {
		h.Set("Content-Type", sh.CT)
	} else {
		// 黄金：空体 200/400 无 Content-Type（Hertz 默认 text/plain 必须摘掉；
		// 光 Del 不够，写出时会补回默认值 ⇒ 同时关掉默认 CT）
		h.Del("Content-Type")
		h.SetNoDefaultContentType(true)
	}
	if sh.Vary != "" {
		// 线上真值是小写 vary（Tomcat 对 accept-encoding 的 Vary 覆盖写）。
		h.SetCanonical([]byte("vary"), []byte(sh.Vary))
	}
	for _, v := range sh.VaryLines {
		// CORS 三行 Vary：键 Vary（标准大小写），逐行 Add。
		h.Add("Vary", v)
	}
	if sh.Allow != "" {
		h.Set("Allow", sh.Allow)
	}
	if sh.AcceptP {
		h.Set("Accept-Patch", "")
	}
	if sh.Cookie {
		h.Set("Set-Cookie", "kb.session="+NewRequestID()+"; Path=/; HttpOnly")
	}
	if sh.At != "" {
		h.Set("Kb-Auth-Time", sh.At)
	}
	for _, kv := range sh.Extra {
		// SetCanonical 保字节大小写（WWW-Authenticate 等原版全大写键不被规范化）。
		h.SetCanonical([]byte(kv[0]), []byte(kv[1]))
	}

	if head {
		// HEAD 与 GET 同形、无体：以空 body stream 交付。
		// 出参无 Transfer-Encoding（size≥0 ⇒ CL 交付），且 IsBodyStream()=true
		// 使 Hertz serveError 不再用 text/plain "Not Found" 覆盖 404 空体响应。
		c.Response.SetBodyStream(bytes.NewReader(nil), 0)
		return
	}

	body := sh.Body
	switch sh.Mode {
	case ModeChunked:
		if len(body) == 0 {
			body = nil
		}
		c.Response.SetBodyStream(bytes.NewReader(body), -1)
		// 审计旁路捕获：把写出内容存进请求上下文，供审计中间件取用。
		// ⚠️ 不得用 c.Response.Body() 读——chunked 响应体是 SetBodyStream 流，
		// 中间件后置读取会消费并关闭流 ⇒ 网络层丢 Transfer-Encoding（实测踩坑）。
		if len(sh.Body) > 0 {
			c.Set(AuditRespBodyKey, sh.Body)
		}
	case ModeCL:
		c.Response.SetBody(body)
		if len(sh.Body) > 0 {
			c.Set(AuditRespBodyKey, sh.Body)
		}
	default: // ModeClose：CL 交付、不出 TE。
		// 不再强加 Connection: close：原版真值是 keep-alive + CL（此前黄金捕获
		// 里的 close 是 urllib 客户端 Connection: close 的回声）。hertz 在请求
		// 带 Connection: close 时自动回显并关连接，与 Tomcat 行为一致。
		c.Response.SetBody(body)
	}
}

// ---------- 固定形状（逐字段对齐黄金矩阵） ----------

// KubuddyJSON 是 {"message","code","timestamp"} 形状。
func KubuddyJSON(c *app.RequestContext, status int, message string, mode int, bigCharset bool, cookie bool) {
	ct := "application/json;charset=utf-8"
	if bigCharset {
		ct = "application/json;charset=UTF-8"
	}
	Emit(c, Shape{
		Status: status, CT: ct, Cookie: cookie, Body: kubuddyBody(status, message), Mode: mode,
	})
}

// KubuddyJSONData 是 {"message","code","data","timestamp"} 形状。
//
// 用于 403「权限不足」族：原版 2026-12-05 重建后的 403 响应体带 data.required
// （scopeType/apiGroup/resource/verb），见 pkg/middleware/permission_deny.go。
func KubuddyJSONData(c *app.RequestContext, status int, message string, data any, mode int, bigCharset bool, cookie bool) {
	ct := "application/json;charset=utf-8"
	if bigCharset {
		ct = "application/json;charset=UTF-8"
	}
	Emit(c, Shape{
		Status: status, CT: ct, Cookie: cookie,
		Body: kubuddyBodyWithData(status, message, data),
		Mode: mode,
	})
}

func kubuddyBodyWithData(status int, message string, data any) []byte {
	return []byte(`{"message":` + jsonString(message) + `,"code":` + itoa(status) +
		`,"data":` + jsonValue(data) + `,"timestamp":"` + NowStamp() + `"}`)
}

func kubuddyBody(status int, message string) []byte {
	return []byte(`{"message":` + jsonString(message) + `,"code":` + itoa(status) +
		`,"timestamp":"` + NowStamp() + `"}`)
}

// WhiteLabel 是 Spring 默认错误 JSON：{"timestamp","status","error","path"}。
func WhiteLabel(c *app.RequestContext, status int, errText, path string, charsetUTF8 bool, cookie bool, mode int) {
	ct := "application/json"
	if charsetUTF8 {
		ct = "application/json;charset=utf-8"
	}
	Emit(c, Shape{
		Status: status, CT: ct, Vary: "accept-encoding", Cookie: cookie,
		Body: []byte(`{"timestamp":"` + NowStamp() + `","status":` + itoa(status) + `,"error":"` + errText + `","path":` + jsonString(path) + `}`),
		Mode: mode,
	})
}

// ProblemDetail 是 RFC7807 形状：{"type","title","status","detail","instance"}。
func ProblemDetail(c *app.RequestContext, status int, title, detail, instance, ct, vary, allow string, acceptP bool, mode int) {
	Emit(c, Shape{
		Status: status, CT: ct, Vary: vary, Allow: allow, AcceptP: acceptP,
		Body: []byte(`{"type":"about:blank","title":` + jsonString(title) + `,"status":` + itoa(status) +
			`,"detail":` + jsonString(detail) + `,"instance":` + jsonString(instance) + `}`),
		Mode: mode,
	})
}

// EmptyOK 是 200 空体（OPTIONS / 200logout）。
func EmptyOK(c *app.RequestContext, allow string, acceptP bool, mode int) {
	Emit(c, Shape{Status: 200, Allow: allow, AcceptP: acceptP, Mode: mode})
}
