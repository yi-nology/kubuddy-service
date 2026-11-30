// Package problem 实现 Spring Boot 6 的 RFC 7807 ProblemDetail 错误格式。
//
// 原系统的**参数校验失败**与**静态资源未找到**不走 KuboardResponse，
// 而是 Spring 的默认错误体：
//
//	{
//	  "type": "about:blank",
//	  "title": "Bad Request",
//	  "status": 400,
//	  "detail": "Required parameter 'startTime' is not present.",
//	  "instance": "/api/audit.kuboard.cn/v4/audit-event"
//	}
//
// Content-Type 为 application/problem+json。
//
// ⚠️ 与 KuboardResponse 的区别很重要：KuboardResponse 用于**业务异常**
//
//	（原 KuboardExceptionHandler），ProblemDetail 用于**框架层异常**
//	（参数缺失、资源不存在）。
package problem

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// ContentType 是 ProblemDetail 的响应类型。
const ContentType = "application/problem+json"

// Detail 是 RFC 7807 的问题详情。
type Detail struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
}

// Write 输出一个 ProblemDetail。
//
// ⚠️ 必须走 response.Emit 而不是 c.JSON（ISSUE-053 实测校准，2026-11-23）：
//
//	c.JSON 会把 Content-Type 覆写成 `application/json; charset=utf-8`，
//	且**不写安全 6 头**（X-Content-Type-Options / X-XSS-Protection /
//	X-Frame-Options / Cache-Control / Pragma / Expires）⇒ 与原版逐头不符。
//
// 原版这些响应的实测头：Content-Type=application/problem+json + 安全套头，
// TE 按方法分（GET/OPTIONS ⇒ chunked；/api/ 下的写方法 ⇒ Content-Length，
// 与 static.NotFound 同一规则——ProblemDetail 本就同族）。
func Write(c *app.RequestContext, status int, title, detail string) {
	body, err := json.Marshal(Detail{
		Type:     "about:blank",
		Title:    title,
		Status:   status,
		Detail:   detail,
		Instance: string(c.Request.URI().Path()),
	})
	if err != nil {
		// Detail 全是基本类型，marshal 不可能失败；真失败就退回纯文本，
		// 绝不能让错误页自己 500。
		response.Emit(c, response.Shape{
			Status: status, CT: ContentType,
			Body: []byte(`{"type":"about:blank","title":"Bad Request","status":` +
				strconv.Itoa(status) + `,"detail":"internal"}`),
			Mode: response.ModeClose,
		})
		return
	}
	response.Emit(c, response.Shape{
		Status: status,
		CT:     ContentType,
		Body:   body,
		Mode:   emitMode(c),
	})
}

// emitMode 复刻 ProblemDetail 的交付形态（与 static.NotFound 同一规则）：
// HEAD 无体按 Content-Length；/api/ 下的写方法按 Content-Length；其余 chunked。
func emitMode(c *app.RequestContext) int {
	method := string(c.Request.Method())
	if method == "HEAD" {
		return response.ModeClose
	}
	if method != "GET" && method != "OPTIONS" &&
		strings.HasPrefix(string(c.Request.URI().Path()), "/api/") {
		return response.ModeClose
	}
	return response.ModeChunked
}

// BadRequest 输出 400。
func BadRequest(c *app.RequestContext, detail string) {
	Write(c, consts.StatusBadRequest, "Bad Request", detail)
}

// NotFound 输出 404。
func NotFound(c *app.RequestContext, detail string) {
	Write(c, consts.StatusNotFound, "Not Found", detail)
}

// Unauthorized 输出 401。
func Unauthorized(c *app.RequestContext, detail string) {
	Write(c, consts.StatusUnauthorized, "Unauthorized", detail)
}

// Forbidden 输出 403。
func Forbidden(c *app.RequestContext, detail string) {
	Write(c, consts.StatusForbidden, "Forbidden", detail)
}

// MissingParameter 是 Spring 的「缺少必填查询参数」文案。
//
// Spring 的原文：Required parameter 'startTime' is not present.
func MissingParameter(c *app.RequestContext, name string) {
	BadRequest(c, "Required parameter '"+name+"' is not present.")
}

// NoStaticResource 是 Spring 静态资源未找到的文案。
//
// Spring 的原文：No static resource api/foo/bar.
// （注意：detail 里不带前导斜杠，instance 里带）
func NoStaticResource(c *app.RequestContext) {
	path := string(c.Request.URI().Path())
	trimmed := path
	if len(trimmed) > 0 && trimmed[0] == '/' {
		trimmed = trimmed[1:]
	}
	Write(c, consts.StatusNotFound, "Not Found", "No static resource "+trimmed+".")
}
