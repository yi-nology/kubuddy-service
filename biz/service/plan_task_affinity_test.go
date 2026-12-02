package service

// taskId 归一化与亲和性校验的单测（对应上游 PlanToolset.normalizeTaskId /
// normalizeTaskTitle 与 McpChangePlanService.checkTaskAffinity）。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newAffinityServices 起一套内存库服务集合（不依赖其它测试文件的脚手架）。
func newAffinityServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:affinity_%d?mode=memory&cache=shared", time.Now().UnixNano())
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

// TestPlanNormalizeTaskID 钉住上游 PlanToolset.normalizeTaskId（:1208-1219）的口径。
func TestPlanNormalizeTaskID(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
		err   string
	}{
		{name: "空串", input: "", want: ""},
		{name: "全空白", input: "   ", want: ""},
		{name: "合法 UUID", input: "9f1c2b3a-4d5e-6f70-8192-a3b4c5d6e7f8", want: "9f1c2b3a-4d5e-6f70-8192-a3b4c5d6e7f8"},
		{name: "含下划线与点", input: "conv_1.session-2", want: "conv_1.session-2"},
		{name: "首尾空白被裁掉", input: "  abc  ", want: "abc"},
		{name: "64 位合法", input: strings.Repeat("a", 64), want: strings.Repeat("a", 64)},
		{
			name:  "65 位超长",
			input: strings.Repeat("a", 65),
			err:   "invalid taskId",
		},
		{
			name:  "含非法字符",
			input: "abc!",
			err:   "invalid taskId 'abc!': must match [A-Za-z0-9._-]{1,64}",
		},
		{
			name:  "含空格",
			input: "a b",
			err:   "invalid taskId",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := planNormalizeTaskID(tc.input)
			if tc.err != "" {
				if err == nil {
					t.Fatalf("期望报错，实际 nil（got=%q）", got)
				}
				if !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("报错文案 = %q，期望包含 %q", err.Error(), tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("期望成功，实际报错: %v", err)
			}
			if got != tc.want {
				t.Fatalf("归一化结果 = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// TestPlanNormalizeTaskTitle 钉住上游 PlanToolset.normalizeTaskTitle（:1221-1231）。
func TestPlanNormalizeTaskTitle(t *testing.T) {
	if got, err := planNormalizeTaskTitle(""); err != nil || got != "" {
		t.Fatalf("空标题 = (%q, %v)，期望 (\"\", nil)", got, err)
	}
	if got, err := planNormalizeTaskTitle("  改端口  "); err != nil || got != "改端口" {
		t.Fatalf("裁剪后标题 = (%q, %v)，期望 (改端口, nil)", got, err)
	}
	if _, err := planNormalizeTaskTitle(strings.Repeat("标", 257)); err == nil {
		t.Fatal("257 字标题期望报错")
	} else if !strings.Contains(err.Error(), "invalid taskTitle: length 257 exceeds 256 characters") {
		t.Fatalf("报错文案 = %q", err.Error())
	}
	if _, err := planNormalizeTaskTitle(strings.Repeat("标", 256)); err != nil {
		t.Fatalf("256 字标题期望成功，实际: %v", err)
	}
}

// TestPlanCheckTaskAffinity 钉住上游 McpChangePlanService.checkTaskAffinity（:918-930）。
func TestPlanCheckTaskAffinity(t *testing.T) {
	s := newAffinityServices(t)
	task := "conv-1"
	plan := &db.TableMCPChangePlan{ID: "plan-1", UserID: "u1", ClientTaskID: &task}

	// plan 没声明 clientTaskId ⇒ 不校验（上游判据 clientTaskId != null && !isEmpty()）。
	if err := planCheckTaskAffinity(&db.TableMCPChangePlan{ID: "plan-0"}, "别的", "apply"); err != nil {
		t.Fatalf("无 clientTaskId 的 plan 不该被拒: %v", err)
	}
	// taskId 与 plan 一致 ⇒ 通过。
	if err := planCheckTaskAffinity(plan, task, "apply"); err != nil {
		t.Fatalf("taskId 一致却被拒: %v", err)
	}
	// taskId 缺失 ⇒ 拒绝，文案逐字对齐上游 McpChangePlanForbiddenException。
	for _, bad := range []string{"", "conv-2"} {
		err := planCheckTaskAffinity(plan, bad, "apply")
		if err == nil {
			t.Fatalf("taskId=%q 期望被拒", bad)
		}
		want := "taskId does not match plan plan-1: apply requires the same taskId that created the plan"
		if err.Error() != want {
			t.Fatalf("报错文案 = %q，期望 %q", err.Error(), want)
		}
	}

	// 开关关闭（ConfigMcp.planTaskAffinityEnabled=false）⇒ 不校验。
	if err := s.DB.Create(&db.TableSystemConfig{
		ID:         "cfg-mcp-off",
		Name:       "ConfigMcp",
		Value:      `{"enabled":false,"planTaskAffinityEnabled":false}`,
		IsCurrent:  true,
		TargetType: "cn.kuboard.systemconfig.config.ConfigMcp",
	}).Error; err != nil {
		t.Fatalf("写 ConfigMcp 行失败: %v", err)
	}
	if planTaskAffinityEnabled() {
		t.Fatal("开关关闭时 planTaskAffinityEnabled() 应为 false")
	}
	if err := planCheckTaskAffinity(plan, "conv-2", "apply"); err != nil {
		t.Fatalf("开关关闭时不该被拒: %v", err)
	}
}

// TestCreatePlanStoresTaskIDAndTitle 钉住 create_plan 落库 client_task_id / task_title。
func TestCreatePlanStoresTaskIDAndTitle(t *testing.T) {
	s := newAffinityServices(t)
	user := &auth.User{ID: "u1"}
	c := newFixCtx("POST", "/mcp")

	out, err := mcpCreatePlan(c, user, map[string]any{
		"description": "恢复 nginx 部署",
		"taskId":      "conv-1",
		"taskTitle":   "改端口",
	})
	if err != nil {
		t.Fatalf("create_plan error: %v", err)
	}
	text, isErr := planOutText(t, out)
	if isErr {
		t.Fatalf("create_plan 报错: %s", text)
	}
	if !strings.Contains(text, `"taskId":"conv-1"`) {
		t.Fatalf("响应未回显 taskId: %s", text)
	}
	if !strings.Contains(text, `"taskTitle":"改端口"`) {
		t.Fatalf("响应未回显 taskTitle: %s", text)
	}

	var plan db.TableMCPChangePlan
	if err := s.DB.Where("description = ?", "恢复 nginx 部署").First(&plan).Error; err != nil {
		t.Fatalf("读 plan 失败: %v", err)
	}
	if plan.ClientTaskID == nil || *plan.ClientTaskID != "conv-1" {
		t.Fatalf("client_task_id = %v，期望 conv-1", plan.ClientTaskID)
	}
	if plan.TaskTitle == nil || *plan.TaskTitle != "改端口" {
		t.Fatalf("task_title = %v，期望 改端口", plan.TaskTitle)
	}

	// 非法 taskId / taskTitle ⇒ 报错且不落库。
	bad, err := mcpCreatePlan(c, user, map[string]any{"description": "x", "taskId": "bad id"})
	if err != nil {
		t.Fatalf("create_plan error: %v", err)
	}
	badText, badErr := planOutText(t, bad)
	if !badErr || !strings.Contains(badText, "invalid taskId") {
		t.Fatalf("非法 taskId 应报错，实际 isError=%v text=%s", badErr, badText)
	}
	longTitle, err := mcpCreatePlan(c, user, map[string]any{
		"description": "y",
		"taskTitle":   strings.Repeat("标", 257),
	})
	if err != nil {
		t.Fatalf("create_plan error: %v", err)
	}
	ltText, ltErr := planOutText(t, longTitle)
	if !ltErr || !strings.Contains(ltText, "invalid taskTitle") {
		t.Fatalf("超长 taskTitle 应报错，实际 isError=%v text=%s", ltErr, ltText)
	}
}
