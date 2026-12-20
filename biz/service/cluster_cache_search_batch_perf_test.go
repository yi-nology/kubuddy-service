package service

// 搜索接口性能钉测（2026-12-20）：
//
//   - 全部资源类型的计数聚合并为 1 条 GROUP BY（旧：每类型 1 条 ⇒ 28 次 LIKE 全表扫）
//   - 批量聚合与逐类型聚合逐项相等
//   - handler 一次搜索只打 1 条聚合 + 命中行查询只取 4 列（不拉 MEDIUMTEXT 内容）

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestSearchTypeTotalsBatchMatchesPerType(t *testing.T) {
	s := newScopeServices(t)
	for _, c := range []string{"c1", "c2"} {
		for _, spec := range []struct {
			group, resource, name string
		}{
			{"", "pods", "alpha"},
			{"", "pods", "beta"},
			{"apps", "deployments", "alpha"},
			{"", "events", "alpha-event"},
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
	types := []searchableType{
		{apiGroup: "", resource: "pods"},
		{apiGroup: "apps", resource: "deployments"},
		{apiGroup: "", resource: "events"},
		{apiGroup: "", resource: "nodes"}, // 无数据
	}
	for _, keywordLike := range []string{"%alpha%", "%nothing%"} {
		var batch map[string]map[string]int64
		n := countDBStatements(t, s.DB, func() {
			batch = s.searchTypeTotalsBatch(clusters, types, keywordLike)
		})
		if n != 1 {
			t.Fatalf("批量聚合语句数 = %d, want 1（keyword=%s）", n, keywordLike)
		}
		for _, tp := range types {
			want := s.searchTypeTotals(clusters, tp, keywordLike)
			got := batch[tp.apiGroup+"/"+tp.resource]
			for _, cl := range clusters {
				if got[cl.ID] != want[cl.ID] {
					t.Fatalf("keyword=%s type=%s/%s cluster=%s: batch=%d perType=%d",
						keywordLike, tp.apiGroup, tp.resource, cl.ID, got[cl.ID], want[cl.ID])
				}
			}
		}
	}
}

func TestSearchHandlerAggregatesOnceAndSelectsLeanHitColumns(t *testing.T) {
	dsn := fmt.Sprintf("file:searchperf_%d?mode=memory&cache=shared", time.Now().UnixNano())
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
	for _, cid := range []string{"c1", "c2"} {
		row := db.TableCluster{ID: cid, Name: cid, CacheHealthStatus: &ready, CreateTime: now}
		if err := d.Create(&row).Error; err != nil {
			t.Fatalf("建集群 %s 失败: %v", cid, err)
		}
	}
	seed := func(cid, uid, group, resource, name string) {
		t.Helper()
		ns := "default"
		if err := d.Create(&db.TableClusterSyncData{
			ID: cid + "/" + uid, ClusterID: cid, ClusterSyncTaskID: "t", K8sUID: uid,
			K8sAPIGroup: group, K8sAPIVersion: "v1", K8sKind: resource,
			K8sResourceName: resource, K8sNamespace: &ns, K8sName: name,
		}).Error; err != nil {
			t.Fatalf("造缓存行 %s 失败: %v", uid, err)
		}
	}
	seed("c1", "u1", "", "pods", "alpha-pod")
	seed("c1", "u2", "", "pods", "beta-pod")
	seed("c1", "u3", "apps", "deployments", "alpha-deploy")
	seed("c2", "u4", "", "pods", "alpha-pod-2")

	var sqls []string
	record := func(tx *gorm.DB) { sqls = append(sqls, tx.Statement.SQL.String()) }
	cb := d.Callback()
	cbName := "test:search:sql"
	// Find 走 Query 回调，Scan 走 Row 回调 ⇒ 两个都注册才能捕获全部查询。
	if err := cb.Query().After("gorm:query").Register(cbName, record); err != nil {
		t.Fatalf("注册 Query 回调失败: %v", err)
	}
	if err := cb.Row().After("gorm:row").Register(cbName, record); err != nil {
		t.Fatalf("注册 Row 回调失败: %v", err)
	}
	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/search")
	s.search(context.Background(), c, &cluster.ClusterCacheControllerSearchReq{Keyword: "alpha"})
	_ = cb.Query().Remove(cbName)
	_ = cb.Row().Remove(cbName)

	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	var aggCount, hitCount int
	for _, q := range sqls {
		if strings.Contains(q, "k8s_object_content") {
			t.Fatalf("搜索期间不应读取 k8s_object_content: %s", q)
		}
		if strings.Contains(q, "GROUP BY cluster_id, k8s_api_group, k8s_resource_name") {
			aggCount++
		}
		if strings.Contains(q, "ORDER BY k8s_namespace ASC, k8s_name ASC") {
			hitCount++
		}
	}
	if aggCount != 1 {
		t.Fatalf("聚合查询数 = %d, want 1（全部类型合一）; sqls=%v", aggCount, sqls)
	}
	if hitCount != 3 {
		t.Fatalf("命中行查询数 = %d, want 3（c1/pods、c1/deployments、c2/pods）; sqls=%v", hitCount, sqls)
	}

	var env struct {
		Data struct {
			Groups []struct {
				APIGroup string            `json:"apiGroup"`
				Resource string            `json:"resource"`
				Total    int64             `json:"total"`
				Hits     []json.RawMessage `json:"hits"`
			} `json:"groups"`
			SearchedTypes int  `json:"searchedTypes"`
			Truncated     bool `json:"truncated"`
		} `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, c.Response.Body())
	}
	totals := map[string]int64{}
	hits := map[string]int{}
	for _, g := range env.Data.Groups {
		key := g.APIGroup + "/" + g.Resource
		totals[key] = g.Total
		hits[key] = len(g.Hits)
	}
	if totals["/pods"] != 2 || totals["apps/deployments"] != 1 {
		t.Fatalf("分组 total = %v, want pods=2 deployments=1", totals)
	}
	if hits["/pods"] != 2 || hits["apps/deployments"] != 1 {
		t.Fatalf("分组 hits 数 = %v, want pods=2 deployments=1", hits)
	}
}
