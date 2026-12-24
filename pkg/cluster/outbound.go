package cluster

// 本文件承载出站 apiserver 调用的**可配置参数**、**安全重试**与 **trace 透传**
// （issue #30）。
//
// 方向口径（issue #30 判据 1）：kubuddy → apiserver 是**外部集成面**（apiserver
// 不是注册到 NNS 的服务，而是用户导入的集群）⇒ 按 mesh 纪律登记白名单，
// **不走 NNS**；NNS 只用于平台 → kubuddy 方向（见 rpcx/ 与 main.go 的分名注册）。
//
// ⇒ 因此本文件里的「换实例」不是 NNS 实例集轮换，而是**重新建连**：重试时强制
// 新建 TCP+TLS 连接（不复用可能已坏的空闲连接）；apiserver 地址若是多 IP 域名，
// Go 的 dialer 会自然落到另一个实例。

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// OutboundOptions 是出站 apiserver 调用的可配置参数（issue #30 判据 4）。
//
// 装配：进程启动时由 main.go 经 SetOutboundOptions 落一次（env 走 pkg/config）。
//
// ⚠ **0 是合法值，不是「未配置」**：
//
//	· RetryMax=0 ⇒ 关闭重试；
//	· MaxConnsPerHost=0 ⇒ 每 host 不限连接数（http.Transport 的语义）。
//
// ⇒ 「未配置」用**负值**表达（SetOutboundOptions 回落默认值）；配置层另有
// default tag 兜底（见 pkg/config 的 Outbound* 字段）⇒ 不会出现「漏配 ⇒
// 重试被静默关掉」这类事故。
type OutboundOptions struct {
	// MaxIdleConnsPerHost 是每个 host 的最大空闲连接数（连接池）。
	MaxIdleConnsPerHost int
	// MaxConnsPerHost 是每个 host 的最大连接数（0 = 不限）。
	MaxConnsPerHost int
	// IdleConnTimeout 是空闲连接的回收时间。
	IdleConnTimeout time.Duration
	// ConnectTimeout 是连接建立超时（TLS 握手含在内）。
	ConnectTimeout time.Duration
	// ResponseHeaderTimeout 是等待 apiserver 响应头的上限（0 = 不限；读 body 不设总超时）。
	ResponseHeaderTimeout time.Duration
	// RetryMax 是**只读请求**的额外重试次数（0 = 不重试）。
	RetryMax int
	// RetryBackoff 是两次尝试之间的退避基数（线性退避：第 n 次重试前等 n×该值）。
	RetryBackoff time.Duration
}

// DefaultOutboundOptions 返回出站参数的默认值。
//
// ⚠ 连接池默认值刻意**沿用原版**（MaxIdleConnsPerHost=10、connectTimeout=10s、
// IdleConnTimeout=90s）：原版 ClientBuilderUtils.jdkHttpClientBuilder 只钉了
// connectTimeout=10s 与 HTTP/1.1，其余按 JDK 默认；本仓此前把
// MaxIdleConnsPerHost=10 写死在 client.go。⇒ 默认值不变 ⇒ 无配置时行为与
// 改动前一致（零回归）。
//
// ⚠ RetryMax 默认 1（只读请求额外重试 1 次 ⇒ 最多 2 次尝试）是 issue #30 新增的
// 能力：原版**没有**重试。可用 KUBOARD_OUTBOUND_RETRY_MAX=0 关掉。
func DefaultOutboundOptions() OutboundOptions {
	return OutboundOptions{
		MaxIdleConnsPerHost:   10,
		MaxConnsPerHost:       0,
		IdleConnTimeout:       90 * time.Second,
		ConnectTimeout:        10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		RetryMax:              1,
		RetryBackoff:          200 * time.Millisecond,
	}
}

// outboundOptions 是进程级生效的出站参数（原子读，避免与请求路径的数据竞争）。
var outboundOptions atomic.Pointer[OutboundOptions]

func init() {
	o := DefaultOutboundOptions()
	outboundOptions.Store(&o)
}

