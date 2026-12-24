package service

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// MCP plan 审批流工具（对应原版 cn.kuboard.mcp.tool.PlanToolset）。
//
// 实测形态（对原版 19080 逐条打）：
//   - create_plan ⇒ {"planId","status","description","createdAt","expiresAt","stepCount"}
//     （planId 是 9 位小写串；createdAt/expiresAt 是**毫秒**精度 ISO-8601 UTC；
//     TTL = 30min ⇒ expiresAt = createdAt + 30min）；
//   - append_step_to_plan ⇒ 先做 dry-run 预检：
//     预检失败 ⇒ {"accepted":false,"reason","dryRunStatusCode","dryRunSummary"}；
//     预检通过 ⇒ {"accepted":true,"planId","stepId","status","dryRunStatusCode",
//     "dryRunUnsupported","dryRunSummary","stepCount"}；
//   - finalize_plan ⇒ 无步骤时 isError=true，文案 "plan <id> has no steps; cannot finalize"；
//   - get_plan_approve_status ⇒ {"planId","status","description","approvalToken",
//     "approvedCount","skippedCount","totalCount","steps":[…]}；
//   - apply_plan ⇒ token 不匹配时 isError=true，文案 "invalid approval token"。
//
// plan 工具返回的是**裸 JSON 文本**（不是 KuboardMcpResult 信封）—— 与原版一致。
const (
	// planDefaultTTL 是 CREATED 态 plan 的存活时间（原版 DEFAULT_TTL = 30min）。
	planDefaultTTL = 30 * time.Minute
	// planApprovedTTL 是审批通过后的存活时间（原版 APPROVED_TTL = 15min）。
	planApprovedTTL = 15 * time.Minute
	// planMaxPerUser 每用户最多活动 plan 数（原版 MAX_PLANS_PER_USER = 50）。
	planMaxPerUser = 50
)

// planStepAllowedTools 是 append_step_to_plan 的子工具白名单（原版 ALLOWED_STEP_TOOLS）。
//
// 上游 PlanToolset.java:54 ——
//
//	private static final Set<String> ALLOWED_STEP_TOOLS = WriteToolRegistry.WRITE_TOOLS;
//
// ⇒ 白名单**恒等于写工具集合**，v4.3.7.1 起是 **10 个**
// （WriteToolRegistry.java:6-17，比 v4.3.3.0 多 exec_pod_change）。
//
// 越权提示文案用 Java Set.toString() 形态：
//
//	tool 'list_clusters' is not allowed for append_step_to_plan; allowed: [...]
//
// ⚠️ 文案里的**顺序**不是稳定值：上游用 Set.of(...)（ImmutableCollections.SetN），
//
//	其迭代顺序由 JVM 的 SALT 决定，**每次进程启动都不同**（实测同一 jar 连跑
//	8 次得到 8 种顺序）。故复刻侧固定一份确定性顺序，集合成员与上游逐项一致。
var planStepAllowedTools = map[string]bool{
	"apply_k8s":             true,
	"patch_k8s":             true,
	"delete_k8s":            true,
	"delete_k8s_collection": true,
	"drain_node":            true,
	"evict_pod":             true,
	"scale_workload":        true,
	"rollback_workload":     true,
	"restart_workload":      true,
	"exec_pod_change":       true,
}

// planStepAllowedOrder 是原版提示文案里的白名单顺序（上游非确定 ⇒ 此处取固定顺序）。
var planStepAllowedOrder = []string{
	"apply_k8s", "delete_k8s_collection", "patch_k8s", "evict_pod",
	"rollback_workload", "scale_workload", "delete_k8s", "restart_workload", "drain_node",
	"exec_pod_change",
}

func init() {
	RegisterMCPHandler("create_plan", mcpCreatePlan)
	RegisterMCPHandler("append_step_to_plan", mcpAppendStepToPlan)
	RegisterMCPHandler("finalize_plan", mcpFinalizePlan)
	RegisterMCPHandler("get_plan_approve_status", mcpGetPlanApproveStatus)
	RegisterMCPHandler("apply_plan", mcpApplyPlan)
}

// mcpPlanText 把裸 JSON 文本包成 MCP content（isError=false）。
func mcpPlanText(text string) *orderedmap.Map {
	t := orderedmap.New()
	t.Put("type", "text")
	t.Put("text", text)
	out := orderedmap.New()
	out.Put("content", []any{t})
	out.Put("isError", false)
	return out
}

// mcpPlanErrorText 包成 isError=true 的 content。
func mcpPlanErrorText(text string) *orderedmap.Map {
	t := orderedmap.New()
	t.Put("type", "text")
	t.Put("text", text)
	out := orderedmap.New()
	out.Put("content", []any{t})
	out.Put("isError", true)
	return out
}

// mcpPlanJSON 把有序 map 序列化成 JSON 文本。
func mcpPlanJSON(m *orderedmap.Map) string {
	b, err := mcp.Marshal(m)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// mcpShortUID 生成 12 位小写短 uid（对应原版 KbUid.generateShortUid；
// 实测原版 planId 形如 "9zoujfh8oikg" —— 12 位）。
func mcpShortUID() string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	out := make([]byte, 12)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			out[i] = alphabet[i%len(alphabet)]
			continue
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out)
}

