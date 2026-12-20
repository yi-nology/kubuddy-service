package service

// 命名空间树 discovery 并发钉测（2026-12-20 第三轮）：
//   - 冷缓存时多集群资源存在性探测并发发出（上限 clusterNamespaceTreeProbeConcurrency）
//   - 输出集群顺序仍按 name ASC（与原串行实现一致）

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

func TestClusterNamespaceTreeProbesConcurrentlyPreservesOrder(t *testing.T) {
	var inFlight, maxInFlight int32
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/" {
			cur := atomic.AddInt32(&inFlight, 1)
			for {
				prev := atomic.LoadInt32(&maxInFlight)
				if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			atomic.AddInt32(&inFlight, -1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"resources\":[{\"name\":\"pods\",\"kind\":\"Pod\",\"namespaced\":true}]}"))
			return
		}
		http.NotFound(w, r)
	})
	defer srv.Close()

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncData{})
	names := []string{"nt-a", "nt-b", "nt-c", "nt-d"}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		id := "nsperf-" + name
		ids = append(ids, id)
		fixInsertCluster(t, d, id, name, srv.URL)
		if err := d.Model(&db.TableCluster{}).Where("id = ?", id).
			Updates(map[string]any{"import_status": "success", "cache_health_status": "ready"}).Error; err != nil {
			t.Fatalf("更新集群状态失败: %v", err)
		}
		ns := "ns-" + name
		uid := "uid-" + name
		row := db.TableClusterSyncData{
			ID: id + "/" + uid, ClusterID: id, ClusterSyncTaskID: "t", K8sUID: uid,
			K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Namespace",
			K8sResourceName: "namespaces", K8sNamespace: &ns, K8sName: ns,
			ClusterIDAndK8sNamespace: id + "/" + ns,
		}
		if err := d.Create(&row).Error; err != nil {
			t.Fatalf("造命名空间缓存行失败: %v", err)
		}
	}
	s := &Services{DB: d, Cfg: &config.Config{}}
	items := s.clusterNamespaceTree("", "pods", true)

	maxSeen := atomic.LoadInt32(&maxInFlight)
	if maxSeen < 2 {
		t.Fatalf("命名空间树资源探测未并发（maxInFlight=%d）", maxSeen)
	}
	if maxSeen > clusterNamespaceTreeProbeConcurrency {
		t.Fatalf("并发超过上限 %d: maxInFlight=%d", clusterNamespaceTreeProbeConcurrency, maxSeen)
	}
	if len(items) != len(names) {
		t.Fatalf("树节点数 = %d, want %d", len(items), len(names))
	}
	for i, wantID := range ids {
		got, _ := items[i].Get("id")
		if fmt.Sprint(got) != wantID {
			t.Fatalf("第 %d 个集群顺序不符: got=%v want=%s", i, got, wantID)
		}
		children, _ := items[i].Get("children")
		if list, ok := children.([]*orderedmap.Map); !ok || len(list) != 1 {
			t.Fatalf("集群 %s 的命名空间子节点异常: %#v", wantID, children)
		}
	}
}
