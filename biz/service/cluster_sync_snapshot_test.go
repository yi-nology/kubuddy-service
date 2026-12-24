package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/leader"

	"gorm.io/gorm"
)

func TestCacheSafetyPaging(t *testing.T) {
	for _, mode := range []string{"ok", "410", "badJSON", "missingItems", "invalidItem", "versionChange", "limit", "full-limit"} {
		t.Run(mode, func(t *testing.T) {
			f := newIncrementalPerfFixture(t, true)
			createArchiveTable(t, f.db)
			srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("continue") == "" {
					_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"101","continue":"p2"},"items":[{"metadata":{"uid":"u1","name":"pod-a","namespace":"default","resourceVersion":"7"}}]}`)
					return
				}
				switch mode {
				case "ok":
					_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"101"},"items":[{"metadata":{"uid":"u2","name":"pod-old","namespace":"default","resourceVersion":"3"}}]}`)
				case "410":
					http.Error(w, "Expired", http.StatusGone)
				case "badJSON":
					_, _ = fmt.Fprint(w, `{"items":[`)
				case "missingItems":
					_, _ = fmt.Fprint(w, `{"metadata":{}}`)
				case "invalidItem":
					_, _ = fmt.Fprint(w, `{"items":[null]}`)
				case "versionChange":
					_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"102"},"items":[]}`)
				case "limit", "full-limit":
					page, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Query().Get("continue"), "p"))
					_, _ = fmt.Fprintf(w, `{"metadata":{"resourceVersion":"101","continue":"p%d"},"items":[]}`, page+1)
				}
			})
			var row db.TableCluster
			if err := f.db.First(&row).Error; err != nil {
				t.Fatal(err)
			}
			row.APIServerURL = srv.URL
			if err := f.db.Save(&row).Error; err != nil {
				t.Fatal(err)
			}
			pkgcluster.Evict("c1")
			defer pkgcluster.Evict("c1")
			ch := make(chan string, 8)
			mcpSSERegistry.Lock()
			mcpSSERegistry.items["review"] = &mcpSSESubscription{ownerUserID: "review", uri: "k8s://cluster1", push: ch}
			mcpSSERegistry.Unlock()
			defer unregisterMcpSubscription("review")
			cr := &cluster.CachedResourceConfig{Resource: "pods", SyncType: "watch"}
			if mode == "full-limit" {
				cli, err := pkgcluster.BuildClient(&row)
				if err != nil {
					t.Fatal(err)
				}
				total, rv, err := f.s.syncResourceItems(context.Background(), cli, &row, "t1", cr, "v1", "Pod", nil)
				if err == nil || rv != "" {
					t.Fatalf("accepted incomplete full snapshot total=%d rv=%s err=%v", total, rv, err)
				}
			} else {
				f.s.incrementalSyncOnce("c1", "t1", cr)
			}
			if strings.HasSuffix(mode, "limit") && len(srv.recorded()) != clusterSyncMaxPages {
				t.Fatalf("only %d requests", len(srv.recorded()))
			}
			var ids []string
			if err := f.db.Model(&db.TableClusterSyncData{}).Pluck("k8s_uid", &ids).Error; err != nil {
				t.Fatal(err)
			}
			var task db.TableClusterSyncTask
			if err := f.db.First(&task).Error; err != nil {
				t.Fatal(err)
			}
			if mode == "ok" {
				if task.ObjectCount != 2 || task.IncrementalSyncCycleCount != 1 {
					t.Fatalf("complete list not counted: %+v", task)
				}
			} else if task.IncrementalSyncCycleCount != 0 || task.K8sResourceVersion != nil {
				t.Fatalf("advanced partial progress: %+v", task)
			}
			for len(ch) > 0 {
				t.Errorf("unexpected notification: %s", <-ch)
			}
			if len(ids) != 2 {
				t.Errorf("second page lost")
			}
		})
	}
}

func TestCacheSafetyDrain(t *testing.T) {
	f := newIncrementalPerfFixture(t, true)
	fixInsertNamespaceCache(t, f.db, "svc-cache", "c1", "", "services", "svc")
	next := make(chan struct{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis":
			_, _ = fmt.Fprint(w, `{"groups":[]}`)
		case "/api/v1":
			_, _ = fmt.Fprint(w, `{"resources":[{"name":"pods","kind":"Pod"},{"name":"services","kind":"Service"}]}`)
		case "/api/v1/pods":
			close(next)
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
			}
		default:
			t.Errorf("unexpected GET: %s", r.URL.Path)
		}
	})
	var row db.TableCluster
	if err := f.db.First(&row).Error; err != nil {
		t.Fatal(err)
	}
	row.APIServerURL = srv.URL
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	var result error
	f.s.goWorker(func(ctx context.Context) { result = f.s.fullSyncCluster(&row) })
	select {
	case <-next:
	case <-time.After(6 * time.Second):
		t.Fatal("sync not started")
	}
	if err := f.s.StopWorkers(context.Background()); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := f.db.Model(&db.TableClusterSyncData{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	var tasks []db.TableClusterSyncTask
	if err := f.db.Find(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.K8sResourceName == "services" || task.FullSyncStatus == "processing" || task.FullSyncStatus == "failed" {
			t.Errorf("unexpected task after cancellation: %+v", task)
		}
	}
	for _, r := range srv.recorded() {
		t.Logf("GET %s", r.URI)
	}
	if !errors.Is(result, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", result)
	}
	if count != 3 {
		t.Errorf("graceful shutdown deleted cache entries")
	}
}

// newEventsPerfFixture 把默认 pods 夹具改造成 events 资源（#93 只归档 events）。
func newEventsPerfFixture(t *testing.T, seedStale bool) *incrementalPerfFixture {
	t.Helper()
	f := newIncrementalPerfFixture(t, seedStale)
	if err := f.db.Model(&db.TableClusterSyncData{}).Where("cluster_id = ?", "c1").
		Updates(map[string]any{"k8s_resource_name": "events", "k8s_kind": "Event"}).Error; err != nil {
		t.Fatalf("切换 events 夹具缓存行失败: %v", err)
	}
	if err := f.db.Model(&db.TableClusterSyncTask{}).Where("id = ?", "t1").
		Updates(map[string]any{"k8s_resource_name": "events", "k8s_kind": "Event"}).Error; err != nil {
		t.Fatalf("切换 events 夹具任务行失败: %v", err)
	}
	return f
}

// TestCacheSafetyArchive 钉住 #93：归档表 kb_cluster_sync_data_deleted 只保留
// events 的历史行（对齐上游）；其它资源删除只做物理删除，不再写入归档表。
func TestCacheSafetyArchive(t *testing.T) {
	t.Run("非 events 资源不写归档表", func(t *testing.T) {
		f := newIncrementalPerfFixture(t, true)
		createArchiveTable(t, f.db)
		pkgcluster.Evict("c1")
		defer pkgcluster.Evict("c1")
		f.s.incrementalSyncOnce("c1", "t1", &cluster.CachedResourceConfig{Resource: "pods", SyncType: "watch"})
		var live, dead int64
		if err := f.db.Model(&db.TableClusterSyncData{}).Count(&live).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Table("kb_cluster_sync_data_deleted").Count(&dead).Error; err != nil {
			t.Fatal(err)
		}
		if live != 1 || dead != 0 {
			t.Fatalf("pods 消失对象应物理删除且不写归档表: live=%d dead=%d", live, dead)
		}
	})

	t.Run("events 资源写入归档表", func(t *testing.T) {
		f := newEventsPerfFixture(t, true)
		createArchiveTable(t, f.db)
		pkgcluster.Evict("c1")
		defer pkgcluster.Evict("c1")
		f.s.incrementalSyncOnce("c1", "t1", &cluster.CachedResourceConfig{Resource: "events", SyncType: "watch"})
		var live, dead int64
		if err := f.db.Model(&db.TableClusterSyncData{}).Count(&live).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Table("kb_cluster_sync_data_deleted").Count(&dead).Error; err != nil {
			t.Fatal(err)
		}
		var history db.TableClusterSyncData
		if err := f.db.Table("kb_cluster_sync_data_deleted").Where("k8s_uid = ?", "u2").First(&history).Error; err != nil {
			t.Fatal(err)
		}
		if history.K8sObjectContent == nil || history.DeleteTime == nil || history.K8sName != "pod-old" {
			t.Errorf("incomplete archive: %+v", history)
		}
		if live != 1 || dead != 1 {
			t.Fatalf("events 历史行应归档: live=%d dead=%d", live, dead)
		}
	})
}

func TestCacheSafetyOrder(t *testing.T) {
	states := map[string]string{}
	for _, deniedFirst := range []bool{true, false} {
		label := "denied-last"
		if deniedFirst {
			label = "denied-first"
		}
		t.Run(label, func(t *testing.T) {
			f := newIncrementalPerfFixture(t, false)
			defer func() { _ = f.s.StopWorkers(context.Background()) }()
			srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/apis":
					_, _ = fmt.Fprint(w, `{"groups":[]}`)
				case "/api/v1":
					x, y := `{"name":"services","kind":"Service"}`, `{"name":"pods","kind":"Pod"}`
					if !deniedFirst {
						x, y = y, x
					}
					_, _ = fmt.Fprintf(w, `{"resources":[%s,%s]}`, x, y)
				case "/api/v1/pods":
					_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"101"},"items":[{"metadata":{"uid":"u1","name":"pod-a","namespace":"default","resourceVersion":"7"}}]}`)
				case "/api/v1/services":
					http.Error(w, "forbidden", http.StatusForbidden)
				default:
					t.Errorf("unexpected path %v", r.URL.Path)
				}
			})
			var row db.TableCluster
			if err := f.db.First(&row).Error; err != nil {
				t.Fatal(err)
			}
			row.APIServerURL = srv.URL
			pkgcluster.Evict("c1")
			defer pkgcluster.Evict("c1")
			err := f.s.fullSyncCluster(&row)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.db.First(&row).Error; err != nil {
				t.Fatal(err)
			}
			if row.ImportStatus == nil {
				t.Fatal("missing import status")
			}
			states[label] = *row.ImportStatus
			t.Logf("Pods 200, Services 403, %s: import_status=%s fullSyncCluster=%v", label, *row.ImportStatus, err)
		})
	}
	if states["denied-first"] != "success" || states["denied-last"] != "success" {
		t.Error("same result set, different cluster status by discovery order")
	}
}

