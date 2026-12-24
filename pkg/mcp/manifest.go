package mcp

import (
	"bytes"
	"encoding/json"
)

// 机器可读工具清单（issue #26）。
//
// # 为什么需要它
//
// 平台侧要接「MCP 网关 / 工具注册中心」路线，必须能在**不建立 MCP 会话**的前提下
// 枚举「有哪些工具、各自入参出参、哪些是写操作、哪些需要审批」。原版对外只有
// thrift 形态的 idl/mcp.thrift，而运行时 tools/list 是**逐用户裁剪**的
// （白名单 → RBAC → capability 门 → 审批门，四道）⇒ 没有一份稳定、机器可读、
// 可按 tag 取的全量清单面。
//
// # 单一真相（判据 1）
//
// 清单**不是手抄的**：它由本文件从 pkg/mcp 的运行时注册表（Tools + PlanOnlyTools）
// 直接构造 ⇒ name / description / inputSchema 与运行时 tools/list **逐字段一致**
// （同一份 mcp.Tool 值、同一个 json 标签）。
//
// ⚠ 运行时 tools/list 的**条数**是逐用户裁剪后的子集；本清单是**全量**注册表
// （含被审批门藏起的写工具），并用 annotations / kubuddy 段把「谁可见、谁要审批」
// 讲清楚 —— 平台侧据此自己裁剪，而不是靠试调用去探。
//
// # 标注的来源（全部可推导，零手抄表）
//
//   - 写 / 读、是否需要审批：mcp.Tool.PlanOnly（= 本仓对「写工具集合」的定义，
//     见 plantools.go；审批门开时正是按它裁剪 ⇒ 运行时与清单同源）。
//   - 可见性条件：mcp.ToolMeta（scopeType / apiGroup / resource / verb / skipRbac）
//     + capability 判定键（CapabilityFeatureKey，与 biz/service 的
//     mcp_capability_gate.go 判据同源）。
//   - 危险等级：mcp.ToolMeta.DangerLevel。

// ManifestSchemaVersion 是本清单**自身**的 schema 版本（不是 MCP 协议版本）。
const ManifestSchemaVersion = "1.0"

// 工具类别取值。
const (
	// ToolKindRead 是只读工具（不改集群状态）。
	ToolKindRead = "read"
	// ToolKindWrite 是写工具（改集群状态）—— 必须经 plan 审批流。
	ToolKindWrite = "write"
)

// 危险等级取值。
const (
	// DangerLevelLow 是低危（注册表未声明时的兜底档，见 manifestDangerLevel）。
	DangerLevelLow = "LOW"
	// DangerLevelMedium 是中危。
	DangerLevelMedium = "MEDIUM"
	// DangerLevelHigh 是高危。
	DangerLevelHigh = "HIGH"
)

// Manifest 是对外发布的机器可读工具清单。
type Manifest struct {
	// SchemaVersion 是清单自身的 schema 版本。
	SchemaVersion string `json:"schemaVersion"`
	// ProtocolVersion 是 MCP 协议版本（与运行时 initialize 响应同源）。
	ProtocolVersion string `json:"protocolVersion"`
	// Server 是服务端标识（与运行时 initialize 响应同源）。
	Server ManifestServer `json:"server"`
	// ToolCount 是清单里的工具总数（= len(Tools)）。
	ToolCount int `json:"toolCount"`
	// Tools 是全量工具清单。
	//
	// 顺序 = Tools 后接 PlanOnlyTools，与 biz/service 的 mcpVisibleTools 拼全量
	// 清单的顺序一致 ⇒ 运行时 tools/list（裁剪后的子集）与本清单是同一序列的
	// 子序列关系，平台侧可按下标对齐。
	Tools []ManifestTool `json:"tools"`
}

// ManifestServer 是服务端标识。
type ManifestServer struct {
	// Name 是 MCP 服务名。
	Name string `json:"name"`
	// Version 是 MCP 服务版本。
	Version string `json:"version"`
}

// ManifestTool 是清单里的一个工具条目。
//
// name / description / inputSchema 三个字段与运行时 mcp.Tool 的 JSON **逐字段一致**
// ⇒ 平台侧可以拿本清单的这段直接当 tools/list 的条目用。
type ManifestTool struct {
	// Name 是工具名。
	Name string `json:"name"`
	// Description 是工具描述。
	Description string `json:"description"`
	// InputSchema 是入参 JSON Schema（与运行时逐字一致）。
	InputSchema json.RawMessage `json:"inputSchema"`
	// Annotations 是 MCP 官方 schema 的 annotations 段。
	Annotations ManifestAnnotations `json:"annotations"`
	// KuBuddy 是 KuBuddy 侧扩展标注（官方 schema 放不下的部分）。
	KuBuddy ManifestKuBuddy `json:"kubuddy"`
}

