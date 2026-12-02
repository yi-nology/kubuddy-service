package service

// K8sCapabilityGate 可见性门单测（ISSUE-049 L4 前半）：
//
//	门三态（true / false / 白名单兜底）+ featureKey 两分支 + tools/list 过滤
//	+ tools/call 隐藏逐字 JSON + gate_hidden 审计行 + isSupported/cacheable/apiVersion。
//
// 因 ToolMeta 无 capability 字段（生成物禁改，见 mcpToolFeatureKey 注释），
// 生产路径 featureKey 恒为 cacheable.*、命中不了规则表 ⇒ false 态经
// mcpCapabilityResolveHook 接缝注入（对齐本仓 mcpAuditInsertHook 模式）。

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// setGateResolve 注入门的 resolve 接缝并在子测试结束还原。
func setGateResolve(t *testing.T, fn func(s *Services, clusterID, feature string) *capabilityEntry) {
	t.Helper()
	old := mcpCapabilityResolveHook
	mcpCapabilityResolveHook = fn
	t.Cleanup(func() { mcpCapabilityResolveHook = old })
}

// ---------- featureKey ----------

// TestMcpBuildFeatureKey 钉住 buildFeatureKey 两分支（原 K8sCapabilityGate.java:130-144）。
func TestMcpBuildFeatureKey(t *testing.T) {
	// 分支 1：capability 非空 ⇒ 原样（原 :134-136）
	if got := mcpBuildFeatureKey("policy.eviction", "policy", "Eviction"); got != "policy.eviction" {
		t.Errorf("capability 非空分支 = %q, want policy.eviction", got)
	}
	// 分支 2：capability 空 ⇒ cacheable.{group}.{resource}（原 :140）
	if got := mcpBuildFeatureKey("", "apps", "deployments"); got != "cacheable.apps.deployments" {
		t.Errorf("fallback 分支 = %q, want cacheable.apps.deployments", got)
	}
	// core 组 apiGroup 空 ⇒ 双点拼接（与原 PodTools capability="cacheable..pods" 同形）
	if got := mcpBuildFeatureKey("", "", "pods"); got != "cacheable..pods" {
		t.Errorf("core 组 fallback = %q, want cacheable..pods", got)
	}
	// meta null ⇒ ""（原 :131-133）
	if got := mcpToolFeatureKey(nil); got != "" {
		t.Errorf("meta nil featureKey = %q, want 空串", got)
	}
	// 现状缺口：ToolMeta 无 capability 字段 ⇒ 恒走 fallback
	meta := &mcp.ToolMeta{APIGroup: "policy", Resource: "Eviction"}
	if got := mcpToolFeatureKey(meta); got != "cacheable.policy.Eviction" {
		t.Errorf("meta featureKey = %q, want cacheable.policy.Eviction（capability 缺口下的 fallback）", got)
	}
}

// ---------- isVisible 三态 ----------

