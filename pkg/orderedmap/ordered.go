// Package orderedmap 提供**保序**的 JSON 对象。
//
// 为什么不用 map[string]any：Go 的 encoding/json 对 map 会**按 key 排序**输出，
// 而原系统用 LinkedHashMap，输出顺序 = 插入顺序。
// 为了与原版响应「逐字节可比对」，这里实现一个保序的 map。
//
// 空值语义对齐 Jackson 的 default-property-inclusion = NON_NULL：
//
//	nil（含 typed nil 指针）⇒ 字段不出现
//	"" / 0 / false          ⇒ 字段照常出现
package orderedmap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"unicode/utf8"
)

// Map 是保序的 JSON 对象。
type Map struct {
	keys []string
	vals map[string]any
}

// New 创建空 Map。
func New() *Map {
	return &Map{vals: map[string]any{}}
}

// Put 写入一个键值；值为 nil 时**跳过**（对齐 NON_NULL）。
func (m *Map) Put(key string, value any) *Map {
	if isNilValue(value) {
		return m
	}
	if _, ok := m.vals[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.vals[key] = value
	return m
}

// isNilValue 判断值是否应被 Put 跳过（nil 或 typed nil 指针/映射/切片/接口）。
//
// 常见非空类型走类型开关，避免每次 Put 都付 reflect.ValueOf 的开销
// （保序 JSON 解码对每个键都要 Put 一次 ⇒ 这里是高频路径）。
func isNilValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string, json.Number, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return false
	case *Map:
		return v == nil
	case *string:
		return v == nil
	case []any:
		return v == nil
	default:
		rv := reflect.ValueOf(value)
		switch rv.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
			return rv.IsNil()
		}
		return false
	}
}

