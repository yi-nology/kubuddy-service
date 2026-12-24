package cluster

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ── 测试脚手架 ────────────────────────────────────────────────────────────

// stubRoundTripper 是可控的出站桩：记录尝试次数，按脚本依次返回状态码/错误。
type stubRoundTripper struct {
	attempts int
	// statuses 按顺序返回的状态码；用尽后重复最后一个。
	statuses []int
	// errs 按顺序返回的错误；nil 表示该次返回正常响应。
	errs []error
	// reqs 记录每次尝试的请求（用于断言换实例语义）。
	reqs []*http.Request
}

func (s *stubRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	s.attempts++
	s.reqs = append(s.reqs, req)
	i := s.attempts - 1
	if len(s.errs) > 0 {
		// 错误脚本用尽后重复最后一个（与 statuses 同口径）。
		idx := i
		if idx >= len(s.errs) {
			idx = len(s.errs) - 1
		}
		if e := s.errs[idx]; e != nil {
			return nil, e
		}
	}
	code := http.StatusOK
	if len(s.statuses) > 0 {
		if i < len(s.statuses) {
			code = s.statuses[i]
		} else {
			code = s.statuses[len(s.statuses)-1]
		}
	}
	return &http.Response{
		StatusCode: code,
		Body:       io.NopCloser(strings.NewReader("stub-body")),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

// withOutboundOptions 临时设置出站参数并在用例结束后还原。
func withOutboundOptions(t *testing.T, o OutboundOptions) {
	t.Helper()
	old := CurrentOutboundOptions()
	SetOutboundOptions(o)
	t.Cleanup(func() { SetOutboundOptions(old) })
}

// newGetReq 造一个只读出站请求。
func newGetReq(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://api.example.com/api/v1/namespaces/default/pods", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	return req
}

// ── 参数默认值 ────────────────────────────────────────────────────────────

// TestOutboundDefaults 钉住出站参数的默认值（连接池三项沿用原版写死值）。
func TestOutboundDefaults(t *testing.T) {
	o := DefaultOutboundOptions()
	if o.MaxIdleConnsPerHost != 10 {
		t.Fatalf("MaxIdleConnsPerHost 默认应 10，实际 %d", o.MaxIdleConnsPerHost)
	}
	if o.MaxConnsPerHost != 0 {
		t.Fatalf("MaxConnsPerHost 默认应 0（不限），实际 %d", o.MaxConnsPerHost)
	}
	if o.IdleConnTimeout != 90*time.Second {
		t.Fatalf("IdleConnTimeout 默认应 90s，实际 %s", o.IdleConnTimeout)
	}
	if o.ConnectTimeout != 10*time.Second {
		t.Fatalf("ConnectTimeout 默认应 10s，实际 %s", o.ConnectTimeout)
	}
	if o.RetryMax != 1 {
		t.Fatalf("RetryMax 默认应 1，实际 %d", o.RetryMax)
	}
	if o.RetryBackoff != 200*time.Millisecond {
		t.Fatalf("RetryBackoff 默认应 200ms，实际 %s", o.RetryBackoff)
	}
}

// TestOutboundOptionsFallback 钉住「负值回落默认、0 是合法值」的语义。
func TestOutboundOptionsFallback(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{})
	o := CurrentOutboundOptions()
	if o.MaxIdleConnsPerHost != 10 {
		t.Fatalf("MaxIdleConnsPerHost 应回落默认 10，实际 %d", o.MaxIdleConnsPerHost)
	}
	if o.IdleConnTimeout != 90*time.Second {
		t.Fatalf("IdleConnTimeout 应回落默认 90s，实际 %s", o.IdleConnTimeout)
	}
	if o.ConnectTimeout != 10*time.Second {
		t.Fatalf("ConnectTimeout 应回落默认 10s，实际 %s", o.ConnectTimeout)
	}
	if o.RetryBackoff != 200*time.Millisecond {
		t.Fatalf("RetryBackoff 应回落默认 200ms，实际 %s", o.RetryBackoff)
	}
	// 0 是合法值：RetryMax=0 ⇒ 关闭重试；MaxConnsPerHost=0 ⇒ 不限连接数。
	if o.RetryMax != 0 {
		t.Fatalf("RetryMax=0 应被保留（关闭重试），实际 %d", o.RetryMax)
	}
	if o.MaxConnsPerHost != 0 {
		t.Fatalf("MaxConnsPerHost=0 应被保留（不限），实际 %d", o.MaxConnsPerHost)
	}

	// 负值 = 未配置 ⇒ 回落默认。
	withOutboundOptions(t, OutboundOptions{
		MaxIdleConnsPerHost: -1,
		MaxConnsPerHost:     -1,
		IdleConnTimeout:     -1,
		ConnectTimeout:      -1,
		RetryMax:            -1,
		RetryBackoff:        -1,
	})
	o = CurrentOutboundOptions()
	d := DefaultOutboundOptions()
	if o.MaxIdleConnsPerHost != d.MaxIdleConnsPerHost ||
		o.MaxConnsPerHost != d.MaxConnsPerHost ||
		o.IdleConnTimeout != d.IdleConnTimeout ||
		o.ConnectTimeout != d.ConnectTimeout ||
		o.RetryMax != d.RetryMax ||
		o.RetryBackoff != d.RetryBackoff {
		t.Fatalf("负值应全部回落默认：%+v", o)
	}
}

// TestOutboundDefaultsMatchConfigLayer 钉住「配置层默认值」与「包内默认值」
// 逐条一致 ⇒ 两层不会各改一处而漂移（issue #30 判据 4 的配置面）。
func TestOutboundDefaultsMatchConfigLayer(t *testing.T) {
	// 清掉可能污染的环境变量（env 命中即覆盖，含显式 0）。
	for _, k := range []string{
		"KUBOARD_OUTBOUND_MAX_IDLE_CONNS_PER_HOST",
		"KUBOARD_OUTBOUND_MAX_CONNS_PER_HOST",
		"KUBOARD_OUTBOUND_IDLE_CONN_TIMEOUT",
		"KUBOARD_OUTBOUND_CONNECT_TIMEOUT",
		"KUBOARD_OUTBOUND_RESPONSE_HEADER_TIMEOUT",
		"KUBOARD_OUTBOUND_RETRY_MAX",
		"KUBOARD_OUTBOUND_RETRY_BACKOFF",
	} {
		if v, ok := os.LookupEnv(k); ok {
			t.Cleanup(func() { _ = os.Setenv(k, v) })
			_ = os.Unsetenv(k)
		}
	}
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("装载配置失败: %v", err)
	}
	d := DefaultOutboundOptions()
	if cfg.OutboundMaxIdleConnsPerHost != d.MaxIdleConnsPerHost {
		t.Fatalf("配置层 MaxIdleConnsPerHost=%d，包内默认=%d（应一致）",
			cfg.OutboundMaxIdleConnsPerHost, d.MaxIdleConnsPerHost)
	}
	if cfg.OutboundMaxConnsPerHost != d.MaxConnsPerHost {
		t.Fatalf("配置层 MaxConnsPerHost=%d，包内默认=%d（应一致）",
			cfg.OutboundMaxConnsPerHost, d.MaxConnsPerHost)
	}
	if cfg.OutboundIdleConnTimeout != d.IdleConnTimeout {
		t.Fatalf("配置层 IdleConnTimeout=%s，包内默认=%s（应一致）",
			cfg.OutboundIdleConnTimeout, d.IdleConnTimeout)
	}
	if cfg.OutboundConnectTimeout != d.ConnectTimeout {
		t.Fatalf("配置层 ConnectTimeout=%s，包内默认=%s（应一致）",
			cfg.OutboundConnectTimeout, d.ConnectTimeout)
	}
	if cfg.OutboundResponseHeaderTimeout != d.ResponseHeaderTimeout {
		t.Fatalf("配置层 ResponseHeaderTimeout=%s，包内默认=%s（应一致）",
			cfg.OutboundResponseHeaderTimeout, d.ResponseHeaderTimeout)
	}
	if cfg.OutboundRetryMax != d.RetryMax {
		t.Fatalf("配置层 RetryMax=%d，包内默认=%d（应一致）", cfg.OutboundRetryMax, d.RetryMax)
	}
	if cfg.OutboundRetryBackoff != d.RetryBackoff {
		t.Fatalf("配置层 RetryBackoff=%s，包内默认=%s（应一致）",
			cfg.OutboundRetryBackoff, d.RetryBackoff)
	}
}

