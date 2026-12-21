package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------------------------------------------------------------------------
// 保序 JSON 解析（原样透传上游 JSON 时用）
//
// 上游把集群返回的 JSON 绑成 Map<String,Object>，Jackson 得到 LinkedHashMap ⇒
// **键序 = 对端 JSON 的原始顺序**，再序列化出去仍是这个顺序
// （cn/kuboard/cluster/cache/MetricsServerController.java:270-306 的 proxy）。
//
// Go 的 json.Unmarshal 到 any 得到 map[string]any，encoding/json 序列化时按键名
// 字母序排列 ⇒ 键序丢失（实测 clusterId=kubf001aaaa 的 metrics-server/nodes：
// 原版 apiVersion→kind→metadata→items，复刻端 apiVersion→items→kind→metadata）。
//
// 这里用直接字节级递归解析重建保序结构（对象 ⇒ *orderedmap.Map、数组 ⇒ []any、
// 标量 ⇒ string / json.Number / bool / nil），数字保留字面量以免大整数失真。
// 语义与 encoding/json 的 Decoder.Token + UseNumber 对齐（含尾随内容忽略、
// 字符串转义/非法 UTF-8 替换规则、重复键 Put 覆盖、非法 JSON 报错）。
// ---------------------------------------------------------------------------

// decodeJSONPreserveOrder 把一段 JSON 解析成保序结构：
// 对象 ⇒ *orderedmap.Map，数组 ⇒ []any，标量 ⇒ string / json.Number / bool / nil。
func decodeJSONPreserveOrder(body []byte) (any, error) {
	p := jsonOrderParser{data: body}
	p.skipSpace()
	if p.i >= len(p.data) {
		return nil, errors.New("JSON 输入为空")
	}
	return p.parseValue()
}

// jsonOrderParser 是单次解析的状态（不分配 Decoder/Token，热路径零额外缓冲）。
type jsonOrderParser struct {
	data []byte
	i    int
}

func (p *jsonOrderParser) skipSpace() {
	for p.i < len(p.data) {
		switch p.data[p.i] {
		case ' ', 0x09, 0x0a, 0x0d:
			p.i++
		default:
			return
		}
	}
}

func (p *jsonOrderParser) parseValue() (any, error) {
	if p.i >= len(p.data) {
		return nil, errors.New("非预期的 JSON 结尾")
	}
	switch c := p.data[p.i]; {
	case c == '{':
		return p.parseObject()
	case c == '[':
		return p.parseArray()
	case c == '"':
		return p.parseString()
	case c == 't':
		if bytes.HasPrefix(p.data[p.i:], []byte("true")) {
			p.i += 4
			return true, nil
		}
		return nil, errors.New("非法 JSON 字面量")
	case c == 'f':
		if bytes.HasPrefix(p.data[p.i:], []byte("false")) {
			p.i += 5
			return false, nil
		}
		return nil, errors.New("非法 JSON 字面量")
	case c == 'n':
		if bytes.HasPrefix(p.data[p.i:], []byte("null")) {
			p.i += 4
			return nil, nil
		}
		return nil, errors.New("非法 JSON 字面量")
	case c == '-' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	default:
		return nil, fmt.Errorf("非预期的 JSON 字符: %q", c)
	}
}

func (p *jsonOrderParser) parseObject() (any, error) {
	p.i++ // '{'
	m := orderedmap.New()
	p.skipSpace()
	if p.i < len(p.data) && p.data[p.i] == '}' {
		p.i++
		return m, nil
	}
	for {
		p.skipSpace()
		if p.i >= len(p.data) {
			return nil, errors.New("非预期的 JSON 结尾（对象）")
		}
		if p.data[p.i] != '"' {
			return nil, errors.New("JSON 对象键不是字符串")
		}
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.i >= len(p.data) || p.data[p.i] != ':' {
			return nil, errors.New("JSON 对象缺少冒号")
		}
		p.i++
		p.skipSpace()
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		m.Put(key, val)
		p.skipSpace()
		if p.i >= len(p.data) {
			return nil, errors.New("非预期的 JSON 结尾（对象）")
		}
		switch p.data[p.i] {
		case ',':
			p.i++
		case '}':
			p.i++
			return m, nil
		default:
			return nil, fmt.Errorf("非预期的 JSON 字符: %q", p.data[p.i])
		}
	}
}

func (p *jsonOrderParser) parseArray() (any, error) {
	p.i++ // '['
	arr := make([]any, 0, 8)
	p.skipSpace()
	if p.i < len(p.data) && p.data[p.i] == ']' {
		p.i++
		return arr, nil
	}
	for {
		p.skipSpace()
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		arr = append(arr, val)
		p.skipSpace()
		if p.i >= len(p.data) {
			return nil, errors.New("非预期的 JSON 结尾（数组）")
		}
		switch p.data[p.i] {
		case ',':
			p.i++
		case ']':
			p.i++
			return arr, nil
		default:
			return nil, fmt.Errorf("非预期的 JSON 字符: %q", p.data[p.i])
		}
	}
}

// parseString 解析 JSON 字符串（p.i 指向起始双引号）。
//
// 快路径：无转义且合法 UTF-8 ⇒ 直接切片转 string（一次拷贝）。
// 含转义或非法 UTF-8 ⇒ 用标准库 json.Unmarshal 解析该带引号片段，保证转义/
// 代理对/U+FFFD 替换语义与 encoding/json 逐字节一致。
func (p *jsonOrderParser) parseString() (string, error) {
	start := p.i
	i := start + 1
	hasEscape := false
	for i < len(p.data) {
		c := p.data[i]
		switch {
		case c == '"':
			raw := p.data[start+1 : i]
			p.i = i + 1
			if !hasEscape && utf8.Valid(raw) {
				return string(raw), nil
			}
			var s string
			if err := json.Unmarshal(p.data[start:p.i], &s); err != nil {
				return "", err
			}
			return s, nil
		case c == '\\':
			hasEscape = true
			i += 2
		case c < 0x20:
			return "", errors.New("字符串包含非法控制字符")
		default:
			i++
		}
	}
	return "", errors.New("非预期的 JSON 结尾（字符串）")
}

func (p *jsonOrderParser) parseNumber() (any, error) {
	start := p.i
	i := p.i
	if p.data[i] == '-' {
		i++
		if i >= len(p.data) {
			return nil, errors.New("非法 JSON 数字")
		}
	}
	switch {
	case p.data[i] == '0':
		i++
	case p.data[i] >= '1' && p.data[i] <= '9':
		i++
		for i < len(p.data) && p.data[i] >= '0' && p.data[i] <= '9' {
			i++
		}
	default:
		return nil, errors.New("非法 JSON 数字")
	}
	if i < len(p.data) && p.data[i] == '.' {
		i++
		if i >= len(p.data) || p.data[i] < '0' || p.data[i] > '9' {
			return nil, errors.New("非法 JSON 数字（小数）")
		}
		for i < len(p.data) && p.data[i] >= '0' && p.data[i] <= '9' {
			i++
		}
	}
	if i < len(p.data) && (p.data[i] == 'e' || p.data[i] == 'E') {
		i++
		if i < len(p.data) && (p.data[i] == '+' || p.data[i] == '-') {
			i++
		}
		if i >= len(p.data) || p.data[i] < '0' || p.data[i] > '9' {
			return nil, errors.New("非法 JSON 数字（指数）")
		}
		for i < len(p.data) && p.data[i] >= '0' && p.data[i] <= '9' {
			i++
		}
	}
	p.i = i
	return json.Number(string(p.data[start:i])), nil
}
