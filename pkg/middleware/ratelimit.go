// 登录/OIDC 限流中间件 —— 对齐原版两个 Spring 过滤器：
//
//   - cn.kuboard.security.LoginRateLimitFilter
//     （精确路径 /api/login.kuboard.cn/v4/login，每 IP 默认 20 次/分钟）
//   - cn.kuboard.auth.oidc.OidcRateLimitFilter
//     （前缀 /api/anonymous.kuboard.cn/v4/oidc/，每 IP **共享**一张计数表：
//     login-start 默认 30、callback/finish 默认 60、logout 默认 10；
//     其余子路径不计数直接放行）
//
// 语义（逐条对照 Java）：
//   - 计数键 = 客户端 IP：X-Forwarded-For 首段（逗号前，trim），否则 remoteAddr。
//   - 固定 60 秒窗口：now - windowStartMs > 60000 时窗口重置（**严格大于**）；
//     每次请求先计数再判断 current > limit ⇒ 第 limit 个请求放行、之后截断。
//     被截断的请求**也计数**（incrementAndCheck 先自增）。
//   - IpWindow.lastAccessMs 只在创建时赋值、从不更新（Java 原样）⇒ 清扫按
//     「创建 5 分钟后过期」；且仅当窗口表 ≥10000 项才清扫。
//   - 429 体是**裸 ObjectMapper** 序列化的 KuboardResponse ⇒ timestamp 是**毫秒数**、
//     exception/data 为 null 原样输出（与应用级信封的 ISO 时间串/剔除 null 不同族）：
//     {"message":...,"exception":null,"code":429,"data":null,"timestamp":<millis>}
//     该响应由过滤器直接落盘 ⇒ **不带** Kb-Request-Id 与安全 6 头（实测原版429
//     只有 Content-Type/Content-Length/Date）⇒ 本中间件必须挂在 Contract 之前。
package middleware

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ipWindow 对应 Java OidcRateLimitFilter.IpWindow / LoginRateLimitFilter.IpWindow。
type ipWindow struct {
	startMs  int64 // 窗口起点
	count    int64 // 窗口内已计请求数（含被截断的）
	createMs int64 // lastAccessMs：Java 只在创建时赋值 ⇒ 清扫按创建时刻算
}

// ipLimiter 是每 IP 固定窗口计数器（对应过滤器实例字段 ipWindows）。
type ipLimiter struct {
	mu       sync.Mutex
	wins     map[string]*ipWindow
	sweeping atomic.Bool
}

func newIPLimiter() *ipLimiter {
	return &ipLimiter{wins: map[string]*ipWindow{}}
}

// allow 对齐 Java incrementAndCheck：先计数，current > limit 截断。
func (l *ipLimiter) allow(ip string, limit int) bool {
	now := time.Now().UnixMilli()
	l.mu.Lock()
	w, ok := l.wins[ip]
	if !ok {
		w = &ipWindow{startMs: now, createMs: now}
		l.wins[ip] = w
	}
	if now-w.startMs > 60000 {
		w.startMs = now
		w.count = 0
	}
	w.count++
	current := w.count
	l.mu.Unlock()
	if current > int64(limit) {
		return false
	}
	l.maybeSweep(now)
	return true
}

// maybeSweep 对齐 Java maybeSweep：≥10000 项才清理，创建 5 分钟后过期。
func (l *ipLimiter) maybeSweep(now int64) {
	l.mu.Lock()
	need := len(l.wins) >= 10000
	l.mu.Unlock()
	if !need || !l.sweeping.CompareAndSwap(false, true) {
		return
	}
	defer l.sweeping.Store(false)
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, w := range l.wins {
		if now-w.createMs > 5*60*1000 {
			delete(l.wins, k)
		}
	}
}

