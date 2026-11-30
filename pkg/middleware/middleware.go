// Package middleware 提供 Kuboard 的横切能力：请求 ID、panic 恢复、跨域、认证。
package middleware

import (
	"context"
	"runtime/debug"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// RequestIDHeader 是请求 ID 的头名。
const RequestIDHeader = "Kb-Request-Id"

// requestIDKey 是把请求 ID 放进 context 的键。
type requestIDKey struct{}

// RequestIDKey 供其它包取出请求 ID（extraData 签名要用）。
var RequestIDKey requestIDKey

// RequestID 为每个请求分配 ID，并回写到响应头与日志上下文。
//
// 对应原实现的 MDC "KbRequestId"。
//
// ⚠️ 回显语义（2026-11-21 修，对齐原版 MdcFilter.processFactChain:73-78）：
// 客户端带了 Kb-Request-Id ⇒ **原样回显**（经 sanitizeMdcValue），缺省才生成。
// 此前 Go 无脑生成新值 ⇒ 与原版「请求头驱动」的契约不符，且审计 request_id、
// 签名用 rid、响应头三者可能不同源。
func RequestID() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw := c.Request.Header.Peek(RequestIDHeader)
		var id string
		if raw == nil {
			id = newRequestID()
		} else {
			id = sanitizeRequestID(string(raw))
		}
		c.Set(RequestIDHeader, id)
		ctx = context.WithValue(ctx, RequestIDKey, id)
		c.Next(ctx)
	}
}

// sanitizeRequestID 对齐 MdcFilter.sanitizeMdcValue（MdcFilter.java:169-177）：
// 删除 CR/LF/NUL（连续段整体删），超过 200 字符截断
// （Java 按 char 计 ⇒ Go 按 rune 对齐，避免拆散多字节字符）。
func sanitizeRequestID(v string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\x00' {
			return -1
		}
		return r
	}, v)
	if n := len([]rune(cleaned)); n > 200 {
		cleaned = string([]rune(cleaned)[:200])
	}
	return cleaned
}

// Recovery 捕获 panic，转成 500 响应（不让进程崩溃）。
//
// 对应原实现的 Spring 全局异常处理；错误体保持 KuboardResponse 形状。
func Recovery() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		defer func() {
			if r := recover(); r != nil {
				logx.Error("请求处理 panic",
					"path", c.FullPath(),
					"method", c.Request.Method(),
					"panic", r,
					"stack", string(debug.Stack()))
				response.Fail(c, consts.StatusInternalServerError, "服务器内部错误")
				c.Abort()
			}
		}()
		c.Next(ctx)
	}
}

// Timeout 为请求设置最大处理时长（对齐原 request-timeout: 1800000 = 30 分钟）。
func Timeout(d time.Duration) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		ctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		c.Next(ctx)
	}
}

// newRequestID 生成 12 位小写 hex（黄金 Kb-Request-Id 实测形状）。
func newRequestID() string {
	return response.NewRequestID()
}
