package service

// 组版本发现（对齐原版 K8sResourceTools.resolveGroupVersion / discoverGroupVersion）。

import (
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestMcpK8sPathVUsesPreferredGroupVersion(t *testing.T) {
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	discoverCalls := 0
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis/autoscaling" {
			discoverCalls++
			_, _ = w.Write([]byte(`{"preferredVersion":{"groupVersion":"autoscaling/v2"}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)

	cl, err := mcpClusterClient("c1")
	if err != nil {
		t.Fatalf("取集群客户端失败: %v", err)
	}

	got := mcpK8sPathV(cl, "autoscaling", "horizontalpodautoscalers", "default", "h1")
	want := "/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers/h1"
	if got != want {
		t.Fatalf("路径 = %q, want %q", got, want)
	}
	// 组版本按 cluster|group 缓存：第二次不再探测 /apis/autoscaling。
	if got2 := mcpK8sPathV(cl, "autoscaling", "horizontalpodautoscalers", "default", "h2"); got2 !=
		"/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers/h2" {
		t.Fatalf("第二次路径 = %q", got2)
	}
	if discoverCalls != 1 {
		t.Fatalf("组版本探测次数 = %d, want 1（应命中缓存）", discoverCalls)
	}

	// core 组恒 /api/v1，不做发现。
	if got := mcpK8sPathV(cl, "", "pods", "default", "p1"); got != "/api/v1/namespaces/default/pods/p1" {
		t.Fatalf("core 组路径 = %q", got)
	}
}

func TestMcpGroupVersionFallsBackToV1(t *testing.T) {
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	fixInsertCluster(t, s.DB, "c2", "c2", fake.URL)
	cl, err := mcpClusterClient("c2")
	if err != nil {
		t.Fatalf("取集群客户端失败: %v", err)
	}
	if got := mcpGroupVersion(cl, "example.com"); got != "v1" {
		t.Fatalf("发现失败应回落 v1，实际 %q", got)
	}
	if got := mcpGroupVersion(nil, "autoscaling"); got != "v1" {
		t.Fatalf("无客户端应回落 v1，实际 %q", got)
	}
}
