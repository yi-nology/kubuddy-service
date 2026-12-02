package service

// 变更计划「任务分组摘要」端点单测（上游 v4.3.7.1 新增）：
//
//	· 未登录 ⇒ 401（无信封，与仓内其它 change-plan 端点同款）
//	· 返回**裸 JSON 数组**（不套 KuboardResponse 信封）
//	· 分组统计：pendingCount / approvedCount / activeCount / conflictCount
//	· 排序：有待批的分组排前、未分组排后、最早过期时间升序
//	· 冲突计数：**有冲突的 plan 数**（只有「比它更新的 plan」才算冲突）
//
// 测试不依赖外部数据库：sqlite 内存库。

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newTaskSummaryServices 起一套内存库服务集合（sqlite）。
func newTaskSummaryServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:tasksummary_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	models := []any{&db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{}, &db.TableSystemConfig{}}
	if err := d.AutoMigrate(models...); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	store := sysconf.New(d)
	s := &Services{
		DB:   d,
		Cfg:  &config.Config{DBDriver: "sqlite"},
		Conf: store,
		Keys: auth.NewKeyManager(store),
	}
	old := Current()
	SetGlobal(s)
	t.Cleanup(func() { SetGlobal(old) })
	return s
}

// taskSummaryCtx 造一个登录用户的请求上下文。
func taskSummaryCtx(userID string) context.Context {
	if userID == "" {
		return context.Background()
	}
	return auth.WithUser(context.Background(), &auth.User{ID: userID, Username: userID, Source: "dao"})
}

// taskSummaryArray 解析裸 JSON 数组响应。
func taskSummaryArray(t *testing.T, c *app.RequestContext) []map[string]any {
	t.Helper()
	body := c.Response.Body()
	var out []map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, string(body))
	}
	return out
}

// taskSummarySeedPlan 造一行变更计划。
func taskSummarySeedPlan(t *testing.T, s *Services, id, owner, status string, createdAt time.Time, expiresAt *time.Time) {
	t.Helper()
	p := &db.TableMCPChangePlan{
		ID: id, UserID: owner, Status: status, Description: "desc-" + id,
		CreateTime: createdAt, ExpiresAt: expiresAt,
	}
	if err := s.DB.Create(p).Error; err != nil {
		t.Fatalf("造 plan %s 失败: %v", id, err)
	}
}

// taskSummarySeedStep 造一行变更步骤（args 指向一个 deployment）。
func taskSummarySeedStep(t *testing.T, s *Services, id, planID, name string) {
	t.Helper()
	args := `{"apiGroup":"apps","resource":"deployments","name":"` + name + `"}`
	st := &db.TableMCPChangePlanStep{
		ID: id, PlanID: planID, Seq: 1, ToolName: "apply_k8s", Description: "step",
		ClusterID: strPtr("c1"), Namespace: strPtr("default"), Resource: strPtr("deployments"),
		ArgsJSON: &args, Status: "PENDING", CreateTime: time.Now(),
		DryRunStatusCode: new(0), ApplyStatusCode: new(0),
	}
	if err := s.DB.Create(st).Error; err != nil {
		t.Fatalf("造 step %s 失败: %v", id, err)
	}
}

// TestTaskSummaryUnauthenticated 未登录 ⇒ 401 + 无信封 {error,reason}。
func TestTaskSummaryUnauthenticated(t *testing.T) {
	s := newTaskSummaryServices(t)
	c := app.NewContext(0)
	s.taskSummary(taskSummaryCtx(""), c, &mcp.ChangePlanControllerTaskSummaryReq{})
	if c.Response.StatusCode() != 401 {
		t.Fatalf("状态码 = %d, want 401", c.Response.StatusCode())
	}
	var body map[string]any
	if err := json.Unmarshal(c.Response.Body(), &body); err != nil {
		t.Fatalf("解析响应体失败: %v", err)
	}
	if body["error"] != "unauthorized" {
		t.Errorf("error = %v, want unauthorized", body["error"])
	}
	if _, ok := body["code"]; ok {
		t.Error("该端点不套 KuboardResponse 信封，不应有 code 字段")
	}
}

