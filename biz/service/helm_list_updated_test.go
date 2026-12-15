package service

import (
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	helmtime "helm.sh/helm/v3/pkg/time"
)

// ISSUE-161（2026-12-15 43 /helm/releases/list 非空态对拍）：
//
// 原版 HelmService.listReleases 调 helm list --output json，updated 字段是
// helm CLI 的 releaseElement.Updated = LastDeployed.String()（Go time.String()，
// 形如 "2026-12-15 18:02:44.890778 +0800 CST"）；复刻列表此前用 RFC3339Nano
// ⇒ API 不同型，且原版前端 dayjs 对两种字符串的解析结果差 14 小时 ⇒ 页面
// 「更新时间」列也不一致。detail / revisions 两侧都是 RFC3339，不得一起改。
func TestHelmListUpdatedTimeMatchesHelmListCLI(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	ts := time.Date(2026, 12, 15, 18, 2, 44, 890778000, loc)
	rel := &release.Release{
		Name:      "kb-helm-probe",
		Namespace: "kb-helm-probe",
		Version:   1,
		Info: &release.Info{
			Status:       release.StatusDeployed,
			LastDeployed: helmtime.Time{Time: ts},
		},
	}

	const wantList = "2026-12-15 18:02:44.890778 +0800 CST"
	if got := helmSummaryOf(rel).Updated; got != wantList {
		t.Fatalf("列表 Summary.updated = %q, want %q（helm list -o json 的 Go time.String() 口径）", got, wantList)
	}
	if got := helmListUpdatedTime(time.Time{}); got != "-" {
		t.Fatalf("零值 updated = %q, want \"-\"（helm list CLI 零值渲染）", got)
	}

	const wantDetail = "2026-12-15T18:02:44.890778+08:00"
	if got := helmDetailOf(rel).Updated; got == nil || *got != wantDetail {
		t.Fatalf("详情 updated = %v, want %q（helm status JSON 仍是 RFC3339）", got, wantDetail)
	}
	if got := helmFormatTime(ts); got != wantDetail {
		t.Fatalf("helmFormatTime = %q, want %q（revisions 仍用 RFC3339）", got, wantDetail)
	}

	// 详情不填 chart 三键：原版读 helm status --output json 顶层 chart（helm 3.x 无此键）
	// ⇒ 响应里 chart/chartName/chartVersion 不出现；即便 SDK 的 rel.Chart 有元数据也不补。
	rel.Chart = &chart.Chart{Metadata: &chart.Metadata{Name: "kb-helm-probe", Version: "0.1.0"}}
	d := helmDetailOf(rel)
	if d.Chart != nil || d.ChartName != nil || d.ChartVersion != nil {
		t.Fatalf("详情不应输出 chart/chartName/chartVersion：chart=%v chartName=%v chartVersion=%v", d.Chart, d.ChartName, d.ChartVersion)
	}
}
