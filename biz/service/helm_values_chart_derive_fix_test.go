package service

// Helm values 段头与「从 release 推导 chart」的判据（2026-12-04）。
//
// 背景（证据都在台账第三十二轮）：
//   · 原版 GET .../revisions/{rev}/values 的 data **首行是** "USER-SUPPLIED VALUES:"；
//   · 原版升级请求体**带**这一行（抓包），但 release 的实际 values 里没有这个键
//     ⇒ 原版后端应用前剥掉了；
//   · 原版升级请求体**没有 chart 字段** ⇒ 后端按 release 的 chart 元数据推导。

import (
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"

	"github.com/yi-nology/kubuddy-service/model/helm"
)

// TestHelmValuesTextWithHeader 钉住「有用户覆盖才补段头」。
func TestHelmValuesTextWithHeader(t *testing.T) {
	body := "api:\n  dashboard: false"
	if got := helmValuesTextWithHeader(true, body); got != helmValuesSectionHeader+"\n"+body {
		t.Fatalf("有 values 时应补段头，实际: %q", got)
	}
	if got := helmValuesTextWithHeader(false, body); got != body {
		t.Fatalf("空 values 不应补段头，实际: %q", got)
	}
}

// TestHelmStripValuesSectionHeader 钉住「只剥首个非空行且必须逐字匹配」。
func TestHelmStripValuesSectionHeader(t *testing.T) {
	const body = "api:\n  dashboard: false"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "带段头", in: helmValuesSectionHeader + "\n" + body, want: body},
		{name: "无段头不动", in: body, want: body},
		{name: "前导空行", in: "\n\n" + helmValuesSectionHeader + "\n" + body, want: body},
		{name: "CRLF", in: helmValuesSectionHeader + "\r\n" + "api:\r\n  dashboard: false", want: "api:\r\n  dashboard: false"},
		{name: "只有段头", in: helmValuesSectionHeader, want: ""},
		{name: "段头带值不是纯段头", in: "USER-SUPPLIED VALUES: x\napi: 1", want: "USER-SUPPLIED VALUES: x\napi: 1"},
		{name: "正文中间同名键不动", in: "api: 1\n" + helmValuesSectionHeader + "\n", want: "api: 1\n" + helmValuesSectionHeader + "\n"},
		{name: "空串", in: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := helmStripValuesSectionHeader(tc.in); got != tc.want {
				t.Fatalf("剥离结果不符\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

// TestHelmParseValuesDropsHeaderKey 钉住「段头不会被解析成一个顶层键」。
func TestHelmParseValuesDropsHeaderKey(t *testing.T) {
	raw := helmValuesSectionHeader + "\napi:\n  dashboard: false\ntolerations:\n- effect: NoExecute\n  value: \"true\""
	values, err := helmParseValues(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if _, ok := values["USER-SUPPLIED VALUES"]; ok {
		t.Fatalf("段头被解析成了顶层键: %#v", values)
	}
	api, ok := values["api"].(map[string]any)
	if !ok || api["dashboard"] != false {
		t.Fatalf("正文被破坏: %#v", values["api"])
	}
	list, ok := values["tolerations"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("列表正文被破坏: %#v", values["tolerations"])
	}
	// 不带段头的文本行为不变。
	plain, err := helmParseValues(body2())
	if err != nil || plain["api"] == nil {
		t.Fatalf("无段头文本解析异常: %v %#v", err, plain)
	}
}

func body2() string { return "api:\n  dashboard: false" }

// TestHelmChartRefFromRelease 钉住「从 release 推导 chart 引用」的三种形状。
func TestHelmChartRefFromRelease(t *testing.T) {
	rel := &release.Release{Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "traefik", Version: "42.4.1"}}}
	ref, err := helmChartRefFromRelease(rel)
	if err != nil || ref != "traefik" {
		t.Fatalf("应推导出 traefik，实际: %q %v", ref, err)
	}

	for name, r := range map[string]*release.Release{
		"nil release":      nil,
		"无 chart":          {},
		"无 metadata":       {Chart: &chart.Chart{}},
		"metadata 名称为空":  {Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "  "}}},
	} {
		_, err := helmChartRefFromRelease(r)
		var he *helmHTTPError
		if err == nil || !asHTTPError(err, &he) || he.status != 404 {
			t.Fatalf("%s 应返回 404 helmHTTPError，实际: %#v", name, err)
		}
	}
}

func asHTTPError(err error, target **helmHTTPError) bool {
	for err != nil {
		if he, ok := err.(*helmHTTPError); ok {
			*target = he
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// TestHelmUpgradeChartRefSkipsDBWhenExplicit 钉住「显式 chart 时不查库、先报解析错」。
func TestHelmUpgradeChartRefSkipsDBWhenExplicit(t *testing.T) {
	s := &Services{} // 故意不给 DB：显式 chart 路径不该碰库
	_, err := s.helmUpgradeChartRef("c", "ns", &helm.HelmControllerUpgradeReq{
		Chart: "bitnami/redis", ChartUploadId: "upl-x",
	}, "jwt", "alice")
	var he *helmHTTPError
	if err == nil || !asHTTPError(err, &he) || he.status != 400 {
		t.Fatalf("双提供应返回 400，实际: %#v", err)
	}
	if !strings.Contains(he.message, "不能同时提供") {
		t.Fatalf("错误文案不符: %q", he.message)
	}
}