// TestMcpCapabilityIsVisibleTriState 钉住门的三态判定与两个 null 放行分支。
func TestMcpCapabilityIsVisibleTriState(t *testing.T) {
	s := newPlanSecServices(t)
	meta := &mcp.ToolMeta{APIGroup: "apps", Resource: "deployments"}

	t.Run("clusterId为空⇒放行", func(t *testing.T) {
		// 原 :26-27 clusterId == null ⇒ true（tools/list 走此分支）
		if !s.mcpCapabilityIsVisible(meta, "") {
			t.Error("clusterId 空应放行")
		}
	})
	t.Run("meta为nil⇒放行", func(t *testing.T) {
		// 原 :28-29 meta == null ⇒ true
		if !s.mcpCapabilityIsVisible(nil, "cg1") {
			t.Error("meta nil 应放行")
		}
	})
	t.Run("白名单兜底-无规则entry", func(t *testing.T) {
		// 真实 resolve：cacheable.* 无规则 ⇒ FALLBACK_UNAVAILABLE（决策不在
		// ok 集合）⇒ 白名单兜底放行（原 :57-64）
		if !s.mcpCapabilityIsVisible(meta, "cg-none") {
			t.Error("无规则 entry 应白名单兜底放行")
		}
	})
	t.Run("true", func(t *testing.T) {
		// ok 决策 + value "true" ⇒ true（原 :41-47）
		setGateResolve(t, func(*Services, string, string) *capabilityEntry {
			return &capabilityEntry{Name: "f", Decision: "STATIC_TABLE", Value: true}
		})
		if !s.mcpCapabilityIsVisible(meta, "cg1") {
			t.Error("STATIC_TABLE+true 应可见")
		}
	})
	t.Run("false", func(t *testing.T) {
		// ok 决策 + value "false" ⇒ false（原 :49-55）
		setGateResolve(t, func(*Services, string, string) *capabilityEntry {
			return &capabilityEntry{Name: "f", Decision: "STATIC_TABLE", Value: false}
		})
		if s.mcpCapabilityIsVisible(meta, "cg1") {
			t.Error("STATIC_TABLE+false 应隐藏")
		}
	})
	t.Run("decision不在集合⇒兜底", func(t *testing.T) {
		// FALLBACK_UNAVAILABLE 即便 value=false 也不判隐藏 ⇒ 兜底放行
		setGateResolve(t, func(*Services, string, string) *capabilityEntry {
			return &capabilityEntry{Name: "f", Decision: "FALLBACK_UNAVAILABLE", Value: false}
		})
		if !s.mcpCapabilityIsVisible(meta, "cg1") {
			t.Error("decision 不在 ok 集合应白名单兜底放行")
		}
	})
	t.Run("value非布尔串⇒兜底", func(t *testing.T) {
		// ok 决策但 value 是版本串（如 policy/v1beta1）⇒ 兜底放行（原 :57-64）
		setGateResolve(t, func(*Services, string, string) *capabilityEntry {
			return &capabilityEntry{Name: "f", Decision: "STATIC_TABLE", Value: "policy/v1beta1"}
		})
		if !s.mcpCapabilityIsVisible(meta, "cg1") {
			t.Error("非布尔 value 应白名单兜底放行")
		}
	})
	t.Run("entry为nil⇒兜底", func(t *testing.T) {
		// 原 :36-38 entry == null ⇒ true（防御分支）
		setGateResolve(t, func(*Services, string, string) *capabilityEntry { return nil })
		if !s.mcpCapabilityIsVisible(meta, "cg1") {
			t.Error("entry nil 应白名单兜底放行")
		}
	})
}

// ---------- tools/list 过滤 ----------

// TestMcpVisibleToolsCapabilityGate 钉住 tools/list 的 capability 门接线
// （原 :199-202，RBAC 之后、审批门之前）：原版 isVisible(meta, null) 对
// clusterId==null 恒放行（门 :26-27）⇒ list 侧该过滤**接上但不改变清单**；
// 这里同时断言「门接入（s 非 nil 路径可跑通）」与「清单不被改变」。
func TestMcpVisibleToolsCapabilityGate(t *testing.T) {
	s := newPlanSecServices(t)
	cfg := &sysconf.ConfigMcp{RequireApprovalForAgentWrites: true}

	namesOf := func(withGate bool) map[string]bool {
		out := map[string]bool{}
		var tools []*mcp.Tool
		if withGate {
			tools = mcpVisibleTools(cfg, mcpTestAdmin(), s)
		} else {
			tools = mcpVisibleTools(cfg, mcpTestAdmin(), nil)
		}
		for _, tool := range tools {
			out[tool.Name] = true
		}
		return out
	}

	withGate := namesOf(true)
	without := namesOf(false)
	// v4.3.7.1：41 个工具，审批门开 ⇒ 藏 10 个写工具 ⇒ 31
	// （上游 WriteToolRegistry.java:6-17）。
	if len(withGate) != 31 {
		t.Errorf("带门工具数 = %d, want 31", len(withGate))
	}
	if len(withGate) != len(without) {
		t.Fatalf("门不应改变 list 清单：带门 %d / 无门 %d", len(withGate), len(without))
	}
	for name := range without {
		if !withGate[name] {
			t.Errorf("门不应隐藏工具 %s", name)
		}
	}
}

// ---------- tools/call 隐藏 ----------

