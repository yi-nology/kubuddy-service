package service

import (
	"bytes"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
)

// requestCTPresent 判断请求**是否带了 Content-Type 头**。
//
// 原版（ServletRequest.getContentType()）区分三种形态：
//
//	头缺席            ⇒ null
//	头存在但值为空串  ⇒ ""
//	头存在且有值      ⇒ 该值
//
// ⚠️ hertz 侧不能用 VisitAll 判存在：RequestHeader.VisitAll 只在
// **CT 非空**时才回调 Content-Type（protocol/header.go:1538-1541）
// ⇒ 「空 CT」与「无 CT」在 VisitAll 眼里完全一样。
// 而 RequestHeader.RawHeaders() 保留着原始头字节 ⇒ 从那里逐行扫。
//
// 差别是实质性的（实测）：
//
//	login 无 CT + 空体 ⇒ 500 白标（走不到 CT 判定）
//	login 空 CT + 空体 ⇒ 400 "Failed to read request"
//	CD    无 CT + 缺字段 ⇒ 500（AuditFilter 读体 NPE）
//	CD    空 CT + 缺字段 ⇒ 415（AuditFilter 不读体，直接落消息转换器）
func requestCTPresent(c *app.RequestContext) bool {
	raw := c.Request.Header.RawHeaders()
	for len(raw) > 0 {
		var line []byte
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			line, raw = raw[:i], raw[i+1:]
		} else {
			line, raw = raw, nil
		}
		line = bytes.TrimRight(line, "\r")
		idx := bytes.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		if strings.EqualFold(string(line[:idx]), "Content-Type") {
			return true
		}
	}
	return false
}
