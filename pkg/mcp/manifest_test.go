package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// manifestFileName 是入库的机器可读清单文件名（相对仓根）。
//
// 发布时按 tag 取：raw.githubusercontent.com/yi-nology/kubuddy-service/<tag>/docs/mcp-tools.json
const manifestFileName = "docs/mcp-tools.json"

// repoRoot 从测试包目录向上找仓根（以 go.mod 为界）。
//
// ⚠ 不写死相对路径 "../../"：go test 的工作目录是**包目录**，
// 但不同工具（go test / IDE / bazel 风格）可能不同 ⇒ 按 go.mod 定位更稳。
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatalf("从 %s 向上找不到 go.mod（仓根定位失败）", dir)
	return ""
}

// TestManifestMatchesCommittedFile 是**门禁本体**（issue #26 判据 3：
// 改了工具不改清单即红）。
//
// 判据 = 入库文件的字节 == 现算清单的字节。
//
// ⚠ 判据不与被检对象共享判断逻辑：清单由 pkg/mcp 的注册表现算，文件是**入库产物**
// （可能过期/被手改）⇒ 两边独立，比的是字节。
func TestManifestMatchesCommittedFile(t *testing.T) {
	path := filepath.Join(repoRoot(t), manifestFileName)
	committed, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读入库清单失败 %s: %v", path, err)
	}
	got, err := MarshalManifest()
	if err != nil {
		t.Fatalf("生成清单失败: %v", err)
	}
	if bytes.Equal(committed, got) {
		return
	}
	t.Errorf("机器可读清单与运行时注册表漂移：%s 与现算结果不一致\n"+
		"修法：go run ./tools/mcpmanifest -out %s（改工具后必须重生成）",
		manifestFileName, manifestFileName)
}

// TestManifestCoversEveryRegisteredTool 断言清单**不多不少**覆盖全量注册表。
//
// 漏一个 ⇒ 平台侧按 tag 取到的清单缺工具；多一个 ⇒ 清单有幻觉条目。
func TestManifestCoversEveryRegisteredTool(t *testing.T) {
	m := BuildManifest()
	want := len(Tools) + len(PlanOnlyTools)
	if m.ToolCount != want {
		t.Fatalf("toolCount = %d，期望 %d（Tools %d + PlanOnlyTools %d）",
			m.ToolCount, want, len(Tools), len(PlanOnlyTools))
	}
	if len(m.Tools) != want {
		t.Fatalf("清单条目数 = %d，期望 %d", len(m.Tools), want)
	}
	seen := make(map[string]int, want)
	for _, mt := range m.Tools {
		seen[mt.Name]++
	}
	for name, count := range seen {
		if count != 1 {
			t.Errorf("工具 %q 在清单里出现 %d 次（期望恰好 1 次）", name, count)
		}
	}
	// 反向：每个注册工具都在清单里。
	for i := range Tools {
		if _, ok := seen[Tools[i].Name]; !ok {
			t.Errorf("注册工具 %q 不在清单里", Tools[i].Name)
		}
	}
	for i := range PlanOnlyTools {
		if _, ok := seen[PlanOnlyTools[i].Name]; !ok {
			t.Errorf("注册工具 %q 不在清单里", PlanOnlyTools[i].Name)
		}
	}
}

// TestManifestToolFieldsMatchRuntime 断言清单条目的 name / description /
// inputSchema 与**运行时 mcp.Tool 的 JSON 逐字一致**（issue #26 判据 1）。
//
// 做法：把运行时条目按它自己的 json 标签序列化，再与清单对应字段比。
// 这样断言的是「平台拿到的 JSON 与运行时发的一致」，而不是「两份 Go 结构相等」。
func TestManifestToolFieldsMatchRuntime(t *testing.T) {
	m := BuildManifest()
	byName := make(map[string]ManifestTool, len(m.Tools))
	for _, mt := range m.Tools {
		byName[mt.Name] = mt
	}
	all := make([]*Tool, 0, len(Tools)+len(PlanOnlyTools))
	for i := range Tools {
		all = append(all, &Tools[i])
	}
	for i := range PlanOnlyTools {
		all = append(all, &PlanOnlyTools[i])
	}
	for _, rt := range all {
		mt, ok := byName[rt.Name]
		if !ok {
			t.Errorf("运行时工具 %q 不在清单里", rt.Name)
			continue
		}
		raw, err := json.Marshal(rt)
		if err != nil {
			t.Fatalf("序列化运行时工具 %q 失败: %v", rt.Name, err)
		}
		var runtime struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		}
		if err := json.Unmarshal(raw, &runtime); err != nil {
			t.Fatalf("解析运行时工具 %q 失败: %v", rt.Name, err)
		}
		if mt.Name != runtime.Name {
			t.Errorf("%s: 清单 name = %q，运行时 = %q", rt.Name, mt.Name, runtime.Name)
		}
		if mt.Description != runtime.Description {
			t.Errorf("%s: 清单 description 与运行时不一致", rt.Name)
		}
		if !jsonEqual(t, mt.InputSchema, runtime.InputSchema) {
			t.Errorf("%s: 清单 inputSchema 与运行时不一致", rt.Name)
		}
	}
}

