package mcp

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strconv"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// springStackJSON 是原版 Spring 白标错误体的 stackTrace 数组
// （160 帧，从原版 19080 实测抓取，assets/spring-stack.json）。
//
// 原版 /mcp 的三类白标错误（坏 session 404 / 缺 Accept 400 / 缺 session 头 400）
// 都是 Spring 的默认错误 JSON：
//
//	{"stackTrace":[...],"message":"...","suppressed":[],"localizedMessage":"..."}
//
// 三者**只差** stackTrace 首帧的 lineNumber（365 / 321 / 358）与 message，
// 其余 159 帧逐字相同 ⇒ 这里存一份，按场景覆写首帧行号。
//
//go:embed assets/spring-stack.json
var springStackJSON []byte

// 白标错误场景的首帧行号（原版 WebMvcStreamableServerTransportProvider.java）。
const (
	StackLineSessionNotFound = 365 // Session not found: <id>
	StackLineInvalidAccept   = 321 // Invalid Accept headers. ...
	StackLineSessionIDMissed = 358 // Session ID missing
)

// SpringWhiteLabel 构造 Spring 默认错误 JSON。
//
// message 与 localizedMessage 相同、suppressed 为空数组、stackTrace 为 160 帧。
// ⚠️ 字段顺序按原版逐字：stackTrace → message → suppressed → localizedMessage。
func SpringWhiteLabel(message string, firstLineNumber int) []byte {
	frames := make([]json.RawMessage, 0, 160)
	_ = json.Unmarshal(springStackJSON, &frames)
	if len(frames) > 0 {
		// 覆写首帧的 lineNumber —— **保持帧内键序**（原版是 methodName/fileName/
		// lineNumber/className/nativeMethod，map 往返会变成字母序 ⇒ 用字节替换）。
		frames[0] = regexp.MustCompile(`"lineNumber":\d+`).
			ReplaceAll(frames[0], []byte(`"lineNumber":`+strconv.Itoa(firstLineNumber)))
	}
	out := orderedmap.New()
	out.Put("stackTrace", frames)
	out.Put("message", message)
	out.Put("suppressed", []any{})
	out.Put("localizedMessage", message)
	b, err := Marshal(out)
	if err != nil {
		return []byte(`{"stackTrace":[],"message":"` + message + `","suppressed":[],"localizedMessage":"` + message + `"}`)
	}
	return b
}

// StackFirstLineNumber 供自检用：返回资产里首帧的行号。
func StackFirstLineNumber() int {
	var frames []map[string]any
	if err := json.Unmarshal(springStackJSON, &frames); err != nil || len(frames) == 0 {
		return 0
	}
	n, _ := frames[0]["lineNumber"].(float64)
	return int(n)
}

// Itoa 是 strconv.Itoa 的短别名（本包内多处用）。
func Itoa(n int) string { return strconv.Itoa(n) }