// TestCallMCPToolCapabilityGateHidden 钉住 call 侧隐藏：逐字 JSON、
// gate_hidden 审计行字段、以及「能力门在审批门之前」的顺序。
func TestCallMCPToolCapabilityGateHidden(t *testing.T) {
	s := newPlanSecServices(t)
	rows := captureMCPAudit(t)
	c := newFixCtx(http.MethodPost, "/mcp")
	user := secUser("u1")

	setMCPConf(t, s, &sysconf.ConfigMcp{
		Enabled: true, RequireApprovalForAgentWrites: true, ToolsWhiteList: []string{},
	})
	// 注入 false 决策 ⇒ 门命中（apply_k8s 是写工具，审批门也是 ON —— 若顺序
	// 反了会落 gate_blocked 而不是 gate_hidden）
	setGateResolve(t, func(*Services, string, string) *capabilityEntry {
		return &capabilityEntry{Name: "cacheable.apps.deployments", Decision: "STATIC_TABLE", Value: false}
	})

	gateBlockedBefore := secCountAudit(*rows, "MCP/gate_blocked")
	out, err := s.callMCPTool(c, user, "apply_k8s", map[string]any{
		"clusterId": "cg1", "namespace": "default",
	})
	if err != nil {
		t.Fatalf("门隐藏不应是 JSON-RPC error: %v", err)
	}
	// 逐字对齐原版 KuboardScopedToolCallbackProvider.java:281 的返回串
	const want = `{"success":false,"summary":"tool hidden by capability gate","data":null}`
	if got := mcpContentText(out); got != want {
		t.Errorf("门隐藏返回串 = %q, want 逐字 %q", got, want)
	}
	if isErr, _ := out.Get("isError"); isErr != false {
		t.Error("门隐藏是工具正常返回，isError 应为 false")
	}

	// 审计行（原 McpAuditAppender.recordHiddenByGate:312-355 口径）
	hidden := secFindAudit(*rows, "MCP/gate_hidden")
	if hidden == nil {
		t.Fatal("门隐藏必须落 MCP/gate_hidden 审计行")
	}
	if derefInt(hidden.Status) != 403 {
		t.Errorf("gate_hidden status = %d, want 403", derefInt(hidden.Status))
	}
	if derefStr(hidden.Verb) != "list" {
		t.Errorf("gate_hidden verb = %s, want list", derefStr(hidden.Verb))
	}
	if derefStr(hidden.RequestURI) != "/mcp/tools/apply_k8s" {
		t.Errorf("gate_hidden request_uri = %s", derefStr(hidden.RequestURI))
	}
	if derefStr(hidden.ClusterID) != "cg1" {
		t.Errorf("gate_hidden cluster_id = %s, want cg1", derefStr(hidden.ClusterID))
	}
	// 原版唯一调用点（:278）namespace 传 null ⇒ 审计行 namespace 为空
	if derefStr(hidden.Namespace) != "" {
		t.Errorf("gate_hidden namespace = %s, want 空", derefStr(hidden.Namespace))
	}

	// 顺序：能力门在审批门之前 ⇒ 不落 gate_blocked（原版 call() :275 先于 :325）
	if got := secCountAudit(*rows, "MCP/gate_blocked"); got != gateBlockedBefore {
		t.Errorf("能力门命中不应再落 gate_blocked 审计：%d → %d", gateBlockedBefore, got)
	}
	// 门未命中时不受影响（去掉接缝 ⇒ 回到白名单兜底放行）
	setGateResolve(t, nil)
	out2, err := s.callMCPTool(c, user, "create_plan", map[string]any{"description": "gate off"})
	if err != nil {
		t.Fatalf("门放行后 plan 工具应可执行: %v", err)
	}
	if strings.Contains(mcpContentText(out2), mcpGateHiddenSummary) {
		t.Errorf("无 false 决策时不应被门隐藏: %s", mcpContentText(out2))
	}
}

// ---------- isSupported / cacheable / apiVersion ----------

// TestMcpCapabilityIsSupported 钉住 isSupported 判定与 null 加固。
func TestMcpCapabilityIsSupported(t *testing.T) {
	s := newPlanSecServices(t)
	meta := &mcp.ToolMeta{APIGroup: "apps", Resource: "deployments"}

	// meta nil ⇒ false（原 :75-76）
	if s.mcpCapabilityIsSupported(nil, "cg1") {
		t.Error("meta nil 应为 false")
	}
	// entry nil ⇒ false —— 有意加固：原版此处解引用会 NPE
	setGateResolve(t, func(*Services, string, string) *capabilityEntry { return nil })
	if s.mcpCapabilityIsSupported(meta, "cg1") {
		t.Error("entry nil 应为 false（加固，原版会 NPE）")
	}
	// 真实 resolve：无规则 ⇒ FALLBACK_UNAVAILABLE ⇒ false
	setGateResolve(t, nil)
	if s.mcpCapabilityIsSupported(meta, "cg-none") {
		t.Error("无规则 entry 应为 false")
	}
	// STATIC_TABLE + true ⇒ true
	setGateResolve(t, func(*Services, string, string) *capabilityEntry {
		return &capabilityEntry{Name: "f", Decision: "STATIC_TABLE", Value: true}
	})
	if !s.mcpCapabilityIsSupported(meta, "cg1") {
		t.Error("STATIC_TABLE+true 应为 true")
	}
	// decision 不在集合 ⇒ false（即便 value 为 true）
	setGateResolve(t, func(*Services, string, string) *capabilityEntry {
		return &capabilityEntry{Name: "f", Decision: "L2_PROBE", Value: true}
	})
	if s.mcpCapabilityIsSupported(meta, "cg1") {
		t.Error("L2_PROBE 不在 ok 集合应为 false")
	}
}

