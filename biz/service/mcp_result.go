package service

import (
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// MCP 结果信封 —— 对齐原版 cn.kuboard.mcp.result.KuboardMcpResult。
//
// 原版是 record，序列化后的字段顺序（Jackson 按 record 声明顺序）：
//
//	success, summary, dangerLevel, dryRun, dryRunUnsupported,
//	confirmRequired, confirmToken, data, meta, expiresAt,
//	planId, planRequired, approvalToken, dryRunSummary
//
// ⚠️ null 是**显式字段**（Jackson 默认不过滤 null），故用 orderedmap.PutKeep。
// meta.timestamp 是 Instant.toString() ⇒ UTC + 纳秒（2026-11-03T11:28:25.109530382Z）。
const (
	// DangerLow 危险等级 LOW（只读工具默认）。
	DangerLow = "LOW"
	// DangerMedium 危险等级 MEDIUM（写工具，需审批）。
	DangerMedium = "MEDIUM"
	// DangerHigh 危险等级 HIGH（高危写工具，需审批）。
	DangerHigh = "HIGH"
)

// mcpResult 是 KuboardMcpResult 的复刻（保序）。
type mcpResult struct {
	success           bool
	summary           string
	dangerLevel       string
	dryRun            bool
	dryRunUnsupported bool
	confirmRequired   any
	confirmToken      any
	data              any
	meta              *orderedmap.Map
	expiresAt         any
	planID            any
	planRequired      bool
	approvalToken     any
	dryRunSummary     any
}

// mcpNow 返回原版 Instant.toString() 形态的时间戳（UTC + 纳秒）。
func mcpNow() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
}

// mcpMeta 构造 meta（只含 timestamp）。
func mcpMeta() *orderedmap.Map {
	m := orderedmap.New()
	m.Put("timestamp", mcpNow())
	return m
}

// mcpResultOK 构造成功结果（对应 KuboardMcpResult.ok）。
func mcpResultOK(summary string, data any) *mcpResult {
	return &mcpResult{
		success:     true,
		summary:     summary,
		dangerLevel: DangerLow,
		data:        data,
		meta:        mcpMeta(),
	}
}

// mcpResultError 构造失败结果（对应 KuboardMcpResult.error）。
func mcpResultError(summary string, data any) *mcpResult {
	return &mcpResult{
		success:     false,
		summary:     summary,
		dangerLevel: DangerLow,
		data:        data,
		meta:        mcpMeta(),
	}
}

// json 按原版字段顺序序列化（null 保留）。
func (r *mcpResult) json() string {
	m := orderedmap.New()
	m.PutKeep("success", r.success)
	m.PutKeep("summary", r.summary)
	m.PutKeep("dangerLevel", r.dangerLevel)
	m.PutKeep("dryRun", r.dryRun)
	m.PutKeep("dryRunUnsupported", r.dryRunUnsupported)
	m.PutKeep("confirmRequired", r.confirmRequired)
	m.PutKeep("confirmToken", r.confirmToken)
	m.PutKeep("data", r.data)
	m.PutKeep("meta", r.meta)
	m.PutKeep("expiresAt", r.expiresAt)
	m.PutKeep("planId", r.planID)
	m.PutKeep("planRequired", r.planRequired)
	m.PutKeep("approvalToken", r.approvalToken)
	m.PutKeep("dryRunSummary", r.dryRunSummary)
	b, err := mcp.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// mcpToolContent 把结果信封包成 MCP 的 content 结构。
//
// 原版形态（实测）：
//
//	{"content":[{"type":"text","text":"<信封 JSON 字符串>"}],"isError":false}
func mcpToolContent(r *mcpResult) *orderedmap.Map {
	text := orderedmap.New()
	text.Put("type", "text")
	text.Put("text", r.json())

	content := orderedmap.New()
	content.Put("content", []any{text})
	content.Put("isError", false)
	return content
}
