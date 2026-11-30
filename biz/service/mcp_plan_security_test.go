package service

// MCP 计划/审批面安全修复单测（对应本轮审计 10 项）：
//
//	H1  approve/reject/delete 归属校验 + delete 状态门
//	H2  MCP 侧 get_plan_approve_status / apply_plan 归属校验（token 不外泄）
//	M1  审批门 call 路径分派（gate ON/OFF）+ 白名单按未知工具拒绝
//	M2  部分审批：stepIds 未勾选步骤 SKIPPED，apply 跳过未批步骤
//	M3  reject 状态门（仅 PENDING/APPROVED）
//	M6  审计：tools/call 成功/失败、gate 拦截、plan 生命周期状态迁移
//	M9  GET /mcp 有效凭据不再 401（进 SSE 分流）
//	M10 approve 仅 PENDING + steps 非空
//	L2  AK.SK 认证三处（优先级 / Bearer 大小写 / missing credentials 文案）
//	L3  create 丢 clientName/sessionId、append 不写 dangerLevel
//
// 测试不依赖外部数据库：sqlite 内存库；审计经 mcpAuditInsertHook 接缝观察。

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------- 脚手架 ----------

// newPlanSecServices 起一套内存库服务集合，并把进程级 Current() 指向它。
func newPlanSecServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:plansec_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	models := []any{
		&db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{},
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

// setMCPConf 落一份 ConfigMcp（LoadMcp 读它）。
func setMCPConf(t *testing.T, s *Services, cfg *sysconf.ConfigMcp) {
	t.Helper()
	if err := s.Conf.Set("ConfigMcp", "cn.kuboard.systemconfig.config.ConfigMcp", "kuboard-server", cfg); err != nil {
		t.Fatalf("写 ConfigMcp 失败: %v", err)
	}
}

// captureMCPAudit 装上 MCP 审计接缝并返回收集器（测试结束还原）。
func captureMCPAudit(t *testing.T) *[]*db.TableAuditEvent {
	t.Helper()
	got := []*db.TableAuditEvent{}
	old := mcpAuditInsertHook
	mcpAuditInsertHook = func(_ *Services, e *db.TableAuditEvent) {
		got = append(got, e)
	}
	t.Cleanup(func() { mcpAuditInsertHook = old })
	return &got
}

// seedSecPlan 造一行变更计划（可指定 owner/status/token/过期时间）。
func seedSecPlan(t *testing.T, s *Services, id, owner, status, token string, expires *time.Time) {
	t.Helper()
	p := &db.TableMCPChangePlan{
		ID: id, UserID: owner, Description: "sec", Status: status,
		CreateTime: time.Now().Add(-time.Hour), ExpiresAt: expires,
	}
	if token != "" {
		p.ApprovalToken = &token
	}
	if err := s.DB.Create(p).Error; err != nil {
		t.Fatalf("造 plan %s 失败: %v", id, err)
	}
}

// seedSecStep 造一行变更步骤。
func seedSecStep(t *testing.T, s *Services, id, planID, tool, status string, seq int, approved bool) {
	t.Helper()
	// 状态码写 0：fixture 对齐原版建步形态（toStepEntity 落 primitive int 默认 0，
	// 非 null）。NULL 是原版只在脏数据行上才有的形态，正常路径不该由 fixture 造出来
	//（ISSUE-058③：planSteps 对 NULL 按原版语义 500）。
	st := &db.TableMCPChangePlanStep{
		ID: id, PlanID: planID, Seq: seq, ToolName: tool, Description: "step",
		Approved: approved, Status: status, CreateTime: time.Now(),
		DryRunStatusCode: new(0), ApplyStatusCode: new(0),
	}
	if err := s.DB.Create(st).Error; err != nil {
		t.Fatalf("造 step %s 失败: %v", id, err)
	}
}

// seedSecUserKey 造用户 + API Key（ConstantTimeEqualsHex 是裸字节比较）。
func seedSecUserKey(t *testing.T, s *Services, userID, ak, sk string) {
	t.Helper()
	name := userID
	u := &db.TableUser{ID: userID, Username: &name, Source: "dao", Status: "active"}
	if err := s.DB.Create(u).Error; err != nil {
		t.Fatalf("造 user %s 失败: %v", userID, err)
	}
	k := &db.TableUserKeySecret{ID: ak, KBUserID: userID, UserSource: "dao", Secret: sk, Status: "active"}
	if err := s.DB.Create(k).Error; err != nil {
		t.Fatalf("造 key %s 失败: %v", ak, err)
	}
}

// secUser 造一个认证用户。
func secUser(id string) *auth.User {
	return &auth.User{ID: id, Username: id, Source: "dao"}
}

// secFindAudit 按 method 找第一条审计行。
func secFindAudit(rows []*db.TableAuditEvent, method string) *db.TableAuditEvent {
	for _, e := range rows {
		if derefStr(e.Method) == method {
			return e
		}
	}
	return nil
}

// secCountAudit 统计 method 命中行数。
func secCountAudit(rows []*db.TableAuditEvent, method string) int {
	n := 0
	for _, e := range rows {
		if derefStr(e.Method) == method {
			n++
		}
	}
	return n
}

// secZlibText 解压审计行的 req/resp body。
func secZlibText(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	zr, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return "<not-zlib>"
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		return "<zlib-read-fail>"
	}
	return string(out)
}

// secLoadPlan 读回计划行。
func secLoadPlan(t *testing.T, s *Services, id string) *db.TableMCPChangePlan {
	t.Helper()
	p, err := s.loadPlan(id)
	if err != nil {
		t.Fatalf("读 plan %s 失败: %v", id, err)
	}
	return p
}

// secLoadStep 读回步骤行。
func secLoadStep(t *testing.T, s *Services, id string) *db.TableMCPChangePlanStep {
	t.Helper()
	var st db.TableMCPChangePlanStep
	if err := s.DB.Where("id = ?", id).First(&st).Error; err != nil {
		t.Fatalf("读 step %s 失败: %v", id, err)
	}
	return &st
}

// secParsePlanID 从 plan 工具结果文本里取 planId。
func secParsePlanID(t *testing.T, text string) string {
	t.Helper()
	var obj struct {
		PlanID string `json:"planId"`
	}
	if err := json.Unmarshal([]byte(text), &obj); err != nil || obj.PlanID == "" {
		t.Fatalf("解析 planId 失败: %s (%v)", text, err)
	}
	return obj.PlanID
}

