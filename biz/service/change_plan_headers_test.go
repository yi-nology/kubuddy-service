package service

// change-plan 端点的响应头形态钉测（2026-11-24 真原版实测校准）。
//
// 背景：change-plan 系列端点此前用 Hertz `c.JSON` 直出，**绕过 response.Emit** ⇒
// ① 不写安全 6 头；② Content-Type 是 `application/json; charset=utf-8`（带空格、
// 小写 charset）；③ 无 vary；④ TE 走 Content-Length。
//
// 原版（kb-orig@19080）实测 200 响应（ChangePlanController 走 Spring MVC +
// Jackson + HeaderWriterFilter）：
//
//	Content-Type: application/json;charset=UTF-8   ← 无空格、大写 UTF-8
//	X-Content-Type-Options / X-XSS-Protection / X-Frame-Options
//	Cache-Control / Pragma / Expires              ← 安全 6 头齐全
//	vary: accept-encoding
//	Transfer-Encoding: chunked
//
// 统一走 emitPlanJSON（response.Emit）后，这四项与原版逐项一致。
//
// 额外钉住**字节级响应体**：`{"list":[],"pageNum":1,"pageSize":20,"total":0}`
// ——原版直接返回 Map（无 KuboardResponse 信封），键序固定。

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/cloudwego/hertz/pkg/protocol"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// changePlanSecHeaders 是原版 ChangePlanController 响应的安全 6 头。
var changePlanSecHeaders = []string{
	"X-Content-Type-Options",
	"X-XSS-Protection",
	"X-Frame-Options",
	"Cache-Control",
	"Pragma",
	"Expires",
}

// rawHeader 按**原始字节键**取响应头值。
//
// ⚠️ 不能用 hertz 的 ResponseHeader.Get：它的 Peek 会先把查询键规范化成
// MIME 规范形式（textproto.CanonicalMIMEHeaderKey）⇒ 查 "X-XSS-Protection"
// 变成 "X-Xss-Protection"，而响应里存的键是原版字节级的 "X-XSS-Protection"
// ⇒ 取不到（实测：该头确实在响应里，只是 Get 取不到）。
// 原版的键大小写与字节一致（Tomcat 直发），故断言必须按原样键比对。
func rawHeader(h *protocol.ResponseHeader, key string) string {
	var v string
	h.VisitAll(func(k, val []byte) {
		if string(k) == key {
			v = string(val)
		}
	})
	return v
}

// assertChangePlanHeaders 断言响应头与原版逐项一致。
func assertChangePlanHeaders(t *testing.T, c *app.RequestContext) {
	t.Helper()
	h := &c.Response.Header
	if ct := rawHeader(h, "Content-Type"); ct != "application/json;charset=UTF-8" {
		t.Fatalf("content-type = %q, want application/json;charset=UTF-8（原版无空格、大写 UTF-8）", ct)
	}
	for _, k := range changePlanSecHeaders {
		if rawHeader(h, k) == "" {
			t.Fatalf("缺安全头 %s（原版 ChangePlanController 响应带全套安全 6 头）", k)
		}
	}
	if v := rawHeader(h, "vary"); v != "accept-encoding" {
		t.Fatalf("vary = %q, want accept-encoding", v)
	}
	if !c.Response.IsBodyStream() {
		t.Fatal("body 应为流式交付（chunked），原版 TE=chunked")
	}
}

// TestChangePlanListHeadersAlignOriginal 钉住 listPlans（GET change-plans）的
// 响应头 + **字节级响应体**。
func TestChangePlanListHeadersAlignOriginal(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{}, &db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{})
	c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans")
	// ⚠️ 需已认证上下文：change-plan 系列端点后续加了鉴权闸（ISSUE-049 P 面），
	// 未认证 ⇒ 401 无信封（该形态由 change_plan_auth_fix_test.go 单独钉）。
	s.listPlans(auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"}),
		c, &model.ChangePlanControllerListPlansReq{})

	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	assertChangePlanHeaders(t, c)

	// 字节级：原版直接返回 Map，键序 list/pageNum/pageSize/total，无信封。
	want := `{"list":[],"pageNum":1,"pageSize":20,"total":0}`
	got := string(c.Response.Body())
	if got != want {
		t.Fatalf("响应体与原版不逐字节一致\n got: %s\nwant: %s", got, want)
	}
	if strings.Contains(got, `"code"`) {
		t.Fatalf("不应有 KuboardResponse 信封: %s", got)
	}
}

// TestChangePlanErrorShapeKeepsNoEnvelope 钉住错误分支仍是「无信封」的 Map 形态
// （{success,message}）——原版 ChangePlanController.error(msg) 同款。
func TestChangePlanErrorShapeKeepsNoEnvelope(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{}, &db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{})
	c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/nonexistent")
	// 同上：已认证上下文（未认证 ⇒ 401，不是这里的 error Map 形态）。
	s.getPlan(auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"}),
		c, &model.ChangePlanControllerGetPlanReq{PlanId: "nonexistent"})

	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("status = %d, want 200（getPlan 的 not-found 走 error Map，不是 HTTP 错误码）", c.Response.StatusCode())
	}
	assertChangePlanHeaders(t, c)

	body := string(c.Response.Body())
	if !strings.HasPrefix(body, `{"success":false,"message":`) {
		t.Fatalf("错误体应是 {success,message} 无信封形态: %s", body)
	}
	if strings.Contains(body, `"code"`) {
		t.Fatalf("不应有 KuboardResponse 信封: %s", body)
	}
}
