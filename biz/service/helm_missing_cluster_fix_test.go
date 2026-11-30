package service

// ISSUE-056①（**2026-11-28 更正，结论已翻转**）：release 三读
// （getValues/getManifest/getNotes）对「集群不存在 / 集群打不通」的 .data 口径。
//
// ⚠️ 旧结论（2026-11-23）是「不存在集群 ⇒ 三读 data == 空串」，当时被记为
// wontfix（shell-out vs Go 内置的架构差异）。**该结论建立在错误前提上**：
// 当时的原版环境**没装 helm 二进制** ⇒ HelmService 的
// getValues/getManifest/getNotes 走 catch(IOException) 分支 return ""
// （HelmService.java:460-463 / 504-507 / 548-551）⇒ 把「环境缺 helm」
// 误当成了原版语义。
//
// 新取证（2026-11-28 对拍台活体，给原版容器装 helm v3.16.4 后复测，
// 原版 kb-orig@19080 vs 复刻@19090）：
//
//	集群不存在：原版 .data =
//	  "Error: Kubernetes cluster unreachable: the server could not find the requested resource"
//	集群已登记但 apiserver 打不通：原版 .data =
//	  "Error: Kubernetes cluster unreachable: an error on the server (\"{...502 原文...}\")
//	   has prevented the request from succeeding"
//
// ⇒ 复刻对齐为「原样渲染 helm CLI 的 Error: 文案」（不再吞成空串）。
//
// 钉三点：
//  1. 不存在集群 ⇒ 三读 data 逐字 == 原版实测文案；
//  2. 已登记集群但代理打不通 ⇒ data 以 "Error: " 开头（不再是空串）；
//  3. 第二条里 client-go 只会吐 "unknown" 的坑已被 response.FailNoContentType
//     堵住（代理 502 不带 Content-Type）⇒ 见 k8s_proxy_bad_gateway_text_test.go。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// helmMissingClusterExpected 是原版对「集群不存在」的三读实测文案（逐字）。
const helmMissingClusterExpected = "Error: Kubernetes cluster unreachable: the server could not find the requested resource"

// TestHelmReleaseReadsMissingClusterReturnsOriginalErrorText 钉「不存在集群 ⇒ 三读逐字对齐原版」。
func TestHelmReleaseReadsMissingClusterReturnsOriginalErrorText(t *testing.T) {
	s := newHelmFixServices(t)
	const uid = "no-such-cluster"
	calls := []struct {
		name string
		call func(c *app.RequestContext)
	}{
		{"getValues", func(c *app.RequestContext) {
			s.helmGetValues(context.Background(), c, &model.HelmControllerGetValuesReq{
				ClusterId: uid, Namespace: "default", Ns: "default", Name: "rel-x", Revision: 1,
			})
		}},
		{"getManifest", func(c *app.RequestContext) {
			s.helmGetManifest(context.Background(), c, &model.HelmControllerGetManifestReq{
				ClusterId: uid, Namespace: "default", Ns: "default", Name: "rel-x", Revision: 1,
			})
		}},
		{"getNotes", func(c *app.RequestContext) {
			s.helmGetNotes(context.Background(), c, &model.HelmControllerGetNotesReq{
				ClusterId: uid, Namespace: "default", Ns: "default", Name: "rel-x", Revision: 1,
			})
		}},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			c := newHelmFixCtx(http.MethodGet,
				"/api/helm.kuboard.cn/v4/"+uid+"/namespaces/default/releases/rel-x/revisions/1")
			tc.call(c)
			if got := c.Response.StatusCode(); got != http.StatusOK {
				t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
			}
			var body struct {
				Data string `json:"data"`
			}
			if err := json.Unmarshal(c.Response.Body(), &body); err != nil {
				t.Fatalf("解析响应失败: %v (body=%s)", err, c.Response.Body())
			}
			if body.Data != helmMissingClusterExpected {
				t.Fatalf("data = %q, want %q（原版装 helm 后实测文案）", body.Data, helmMissingClusterExpected)
			}
		})
	}
}

// TestHelmReleaseReadsExistingClusterKeepsErrorText 钉「不误伤」：
// 已登记集群但后端代理打不通时，仍按 CLI 文案渲染（"Error: ..."），不是空串。
func TestHelmReleaseReadsExistingClusterKeepsErrorText(t *testing.T) {
	// 代理桩：一律 404，模拟「集群登记存在但 k8s-api 代理打不到 apiserver」。
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer stub.Close()
	u, err := url.Parse(stub.URL)
	if err != nil {
		t.Fatalf("解析桩地址失败: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("取桩端口失败: %v", err)
	}

	s := newHelmFixServices(t)
	s.Cfg.Port = port
	if err := s.DB.Create(&db.TableCluster{
		ID: "c-exist", Name: "exist", ImportType: "token",
		ImportSecretInfo: "tok", APIServerURL: "https://10.0.0.1:6443",
	}).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}

	c := newHelmFixCtx(http.MethodGet,
		"/api/helm.kuboard.cn/v4/c-exist/namespaces/default/releases/rel-x/revisions/1")
	s.helmGetValues(context.Background(), c, &model.HelmControllerGetValuesReq{
		ClusterId: "c-exist", Namespace: "default", Ns: "default", Name: "rel-x", Revision: 1,
	})
	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	var body struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &body); err != nil {
		t.Fatalf("解析响应失败: %v (body=%s)", err, c.Response.Body())
	}
	if body.Data == "" {
		t.Fatalf("data 为空串：已登记集群的错误被误伤成空串，want \"Error: ...\"")
	}
	if !strings.HasPrefix(body.Data, "Error: ") {
		t.Fatalf("data = %q, want 前缀 \"Error: \"（helm CLI 文案）", body.Data)
	}
}
