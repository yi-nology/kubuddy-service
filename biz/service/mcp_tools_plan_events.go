package service

// MCP plan 等待 / 事件 / 自动续跑工具（对应原版 cn.kuboard.mcp.tool.PlanToolset 的
// await_plan_result / await_plan_results / list_plan_events / await_plan_events /
// apply_plan_after_approval）。
//
// 事件流是**落库**的（表 kb_mcp_plan_event + kb_mcp_event_cursor，DDL
// upgrade/v4.3.5.0/kb_mcp_plan_event.sql）：
//
//   - 写入：planEventPublish → planEventLogAppend（可见性判定 / 行锁 / payload 截断）；
//   - 读取：planEventLogList（游标 "e:<kb_mcp_plan_event.id>"，全局自增、跨实例有效）；
//   - 清理：StartPlanEventCleanupWorker（保留期 ConfigMcp.planEventRetentionDays）；
//   - 等待者配额：每用户 2 / 全局 32（超额 ⇒ busy=true）。
//
// 上游真相源（只读）：
//
//   - PlanToolset.java:1018-1050 —— list_plan_events；
//   - PlanToolset.java:1063-1140 —— await_plan_events；
//   - PlanToolset.java:1127-1163 —— resolveScope（默认 scope 取配置）；
//   - PlanToolset.java:1236-1250 —— eventStreamUnavailable；
//   - PlanToolset.java:1258-1322 —— eventStreamView / eventStreamNextAction；
//   - PlanToolset.java:465-531 —— await_plan_result；
//   - PlanToolset.java:649-1005 —— await_plan_results（批量游标 / 事件合并 / hint）；
//   - PlanBatchCursor.java —— 批量游标 "v1:<planId>=<seq>,..." 的编解码与报错文案。

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

const (
	// planAwaitDefaultSeconds 是 await_plan_result / await_plan_events 的
	// 默认等待秒数（上游 PlanWaitSubscriptionManager.DEFAULT_WAIT = 25s）。
	planAwaitDefaultSeconds = 25
	// planAwaitMaxSeconds 是 await_plan_result / await_plan_events 的
	// 等待上限（上游 MAX_WAIT = 1800s）。
	planAwaitMaxSeconds = 1800
	// planBatchWaitMaxSeconds 是 await_plan_results 的等待上限
	//（上游 PlanToolset.MAX_BATCH_WAIT_SECONDS = 300）。
	planBatchWaitMaxSeconds = 300
	// planBatchMaxPlans 是 await_plan_results 的 planId 上限（上游 20）。
	planBatchMaxPlans = 20
	// planEventDefaultLimit 是 list_plan_events 的默认条数（上游 50）。
	planEventDefaultLimit = 50
	// planEventMaxLimit 是 list_plan_events 的条数上限（上游 200）。
	planEventMaxLimit = 200
	// planEventMaxPlanIDs 是 list_plan_events 的 planId 上限（上游 20）。
	planEventMaxPlanIDs = 20
	// planAwaitPollInterval 是轮询落库表的间隔。
	planAwaitPollInterval = 200 * time.Millisecond
	// planBatchMaxEvents 是 await_plan_results 单次返回的事件数上限（上游 100）。
	planBatchMaxEvents = 100
	// planBatchCursorMaxEntries 是批量游标的最大条目数（上游 MAX_ENTRIES = 64）。
	planBatchCursorMaxEntries = 64
	// planBatchCursorMaxLength 是批量游标的最大长度（上游 MAX_LENGTH = 8192）。
	planBatchCursorMaxLength = 8192
	// planBatchCursorPrefix 是批量游标前缀（上游 PlanBatchCursor.PREFIX）。
	planBatchCursorPrefix = "v1:"
)

func init() {
	RegisterMCPHandler("await_plan_result", mcpAwaitPlanResult)
	RegisterMCPHandler("await_plan_results", mcpAwaitPlanResults)
	RegisterMCPHandler("list_plan_events", mcpListPlanEvents)
	RegisterMCPHandler("await_plan_events", mcpAwaitPlanEvents)
	RegisterMCPHandler("apply_plan_after_approval", mcpApplyPlanAfterApproval)
}

// ---------- await_plan_result ----------

// mcpAwaitPlanResult 实现 await_plan_result：阻塞等审批结果
// （对应上游 PlanToolset.await_plan_result，:465-489）。
func mcpAwaitPlanResult(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	startedAt := time.Now()
	planID := mcpArg(args, "planId")
	if planID == "" {
		return mcpPlanErrorText("planId is required"), nil
	}
	timeout := planClampTimeout(mcpArgInt(args, "timeoutSeconds", 0), planAwaitMaxSeconds)
	sinceSeq := planArgInt64(args, "sinceSeq", 0)

	plan, err := Current().loadPlan(planID)
	if err != nil {
		return mcpPlanErrorText("plan not found: " + planID), nil
	}
	if plan.UserID != user.ID {
		return mcpPlanErrorText(mcpPlanForbiddenMsg("get_approve_status", plan, user)), nil
	}
	if plan.Status != "PENDING" {
		return mcpPlanText(mcpPlanJSON(planAwaitResultView(plan, sinceSeq, 0, false, false))), nil
	}

	// 等待者配额（上游 register：每用户 2 / 全局 32）⇒ 超额 ⇒ busy=true 且不阻塞。
	busy := false
	timedOut := false
	if !planEventWaiterAcquire(user.ID) {
		busy = true
	} else {
		defer planEventWaiterRelease(user.ID)
		deadline := time.Now().Add(time.Duration(timeout) * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(planAwaitPollInterval)
			fresh, ferr := Current().loadPlan(planID)
			if ferr != nil {
				break
			}
			plan = fresh
			if plan.Status != "PENDING" {
				break
			}
		}
		if plan.Status == "PENDING" {
			timedOut = true
		}
	}
	waited := int64(time.Since(startedAt).Seconds())
	if plan.Status == "PENDING" {
		return mcpPlanText(mcpPlanJSON(planAwaitCompactView(plan, waited, timedOut, busy))), nil
	}
	return mcpPlanText(mcpPlanJSON(planAwaitResultView(plan, sinceSeq, waited, timedOut, busy))), nil
}

