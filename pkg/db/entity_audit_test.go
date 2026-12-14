package db

// 审计分表命名规则的单测（ISSUE-27 判据 1 的底层：时间范围 → 月表清单）。
//
// 钉住：月份按 Asia/Shanghai 切分（与写入侧 AuditEventTableName 同口径）、
// 闭区间升序、from > to 返回空。

import (
	"testing"
	"time"
)

// TestAuditEventTableNames 钉住月表展开口径。
func TestAuditEventTableNames(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("取时区失败: %v", err)
	}
	cases := []struct {
		name     string
		from, to time.Time
		want     []string
	}{
		{
			name: "同月",
			from: time.Date(2026, 11, 3, 10, 0, 0, 0, shanghai),
			to:   time.Date(2026, 11, 28, 10, 0, 0, 0, shanghai),
			want: []string{"kb_audit_event_202611"},
		},
		{
			name: "跨两月",
			from: time.Date(2026, 11, 30, 23, 0, 0, 0, shanghai),
			to:   time.Date(2026, 12, 1, 1, 0, 0, 0, shanghai),
			want: []string{"kb_audit_event_202611", "kb_audit_event_202612"},
		},
		{
			name: "跨年",
			from: time.Date(2025, 12, 15, 0, 0, 0, 0, shanghai),
			to:   time.Date(2026, 1, 15, 0, 0, 0, 0, shanghai),
			want: []string{"kb_audit_event_202512", "kb_audit_event_202601"},
		},
		{
			name: "UTC 时刻按东八区归月",
			// 2026-11-30T16:30Z = 2026-12-01 00:30 (+08:00) ⇒ 落在 12 月表。
			from: time.Date(2026, 11, 30, 16, 30, 0, 0, time.UTC),
			to:   time.Date(2026, 11, 30, 16, 30, 0, 0, time.UTC),
			want: []string{"kb_audit_event_202612"},
		},
		{
			name: "区间颠倒",
			from: time.Date(2026, 12, 1, 0, 0, 0, 0, shanghai),
			to:   time.Date(2026, 11, 1, 0, 0, 0, 0, shanghai),
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := AuditEventTableNames(tc.from, tc.to)
			if len(got) != len(tc.want) {
				t.Fatalf("AuditEventTableNames = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("第 %d 张表 = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestAuditEventTableNameMatchesRange 钉住「范围展开出的表名与单点取名同口径」。
func TestAuditEventTableNameMatchesRange(t *testing.T) {
	t0 := time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	got := AuditEventTableNames(t0, t0)
	if len(got) != 1 || got[0] != AuditEventTableName(t0) {
		t.Errorf("范围展开 = %v, 单点取名 = %q", got, AuditEventTableName(t0))
	}
}
