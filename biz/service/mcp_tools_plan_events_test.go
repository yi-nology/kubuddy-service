package service

// MCP plan 等待 / 事件工具单测（落库事件流，对应原版
// cn.kuboard.mcp.plan.event 包 + cn.kuboard.mcp.tool.PlanToolset 的
// await_plan_result / await_plan_results / list_plan_events /
// await_plan_events / apply_plan_after_approval）。
//
// 覆盖：
//   - 落库 → list 读回 → 游标续拉（hasMore / nextCursor / 不重复）；
//   - step_accepted / deleted **不落库**（上游 PlanEventVisibility.NEVER_PERSISTED）；
//   - payload 截断（steps > 50 / step.error > 1024 / 超 maxBytes 退化 minimal）；
//   - scope=task 按 client_task_id 过滤；
//   - includeApplyProgress=false 过滤 apply_progress；
//   - 非法游标的报错文案（上游 PlanEventLogService.parseCursor）；
//   - truncatedBefore 判定（游标滑出保留窗口）。
//   - 等待者配额（每用户 2 / 全局 32）与清理分批删除。

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newPlanEventServices 起一套内存库服务集合（不依赖其它测试文件的脚手架）。
func newPlanEventServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:planevent_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	models := []any{
		&db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{},
		&db.TableMCPPlanEvent{}, &db.TableMCPEventCursor{},
		&db.TableSystemConfig{}, &db.TableUser{}, &db.TableUserKeySecret{},
	}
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

// planEventSetMcpConf 落一份 ConfigMcp（LoadMcp 读它）。
func planEventSetMcpConf(t *testing.T, s *Services, cfg *sysconf.ConfigMcp) {
	t.Helper()
	if err := s.Conf.Set("ConfigMcp", "cn.kuboard.systemconfig.config.ConfigMcp",
		"kuboard-server", cfg); err != nil {
		t.Fatalf("写 ConfigMcp 失败: %v", err)
	}
}

// planEventSeedPlan 造一行变更计划（可选 clientTaskID / step 数），返回 plan 行。
func planEventSeedPlan(t *testing.T, s *Services, id, owner, status,
	session, taskID string, steps int) *db.TableMCPChangePlan {
	t.Helper()
	now := time.Now().Add(-time.Hour)
	plan := &db.TableMCPChangePlan{
		ID: id, UserID: owner, Description: "plan " + id, Status: status,
		CreateTime: now, ExpiresAt: &now,
	}
	if session != "" {
		sessionCopy := session
		plan.AgentSessionID = &sessionCopy
	}
	if taskID != "" {
		taskCopy := taskID
		plan.ClientTaskID = &taskCopy
	}
	if status == "APPROVED" {
		token := "tok-" + id
		plan.ApprovalToken = &token
	}
	if err := s.DB.Create(plan).Error; err != nil {
		t.Fatalf("造 plan %s 失败: %v", id, err)
	}
	for i := 1; i <= steps; i++ {
		planEventSeedStep(t, s, plan, fmt.Sprintf("%s-stp%d", id, i), i, "")
	}
	return plan
}

// planEventSeedStep 造一行 step（errMsg 非空 ⇒ 写失败原因）。
func planEventSeedStep(t *testing.T, s *Services, plan *db.TableMCPChangePlan,
	id string, seq int, errMsg string) *db.TableMCPChangePlanStep {
	t.Helper()
	step := &db.TableMCPChangePlanStep{
		ID: id, PlanID: plan.ID, Seq: seq,
		ToolName: "apply_k8s", Description: "step " + strconv.Itoa(seq),
		Approved: true, Status: "PENDING", CreateTime: plan.CreateTime,
		DryRunStatusCode: new(0), ApplyStatusCode: new(0),
	}
	if errMsg != "" {
		msg := errMsg
		step.ErrorMessage = &msg
	}
	if err := s.DB.Create(step).Error; err != nil {
		t.Fatalf("造 step %s 失败: %v", id, err)
	}
	return step
}

// planEventUser 造一个认证用户。
func planEventUser(id string) *auth.User {
	return &auth.User{ID: id, Username: id, Source: "dao"}
}

// planEventToolJSON 取工具返回的裸 JSON（plan 工具返回裸 JSON 文本，不是信封）。
func planEventToolJSON(t *testing.T, content *orderedmap.Map) map[string]any {
	t.Helper()
	text := mcpContentText(content)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("解析返回体失败: %v (text=%s)", err, text)
	}
	return out
}

