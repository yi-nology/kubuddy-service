package service

// MCP diagnose_workload 单测（对应原版 cn.kuboard.mcp.tool.DiagnoseTools 与
// cn.kuboard.mcp.tool.diagnose.DiagnoseConclusionMapper）。
//
// 覆盖：
//   - 必填参数校验的逐字文案；
//   - 9 条判定规则的产出（code / severity / title）；
//   - 证据缺失（evidenceGap）的降级语义：**不是**失败，工具仍 success=true；
//   - 回溯窗口 / 结论条数的归一化。

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// diagnoseTestEnvelope 取工具结果信封。
func diagnoseTestEnvelope(t *testing.T, content *orderedmap.Map) map[string]any {
	t.Helper()
	text := mcpContentText(content)
	var env map[string]any
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("解析结果信封失败: %v (text=%s)", err, text)
	}
	return env
}

// diagnoseTestFindingCodes 取结论的 code 列表。
func diagnoseTestFindingCodes(t *testing.T, findings []any) []string {
	t.Helper()
	codes := make([]string, 0, len(findings))
	for _, f := range findings {
		item, ok := f.(*orderedmap.Map)
		if !ok {
			continue
		}
		code, _ := item.Get("code")
		s, _ := code.(string)
		codes = append(codes, s)
	}
	return codes
}

// diagnoseTestHasCode 判定结论里是否含某个 code。
func diagnoseTestHasCode(codes []string, want string) bool {
	return slices.Contains(codes, want)
}

// TestDiagnoseWorkloadArgumentValidation 钉住必填参数校验文案
// （上游 DiagnoseTools.java:89-95）。
func TestDiagnoseWorkloadArgumentValidation(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"缺 clusterId", map[string]any{"namespace": "default", "name": "nginx"},
			"invalid argument: clusterId is required"},
		{"缺 namespace", map[string]any{"clusterId": "c1", "name": "nginx"},
			"invalid argument: namespace is required"},
		{"缺 name", map[string]any{"clusterId": "c1", "namespace": "default"},
			"invalid argument: name is required"},
		{"空 name", map[string]any{"clusterId": "c1", "namespace": "default", "name": "  "},
			"invalid argument: name is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content, err := mcpDiagnoseWorkload(nil, nil, tc.args)
			if err != nil {
				t.Fatalf("工具不应返回 Go error: %v", err)
			}
			env := diagnoseTestEnvelope(t, content)
			if env["success"] != false {
				t.Errorf("success = %v, 期望 false", env["success"])
			}
			if summary, _ := env["summary"].(string); summary != tc.want {
				t.Errorf("summary = %q, 期望 %q", summary, tc.want)
			}
			meta, _ := env["meta"].(map[string]any)
			if _, ok := meta["timestamp"]; !ok {
				t.Error("meta 缺 timestamp")
			}
		})
	}
}

// TestDiagnoseWorkloadFindings 钉住判定规则的产出。
func TestDiagnoseWorkloadFindings(t *testing.T) {
	workload := map[string]any{
		"kind": "Deployment",
		"metadata": map[string]any{
			"name":              "nginx",
			"uid":               "uid-1",
			"creationTimestamp": "2026-12-02T00:00:00Z",
		},
		"spec": map[string]any{"replicas": 3},
		"status": map[string]any{
			"readyReplicas":     0,
			"updatedReplicas":   1,
			"availableReplicas": 0,
			"conditions": []any{
				map[string]any{
					"type": "Progressing", "status": "False", "reason": "ProgressDeadlineExceeded",
				},
			},
		},
	}
	pod := map[string]any{
		"metadata": map[string]any{"name": "nginx-abc", "uid": "pod-1"},
		"status": map[string]any{
			"phase": "Running",
			"containerStatuses": []any{
				map[string]any{
					"name":         "nginx",
					"restartCount": 7,
					"state": map[string]any{
						"waiting": map[string]any{"reason": "CrashLoopBackOff"},
					},
					"lastState": map[string]any{
						"terminated": map[string]any{"exitCode": 137},
					},
				},
			},
		},
	}
	event := map[string]any{
		"metadata": map[string]any{"name": "nginx-abc.evt"},
		"reason":   "BackOff",
		"message":  "Back-off restarting failed container",
		"type":     "Warning",
		"involvedObject": map[string]any{
			"name": "nginx-abc", "kind": "Pod", "uid": "pod-1",
		},
	}

	facts := diagnoseFacts{
		workload: workload,
		pods:     []map[string]any{pod},
		events:   []map[string]any{event},
	}
	findings := diagnoseMapFindings(facts, diagnoseDefaultMaxFindings)
	codes := diagnoseTestFindingCodes(t, findings)

	for _, want := range []string{"POD_CRASHLOOP", "NO_READY_PODS", "REPLICA_MISMATCH", "ROLLING_UPDATE_STUCK"} {
		if !diagnoseTestHasCode(codes, want) {
			t.Errorf("结论缺少 %s，实际=%v", want, codes)
		}
	}
	// 严重度降序：CRITICAL(NO_READY_PODS) 应排第一。
	if len(codes) == 0 || codes[0] != "NO_READY_PODS" {
		t.Errorf("结论未按严重度降序，实际=%v", codes)
	}
}

