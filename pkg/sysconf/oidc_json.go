package sysconf

import "sort"

// 顶层 JSON 字段定位（供系统配置的定点改写使用）。
//
// 为什么需要它：kb_system_config.value 是**契约可见面**
// （GET /system-config/{uid} 原样返回它），键序与格式都属于对拍口径。
// 用 map[string]any 往返一次就会把键序重排成字典序 ⇒ 破坏契约。
// 所以这里做「只替换某个顶层字段的值、其余字节原样保留」的定点改写。

// jsonTopLevelFieldSpan 定位 JSON 顶层对象里某个键的**值**字节区间。
//
// 返回值 start/end 是值在入参中的字节下标（end 不含）；找不到返回 ok=false。
// 键名含转义序列时不做匹配（宁可不改，也不改错字段）。
func jsonTopLevelFieldSpan(data []byte, key string) (int, int, bool) {
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return 0, 0, false
	}
	i++
	for {
		i = skipJSONSpace(data, i)
		if i >= len(data) || data[i] == '}' {
			return 0, 0, false
		}
		if data[i] != '"' {
			return 0, 0, false
		}
		keyEnd, ok := scanJSONString(data, i)
		if !ok {
			return 0, 0, false
		}
		name := string(data[i+1 : keyEnd-1])
		i = skipJSONSpace(data, keyEnd)
		if i >= len(data) || data[i] != ':' {
			return 0, 0, false
		}
		i = skipJSONSpace(data, i+1)
		valStart := i
		valEnd, ok := scanJSONValue(data, i)
		if !ok {
			return 0, 0, false
		}
		if name == key {
			return valStart, valEnd, true
		}
		i = skipJSONSpace(data, valEnd)
		if i < len(data) && data[i] == ',' {
			i++
			continue
		}
		return 0, 0, false
	}
}

// MaskTopLevelFields 把 JSON 顶层若干字段的值替换成占位符，**其余字节原样保留**
// （键序/格式不变）——备份导出的掩码面用。
//
// 为什么不用 map 往返：kb_system_config.value 是契约可见面，map[string]X 序列化
// 会把键序重排成字典序（原版用 LinkedHashMap 保序）⇒ 快照 diff 出噪音。
// 复用 jsonTopLevelFieldSpan 的定点改写能力（与 OIDC 密文改写同源）。
//
// 语义：字段不存在或值为 null ⇒ 跳过（对齐原 BackupService 掩码分支）；
// replacement 是**要插入的 JSON 文本**（调用方传带引号的字符串字面量）。
// 返回 (新字节, 是否发生过替换)；未替换时返回入参本身。
func MaskTopLevelFields(data []byte, fields []string, replacement string) ([]byte, bool) {
	type span struct{ s, e int }
	hits := make([]span, 0, len(fields))
	for _, f := range fields {
		if s, e, ok := jsonTopLevelFieldSpan(data, f); ok && string(data[s:e]) != "null" {
			hits = append(hits, span{s, e})
		}
	}
	if len(hits) == 0 {
		return data, false
	}
	// 顶层不同键的值区间互不重叠；按起点排序后从左到右拼装。
	sort.Slice(hits, func(i, j int) bool { return hits[i].s < hits[j].s })
	out := make([]byte, 0, len(data))
	prev := 0
	for _, h := range hits {
		out = append(out, data[prev:h.s]...)
		out = append(out, replacement...)
		prev = h.e
	}
	out = append(out, data[prev:]...)
	return out, true
}

// skipJSONSpace 跳过 JSON 空白字符。
func skipJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONString 从起始引号扫描到闭合引号，返回闭合引号之后的位置。
func scanJSONString(data []byte, i int) (int, bool) {
	if i >= len(data) || data[i] != '"' {
		return 0, false
	}
	for j := i + 1; j < len(data); j++ {
		switch data[j] {
		case '\\':
			j++
		case '"':
			return j + 1, true
		}
	}
	return 0, false
}

// scanJSONValue 扫描一个 JSON 值，返回其结束位置（不含）。
func scanJSONValue(data []byte, i int) (int, bool) {
	if i >= len(data) {
		return 0, false
	}
	switch data[i] {
	case '"':
		return scanJSONString(data, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(data); j++ {
			switch data[j] {
			case '"':
				end, ok := scanJSONString(data, j)
				if !ok {
					return 0, false
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1, true
				}
			}
		}
		return 0, false
	default:
		for j := i; j < len(data); j++ {
			switch data[j] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return j, true
			}
		}
		return 0, false
	}
}
