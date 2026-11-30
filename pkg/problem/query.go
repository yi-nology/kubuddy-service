package problem

import "errors"

// QueryConvertError 表示 **query 参数类型转换失败**。
//
// 对齐原版 Spring 的 MethodArgumentTypeMismatchException：
//
//	400 + application/problem+json
//	{"type":"about:blank","title":"Bad Request","status":400,
//	 "detail":"Failed to convert 'pageNum' with value: 'abc'",
//	 "instance":"/api/..."}
//
// ⚠️ 与「body 读不出来」的 400（detail="Failed to read request"）是**两种**形态，
// 不能混为一谈：前者是参数绑定失败，后者是请求体解析失败。
//
// 落点：biz/service 的 query 绑定层（springQueryConvertSpec）产出，handler 侧
// 按类型分派（tools/fix_query_params.py 写进生成链）。
type QueryConvertError struct {
	// Detail 是原版 ProblemDetail 的 detail 字段原文。
	Detail string
}

// Error 实现 error 接口。
func (e *QueryConvertError) Error() string { return e.Detail }

// AsQueryConvertError 从错误链里取出 *QueryConvertError。
//
// 为什么不让生成物直接写 errors.As(err, &qe)：那样每个 handler 文件都要
// import "errors"，而生成链要额外维护一份 import 注入逻辑（容易漏、难幂等）。
// 收进本包后，生成物只调一个函数，import 面不变。
func AsQueryConvertError(err error) (*QueryConvertError, bool) {
	return errors.AsType[*QueryConvertError](err)
}
