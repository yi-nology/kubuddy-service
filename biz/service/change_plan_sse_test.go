package service

// plan SSE 接线单测（ISSUE-049 L4 后半）：
//
//   - notifier 事件体逐字段断言（id/topic/data/arrivalTime 对齐原版）
//   - stepIndex/totalSteps 仅 apply_progress 才带
//   - nil 安全（无发布方 / nil plan ⇒ no-op，对齐原版 required=false + null 判定）
//   - 五个接线点（approve/reject/delete/rollback/recovered）真的会发事件

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// fakeSsePublisher 记录发布出的事件（注入 notifier 断言事件体）。
type fakeSsePublisher struct {
	mu     sync.Mutex
	events []SseEvent
}

func (f *fakeSsePublisher) Send(e SseEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *fakeSsePublisher) all() []SseEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SseEvent(nil), f.events...)
}

// attachPlanSse 给服务集合注入 fake 发布方并返回它。
func attachPlanSse(s *Services) *fakeSsePublisher {
	f := &fakeSsePublisher{}
	s.planSse = NewChangePlanSseNotifier(f)
	return f
}

// planData 断言事件 data 载荷。
func planData(t *testing.T, e SseEvent) planSseData {
	t.Helper()
	d, ok := e.Data.(planSseData)
	if !ok {
		t.Fatalf("data 类型 = %T, want planSseData", e.Data)
	}
	return d
}

func TestChangePlanSseNotifierPublishFrame(t *testing.T) {
	f := &fakeSsePublisher{}
	n := NewChangePlanSseNotifier(f)
	plan := &db.TableMCPChangePlan{ID: "p1", UserID: "u1", Status: "APPROVED"}
	n.Publish(plan, "approved", nil, nil)

	if len(f.all()) != 1 {
		t.Fatalf("发布了 %d 帧, want 1", len(f.all()))
	}
	e := f.all()[0]

	// topic 三段（原版 scope=kuboard / clusterId=default / kind=change-plan；
	// namespace、apiGroup 为 null ⇒ NON_NULL 省略）。
	if e.Scope != "kuboard" || e.ClusterID != "default" || e.Kind != "change-plan" {
		t.Fatalf("topic 段 = %+v", e.SseTopicName)
	}
	if e.Namespace != "" || e.APIGroup != "" {
		t.Fatalf("namespace/apiGroup 应为空: %+v", e.SseTopicName)
	}
	// id = "plan-{event}-{planId}"（原版 ChangePlanSseNotifier.setId）。
	if e.ID != "plan-approved-p1" {
		t.Fatalf("id = %q, want plan-approved-p1", e.ID)
	}
	d := planData(t, e)
	if d.Type != "plan_changed" || d.Event != "approved" || d.PlanID != "p1" ||
		d.Status != "APPROVED" || d.UserID != "u1" {
		t.Fatalf("data = %+v", d)
	}
	// 无进度字段时不带 stepIndex/totalSteps（原版 if != null 才 put）。
	if d.StepIndex != nil || d.TotalSteps != nil {
		t.Fatalf("stepIndex/totalSteps 应缺省: %+v", d)
	}
	// arrivalTime 存在且布局合法。
	if e.ArrivalTime == "" {
		t.Fatal("arrivalTime 为空")
	}
	// owner 过滤键 = data.userId（manager据此只推属主）。
	if d.OwnerUID() != "u1" {
		t.Fatalf("OwnerUID = %q, want u1", d.OwnerUID())
	}
}

func TestChangePlanSseNotifierProgressFields(t *testing.T) {
	f := &fakeSsePublisher{}
	n := NewChangePlanSseNotifier(f)
	plan := &db.TableMCPChangePlan{ID: "p2", UserID: "u1", Status: "APPLYING"}
	n.Publish(plan, "apply_progress", new(3), new(10))

	d := planData(t, f.all()[0])
	if d.StepIndex == nil || *d.StepIndex != 3 || d.TotalSteps == nil || *d.TotalSteps != 10 {
		t.Fatalf("进度字段 = %+v, want 3/10", d)
	}
}

func TestChangePlanSseNotifierNilSafety(t *testing.T) {
	// nil publisher（原版 @Autowired(required=false)）⇒ no-op 不 panic。
	n := NewChangePlanSseNotifier(nil)
	n.Publish(&db.TableMCPChangePlan{ID: "x"}, "approved", nil, nil)

	// nil plan（原版 if (plan != null)）⇒ no-op。
	f := &fakeSsePublisher{}
	n2 := NewChangePlanSseNotifier(f)
	n2.Publish(nil, "approved", nil, nil)
	if len(f.all()) != 0 {
		t.Fatalf("nil plan 不应发布, got %d", len(f.all()))
	}

	// nil notifier（调用点 sseNotifier != null 判定的等价物）。
	var n3 *ChangePlanSseNotifier
	n3.Publish(&db.TableMCPChangePlan{ID: "x"}, "approved", nil, nil)
}

// ---------------------------------------------------------------- 接线点

