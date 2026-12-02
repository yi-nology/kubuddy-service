package service

// MCP plan 事件对象与发布入口（对应上游 cn.kuboard.mcp.plan.PlanEvent 与
// cn.kuboard.mcp.plan.ChangePlanEventBus）。
//
// 上游真相源（只读）：
//
//   - PlanEvent.java:16-22   —— toWirePayload：planEvent=true + seq + stream 载荷；
//   - PlanEvent.java:24-84   —— toStreamPayload：键序与「可空才写键」规则；
//   - PlanEvent.java:StepSnapshot.toMap —— step 快照字段；
//   - ChangePlanEventBus.java:37-46 —— publish 的空值短路；
//   - ChangePlanEventBus.java:73-99  —— buildEvent：事件字段装配；
//   - ChangePlanEventBus.java:101-128 —— buildStepSnapshots：哪些事件带全量快照；
//   - ChangePlanEventBus.java:130-132 —— isAgentVisibleEvent 的忽略集。
//
// ⚠️ 与上游的**有意差异**（逐条）：
//
//  1. 上游 PlanEvent 的 taskId/userId/clientName/status/summary 是可空字段，
//     toStreamPayload 只在**非 null** 时写键；本复刻端用 *string 表达「可空」，
//     写键规则逐键对齐（nil ⇒ 键不出现，对齐 Jackson NON_NULL）。
//  2. 上游 summary 由调用方给 null 或字符串；本复刻端 planEventPublish 的入参是
//     普通 string ⇒ **空串视作未提供**（键不出现）。
//  3. 上游 StepSnapshot 的 description 来自可空列（null ⇒ 键不出现）；复刻端
//     kb_mcp_change_plan_step.description 是 NOT NULL 默认 '' ⇒ 空串照常出现。

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// planEventFullSnapshotEvents 是「携带**全量** step 快照」的事件名集合
// （上游 ChangePlanEventBus.java:106-114 的等价判定）。
var planEventFullSnapshotEvents = map[string]bool{
	"recovered":   true,
	"rolled_back": true,
	"approved":    true,
	"rejected":    true,
	"canceled":    true,
	"expired":     true,
}

// planEventAgentIgnoredEvents 是对 agent 不可见的事件
// （上游 ChangePlanEventBus.java:22 的 AGENT_IGNORED_EVENTS）。
var planEventAgentIgnoredEvents = map[string]bool{
	"created":       true,
	"step_accepted": true,
	"deleted":       true,
}

// planEventStepSnapshot 是 step 快照（上游 PlanEvent.StepSnapshot）。
type planEventStepSnapshot struct {
	StepID          string
	Tool            string
	Description     string
	Status          string
	ApplyStatusCode *int
	Error           *string
}

// toMap 构造快照视图（上游 PlanEvent.StepSnapshot.toMap）。
func (s planEventStepSnapshot) toMap() *planEventKV {
	m := newPlanEventKV()
	m.Put("stepId", s.StepID)
	m.Put("tool", s.Tool)
	m.Put("description", s.Description)
	m.Put("status", s.Status)
	if s.ApplyStatusCode != nil {
		m.Put("applyStatusCode", *s.ApplyStatusCode)
	}
	if s.Error != nil {
		m.Put("error", *s.Error)
	}
	return m
}

// planEvent 是一条 plan 事件（上游 PlanEvent）。
type planEvent struct {
	Event         string
	PlanID        string
	EventID       string
	TaskID        *string
	UserID        *string
	ClientName    *string
	Status        *string
	OccurredAt    time.Time
	ExpiresAt     *time.Time
	ApprovalToken *string
	StepIndex     *int
	TotalSteps    *int
	Steps         []planEventStepSnapshot
	Summary       *string
}

// planEventToStreamPayload 构造流式载荷（上游 PlanEvent.toStreamPayload）。
//
// 键序与上游逐字对齐；nil 值不写键（对齐 Jackson NON_NULL）。
func planEventToStreamPayload(ev *planEvent) *planEventKV {
	p := newPlanEventKV()
	p.Put("eventId", ev.EventID)
	p.Put("event", ev.Event)
	p.Put("planId", ev.PlanID)
	if ev.TaskID != nil {
		p.Put("taskId", *ev.TaskID)
	}
	if ev.UserID != nil {
		p.Put("userId", *ev.UserID)
	}
	if ev.Status != nil {
		p.Put("status", *ev.Status)
	}
	if ev.ClientName != nil {
		p.Put("clientName", *ev.ClientName)
	}
	p.Put("occurredAt", planEventISOInstant(ev.OccurredAt))
	if ev.ExpiresAt != nil {
		p.Put("expiresAt", planEventISOInstant(*ev.ExpiresAt))
	}
	if ev.StepIndex != nil {
		p.Put("stepIndex", *ev.StepIndex)
	}
	if ev.TotalSteps != nil {
		p.Put("totalSteps", *ev.TotalSteps)
	}
	if ev.Steps != nil {
		steps := make([]*planEventKV, 0, len(ev.Steps))
		for i := range ev.Steps {
			steps = append(steps, ev.Steps[i].toMap())
		}
		p.Put("steps", steps)
	}
	if ev.Summary != nil {
		p.Put("summary", *ev.Summary)
	}
	if ev.ApprovalToken != nil && *ev.ApprovalToken != "" {
		p.Put("approvalToken", *ev.ApprovalToken)
	}
	return p
}