// 审计/响应断言用的常量（避免在测试里散落原始字符串）。
const (
	secTrue  = "\"success\":true"
	secFalse = "\"success\":false"
	secFobn  = "\"error\":\"forbidden\""
)

// ---------- H1：归属校验 + delete 状态门 ----------

// TestPlanApproveRejectDeleteOwnerForbidden 钉住三处 403：
// 非 owner 调 approve/reject/delete 一律 403 forbidden Map，且计划不被改动。
func TestPlanApproveRejectDeleteOwnerForbidden(t *testing.T) {
	s := newPlanSecServices(t)
	future := time.Now().Add(10 * time.Minute)
	seedSecPlan(t, s, "p_own", "u1", "PENDING", "", &future)
	seedSecStep(t, s, "st_own", "p_own", "apply_k8s", "PENDING", 1, true)

	ownerCtx := auth.WithUser(context.Background(), secUser("u1"))
	otherCtx := auth.WithUser(context.Background(), secUser("u2"))

	t.Run("approve非owner403", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_own/approve")
		s.approvePlan(otherCtx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_own"})
		if got := c.Response.StatusCode(); got != http.StatusForbidden {
			t.Fatalf("状态码 = %d, want 403 (body=%s)", got, c.Response.Body())
		}
		body := string(c.Response.Body())
		for _, want := range []string{secFobn, "only the plan owner can operate on this plan", "p_own"} {
			if !strings.Contains(body, want) {
				t.Errorf("403 体缺少 %s: %s", want, body)
			}
		}
		p := secLoadPlan(t, s, "p_own")
		if p.Status != "PENDING" {
			t.Errorf("非 owner approve 后状态 = %s, want PENDING", p.Status)
		}
		if p.ApproverUserID != nil {
			t.Errorf("非 owner approve 不得写 approver: %s", *p.ApproverUserID)
		}
	})

	t.Run("reject非owner403", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_own/reject")
		s.rejectPlan(otherCtx, c, &model.ChangePlanControllerRejectPlanReq{PlanId: "p_own", Reason: "no"})
		if got := c.Response.StatusCode(); got != http.StatusForbidden {
			t.Fatalf("状态码 = %d, want 403", got)
		}
		if secLoadPlan(t, s, "p_own").Status != "PENDING" {
			t.Error("非 owner reject 后状态不得变")
		}
	})

	t.Run("delete非owner403", func(t *testing.T) {
		c := newFixCtx(http.MethodDelete, "/api/mcp.kuboard.cn/v4/change-plans/p_own")
		s.deletePlan(otherCtx, c, &model.ChangePlanControllerDeletePlanReq{PlanId: "p_own"})
		if got := c.Response.StatusCode(); got != http.StatusForbidden {
			t.Fatalf("状态码 = %d, want 403", got)
		}
		if _, err := s.loadPlan("p_own"); err != nil {
			t.Error("非 owner delete 后计划应仍在")
		}
	})

	t.Run("owner可批", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_own/approve")
		s.approvePlan(ownerCtx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_own"})
		if got := c.Response.StatusCode(); got != http.StatusOK {
			t.Fatalf("状态码 = %d (body=%s)", got, c.Response.Body())
		}
		if !strings.Contains(string(c.Response.Body()), secTrue) {
			t.Errorf("owner approve 应成功: %s", c.Response.Body())
		}
	})
}

// TestPlanDeleteStatusGate 钉住 delete 状态门（原 :243-250）：
// APPLIED 永不可删；未过期不可删；过期/EXPIRED 可删。
func TestPlanDeleteStatusGate(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	future := time.Now().Add(10 * time.Minute)

	cases := []struct {
		name    string
		status  string
		expires *time.Time
		wantOK  bool
		wantMsg string
	}{
		{name: "APPLIED不可删", status: "APPLIED", expires: &past, wantOK: false, wantMsg: "applied plan p_del cannot be deleted"},
		{name: "未过期不可删", status: "PENDING", expires: &future, wantOK: false, wantMsg: "is not expired (status=PENDING)"},
		{name: "已过期可删", status: "REJECTED", expires: &past, wantOK: true},
		{name: "EXPIRED态可删", status: "EXPIRED", expires: &future, wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newPlanSecServices(t)
			seedSecPlan(t, s, "p_del", "u1", tc.status, "", tc.expires)
			ctx := auth.WithUser(context.Background(), secUser("u1"))
			c := newFixCtx(http.MethodDelete, "/api/mcp.kuboard.cn/v4/change-plans/p_del")
			s.deletePlan(ctx, c, &model.ChangePlanControllerDeletePlanReq{PlanId: "p_del"})
			body := string(c.Response.Body())
			if tc.wantOK {
				if !strings.Contains(body, secTrue) {
					t.Fatalf("应删除成功, body=%s", body)
				}
				if _, err := s.loadPlan("p_del"); err == nil {
					t.Error("删除后计划行应不存在")
				}
				return
			}
			if !strings.Contains(body, secFalse) {
				t.Fatalf("应被拒绝, body=%s", body)
			}
			if !strings.Contains(body, tc.wantMsg) {
				t.Errorf("文案应含 %q, body=%s", tc.wantMsg, body)
			}
			if secLoadPlan(t, s, "p_del").Status != tc.status {
				t.Error("被拒后状态不得变")
			}
		})
	}
}

// ---------- M3：reject 状态门 ----------

// TestPlanRejectStateGate 钉住仅 PENDING/APPROVED 可拒（原 :196-199）。
func TestPlanRejectStateGate(t *testing.T) {
	future := time.Now().Add(10 * time.Minute)
	cases := []struct {
		status  string
		wantOK  bool
		wantMsg string
	}{
		{status: "PENDING", wantOK: true},
		{status: "APPROVED", wantOK: true},
		{status: "CREATED", wantOK: false, wantMsg: "cannot be rejected (current=CREATED)"},
		{status: "APPLIED", wantOK: false, wantMsg: "cannot be rejected (current=APPLIED)"},
		{status: "REJECTED", wantOK: false, wantMsg: "cannot be rejected (current=REJECTED)"},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			s := newPlanSecServices(t)
			seedSecPlan(t, s, "p_rej", "u1", tc.status, "", &future)
			ctx := auth.WithUser(context.Background(), secUser("u1"))
			c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p_rej/reject")
			s.rejectPlan(ctx, c, &model.ChangePlanControllerRejectPlanReq{PlanId: "p_rej", Reason: "nope"})
			body := string(c.Response.Body())
			if tc.wantOK {
				if !strings.Contains(body, secTrue) {
					t.Fatalf("应可拒, body=%s", body)
				}
				if got := secLoadPlan(t, s, "p_rej").Status; got != "REJECTED" {
					t.Errorf("状态 = %s, want REJECTED", got)
				}
				return
			}
			if !strings.Contains(body, secFalse) || !strings.Contains(body, tc.wantMsg) {
				t.Fatalf("文案应为 %q, body=%s", tc.wantMsg, body)
			}
			if got := secLoadPlan(t, s, "p_rej").Status; got != tc.status {
				t.Errorf("被拒后状态 = %s, want %s", got, tc.status)
			}
		})
	}
}