// ── 安全重试 ──────────────────────────────────────────────────────────────

// TestRetryTransportRetries5xxOnReadOnly 只读请求遇 5xx ⇒ 重试到成功。
func TestRetryTransportRetries5xxOnReadOnly(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 2, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{statuses: []int{500, 502, 200}}
	rt := &retryTransport{base: stub}

	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("最终状态码应 200，实际 %d", resp.StatusCode)
	}
	if stub.attempts != 3 {
		t.Fatalf("应尝试 3 次（2 次重试），实际 %d", stub.attempts)
	}
}

// TestRetryTransportDoesNotRetryWriteMethods 写操作**不重试**（issue 判据 2）。
func TestRetryTransportDoesNotRetryWriteMethods(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 2, RetryBackoff: time.Millisecond})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		stub := &stubRoundTripper{statuses: []int{500}}
		rt := &retryTransport{base: stub}
		req, err := http.NewRequest(method, "https://api.example.com/api/v1/namespaces/default/pods", nil)
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s 不应报错: %v", method, err)
		}
		_ = resp.Body.Close()
		if stub.attempts != 1 {
			t.Fatalf("%s 是写操作，不应重试（实际尝试 %d 次）", method, stub.attempts)
		}
	}
}

// TestRetryTransportDoesNotRetry4xx 4xx 是确定性答复 ⇒ 不重试。
func TestRetryTransportDoesNotRetry4xx(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 2, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{statuses: []int{404}}
	rt := &retryTransport{base: stub}
	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	if stub.attempts != 1 {
		t.Fatalf("404 不应重试（实际尝试 %d 次）", stub.attempts)
	}
}