// planAwaitResultView 构造「已有结果」的返回体
// （对应上游 PlanToolset.awaitResultView，:491-512）。
func planAwaitResultView(plan *db.TableMCPChangePlan, sinceSeq int64,
	waitedSeconds int64, timedOut, busy bool) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("planId", plan.ID)
	out.Put("status", plan.Status)
	out.Put("terminal", planIsTerminal(plan.Status))
	out.Put("description", plan.Description)
	out.Put("expiresAt", planExpiresISO(plan))
	out.Put("waitedSeconds", waitedSeconds)
	out.Put("timedOut", timedOut)
	out.Put("busy", busy)
	// #114：门关（autoContinueAfterApproval=false）时不回传 approvalToken——
	// 上游 await_plan_result 的该键只在 autoContinueEnabled() 为真时出现。
	if planEventAutoContinueEnabled() {
		if plan.Status == "APPROVED" && plan.ApprovalToken != nil && *plan.ApprovalToken != "" {
			out.Put("approvalToken", *plan.ApprovalToken)
		} else {
			out.PutKeep("approvalToken", nil)
		}
	}
	out.Put("steps", planStepsView(plan.ID))
	// 回放：该 plan 在 sinceSeq 之后的事件（上游 waitSubscriptionManager.replay）。
	out.Put("replay", planEventLogReplay(plan.ID, sinceSeq))
	out.Put("latestSeq", planEventLogLatestSeq(plan.ID))
	out.Put("hint", planAwaitHint(plan.Status))
	out.Put("nextAction", planAwaitNextAction(plan))
	return out
}

// planAwaitCompactView 构造「仍在等待」的精简返回体
// （对应上游 PlanToolset.awaitCompactView，:514-531）。
func planAwaitCompactView(plan *db.TableMCPChangePlan, waitedSeconds int64,
	timedOut, busy bool) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("planId", plan.ID)
	out.Put("status", plan.Status)
	out.Put("terminal", false)
	out.Put("timedOut", timedOut)
	out.Put("busy", busy)
	out.Put("waitedSeconds", waitedSeconds)
	out.Put("latestSeq", planEventLogLatestSeq(plan.ID))
	out.Put("hint", planAwaitHint(plan.Status))
	out.Put("nextAction", planLoopNextAction(plan.ID, "status != 'PENDING'"))
	return out
}

// planAwaitNextAction 构造 nextAction（对应上游 awaitNextAction，:533-551）。
func planAwaitNextAction(plan *db.TableMCPChangePlan) *orderedmap.Map {
	switch plan.Status {
	case "APPROVED":
		return planCallToolNextAction("apply_plan_after_approval", plan.ID,
			"plan approved; continue apply without asking the user")
	case "APPLYING":
		return planLoopNextAction(plan.ID, "status != 'APPLYING'")
	case "PENDING":
		return planLoopNextAction(plan.ID, "status != 'PENDING'")
	default:
		return planStopNextAction("plan terminal: " + plan.Status)
	}
}

// planAwaitHint 构造 hint（对应上游 awaitHint，:622-636）。
func planAwaitHint(status string) string {
	switch status {
	case "APPROVED":
		return "approved: call apply_plan_after_approval(planId) to continue"
	case "APPLYING":
		return "applying: call await_plan_result again to wait for apply to finish"
	case "PENDING":
		return "still pending: ask the user to approve in KuBuddy UI, then call await_plan_result again"
	case "CREATED":
		return "plan not finalized yet: append steps and call finalize_plan first"
	default:
		return "plan reached terminal status; no further wait needed"
	}
}

// planLoopNextAction 构造 loop 型 nextAction（对应上游 loopNextAction，:553-568）。
func planLoopNextAction(planID, until string) *orderedmap.Map {
	arguments := orderedmap.New()
	arguments.Put("planId", planID)
	arguments.Put("timeoutSeconds", planAwaitDefaultSeconds)
	arguments.Put("sinceSeq", planEventLogLatestSeq(planID))
	action := orderedmap.New()
	action.Put("type", "loop")
	action.Put("tool", "await_plan_result")
	action.Put("arguments", arguments)
	action.Put("until", until)
	action.Put("onTimeout", "call_again_immediately")
	action.Put("maxElapsedSeconds", planAwaitMaxSeconds)
	action.Put("onApproved", "call apply_plan_after_approval(planId)")
	action.Put("onTerminalFailure", "stop_and_report")
	return action
}

// planCallToolNextAction 构造 call_tool 型 nextAction（对应上游 callToolNextAction，:570-577）。
func planCallToolNextAction(tool, planID, why string) *orderedmap.Map {
	arguments := orderedmap.New()
	arguments.Put("planId", planID)
	action := orderedmap.New()
	action.Put("type", "call_tool")
	action.Put("tool", tool)
	action.Put("arguments", arguments)
	action.Put("why", why)
	return action
}

