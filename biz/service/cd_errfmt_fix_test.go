package service

// 本文件钉住上轮审计留档 6 项修复的具体行为（状态码 / message 逐字 / 响应形状 /
// 401 次序），不是"没报错"。两侧证据：
//
//  1. CD 上游 4xx/55xx 文案：KuboardExceptionHandler.java:74-97（4xx :87-89 无条件
//     覆盖为 "状态行 targetUrl: 请求URI response: 响应体"）；5xx 落 :143-166
//     Exception 分支 ⇒ 500 + HttpStatusCodeException.getMessage()（仅状态行，无 body，
//     Spring HttpStatusCodeException.java:114-119）。CD/cluster_cache2/proxy 三处
//     统一委托 nodeInfoFailUpstream（同源渲染）。
//  2. CD 连接失败：原版 ResourceAccessException ⇒ Exception 分支 ⇒ 500（不是 502）。
//  3. preferredVersion 缺失：原版 ClusterCacheService.java:1146-1149 调
//     KbSpelWrapper.parse（KbSpelWrapper.java:26-29 不 catch）⇒ SpelEvaluationException
//     ⇒ 500 + EL 文案。文案用原版 fat jar 内 spring-expression-6.2.17 在原版 JDK17
//     实测（nodeInfoELPreferredVersionMissing）。
//  4. CD 结构缺失：原版 CdService.java:119-121 getChild 链先于容器循环，任一层缺失
//     即在控制器内 NPE ⇒ 500（JEP 358 文案用原版 JDK17 复刻原方法实测）。
//  5. getPlan 形状：ChangePlanController.java:97-100 返回 {success:true, plan:{…}}。
//  6. getPlan 未认证：ChangePlanController.resolveUserId 抛
//     McpChangePlanUnauthenticatedException ⇒ McpChangePlanForbiddenHandler:29-35
//     ⇒ 401 + 无信封 {error,reason}；次序为 先查 plan（未命中⇒200 不查认证）⇒
//     401 ⇒ owner 校验 403。
//
// 脚手架（newFixTestDB / fixMigrate / newFixCtx / newFakeAPIServer / fixInsertCluster /
// fixGrantScope / nicdEnvelope / nicdSetJSONBody / nicdClusterWithWorkload /
// fixEnvelopeMessage）复用同包既有测试文件，本文件不重复定义。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---------- 修复 1a：CD 上游 4xx/55xx 文案 ----------

// errfmtCluster 建库+授权+假集群，handler 决定假 apiserver 行为（区别于
// nicdClusterWithWorkload 的固定 workload 返回）。
func errfmtCluster(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*Services, context.Context) {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{})
	fixGrantScope(t, d, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["update"]}]}`)
	fake := newFakeAPIServer(t, handler)
	fixInsertCluster(t, d, "c1", "c1", fake.URL)
	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
	return s, ctx
}

// 4xx ⇒ 502 + "状态行 targetUrl: 请求URI response: 响应体"（逐字，KuboardExceptionHandler:87-89）。
func TestCDFailCluster4xxTargetUrlMessage(t *testing.T) {
	s, ctx := errfmtCluster(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":404}`))
	})
	c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
	nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1"}`)
	s.cdUpdateImageTag(ctx, c, nil)

	if got := c.Response.StatusCode(); got != http.StatusBadGateway {
		t.Fatalf("状态码 = %d, want 502 (body=%s)", got, c.Response.Body())
	}
	code, msg, _ := nicdEnvelope(t, c)
	if code != http.StatusBadGateway {
		t.Fatalf("信封 code = %d, want 502", code)
	}
	want := `404 Not Found targetUrl: /api/cd.kuboard.cn/v4/update-image-tag response: {"code":404}`
	if msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
}