// TestTaskSummaryBareArray 端点返回裸 JSON 数组，分组统计正确。
func TestTaskSummaryBareArray(t *testing.T) {
	s := newTaskSummaryServices(t)
	base := time.Now().Truncate(time.Second)
	expires := base.Add(10 * time.Minute)
	// create_time 倒序 ⇒ 返回顺序 p3、p2、p1。
	taskSummarySeedPlan(t, s, "p1", "u1", "PENDING", base.Add(-3*time.Hour), &expires)
	taskSummarySeedPlan(t, s, "p2", "u1", "APPROVED", base.Add(-2*time.Hour), nil)
	taskSummarySeedPlan(t, s, "p3", "u1", "APPLIED", base.Add(-1*time.Hour), nil)
	// 别人的 plan 不可见。
	taskSummarySeedPlan(t, s, "p9", "u2", "PENDING", base, nil)

	c := app.NewContext(0)
	s.taskSummary(taskSummaryCtx("u1"), c, &mcp.ChangePlanControllerTaskSummaryReq{})
	if c.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	groups := taskSummaryArray(t, c)
	if len(groups) != 1 {
		t.Fatalf("分组数 = %d, want 1（复刻端暂无 client_task_id ⇒ 全部未分组）", len(groups))
	}
	g := groups[0]
	if _, ok := g["taskId"]; ok {
		t.Error("未分组的 taskId 应缺省（上游为 null，Jackson NON_NULL）")
	}
	if g["pendingCount"] != float64(1) {
		t.Errorf("pendingCount = %v, want 1", g["pendingCount"])
	}
	if g["approvedCount"] != float64(1) {
		t.Errorf("approvedCount = %v, want 1", g["approvedCount"])
	}
	if g["activeCount"] != float64(2) {
		t.Errorf("activeCount = %v, want 2（PENDING + APPROVED；APPLIED 是终态）", g["activeCount"])
	}
	if g["conflictCount"] != float64(0) {
		t.Errorf("conflictCount = %v, want 0", g["conflictCount"])
	}
	ids, _ := g["planIds"].([]any)
	if len(ids) != 3 || ids[0] != "p3" || ids[1] != "p2" || ids[2] != "p1" {
		t.Errorf("planIds = %v, want [p3 p2 p1]（create_time 倒序）", g["planIds"])
	}
	// oldestExpiresAt 取 PENDING plan 的最早过期时间。
	raw, ok := g["oldestExpiresAt"].(string)
	if !ok {
		t.Fatalf("oldestExpiresAt = %v, want 字符串", g["oldestExpiresAt"])
	}
	ts, err := time.Parse("2006-01-02T15:04:05.000Z", raw)
	if err != nil {
		t.Fatalf("解析 oldestExpiresAt %q 失败: %v", raw, err)
	}
	if !ts.Equal(expires.UTC()) {
		t.Errorf("oldestExpiresAt = %s, want %s", ts, expires.UTC())
	}
}

// TestTaskSummaryStatusFilter status 过滤与非法 status。
func TestTaskSummaryStatusFilter(t *testing.T) {
	s := newTaskSummaryServices(t)
	base := time.Now().Truncate(time.Second)
	taskSummarySeedPlan(t, s, "p1", "u1", "PENDING", base, nil)
	taskSummarySeedPlan(t, s, "p2", "u1", "APPLIED", base, nil)

	c := app.NewContext(0)
	s.taskSummary(taskSummaryCtx("u1"), c, &mcp.ChangePlanControllerTaskSummaryReq{Status: "PENDING"})
	groups := taskSummaryArray(t, c)
	if len(groups) != 1 {
		t.Fatalf("分组数 = %d, want 1", len(groups))
	}
	ids, _ := groups[0]["planIds"].([]any)
	if len(ids) != 1 || ids[0] != "p1" {
		t.Errorf("planIds = %v, want [p1]", groups[0]["planIds"])
	}

	// 非法 status ⇒ 上游 buildPlanListWrapper 返回 null ⇒ 空数组。
	c2 := app.NewContext(0)
	s.taskSummary(taskSummaryCtx("u1"), c2, &mcp.ChangePlanControllerTaskSummaryReq{Status: "NOT_A_STATUS"})
	if c2.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200", c2.Response.StatusCode())
	}
	if body := string(c2.Response.Body()); body != "[]" {
		t.Errorf("非法 status 响应体 = %s, want []", body)
	}
}

