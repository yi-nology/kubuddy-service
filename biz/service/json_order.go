package service

import (
	"bytes"
	"encoding/json"
	"fmt"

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
// 这里用 Decoder.Token 逐 token 重建保序结构，数字保留字面量（json.Number）
// 以免大整数经 float64 失真。
// ---------------------------------------------------------------------------

// decodeJSONPreserveOrder 把一段 JSON 解析成保序结构：
// 对象 ⇒ *orderedmap.Map，数组 ⇒ []any，标量 ⇒ string / json.Number / bool / nil。
func decodeJSONPreserveOrder(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	v, err := decodeJSONValue(dec)
	if err != nil {
		return nil, err
	}
	// 对齐 Jackson readValue：读完一个值后的尾随内容默认忽略
	// （FAIL_ON_TRAILING_TOKENS 未开启）。
	return v, nil
}

// decodeJSONValue 递归解码单个 JSON 值。
func decodeJSONValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		// string / json.Number / bool / nil
		return tok, nil
	}
	switch delim {
	case '{':
		m := orderedmap.New()
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, fmt.Errorf("JSON 对象键不是字符串: %v", keyTok)
			}
			val, err := decodeJSONValue(dec)
			if err != nil {
				return nil, err
			}
			m.Put(key, val)
		}
		if _, err := dec.Token(); err != nil { // 消费 '}'
			return nil, err
		}
		return m, nil
	case '[':
		arr := make([]any, 0, 8)
		for dec.More() {
			val, err := decodeJSONValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil { // 消费 ']'
			return nil, err
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("非预期的 JSON 分隔符: %v", delim)
	}
}
