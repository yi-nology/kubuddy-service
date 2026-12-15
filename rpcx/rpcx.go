// Package rpcx 是 kubuddy 对内 RPC 的客户端侧适配（Kitex，契约 idl/rpc/kubuddy.thrift）。
//
// 服务间通信纪律（fuxi 平台）：S2S 一律 Kitex + oekit NNS 发现名，禁止 HTTP 直连；
// HTTP 直连只能登记为集成面白名单（降级）。
//
// 消费方（平台侧服务）引本模块取客户端构造器：
//
//	cli, err := rpcx.NewClient(rpcx.WithNNS(nnsClient), rpcx.WithAccessKey(token))
//
// 依赖方向：消费方 ← kubuddy（kitex_gen 归属本仓，放消费方会构成 module 环）。
//
// 服务发现：经 oekit NNS 按 DiscoveryName 解析实例（静态 → mock → 缓存 →
// discoverer(singleflight) → 降级缓存的降级链由 NNS 承担）；直连仅限测试回环、
// rpcsmoke 与本地 port-forward 调试（WithFallbackAddr）。
//
// 服务身份：机器 API Key（AK.SK）经 RPC metadata 传递（x-kubuddy-access-key），
// 与 REST 面同一套凭据表（kb_u_key_secret）⇒ 不引入第二套身份体系。
package rpcx

import (
	"context"
	"errors"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/kitex/client"
	"github.com/cloudwego/kitex/pkg/endpoint"
	ekitkitex "github.com/oekit/kitex"
	nnskitex "github.com/oekit/kitex/nns/kitex"
	kitexotel "github.com/oekit/kitex/observability/tracing/instrumentation/kitexotel"
	nnsclient "github.com/oekit/nns/client"

	kubuddyrpcservice "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc/kubuddyrpcservice"
)

const (
	// DiscoveryName 是 kubuddy RPC 端点在 NNS 的注册/发现名。
	//
	// 与 HTTP 短名 "kubuddy-service" **分名注册** —— NNS 的 Instance 是单端口模型，
	// 一个进程双端点各占一个名字，避免 HTTP/RPC 实例混出（octopus 同款口径）。
	DiscoveryName = "kubuddy-rpc"

	// DefaultFallbackAddr 是**不经服务发现**时的直连兜底地址。
	//
	// 仅供本地开发 / port-forward / 联调冒烟使用；服务间调用一律走 NNS。
	DefaultFallbackAddr = "127.0.0.1:9091"

	// AccessKeyMetaKey 是承载服务身份（机器 API Key）的 RPC metadata 键。
	//
	// 载体取 kitex 的 metainfo persistent value（随 TTHeader 传输协议上线，
	// 逐字节区分大小写 ⇒ 服务端必须用同一个常量读）。
	AccessKeyMetaKey = "x-kubuddy-access-key"

	// defaultRPCTimeout 是默认 RPC 超时。
	defaultRPCTimeout = 3 * time.Second

	// defaultConnectTimeout 是默认连接超时。
	defaultConnectTimeout = time.Second
)

// ErrMissingAccessKey 表示未配置服务身份凭据。
var ErrMissingAccessKey = errors.New("rpcx: access key is required (WithAccessKey)")

// options 是客户端构造参数。
type options struct {
	svcClient      *nnsclient.ServiceClient
	fallbackAddr   string
	rpcTimeout     time.Duration
	connectTimeout time.Duration
	accessKey      string
}

// Option 是客户端构造选项。
type Option func(*options)

// WithNNS 传入调用方进程的 NNS 客户端，按 DiscoveryName 解析实例。
//
// svcClient 为 nil ⇒ 退回 WithFallbackAddr 的直连形态。
func WithNNS(svcClient *nnsclient.ServiceClient) Option {
	return func(o *options) { o.svcClient = svcClient }
}

// WithFallbackAddr 设置直连兜底地址（不经服务发现）。
func WithFallbackAddr(addr string) Option {
	return func(o *options) { o.fallbackAddr = addr }
}

// WithRPCTimeout 设置 RPC 超时（默认 3s）。
func WithRPCTimeout(d time.Duration) Option {
	return func(o *options) { o.rpcTimeout = d }
}

