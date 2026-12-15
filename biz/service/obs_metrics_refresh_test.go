package service

// ISSUE-153：/metrics 的 kubuddy_cluster_sync_last_success_timestamp_seconds 恒为 0。
//
// 回归用例钉住：刷新运行态指标时，取「成功」全量同步任务里 full_sync_end_time 的最大值
// 写入 gauge；失败任务即便结束得更晚也不能覆盖它。

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/obs"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

func TestRefreshRuntimeMetricsClusterSyncLastSuccess(t *testing.T) {
	obs.Init()
	dsn := fmt.Sprintf("file:obsmetrics_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableCluster{}, &db.TableClusterSyncTask{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}, Conf: sysconf.New(d)}

	ok1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ok2 := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	failed := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	rows := []db.TableClusterSyncTask{
		{ID: "t-ok1", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "success", FullSyncEndTime: &ok1},
		{ID: "t-ok2", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Service", K8sResourceName: "services", FullSyncStatus: "success", FullSyncEndTime: &ok2},
		{ID: "t-fail", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Node", K8sResourceName: "nodes", FullSyncStatus: "failed", FullSyncEndTime: &failed},
	}
	if err := d.Create(&rows).Error; err != nil {
		t.Fatalf("造任务行失败: %v", err)
	}

	s.refreshRuntimeMetrics()

	rec := httptest.NewRecorder()
	obs.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	// Prometheus 文本格式对大数用科学计数法（1.7973324e+09），按数值比较而不是字符串拼。
	got := -1.0
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "kubuddy_cluster_sync_last_success_timestamp_seconds ") {
			v, perr := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, "kubuddy_cluster_sync_last_success_timestamp_seconds ")), 64)
			if perr != nil {
				t.Fatalf("解析指标值失败: %v（行:%q）", perr, line)
			}
			got = v
		}
	}
	if got != float64(ok2.Unix()) {
		t.Fatalf("最近成功时间应为最新成功任务的 %d（失败任务 %d 不得覆盖），实际 %v", ok2.Unix(), failed.Unix(), got)
	}
}
