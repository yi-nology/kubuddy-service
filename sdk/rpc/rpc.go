// Package rpc 是 kubuddy 对内 Kitex RPC 面的客户端入口（契约 idl/rpc/kubuddy.thrift）。
//
// 与 sdk（REST）/ sdk/mcp（MCP）同属一套 SDK，是平台服务间只读调用的标准路径：
//   - 发现：经 oekit NNS 解析 DiscoveryName（"kubuddy-rpc"，端口随实例元数据下发）；
//     WithFallbackAddr 直连仅用于本地 / port-forward / 联调冒烟；
//   - 身份：机器 API Key（<AK>.<SK>），经 RPC metadata（x-kubuddy-access-key）透传；
//     变更计划类接口按凭据归属用户做 owner 校验；
//   - 错误：服务端类型化业务错误随 TTHeader biz-status 返回（40101/40301/40401/40001/50001）。
//
// 五个只读方法：ListClusters / GetCluster / ListK8sObjects / ListChangePlans / GetChangePlan。
// 写操作（导入/删除集群、审批/回滚计划）不在 RPC 契约内，请走 MCP 工具或 REST。
//
// 最小示例：
//
//	cli, err := rpc.NewClient(
//		rpc.WithNNS(nnsClient),
//		rpc.WithAccessKey("AK", "SK"),
//	)
//	if err != nil { ... }
//	resp, err := cli.ListClusters(ctx, &rpc.ListClustersReq{PageNum: ptr(int64(1)), PageSize: ptr(int64(20))})
package rpc

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	nnsclient "github.com/oekit/nns/client"

	gen "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc"
	kubuddyrpcservice "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc/kubuddyrpcservice"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

const (
	// DiscoveryName 是 kubuddy RPC 端点在 NNS 的发现名。
	DiscoveryName = rpcx.DiscoveryName
	// DefaultFallbackAddr 是直连兜底地址（仅本地 / 联调）。
	DefaultFallbackAddr = rpcx.DefaultFallbackAddr
)

// 与 rpcx 同源的错误与辅助函数。
var (
	// ErrMissingAccessKey 表示未配置服务身份凭据。
	ErrMissingAccessKey = rpcx.ErrMissingAccessKey
	// CallerCredentialFromContext 读取 RPC metadata 里的服务身份凭据（服务端对称使用）。
	CallerCredentialFromContext = rpcx.CallerCredentialFromContext
)

// Client 是生成的 Kitex 客户端接口。
type Client = kubuddyrpcservice.Client

// 生成的请求 / 响应与视图类型（类型别名，消费方无需直接引 kitex_gen）。
type (
	KubuddyCluster      = gen.KubuddyCluster
	ListClustersReq     = gen.ListClustersReq
	ListClustersResp    = gen.ListClustersResp
	GetClusterReq       = gen.GetClusterReq
	GetClusterResp      = gen.GetClusterResp
	K8sCacheItem        = gen.K8sCacheItem
	ListK8sObjectsReq   = gen.ListK8sObjectsReq
	ListK8sObjectsResp  = gen.ListK8sObjectsResp
	ChangePlan          = gen.ChangePlan
	ListChangePlansReq  = gen.ListChangePlansReq
	ListChangePlansResp = gen.ListChangePlansResp
	GetChangePlanReq    = gen.GetChangePlanReq
	GetChangePlanResp   = gen.GetChangePlanResp
)

type options struct {
	rpcxOpts []rpcx.Option
	key      string
	hasKey   bool
}

// Option 配置 RPC 客户端。
type Option func(*options) error

// WithNNS 传入调用方进程的 NNS 客户端，按 DiscoveryName 解析实例。
// svcClient 为 nil 时退回 WithFallbackAddr 的直连形态。
func WithNNS(svcClient *nnsclient.ServiceClient) Option {
	return func(o *options) error {
		o.rpcxOpts = append(o.rpcxOpts, rpcx.WithNNS(svcClient))
		return nil
	}
}

// WithFallbackAddr 设置直连兜底地址（不经服务发现，仅测试回环 / 本地 / 联调冒烟）。
func WithFallbackAddr(addr string) Option {
	return func(o *options) error {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return errors.New("sdk/rpc: fallback address is empty")
		}
		o.rpcxOpts = append(o.rpcxOpts, rpcx.WithFallbackAddr(addr))
		return nil
	}
}

// WithRPCTimeout 设置 RPC 超时（默认 3s）。
func WithRPCTimeout(d time.Duration) Option {
	return func(o *options) error {
		if d <= 0 {
			return errors.New("sdk/rpc: rpc timeout must be positive")
		}
		o.rpcxOpts = append(o.rpcxOpts, rpcx.WithRPCTimeout(d))
		return nil
	}
}

// WithConnectTimeout 设置连接超时（默认 1s）。
func WithConnectTimeout(d time.Duration) Option {
	return func(o *options) error {
		if d <= 0 {
			return errors.New("sdk/rpc: connect timeout must be positive")
		}
		o.rpcxOpts = append(o.rpcxOpts, rpcx.WithConnectTimeout(d))
		return nil
	}
}

// WithAccessKey 设置机器身份凭据（<AK>.<SK>，SDK 负责用 "." 拼接）。
func WithAccessKey(accessKey, secretKey string) Option {
	return func(o *options) error {
		if err := validateKeyPart("access key", accessKey); err != nil {
			return fmt.Errorf("sdk/rpc: %w", err)
		}
		if err := validateKeyPart("secret key", secretKey); err != nil {
			return fmt.Errorf("sdk/rpc: %w", err)
		}
		o.key = accessKey + "." + secretKey
		o.hasKey = true
		return nil
	}
}

// WithAccessKeyToken 直接设置已拼接好的 <AK>.<SK> 凭据串。
func WithAccessKeyToken(token string) Option {
	return func(o *options) error {
		token = strings.TrimSpace(token)
		if token == "" {
			return ErrMissingAccessKey
		}
		if hasSpaceOrControl(token) {
			return errors.New("sdk/rpc: access key token must not contain whitespace")
		}
		o.key = token
		o.hasKey = true
		return nil
	}
}

// NewClient 构造 kubuddy RPC 客户端（服务发现经 oekit NNS；无 NNS 时走默认直连兜底地址）。
func NewClient(opts ...Option) (Client, error) {
	o := &options{}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(o); err != nil {
			return nil, err
		}
	}
	if !o.hasKey || o.key == "" {
		return nil, ErrMissingAccessKey
	}
	o.rpcxOpts = append(o.rpcxOpts, rpcx.WithAccessKey(o.key))
	return rpcx.NewClient(o.rpcxOpts...)
}

func validateKeyPart(name, v string) error {
	if v == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.Contains(v, ".") || hasSpaceOrControl(v) {
		return fmt.Errorf("%s must not contain '.', whitespace, or control characters", name)
	}
	return nil
}

func hasSpaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}
