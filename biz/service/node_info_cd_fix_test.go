package service

// 本文件钉住 node_info / CD 面 4 项审计修复的具体行为（状态码 / 响应体文案逐字 /
// 请求次序），不是"没报错"。证据两侧：
//
//  1. node_info 省略 apiGroup ⇒ 按 apps 组解析与鉴权
//     （原版 NodeInfoController.java:48 @RequestParam(defaultValue="apps")，
//     AbstractNamedValueMethodArgumentResolver 对缺省与空串都回退默认值）；
//  2. CD 的 cluster/namespace/name 空白 ⇒ 400 + KuboardResponse 信封
//     （原版 CdRequest @NotBlank ⇒ MethodArgumentNotValidException ⇒
//     KuboardExceptionHandler.java:168-184，不是 ProblemDetail）；
//  3. CD images 缺失且容器列表非空 ⇒ 500 + JEP 358 NPE 文案
//     （原版 CdService.java:127,137 抛 NPE ⇒ Exception handler ⇒ 信封 500）；
//  4. node_info 解析失败文案「apiVersion」400、集群上游错误按原版
//     RestClient 异常族分流 502/500。
//
// 脚手架（newFixTestDB / fixMigrate / newFixCtx / newFakeAPIServer /
// fixInsertCluster / fixGrantScope / fixEnvelopeMessage）复用同包
// k8s_proxy_fix_test.go，本文件不重复定义。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// nicdSetJSONBody 给 Hertz 上下文塞 JSON 请求体并设置 Content-Type。
func nicdSetJSONBody(c *app.RequestContext, body string) {
	fixJSONBody(c, body)
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))
}

// nicdEnvelope 解出信封三元组 (code, message, contentType)。
func nicdEnvelope(t *testing.T, c *app.RequestContext) (int, string, string) {
	t.Helper()
	var env struct {
		Message *string `json:"message"`
		Code    int     `json:"code"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析信封失败: %v (body=%s)", err, c.Response.Body())
	}
	msg := ""
	if env.Message != nil {
		msg = *env.Message
	}
	return env.Code, msg, string(c.Response.Header.ContentType())
}

// ---------- 修复 1：省略 apiGroup ⇒ 按 apps 组 ----------

// 省略 apiGroup + resource=nodes：原版按 apps 组解析，apps 组里没有 nodes
// ⇒ 400「不能找到对应的 apiVersion 和 resource apps/nodes」。
// 修复前 Go 用空串（core/v1 组）解析 ⇒ /api/v1/ 里有 nodes ⇒ 200。
func TestNodeInfoOmittedApiGroupDefaultsToApps(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})

	var paths []string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/apis/apps":
			_, _ = w.Write([]byte(`{"kind":"APIGroup","name":"apps","preferredVersion":{"groupVersion":"apps/v1"}}`))
		case "/apis/apps/v1/":
			_, _ = w.Write([]byte(`{"resources":[{"name":"deployments","namespaced":true,"kind":"Deployment"}]}`))
		default:
			// 若按 core/v1 解析会打到 /api/v1/ 并拿到 nodes ⇒ 200（修复前行为）
			if r.URL.Path == "/api/v1/" {
				_, _ = w.Write([]byte(`{"resources":[{"name":"nodes","namespaced":false,"kind":"Node"}]}`))
				return
			}
			http.NotFound(w, r)
		}
	})
	fixInsertCluster(t, d, "c1", "c1", fake.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet,
		"/api/k8s.kuboard.cn/v4/list-nodes?clusterId=c1&namespace=default&resource=nodes&resourceName=n1")
	s.nodeInfoListNodes(context.Background(), c, &model.NodeInfoControllerListNodesReq{
		ClusterId: "c1", Namespace: "default", Resource: "nodes", ResourceName: "n1",
	})

	if got := c.Response.StatusCode(); got != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", got, c.Response.Body())
	}
	code, msg, _ := nicdEnvelope(t, c)
	if code != http.StatusBadRequest {
		t.Fatalf("信封 code = %d, want 400", code)
	}
	// 文案逐字：apiGroup 默认值 apps + apiVersion 措辞
	if want := "不能找到对应的 apiVersion 和 resource apps/nodes"; msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
	if len(paths) == 0 || paths[0] != "/apis/apps" {
		t.Fatalf("首个解析请求 = %v, want 第一个打 /apis/apps（按 apps 组解析）", paths)
	}
}

// 省略 apiGroup 的正常链路回归：apps/deployments 可解析、鉴权按 apps 组通过、
// 最终原样返回 /api/v1/nodes 裸响应（无信封）。
func TestNodeInfoDefaultApiGroupHappyPath(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{})
	fixGrantScope(t, d, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["get","list"]}]}`)

	var paths []string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/apis/apps":
			_, _ = w.Write([]byte(`{"kind":"APIGroup","name":"apps","preferredVersion":{"groupVersion":"apps/v1"}}`))
		case "/apis/apps/v1/":
			_, _ = w.Write([]byte(`{"resources":[{"name":"deployments","namespaced":true,"kind":"Deployment"}]}`))
		case "/api/v1/nodes":
			_, _ = w.Write([]byte(`{"kind":"NodeList","items":[{"metadata":{"name":"n1"}}]}`))
		default:
			http.NotFound(w, r)
		}
	})
	fixInsertCluster(t, d, "c1", "c1", fake.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
	c := newFixCtx(http.MethodGet,
		"/api/k8s.kuboard.cn/v4/list-nodes?clusterId=c1&namespace=default&resource=deployments&resourceName=d1")
	s.nodeInfoListNodes(ctx, c, &model.NodeInfoControllerListNodesReq{
		ClusterId: "c1", Namespace: "default", Resource: "deployments", ResourceName: "d1",
	})

	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	body := string(c.Response.Body())
	if !strings.Contains(body, `"kind":"NodeList"`) {
		t.Fatalf("响应应为集群裸 NodeList, body=%s", body)
	}
	if strings.Contains(body, `"timestamp"`) {
		t.Fatalf("裸响应不应套 KuboardResponse 信封, body=%s", body)
	}
	want := []string{"/apis/apps", "/apis/apps/v1/", "/api/v1/nodes"}
	if len(paths) != len(want) {
		t.Fatalf("集群请求序列 = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("集群请求序列 = %v, want %v", paths, want)
		}
	}
}

