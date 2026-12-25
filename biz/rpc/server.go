package rpc

import (
	"errors"

	kitexserver "github.com/cloudwego/kitex/server"
	ekitkitex "github.com/oekit/kitex"
	kitexotel "github.com/oekit/kitex/observability/tracing/instrumentation/kitexotel"

	"github.com/yi-nology/kubuddy-service/biz/service"
	kubuddyrpcservice "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc/kubuddyrpcservice"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

// rpcxDiscoveryName 是 rpcx 包的发现名（服务端注册与客户端发现共用同一常量）。
const rpcxDiscoveryName = rpcx.DiscoveryName

// NewServer 构造 Kitex RPC server。
//
// opts 里的监听地址等选项由调用方（main.go）决定；本函数只负责**业务面**的
// 装配：业务错误桥 + OTel 链路。
//
// 业务错误桥服务端项（ekitkitex.WithBizErrorBridgeServer）：注册 TTHeader meta
// handler，把 handler 抛的类型化 BizStatusError 写进 biz-status 头 —— 缺注册则
// 业务错误被静默吞成假成功。WithBizErrorMapper 把应用错误→类型化业务错误挂
// 中间件出口单点生效（逐 return 点的人工映射纪律退役）。
//
// OTel 链路（kitexotel）：metainfo 接收 + server span（消费方注入的 traceparent
// 经 metainfo 恢复）。MetaHandlers 是 append 语义，与 TTHeader handler 并存；
// 未开 OTel 时全局 tracer 为 noop，零开销。
func NewServer(svc *service.Services, opts ...kitexserver.Option) kitexserver.Server {
	base := []kitexserver.Option{
		// OTel：上游 server suite（W3C 传播提取 + server span + TTHeader meta
		// handler）。未开 OTel 时全局 tracer 为 noop，零开销。
		kitexserver.WithSuite(kitexotel.NewServerTracingSuite()),
		ekitkitex.WithBizErrorBridgeServer(
			ekitkitex.WithBizErrorMapper(BizErrorMapper),
		),
	}
	base = append(base, opts...)
	return kubuddyrpcservice.NewServer(New(svc), base...)
}

// isClusterNotFound 判断错误是否是「集群不存在」。
func isClusterNotFound(err error) bool {
	return errors.Is(err, service.ErrClusterNotFound)
}

// isPlanForbidden 判断错误是否是「变更计划 owner 校验不通过」。
func isPlanForbidden(err error) bool {
	return errors.Is(err, service.ErrPlanForbidden)
}
