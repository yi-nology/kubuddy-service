// Package static 提供前端静态资源伺服与 SPA 兜底。
//
// 对齐原版（Spring MVC 静态资源 + SpaController/VueController）的可比对形态：
//
//	GET /                     → 200 index.html（vary: Origin、content-language、
//	                            accept-ranges、last-modified；无 CL/TE 交付）
//	GET /{单段无点} /helm/** …  → 200 index.html（同上）
//	命中文件                  → 200 静态文件
//	未命中                    → 404 ProblemDetail "No static resource <p>."
//	                            （content-disposition 规则见 dispInline）
package static

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// Server 伺服静态资源并提供 SPA 兜底。
type Server struct {
	Dir       string
	IndexFile string
}

// fileCacheEntry 是按 stat(mtime+size) 校验的只读文件缓存：
// 仍每请求 stat（目录判定与 last-modified 本来就依赖本次 stat），命中即免
// 整文件 ReadFile（bundle 数百 KB，页面刷新全量重读）。key 含 Dir ⇒ 多实例互不串。
var fileCache sync.Map // target path → *fileCacheEntry

type fileCacheEntry struct {
	data    []byte
	modTime int64
	size    int64
}

// cachedFile 命中返回缓存字节；未命中返回 (nil, false)。
func cachedFile(target string, info os.FileInfo) ([]byte, bool) {
	if v, ok := fileCache.Load(target); ok {
		e := v.(*fileCacheEntry)
		if e.modTime == info.ModTime().UnixNano() && e.size == info.Size() {
			return e.data, true
		}
	}
	return nil, false
}

// New 创建静态资源服务器。
func New(dir string) *Server {
	return &Server{Dir: dir, IndexFile: "index.html"}
}

// Handler 返回「静态资源优先」中间件。
func (s *Server) Handler() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		if s.ServeFile(c, path) {
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}

// ServeFile 尝试伺服指定路径下的文件，成功返回 true。
func (s *Server) ServeFile(c *app.RequestContext, path string) bool {
	if s.Dir == "" {
		return false
	}
	clean := filepath.Clean("/" + path)
	target := filepath.Join(s.Dir, clean)
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return false
	}
	data, hit := cachedFile(target, info)
	if !hit {
		data, err = os.ReadFile(target)
		if err != nil {
			return false
		}
		// 文件变更必然改 mtime 或 size ⇒ 下次 stat 校验即失效重读
		//（同秒同尺寸覆盖的极端情形可接受，与部署写文件语义一致）。
		fileCache.Store(target, &fileCacheEntry{
			data: data, modTime: info.ModTime().UnixNano(), size: info.Size(),
		})
	}
	ct := contentType(target)
	if filepath.Base(target) == "index.html" {
		serveIndex(c, data, info)
		return true
	}
	// 普通静态文件（CL 交付）。
	//
	// 2026-11-21 补齐（对齐原版：静态资源由安全链内的 ResourceHttpRequestHandler
	// 伺服 ⇒ 每个资源都带 HeaderWriterFilter 的安全 6 头 + Last-Modified +
	// Accept-Ranges；此前只有 index.html 有、真实资源一个都没有）。
	response.SecHeaders(c)
	lm := info.ModTime().UTC().Format(http.TimeFormat)
	c.Response.Header.Set("Last-Modified", lm)
	c.Response.Header.Set("Accept-Ranges", "bytes")
	// CORS 三行 Vary（DispatcherServlet 级响应的线上真值）
	for _, v := range response.CorsVary {
		c.Response.Header.Add("Vary", v)
	}
	// 条件请求：If-Modified-Since 命中 ⇒ 304（无体）
	if staticNotModified(c, info) {
		c.Response.SetStatusCode(http.StatusNotModified)
		return true
	}
	// 范围请求：单段 ⇒ 206 切片；不可满足 ⇒ 416（多段/无效 ⇒ 忽略按全量）
	status, body, contentRange := consts.StatusOK, data, ""
	if st, partial, cr, handled := staticRange(c, data); handled {
		if st == http.StatusRequestedRangeNotSatisfiable {
			c.Response.Header.Set("Content-Range", cr)
			c.Response.SetStatusCode(st)
			return true
		}
		status, body, contentRange = st, partial, cr
	}
	if contentRange != "" {
		c.Response.Header.Set("Content-Range", contentRange)
	}
	c.Data(status, ct, body)
	return true
}

