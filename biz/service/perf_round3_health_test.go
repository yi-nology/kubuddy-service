package service

// 健康检查并发钉测（2026-12-20 第三轮）：
//   - 一轮内多个非 ready 集群的探测并行发出（上限 healthCheckConcurrency）
//   - 每个集群探测结果语义不变：/api + /healthz == ok ⇒ status=ready / reason=ok

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestRunHealthCheckOnceProbesClustersConcurrently(t *testing.T) {
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	arrived := make(chan struct{})
	var once sync.Once
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" {
			mu.Lock()
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			if inFlight >= 2 {
				once.Do(func() { close(arrived) })
			}
			mu.Unlock()
			select {
			case <-arrived:
			case <-time.After(600 * time.Millisecond):
			}
			mu.Lock()
			inFlight--
			mu.Unlock()
			_, _ = w.Write([]byte("{}"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	defer srv.Close()

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	const clusterCount = 4
	for i := range clusterCount {
		id := "c" + string(rune('1'+i))
		fixInsertCluster(t, d, id, "cluster-"+id, srv.URL)
	}
	if err := d.Model(&db.TableCluster{}).Where("1 = 1").
		Updates(map[string]any{"cache_health_status": "error"}).Error; err != nil {
		t.Fatalf("设置 error 状态失败: %v", err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}}
	s.runHealthCheckOnce(context.Background())

	mu.Lock()
	maxSeen := maxInFlight
	mu.Unlock()
	if maxSeen < 2 {
		t.Fatalf("健康检查未并发（maxInFlight=%d）", maxSeen)
	}
	if maxSeen > healthCheckConcurrency {
		t.Fatalf("并发超过上限 %d: maxInFlight=%d", healthCheckConcurrency, maxSeen)
	}

	var rows []db.TableCluster
	if err := d.Find(&rows).Error; err != nil {
		t.Fatalf("查询集群失败: %v", err)
	}
	if len(rows) != clusterCount {
		t.Fatalf("集群数 = %d, want %d", len(rows), clusterCount)
	}
	for i := range rows {
		if rows[i].CacheHealthStatus == nil || *rows[i].CacheHealthStatus != "ready" {
			t.Fatalf("集群 %s 应为 ready，实际 %v", rows[i].ID, rows[i].CacheHealthStatus)
		}
		if rows[i].CacheHealthStatusReason == nil || *rows[i].CacheHealthStatusReason != "ok" {
			t.Fatalf("集群 %s reason 应为 ok，实际 %v", rows[i].ID, rows[i].CacheHealthStatusReason)
		}
	}
}
