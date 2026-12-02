package service

// cluster-cache/export 的内容协商单测。
//
// 上游真相源：
//   - cn/kuboard/cluster/cache/export/ClusterCacheExportController.java:64-68
//     （@PostMapping(value = {"/export"}, produces = {"text/csv;charset=UTF-8"})）；
//   - Spring 在映射阶段按 produces 协商 Accept，协商失败 ⇒ 406 +
//     HttpMediaTypeNotAcceptableException，detail = "Acceptable representations: [...]."
//
// 实测原版（v4.3.7.1）：Accept: application/json ⇒ 406
// application/problem+json，body =
//
//	{"type":"about:blank","title":"Not Acceptable","status":406,
//	 "detail":"Acceptable representations: [text/csv;charset=UTF-8].",
//	 "instance":"/api/cluster.kuboard.cn/v4/cluster-cache/export"}
//
// ⚠️ 此时请求体本身非法（导出列为空）**仍然**是 406 ⇒ 406 早于参数校验。

import (
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// newAcceptCtx 造一个只带 Accept 头的 Hertz 上下文。
func newAcceptCtx(accept string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodPost)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/export")
	if accept != "" {
		c.Request.Header.Set("Accept", accept)
	}
	return c
}

// TestAcceptsTextCSV 钉住内容协商的判定口径。
func TestAcceptsTextCSV(t *testing.T) {
	cases := []struct {
		accept string
		want   bool
	}{
		{accept: "", want: true}, // 无 Accept 头 ⇒ 视作 */*
		{accept: "*/*", want: true},
		{accept: "text/*", want: true},
		{accept: "text/csv", want: true},
		{accept: "text/csv;charset=UTF-8", want: true},
		{accept: "TEXT/CSV", want: true}, // Spring 的 media type 解析大小写不敏感
		{accept: "application/json", want: false},
		{accept: "application/json, text/csv", want: true}, // 任一候选兼容即接受
		{accept: "application/json, application/xml", want: false},
		{accept: "application/*", want: false},
		{accept: "text/plain", want: false},
	}
	for _, tc := range cases {
		if got := acceptsTextCSV(newAcceptCtx(tc.accept)); got != tc.want {
			t.Fatalf("acceptsTextCSV(%q) = %v, want %v", tc.accept, got, tc.want)
		}
	}
}