// staticNotModified 对齐 ResourceHttpRequestHandler 的 If-Modified-Since 判定：
// 文件 mtime（秒级）不晚于请求头时间 ⇒ 304。
func staticNotModified(c *app.RequestContext, info os.FileInfo) bool {
	ims := string(c.GetHeader("If-Modified-Since"))
	if ims == "" {
		return false
	}
	t, err := http.ParseTime(ims)
	if err != nil {
		return false
	}
	return !info.ModTime().UTC().Truncate(time.Second).After(t)
}

// staticRange 解析**单段** Range 头（对齐 Spring ResourceHttpRequestHandler 的
// HttpRange 单段语义）。
//
// 返回 (status, body, contentRange, handled)：
//   - handled=false ⇒ 无 Range / 语法无效 / 多段 / 非 GET ⇒ 调用方按 200 全量
//     （RFC7233：不理解的范围必须忽略；多段本实现不产 multipart/byteranges
//     ⇒ 整体忽略——**原版 Spring 支持多段，此处有意偏离**，见台账）
//   - status=206 ⇒ body 为切片、contentRange="bytes s-e/size"
//   - status=416 ⇒ body 为空、contentRange="bytes */size"
func staticRange(c *app.RequestContext, data []byte) (int, []byte, string, bool) {
	if string(c.Request.Method()) != http.MethodGet {
		return 0, nil, "", false // HEAD 不产部分体（验证头已由调用方写好）
	}
	raw := string(c.GetHeader("Range"))
	if !strings.HasPrefix(raw, "bytes=") {
		return 0, nil, "", false
	}
	spec := strings.TrimPrefix(raw, "bytes=")
	if strings.Contains(spec, ",") {
		return 0, nil, "", false // 多段：不产 multipart ⇒ 忽略（偏离见上）
	}
	startStr, endStr, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, nil, "", false
	}
	size := len(data)
	unsatisfiable := func() (int, []byte, string, bool) {
		return http.StatusRequestedRangeNotSatisfiable, nil,
			fmt.Sprintf("bytes */%d", size), true
	}
	var start, end int
	if startStr == "" {
		// 后缀形式：bytes=-N（最后 N 字节）
		n, err := strconv.Atoi(endStr)
		if err != nil || n < 0 {
			return 0, nil, "", false // 语法无效 ⇒ 忽略整个头
		}
		if n == 0 || size == 0 {
			return unsatisfiable() // suffix-length 0 / 空文件均不可满足
		}
		if n > size {
			n = size
		}
		start, end = size-n, size-1
	} else {
		var err error
		if start, err = strconv.Atoi(startStr); err != nil {
			return 0, nil, "", false
		}
		if endStr == "" {
			end = size - 1
		} else if end, err = strconv.Atoi(endStr); err != nil {
			return 0, nil, "", false
		}
		// ⚠️ 顺序很关键：先判 start>=size（不可满足⇒416）再判 start>end
		//（无效⇒忽略）——空文件的 bytes=0- 会算出 end=-1，若先判区间无效
		// 就会错走「忽略」（实测 TestStaticRangeEmptyFile 抓到过）。
		if start >= size {
			return unsatisfiable()
		}
		if start > end {
			return 0, nil, "", false // 无效区间 ⇒ 忽略整个头
		}
		if end >= size {
			end = size - 1
		}
	}
	return http.StatusPartialContent, data[start : end+1],
		fmt.Sprintf("bytes %d-%d/%d", start, end, size), true
}

// ServeIndex 伺服 SPA 入口（index.html）。
func (s *Server) ServeIndex(c *app.RequestContext) bool {
	return s.ServeFile(c, "/"+s.IndexFile)
}

