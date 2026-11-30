package service

// plan 状态变化的 SSE 发布方（对齐原版 cn.kuboard.mcp.plan.ChangePlanSseNotifier）：
//
//	事件 topic = kuboard#default##change-plan（scope=kuboard, clusterId=default,
//	             kind=change-plan, namespace/apiGroup 空 ⇒ 帧内省略）
//	id         = "plan-{event}-{planId}"
//	data       = {type:"plan_changed", event, planId, status, userId,
//	             [stepIndex], [totalSteps]}（后两个仅 apply_progress 带）
//
// userId进 data 同时充当 SseManager 的 owner 过滤键：事件只推给
// JWT subject == plan.UserID 的连接（原版 data.userId 分支的语义）。

import (
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// planSseTopicKind 对齐原版 ChangePlanSseNotifier.TOPIC_KIND = "change-plan"。
const planSseTopicKind = "change-plan"

// planSseTopicClusterID 对齐原版 TOPIC_CLUSTER_ID = "default"。
const planSseTopicClusterID = "default"

// planSseData 是 plan 事件的 data 载荷。
//
// 字段顺序对齐原版 LinkedHashMap 的插入序（type → event → planId → status →
// userId → stepIndex → totalSteps）；omitempty 对齐「仅非 null 才 put」。
type planSseData struct {
	Type       string `json:"type"`
	Event      string `json:"event"`
	PlanID     string `json:"planId"`
	Status     string `json:"status"`
	UserID     string `json:"userId"`
	StepIndex  *int   `json:"stepIndex,omitempty"`
	TotalSteps *int   `json:"totalSteps,omitempty"`
}

// OwnerUID 让 manager 识别 owner 过滤键（原版 data.get("userId") 分支）。
func (d planSseData) OwnerUID() string { return d.UserID }

// ChangePlanSseNotifier 对齐原版 ChangePlanSseNotifier（@Component）。
type ChangePlanSseNotifier struct {
	// publisher 为 nil ⇒ 全部 no-op（对齐原版 @Autowired(required=false)
	// + 调用点的 sseNotifier != null 判定：没有发布方时 plan 主流程照走）。
	publisher SsePublisher
}

// NewChangePlanSseNotifier 构造发布方（publisher 可为 nil）。
func NewChangePlanSseNotifier(publisher SsePublisher) *ChangePlanSseNotifier {
	return &ChangePlanSseNotifier{publisher: publisher}
}

// Publish 发布 plan 状态变化事件（对齐原版 publish(plan, event, stepIndex, totalSteps)）。
//
// 失败不外抛：原版 catch Exception 后仅 warn——SSE 推送永远不能影响
// plan 状态变更主流程（approve/reject/apply 的响应已成型，推送只是旁路）。
func (n *ChangePlanSseNotifier) Publish(plan *db.TableMCPChangePlan, event string, stepIndex, totalSteps *int) {
	if n == nil || n.publisher == nil || plan == nil {
		return
	}
	data := planSseData{
		Type:       "plan_changed",
		Event:      event,
		PlanID:     plan.ID,
		Status:     plan.Status,
		UserID:     plan.UserID,
		StepIndex:  stepIndex,
		TotalSteps: totalSteps,
	}
	// topic 提取为局部变量：嵌入字段字面量带键名时无法 elide 类型
	// （编译器 missing type），linter 的 embedlit 建议与之冲突，取可编译形态。
	topic := SseTopicName{
		Scope:     "kuboard",
		ClusterID: planSseTopicClusterID,
		Kind:      planSseTopicKind,
	}
	sseEvent := SseEvent{
		SseTopicName: topic,
		ID:           "plan-" + event + "-" + plan.ID,
		Data:         data,
		ArrivalTime:  nowSseArrivalTime(),
	}
	n.publisher.Send(sseEvent)
	logx.Debug("SSE event pushed: topic="+sseLogTopic(sseEvent.SseTopicName),
		"event", event, "planId", plan.ID, "status", data.Status)
}

// notifyPlanSse 是 plan 状态变化点的统一发布入口：nil 安全——未装配
// planSse 的服务集合（单测 fixture 直接构造 Services）静默跳过，
// 对齐原版各调用点的 sseNotifier != null 判定。
func (s *Services) notifyPlanSse(plan *db.TableMCPChangePlan, event string, stepIndex, totalSteps *int) {
	if s.planSse == nil || plan == nil {
		return
	}
	s.planSse.Publish(plan, event, stepIndex, totalSteps)
}
