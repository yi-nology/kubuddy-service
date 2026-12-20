package service

// 集群缓存行数快照缓存钉测（2026-12-21 第四轮）：
//   - 同一 Services 实例 60s 内第二次读取命中缓存，不再打 GROUP BY
//   - 新实例重新统计，结果与新数据一致

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestClusterCachedRowsByTaskCachesWithinTTL(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableClusterSyncData{})
	insert := func(id, uid string) {
		t.Helper()
		row := db.TableClusterSyncData{
			ID: id, ClusterID: "c1", ClusterSyncTaskID: "t1", K8sUID: uid,
			K8sAPIGroup: "apps", K8sAPIVersion: "apps/v1", K8sKind: "Deployment",
			K8sResourceName: "deployments", ClusterIDAndK8sNamespace: "c1", K8sName: uid,
		}
		if err := d.Create(&row).Error; err != nil {
			t.Fatalf("造缓存行失败: %v", err)
		}
	}
	insert("d1", "u1")
	insert("d2", "u2")

	s := &Services{DB: d, Cfg: &config.Config{}}
	var first map[string]int64
	n1 := countDBStatements(t, d, func() {
		first = s.clusterCachedRowsByTask("c1")
	})
	if n1 != 1 {
		t.Fatalf("首次统计语句数 = %d, want 1", n1)
	}
	if first["t1"] != 2 {
		t.Fatalf("首次统计 t1 = %d, want 2", first["t1"])
	}
	var second map[string]int64
	n2 := countDBStatements(t, d, func() {
		second = s.clusterCachedRowsByTask("c1")
	})
	if n2 != 0 {
		t.Fatalf("TTL 内二次读取语句数 = %d, want 0（应命中缓存）", n2)
	}
	if second["t1"] != 2 {
		t.Fatalf("缓存值 t1 = %d, want 2", second["t1"])
	}

	// 新增行后新实例重新统计，验证值与最新库一致（缓存按实例隔离）。
	insert("d3", "u3")
	fresh := &Services{DB: d, Cfg: &config.Config{}}
	if got := fresh.clusterCachedRowsByTask("c1"); got["t1"] != 3 {
		t.Fatalf("新实例统计 t1 = %d, want 3", got["t1"])
	}
}