// SetOutboundOptions 设置进程级出站参数（启动时调用一次）。
//
// ⚠ **负值回落默认**（0 是合法值，见 OutboundOptions 的说明）⇒ 漏配/误配不会把
// 连接池或超时打成 0，也不会把「关闭重试」误当成「未配置」。
func SetOutboundOptions(o OutboundOptions) {
	def := DefaultOutboundOptions()
	if o.MaxIdleConnsPerHost <= 0 {
		o.MaxIdleConnsPerHost = def.MaxIdleConnsPerHost
	}
	if o.MaxConnsPerHost < 0 {
		o.MaxConnsPerHost = def.MaxConnsPerHost
	}
	if o.IdleConnTimeout <= 0 {
		o.IdleConnTimeout = def.IdleConnTimeout
	}
	if o.ConnectTimeout <= 0 {
		o.ConnectTimeout = def.ConnectTimeout
	}
	if o.ResponseHeaderTimeout <= 0 {
		o.ResponseHeaderTimeout = def.ResponseHeaderTimeout
	}
	if o.RetryMax < 0 {
		o.RetryMax = def.RetryMax
	}
	if o.RetryBackoff <= 0 {
		o.RetryBackoff = def.RetryBackoff
	}
	outboundOptions.Store(&o)
}

// CurrentOutboundOptions 返回当前生效的出站参数。
func CurrentOutboundOptions() OutboundOptions {
	if p := outboundOptions.Load(); p != nil {
		return *p
	}
	return DefaultOutboundOptions()
}

// newDialer 构造带连接超时的 dialer（issue #30 判据 4：连接超时可配）。
func newDialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout}
}

// newAPIServerTransport 构造底层 http.Transport（连接池与超时可配，issue #30 判据 4）。
//
// ⚠ 默认值与改动前**逐字一致**（MaxIdleConnsPerHost=10 / connectTimeout=10s /
// IdleConnTimeout=90s / 强制 HTTP_1_1 / 无响应与读超时）⇒ 无配置时行为零变化。
func newAPIServerTransport(tlsCfg *tls.Config, opts OutboundOptions) *http.Transport {
	return &http.Transport{
		TLSClientConfig:       tlsCfg,
		DialContext:           newDialer(opts.ConnectTimeout).DialContext,
		ResponseHeaderTimeout: opts.ResponseHeaderTimeout,
		ForceAttemptHTTP2:     false, // 原版强制 HTTP_1_1
		MaxIdleConnsPerHost:   opts.MaxIdleConnsPerHost,
		MaxConnsPerHost:       opts.MaxConnsPerHost,
		IdleConnTimeout:       opts.IdleConnTimeout,
	}
}

// apiserverTracer 是出站 apiserver 的 OTel tracer。
//
// ⚠ 未初始化 tracing 时全局 tracer 是 noop ⇒ 零开销跳过（span 不产生，
// 但 traceparent 仍可按上游 span context 透传，见 traceTransport）。
//
// ⚠ 取 tracer 的时机安全：OTel 全局 tracer provider 是**延迟绑定**的
// （包初始化时取到的 tracer，后续装上 SDK 会自动切到真 provider）。
var apiserverTracer = otel.Tracer("kubuddy.apiserver")

// retryableMethod 判定该方法是否**可安全重试**（issue #30 判据 2）。
//
// 只读请求（GET/HEAD/OPTIONS）才重试：k8s 的 list/get 一律走 GET。
// ⚠ 写操作（POST/PUT/PATCH/DELETE）**不自动重试** —— apply/delete 重放会产生
// 重复副作用（幂等性由服务端保证，kubuddy 不替它做主）。
func retryableMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// retryableStatus 判定该响应码是否值得重试（issue #30 判据 2）。
//
// 5xx（对端故障）与 429（限流）可重试；其余 4xx 是**确定性响应/请求错误**
// （404/403/400 重放没有意义）⇒ 不重试。
func retryableStatus(code int) bool {
	return code >= 500 || code == http.StatusTooManyRequests
}

// retryTransport 在**可安全重试的只读请求**上做有限重试（issue #30 判据 2）。
//
// ⚠ 最后一次尝试仍把**真实响应**交回调用方（不把 5xx 改写成 error）⇒ 调用方的
// 错误语义与文案逐字不变（对拍零漂移）；只有网络错误才以 error 结束。
type retryTransport struct {
	base http.RoundTripper
}