// TestRetryTransportRetries429 429（限流）可重试。
func TestRetryTransportRetries429(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 1, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{statuses: []int{429, 200}}
	rt := &retryTransport{base: stub}
	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	if stub.attempts != 2 {
		t.Fatalf("429 应重试 1 次（实际尝试 %d 次）", stub.attempts)
	}
}

// TestRetryTransportReturnsLastRealResponse 重试用尽后**仍把真实响应交回**
// （不改写成 error）⇒ 调用方的错误语义与文案不变。
func TestRetryTransportReturnsLastRealResponse(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 1, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{statuses: []int{500}}
	rt := &retryTransport{base: stub}
	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("最后一次尝试应返回真实响应而不是 error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("状态码应保持 500，实际 %d", resp.StatusCode)
	}
	if stub.attempts != 2 {
		t.Fatalf("应尝试 2 次（1 次重试），实际 %d", stub.attempts)
	}
}

// TestRetryTransportRetriesNetworkError 网络错误可重试；用尽后以 error 结束。
func TestRetryTransportRetriesNetworkError(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 1, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{errs: []error{errors.New("dial tcp: 连接被拒绝"), nil}, statuses: []int{200}}
	rt := &retryTransport{base: stub}
	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("重试后应成功: %v", err)
	}
	_ = resp.Body.Close()
	if stub.attempts != 2 {
		t.Fatalf("应尝试 2 次，实际 %d", stub.attempts)
	}

	// 全失败 ⇒ 以 error 结束（调用方看到的仍是 I/O 错误口径）。
	stub2 := &stubRoundTripper{errs: []error{errors.New("dial tcp: 连接被拒绝")}}
	rt2 := &retryTransport{base: stub2}
	resp2, err2 := rt2.RoundTrip(newGetReq(t))
	if resp2 != nil {
		_ = resp2.Body.Close()
	}
	if err2 == nil {
		t.Fatal("网络错误用尽后应以 error 结束")
	}
	if stub2.attempts != 2 {
		t.Fatalf("应尝试 2 次，实际 %d", stub2.attempts)
	}
}

// TestRetryTransportSwitchesConnectionOnRetry 「换实例」：重试那次**不复用**
// 上一轮的连接（Close=true ⇒ 强制新建连接）。
func TestRetryTransportSwitchesConnectionOnRetry(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 1, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{statuses: []int{500, 200}}
	rt := &retryTransport{base: stub}
	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	if len(stub.reqs) != 2 {
		t.Fatalf("应记录 2 次尝试，实际 %d", len(stub.reqs))
	}
	if stub.reqs[0].Close {
		t.Fatal("首次尝试不应置 Close（连接可复用）")
	}
	if !stub.reqs[1].Close {
		t.Fatal("重试那次应置 Close=true（不复用旧连接 ⇒ 重新建连）")
	}
}

// TestRetryTransportDisabled 重试关闭时行为与改动前一致（只发一次）。
func TestRetryTransportDisabled(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 0, RetryBackoff: time.Millisecond})
	stub := &stubRoundTripper{statuses: []int{500}}
	rt := &retryTransport{base: stub}
	resp, err := rt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	if stub.attempts != 1 {
		t.Fatalf("重试关闭时应只尝试 1 次，实际 %d", stub.attempts)
	}
}

// ── trace 透传 ────────────────────────────────────────────────────────────

// recordingPropagator 记录注入动作（证明透传链路被走到）。
type recordingPropagator struct {
	calls int
}

func (p *recordingPropagator) Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	p.calls++
	carrier.Set("x-test-propagated", "1")
}

func (p *recordingPropagator) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	return ctx
}

func (p *recordingPropagator) Fields() []string { return []string{"x-test-propagated"} }

// TestTraceTransportInjectsPropagatorHeader 出站请求带上传播头（issue 判据 3）。
func TestTraceTransportInjectsPropagatorHeader(t *testing.T) {
	old := otel.GetTextMapPropagator()
	rec := &recordingPropagator{}
	otel.SetTextMapPropagator(rec)
	t.Cleanup(func() { otel.SetTextMapPropagator(old) })

	stub := &stubRoundTripper{}
	tt := &traceTransport{base: stub}
	req := newGetReq(t)
	resp, err := tt.RoundTrip(req)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	if rec.calls != 1 {
		t.Fatalf("传播器应被调用 1 次，实际 %d", rec.calls)
	}
	if got := stub.reqs[0].Header.Get("x-test-propagated"); got != "1" {
		t.Fatalf("传播头应落到出站请求上，实际 %q", got)
	}
}