// 5xx ⇒ 500 + 仅状态行（HttpStatusCodeException.getMessage() 不含响应体）。
func TestCDFailCluster5xxStatusLineOnly(t *testing.T) {
	s, ctx := errfmtCluster(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	})
	c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
	nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1"}`)
	s.cdUpdateImageTag(ctx, c, nil)

	if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
	}
	code, msg, _ := nicdEnvelope(t, c)
	if code != http.StatusInternalServerError {
		t.Fatalf("信封 code = %d, want 500", code)
	}
	if msg != "500 Internal Server Error" {
		t.Fatalf("message = %q, want 500 Internal Server Error（不得含响应体）", msg)
	}
	if strings.Contains(msg, "boom") {
		t.Fatalf("5xx message 不应拼接响应体: %q", msg)
	}
}

// ---------- 修复 2：CD 连接失败 ⇒ 500（三处站点） ----------

// closedCluster 建一个"连不上"的集群（server 立即关闭）。
func closedCluster(t *testing.T) (*Services, context.Context) {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{})
	fixGrantScope(t, d, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["update"]}]}`)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := ts.URL
	ts.Close()
	fixInsertCluster(t, d, "c1", "c1", closedURL)
	return &Services{DB: d, Cfg: &config.Config{}},
		auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
}

// 原版 ResourceAccessException ⇒ 500。旧实现 502 + "Failed to invoke upstream:"
// （该前缀属于 proxy 路径的 KuboardException，CD 路径没有）——断言 500 且不再带该前缀。
func TestCDConnectionFailureIs500(t *testing.T) {
	t.Run("update-image-tag GET 站点", func(t *testing.T) {
		s, ctx := closedCluster(t)
		c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
		nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1"}`)
		s.cdUpdateImageTag(ctx, c, nil)
		assertConnFail500(t, c)
	})

	t.Run("restart-workload PATCH 站点", func(t *testing.T) {
		s, ctx := closedCluster(t)
		c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/restart-workload")
		nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1"}`)
		s.cdRestartWorkload(ctx, c, nil)
		assertConnFail500(t, c)
	})

	t.Run("update-image-tag PUT 站点", func(t *testing.T) {
		// GET 成功返回完整 workload（走到写回），PUT 时掐断连接。
		workload := `{"metadata":{"name":"d1"},"spec":{"template":{"spec":{"containers":[{"name":"c1","image":"nginx:1.2"}]}}}}`
		s, ctx := errfmtCluster(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet:
				_, _ = w.Write([]byte(workload))
			case http.MethodPut:
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
					}
				}
			}
		})
		c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
		nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1","images":{"nginx:1.2":"nginx:1.3"}}`)
		s.cdUpdateImageTag(ctx, c, nil)
		assertConnFail500(t, c)
	})
}

// assertConnFail500 断言连接失败渲染为 500 信封，且不再携带 proxy 路径的
// "Failed to invoke upstream" 前缀（message 正文是底层 Go 错误文本，与 Spring
// I/O 文案的逐字差异沿用 node_info 的"未证实"口径，故不断言全文）。
func assertConnFail500(t *testing.T, c *app.RequestContext) {
	t.Helper()
	if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
	}
	code, msg, _ := nicdEnvelope(t, c)
	if code != http.StatusInternalServerError {
		t.Fatalf("信封 code = %d, want 500", code)
	}
	if strings.Contains(msg, "Failed to invoke upstream") {
		t.Fatalf("CD 连接失败不应带 proxy 路径前缀: %q", msg)
	}
	if msg == "" {
		t.Fatalf("message 不应为空")
	}
}

// ---------- 修复 1b：cluster_cache2 mapApiGroupCallError 同型 ----------