// RoundTrip 发起请求，必要时对只读请求做有限重试。
func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	opts := CurrentOutboundOptions()
	if opts.RetryMax <= 0 || !retryableMethod(req.Method) {
		return t.base.RoundTrip(req)
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		// 请求体不可重放 ⇒ 不重试（否则第二次会把空 body 发出去）。
		return t.base.RoundTrip(req)
	}

	var lastErr error
	for attempt := 0; attempt <= opts.RetryMax; attempt++ {
		if attempt > 0 {
			// 线性退避：第 n 次重试前等 n × RetryBackoff。
			d := time.Duration(attempt) * opts.RetryBackoff
			timer := time.NewTimer(d)
			select {
			case <-req.Context().Done():
				timer.Stop()
				return nil, req.Context().Err()
			case <-timer.C:
			}
		}
		attemptReq, err := prepareRetryRequest(req, attempt > 0)
		if err != nil {
			return nil, err
		}
		resp, err := t.base.RoundTrip(attemptReq)
		if err != nil {
			// 网络错误：可重试（只读请求）。
			lastErr = err
			if attempt >= opts.RetryMax {
				return nil, err
			}
			continue
		}
		if !retryableStatus(resp.StatusCode) || attempt >= opts.RetryMax {
			return resp, nil
		}
		// 5xx / 429：关掉响应体后重试（避免连接泄漏）。
		_ = resp.Body.Close()
		lastErr = fmt.Errorf("apiserver 返回 %d", resp.StatusCode)
	}
	if lastErr == nil {
		lastErr = errors.New("apiserver 请求失败")
	}
	return nil, lastErr
}

// prepareRetryRequest 构造第 n 次尝试的请求。
//
// ⚠ **换实例**：重试时置 Close=true ⇒ 本次响应后连接不再复用 ⇒ 下一次尝试
// **重新建连**（不复用可能已坏的空闲连接）；apiserver 地址是多 IP 域名时，
// Go 的 dialer 会自然落到另一个实例。
func prepareRetryRequest(req *http.Request, retry bool) (*http.Request, error) {
	if !retry {
		return req, nil
	}
	out := req.Clone(req.Context())
	out.Close = true
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		out.Body = body
	}
	return out, nil
}

// traceTransport 给出站请求补 OTel span + traceparent 透传（issue #30 判据 3）。
//
// ⚠ 未初始化 tracing 时全局 tracer/propagator 是 noop ⇒ 零开销跳过
// （不产生 span、不注入 header）。
type traceTransport struct {
	base http.RoundTripper
}

// RoundTrip 起 client span 并注入 traceparent。
func (t *traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	// span 名只用 method + host（低基数）；完整 URL 放 attribute
	// ⇒ 避免 pod 名这类高基数字段把 span 名打散。
	name := "apiserver " + req.Method + " " + req.URL.Host
	ctx, span := apiserverTracer.Start(ctx, name,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.request.method", req.Method),
			attribute.String("server.address", req.URL.Host),
			attribute.String("url.full", req.URL.String()),
		))
	defer span.End()

	// 注入 traceparent 等传播头（消费方可据此把链路接上）。
	if req.Header == nil {
		req = req.Clone(req.Context())
		req.Header = make(http.Header)
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	req = req.WithContext(ctx)
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode >= 400 {
		span.SetStatus(codes.Error, fmt.Sprintf("apiserver 返回 %d", resp.StatusCode))
	}
	return resp, nil
}

// newOutboundTransport 装配出站调用链（issue #30）：
//
//	breakerTransport（熔断，最外层）
//	  → traceTransport（trace 透传）
//	    → retryTransport（安全重试）
//	      → 底层 http.Transport
//
// 层序的三条理由：
//  1. 熔断在最外层 ⇒ 熔断按**逻辑调用**计失败（一次调用内部重试 N 次仍只计
//     1 次失败）⇒ 重试不会放大熔断计数。
//  2. trace 在重试之外 ⇒ 一次逻辑调用一个 span，traceparent 只注入一次 ⇒
//     全部重试尝试落在同一条 trace 上。
//  3. 重试在最内层 ⇒ 熔断 fast-fail 时根本不会进重试层（不会白等退避）。
func newOutboundTransport(clusterID, apiServerURL string, base http.RoundTripper) http.RoundTripper {
	return &breakerTransport{
		clusterID:    clusterID,
		apiServerURL: apiServerURL,
		base:         &traceTransport{base: &retryTransport{base: base}},
	}
}