func TestCacheSafetyWriteFailure(t *testing.T) {
	f := newIncrementalPerfFixture(t, false)
	if err := f.db.Model(&db.TableClusterSyncData{}).Where("k8s_uid=?", "u1").Update("k8s_resource_version", "6").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("CREATE TRIGGER fail_cache_write BEFORE INSERT ON kb_cluster_sync_data BEGIN SELECT RAISE(FAIL, 'simulated cache failure'); END;").Error; err != nil {
		t.Fatal(err)
	}
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	ch := make(chan string, 8)
	mcpSSERegistry.Lock()
	mcpSSERegistry.items["review"] = &mcpSSESubscription{ownerUserID: "review", uri: "k8s://cluster1", push: ch}
	mcpSSERegistry.Unlock()
	defer unregisterMcpSubscription("review")
	f.s.incrementalSyncOnce("c1", "t1", &cluster.CachedResourceConfig{Resource: "pods", SyncType: "watch"})
	var rv string
	if err := f.db.Model(&db.TableClusterSyncData{}).Select("k8s_resource_version").Where("k8s_uid=?", "u1").Scan(&rv).Error; err != nil {
		t.Fatal(err)
	}
	var cycles int64
	if err := f.db.Model(&db.TableClusterSyncTask{}).Select("incremental_sync_cycle_count").Where("id=?", "t1").Scan(&cycles).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("stored object rv=%s, source rv=7, cycles=%d, notifications=%d", rv, cycles, len(ch))
	if rv != "6" || cycles != 0 {
		t.Fatal("a failed write was marked complete")
	}
	if len(ch) > 0 {
		t.Errorf("uncommitted update sent to subscribers: %s", <-ch)
	}
}