// ---------- 修复 4a：解析失败文案逐字（apiVersion） ----------

// 触发点（2026-11-22 订正）：preferredVersion **存在**但 resources[] 里没有目标
// resource ⇒ 原版 mapResourceNameToKindByApiVersion 的 resource-not-found 分支
// （ClusterCacheService:1172-1176 KuboardException BAD_REQUEST）⇒ 400 + 本措辞。
// 旧版把触发点错放在「preferredVersion 缺失」——那条路径原版走 KbSpelWrapper
// （parse 在 catch 外）⇒ EL1008E ⇒ 500，已由 TestNodeInfoPreferredVersionMissingIs500SpEL
// 单独钉住；本用例保留其原本意图（resolve 失败的 apiVersion 措辞），改用正确触发点。
func TestNodeInfoResolveFailureUsesApiVersionMessage(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})

	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/apps":
			_, _ = w.Write([]byte(`{"preferredVersion":{"groupVersion":"apps/v1"}}`))
		case "/apis/apps/v1/":
			// resources[] 无 nodes ⇒ 落 resource-not-found。
			_, _ = w.Write([]byte(`{"resources":[{"name":"deployments","namespaced":true}]}`))
		default:
			http.NotFound(w, r)
		}
	})
	fixInsertCluster(t, d, "c1", "c1", fake.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet,
		"/api/k8s.kuboard.cn/v4/list-nodes?clusterId=c1&namespace=default&apiGroup=apps&resource=nodes&resourceName=n1")
	s.nodeInfoListNodes(context.Background(), c, &model.NodeInfoControllerListNodesReq{
		ClusterId: "c1", Namespace: "default", ApiGroup: "apps", Resource: "nodes", ResourceName: "n1",
	})

	if got := c.Response.StatusCode(); got != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", got, c.Response.Body())
	}
	_, msg, _ := nicdEnvelope(t, c)
	if want := "不能找到对应的 apiVersion 和 resource apps/nodes"; msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
}

// ---------- 修复 4b：集群上游错误按原版 RestClient 异常族分流 ----------

