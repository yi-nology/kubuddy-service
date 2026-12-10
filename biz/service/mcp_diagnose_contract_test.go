package service

// diagnose_workload 的指标缺口文案（对齐 DiagnoseEvidenceAssembler.addMetricGap）。

import (
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

func TestDiagnoseMetricGapReason(t *testing.T) {
	if got := diagnoseMetricGapReason(nil); got != "Prometheus 未配置或不可达" {
		t.Fatalf("nil 结果 reason = %q", got)
	}
	notFound := mcpResultError("Prometheus not found in cluster c1", nil)
	notFound.meta = mcpPromErrorMeta("c1", "PROM_NOT_FOUND")
	if got := diagnoseMetricGapReason(notFound); got != "Prometheus 未配置或不可达" {
		t.Fatalf("PROM_NOT_FOUND reason = %q", got)
	}
	disabled := mcpPromDisabledResult()
	if got := diagnoseMetricGapReason(disabled); got != "Prometheus 未配置或不可达" {
		t.Fatalf("disabled reason = %q", got)
	}
	unreachable := mcpResultError("Prometheus not reachable: boom", nil)
	unreachable.meta = mcpPromErrorMeta("c1", "PROM_UNREACHABLE")
	if got := diagnoseMetricGapReason(unreachable); got != "Prometheus 不可达" {
		t.Fatalf("PROM_UNREACHABLE reason = %q", got)
	}
	other := mcpResultError("Prometheus query error: bad promql", nil)
	other.meta = mcpPromErrorMeta("c1", "PROM_QUERY_ERROR")
	if got := diagnoseMetricGapReason(other); !strings.Contains(got, "指标查询失败: Prometheus query error: bad promql") {
		t.Fatalf("其它错误 reason = %q", got)
	}
	// gapSet 去重：同一 source+reason 只记一条。
	gaps := &diagnoseGapSet{seen: map[string]bool{}}
	gaps.add("metric", "Prometheus 不可达", "无法确认资源占用趋势")
	gaps.add("metric", "Prometheus 不可达", "无法确认资源占用趋势")
	if list := gaps.list(); len(list) != 1 {
		t.Fatalf("缺口去重后应为 1 条，实际 %d: %v", len(list), list)
	}
	_ = orderedmap.New()
}
