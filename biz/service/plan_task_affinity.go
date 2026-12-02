package service

// plan 的 taskId（任务 / 会话标识）归一化与亲和性校验。
//
// 上游真相源（只读）：
//   - PlanToolset.normalizeTaskId（cn/kuboard/mcp/tool/PlanToolset.java:1208-1219）
//     + TASK_ID_PATTERN（:68）、MAX_TASK_TITLE_LENGTH（:69）
//   - PlanToolset.normalizeTaskTitle（:1221-1231）
//   - McpChangePlanService.checkTaskAffinity（cn/kuboard/mcp/plan/McpChangePlanService.java:918-930）
//   - McpChangePlanService.planTaskAffinityEnabled（:932-942）
//   - McpChangePlanForbiddenException（cn/kuboard/mcp/plan/McpChangePlanForbiddenException.java:13-21）
//
// 语义要点：
//   · taskId 是「这次变更属于哪个对话 / 任务」的标识，create_plan 时写入
//     kb_mcp_change_plan.client_task_id；
//   · apply 时必须带**同一个** taskId，否则拒绝（reason=task-mismatch），
//     防止跨会话误执行（上游 create_plan 的参数描述里明确写了这条语义）。
//   · 亲和性开关 ConfigMcp.planTaskAffinityEnabled 默认 true。

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// planTaskIDPattern 是上游 taskId 的合法字符集
// （上游 PlanToolset.java:68 的 Pattern.compile("[A-Za-z0-9._-]{1,64}")）。
//
// ⚠️ 上游用的是 matches()（**整串**匹配），不是 find() ⇒ Go 侧必须用 ^...$ 锚定，
// 否则 "abc!" 这类含非法字符但含合法子串的值会被误判为合法。
var planTaskIDPattern = regexp.MustCompile("^[A-Za-z0-9._-]{1,64}$")

// planMaxTaskTitleLength 是 taskTitle 的长度上限
// （上游 PlanToolset.MAX_TASK_TITLE_LENGTH，:69）。
const planMaxTaskTitleLength = 256

// planNormalizeTaskID 归一化 taskId（对齐上游 PlanToolset.normalizeTaskId，:1208-1219）：
//
//	· 首尾空白去掉；
//	· 去空白后为空 ⇒ 返回 ""（上游返回 null ⇒ plan 不绑定任务）；
//	· 不匹配 [A-Za-z0-9._-]{1,64} ⇒ 报错，文案逐字对齐上游：
//	  invalid taskId '<原值>': must match [A-Za-z0-9._-]{1,64} (e.g. a UUID generated per conversation)
func planNormalizeTaskID(taskID string) (string, error) {
	value := strings.TrimSpace(taskID)
	if value == "" {
		return "", nil
	}
	if !planTaskIDPattern.MatchString(value) {
		return "", fmt.Errorf(
			"invalid taskId '%s': must match [A-Za-z0-9._-]{1,64} (e.g. a UUID generated per conversation)",
			taskID)
	}
	return value, nil
}

// planNormalizeTaskTitle 归一化 taskTitle（对齐上游 PlanToolset.normalizeTaskTitle，:1221-1231）：
//
//	· 首尾空白去掉；空 ⇒ 返回 ""（上游 null ⇒ 不写 task_title）；
//	· 长度 > 256 ⇒ 报错，文案逐字对齐上游：
//	  invalid taskTitle: length <n> exceeds 256 characters
//
// ⚠️ 长度按**字符数**计，不是 UTF-8 字节数：上游用 Java 的 String.length()
// （计的是 UTF-16 码元；中日韩等 BMP 字符 1 字符 = 1 码元）。
// 用 len()（字节数）会把「100 个汉字」误判成 300 字符 ⇒ 必须按 rune 计。
func planNormalizeTaskTitle(taskTitle string) (string, error) {
	value := strings.TrimSpace(taskTitle)
	if value == "" {
		return "", nil
	}
	length := utf8.RuneCountInString(value)
	if length > planMaxTaskTitleLength {
		return "", fmt.Errorf("invalid taskTitle: length %d exceeds %d characters",
			length, planMaxTaskTitleLength)
	}
	return value, nil
}

// planTaskAffinityEnabled 判定是否启用 taskId 亲和性校验。
//
// 对齐上游 McpChangePlanService.planTaskAffinityEnabled（:932-942）：
// 配置对象缺失 / 读取异常 ⇒ 一律按 **true**（上游默认 true，异常分支也回退 true）。
func planTaskAffinityEnabled() bool {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return true
	}
	return cfg.PlanTaskAffinityEnabled
}

// planCheckTaskAffinity 校验调用方传入的 taskId 与 plan 的 client_task_id 是否一致。
//
// 对齐上游 McpChangePlanService.checkTaskAffinity（:918-930）：
//
//	· plan 没声明 clientTaskId ⇒ 不校验（上游判据 clientTaskId != null && !isEmpty()）；
//	· 亲和性开关关闭 ⇒ 不校验；
//	· taskId 为空或不等于 plan.clientTaskId ⇒ 拒绝。
//
// 拒绝文案逐字对齐上游 McpChangePlanForbiddenException（:13-21，reason=task-mismatch）：
//
//	taskId does not match plan <planId>: apply requires the same taskId that created the plan
//
// ⚠️ 上游 owner 与 current 两个 id 都填 plan.getUserId()（:925 传的是 plan.getUserId()），
// 所以该分支的文案**不含** owner/current 信息，只有 planId。
func planCheckTaskAffinity(plan *db.TableMCPChangePlan, taskID, operation string) error {
	if plan == nil || plan.ClientTaskID == nil || *plan.ClientTaskID == "" {
		return nil
	}
	if !planTaskAffinityEnabled() {
		return nil
	}
	if taskID == "" || taskID != *plan.ClientTaskID {
		return fmt.Errorf(
			"taskId does not match plan %s: apply requires the same taskId that created the plan",
			plan.ID)
	}
	return nil
}