func TestNodeInfoUpstreamErrorStatus(t *testing.T) {
	cases := []struct {
		name       string
		serve      func(w http.ResponseWriter, r *http.Request)
		wantStatus int
		wantMsg    string // 非空则逐字断言
	}{
		{
			// 4xx ⇒ HttpClientErrorException ⇒ 502，message 带 targetUrl（:87-89）
			name: "apiserver 4xx ⇒ 502 + targetUrl 文案",
			serve: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "nope", http.StatusNotFound)
			},
			wantStatus: http.StatusBadGateway,
			wantMsg:    "404 Not Found targetUrl: /api/k8s.kuboard.cn/v4/list-nodes response: nope\n",
		},
		{
			// 5xx ⇒ HttpServerErrorException ⇒ 落 Exception handler ⇒ 500，
			// message 仅状态行（HttpStatusCodeException 构造不含响应体）
			name: "apiserver 5xx ⇒ 500 仅状态行",
			serve: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			},
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "500 Internal Server Error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFixTestDB(t)
			fixMigrate(t, d, &db.TableCluster{})

			fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/apis/apps":
					_, _ = w.Write([]byte(`{"preferredVersion":{"groupVersion":"apps/v1"}}`))
				case "/apis/apps/v1/":
					tc.serve(w, r)
				default:
					http.NotFound(w, r)
				}
			})
			fixInsertCluster(t, d, "c1", "c1", fake.URL)

			s := &Services{DB: d, Cfg: &config.Config{}}
			c := newFixCtx(http.MethodGet,
				"/api/k8s.kuboard.cn/v4/list-nodes?clusterId=c1&namespace=default&resource=nodes&resourceName=n1")
			s.nodeInfoListNodes(context.Background(), c, &model.NodeInfoControllerListNodesReq{
				ClusterId: "c1", Namespace: "default", Resource: "nodes", ResourceName: "n1",
			})

			if got := c.Response.StatusCode(); got != tc.wantStatus {
				t.Fatalf("状态码 = %d, want %d (body=%s)", got, tc.wantStatus, c.Response.Body())
			}
			code, msg, _ := nicdEnvelope(t, c)
			if code != tc.wantStatus {
				t.Fatalf("信封 code = %d, want %d", code, tc.wantStatus)
			}
			if tc.wantMsg != "" && msg != tc.wantMsg {
				t.Fatalf("message = %q, want %q", msg, tc.wantMsg)
			}
		})
	}
}

// 连不上集群（连接被拒）⇒ 原版 ResourceAccessException ⇒ Exception handler ⇒ 500。
func TestNodeInfoConnectionFailureIs500(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := ts.URL
	ts.Close() // 立即关闭 ⇒ 后续连接必失败
	fixInsertCluster(t, d, "c1", "c1", closedURL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet,
		"/api/k8s.kuboard.cn/v4/list-nodes?clusterId=c1&namespace=default&resource=nodes&resourceName=n1")
	s.nodeInfoListNodes(context.Background(), c, &model.NodeInfoControllerListNodesReq{
		ClusterId: "c1", Namespace: "default", Resource: "nodes", ResourceName: "n1",
	})

	if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
	}
	code, _, _ := nicdEnvelope(t, c)
	if code != http.StatusInternalServerError {
		t.Fatalf("信封 code = %d, want 500", code)
	}
}

// ---------- 修复 2：CD 空白字段 ⇒ 400 + KuboardResponse 信封 ----------

