package service

// MCP Pod exec 工具单测（对应原版 cn.kuboard.mcp.tool.exec.PodExecPolicy
// 与 cn.kuboard.mcp.tool.PodExecTools）。
//
// 覆盖：
//   - 只读策略的**每一条拒绝分支**（超长 / 元字符 / 换行 / 拒绝名单 /
//     非白名单 / 参数过多 / 未闭合引号 / 空命令）与放行分支；
//   - 工具失败返回 success=false 的**信封**（不是 JSON-RPC error），
//     summary 文案与上游逐字一致；
//   - 策略判定（DISABLED / READONLY / APPROVAL）。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---- 并发闸（podExecConcurrentGate）----

// TestPodExecGateLimitsConcurrency 钉住闸的上限语义：第 N 个名额拿到，第 N+1 个被拒。
func TestPodExecGateLimitsConcurrency(t *testing.T) {
	const userKey = "gate-user"
	const limit = 2

	if !podExecAcquire(userKey, limit) {
		t.Fatal("第 1 个名额应拿到")
	}
	if !podExecAcquire(userKey, limit) {
		t.Fatal("第 2 个名额应拿到")
	}
	if podExecAcquire(userKey, limit) {
		t.Fatal("超出上限的第 3 个名额应被拒")
	}

	// 归还一个名额 ⇒ 又能拿到一个（闸是计数，不是布尔）。
	podExecRelease(userKey)
	if !podExecAcquire(userKey, limit) {
		t.Fatal("归还一个名额后应能再拿到一个")
	}
}

// TestPodExecGateReleasesKeyWhenIdle 钉住「归零删键」：键数不随用户数无界增长。
//
// 背景（本次修的 bug）：原实现只增不减 ⇒ 每个用过 exec 的用户都在 map 里永久留一条。
func TestPodExecGateReleasesKeyWhenIdle(t *testing.T) {
	const userKey = "gate-idle-user"

	podExecConcurrentGate.Lock()
	podExecConcurrentGate.counts = map[string]int{}
	podExecConcurrentGate.Unlock()

	if !podExecAcquire(userKey, 1) {
		t.Fatal("名额应拿到")
	}
	podExecConcurrentGate.Lock()
	_, present := podExecConcurrentGate.counts[userKey]
	podExecConcurrentGate.Unlock()
	if !present {
		t.Fatal("在途时应有计数键")
	}

	podExecRelease(userKey)
	podExecConcurrentGate.Lock()
	_, present = podExecConcurrentGate.counts[userKey]
	podExecConcurrentGate.Unlock()
	if present {
		t.Fatal("归零后应删键（键数须有界）")
	}
}

// podExecTestEnvelope 取工具结果信封（success / summary / data / meta）。
func podExecTestEnvelope(t *testing.T, content *orderedmap.Map) map[string]any {
	t.Helper()
	text := mcpContentText(content)
	var env map[string]any
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("解析结果信封失败: %v (text=%s)", err, text)
	}
	return env
}

