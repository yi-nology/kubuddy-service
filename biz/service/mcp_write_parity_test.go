package service

// MCP 写工具的「与 Java 原版对齐」钉测（2026-12-10 对打台账的写路径缺陷）。
//
// 覆盖四类此前**静默错误**的行为：
//   - apply_k8s 的参数 / YAML 一致性校验与 metadata 拒绝字段（原版 apply_k8s:400-470）；
//   - apply_k8s 新建对象走 POST（按名 GET 404 ⇒ 不是 PUT）；
//   - delete_k8s_collection 的 DeleteOptions 与 selector 透传（原版 :899-940）；
//   - scale_workload 走 /scale 子资源 + merge-patch（原版 WorkloadExtTools:120）。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestMcpApplyK8sParamYAMLValidations 钉住 apply_k8s 的本地拒绝判据。
//
// 这些判据原版在打 apiserver 之前就返回，且文案带字段名 —— Agent 靠它纠正参数。
func TestMcpApplyK8sParamYAMLValidations(t *testing.T) {
	const cmYAML = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  namespace: default\ndata:\n  key: value"
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "多文档YAML",
			args: map[string]any{"clusterId": "c1", "apiGroup": "", "resource": "configmaps", "namespace": "default",
				"yaml": cmYAML + "\n---\n" + cmYAML},
			want: "multi-doc YAML not supported",
		},
		{
			name: "metadata带服务端字段",
			args: map[string]any{"clusterId": "c1", "apiGroup": "", "resource": "configmaps", "namespace": "default",
				"yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  namespace: default\n  uid: u-1"},
			want: "metadata.uid must not be specified",
		},
		{
			name: "apiGroup与YAML不一致",
			args: map[string]any{"clusterId": "c1", "apiGroup": "apps", "resource": "configmaps", "namespace": "default",
				"yaml": cmYAML},
			want: "apply_param_yaml_mismatch: apiGroup",
		},
		{
			name: "resource与kind不一致",
			args: map[string]any{"clusterId": "c1", "apiGroup": "", "resource": "deployments", "namespace": "default",
				"yaml": cmYAML},
			want: "apply_param_yaml_mismatch: resource",
		},
		{
			name: "namespace与YAML不一致",
			args: map[string]any{"clusterId": "c1", "apiGroup": "", "resource": "configmaps", "namespace": "other",
				"yaml": cmYAML},
			want: "apply_param_yaml_mismatch: namespace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := mcpWriteApplyK8s(secUser("u1"), tc.args)
			if err != nil {
				t.Fatalf("apply_k8s 返回 error: %v", err)
			}
			if text := mcpContentText(out); !strings.Contains(text, tc.want) {
				t.Errorf("应命中 %q，实际: %s", tc.want, text)
			}
		})
	}
}

// TestMcpApplyK8sCreatesWithPOST 钉住「新建对象」：按名 GET 404 ⇒ POST 集合路径。
//
// 早前 GET 打的是集合路径（恒 200）⇒ 永远走 PUT ⇒ 对不存在的对象 404，
// 新建能力整体不可用（连 dry-run 都进不了计划）。
func TestMcpApplyK8sCreatesWithPOST(t *testing.T) {
	// 授权缓存是进程级的（auth.GetAuthority 按 source+userID 缓存），
	// 同名用户在前一个夹具里的空权威会被复用 ⇒ 每个用例先清空。
	auth.EvictAllAuthority()
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	var paths []string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"metadata":{"uid":"u-1","name":"test-cm"}}`))
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"api","resource":"configmaps","verbs":["create"]}]}`)

	out, err := mcpWriteApplyK8s(secUser("u1"), map[string]any{
		"clusterId": "c1", "apiGroup": "", "resource": "configmaps", "namespace": "default",
		"yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  namespace: default\ndata:\n  key: value",
	})
	if err != nil {
		t.Fatalf("apply_k8s error: %v", err)
	}
	text := mcpContentText(out)
	if !strings.Contains(text, `"action":"created"`) {
		t.Errorf("新建应报 created: %s", text)
	}
	want := []string{
		"GET /api/v1/namespaces/default/configmaps/test-cm",
		"POST /api/v1/namespaces/default/configmaps",
	}
	if len(paths) != len(want) {
		t.Fatalf("请求序列 = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("第 %d 个请求 = %q, want %q", i, paths[i], want[i])
		}
	}
}