func TestCdBlankFieldsRejectedWithEnvelope400(t *testing.T) {
	// 每条 want 都是原版 MethodArgumentNotValidException.getMessage() 的逐字重建
	// （格式与字段错误两段均对照 Spring 6.1 源码钉死；末尾含 getMessage 的 "] " 尾随空格）。
	cases := []struct {
		name    string
		path    string
		body    string
		invoke  func(s *Services, ctx context.Context, c *app.RequestContext)
		wantMsg string
	}{
		{
			name: "update-image-tag cluster 空白 ⇒ 400 信封",
			path: "/api/cd.kuboard.cn/v4/update-image-tag",
			body: `{"cluster":" ","namespace":"ns","kind":"deployments","name":"d1"}`,
			invoke: func(s *Services, ctx context.Context, c *app.RequestContext) {
				s.cdUpdateImageTag(ctx, c, nil)
			},
			wantMsg: "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<?> cn.kuboard.k8s.cd.CdController.updateImageTag(cn.kuboard.k8s.cd.model.UpdateImageTagRequest,java.lang.Boolean): [Field error in object 'updateImageTagRequest' on field 'cluster': rejected value [ ]; codes [NotBlank.updateImageTagRequest.cluster,NotBlank.cluster,NotBlank.java.lang.String,NotBlank]; arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [updateImageTagRequest.cluster,cluster]; arguments []; default message [cluster]]; default message [must not be blank]] ",
		},
		{
			name: "update-image-tag namespace 空串 ⇒ 400 信封",
			path: "/api/cd.kuboard.cn/v4/update-image-tag",
			body: `{"cluster":"c1","namespace":"","kind":"deployments","name":"d1"}`,
			invoke: func(s *Services, ctx context.Context, c *app.RequestContext) {
				s.cdUpdateImageTag(ctx, c, nil)
			},
			wantMsg: "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<?> cn.kuboard.k8s.cd.CdController.updateImageTag(cn.kuboard.k8s.cd.model.UpdateImageTagRequest,java.lang.Boolean): [Field error in object 'updateImageTagRequest' on field 'namespace': rejected value []; codes [NotBlank.updateImageTagRequest.namespace,NotBlank.namespace,NotBlank.java.lang.String,NotBlank]; arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [updateImageTagRequest.namespace,namespace]; arguments []; default message [namespace]]; default message [must not be blank]] ",
		},
		{
			name: "restart-workload name 空白 ⇒ 400 信封",
			path: "/api/cd.kuboard.cn/v4/restart-workload",
			body: `{"cluster":"c1","namespace":"ns","kind":"deployments","name":"  "}`,
			invoke: func(s *Services, ctx context.Context, c *app.RequestContext) {
				s.cdRestartWorkload(ctx, c, nil)
			},
			wantMsg: "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<?> cn.kuboard.k8s.cd.CdController.restartWorkload(cn.kuboard.k8s.cd.model.RestartWorkloadRequest,java.lang.Boolean): [Field error in object 'restartWorkloadRequest' on field 'name': rejected value [  ]; codes [NotBlank.restartWorkloadRequest.name,NotBlank.name,NotBlank.java.lang.String,NotBlank]; arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [restartWorkloadRequest.name,name]; arguments []; default message [name]]; default message [must not be blank]] ",
		},
		{
			name: "多个字段同时空白 ⇒ 单条异常 with N errors",
			path: "/api/cd.kuboard.cn/v4/update-image-tag",
			body: `{"cluster":"","namespace":"ns","kind":"deployments","name":""}`,
			invoke: func(s *Services, ctx context.Context, c *app.RequestContext) {
				s.cdUpdateImageTag(ctx, c, nil)
			},
			wantMsg: "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<?> cn.kuboard.k8s.cd.CdController.updateImageTag(cn.kuboard.k8s.cd.model.UpdateImageTagRequest,java.lang.Boolean) with 2 errors: [Field error in object 'updateImageTagRequest' on field 'cluster': rejected value []; codes [NotBlank.updateImageTagRequest.cluster,NotBlank.cluster,NotBlank.java.lang.String,NotBlank]; arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [updateImageTagRequest.cluster,cluster]; arguments []; default message [cluster]]; default message [must not be blank]] [Field error in object 'updateImageTagRequest' on field 'name': rejected value []; codes [NotBlank.updateImageTagRequest.name,NotBlank.name,NotBlank.java.lang.String,NotBlank]; arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [updateImageTagRequest.name,name]; arguments []; default message [name]]; default message [must not be blank]] ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFixTestDB(t)
			fixMigrate(t, d, &db.TableCluster{})

			s := &Services{DB: d, Cfg: &config.Config{}}
			// 无登录用户：空白校验必须先于鉴权触发（否则会得 401/403）
			ctx := context.Background()
			c := newFixCtx(http.MethodPost, tc.path)
			nicdSetJSONBody(c, tc.body)
			tc.invoke(s, ctx, c)

			if got := c.Response.StatusCode(); got != http.StatusBadRequest {
				t.Fatalf("状态码 = %d, want 400 (body=%s)", got, c.Response.Body())
			}
			code, msg, ct := nicdEnvelope(t, c)
			if code != http.StatusBadRequest {
				t.Fatalf("信封 code = %d, want 400", code)
			}
			// 形态钉死：KuboardResponse 信封（application/json），不是 ProblemDetail
			if ct != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			if msg != tc.wantMsg {
				t.Fatalf("message 与原版不逐字一致:\n got = %q\nwant = %q", msg, tc.wantMsg)
			}
		})
	}
}

// kind 枚举读取失败（HttpMessageNotReadable）优先于 bean 校验：
// 原版 Jackson 读体先于 @Valid ⇒ 仍是 ProblemDetail "Failed to read request"，
// 不落入空白校验的信封文案。
func TestCdKindReadFailureBeatsBlankValidation(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
	nicdSetJSONBody(c, `{"cluster":" ","namespace":"ns","kind":"bogus","name":"d1"}`)
	s.cdUpdateImageTag(context.Background(), c, nil)

	if got := c.Response.StatusCode(); got != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", got, c.Response.Body())
	}
	ct := string(c.Response.Header.ContentType())
	if ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	body := string(c.Response.Body())
	if !strings.Contains(body, `"detail":"Failed to read request"`) {
		t.Fatalf("detail 应为 Failed to read request, body=%s", body)
	}
	if strings.Contains(body, "Validation failed") {
		t.Fatalf("kind 读取失败不应触发 bean 校验文案, body=%s", body)
	}
}

