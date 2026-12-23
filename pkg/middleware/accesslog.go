// 访问日志中间件 —— 补齐全仓此前**完全缺失**的请求级可观测性。
//
// 为什么需要：仓内只有业务内部的 logx 事件（106 处 Warn / 21 处 Info / 21 处 Error），
// 没有任何「谁在什么时候打了哪个接口、返回什么状态、耗时多久」的记录。线上排障时
// 无法回答「这个 500 是谁触发的」「这个接口 p99 多少」「哪些路径在被扫描」。
//
// 语义（刻意保守，因为本仓与原版 Java 逐字节对拍）：
//
//   - **只读**：不设置/删除任何响应头，不改状态码，不碰响应体、不碰请求体
//     ⇒ 对拍面（HTTP 状态 + 响应头集合 + 响应体）零影响。
//   - 每请求一行结构化日志；panic 也不吞（保持原有传播语义，Recovery 在内层兜底）。
//   - **绝不打印** Authorization / Cookie / 请求体 / 响应体 / query 的**值**。
//     query 只打**键名**（升序去重）—— 这些位置可能带 JWT、AK.SK、口令、kubeconfig。
//   - 开关：配置项 log.access_log（etc/config.yaml；env KUBOARD_ACCESS_LOG 兼容
//     注入，off|0|false|no 关闭，默认开启）。启动时由 main 经 SetAccessLogEnabled 注入。
//
// 挂载位置（main.go）：紧跟 RequestID 之后、Recovery 之前 ——
//
//	① rid 已写进 KV 可关联；
//	② 整条链（含 Contract 的 401/403/405 短路、Recovery 的 panic→500）都在其内，
//	   因此「被闸拦掉的请求」也有日志（这类请求恰恰是排障时最需要的）。
package middleware

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

const (
	// maxLogPathLen 是日志里 path 的最大 rune 数（防日志洪水 / 超长 URI 打爆行）。
	maxLogPathLen = 512
	// maxLogQueryKeys 是日志里 query 键名的最大条数（超出截断并标注余量）。
	maxLogQueryKeys = 16
)

// accessLogEnabled 是访问日志总开关（默认开启，启动时由配置注入覆盖）。
var accessLogEnabled atomic.Bool

func init() { accessLogEnabled.Store(true) }

// SetAccessLogEnabled 由启动装配按配置设置访问日志开关（etc/config.yaml 的
// log.access_log，环境变量 KUBOARD_ACCESS_LOG 经 pkg/config 统一解析）。
func SetAccessLogEnabled(enabled bool) { accessLogEnabled.Store(enabled) }

// staticExts 是「静态资源」判定的扩展名白名单。
// 命中 ⇒ 降到 Debug：SPA 页面刷新会拉几十个 bundle，逐条 Info 会把真正的
// API 事件淹掉（这也是 Tomcat access log 在生产上最常见的降噪做法）。
var staticExts = map[string]bool{
	".js": true, ".mjs": true, ".css": true, ".map": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".svg": true, ".ico": true, ".webp": true, ".avif": true,
	".woff": true, ".woff2": true, ".ttf": true, ".eot": true,
	".html": true, ".htm": true, ".txt": true, ".xml": true,
	".webmanifest": true,
}

// AccessLogEnabled 判定访问日志是否开启（默认开启）。
func AccessLogEnabled() bool { return accessLogEnabled.Load() }

// AccessLog 返回访问日志中间件。
func AccessLog() app.HandlerFunc {
	enabled := AccessLogEnabled()
	return func(ctx context.Context, c *app.RequestContext) {
		if !enabled {
			c.Next(ctx)
			return
		}
		start := time.Now()
		defer func() {
			// 不吞 panic：记一行后原样重抛（本中间件不改任何行为）。
			// 内层 Recovery 会把 panic 转成 500 ⇒ 正常情况下这里 r == nil。
			r := recover()
			emitAccessLog(c, start, r != nil)
			if r != nil {
				panic(r)
			}
		}()
		c.Next(ctx)
	}
}