func createArchiveTable(t *testing.T, d *gorm.DB) {
	t.Helper()
	// CREATE TABLE AS SELECT 在 SQLite 中丢失了时间列类型。
	var schema string
	if err := d.Raw("SELECT sql FROM sqlite_master WHERE type='table' AND name='kb_cluster_sync_data'").Scan(&schema).Error; err != nil {
		t.Fatal(err)
	}
	if err := d.Exec(strings.Replace(schema, "kb_cluster_sync_data", "kb_cluster_sync_data_deleted", 1)).Error; err != nil {
		t.Fatal(err)
	}
}

func TestCacheSafetyArchiveFailure(t *testing.T) {
	f := newEventsPerfFixture(t, true)
	createArchiveTable(t, f.db)
	if err := f.db.Exec("CREATE TRIGGER reject_archive BEFORE INSERT ON kb_cluster_sync_data_deleted BEGIN SELECT RAISE(FAIL, 'archive write error'); END;").Error; err != nil {
		t.Fatal(err)
	}
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	ch := make(chan string, 8)
	mcpSSERegistry.Lock()
	mcpSSERegistry.items["review"] = &mcpSSESubscription{ownerUserID: "review", uri: "k8s://cluster1", push: ch}
	mcpSSERegistry.Unlock()
	defer unregisterMcpSubscription("review")
	f.s.incrementalSyncOnce("c1", "t1", &cluster.CachedResourceConfig{Resource: "events", SyncType: "watch"})
	var live int64
	if err := f.db.Model(&db.TableClusterSyncData{}).Count(&live).Error; err != nil {
		t.Fatal(err)
	}
	if live != 2 || len(ch) != 0 {
		t.Fatalf("failed archive removed data or sent events: live=%d events=%d", live, len(ch))
	}
}

