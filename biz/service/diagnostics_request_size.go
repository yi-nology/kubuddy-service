package service

// 请求长度预算探测（对齐上游 Kuboard v4.3.7.1 新增的两条端点）。
//
//	GET  /k8s-ws/request-size                      —— ProxyProbeController.probeRequestSize
//	POST /api/health.kuboard.cn/v4/diagnostics/request-size-probe
//	                                              —— DiagnosticsController.reportRequestSizeProbe
//
// 上游语义（cn.kuboard.diagnostics.ProxyProbeController + RequestSizeProbeStore
// 反编译取证）：
//
//	· GET /k8s-ws/request-size 是**免鉴权**探针（上游 security/ConfigSecurity.java
//	  把 /k8s-ws/probe、/k8s-ws/reachability、/k8s-ws/request-size 列入 permitAll）：
//	  浏览器把 pad 拼进查询串把 request line 逐级撑长，**能拿到 200 就说明这条链路
//	  接受得了这个长度**（400/414 才是超限）。响应体固定，**不含 pad 内容**。
//	· POST 上报端点：健康诊断页在浏览器里量完，把结果（status / acceptedBytes /
//	  rejectedBytes / authIncluded / path / browserHost / timestamp / message）
//	  报上来，服务端存「最近一次」（上游默认是内存存储 InMemoryProbeResultStore）。
//	· 上报体缺 ⇒ 400 "缺少请求体"。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/diagnostics"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// requestSizeProbeStore 存最近一次上报（对齐上游 InMemoryProbeResultStore 的单槽位语义）。
var requestSizeProbeStore = struct {
	sync.RWMutex
	latest *diagnosticsRequestSizeProbe
}{}

// diagnosticsRequestSizeProbe 对齐上游 cn.kuboard.diagnostics.model.KuboardDiagnosticsRequestSizeProbe。
//
// 上游字段全是**可空**（Integer / Boolean / Date）⇒ Jackson NON_NULL 下 null 字段
// 不出现在 JSON 里；这里用指针表达同一语义。
type diagnosticsRequestSizeProbe struct {
	Status        *string    `json:"status,omitempty"`
	AcceptedBytes *int32     `json:"acceptedBytes,omitempty"`
	RejectedBytes *int32     `json:"rejectedBytes,omitempty"`
	AuthIncluded  *bool      `json:"authIncluded,omitempty"`
	Path          *string    `json:"path,omitempty"`
	BrowserHost   *string    `json:"browserHost,omitempty"`
	Timestamp     *time.Time `json:"-"`
	Message       *string    `json:"message,omitempty"`
}

