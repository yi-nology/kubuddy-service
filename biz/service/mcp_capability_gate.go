package service

import (
	"strings"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/mcp"
)

// K8sCapabilityGate 可见性门：按集群能力决定 MCP 工具是否可见/受支持。
//
// 移植原 cn/kuboard/mcp/capability/K8sCapabilityGate.java（台账 ISSUE-049 L4
// 遗留的前半；后半 plan SSE 通知另有归属）。门本身只做「查条目 + 判布尔」，
// 能力解析复用 metrics_prometheus.go 的 resolveCapability（原
// K8sCapabilityService 的完整移植：静态表/分档/preferredVersion/fallback）。
//
// isVisible 判定语义逐分支对齐原版 K8sCapabilityGate.java:25-71：
//
//	① clusterId 或 meta 为 null ⇒ true（:26-31）；
//	② entry == null ⇒ true，日志 MISS-FALLBACK 前的 whitelist（:36-38）；
//	③ decision ∈ {STATIC_TABLE, PREFERRED_VERSION, CACHE_RESOURCES,
//	   FEATURE_GATE_UNKNOWN}（isOkDecision :115-121）且 value 字符串
//	   "true" ⇒ true（:41-47）、"false" ⇒ false（:49-55）；
//	④ 其余（decision 不在集合 / value 非布尔串）⇒ true（白名单兜底，:57-64）。
const (
	// mcpGateHiddenSummary 是门隐藏返回串的 summary 字段，逐字对齐原版
	// KuboardScopedToolCallbackProvider.java:281 的返回 JSON。
	mcpGateHiddenSummary = "tool hidden by capability gate"
)

// mcpCapabilityOkDecisions 对应原 isOkDecision 的四个 decision
// （K8sCapabilityGate.java:115-121）。Go 侧 resolveCapability 目前只产出
// STATIC_TABLE / PREFERRED_VERSION / FALLBACK_UNAVAILABLE（CACHE_RESOURCES 与
// FEATURE_GATE_UNKNOWN 由原版 L4/L2 分支产出、本仓未移植），但集合按原版
// 全量声明：判定集合外一律走白名单兜底，多声明不影响结果。
var mcpCapabilityOkDecisions = map[string]bool{
	"STATIC_TABLE":         true,
	"PREFERRED_VERSION":    true,
	"CACHE_RESOURCES":      true,
	"FEATURE_GATE_UNKNOWN": true,
}

// mcpCapabilityResolveHook 是门的 resolve 接缝（对齐本仓 mcpAuditInsertHook
// 的可观察模式）：默认走真实解析 + 条目缓存；单测注入可覆盖三态判定——
// 因 meta 缺口（见 mcpToolFeatureKey）生产路径的 featureKey 恒为 cacheable.*、
// 命中不了规则表，false 态只能经此接缝在测试里构造。
var mcpCapabilityResolveHook func(s *Services, clusterID, feature string) *capabilityEntry

// mcpCapabilityResolve 取能力条目：先查条目缓存，未命中再解析并回填——
// 对齐原 K8sCapabilityService.resolveCapability 内部的 capabilityCache
// 命中语义（K8sCapabilityService.java:74-79），避免 tools/call 热路径
// 每次都打 DB/集群探测。
func (s *Services) mcpCapabilityResolve(clusterID, feature string) *capabilityEntry {
	if mcpCapabilityResolveHook != nil {
		return mcpCapabilityResolveHook(s, clusterID, feature)
	}
	if e, ok := s.cachedCapability(clusterID, feature); ok {
		return e
	}
	e := s.resolveCapability(clusterID, feature)
	if e != nil {
		s.putCapabilityCache(clusterID, feature, e)
	}
	return e
}

// mcpBuildFeatureKey 对应原 buildFeatureKey（K8sCapabilityGate.java:130-144）：
// capability 非空 ⇒ 原样返回；否则 "cacheable.{apiGroup}.{resource}"
// （null 字段按空串拼接 ⇒ core 组呈现双点 "cacheable..pods"，与原版一致）。
func mcpBuildFeatureKey(capability, apiGroup, resource string) string {
	// ⚠ 判定规则的**单一真相**在 pkg/mcp.CapabilityFeatureKey（issue #26）：
	// 机器可读清单里的 capabilityFeatureKey 必须与运行时判定同源 ⇒
	// 这里不再复写规则，只做转发。
	return mcp.CapabilityFeatureKey(capability, apiGroup, resource)
}

// mcpToolFeatureKey 从工具 meta 取 featureKey（原 buildFeatureKey(meta)，meta
// null ⇒ ""）。
//
// ⚠️ meta 缺口：pkg/mcp/tools.go 是 tools/gen_mcp_tools.py 的生成物（禁改），
// 其 ToolMeta 没有原注解的 capability() 字段（KuboardToolMeta.java:19），
// 因此这里只能恒传空串 ⇒ 全部工具走 "cacheable.{apiGroup}.{resource}" fallback。
// 生成器将来补上 capability 属性后，只需在此把 meta 的值传进 mcpBuildFeatureKey。
func mcpToolFeatureKey(meta *mcp.ToolMeta) string {
	if meta == nil {
		return ""
	}
	return mcpBuildFeatureKey("", meta.APIGroup, meta.Resource)
}