// TestExecPodReadOnlyPolicyRejects 钉住只读策略的每条拒绝分支
// （文案逐字对齐 PodExecPolicy.evaluateReadOnly）。
func TestExecPodReadOnlyPolicyRejects(t *testing.T) {
	long := strings.Repeat("a", podExecMaxCommandLength+1)
	var manyArgsBuilder strings.Builder
	manyArgsBuilder.WriteString("ls")
	for range podExecMaxArgvSegments {
		manyArgsBuilder.WriteString(" x")
	}
	manyArgs := manyArgsBuilder.String()
	cases := []struct {
		name    string
		command string
		reason  string
	}{
		{"空命令", "   ", "command is empty"},
		{"超长", long, "command is too long (max 4096 chars)"},
		{"元字符分号", "ls; rm -rf /", "command contains shell metacharacter ';'; only a single simple command is allowed (use grep -e instead of '|' in regular expressions)"},
		{"元字符管道", "ls | wc", "command contains shell metacharacter '|'; only a single simple command is allowed (use grep -e instead of '|' in regular expressions)"},
		{"元字符重定向", "cat /etc/passwd > /tmp/x", "command contains shell metacharacter '>'; only a single simple command is allowed (use grep -e instead of '|' in regular expressions)"},
		{"换行", "ls\nrm -rf /", "command contains a line break; only a single command is allowed"},
		{"拒绝名单-shell", "sh -c id", "command 'sh' is not allowed in the read-only path (it can execute other commands or modify state)"},
		{"拒绝名单-rm", "rm -rf /tmp/x", "command 'rm' is not allowed in the read-only path (it can execute other commands or modify state)"},
		{"非白名单", "myapp --version", "command 'myapp' is not in the read-only allow list"},
		{"参数过多", manyArgs, "command has too many arguments (max 32)"},
		{"未闭合引号", "ls '/tmp", "command has an unterminated quote"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := podExecEvaluateReadOnly(tc.command, podExecDefaultReadOnlyCommands)
			if verdict.readOnly {
				t.Fatalf("命令 %q 应被拒绝，实际放行", tc.command)
			}
			if verdict.reason != tc.reason {
				t.Errorf("拒绝原因 = %q, 期望 %q", verdict.reason, tc.reason)
			}
		})
	}
}

// TestExecPodReadOnlyPolicyAllows 钉住放行分支（白名单内命令 + 引号切词）。
func TestExecPodReadOnlyPolicyAllows(t *testing.T) {
	for _, command := range []string{
		"ls -l /tmp",
		"cat /etc/hosts",
		"grep -e foo /var/log/app.log",
		"ps aux",
		"df -h",
		"journalctl -u kubelet",
		"echo 'hello world'",
		"wc -l /var/log/app.log",
	} {
		verdict := podExecEvaluateReadOnly(command, podExecDefaultReadOnlyCommands)
		if !verdict.readOnly {
			t.Errorf("命令 %q 应放行，实际拒绝：%s", command, verdict.reason)
		}
	}
}

// TestExecPodPolicyDecision 钉住策略判定（PodExecPolicy.decide）。
func TestExecPodPolicyDecision(t *testing.T) {
	cases := []struct {
		policy   string
		readOnly bool
		want     podExecDecision
	}{
		{"DISABLED", true, podExecDeny},
		{"DISABLED", false, podExecDeny},
		{"READONLY", true, podExecAllow},
		{"READONLY", false, podExecDeny},
		{"APPROVAL", true, podExecAllow},
		{"APPROVAL", false, podExecRequireApproval},
		{"", true, podExecAllow},
		{"  approval  ", false, podExecRequireApproval},
	}
	for _, tc := range cases {
		if got := podExecDecide(tc.policy, tc.readOnly); got != tc.want {
			t.Errorf("decide(%q, readOnly=%v) = %v, 期望 %v", tc.policy, tc.readOnly, got, tc.want)
		}
	}
}

// TestExecPodTokenize 钉住切词规则（引号内空白不切词；引号未闭合报错）。
func TestExecPodTokenize(t *testing.T) {
	tokens, err := podExecTokenize("grep -e 'a b' /tmp/x")
	if err != nil {
		t.Fatalf("切词失败: %v", err)
	}
	want := []string{"grep", "-e", "a b", "/tmp/x"}
	if len(tokens) != len(want) {
		t.Fatalf("切词 = %v, 期望 %v", tokens, want)
	}
	for i := range want {
		if tokens[i] != want[i] {
			t.Errorf("token[%d] = %q, 期望 %q", i, tokens[i], want[i])
		}
	}
	if _, err := podExecTokenize("ls 'unterminated"); err == nil ||
		err.Error() != "command has an unterminated quote" {
		t.Errorf("未闭合引号错误 = %v, 期望 command has an unterminated quote", err)
	}
}