// PutKeep 写入一个键值；**保留 nil**（显式输出 "key":null）。
//
// 与 Put 的区别：MCP 协议的信封里 null 是**显式字段**（如
// "confirmRequired":null），不能用 NON_NULL 语义省略。
func (m *Map) PutKeep(key string, value any) *Map {
	if _, ok := m.vals[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.vals[key] = value
	return m
}

// Get 取值。
func (m *Map) Get(key string) (any, bool) {
	v, ok := m.vals[key]
	return v, ok
}

// Keys 返回**插入顺序**的键副本（修改返回值不影响 Map）。
func (m *Map) Keys() []string {
	out := make([]string, len(m.keys))
	copy(out, m.keys)
	return out
}

// Reorder 按给定键序重建一个新 Map：`order` 里出现的键先按该次序写入，
// 其余键再按原插入次序追加在后（不丢键）。
func (m *Map) Reorder(order []string) *Map {
	out := New()
	for _, k := range order {
		if v, ok := m.vals[k]; ok {
			out.Put(k, v)
		}
	}
	for _, k := range m.keys {
		if _, ok := out.vals[k]; ok {
			continue
		}
		out.Put(k, m.vals[k])
	}
	return out
}

// Delete 删掉一个键（不存在时无操作）。
func (m *Map) Delete(key string) {
	if _, ok := m.vals[key]; !ok {
		return
	}
	delete(m.vals, key)
	for i, k := range m.keys {
		if k == key {
			m.keys = append(m.keys[:i], m.keys[i+1:]...)
			break
		}
	}
}

// Len 返回键数量。
func (m *Map) Len() int { return len(m.keys) }

// jsonWriter 是一次 MarshalJSON 共享的写出器：整棵树复用同一个 buffer 与
// 惰性创建的 json.Encoder（旧实现每个字段、每个嵌套 Map 各建一个 buffer +
// Encoder ⇒ 一次响应序列化成百上千次分配）。
type jsonWriter struct {
	buf bytes.Buffer
	enc *json.Encoder
}

// appendString 按 encoding/json 在 SetEscapeHTML(false) 下的规则写出 JSON 字符串。
//
// 绝大多数键/字符串不含需要转义的字符 ⇒ 直接扫描后原样写出（含中文等合法
// UTF-8）；遇到控制字符、引号、反斜杠、U+2028/U+2029 或非法 UTF-8 时回退到
// json.Encoder，保证与旧实现逐字节一致（`<`/`>`/`&` 不转义）。
func (w *jsonWriter) appendString(s string) error {
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x20 || c == '"' || c == '\\' {
			return w.encodeFallback(s)
		}
		if c < utf8.RuneSelf {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || r == 0x2028 || r == 0x2029 {
			return w.encodeFallback(s)
		}
		i += size
	}
	w.buf.WriteByte('"')
	w.buf.WriteString(s)
	w.buf.WriteByte('"')
	return nil
}

// encodeFallback 用 json.Encoder（关闭 HTML 转义）编码任意值到共享 buffer，
// 并去掉 Encode 追加的换行（与旧 marshalNoEscape 同口径）。
func (w *jsonWriter) encodeFallback(v any) error {
	if w.enc == nil {
		w.enc = json.NewEncoder(&w.buf)
		w.enc.SetEscapeHTML(false)
	}
	if err := w.enc.Encode(v); err != nil {
		return err
	}
	b := w.buf.Bytes()
	w.buf.Truncate(len(b) - 1)
	return nil
}

func (w *jsonWriter) appendInt(v int64) {
	var b [24]byte
	w.buf.Write(strconv.AppendInt(b[:0], v, 10))
}

func (w *jsonWriter) appendUint(v uint64) {
	var b [24]byte
	w.buf.Write(strconv.AppendUint(b[:0], v, 10))
}

// isValidJSONNumber 与 encoding/json 的 number 校验口径一致。
func isValidJSONNumber(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[i] == '-' {
		i++
		if i == len(s) {
			return false
		}
	}
	switch {
	case s[i] == '0':
		i++
	case s[i] >= '1' && s[i] <= '9':
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	default:
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i == len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i == len(s) || s[i] < '0' || s[i] > '9' {
			return false
		}
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
	}
	return i == len(s)
}

// appendValue 写出任意 JSON 值：常见动态类型（保序解码产物 + API 常见标量）
// 直接写出，其余类型回退 json.Encoder。
func (w *jsonWriter) appendValue(v any) error {
	switch x := v.(type) {
	case nil:
		w.buf.WriteString("null")
		return nil
	case string:
		return w.appendString(x)
	case *string:
		if x == nil {
			w.buf.WriteString("null")
			return nil
		}
		return w.appendString(*x)
	case bool:
		if x {
			w.buf.WriteString("true")
		} else {
			w.buf.WriteString("false")
		}
		return nil
	case int:
		w.appendInt(int64(x))
		return nil
	case int8:
		w.appendInt(int64(x))
		return nil
	case int16:
		w.appendInt(int64(x))
		return nil
	case int32:
		w.appendInt(int64(x))
		return nil
	case int64:
		w.appendInt(x)
		return nil
	case uint:
		w.appendUint(uint64(x))
		return nil
	case uint8:
		w.appendUint(uint64(x))
		return nil
	case uint16:
		w.appendUint(uint64(x))
		return nil
	case uint32:
		w.appendUint(uint64(x))
		return nil
	case uint64:
		w.appendUint(x)
		return nil
	case json.Number:
		if !isValidJSONNumber(string(x)) {
			return fmt.Errorf("json: invalid number literal %q", string(x))
		}
		w.buf.WriteString(string(x))
		return nil
	case *Map:
		if x == nil {
			w.buf.WriteString("null")
			return nil
		}
		return x.appendJSON(w)
	case []any:
		if x == nil {
			w.buf.WriteString("null")
			return nil
		}
		w.buf.WriteByte('[')
		for i := range x {
			if i > 0 {
				w.buf.WriteByte(',')
			}
			if err := w.appendValue(x[i]); err != nil {
				return err
			}
		}
		w.buf.WriteByte(']')
		return nil
	case []*Map:
		if x == nil {
			w.buf.WriteString("null")
			return nil
		}
		w.buf.WriteByte('[')
		for i := range x {
			if i > 0 {
				w.buf.WriteByte(',')
			}
			if err := w.appendValue(x[i]); err != nil {
				return err
			}
		}
		w.buf.WriteByte(']')
		return nil
	case []string:
		if x == nil {
			w.buf.WriteString("null")
			return nil
		}
		w.buf.WriteByte('[')
		for i := range x {
			if i > 0 {
				w.buf.WriteByte(',')
			}
			if err := w.appendString(x[i]); err != nil {
				return err
			}
		}
		w.buf.WriteByte(']')
		return nil
	default:
		return w.encodeFallback(v)
	}
}

// appendJSON 把 m 按插入顺序写到共享写出器（嵌套 Map 复用同一个 buffer/encoder）。
func (m *Map) appendJSON(w *jsonWriter) error {
	w.buf.WriteByte('{')
	for i, k := range m.keys {
		if i > 0 {
			w.buf.WriteByte(',')
		}
		if err := w.appendString(k); err != nil {
			return err
		}
		w.buf.WriteByte(':')
		if err := w.appendValue(m.vals[k]); err != nil {
			return err
		}
	}
	w.buf.WriteByte('}')
	return nil
}

// MarshalJSON 按插入顺序序列化。
func (m *Map) MarshalJSON() ([]byte, error) {
	var w jsonWriter
	w.buf.Grow(len(m.keys)*16 + 2)
	if err := m.appendJSON(&w); err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}
