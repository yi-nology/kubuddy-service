package mcp

// PlanToolNames 是原版 PlanToolRegistry 的工具集合
// （cn/kuboard/mcp/tool/PlanToolRegistry.java:6，逐字照搬）。
//
// 用途：requireApprovalForAgentWrites=false（审批门关闭）时，
// 原版把**写工具**放进 tools/list、把 **plan 工具**藏起来
// （KuboardScopedToolCallbackProvider:204-213）：
//
//	approvalGateOn  && isWriteTool(tool) ⇒ 隐藏
//	!approvalGateOn && isPlanTool(tool)  ⇒ 隐藏
//
// ⚠️ 本文件**不是**生成物（pkg/mcp/tools.go 才是，勿手改）。
// 写工具集合复用 tools.go 里每个工具的 PlanOnly 标记（集合与原版
// WriteToolRegistry 的 10 个工具完全一致）。
//
// v4.3.7.1 起上游 PlanToolRegistry 扩到 **10 个**（PlanToolRegistry.java:6-17）：
// 新增 await_plan_result / await_plan_results / list_plan_events /
// await_plan_events / apply_plan_after_approval。
var PlanToolNames = map[string]bool{
	"create_plan":               true,
	"append_step_to_plan":       true,
	"finalize_plan":             true,
	"get_plan_approve_status":   true,
	"apply_plan":                true,
	"await_plan_result":         true,
	"await_plan_results":        true,
	"list_plan_events":          true,
	"await_plan_events":         true,
	"apply_plan_after_approval": true,
}

// IsPlanTool 判定工具名是否属于原版 PlanToolRegistry。
func IsPlanTool(name string) bool {
	return PlanToolNames[name]
}
