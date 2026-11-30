package service

import (
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// TestClusterFormatTimeKeepsWallClock 钉住 clusterFormatTime 只改时区标签、不改摆钟。
//
// 背景：本仓 DSN 带 loc=Asia/Shanghai&parseTime=true ⇒ 驱动交回的 time.Time 本地字段
// 就是 MySQL 里的摆钟值（14:35:15）。早期实现先取 t.UTC()（摆钟被换成 06:35:15）
// 再贴回 +08 标签 ⇒ 整列时间偏 8 小时，UI 上表现为「创建时间 8 小时前」。
//
// 与 auth.authDBTime / diagnostics.dbInstant 同一口径：直接用本地字段重贴时区。
func TestClusterFormatTimeKeepsWallClock(t *testing.T) {
	const wantClock = "2026-11-23T14:35:15.780"

	cases := []struct {
		name string
		in   time.Time
	}{
		{
			// 驱动按 loc=Local 解析：本地字段即库里的摆钟。
			name: "驱动按 Local 解析",
			in:   time.Date(2026, 11, 23, 14, 35, 15, 780*int(time.Millisecond), response.Location),
		},
		{
			// 驱动按 UTC 解析：t.UTC() 的字段与库里的摆钟字符串一致。
			name: "驱动按 UTC 解析",
			in:   time.Date(2026, 11, 23, 14, 35, 15, 780*int(time.Millisecond), time.UTC),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := clusterFormatTime(tc.in)
			if !strings.HasPrefix(got, wantClock) {
				t.Fatalf("摆钟被改写：got %s，期望以 %s 开头（偏 8 小时 ⇒ UI 显示「8 小时前」）", got, wantClock)
			}
			// 输出必须带时区偏移（Java SimpleDateFormat 的 XXX）。
			if !strings.HasSuffix(got, "+08:00") && !strings.HasSuffix(got, "Z") &&
				!strings.HasSuffix(got, "+00:00") {
				t.Fatalf("输出缺少时区偏移：got %s", got)
			}
		})
	}
}

// TestClusterFormatTimeDoesNotShiftInstant 钉住「重贴时区」不是「换瞬间」：
// 同一个瞬间在 loc=UTC 与 loc=Local 下渲染出的摆钟必须一致（否则就偏了 8 小时）。
func TestClusterFormatTimeDoesNotShiftInstant(t *testing.T) {
	loc := response.Location
	_, offset := time.Now().In(loc).Zone()
	if offset == 0 {
		t.Skip("当前时区偏移为 0，无法构造 8 小时偏差场景")
	}

	wall := time.Date(2026, 11, 23, 14, 35, 15, 0, loc)
	asUTC := time.Date(2026, 11, 23, 14, 35, 15, 0, time.UTC)

	gotLocal := clusterFormatTime(wall)
	gotUTC := clusterFormatTime(asUTC)
	if gotLocal != gotUTC {
		t.Fatalf("同一摆钟渲染不一致：Local=%s UTC=%s", gotLocal, gotUTC)
	}
}