// planEventPublish 发布一条 plan 事件（落库）。
//
// event 形如 "created" / "approved" / "apply_progress" 等（上游 ChangePlanEventBus
// 的事件名）。
//
// stepIndex / totalSteps / step / summary 语义对齐上游
// ChangePlanEventBus.buildEvent（:73-99）与 buildStepSnapshots（:101-128）：
//
//   - step 非 nil ⇒ 该 step 的快照；
//   - 事件名以 "apply_" 开头，或属于 recovered/rolled_back/approved/rejected/
//     canceled/expired ⇒ 携带**全量** step 快照，否则只带 step 这一个快照。
//
// 落库本身由 planEventLogAppend 完成（可见性判定 / 行锁 / payload 截断都在那边）。
func planEventPublish(plan *db.TableMCPChangePlan, event string,
	stepIndex, totalSteps *int, step *db.TableMCPChangePlanStep, summary string) {
	if plan == nil || event == "" {
		return
	}
	ev := planEventBuildEvent(plan, event, stepIndex, totalSteps, step, summary)
	planEventLogAppend(ev)
}

// planEventBuildEvent 构造事件对象（上游 ChangePlanEventBus.buildEvent，:73-99）。
func planEventBuildEvent(plan *db.TableMCPChangePlan, event string,
	stepIndex, totalSteps *int, step *db.TableMCPChangePlanStep, summary string) *planEvent {
	userID := plan.UserID
	taskID := plan.ClientTaskID
	clientName := plan.ClientName
	status := plan.Status
	ev := &planEvent{
		EventID:    planEventNewID(),
		Event:      event,
		PlanID:     plan.ID,
		UserID:     &userID,
		TaskID:     taskID,
		ClientName: clientName,
		Status:     &status,
		OccurredAt: time.Now(),
		ExpiresAt:  plan.ExpiresAt,
		StepIndex:  stepIndex,
		TotalSteps: totalSteps,
	}
	if summary != "" {
		s := summary
		ev.Summary = &s
	}
	// 上游：approved 事件在 autoContinue 打开时携带 approvalToken
	//（ChangePlanEventBus.java:94-96）。
	if event == "approved" && plan.ApprovalToken != nil && planEventAutoContinueEnabled() {
		token := *plan.ApprovalToken
		ev.ApprovalToken = &token
	}
	ev.Steps = planEventBuildStepSnapshots(plan, step, event)
	return ev
}

// planEventBuildStepSnapshots 构造 step 快照列表
// （上游 ChangePlanEventBus.buildStepSnapshots，:101-128）。
func planEventBuildStepSnapshots(plan *db.TableMCPChangePlan,
	current *db.TableMCPChangePlanStep, event string) []planEventStepSnapshot {
	snapshots := make([]planEventStepSnapshot, 0, 4)
	full := strings.HasPrefix(event, "apply_") || planEventFullSnapshotEvents[event]
	if full {
		steps := planEventLoadPlanSteps(plan.ID)
		for i := range steps {
			snapshot := planEventStepSnapshotOf(&steps[i])
			if snapshot != nil {
				snapshots = append(snapshots, *snapshot)
			}
		}
		return snapshots
	}
	snapshot := planEventStepSnapshotOf(current)
	if snapshot != nil {
		snapshots = append(snapshots, *snapshot)
	}
	return snapshots
}

// planEventStepSnapshotOf 由 step 行构造快照
// （上游 PlanEvent.StepSnapshot.of(step, includeDetail=true)）。
func planEventStepSnapshotOf(step *db.TableMCPChangePlanStep) *planEventStepSnapshot {
	if step == nil {
		return nil
	}
	return &planEventStepSnapshot{
		StepID:          step.ID,
		Tool:            step.ToolName,
		Description:     step.Description,
		Status:          step.Status,
		ApplyStatusCode: step.ApplyStatusCode,
		Error:           step.ErrorMessage,
	}
}

// planEventLoadPlanSteps 载入计划的全部 step（按 seq 升序）。
func planEventLoadPlanSteps(planID string) []db.TableMCPChangePlanStep {
	var rows []db.TableMCPChangePlanStep
	if err := Current().DB.Where("plan_id = ?", planID).Order("seq ASC").Find(&rows).Error; err != nil {
		return nil
	}
	return rows
}

// planEventAutoContinueEnabled 读 ConfigMcp.autoContinueAfterApproval
// （上游 ChangePlanEventBus.isAutoContinueEnabled，:134-145；缺省 true）。
func planEventAutoContinueEnabled() bool {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return true
	}
	return cfg.AutoContinueAfterApproval
}

// planEventNewID 生成事件 ID
// （上游 ChangePlanEventBus.buildEvent："chg-" + UUID 去横线 ⇒ 36 字符）。
func planEventNewID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// 熵源不可用时的兜底：形态仍是 36 字符（上游 UUID.randomUUID 不会失败）。
		now := time.Now().UnixNano()
		for i := range raw {
			raw[i] = byte(now >> (uint(i%8) * 8))
		}
	}
	return "chg-" + hex.EncodeToString(raw[:])
}