// TestPlanSseWiringApprove 钉住 approve 成功路径发布 approved 事件。
func TestPlanSseWiringApprove(t *testing.T) {
	s := newPlanSecServices(t)
	f := attachPlanSse(s)
	future := time.Now().Add(10 * time.Minute)
	seedSecPlan(t, s, "p_ap", "u1", "PENDING", "", &future)
	seedSecStep(t, s, "st_ap", "p_ap", "apply_k8s", "PENDING", 1, true)

	ctx := auth.WithUser(context.Background(), secUser("u1"))
	c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_ap/approve")
	s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_ap"})
	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("approve 状态码 = %d (body=%s)", got, c.Response.Body())
	}

	evs := f.all()
	if len(evs) != 1 {
		t.Fatalf("发布 %d 帧, want 1", len(evs))
	}
	e := evs[0]
	if e.ID != "plan-approved-p_ap" {
		t.Fatalf("id = %q", e.ID)
	}
	d := planData(t, e)
	if d.Event != "approved" || d.Status != "APPROVED" || d.UserID != "u1" {
		t.Fatalf("data = %+v", d)
	}
}

// TestPlanSseWiringReject 钉住 reject 成功路径（status=REJECTED）。
func TestPlanSseWiringReject(t *testing.T) {
	s := newPlanSecServices(t)
	f := attachPlanSse(s)
	future := time.Now().Add(10 * time.Minute)
	seedSecPlan(t, s, "p_rj", "u1", "PENDING", "", &future)
	seedSecStep(t, s, "st_rj", "p_rj", "apply_k8s", "PENDING", 1, true)

	ctx := auth.WithUser(context.Background(), secUser("u1"))
	c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_rj/reject")
	s.rejectPlan(ctx, c, &model.ChangePlanControllerRejectPlanReq{PlanId: "p_rj", Reason: "no"})
	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("reject 状态码 = %d (body=%s)", got, c.Response.Body())
	}

	evs := f.all()
	if len(evs) != 1 {
		t.Fatalf("发布 %d 帧, want 1", len(evs))
	}
	d := planData(t, evs[0])
	if evs[0].ID != "plan-rejected-p_rj" || d.Status != "REJECTED" {
		t.Fatalf("事件 = %+v / data %+v", evs[0].ID, d)
	}
}

// TestPlanSseWiringDelete 钉住 delete 成功路径（过期 plan 才可删）。
func TestPlanSseWiringDelete(t *testing.T) {
	s := newPlanSecServices(t)
	f := attachPlanSse(s)
	past := time.Now().Add(-time.Minute)
	seedSecPlan(t, s, "p_dl", "u1", "REJECTED", "", &past)

	ctx := auth.WithUser(context.Background(), secUser("u1"))
	c := newFixCtx(http.MethodDelete, "/api/mcp.kuboard.cn/v4/change-plans/p_dl")
	s.deletePlan(ctx, c, &model.ChangePlanControllerDeletePlanReq{PlanId: "p_dl"})
	body := string(c.Response.Body())
	if !strings.Contains(body, secTrue) {
		t.Fatalf("delete 失败: %s", body)
	}

	evs := f.all()
	if len(evs) != 1 {
		t.Fatalf("发布 %d 帧, want 1", len(evs))
	}
	if evs[0].ID != "plan-deleted-p_dl" {
		t.Fatalf("id = %q", evs[0].ID)
	}
}

// TestPlanSseWiringRollback 钉住 rolled_back 事件：plan 头状态不变
// （APPLIED），事件照发（原 :328）。
func TestPlanSseWiringRollback(t *testing.T) {
	s := newPlanSecServices(t)
	f := attachPlanSse(s)
	future := time.Now().Add(10 * time.Minute)
	// APPLIED + 零 step：rollback 全 skipped、不碰集群（探针级最小路径）。
	seedSecPlan(t, s, "p_rb", "u1", "APPLIED", "", &future)

	ctx := auth.WithUser(context.Background(), secUser("u1"))
	c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_rb/rollback")
	s.rollbackPlan(ctx, c, &model.ChangePlanControllerRollbackPlanReq{PlanId: "p_rb"})
	body := string(c.Response.Body())
	if !strings.Contains(body, secTrue) {
		t.Fatalf("rollback 失败: %s", body)
	}

	evs := f.all()
	if len(evs) != 1 {
		t.Fatalf("发布 %d 帧, want 1", len(evs))
	}
	d := planData(t, evs[0])
	if evs[0].ID != "plan-rolled_back-p_rb" || d.Status != "APPLIED" {
		t.Fatalf("id = %q status = %q, want plan-rolled_back-p_rb / APPLIED", evs[0].ID, d.Status)
	}
}

// TestPlanSseWiringRecovered 钉住恢复 worker 的 recovered 事件：
// status = 收敛终态（不是内存旧值 APPLYING）。
func TestPlanSseWiringRecovered(t *testing.T) {
	s := newPlanCASServices(t)
	f := attachPlanSse(s)
	future := time.Now().Add(20 * time.Minute)
	seedPlanRow(t, s, "p_rc", "APPLYING", "at-rc", &future)
	seedPlanStep(t, s, "st_rc1", "p_rc", "list_clusters", "APPLIED", 1)

	plan := reloadPlan(t, s, "p_rc")
	if err := s.planRecoverOne(plan); err != nil {
		t.Fatalf("planRecoverOne 失败: %v", err)
	}

	evs := f.all()
	if len(evs) != 1 {
		t.Fatalf("发布 %d 帧, want 1", len(evs))
	}
	d := planData(t, evs[0])
	if evs[0].ID != "plan-recovered-p_rc" || d.Status != "APPLIED" {
		t.Fatalf("id = %q status = %q, want plan-recovered-p_rc / APPLIED", evs[0].ID, d.Status)
	}
}
