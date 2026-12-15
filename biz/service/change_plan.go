package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册变更计划（change-plans）路由。
//
// 对应原 cn.kuboard.mcp.plan.ChangePlanController。
// ⚠️ 这些接口**不套 KuboardResponse 信封**，直接返回 Map（原实现返回 Map<String,Object>）。
func init() {
	Register("ChangePlanController.listPlans", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listPlans(ctx, c, req)
	})
	Register("ChangePlanController.getPlan", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getPlan(ctx, c, req)
	})
	Register("ChangePlanController.approvePlan", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().approvePlan(ctx, c, req)
	})
	Register("ChangePlanController.rejectPlan", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().rejectPlan(ctx, c, req)
	})
	Register("ChangePlanController.deletePlan", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deletePlan(ctx, c, req)
	})
	Register("ChangePlanController.rollbackPlan", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().rollbackPlan(ctx, c, req)
	})
}

// planError 是原版 ChangePlanController.error(msg) 的形状。
func planError(message string) *orderedmap.Map {
	return orderedmap.New().
		Put("success", false).
		Put("message", message)
}

// emitPlanJSON 输出 change-plan 端点的 JSON 响应（**不走 KuboardResponse 信封**，
// 原实现直接返回 Map）。
//
// ⚠️ 为什么不用 Hertz 的 c.JSON（2026-11-24 真原版实测校准）：
//
//	· c.JSON ⇒ Hertz render.JSONRender ⇒ **不写安全 6 头**、Content-Type 是
//	  `application/json; charset=utf-8`（带空格 + 小写 charset）、无 vary、
//	  TE 走 Content-Length；
//	· 原版（Spring MVC + Jackson + HeaderWriterFilter）实测 200 响应是：
//	  CT=`application/json;charset=UTF-8`（无空格）、**安全 6 头齐全**、
//	  `vary: accept-encoding`、**TE=chunked**。
//
// ⇒ 统一走 response.Emit 后，这四项与原版逐项一致。
//
// 序列化口径与 pkg/response.writeEnvelope 相同（json.Encoder + SetEscapeHTML(false)）：
//
//	Jackson **不做** HTML 转义；orderedmap 的 no-escape 链也要求不转义——
//	json.Marshal 的 compact 步骤会把自定义 MarshalJSON 的输出**重新**转义成 \u003c
//	（与 writeEnvelope 注释同款理由）。
func emitPlanJSON(c *app.RequestContext, status int, payload any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		response.Fail(c, http.StatusInternalServerError, "marshal error")
		return
	}
	body := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	response.Emit(c, response.Shape{
		Status: status,
		CT:     "application/json;charset=UTF-8",
		Vary:   "accept-encoding",
		Body:   body,
		Mode:   response.ModeChunked,
	})
}

// listPlans 实现 GET /api/mcp.kuboard.cn/v4/change-plans。
// changePlanUnauthenticated 渲染原版 McpChangePlanUnauthenticatedException ⇒
// McpChangePlanForbiddenHandler:29-35 的**无信封** 401。五个方法同款——
// listPlans/approve/reject/delete/rollback 全部 resolveUserId 在前
// （ChangePlanController:61/112/135/155/175），getPlan 则是先查 plan 再认证。
func changePlanUnauthenticated(c *app.RequestContext) {
	emitPlanJSON(c, http.StatusUnauthorized, orderedmap.New().
		Put("error", "unauthorized").
		Put("reason", "change-plan operations require an authenticated user"))
}

func (s *Services) listPlans(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerListPlansReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}

	// 业务核在 rpc_query.go（REST 与 RPC 面共用同一实现，避免两份逻辑漂移）。
	res, err := s.ListChangePlansCore(u.ID, PlanListQuery{
		Status:     r.Status,
		PlanID:     r.PlanId,
		ClientName: r.ClientName,
		PageNum:    int64(r.PageNum),
		PageSize:   int64(r.PageSize),
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	list := make([]*orderedmap.Map, 0, len(res.List))
	for i := range res.List {
		list = append(list, res.List[i].Payload)
	}

	// 原版直接返回 Map（无信封）
	emitPlanJSON(c, consts.StatusOK, orderedmap.New().
		Put("list", list).
		Put("pageNum", res.PageNum).
		Put("pageSize", res.PageSize).
		Put("total", res.Total))
}

// getPlan 实现 GET /api/mcp.kuboard.cn/v4/change-plans/{planId}。
func (s *Services) getPlan(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerGetPlanReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// orig getPlan 次序（ChangePlanController.java:85-101）：先查 plan（未命中 ⇒
	// 200 success:false，不查认证），再 resolveUserId()——无认证抛
	// McpChangePlanUnauthenticatedException ⇒ McpChangePlanForbiddenHandler:29-35
	// ⇒ 401 + 无信封 {error,reason}，最后才做 owner 校验 ⇒ 403。
	plan, err := s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError("plan not found: "+r.PlanId))
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}
	// 业务核在 rpc_query.go（REST 与 RPC 面共用同一实现，避免两份逻辑漂移）。
	item, err := s.GetChangePlanCore(u.ID, plan)
	if err != nil {
		if errors.Is(err, ErrPlanForbidden) {
			mcpSseForbiddenPlan(c, r.PlanId)
			return
		}
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// orig getPlan 成功返回 {success:true, plan:{…}}（ChangePlanController.java:97-100，
	// 顶层仅 success/plan 两键），此前 Go 裸返回 plan 视图（缺 success 包裹）。
	emitPlanJSON(c, consts.StatusOK, orderedmap.New().
		Put("success", true).
		Put("plan", item.Payload))
}

