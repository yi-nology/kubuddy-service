package service

import (
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// withResponseTimezone 临时把响应时区切到指定 IANA 名（测试结束恢复）。
func withResponseTimezone(t *testing.T, name string) {
	t.Helper()
	old := response.Location
	t.Cleanup(func() { response.Location = old })
	response.SetTimezone(name)
}

// TestClusterFormatTimeKeepsInstant 钉住 clusterFormatTime 按「瞬间」渲染：
// DSN 侧已保证驱动交回正确瞬间（MySQL loc=Asia/Shanghai、PG timezone=#86），
// 同一瞬间无论 time.Time 携带什么 location，在 Asia/Shanghai 响应时区下都必须
// 渲染成同一摆钟（14:35:15.780+08:00）。
func TestClusterFormatTimeKeepsInstant(t *testing.T) {
	withResponseTimezone(t, "Asia/Shanghai")
	const want = "2026-11-23T14:35:15.780+08:00"

	shanghai := time.FixedZone("CST", 8*3600)
	cases := []struct {
		name string
		in   time.Time
	}{
		{
			// MySQL 驱动 loc=Asia/Shanghai 读出的 DATETIME 14:35:15。
			name: "驱动按 +08 解析",
			in:   time.Date(2026, 11, 23, 14, 35, 15, 780*int(time.Millisecond), shanghai),
		},
		{
			// 同一瞬间的 UTC 表示（06:35:15Z）。
			name: "同一瞬间按 UTC 表示",
			in:   time.Date(2026, 11, 23, 6, 35, 15, 780*int(time.Millisecond), time.UTC),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clusterFormatTime(tc.in); got != want {
				t.Fatalf("clusterFormatTime = %q, want %q", got, want)
			}
		})
	}
}

// TestClusterAndDiagnosticsTimeWithUTCTimezone 钉住 #90：
// server.timezone=UTC 时，同一瞬间（DB 读出 20:00+08 = 12:00Z）经
// clusterFormatTime / dbInstant 必须输出 12:00Z，而不是把摆钟字段重贴成
// 20:00Z（旧实现整体偏 +8h）。
func TestClusterAndDiagnosticsTimeWithUTCTimezone(t *testing.T) {
	withResponseTimezone(t, "UTC")
	const want = "2026-12-24T12:00:00.000Z"

	// 驱动按 loc=Asia/Shanghai 读出的 DATETIME 20:00:00（真实瞬间 12:00Z）。
	in := time.Date(2026, 12, 24, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if got := response.FormatTime(in); got != want {
		t.Fatalf("response.FormatTime = %q, want %q", got, want)
	}
	if got := clusterFormatTime(in); got != want {
		t.Fatalf("clusterFormatTime = %q, want %q（旧实现重贴摆钟会得到 20:00Z）", got, want)
	}
	instant := dbInstant(in)
	if got := response.FormatTime(instant); got != want {
		t.Fatalf("dbInstant 渲染 = %q, want %q", got, want)
	}
	if got := instant.UTC().Format("2006-01-02T15:04:05Z"); got != "2026-12-24T12:00:00Z" {
		t.Fatalf("dbInstant 瞬间错误: %s", got)
	}
	if got := dbInstant(time.Time{}); !got.IsZero() {
		t.Fatalf("dbInstant(零值) 应保持零值，实际 %v", got)
	}
}
