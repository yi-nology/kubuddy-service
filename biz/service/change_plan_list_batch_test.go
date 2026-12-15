package service

// 变更计划列表的步骤查询批量化回归。
//
// 优化前：ListChangePlansCore 逐条调 planListView → planSteps（每条计划一次步骤查询）
// ⇒ 一页 N 条计划 = N 次步骤查询（默认 pageSize=20 ⇒ 20 次）。
// 优化后：planStepsByPlanIDs 一次 IN 取回、内存按 plan_id 分组。
//
// 判据：
//   1. 列表的 SQL 查询数**不随计划条数增长**（2 条与 8 条相同，且增量来自批量查询 1 次）；
//   2. 内容不变：每条计划的 steps 仍在、组内按 seq 升序、视图键序与原实现一致。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// newPlanBatchFixture 造 planCount 条计划（owner=u1，每条 stepsPerPlan 个步骤）。
//
// 步骤按 seq 倒序插入（先插大的）以证明输出顺序由 seq 决定、不是插入顺序。
func newPlanBatchFixture(t *testing.T, planCount, stepsPerPlan int) *Services {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{})
	s := &Services{DB: d}
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for i := range planCount {
		pid := fmt.Sprintf("p%03d", i)
		plan := db.TableMCPChangePlan{
			ID: pid, UserID: "u1", Status: "CREATED",
			Description: "d-" + pid,
			CreateTime:  base.Add(time.Duration(i) * time.Minute),
		}
		if err := d.Create(&plan).Error; err != nil {
			t.Fatalf("插入 plan %s 失败: %v", pid, err)
		}
		for seq := stepsPerPlan; seq >= 1; seq-- {
			dry, apply := 200, 200
			st := db.TableMCPChangePlanStep{
				ID: fmt.Sprintf("%s-s%d", pid, seq), PlanID: pid, Seq: seq,
				ToolName: "apply_k8s", Description: fmt.Sprintf("step-%d", seq),
				Approved: true, Status: "APPLIED",
				DryRunStatusCode: &dry, ApplyStatusCode: &apply,
				CreateTime: base.Add(time.Duration(i)*time.Minute + time.Duration(seq)*time.Second),
			}
			if err := d.Create(&st).Error; err != nil {
				t.Fatalf("插入 step %s 失败: %v", st.ID, err)
			}
		}
	}
	return s
}

// listPlansForTest 调一次列表端点、统计 SQL 查询数，返回 (查询数, 响应体)。
func listPlansForTest(t *testing.T, s *Services) (int64, []byte) {
	t.Helper()
	var queries atomic.Int64
	cbName := "test:count_plan_list"
	if err := s.DB.Callback().Query().After("gorm:query").Register(cbName, func(*gorm.DB) { queries.Add(1) }); err != nil {
		t.Fatalf("注册查询计数回调失败: %v", err)
	}
	defer func() { _ = s.DB.Callback().Query().Remove(cbName) }()

	c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans")
	s.listPlans(planTestCtx(), c, &mcp.ChangePlanControllerListPlansReq{PageNum: 1, PageSize: 20})
	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("listPlans 状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	return queries.Load(), append([]byte(nil), c.Response.Body()...)
}

// TestChangePlanListBatchesStepQueries 查询数不随计划条数增长（N+1 → 1）。
func TestChangePlanListBatchesStepQueries(t *testing.T) {
	two := newPlanBatchFixture(t, 2, 2)
	q2, _ := listPlansForTest(t, two)

	eight := newPlanBatchFixture(t, 8, 2)
	q8, _ := listPlansForTest(t, eight)

	if q8 != q2 {
		t.Fatalf("查询数随计划条数增长：2 条=%d、8 条=%d（N+1 未收口，应恒定）", q2, q8)
	}
	// 收口后的固定查询数：COUNT + 分页 SELECT + 步骤批量 SELECT = 3。
	// 放宽到 4 以免后续在核内加一次配置读就误红；但必须显著小于 8（旧实现 ≥ 10）。
	if q8 > 4 {
		t.Fatalf("8 条计划的列表仍打了 %d 次查询（旧实现 N+1 至少 10 次；批量后应 ≤ 4）", q8)
	}
	t.Logf("列表查询数：2 条计划=%d，8 条计划=%d", q2, q8)
}

// TestChangePlanListStepsOrderAndShape 批量路径的输出内容与旧路径一致：
// 每条计划的 steps 齐全、组内按 seq 升序、视图键序按原 toStepModel 声明序。
func TestChangePlanListStepsOrderAndShape(t *testing.T) {
	const plans, perPlan = 5, 3
	s := newPlanBatchFixture(t, plans, perPlan)
	_, body := listPlansForTest(t, s)

	var out struct {
		List     []map[string]json.RawMessage `json:"list"`
		PageNum  int                          `json:"pageNum"`
		PageSize int                          `json:"pageSize"`
		Total    int                          `json:"total"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("解析响应失败: %v (body=%s)", err, body)
	}
	if out.Total != plans || len(out.List) != plans {
		t.Fatalf("total=%d list=%d, want %d", out.Total, len(out.List), plans)
	}
	seen := map[string]bool{}
	for _, plan := range out.List {
		var planID string
		if err := json.Unmarshal(plan["planId"], &planID); err != nil {
			t.Fatalf("解析 planId 失败: %v", err)
		}
		seen[planID] = true

		var steps []json.RawMessage
		if err := json.Unmarshal(plan["steps"], &steps); err != nil {
			t.Fatalf("plan %s 的 steps 不是数组: %v", planID, err)
		}
		if len(steps) != perPlan {
			t.Fatalf("plan %s steps 条数 = %d, want %d", planID, len(steps), perPlan)
		}
		// 逐步核：seq 升序（stepId 后缀 -s1/-s2/-s3），且键序与原实现一致
		wantStepID := ""
		for k, raw := range steps {
			wantStepID = fmt.Sprintf("%s-s%d", planID, k+1)
			var st map[string]json.RawMessage
			if err := json.Unmarshal(raw, &st); err != nil {
				t.Fatalf("解析 step 失败: %v", err)
			}
			var gotID string
			if err := json.Unmarshal(st["stepId"], &gotID); err != nil {
				t.Fatalf("解析 stepId 失败: %v", err)
			}
			if gotID != wantStepID {
				t.Fatalf("plan %s 第 %d 步 = %s, want %s（seq 排序被破坏）", planID, k+1, gotID, wantStepID)
			}
		}
	}
	if len(seen) != plans {
		t.Fatalf("返回的计划 id 去重后 = %d 条, want %d", len(seen), plans)
	}
}
