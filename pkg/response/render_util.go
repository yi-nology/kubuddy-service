package response

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// jsonString 把字符串编成 JSON 字面量（含引号转义）。
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// itoa 整数转字符串。
func itoa(n int) string { return strconv.Itoa(n) }

// jsonValue 把任意值编成 JSON 字面量。
//
// ⚠️ 用 Encoder + SetEscapeHTML(false) 而非 json.Marshal：Marshal 的 compact
// 步骤会对自定义 MarshalJSON 的输出**重新**做 HTML 转义（& ⇒ \u0026），
// 而 Jackson 不做 HTML 转义 ⇒ 权限提示文案里的「」/「→」等原样输出。
func jsonValue(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
