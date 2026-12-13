package service

// 变更计划「任务分组摘要」（上游 v4.3.7.1 新增端点）。
//
// 上游出处：
//
//	ChangePlanController.java:102-111      taskSummary（GET /api/mcp.kuboard.cn/v4/change-plans/task-summary）
//	McpChangePlanService.java:395-417       taskSummary 聚合
//	McpChangePlanService.java:1083-1160     TaskGroup（add / toView / SUMMARY_ORDER）
//	McpChangePlanService.java:331-381       conflictsByPlan（只保留「更新的那个 plan」的冲突）
//	McpChangePlanService.java:384-392       isLaterThan
//	PlanConflictDetector.java:22-95         detectAll（两两比较共享资源）
//	PlanConflictDetector.java:131-186        objectRef / objectKey / normalize
//	PlanConflictDetector.java:196-210        matchesAny / sharedResources
//	McpChangePlanRegistry.java:506-520      listPlansForSummary（create_time 倒序，limit 200）
//	McpChangePlanRegistry.java:310-334      listActivePlans（create_time 正序，limit 50）
//	McpChangePlanRegistry.java:475-504      listRecentTerminalPlans（近 24h，limit 100）
//	McpChangePlanRegistry.java:348-433      buildPlanListWrapper（status 非法 ⇒ null ⇒ 空列表）
//	PlanStatus.java:4-20                    状态枚举与终态集合
//
// ⚠️ 返回**裸 JSON 数组**（上游签名是 List<Map<String,Object>>）⇒ 不套 KuboardResponse 信封，
// 走 emitPlanJSON（与仓内其它 change-plan 端点同款：安全 6 头 + application/json;charset=UTF-8
// + vary + chunked）。

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gopkg.in/yaml.v3"

	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册任务分组摘要端点。
func init() {
	Register("ChangePlanController.taskSummary", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().taskSummary(ctx, c, req)
	})
}

// planStatusAll 是上游 PlanStatus 的全部取值（PlanStatus.java:4-14）。
var planStatusAll = map[string]bool{
	"CREATED": true, "PENDING": true, "APPROVED": true, "APPLYING": true,
	"PARTIAL_APPLIED": true, "APPLIED": true, "FAILED": true, "REJECTED": true,
	"CANCELED": true, "EXPIRED": true,
}

// planStatusTerminal 是上游 PlanStatus.isTerminal 的终态集合（PlanStatus.java:16-18）。
var planStatusTerminal = map[string]bool{
	"APPLIED": true, "PARTIAL_APPLIED": true, "FAILED": true, "REJECTED": true,
	"CANCELED": true, "EXPIRED": true,
}

// planTaskUngroupedKey 是上游未分组的分组键（McpChangePlanRegistry.java:40）。
const planTaskUngroupedKey = "__ungrouped__"

// planSummaryRow 是摘要聚合用的 plan 投影。
type planSummaryRow struct {
	PlanID       string
	ClientTaskID string
	TaskTitle    string
	ClientName   string
	Description  string
	Status       string
	CreatedAt    time.Time
	ExpiresAt    *time.Time
}

// planTaskGroup 是摘要分组（对齐上游 McpChangePlanService.TaskGroup）。
type planTaskGroup struct {
	taskID          string
	taskTitle       string
	clientName      string
	pendingCount    int
	approvedCount   int
	activeCount     int
	conflictCount   int
	oldestExpiresAt *time.Time
	planIDs         []string
}

// taskSummary 实现 GET /api/mcp.kuboard.cn/v4/change-plans/task-summary。
//
// 上游：resolveUserId() 失败 ⇒ McpChangePlanUnauthenticatedException ⇒ 401 + 无信封
// （与仓内其它 change-plan 端点同款：changePlanUnauthenticated）。
func (s *Services) taskSummary(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*mcp.ChangePlanControllerTaskSummaryReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		changePlanUnauthenticated(c)
		return
	}
	status := ""
	if r != nil {
		status = r.Status
	}
	// 上游：status 不是合法 PlanStatus ⇒ buildPlanListWrapper 返回 null ⇒ 空列表
	// （McpChangePlanRegistry.java:351-358）。
	if status != "" && !planStatusAll[status] {
		emitPlanJSON(c, http.StatusOK, []*orderedmap.Map{})
		return
	}

	rows, err := s.planSummaryRows(u.ID, status)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询变更计划失败")
		return
	}
	conflictFlags, err := s.planConflictFlags(u.ID, rows)
	if err != nil {
		// 上游把冲突检测包在容错里（conflictsByPlan 内部 try/catch）⇒ 冲突数按 0 处理。
		conflictFlags = map[string]bool{}
	}
	groups := summarizePlanTaskGroups(rows, conflictFlags)
	out := make([]*orderedmap.Map, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.toView())
	}
	emitPlanJSON(c, http.StatusOK, out)
}