// ---------- 修复 3：images 缺失 ⇒ 500 + JEP 358 NPE 文案 ----------

// nicdCDCapture 记录假集群收到的请求序列与 PUT 体。
type nicdCDCapture struct {
	methods []string
	putBody string
}

// nicdClusterWithWorkload 建库、授 apps/deployments 的 update 权限、
// 起一个返回固定 workload 的假集群，返回 (捕获器, 服务, 上下文)。
func nicdClusterWithWorkload(t *testing.T, workloadJSON string) (*nicdCDCapture, *Services, context.Context) {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{})
	fixGrantScope(t, d, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["update"]}]}`)

	cap := &nicdCDCapture{}
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		cap.methods = append(cap.methods, r.Method+" "+r.URL.Path)
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(workloadJSON))
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			cap.putBody = string(b)
			_, _ = w.Write([]byte(`{"metadata":{"name":"d1"}}`))
		default:
			http.NotFound(w, r)
		}
	})
	fixInsertCluster(t, d, "c1", "c1", fake.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
	return cap, s, ctx
}

// images 缺失且 workload 含容器 ⇒ 原版在容器循环里对 getImages() 解引用抛 NPE
// ⇒ 500 信封 + JEP 358 文案，且 PUT 不会发出（NPE 先于写回）。
func TestCdImagesMissingWithContainersIs500NPE(t *testing.T) {
	cap, s, ctx := nicdClusterWithWorkload(t,
		`{"metadata":{"name":"d1"},"spec":{"template":{"spec":{"containers":[{"name":"c1","image":"nginx:1.2"}]}}}}`)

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
	want := `Cannot invoke "java.util.Map.entrySet()" because the return value of "cn.kuboard.k8s.cd.model.UpdateImageTagRequest.getImages()" is null`
	if msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
	for _, m := range cap.methods {
		if strings.HasPrefix(m, "PUT ") {
			t.Fatalf("NPE 应先于写回，不应发出 PUT，实际请求 = %v", cap.methods)
		}
	}
}

// images 缺失但 workload 没有任何容器列表：原版循环体不执行、不 NPE
// ⇒ 照常 PUT 原样 workload ⇒ 200（钉住 NPE 只在「进入容器循环」时触发）。
func TestCdImagesMissingNoContainersProceeds(t *testing.T) {
	cap, s, ctx := nicdClusterWithWorkload(t,
		`{"metadata":{"name":"d1"},"spec":{"template":{"spec":{}}}}`)

	c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
	nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1"}`)
	s.cdUpdateImageTag(ctx, c, nil)

	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	sawPut := false
	for _, m := range cap.methods {
		if strings.HasPrefix(m, "PUT ") {
			sawPut = true
		}
	}
	if !sawPut {
		t.Fatalf("无容器时应照常 PUT，实际请求 = %v", cap.methods)
	}
	if !strings.Contains(cap.putBody, `"metadata"`) {
		t.Fatalf("PUT 体应为原样 workload, putBody=%s", cap.putBody)
	}
}

// images 在场 ⇒ 正常替换镜像标签（cdApplyImages 改签名后的回归钉）。
func TestCdImagesPresentAppliesTags(t *testing.T) {
	cap, s, ctx := nicdClusterWithWorkload(t,
		`{"metadata":{"name":"d1"},"spec":{"template":{"spec":{"containers":[{"name":"c1","image":"nginx:1.2"}]}}}}`)

	c := newFixCtx(http.MethodPost, "/api/cd.kuboard.cn/v4/update-image-tag")
	nicdSetJSONBody(c, `{"cluster":"c1","namespace":"default","kind":"deployments","name":"d1","images":{"nginx:1.2":"nginx:1.3"}}`)
	s.cdUpdateImageTag(ctx, c, nil)

	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	if !strings.Contains(cap.putBody, `"image":"nginx:1.3"`) {
		t.Fatalf("PUT 体里镜像应替换为 nginx:1.3, putBody=%s", cap.putBody)
	}
	if strings.Contains(cap.putBody, `"image":"nginx:1.2"`) {
		t.Fatalf("PUT 体里不应残留旧镜像, putBody=%s", cap.putBody)
	}
}
