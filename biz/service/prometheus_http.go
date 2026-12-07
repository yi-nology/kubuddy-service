package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/oekit/logx"

	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
)

// ---------------------------------------------------------------------------
// Prometheus HTTP 取数（逐字对齐上游
// cn/kuboard/mcp/tool/prometheus/PrometheusHttpClient.java 的 doGet）
//
// 三条在上游很明确、早先复刻端漏掉的语义：
//
//  1. **参数逐个 URL 编码**（buildQueryParams 用 URLEncoder.encode）。PromQL 里有
//     { } " ~ 空格等字符，裸拼接会被 apiserver 代理或 Prometheus 误解析。
//  2. **HTTP ≥ 400 归 PROM_QUERY_ERROR**，文案 "Prometheus API error: HTTP <code> - <body>"。
//  3. **只有连接类异常才归 PROM_UNREACHABLE**：上游把异常消息小写后按
//     "connection refused" / "connectexception" / "timeout" / "connect" 四个子串判定；
//     命中 ⇒ PrometheusUnreachableException("Connection refused: <url> (<msg>)")，
//     否则 ⇒ PrometheusQueryErrorException("Prometheus API error: <msg>")。
//
// 另有 8MiB 上限与「status != success」两条 QUERY_ERROR 分支。
// ---------------------------------------------------------------------------

// promMaxResponseBytes 对齐上游 MAX_RESPONSE_BYTES。
const promMaxResponseBytes = 8_388_608

// promQueryError 对应上游 PrometheusQueryErrorException（⇒ PROM_QUERY_ERROR）。
type promQueryError struct{ msg string }

func (e *promQueryError) Error() string { return e.msg }

// promUnreachableError 对应上游 PrometheusUnreachableException（⇒ PROM_UNREACHABLE）。
type promUnreachableError struct{ msg string }

func (e *promUnreachableError) Error() string { return e.msg }

// promBuildQueryParams 对齐上游 buildQueryParams：逐值 URLEncoder.encode 后用 & 连接。
//
// 与 java.net.URLEncoder 的差异：Go 的 QueryEscape 不编码 '~'（保留原样），
// Java 会编码成 %7E。两者 Prometheus 都接受。
func promBuildQueryParams(pairs [][2]string) string {
	parts := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		parts = append(parts, url.QueryEscape(pair[0])+"="+url.QueryEscape(pair[1]))
	}
	return strings.Join(parts, "&")
}

// promExecuteQueryRange 对应上游 executeQueryRange：取数并校验状态，返回原始响应体。
func (s *Services) promExecuteQueryRange(
	cli *pkgcluster.Client,
	loc *serviceLocation,
	query, start, end, step string,
) (string, error) {
	path := loc.proxyPath + "/api/v1/query_range?" + promBuildQueryParams([][2]string{
		{"query", query},
		{"start", start},
		{"end", end},
		{"step", step},
	})
	// 读取阶段就封顶（见 clusterGetLimited 注释）：超限不再把整包读进内存。
	body, err := clusterGetLimited(cli, path, promMaxResponseBytes)
	if err != nil {
		if _, tooLarge := errors.AsType[*responseTooLargeError](err); tooLarge {
			logx.Warn("Prometheus 响应超限", "path", path, "limit", promMaxResponseBytes)
			return "", &promQueryError{msg: fmt.Sprintf(
				// 文案与原「读完再判」分支逐字同形（MCP 客户端可见面），
				// 只是字节数取「上限 + 1」——真实长度已不必读出来（读它就是 OOM 风险）。
				"Prometheus response too large: %d bytes > 8388608 bytes. 请收紧查询范围或减小 maxSeriesPerQuery。url=%s",
				promMaxResponseBytes+1, path)}
		}
		logx.Warn("Prometheus 查询失败", "path", path, "class", "UNREACHABLE", "err", err)
		return "", promClassifyError(path, err)
	}
	if body == "" {
		return "", &promQueryError{msg: "Empty response from Prometheus at " + path}
	}
	if len(body) > promMaxResponseBytes {
		return "", &promQueryError{msg: fmt.Sprintf(
			"Prometheus response too large: %d bytes > 8388608 bytes. 请收紧查询范围或减小 maxSeriesPerQuery。url=%s",
			len(body), path)}
	}

	var envelope struct {
		Error  any    `json:"error"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		return "", promClassifyError(path, err)
	}
	if envelope.Status != "success" {
		reason := envelope.Status
		switch v := envelope.Error.(type) {
		case nil:
		case string:
			reason = v
		default:
			if raw, err := json.Marshal(v); err == nil {
				reason = string(raw)
			}
		}
		return "", &promQueryError{msg: "Prometheus API error: " + reason}
	}
	return body, nil
}

// promClassifyError 对齐上游 doGet 的异常归类（url 只用于 UNREACHABLE 文案）。
func promClassifyError(path string, err error) error {
	// apiserver 代理返回的 4xx/5xx ⇒ 上游在 exchange 里直接抛 QueryError。
	if apiErr, ok := errors.AsType[*apiServerError](err); ok {
		return &promQueryError{msg: fmt.Sprintf(
			"Prometheus API error: HTTP %d - %s", apiErr.status, apiErr.body)}
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	for _, needle := range []string{"connection refused", "connectexception", "timeout", "connect"} {
		if strings.Contains(lower, needle) {
			return &promUnreachableError{msg: "Connection refused: " + path + " (" + msg + ")"}
		}
	}
	return &promQueryError{msg: "Prometheus API error: " + msg}
}
