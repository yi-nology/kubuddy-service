package service

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/oekit/authx/hash"
	"github.com/oekit/authx/uidgen"
	"github.com/oekit/pkg/encoding"
	"github.com/oekit/pkg/ptrx"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// newOrderedMap 创建一个保序 JSON 对象。
func newOrderedMap() *orderedmap.Map { return orderedmap.New() }

// md5HexString 计算字符串的 MD5 十六进制（oekit kitx/hash，32 位小写 hex 格式稳定承诺）。
func md5HexString(s string) string { return hash.Md5Hex(s) }

// 这几个小工具集中放在这里，便于与原版行为逐项比对。

// jsonUnmarshal 是 json.Unmarshal 的薄封装（便于替换实现）。
func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

// jsonMarshal 序列化（全仓统一入口——当前 pass-through 到 encoding/json；
// 保留封装层是为 sonic 等替代实现留的换装点：启动日志里 sonic 的 go1.27
// fallback 警告意味着这个入口未来真会用上）。
func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// base64Std 标准 Base64 编码。
func base64Std(b []byte) string { return encoding.Base64EncodeBytes(b) }

// derefStr 取字符串指针的值（oekit pkg/ptrx）。
func derefStr(p *string) string { return ptrx.Deref(p, "") }

// formatTimePtr 按 Kuboard 的时间格式渲染时间指针（nil → 空串）。
func formatTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return response.FormatTime(*t)
}

// derefInt 取整型指针的值（oekit pkg/ptrx）。
func derefInt(p *int) int { return ptrx.Deref(p, 0) }

// fmtRandomToken 生成指定长度的随机十六进制令牌（2n 位小写 hex，oekit kitx/uidgen）。
func fmtRandomToken(n int) string { return uidgen.RandomHex(n) }

// containsString 判定字符串是否在切片中（标准库 slices.Contains 的薄封装）。
func containsString(list []string, s string) bool { return slices.Contains(list, s) }

// formatTime 按 Kuboard 的时间格式渲染时间。
func formatTime(t time.Time) string {
	return response.FormatTime(t)
}
