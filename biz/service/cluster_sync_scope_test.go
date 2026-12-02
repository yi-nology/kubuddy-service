package service

// cluster_id_and_k8s_namespace（作用域索引列）的写入口径单测。
//
// 上游真相源（两处写法相同）：
//
//	SyncTaskFullSyncResource.buildDataEntity:1050-1052
//	SyncTaskIncrementalSyncResource:1012-1014
//		dataEntity.setClusterIdAndK8sNamespace(task.getClusterId() + "/" + meta.getNamespace());
//		if (meta.getNamespace() == null) {
//			dataEntity.setClusterIdAndK8sNamespace(task.getClusterId());
//		}
//
// ⇒ 命名空间为空 ⇒ 写**裸 clusterId**；非空 ⇒ 写 "clusterId/namespace"。
//
// 查询侧（上游 ClusterCacheService.java:443 / ClusterCacheSearchService.java:339）
// 对**集群级**资源用 in("d.cluster_id_and_k8s_namespace", queryScopes)，
// 而集群级 scope 的值就是**裸 clusterId** ⇒ 两侧口径必须一致。
//
// 复刻端原先无条件写 "clusterId/" ⇒ 与上游查询值永远匹配不上，
// 集群级资源（nodes/namespaces/pv…）的缓存查询/导出取不到数据。

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// scopeDBSeq 给每个用例一份独立的内存库（sqlite shared-cache ⇒ 名字必须唯一）。
var scopeDBSeq atomic.Int64

// newScopeServices 起内存库并建缓存数据表。
func newScopeServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:syncscope_%d?mode=memory&cache=shared", scopeDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableClusterSyncData{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Cfg: &config.Config{}}
}

// writeScopeRow 走**生产写路径**（saveSyncDataItemObj）落一行缓存数据并回读。
//
// namespace 为空 ⇒ 对象 metadata 里**不带** namespace 键（K8s 集群级资源的形态）。
func writeScopeRow(t *testing.T, s *Services, clusterID, uid, namespace, resource, kind string) db.TableClusterSyncData {
	t.Helper()
	meta := map[string]any{"uid": uid, "name": uid}
	if namespace != "" {
		meta["namespace"] = namespace
	}
	obj := map[string]any{
		"apiVersion": "v1",
		"kind":       kind,
		"metadata":   meta,
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("序列化对象失败: %v", err)
	}
	row := &db.TableCluster{ID: clusterID, Name: clusterID}
	if _, err := s.saveSyncDataItemObj(raw, obj, row, "task-"+resource, resource, "v1", kind); err != nil {
		t.Fatalf("写入缓存数据失败: %v", err)
	}
	var got db.TableClusterSyncData
	if err := s.DB.Where("k8s_uid = ?", uid).First(&got).Error; err != nil {
		t.Fatalf("回读缓存行失败: %v", err)
	}
	return got
}

// TestSaveSyncDataItemObjScopeColumn 钉住写入侧的作用域索引列口径。
func TestSaveSyncDataItemObjScopeColumn(t *testing.T) {
	s := newScopeServices(t)

	// 集群级资源（nodes）：metadata 无 namespace ⇒ 写裸 clusterId。
	node := writeScopeRow(t, s, "c-scope", "uid-node", "", "nodes", "Node")
	if node.ClusterIDAndK8sNamespace != "c-scope" {
		t.Fatalf("集群级资源的作用域列 = %q, want %q（上游：namespace 为 null ⇒ 写裸 clusterId）",
			node.ClusterIDAndK8sNamespace, "c-scope")
	}
	if node.K8sNamespace != nil {
		t.Fatalf("集群级资源的 k8s_namespace = %q, want NULL", *node.K8sNamespace)
	}

	// 命名空间级资源（configmaps）：写 clusterId/namespace。
	cm := writeScopeRow(t, s, "c-scope", "uid-cm", "default", "configmaps", "ConfigMap")
	if cm.ClusterIDAndK8sNamespace != "c-scope/default" {
		t.Fatalf("命名空间级资源的作用域列 = %q, want %q", cm.ClusterIDAndK8sNamespace, "c-scope/default")
	}
	if cm.K8sNamespace == nil || *cm.K8sNamespace != "default" {
		t.Fatalf("命名空间级资源的 k8s_namespace = %v, want default", cm.K8sNamespace)
	}
}

// TestScopeColumnMatchesUpstreamQueryValue 钉住**写入口径与上游查询口径一致**。
//
// 上游集群级查询：in("d.cluster_id_and_k8s_namespace", queryScopes)，
// 集群级 scope 值 = 裸 clusterId ⇒ 写入值必须能被它命中。
func TestScopeColumnMatchesUpstreamQueryValue(t *testing.T) {
	s := newScopeServices(t)
	writeScopeRow(t, s, "c-scope", "uid-node", "", "nodes", "Node")
	writeScopeRow(t, s, "c-scope", "uid-cm", "default", "configmaps", "ConfigMap")

	// 上游集群级 scope 的查询值：裸 clusterId。
	var clusterLevel []db.TableClusterSyncData
	if err := s.DB.Where("cluster_id_and_k8s_namespace IN ?", []string{"c-scope"}).
		Find(&clusterLevel).Error; err != nil {
		t.Fatalf("按集群级 scope 查询失败: %v", err)
	}
	if len(clusterLevel) != 1 || clusterLevel[0].K8sUID != "uid-node" {
		t.Fatalf("集群级 scope 查询命中 %d 行（%+v）, want 仅 uid-node 一行", len(clusterLevel), clusterLevel)
	}

	// 上游命名空间级 scope 的查询值：clusterId/namespace。
	var namespaced []db.TableClusterSyncData
	if err := s.DB.Where("cluster_id_and_k8s_namespace IN ?", []string{"c-scope/default"}).
		Find(&namespaced).Error; err != nil {
		t.Fatalf("按命名空间级 scope 查询失败: %v", err)
	}
	if len(namespaced) != 1 || namespaced[0].K8sUID != "uid-cm" {
		t.Fatalf("命名空间级 scope 查询命中 %d 行（%+v）, want 仅 uid-cm 一行", len(namespaced), namespaced)
	}
}

// TestMcpScopeColumn 钉住「空」的判定口径（空串 ⇔ 上游的 null ⇒ 集群级）。
func TestMcpScopeColumn(t *testing.T) {
	cases := []struct {
		name      string
		namespace string
		want      string
	}{
		{"集群级（namespace 缺失 ⇒ 空串）", "", "c-1"},
		{"命名空间级", "default", "c-1/default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcpScopeColumn("c-1", tc.namespace); got != tc.want {
				t.Fatalf("mcpScopeColumn(%q, %q) = %q, want %q", "c-1", tc.namespace, got, tc.want)
			}
		})
	}
}
