package service

// 请求长度预算探测端点单测（上游 v4.3.7.1 新增的两条）：
//
//	· GET  /k8s-ws/request-size                    —— 免鉴权探针，固定响应 {accepted:true}
//	· POST /api/health.kuboard.cn/v4/diagnostics/request-size-probe
//	                                              —— 上报浏览器侧量到的长度上限
//
// 覆盖上游 cn.kuboard.diagnostics.DiagnosticsController.reportRequestSizeProbe
// 与 ProxyProbeController.probeRequestSize 的语义：
//
//	· 请求体缺失 / 字面量 null ⇒ 400 "缺少请求体"
//	· 请求体是空对象 {} ⇒ 正常受理（上游拿到的是**非 null 的空对象**）
//	· timestamp 缺省 ⇒ 服务端补当前时间
//	· 成功 ⇒ 200 + {"accepted": true}，并留下「最近一次」探测结果
//
// 测试不依赖真实 MySQL / K8s。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/diagnostics"
)

// requestSizeCallProbe 调一次 GET /k8s-ws/request-size。
func requestSizeCallProbe(s *Services) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetRequestURI("/k8s-ws/request-size")
	s.probeRequestSize(context.Background(), c)
	return c
}

// requestSizeCallReport 调一次 POST 上报端点（body 为原始请求体）。
func requestSizeCallReport(s *Services, body string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/health.kuboard.cn/v4/diagnostics/request-size-probe")
	if body != "" {
		c.Request.SetBody([]byte(body))
		c.Request.Header.SetContentTypeBytes([]byte("application/json"))
	}
	s.reportRequestSizeProbe(context.Background(), c,
		&diagnostics.DiagnosticsControllerReportRequestSizeProbeReq{})
	return c
}

// requestSizeEnvelope 解析 KuboardResponse 信封。
func requestSizeEnvelope(t *testing.T, c *app.RequestContext) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(c.Response.Body(), &m); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, string(c.Response.Body()))
	}
	return m
}

// TestRequestSizeProbeEndpoint GET /k8s-ws/request-size：固定响应 {accepted:true}。
func TestRequestSizeProbeEndpoint(t *testing.T) {
	s := &Services{}
	c := requestSizeCallProbe(s)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	data, _ := requestSizeEnvelope(t, c)["data"].(map[string]any)
	if data["accepted"] != true {
		t.Errorf("data.accepted = %v, want true", data["accepted"])
	}
}

// TestRequestSizeReportMissingBody 请求体缺失 / null ⇒ 400。
func TestRequestSizeReportMissingBody(t *testing.T) {
	s := &Services{}
	for _, body := range []string{"", "null"} {
		c := requestSizeCallReport(s, body)
		if c.Response.StatusCode() != http.StatusBadRequest {
			t.Fatalf("body=%q 状态码 = %d, want 400", body, c.Response.StatusCode())
		}
		if got := requestSizeEnvelope(t, c)["message"]; got != "缺少请求体" {
			t.Errorf("body=%q message = %v, want 缺少请求体", body, got)
		}
	}
}

// TestRequestSizeReportEmptyObject 空对象 {} 是**非 null** ⇒ 正常受理。
func TestRequestSizeReportEmptyObject(t *testing.T) {
	s := &Services{}
	c := requestSizeCallReport(s, `{}`)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
}

// TestRequestSizeReportStoresProbe 上报后存下「最近一次」结果，timestamp 缺省时补当前时间。
func TestRequestSizeReportStoresProbe(t *testing.T) {
	s := &Services{}
	requestSizeProbeStore.Lock()
	requestSizeProbeStore.latest = nil
	requestSizeProbeStore.Unlock()

	body := `{"status":"ok","acceptedBytes":8192,"rejectedBytes":16384,"authIncluded":true,` +
		`"path":"/k8s-ws/request-size","browserHost":"kuboard.example.com"}`
	c := requestSizeCallReport(s, body)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}

	requestSizeProbeStore.RLock()
	probe := requestSizeProbeStore.latest
	requestSizeProbeStore.RUnlock()
	if probe == nil {
		t.Fatal("未存下最近一次探测结果")
	}
	if probe.Status == nil || *probe.Status != "ok" {
		t.Errorf("status = %v, want ok", probe.Status)
	}
	if probe.AcceptedBytes == nil || *probe.AcceptedBytes != 8192 {
		t.Errorf("acceptedBytes = %v, want 8192", probe.AcceptedBytes)
	}
	if probe.RejectedBytes == nil || *probe.RejectedBytes != 16384 {
		t.Errorf("rejectedBytes = %v, want 16384", probe.RejectedBytes)
	}
	if probe.AuthIncluded == nil || !*probe.AuthIncluded {
		t.Errorf("authIncluded = %v, want true", probe.AuthIncluded)
	}
	if probe.Path == nil || *probe.Path != "/k8s-ws/request-size" {
		t.Errorf("path = %v, want /k8s-ws/request-size", probe.Path)
	}
	if probe.BrowserHost == nil || *probe.BrowserHost != "kuboard.example.com" {
		t.Errorf("browserHost = %v, want kuboard.example.com", probe.BrowserHost)
	}
	// timestamp 缺省 ⇒ 服务端补当前时间。
	if probe.Timestamp == nil {
		t.Error("timestamp 缺省时未补当前时间")
	}
}

// TestRequestSizeReportExplicitTimestamp 显式带的 timestamp 保留原值。
func TestRequestSizeReportExplicitTimestamp(t *testing.T) {
	s := &Services{}
	stamp := "2026-03-31T21:15:50.285+08:00"
	body := `{"status":"failed","timestamp":"` + stamp + `"}`
	c := requestSizeCallReport(s, body)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	requestSizeProbeStore.RLock()
	probe := requestSizeProbeStore.latest
	requestSizeProbeStore.RUnlock()
	if probe == nil || probe.Timestamp == nil {
		t.Fatal("未存下最近一次探测结果")
	}
	if probe.Timestamp.UTC().Format("2006-01-02T15:04:05") != "2026-03-31T13:15:50" {
		t.Errorf("timestamp = %s, want 2026-03-31T13:15:50Z（+08:00 输入）", probe.Timestamp)
	}
}

// TestRequestSizeReportBadJSON 非法 JSON ⇒ 400。
func TestRequestSizeReportBadJSON(t *testing.T) {
	s := &Services{}
	c := requestSizeCallReport(s, "{not-json")
	if c.Response.StatusCode() != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400", c.Response.StatusCode())
	}
}
