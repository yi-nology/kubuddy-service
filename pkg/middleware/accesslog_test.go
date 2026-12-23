package middleware

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// ---- 测试替身：记录 slog 事件的 Handler ----

type recHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *recHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recHandler) WithGroup(string) slog.Handler      { return h }

func (h *recHandler) last() (slog.Record, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.records) == 0 {
		return slog.Record{}, false
	}
	return h.records[len(h.records)-1], true
}

func (h *recHandler) dump() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var sb strings.Builder
	for _, r := range h.records {
		sb.WriteString(r.Level.String())
		sb.WriteString(" ")
		sb.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool {
			sb.WriteString(" ")
			sb.WriteString(a.Key)
			sb.WriteString("=")
			sb.WriteString(a.Value.String())
			return true
		})
		sb.WriteString("\n")
	}
	return sb.String()
}

// withRecordingLogger 把 logx 默认 logger 换成记录器，测试结束自动还原。
func withRecordingLogger(t *testing.T) *recHandler {
	t.Helper()
	h := &recHandler{}
	prev := logx.Default()
	logx.SetDefault(logx.NewSlogLogger("test",
		logx.WithHandler(h), logx.WithLevel(logx.LevelDebug)))
	t.Cleanup(func() { logx.SetDefault(prev) })
	return h
}

// runChain 按 requestid_test.go 的既有写法跑一条链。
func runChain(c *app.RequestContext, handlers ...app.HandlerFunc) {
	c.SetHandlers(app.HandlersChain(handlers))
	c.Handlers()[0](context.Background(), c)
}

// ---- 1. 对拍面零影响（本中间件最关键的性质）----

// TestAccessLogDoesNotMutateResponse 钉住「只读」：与不挂 AccessLog 的基线相比，
// 状态码 / 响应头字节 / 响应体必须逐字节一致。本仓与原版对拍比较的正是这三样，
// 访问日志一旦碰了其中任何一样就会把对拍打红。
func TestAccessLogDoesNotMutateResponse(t *testing.T) {
	withRecordingLogger(t)

	writer := func(ctx context.Context, c *app.RequestContext) {
		c.Response.SetStatusCode(201)
		c.Response.Header.Set("Kb-Request-Id", "rid-fixed")
		c.Response.Header.Set("Content-Type", "application/json;charset=utf-8")
		c.Response.SetBodyString(`{"code":200,"data":"ok"}`)
	}

	build := func(withLog bool) *app.RequestContext {
		c := app.NewContext(0)
		c.Request.SetRequestURI("/api/login.kuboard.cn/v4/login?a=1")
		c.Request.Header.SetMethod("POST")
		chain := []app.HandlerFunc{RequestID()}
		if withLog {
			chain = append(chain, AccessLog())
		}
		chain = append(chain, writer)
		runChain(c, chain...)
		return c
	}

	base := build(false)
	withLog := build(true)

	if got, want := withLog.Response.StatusCode(), base.Response.StatusCode(); got != want {
		t.Errorf("状态码被改动: %d, 基线 %d", got, want)
	}
	if got, want := string(withLog.Response.Header.Header()), string(base.Response.Header.Header()); got != want {
		t.Errorf("响应头被改动:\n实际 %q\n基线 %q", got, want)
	}
	if got, want := string(withLog.Response.Body()), string(base.Response.Body()); got != want {
		t.Errorf("响应体被改动: %q, 基线 %q", got, want)
	}
}

// TestAccessLogDoesNotMutateShortCircuit 钉住「被闸短路的响应」也不受影响：
// 内层中间件 c.Abort() 后，AccessLog 仍必须只读。
func TestAccessLogDoesNotMutateShortCircuit(t *testing.T) {
	withRecordingLogger(t)

	abort := func(ctx context.Context, c *app.RequestContext) {
		c.Response.SetStatusCode(401)
		c.Response.Header.Del("Kb-Request-Id")
		c.Response.SetBodyString("unauthorized")
		c.Abort()
	}
	never := func(ctx context.Context, c *app.RequestContext) {
		t.Error("Abort 之后不应再执行后续 handler")
	}

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/auth.kuboard.cn/v4/users")
	c.Request.Header.SetMethod("GET")
	runChain(c, RequestID(), AccessLog(), abort, never)

	if c.Response.StatusCode() != 401 {
		t.Errorf("状态码 = %d, 期望 401", c.Response.StatusCode())
	}
	if string(c.Response.Body()) != "unauthorized" {
		t.Errorf("响应体 = %q", c.Response.Body())
	}
	if v := c.Response.Header.Peek("Kb-Request-Id"); len(v) != 0 {
		t.Errorf("内层删掉的响应头被 AccessLog 复活: %q", v)
	}
}