// approvePlan 实现 POST /api/mcp.kuboard.cn/v4/change-plans/{planId}/approve。
func (s *Services) approvePlan(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerApprovePlanReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}
	plan, err := s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError("plan not found: "+r.PlanId))
		return
	}
	// H1 归属校验（原 McpChangePlanService:137-138 抛 Forbidden ⇒
	// McpChangePlanForbiddenHandler 渲染 403 {error:"forbidden",...}）：
	// 此前只判已登录，任何用户都能批别人的计划。
	if plan.UserID != u.ID {
		mcpSseForbiddenPlan(c, r.PlanId)
		return
	}

	// 安全日志：审批是危险动作，记录操作者与目标计划（**不打 approvalToken**）。
	logx.Info("审批变更计划", "plan", plan.ID, "approver", u.ID, "steps", len(r.StepIds))

	steps, err := s.mcpPlanStepsRows(plan.ID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询变更计划步骤失败")
		return
	}

	// M10 + M3 状态门（对齐原 approve :140-188）：仅 PENDING 真正审批；
	// APPROVED 幂等返回（原 :141-143）；PARTIAL_APPLIED 终态禁续批；
	// 其余状态一律 not PENDING。此前 CREATED 也可批、且不查 steps 非空。
	didApprove := false
	switch plan.Status {
	case "APPROVED":
		// 幂等：不改库、不重发 token、不写审计（原版同款早返回）。
	case "PARTIAL_APPLIED":
		emitPlanJSON(c, consts.StatusOK, planError("resume apply is disabled: plan "+plan.ID+
			" was partially applied before. To re-apply the unapplied steps, please ask the agent to create a new plan."))
		return
	case "PENDING":
		if len(steps) == 0 {
			// 原 :145-146 "plan has no steps"
			emitPlanJSON(c, consts.StatusOK, planError("plan "+plan.ID+" has no steps"))
			return
		}
		if err := s.approvePlanStepsAndHeader(plan, steps, r.StepIds, u); err != nil {
			response.Fail(c, http.StatusInternalServerError, "审批失败: "+err.Error())
			return
		}
		didApprove = true
	default:
		emitPlanJSON(c, consts.StatusOK, planError(fmt.Sprintf("plan %s is not PENDING (current=%s)", plan.ID, plan.Status)))
		return
	}

	plan, err = s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError(err.Error()))
		return
	}
	if didApprove {
		if steps, err = s.mcpPlanStepsRows(plan.ID); err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		s.mcpPlanAudit(&mcpPlanAuditSpec{
			c:          c,
			plan:       plan,
			actor:      u,
			verb:       "update",
			method:     "MCP/plan_approved",
			requestURI: "/mcp/change-plans/" + plan.ID,
			status:     http.StatusOK,
			clusterID:  mcpPlanPrimaryCluster(steps),
			reqBody:    orderedmap.New().Put("planId", plan.ID).Put("approver", u.ID),
			respBody: orderedmap.New().
				Put("planId", plan.ID).
				Put("status", plan.Status).
				Put("approvalTokenPrefix", mcpTokenPrefix(derefStr(plan.ApprovalToken))),
		})
		// 原版 notifyPlanChanged(plan, "approved")（McpChangePlanService:177，
		// audit 之后、return 前）：SSE 旁路推送，失败不影响审批响应。
		s.notifyPlanSse(plan, "approved", nil, nil)
	}
	view, err := s.planListView(plan)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	emitPlanJSON(c, consts.StatusOK, orderedmap.New().
		Put("success", true).
		Put("planId", plan.ID).
		Put("approvalToken", derefStr(plan.ApprovalToken)).
		Put("status", plan.Status).
		Put("plan", view))
}