// 4xx ⇒ 502 + targetUrl 注入（writeKBError 渲染时按 KuboardExceptionHandler:87-89 补）；
// 5xx ⇒ 500 + 仅状态行（原版 HttpServerErrorException 落 Exception 分支）。
func TestClusterCacheUpstreamErrorRender(t *testing.T) {
	t.Run("4xx 注入 targetUrl/response", func(t *testing.T) {
		c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/direct")
		err := mapApiGroupCallError("c1", "http://127.0.0.1:1/apis/apps",
			&apiServerError{status: http.StatusNotFound, body: `{"reason":"nope"}`})
		writeKBError(c, err)

		if got := c.Response.StatusCode(); got != http.StatusBadGateway {
			t.Fatalf("状态码 = %d, want 502 (body=%s)", got, c.Response.Body())
		}
		code, msg, _ := nicdEnvelope(t, c)
		if code != http.StatusBadGateway {
			t.Fatalf("信封 code = %d, want 502", code)
		}
		want := `404 Not Found targetUrl: /api/cluster.kuboard.cn/v4/cluster-cache/direct response: {"reason":"nope"}`
		if msg != want {
			t.Fatalf("message = %q, want %q", msg, want)
		}
	})

	t.Run("5xx 仅状态行", func(t *testing.T) {
		c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/direct")
		err := mapApiGroupCallError("c1", "http://127.0.0.1:1/apis/apps",
			&apiServerError{status: http.StatusServiceUnavailable, body: "boom"})
		writeKBError(c, err)

		if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
			t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
		}
		code, msg, _ := nicdEnvelope(t, c)
		if code != http.StatusInternalServerError {
			t.Fatalf("信封 code = %d, want 500", code)
		}
		if msg != "503 Service Unavailable" {
			t.Fatalf("message = %q, want 503 Service Unavailable（不得含响应体）", msg)
		}
	})
}

// ---------- 修复 1c：proxyDiscover 同型 ----------

// proxyDiscover 4xx ⇒ 502 + targetUrl（注入请求路径）；5xx ⇒ 500 + 仅状态行。
func TestProxyDiscoverUpstreamErrorRender(t *testing.T) {
	const path = "/k8s-proxy/c1/api/v1/namespaces/ns/services/s1/proxy-discover/80"

	cases := []struct {
		name       string
		serve      func(w http.ResponseWriter)
		wantStatus int
		wantMsg    string
	}{
		{
			name: "4xx ⇒ 502 + targetUrl + response",
			serve: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("nope"))
			},
			wantStatus: http.StatusBadGateway,
			wantMsg:    "404 Not Found targetUrl: " + path + " response: nope",
		},
		{
			name: "5xx ⇒ 500 仅状态行",
			serve: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte("boom"))
			},
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "502 Bad Gateway",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFixTestDB(t)
			fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
				&db.TableGroupRole{}, &db.TableUserGroup{})
			// proxyHasAuthority: group "" ⇒ "api"、resource services ⇒ services/proxy。
			fixGrantScope(t, d, "u1", "namespace", "c1", "ns",
				`{"rules":[{"apiGroup":"api","resource":"services/proxy","verbs":["get"]}]}`)
			fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				tc.serve(w)
			})
			fixInsertCluster(t, d, "c1", "c1", fake.URL)

			s := &Services{DB: d, Cfg: &config.Config{}}
			ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
			c := newFixCtx(http.MethodGet, path)
			s.proxyDiscover(ctx, c, &k8s.KuboardProxyControllerProxyDiscoverReq{
				ClusterId: "c1", Namespace: "ns", Resource: "services", Name: "s1", Port: "80",
			})

			if got := c.Response.StatusCode(); got != tc.wantStatus {
				t.Fatalf("状态码 = %d, want %d (body=%s)", got, tc.wantStatus, c.Response.Body())
			}
			code, msg, _ := nicdEnvelope(t, c)
			if code != tc.wantStatus {
				t.Fatalf("信封 code = %d, want %d", code, tc.wantStatus)
			}
			if msg != tc.wantMsg {
				t.Fatalf("message = %q, want %q", msg, tc.wantMsg)
			}
		})
	}
}

// ---------- 修复 3：preferredVersion 缺失 ⇒ 500 + EL 文案 ----------