// TestDiagnoseWorkloadMetricAnomaly 钉住 METRIC_ANOMALY 判定
// （上游 mapMetricAnomaly：value > baseline 才算异常）。
func TestDiagnoseWorkloadMetricAnomaly(t *testing.T) {
	baseline := 2.0
	workload := map[string]any{
		"kind":     "Deployment",
		"metadata": map[string]any{"name": "nginx"},
		"spec":     map[string]any{"replicas": 1},
		"status":   map[string]any{"readyReplicas": 1},
	}
	facts := diagnoseFacts{
		workload: workload,
		samples: []diagnoseMetricSample{
			{query: "up", value: 5, baseline: &baseline},
			{query: "down", value: 1, baseline: &baseline},
		},
	}
	codes := diagnoseTestFindingCodes(t, diagnoseMapFindings(facts, diagnoseDefaultMaxFindings))
	if !diagnoseTestHasCode(codes, "METRIC_ANOMALY") {
		t.Errorf("缺少 METRIC_ANOMALY，实际=%v", codes)
	}
	if diagnoseTestHasCode(codes, "POD_CRASHLOOP") {
		t.Errorf("无 Pod 证据时不应有 POD_CRASHLOOP，实际=%v", codes)
	}
}

// TestDiagnoseWorkloadEvidenceGapIsDegraded 钉住「证据缺失是降级不是失败」。
func TestDiagnoseWorkloadEvidenceGapIsDegraded(t *testing.T) {
	gaps := &diagnoseGapSet{seen: map[string]bool{}}
	gaps.add("pod", "无 pods list 权限，跳过 Pod 证据", "无法判断 Pod 级故障")
	gaps.add("pod", "无 pods list 权限，跳过 Pod 证据", "无法判断 Pod 级故障") // 重复
	gaps.add("event", "无 events list 权限，跳过 Event 证据", "无法确认事件")
	list := gaps.list()
	if len(list) != 2 {
		t.Fatalf("evidenceGap 数 = %d, 期望 2（同 source+reason 去重）", len(list))
	}
	summary := diagnoseBuildSummary("nginx", []any{}, list)
	if summary != "工作负载 nginx 未发现明显异常；部分证据缺失：pod/event" {
		t.Errorf("summary = %q", summary)
	}
}

// TestDiagnoseNormalizeLimits 钉住回溯窗口 / 结论条数归一化
// （上游 normalizeLookback / normalizeMaxFindings）。
func TestDiagnoseNormalizeLimits(t *testing.T) {
	if got := diagnoseNormalizeLookback(0); got != 60 {
		t.Errorf("lookback(0) = %d, 期望 60", got)
	}
	if got := diagnoseNormalizeLookback(10000); got != 1440 {
		t.Errorf("lookback(10000) = %d, 期望 1440", got)
	}
	if got := diagnoseNormalizeLookback(30); got != 30 {
		t.Errorf("lookback(30) = %d, 期望 30", got)
	}
	if got := diagnoseNormalizeMaxFindings(0); got != 20 {
		t.Errorf("maxFindings(0) = %d, 期望 20", got)
	}
	if got := diagnoseNormalizeMaxFindings(1000); got != 100 {
		t.Errorf("maxFindings(1000) = %d, 期望 100", got)
	}
}
