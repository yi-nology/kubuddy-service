package rpc

import "errors"

// RPC 面的类型化业务错误码（随 TTHeader biz-status 头返回给调用方）。
//
// 取值域与 HTTP 面同源（401/403/404/500）⇒ 调用方可直接按业务语义分类处理，
// 不必解析错误文案。
const (
	// CodeUnauthorized 表示凭据缺失或无效（未认证）。
	CodeUnauthorized int32 = 40101
	// CodeForbidden 表示身份有效但无权操作该资源。
	CodeForbidden int32 = 40301
	// CodeNotFound 表示目标资源不存在。
	CodeNotFound int32 = 40401
	// CodeInvalidArgument 表示请求参数不合法。
	CodeInvalidArgument int32 = 40001
	// CodeInternal 表示服务端内部错误。
	CodeInternal int32 = 50001
)

// BizError 是 RPC 面的类型化业务错误。
type BizError struct {
	// Code 是业务错误码（见本包常量）。
	Code int32
	// Message 是可读文案。
	Message string
}

// Error 实现 error。
func (e *BizError) Error() string { return e.Message }

// NewBizError 构造类型化业务错误。
func NewBizError(code int32, msg string) *BizError {
	return &BizError{Code: code, Message: msg}
}

// BizErrorMapper 把 handler 返回的应用错误映射为类型化业务错误（oekit kitex）。
//
// 注册位置：ekitkitex.WithBizErrorBridgeServer(ekitkitex.WithBizErrorMapper(...)）。
// 映射在**中间件出口**对所有 outbound error 单点生效 ⇒ 不依赖每个返回点的人工
// 映射纪律（漏映射的路径会以未类型化传输错误上抛，同服务内契约漂移）。
//
// ok=false ⇒ 该错误走原传输错误语义（未识别的错误不硬套业务码）。
func BizErrorMapper(err error) (int32, string, bool) {
	if be, ok := errors.AsType[*BizError](err); ok {
		return be.Code, be.Message, true
	}
	return 0, "", false
}
