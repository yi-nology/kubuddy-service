package service

// 五个 plan 方法的未认证 401 形态（ISSUE-049 P 面收尾）：
// 原版全部 resolveUserId 在前（ChangePlanController:61/112/135/155/175）⇒
// McpChangePlanUnauthenticatedException ⇒ ForbiddenHandler:29-35 ⇒
// **无信封** {"error":"unauthorized","reason":…}——不是信封 401「未认证」。
// 契约闸强制 JWT ⇒ 纯防御性对齐，直接调 handler 钉形态。

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
)

func TestPlanMethodsUnauthenticatedNoEnvelope(t *testing.T) {
	const want = "{\"error\":\"unauthorized\",\"reason\":\"change-plan operations require an authenticated user\"}"
	cases := []struct {
		name string
		call func(s *Services, c *app.RequestContext)
	}{
		{"listPlans", func(s *Services, c *app.RequestContext) {
			s.listPlans(context.Background(), c, &model.ChangePlanControllerListPlansReq{})
		}},
		{"approvePlan", func(s *Services, c *app.RequestContext) {
			s.approvePlan(context.Background(), c, &model.ChangePlanControllerApprovePlanReq{})
		}},
		{"rejectPlan", func(s *Services, c *app.RequestContext) {
			// 带合法 reason：空白 reason 会在 Bean 校验层先失败（该形态另有单测归
			// ISSUE-051 收敛），本表只钉认证位的 401 形态。
			s.rejectPlan(context.Background(), c, &model.ChangePlanControllerRejectPlanReq{Reason: "r"})
		}},
		{"deletePlan", func(s *Services, c *app.RequestContext) {
			s.deletePlan(context.Background(), c, &model.ChangePlanControllerDeletePlanReq{})
		}},
		{"rollbackPlan", func(s *Services, c *app.RequestContext) {
			s.rollbackPlan(context.Background(), c, &model.ChangePlanControllerRollbackPlanReq{})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newGetPlanFixture(t)
			c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p1")
			tc.call(s, c)
			if got := c.Response.StatusCode(); got != http.StatusUnauthorized {
				t.Fatalf("状态码 = %d, want 401 (body=%s)", got, c.Response.Body())
			}
			if string(c.Response.Body()) != want {
				t.Fatalf("body = %s, want %s", c.Response.Body(), want)
			}
		})
	}
}