// planSummaryRows 取当前用户的 plan（对齐上游 listPlansForSummary）。
//
// create_time 倒序 + limit 200；status 非空时按状态过滤。
func (s *Services) planSummaryRows(userID, status string) ([]planSummaryRow, error) {
	q := s.DB.Model(&db.TableMCPChangePlan{}).Where("user_id = ?", userID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var plans []db.TableMCPChangePlan
	// ISSUE-25：排序补唯一 tiebreaker（id ASC）⇒ 全序。
	if err := orderStable(q, "create_time DESC").Limit(200).Find(&plans).Error; err != nil {
		return nil, err
	}
	tasks := s.planTaskColumns(plans)
	out := make([]planSummaryRow, 0, len(plans))
	for i := range plans {
		p := &plans[i]
		row := planSummaryRow{
			PlanID:      p.ID,
			ClientName:  derefStr(p.ClientName),
			Description: p.Description,
			Status:      p.Status,
			CreatedAt:   p.CreateTime,
			ExpiresAt:   p.ExpiresAt,
		}
		if t, ok := tasks[p.ID]; ok {
			row.ClientTaskID = t.clientTaskID
			row.TaskTitle = t.taskTitle
		}
		out = append(out, row)
	}
	return out, nil
}

// planTaskColumnValue 是 kb_mcp_change_plan 的任务归属两列。
type planTaskColumnValue struct {
	clientTaskID string
	taskTitle    string
}

// planTaskColumns 读 client_task_id / task_title（上游 v4.3.5.0 的
// kb_mcp_change_plan_task.sql 才加的两列）。
//
// ⚠️ 复刻端 kb_mcp_change_plan 尚未加这两列 ⇒ 读取失败时**静默降级**为
// 「全部 plan 未声明任务」（所有 plan 归入 taskId=null 的未分组）。
// 上游是**必需列**（分组键就是它），这里是**可选列**：缺失只影响分组粒度，
// 不影响端点可用性。
func (s *Services) planTaskColumns(plans []db.TableMCPChangePlan) map[string]planTaskColumnValue {
	out := map[string]planTaskColumnValue{}
	if len(plans) == 0 {
		return out
	}
	ids := make([]string, 0, len(plans))
	for i := range plans {
		ids = append(ids, plans[i].ID)
	}
	var rows []struct {
		ID           string  `gorm:"column:id"`
		ClientTaskID *string `gorm:"column:client_task_id"`
		TaskTitle    *string `gorm:"column:task_title"`
	}
	err := s.DB.Table("kb_mcp_change_plan").
		Select([]string{"id", "client_task_id", "task_title"}).
		Where("id IN ?", ids).
		Scan(&rows).Error
	if err != nil {
		return out
	}
	for _, r := range rows {
		out[r.ID] = planTaskColumnValue{
			clientTaskID: derefStr(r.ClientTaskID),
			taskTitle:    derefStr(r.TaskTitle),
		}
	}
	return out
}

// summarizePlanTaskGroups 按 clientTaskId 聚合 plan（对齐上游 taskSummary + TaskGroup.add）。
//
//	· 分组键：clientTaskId（空白 ⇒ 上游的 "__ungrouped__"，对外 taskId 为 null）
//	· taskTitle / clientName：取组内**首个**非空值（taskTitle 会被 trim）
//	· pendingCount：status == PENDING 的 plan 数；同时维护最早的 expires_at
//	· approvedCount：status == APPROVED 的 plan 数
//	· activeCount：status 非终态的 plan 数
//	· conflictCount：**有冲突的 plan 数**（不是冲突条数）
//	· planIds：按入组顺序
func summarizePlanTaskGroups(rows []planSummaryRow, conflictFlags map[string]bool) []*planTaskGroup {
	groups := map[string]*planTaskGroup{}
	order := make([]string, 0, len(rows))
	for _, row := range rows {
		key := planTaskGroupKey(row.ClientTaskID)
		g, ok := groups[key]
		if !ok {
			g = &planTaskGroup{taskID: planTaskID(row.ClientTaskID), planIDs: []string{}}
			groups[key] = g
			order = append(order, key)
		}
		g.add(row, conflictFlags[row.PlanID])
	}
	out := make([]*planTaskGroup, 0, len(order))
	for _, key := range order {
		out = append(out, groups[key])
	}
	sortPlanTaskGroups(out)
	return out
}

// planTaskGroupKey 返回分组键（对齐上游 groupKey，McpChangePlanService.java:426-429）。
func planTaskGroupKey(clientTaskID string) string {
	if strings.TrimSpace(clientTaskID) == "" {
		return planTaskUngroupedKey
	}
	return clientTaskID
}

// planTaskID 返回对外的 taskId（未分组 ⇒ 空串；上游是 null，序列化时按 NON_NULL 省略）。
func planTaskID(clientTaskID string) string {
	if strings.TrimSpace(clientTaskID) == "" {
		return ""
	}
	return clientTaskID
}

// add 累加一个 plan 到分组（对齐上游 TaskGroup.add）。
func (g *planTaskGroup) add(row planSummaryRow, hasConflict bool) {
	g.planIDs = append(g.planIDs, row.PlanID)
	if g.taskTitle == "" && strings.TrimSpace(row.TaskTitle) != "" {
		g.taskTitle = strings.TrimSpace(row.TaskTitle)
	}
	if g.clientName == "" && row.ClientName != "" {
		g.clientName = row.ClientName
	}
	if row.Status == "PENDING" {
		g.pendingCount++
		if row.ExpiresAt != nil && (g.oldestExpiresAt == nil || row.ExpiresAt.Before(*g.oldestExpiresAt)) {
			g.oldestExpiresAt = row.ExpiresAt
		}
	}
	if row.Status == "APPROVED" {
		g.approvedCount++
	}
	if !planStatusTerminal[row.Status] {
		g.activeCount++
	}
	if hasConflict {
		g.conflictCount++
	}
}

// sortPlanTaskGroups 对齐上游 TaskGroup.SUMMARY_ORDER（McpChangePlanService.java:1085-1109）：
//
//	① 有待批的分组排前面
//	② 未分组（taskId 为空）排最后
//	③ 最早过期时间升序（空排最后）
//	④ taskId 字典序
func sortPlanTaskGroups(groups []*planTaskGroup) {
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if (a.pendingCount > 0) != (b.pendingCount > 0) {
			// 有待批的排前（上游 Boolean.compare(b>0, a>0) < 0）。
			return a.pendingCount > 0
		}
		if (a.taskID == "") != (b.taskID == "") {
			// 未分组排后（上游 Boolean.compare(a==null, b==null) < 0 ⇒ 有分组者在前）。
			return a.taskID != ""
		}
		switch {
		case a.oldestExpiresAt != nil && b.oldestExpiresAt != nil:
			if !a.oldestExpiresAt.Equal(*b.oldestExpiresAt) {
				return a.oldestExpiresAt.Before(*b.oldestExpiresAt)
			}
		case a.oldestExpiresAt == nil && b.oldestExpiresAt != nil:
			return false
		case a.oldestExpiresAt != nil && b.oldestExpiresAt == nil:
			return true
		}
		return a.taskID < b.taskID
	})
}

