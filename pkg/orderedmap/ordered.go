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
	"reflect"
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
	if value == nil {
		return m
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
		if rv.IsNil() {
			return m
		}
	}
	if _, ok := m.vals[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.vals[key] = value
	return m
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

// MarshalJSON 按插入顺序序列化。
func (m *Map) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range m.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := marshalNoEscape(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := marshalNoEscape(m.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// marshalNoEscape 序列化一个值，**不转义** HTML 字符（< > &）。
//
// ⚠️ Go 的 encoding/json 默认把 < > & 转成 < > &
// （防 XSS），而原版 Spring/Jackson **不转义** ⇒
// 含这些字符的文案（如 MCP 工具描述里的 "K8s >= 1.21"）会逐字对不上。
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	b := buf.Bytes()
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	return b, nil
}
