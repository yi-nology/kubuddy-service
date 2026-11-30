package service

// 变更计划「恢复 × apply」全链路 CAS 单测（审计项 1）：
//
//   - 恢复：计划已离开 APPLYING ⇒ plan 与 step 一行都不改（并发安全中止）
//   - 恢复：APPLYING 收敛状态矩阵（全成功 / 有失败 / 全失败 / 残留 PENDING / 空步骤）
//   - apply 三道 CAS：入口 markApplyingByToken、每步前 header、收尾 finalize
//   - CAS 失败 ⇒ 干净中止（不执行子工具、头部不覆写、响应反映库中真实状态）
//
// 测试不依赖外部数据库：sqlite 内存库。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newPlanCASServices 起一套内存库上的服务集合，并把进程级 Current() 指向它
// （mcpApplyPlan 经 Current() 取 DB）。测试结束恢复原值。
func newPlanCASServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:plancas_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{}); err != nil {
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

// seedPlanRow 造一行变更计划。
func seedPlanRow(t *testing.T, s *Services, id, status, token string, expiresAt *time.Time) {
	t.Helper()
	p := &db.TableMCPChangePlan{
		ID:          id,
		UserID:      "u1",
		Description: "cas test",
		Status:      status,
		CreateTime:  time.Now().Add(-time.Hour),
		ExpiresAt:   expiresAt,
	}
	if token != "" {
		p.ApprovalToken = &token
	}
	if err := s.DB.Create(p).Error; err != nil {
		t.Fatalf("造 plan %s 失败: %v", id, err)
	}
}

// seedPlanStep 造一行变更步骤。
func seedPlanStep(t *testing.T, s *Services, id, planID, tool, status string, seq int) {
	t.Helper()
	st := &db.TableMCPChangePlanStep{
		ID:          id,
		PlanID:      planID,
		Seq:         seq,
		ToolName:    tool,
		Description: "step",
		Approved:    true,
		Status:      status,
		CreateTime:  time.Now(),
	}
	if err := s.DB.Create(st).Error; err != nil {
		t.Fatalf("造 step %s 失败: %v", id, err)
	}
}

// reloadPlan 重新读取计划行。
func reloadPlan(t *testing.T, s *Services, id string) *db.TableMCPChangePlan {
	t.Helper()
	p, err := s.loadPlan(id)
	if err != nil {
		t.Fatalf("重读 plan %s 失败: %v", id, err)
	}
	return p
}

// reloadStep 重新读取步骤行。
func reloadStep(t *testing.T, s *Services, id string) *db.TableMCPChangePlanStep {
	t.Helper()
	var st db.TableMCPChangePlanStep
	if err := s.DB.Where("id = ?", id).First(&st).Error; err != nil {
		t.Fatalf("重读 step %s 失败: %v", id, err)
	}
	return &st
}

// planOutText 从 MCP 返回结构里取 isError 与裸 JSON 文本。
func planOutText(t *testing.T, out *orderedmap.Map) (string, bool) {
	t.Helper()
	if out == nil {
		t.Fatal("返回结构为 nil")
	}
	isErr, _ := out.Get("isError")
	items, _ := out.Get("content")
	list, ok := items.([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("content 形态异常: %#v", items)
	}
	m, ok := list[0].(*orderedmap.Map)
	if !ok {
		t.Fatalf("content[0] 形态异常: %#v", list[0])
	}
	tv, _ := m.Get("text")
	text, _ := tv.(string)
	flag, _ := isErr.(bool)
	return text, flag
}

// ---------------------------------------------------------------------------
// 恢复侧
// ---------------------------------------------------------------------------

// TestPlanRecoverOneAbortsWhenPlanLeftApplying 钉住恢复的 plan 级 CAS：
// 计划已被并发带出 APPLYING（如正常 apply 已收尾成 APPLIED）⇒ 一行都不改。
func TestPlanRecoverOneAbortsWhenPlanLeftApplying(t *testing.T) {
	s := newPlanCASServices(t)
	future := time.Now().Add(20 * time.Minute)
	seedPlanRow(t, s, "p_done", "APPLIED", "at-x", &future)
	seedPlanStep(t, s, "st1", "p_done", "list_clusters", "PENDING", 1)

	before := reloadPlan(t, s, "p_done")
	if err := s.planRecoverOne(before); err != nil {
		t.Fatalf("planRecoverOne 返回错误: %v", err)
	}
	after := reloadPlan(t, s, "p_done")
	if after.Status != "APPLIED" {
		t.Errorf("状态被改写: got=%s, want=APPLIED", after.Status)
	}
	if after.ApplyFinishedAt != nil && after.ApplyFinishedAt.After(time.Now().Add(-30*time.Minute)) {
		t.Errorf("apply_finished_at 被覆写为近期时间: %v", after.ApplyFinishedAt)
	}
	if st := reloadStep(t, s, "st1"); st.Status != "PENDING" {
		t.Errorf("step 被改写: got=%s, want=PENDING（CAS 未命中时不得动 step）", st.Status)
	}
}

// TestPlanRecoverOneWritesRecoveredAudit 钉住恢复点的审计行
// （对齐原版 McpAuditAppender.recordPlanRecovered:968-984：
// method=MCP/plan_recovered、client_kind=internal、user=system）。
func TestPlanRecoverOneWritesRecoveredAudit(t *testing.T) {
	s := newPlanCASServices(t)
	future := time.Now().Add(20 * time.Minute)
	seedPlanRow(t, s, "p_rec", "APPLYING", "at-rec", &future)
	seedPlanStep(t, s, "st1", "p_rec", "list_clusters", "APPLIED", 1)

	got := captureMCPAudit(t)
	plan := reloadPlan(t, s, "p_rec")
	if err := s.planRecoverOne(plan); err != nil {
		t.Fatalf("planRecoverOne 返回错误: %v", err)
	}
	var row *db.TableAuditEvent
	for _, e := range *got {
		if derefStr(e.Method) == "MCP/plan_recovered" {
			row = e
		}
	}
	if row == nil {
		t.Fatalf("未捕获到 MCP/plan_recovered 审计行（捕获 %d 条）", len(*got))
	}
	if got := derefStr(row.ClientKind); got != "internal" {
		t.Errorf("client_kind = %q, 期望 internal", got)
	}
	if got := derefStr(row.UserID); got != "system" {
		t.Errorf("user_id = %q, 期望 system", got)
	}
	if got := derefStr(row.Instance); got != "p_rec" {
		t.Errorf("instance = %q, 期望 p_rec", got)
	}
	if len(row.RespBody) == 0 {
		t.Error("resp 信封不应为空")
	}
}

// TestPlanRecoverOneConvergesStuckApplying 收敛状态矩阵（对齐原 recoverOne 分支）。
func TestPlanRecoverOneConvergesStuckApplying(t *testing.T) {
	cases := []struct {
		name           string
		stepStatuses   []string
		wantFinal      string
		wantStepStatus []string
	}{
		{
			name:           "全APPLIED⇒APPLIED",
			stepStatuses:   []string{"APPLIED", "APPLIED"},
			wantFinal:      "APPLIED",
			wantStepStatus: []string{"APPLIED", "APPLIED"},
		},
		{
			name:           "有成功有失败⇒PARTIAL_APPLIED",
			stepStatuses:   []string{"APPLIED", "FAILED"},
			wantFinal:      "PARTIAL_APPLIED",
			wantStepStatus: []string{"APPLIED", "FAILED"},
		},
		{
			name:           "全失败⇒FAILED",
			stepStatuses:   []string{"FAILED"},
			wantFinal:      "FAILED",
			wantStepStatus: []string{"FAILED"},
		},
		{
			name:           "残留PENDING⇒PARTIAL_APPLIED且置SKIPPED",
			stepStatuses:   []string{"APPLIED", "PENDING"},
			wantFinal:      "PARTIAL_APPLIED",
			wantStepStatus: []string{"APPLIED", "SKIPPED"},
		},
		{
			name:           "残留DRY_RUN_OK⇒置SKIPPED",
			stepStatuses:   []string{"APPLIED", "DRY_RUN_OK"},
			wantFinal:      "PARTIAL_APPLIED",
			wantStepStatus: []string{"APPLIED", "SKIPPED"},
		},
		{
			name:           "空步骤⇒APPLIED",
			stepStatuses:   nil,
			wantFinal:      "APPLIED",
			wantStepStatus: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newPlanCASServices(t)
			future := time.Now().Add(20 * time.Minute)
			stuckAt := time.Now().Add(-11 * time.Minute)
			p := &db.TableMCPChangePlan{
				ID:             "p_stuck",
				UserID:         "u1",
				Description:    "stuck",
				Status:         "APPLYING",
				CreateTime:     time.Now().Add(-time.Hour),
				ApplyStartedAt: &stuckAt,
				ExpiresAt:      &future,
			}
			if err := s.DB.Create(p).Error; err != nil {
				t.Fatalf("造计划失败: %v", err)
			}
			for i, st := range tc.stepStatuses {
				seedPlanStep(t, s, fmt.Sprintf("st_%d", i), "p_stuck", "list_clusters", st, i+1)
			}
			if err := s.planRecoverOne(p); err != nil {
				t.Fatalf("planRecoverOne 返回错误: %v", err)
			}
			got := reloadPlan(t, s, "p_stuck")
			if got.Status != tc.wantFinal {
				t.Errorf("终态 = %s, want %s", got.Status, tc.wantFinal)
			}
			if got.ApplyFinishedAt == nil {
				t.Error("apply_finished_at 应被写入")
			}
			for i, want := range tc.wantStepStatus {
				st := reloadStep(t, s, fmt.Sprintf("st_%d", i))
				if st.Status != want {
					t.Errorf("step[%d] 状态 = %s, want %s", i, st.Status, want)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// apply 三道 CAS
// ---------------------------------------------------------------------------

// TestPlanMarkApplyingCAS 入口 CAS 状态矩阵（对齐 markApplyingByToken）。
func TestPlanMarkApplyingCAS(t *testing.T) {
	future := func() *time.Time { v := time.Now().Add(10 * time.Minute); return &v }
	past := func() *time.Time { v := time.Now().Add(-time.Minute); return &v }

	cases := []struct {
		name      string
		status    string
		token     string
		expires   *time.Time
		wantOK    bool
		wantAfter string
	}{
		{name: "APPROVED+有效token+未过期⇒命中", status: "APPROVED", token: "at-ok", expires: future(), wantOK: true, wantAfter: "APPLYING"},
		{name: "APPROVED+已过期⇒拒绝", status: "APPROVED", token: "at-ok", expires: past(), wantOK: false, wantAfter: "APPROVED"},
		{name: "APPROVED+expires为NULL⇒拒绝", status: "APPROVED", token: "at-ok", expires: nil, wantOK: false, wantAfter: "APPROVED"},
		{name: "PENDING+token⇒拒绝", status: "PENDING", token: "at-ok", expires: future(), wantOK: false, wantAfter: "PENDING"},
		{name: "APPROVED+错误token⇒拒绝", status: "APPROVED", token: "at-bad", expires: future(), wantOK: false, wantAfter: "APPROVED"},
		{name: "已APPLIED+token⇒拒绝", status: "APPLIED", token: "at-ok", expires: future(), wantOK: false, wantAfter: "APPLIED"},
		{name: "已APPLYING+token⇒拒绝(防重复消费)", status: "APPLYING", token: "at-ok", expires: future(), wantOK: false, wantAfter: "APPLYING"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newPlanCASServices(t)
			seedPlanRow(t, s, "p1", tc.status, tc.token, tc.expires)
			ok, err := s.planMarkApplyingCAS("p1", "at-ok", time.Now())
			if err != nil {
				t.Fatalf("CAS 执行错误: %v", err)
			}
			if ok != tc.wantOK {
				t.Errorf("affected 判定 = %v, want %v", ok, tc.wantOK)
			}
			got := reloadPlan(t, s, "p1")
			if got.Status != tc.wantAfter {
				t.Errorf("状态 = %s, want %s", got.Status, tc.wantAfter)
			}
			if tc.wantOK && got.ApplyStartedAt == nil {
				t.Error("命中时应写入 apply_started_at")
			}
		})
	}
}

// TestPlanStepHeaderCAS 每步前 header CAS（对齐 updateHeaderIfApplying）。
func TestPlanStepHeaderCAS(t *testing.T) {
	s := newPlanCASServices(t)
	future := time.Now().Add(10 * time.Minute)
	seedPlanRow(t, s, "p_step", "APPLYING", "at-x", &future)

	ok, err := s.planStepHeaderCAS("p_step", "st1")
	if err != nil || !ok {
		t.Fatalf("APPLYING 态应命中: ok=%v err=%v", ok, err)
	}
	if got := reloadPlan(t, s, "p_step"); got.CurrentStepID == nil || *got.CurrentStepID != "st1" {
		t.Errorf("current_step_id 未写入: %v", got.CurrentStepID)
	}

	// 计划被并发带出 APPLYING ⇒ 必须 0 行
	_ = s.DB.Model(&db.TableMCPChangePlan{}).Where("id = ?", "p_step").
		Updates(map[string]any{"status": "APPLIED"}).Error
	ok, err = s.planStepHeaderCAS("p_step", "st2")
	if err != nil {
		t.Fatalf("CAS 执行错误: %v", err)
	}
	if ok {
		t.Error("非 APPLYING 态必须 affected=0")
	}
	got := reloadPlan(t, s, "p_step")
	if got.Status != "APPLIED" || *got.CurrentStepID != "st1" {
		t.Errorf("CAS 未命中时头部不得被改: status=%s current=%s", got.Status, *got.CurrentStepID)
	}
}

// TestPlanFinalizeCAS 收尾 CAS（对齐 finalizeIfApplying）。
func TestPlanFinalizeCAS(t *testing.T) {
	s := newPlanCASServices(t)
	future := time.Now().Add(10 * time.Minute)
	cur := "st1"
	seedPlanRow(t, s, "p_fin", "APPLYING", "at-x", &future)
	if err := s.DB.Model(&db.TableMCPChangePlan{}).Where("id = ?", "p_fin").
		Updates(map[string]any{"current_step_id": cur}).Error; err != nil {
		t.Fatalf("预置 current_step_id 失败: %v", err)
	}

	ok, err := s.planFinalizeCAS("p_fin", "PARTIAL_APPLIED", time.Now())
	if err != nil || !ok {
		t.Fatalf("APPLYING 态应命中: ok=%v err=%v", ok, err)
	}
	got := reloadPlan(t, s, "p_fin")
	if got.Status != "PARTIAL_APPLIED" {
		t.Errorf("状态 = %s, want PARTIAL_APPLIED", got.Status)
	}
	if got.CurrentStepID != nil {
		t.Errorf("current_step_id 应清空, got=%s", *got.CurrentStepID)
	}
	if got.ApplyFinishedAt == nil {
		t.Error("apply_finished_at 应写入")
	}

	// 非 APPLYING 态 ⇒ affected=0，头部保持不动
	_ = s.DB.Model(&db.TableMCPChangePlan{}).Where("id = ?", "p_fin").
		Updates(map[string]any{"status": "APPLIED"}).Error
	ok, err = s.planFinalizeCAS("p_fin", "FAILED", time.Now())
	if err != nil {
		t.Fatalf("CAS 执行错误: %v", err)
	}
	if ok {
		t.Error("非 APPLYING 态必须 affected=0")
	}
	if got := reloadPlan(t, s, "p_fin"); got.Status != "APPLIED" {
		t.Errorf("CAS 未命中时状态不得覆写: %s", got.Status)
	}
}

// ---------------------------------------------------------------------------
// mcpApplyPlan 端到端（入口 + 每步 + 收尾）
// ---------------------------------------------------------------------------

// TestMcpApplyPlanEntryRejectsExpiredApproval 入口 CAS 拒绝过期审批：
// 状态预检（APPROVED）能过，但 CAS 的 expires_at > now 不过 ⇒ 干净中止，
// 计划与 step 原封不动，文案对齐原版 consumeApprovalToken 空值分支。
func TestMcpApplyPlanEntryRejectsExpiredApproval(t *testing.T) {
	s := newPlanCASServices(t)
	past := time.Now().Add(-time.Minute)
	seedPlanRow(t, s, "p_exp", "APPROVED", "at-exp", &past)
	seedPlanStep(t, s, "st_exp", "p_exp", "list_clusters", "PENDING", 1)

	c := app.NewContext(0)
	user := &auth.User{ID: "u1", Username: "u1"}
	out, err := mcpApplyPlan(c, user, map[string]any{
		"planId":        "p_exp",
		"approvalToken": "at-exp",
	})
	if err != nil {
		t.Fatalf("mcpApplyPlan 返回 error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if !isErr {
		t.Error("过期审批必须 isError=true")
	}
	if !strings.Contains(text, "invalid or already-consumed approval token") {
		t.Errorf("文案应为原版 consumed 分支, got: %s", text)
	}
	if got := reloadPlan(t, s, "p_exp"); got.Status != "APPROVED" {
		t.Errorf("入口 CAS 拒绝后状态不得变: %s", got.Status)
	}
	if st := reloadStep(t, s, "st_exp"); st.Status != "PENDING" {
		t.Errorf("入口 CAS 拒绝后 step 不得执行: %s", st.Status)
	}
}

// TestMcpApplyPlanHappyPathCAS 正常链路：入口 CAS 命中 → APPLYING → 每步 CAS →
// 收尾 CAS 命中 → APPLIED（防止 CAS 改造把正常路径打断）。
func TestMcpApplyPlanHappyPathCAS(t *testing.T) {
	s := newPlanCASServices(t)
	RegisterMCPHandler("plan_cas_noop", func(*app.RequestContext, *auth.User, map[string]any) (*orderedmap.Map, error) {
		return mcpPlanText(`{"success":true}`), nil
	})
	future := time.Now().Add(10 * time.Minute)
	seedPlanRow(t, s, "p_ok", "APPROVED", "at-ok", &future)
	seedPlanStep(t, s, "st_ok1", "p_ok", "plan_cas_noop", "PENDING", 1)
	seedPlanStep(t, s, "st_ok2", "p_ok", "plan_cas_noop", "PENDING", 2)

	c := app.NewContext(0)
	user := &auth.User{ID: "u1", Username: "u1"}
	out, err := mcpApplyPlan(c, user, map[string]any{"planId": "p_ok", "approvalToken": "at-ok"})
	if err != nil {
		t.Fatalf("mcpApplyPlan 返回 error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if isErr {
		t.Fatalf("正常链路不应 isError: %s", text)
	}
	if !strings.Contains(text, `"status":"APPLIED"`) {
		t.Errorf("终态应为 APPLIED, got: %s", text)
	}
	got := reloadPlan(t, s, "p_ok")
	if got.Status != "APPLIED" {
		t.Errorf("库中状态 = %s, want APPLIED", got.Status)
	}
	if got.ApplyFinishedAt == nil {
		t.Error("apply_finished_at 应写入")
	}
	for _, id := range []string{"st_ok1", "st_ok2"} {
		if st := reloadStep(t, s, id); st.Status != "APPLIED" {
			t.Errorf("step %s = %s, want APPLIED", id, st.Status)
		}
	}
}

// TestMcpApplyPlanConcurrentStateChangeAborts 并发状态变更矩阵：
// 第 1 步执行期间「并发方」把计划带出 APPLYING（模拟另一实例/恢复任务收尾）
//   - 第 2 步的 header CAS 必须失败 ⇒ 该步 FAILED「concurrent state change」
//   - 第 3 步（后续步）被 stopped 分支置 SKIPPED，不再执行子工具
//   - 收尾 CAS 失败 ⇒ 计划头部**不覆写**（保持并发方写入的 APPLIED），
//     响应反映库中真实状态（对齐原版 finalize 失败时 return registry.get）
func TestMcpApplyPlanConcurrentStateChangeAborts(t *testing.T) {
	s := newPlanCASServices(t)
	planID := "p_race"
	// 第 1 步的 handler 模拟并发方：把计划带出 APPLYING
	RegisterMCPHandler("plan_cas_mutator", func(*app.RequestContext, *auth.User, map[string]any) (*orderedmap.Map, error) {
		if err := s.DB.Model(&db.TableMCPChangePlan{}).Where("id = ?", planID).
			Updates(map[string]any{"status": "APPLIED"}).Error; err != nil {
			return nil, err
		}
		return mcpPlanText(`{"success":true}`), nil
	})
	RegisterMCPHandler("plan_cas_noop2", func(*app.RequestContext, *auth.User, map[string]any) (*orderedmap.Map, error) {
		return mcpPlanText(`{"success":true}`), nil
	})

	future := time.Now().Add(10 * time.Minute)
	seedPlanRow(t, s, planID, "APPROVED", "at-race", &future)
	seedPlanStep(t, s, "r1", planID, "plan_cas_mutator", "PENDING", 1)
	seedPlanStep(t, s, "r2", planID, "plan_cas_noop2", "PENDING", 2)
	seedPlanStep(t, s, "r3", planID, "plan_cas_noop2", "PENDING", 3)

	c := app.NewContext(0)
	user := &auth.User{ID: "u1", Username: "u1"}
	out, err := mcpApplyPlan(c, user, map[string]any{"planId": planID, "approvalToken": "at-race"})
	if err != nil {
		t.Fatalf("mcpApplyPlan 返回 error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if isErr {
		t.Fatalf("finalize CAS 失败不是协议错误, got: %s", text)
	}
	// 1) 计划头部不被覆写：保持并发方写的 APPLIED（若收尾 CAS 无条件执行会变 PARTIAL_APPLIED）
	got := reloadPlan(t, s, planID)
	if got.Status != "APPLIED" {
		t.Errorf("头部被覆写: status=%s, want APPLIED（finalize CAS 应失败）", got.Status)
	}
	// 2) 响应反映库中真实状态
	if !strings.Contains(text, `"status":"APPLIED"`) {
		t.Errorf("响应状态应反映库中真实状态, got: %s", text)
	}
	// 3) 第 1 步已执行成功
	if st := reloadStep(t, s, "r1"); st.Status != "APPLIED" {
		t.Errorf("r1 = %s, want APPLIED", st.Status)
	}
	// 4) 第 2 步 CAS 失败 ⇒ FAILED + concurrent state change 文案
	st2 := reloadStep(t, s, "r2")
	if st2.Status != "FAILED" {
		t.Errorf("r2 = %s, want FAILED", st2.Status)
	}
	if st2.ErrorMessage == nil || !strings.Contains(*st2.ErrorMessage, "concurrent state change") {
		t.Errorf("r2 错误文案应含 concurrent state change, got: %v", st2.ErrorMessage)
	}
	// 5) 第 3 步被 SKIPPED，未执行
	if st := reloadStep(t, s, "r3"); st.Status != "SKIPPED" {
		t.Errorf("r3 = %s, want SKIPPED", st.Status)
	}
}