// TestTraceTransportInjectsTraceparent 上游 span context 有效时 ⇒ 出站请求
// 带 traceparent（真正的链路透传）。
func TestTraceTransportInjectsTraceparent(t *testing.T) {
	old := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(old) })

	stub := &stubRoundTripper{}
	tt := &traceTransport{base: stub}

	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:     trace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		TraceFlags: trace.FlagsSampled,
	})
	req := newGetReq(t).WithContext(trace.ContextWithSpanContext(context.Background(), sc))

	resp, err := tt.RoundTrip(req)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	tp := stub.reqs[0].Header.Get("traceparent")
	if tp == "" {
		t.Fatal("出站请求应带 traceparent")
	}
	if !strings.Contains(tp, "0102030405060708090a0b0c0d0e0f10") {
		t.Fatalf("traceparent 的 trace id 应与上游一致，实际 %q", tp)
	}
}

// ── 装配与连接池 ──────────────────────────────────────────────────────────

// TestNewOutboundTransportBreakerIsOutermost 熔断在最外层：熔断打开时
// 根本不会发请求（也不会进重试层白等退避）。
func TestNewOutboundTransportBreakerIsOutermost(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{RetryMax: 1, RetryBackoff: 50 * time.Millisecond})
	id := "chain-breaker-test"
	defer RecordCircuitSuccess(id)

	stub := &stubRoundTripper{statuses: []int{500}}
	tr := newOutboundTransport(id, "https://api.example.com", stub)

	// 3 次 5xx ⇒ 熔断打开
	for range 3 {
		resp, err := tr.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		_ = resp.Body.Close()
	}
	if !CircuitIsOpen(id) {
		t.Fatal("3 次 5xx 应打开熔断")
	}
	before := stub.attempts
	resp, err := tr.RoundTrip(newGetReq(t))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !IsCircuitOpenError(err) {
		t.Fatalf("熔断打开时应 fast-fail，实际 err=%v", err)
	}
	if stub.attempts != before {
		t.Fatalf("熔断打开后不应再发请求（实际多发 %d 次）", stub.attempts-before)
	}
}

// TestBuildClientUsesConfiguredPool 出站连接池与超时**可配**（issue 判据 4）。
func TestBuildClientUsesConfiguredPool(t *testing.T) {
	withOutboundOptions(t, OutboundOptions{
		MaxIdleConnsPerHost: 3,
		MaxConnsPerHost:     7,
		IdleConnTimeout:     11 * time.Second,
		ConnectTimeout:      13 * time.Second,
		RetryMax:            2,
		RetryBackoff:        time.Millisecond,
	})

	row := &db.TableCluster{
		ID:               "pool-config-test",
		APIServerURL:     "https://api.example.com",
		ImportType:       ImportTypeToken,
		ImportSecretInfo: "test-token",
	}
	cli, err := BuildClient(row)
	if err != nil {
		t.Fatalf("构造客户端失败: %v", err)
	}
	bt, ok := cli.HTTP.Transport.(*breakerTransport)
	if !ok {
		t.Fatalf("传输链最外层应是 breakerTransport，实际 %T", cli.HTTP.Transport)
	}
	tt, ok := bt.base.(*traceTransport)
	if !ok {
		t.Fatalf("第二层应是 traceTransport，实际 %T", bt.base)
	}
	rt, ok := tt.base.(*retryTransport)
	if !ok {
		t.Fatalf("第三层应是 retryTransport，实际 %T", tt.base)
	}
	base, ok := rt.base.(*http.Transport)
	if !ok {
		t.Fatalf("最内层应是 http.Transport，实际 %T", rt.base)
	}
	if base.MaxIdleConnsPerHost != 3 {
		t.Fatalf("MaxIdleConnsPerHost 应为 3，实际 %d", base.MaxIdleConnsPerHost)
	}
	if base.MaxConnsPerHost != 7 {
		t.Fatalf("MaxConnsPerHost 应为 7，实际 %d", base.MaxConnsPerHost)
	}
	if base.IdleConnTimeout != 11*time.Second {
		t.Fatalf("IdleConnTimeout 应为 11s，实际 %s", base.IdleConnTimeout)
	}
}

// TestNewDialerTimeout 连接超时可配（issue 判据 4）。
func TestNewDialerTimeout(t *testing.T) {
	d := newDialer(13 * time.Second)
	if d.Timeout != 13*time.Second {
		t.Fatalf("dial 超时应为 13s，实际 %s", d.Timeout)
	}
}