// WithConnectTimeout 设置连接超时（默认 1s）。
func WithConnectTimeout(d time.Duration) Option {
	return func(o *options) { o.connectTimeout = d }
}

// WithAccessKey 设置服务身份凭据（机器 API Key，形如 `<AK>.`<SK>`）。
//
// 凭据随每次调用经 RPC metadata 透传（x-kubuddy-access-key）；
// 缺失时服务端拒绝调用（未认证 ⇒ 业务错误，不是静默放行）。
func WithAccessKey(token string) Option {
	return func(o *options) { o.accessKey = token }
}

// CallerCredentialFromContext 读取 RPC metadata 里的服务身份凭据。
//
// 服务端与客户端共用本函数 ⇒ 键名只有一处定义（大小写敏感，错了会静默断链）。
func CallerCredentialFromContext(ctx context.Context) string {
	v, _ := metainfo.GetPersistentValue(ctx, AccessKeyMetaKey)
	return v
}

// NewClient 构造 kubuddy RPC 客户端。
//
// 标准路径（服务间调用）：
//
//	cli, err := rpcx.NewClient(rpcx.WithNNS(svcClient), rpcx.WithAccessKey(token))
//
// 业务错误通路由 ekitkitex.WithBizErrorBridge 一站解决：
//   - 自动附加 TTHeaderFramed + ClientTTHeaderHandler —— 缺任一环节业务错误会被
//     静默吞成 (nil, nil) 假成功；
//   - 链内收敛类型化 BizStatusError ⇒ 调用方 errors.As 到 *ekit BizError。
//
// 服务端对称用 ekitkitex.WithBizErrorBridgeServer（见 biz/rpc）。
func NewClient(opts ...Option) (kubuddyrpcservice.Client, error) {
	o := &options{
		fallbackAddr:   DefaultFallbackAddr,
		rpcTimeout:     defaultRPCTimeout,
		connectTimeout: defaultConnectTimeout,
	}
	for _, opt := range opts {
		opt(o)
	}
	if o.accessKey == "" {
		return nil, ErrMissingAccessKey
	}

	var dial client.Option
	if o.svcClient != nil {
		// 服务发现：Kitex resolver 经 oekit NNS 解析 DiscoveryName 的实例。
		dial = client.WithResolver(nnskitex.NewResolver(o.svcClient))
	} else {
		// 直连兜底：无 NNS 的本地/联调形态。
		dial = client.WithHostPorts(o.fallbackAddr)
	}

	clientOpts := []client.Option{
		dial,
		client.WithRPCTimeout(o.rpcTimeout),
		client.WithConnectTimeout(o.connectTimeout),
		// 业务错误桥：类型化业务错误随 TTHeader biz-status 头返回。
		ekitkitex.WithBizErrorBridge(),
		// 服务身份随每次调用透传（metainfo persistent value）。
		client.WithMiddlewareBuilder(accessKeyMiddlewareBuilder(o.accessKey)),
	}
	// OTel 链路透传：metainfo handler + SpanContext 注入，与 ClientTTHeaderHandler
	// 是 append 语义共存（kitex MetaHandlers 聚合）。调用方进程未 tracing.Init
	// 时 span ctx 无效、零开销跳过。
	clientOpts = append(clientOpts, kitexotel.NewTracingClientOptions()...)
	return kubuddyrpcservice.NewClient(DiscoveryName, clientOpts...)
}

// accessKeyMiddlewareBuilder 把服务身份凭据注入 outgoing metainfo。
//
// 用 kitex 的 metainfo persistent value 承载：随 TTHeader 传输协议上线，
// 服务端经 metainfo.GetPersistentValue 读取（metainfo 的持久桶逐字节区分
// 大小写 ⇒ 键名两端必须一致 ⇒ 走 AccessKeyMetaKey 常量）。
func accessKeyMiddlewareBuilder(accessKey string) endpoint.MiddlewareBuilder {
	return func(ctx context.Context) endpoint.Middleware {
		return func(next endpoint.Endpoint) endpoint.Endpoint {
			return func(ctx context.Context, req, resp any) error {
				ctx = metainfo.WithPersistentValue(ctx, AccessKeyMetaKey, accessKey)
				return next(ctx, req, resp)
			}
		}
	}
}