// approvePlanStepsAndHeader 执行「按 stepIds 部分审批 + 头部推进」，
// 对齐原 approve :148-168：
//
//   - stepIds 非空 ⇒ 未勾选步骤 approved=false 且 status=SKIPPED（M2：
//     此前 Go 从不读 r.StepIds ⇒ 危险步骤全被当成已批，apply 时照样执行）；
//   - stepIds 空 ⇒ 全部 approved=true（原 :156-158，status 不动）；
//   - 头部写 status=APPROVED / approver / approved_at / expires_at=now+15min
//     （保留既有修复，勿回退）/ approval_token（空才签发）。
//
// steps 与头部在同一事务内落库（原方法 @Transactional）。
func (s *Services) approvePlanStepsAndHeader(plan *db.TableMCPChangePlan, steps []db.TableMCPChangePlanStep, stepIDs []string, u *auth.User) error {
	approvedSet := make(map[string]bool, len(stepIDs))
	for _, id := range stepIDs {
		approvedSet[id] = true
	}
	partial := len(stepIDs) > 0

	now := time.Now()
	updates := map[string]any{
		"status":           "APPROVED",
		"approver_user_id": u.ID,
		"approved_at":      now,
		// 对齐原版 approvePending（McpChangePlanMapper.java:10 的
		// expires_at = #{expiresAt}，Registry:247 = now + APPROVED_TTL 15min）。
		// ⚠️ 此前审批**不写 expires_at** ⇒ 叠加 apply 入口的
		// `expires_at > NOW()` CAS ⇒ 创建超过 15 分钟才审批的计划一 apply 即被拒。
		"expires_at": now.Add(15 * time.Minute),
	}
	if plan.ApprovalToken == nil || *plan.ApprovalToken == "" {
		updates["approval_token"] = newApprovalToken()
	}

	return s.DB.Transaction(func(tx *gorm.DB) error {
		for i := range steps {
			st := &steps[i]
			up := map[string]any{"approved": true}
			if partial {
				okStep := approvedSet[st.ID]
				up["approved"] = okStep
				if !okStep {
					up["status"] = "SKIPPED"
				}
			}
			if err := tx.Model(&db.TableMCPChangePlanStep{}).Where("id = ?", st.ID).Updates(up).Error; err != nil {
				return err
			}
		}
		return tx.Model(&db.TableMCPChangePlan{}).Where("id = ?", plan.ID).Updates(updates).Error
	})
}

// mcpPlanPrimaryCluster 取步骤里第一个非空 clusterId（原 newBasePlanEntry:1043 同款）。
func mcpPlanPrimaryCluster(steps []db.TableMCPChangePlanStep) string {
	for i := range steps {
		if v := derefStr(steps[i].ClusterID); v != "" {
			return v
		}
	}
	return ""
}

// mcpTokenPrefix 输出审计用的 token 前缀（原 recordPlanApproved:872-874：
// 超过 8 位取前 8 位加 "..."——审计行**不落完整 token**）。
func mcpTokenPrefix(token string) string {
	if token == "" {
		return ""
	}
	if len(token) > 8 {
		return token[:8] + "..."
	}
	return token
}

