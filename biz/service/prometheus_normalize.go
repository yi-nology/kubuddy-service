package service

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------------------------------------------------------------------------
// Prometheus 响应归一化（逐字对齐上游 cn/kuboard/mcp/tool/prometheus/
// PrometheusResponseNormalizer.java）
//
// 上游要点（三条都影响前端能否画出线）：
//
//  1. **摊平**：matrix 的每个采样点单独成一条，不是「一条序列带 points 数组」。
//     输出条目固定三键：{metric, ts_ms, value}（LinkedHashMap 序）。
//  2. **数值按字符串解析**：Prometheus 的 values/vector 里采样值一律是 JSON **字符串**
//     （如 [1796190678.858,"3.644701754385185"]），只认 float64 会全部取成 0。
//     上游 parseValue: Number ⇒ doubleValue，String ⇒ Double.parseDouble，其它 ⇒ NaN。
//  3. **不抛错**：normalize 内部 catch 住一切异常并返回已收集的部分（可能为空），
//     所以坏载荷的结局是「空序列」而不是 PROM_QUERY_ERROR。
//
// ts_ms = round(epochSeconds * 1000)（上游 toEpochMillis，先转 double 再乘再四舍五入）。
// ---------------------------------------------------------------------------

// promNaN 是上游 NaN 值的 JSON 形态。
//
// Jackson 默认启用 QUOTE_NON_NUMERIC_NUMBERS ⇒ Double.NaN 序列化成字符串 "NaN"。
// Go 的 encoding/json 不接受 NaN，用同样的字符串形态既合法又与上游一致。
const promNaN = "NaN"

// normalizePrometheusResponse 把 Prometheus /api/v1/query_range 的响应体归一化成
// []*orderedmap.Map，每条形如 {metric, ts_ms, value}。
//
// 解析失败一律返回空切片（对齐上游 catch 后返回 result 的语义）。
func normalizePrometheusResponse(body []byte) []*orderedmap.Map {
	out := make([]*orderedmap.Map, 0, 16)
	if len(body) == 0 {
		return out
	}
	decoded, err := decodeJSONPreserveOrder(body)
	if err != nil {
		return out
	}
	root, ok := decoded.(*orderedmap.Map)
	if !ok {
		return out
	}
	dataValue, ok := root.Get("data")
	if !ok {
		return out
	}
	data, ok := dataValue.(*orderedmap.Map)
	if !ok {
		return out
	}
	resultType := ""
	if rt, ok := data.Get("resultType"); ok {
		if s, ok := rt.(string); ok {
			resultType = s
		}
	}
	resultValue, _ := data.Get("result")

	switch resultType {
	case "vector":
		for _, series := range promMapList(resultValue) {
			metric, _ := series.Get("metric")
			valueRaw, _ := series.Get("value")
			pair := promList(valueRaw)
			if len(pair) >= 2 {
				out = append(out, promBuildEntry(metric, pair[0], pair[1]))
			}
		}
	case "matrix":
		for _, series := range promMapList(resultValue) {
			metric, _ := series.Get("metric")
			valuesRaw, _ := series.Get("values")
			for _, pointRaw := range promList(valuesRaw) {
				point := promList(pointRaw)
				if len(point) >= 2 {
					out = append(out, promBuildEntry(metric, point[0], point[1]))
				}
			}
		}
	case "scalar":
		pair := promList(resultValue)
		if len(pair) >= 2 {
			out = append(out, promBuildEntry(nil, pair[0], pair[1]))
		}
	case "string":
		pair := promList(resultValue)
		if len(pair) >= 2 {
			out = append(out, promBuildEntry(nil, pair[0], promNaN))
		}
	}
	return out
}

// promBuildEntry 构造一条归一化条目（上游 buildEntry）。
func promBuildEntry(metric any, tsRaw, valueRaw any) *orderedmap.Map {
	metricOut := metric
	if metricOut == nil {
		metricOut = orderedmap.New()
	}
	return orderedmap.New().
		Put("metric", metricOut).
		Put("ts_ms", promToEpochMillis(tsRaw)).
		Put("value", promParseValue(valueRaw))
}

// promToEpochMillis 对齐上游 toNumber + toEpochMillis：非法/缺失一律 0。
func promToEpochMillis(raw any) int64 {
	seconds, ok := promToFloat(raw)
	if !ok {
		return 0
	}
	return int64(math.Round(seconds * 1000))
}

// promParseValue 对齐上游 parseValue：Number ⇒ 值，String ⇒ parseDouble，
// 解析不了或类型不对 ⇒ "NaN"（见 promNaN 注释）。
func promParseValue(raw any) any {
	value, ok := promToFloat(raw)
	if !ok {
		return promNaN
	}
	return value
}

// promToFloat 把 JSON 数字或数字字符串转成 float64（对齐 Jackson 的
// Number ⇒ doubleValue / String ⇒ Double.parseDouble 两条分支）。
func promToFloat(raw any) (float64, bool) {
	switch v := raw.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(v.String(), 64)
		return f, err == nil
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

// promMapList 把 []any 里的对象挑出来（上游 asMapList）。
func promMapList(raw any) []*orderedmap.Map {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]*orderedmap.Map, 0, len(list))
	for _, item := range list {
		if m, ok := item.(*orderedmap.Map); ok {
			out = append(out, m)
		}
	}
	return out
}

// promList 把 []any 原样返回（上游 asObjectList）。
func promList(raw any) []any {
	if list, ok := raw.([]any); ok {
		return list
	}
	return nil
}
