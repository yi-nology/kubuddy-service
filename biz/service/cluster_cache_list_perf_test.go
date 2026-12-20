package service

// 列表接口性能钉测（2026-12-20）：
//   - 首页且不足一页 ⇒ 跳过 COUNT（语句数 3 → 2），total 必须等于实际行数
//   - 满页或翻页 ⇒ 仍查 COUNT，total 必须准确

import (
	"fmt"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func newListPerfServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:listperf_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableCluster{}, &db.TableClusterSyncData{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}}
	now := time.Now()
	ready := "ready"
	if err := d.Create(&db.TableCluster{ID: "c1", Name: "c1", CacheHealthStatus: &ready, CreateTime: now}).Error; err != nil {
		t.Fatalf("建集群失败: %v", err)
	}
	for i, name := range []string{"p1", "p2", "p3"} {
		uid := fmt.Sprintf("uid-%d", i)
		ns := "default"
		ts := now.Add(time.Duration(i) * time.Second)
		if err := d.Create(&db.TableClusterSyncData{
			ID: "c1/" + uid, ClusterID: "c1", ClusterSyncTaskID: "t", K8sUID: uid,
			K8sAPIGroup: "", K8sAPIVersion: "v1", K8sKind: "Pod",
			K8sResourceName: "pods", K8sNamespace: &ns, K8sName: name,
			K8sCreationTimestamp: &ts,
		}).Error; err != nil {
			t.Fatalf("造缓存行失败: %v", err)
		}
	}
	return s
}

func TestListK8sObjectsSkipsCountOnShortFirstPage(t *testing.T) {
	s := newListPerfServices(t)

	var res *K8sObjectListResult
	var err error
	n := countDBStatements(t, s.DB, func() {
		res, err = s.ListK8sObjectsCore(K8sObjectQuery{
			ApiGroup: "", Resource: "pods", PageNum: 1, PageSize: 10,
		})
	})
	if err != nil {
		t.Fatalf("首页查询失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("短页首页语句数 = %d, want 2（Find + 集群名，跳过 COUNT）", n)
	}
	if res.Total != 3 || len(res.List) != 3 {
		t.Fatalf("首页 total=%d len=%d, want 3/3", res.Total, len(res.List))
	}

	// 满页（pageSize=2 < 3 行）⇒ 必须查 COUNT，语句数 3。
	n = countDBStatements(t, s.DB, func() {
		res, err = s.ListK8sObjectsCore(K8sObjectQuery{
			ApiGroup: "", Resource: "pods", PageNum: 1, PageSize: 2,
		})
	})
	if err != nil {
		t.Fatalf("满页首页查询失败: %v", err)
	}
	if n != 3 {
		t.Fatalf("满页首页语句数 = %d, want 3（Find + COUNT + 集群名）", n)
	}
	if res.Total != 3 || len(res.List) != 2 {
		t.Fatalf("满页首页 total=%d len=%d, want 3/2", res.Total, len(res.List))
	}

	// 翻页 ⇒ 仍查 COUNT。
	res, err = s.ListK8sObjectsCore(K8sObjectQuery{
		ApiGroup: "", Resource: "pods", PageNum: 2, PageSize: 2,
	})
	if err != nil {
		t.Fatalf("翻页查询失败: %v", err)
	}
	if res.Total != 3 || len(res.List) != 1 {
		t.Fatalf("第二页 total=%d len=%d, want 3/1", res.Total, len(res.List))
	}
}
