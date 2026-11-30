package mcp

import (
	"bytes"
	"encoding/json"
)

// Marshal 序列化 MCP 载荷，**不转义 HTML 字符**。
//
// ⚠️ Go 的 encoding/json 默认把 `<` `>` `&` 转成 < > &
// （为了防 XSS），而原版 Spring/Jackson **不转义** ⇒
// 工具描述里的 "K8s >= 1.21" 在原版是原样字符，在 Go 默认序列化下会变成
// "K8s \u003e= 1.21" ⇒ 逐字比对失败。
//
// 这里统一用 Encoder + SetEscapeHTML(false)。
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	b := buf.Bytes()
	// Encoder 会补一个换行，去掉。
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	return b, nil
}

// MarshalString 是 Marshal 的字符串版（出错时返回 fallback）。
func MarshalString(v any, fallback string) string {
	b, err := Marshal(v)
	if err != nil {
		return fallback
	}
	return string(b)
}
