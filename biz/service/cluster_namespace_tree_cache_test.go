package service

// cluster-namespace-tree 的 discovery 缓存钉测（2026-12-20）：
//   - resourceExistsInCluster 复用 kindMap 的 discovery 缓存：同集群同资源第二次不再打 apiserver
//   - core 组（/api/v1/）与有 apiGroup 的组（/apis/apps → /apis/apps/v1/）均正确判断
//   - 不存在的资源返回 false 且不写正命中缓存

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestResourceExistsInClusterUsesDiscoveryCache(t *testing.T) {
	resetKindMap(t)
	defer resetKindMap(t)
	d := newFixTestDB(t)
	if err := d.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		write := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch r.URL.Path {
		case "/api/v1/":
			write(map[string]any{"resources": []map[string]any{
				{"name": "pods", "kind": "Pod", "namespaced": true},
			}})
		case "/apis/apps":
			write(map[string]any{"preferredVersion": map[string]any{"groupVersion": "apps/v1"}})
		case "/apis/apps/v1/":
			write(map[string]any{"resources": []map[string]any{
				{"name": "deployments", "kind": "Deployment", "namespaced": true},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	fixInsertCluster(t, d, "c-disc", "c-disc", srv.URL)
	row := &db.TableCluster{ID: "c-disc", Name: "c-disc", ImportType: "token", ImportSecretInfo: "tok", APIServerURL: srv.URL}
	s := &Services{DB: d, Cfg: &config.Config{}}

	// 第一次：core 组实时 discovery（1 次 HTTP）。
	if !s.resourceExistsInCluster(row, "", "pods") {
		t.Fatal("pods 应存在于集群")
	}
	if got := reqCount.Load(); got != 1 {
		t.Fatalf("首次 core discovery 请求数 = %d, want 1", got)
	}
	// 第二次：命中 kindMap 缓存，零 HTTP。
	if !s.resourceExistsInCluster(row, "", "pods") {
		t.Fatal("pods 第二次应仍存在")
	}
	if got := reqCount.Load(); got != 1 {
		t.Fatalf("二次 core 查询仍打 apiserver：请求数 = %d, want 1", got)
	}

	// 有 apiGroup 的组：/apis/apps → /apis/apps/v1/（2 次 HTTP），第二次零 HTTP。
	if !s.resourceExistsInCluster(row, "apps", "deployments") {
		t.Fatal("deployments 应存在于集群")
	}
	if got := reqCount.Load(); got != 3 {
		t.Fatalf("apps 组 discovery 请求数 = %d, want 3（累计 1+2）", got)
	}
	if !s.resourceExistsInCluster(row, "apps", "deployments") {
		t.Fatal("deployments 第二次应仍存在")
	}
	if got := reqCount.Load(); got != 3 {
		t.Fatalf("二次 apps 查询仍打 apiserver：请求数 = %d, want 3", got)
	}

	// 不存在 ⇒ false，且不得写入正命中缓存。
	if s.resourceExistsInCluster(row, "", "nosuch") {
		t.Fatal("nosuch 不应存在")
	}
	if info, ok := loadKindInfo("r|c-disc||nosuch"); ok && info != nil {
		t.Fatalf("不存在的资源不应写正命中缓存: %+v", info)
	}
}
