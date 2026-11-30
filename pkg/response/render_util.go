package response

import (
	"encoding/json"
	"strconv"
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