func TestCacheSafetyPartialDiscovery(t *testing.T) {
	for _, test := range []struct{ name, groups, extras string }{
		{"missingGroups", `{}`, ""},
		{"missingVersion", `{"groups":[{"name":"apps"}]}`, ""},
		{"brokenResource", `{"groups":[]}`, `,null,{"kind":"Service"}`},
		{"unavailableGroup", `{"groups":[{"name":"apps","preferredVersion":{"groupVersion":"apps/v1"}}]}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newIncrementalPerfFixture(t, false)
			defer func() { _ = f.s.StopWorkers(context.Background()) }()
			srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/apis":
					_, _ = fmt.Fprint(w, test.groups)
				case "/apis/apps/v1":
					http.Error(w, "discovery unavailable", http.StatusServiceUnavailable)
				case "/api/v1":
					_, _ = fmt.Fprintf(w, `{"resources":[{"name":"pods","kind":"Pod"}%s]}`, test.extras)
				case "/api/v1/pods":
					_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"111"},"items":[{"metadata":{"uid":"u1","name":"pod-a","namespace":"default","resourceVersion":"7"}}]}`)
				default:
					t.Errorf("unexpected path %v", r.URL.Path)
				}
			})
			var row db.TableCluster
			if err := f.db.First(&row).Error; err != nil {
				t.Fatal(err)
			}
			row.APIServerURL = srv.URL
			pkgcluster.Evict(row.ID)
			defer pkgcluster.Evict(row.ID)
			old := db.TableClusterSyncTask{
				ID: "old", ClusterID: row.ID, K8sAPIGroup: "apps", K8sAPIVersion: "apps/v1",
				K8sResourceName: "deployments", K8sKind: "Deployment", FullSyncStatus: "success", ObjectCount: 3,
			}
			if err := f.db.Create(&old).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.s.fullSyncCluster(&row); err == nil {
				t.Fatal("不完整的资源发现被报告为成功")
			}
			var previous, pod db.TableClusterSyncTask
			if err := f.db.Where("id = ?", old.ID).First(&previous).Error; err != nil || previous.ObjectCount != 3 {
				t.Fatalf("已有任务被清理: %+v err=%v", previous, err)
			}
			if err := f.db.Where("id = ?", "t1").First(&pod).Error; err != nil || pod.K8sResourceVersion == nil || *pod.K8sResourceVersion != "111" {
				t.Fatalf("已发现的资源未完成同步: %+v err=%v", pod, err)
			}
		})
	}
}

func TestCacheSafetyForwardTemporarySync(t *testing.T) {
	rdb := runtimeTestRedis(t)
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{}, &db.TableInstanceRuntime{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"42"},"items":[]}`)
	})
	id := helmShortUID()
	fixInsertCluster(t, d, id, id, srv.URL)
	defer pkgcluster.Evict(id)
	task := db.TableClusterSyncTask{ID: helmShortUID(), ClusterID: id, K8sAPIVersion: "v1", K8sResourceName: "namespaces", K8sKind: "Namespace", FullSyncStatus: "success"}
	if err := d.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	a := &Services{DB: d, Leader: leader.New(d, "a", "a"), redisProbe: rdb}
	b := &Services{DB: d, Leader: leader.New(d, "b", "b"), redisProbe: rdb}
	if held, err := a.Leader.TryAcquire(); err != nil || !held {
		t.Fatalf("leader A: %v, %v", held, err)
	}
	if held, err := b.Leader.TryAcquire(); err != nil || held {
		t.Fatalf("follower B: %v, %v", held, err)
	}
	before := subCount(rdb, a.temporarySyncChannel())
	for _, svc := range []*Services{a, b} {
		svc.goWorker(svc.listenTemporarySync)
		defer func() { _ = svc.StopWorkers(context.Background()) }()
	}
	waitFor(t, "临时同步通道", func() bool { return subCount(rdb, a.temporarySyncChannel()) >= before+2 })
	b.scheduleTemporarySync(id, "", "namespaces")
	waitFor(t, "由调度实例更新进度", func() bool {
		var current db.TableClusterSyncTask
		return d.Where("id = ?", task.ID).First(&current).Error == nil && current.K8sResourceVersion != nil && *current.K8sResourceVersion == "42"
	})
	if calls := len(srv.recorded()); calls != 1 {
		t.Fatalf("一次转发执行了 %d 次", calls)
	}
}
