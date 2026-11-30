// Package errs 实现 Kuboard 的异常体系。
//
// 原实现：cn.kuboard.exception.KuboardException
//
//	KuboardException(HttpStatus status, String message, Throwable cause)
//
// 由 KuboardExceptionHandler 转成 HTTP 状态码 + KuboardResponse.error(code, message)。
package errs

import (
	"errors"
	"fmt"
	"net/http"
)

// Error 是 KuboardException 的 Go 形态。
type Error struct {
	Code    int // HTTP 状态码，同时作为响应体的 code
	Message string
	cause   error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.cause)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.cause }

// New 构造一个带 HTTP 状态码的错误。
func New(code int, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Wrap 构造一个带原始 cause 的错误。
func Wrap(code int, message string, cause error) *Error {
	return &Error{Code: code, Message: message, cause: cause}
}

// 常用错误码，与原 Spring HttpStatus 语义一致。
func BadRequest(message string) *Error   { return New(http.StatusBadRequest, message) }
func Unauthorized(message string) *Error { return New(http.StatusUnauthorized, message) }
func Forbidden(message string) *Error    { return New(http.StatusForbidden, message) }
func NotFound(message string) *Error     { return New(http.StatusNotFound, message) }
func Conflict(message string) *Error     { return New(http.StatusConflict, message) }
func Internal(message string) *Error     { return New(http.StatusInternalServerError, message) }

// From 把任意 error 归一成 *Error。
func From(err error) *Error {
	if err == nil {
		return nil
	}
	if ke, ok := errors.AsType[*Error](err); ok {
		return ke
	}
	return Wrap(http.StatusInternalServerError, err.Error(), err)
}

// Code 取出错误码；非 Kuboard 错误按 500 处理。
func Code(err error) int {
	if ke := From(err); ke != nil {
		return ke.Code
	}
	return http.StatusInternalServerError
}
