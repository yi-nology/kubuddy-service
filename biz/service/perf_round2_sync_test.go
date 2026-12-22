package service

// 性能钉测（2026-12-20 第二轮）：
//   - 全量同步资源发现：各 API group 并发拉取但装配顺序不变（/apis 原序 + core 末尾）
//   - 增量同步：常态不回读 k8s_object_content；仅对确实消失的对象按 id 回读内容，
//     DELETED 广播的顺序与载荷不变

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestMCPDiscoverCacheableResourcesParallelPreservesOrder(t *testing.T) {
	var inFlight, maxInFlight int32
	groupNames := make([]string, 0, 10)
	for i := 1; i <= 10; i++ {
		groupNames = append(groupNames, fmt.Sprintf("g%02d.example.io", i))
	}

	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis" {
			groups := make([]map[string]any, 0, len(groupNames))
			for _, name := range groupNames {
				groups = append(groups, map[string]any{
					"name":             name,
					"preferredVersion": map[string]any{"groupVersion": name + "/v1"},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"groups": groups})
			return
		}
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxInFlight)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)

		if r.URL.Path == "/api/v1" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resources": []any{
					map[string]any{"name": "pods", "kind": "Pod"},
					map[string]any{"name": "ignored", "kind": "Ignored"},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resources": []any{
				map[string]any{"name": "deployments", "kind": "Deployment"},
			},
		})
	})
	defer srv.Close()

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)
	s := &Services{DB: d, Cfg: &config.Config{}}
	cli, err := s.clusterClient("c1")
	if err != nil {
		t.Fatalf("构建集群客户端失败: %v", err)
	}

	cfg := map[string]string{"/pods": "watch"}
	for _, name := range groupNames {
		cfg[name+"/deployments"] = "watch"
	}
	out := mcpDiscoverCacheableResources(context.Background(), cli, cfg)

	if len(out) != len(groupNames)+1 {
		t.Fatalf("发现资源数 = %d, want %d (%+v)", len(out), len(groupNames)+1, out)
	}
	for i, name := range groupNames {
		if out[i].APIGroup != name || out[i].Resource != "deployments" ||
			out[i].APIVersion != name+"/v1" || out[i].Kind != "Deployment" {
			t.Fatalf("第 %d 项顺序不符: %+v (want group %s)", i, out[i], name)
		}
	}
	last := out[len(out)-1]
	if last.APIGroup != "" || last.APIVersion != "v1" || last.Resource != "pods" || last.Kind != "Pod" {
		t.Fatalf("core group 应在最后且只保留配置内资源: %+v", last)
	}
	maxSeen := atomic.LoadInt32(&maxInFlight)
	if maxSeen < 2 {
		t.Fatalf("发现阶段未并发（maxInFlight=%d）", maxSeen)
	}
	if maxSeen > mcpDiscoveryGroupConcurrency {
		t.Fatalf("并发超过上限 %d: maxInFlight=%d", mcpDiscoveryGroupConcurrency, maxSeen)
	}
}

type incrementalPerfFixture struct {
	s      *Services
	db     *gorm.DB
	server *fakeAPIServer
}

func newIncrementalPerfFixture(t *testing.T, seedStale bool) *incrementalPerfFixture {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})

	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metadata": map[string]any{"resourceVersion": "100"},
			"items": []any{map[string]any{
				"metadata": map[string]any{
					"name": "pod-a", "namespace": "default", "uid": "u1",
					"resourceVersion": "7", "creationTimestamp": "2026-01-01T00:00:00Z",
				},
				"spec":   map[string]any{},
				"status": map[string]any{},
			}},
		})
	})
	t.Cleanup(srv.Close)
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)

	task := db.TableClusterSyncTask{
		ID: "t1", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1",
		K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "success",
	}
	if err := d.Create(&task).Error; err != nil {
		t.Fatalf("插入同步任务失败: %v", err)
	}
	ns := "default"
	rv := "7"
	content := "{\"metadata\":{\"name\":\"pod-a\"}}"
	seen := db.TableClusterSyncData{
		ID: "c1/u1", ClusterID: "c1", ClusterSyncTaskID: "t1", K8sUID: "u1",
		K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Pod", K8sResourceName: "pods",
		K8sNamespace: &ns, ClusterIDAndK8sNamespace: "c1/default", K8sName: "pod-a",
		K8sResourceVersion: &rv, K8sObjectContent: &content,
	}
	if err := d.Create(&seen).Error; err != nil {
		t.Fatalf("插入缓存行失败: %v", err)
	}
	if seedStale {
		staleRV := "3"
		staleContent := "{\"metadata\":{\"name\":\"pod-old\"}}"
		stale := db.TableClusterSyncData{
			ID: "c1/u2", ClusterID: "c1", ClusterSyncTaskID: "t1", K8sUID: "u2",
			K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Pod", K8sResourceName: "pods",
			K8sNamespace: &ns, ClusterIDAndK8sNamespace: "c1/default", K8sName: "pod-old",
			K8sResourceVersion: &staleRV, K8sObjectContent: &staleContent,
		}
		if err := d.Create(&stale).Error; err != nil {
			t.Fatalf("插入过期缓存行失败: %v", err)
		}
	}
	return &incrementalPerfFixture{s: &Services{DB: d, Cfg: &config.Config{}}, db: d, server: srv}
}