// rejectPlan 实现 POST /api/mcp.kuboard.cn/v4/change-plans/{planId}/reject。
//
// ⚠️ 原版签名是 `rejectPlan(planId, @Valid @RequestBody RejectRequest body)`，
// 且 RejectRequest.reason 带 `@NotBlank`（RejectRequest.java:260）⇒ **reason 缺失/空白时
// 在参数绑定阶段就失败**，由 KuboardExceptionHandler.handleMethodArgumentNotValid 覆写
// 渲染成 **400 + KuboardResponse 信封 + Spring 校验 message**（不是 RFC 7807），
// **不会进 Controller 主体**。
//
// 因此该校验必须排在认证与业务查库**之前**。
func (s *Services) rejectPlan(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerRejectPlanReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if strings.TrimSpace(r.Reason) == "" {
		// 原版 @NotBlank ⇒ 绑定失败（handleMethodArgumentNotValid）⇒ 400 信封
		body := authRawBody(c)
		rejected := "null"
		if v, ok := authField(body, "reason"); ok && v != nil {
			if s, isStr := v.(string); isStr {
				rejected = s
			}
		}
		authValidationFail(c, authGenericRejectPlan, 1, []authValidField{{
			obj: "rejectRequest", field: "reason", kind: authValidNotBlank,
			javaType: "java.lang.String", rejected: rejected,
		}})
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}
	plan, err := s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError("plan not found: "+r.PlanId))
		return
	}
	// H1 归属校验（原 :194-195 ⇒ 403 forbidden Map）。
	if plan.UserID != u.ID {
		mcpSseForbiddenPlan(c, r.PlanId)
		return
	}
	// M3 状态门（原 :196-199）：仅 PENDING/APPROVED 可拒，否则
	// "cannot be rejected (current=X)"；此前任何状态都能改 REJECTED。
	if plan.Status != "PENDING" && plan.Status != "APPROVED" {
		emitPlanJSON(c, consts.StatusOK, planError(fmt.Sprintf(
			"plan %s cannot be rejected (current=%s)", plan.ID, plan.Status)))
		return
	}
	// CAS 式更新（原 registry.updateStatus 的 expected-from 状态门）：
	// WHERE 带上原状态，并发下 0 行 ⇒ "concurrent state change"。
	res := s.DB.Model(&db.TableMCPChangePlan{}).
		Where("id = ? AND status IN ?", plan.ID, []string{"PENDING", "APPROVED"}).
		Updates(map[string]any{
			"status":           "REJECTED",
			"approver_user_id": u.ID,
			"approved_at":      time.Now(),
		})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "拒绝失败: "+res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		emitPlanJSON(c, consts.StatusOK, planError("plan "+plan.ID+" concurrent state change"))
		return
	}
	plan, err = s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError(err.Error()))
		return
	}
	s.mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       plan,
		actor:      u,
		verb:       "update",
		method:     "MCP/plan_rejected",
		requestURI: "/mcp/change-plans/" + plan.ID,
		status:     http.StatusOK,
		reqBody: orderedmap.New().
			Put("planId", plan.ID).
			Put("rejecter", u.ID).
			Put("reason", r.Reason),
		respBody: orderedmap.New().Put("planId", plan.ID).Put("status", "REJECTED"),
	})
	// 原版 notifyPlanChanged(plan, "rejected")（McpChangePlanService:210）。
	s.notifyPlanSse(plan, "rejected", nil, nil)
	emitPlanJSON(c, consts.StatusOK, orderedmap.New().
		Put("success", true).
		Put("planId", r.PlanId).
		Put("status", "REJECTED"))
}

// deletePlan 实现 DELETE /api/mcp.kuboard.cn/v4/change-plans/{planId}。
func (s *Services) deletePlan(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerDeletePlanReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}
	plan, err := s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError("plan not found: "+r.PlanId))
		return
	}
	// H1 归属校验（原 :240-241 ⇒ 403 forbidden Map）。
	if plan.UserID != u.ID {
		mcpSseForbiddenPlan(c, r.PlanId)
		return
	}
	// H1 状态门（原 :243-250）：APPLIED 永不可删；其余仅**已过期**可删
	//（status=EXPIRED 或 expires_at 已过）；此前无任何状态门 ⇒ 已执行的
	// 计划也能被物理删除。
	if plan.Status == "APPLIED" {
		emitPlanJSON(c, consts.StatusOK, planError("applied plan "+plan.ID+" cannot be deleted"))
		return
	}
	expired := plan.Status == "EXPIRED" ||
		(plan.ExpiresAt != nil && time.Now().After(*plan.ExpiresAt))
	if !expired {
		emitPlanJSON(c, consts.StatusOK, planError(fmt.Sprintf(
			"plan %s is not expired (status=%s); deletion is only allowed for expired plans",
			plan.ID, plan.Status)))
		return
	}
	if err := s.DB.Where("id = ?", plan.ID).Delete(&db.TableMCPChangePlan{}).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "删除失败: "+err.Error())
		return
	}
	s.mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       plan,
		actor:      u,
		verb:       "delete",
		method:     "MCP/plan_deleted",
		requestURI: "/mcp/change-plans/" + plan.ID,
		status:     http.StatusOK,
		reqBody:    orderedmap.New().Put("planId", plan.ID).Put("operator", u.ID),
		respBody:   orderedmap.New().Put("planId", plan.ID).Put("status", "DELETED"),
	})
	// 原版 notifyPlanChanged(plan, "deleted")（McpChangePlanService:260）。
	s.notifyPlanSse(plan, "deleted", nil, nil)
	emitPlanJSON(c, consts.StatusOK, orderedmap.New().
		Put("success", true).
		Put("planId", r.PlanId).
		Put("status", "DELETED"))
}