// emitAccessLog 输出单行访问日志。panicked 为 true 表示 panic 逃出了内层 Recovery。
func emitAccessLog(c *app.RequestContext, start time.Time, panicked bool) {
	status := c.Response.StatusCode()
	if panicked && status < 500 {
		// panic 未被兜住 ⇒ 响应可能根本没写出；按 500 记，避免日志里出现
		// 「panic 却 status=200」这种自相矛盾的行。
		status = 500
	}
	// ⚠️ 绝不能无条件读 c.Response.Body()：hertz 的 Response.Body() → BodyE()
	// 在 bodyStream != nil 时会**把流读完并 CloseBodyStream()**
	// ⇒ chunked 响应体被中间件消费掉，网络层丢 Transfer-Encoding
	//（pkg/response/render.go:205-210 已记录过这个坑）。
	// 因此只有确认不是流时才取长度；流式响应记 -1。
	bytes := -1
	if !c.Response.IsBodyStream() {
		bytes = len(c.Response.Body())
	}
	path := string(c.Request.URI().Path())

	kv := make([]any, 0, 22)
	kv = append(kv,
		"rid", accessLogRID(c),
		"method", string(c.Request.Method()),
		"path", truncateForLog(path, maxLogPathLen),
		"route", c.FullPath(), // NoRoute / 静态兜底时为空
		"status", status,
		"bytes", bytes,
		"dur_ms", roundMillis(time.Since(start)),
		"ip", c.ClientIP(),
	)
	if user, source := accessLogUser(c); user != "" {
		kv = append(kv, "user", user, "source", source)
	}
	if keys := accessLogQueryKeys(c); keys != "" {
		kv = append(kv, "query_keys", keys)
	}

	switch {
	case panicked:
		logx.Error("http 请求 panic", kv...)
	case status >= 500:
		logx.Error("http 请求完成", kv...)
	case status == 401 || status == 403:
		// 认证/授权拒绝是安全事件 ⇒ Warn，便于按级别告警。
		logx.Warn("http 请求完成", kv...)
	case status >= 400:
		logx.Info("http 请求完成", kv...)
	case isStaticAssetPath(path):
		logx.Debug("http 请求完成", kv...)
	default:
		logx.Info("http 请求完成", kv...)
	}
}

// accessLogRID 取 RequestID 中间件写进 KV 的请求 ID。
//
// 读 KV 而不是响应头：Contract 在部分分支（如 mcp 401）会**删掉**响应头上的
// Kb-Request-Id（对齐原版），但 KV 里的值仍在 ⇒ 日志仍能关联。
func accessLogRID(c *app.RequestContext) string {
	v, ok := c.Get(RequestIDHeader)
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

// accessLogUser 取已认证用户名与来源（Contract 解析 JWT 后写进 KV）。
//
// 只取 Username / Source 两个**非凭据**字段；绝不打印 Authorization 头本身，
// 也不打印 token / jti —— 它们是凭据或可用于重放的标识。
func accessLogUser(c *app.RequestContext) (username, source string) {
	v, ok := c.Get("kb-jwt-claims")
	if !ok || v == nil {
		return "", ""
	}
	claims, ok := v.(*auth.Claims)
	if !ok || claims == nil {
		return "", ""
	}
	return claims.Username, claims.Source
}

// accessLogQueryKeys 返回 query 的**键名**（升序、去重、截断），不含任何值。
func accessLogQueryKeys(c *app.RequestContext) string {
	args := c.Request.URI().QueryArgs()
	if args.Len() == 0 {
		return ""
	}
	seen := make(map[string]struct{}, args.Len())
	keys := make([]string, 0, args.Len())
	args.VisitAll(func(key, _ []byte) {
		k := string(key)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	})
	sort.Strings(keys)
	if len(keys) > maxLogQueryKeys {
		extra := len(keys) - maxLogQueryKeys
		keys = append(keys[:maxLogQueryKeys:maxLogQueryKeys], "+"+strconv.Itoa(extra))
	}
	return strings.Join(keys, ",")
}

// isStaticAssetPath 判定路径是否静态资源。
//
// 契约域名前缀（/api/、/k8s-api/、/k8s-proxy/、/mcp）一律不算 —— 它们的路径段里
// 带点（*.kuboard.cn）但那是 API 契约，不是静态文件。
func isStaticAssetPath(path string) bool {
	if strings.HasPrefix(path, "/api/") ||
		strings.HasPrefix(path, "/k8s-api/") ||
		strings.HasPrefix(path, "/k8s-proxy/") ||
		strings.HasPrefix(path, "/mcp") {
		return false
	}
	dot := strings.LastIndexByte(path, '.')
	if dot < 0 {
		return false
	}
	return staticExts[strings.ToLower(path[dot:])]
}

// truncateForLog 按 rune 截断（不拆多字节字符），超长时加省略标记。
func truncateForLog(s string, max int) string {
	if len(s) <= max { // 字节数不超 ⇒ rune 数必不超，零分配快路径
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// roundMillis 把耗时折成毫秒、保留两位小数（0.01ms 精度足够看 p99）。
func roundMillis(d time.Duration) float64 {
	return math.Round(float64(d.Microseconds())/10) / 100
}