// ---------- M10：approve 状态门 + steps 非空 ----------

// TestPlanApproveGateAndEmptySteps 钉住：
// CREATED 不可批、空步骤不可批、PARTIAL_APPLIED 禁续批、APPROVED 幂等不写审计、
// PENDING 批准写 expires_at≈now+15min 与 approvalToken。
func TestPlanApproveGateAndEmptySteps(t *testing.T) {
	future := time.Now().Add(10 * time.Minute)

	t.Run("CREATED不可批", func(t *testing.T) {
		s := newPlanSecServices(t)
		seedSecPlan(t, s, "p_c", "u1", "CREATED", "", &future)
		ctx := auth.WithUser(context.Background(), secUser("u1"))
		c := newFixCtx(http.MethodPost, "/x")
		s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_c"})
		body := string(c.Response.Body())
		if !strings.Contains(body, "plan p_c is not PENDING (current=CREATED)") {
			t.Fatalf("CREATED 批准文案不符: %s", body)
		}
		if secLoadPlan(t, s, "p_c").Status != "CREATED" {
			t.Error("CREATED 批准失败后状态不得变")
		}
	})

	t.Run("空步骤不可批", func(t *testing.T) {
		s := newPlanSecServices(t)
		seedSecPlan(t, s, "p_e", "u1", "PENDING", "", &future)
		ctx := auth.WithUser(context.Background(), secUser("u1"))
		c := newFixCtx(http.MethodPost, "/x")
		s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_e"})
		body := string(c.Response.Body())
		if !strings.Contains(body, "plan p_e has no steps") {
			t.Fatalf("空步骤文案不符: %s", body)
		}
		if secLoadPlan(t, s, "p_e").Status != "PENDING" {
			t.Error("空步骤批准失败后状态不得变")
		}
	})

	t.Run("PARTIAL_APPLIED禁续批", func(t *testing.T) {
		s := newPlanSecServices(t)
		seedSecPlan(t, s, "p_pa", "u1", "PARTIAL_APPLIED", "", &future)
		seedSecStep(t, s, "st_pa", "p_pa", "apply_k8s", "SKIPPED", 1, false)
		ctx := auth.WithUser(context.Background(), secUser("u1"))
		c := newFixCtx(http.MethodPost, "/x")
		s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_pa"})
		body := string(c.Response.Body())
		if !strings.Contains(body, "resume apply is disabled") {
			t.Fatalf("续批禁用文案不符: %s", body)
		}
	})

	t.Run("APPROVED幂等不写审计", func(t *testing.T) {
		s := newPlanSecServices(t)
		seedSecPlan(t, s, "p_id", "u1", "APPROVED", "at-idem", &future)
		seedSecStep(t, s, "st_id", "p_id", "apply_k8s", "PENDING", 1, true)
		rows := captureMCPAudit(t)
		ctx := auth.WithUser(context.Background(), secUser("u1"))
		c := newFixCtx(http.MethodPost, "/x")
		s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_id"})
		body := string(c.Response.Body())
		if !strings.Contains(body, secTrue) || !strings.Contains(body, "at-idem") {
			t.Fatalf("幂等批准应原样返回: %s", body)
		}
		if got := secCountAudit(*rows, "MCP/plan_approved"); got != 0 {
			t.Errorf("幂等分支不应写审计, got=%d", got)
		}
		if p := secLoadPlan(t, s, "p_id"); p.ApprovalToken == nil || *p.ApprovalToken != "at-idem" {
			t.Error("幂等分支不得重发 token")
		}
	})

	t.Run("PENDING批准写expires与token", func(t *testing.T) {
		s := newPlanSecServices(t)
		seedSecPlan(t, s, "p_ok", "u1", "PENDING", "", &future)
		seedSecStep(t, s, "st_ok", "p_ok", "apply_k8s", "PENDING", 1, true)
		ctx := auth.WithUser(context.Background(), secUser("u1"))
		c := newFixCtx(http.MethodPost, "/x")
		before := time.Now()
		s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{PlanId: "p_ok"})
		if !strings.Contains(string(c.Response.Body()), secTrue) {
			t.Fatalf("批准应成功: %s", c.Response.Body())
		}
		p := secLoadPlan(t, s, "p_ok")
		if p.Status != "APPROVED" {
			t.Errorf("状态 = %s, want APPROVED", p.Status)
		}
		if p.ApprovalToken == nil || *p.ApprovalToken == "" {
			t.Error("批准应签发 approvalToken")
		}
		if p.ExpiresAt == nil {
			t.Fatal("批准必须写 expires_at")
		}
		wantMin, wantMax := before.Add(14*time.Minute), before.Add(16*time.Minute)
		if p.ExpiresAt.Before(wantMin) || p.ExpiresAt.After(wantMax) {
			t.Errorf("expires_at = %v, want ≈ now+15min", p.ExpiresAt)
		}
	})
}

// ---------- M2：部分审批 + apply 跳过 ----------