// rollbackPlan 实现 POST /api/mcp.kuboard.cn/v4/change-plans/{planId}/rollback。
//
// ISSUE-010 真回滚（对齐原 McpChangePlanService.rollbackPlan）：
//   - 仅 plan owner 可操作（非 owner ⇒ 403 forbidden Map，原
//     McpChangePlanForbiddenHandler 形态）
//   - 仅 PARTIAL_APPLIED / APPLIED 可回滚；否则 {success:false,message:...}
//   - 遍历 steps（seq 序）：status!=APPLIED ⇒ skipped；beforeObj 空 ⇒ warn+skipped；
//     tool!=apply_k8s ⇒ warn+skipped
//   - apply_k8s step：解析 beforeObj ⇒ 剥除元数据七字段+status ⇒ 按 orig URL
//     规则 PUT 回集群（2xx ⇒ step=ROLLED_BACK；>=400 ⇒ "rollback rejected by
//     apiserver"；异常 ⇒ "rollback failed: ..."）
//   - **plan 状态不变**（orig 不改 plan status；ROLLED_BACK 只存在于 StepStatus）
func (s *Services) rollbackPlan(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerRollbackPlanReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}
	plan, err := s.loadPlan(r.PlanId)
	if err != nil {
		emitPlanJSON(c, consts.StatusOK, planError("plan not found: "+r.PlanId))
		return
	}
	if plan.UserID != u.ID {
		mcpSseForbiddenPlan(c, r.PlanId)
		return
	}
	if plan.Status != "APPLIED" && plan.Status != "PARTIAL_APPLIED" {
		emitPlanJSON(c, consts.StatusOK, planError(fmt.Sprintf(
			"plan %s cannot be rolled back (current=%s); only PARTIAL_APPLIED / APPLIED",
			r.PlanId, plan.Status)))
		return
	}

	steps, err := s.mcpPlanStepsRows(plan.ID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	rolledBack, failed, skipped := 0, 0, 0
	for i := range steps {
		st := &steps[i]
		if st.Status != "APPLIED" {
			skipped++
			continue
		}
		before := derefStr(st.BeforeObjJSON)
		if strings.TrimSpace(before) == "" {
			logx.Warn(fmt.Sprintf("rollbackPlan: step %s (tool=%s) has no beforeObj snapshot; cannot auto-rollback",
				st.ID, st.ToolName))
			skipped++
			continue
		}
		if st.ToolName != "apply_k8s" {
			logx.Warn(fmt.Sprintf("rollbackPlan: step %s tool=%s not supported for snapshot rollback; skip",
				st.ID, st.ToolName))
			skipped++
			continue
		}

		errMsg := ""
		if ok, httpRejected := planRollbackStep(st, before); ok {
			_ = s.DB.Model(&db.TableMCPChangePlanStep{}).Where("id = ?", st.ID).
				Updates(map[string]any{"status": "ROLLED_BACK", "error_message": ""}).Error
			rolledBack++
			continue
		} else if httpRejected {
			errMsg = "rollback rejected by apiserver"
		} else {
			errMsg = "rollback failed: " + planRollbackLastError
		}
		_ = s.DB.Model(&db.TableMCPChangePlanStep{}).Where("id = ?", st.ID).
			Updates(map[string]any{"status": st.Status, "error_message": errMsg}).Error
		failed++
	}

	plan, _ = s.loadPlan(plan.ID)
	view, err := s.planListView(plan)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	logx.Info(fmt.Sprintf("plan %s rolled back: rolledBack=%d, failed=%d, skipped=%d",
		plan.ID, rolledBack, failed, skipped))
	s.mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       plan,
		actor:      u,
		verb:       "update",
		method:     "MCP/plan_rolled_back",
		requestURI: "/mcp/change-plans/" + plan.ID + "/rollback",
		status: func() int {
			if failed == 0 {
				return http.StatusOK
			}
			return http.StatusInternalServerError
		}(),
		reqBody: orderedmap.New().Put("planId", plan.ID),
		respBody: orderedmap.New().
			Put("planId", plan.ID).
			Put("rolledBack", rolledBack).
			Put("failed", failed).
			Put("skipped", skipped),
	})
	// 原版 notifyPlanChanged(plan, "rolled_back")（McpChangePlanService:328）：
	// plan 头状态不变（ROLLBACK 只落 step），事件 status 即当前状态。
	s.notifyPlanSse(plan, "rolled_back", nil, nil)
	emitPlanJSON(c, consts.StatusOK, orderedmap.New().
		Put("success", true).
		Put("planId", plan.ID).
		Put("status", plan.Status).
		Put("plan", view))
}

// planRollbackLastError 是 rollbackObjectSnapshot 等价路径的最近一次错误文案。
var planRollbackLastError string