// jsonEqual 比较两段 JSON 的**语义**（忽略空白与对象键序）。
func jsonEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		t.Fatalf("解析 JSON 失败: %v", err)
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		t.Fatalf("解析 JSON 失败: %v", err)
	}
	ab, err := json.Marshal(av)
	if err != nil {
		t.Fatalf("规范化 JSON 失败: %v", err)
	}
	bb, err := json.Marshal(bv)
	if err != nil {
		t.Fatalf("规范化 JSON 失败: %v", err)
	}
	return bytes.Equal(ab, bb)
}

// TestManifestWriteClassification 断言「写/读、是否需要审批」与运行时的
// 写工具定义同源（PlanOnly + 会改状态的 plan 工具 #99），且与审批门的裁剪口径一致。
func TestManifestWriteClassification(t *testing.T) {
	m := BuildManifest()
	for _, mt := range m.Tools {
		_, planWrite := planToolWriteMeta[mt.Name]
		isWrite := mt.KuBuddy.PlanOnly || planWrite
		wantKind := ToolKindRead
		if isWrite {
			wantKind = ToolKindWrite
		}
		if mt.KuBuddy.Kind != wantKind {
			t.Errorf("%s: kind = %q，期望 %q", mt.Name, mt.KuBuddy.Kind, wantKind)
		}
		if planWrite {
			if mt.KuBuddy.RequiresApproval != planToolWriteMeta[mt.Name].requiresApproval {
				t.Errorf("%s: requiresApproval = %v，与 plan 工具标注不一致", mt.Name, mt.KuBuddy.RequiresApproval)
			}
			if mt.Annotations.ReadOnlyHint {
				t.Errorf("%s: 会改状态的 plan 工具不得 readOnlyHint=true", mt.Name)
			}
		} else {
			if mt.KuBuddy.RequiresApproval != mt.KuBuddy.PlanOnly {
				t.Errorf("%s: requiresApproval(%v) 与 planOnly(%v) 不一致",
					mt.Name, mt.KuBuddy.RequiresApproval, mt.KuBuddy.PlanOnly)
			}
			if mt.Annotations.ReadOnlyHint == mt.KuBuddy.PlanOnly {
				t.Errorf("%s: readOnlyHint(%v) 与写工具标记(%v) 矛盾",
					mt.Name, mt.Annotations.ReadOnlyHint, mt.KuBuddy.PlanOnly)
			}
		}
	}
}

// #99：apply_plan / apply_plan_after_approval 必须非只读、非 LOW、需审批。
func TestManifestPlanWriteTools(t *testing.T) {
	m := BuildManifest()
	byName := map[string]ManifestTool{}
	for _, mt := range m.Tools {
		byName[mt.Name] = mt
	}
	for _, name := range []string{"create_plan", "append_step_to_plan", "finalize_plan", "apply_plan", "apply_plan_after_approval"} {
		mt, ok := byName[name]
		if !ok {
			t.Fatalf("清单缺 plan 工具 %s", name)
		}
		if mt.KuBuddy.Kind != ToolKindWrite || mt.Annotations.ReadOnlyHint {
			t.Errorf("%s 应为写工具（kind=write、readOnlyHint=false），实际 kind=%s readOnly=%v",
				name, mt.KuBuddy.Kind, mt.Annotations.ReadOnlyHint)
		}
		if mt.KuBuddy.PlanOnly {
			t.Errorf("%s 不应被标成 planOnly（它是直接暴露的 plan 工具）", name)
		}
	}
	for _, name := range []string{"apply_plan", "apply_plan_after_approval"} {
		mt := byName[name]
		if !mt.KuBuddy.RequiresApproval {
			t.Errorf("%s 必须 requiresApproval=true", name)
		}
		if mt.KuBuddy.DangerLevel == DangerLevelLow {
			t.Errorf("%s 不得为 LOW 危险等级", name)
		}
	}
}

