package service

// 审计事件「跨月唯一标识」（ISSUE-27 判据 3）的写入面单测。
//
// 钉住三件事：
//   - 新建月表写入的事件带 event_id（RFC 4122 v4 UUID，36 字符），且逐行不同
//     （平台拿它做幂等入库的键）；
//   - **存量月表**（没有 event_id 列）写入不丢事件：写入侧识别「缺列」并省略该列
//     重试（事件本身必须落库，缺的列只是空值）；
//   - 「缺列」识别只认本仓历次新增过的列，别的错误不盲目重试。

import (
	"errors"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestAuditInsertGeneratesEventID 钉住「新建月表的事件带 UUID 事件标识」。
func TestAuditInsertGeneratesEventID(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202607"
	prepareAuditMonthTable(t, s, table)
	ts2 := time.Date(2026, 7, 5, 8, 0, 0, 0, time.UTC)
	seedAuditRow(t, s, table, "w1", ts2, nil)
	seedAuditRow(t, s, table, "w2", ts2, nil)

	var rows []db.TableAuditEvent
	if err := s.DB.Table(table).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("读回审计行失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("行数 = %d, want 2", len(rows))
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if row.EventID == nil || len(*row.EventID) != 36 {
			t.Errorf("行 %s 的 event_id 应是 36 位 UUID, got %v", row.ID, row.EventID)
			continue
		}
		if seen[*row.EventID] {
			t.Errorf("事件标识重复: %q", *row.EventID)
		}
		seen[*row.EventID] = true
	}
}

// TestAuditInsertOldTableFallback 钉住「存量月表写入不丢事件」。
//
// 手法：造一张没有 event_id 列的月表（与本仓引入该列之前建的月表同形），
// 走生产写入路径 ⇒ 必须成功落库（缺列只降级字段，不丢审计事件）。
func TestAuditInsertOldTableFallback(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202606"
	createOldAuditMonthTable(t, s, table)
	ts2 := time.Date(2026, 6, 5, 8, 0, 0, 0, time.UTC)
	seedAuditRow(t, s, table, "old-w1", ts2, nil)

	var count int64
	if err := s.DB.Table(table).Where("id = ?", "old-w1").Count(&count).Error; err != nil {
		t.Fatalf("查行数失败: %v", err)
	}
	if count != 1 {
		t.Errorf("老月表的事件必须落库（缺列只降级字段），实际行数 = %d", count)
	}

	// 该表确实没有 event_id 列（用例前提本身要成立，否则测的是别的东西）。
	var cols int64
	if err := s.DB.Raw("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", table, "event_id").
		Scan(&cols).Error; err != nil {
		t.Fatalf("查列失败: %v", err)
	}
	if cols != 0 {
		t.Fatalf("用例前提不成立：老月表不该有 event_id 列")
	}
}

// TestAuditMissingColumn 钉住「缺列」识别的判定矩阵。
func TestAuditMissingColumn(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
		ok   bool
	}{
		{"nil", nil, "", false},
		{"MySQL Unknown column", errors.New("Error 1054 (42S22): Unknown column 'event_id' in 'field list'"), "event_id", true},
		{"PG column does not exist", errors.New(`ERROR: column "event_id" does not exist (SQLSTATE 42703)`), "event_id", true},
		{"openGauss column does not exist", errors.New(`ERROR: column "plan_step_id" does not exist`), "plan_step_id", true},
		{"sqlite no such column", errors.New("SQL logic error: table kb_audit_event_202606 has no column named event_id (1)"), "event_id", true},
		{"非新增列不认", errors.New("Unknown column 'foo' in 'field list'"), "", false},
		{"语法错不认", errors.New(`syntax error at or near "TABLE"`), "", false},
		{"权限错不认", errors.New("permission denied for table kb_audit_event_202606"), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			col, ok := auditMissingColumn(tc.err)
			if ok != tc.ok || col != tc.want {
				t.Errorf("auditMissingColumn(%v) = (%q, %v), want (%q, %v)", tc.err, col, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestAuditAdditiveColumns 钉住「可省略列」的清单含 event_id。
func TestAuditAdditiveColumns(t *testing.T) {
	if !auditAdditiveColumns["event_id"] {
		t.Errorf("event_id 必须可被识别为「新增列」（存量月表缺它）")
	}
	for _, col := range []string{"uid", "client_kind", "access_key_id", "plan_step_id"} {
		if !auditAdditiveColumns[col] {
			t.Errorf("列 %s 应在可省略清单里", col)
		}
	}
}