// mcpMillisISO 输出毫秒精度 ISO-8601 UTC（对应 Java Date.toInstant().toString()）。
func mcpMillisISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// mcpPlanStepsRows 载入 plan 的步骤行（DB 原始行，供 plan 流读写状态）。
func (s *Services) mcpPlanStepsRows(planID string) ([]db.TableMCPChangePlanStep, error) {
	var rows []db.TableMCPChangePlanStep
	if err := s.DB.Where("plan_id = ?", planID).Order("seq ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// mcpPlanStepsRowsTx 同 mcpPlanStepsRows，但在事务里读（append 的原子回写用）。
func mcpPlanStepsRowsTx(tx *gorm.DB, planID string) ([]db.TableMCPChangePlanStep, error) {
	var rows []db.TableMCPChangePlanStep
	if err := tx.Where("plan_id = ?", planID).Order("seq ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// mcpPlanMaxDangerLevel 对齐原 McpChangePlanService.maxDangerLevel(:744-755)：
// LOW 起步，按 LOW<MEDIUM<HIGH 序取步骤最大值（步骤缺省 MEDIUM ⇒ 计划至少 MEDIUM）。
func mcpPlanMaxDangerLevel(steps []db.TableMCPChangePlanStep) string {
	ord := map[string]int{"LOW": 0, "MEDIUM": 1, "HIGH": 2}
	maxName, maxOrd := "LOW", 0
	for i := range steps {
		if o, ok := ord[derefStr(steps[i].DangerLevel)]; ok && o > maxOrd {
			maxName, maxOrd = derefStr(steps[i].DangerLevel), o
		}
	}
	return maxName
}

// mcpResolveAgentSessionID 对齐原 PlanToolset.resolveSessionId + 过滤器的
// mcpSessionId 属性：Mcp-Session-Id 头非空 ⇒ 用头；否则回落原
// McpAuthenticationFilter.fallbackSessionId(:65-84)——
// "mcp-fb-" + SHA-1hex(userId|clientName|UTC日期)（clientName 缺省 unknown）。
func mcpResolveAgentSessionID(c *app.RequestContext, userID string) string {
	if h := strings.TrimSpace(string(c.GetHeader("Mcp-Session-Id"))); h != "" {
		return h
	}
	raw := userID + "|unknown|" + time.Now().UTC().Format("2006-01-02")
	sum := sha1.Sum([]byte(raw)) //nolint:gosec // 与原版同款指纹算法，非安全用途
	return "mcp-fb-" + hex.EncodeToString(sum[:])
}

// mcpPlanForbiddenMsg 对齐原 McpChangePlanForbiddenException(:6-8) 的 message 形态。
func mcpPlanForbiddenMsg(operation string, plan *db.TableMCPChangePlan, user *auth.User) string {
	return "only the plan owner can " + operation + " this plan (planId=" + plan.ID +
		", owner=" + plan.UserID + ", current=" + user.ID + ")"
}

// mcpPlanStepVerb 对齐原 McpAuditAppender.stepVerb(:1000-1034) 的工具→动词映射。
func mcpPlanStepVerb(tool string) string {
	switch tool {
	case "delete_k8s", "delete_k8s_collection":
		return "delete"
	case "evict_pod":
		return "create"
	default:
		return "update"
	}
}

// ---------- create_plan ----------

// mcpCreatePlan 实现 create_plan：建一个空的 CREATED 态 plan。
func mcpCreatePlan(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	description := mcpArg(args, "description")
	if description == "" {
		return mcpPlanErrorText("description is required"), nil
	}
	// taskId / taskTitle：上游 create_plan 的第二、第三个参数
	//（PlanToolset.java:110-112）。
	//   · taskId 落库到 kb_mcp_change_plan.client_task_id —— 「这次变更属于哪个
	//     对话 / 任务」的标识；apply 时必须带同一个 taskId（亲和性校验，
	//     McpChangePlanService.checkTaskAffinity :918-930）。
	//   · taskTitle 给审批页按任务分组展示。
	taskID, err := planNormalizeTaskID(mcpArg(args, "taskId"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}
	taskTitle, err := planNormalizeTaskTitle(mcpArg(args, "taskTitle"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}

	// 每用户活动 plan 上限
	var active int64
	_ = Current().DB.Model(&db.TableMCPChangePlan{}).
		Where("user_id = ? AND status IN ?", user.ID, []string{"CREATED", "PENDING", "APPROVED"}).
		Count(&active).Error
	if active >= planMaxPerUser {
		return mcpPlanErrorText(fmt.Sprintf(
			"too many active plans (max %d)", planMaxPerUser)), nil
	}

	now := time.Now()
	// L3（原 createEmptyPlan :52-56 三件套）：sessionId + clientName 此前不写
	// ⇒ 列表按 clientName 过滤永远筛不到、审计缺 client 维度。
	clientName := mcpLastClient(user.ID).name
	plan := db.TableMCPChangePlan{
		ID:             mcpShortUID(),
		UserID:         user.ID,
		AgentSessionID: new(mcpResolveAgentSessionID(c, user.ID)),
		ClientName:     new(clientName),
		Description:    description,
		Status:         "CREATED",
		CreateTime:     now,
		ExpiresAt:      new(now.Add(planDefaultTTL)),
	}
	if taskID != "" {
		plan.ClientTaskID = &taskID
	}
	if taskTitle != "" {
		plan.TaskTitle = &taskTitle
	}
	if err := Current().DB.Create(&plan).Error; err != nil {
		return mcpPlanErrorText("failed to create plan: " + err.Error()), nil
	}
	Current().mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       &plan,
		actor:      user,
		verb:       "create",
		method:     "MCP/plan_created",
		requestURI: "/mcp/change-plans/" + plan.ID,
		status:     http.StatusOK,
		reqBody: orderedmap.New().
			Put("planId", plan.ID).
			Put("description", plan.Description).
			Put("agentSessionId", derefStr(plan.AgentSessionID)).
			Put("stepCount", 0),
		respBody: orderedmap.New().Put("planId", plan.ID).Put("status", plan.Status),
	})
	// 原版 notifyPlanChanged(plan, "created")（McpChangePlanService:62，
	// metrics 之后、return 之前）：SSE 旁路推送，失败不影响创建响应。
	Current().notifyPlanSse(&plan, "created", nil, nil)

	out := orderedmap.New()
	out.Put("planId", plan.ID)
	out.Put("status", plan.Status)
	out.Put("description", plan.Description)
	// taskId / taskTitle 仅在非空时回显（对齐上游 PlanToolset.java:122-128）。
	if taskID != "" {
		out.Put("taskId", taskID)
	}
	if taskTitle != "" {
		out.Put("taskTitle", taskTitle)
	}
	out.Put("createdAt", mcpMillisISO(plan.CreateTime))
	out.Put("expiresAt", mcpMillisISO(*plan.ExpiresAt))
	out.Put("stepCount", 0)
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// ---------- append_step_to_plan ----------

// mcpAppendStepToPlan 实现 append_step_to_plan：先 dry-run 预检，通过才入库。
func mcpAppendStepToPlan(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	planID := mcpArg(args, "planId")
	toolName := mcpArg(args, "tool")
	description := mcpArg(args, "description")
	stepArgs, _ := args["args"].(map[string]any)
	if stepArgs == nil {
		stepArgs = map[string]any{}
	}

	if toolName == "" {
		return mcpPlanErrorText("tool is required"), nil
	}
	if !planStepAllowedTools[toolName] {
		return mcpPlanErrorText(fmt.Sprintf(
			"tool '%s' is not allowed for append_step_to_plan; allowed: %s",
			toolName, mcpAllowedToolsText())), nil
	}

	plan, err := Current().loadPlan(planID)
	if err != nil {
		return mcpPlanErrorText("plan not found: " + planID), nil
	}
	if plan.UserID != user.ID {
		return mcpPlanErrorText("plan " + planID + " belongs to another user"), nil
	}
	if plan.Status != "CREATED" {
		return mcpPlanErrorText(fmt.Sprintf(
			"plan %s is not CREATED (current=%s)", planID, plan.Status)), nil
	}

	// dry-run 预检（写入用 dryRun=true 调用子工具）
	dryArgs := map[string]any{}
	maps.Copy(dryArgs, stepArgs)
	dryArgs["dryRun"] = true
	handler, ok := mcpHandlers[toolName]
	if !ok {
		return mcpPlanErrorText("tool not found: " + toolName), nil
	}
	dryContent, herr := handler(c, user, dryArgs)
	if herr != nil {
		return mcpPlanErrorText("append_step_to_plan failed: " + herr.Error()), nil
	}
	dryText := mcpContentText(dryContent)
	dryOK := !strings.Contains(dryText, "\"success\":false")

	if !dryOK {
		// 预检失败 ⇒ 不入库
		out := orderedmap.New()
		out.Put("accepted", false)
		out.Put("reason", fmt.Sprintf("dryRun failed for tool %s (statusCode=200)", toolName))
		out.Put("dryRunStatusCode", 200)
		out.Put("dryRunSummary", dryText)
		return mcpPlanText(mcpPlanJSON(out)), nil
	}

	// 入库 step（L3：step.danger_level 此前不写 ⇒ 审批 UI 的危险等级恒空；
	// 对齐原 appendStepToPlan :84——缺省 MEDIUM）
	steps, _ := Current().mcpPlanStepsRows(planID)
	stepID := mcpShortUID()
	argsJSON, _ := json.Marshal(stepArgs)
	// 两个状态码建步即写 0：对齐原 toStepEntity（McpChangePlanRegistry.java:482/485）
	// ——原版模型字段是 primitive int，建步落库即 0（非 null）。复刻此前不写 ⇒
	// NULL，而 planSteps 对 NULL 按原版语义拆箱 500（ISSUE-058③）⇒ 不补 0 的话
	// 正常计划的列表/审批会被打成 500（原版正常路径是 200）。
	step := db.TableMCPChangePlanStep{
		ID:               stepID,
		PlanID:           planID,
		Seq:              len(steps) + 1,
		ToolName:         toolName,
		Description:      description,
		Approved:         true,
		Status:           "PENDING",
		DangerLevel:      new("MEDIUM"),
		ArgsJSON:         new(string(argsJSON)),
		DryRunStatusCode: new(0),
		ApplyStatusCode:  new(0),
	}
	if v, ok := stepArgs["clusterId"].(string); ok {
		step.ClusterID = new(v)
	}
	if v, ok := stepArgs["namespace"].(string); ok {
		step.Namespace = new(v)
	}
	if v, ok := stepArgs["resource"].(string); ok {
		step.Resource = new(v)
	}
	// step 入库 + plan.danger_level 回写同一事务（原方法 @Transactional +
	// :91-93 maxDangerLevel → updateDangerLevelIfCreated 的状态门）。
	if err := Current().DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&step).Error; err != nil {
			return err
		}
		all, err := mcpPlanStepsRowsTx(tx, planID)
		if err != nil {
			return err
		}
		res := tx.Model(&db.TableMCPChangePlan{}).
			Where("id = ? AND status = ?", planID, "CREATED").
			Updates(map[string]any{"danger_level": mcpPlanMaxDangerLevel(all)})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errors.New("plan " + planID + " concurrent state change; step rollback")
		}
		return nil
	}); err != nil {
		return mcpPlanErrorText("append_step_to_plan failed: " + err.Error()), nil
	}
	if fresh, err := Current().loadPlan(planID); err == nil {
		plan = fresh
	}
	Current().mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       plan,
		actor:      user,
		verb:       "create",
		method:     "MCP/plan_step_accepted",
		requestURI: "/mcp/change-plans/" + planID + "/steps/" + stepID,
		status:     http.StatusOK,
		clusterID:  derefStr(step.ClusterID),
		reqBody: orderedmap.New().
			Put("stepId", stepID).
			Put("toolName", toolName).
			Put("args", stepArgs).
			Put("dangerLevel", derefStr(step.DangerLevel)).
			Put("planId", planID).
			Put("planStepId", stepID),
		respRaw: dryText,
	})
	// 原版 notifyPlanChanged(plan, "step_accepted")（McpChangePlanService:103）。
	Current().notifyPlanSse(plan, "step_accepted", nil, nil)

	out := orderedmap.New()
	out.Put("accepted", true)
	out.Put("planId", planID)
	out.Put("stepId", stepID)
	out.Put("status", step.Status)
	out.Put("dryRunStatusCode", 200)
	out.Put("dryRunUnsupported", false)
	out.Put("dryRunSummary", dryText)
	out.Put("stepCount", len(steps)+1)
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// mcpAllowedToolsText 输出白名单文案（Java Set.toString() 形态）。
func mcpAllowedToolsText() string {
	return "[" + strings.Join(planStepAllowedOrder, ", ") + "]"
}

