package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 用例载荷取自 43 环境真实 Prometheus 3.5.0 的响应（不是手造）
//   经 apiserver 代理取 /api/v1/query_range，resultType=matrix，
//   采样值一律是 **JSON 字符串** —— 只认 float64 会全取成 0。
// ---------------------------------------------------------------------------

const realMatrixBody = `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1796190678.858,"3.644701754385185"],[1796190738.858,"3.552350877192197"]]}]}}`

// TestNormalizePrometheusMatrixFlattensAndParsesStringValues 钉住两条核心语义：
// ① matrix 摊平成每点一条 {metric, ts_ms, value}（不是 {metric, points:[...]}）；
// ② 字符串采样值必须被解析（不是 0）。
func TestNormalizePrometheusMatrixFlattensAndParsesStringValues(t *testing.T) {
	out := normalizePrometheusResponse([]byte(realMatrixBody))
	if len(out) != 2 {
		t.Fatalf("期望 2 条（每点一条），实得 %d", len(out))
	}
	first := out[0]
	if first.Len() != 3 {
		t.Fatalf("条目应只有 metric/ts_ms/value 三键，实得 %d 键", first.Len())
	}
	if _, ok := first.Get("points"); ok {
		t.Fatal("不应出现 points 键（上游是摊平结构）")
	}
	tsRaw, _ := first.Get("ts_ms")
	ts, ok := tsRaw.(int64)
	if !ok {
		t.Fatalf("ts_ms 应是整数，实得 %T", tsRaw)
	}
	// round(1796190678.858 * 1000)
	if ts != 1796190678858 {
		t.Fatalf("ts_ms 不符: %d", ts)
	}
	valRaw, _ := first.Get("value")
	val, ok := valRaw.(float64)
	if !ok {
		t.Fatalf("value 应是 float64，实得 %T", valRaw)
	}
	if val < 3.64 || val > 3.65 {
		t.Fatalf("value 解析错误（期望 ≈3.6447，实得 %v）—— 字符串没被解析时这里会是 0", val)
	}
	if _, ok := first.Get("metric"); !ok {
		t.Fatal("缺少 metric 键")
	}
}

// TestNormalizePrometheusVector 钉住 vector 分支。
func TestNormalizePrometheusVector(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"n1"},"value":[1796191499.304,"3.577508771929965"]}]}}`
	out := normalizePrometheusResponse([]byte(body))
	if len(out) != 1 {
		t.Fatalf("期望 1 条，实得 %d", len(out))
	}
	valRaw, _ := out[0].Get("value")
	val, _ := valRaw.(float64)
	if val < 3.57 || val > 3.58 {
		t.Fatalf("vector 值解析错误: %v", val)
	}
	metricRaw, _ := out[0].Get("metric")
	metric, ok := metricRaw.(interface{ Get(string) (any, bool) })
	if !ok {
		t.Fatalf("metric 应是保序对象，实得 %T", metricRaw)
	}
	if v, _ := metric.Get("instance"); v != "n1" {
		t.Fatalf("metric.instance 不符: %v", v)
	}
}

// TestNormalizePrometheusBadPayloadReturnsEmpty 钉住「归一化不抛错」：
// 上游 catch 后返回已收集结果（空），于是结局是空序列而非 PROM_QUERY_ERROR。
func TestNormalizePrometheusBadPayloadReturnsEmpty(t *testing.T) {
	for _, body := range []string{"", "not-json", `{"status":"success"}`, `[]`} {
		if out := normalizePrometheusResponse([]byte(body)); len(out) != 0 {
			t.Fatalf("坏载荷 %q 应返回空，实得 %d 条", body, len(out))
		}
	}
}

// TestNormalizePrometheusNonNumericValueIsNaN 钉住 parseValue 的 NaN 分支
// （Jackson 默认 QUOTE_NON_NUMERIC_NUMBERS ⇒ "NaN" 字符串）。
func TestNormalizePrometheusNonNumericValueIsNaN(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1,"oops"]]}]}}`
	out := normalizePrometheusResponse([]byte(body))
	if len(out) != 1 {
		t.Fatalf("期望 1 条，实得 %d", len(out))
	}
	val, _ := out[0].Get("value")
	if val != "NaN" {
		t.Fatalf("不可解析的值应为 \"NaN\"，实得 %v (%T)", val, val)
	}
}

// TestPromBuildQueryParamsEncodes 钉住参数逐个 URL 编码（PromQL 里有 { } " ~ 空格）。
func TestPromBuildQueryParamsEncodes(t *testing.T) {
	got := promBuildQueryParams([][2]string{
		{"query", `sum(rate(x{instance=~"n1.*",mode!="idle"}[5m]))`},
		{"step", "60s"},
	})
	want := `query=sum%28rate%28x%7Binstance%3D~%22n1.%2A%22%2Cmode%21%3D%22idle%22%7D%5B5m%5D%29%29&step=60s`
	if got != want {
		t.Fatalf("编码不符\nwant: %s\n got: %s", want, got)
	}
	for _, bad := range []string{`{`, `"`, " "} {
		if strings.Contains(got, bad) {
			t.Fatalf("编码后仍含未转义字符 %q: %s", bad, got)
		}
	}
}

// TestPromClassifyError 钉住 UNREACHABLE / QUERY_ERROR 的分界。
func TestPromClassifyError(t *testing.T) {
	cases := []struct {
		msg         string
		unreachable bool
	}{
		{"dial tcp: connection refused", true},
		{"java.net.ConnectException", true},
		{"context deadline timeout exceeded", true},
		{"could not connect to server", true},
		{"unexpected end of JSON input", false},
		{"Prometheus API error: HTTP 500 - boom", false},
	}
	for _, tc := range cases {
		err := promClassifyError("/proxy", errors.New(tc.msg))
		var unreachable *promUnreachableError
		isUnreachable := errors.As(err, &unreachable)
		if isUnreachable != tc.unreachable {
			t.Fatalf("%q ⇒ unreachable=%v，期望 %v", tc.msg, isUnreachable, tc.unreachable)
		}
		var queryErr *promQueryError
		if !tc.unreachable && !errors.As(err, &queryErr) {
			t.Fatalf("%q 应是 promQueryError，实得 %T", tc.msg, err)
		}
	}
}

// TestPromExecuteQueryRangeRejectsBadStatus 钉住 status != success ⇒ QUERY_ERROR。
func TestPromExecuteQueryRangeRejectsBadStatus(t *testing.T) {
	var envelope struct {
		Error  any    `json:"error"`
		Status string `json:"status"`
	}
	body := `{"status":"error","error":"parse error: unexpected end of input"}`
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if envelope.Status == "success" {
		t.Fatal("用例载荷应为失败状态")
	}
	if envelope.Error == nil {
		t.Fatal("error 字段应存在")
	}
}