// toView 输出分组视图（对齐上游 TaskGroup.toView，McpChangePlanService.java:1145-1159）。
//
// 字段顺序 = 上游 put 顺序；taskId / oldestExpiresAt 为 null 时按 Jackson NON_NULL 省略。
func (g *planTaskGroup) toView() *orderedmap.Map {
	view := orderedmap.New()
	if g.taskID != "" {
		view.Put("taskId", g.taskID)
	}
	view.Put("taskTitle", g.taskTitle).
		Put("clientName", g.clientName).
		Put("pendingCount", g.pendingCount).
		Put("approvedCount", g.approvedCount).
		Put("activeCount", g.activeCount).
		Put("conflictCount", g.conflictCount)
	if g.oldestExpiresAt != nil {
		view.Put("oldestExpiresAt", mcpMillisISO(*g.oldestExpiresAt))
	}
	view.Put("planIds", g.planIDs)
	return view
}

// planConflictScopePlan 是冲突检测作用域里的一个 plan。
type planConflictScopePlan struct {
	planID      string
	description string
	status      string
	createdAt   time.Time
	steps       []db.TableMCPChangePlanStep
}

// planConflict 是一条冲突（对齐上游 PlanConflictDetector.Conflict）。
type planConflict struct {
	planID      string
	description string
	status      string
	shared      []string
}

