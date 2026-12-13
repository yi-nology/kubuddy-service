package service

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestApiIOFailureMessageUnified（ISSUE-014）钉住消息两形态：
// CircuitOpenError ⇒ fast-fail；其它 ⇒ ": null"；url.Error 包装穿透。
func TestApiIOFailureMessageUnified(t *testing.T) {
	const rawURL = "https://10.10.10.21:6443/api/v1"
	fast := apiIOFailureMessage("c1", rawURL, &cluster.CircuitOpenError{ClusterID: "c1"})
	if fast != `I/O error on GET request for "`+rawURL+`": cluster c1 health circuit is open, fast-fail` {
		t.Fatalf("fast-fail 文案不符: %s", fast)
	}
	nullMsg := apiIOFailureMessage("c1", rawURL, errors.New("connection refused"))
	if nullMsg != `I/O error on GET request for "`+rawURL+`": null` {
		t.Fatalf("null 文案不符: %s", nullMsg)
	}
	wrapped := &url.Error{Op: "Get", URL: rawURL, Err: &cluster.CircuitOpenError{ClusterID: "c1"}}
	if !cluster.IsCircuitOpenError(wrapped) {
		t.Fatal("url.Error 包装应穿透")
	}
}

// ---- kind↔resource 映射缓存（kindMap）----

// resetKindMap 清空 kindMap 缓存（测试专用；计数一并归零）。
func resetKindMap(t *testing.T) {
	t.Helper()
	kindMapCache.Range(func(k, _ any) bool {
		kindMapCache.Delete(k)
		return true
	})
	kindMapNotFoundAt.Range(func(k, _ any) bool {
		kindMapNotFoundAt.Delete(k)
		return true
	})
	kindMapSize.Store(0)
}

// TestKindMapPurgeKeepsPositiveHit 钉住清扫口径：只清 NOT_FOUND 哨兵，正命中保留。
//
// 背景（本次修的 bug）：哨兵时间戳与映射值分存在两张 map 里 ⇒ 同一个 key 先落哨兵
// 后又被正命中覆盖时，旧时间戳仍留在 kindMapNotFoundAt ⇒ 清扫按该表删 key ⇒
// 把**正命中**一起删掉（与原版「只清 NOT_FOUND 哨兵、正命中保留」相悖）。
func TestKindMapPurgeKeepsPositiveHit(t *testing.T) {
	resetKindMap(t)
	defer resetKindMap(t)

	key := "r|c1|apps|deployments"
	// 先落哨兵（400 缓存）⇒ 时间戳入库。
	kindMapStore(key, &kindInfo{Resource: "NOT_FOUND"})
	kindMapNotFoundAt.Store(key, time.Now())
	// 再落正命中（同一 key 被成功命中覆盖）。
	kindMapStore(key, &kindInfo{APIGroup: "apps", Resource: "deployments", Kind: "Deployment"})

	// 触发清扫（把阈值临时压到 1 ⇒ 必然进入清扫分支）。
	prev := maxKindMapEntries
	maxKindMapEntries = 1
	defer func() { maxKindMapEntries = prev }()
	kindMapStore("r|c2|apps|statefulsets", &kindInfo{APIGroup: "apps", Resource: "statefulsets"})

	info, ok := loadKindInfo(key)
	if !ok {
		t.Fatal("正命中被清扫误删（应保留）")
	}
	if info.Resource == "NOT_FOUND" {
		t.Fatal("正命中被哨兵覆盖")
	}
	if _, stale := kindMapNotFoundAt.Load(key); stale {
		t.Fatal("正命中后仍残留哨兵时间戳（清扫会据此误删正命中）")
	}
}