// ManifestAnnotations 是 MCP 官方 schema 的 annotations 段。
//
// ⚠ 只填**能从注册表推导**的字段：readOnlyHint = 非写工具。
// 其余官方字段（destructiveHint / idempotentHint / openWorldHint）需要逐工具
// 的人工语义标注 ⇒ 本仓不猜（issue #26 判据：只做 issue 明确提出的诉求，
// 且不维护第二份手抄清单）。
type ManifestAnnotations struct {
	// ReadOnlyHint 表示该工具不修改其环境。
	ReadOnlyHint bool `json:"readOnlyHint"`
}

// ManifestKuBuddy 是 KuBuddy 侧扩展标注。
type ManifestKuBuddy struct {
	// Kind 是 read / write。
	Kind string `json:"kind"`
	// RequiresApproval 表示该工具是否必须经 plan 审批流才能执行。
	RequiresApproval bool `json:"requiresApproval"`
	// PlanOnly 表示该工具不直接暴露给 agent（只能经 plan 审批流调用）。
	PlanOnly bool `json:"planOnly"`
	// DangerLevel 是危险等级 LOW / MEDIUM / HIGH。
	DangerLevel string `json:"dangerLevel"`
	// DryRunSupported 表示该工具支持 dryRun 预演。
	DryRunSupported bool `json:"dryRunSupported"`
	// Visibility 是可见性条件（RBAC 裁剪 + capability 门）。
	Visibility ManifestVisibility `json:"visibility"`
}

// ManifestVisibility 是工具的可见性条件。
type ManifestVisibility struct {
	// ScopeType 是授权作用域：kuboard / cluster / namespace。
	ScopeType string `json:"scopeType"`
	// APIGroup 是受控 apiGroup（"" 表示 core）。
	APIGroup string `json:"apiGroup"`
	// Resource 是受控资源名。
	Resource string `json:"resource"`
	// Verb 是受控动词（get / list / create / update / delete）。
	Verb string `json:"verb"`
	// RBACSkip 表示该工具跳过 KuBuddy 自身 RBAC（plan 工具为 true）。
	RBACSkip bool `json:"rbacSkip"`
	// CapabilityFeatureKey 是 capability 门的判定键（与运行时判定同源）。
	//
	// ⚠ 运行时 capability 门在 tools/list 场景下 clusterId 为空 ⇒ 恒放行；
	// 本键给出的是**按集群判定**时用的键，供平台侧理解该工具依赖什么集群能力。
	CapabilityFeatureKey string `json:"capabilityFeatureKey"`
}

// BuildManifest 从运行时注册表构造机器可读清单。
//
// 顺序 = Tools 后接 PlanOnlyTools（与 biz/service 的 mcpVisibleTools 拼全量
// 清单的顺序一致）。
func BuildManifest() Manifest {
	all := make([]*Tool, 0, len(Tools)+len(PlanOnlyTools))
	for i := range Tools {
		all = append(all, &Tools[i])
	}
	for i := range PlanOnlyTools {
		all = append(all, &PlanOnlyTools[i])
	}
	m := Manifest{
		SchemaVersion:   ManifestSchemaVersion,
		ProtocolVersion: ProtocolVersion,
		Server:          ManifestServer{Name: ServerName, Version: ServerVersion},
		Tools:           make([]ManifestTool, 0, len(all)),
	}
	for _, t := range all {
		m.Tools = append(m.Tools, buildManifestTool(t))
	}
	m.ToolCount = len(m.Tools)
	return m
}

