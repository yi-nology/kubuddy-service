package service

// ISSUE-058③：change-plans 对脏数据（step 的 dry_run_status_code 为 NULL）
// 必须回 500 + 原版拆箱 NPE 文案；正常数据路径保持 200。
//
// 原版取证（2026-11-23 对 kb-orig 活体实测，GET /api/mcp.kuboard.cn/v4/change-plans）：
//   500 {"message":"Cannot invoke \"java.lang.Integer.intValue()\" because the return
//   value of \"cn.kuboard.mcp.plan.entity.McpChangePlanStepEntity.getDryRunStatusCode()\"
//   is null",...}
// 链路：McpChangePlanRegistry.toStepModel（:435）把 entity 的 Integer 拆箱进
// builder 的 int 字段 ⇒ null ⇒ NPE ⇒ 500。复刻此前 derefInt(null)=0 ⇒ 200。
//
// 求值次序与原版 builder 链一致：先 dryRunStatusCode（:435）后 applyStatusCode
//（:438）。applyStatusCode=null 的文案按同一 JVM 拆箱规则推得、**未活体实测**
//（原库脏数据只踩到 dryRunStatusCode）。

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

const (
	wantDryRunNPE = `Cannot invoke "java.lang.Integer.intValue()" because the return value of "cn.kuboard.mcp.plan.entity.McpChangePlanStepEntity.getDryRunStatusCode()" is null`
	wantApplyNPE  = `Cannot invoke "java.lang.Integer.intValue()" because the return value of "cn.kuboard.mcp.plan.entity.McpChangePlanStepEntity.getApplyStatusCode()" is null`
)

// seedDirtyStep 给 p1 插一步（owner=u1）。
func seedDirtyStep(t *testing.T, s *Services, dry, apply *int) {
	t.Helper()
	st := &db.TableMCPChangePlanStep{
		ID: "s1", PlanID: "p1", Seq: 1, ToolName: "t", Description: "step",
		Approved: false, Status: "CREATED", CreateTime: time.Now(),
		DryRunStatusCode: dry, ApplyStatusCode: apply,
	}
	if err := s.DB.Create(st).Error; err != nil {
		t.Fatalf("造 step 失败: %v", err)
	}
}

func planTestCtx() context.Context {
	return auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
}

// TestChangePlanDirtyStepUnboxing500 脏数据 ⇒ 列表与详情都 500 + 原版文案。
func TestChangePlanDirtyStepUnboxing500(t *testing.T) {
	cases := []struct {
		name    string
		dry     *int
		apply   *int
		wantMsg string
	}{
		{"dryRunStatusCode null", nil, new(200), wantDryRunNPE},
		{"applyStatusCode null（文案推得，未活体实测）", new(200), nil, wantApplyNPE},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newGetPlanFixture(t)
			seedDirtyStep(t, s, tc.dry, tc.apply)

			// 列表端点
			c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans")
			s.listPlans(planTestCtx(), c, &model.ChangePlanControllerListPlansReq{})
			assertPlan500(t, "listPlans", c.Response.StatusCode(), c.Response.Body(), tc.wantMsg)

			// 详情端点（同一 toStepModel 链）
			c2 := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/p1")
			s.getPlan(planTestCtx(), c2, &model.ChangePlanControllerGetPlanReq{PlanId: "p1"})
			assertPlan500(t, "getPlan", c2.Response.StatusCode(), c2.Response.Body(), tc.wantMsg)
		})
	}
}

func assertPlan500(t *testing.T, what string, status int, raw []byte, wantMsg string) {
	t.Helper()
	if status != http.StatusInternalServerError {
		t.Fatalf("%s 状态码 = %d, want 500 (body=%s)", what, status, raw)
	}
	var body struct {
		Message string `json:"message"`
		Code    int    `json:"code"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("%s 解析响应失败: %v (body=%s)", what, err, raw)
	}
	if body.Code != http.StatusInternalServerError {
		t.Fatalf("%s code = %d, want 500", what, body.Code)
	}
	if body.Message != wantMsg {
		t.Fatalf("%s message = %q, want %q", what, body.Message, wantMsg)
	}
}

// TestChangePlanCleanStepStillOK 正常数据（两个状态码都非空）仍 200 —— 不误伤。
func TestChangePlanCleanStepStillOK(t *testing.T) {
	s := newGetPlanFixture(t)
	seedDirtyStep(t, s, new(200), new(200))

	c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans")
	s.listPlans(planTestCtx(), c, &model.ChangePlanControllerListPlansReq{})
	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("listPlans 状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	if !bytes.Contains(c.Response.Body(), []byte(`"dryRunStatusCode":200`)) {
		t.Fatalf("listPlans body 缺 dryRunStatusCode:200 (body=%s)", c.Response.Body())
	}

	c2 := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/p1")
	s.getPlan(planTestCtx(), c2, &model.ChangePlanControllerGetPlanReq{PlanId: "p1"})
	if got := c2.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("getPlan 状态码 = %d, want 200 (body=%s)", got, c2.Response.Body())
	}
}