// TestTaskSummaryConflictCount 冲突计数（对齐上游 McpChangePlanService.conflictsByPlan）：
//
//	· 活跃 plan（isActive：非终态）⇒ **全部**冲突都计入；
//	· 终态 plan ⇒ 只算「比它更新的 plan」带来的冲突。
func TestTaskSummaryConflictCount(t *testing.T) {
	s := newTaskSummaryServices(t)
	base := time.Now().Truncate(time.Second)
	// 两个**活跃** plan 动同一个 deployment；p_old 更早。
	taskSummarySeedPlan(t, s, "p_old", "u1", "PENDING", base.Add(-2*time.Hour), nil)
	taskSummarySeedPlan(t, s, "p_new", "u1", "PENDING", base.Add(-1*time.Hour), nil)
	taskSummarySeedStep(t, s, "st_old", "p_old", "nginx")
	taskSummarySeedStep(t, s, "st_new", "p_new", "nginx")

	c := app.NewContext(0)
	s.taskSummary(taskSummaryCtx("u1"), c, &mcp.ChangePlanControllerTaskSummaryReq{})
	groups := taskSummaryArray(t, c)
	if len(groups) != 1 {
		t.Fatalf("分组数 = %d, want 1", len(groups))
	}
	// 两个都是活跃 plan ⇒ 各自的冲突都计入 ⇒ conflictCount = 2。
	if got := groups[0]["conflictCount"]; got != float64(2) {
		t.Fatalf("conflictCount = %v, want 2（两个活跃 plan 互为冲突）", got)
	}
}

// TestTaskSummaryConflictCountTerminal 终态 plan 只认「比它更新的 plan」带来的冲突。
func TestTaskSummaryConflictCountTerminal(t *testing.T) {
	s := newTaskSummaryServices(t)
	base := time.Now().Truncate(time.Second)
	// p_old 是终态（APPLIED），p_new 活跃且更新 ⇒ p_old 认这 1 条冲突；
	// p_new 活跃 ⇒ 它的冲突（p_old）也计入。
	taskSummarySeedPlan(t, s, "p_old", "u1", "APPLIED", base.Add(-2*time.Hour), nil)
	taskSummarySeedPlan(t, s, "p_new", "u1", "PENDING", base.Add(-1*time.Hour), nil)
	taskSummarySeedStep(t, s, "st_old", "p_old", "nginx")
	taskSummarySeedStep(t, s, "st_new", "p_new", "nginx")

	c := app.NewContext(0)
	s.taskSummary(taskSummaryCtx("u1"), c, &mcp.ChangePlanControllerTaskSummaryReq{})
	groups := taskSummaryArray(t, c)
	if len(groups) != 1 {
		t.Fatalf("分组数 = %d, want 1", len(groups))
	}
	// p_old（终态）：冲突方 p_new 更新 ⇒ 计入；p_new（活跃）：冲突方 p_old 更旧 ⇒ 也计入。
	if got := groups[0]["conflictCount"]; got != float64(2) {
		t.Fatalf("conflictCount = %v, want 2", got)
	}
}