// TestMcpCapabilityCacheable 钉住 cacheable：syncType ∈ {watch,polling} ⇒ true。
func TestMcpCapabilityCacheable(t *testing.T) {
	s := newPlanSecServices(t)

	// 未配置 ⇒ false（原 sync == null 分支）
	if s.mcpCapabilityCacheable("apps", "deployments") {
		t.Error("未配置 cacheResources 应为 false")
	}

	if err := s.Conf.Set("ConfigClusterSync", "cn.kuboard.systemconfig.config.ConfigClusterSync",
		"kuboard-server", map[string]any{
			"cacheResources": []map[string]any{
				{"apiGroup": "apps", "resource": "deployments", "syncType": "watch"},
				{"apiGroup": "apps", "resource": "replicasets", "syncType": "polling"},
				{"apiGroup": "apps", "resource": "daemonsets", "syncType": "nocache"},
			},
		}); err != nil {
		t.Fatalf("写 ConfigClusterSync 失败: %v", err)
	}

	if !s.mcpCapabilityCacheable("apps", "deployments") {
		t.Error("watch ⇒ 应为 true")
	}
	if !s.mcpCapabilityCacheable("apps", "replicasets") {
		t.Error("polling ⇒ 应为 true")
	}
	if s.mcpCapabilityCacheable("apps", "daemonsets") {
		t.Error("nocache ⇒ 应为 false")
	}
	if s.mcpCapabilityCacheable("apps", "statefulsets") {
		t.Error("未列出的资源 ⇒ 应为 false")
	}
	if s.mcpCapabilityCacheable("", "") {
		t.Error("空 group/resource 不应命中")
	}
}

// TestMcpCapabilityAPIVersion 钉住 apiVersion：featureKey 小写归一、
// value 非空原样返回、MISS ⇒ ""。
func TestMcpCapabilityAPIVersion(t *testing.T) {
	s := newPlanSecServices(t)

	// 大小写归一：kind "Eviction" ⇒ featureKey "policy.eviction"；value 原样
	setGateResolve(t, func(_ *Services, _, feature string) *capabilityEntry {
		if feature != "policy.eviction" {
			t.Errorf("featureKey = %q, want policy.eviction（group/kind 应转小写）", feature)
		}
		return &capabilityEntry{Name: feature, Decision: "STATIC_TABLE", Value: "policy/v1"}
	})
	if got := s.mcpCapabilityAPIVersion("cg1", "policy", "Eviction"); got != "policy/v1" {
		t.Errorf("apiVersion = %q, want policy/v1", got)
	}

	// group/kind 空 ⇒ ""（原 null ⇒ ""）
	if got := s.mcpCapabilityAPIVersion("cg1", "", "Eviction"); got != "" {
		t.Errorf("空 group apiVersion = %q, want 空", got)
	}
	if got := s.mcpCapabilityAPIVersion("cg1", "policy", ""); got != "" {
		t.Errorf("空 kind apiVersion = %q, want 空", got)
	}

	// entry 无 value ⇒ ""（原 :130-138 MISS 分支）
	setGateResolve(t, func(*Services, string, string) *capabilityEntry {
		return &capabilityEntry{Name: "f", Decision: "FALLBACK_UNAVAILABLE", Value: nil}
	})
	if got := s.mcpCapabilityAPIVersion("cg1", "policy", "Eviction"); got != "" {
		t.Errorf("value nil apiVersion = %q, want 空", got)
	}
	// entry nil ⇒ ""（防御分支）
	setGateResolve(t, func(*Services, string, string) *capabilityEntry { return nil })
	if got := s.mcpCapabilityAPIVersion("cg1", "policy", "Eviction"); got != "" {
		t.Errorf("entry nil apiVersion = %q, want 空", got)
	}
}