// TestMcpDeleteCollectionCarriesDeleteOptions 钉住集合删除的 DeleteOptions 与 selector。
//
// 早前 propagationPolicy 只写进 summary、请求体是空 —— 删 PVC 用 Foreground 时
// 实际拿到的仍是 Background，级联行为与调用方声明的相反。
func TestMcpDeleteCollectionCarriesDeleteOptions(t *testing.T) {
	// 授权缓存是进程级的（auth.GetAuthority 按 source+userID 缓存），
	// 同名用户在前一个夹具里的空权威会被复用 ⇒ 每个用例先清空。
	auth.EvictAllAuthority()
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	var gotURI, gotBody string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.RequestURI
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"Success"}`))
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"api","resource":"configmaps","verbs":["delete"]}]}`)

	out, err := mcpDeleteK8sCollection(newFixCtx(http.MethodPost, "/mcp"), secUser("u1"), map[string]any{
		"clusterId": "c1", "apiGroup": "", "resource": "configmaps", "namespace": "default",
		"labelSelector": "app=nginx", "fieldSelector": "metadata.name=foo",
		"propagationPolicy": "Foreground",
	})
	if err != nil {
		t.Fatalf("delete_k8s_collection error: %v", err)
	}
	if !strings.Contains(gotURI, "labelSelector=app%3Dnginx") {
		t.Errorf("labelSelector 未透传: %s", gotURI)
	}
	if !strings.Contains(gotURI, "fieldSelector=metadata.name%3Dfoo") {
		t.Errorf("fieldSelector 未透传: %s", gotURI)
	}
	var opts map[string]any
	if err := json.Unmarshal([]byte(gotBody), &opts); err != nil {
		t.Fatalf("DeleteOptions 不是合法 JSON: %q", gotBody)
	}
	if opts["propagationPolicy"] != "Foreground" {
		t.Errorf("DeleteOptions.propagationPolicy = %v, want Foreground（body=%q）", opts["propagationPolicy"], gotBody)
	}
	if text := mcpContentText(out); !strings.Contains(text, "[propagationPolicy=Foreground]") {
		t.Errorf("summary 应带 propagationPolicy: %s", text)
	}
}

// TestMcpScaleWorkloadUsesScaleSubresource 钉住 scale 的路径/补丁类型/返回形态。
func TestMcpScaleWorkloadUsesScaleSubresource(t *testing.T) {
	// 授权缓存是进程级的（auth.GetAuthority 按 source+userID 缓存），
	// 同名用户在前一个夹具里的空权威会被复用 ⇒ 每个用例先清空。
	auth.EvictAllAuthority()
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	var gotPath, gotCT, gotBody string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"spec":{"replicas":3},"status":{"observedGeneration":7}}`))
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["update"]}]}`)

	out, err := mcpScaleWorkload(newFixCtx(http.MethodPost, "/mcp"), secUser("u1"), map[string]any{
		"clusterId": "c1", "namespace": "default", "kind": "deployment", "name": "nginx", "replicas": 3,
	})
	if err != nil {
		t.Fatalf("scale_workload error: %v", err)
	}
	if gotPath != "/apis/apps/v1/namespaces/default/deployments/nginx/scale" {
		t.Errorf("应走 /scale 子资源，实际 %q", gotPath)
	}
	if !strings.HasPrefix(gotCT, "application/merge-patch+json") {
		t.Errorf("PATCH 必须 merge-patch（否则 415），实际 %q", gotCT)
	}
	if gotBody != `{"spec":{"replicas":3}}` {
		t.Errorf("body = %q", gotBody)
	}
	text := mcpContentText(out)
	for _, want := range []string{"scaled deployment default/nginx to 3 replicas", `"observedGeneration":7`} {
		if !strings.Contains(text, want) {
			t.Errorf("结果缺 %q: %s", want, text)
		}
	}
}

// TestMcpApplyK8sParsesLists 钉住 YAML 列表解析。
//
// 自写的「key: value」解析器遇到 `containers:` 这类列表会**静默丢字段**，
// 对象打到 apiserver 才报错。改用 yaml.v3 后，请求体里必须能看到容器定义。
func TestMcpApplyK8sParsesLists(t *testing.T) {
	auth.EvictAllAuthority()
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	var gotBody string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"metadata":{"uid":"u-2"}}`))
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u1", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["create"]}]}`)

	yamlDoc := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: live-dep
  namespace: default
spec:
  replicas: 2
  selector:
    matchLabels:
      app: live-dep
  template:
    metadata:
      labels:
        app: live-dep
    spec:
      containers:
        - name: nginx
          image: nginx:1.25
          ports:
            - containerPort: 80
`
	out, err := mcpWriteApplyK8s(secUser("u1"), map[string]any{
		"clusterId": "c1", "apiGroup": "apps", "resource": "deployments",
		"namespace": "default", "yaml": yamlDoc,
	})
	if err != nil {
		t.Fatalf("apply_k8s error: %v", err)
	}
	if text := mcpContentText(out); !strings.Contains(text, `"action":"created"`) {
		t.Fatalf("应创建成功: %s", text)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("请求体不是合法 JSON: %q", gotBody)
	}
	spec, _ := sent["spec"].(map[string]any)
	tpl, _ := spec["template"].(map[string]any)
	pods, _ := tpl["spec"].(map[string]any)
	containers, _ := pods["containers"].([]any)
	if len(containers) != 1 {
		t.Fatalf("containers 丢了（YAML 列表未解析）: %q", gotBody)
	}
	c0, _ := containers[0].(map[string]any)
	if c0["image"] != "nginx:1.25" {
		t.Errorf("容器镜像 = %v", c0["image"])
	}
	if spec["replicas"] != float64(2) {
		t.Errorf("replicas = %v", spec["replicas"])
	}
}
