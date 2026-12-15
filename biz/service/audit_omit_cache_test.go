package service

// ISSUE-154：存量月表缺列缓存的回归用例。
//
// 钉住三件事：
//   - 第一次发现缺列后缓存起来，后续写入直接 Omit（不再先失败一次）；
//   - 运维给老表补列后，TTL 内仍按缓存省略，缓存过期后重新探测并写满列（自愈）；
//   - 不再缺列后清掉缓存条目。

import (
	"testing"
	"time"
)

func TestAuditOmitCacheAndTTLRefresh(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202605"
	createOldAuditMonthTable(t, s, table)
	ts := time.Date(2026, 5, 5, 8, 0, 0, 0, time.UTC)

	// 第一次写入：发现缺 event_id ⇒ 省略并重试成功，并写入缓存。
	seedAuditRow(t, s, table, "oc1", ts, nil)
	omit, _ := s.auditCachedOmitColumns(table, time.Now())
	if len(omit) != 1 || omit[0] != "event_id" {
		t.Fatalf("首次缺列后应缓存 [event_id]，实际 %v", omit)
	}

	// 第二次写入：命中缓存，直接省略列写入成功。
	seedAuditRow(t, s, table, "oc2", ts, nil)
	var cnt int64
	if err := s.DB.Table(table).Count(&cnt).Error; err != nil {
		t.Fatalf("查行数失败: %v", err)
	}
	if cnt != 2 {
		t.Fatalf("两行都应落库，实际 %d", cnt)
	}

	// 运维给老表补上 event_id 列。
	if err := s.DB.Exec("ALTER TABLE " + table + " ADD COLUMN event_id varchar(36)").Error; err != nil {
		t.Fatalf("补列失败: %v", err)
	}

	// TTL 内：仍走缓存省略 event_id（写入成功但该列 NULL）⇒ 证明没有每条都重新探测。
	seedAuditRow(t, s, table, "oc3", ts, nil)
	ev3 := auditEventIDValue(t, s, table, "oc3")
	if ev3 != "" {
		t.Fatalf("TTL 内应仍按缓存省略 event_id，实际写入 %q", ev3)
	}

	// 缓存过期：下一次写入重新完整探测 ⇒ event_id 被写入（自愈）。
	s.auditOmitMu.Lock()
	ent := s.auditOmitCache[table]
	ent.at = time.Now().Add(-2 * auditOmitTTL)
	s.auditOmitCache[table] = ent
	s.auditOmitMu.Unlock()

	seedAuditRow(t, s, table, "oc4", ts, nil)
	ev4 := auditEventIDValue(t, s, table, "oc4")
	if len(ev4) != 36 {
		t.Fatalf("缓存过期后应重新探测并写入 36 位 event_id，实际 %q", ev4)
	}
	if _, ok := s.auditOmitCache[table]; ok {
		t.Fatalf("表已不缺列时应清掉缓存条目")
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