// planConflictFlags 判定每个摘要 plan 是否存在冲突
// （对齐上游 conflictsByPlan：只保留「比它更新的 plan」带来的冲突）。
func (s *Services) planConflictFlags(userID string, rows []planSummaryRow) (map[string]bool, error) {
	flags := map[string]bool{}
	if len(rows) == 0 {
		return flags, nil
	}
	scope, err := s.planConflictScope(userID, rows)
	if err != nil {
		return nil, err
	}
	detected := detectPlanConflicts(scope)
	byID := map[string]planConflictScopePlan{}
	for _, p := range scope {
		byID[p.planID] = p
	}
	for _, row := range rows {
		conflicts := detected[row.PlanID]
		if len(conflicts) == 0 {
			continue
		}
		if !planStatusTerminal[row.Status] {
			// 上游 isActive(row) ⇒ 活跃 plan 的**全部**冲突都计入
			// （McpChangePlanService.java:366-370）。
			flags[row.PlanID] = true
			continue
		}
		// 终态 plan ⇒ 只算「比它更新的 plan」带来的冲突
		// （McpChangePlanService.java:371-380）。
		for _, cf := range conflicts {
			other, ok := byID[cf.planID]
			if !ok {
				continue
			}
			if planIsLaterThan(other, row) {
				flags[row.PlanID] = true
				break
			}
		}
	}
	return flags, nil
}

// planConflictScope 构造冲突检测作用域（对齐上游 conflictsByPlan 的 scope 装配）。
//
//	① 活跃 plan（CREATED/PENDING/APPROVED/APPLYING，create_time 正序，limit 50；
//	   APPLYING 或未过期才保留）
//	② 近 24h 的终态 plan（limit 100，create_time 倒序）
//	③ 本次摘要的行（已存在的 plan 不覆盖）
func (s *Services) planConflictScope(userID string, rows []planSummaryRow) ([]planConflictScopePlan, error) {
	now := time.Now()
	scope := []planConflictScopePlan{}
	seen := map[string]bool{}
	add := func(planID, description, status string, createdAt time.Time) {
		if planID == "" || seen[planID] {
			return
		}
		seen[planID] = true
		scope = append(scope, planConflictScopePlan{
			planID: planID, description: description, status: status, createdAt: createdAt,
		})
	}

	var active []db.TableMCPChangePlan
	// ISSUE-25：排序补唯一 tiebreaker（id ASC）⇒ 全序。
	err := orderStable(s.DB.Model(&db.TableMCPChangePlan{}).
		Where("user_id = ?", userID).
		Where("status IN ?", []string{"CREATED", "PENDING", "APPROVED", "APPLYING"}),
		"create_time ASC").Limit(50).Find(&active).Error
	if err != nil {
		return nil, err
	}
	for i := range active {
		p := &active[i]
		// 上游：APPLYING 或 expires_at 为空或未过期才计入（McpChangePlanRegistry.java:324）。
		if p.Status == "APPLYING" || p.ExpiresAt == nil || !now.After(*p.ExpiresAt) {
			add(p.ID, p.Description, p.Status, p.CreateTime)
		}
	}

	// 上游把 listRecentTerminalPlans 包在 try/catch 里（失败只 trace 日志、
	// 作用域继续用活跃 plan）⇒ 这里同样不因它失败而整体报错。
	var terminal []db.TableMCPChangePlan
	// ISSUE-25：排序补唯一 tiebreaker（id ASC）⇒ 全序。
	err = orderStable(s.DB.Model(&db.TableMCPChangePlan{}).
		Where("user_id = ?", userID).
		Where("status IN ?", []string{"APPLIED", "REJECTED", "CANCELED", "PARTIAL_APPLIED", "FAILED", "EXPIRED"}).
		Where("create_time >= ?", now.Add(-24*time.Hour)),
		"create_time DESC").Limit(100).Find(&terminal).Error
	if err == nil {
		for i := range terminal {
			p := &terminal[i]
			add(p.ID, p.Description, p.Status, p.CreateTime)
		}
	}

	for _, row := range rows {
		add(row.PlanID, row.Description, row.Status, row.CreatedAt)
	}

	// 载入作用域内 plan 的步骤（冲突检测的对象键来自 step）。
	ids := make([]string, 0, len(scope))
	for _, p := range scope {
		ids = append(ids, p.planID)
	}
	if len(ids) > 0 {
		var steps []db.TableMCPChangePlanStep
		if err := s.DB.Where("plan_id IN ?", ids).Order("seq ASC").Find(&steps).Error; err != nil {
			return nil, err
		}
		byPlan := map[string][]db.TableMCPChangePlanStep{}
		for i := range steps {
			byPlan[steps[i].PlanID] = append(byPlan[steps[i].PlanID], steps[i])
		}
		for i := range scope {
			scope[i].steps = byPlan[scope[i].planID]
		}
	}
	return scope, nil
}