// mcpCapabilityIsVisible 对应原 isVisible（K8sCapabilityGate.java:25-71）。
//
// clusterID 为空即原版的 clusterId == null（Go 无 null 串，调用方以 "" 表达
// 「不带集群上下文」，如 tools/list）。
func (s *Services) mcpCapabilityIsVisible(meta *mcp.ToolMeta, clusterID string) bool {
	if clusterID == "" { // 原 :26-27 clusterId == null ⇒ true
		return true
	}
	if meta == nil { // 原 :28-29 meta == null ⇒ true
		return true
	}
	feature := mcpToolFeatureKey(meta)
	entry := s.mcpCapabilityResolve(clusterID, feature)
	if entry == nil { // 原 :36-38 entry == null ⇒ true（whitelist）
		logx.Debug("capability 门 isVisible=entry-null → true(白名单)",
			"cluster", clusterID, "feature", feature)
		return true
	}
	if mcpCapabilityOkDecisions[entry.Decision] {
		value := capabilityValueString(entry.Value) // 对应 String.valueOf(entry.getValue())
		if value == "true" {                        // 原 :41-47
			logx.Debug("capability 门 isVisible=true",
				"cluster", clusterID, "feature", feature,
				"decision", entry.Decision, "value", value)
			return true
		}
		if value == "false" { // 原 :49-55
			logx.Debug("capability 门 isVisible=false",
				"cluster", clusterID, "feature", feature,
				"decision", entry.Decision, "value", value)
			return false
		}
	}
	// 原 :57-64 MISS/FALLBACK ⇒ 白名单兜底放行（decision 不在集合或
	// value 非布尔串；原版日志为 trace，本仓 logx 无 trace 档 ⇒ Debug 同义）。
	logx.Debug("capability 门 isVisible=MISS/FALLBACK → true(白名单)",
		"cluster", clusterID, "feature", feature, "decision", entry.Decision)
	return true
}

// mcpCapabilityIsSupported 对应原 isSupported（K8sCapabilityGate.java:73-84）：
// isOkDecision(entry.decision) && "true".equals(value)。
//
// ⚠️ 有意加固：原版直接解引用 entry（entry == null 即 NPE）——原
// K8sCapabilityService 各分支虽都构造非 null entry 返回，但门侧无防御，
// 属隐患。本仓取 null ⇒ false：「查不到能力」按不支持处理是 fail-closed
// 语义，避免把未知当可用。
// 原版全仓无调用点（grep isSupported 仅命中门与接口自身）⇒ Go 侧同样
// 只保留门 API、不接线。
func (s *Services) mcpCapabilityIsSupported(meta *mcp.ToolMeta, clusterID string) bool {
	if meta == nil { // 原 :75-76 meta == null ⇒ false
		return false
	}
	entry := s.mcpCapabilityResolve(clusterID, mcpToolFeatureKey(meta))
	if entry == nil { // 加固：原版此处会 NPE
		return false
	}
	return mcpCapabilityOkDecisions[entry.Decision] && capabilityValueString(entry.Value) == "true"
}

// mcpCapabilityCacheable 对应原 cacheable（K8sCapabilityGate.java:86-113）：
// 读 ConfigClusterSync.cacheResources，首个 apiGroup/resource 匹配项的
// syncType ∈ {watch, polling} ⇒ true；无匹配 / 配置读不到 ⇒ false。
//
// 原版唯一调用点是 resources/list 的 McpResourceRegistry:48；本仓没有
// resources/list 端点（grep 证实）⇒ 不接线，作为门 API 保留。读取复用
// diagnostics.go 的 loadDiagSyncCacheResources（同一 ConfigClusterSync
// 视图），错误路径该读取器已返回 nil ⇒ 对应原版 catch ⇒ false。
func (s *Services) mcpCapabilityCacheable(apiGroup, resource string) bool {
	// 原版 apiGroup/resource 为 null ⇒ false；Go 字符串无 null，空串在
	// 配置里匹配不到真实条目 ⇒ 直接走匹配循环，结果与原版等价。
	for _, item := range s.loadDiagSyncCacheResources() {
		if item.APIGroup == apiGroup && item.Resource == resource {
			return item.SyncType == "watch" || item.SyncType == "polling"
		}
	}
	return false
}

// mcpCapabilityAPIVersion 对应原 apiVersion（K8sCapabilityGate.java:116-141）：
// featureKey = strings.ToLower(group) + "." + strings.ToLower(kind)，
// entry.value 非空 ⇒ 原样返回，否则 ""。
//
// 原版三个调用点（WorkloadExtTools:572 list_endpoints、NodeTools:244 evict、
// MetricsTools:176 metrics）在 Go 侧均已有各自的 apiVersion 判定实现 ⇒
// 不接线（对照结论见交付报告）。
func (s *Services) mcpCapabilityAPIVersion(clusterID, group, kind string) string {
	if group == "" || kind == "" { // 原 group/kind null ⇒ ""（Go 以空串表 null）
		return ""
	}
	feature := strings.ToLower(group) + "." + strings.ToLower(kind)
	entry := s.mcpCapabilityResolve(clusterID, feature)
	if entry != nil && entry.Value != nil {
		value := capabilityValueString(entry.Value)
		logx.Debug("capability 门 apiVersion 解析",
			"cluster", clusterID, "group", group, "kind", kind, "value", value)
		return value
	}
	logx.Debug("capability 门 apiVersion MISS → 空",
		"cluster", clusterID, "group", group, "kind", kind)
	return ""
}
