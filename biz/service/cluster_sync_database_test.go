package service

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// 复用 test 目录双库回归的连接变量和已迁移的隔离数据库。所有数据在单个回滚事务中。
func TestCacheSyncDatabase(t *testing.T) {
	for _, driver := range []string{"mysql", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			prefix := "KB_TEST_MYSQL_"
			mode := config.SQLModeMySQL
			if driver == "postgres" {
				prefix = "KB_TEST_PG_"
				mode = config.SQLModePostgre
			}
			host, port, user, database := os.Getenv("KB_TEST_HOST"), os.Getenv(prefix+"PORT"), os.Getenv(prefix+"USER"), os.Getenv(prefix+"DB")
			if host == "" || port == "" || user == "" || database == "" {
				t.Skip("未指定隔离测试数据库")
			}
			cfg := &config.Config{
				SQLMode: mode, DBDriver: driver, DBUser: user, DBPassword: os.Getenv(prefix + "PASS"),
				DBURL: fmt.Sprintf("jdbc:%s://%s:%s/%s", driver, host, port, database),
			}
			if driver == "postgres" {
				cfg.DBURL = fmt.Sprintf("jdbc:postgresql://%s:%s/%s?sslmode=disable", host, port, database)
			}
			d, err := db.New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			pool, err := d.DB()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = pool.Close() }()
			tx := d.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			verifyCacheSyncDatabase(t, &Services{DB: tx, Cfg: cfg})
		})
	}
}

func verifyCacheSyncDatabase(t *testing.T, s *Services) {
	t.Helper()
	var phase atomic.Int32
	const pod = `{"metadata":{"uid":"u1","name":"pod-a","namespace":"default","resourceVersion":"7"}}`
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis":
			_, _ = fmt.Fprint(w, `{"groups":[]}`)
		case "/api/v1":
			_, _ = fmt.Fprint(w, `{"resources":[{"name":"pods","kind":"Pod"}]}`)
		case "/api/v1/pods":
			switch phase.Load() {
			case 0:
				_, _ = fmt.Fprintf(w, `{"metadata":{"resourceVersion":"10"},"items":[%s,{"metadata":{"uid":"u2","name":"pod-b","namespace":"default","resourceVersion":"8"}}]}`, pod)
			case 1:
				if r.URL.Query().Get("continue") != "" {
					http.Error(w, "expired", http.StatusGone)
					return
				}
				_, _ = fmt.Fprintf(w, `{"metadata":{"resourceVersion":"11","continue":"page2"},"items":[%s]}`, pod)
			case 2:
				_, _ = fmt.Fprintf(w, `{"metadata":{"resourceVersion":"12"},"items":[%s]}`, pod)
			case 3:
				_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"13"},"items":[]}`)
			}
		default:
			t.Errorf("unexpected GET %s", r.URL.Path)
		}
	})
	id := helmShortUID()
	fixInsertCluster(t, s.DB, id, id, srv.URL)
	defer pkgcluster.Evict(id)
	defer func() { _ = s.StopWorkers(context.Background()) }()
	var row db.TableCluster
	if err := s.DB.Where("id = ?", id).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&row).Update("cache_health_status", "ready").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.fullSyncCluster(&row); err != nil {
		t.Fatal(err)
	}
	readTask := func() db.TableClusterSyncTask {
		t.Helper()
		var task db.TableClusterSyncTask
		if err := s.DB.Where("cluster_id = ? AND k8s_resource_name = ?", id, "pods").First(&task).Error; err != nil {
			t.Fatal(err)
		}
		return task
	}
	assertResult := func(live, dead int64, rv string) {
		t.Helper()
		for state, want := range map[string]int64{"alive": live, "dead": dead} {
			res, err := s.ListK8sObjectsCore(K8sObjectQuery{ClusterID: id, Resource: "pods", AliveType: state})
			if err != nil {
				t.Fatal(err)
			}
			if res.Total != want || int64(len(res.List)) != want {
				t.Fatalf("phase=%d %s want=%d got=%+v", phase.Load(), state, want, res)
			}
		}
		task := readTask()
		if task.K8sResourceVersion == nil || *task.K8sResourceVersion != rv || task.ObjectCount != live {
			t.Fatalf("phase=%d task=%+v", phase.Load(), task)
		}
		t.Logf("phase=%d live=%d dead=%d rv=%s", phase.Load(), live, dead, rv)
	}
	assertResult(2, 0, "10")
	task := readTask()
	cr := &cluster.CachedResourceConfig{Resource: "pods", SyncType: "watch"}
	phase.Store(1)
	s.incrementalSyncOnce(id, task.ID, cr)
	assertResult(2, 0, "10")
	if err := s.fullSyncCluster(&row); err == nil {
		t.Fatal("分页游标过期却报告全量同步成功")
	}
	var status string
	if err := s.DB.Model(&row).Select("import_status").Scan(&status).Error; err != nil || status != "success" {
		t.Fatalf("游标过期改变了集群的可用状态: %q err=%v", status, err)
	}
	assertResult(2, 0, "10")
	phase.Store(2)
	s.incrementalSyncOnce(id, task.ID, cr)
	assertResult(1, 1, "12")
	phase.Store(3)
	if err := s.fullSyncCluster(&row); err != nil {
		t.Fatal(err)
	}
	assertResult(0, 2, "13")
}