// detectPlanConflicts 两两比较作用域内的 plan（对齐上游 detectAll）。
//
// 没有可定位对象的 plan（对象键为空）不参与比较；planId 重复只取第一次。
func detectPlanConflicts(scope []planConflictScopePlan) map[string][]planConflict {
	ordered := []planConflictScopePlan{}
	keyMaps := [][]planObjectKey{}
	seen := map[string]bool{}
	for i := range scope {
		p := scope[i]
		if p.planID == "" || seen[p.planID] {
			continue
		}
		seen[p.planID] = true
		keys := planObjectKeyMap(p.steps)
		if len(keys) == 0 {
			continue
		}
		ordered = append(ordered, p)
		keyMaps = append(keyMaps, keys)
	}

	result := map[string][]planConflict{}
	for i := range ordered {
		for j := i + 1; j < len(ordered); j++ {
			shared := planSharedResources(keyMaps[i], keyMaps[j])
			if len(shared) == 0 {
				continue
			}
			result[ordered[i].planID] = append(result[ordered[i].planID], planConflict{
				planID:      ordered[j].planID,
				description: ordered[j].description,
				status:      ordered[j].status,
				shared:      shared,
			})
			result[ordered[j].planID] = append(result[ordered[j].planID], planConflict{
				planID:      ordered[i].planID,
				description: ordered[i].description,
				status:      ordered[i].status,
				shared:      planSharedResources(keyMaps[j], keyMaps[i]),
			})
		}
	}
	return result
}

// planObjectKey 是「归一化键 → 原始键」的一条映射
// （对齐上游 objectKeyMap：键是归一化后的对象键，值是未归一化的原始键）。
type planObjectKey struct {
	normalized string
	raw        string
}

// planObjectRef 是 step 定位到的 K8s 对象（对齐上游 ObjectRef）。
type planObjectRef struct {
	clusterID string
	namespace string
	kind      string
	name      string
	resource  string
}

// planObjectKeyMap 汇总 plan 的所有 step 的对象键（首个同名键胜出）。
func planObjectKeyMap(steps []db.TableMCPChangePlanStep) []planObjectKey {
	out := []planObjectKey{}
	seen := map[string]bool{}
	for i := range steps {
		ref := planStepObjectRef(&steps[i])
		if ref == nil {
			continue
		}
		normalized := planObjectKeyOf(ref, true)
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, planObjectKey{normalized: normalized, raw: planObjectKeyOf(ref, false)})
	}
	return out
}