// 原版 KbSpelWrapper.parse 不 catch ⇒ SpelEvaluationException ⇒ Exception 分支 ⇒
// 500 + EL 文案（实测自原版 fat jar 内 spring-expression-6.2.17，JDK17）。
// ⚠️ 与任务书引用的 "EL1007E: Property 'preferredVersion' not found on type …"
// 不符——该措辞在原版 SpelMessage 模板中不存在，以实测为准。
func TestNodeInfoPreferredVersionMissingIs500SpEL(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})

	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis/apps" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	})
	fixInsertCluster(t, d, "c1", "c1", fake.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet,
		"/api/k8s.kuboard.cn/v4/list-nodes?clusterId=c1&namespace=default&apiGroup=apps&resource=nodes&resourceName=n1")
	s.nodeInfoListNodes(context.Background(), c, &k8s.NodeInfoControllerListNodesReq{
		ClusterId: "c1", Namespace: "default", ApiGroup: "apps", Resource: "nodes", ResourceName: "n1",
	})

	if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
	}
	code, msg, _ := nicdEnvelope(t, c)
	if code != http.StatusInternalServerError {
		t.Fatalf("信封 code = %d, want 500", code)
	}
	if msg != nodeInfoELPreferredVersionMissing {
		t.Fatalf("message = %q, want %q", msg, nodeInfoELPreferredVersionMissing)
	}
}

// ---------- 修复 4：CD 结构缺失 ⇒ 500 + JEP 358 NPE 文案 ----------

// 原版 getChild 链（CdService.java:119-121）先于容器循环：spec/template 缺失时
// NPE 在 getChild 内（"parent" is null）；template.spec 缺失时 NPE 在
// podTemplateSpec.getOrDefault。images 在场也一样（结构检查先执行）。
func TestCdApplyImagesStructureMissingIs500NPE(t *testing.T) {
	cases := []struct {
		name     string
		workload string
		wantMsg  string
	}{
		{
			name:     "缺 spec ⇒ getChild 内 parent NPE",
			workload: `{"metadata":{"name":"d1"}}`,
			wantMsg:  `Cannot invoke "java.util.Map.get(Object)" because "parent" is null`,
		},
		{
			name:     "缺 template ⇒ 第三层 getChild 内 parent NPE",
			workload: `{"spec":{"metadata":{}}}`,
			wantMsg:  `Cannot invoke "java.util.Map.get(Object)" because "parent" is null`,
		},
		{
			name:     "缺 template.spec ⇒ getOrDefault NPE",
			workload: `{"spec":{"template":{"metadata":{}}}}`,
			wantMsg:  `Cannot invoke "java.util.Map.getOrDefault(Object, Object)" because "podTemplateSpec" is null`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cap, s, ctx := nicdClusterWithWorkload(t, tc.workload)

			c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
			nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1","images":{"nginx:1.2":"nginx:1.3"}}`)
			s.cdUpdateImageTag(ctx, c, nil)

			if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
				t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
			}
			code, msg, _ := nicdEnvelope(t, c)
			if code != http.StatusInternalServerError {
				t.Fatalf("信封 code = %d, want 500", code)
			}
			if msg != tc.wantMsg {
				t.Fatalf("message = %q, want %q", msg, tc.wantMsg)
			}
			for _, m := range cap.methods {
				if strings.HasPrefix(m, "PUT ") {
					t.Fatalf("NPE 应先于写回，不应发出 PUT，实际请求 = %v", cap.methods)
				}
			}
		})
	}
}

// ---------- 修复 5+6：getPlan 包裹形状与 401 次序 ----------