// planRollbackStep 对齐原 rollbackObjectSnapshot：把 beforeObj 快照 PUT 回集群。
// 返回 (ok, httpRejected)：ok=恢复成功；httpRejected=apiserver 返回 >=400
// （orig isApplySucceeded 语义对应 "rollback rejected by apiserver"）。
func planRollbackStep(st *db.TableMCPChangePlanStep, before string) (ok, httpRejected bool) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(before), &obj); err != nil {
		planRollbackLastError = "failed to parse beforeObj JSON: " + err.Error()
		return false, false
	}

	clusterID := derefStr(st.ClusterID)
	if clusterID == "" {
		planRollbackLastError = "step " + st.ID + " has no clusterId"
		return false, false
	}
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		planRollbackLastError = "beforeObj has no metadata.name"
		return false, false
	}
	name, _ := meta["name"].(string)
	if name == "" {
		planRollbackLastError = "beforeObj has no metadata.name"
		return false, false
	}

	args := map[string]any{}
	if st.ArgsJSON != nil && *st.ArgsJSON != "" {
		_ = json.Unmarshal([]byte(*st.ArgsJSON), &args)
	}
	apiGroup, _ := args["apiGroup"].(string)
	resource, _ := args["resource"].(string)
	if resource == "" {
		planRollbackLastError = "step " + st.ID + " has no resource"
		return false, false
	}
	apiVersion, _ := obj["apiVersion"].(string)

	// orig URL 规则：apiGroup 空 ⇒ /api/v1；apiVersion 非空 ⇒ /apis/{apiVersion}；
	// 否则 /apis/{apiGroup}
	var url string
	if apiGroup == "" {
		url = "/api/v1"
	} else if apiVersion != "" {
		url = "/apis/" + apiVersion
	} else {
		url = "/apis/" + apiGroup
	}
	namespace, _ := meta["namespace"].(string)
	if namespace != "" {
		url += "/namespaces/" + namespace
	}
	url += "/" + resource + "/" + name

	// 剥除服务端字段（orig 同款清单）
	for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink"} {
		delete(meta, k)
	}
	obj["metadata"] = meta
	delete(obj, "status")

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		planRollbackLastError = err.Error()
		return false, false
	}
	body, err := json.Marshal(obj)
	if err != nil {
		planRollbackLastError = "failed to serialize beforeObj for rollback: " + err.Error()
		return false, false
	}
	_, code, err := mcpDo(cl, http.MethodPut, url, body)
	if err != nil {
		planRollbackLastError = err.Error()
		return false, false
	}
	if code >= 400 {
		return false, true
	}
	return true, false
}

// mcpPlanAuditSpec 是一条 plan 生命周期审计的入参。
type mcpPlanAuditSpec struct {
	c          *app.RequestContext // 可为 nil（取 remote_ip/X-Request-Id 用）
	plan       *db.TableMCPChangePlan
	actor      *auth.User // 当前操作者；nil ⇒ 落 plan.UserID
	verb       string     // create / update / delete
	method     string     // 如 MCP/plan_approved
	requestURI string
	status     int
	clusterID  string // 步骤主 cluster（原 newBasePlanEntry:1043 取首个非空）
	reqBody    *orderedmap.Map
	respBody   *orderedmap.Map
	respRaw    string // 原文 resp（原 writePlanStepEnvelope 的 apply/dryRun resp）
	// internal ⇒ 恢复 worker 的行：原版 recordPlanRecovered:978-980 把
	// client_kind/user_id/user_name 覆盖为 internal/system/system。
	internal bool
}