// planStepObjectRef 从 step 推导对象引用（对齐上游 objectRef）。
func planStepObjectRef(step *db.TableMCPChangePlanStep) *planObjectRef {
	if step == nil {
		return nil
	}
	args := map[string]any{}
	if step.ArgsJSON != nil && *step.ArgsJSON != "" {
		_ = json.Unmarshal([]byte(*step.ArgsJSON), &args)
	}
	metadata := planArgsYAMLMetadata(args)
	clusterID := planFirstNonBlank(derefStr(step.ClusterID), planStringArg(args, "clusterId"))
	namespace := planFirstNonBlank(derefStr(step.Namespace), planStringArg(args, "namespace"),
		planMetadataString(metadata, "namespace"))
	kind := planFirstNonBlank(planStringArg(args, "resource"), planStringArg(args, "kind"))
	name := planFirstNonBlank(planStringArg(args, "name"), planStringArg(args, "nodeName"),
		planMetadataString(metadata, "name"))
	resource := derefStr(step.Resource)
	// 上游：exec_pod / exec_pod_change 一律按 pods 定位（PlanConflictDetector.java:168-170）。
	if step.ToolName == "exec_pod_change" || step.ToolName == "exec_pod" {
		kind = "pods"
	}
	locatable := kind != "" || name != "" || strings.TrimSpace(resource) != ""
	if !locatable {
		return nil
	}
	return &planObjectRef{clusterID: clusterID, namespace: namespace, kind: kind, name: name, resource: resource}
}

// planObjectKeyOf 生成对象键（对齐上游 objectKey）。
//
// kind 与 name 都为空 ⇒ 用 resource（归一化时只做小写/斜杠规整）；
// 否则 clusterId/namespace[/kind][/name]。
func planObjectKeyOf(ref *planObjectRef, normalize bool) string {
	if ref == nil {
		return ""
	}
	if ref.kind == "" && ref.name == "" {
		if normalize {
			return planNormalizeKey(ref.resource)
		}
		return strings.TrimSpace(ref.resource)
	}
	clusterID, namespace, kind, name := ref.clusterID, ref.namespace, ref.kind, ref.name
	if normalize {
		clusterID = planNormalizeKey(clusterID)
		namespace = planNormalizeKey(namespace)
		kind = planNormalizeKey(kind)
		name = planNormalizeKey(name)
	}
	key := clusterID + "/" + namespace
	if kind != "" {
		key += "/" + kind
	}
	if name != "" {
		key += "/" + name
	}
	return key
}

// planNormalizeKey 归一化对象键的一段（对齐上游 normalize）。
func planNormalizeKey(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.ReplaceAll(v, "\\", "/")
	for strings.Contains(v, "//") {
		v = strings.ReplaceAll(v, "//", "/")
	}
	for strings.HasPrefix(v, "/") {
		v = v[1:]
	}
	for strings.HasSuffix(v, "/") {
		v = v[:len(v)-1]
	}
	return v
}

// planSharedResources 取两个 plan 共享的对象（对齐上游 sharedResources）。
func planSharedResources(target, other []planObjectKey) []string {
	out := []string{}
	for _, k := range target {
		if planMatchesAny(k.normalized, other) {
			out = append(out, k.raw)
		}
	}
	return out
}

// planMatchesAny 判断键是否与候选集合里的某个键相同或互为前缀
// （对齐上游 matchesAny：相同，或一方是另一方加 "/" 的前缀）。
func planMatchesAny(key string, candidates []planObjectKey) bool {
	for _, c := range candidates {
		if key == c.normalized ||
			strings.HasPrefix(key, c.normalized+"/") ||
			strings.HasPrefix(c.normalized, key+"/") {
			return true
		}
	}
	return false
}

// planIsLaterThan 判断 other 是否比 row「更新」（对齐上游 isLaterThan）。
//
// create_time 不同 ⇒ 按时间；相同 ⇒ 按 planId 字典序。
func planIsLaterThan(other planConflictScopePlan, row planSummaryRow) bool {
	if !other.createdAt.Equal(row.CreatedAt) {
		return other.createdAt.After(row.CreatedAt)
	}
	return other.planID > row.PlanID
}

// planArgsYAMLMetadata 解析 step args 里的 yaml 字段的 metadata（对齐上游 yamlMetadata）。
func planArgsYAMLMetadata(args map[string]any) map[string]any {
	raw := planStringArg(args, "yaml")
	if raw == "" {
		return nil
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	metadata, ok := parsed["metadata"].(map[string]any)
	if !ok {
		return nil
	}
	return metadata
}

// planMetadataString 取 metadata 里的字符串值（上游是 toString()）。
func planMetadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	v, ok := metadata[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
}

// planStringArg 取 args 里的字符串值（上游只认 String 类型）。
func planStringArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(v)
}

// planFirstNonBlank 取第一个非空白值（上游 firstNonBlank：取首个非空白并 trim）。
func planFirstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