// TestAccessLogDoesNotConsumeBodyStream 钉住流式响应不被消费。
//
// hertz 的 Response.Body() 在 bodyStream != nil 时会**读完并关闭流**
// （protocol/response.go 的 BodyE / CloseBodyStream）⇒ 中间件后置读一次就会让
// chunked 响应丢 Transfer-Encoding。本测试钉住 IsBodyStream() 守卫有效。
func TestAccessLogDoesNotConsumeBodyStream(t *testing.T) {
	h := withRecordingLogger(t)

	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/x.kuboard.cn/v4/stream")
	c.Request.Header.SetMethod("GET")
	runChain(c, RequestID(), AccessLog(), func(ctx context.Context, rc *app.RequestContext) {
		rc.Response.SetBodyStream(pr, -1) // chunked
	})

	if !c.Response.IsBodyStream() {
		t.Fatal("AccessLog 消费了流式响应体（会丢 chunked / Transfer-Encoding）")
	}
	// io.Pipe 是**同步**的：写端阻塞直到读端消费。必须换 goroutine 写，
	// 否则同一 goroutine 先写后读会自死锁。
	go func() { _, _ = pw.Write([]byte("chunk")) }()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c.Response.BodyStream(), buf); err != nil {
		t.Fatalf("流已被消费或关闭: %v", err)
	}
	if string(buf) != "chunk" {
		t.Errorf("流内容 = %q, 期望 chunk", buf)
	}
	if dump := h.dump(); !strings.Contains(dump, "bytes=-1") {
		t.Errorf("流式响应的 bytes 应记 -1: %s", dump)
	}
}

// ---- 2. panic 语义不变 ----

// TestAccessLogPanicPropagates 钉住「不吞 panic」：内层没有 Recovery 时，
// panic 必须原样传播（否则等于悄悄改了框架行为）。
func TestAccessLogPanicPropagates(t *testing.T) {
	withRecordingLogger(t)

	boom := func(ctx context.Context, c *app.RequestContext) { panic("boom-42") }

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("panic 应原样传播，却被吞掉了")
		}
		if s, _ := r.(string); s != "boom-42" {
			t.Errorf("panic 值被改动: %v", r)
		}
	}()

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/x.kuboard.cn/v4/y")
	c.Request.Header.SetMethod("GET")
	runChain(c, AccessLog(), boom)
}

// ---- 3. 绝不打印凭据 ----

// TestAccessLogNoSecretsInLog 钉住安全性质：日志里不得出现 Authorization / Cookie /
// query 的**值**、请求体、响应体、以及 jti；query 只允许出现键名。
func TestAccessLogNoSecretsInLog(t *testing.T) {
	h := withRecordingLogger(t)

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/login.kuboard.cn/v4/login?token=SECRET_QUERY_TOKEN&password=SECRET_QUERY_PWD&dup=1&dup=2")
	c.Request.Header.SetMethod("POST")
	c.Request.Header.Set("Authorization", "Bearer SECRET_JWT_VALUE")
	c.Request.Header.Set("Cookie", "SESSION=SECRET_COOKIE_VALUE")
	claims := &auth.Claims{Username: "alice", Source: "local"}
	claims.ID = "SECRET_JTI_VALUE"
	c.Set("kb-jwt-claims", claims)
	runChain(c, RequestID(), AccessLog(), func(ctx context.Context, rc *app.RequestContext) {
		rc.Response.SetStatusCode(200)
		rc.Response.SetBodyString("SECRET_RESPONSE_BODY")
	})

	dump := h.dump()
	for _, secret := range []string{
		"SECRET_QUERY_TOKEN", "SECRET_QUERY_PWD", "SECRET_JWT_VALUE",
		"SECRET_COOKIE_VALUE", "SECRET_RESPONSE_BODY", "SECRET_JTI_VALUE",
	} {
		if strings.Contains(dump, secret) {
			t.Errorf("日志泄漏了敏感值 %s:\n%s", secret, dump)
		}
	}
	// 键名与用户名必须出现（否则日志没有可用性）
	for _, want := range []string{"token", "password", "dup", "alice", "local"} {
		if !strings.Contains(dump, want) {
			t.Errorf("日志缺少字段 %q:\n%s", want, dump)
		}
	}
}

// ---- 4. 分级 ----

func TestAccessLogLevels(t *testing.T) {
	cases := []struct {
		name   string
		path   string
		status int
		want   slog.Level
	}{
		{"5xx 走 Error", "/api/a.kuboard.cn/v4/x", 500, slog.LevelError},
		{"401 走 Warn", "/api/a.kuboard.cn/v4/x", 401, slog.LevelWarn},
		{"403 走 Warn", "/api/a.kuboard.cn/v4/x", 403, slog.LevelWarn},
		{"404 走 Info", "/api/a.kuboard.cn/v4/x", 404, slog.LevelInfo},
		{"API 200 走 Info", "/api/a.kuboard.cn/v4/x", 200, slog.LevelInfo},
		{"静态资源 200 走 Debug", "/assets/index-abc123.js", 200, slog.LevelDebug},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := withRecordingLogger(t)
			c := app.NewContext(0)
			c.Request.SetRequestURI(tc.path)
			c.Request.Header.SetMethod("GET")
			runChain(c, RequestID(), AccessLog(), func(ctx context.Context, rc *app.RequestContext) {
				rc.Response.SetStatusCode(tc.status)
			})
			r, ok := h.last()
			if !ok {
				t.Fatal("没有产生日志")
			}
			if r.Level != tc.want {
				t.Errorf("级别 = %s, 期望 %s", r.Level, tc.want)
			}
		})
	}
}