// TestSummarizePlanTaskGroupsGrouping 纯函数：分组、计数与排序。
func TestTaskSummaryGrouping(t *testing.T) {
	base := time.Now().Truncate(time.Second)
	e1 := base.Add(30 * time.Minute)
	e2 := base.Add(10 * time.Minute)
	rows := []planSummaryRow{
		{PlanID: "a1", ClientTaskID: "task-A", TaskTitle: " 标题A ", ClientName: "cli", Status: "PENDING", CreatedAt: base, ExpiresAt: &e1},
		{PlanID: "a2", ClientTaskID: "task-A", TaskTitle: "   ", ClientName: "cli", Status: "APPROVED", CreatedAt: base},
		{PlanID: "b1", ClientTaskID: "task-B", ClientName: "cli2", Status: "APPLIED", CreatedAt: base},
		{PlanID: "c1", ClientTaskID: "", Status: "PENDING", CreatedAt: base, ExpiresAt: &e2},
	}
	groups := summarizePlanTaskGroups(rows, map[string]bool{"a2": true})

	if len(groups) != 3 {
		t.Fatalf("分组数 = %d, want 3", len(groups))
	}
	// 排序（上游 SUMMARY_ORDER）：
	//	① 有待批的分组排前 ⇒ task-A、<未分组> 在 task-B 之前
	//	② 未分组（taskId 为空）在**同为待批**的分组之后 ⇒ 未分组夹在 task-A 与 task-B 之间
	order := []string{}
	for _, g := range groups {
		order = append(order, g.taskID)
	}
	if order[0] != "task-A" || order[1] != "" || order[2] != "task-B" {
		t.Fatalf("分组顺序 = %v, want [task-A <未分组> task-B]", order)
	}

	a := groups[0]
	if a.taskTitle != "标题A" {
		t.Errorf("taskTitle = %q, want %q（trim 后的首个非空）", a.taskTitle, "标题A")
	}
	if a.clientName != "cli" {
		t.Errorf("clientName = %q, want cli", a.clientName)
	}
	if a.pendingCount != 1 {
		t.Errorf("pendingCount = %d, want 1", a.pendingCount)
	}
	if a.approvedCount != 1 {
		t.Errorf("approvedCount = %d, want 1", a.approvedCount)
	}
	if a.activeCount != 2 {
		t.Errorf("activeCount = %d, want 2", a.activeCount)
	}
	if a.conflictCount != 1 {
		t.Errorf("conflictCount = %d, want 1", a.conflictCount)
	}
	if len(a.planIDs) != 2 || a.planIDs[0] != "a1" || a.planIDs[1] != "a2" {
		t.Errorf("planIDs = %v, want [a1 a2]", a.planIDs)
	}
	if a.oldestExpiresAt == nil || !a.oldestExpiresAt.Equal(e1) {
		t.Errorf("oldestExpiresAt = %v, want %v", a.oldestExpiresAt, e1)
	}

}

// TestSummarizePlanTaskGroupsViewShape 视图字段顺序与 null 省略。
func TestTaskSummaryViewShape(t *testing.T) {
	g := &planTaskGroup{taskID: "t1", taskTitle: "标题", clientName: "cli", planIDs: []string{"p1"}}
	view := g.toView()
	buf, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	want := `{"taskId":"t1","taskTitle":"标题","clientName":"cli","pendingCount":0,"approvedCount":0,"activeCount":0,"conflictCount":0,"planIds":["p1"]}`
	if string(buf) != want {
		t.Fatalf("视图 = %s, want %s", string(buf), want)
	}

	// 未分组：taskId 与 oldestExpiresAt 都缺省。
	g2 := &planTaskGroup{taskTitle: "", clientName: "", planIDs: []string{}}
	buf2, err := json.Marshal(g2.toView())
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	want2 := `{"taskTitle":"","clientName":"","pendingCount":0,"approvedCount":0,"activeCount":0,"conflictCount":0,"planIds":[]}`
	if string(buf2) != want2 {
		t.Fatalf("未分组视图 = %s, want %s", string(buf2), want2)
	}
}
