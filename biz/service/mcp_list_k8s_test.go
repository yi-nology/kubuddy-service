package service

// list_k8s 直查契约：selector / limit / continueToken 必须真正下发，
// meta 与 summary 对齐原版 K8sResourceTools.list_k8s。

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestMcpListK8sAppliesSelectorsAndLimit(t *testing.T) {
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	var gotPath, gotQuery string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"p1"}},{"metadata":{"name":"p2"}}],"metadata":{"continue":"tok-next"}}`))
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u-list-k8s", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"","resource":"pods","verbs":["list"]}]}`)

	out, err := mcpListK8s(newFixCtx(http.MethodPost, "/mcp"), secUser("u-list-k8s"), map[string]any{
		"clusterId":     "c1",
		"apiGroup":      "",
		"resource":      "pods",
		"namespace":     "default",
		"fieldSelector": "status.podIP=10.244.3.5",
		"labelSelector": "app=nginx",
		"limit":         2,
	})
	if err != nil {
		t.Fatalf("list_k8s error: %v", err)
	}
	text := mcpContentText(out)
	if gotPath != "/api/v1/namespaces/default/pods" {
		t.Fatalf("路径 = %q；返回体 = %s", gotPath, text)
	}
	for _, want := range []string{"limit=2", "fieldSelector=status.podIP%3D10.244.3.5", "labelSelector=app%3Dnginx"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query = %q, 缺 %q", gotQuery, want)
		}
	}

	for _, want := range []string{
		`"cacheable":false`,
		`"scope":"namespace"`,
		`"truncated":true`,
		`"continueToken":"tok-next"`,
		`"fieldSelector":"status.podIP=10.244.3.5"`,
		"returned=2, truncated",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("返回体缺 %q: %s", want, text)
		}
	}
}

func TestMcpListK8sRejectsNonPositiveLimit(t *testing.T) {
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u-list-k8s", "namespace", "c1", "default",
		`{"rules":[{"apiGroup":"","resource":"pods","verbs":["list"]}]}`)

	out, err := mcpListK8s(newFixCtx(http.MethodPost, "/mcp"), secUser("u-list-k8s"), map[string]any{
		"clusterId": "c1", "apiGroup": "", "resource": "pods", "namespace": "default", "limit": 0,
	})
	if err != nil {
		t.Fatalf("list_k8s error: %v", err)
	}
	if text := mcpContentText(out); !strings.Contains(text, "invalid argument: limit must be positive") {
		t.Fatalf("limit=0 应报错，实际: %s", text)
	}
}