// mcpContentText 从 content 结构里取 text 字段。
func mcpContentText(content *orderedmap.Map) string {
	items, ok := content.Get("content")
	if !ok {
		return ""
	}
	list, ok := items.([]any)
	if !ok || len(list) == 0 {
		return ""
	}
	item, ok := list[0].(*orderedmap.Map)
	if !ok {
		return ""
	}
	t, _ := item.Get("text")
	s, _ := t.(string)
	return s
}

// ---------- finalize_plan ----------

// mcpFinalizePlan 实现 finalize_plan：CREATED → PENDING（原子）。
func mcpFinalizePlan(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	planID := mcpArg(args, "planId")
	plan, err := Current().loadPlan(planID)
	if err != nil {
		return mcpPlanErrorText("plan not found: " + planID), nil
	}
	if plan.UserID != user.ID {
		return mcpPlanErrorText("plan " + planID + " belongs to another user"), nil
	}
	if plan.Status != "CREATED" {
		return mcpPlanErrorText(fmt.Sprintf(
			"plan %s is not CREATED (current=%s)", planID, plan.Status)), nil
	}

	steps, _ := Current().mcpPlanStepsRows(planID)
	if len(steps) == 0 {
		return mcpPlanErrorText("plan " + planID + " has no steps; cannot finalize"), nil
	}

	res := Current().DB.Model(&db.TableMCPChangePlan{}).
		Where("id = ? AND status = ?", planID, "CREATED").
		Updates(map[string]any{"status": "PENDING"})
	if res.Error != nil {
		return mcpPlanErrorText("finalize failed: " + res.Error.Error()), nil
	}
	if res.RowsAffected == 0 {
		return mcpPlanErrorText(fmt.Sprintf("plan %s is not CREATED", planID)), nil
	}
	Current().mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       plan,
		actor:      user,
		verb:       "update",
		method:     "MCP/plan_finalized",
		requestURI: "/mcp/change-plans/" + planID,
		status:     http.StatusOK,
		clusterID:  mcpPlanPrimaryCluster(steps),
		reqBody:    orderedmap.New().Put("planId", planID).Put("stepCount", len(steps)),
		respBody:   orderedmap.New().Put("planId", planID).Put("status", "PENDING"),
	})
	// 原版 notifyPlanChanged(plan, "finalized")（McpChangePlanService:129）：
	// 事件 status=PENDING —— 库已写、本地头状态随 CAS 同步。
	plan.Status = "PENDING"
	Current().notifyPlanSse(plan, "finalized", nil, nil)

	out := orderedmap.New()
	out.Put("planId", planID)
	out.Put("status", "PENDING")
	out.Put("stepCount", len(steps))
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// ---------- get_plan_approve_status ----------