// mcpPlanAudit 写一条 plan 生命周期审计行。
//
// 字段口径逐条对齐原 McpAuditAppender.newBasePlanEntry(:1036-1073) +
// writePlanEnvelope(:1121)：
//
//   - app_name=kuboard-server、client_kind='mcp'、scope_type=kuboard、
//     api_group=mcp.kuboard.cn、resource=plans、plan_id/instance=planId
//   - request_id=planId、duration=0、user_agent=<clientName>/<clientVersion>
//   - session_id=agent_session_id 或 "mcp-<uid>"；origin 仅 agent_session_id
//     非空时写（mcp-fb- 前缀 ⇒ fallback，否则 header）
//   - req/resp 走 writePlanEnvelope 后 zlib 压缩（AuditLogDbAppender:42-43）
//
// 写失败仅记日志（原版 persistEntry catch Throwable），绝不影响业务响应。
func (s *Services) mcpPlanAudit(a *mcpPlanAuditSpec) {
	if a == nil || a.plan == nil {
		return
	}
	plan := a.plan
	client := mcpLastClient(plan.UserID)

	userID, userName, source := plan.UserID, plan.UserID, "dao"
	switch {
	case a.internal:
		// 原版 recordPlanRecovered:978-980：client_kind=internal、user=system
		userID, userName = "system", "system"
	case a.actor != nil && a.actor.ID != "":
		userID = a.actor.ID
		userName = a.actor.Username
		if a.actor.Source != "" {
			source = a.actor.Source
		}
	}

	sessionID := derefStr(plan.AgentSessionID)
	sessionOrigin := ""
	if sessionID == "" {
		sessionID = "mcp-" + plan.UserID
	} else if strings.HasPrefix(sessionID, "mcp-fb-") {
		sessionOrigin = "fallback"
	} else {
		sessionOrigin = "header"
	}

	status := a.status
	now := time.Now()
	var dur int64
	entry := &db.TableAuditEvent{
		ID:            authNextUid(),
		RequestID:     plan.ID,
		AppName:       "kuboard-server",
		HostName:      strPtr(auditHostName),
		ScopeType:     strPtr("kuboard"),
		APIGroup:      strPtr("mcp.kuboard.cn"),
		Resource:      strPtr("plans"),
		Verb:          strPtr(a.verb),
		Method:        strPtr(a.method),
		RequestURI:    strPtr(a.requestURI),
		Status:        &status,
		UserID:        strPtr(userID),
		UserName:      strPtr(userName),
		UserSource:    strPtr(source),
		ClientKind:    strPtr(map[bool]string{true: "internal", false: "mcp"}[a.internal]),
		ClientName:    strPtr(client.name),
		ClientVersion: strPtr(client.version),
		UserAgent:     strPtr(client.name + "/" + client.version),
		SessionID:     strPtr(sessionID),
		Instance:      strPtr(plan.ID),
		PlanID:        strPtr(plan.ID),
		ReqTime:       &now,
		RespTime:      &now,
		Duration:      &dur,
	}
	if sessionOrigin != "" {
		entry.SessionIDOrigi = strPtr(sessionOrigin)
	}
	if a.clusterID != "" {
		entry.ClusterID = strPtr(a.clusterID)
	}
	if a.c != nil {
		entry.RemoteIP = strPtr(auditRemoteIP(a.c))
		if rid := strings.TrimSpace(string(a.c.GetHeader("X-Request-Id"))); rid != "" {
			entry.RequestID = rid
		}
	}
	if a.reqBody != nil {
		entry.ReqBody = zlibCompress([]byte(mcpPlanJSON(a.reqBody)))
	}
	switch {
	case a.respRaw != "":
		entry.RespBody = zlibCompress([]byte(mcpTruncateAudit(a.respRaw, 65536, "respBody")))
	case a.respBody != nil:
		entry.RespBody = zlibCompress([]byte(mcpPlanJSON(a.respBody)))
	}
	s.mcpAuditWrite(entry, a.method)
}

// mcpSseForbiddenPlan 渲染 plan 域的 403 forbidden Map（无信封，原
// McpChangePlanForbiddenHandler 形态）。
func mcpSseForbiddenPlan(c *app.RequestContext, planID string) {
	emitPlanJSON(c, http.StatusForbidden, orderedmap.New().
		Put("error", "forbidden").
		Put("reason", "only the plan owner can operate on this plan").
		Put("planId", planID))
}

// loadPlan 按 ID 取变更计划。
func (s *Services) loadPlan(planID string) (*db.TableMCPChangePlan, error) {
	var plan db.TableMCPChangePlan
	if err := s.DB.Where("id = ?", planID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errPlanNotFound
		}
		return nil, err
	}
	return &plan, nil
}

// errPlanNotFound 表示计划不存在。
var errPlanNotFound = &planNotFoundError{}

type planNotFoundError struct{}

func (e *planNotFoundError) Error() string { return "plan not found" }

// planListView 构造列表视图（对齐原 toPlanView(plan, false)）。
func (s *Services) planListView(plan *db.TableMCPChangePlan) (*orderedmap.Map, error) {
	steps, err := s.planSteps(plan.ID)
	if err != nil {
		return nil, err
	}
	return planViewWithSteps(plan, steps), nil
}

// planViewWithSteps 用**已构造好的步骤视图**拼列表视图。
//
// 列表页（ListChangePlansCore）一页 N 条计划此前逐条调 planListView ⇒ 每条一次
// planSteps 查询（N+1）。现在由调用方一次取回全部步骤行、逐条构造视图，
// 视图字段与字段序与逐条路径完全一致。
func planViewWithSteps(plan *db.TableMCPChangePlan, steps []*orderedmap.Map) *orderedmap.Map {
	return orderedmap.New().
		Put("planId", plan.ID).
		Put("userId", plan.UserID).
		Put("clientName", derefStr(plan.ClientName)).
		Put("description", plan.Description).
		Put("steps", steps).
		Put("status", plan.Status).
		Put("dangerLevel", derefStr(plan.DangerLevel)).
		Put("createdAt", formatTime(plan.CreateTime)).
		Put("expiresAt", formatTimePtr(plan.ExpiresAt)).
		Put("approvedAt", formatTimePtr(plan.ApprovedAt))
}