// TestKindMapPurgeRemovesSentinel 钉住清扫**确实**会清掉哨兵。
func TestKindMapPurgeRemovesSentinel(t *testing.T) {
	resetKindMap(t)
	defer resetKindMap(t)

	key := "r|c1|apps|deployments"
	kindMapStore(key, &kindInfo{Resource: "NOT_FOUND"})
	kindMapNotFoundAt.Store(key, time.Now())

	prev := maxKindMapEntries
	maxKindMapEntries = 1
	defer func() { maxKindMapEntries = prev }()
	kindMapStore("r|c2|apps|statefulsets", &kindInfo{APIGroup: "apps", Resource: "statefulsets"})

	if _, ok := loadKindInfo(key); ok {
		t.Fatal("哨兵未被清扫（应清）")
	}
	if _, stale := kindMapNotFoundAt.Load(key); stale {
		t.Fatal("哨兵时间戳未被清扫")
	}
}

// TestSearchTypeTotalsMatchesPerClusterCount 钉住聚合口径与逐集群 Count 等价。
//
// 这是本次 search 性能改动的**等价性**判据：把「每个 (类型 × 集群) 打一次 Count」
// 换成「每类型一条 GROUP BY 聚合」后，两者的每集群计数必须逐个相等，
// 否则 total 会变、响应体的 total/truncated 就会漂。
func TestSearchTypeTotalsMatchesPerClusterCount(t *testing.T) {
	s := newScopeServices(t)
	defer func() { _ = s.DB }()

	// 造两个集群 × 三种资源类型的缓存行。
	for _, c := range []string{"c1", "c2"} {
		for _, spec := range []struct {
			group, resource, name string
		}{
			{"", "pods", "alpha"},
			{"", "pods", "beta"},
			{"apps", "deployments", "alpha"},
		} {
			uid := c + "/" + spec.group + "/" + spec.resource + "/" + spec.name
			ns := "default"
			if err := s.DB.Create(&db.TableClusterSyncData{
				ID: uid, ClusterID: c, ClusterSyncTaskID: "t", K8sUID: uid,
				K8sAPIGroup: spec.group, K8sAPIVersion: "v1", K8sKind: spec.resource,
				K8sResourceName: spec.resource, K8sNamespace: &ns, K8sName: spec.name,
			}).Error; err != nil {
				t.Fatalf("造缓存行失败: %v", err)
			}
		}
	}

	clusters := []db.TableCluster{{ID: "c1"}, {ID: "c2"}}
	for _, tc := range []struct {
		typeInfo searchableType
		alphabet string
	}{
		{searchableType{apiGroup: "", resource: "pods"}, "%alpha%"},
		{searchableType{apiGroup: "apps", resource: "deployments"}, "%alpha%"},
		{searchableType{apiGroup: "", resource: "pods"}, "%nothing%"},
	} {
		totals := s.searchTypeTotals(clusters, tc.typeInfo, tc.alphabet)

		// 逐集群复算（与原实现同一条 WHERE）。
		for _, cl := range clusters {
			var want int64
			if err := s.DB.Model(&db.TableClusterSyncData{}).
				Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
					cl.ID, tc.typeInfo.apiGroup, tc.typeInfo.resource).
				Where("k8s_name LIKE ?", tc.alphabet).
				Count(&want).Error; err != nil {
				t.Fatalf("逐集群 Count 失败: %v", err)
			}
			if got := totals[cl.ID]; got != want {
				t.Fatalf("聚合计数 %s = %d, want %d（聚合与逐集群 Count 不等价）", cl.ID, got, want)
			}
		}
	}
}

// TestKindMapSizeTracksEntries 钉住计数器与实际条目数一致（同 key 重写不重复计数）。
func TestKindMapSizeTracksEntries(t *testing.T) {
	resetKindMap(t)
	defer resetKindMap(t)

	kindMapStore("k|v1|Pod", &kindInfo{APIGroup: "", APIVersion: "v1", Kind: "Pod"})
	kindMapStore("k|v1|Pod", &kindInfo{APIGroup: "", APIVersion: "v1", Kind: "Pod"})
	if got := kindMapSize.Load(); got != 1 {
		t.Fatalf("kindMapSize = %d, want 1（同 key 重写不重复计数）", got)
	}
	kindMapStore("k|v1|Service", &kindInfo{APIGroup: "", APIVersion: "v1", Kind: "Service"})
	if got := kindMapSize.Load(); got != 2 {
		t.Fatalf("kindMapSize = %d, want 2（新 key +1）", got)
	}
}