// serveIndex 输出 index.html 的黄金形态：
// ct text/html;charset=UTF-8、vary Origin、content-language、accept-ranges、
// last-modified；体用 close 交付（无 Transfer-Encoding / Content-Length）。
func serveIndex(c *app.RequestContext, data []byte, info os.FileInfo) {
	lm := info.ModTime().UTC().Format(http.TimeFormat)
	// 条件/范围请求与资产同语义；**不带** If-Modified-Since / Range 的请求
	// 走下方黄金形态（819 矩阵路径），逐字节不变。
	if staticNotModified(c, info) {
		response.SecHeaders(c)
		c.Response.Header.Set("Last-Modified", lm)
		c.Response.Header.Set("Accept-Ranges", "bytes")
		for _, v := range response.CorsVary {
			c.Response.Header.Add("Vary", v)
		}
		c.Response.SetStatusCode(http.StatusNotModified)
		return
	}
	if st, partial, cr, handled := staticRange(c, data); handled {
		if st == http.StatusRequestedRangeNotSatisfiable {
			response.SecHeaders(c)
			c.Response.Header.Set("Last-Modified", lm)
			c.Response.Header.Set("Accept-Ranges", "bytes")
			c.Response.Header.Set("Content-Range", cr)
			for _, v := range response.CorsVary {
				c.Response.Header.Add("Vary", v)
			}
			c.Response.SetStatusCode(st)
			return
		}
		response.Emit(c, response.Shape{
			Status: st, CT: "text/html;charset=UTF-8", VaryLines: response.CorsVary, Body: partial, Mode: response.ModeClose,
			Extra: [][2]string{
				{"Content-Language", "en-US"},
				{"Accept-Ranges", "bytes"},
				{"Last-Modified", lm},
				{"Content-Range", cr},
			},
		})
		return
	}
	response.Emit(c, response.Shape{
		Status: 200, CT: "text/html;charset=UTF-8", VaryLines: response.CorsVary, Body: data, Mode: response.ModeClose,
		Extra: [][2]string{
			{"Content-Language", "en-US"},
			{"Accept-Ranges", "bytes"},
			{"Last-Modified", lm},
		},
	})
}

// NotFound 输出 404 ProblemDetail（Spring 的 "No static resource …" 形态）。
//
// TE 形态（黄金实测）：GET/OPTIONS ⇒ chunked；写方法 ⇒ /api/ 前缀 close 交付、
// 其余 chunked；HEAD 无体。
func NotFound(c *app.RequestContext) {
	path := string(c.Request.URI().Path())
	method := string(c.Request.Method())
	trimmed := strings.Trim(path, "/")

	var body []byte
	if method != "HEAD" {
		body = []byte(`{"type":"about:blank","title":"Not Found","status":404,"detail":` +
			jsonStr("No static resource "+trimmed+".") + `,"instance":` + jsonStr(path) + `}`)
	}
	mode := response.ModeChunked
	if method == "HEAD" {
		mode = response.ModeClose
	} else if method != "GET" && method != "OPTIONS" && strings.HasPrefix(path, "/api/") {
		mode = response.ModeClose
	}
	var extra [][2]string
	if dispInline(path) {
		extra = append(extra, [2]string{"Content-Disposition", "inline;filename=f.txt"})
	}
	response.Emit(c, response.Shape{
		Status: 404, CT: "application/problem+json", VaryLines: response.CorsVary, Body: body, Mode: mode, Extra: extra,
	})
}

// dispInline 复刻原版 404 静态响应的 content-disposition 规则（黄金实测）：
// 路径最后一段含点且扩展名属于「可嗅探执行」类（js/html/css/未知后缀）时
// 附带 `Content-Disposition: inline;filename=f.txt`；png/ico/txt/json 等不带。
func dispInline(path string) bool {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	last := segs[len(segs)-1]
	dot := strings.LastIndex(last, ".")
	if dot < 0 || dot == len(last)-1 {
		return false
	}
	ext := strings.ToLower(last[dot+1:])
	switch ext {
	case "png", "ico", "txt", "json", "jpg", "jpeg", "gif", "svg", "webp",
		"wasm", "map", "xml", "pdf", "woff", "woff2", "ttf", "eot", "otf",
		"mp4", "webm", "mp3", "zip", "gz", "tar", "csv", "md":
		return false
	}
	return true
}

// HasDot 判断路径中是否出现 '.'（原版 SPA 正则 [^\\.]* 排除点号）。
func HasDot(path string) bool {
	return strings.Contains(path, ".")
}

func contentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html":
		return "text/html;charset=UTF-8"
	case ".js", ".mjs":
		return "text/javascript;charset=UTF-8"
	case ".css":
		return "text/css;charset=UTF-8"
	case ".json":
		return "application/json;charset=UTF-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	default:
		return "application/octet-stream"
	}
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