// planEventPublishText 发布一条 plan 事件（走正式发布入口 ⇒ 落库）。
func planEventPublishText(t *testing.T, plan *db.TableMCPChangePlan, event, summary string) {
	t.Helper()
	planEventPublish(plan, event, nil, nil, nil, summary)
}

// planEventCountRows 统计落库的事件行数。
func planEventCountRows(t *testing.T, s *Services) int64 {
	t.Helper()
	var count int64
	if err := s.DB.Model(&db.TableMCPPlanEvent{}).Count(&count).Error; err != nil {
		t.Fatalf("统计事件行数失败: %v", err)
	}
	return count
}

// planEventLastPayload 取该 plan 最后一条事件的 payload（已解析）。
func planEventLastPayload(t *testing.T, s *Services, planID string) map[string]any {
	t.Helper()
	var row db.TableMCPPlanEvent
	if err := s.DB.Where("plan_id = ?", planID).Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("读取事件 payload 失败: %v", err)
	}
	if row.Payload == nil || *row.Payload == "" {
		t.Fatal("事件 payload 为空")
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(*row.Payload), &out); err != nil {
		t.Fatalf("解析 payload 失败: %v", err)
	}
	return out
}

// TestPlanEventAppendListCursorRoundTrip 钉住「落库 → list 读回 → 游标续拉」。
func TestPlanEventAppendListCursorRoundTrip(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p1", "u1", "PENDING", "sess-1", "conv-1", 1)
	planEventPublishText(t, plan, "created", "plan created")
	planEventPublishText(t, plan, "approved", "plan approved")
	planEventPublishText(t, plan, "apply_progress", "step 1 running")

	if got := planEventCountRows(t, s); got != 3 {
		t.Fatalf("落库事件行数 = %d, 期望 3", got)
	}

	content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{
		"scope": "user", "limit": 2,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	page1 := planEventToolJSON(t, content)
	events1, _ := page1["events"].([]any)
	if len(events1) != 2 {
		t.Fatalf("第一页事件数 = %d, 期望 2", len(events1))
	}
	if page1["hasMore"] != true {
		t.Errorf("hasMore = %v, 期望 true", page1["hasMore"])
	}
	cursor, _ := page1["nextCursor"].(string)
	if !strings.HasPrefix(cursor, "e:") {
		t.Fatalf("nextCursor = %q, 期望形如 e:<id>", cursor)
	}
	if page1["truncatedBefore"] != false {
		t.Errorf("truncatedBefore = %v, 期望 false", page1["truncatedBefore"])
	}
	// 事件视图字段对齐上游 toEventView。
	first, _ := events1[0].(map[string]any)
	for _, key := range []string{"cursor", "eventId", "event", "planId", "status", "planSeq", "occurredAt"} {
		if _, ok := first[key]; !ok {
			t.Errorf("事件视图缺字段 %s", key)
		}
	}

	content2, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{
		"scope": "user", "limit": 2, "cursor": cursor,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	page2 := planEventToolJSON(t, content2)
	events2, _ := page2["events"].([]any)
	if len(events2) != 1 {
		t.Fatalf("第二页事件数 = %d, 期望 1（3 条事件、每页 2 条）", len(events2))
	}
	if page2["hasMore"] != false {
		t.Errorf("第二页 hasMore = %v, 期望 false", page2["hasMore"])
	}
	// 两页不能重复。
	seen := map[string]bool{}
	for _, e := range append(append([]any{}, events1...), events2...) {
		m, _ := e.(map[string]any)
		id, _ := m["eventId"].(string)
		if seen[id] {
			t.Errorf("事件 %s 在两页里重复（游标没有推进）", id)
		}
		seen[id] = true
	}
}

// TestPlanEventVisibilityRules 钉住上游 PlanEventVisibility 的两条规则：
// isPersisted（step_accepted / deleted 不落库）与 isVisibleInStream（apply_progress 可关）。
func TestPlanEventVisibilityRules(t *testing.T) {
	if planEventIsPersisted("step_accepted") || planEventIsPersisted("deleted") {
		t.Error("step_accepted / deleted 不该落库")
	}
	if planEventIsPersisted("") {
		t.Error("空事件名不该落库")
	}
	if !planEventIsPersisted("approved") {
		t.Error("approved 该落库")
	}
	if !planEventIsVisibleInStream("apply_progress", true) {
		t.Error("includeApplyProgress=true 时 apply_progress 应可见")
	}
	if planEventIsVisibleInStream("apply_progress", false) {
		t.Error("includeApplyProgress=false 时 apply_progress 不可见")
	}
	if planEventIsVisibleInStream("deleted", true) {
		t.Error("deleted 永不可见")
	}
}

// TestPlanEventNeverPersisted 钉住 step_accepted / deleted **不落库**。
func TestPlanEventNeverPersisted(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p2", "u1", "PENDING", "sess-1", "conv-1", 1)

	planEventPublishText(t, plan, "step_accepted", "step accepted")
	planEventPublishText(t, plan, "deleted", "plan deleted")
	if got := planEventCountRows(t, s); got != 0 {
		t.Fatalf("落库事件行数 = %d, 期望 0（step_accepted / deleted 不落库）", got)
	}

	planEventPublishText(t, plan, "approved", "plan approved")
	if got := planEventCountRows(t, s); got != 1 {
		t.Fatalf("落库事件行数 = %d, 期望 1", got)
	}
}

// TestPlanEventPayloadStepsTruncated 钉住 steps > 50 ⇒ 只留前 50 + payloadTruncated。
func TestPlanEventPayloadStepsTruncated(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p3", "u1", "PENDING", "sess-1", "conv-1", 60)

	// approved 是「带全量 step 快照」的事件（上游 ChangePlanEventBus.buildStepSnapshots）。
	planEventPublishText(t, plan, "approved", "plan approved")

	payload := planEventLastPayload(t, s, "p3")
	steps, _ := payload["steps"].([]any)
	if len(steps) != 50 {
		t.Fatalf("payload 里 steps 数 = %d, 期望 50（上游 MAX_STEPS）", len(steps))
	}
	if payload["payloadTruncated"] != true {
		t.Errorf("payloadTruncated = %v, 期望 true", payload["payloadTruncated"])
	}
}

// TestPlanEventPayloadErrorTruncated 钉住 step.error > 1024 ⇒ 截断。
func TestPlanEventPayloadErrorTruncated(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p4", "u1", "PENDING", "sess-1", "conv-1", 0)
	longErr := strings.Repeat("E", 2000)
	planEventSeedStep(t, s, plan, "p4-stp1", 1, longErr)

	planEventPublishText(t, plan, "apply_progress", "step 1 failed")

	payload := planEventLastPayload(t, s, "p4")
	steps, _ := payload["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("payload 里 steps 数 = %d, 期望 1", len(steps))
	}
	step, _ := steps[0].(map[string]any)
	errText, _ := step["error"].(string)
	if len(errText) != 1024+len("...[truncated]") {
		t.Fatalf("error 长度 = %d, 期望 %d（1024 + ...[truncated]）",
			len(errText), 1024+len("...[truncated]"))
	}
	if !strings.HasSuffix(errText, "...[truncated]") {
		t.Errorf("error 结尾 = %q, 期望以 ...[truncated] 结尾", errText)
	}
	if payload["payloadTruncated"] != true {
		t.Errorf("payloadTruncated = %v, 期望 true", payload["payloadTruncated"])
	}
}

// TestPlanEventPayloadDegradeMinimal 钉住超 maxBytes ⇒ 退化为 minimal。
func TestPlanEventPayloadDegradeMinimal(t *testing.T) {
	s := newPlanEventServices(t)
	cfg := sysconf.DefaultMcp()
	cfg.PlanEventMaxPayloadBytes = 100
	planEventSetMcpConf(t, s, cfg)

	plan := planEventSeedPlan(t, s, "p5", "u1", "PENDING", "sess-1", "conv-1", 3)
	planEventPublishText(t, plan, "approved", strings.Repeat("S", 500))

	payload := planEventLastPayload(t, s, "p5")
	if _, ok := payload["steps"]; ok {
		t.Error("退化后的 payload 仍含 steps")
	}
	if _, ok := payload["summary"]; ok {
		t.Error("退化后的 payload 仍含 summary")
	}
	if payload["payloadTruncated"] != true {
		t.Errorf("payloadTruncated = %v, 期望 true", payload["payloadTruncated"])
	}
	for _, key := range []string{"eventId", "event", "planId", "status"} {
		if _, ok := payload[key]; !ok {
			t.Errorf("minimal payload 缺字段 %s", key)
		}
	}
	if payload["event"] != "approved" {
		t.Errorf("minimal payload 的 event = %v, 期望 approved", payload["event"])
	}
}

// TestPlanEventScopeTaskFiltersByClientTaskID 钉住 scope=task 按 client_task_id 过滤。
func TestPlanEventScopeTaskFiltersByClientTaskID(t *testing.T) {
	s := newPlanEventServices(t)
	planA := planEventSeedPlan(t, s, "pa", "u1", "PENDING", "sess-1", "conv-1", 1)
	planB := planEventSeedPlan(t, s, "pb", "u1", "PENDING", "sess-1", "conv-2", 1)
	planEventPublishText(t, planA, "approved", "a approved")
	planEventPublishText(t, planB, "approved", "b approved")

	content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{
		"scope": "task", "taskId": "conv-1",
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	events, _ := out["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("scope=task 事件数 = %d, 期望 1", len(events))
	}
	item, _ := events[0].(map[string]any)
	if item["planId"] != "pa" {
		t.Errorf("事件 planId = %v, 期望 pa", item["planId"])
	}
	if item["taskId"] != "conv-1" {
		t.Errorf("事件 taskId = %v, 期望 conv-1", item["taskId"])
	}

	// scope=user ⇒ 该用户全部计划的事件。
	all, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{"scope": "user"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	allOut := planEventToolJSON(t, all)
	allEvents, _ := allOut["events"].([]any)
	if len(allEvents) != 2 {
		t.Fatalf("scope=user 事件数 = %d, 期望 2", len(allEvents))
	}
}

// TestPlanEventIncludeApplyProgressFilter 钉住 includeApplyProgress=false 过滤。
func TestPlanEventIncludeApplyProgressFilter(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p6", "u1", "PENDING", "sess-1", "conv-1", 1)
	planEventPublishText(t, plan, "apply_progress", "step 1 running")
	planEventPublishText(t, plan, "approved", "plan approved")

	content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{"scope": "user"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	events, _ := out["events"].([]any)
	if len(events) != 2 {
		t.Fatalf("默认（含 apply_progress）事件数 = %d, 期望 2", len(events))
	}

	cfg := sysconf.DefaultMcp()
	cfg.PlanEventIncludeApplyProgress = false
	planEventSetMcpConf(t, s, cfg)

	filtered, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{"scope": "user"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	filteredOut := planEventToolJSON(t, filtered)
	filteredEvents, _ := filteredOut["events"].([]any)
	if len(filteredEvents) != 1 {
		t.Fatalf("关闭 apply_progress 后事件数 = %d, 期望 1", len(filteredEvents))
	}
	item, _ := filteredEvents[0].(map[string]any)
	if item["event"] == "apply_progress" {
		t.Error("apply_progress 没有被过滤掉")
	}
}

// TestPlanEventInvalidCursorMessages 钉住非法游标的报错文案。
func TestPlanEventInvalidCursorMessages(t *testing.T) {
	_ = newPlanEventServices(t)
	cases := []struct {
		cursor string
		want   string
	}{
		{"x:1", "invalid cursor 'x:1': expected 'e:<id>'"},
		{"e:", "invalid cursor 'e:': missing event id"},
		{"e:-1", "invalid cursor 'e:-1': negative event id"},
		{"e:abc", "invalid cursor 'e:abc': event id must be a number"},
	}
	for _, tc := range cases {
		content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{
			"scope": "user", "cursor": tc.cursor,
		})
		if err != nil {
			t.Fatalf("工具不应返回 Go error: %v", err)
		}
		text := mcpContentText(content)
		if !strings.Contains(text, tc.want) {
			t.Errorf("cursor=%q 返回体 = %s, 期望含 %q", tc.cursor, text, tc.want)
		}
	}
}

// TestPlanEventTruncatedBefore 钉住「游标滑出保留窗口 ⇒ truncatedBefore=true」。
func TestPlanEventTruncatedBefore(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p7", "u1", "PENDING", "sess-1", "conv-1", 1)
	planEventPublishText(t, plan, "approved", "plan approved")

	var row db.TableMCPPlanEvent
	if err := s.DB.Where("plan_id = ?", "p7").Order("id ASC").First(&row).Error; err != nil {
		t.Fatalf("读取事件失败: %v", err)
	}
	cursor := "e:" + strconv.FormatInt(row.ID, 10)

	// 事件仍在 ⇒ 不算截断。
	content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{
		"scope": "user", "cursor": cursor,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	if out["truncatedBefore"] != false {
		t.Errorf("truncatedBefore = %v, 期望 false", out["truncatedBefore"])
	}

	// 事件被清理掉 ⇒ 游标滑出保留窗口。
	if err := s.DB.Where("id = ?", row.ID).Delete(&db.TableMCPPlanEvent{}).Error; err != nil {
		t.Fatalf("删除事件失败: %v", err)
	}
	content2, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{
		"scope": "user", "cursor": cursor,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out2 := planEventToolJSON(t, content2)
	if out2["truncatedBefore"] != true {
		t.Errorf("truncatedBefore = %v, 期望 true", out2["truncatedBefore"])
	}
	if _, ok := out2["hint"]; !ok {
		t.Error("truncatedBefore=true 时缺 hint")
	}
}

// TestPlanEventWaiterQuota 钉住等待者配额（每用户 2 / 全局 32）。
func TestPlanEventWaiterQuota(t *testing.T) {
	newPlanEventServices(t)
	if !planEventWaiterAcquire("u1") {
		t.Fatal("第一个等待者应申请成功")
	}
	if !planEventWaiterAcquire("u1") {
		t.Fatal("第二个等待者应申请成功")
	}
	if planEventWaiterAcquire("u1") {
		t.Error("同一用户第 3 个等待者应被拒")
	}
	planEventWaiterRelease("u1")
	if !planEventWaiterAcquire("u1") {
		t.Error("释放后应能再次申请")
	}
	planEventWaiterRelease("u1")
	planEventWaiterRelease("u1")
	if _, total := planEventWaiterCount("u1"); total != 0 {
		t.Errorf("释放后该用户等待者数 = %d, 期望 0", total)
	}
}

// TestPlanEventLogPurgeBefore 钉住分批删除（保留期清理）。
func TestPlanEventLogPurgeBefore(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p8", "u1", "PENDING", "sess-1", "conv-1", 1)
	for range 3 {
		planEventPublishText(t, plan, "approved", "plan approved")
	}
	// 造一行老事件（create_time 在保留期之前）。
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := s.DB.Model(&db.TableMCPPlanEvent{}).
		Where("plan_id = ?", "p8").
		Update("create_time", old).Error; err != nil {
		t.Fatalf("改写 create_time 失败: %v", err)
	}
	deleted := planEventLogPurgeBefore(time.Now().Add(-24*time.Hour), 1000)
	if deleted != 3 {
		t.Fatalf("删除行数 = %d, 期望 3", deleted)
	}
	if got := planEventCountRows(t, s); got != 0 {
		t.Errorf("剩余事件行数 = %d, 期望 0", got)
	}
}

// TestPlanEventBatchCursorRoundTrip 钉住批量游标编解码与报错文案。
func TestPlanEventBatchCursorRoundTrip(t *testing.T) {
	encoded := planBatchCursorEncode(map[string]int64{"pb": 2, "pa": 1})
	if encoded != "v1:pa=1,pb=2" {
		t.Errorf("批量游标 = %q, 期望 v1:pa=1,pb=2", encoded)
	}
	decoded, err := planBatchCursorDecode(encoded)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if decoded["pa"] != 1 || decoded["pb"] != 2 {
		t.Errorf("解码结果 = %v, 期望 pa=1 pb=2", decoded)
	}
	if got, _ := planBatchCursorDecode(""); len(got) != 0 {
		t.Errorf("空游标解码 = %v, 期望空", got)
	}
	for _, tc := range []struct{ cursor, want string }{
		{"x:1", "invalid cursor: expected prefix 'v1:'"},
		{"v1:", ""},
		{"v1:pa", "invalid cursor segment: 'pa' (expected <planId>=<seq>)"},
		{"v1:pa=1=2", "invalid cursor segment: 'pa=1=2' (too many '=')"},
		{"v1:pa=x", "invalid cursor seq: 'x' (planId=pa)"},
		{"v1:pa=-1", "cursor seq must be >= 0 (planId=pa, seq=-1)"},
		{"v1:pa=1,pa=2", "invalid cursor: duplicate planId pa"},
	} {
		_, derr := planBatchCursorDecode(tc.cursor)
		if tc.want == "" {
			if derr != nil {
				t.Errorf("cursor=%q 期望解码成功, 实际报错 %v", tc.cursor, derr)
			}
			continue
		}
		if derr == nil || !strings.Contains(derr.Error(), tc.want) {
			t.Errorf("cursor=%q 报错 = %v, 期望含 %q", tc.cursor, derr, tc.want)
		}
	}
}

// TestPlanEventAwaitTimeoutShape 钉住「等待超时」的返回形态：
// timedOut=true（**不是**错误）+ terminal=false + nextAction.type=loop。
func TestPlanEventAwaitTimeoutShape(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSeedPlan(t, s, "p9", "u1", "PENDING", "sess-1", "conv-1", 1)

	content, err := mcpAwaitPlanResult(nil, planEventUser("u1"), map[string]any{
		"planId": "p9", "timeoutSeconds": 1,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	if out["timedOut"] != true {
		t.Errorf("timedOut = %v, 期望 true（超时不是错误）", out["timedOut"])
	}
	if out["terminal"] != false {
		t.Errorf("terminal = %v, 期望 false", out["terminal"])
	}
	if out["status"] != "PENDING" {
		t.Errorf("status = %v, 期望 PENDING", out["status"])
	}
	if out["busy"] != false {
		t.Errorf("busy = %v, 期望 false", out["busy"])
	}
	if _, ok := out["hint"]; !ok {
		t.Error("缺 hint")
	}
	next, ok := out["nextAction"].(map[string]any)
	if !ok {
		t.Fatalf("nextAction 形态错误: %v", out["nextAction"])
	}
	if next["type"] != "loop" {
		t.Errorf("nextAction.type = %v, 期望 loop", next["type"])
	}
	if next["tool"] != "await_plan_result" {
		t.Errorf("nextAction.tool = %v, 期望 await_plan_result", next["tool"])
	}
}

// TestPlanEventAwaitApprovedShape 钉住「已审批」的立即返回形态。
func TestPlanEventAwaitApprovedShape(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p10", "u1", "APPROVED", "sess-1", "conv-1", 1)
	planEventPublishText(t, plan, "approved", "plan approved")

	content, err := mcpAwaitPlanResult(nil, planEventUser("u1"), map[string]any{
		"planId": "p10", "timeoutSeconds": 1,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	if out["status"] != "APPROVED" {
		t.Errorf("status = %v, 期望 APPROVED", out["status"])
	}
	if out["timedOut"] != false {
		t.Errorf("timedOut = %v, 期望 false", out["timedOut"])
	}
	if out["approvalToken"] != "tok-p10" {
		t.Errorf("approvalToken = %v, 期望 tok-p10", out["approvalToken"])
	}
	if _, ok := out["replay"]; !ok {
		t.Error("缺 replay")
	}
	if out["latestSeq"] == nil {
		t.Error("缺 latestSeq")
	}
	next, _ := out["nextAction"].(map[string]any)
	if next["type"] != "call_tool" || next["tool"] != "apply_plan_after_approval" {
		t.Errorf("nextAction = %v, 期望 call_tool/apply_plan_after_approval", next)
	}
}

// TestPlanEventAwaitTerminalShape 钉住终态的返回形态（terminal=true + stop 型 nextAction）。
func TestPlanEventAwaitTerminalShape(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSeedPlan(t, s, "p11", "u1", "APPLIED", "sess-1", "conv-1", 1)

	content, err := mcpAwaitPlanResult(nil, planEventUser("u1"), map[string]any{"planId": "p11"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	if out["terminal"] != true {
		t.Errorf("terminal = %v, 期望 true", out["terminal"])
	}
	next, _ := out["nextAction"].(map[string]any)
	if next["type"] != "stop" {
		t.Errorf("nextAction.type = %v, 期望 stop", next["type"])
	}
}

// TestPlanEventAwaitPlanEvents 钉住 await_plan_events：已有事件时立刻返回
// （上游 awaitScope 的 checkAgain = hasEventsAfter 语义）。
func TestPlanEventAwaitPlanEvents(t *testing.T) {
	s := newPlanEventServices(t)
	plan := planEventSeedPlan(t, s, "p14", "u1", "PENDING", "sess-1", "conv-1", 1)
	planEventPublishText(t, plan, "approved", "plan approved")

	content, err := mcpAwaitPlanEvents(nil, planEventUser("u1"), map[string]any{
		"scope": "user", "timeoutSeconds": 1,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	events, _ := out["events"].([]any)
	if len(events) != 1 {
		t.Fatalf("事件数 = %d, 期望 1", len(events))
	}
	if out["timedOut"] != false {
		t.Errorf("timedOut = %v, 期望 false（已有事件 ⇒ 立刻返回）", out["timedOut"])
	}
	if out["busy"] != false {
		t.Errorf("busy = %v, 期望 false", out["busy"])
	}
	if out["eventStreamUnavailable"] != false {
		t.Errorf("eventStreamUnavailable = %v, 期望 false", out["eventStreamUnavailable"])
	}
	next, _ := out["nextAction"].(map[string]any)
	if next["type"] != "loop" {
		t.Errorf("nextAction.type = %v, 期望 loop", next["type"])
	}
}

// TestPlanEventScopeValidation 钉住 scope 校验文案。
func TestPlanEventScopeValidation(t *testing.T) {
	// 起一套内存库（隔离全局 Current()），但 scope 校验发生在任何 DB 访问之前。
	_ = newPlanEventServices(t)

	content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{"scope": "task"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	text := mcpContentText(content)
	if want := "scope=task requires taskId"; !strings.Contains(text, want) {
		t.Errorf("返回体 = %s, 期望含 %q", text, want)
	}

	content2, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{"scope": "bogus"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	text2 := mcpContentText(content2)
	if want := "invalid scope 'bogus'; expected 'task' or 'user'"; !strings.Contains(text2, want) {
		t.Errorf("返回体 = %s, 期望含 %q", text2, want)
	}
}

// TestPlanEventStreamDisabled 钉住 planEventStreamEnabled=false ⇒ eventStreamUnavailable。
func TestPlanEventStreamDisabled(t *testing.T) {
	s := newPlanEventServices(t)
	cfg := sysconf.DefaultMcp()
	cfg.PlanEventStreamEnabled = false
	planEventSetMcpConf(t, s, cfg)

	content, err := mcpListPlanEvents(nil, planEventUser("u1"), map[string]any{"scope": "user"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	if out["eventStreamUnavailable"] != true {
		t.Errorf("eventStreamUnavailable = %v, 期望 true", out["eventStreamUnavailable"])
	}
	reason, _ := out["reason"].(string)
	if !strings.Contains(reason, "planEventStreamEnabled=false") {
		t.Errorf("reason = %q, 期望含 planEventStreamEnabled=false", reason)
	}
}

// TestPlanEventApplyAfterApprovalTerminal 钉住 apply_plan_after_approval
// 对终态计划的返回（alreadyApplied=true，不重复执行）。
//
// ⚠️ 必须带**同一个** taskId：上游 apply_plan_after_approval 在任何状态分支之前
// 先做 taskId 亲和性校验（PlanToolset.java:1355）⇒ plan 声明了 clientTaskId
// 而调用方不带 / 带错 taskId，都会被拒（见 TestPlanEventApplyAfterApprovalTaskMismatch）。
func TestPlanEventApplyAfterApprovalTerminal(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSeedPlan(t, s, "p12", "u1", "APPLIED", "sess-1", "conv-1", 1)

	content, err := mcpApplyPlanAfterApproval(nil, planEventUser("u1"), map[string]any{
		"planId": "p12", "taskId": "conv-1",
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	if out["alreadyApplied"] != true {
		t.Errorf("alreadyApplied = %v, 期望 true", out["alreadyApplied"])
	}
	if out["applying"] != false {
		t.Errorf("applying = %v, 期望 false", out["applying"])
	}
	if out["success"] != true {
		t.Errorf("success = %v, 期望 true（APPLIED 视作成功）", out["success"])
	}
	if out["planStatus"] != "APPLIED" {
		t.Errorf("planStatus = %v, 期望 APPLIED", out["planStatus"])
	}
}

// TestPlanEventApplyAfterApprovalTaskMismatch 钉住 taskId 亲和性校验
// （上游 McpChangePlanService.checkTaskAffinity :918-930，
//
//	调用点 PlanToolset.java:1355）。
func TestPlanEventApplyAfterApprovalTaskMismatch(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSeedPlan(t, s, "p13", "u1", "APPROVED", "sess-1", "conv-1", 1)

	// 不带 taskId ⇒ 拒绝。
	content, err := mcpApplyPlanAfterApproval(nil, planEventUser("u1"), map[string]any{"planId": "p13"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	text := mcpContentText(content)
	want := "taskId does not match plan p13: apply requires the same taskId that created the plan"
	if !strings.Contains(text, want) {
		t.Errorf("返回体 = %s, 期望含 %q", text, want)
	}

	// 带错的 taskId ⇒ 同样拒绝。
	content2, err := mcpApplyPlanAfterApproval(nil, planEventUser("u1"), map[string]any{
		"planId": "p13", "taskId": "conv-other",
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	if text2 := mcpContentText(content2); !strings.Contains(text2, want) {
		t.Errorf("返回体 = %s, 期望含 %q", text2, want)
	}
}

// TestPlanEventApplyAfterApprovalOwnerForbidden 钉住归属校验。
func TestPlanEventApplyAfterApprovalOwnerForbidden(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSeedPlan(t, s, "p13", "u1", "APPROVED", "sess-1", "conv-1", 1)

	content, err := mcpApplyPlanAfterApproval(nil, planEventUser("u2"), map[string]any{"planId": "p13"})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	text := mcpContentText(content)
	if want := "only the plan owner can"; !strings.Contains(text, want) {
		t.Errorf("返回体 = %s, 期望含 %q", text, want)
	}
}

// TestPlanEventAwaitResultsBatch 钉住批量等待的归类与 planIds 校验。
func TestPlanEventAwaitResultsBatch(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSeedPlan(t, s, "q1", "u1", "APPROVED", "sess-1", "conv-1", 1)
	planEventSeedPlan(t, s, "q2", "u1", "PENDING", "sess-1", "conv-1", 1)

	content, err := mcpAwaitPlanResults(nil, planEventUser("u1"), map[string]any{
		"planIds": []any{"q1", "q2"}, "timeoutSeconds": 1,
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	out := planEventToolJSON(t, content)
	approved, _ := out["approvedPlanIds"].([]any)
	if len(approved) != 1 || approved[0] != "q1" {
		t.Errorf("approvedPlanIds = %v, 期望 [q1]", approved)
	}
	pending, _ := out["pendingPlanIds"].([]any)
	if len(pending) != 1 || pending[0] != "q2" {
		t.Errorf("pendingPlanIds = %v, 期望 [q2]", pending)
	}
	if _, ok := out["nextActions"]; !ok {
		t.Error("缺 nextActions")
	}
	cursor, _ := out["cursor"].(string)
	if !strings.HasPrefix(cursor, "v1:") {
		t.Errorf("cursor = %q, 期望形如 v1:<planId>=<seq>", cursor)
	}

	empty, err := mcpAwaitPlanResults(nil, planEventUser("u1"), map[string]any{"planIds": []any{}})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	if want := "planIds is required: pass 1..20 planIds"; !strings.Contains(mcpContentText(empty), want) {
		t.Errorf("返回体 = %s, 期望含 %q", mcpContentText(empty), want)
	}

	bad, err := mcpAwaitPlanResults(nil, planEventUser("u1"), map[string]any{
		"planIds": []any{"a", "b"}, "waitFor": "nope",
	})
	if err != nil {
		t.Fatalf("工具不应返回 Go error: %v", err)
	}
	if want := "invalid waitFor 'nope'"; !strings.Contains(mcpContentText(bad), want) {
		t.Errorf("返回体 = %s, 期望含 %q", mcpContentText(bad), want)
	}
}

// #114：autoContinueAfterApproval=false 时三处门必须生效。
func TestAutoContinueGateOff(t *testing.T) {
	s := newPlanEventServices(t)
	planEventSetMcpConf(t, s, &sysconf.ConfigMcp{AutoContinueAfterApproval: false})
	planEventSeedPlan(t, s, "p114", "u1", "APPROVED", "sess-1", "conv-1", 1)
	planEventPublishText(t, planEventSeedPlan(t, s, "p114b", "u1", "APPROVED", "s", "c", 1), "approved", "ok")

	user := planEventUser("u1")
	// await_plan_result：门关时不回传 approvalToken 键。
	content, err := mcpAwaitPlanResult(nil, user, map[string]any{"planId": "p114", "timeoutSeconds": 1})
	if err != nil {
		t.Fatalf("await err: %v", err)
	}
	out := planEventToolJSON(t, content)
	if _, ok := out["approvalToken"]; ok {
		t.Errorf("门关时 await_plan_result 不得含 approvalToken: %v", out["approvalToken"])
	}
	// get_plan_approve_status：门关时 approvalToken 为 null。
	out2, err := mcpGetPlanApproveStatus(nil, user, map[string]any{"planId": "p114"})
	if err != nil {
		t.Fatalf("get_plan_approve_status err: %v", err)
	}
	text2, isErr2 := planOutText(t, out2)
	if isErr2 {
		t.Fatalf("get_plan_approve_status 不应 isError: %s", text2)
	}
	var m2 map[string]any
	if err := json.Unmarshal([]byte(text2), &m2); err != nil {
		t.Fatalf("解析返回体失败: %v", err)
	}
	if v, ok := m2["approvalToken"]; !ok || v != nil {
		t.Errorf("门关时 approvalToken 应为 null: ok=%v v=%v", ok, v)
	}
	// apply_plan_after_approval：省略 token 必须拒绝。
	out3, err := mcpApplyPlanAfterApproval(nil, user, map[string]any{"planId": "p114"})
	if err != nil {
		t.Fatalf("apply_after_approval err: %v", err)
	}
	text3, isErr3 := planOutText(t, out3)
	if !isErr3 || !strings.Contains(text3, "auto-continue is disabled") {
		t.Errorf("门关省略 token 应拒绝并含上游文案，实际 isErr=%v text=%s", isErr3, text3)
	}
}