// planDetailView 构造详情视图（含 approvalToken）。
func (s *Services) planDetailView(plan *db.TableMCPChangePlan) (*orderedmap.Map, error) {
	view, err := s.planListView(plan)
	if err != nil {
		return nil, err
	}
	return view.Put("approvalToken", derefStr(plan.ApprovalToken)), nil
}

// planSteps 构造 plan 的步骤列表。
func (s *Services) planSteps(planID string) ([]*orderedmap.Map, error) {
	rows, err := s.planStepsByPlanIDs([]string{planID})
	if err != nil {
		return nil, err
	}
	return planStepsFromRows(rows[planID])
}

// planStepsByPlanIDs 批量取多个计划的步骤行（**一次查询**，按 plan_id 归组）。
//
// 变更计划列表页此前是「每条计划各查一次步骤表」⇒ 一页 N 条 = N 次查询（默认
// pageSize=20 ⇒ 20 次）。这里用 IN 一次取回、内存按 plan_id 分组，查询数从 N 降到 1。
// 口径不变：WHERE plan_id IN (...)，组内 seq 升序（同 seq 再按主键 id 升序以保证
// 分页/重放确定性；原单计划查询只有 seq ASC，同 seq 的次序本就未定义）。
func (s *Services) planStepsByPlanIDs(planIDs []string) (map[string][]db.TableMCPChangePlanStep, error) {
	out := make(map[string][]db.TableMCPChangePlanStep, len(planIDs))
	if len(planIDs) == 0 {
		return out, nil
	}
	var rows []db.TableMCPChangePlanStep
	if err := s.DB.Where("plan_id IN ?", planIDs).
		Order("seq ASC").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		out[rows[i].PlanID] = append(out[rows[i].PlanID], rows[i])
	}
	return out, nil
}

// planStepsFromRows 把步骤行转成视图列表（校验与字段序同原 planSteps 实现）。
func planStepsFromRows(rows []db.TableMCPChangePlanStep) ([]*orderedmap.Map, error) {
	out := make([]*orderedmap.Map, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		// 原版 toStepModel（McpChangePlanRegistry.java:435/438）把 entity 的
		// Integer 字段拆箱进 builder 的 int 字段：字段为 null ⇒ JVM 抛
		// NullPointerException ⇒ 500（ISSUE-058，2026-11-23 对原版活体实测，
		// 列表接口对脏数据 dry_run_status_code=NULL 返回的文案逐字如下）。
		// 求值次序与原版 builder 链一致：先 dryRunStatusCode 后 applyStatusCode；
		// 非空路径完全不受影响（正常数据仍 200）。
		if r.DryRunStatusCode == nil {
			return nil, errors.New(`Cannot invoke "java.lang.Integer.intValue()" because the return value of "cn.kuboard.mcp.plan.entity.McpChangePlanStepEntity.getDryRunStatusCode()" is null`)
		}
		if r.ApplyStatusCode == nil {
			return nil, errors.New(`Cannot invoke "java.lang.Integer.intValue()" because the return value of "cn.kuboard.mcp.plan.entity.McpChangePlanStepEntity.getApplyStatusCode()" is null`)
		}
		args := map[string]any{}
		if r.ArgsJSON != nil && *r.ArgsJSON != "" {
			_ = json.Unmarshal([]byte(*r.ArgsJSON), &args)
		}
		out = append(out, orderedmap.New().
			Put("stepId", r.ID).
			Put("toolName", r.ToolName).
			Put("description", r.Description).
			Put("args", args).
			Put("beforeObj", derefStr(r.BeforeObjJSON)).
			Put("afterObj", derefStr(r.AfterObjJSON)).
			Put("clusterId", derefStr(r.ClusterID)).
			Put("namespace", derefStr(r.Namespace)).
			Put("resource", derefStr(r.Resource)).
			Put("dangerLevel", derefStr(r.DangerLevel)).
			Put("approved", r.Approved).
			Put("status", r.Status).
			Put("dryRunStatusCode", int32(derefInt(r.DryRunStatusCode))).
			Put("dryRunRespBody", derefStr(r.DryRunRespBody)).
			Put("dryRunUnsupported", r.DryRunUnsupported).
			Put("applyStatusCode", int32(derefInt(r.ApplyStatusCode))).
			Put("applyRespBody", derefStr(r.ApplyRespBody)).
			Put("errorMessage", derefStr(r.ErrorMessage)))
	}
	return out, nil
}

// newApprovalToken 生成审批令牌。
func newApprovalToken() string {
	return fmtRandomToken(24)
}