// TestPlanApprovePartialStepIdsSkipsDangerStep 钉住：
// stepIds 只勾 st1 ⇒ st2 approved=false 且 SKIPPED；apply 时 st2 不执行。
func TestPlanApprovePartialStepIdsSkipsDangerStep(t *testing.T) {
	s := newPlanSecServices(t)
	calls := 0
	RegisterMCPHandler("sec_ok_step", func(*app.RequestContext, *auth.User, map[string]any) (*orderedmap.Map, error) {
		calls++
		return mcpPlanText("{\"success\":true}"), nil
	})

	future := time.Now().Add(10 * time.Minute)
	seedSecPlan(t, s, "p_part", "u1", "PENDING", "", &future)
	seedSecStep(t, s, "st_p1", "p_part", "sec_ok_step", "PENDING", 1, true)
	seedSecStep(t, s, "st_p2", "p_part", "sec_ok_step", "PENDING", 2, true)

	ctx := auth.WithUser(context.Background(), secUser("u1"))
	c := newFixCtx(http.MethodPost, "/x")
	s.approvePlan(ctx, c, &model.ChangePlanControllerApprovePlanReq{
		PlanId: "p_part", StepIds: []string{"st_p1"},
	})
	if !strings.Contains(string(c.Response.Body()), secTrue) {
		t.Fatalf("部分审批应成功: %s", c.Response.Body())
	}
	st1 := secLoadStep(t, s, "st_p1")
	if !st1.Approved || st1.Status != "PENDING" {
		t.Errorf("st1 = approved:%v status:%s, want true/PENDING", st1.Approved, st1.Status)
	}
	st2 := secLoadStep(t, s, "st_p2")
	if st2.Approved || st2.Status != "SKIPPED" {
		t.Errorf("st2 = approved:%v status:%s, want false/SKIPPED", st2.Approved, st2.Status)
	}

	// apply：未批步骤必须跳过
	applyCtx := newFixCtx(http.MethodPost, "/mcp")
	out, err := mcpApplyPlan(applyCtx, secUser("u1"), map[string]any{
		"planId": "p_part", "approvalToken": derefStr(secLoadPlan(t, s, "p_part").ApprovalToken),
	})
	if err != nil {
		t.Fatalf("apply 返回 error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if isErr {
		t.Fatalf("apply 不应 isError: %s", text)
	}
	if !strings.Contains(text, "\"appliedCount\":1") || !strings.Contains(text, "\"skippedCount\":1") {
		t.Errorf("计数应为 applied=1 skipped=1, got: %s", text)
	}
	if calls != 1 {
		t.Errorf("子工具执行次数 = %d, want 1（st2 不得执行）", calls)
	}
	if got := secLoadStep(t, s, "st_p2").Status; got != "SKIPPED" {
		t.Errorf("st2 终态 = %s, want SKIPPED", got)
	}
	if got := secLoadStep(t, s, "st_p1").Status; got != "APPLIED" {
		t.Errorf("st1 终态 = %s, want APPLIED", got)
	}
	if got := secLoadPlan(t, s, "p_part").Status; got != "APPLIED" {
		t.Errorf("计划终态 = %s, want APPLIED", got)
	}
}

// ---------- H2：MCP 侧归属 ----------

// TestMcpGetPlanApproveStatusOwnerForbidden 钉住 get_plan_approve_status
// 非 owner ⇒ Forbidden（不回 token）；owner ⇒ 正常回 approvalToken（原 PlanToolset:212）。
func TestMcpGetPlanApproveStatusOwnerForbidden(t *testing.T) {
	s := newPlanSecServices(t)
	future := time.Now().Add(10 * time.Minute)
	seedSecPlan(t, s, "p_gs", "u1", "APPROVED", "tok-secret-123", &future)
	seedSecStep(t, s, "st_gs", "p_gs", "apply_k8s", "PENDING", 1, true)

	c := newFixCtx(http.MethodPost, "/mcp")
	out, err := mcpGetPlanApproveStatus(c, secUser("u2"), map[string]any{"planId": "p_gs"})
	if err != nil {
		t.Fatalf("非 owner 调用不应 error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if !isErr {
		t.Fatal("非 owner 必须 isError=true")
	}
	if !strings.Contains(text, "only the plan owner can get_approve_status this plan") {
		t.Errorf("Forbidden 文案不符: %s", text)
	}
	if strings.Contains(text, "tok-secret-123") {
		t.Errorf("非 owner 不得回 approvalToken: %s", text)
	}

	out2, err := mcpGetPlanApproveStatus(c, secUser("u1"), map[string]any{"planId": "p_gs"})
	if err != nil {
		t.Fatalf("owner 调用 error: %v", err)
	}
	text2, isErr2 := planOutText(t, out2)
	if isErr2 {
		t.Fatalf("owner 不应 isError: %s", text2)
	}
	if !strings.Contains(text2, "tok-secret-123") {
		t.Errorf("owner 应回 approvalToken: %s", text2)
	}
}

// TestMcpApplyPlanOwnerForbidden 钉住 apply 归属：token 对但非 owner ⇒ Forbidden，
// 且计划状态原封不动（不进 APPLYING、不写 apply_started_at）。
func TestMcpApplyPlanOwnerForbidden(t *testing.T) {
	s := newPlanSecServices(t)
	future := time.Now().Add(10 * time.Minute)
	seedSecPlan(t, s, "p_ap", "u1", "APPROVED", "tok-ap-1", &future)
	seedSecStep(t, s, "st_ap", "p_ap", "apply_k8s", "PENDING", 1, true)

	c := newFixCtx(http.MethodPost, "/mcp")
	out, err := mcpApplyPlan(c, secUser("u2"), map[string]any{
		"planId": "p_ap", "approvalToken": "tok-ap-1",
	})
	if err != nil {
		t.Fatalf("非 owner apply 不应 error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if !isErr {
		t.Fatal("非 owner apply 必须 isError=true")
	}
	if !strings.Contains(text, "only the plan owner can apply this plan") {
		t.Errorf("Forbidden 文案不符: %s", text)
	}
	p := secLoadPlan(t, s, "p_ap")
	if p.Status != "APPROVED" {
		t.Errorf("非 owner apply 后状态 = %s, want APPROVED", p.Status)
	}
	if p.ApplyStartedAt != nil {
		t.Error("非 owner apply 不得写 apply_started_at")
	}

	// token 校验仍排在归属之前（原版同序）
	out2, _ := mcpApplyPlan(c, secUser("u2"), map[string]any{
		"planId": "p_ap", "approvalToken": "wrong-token",
	})
	text2, _ := planOutText(t, out2)
	if !strings.Contains(text2, "invalid approval token") {
		t.Errorf("token 错误应先于归属校验: %s", text2)
	}
}

// ---------- M1：审批门 call 分派 + 白名单 ----------

// TestCallMCPToolApprovalGateDispatch 钉住 gate ON/OFF 分派与白名单：
// ON ⇒ 拦写工具（success:false 结果 + gate 审计）、放行 plan 工具；
// OFF ⇒ 拦 plan 工具、放行写工具；白名单外 ⇒ Unknown tool。
func TestCallMCPToolApprovalGateDispatch(t *testing.T) {
	s := newPlanSecServices(t)
	rows := captureMCPAudit(t)
	c := newFixCtx(http.MethodPost, "/mcp")
	user := secUser("u1")

	setMCPConf(t, s, &sysconf.ConfigMcp{
		Enabled: true, RequireApprovalForAgentWrites: true, ToolsWhiteList: []string{},
	})

	out, err := s.callMCPTool(c, user, "apply_k8s", map[string]any{"clusterId": "c1"})
	if err != nil {
		t.Fatalf("gate ON 拦截不应是 JSON-RPC error: %v", err)
	}
	text := mcpContentText(out)
	if !strings.Contains(text, "tool 'apply_k8s' is blocked: agent writes require plan approval") {
		t.Errorf("拦截文案不符: %s", text)
	}
	if !strings.Contains(text, "\"planRequired\":true") {
		t.Errorf("meta.planRequired 应为 true: %s", text)
	}
	if isErr, _ := out.Get("isError"); isErr != false {
		t.Error("拦截是工具正常返回，isError 应为 false")
	}
	gate := secFindAudit(*rows, "MCP/gate_blocked")
	if gate == nil {
		t.Fatal("gate 拦截必须落审计行")
	}
	if derefInt(gate.Status) != 403 {
		t.Errorf("gate 审计 status = %d, want 403", derefInt(gate.Status))
	}
	if derefStr(gate.RequestURI) != "/mcp/tools/apply_k8s" {
		t.Errorf("gate 审计 request_uri = %s", derefStr(gate.RequestURI))
	}
	if derefStr(gate.Verb) != "update" {
		t.Errorf("gate 审计 verb = %s, want update", derefStr(gate.Verb))
	}

	// gate ON：plan 工具可执行
	out2, err := s.callMCPTool(c, user, "create_plan", map[string]any{"description": "gate on"})
	if err != nil {
		t.Fatalf("gate ON 下 plan 工具应可执行: %v", err)
	}
	text2 := mcpContentText(out2)
	if strings.Contains(text2, "is blocked") {
		t.Fatalf("plan 工具在 gate ON 不应被拦: %s", text2)
	}
	if !strings.Contains(text2, "planId") {
		t.Fatalf("create_plan 结果形态异常: %s", text2)
	}

	// gate OFF：plan 工具被拦、写工具放行
	setMCPConf(t, s, &sysconf.ConfigMcp{
		Enabled: true, RequireApprovalForAgentWrites: false, ToolsWhiteList: []string{},
	})
	gateBefore := secCountAudit(*rows, "MCP/gate_blocked")

	out3, err := s.callMCPTool(c, user, "create_plan", map[string]any{"description": "gate off"})
	if err != nil {
		t.Fatalf("gate OFF 拦截不应是 JSON-RPC error: %v", err)
	}
	text3 := mcpContentText(out3)
	if !strings.Contains(text3, "tool 'create_plan' is blocked: plan tools are unavailable while approval gate is OFF") {
		t.Errorf("gate OFF 拦截文案不符: %s", text3)
	}
	if !strings.Contains(text3, "\"planRequired\":false") {
		t.Errorf("meta.planRequired 应为 false: %s", text3)
	}

	out4, err4 := s.callMCPTool(c, user, "apply_k8s", map[string]any{})
	blocked := false
	if err4 != nil {
		blocked = strings.Contains(err4.Error(), "is blocked") || strings.Contains(err4.Error(), "Unknown tool")
	} else {
		blocked = strings.Contains(mcpContentText(out4), "is blocked")
	}
	if blocked {
		t.Error("gate OFF 下写工具不得被审批门拦截")
	}
	if got := secCountAudit(*rows, "MCP/gate_blocked"); got != gateBefore+1 {
		t.Errorf("gate 审计行数 = %d, want %d", got, gateBefore+1)
	}

	// 白名单：名单外 ⇒ Unknown tool（原版注册期过滤 ⇒ 不落 gate 审计）
	setMCPConf(t, s, &sysconf.ConfigMcp{
		Enabled: true, RequireApprovalForAgentWrites: true, ToolsWhiteList: []string{"list_clusters"},
	})
	gateBefore2 := secCountAudit(*rows, "MCP/gate_blocked")
	if _, err := s.callMCPTool(c, user, "create_plan", map[string]any{"description": "wl"}); err == nil {
		t.Fatal("白名单外工具应返回 Unknown tool")
	} else if !strings.Contains(err.Error(), "Unknown tool: create_plan") {
		t.Errorf("白名单拒绝应渲染成未知工具, got: %v", err)
	}
	if got := secCountAudit(*rows, "MCP/gate_blocked"); got != gateBefore2 {
		t.Error("白名单拒绝不应落 gate 审计")
	}
}

// ---------- M6：审计行 ----------

// TestCallMCPToolAuditRows 钉住 tools/call 成功/失败两类审计行的字段口径。
func TestCallMCPToolAuditRows(t *testing.T) {
	s := newPlanSecServices(t)
	rows := captureMCPAudit(t)
	c := newFixCtx(http.MethodPost, "/mcp")
	user := secUser("u1")
	setMCPConf(t, s, &sysconf.ConfigMcp{
		Enabled: true, RequireApprovalForAgentWrites: true, ToolsWhiteList: []string{},
	})

	// 成功行（create_plan）
	if _, err := s.callMCPTool(c, user, "create_plan", map[string]any{"description": "审计"}); err != nil {
		t.Fatalf("create_plan 调用失败: %v", err)
	}
	var ok *db.TableAuditEvent
	for _, e := range *rows {
		if derefStr(e.RequestURI) == "/mcp/tools/create_plan" {
			ok = e
			break
		}
	}
	if ok == nil {
		t.Fatal("tools/call 成功未落审计行")
	}
	if derefInt(ok.Status) != 200 {
		t.Errorf("成功行 status = %d, want 200", derefInt(ok.Status))
	}
	if derefStr(ok.ClientKind) != "mcp" {
		t.Errorf("成功行 client_kind = %s, want mcp", derefStr(ok.ClientKind))
	}
	if ok.AppName != "kuboard-server" {
		t.Errorf("成功行 app_name = %s", ok.AppName)
	}
	if derefStr(ok.UserID) != "u1" {
		t.Errorf("成功行 user_id = %s", derefStr(ok.UserID))
	}
	if derefStr(ok.Method) != http.MethodGet {
		t.Errorf("成功行 method = %s, want GET（原 toolNameToHttpMethod）", derefStr(ok.Method))
	}
	if !strings.Contains(secZlibText(ok.ReqBody), "审计") {
		t.Errorf("成功行 req_body 应含入参: %s", secZlibText(ok.ReqBody))
	}
	if !strings.Contains(secZlibText(ok.RespBody), "planId") {
		t.Errorf("成功行 resp_body 应含结果: %s", secZlibText(ok.RespBody))
	}

	// 失败行（handler 缺失 ⇒ 500）
	orig, had := mcpHandlers["list_clusters"]
	delete(mcpHandlers, "list_clusters")
	t.Cleanup(func() {
		if had {
			mcpHandlers["list_clusters"] = orig
		}
	})
	before := len(*rows)
	if _, err := s.callMCPTool(c, user, "list_clusters", map[string]any{}); err == nil {
		t.Fatal("handler 缺失应返回 error")
	}
	var fail *db.TableAuditEvent
	for _, e := range (*rows)[before:] {
		if derefStr(e.RequestURI) == "/mcp/tools/list_clusters" {
			fail = e
			break
		}
	}
	if fail == nil {
		t.Fatal("tools/call 失败未落审计行")
	}
	if derefInt(fail.Status) != 500 {
		t.Errorf("失败行 status = %d, want 500", derefInt(fail.Status))
	}
	if derefStr(fail.ClientKind) != "mcp" {
		t.Errorf("失败行 client_kind = %s, want mcp", derefStr(fail.ClientKind))
	}
}

// TestMCPPlanLifecycleAuditRows 钉住 plan 生命周期审计：
// 创建/追加/定稿/批准/apply 启动/每步/收尾/拒绝/回滚/删除逐点有行、字段齐全，
// 且审批审计不落完整 token。
func TestMCPPlanLifecycleAuditRows(t *testing.T) {
	s := newPlanSecServices(t)
	rows := captureMCPAudit(t)

	RegisterMCPHandler("sec_step_tool", func(*app.RequestContext, *auth.User, map[string]any) (*orderedmap.Map, error) {
		return mcpPlanText("{\"success\":true}"), nil
	})
	oldAllowed, hadAllowed := planStepAllowedTools["sec_step_tool"]
	planStepAllowedTools["sec_step_tool"] = true
	t.Cleanup(func() {
		if hadAllowed {
			planStepAllowedTools["sec_step_tool"] = oldAllowed
		} else {
			delete(planStepAllowedTools, "sec_step_tool")
		}
	})

	user := secUser("u1")
	ctx := auth.WithUser(context.Background(), user)
	c := newFixCtx(http.MethodPost, "/mcp")

	// create → append → finalize（MCP 工具路径）
	out, err := mcpCreatePlan(c, user, map[string]any{"description": "生命周期审计"})
	if err != nil {
		t.Fatalf("create_plan error: %v", err)
	}
	created, _ := planOutText(t, out)
	planID := secParsePlanID(t, created)

	if _, err := mcpAppendStepToPlan(c, user, map[string]any{
		"planId": planID, "tool": "sec_step_tool", "description": "step-1",
		"args": map[string]any{"clusterId": "c1"},
	}); err != nil {
		t.Fatalf("append error: %v", err)
	}
	if _, err := mcpFinalizePlan(c, user, map[string]any{"planId": planID}); err != nil {
		t.Fatalf("finalize error: %v", err)
	}

	// approve（REST 路径）
	ac := newFixCtx(http.MethodPost, "/x")
	s.approvePlan(ctx, ac, &model.ChangePlanControllerApprovePlanReq{PlanId: planID})
	if !strings.Contains(string(ac.Response.Body()), secTrue) {
		t.Fatalf("approve 失败: %s", ac.Response.Body())
	}
	token := derefStr(secLoadPlan(t, s, planID).ApprovalToken)

	// apply（MCP 工具路径）
	if _, err := mcpApplyPlan(c, user, map[string]any{"planId": planID, "approvalToken": token}); err != nil {
		t.Fatalf("apply error: %v", err)
	}

	// rollback（REST 路径）
	rc := newFixCtx(http.MethodPost, "/x")
	s.rollbackPlan(ctx, rc, &model.ChangePlanControllerRollbackPlanReq{PlanId: planID})
	if !strings.Contains(string(rc.Response.Body()), secTrue) {
		t.Fatalf("rollback 失败: %s", rc.Response.Body())
	}

	// reject 另一个 PENDING 计划
	past := time.Now().Add(-time.Minute)
	seedSecPlan(t, s, "p_rej2", "u1", "PENDING", "", &past)
	rjc := newFixCtx(http.MethodPost, "/x")
	s.rejectPlan(ctx, rjc, &model.ChangePlanControllerRejectPlanReq{PlanId: "p_rej2", Reason: "bad"})
	if !strings.Contains(string(rjc.Response.Body()), secTrue) {
		t.Fatalf("reject 失败: %s", rjc.Response.Body())
	}

	// delete 过期计划
	seedSecPlan(t, s, "p_del2", "u1", "REJECTED", "", &past)
	dlc := newFixCtx(http.MethodDelete, "/x")
	s.deletePlan(ctx, dlc, &model.ChangePlanControllerDeletePlanReq{PlanId: "p_del2"})
	if !strings.Contains(string(dlc.Response.Body()), secTrue) {
		t.Fatalf("delete 失败: %s", dlc.Response.Body())
	}

	want := map[string]int{
		"MCP/plan_created":        1,
		"MCP/plan_step_accepted":  1,
		"MCP/plan_finalized":      1,
		"MCP/plan_approved":       1,
		"MCP/plan_apply_started":  1,
		"MCP/plan_apply_step":     1,
		"MCP/plan_apply_finished": 1,
		"MCP/plan_rolled_back":    1,
		"MCP/plan_rejected":       1,
		"MCP/plan_deleted":        1,
	}
	for method, n := range want {
		if got := secCountAudit(*rows, method); got != n {
			t.Errorf("审计行 %s = %d, want %d", method, got, n)
		}
	}

	verbWant := map[string]string{
		"MCP/plan_created":        "create",
		"MCP/plan_step_accepted":  "create",
		"MCP/plan_finalized":      "update",
		"MCP/plan_approved":       "update",
		"MCP/plan_apply_started":  "update",
		"MCP/plan_apply_finished": "update",
		"MCP/plan_rolled_back":    "update",
		"MCP/plan_rejected":       "update",
		"MCP/plan_deleted":        "delete",
	}
	for method, verb := range verbWant {
		e := secFindAudit(*rows, method)
		if e == nil {
			continue
		}
		if derefStr(e.ClientKind) != "mcp" {
			t.Errorf("%s client_kind = %q, want mcp", method, derefStr(e.ClientKind))
		}
		if e.AppName != "kuboard-server" {
			t.Errorf("%s app_name = %q", method, e.AppName)
		}
		if derefStr(e.Verb) != verb {
			t.Errorf("%s verb = %q, want %q", method, derefStr(e.Verb), verb)
		}
		if derefStr(e.APIGroup) != "mcp.kuboard.cn" || derefStr(e.Resource) != "plans" {
			t.Errorf("%s api_group/resource = %s/%s", method, derefStr(e.APIGroup), derefStr(e.Resource))
		}
		if derefStr(e.PlanID) == "" {
			t.Errorf("%s 缺 plan_id", method)
		}
		if derefStr(e.RequestURI) == "" {
			t.Errorf("%s 缺 request_uri", method)
		}
	}

	// 审批审计只落 token 前缀（原 recordPlanApproved:872-874）
	approved := secFindAudit(*rows, "MCP/plan_approved")
	if approved == nil {
		t.Fatal("缺 plan_approved 行")
	}
	resp := secZlibText(approved.RespBody)
	if !strings.Contains(resp, "approvalTokenPrefix") {
		t.Errorf("plan_approved resp 应含 approvalTokenPrefix: %s", resp)
	}
	if token != "" && strings.Contains(resp, token) {
		t.Errorf("审计行不得落完整 approvalToken: %s", resp)
	}
	if !strings.Contains(secZlibText(approved.ReqBody), planID) {
		t.Errorf("plan_approved req 应含 planId: %s", secZlibText(approved.ReqBody))
	}
}

// ---------- M9：GET /mcp ----------

// TestHandleMCPGetAuthenticates 钉住 GET 分流：
// 有效凭据的 GET ⇒ 200 text/event-stream（不再 401）；无凭据/坏凭据仍 401。
func TestHandleMCPGetAuthenticates(t *testing.T) {
	s := newPlanSecServices(t)
	seedSecUserKey(t, s, "u1", "AKGET1", "sk-get-0123456789abcdef")

	t.Run("有效凭据GET进SSE", func(t *testing.T) {
		c := newFixCtx(http.MethodGet, "/mcp")
		c.Request.Header.Set("Authorization", "Bearer AKGET1.sk-get-0123456789abcdef")
		s.handleMCP(c)
		if got := c.Response.StatusCode(); got != http.StatusOK {
			t.Fatalf("GET 状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
		}
		ct := string(c.Response.Header.ContentType())
		if !strings.Contains(ct, "text/event-stream") {
			t.Errorf("Content-Type = %s, want text/event-stream", ct)
		}
	})

	t.Run("无凭据GET仍401", func(t *testing.T) {
		c := newFixCtx(http.MethodGet, "/mcp")
		s.handleMCP(c)
		if got := c.Response.StatusCode(); got != http.StatusUnauthorized {
			t.Fatalf("状态码 = %d, want 401", got)
		}
	})

	t.Run("坏凭据GET仍401", func(t *testing.T) {
		c := newFixCtx(http.MethodGet, "/mcp")
		c.Request.Header.Set("Authorization", "Bearer AKGET1.wrong-secret")
		s.handleMCP(c)
		if got := c.Response.StatusCode(); got != http.StatusUnauthorized {
			t.Fatalf("状态码 = %d, want 401", got)
		}
		if !strings.Contains(string(c.Response.Body()), "Authentication failed") {
			t.Errorf("坏凭据文案应为 Authentication failed: %s", c.Response.Body())
		}
	})
}

// ---------- L2：AK.SK 认证三处 ----------

// TestAuthenticateMCPHeaderPrecedence 钉住：
// ① Authorization 优先于 Kb-Access-Key；② "Bearer " 前缀大小写敏感；
// ③ 无点号/缺凭据 ⇒ missing credentials 的 required 文案。
func TestAuthenticateMCPHeaderPrecedence(t *testing.T) {
	s := newPlanSecServices(t)
	seedSecUserKey(t, s, "u1", "AKA1", "sk-a-0123456789abcdef")
	seedSecUserKey(t, s, "u2", "AKB2", "sk-b-0123456789abcdef")

	// ① Authorization 优先
	c := newFixCtx(http.MethodPost, "/mcp")
	c.Request.Header.Set("Authorization", "Bearer AKA1.sk-a-0123456789abcdef")
	c.Request.Header.Set("Kb-Access-Key", "AKB2.sk-b-0123456789abcdef")
	u, _, err := s.authenticateMCP(c)
	if err != nil {
		t.Fatalf("认证失败: %v", err)
	}
	if u.ID != "u1" {
		t.Errorf("优先级反了: got user=%s, want u1（Authorization 优先）", u.ID)
	}

	// ④ 仅 Kb-Access-Key
	c2 := newFixCtx(http.MethodPost, "/mcp")
	c2.Request.Header.Set("Kb-Access-Key", "AKB2.sk-b-0123456789abcdef")
	u2, _, err := s.authenticateMCP(c2)
	if err != nil {
		t.Fatalf("Kb-Access-Key 认证失败: %v", err)
	}
	if u2.ID != "u2" {
		t.Errorf("Kb-Access-Key 认证 user = %s, want u2", u2.ID)
	}

	// ② Bearer 前缀大小写敏感（小写/大写 bearer ⇒ 落 missing credentials）
	for _, prefix := range []string{"bearer ", "BEARER "} {
		c3 := newFixCtx(http.MethodPost, "/mcp")
		c3.Request.Header.Set("Authorization", prefix+"AKA1.sk-a-0123456789abcdef")
		_, _, err := s.authenticateMCP(c3)
		if err == nil {
			t.Fatalf("%q 前缀应不被采纳（原版 startsWith 大小写敏感）", prefix)
		}
		if !strings.HasPrefix(err.Error(), "Authentication required:") {
			t.Errorf("%q 前缀的错误应为 missing credentials 文案, got: %v", prefix, err)
		}
	}

	// ③ Bearer 无点号 ⇒ missing credentials（原版 accessKey 保持 null）
	c4 := newFixCtx(http.MethodPost, "/mcp")
	c4.Request.Header.Set("Authorization", "Bearer not-a-key")
	_, _, err = s.authenticateMCP(c4)
	if err == nil {
		t.Fatal("无点号令牌应失败")
	}
	if !strings.HasPrefix(err.Error(), "Authentication required:") {
		t.Errorf("无点号令牌应走 required 文案, got: %v", err)
	}

	// 无凭据 ⇒ required 文案
	c5 := newFixCtx(http.MethodPost, "/mcp")
	_, _, err = s.authenticateMCP(c5)
	if err == nil || !strings.HasPrefix(err.Error(), "Authentication required:") {
		t.Errorf("无凭据应走 required 文案, got: %v", err)
	}

	// 坏 secret ⇒ 不是 required（handleMCP 渲染 Authentication failed）
	c6 := newFixCtx(http.MethodPost, "/mcp")
	c6.Request.Header.Set("Authorization", "Bearer AKA1.wrong-secret")
	_, _, err = s.authenticateMCP(c6)
	if err == nil {
		t.Fatal("坏 secret 应失败")
	}
	if strings.HasPrefix(err.Error(), "Authentication required:") {
		t.Errorf("坏 secret 不应走 required 文案: %v", err)
	}

	// JWT 三段串 ⇒ 校验失败（不是 required）
	c7 := newFixCtx(http.MethodPost, "/mcp")
	c7.Request.Header.Set("Authorization", "Bearer header.payload.signature")
	_, _, err = s.authenticateMCP(c7)
	if err == nil {
		t.Fatal("JWT 应失败")
	}
	if strings.HasPrefix(err.Error(), "Authentication required:") {
		t.Errorf("JWT 不应走 required 文案: %v", err)
	}
}

// TestHandleMCPAuthMessages 钉住 401 文案分流（L2③ 的可观察面）。
func TestHandleMCPAuthMessages(t *testing.T) {
	s := newPlanSecServices(t)
	seedSecUserKey(t, s, "u1", "AKM1", "sk-m-0123456789abcdef")

	t.Run("缺凭据回required文案", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/mcp")
		s.handleMCP(c)
		if got := c.Response.StatusCode(); got != http.StatusUnauthorized {
			t.Fatalf("状态码 = %d, want 401", got)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "Authentication required: provide Authorization: Bearer") {
			t.Errorf("缺凭据应回 required 文案（原 :140-142）: %s", body)
		}
	})

	t.Run("坏凭据回Authenticationfailed", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/mcp")
		c.Request.Header.Set("Authorization", "Bearer AKM1.wrong")
		s.handleMCP(c)
		if got := c.Response.StatusCode(); got != http.StatusUnauthorized {
			t.Fatalf("状态码 = %d, want 401", got)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, "\"message\":\"Authentication failed\"") {
			t.Errorf("坏凭据应回 Authentication failed: %s", body)
		}
		if strings.Contains(body, "Authentication required") {
			t.Errorf("坏凭据不得回 required 文案: %s", body)
		}
	})
}

// ---------- L3：clientName / sessionId / dangerLevel ----------

// TestMCPCreatePlanClientSessionAndDangerLevel 钉住：
// create 写 client_name + agent_session_id；append 写 step danger_level=MEDIUM
// 并回写 plan danger_level；审计行带 client_name/session_id 维度。
func TestMCPCreatePlanClientSessionAndDangerLevel(t *testing.T) {
	s := newPlanSecServices(t)
	mcpRecordClientInfo("u1", map[string]any{
		"clientInfo": map[string]any{"name": "claude-code", "version": "9.9.9"},
	})
	user := secUser("u1")

	// 带会话头
	c := newFixCtx(http.MethodPost, "/mcp")
	c.Request.Header.Set("Mcp-Session-Id", "sess-abc")
	out, err := mcpCreatePlan(c, user, map[string]any{"description": "L3"})
	if err != nil {
		t.Fatalf("create error: %v", err)
	}
	text, _ := planOutText(t, out)
	planID := secParsePlanID(t, text)
	p := secLoadPlan(t, s, planID)
	if p.ClientName == nil || *p.ClientName != "claude-code" {
		t.Errorf("client_name = %v, want claude-code", p.ClientName)
	}
	if p.AgentSessionID == nil || *p.AgentSessionID != "sess-abc" {
		t.Errorf("agent_session_id = %v, want sess-abc", p.AgentSessionID)
	}

	// 无会话头 ⇒ 原版 fallbackSessionId 形态
	out2, err := mcpCreatePlan(newFixCtx(http.MethodPost, "/mcp"), user, map[string]any{"description": "L3-2"})
	if err != nil {
		t.Fatalf("create2 error: %v", err)
	}
	text2, _ := planOutText(t, out2)
	p2 := secLoadPlan(t, s, secParsePlanID(t, text2))
	if p2.AgentSessionID == nil || !strings.HasPrefix(*p2.AgentSessionID, "mcp-fb-") {
		t.Errorf("无会话头应回落 mcp-fb-*, got %v", p2.AgentSessionID)
	}

	// append：step danger_level = MEDIUM，plan danger_level 回写 MEDIUM
	RegisterMCPHandler("sec_l3_tool", func(*app.RequestContext, *auth.User, map[string]any) (*orderedmap.Map, error) {
		return mcpPlanText("{\"success\":true}"), nil
	})
	oldAllowed, had := planStepAllowedTools["sec_l3_tool"]
	planStepAllowedTools["sec_l3_tool"] = true
	t.Cleanup(func() {
		if had {
			planStepAllowedTools["sec_l3_tool"] = oldAllowed
		} else {
			delete(planStepAllowedTools, "sec_l3_tool")
		}
	})
	if _, err := mcpAppendStepToPlan(c, user, map[string]any{
		"planId": planID, "tool": "sec_l3_tool", "description": "s",
		"args": map[string]any{"clusterId": "c1"},
	}); err != nil {
		t.Fatalf("append error: %v", err)
	}
	steps, err := s.mcpPlanStepsRows(planID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("步骤读取失败: %v (n=%d)", err, len(steps))
	}
	if steps[0].DangerLevel == nil || *steps[0].DangerLevel != "MEDIUM" {
		t.Errorf("step danger_level = %v, want MEDIUM", steps[0].DangerLevel)
	}
	fresh := secLoadPlan(t, s, planID)
	if fresh.DangerLevel == nil || *fresh.DangerLevel != "MEDIUM" {
		t.Errorf("plan danger_level = %v, want MEDIUM（maxDangerLevel 回写）", fresh.DangerLevel)
	}

	// 审计行带 client_name / session_id 维度
	rows := captureMCPAudit(t)
	if _, err := mcpCreatePlan(c, user, map[string]any{"description": "L3-3"}); err != nil {
		t.Fatalf("create3 error: %v", err)
	}
	row := secFindAudit(*rows, "MCP/plan_created")
	if row == nil {
		t.Fatal("缺 plan_created 审计行")
	}
	if derefStr(row.ClientName) != "claude-code" {
		t.Errorf("审计 client_name = %q, want claude-code", derefStr(row.ClientName))
	}
	if derefStr(row.SessionID) != "sess-abc" {
		t.Errorf("审计 session_id = %q, want sess-abc", derefStr(row.SessionID))
	}
}