func captureIncrementalSQL(t *testing.T, d *gorm.DB, fn func()) []string {
	t.Helper()
	var mu sync.Mutex
	var sqls []string
	record := func(tx *gorm.DB) {
		mu.Lock()
		sqls = append(sqls, tx.Statement.SQL.String())
		mu.Unlock()
	}
	cb := d.Callback()
	name := "test:incr:sql"
	if err := cb.Query().After("gorm:query").Register(name, record); err != nil {
		t.Fatalf("注册 Query 回调失败: %v", err)
	}
	if err := cb.Row().After("gorm:row").Register(name, record); err != nil {
		t.Fatalf("注册 Row 回调失败: %v", err)
	}
	defer func() {
		_ = cb.Query().Remove(name)
		_ = cb.Row().Remove(name)
	}()
	fn()
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), sqls...)
}

func TestIncrementalSyncSkipsObjectContentReadWhenNothingDeleted(t *testing.T) {
	f := newIncrementalPerfFixture(t, false)
	ch := make(chan string, 4)
	mcpSSERegistry.Lock()
	mcpSSERegistry.items["incr-perf-sub"] = &mcpSSESubscription{
		ownerUserID: "u", uri: "k8s://cluster1", push: ch,
	}
	mcpSSERegistry.Unlock()
	defer unregisterMcpSubscription("incr-perf-sub")

	cr := &cluster.CachedResourceConfig{ApiGroup: "", Resource: "pods", SyncType: "watch"}
	sqls := captureIncrementalSQL(t, f.db, func() {
		f.s.incrementalSyncOnce("c1", "t1", cr)
	})
	dataScans := 0
	for _, q := range sqls {
		if strings.Contains(q, "k8s_object_content") {
			t.Fatalf("无对象消失的增量轮不应读取 k8s_object_content: %s", q)
		}
		if strings.Contains(q, "FROM `kb_cluster_sync_data`") && strings.HasPrefix(q, "SELECT") {
			dataScans++
		}
	}
	if dataScans != 1 {
		t.Fatalf("增量轮对 kb_cluster_sync_data 的 SELECT 次数 = %d, want 1（快照与消失判定合并为一次轻量扫描）; sqls=%v", dataScans, sqls)
	}
	select {
	case ev := <-ch:
		t.Fatalf("无对象变化时不应广播资源变更: %s", ev)
	default:
	}
	var row db.TableClusterSyncData
	if err := f.db.Where("id = ?", "c1/u1").First(&row).Error; err != nil {
		t.Fatalf("未变更对象行不应被删除: %v", err)
	}
}

func TestIncrementalSyncReadsObjectContentOnlyForDeletedRows(t *testing.T) {
	f := newIncrementalPerfFixture(t, true)
	createArchiveTable(t, f.db)
	ch := make(chan string, 4)
	mcpSSERegistry.Lock()
	mcpSSERegistry.items["incr-perf-sub"] = &mcpSSESubscription{
		ownerUserID: "u", uri: "k8s://cluster1", push: ch,
	}
	mcpSSERegistry.Unlock()
	defer unregisterMcpSubscription("incr-perf-sub")

	cr := &cluster.CachedResourceConfig{ApiGroup: "", Resource: "pods", SyncType: "watch"}
	sqls := captureIncrementalSQL(t, f.db, func() {
		f.s.incrementalSyncOnce("c1", "t1", cr)
	})
	contentQueries := 0
	for _, q := range sqls {
		if !strings.Contains(q, "k8s_object_content") {
			continue
		}
		contentQueries++
		if !strings.Contains(q, "id IN") {
			t.Fatalf("k8s_object_content 只应针对消失行按 id 批量回读: %s", q)
		}
	}
	if contentQueries != 1 {
		t.Fatalf("k8s_object_content 回读查询数 = %d, want 1; sqls=%v", contentQueries, sqls)
	}

	var deleted int64
	if err := f.db.Model(&db.TableClusterSyncData{}).Where("id = ?", "c1/u2").Count(&deleted).Error; err != nil {
		t.Fatalf("查询消失行失败: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("消失对象 u2 应被删除")
	}
	var kept int64
	if err := f.db.Model(&db.TableClusterSyncData{}).Where("id = ?", "c1/u1").Count(&kept).Error; err != nil {
		t.Fatalf("查询保留行失败: %v", err)
	}
	if kept != 1 {
		t.Fatalf("在线对象 u1 不应被删除")
	}

	select {
	case ev := <-ch:
		var payload map[string]json.RawMessage
		if err := json.Unmarshal([]byte(ev), &payload); err != nil {
			t.Fatalf("解析广播事件失败: %v (%s)", err, ev)
		}
		var uri, typ string
		_ = json.Unmarshal(payload["uri"], &uri)
		_ = json.Unmarshal(payload["type"], &typ)
		if uri != "k8s://cluster1/default/Pod/pod-old" || typ != "DELETED" {
			t.Fatalf("DELETED 广播事件不符: %s", ev)
		}
		var object map[string]any
		if err := json.Unmarshal(payload["object"], &object); err != nil {
			t.Fatalf("DELETED 广播 object 不是合法 JSON 对象: %v (%s)", err, ev)
		}
		meta, _ := object["metadata"].(map[string]any)
		if meta["name"] != "pod-old" {
			t.Fatalf("DELETED 广播应携带消失对象的缓存内容: %s", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("消失对象应广播 DELETED 事件")
	}
}
