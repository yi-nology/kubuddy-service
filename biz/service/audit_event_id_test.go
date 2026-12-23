package service

// 审计事件「跨月唯一标识」（ISSUE-27 判据 3）的写入面单测。
//
// 钉住两件事：
//   - 新建月表写入的事件带 event_id（RFC 4122 v4 UUID，36 字符），且逐行不同
//     （平台拿它做幂等入库的键）；
//   - 存量月表（没有 event_id 列等历次新增列）在首次写入时由 ensureAuditTable
//     补列（ALTER TABLE ADD COLUMN）后再直接落库，不再做写入侧缺列重试。

import (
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

// TestAuditInsertOldTableUpgradesColumns 钉住「存量月表补列迁移」：
//
// 手法：造一张没有 event_id 列的月表（与本仓引入该列之前建的月表同形），
// 走生产写入路径 ⇒ ensureAuditTable 补齐新增列后直接落库，且该行带 event_id。
func TestAuditInsertOldTableUpgradesColumns(t *testing.T) {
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
		t.Errorf("老月表的事件必须落库，实际行数 = %d", count)
	}

	// 老月表已被补上 event_id 列，且该行写入了 36 位事件标识。
	var cols int64
	if err := s.DB.Raw("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", table, "event_id").
		Scan(&cols).Error; err != nil {
		t.Fatalf("查列失败: %v", err)
	}
	if cols != 1 {
		t.Fatalf("老月表应被补上 event_id 列，实际列数 = %d", cols)
	}
	if got := auditEventIDValue(t, s, table, "old-w1"); len(got) != 36 {
		t.Fatalf("老月表新行的 event_id 应是 36 位 UUID，实际 %q", got)
	}
}

func auditEventIDValue(t *testing.T, s *Services, table, id string) string {
	t.Helper()
	var got *string
	if err := s.DB.Table(table).Select("event_id").Where("id = ?", id).Scan(&got).Error; err != nil {
		t.Fatalf("查 event_id 失败: %v", err)
	}
	if got == nil {
		return ""
	}
	return *got
}