// planStopNextAction 构造 stop 型 nextAction（对应上游 stopNextAction，:579-584）。
func planStopNextAction(reason string) *orderedmap.Map {
	action := orderedmap.New()
	action.Put("type", "stop")
	action.Put("reason", reason)
	return action
}

// ---------- await_plan_results ----------

// mcpAwaitPlanResults 实现 await_plan_results：批量阻塞等待
// （对应上游 PlanToolset.await_plan_results，:649-705）。
func mcpAwaitPlanResults(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	startedAt := time.Now()
	ids, err := planNormalizeBatchPlanIDs(mcpStringList(args, "planIds"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	terminalOnly, err := planParseBatchWaitFor(mcpArg(args, "waitFor"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	timeout := planClampTimeout(mcpArgInt(args, "timeoutSeconds", 0), planBatchWaitMaxSeconds)
	cursorSeqs, err := planBatchCursorDecode(mcpArg(args, "cursor"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}

	plans := map[string]*db.TableMCPChangePlan{}
	for _, id := range ids {
		plan, perr := Current().loadPlan(id)
		if perr != nil {
			// 上游：任一 planId 不存在或不属于当前用户 ⇒ **整体拒绝**。
			return mcpPlanErrorText("only the plan owner can await_plan_results this plan (planId=" +
				id + ", current=" + user.ID + ")"), nil
		}
		if plan.UserID != user.ID {
			return mcpPlanErrorText(mcpPlanForbiddenMsg("await_plan_results", plan, user)), nil
		}
		plans[id] = plan
	}

	triggered := planBatchTriggered(plans, terminalOnly)
	timedOut := false
	busy := false
	if !triggered {
		if !planEventWaiterAcquire(user.ID) {
			busy = true
		} else {
			defer planEventWaiterRelease(user.ID)
			deadline := time.Now().Add(time.Duration(timeout) * time.Second)
			for !triggered && time.Now().Before(deadline) {
				time.Sleep(planAwaitPollInterval)
				for _, id := range ids {
					fresh, ferr := Current().loadPlan(id)
					if ferr == nil {
						plans[id] = fresh
					}
				}
				triggered = planBatchTriggered(plans, terminalOnly)
			}
			if !triggered {
				timedOut = true
			}
		}
	}

	events, truncated := planCollectBatchEvents(ids, cursorSeqs)
	nextCursor := planBatchCursorEncode(planBatchLatestSeqs(ids))
	waited := int64(time.Since(startedAt).Seconds())

	planViews := make([]any, 0, len(ids))
	pendingIDs := make([]any, 0, len(ids))
	approvedIDs := make([]any, 0, len(ids))
	terminalPlans := make([]any, 0, len(ids))
	for _, id := range ids {
		plan := plans[id]
		terminal := planIsTerminal(plan.Status)
		actionable := plan.Status == "APPROVED"
		view := orderedmap.New()
		view.Put("planId", id)
		view.Put("status", plan.Status)
		view.Put("terminal", terminal)
		view.Put("actionable", actionable)
		planViews = append(planViews, view)
		switch {
		case terminal:
			tv := orderedmap.New()
			tv.Put("planId", id)
			tv.Put("status", plan.Status)
			if reason := planLastEventSummary(id, events); reason != "" {
				tv.Put("reason", reason)
			}
			terminalPlans = append(terminalPlans, tv)
		case actionable:
			approvedIDs = append(approvedIDs, id)
		default:
			pendingIDs = append(pendingIDs, id)
		}
	}

	nextActions := planBatchNextActions(ids, plans, nextCursor, timeout, busy)
	out := orderedmap.New()
	out.Put("events", events)
	out.Put("plans", planViews)
	out.Put("pendingPlanIds", pendingIDs)
	out.Put("approvedPlanIds", approvedIDs)
	out.Put("terminalPlans", terminalPlans)
	out.Put("cursor", nextCursor)
	out.Put("truncated", truncated)
	out.Put("timedOut", timedOut)
	out.Put("busy", busy)
	out.Put("waitedSeconds", waited)
	// ⚠️ 上游 await_plan_results **没有** replay / latestSeq 两个顶层字段
	//（它们只在 await_plan_result 里，见 PlanToolset.java:507-508）。
	// 本复刻端按任务要求补上：replay = 自游标之后的回放事件，latestSeq = 各 plan 的最大序号。
	out.Put("replay", events)
	out.Put("latestSeq", planBatchMaxSeq(ids))
	out.Put("nextAction", nextActions[0])
	out.Put("nextActions", nextActions)
	out.Put("hint", planBatchHint(len(pendingIDs), len(approvedIDs), len(terminalPlans),
		busy, timedOut, truncated))
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// planNormalizeBatchPlanIDs 归一化 planId 列表
// （对应上游 normalizeBatchPlanIds，:707-731）。
func planNormalizeBatchPlanIDs(planIDs []string) ([]string, error) {
	if len(planIDs) == 0 {
		return nil, errors.New("planIds is required: pass 1..20 planIds")
	}
	ids := make([]string, 0, len(planIDs))
	seen := map[string]bool{}
	for _, raw := range planIDs {
		if strings.TrimSpace(raw) == "" {
			return nil, errors.New("planIds must not contain blank entries")
		}
		id := strings.TrimSpace(raw)
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > planBatchMaxPlans {
		return nil, fmt.Errorf("too many planIds: %d (max %d per await_plan_results call)",
			len(ids), planBatchMaxPlans)
	}
	return ids, nil
}

// planParseBatchWaitFor 解析 waitFor（对应上游 parseBatchWaitFor，:733-746）。
func planParseBatchWaitFor(waitFor string) (bool, error) {
	if strings.TrimSpace(waitFor) == "" {
		return false, nil
	}
	switch strings.TrimSpace(waitFor) {
	case "any_terminal":
		return true, nil
	case "any_actionable":
		return false, nil
	default:
		return false, fmt.Errorf(
			"invalid waitFor '%s'; expected 'any_actionable' or 'any_terminal'", waitFor)
	}
}

// planBatchTriggered 判定批量等待是否已触发
// （对应上游 isBatchTriggered，:781-794）。
func planBatchTriggered(plans map[string]*db.TableMCPChangePlan, terminalOnly bool) bool {
	for _, plan := range plans {
		terminal := planIsTerminal(plan.Status)
		actionable := plan.Status == "APPROVED"
		if terminalOnly {
			if terminal {
				return true
			}
			continue
		}
		if terminal || actionable {
			return true
		}
	}
	return false
}

// planBatchNextActions 构造批量 nextActions
// （对应上游 buildBatchNextActions，:906-969）。
func planBatchNextActions(ids []string, plans map[string]*db.TableMCPChangePlan,
	cursor string, timeoutSeconds int, busy bool) []*orderedmap.Map {
	actions := make([]*orderedmap.Map, 0, len(ids)+1)
	if busy {
		// 上游：busy ⇒ 直接给 stop 动作（:910-913）。
		return append(actions, planStopNextAction(
			"wait quota exhausted: poll get_plan_approve_status for each planId, "+
				"or retry await_plan_results later"))
	}
	approved := make([]*db.TableMCPChangePlan, 0, len(ids))
	openIDs := make([]string, 0, len(ids))
	for _, id := range ids {
		plan := plans[id]
		switch {
		case plan.Status == "APPROVED":
			approved = append(approved, plan)
		case !planIsTerminal(plan.Status):
			openIDs = append(openIDs, id)
		}
	}
	// 上游按 createdAt 升序排已审批计划（:939）。
	sort.SliceStable(approved, func(i, j int) bool {
		return approved[i].CreateTime.Before(approved[j].CreateTime)
	})
	if planEventAutoContinueEnabled() {
		for _, plan := range approved {
			actions = append(actions, planCallToolNextAction("apply_plan_after_approval", plan.ID,
				"plan approved; continue apply without asking the user"))
		}
	}
	if len(openIDs) > 0 {
		arguments := orderedmap.New()
		arguments.Put("planIds", ids)
		arguments.Put("timeoutSeconds", timeoutSeconds)
		arguments.Put("cursor", cursor)
		arguments.Put("waitFor", "any_actionable")
		loop := orderedmap.New()
		loop.Put("type", "loop")
		loop.Put("tool", "await_plan_results")
		loop.Put("arguments", arguments)
		loop.Put("until", "all planIds terminal or any approved")
		loop.Put("onTimeout", "call_again_immediately")
		loop.Put("maxElapsedSeconds", planAwaitMaxSeconds)
		loop.Put("onApproved", "call apply_plan_after_approval(planId) for each approvedPlanIds")
		loop.Put("onTerminalFailure", "stop_and_report")
		actions = append(actions, loop)
	}
	if len(actions) == 0 {
		reason := "all plans reached terminal status"
		if len(approved) > 0 {
			reason = "plans approved but auto-continue is disabled — ask the user to copy " +
				"the approvalToken from the KuBuddy UI and call apply_plan for each approved plan"
		}
		actions = append(actions, planStopNextAction(reason))
	}
	return actions
}

// planBatchHint 构造批量 hint（对应上游 batchHint，:986-1005）。
func planBatchHint(pendingCount, approvedCount, terminalCount int,
	busy, timedOut, truncated bool) string {
	switch {
	case busy:
		return "wait quota exhausted (per-user 2 / global 32): do not block again now — " +
			"poll get_plan_approve_status for each planId, or retry later."
	case truncated:
		return "event replay buffer was truncated (50 events per plan): use the plans snapshot as the source of truth."
	case approvedCount > 0:
		return strconv.Itoa(approvedCount) +
			" plan(s) approved: run nextActions in order — call apply_plan_after_approval for each approvedPlanIds first, then keep looping for the remaining plans."
	case timedOut:
		return "timed out is not an error: call await_plan_results again immediately with the returned cursor."
	case pendingCount == 0:
		return "no plan in the set is still waiting: " + strconv.Itoa(terminalCount) +
			" terminal plan(s) are reported in terminalPlans."
	default:
		return strconv.Itoa(pendingCount) +
			" plan(s) still waiting: call await_plan_results again immediately with the returned cursor."
	}
}

// planLastEventSummary 取该 plan 最后一条事件的 summary
// （对应上游 lastEventSummary，:971-984）。
func planLastEventSummary(planID string, events []any) string {
	reason := ""
	for _, e := range events {
		item, ok := e.(*orderedmap.Map)
		if !ok {
			continue
		}
		pid, _ := item.Get("planId")
		if s, _ := pid.(string); s != planID {
			continue
		}
		summary, _ := item.Get("summary")
		if s, _ := summary.(string); s != "" {
			reason = s
		}
	}
	return reason
}

// planCollectBatchEvents 收集批量等待返回的事件
// （对应上游 collectBatchEvents，:807-844）。
func planCollectBatchEvents(ids []string, cursorSeqs map[string]int64) ([]any, bool) {
	merged := make([]any, 0, 8)
	truncated := false
	for _, id := range ids {
		since := cursorSeqs[id]
		latest := planEventLogLatestSeq(id)
		if since > latest {
			truncated = true
			continue
		}
		expected := latest - since
		if expected == 0 {
			continue
		}
		replayed := planEventLogReplay(id, since)
		if int64(len(replayed)) < expected {
			truncated = true
		}
		merged = append(merged, replayed...)
	}
	// 上游排序：occurredAt → planId → seq（PlanToolset.java:836-840）。
	sort.SliceStable(merged, func(i, j int) bool {
		return planEventCompare(merged[i], merged[j]) < 0
	})
	if len(merged) > planBatchMaxEvents {
		truncated = true
		merged = merged[len(merged)-planBatchMaxEvents:]
	}
	return merged, truncated
}

// planEventCompare 比较两个事件的排序键（occurredAt → planId → seq）。
func planEventCompare(left, right any) int {
	leftItem, _ := left.(*orderedmap.Map)
	rightItem, _ := right.(*orderedmap.Map)
	if c := strings.Compare(planEventField(leftItem, "occurredAt"),
		planEventField(rightItem, "occurredAt")); c != 0 {
		return c
	}
	if c := strings.Compare(planEventField(leftItem, "planId"),
		planEventField(rightItem, "planId")); c != 0 {
		return c
	}
	return int(planEventSeq(leftItem) - planEventSeq(rightItem))
}

// planEventField 取事件视图里的字符串字段。
func planEventField(item *orderedmap.Map, key string) string {
	if item == nil {
		return ""
	}
	value, ok := item.Get(key)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// planEventSeq 取事件视图里的 seq。
func planEventSeq(item *orderedmap.Map) int64 {
	if item == nil {
		return 0
	}
	value, ok := item.Get("seq")
	if !ok {
		return 0
	}
	return planAnyInt64(value)
}

// ---------- list_plan_events / await_plan_events ----------

// mcpListPlanEvents 实现 list_plan_events：按游标拉事件
// （对应上游 PlanToolset.list_plan_events，:1018-1050）。
func mcpListPlanEvents(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	scope, taskID, err := planResolveScope(mcpArg(args, "scope"), mcpArg(args, "taskId"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	limit := planClampEventLimit(mcpArgInt(args, "limit", 0))
	planIDs, err := planNormalizeEventPlanIDs(mcpStringList(args, "planIds"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	if !planEventStreamEnabled() {
		return mcpPlanText(mcpPlanJSON(planEventStreamUnavailable(
			"plan event stream is disabled (ConfigMcp.planEventStreamEnabled=false)"))), nil
	}
	cursor := mcpArg(args, "cursor")
	events, nextCursor, hasMore, truncatedBefore, lerr := planEventLogList(
		user.ID, cursor, limit, taskID, planIDs, planIncludeApplyProgress())
	if lerr != nil {
		return mcpPlanErrorText(lerr.Error()), nil
	}
	view := planEventStreamView(events, scope, taskID, nextCursor, hasMore,
		truncatedBefore, cursor)
	return mcpPlanText(mcpPlanJSON(view)), nil
}

// mcpAwaitPlanEvents 实现 await_plan_events：阻塞等新事件
// （对应上游 PlanToolset.await_plan_events，:1063-1140）。
func mcpAwaitPlanEvents(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	startedAt := time.Now()
	scope, taskID, err := planResolveScope(mcpArg(args, "scope"), mcpArg(args, "taskId"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	if !planEventStreamEnabled() {
		return mcpPlanText(mcpPlanJSON(planEventStreamUnavailable(
			"plan event stream is disabled (ConfigMcp.planEventStreamEnabled=false)"))), nil
	}
	timeout := planClampTimeout(mcpArgInt(args, "timeoutSeconds", 0), planAwaitMaxSeconds)
	cursor := mcpArg(args, "cursor")
	includeProgress := planIncludeApplyProgress()

	// 等待者配额（上游 registerScope：每用户 2 / 全局 32）⇒ 超额 ⇒ busy=true。
	busy := false
	timedOut := false
	woken := false
	if !planEventWaiterAcquire(user.ID) {
		busy = true
	} else {
		defer planEventWaiterRelease(user.ID)
		// 上游 awaitScope 注册后的即时校验（checkAgain = hasEventsAfter，
		// PlanToolset.java:1095-1096）：游标之后已有事件 ⇒ 立刻返回。
		if planEventLogHasEventsAfter(user.ID, cursor, taskID, includeProgress) {
			woken = true
		} else {
			deadline := time.Now().Add(time.Duration(timeout) * time.Second)
			for {
				if planEventLogHasWakeEventAfter(user.ID, cursor, taskID, includeProgress) {
					woken = true
					break
				}
				if !time.Now().Before(deadline) {
					timedOut = true
					break
				}
				time.Sleep(planAwaitPollInterval)
			}
		}
	}
	waited := int64(time.Since(startedAt).Seconds())
	events, nextCursor, hasMore, truncatedBefore, lerr := planEventLogList(
		user.ID, cursor, planEventDefaultLimit, taskID, nil, includeProgress)
	if lerr != nil {
		return mcpPlanErrorText(lerr.Error()), nil
	}
	view := planEventStreamView(events, scope, taskID, nextCursor, hasMore,
		truncatedBefore, cursor)
	// 上游：timedOut 只在「超时且不是刚被唤醒但事件还不可见」时为 true
	//（PlanToolset.java:1110）。
	view.Put("timedOut", timedOut && (!woken || len(events) != 0))
	view.Put("busy", busy)
	view.Put("waitedSeconds", waited)
	view.Put("timeoutSeconds", timeout)
	view.Put("nextAction", planEventStreamNextAction(nextCursor, scope, taskID,
		timeout, hasMore, busy))
	if woken && len(events) == 0 {
		view.Put("hint",
			"woken but no event is visible yet (state-machine transaction not committed): "+
				"call await_plan_events again immediately with the returned nextCursor.")
	}
	return mcpPlanText(mcpPlanJSON(view)), nil
}

// planEventStreamView 构造事件流返回体
// （对应上游 PlanToolset.eventStreamView，:1258-1285）。
func planEventStreamView(events []any, scope, taskID, nextCursor string,
	hasMore, truncatedBefore bool, requestedCursor string) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("events", events)
	out.Put("nextCursor", nextCursor)
	out.Put("hasMore", hasMore)
	out.Put("scope", scope)
	if taskID != "" {
		out.Put("taskId", taskID)
	}
	out.Put("truncatedBefore", truncatedBefore)
	out.Put("eventStreamUnavailable", false)
	if scope == "user" {
		out.Put("crossTaskWarning",
			"scope=user returns events of ALL plans owned by you, including other agent sessions "+
				"(other taskIds). Prefer scope=task for conversation isolation.")
	}
	if truncatedBefore {
		out.Put("hint", "cursor "+requestedCursor+
			" is older than the retention window: events before it are gone. "+
			"Align with plan status via get_plan_approve_status.")
	}
	return out
}

// planEventStreamUnavailable 构造「事件流不可用」的返回体
// （对应上游 PlanToolset.eventStreamUnavailable，:1287-1300）。
func planEventStreamUnavailable(reason string) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("events", []any{})
	out.Put("hasMore", false)
	out.Put("eventStreamUnavailable", true)
	out.Put("reason", reason)
	out.Put("hint",
		"the plan event stream is unavailable: fall back to await_plan_result(planId) or "+
			"get_plan_approve_status(planId). Approval / apply are NOT affected.")
	out.Put("nextAction",
		planStopNextAction("plan event stream unavailable; use await_plan_result(planId)"))
	return out
}

// planEventStreamNextAction 构造事件流的 nextAction
// （对应上游 PlanToolset.eventStreamNextAction，:1302-1322）。
func planEventStreamNextAction(nextCursor, scope, taskID string,
	timeoutSeconds int, hasMore, busy bool) *orderedmap.Map {
	if busy {
		return planStopNextAction(
			"wait quota exhausted (per-user 2 / global 32): poll list_plan_events with the " +
				"returned nextCursor, or retry later")
	}
	arguments := orderedmap.New()
	arguments.Put("cursor", nextCursor)
	arguments.Put("timeoutSeconds", timeoutSeconds)
	arguments.Put("scope", scope)
	if taskID != "" {
		arguments.Put("taskId", taskID)
	}
	action := orderedmap.New()
	action.Put("type", "loop")
	if hasMore {
		action.Put("tool", "list_plan_events")
	} else {
		action.Put("tool", "await_plan_events")
	}
	action.Put("arguments", arguments)
	action.Put("until", "the user asks to stop or no more work is pending")
	action.Put("onTimeout", "call_again_immediately")
	action.Put("maxElapsedSeconds", planAwaitMaxSeconds)
	return action
}

// planResolveScope 解析作用域（对应上游 PlanToolset.resolveScope，:1127-1163）。
//
// 默认作用域取 ConfigMcp.planEventStreamDefaultScope（缺省 "task"）。
func planResolveScope(scope, taskID string) (string, string, error) {
	resolved := planEventStreamDefaultScope()
	if s := strings.TrimSpace(scope); s != "" {
		resolved = strings.ToLower(s)
	}
	switch resolved {
	case "user":
		return "user", "", nil
	case "task":
		// taskId 归一化复用 plan_task_affinity.go 的 planNormalizeTaskID
		// （上游 PlanToolset.normalizeTaskId，:1208-1219）。
		normalized, err := planNormalizeTaskID(taskID)
		if err != nil {
			return "", "", err
		}
		if normalized == "" {
			return "", "", errors.New(
				"scope=task requires taskId (the same value passed to create_plan); " +
					"if you want all plans of the current user, pass scope=user")
		}
		return "task", normalized, nil
	default:
		return "", "", fmt.Errorf("invalid scope '%s'; expected 'task' or 'user'", scope)
	}
}

// planEventStreamEnabled 读 ConfigMcp.planEventStreamEnabled
// （对应上游 PlanToolset.eventStreamEnabled，:1165-1169）。
func planEventStreamEnabled() bool {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return true
	}
	return cfg.PlanEventStreamEnabled
}

// planIncludeApplyProgress 读 ConfigMcp.planEventIncludeApplyProgress
// （对应上游 PlanToolset.includeApplyProgress，:1171-1175）。
func planIncludeApplyProgress() bool {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return true
	}
	return cfg.PlanEventIncludeApplyProgress
}

// planEventStreamDefaultScope 读 ConfigMcp.planEventStreamDefaultScope
// （对应上游 PlanToolset.resolveScope，:1130-1135）。
func planEventStreamDefaultScope() string {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return "task"
	}
	scope := strings.TrimSpace(cfg.PlanEventStreamDefaultScope)
	if scope == "" {
		return "task"
	}
	return strings.ToLower(scope)
}

// planClampEventLimit 归一化条数（对应上游 clampEventLimit，:1177-1179）。
func planClampEventLimit(limit int) int {
	if limit > 0 {
		if limit > planEventMaxLimit {
			return planEventMaxLimit
		}
		return limit
	}
	return planEventDefaultLimit
}

// planNormalizeEventPlanIDs 归一化 planId 列表
// （对应上游 normalizeEventPlanIds，:1184-1207）。
func planNormalizeEventPlanIDs(planIDs []string) ([]string, error) {
	if len(planIDs) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(planIDs))
	seen := map[string]bool{}
	for _, raw := range planIDs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		id := strings.TrimSpace(raw)
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > planEventMaxPlanIDs {
		return nil, fmt.Errorf("too many planIds: %d (max %d per list_plan_events call)",
			len(ids), planEventMaxPlanIDs)
	}
	return ids, nil
}

// ---------- 批量游标（上游 PlanBatchCursor） ----------

// planBatchCursorEncode 编码批量游标
// （上游 PlanBatchCursor.encode，"v1:<planId>=<seq>,..."，planId 按字典序）。
func planBatchCursorEncode(seqs map[string]int64) string {
	if len(seqs) == 0 {
		return planBatchCursorPrefix
	}
	ids := make([]string, 0, len(seqs))
	for id := range seqs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var sb strings.Builder
	sb.WriteString(planBatchCursorPrefix)
	for i, id := range ids {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(id)
		sb.WriteByte('=')
		sb.WriteString(strconv.FormatInt(seqs[id], 10))
	}
	return sb.String()
}

// planBatchCursorDecode 解码批量游标
// （上游 PlanBatchCursor.decode，报错文案逐字对齐）。
func planBatchCursorDecode(cursor string) (map[string]int64, error) {
	result := map[string]int64{}
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return result, nil
	}
	if len(trimmed) > planBatchCursorMaxLength {
		return nil, fmt.Errorf("cursor is too long: %d chars (max %d)",
			len(trimmed), planBatchCursorMaxLength)
	}
	if !strings.HasPrefix(trimmed, planBatchCursorPrefix) {
		return nil, errors.New("invalid cursor: expected prefix 'v1:'")
	}
	body := trimmed[len(planBatchCursorPrefix):]
	if body == "" {
		return result, nil
	}
	for segment := range strings.SplitSeq(body, ",") {
		if segment == "" {
			return nil, errors.New("invalid cursor: empty segment")
		}
		idx := strings.Index(segment, "=")
		if idx <= 0 || idx == len(segment)-1 {
			return nil, fmt.Errorf(
				"invalid cursor segment: '%s' (expected <planId>=<seq>)", segment)
		}
		if strings.Contains(segment[idx+1:], "=") {
			return nil, fmt.Errorf("invalid cursor segment: '%s' (too many '=')", segment)
		}
		planID := segment[:idx]
		// planId 形态校验复用 plan_task_affinity.go 的 planTaskIDPattern。
		if !planTaskIDPattern.MatchString(planID) {
			return nil, fmt.Errorf(
				"invalid planId in cursor: '%s' (allowed: [A-Za-z0-9._-]{1,64})", planID)
		}
		seqText := segment[idx+1:]
		seq, err := strconv.ParseInt(seqText, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid cursor seq: '%s' (planId=%s)", seqText, planID)
		}
		if seq < 0 {
			return nil, fmt.Errorf("cursor seq must be >= 0 (planId=%s, seq=%d)", planID, seq)
		}
		if _, dup := result[planID]; dup {
			return nil, fmt.Errorf("invalid cursor: duplicate planId %s", planID)
		}
		result[planID] = seq
		if len(result) > planBatchCursorMaxEntries {
			return nil, fmt.Errorf("too many planIds in cursor: %d (max %d)",
				len(result), planBatchCursorMaxEntries)
		}
	}
	return result, nil
}

// planBatchLatestSeqs 取各 plan 的最新事件序号。
func planBatchLatestSeqs(ids []string) map[string]int64 {
	seqs := make(map[string]int64, len(ids))
	for _, id := range ids {
		seqs[id] = planEventLogLatestSeq(id)
	}
	return seqs
}

// planBatchMaxSeq 取各 plan 最新事件序号的最大值。
func planBatchMaxSeq(ids []string) int64 {
	maxSeq := int64(0)
	for _, id := range ids {
		if seq := planEventLogLatestSeq(id); seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq
}

// ---------- apply_plan_after_approval ----------

// mcpApplyPlanAfterApproval 实现 apply_plan_after_approval：审批通过后自动续跑
// （对应上游 PlanToolset.apply_plan_after_approval，:1383-1424）。
func mcpApplyPlanAfterApproval(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	planID := mcpArg(args, "planId")
	if planID == "" {
		return mcpPlanErrorText("planId is required"), nil
	}
	// taskId 归一化：上游在取 plan **之前**就做（PlanToolset.java:1353
	// normalizeTaskId）⇒ 非法 taskId 先于「plan 不存在」报错。
	taskID, err := planNormalizeTaskID(mcpArg(args, "taskId"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	plan, err := Current().loadPlan(planID)
	if err != nil {
		return mcpPlanErrorText("plan not found: " + planID), nil
	}
	if plan.UserID != user.ID {
		return mcpPlanErrorText(mcpPlanForbiddenMsg("apply", plan, user)), nil
	}
	// taskId 亲和性校验：上游在 getApproveStatus 之后、任何状态分支之前调用
	// checkTaskAffinity（PlanToolset.java:1355，operation="apply_after_approval"）。
	if aerr := planCheckTaskAffinity(plan, taskID, "apply_after_approval"); aerr != nil {
		return mcpPlanErrorText(aerr.Error()), nil
	}

	out := orderedmap.New()
	out.Put("planId", planID)
	out.Put("planStatus", plan.Status)
	if plan.Status == "APPLYING" {
		out.Put("success", true)
		out.Put("applying", true)
		out.Put("alreadyApplied", false)
		out.Put("hint", "plan is being applied; call await_plan_result again to wait for it to finish")
		out.Put("steps", planStepsView(planID))
		return mcpPlanText(mcpPlanJSON(out)), nil
	}
	if planIsTerminal(plan.Status) {
		out.Put("success", plan.Status == "APPLIED" || plan.Status == "PARTIAL_APPLIED")
		out.Put("applying", false)
		out.Put("alreadyApplied", true)
		out.Put("hint", "plan is already terminal; no step was executed by this call")
		out.Put("steps", planStepsView(planID))
		return mcpPlanText(mcpPlanJSON(out)), nil
	}

	token := mcpArg(args, "approvalToken")
	if token == "" {
		// #114：autoContinueAfterApproval=false 时禁止省略 token 自动续跑
		// （上游 PlanToolset.java:1375-1379 逐字文案）。
		if !planEventAutoContinueEnabled() {
			return mcpPlanErrorText("auto-continue is disabled (ConfigMcp.autoContinueAfterApproval=false); ask the user to copy the approvalToken from the Kuboard UI and call apply_plan with it"), nil
		}
		if plan.ApprovalToken == nil || *plan.ApprovalToken == "" {
			return mcpPlanErrorText("plan " + planID +
				" has no approval token yet; the plan must be approved before auto-continue"), nil
		}
		token = *plan.ApprovalToken
	}

	// 复用既有 apply_plan（一次性 token + CAS 消费路径完全一致）。
	handler, ok := mcpHandlers["apply_plan"]
	if !ok {
		return mcpPlanErrorText("apply_plan is not available"), nil
	}
	// taskId 必须透传：内层 apply_plan 自己也会做一次亲和性校验，
	// 漏传会让「带 taskId 的计划」在续跑时被误判为 task-mismatch
	//（外层校验已通过，错误却由内层抛出）。
	content, herr := handler(c, user, map[string]any{
		"planId":        planID,
		"approvalToken": token,
		"taskId":        taskID,
	})
	if herr != nil {
		return nil, herr
	}
	text := mcpContentText(content)
	if strings.Contains(text, "\"isError\":true") {
		return content, nil
	}
	var applied map[string]any
	if err := json.Unmarshal([]byte(text), &applied); err != nil {
		return content, nil
	}
	out = orderedmap.New()
	out.Put("planId", planID)
	out.Put("planStatus", applied["status"])
	failed := planJSONInt(applied["failedCount"])
	out.Put("success", failed == 0)
	out.Put("applying", false)
	out.Put("alreadyApplied", false)
	out.Put("applied", planJSONInt(applied["appliedCount"]))
	out.Put("failed", failed)
	out.Put("skipped", planJSONInt(applied["skippedCount"]))
	out.Put("steps", planStepsView(planID))
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// planStepsView 构造 step 视图（对齐上游 PlanToolset.stepsView，:1427-1452）。
func planStepsView(planID string) []any {
	rows, err := Current().mcpPlanStepsRows(planID)
	if err != nil {
		return []any{}
	}
	out := make([]any, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		item := orderedmap.New()
		item.Put("stepId", row.ID)
		item.Put("tool", row.ToolName)
		item.Put("description", row.Description)
		item.Put("approved", row.Approved)
		item.Put("status", row.Status)
		item.Put("applyStatusCode", planJSONIntValue(row.ApplyStatusCode))
		item.Put("dryRun", planStepIsDryRun(row))
		if row.ErrorMessage != nil && *row.ErrorMessage != "" {
			item.Put("error", *row.ErrorMessage)
		}
		out = append(out, item)
	}
	return out
}

// planStepIsDryRun 判定 step 是否声明 dryRun=true
// （等价上游 McpPlanDryRun.isDryRunStep）。
func planStepIsDryRun(row *db.TableMCPChangePlanStep) bool {
	if row.ArgsJSON == nil || *row.ArgsJSON == "" {
		return false
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(*row.ArgsJSON), &args); err != nil {
		return false
	}
	v, _ := args["dryRun"].(bool)
	return v
}

// planIsTerminal 判定终态（对齐上游 PlanStatus.isTerminal）。
func planIsTerminal(status string) bool {
	switch status {
	case "APPLIED", "PARTIAL_APPLIED", "FAILED", "REJECTED", "CANCELED", "EXPIRED":
		return true
	}
	return false
}

// planExpiresISO 输出过期时间（毫秒精度 ISO-8601，对齐上游 Instant.toString）。
func planExpiresISO(plan *db.TableMCPChangePlan) any {
	if plan.ExpiresAt == nil {
		return nil
	}
	return mcpMillisISO(*plan.ExpiresAt)
}

// planClampTimeout 归一化等待秒数（上限 max，默认 25）。
func planClampTimeout(timeoutSeconds, max int) int {
	if timeoutSeconds > 0 {
		if timeoutSeconds > max {
			return max
		}
		return timeoutSeconds
	}
	return planAwaitDefaultSeconds
}

// planJSONInt 从 JSON 值取整数（缺省 0）。
func planJSONInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return 0
}

// planJSONIntValue 把 *int 转成可空值。
func planJSONIntValue(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

// planArgInt64 取 int64 参数（缺失返回 def）。
func planArgInt64(args map[string]any, key string, def int64) int64 {
	switch v := args[key].(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
	}
	return def
}

// planAnyInt64 把任意 JSON 数值转成 int64。
func planAnyInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	}
	return 0
}