// UnmarshalJSON 解析浏览器上报体；timestamp 是 ISO 串（Jackson 的 Date 形态）。
func (p *diagnosticsRequestSizeProbe) UnmarshalJSON(b []byte) error {
	var raw struct {
		Status        *string `json:"status"`
		AcceptedBytes *int32  `json:"acceptedBytes"`
		RejectedBytes *int32  `json:"rejectedBytes"`
		AuthIncluded  *bool   `json:"authIncluded"`
		Path          *string `json:"path"`
		BrowserHost   *string `json:"browserHost"`
		Timestamp     *string `json:"timestamp"`
		Message       *string `json:"message"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	p.Status = raw.Status
	p.AcceptedBytes = raw.AcceptedBytes
	p.RejectedBytes = raw.RejectedBytes
	p.AuthIncluded = raw.AuthIncluded
	p.Path = raw.Path
	p.BrowserHost = raw.BrowserHost
	p.Message = raw.Message
	if raw.Timestamp != nil && *raw.Timestamp != "" {
		t, err := time.Parse(time.RFC3339Nano, *raw.Timestamp)
		if err != nil {
			return fmt.Errorf("非法时间戳: %s", *raw.Timestamp)
		}
		p.Timestamp = &t
	}
	return nil
}

// MarshalJSON 输出上游 KuboardDiagnosticsRequestSizeProbe 的 JSON 形态。
//
// 上游字段序（cn/kuboard/diagnostics/model/KuboardDiagnosticsRequestSizeProbe.java:7-14）：
//
//	status / acceptedBytes / rejectedBytes / authIncluded / path / browserHost / timestamp / message
//
// 全字段可空 ⇒ Jackson NON_NULL 下 null 字段不出现；timestamp 是 Date ⇒ ISO 串。
func (p diagnosticsRequestSizeProbe) MarshalJSON() ([]byte, error) {
	out := newOrderedMap()
	putStr(out, "status", p.Status)
	putAny(out, "acceptedBytes", probeInt32OrNil(p.AcceptedBytes))
	putAny(out, "rejectedBytes", probeInt32OrNil(p.RejectedBytes))
	putAny(out, "authIncluded", boolOrNil(p.AuthIncluded))
	putStr(out, "path", p.Path)
	putStr(out, "browserHost", p.BrowserHost)
	if p.Timestamp != nil {
		out.Put("timestamp", response.FormatTime(*p.Timestamp))
	}
	putStr(out, "message", p.Message)
	return jsonMarshal(out)
}

// probeInt32OrNil 取可空 int32 的值（nil ⇒ nil ⇒ 该字段不出现）。
func probeInt32OrNil(p *int32) any {
	if p == nil {
		return nil
	}
	return *p
}
func init() {
	Register("ProxyProbeController.probeRequestSize", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().probeRequestSize(ctx, c)
	})
	Register("DiagnosticsController.reportRequestSizeProbe", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().reportRequestSizeProbe(ctx, c, req)
	})
}

// probeRequestSize 实现 GET /k8s-ws/request-size。
//
// 响应体固定 {"accepted": true}——**不回显 pad**（上游明确要求：响应体固定，
// 不含 pad 内容）。
func (s *Services) probeRequestSize(ctx context.Context, c *app.RequestContext) {
	response.OK(c, map[string]any{"accepted": true})
}

// reportRequestSizeProbe 实现 POST /api/health.kuboard.cn/v4/diagnostics/request-size-probe。
func (s *Services) reportRequestSizeProbe(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*diagnostics.DiagnosticsControllerReportRequestSizeProbeReq); !ok {
		response.Fail(c, http.StatusBadRequest, "缺少请求体")
		return
	}
	// 上游（DiagnosticsController.reportRequestSizeProbe :92-102）：probe == null
	// （请求体缺失或字面量 null）⇒ 400 "缺少请求体"；否则正常受理。
	//
	// ⚠️ 空对象 {} 在上游是**非 null 的空对象** ⇒ 200；这里按原始请求体判定，
	// 不能用「所有字段都是零值」当缺省（否则 {} 会被误判成 null）。
	raw := bytes.TrimSpace(c.Request.Body())
	if len(raw) == 0 || string(raw) == "null" {
		response.Fail(c, http.StatusBadRequest, "缺少请求体")
		return
	}
	var parsed diagnosticsRequestSizeProbe
	if err := json.Unmarshal(raw, &parsed); err != nil {
		response.Fail(c, http.StatusBadRequest, "缺少请求体")
		return
	}

	probe := parsed
	// 上游 DiagnosticsService.reportRequestSizeProbe：timestamp 缺省 ⇒ 补当前时间。
	if probe.Timestamp == nil {
		now := time.Now()
		probe.Timestamp = &now
	}

	requestSizeProbeStore.Lock()
	requestSizeProbeStore.latest = &probe
	requestSizeProbeStore.Unlock()

	logx.Info("收到请求长度预算探测结果",
		"status", derefProbeStr(probe.Status),
		"acceptedBytes", derefProbeInt(probe.AcceptedBytes),
		"rejectedBytes", derefProbeInt(probe.RejectedBytes),
		"authIncluded", derefProbeBool(probe.AuthIncluded),
		"approxNamespaces", diagnosticsApproxNamespaces(int64(derefProbeInt(probe.AcceptedBytes))),
		"formula", diagnosticsRequestSizeFormula())

	response.OK(c, map[string]any{"accepted": true})
}

// diagnosticsRequestSizeFormula 对齐上游 DiagnosticsDetector.requestSizeFormula
// （上游 diagnostics/DiagnosticsDetector.java:589-595）：
//
//	baseQueryBytes = 134、headerOverheadBytes = 1024、bytesPerScope = 31
//
// ⚠️ 上游把它挂在**诊断快照**的 data.requestSizeFormula 上（DiagnosticsService:199），
// 而快照的组装在 biz/service/diagnostics.go（不在本任务的文件所有权内）⇒ 这里只
// 提供同源常量，供上报日志与后续接线使用。
func diagnosticsRequestSizeFormula() *orderedmap.Map {
	return orderedmap.New().
		Put("baseQueryBytes", 134).
		Put("headerOverheadBytes", 1024).
		Put("bytesPerScope", 31)
}

// diagnosticsApproxNamespaces 对齐上游 DiagnosticsDetector.approxNamespaces：
// 可用字节 = requestBytes - 134 - 1024，每个 scope 约 31 字节。
func diagnosticsApproxNamespaces(requestBytes int64) int {
	usable := requestBytes - 134 - 1024
	if usable <= 0 {
		return 0
	}
	return int(usable / 31)
}

// derefProbeStr / derefProbeInt / derefProbeBool 是可空字段的取值助手。
func derefProbeStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefProbeInt(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

func derefProbeBool(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}