// rateClientIP 对齐 Java clientIp：XFF 逗号前首段，否则 remoteAddr（去端口）。
// ⚠️ 不用 hertz 的 ClientIP()：它的 XFF/可信代理语义与 Java getRemoteAddr 不同源。
func rateClientIP(c *app.RequestContext) string {
	xff := string(c.GetHeader("X-Forwarded-For"))
	if xff != "" {
		comma := strings.IndexByte(xff, ',')
		if comma > 0 {
			return strings.TrimSpace(xff[:comma])
		}
		return strings.TrimSpace(xff)
	}
	host, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return host
}

// writeRateLimited 落 429（裸 ObjectMapper 的 KuboardResponse 形态）。
func writeRateLimited(c *app.RequestContext, message string) {
	msg, _ := json.Marshal(message)
	body := `{"message":` + string(msg) +
		`,"exception":null,"code":429,"data":null,"timestamp":` +
		strconv.FormatInt(time.Now().UnixMilli(), 10) + `}`
	c.SetStatusCode(429)
	c.Response.Header.Set("Content-Type", "application/json;charset=UTF-8")
	c.Response.SetBodyString(body)
	c.Abort()
}

// LoginRateLimit 登录限流（对应 LoginRateLimitFilter）。
func LoginRateLimit(store *sysconf.Store) app.HandlerFunc {
	lim := newIPLimiter()
	return func(ctx context.Context, c *app.RequestContext) {
		if string(c.Request.URI().Path()) != "/api/login.kuboard.cn/v4/login" {
			c.Next(ctx)
			return
		}
		ip := rateClientIP(c)
		if ip == "" {
			c.Next(ctx)
			return
		}
		limit := 20 // LOGIN_PER_MIN_DEFAULT
		if store != nil {
			if cfg := store.LoadConfigLogin(); cfg != nil && cfg.LoginRateLimitPerIpPerMinute != nil {
				limit = *cfg.LoginRateLimitPerIpPerMinute
			}
		}
		if !lim.allow(ip, limit) {
			writeRateLimited(c, "登录尝试过于频繁，请稍后再试")
			return
		}
		c.Next(ctx)
	}
}

// OidcRateLimit OIDC 限流（对应 OidcRateLimitFilter）。
//
// ⚠️ login-start / callback / finish / logout **共享同一张每 IP 计数表**
// （Java 的 ipWindows 只按 IP 键），只是各自限额不同 —— 照抄这个 quirk。
func OidcRateLimit(store *sysconf.Store) app.HandlerFunc {
	lim := newIPLimiter()
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		if !strings.HasPrefix(path, "/api/anonymous.kuboard.cn/v4/oidc/") {
			c.Next(ctx)
			return
		}
		var limit int
		var cfg *sysconf.ConfigLogin
		if store != nil {
			cfg = store.LoadConfigLogin()
		}
		switch {
		case strings.HasSuffix(path, "/oidc/login-start"):
			limit = 30 // LOGIN_START_PER_MIN_DEFAULT
			if cfg != nil && cfg.OidcRateLimitLoginStartPerMinute != nil {
				limit = *cfg.OidcRateLimitLoginStartPerMinute
			}
		case strings.HasSuffix(path, "/oidc/callback"), strings.HasSuffix(path, "/oidc/finish"):
			limit = 60 // CALLBACK_PER_MIN_DEFAULT
			if cfg != nil && cfg.OidcRateLimitCallbackPerMinute != nil {
				limit = *cfg.OidcRateLimitCallbackPerMinute
			}
		case strings.HasSuffix(path, "/oidc/logout"):
			limit = 10 // ANONYMOUS_LOGOUT_PER_MIN_DEFAULT
			if cfg != nil && cfg.OidcRateLimitLogoutPerMinute != nil {
				limit = *cfg.OidcRateLimitLogoutPerMinute
			}
		default:
			// 其余 OIDC 子路径：不计数直接放行（Java 同）
			c.Next(ctx)
			return
		}
		ip := rateClientIP(c)
		if ip == "" {
			c.Next(ctx)
			return
		}
		if !lim.allow(ip, limit) {
			writeRateLimited(c, "OIDC rate limit exceeded")
			return
		}
		c.Next(ctx)
	}
}