// mcpGetPlanApproveStatus 实现 get_plan_approve_status：返回每个 step 的审批结果。
func mcpGetPlanApproveStatus(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	planID := mcpArg(args, "planId")
	plan, err := Current().loadPlan(planID)
	if err != nil {
		return mcpPlanErrorText("plan not found: " + planID), nil
	}
	// H2 归属校验（原 getApproveStatus :269-271 ⇒ Forbidden）：
	// 此前无归属校验 ⇒ 任何登录用户都能读别人的计划（含 approvalToken，
	// 结合 :381 明文回 token ⇒ 可窃取他人计划的执行令牌）。
	// ⚠️ 原版**对 owner 仍回传 approvalToken**（PlanToolset:212），只挡非 owner——
	// 因此这里补 403 而不是剥 token。
	if plan.UserID != user.ID {
		return mcpPlanErrorText(mcpPlanForbiddenMsg("get_approve_status", plan, user)), nil
	}

	steps, _ := Current().mcpPlanStepsRows(planID)
	approved, skipped := 0, 0
	stepViews := make([]any, 0, len(steps))
	for _, st := range steps {
		// 计数口径对齐原 PlanToolset:200-204：approved 计 approvedCount；
		// 仅 status=SKIPPED 的未批步骤计 skippedCount。
		if st.Approved {
			approved++
		} else if st.Status == "SKIPPED" {
			skipped++
		}
		item := orderedmap.New()
		item.Put("stepId", st.ID)
		item.Put("seq", st.Seq)
		item.Put("tool", st.ToolName)
		item.Put("description", st.Description)
		item.Put("status", st.Status)
		item.Put("approved", st.Approved)
		stepViews = append(stepViews, item)
	}

	out := orderedmap.New()
	out.Put("planId", planID)
	out.Put("status", plan.Status)
	out.Put("description", plan.Description)
	// #114：门关时不回传 approvalToken（上游 :360 写 null；门开且有 token 才回原文）。
	if planEventAutoContinueEnabled() && plan.ApprovalToken != nil && *plan.ApprovalToken != "" {
		out.Put("approvalToken", *plan.ApprovalToken)
	} else {
		out.PutKeep("approvalToken", nil)
	}
	out.Put("approvedCount", approved)
	out.Put("skippedCount", skipped)
	out.Put("totalCount", len(steps))
	out.Put("steps", stepViews)
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// ---------- apply_plan ----------

// mcpApplyPlan 实现 apply_plan：按 seq 依次执行，首败即停。
//
// 终态：全部成功 ⇒ APPLIED；有成功有失败 ⇒ PARTIAL_APPLIED；全失败 ⇒ FAILED。
func mcpApplyPlan(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error) {
	planID := mcpArg(args, "planId")
	approvalToken := mcpArg(args, "approvalToken")
	// taskId：上游 apply_plan 的第三个参数（PlanToolset.java:382），
	// 用于与 plan 的 client_task_id 做亲和性校验（防跨会话误执行）。
	taskID, err := planNormalizeTaskID(mcpArg(args, "taskId"))
	if err != nil {
		return mcpPlanErrorText(err.Error()), nil
	}

	plan, err := Current().loadPlan(planID)
	if err != nil {
		return mcpPlanErrorText("plan not found: " + planID), nil
	}
	if plan.ApprovalToken == nil || *plan.ApprovalToken == "" ||
		approvalToken == "" || *plan.ApprovalToken != approvalToken {
		return mcpPlanErrorText("invalid approval token"), nil
	}
	// H2 归属校验（原 applyPlan :433/:601-603 ⇒ Forbidden）：token 校验在前、
	// 归属在后（原版同序）；此前只查 token 不查 owner ⇒ 拿到他人 approvalToken
	// 的调用者可直接执行别人的变更计划。
	if plan.UserID != user.ID {
		return mcpPlanErrorText(mcpPlanForbiddenMsg("apply", plan, user)), nil
	}
	// taskId 亲和性校验：上游 applyPlan 在「token 归属 + owner」校验之后、
	// 消费 token 之前调用 checkTaskAffinity（McpChangePlanService.java:590）。
	if aerr := planCheckTaskAffinity(plan, taskID, "apply"); aerr != nil {
		return mcpPlanErrorText(aerr.Error()), nil
	}
	if plan.Status != "APPROVED" && plan.Status != "PENDING" {
		return mcpPlanErrorText(fmt.Sprintf(
			"plan %s is not PENDING (current=%s)", planID, plan.Status)), nil
	}

	// 入口 CAS：对齐原版 consumeApprovalToken → markApplyingByToken
	// （McpChangePlanMapper.java：WHERE approval_token=? AND status='APPROVED'
	// AND expires_at > NOW()）。affected==0 ⇒ 干净中止，绝不进 apply 循环。
	now := time.Now()
	marked, casErr := Current().planMarkApplyingCAS(planID, approvalToken, now)
	if casErr != nil {
		return mcpPlanErrorText("apply_plan failed: " + casErr.Error()), nil
	}
	if !marked {
		// 对齐原版 consumeApprovalToken 的空值文案（token 已消费/状态已变/审批过期）
		return mcpPlanErrorText("invalid or already-consumed approval token"), nil
	}

	steps, _ := Current().mcpPlanStepsRows(planID)
	applied, failed, skipped := 0, 0, 0
	stopped := false
	stepViews := make([]any, 0, len(steps))
	// apply_progress（原版 notifyApplyProgress，McpChangePlanService:464/470/494/
	// 546/564/568）：completed = 已落终态的步数，total = 全部步数。
	// 每条路径在该步落库/计数后发一次；发布走异步队列 ⇒ 闭包内先拷贝
	// （不能把循环变量地址递进队列，消费方晚读会与循环写竞态）。
	// 有意差异：原版 CAS 中止路径是一次 countFinalSteps+break，Go 的 stopped
	// 结构逐步跳过 ⇒ 事件逐条发、**终值与原版一致**（ISSUE-046 循环结构所定）。
	total := len(steps)
	completed := 0
	notifyProgress := func() {
		ci, ti := completed, total
		Current().notifyPlanSse(plan, "apply_progress", &ci, &ti)
	}

	// M6：apply 启动审计（原 :446-447 recordPlanApplyStarted，consume 之后）。
	Current().mcpPlanAudit(&mcpPlanAuditSpec{
		c:          c,
		plan:       plan,
		actor:      user,
		verb:       "update",
		method:     "MCP/plan_apply_started",
		requestURI: "/mcp/change-plans/" + planID,
		status:     http.StatusOK,
		clusterID:  mcpPlanPrimaryCluster(steps),
		reqBody:    orderedmap.New().Put("planId", planID),
		respBody:   orderedmap.New().Put("planId", planID).Put("status", "APPLYING"),
	})
	// 本地头状态随入口 CAS（库已写 APPLYING）；原版 notifyPlanChanged(plan,
	// "apply_started")（McpChangePlanService:454，metrics 之后循环之前）。
	plan.Status = "APPLYING"
	Current().notifyPlanSse(plan, "apply_started", nil, nil)

	for i := range steps {
		st := steps[i]
		if stopped {
			_ = Current().DB.Model(&db.TableMCPChangePlanStep{}).
				Where("id = ?", st.ID).
				Updates(map[string]any{"status": "SKIPPED"}).Error
			skipped++
			completed++
			notifyProgress()
			item := orderedmap.New()
			item.Put("stepId", st.ID)
			item.Put("seq", st.Seq)
			item.Put("tool", st.ToolName)
			item.Put("status", "SKIPPED")
			stepViews = append(stepViews, item)
			continue
		}

		// M2：未获批步骤必须跳过（原 :461-464 !step.isApproved() ⇒ skipped++，
		// approve 时已置 SKIPPED，这里兜底补写并计数——此前 apply 循环从不判
		// st.Approved ⇒ 未勾选的危险步骤照样被执行）。
		if !st.Approved {
			if st.Status != "SKIPPED" {
				_ = Current().DB.Model(&db.TableMCPChangePlanStep{}).
					Where("id = ?", st.ID).
					Updates(map[string]any{"status": "SKIPPED"}).Error
			}
			skipped++
			completed++
			notifyProgress()
			item := orderedmap.New()
			item.Put("stepId", st.ID)
			item.Put("seq", st.Seq)
			item.Put("tool", st.ToolName)
			item.Put("status", "SKIPPED")
			stepViews = append(stepViews, item)
			continue
		}
		// 已是终态的步骤不再执行（原 :465 与 :566 的 else 分支 ⇒ skipped++）。
		if st.Status == "APPLIED" || st.Status == "SKIPPED" {
			skipped++
			completed++
			notifyProgress()
			item := orderedmap.New()
			item.Put("stepId", st.ID)
			item.Put("seq", st.Seq)
			item.Put("tool", st.ToolName)
			item.Put("status", st.Status)
			stepViews = append(stepViews, item)
			continue
		}

		// 每步前 header CAS：对齐原版 McpChangePlanService 每步执行前的
		// updateHeaderIfApplying（WHERE id=? AND status='APPLYING'）。
		// CAS 失败 ⇒ 计划已被并发实例/恢复任务带出 APPLYING：当前步记
		// FAILED「concurrent state change...」，后续步由 stopped 分支全部置
		// SKIPPED，本次 apply 干净中止（不再执行任何子工具）。
		casOK, casErr := Current().planStepHeaderCAS(planID, st.ID)
		if casErr != nil {
			return mcpPlanErrorText("apply_plan failed: " + casErr.Error()), nil
		}
		if !casOK {
			// 只改仍非终态的 step，避免覆盖并发方刚写入的 APPLIED/SKIPPED
			_ = Current().DB.Model(&db.TableMCPChangePlanStep{}).
				Where("id = ? AND status IN ?", st.ID, []string{"PENDING", "DRY_RUN_OK"}).
				Updates(map[string]any{
					"status":        "FAILED",
					"error_message": new("concurrent state change: plan is no longer in APPLYING state"),
				}).Error
			failed++
			completed++
			notifyProgress()
			stopped = true
			continue
		}

		stepArgs := map[string]any{}
		if st.ArgsJSON != nil && *st.ArgsJSON != "" {
			_ = json.Unmarshal([]byte(*st.ArgsJSON), &stepArgs)
		}
		stepArgs["dryRun"] = false

		// ISSUE-010：apply 前 GET 对象快照（orig captureObjectSnapshot——
		// 仅 apply_k8s；yaml 解析 name/ns + apiGroup/apiVersion 组 URL；NotFound ⇒ null；
		// 任何异常 ⇒ null 不阻塞 apply）
		var beforeObj, afterObj *string
		if st.ToolName == "apply_k8s" {
			beforeObj = planCaptureObjectSnapshot(&st, stepArgs)
		}

		handler, ok := mcpHandlers[st.ToolName]
		if !ok {
			_ = Current().DB.Model(&db.TableMCPChangePlanStep{}).
				Where("id = ?", st.ID).
				Updates(map[string]any{"status": "FAILED", "error_message": new("tool not implemented")}).Error
			failed++
			completed++
			notifyProgress()
			stopped = true
			continue
		}
		content, herr := handler(c, user, stepArgs)
		text := ""
		if herr == nil {
			text = mcpContentText(content)
		} else {
			text = herr.Error()
		}
		okApply := herr == nil && !strings.Contains(text, "\"success\":false")
		status := "APPLIED"
		errMsg := ""
		if !okApply {
			status = "FAILED"
			errMsg = truncate(text, 1000)
			failed++
			stopped = true
		} else {
			applied++
		}

		if st.ToolName == "apply_k8s" && status == "APPLIED" {
			afterObj = planCaptureObjectSnapshot(&st, stepArgs)
		}

		updates := map[string]any{"status": status, "applied_at": time.Now()}
		updates["before_obj_json"] = beforeObj
		updates["after_obj_json"] = afterObj
		if errMsg != "" {
			updates["error_message"] = new(errMsg)
		}
		_ = Current().DB.Model(&db.TableMCPChangePlanStep{}).
			Where("id = ?", st.ID).Updates(updates).Error

		// M6：每步 apply 结果审计（原 :447/:528-530/:551-553 recordPlanApplyStepResult，
		// 成功 200 / 失败 500）。
		stepAuditStatus := http.StatusInternalServerError
		if status == "APPLIED" {
			stepAuditStatus = http.StatusOK
		}
		Current().mcpPlanAudit(&mcpPlanAuditSpec{
			c:          c,
			plan:       plan,
			actor:      user,
			verb:       mcpPlanStepVerb(st.ToolName),
			method:     "MCP/plan_apply_step",
			requestURI: "/mcp/change-plans/" + planID + "/steps/" + st.ID,
			status:     stepAuditStatus,
			clusterID:  derefStr(st.ClusterID),
			reqBody: orderedmap.New().
				Put("stepId", st.ID).
				Put("toolName", st.ToolName).
				Put("args", stepArgs).
				Put("dangerLevel", derefStr(st.DangerLevel)).
				Put("planId", planID).
				Put("planStepId", st.ID),
			respRaw: truncate(text, 65536),
		})
		completed++
		notifyProgress()

		item := orderedmap.New()
		item.Put("stepId", st.ID)
		item.Put("seq", st.Seq)
		item.Put("tool", st.ToolName)
		item.Put("status", status)
		stepViews = append(stepViews, item)
	}

	finalStatus := "APPLIED"
	switch {
	case failed > 0 && applied > 0:
		finalStatus = "PARTIAL_APPLIED"
	case failed > 0 && applied == 0:
		finalStatus = "FAILED"
	}
	// 收尾 CAS：对齐原版 finalizeIfApplying（WHERE id=? AND status='APPLYING'）。
	// affected==0 ⇒ 并发状态变更：头部**不覆写**、已落库的 step 结果保留，
	// 响应反映库中真实状态（原版此时 return registry.get(planId)）。
	finalized, finErr := Current().planFinalizeCAS(planID, finalStatus, time.Now())
	if finErr != nil {
		logx.Warn("applyPlan: finalize CAS 写入失败 planId=" + planID + ": " + finErr.Error())
	}
	if !finalized {
		logx.Warn(fmt.Sprintf(
			"applyPlan: finalize CAS failed for planId=%s (concurrent state change); applied step results retained, header not overwritten",
			planID))
		if p, e := Current().loadPlan(planID); e == nil {
			finalStatus = p.Status
		}
	} else {
		// M6：apply 收尾审计（原 :589-591 recordPlanApplyFinished，
		// 仅 finalize CAS 命中时写；failed>0 ⇒ status=500）。
		finStatus := http.StatusOK
		if failed > 0 {
			finStatus = http.StatusInternalServerError
		}
		Current().mcpPlanAudit(&mcpPlanAuditSpec{
			c:          c,
			plan:       plan,
			actor:      user,
			verb:       "update",
			method:     "MCP/plan_apply_finished",
			requestURI: "/mcp/change-plans/" + planID,
			status:     finStatus,
			clusterID:  mcpPlanPrimaryCluster(steps),
			reqBody:    orderedmap.New().Put("planId", planID),
			respBody: orderedmap.New().
				Put("planId", planID).
				Put("applied", applied).
				Put("failed", failed).
				Put("skipped", skipped),
		})
		// 原版 notifyPlanChanged(plan, "apply_finished")（McpChangePlanService:597）：
		// 事件 status=最终状态；CAS 未命中分支不发（头部归并发方，事件由对方路径
		// 负责——ISSUE-046 的 CAS 语义所定，记档差异）。
		plan.Status = finalStatus
		Current().notifyPlanSse(plan, "apply_finished", nil, nil)
	}

	out := orderedmap.New()
	out.Put("planId", planID)
	out.Put("status", finalStatus)
	out.Put("appliedCount", applied)
	out.Put("failedCount", failed)
	out.Put("skippedCount", skipped)
	out.Put("steps", stepViews)
	return mcpPlanText(mcpPlanJSON(out)), nil
}

// ---------- apply 三道 CAS（对齐原版 McpChangePlanMapper） ----------

// planMarkApplyingCAS 入口 CAS：对齐 markApplyingByToken——
//
//	UPDATE ... SET status='APPLYING', apply_started_at=?, expires_at=?
//	WHERE id=? AND approval_token=? AND status='APPROVED' AND expires_at > now
//
// 返回 false ⇒ affected==0（token 已被并发消费 / 状态已不是 APPROVED / 审批过期）。
// 注：Go 侧审批 approvePlan 不写 expires_at（原版 approvePending 写 APPROVED_TTL），
// 因此这里保留旧实现「apply 启动时顺延 expires_at=now+15min」的行为，避免长执行
// 中途被过期判定打断；CAS 判定用的是顺延**前**的值，与原版 SQL 一致。
func (s *Services) planMarkApplyingCAS(planID, approvalToken string, now time.Time) (bool, error) {
	res := s.DB.Model(&db.TableMCPChangePlan{}).
		Where("id = ? AND approval_token = ? AND status = ? AND expires_at > ?",
			planID, approvalToken, "APPROVED", now).
		Updates(map[string]any{
			"status":           "APPLYING",
			"apply_started_at": now,
			"expires_at":       now.Add(planApprovedTTL),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// planStepHeaderCAS 每步前 header CAS：对齐 updateHeaderIfApplying 的
// WHERE id=? AND status='APPLYING'。原版写整行头字段（含 currentStepId），
// Go 侧以 current_step_id 作为该步占位写入来触发同一判定。
func (s *Services) planStepHeaderCAS(planID, stepID string) (bool, error) {
	res := s.DB.Model(&db.TableMCPChangePlan{}).
		Where("id = ? AND status = ?", planID, "APPLYING").
		Updates(map[string]any{"current_step_id": stepID})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// planFinalizeCAS 收尾 CAS：对齐 finalizeIfApplying——
//
//	UPDATE ... SET status=?, apply_finished_at=?, current_step_id=NULL
//	WHERE id=? AND status='APPLYING'
//
// 返回 false ⇒ affected==0，调用方不得覆写计划头部。
func (s *Services) planFinalizeCAS(planID, finalStatus string, at time.Time) (bool, error) {
	res := s.DB.Model(&db.TableMCPChangePlan{}).
		Where("id = ? AND status = ?", planID, "APPLYING").
		Updates(map[string]any{
			"status":            finalStatus,
			"apply_finished_at": at,
			"current_step_id":   nil,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// planCaptureObjectSnapshot 对齐原 McpChangePlanService.captureObjectSnapshot：
// 仅 apply_k8s；从 args.yaml 解析 metadata.name/namespace（args.namespace 缺省时
// 回落 yaml 的）；apiGroup 非空但 apiVersion 为空 ⇒ 返回 null（orig 同款早退）；
// URL 组装与 orig 逐字一致；GET 非 200/异常 ⇒ null（NotFound 静默 trace，其余 warn）。
func planCaptureObjectSnapshot(st *db.TableMCPChangePlanStep, args map[string]any) *string {
	clusterID := derefStr(st.ClusterID)
	if clusterID == "" {
		return nil
	}
	yamlBody, _ := args["yaml"].(string)
	if yamlBody == "" {
		return nil
	}
	parsed, err := mcpParseYAMLObject(yamlBody)
	if err != nil || parsed == nil {
		return nil
	}
	meta, _ := parsed["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	yamlNamespace, _ := meta["namespace"].(string)
	if name == "" {
		return nil
	}
	apiGroup, _ := args["apiGroup"].(string)
	resource, _ := args["resource"].(string)
	if resource == "" {
		return nil
	}
	namespace := mcpArg(args, "namespace")
	if namespace == "" {
		namespace = yamlNamespace
	}
	apiVersion, _ := parsed["apiVersion"].(string)

	var url string
	if apiGroup != "" {
		if apiVersion == "" {
			return nil // orig：apiGroup 非空且无 apiVersion ⇒ null
		}
		url = "/apis/" + apiVersion
	} else {
		url = "/api/v1"
	}
	if namespace != "" {
		url += "/namespaces/" + namespace
	}
	url += "/" + resource + "/" + name

	cl, err := mcpClusterClient(clusterID)
	if err != nil {
		logx.Warn("capture object snapshot failed for step " + st.ID + ": " + err.Error())
		return nil
	}
	resp, code, err := mcpDo(cl, http.MethodGet, url, nil)
	if err != nil {
		logx.Warn("capture object snapshot failed for step " + st.ID + ": " + err.Error())
		return nil
	}
	if code == 404 {
		// create 场景：对象不存在（orig NotFound ⇒ trace 静默）
		return nil
	}
	if code != 200 {
		logx.Warn(fmt.Sprintf("capture object snapshot failed for step %s: HTTP %d", st.ID, code))
		return nil
	}
	out := string(resp)
	return &out
}

// ---------- 小工具 ----------