// MarshalManifest 产出清单的**规范字节形态**（2 空格缩进 + 末尾换行）。
//
// 入库的 docs/mcp-tools.json 必须是这个形态 ⇒ 门禁直接比字节，漂移即红。
func MarshalManifest() ([]byte, error) {
	m := BuildManifest()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	// SetEscapeHTML(false) ⇒ 描述里的 < > & 不被转成 < 之类，
	// 与运行时 Hertz 编码器的输出形态一致（清单要能被人读、也能被逐字段比对）。
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// planToolWriteMeta 标记「对外暴露但会改状态/执行变更」的 plan 工具（#99）。
//
// 此前清单把 write 直接等同于 PlanOnly ⇒ plan 工具（apply_plan 等）被标成只读、
// 无需审批、LOW 风险，与执行面相反。plan 工具直接暴露给 agent（PlanOnly=false），
// 但 create/append/finalize/apply 会写库或执行集群变更，必须按真实语义标注。
var planToolWriteMeta = map[string]struct {
	requiresApproval bool
	dangerLevel      string
}{
	"create_plan":               {requiresApproval: false, dangerLevel: DangerLevelLow},
	"append_step_to_plan":       {requiresApproval: false, dangerLevel: DangerLevelMedium},
	"finalize_plan":             {requiresApproval: false, dangerLevel: DangerLevelLow},
	"apply_plan":                {requiresApproval: true, dangerLevel: DangerLevelHigh},
	"apply_plan_after_approval": {requiresApproval: true, dangerLevel: DangerLevelHigh},
}

// buildManifestTool 把一个运行时工具条目映射成清单条目。
func buildManifestTool(t *Tool) ManifestTool {
	planMeta, planWrite := planToolWriteMeta[t.Name]
	write := t.PlanOnly || planWrite
	kind := ToolKindRead
	if write {
		kind = ToolKindWrite
	}
	requiresApproval := t.PlanOnly
	dangerLevel := t.Meta.DangerLevel
	if planWrite {
		requiresApproval = planMeta.requiresApproval
		dangerLevel = planMeta.dangerLevel
	}
	return ManifestTool{
		Name:        t.Name,
		Description: t.Description,
		InputSchema: t.InputSchema,
		Annotations: ManifestAnnotations{ReadOnlyHint: !write},
		KuBuddy: ManifestKuBuddy{
			Kind:             kind,
			RequiresApproval: requiresApproval,
			PlanOnly:         t.PlanOnly,
			DangerLevel:      manifestDangerLevel(dangerLevel),
			DryRunSupported:  t.Meta.DryRunSupported,
			Visibility: ManifestVisibility{
				ScopeType:            manifestScopeType(t.Meta.ScopeType),
				APIGroup:             t.Meta.APIGroup,
				Resource:             t.Meta.Resource,
				Verb:                 manifestVerb(t.Meta.Verb),
				RBACSkip:             t.Meta.KubuddySkipRbac,
				CapabilityFeatureKey: CapabilityFeatureKey("", t.Meta.APIGroup, t.Meta.Resource),
			},
		},
	}
}

// manifestScopeType 兜底作用域。
//
// 与运行时 mcpVisibleTools 的兜底一致：scopeType 缺省即 kuboard
// （原版 KuboardToolMeta 的 scopeType() 默认值）。
func manifestScopeType(scope string) string {
	if scope == "" {
		return "kuboard"
	}
	return scope
}

// manifestVerb 兜底动词。
//
// 与 ToolMeta 的注释一致：缺省必须落回 list 而不是空串
// （原注解 verb() 默认 list，tools/list 的 RBAC 裁剪按它判定）。
func manifestVerb(verb string) string {
	if verb == "" {
		return "list"
	}
	return verb
}

// manifestDangerLevel 兜底危险等级。
//
// 注册表里少数工具**没有**声明危险等级（生成器只在 Java 注解带该属性时才产出）⇒
// 清单回退到 LOW。实测未声明者均为只读工具，且写工具一律显式声明
// （见 TestManifestWriteToolsDeclareDangerLevel 断言）⇒ 回退 LOW 不会把写工具
// 误标成低危。
func manifestDangerLevel(level string) string {
	switch level {
	case DangerLevelMedium:
		return DangerLevelMedium
	case DangerLevelHigh:
		return DangerLevelHigh
	case DangerLevelLow:
		return DangerLevelLow
	default:
		return DangerLevelLow
	}
}

// CapabilityFeatureKey 取 capability 门的判定键。
//
// ⚠ **判定规则必须与 biz/service/mcp_capability_gate.go 同源**
// （issue #26 判据 2：可见性条件与 mcp_capability_gate 判据一致）⇒
// 规则只写这一份，biz/service 的 mcpBuildFeatureKey 改为调用本函数。
//
// capability 非空 ⇒ 原样返回；否则 "cacheable.{apiGroup}.{resource}"
// （对应原版 K8sCapabilityService.buildFeatureKey）。
func CapabilityFeatureKey(capability, apiGroup, resource string) string {
	if capability != "" {
		return capability
	}
	return "cacheable." + apiGroup + "." + resource
}