// TestManifestWriteToolsDeclareDangerLevel 断言**写工具必须显式声明危险等级**。
//
// 这是 manifestDangerLevel 的空串兜底的前提：若哪天出现「未声明等级的写工具」，
// 兜底会把写工具标成 LOW ⇒ 平台侧误判风险 ⇒ 本用例当场判红。
func TestManifestWriteToolsDeclareDangerLevel(t *testing.T) {
	for i := range PlanOnlyTools {
		tl := &PlanOnlyTools[i]
		if tl.Meta.DangerLevel == "" {
			t.Errorf("写工具 %q 未声明 DangerLevel（清单会兜底成 LOW，误导风险判断）", tl.Name)
		}
	}
}

// TestManifestDangerLevelValues 断言危险等级只取 LOW / MEDIUM / HIGH 三档。
func TestManifestDangerLevelValues(t *testing.T) {
	m := BuildManifest()
	for _, mt := range m.Tools {
		switch mt.KuBuddy.DangerLevel {
		case DangerLevelLow, DangerLevelMedium, DangerLevelHigh:
		default:
			t.Errorf("%s: dangerLevel = %q，不在三档内", mt.Name, mt.KuBuddy.DangerLevel)
		}
	}
}

// TestManifestVisibilityMatchesCapabilityGate 断言清单里的 capability 判定键
// 与运行时 capability 门的规则**同源同值**（issue #26 判据 2）。
func TestManifestVisibilityMatchesCapabilityGate(t *testing.T) {
	m := BuildManifest()
	for _, mt := range m.Tools {
		vis := mt.KuBuddy.Visibility
		want := CapabilityFeatureKey("", vis.APIGroup, vis.Resource)
		if vis.CapabilityFeatureKey != want {
			t.Errorf("%s: capabilityFeatureKey = %q，期望 %q",
				mt.Name, vis.CapabilityFeatureKey, want)
		}
		if vis.ScopeType == "" {
			t.Errorf("%s: scopeType 兜底为空", mt.Name)
		}
		if vis.Verb == "" {
			t.Errorf("%s: verb 兜底为空", mt.Name)
		}
	}
}

// TestManifestOrderMatchesRuntime 断言清单顺序 = Tools 后接 PlanOnlyTools
// （与运行时 mcpVisibleTools 的全量拼接顺序一致 ⇒ 运行时列表是本清单的子序列）。
func TestManifestOrderMatchesRuntime(t *testing.T) {
	m := BuildManifest()
	if len(m.Tools) != len(Tools)+len(PlanOnlyTools) {
		t.Fatalf("清单长度 %d ≠ 全量 %d", len(m.Tools), len(Tools)+len(PlanOnlyTools))
	}
	for i := range Tools {
		if m.Tools[i].Name != Tools[i].Name {
			t.Fatalf("清单第 %d 项 = %q，期望 %q", i, m.Tools[i].Name, Tools[i].Name)
		}
	}
	for i := range PlanOnlyTools {
		idx := len(Tools) + i
		if m.Tools[idx].Name != PlanOnlyTools[i].Name {
			t.Fatalf("清单第 %d 项 = %q，期望 %q", idx, m.Tools[idx].Name, PlanOnlyTools[i].Name)
		}
	}
}

// TestCapabilityFeatureKeyRule 钉住 capability 判定键的规则本身
// （非空 capability 原样返回；空 ⇒ cacheable.{apiGroup}.{resource}）。
func TestCapabilityFeatureKeyRule(t *testing.T) {
	cases := []struct {
		name                     string
		capability, group, resrc string
		want                     string
	}{
		{"空 capability 走 cacheable 回退", "", "apps", "deployments", "cacheable.apps.deployments"},
		{"core 组空 group 出双点", "", "", "pods", "cacheable..pods"},
		{"非空 capability 原样返回", "clusterable.v1", "apps", "deployments", "clusterable.v1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CapabilityFeatureKey(c.capability, c.group, c.resrc); got != c.want {
				t.Errorf("CapabilityFeatureKey(%q,%q,%q) = %q，期望 %q",
					c.capability, c.group, c.resrc, got, c.want)
			}
		})
	}
}