// newGetPlanFixture 建 change-plan 两张表并插入 owner=u1 的 plan p1。
func newGetPlanFixture(t *testing.T) *Services {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableMCPChangePlan{}, &db.TableMCPChangePlanStep{})
	plan := db.TableMCPChangePlan{
		ID: "p1", UserID: "u1", Status: "CREATED", Description: "d",
	}
	if err := d.Create(&plan).Error; err != nil {
		t.Fatalf("插入 plan 失败: %v", err)
	}
	return &Services{DB: d}
}

// 顶层形状必须是 {success:true, plan:{…}}（ChangePlanController.java:97-100），
// 不是裸 plan 视图。
func TestGetPlanWrappedSuccessPlan(t *testing.T) {
	s := newGetPlanFixture(t)
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
	c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/p1")
	s.getPlan(ctx, c, &mcp.ChangePlanControllerGetPlanReq{PlanId: "p1"})

	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(c.Response.Body(), &top); err != nil {
		t.Fatalf("解析响应失败: %v (body=%s)", err, c.Response.Body())
	}
	if len(top) != 2 {
		t.Fatalf("顶层键数 = %d (%v), want 2 (success+plan)", len(top), top)
	}
	if string(top["success"]) != "true" {
		t.Fatalf("success = %s, want true", top["success"])
	}
	var view map[string]any
	if err := json.Unmarshal(top["plan"], &view); err != nil {
		t.Fatalf("plan 非对象: %v (body=%s)", err, top["plan"])
	}
	if view["planId"] != "p1" {
		t.Fatalf("plan.planId = %v, want p1", view["planId"])
	}
}

// 未认证 ⇒ 401 + 无信封 {error,reason}；且次序为「先查 plan（未命中⇒200 不查
// 认证）⇒ 401 ⇒ owner 403」——与 ChangePlanController.getPlan 一致。
func TestGetPlanAuthOrdering(t *testing.T) {
	t.Run("plan 存在且未认证 ⇒ 401", func(t *testing.T) {
		s := newGetPlanFixture(t)
		c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/p1")
		s.getPlan(context.Background(), c, &mcp.ChangePlanControllerGetPlanReq{PlanId: "p1"})

		if got := c.Response.StatusCode(); got != http.StatusUnauthorized {
			t.Fatalf("状态码 = %d, want 401 (body=%s)", got, c.Response.Body())
		}
		want := `{"error":"unauthorized","reason":"change-plan operations require an authenticated user"}`
		if string(c.Response.Body()) != want {
			t.Fatalf("body = %s, want %s", c.Response.Body(), want)
		}
	})

	t.Run("plan 不存在 ⇒ 200 not found（不查认证，原版次序）", func(t *testing.T) {
		s := newGetPlanFixture(t)
		c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/missing")
		s.getPlan(context.Background(), c, &mcp.ChangePlanControllerGetPlanReq{PlanId: "missing"})

		if got := c.Response.StatusCode(); got != http.StatusOK {
			t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
		}
		var top map[string]any
		if err := json.Unmarshal(c.Response.Body(), &top); err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if top["success"] != false || top["message"] != "plan not found: missing" {
			t.Fatalf("body = %v, want success:false + plan not found", top)
		}
	})

	t.Run("非 owner ⇒ 403 forbidden Map", func(t *testing.T) {
		s := newGetPlanFixture(t)
		ctx := auth.WithUser(context.Background(), &auth.User{ID: "u2", Username: "u2"})
		c := newFixCtx(http.MethodGet, "/api/mcp.kuboard.cn/v4/change-plans/p1")
		s.getPlan(ctx, c, &mcp.ChangePlanControllerGetPlanReq{PlanId: "p1"})

		if got := c.Response.StatusCode(); got != http.StatusForbidden {
			t.Fatalf("状态码 = %d, want 403 (body=%s)", got, c.Response.Body())
		}
		var top map[string]any
		if err := json.Unmarshal(c.Response.Body(), &top); err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if top["error"] != "forbidden" || top["planId"] != "p1" {
			t.Fatalf("body = %v, want error:forbidden + planId", top)
		}
	})
}