// TestExecPodToolRejectsUnsafeCommand 钉住工具级失败形态：
// success=false 的信封 + 逐字一致的 summary。
func TestExecPodToolRejectsUnsafeCommand(t *testing.T) {
	content, err := mcpExecPod(nil, nil, map[string]any{
		"clusterId": "c1", "namespace": "default", "name": "nginx",
		"command": "rm -rf /",
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	env := podExecTestEnvelope(t, content)
	if env["success"] != false {
		t.Errorf("success = %v, 期望 false（工具失败不是 JSON-RPC error）", env["success"])
	}
	summary, _ := env["summary"].(string)
	want := "Command rejected by the read-only policy: command 'rm' is not allowed in the read-only path " +
		"(it can execute other commands or modify state). " +
		"Use exec_pod_change if a human approval is acceptable."
	if summary != want {
		t.Errorf("summary = %q, 期望 %q", summary, want)
	}
	meta, _ := env["meta"].(map[string]any)
	if _, ok := meta["timestamp"]; !ok {
		t.Error("meta 缺 timestamp")
	}
}

// TestExecPodChangeRequiresCommand 钉住 exec_pod_change 的空命令文案
// （上游 doExec 的 "command is required"）。
func TestExecPodChangeRequiresCommand(t *testing.T) {
	content, err := mcpExecPodChange(nil, nil, map[string]any{
		"clusterId": "c1", "namespace": "default", "name": "nginx", "command": "",
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	env := podExecTestEnvelope(t, content)
	if env["success"] != false {
		t.Errorf("success = %v, 期望 false", env["success"])
	}
	if summary, _ := env["summary"].(string); summary != "command is required" {
		t.Errorf("summary = %q, 期望 %q", summary, "command is required")
	}
}

// TestExecPodDryRunNeverExecutes 钉住安全加固：带 dryRun=true 时只校验不执行。
//
// 上游 exec_pod 没有 dryRun 参数（上游靠 ALLOWED_STEP_TOOLS 不含 exec_pod
// 挡住 plan 预检这条路径）；复刻端再加一道「带 dryRun 只校验」。
func TestExecPodDryRunNeverExecutes(t *testing.T) {
	content, err := mcpExecPod(nil, nil, map[string]any{
		"clusterId": "c1", "namespace": "default", "name": "nginx",
		"command": "ls /tmp", "dryRun": true,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	env := podExecTestEnvelope(t, content)
	// 走到 RBAC / 容器解析之前 ⇒ 一定是「权限不足」而不是真实执行。
	summary, _ := env["summary"].(string)
	if strings.Contains(summary, "Executed") {
		t.Errorf("dryRun=true 时不得真实执行，summary = %q", summary)
	}
}

// TestExecPodChangeIsPlanOnly 钉住 exec_pod_change 只能经 plan 审批流
// （上游 WriteToolRegistry.WRITE_TOOLS 含 exec_pod_change）。
func TestExecPodChangeIsPlanOnly(t *testing.T) {
	tool, ok := mcp.Find("exec_pod_change")
	if !ok {
		t.Fatal("exec_pod_change 未登记")
	}
	if !tool.PlanOnly {
		t.Error("exec_pod_change 必须是 PlanOnly（不直接暴露给 agent）")
	}
	if tool.Meta.DangerLevel != "HIGH" {
		t.Errorf("exec_pod_change dangerLevel = %q, 期望 HIGH", tool.Meta.DangerLevel)
	}
	readOnly, ok := mcp.Find("exec_pod")
	if !ok {
		t.Fatal("exec_pod 未登记")
	}
	if readOnly.PlanOnly {
		t.Error("exec_pod 是只读工具，必须直接暴露")
	}
	if readOnly.Meta.DangerLevel != "LOW" {
		t.Errorf("exec_pod dangerLevel = %q, 期望 LOW", readOnly.Meta.DangerLevel)
	}
}
