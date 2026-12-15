package service

// 两个集群共享同一物理集群（同一对象的 k8s_uid 相同）时，缓存写入不得互相搬运。
//
// 43 环境真实场景：k3s43（a1nexfdjki68）与 k3s43-restricted（a3572cfsc2kg）指向同一
// apiserver，集群里同一 Pod 的 metadata.uid 两边完全一样。原实现 saveSyncDataItemObj
// 仅按 k8s_uid 查旧行 ⇒ 后同步的集群把前一集群的行 cluster_id 改写成自己，另一边再改
// 回来 ⇒ 列表随机 0 行、首页「异常工作负载」偶发缺失。
// 回归判据：两侧各留一行（主键 clusterId/uid 各自正确），且 onlyAbnormal 查询各见 1 行。

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestSaveSyncDataSharedUIDIsolatedPerCluster(t *testing.T) {
	dsn := fmt.Sprintf("file:shared_uid_%d?mode=memory&cache=shared", scopeDBSeq.Add(1))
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
	for _, cid := range []string{"c-main", "c-restricted"} {
		row := db.TableCluster{ID: cid, Name: cid, CacheHealthStatus: &ready, CreateTime: now}
		if err := d.Create(&row).Error; err != nil {
			t.Fatalf("建集群 %s 失败: %v", cid, err)
		}
	}

	savePod := func(clusterID, uid, name string, phase string) {
		t.Helper()
		obj := map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata":   map[string]any{"uid": uid, "name": name, "namespace": "ns-a"},
			"status":     map[string]any{"phase": phase},
		}
		raw, _ := json.Marshal(obj)
		row := &db.TableCluster{ID: clusterID, Name: clusterID}
		if _, err := s.saveSyncDataItemObj(raw, obj, row, "task-pods", "pods", "v1", "Pod"); err != nil {
			t.Fatalf("写入 %s 缓存失败: %v", clusterID, err)
		}
	}

	// 两个集群看到的是同一个对象（同一 uid）；先 main 后 restricted，再回头重写 main。
	savePod("c-main", "shared-uid-1", "broken-pod", "Failed")
	savePod("c-restricted", "shared-uid-1", "broken-pod", "Failed")
	savePod("c-main", "shared-uid-1", "broken-pod", "Failed")

	var rows []db.TableClusterSyncData
	if err := d.Where("k8s_uid = ?", "shared-uid-1").Order("cluster_id").Find(&rows).Error; err != nil {
		t.Fatalf("读取缓存行失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("共享 uid 的缓存行数 = %d, want 2（两集群各一行）: %+v", len(rows), rows)
	}
	for _, r := range rows {
		wantID := r.ClusterID + "/shared-uid-1"
		if r.ID != wantID {
			t.Fatalf("行主键 = %q, want %q（不得被另一集群改写）", r.ID, wantID)
		}
		if r.HealthValue == nil || *r.HealthValue != 1 {
			t.Fatalf("行 %s health_value = %v, want 1", r.ID, r.HealthValue)
		}
	}

	// onlyAbnormal 查询：两个集群各自都应查到这一个 Failed Pod。
	for _, cid := range []string{"c-main", "c-restricted"} {
		res, err := s.ListK8sObjectsCore(K8sObjectQuery{
			ApiGroup: "", Resource: "pods", ClusterID: cid, OnlyAbnormal: true,
			PageNum: 1, PageSize: 10,
		})
		if err != nil {
			t.Fatalf("onlyAbnormal 查询 %s 失败: %v", cid, err)
		}
		if res.Total != 1 || len(res.List) != 1 {
			t.Fatalf("onlyAbnormal(%s) total=%d len=%d, want 1/1", cid, res.Total, len(res.List))
		}
	}
}