// ---- 5. 纯函数 ----

func TestIsStaticAssetPath(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"/assets/index-abc.js", true},
		{"/assets/index-abc.CSS", true},
		{"/favicon.ico", true},
		{"/", false},
		{"/helm/releases", false},
		// 契约域名段带点，但是 API 不是静态资源
		{"/api/login.kuboard.cn/v4/login", false},
		{"/k8s-api/c1/api/v1/namespaces", false},
		{"/k8s-proxy/c1/api/v1/x", false},
		{"/mcp", false},
		// 未列入白名单的扩展名不降级（保守：宁可多打日志）
		{"/x.unknown", false},
	}
	for _, tc := range cases {
		if got := isStaticAssetPath(tc.in); got != tc.want {
			t.Errorf("isStaticAssetPath(%q) = %v, 期望 %v", tc.in, got, tc.want)
		}
	}
}

func TestAccessLogQueryKeys(t *testing.T) {
	cases := []struct {
		uri  string
		want string
	}{
		{"/p", ""},
		{"/p?b=2&a=1", "a,b"},
		{"/p?a=1&a=2", "a"}, // 去重
		{"/p?token=zzz", "token"},
	}
	for _, tc := range cases {
		c := app.NewContext(0)
		c.Request.SetRequestURI(tc.uri)
		if got := accessLogQueryKeys(c); got != tc.want {
			t.Errorf("accessLogQueryKeys(%q) = %q, 期望 %q", tc.uri, got, tc.want)
		}
	}

	// 超量截断：20 个键 ⇒ 前 16 个 + 余量标记
	var sb strings.Builder
	sb.WriteString("/p?")
	for i := range 20 {
		if i > 0 {
			sb.WriteString("&")
		}
		sb.WriteString("k")
		sb.WriteString(string(rune('a' + i)))
		sb.WriteString("=v")
	}
	c := app.NewContext(0)
	c.Request.SetRequestURI(sb.String())
	got := accessLogQueryKeys(c)
	if !strings.HasSuffix(got, ",+4") {
		t.Errorf("超量截断应带余量标记 ,+4，实际 %q", got)
	}
	if n := strings.Count(got, ",") + 1; n != maxLogQueryKeys+1 {
		t.Errorf("截断后键数 = %d, 期望 %d", n, maxLogQueryKeys+1)
	}
}

func TestTruncateForLog(t *testing.T) {
	if got := truncateForLog("abc", 10); got != "abc" {
		t.Errorf("短串不应改动: %q", got)
	}
	long := strings.Repeat("中", 600)
	got := truncateForLog(long, maxLogPathLen)
	if n := len([]rune(got)); n != maxLogPathLen+1 { // +1 = 省略号
		t.Errorf("截断后 rune 数 = %d, 期望 %d", n, maxLogPathLen+1)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("截断应带省略号: %q", got[len(got)-8:])
	}
	if strings.ContainsRune(got, 0xFFFD) {
		t.Error("截断拆散了多字节字符")
	}
}

func TestRoundMillis(t *testing.T) {
	cases := []struct {
		us   int64
		want float64
	}{
		{0, 0},
		{1000, 1},
		{1234, 1.23},
		{1500, 1.5},
		{999999, 1000},
	}
	for _, tc := range cases {
		if got := roundMillis(time.Duration(tc.us) * time.Microsecond); got != tc.want {
			t.Errorf("roundMillis(%dµs) = %v, 期望 %v", tc.us, got, tc.want)
		}
	}
}

// TestAccessLogEnabled 钉住启动期配置注入开关（YAML/环境变量解析在 pkg/config）。
func TestAccessLogEnabled(t *testing.T) {
	prev := AccessLogEnabled()
	t.Cleanup(func() { SetAccessLogEnabled(prev) })

	SetAccessLogEnabled(false)
	if AccessLogEnabled() {
		t.Error("SetAccessLogEnabled(false) 后 AccessLogEnabled() 应为 false")
	}
	SetAccessLogEnabled(true)
	if !AccessLogEnabled() {
		t.Error("SetAccessLogEnabled(true) 后 AccessLogEnabled() 应为 true")
	}
}

// TestAccessLogDisabledSkipsLogging 钉住关闭开关真的不产生日志。
func TestAccessLogDisabledSkipsLogging(t *testing.T) {
	prev := AccessLogEnabled()
	SetAccessLogEnabled(false)
	t.Cleanup(func() { SetAccessLogEnabled(prev) })
	h := withRecordingLogger(t)
	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/a.kuboard.cn/v4/x")
	c.Request.Header.SetMethod("GET")
	runChain(c, RequestID(), AccessLog(), func(ctx context.Context, rc *app.RequestContext) {
		rc.Response.SetStatusCode(200)
	})
	if _, ok := h.last(); ok {
		t.Errorf("关闭后不应有日志:\n%s", h.dump())
	}
}
