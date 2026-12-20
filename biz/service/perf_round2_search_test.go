package service

// 搜索接口性能钉测（2026-12-20 第二轮）：
//   - 某类型命中已达 perTypeLimit 后，后续集群不再发起命中取行查询
//   - 全局命中额度用尽后，后续有命中的类型不再取行，但 truncated / groups 不变

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func newSearchRound2Services(t *testing.T) (*Services, *gorm.DB) {
	t.Helper()
	dsn := fmt.Sprintf("file:searchround2_%d?mode=memory&cache=shared", time.Now().UnixNano())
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
	return s, d
}

func seedSearchRound2Row(t *testing.T, d *gorm.DB, cid, uid, group, resource, name string) {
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

func captureSearchHitQueries(t *testing.T, d *gorm.DB, fn func()) []string {
	t.Helper()
	var sqls []string
	record := func(tx *gorm.DB) { sqls = append(sqls, tx.Statement.SQL.String()) }
	cb := d.Callback()
	name := "test:searchround2:sql"
	if err := cb.Query().After("gorm:query").Register(name, record); err != nil {
		t.Fatalf("注册 Query 回调失败: %v", err)
	}
	if err := cb.Row().After("gorm:row").Register(name, record); err != nil {
		t.Fatalf("注册 Row 回调失败: %v", err)
	}
	defer func() {
		_ = cb.Query().Remove(name)
		_ = cb.Row().Remove(name)
	}()
	fn()
	return sqls
}

func countSearchHitQueries(sqls []string) int {
	n := 0
	for _, q := range sqls {
		if strings.Contains(q, "ORDER BY k8s_namespace ASC, k8s_name ASC") {
			n++
		}
	}
	return n
}

func TestSearchSkipsHitQueriesAfterPerTypeLimitReached(t *testing.T) {
	s, d := newSearchRound2Services(t)
	for i := 1; i <= 5; i++ {
		seedSearchRound2Row(t, d, "c1", fmt.Sprintf("a%d", i), "", "pods", fmt.Sprintf("alpha-%d", i))
	}
	seedSearchRound2Row(t, d, "c2", "a6", "", "pods", "alpha-6")

	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/search")
	sqls := captureSearchHitQueries(t, d, func() {
		s.search(context.Background(), c, &cluster.ClusterCacheControllerSearchReq{
			Keyword:   "alpha",
			Resources: []string{"/pods"},
		})
	})
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	if got := countSearchHitQueries(sqls); got != 1 {
		t.Fatalf("命中行查询数 = %d, want 1（c1 已占满 5 条后 c2 不应再查）; sqls=%v", got, sqls)
	}
	var env struct {
		Data struct {
			Groups []struct {
				Resource string            `json:"resource"`
				Total    int64             `json:"total"`
				Hits     []json.RawMessage `json:"hits"`
			} `json:"groups"`
			Truncated bool `json:"truncated"`
		} `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(env.Data.Groups) != 1 || env.Data.Groups[0].Resource != "pods" {
		t.Fatalf("分组不符: %s", c.Response.Body())
	}
	if env.Data.Groups[0].Total != 6 || len(env.Data.Groups[0].Hits) != 5 {
		t.Fatalf("pods total/hits = %d/%d, want 6/5", env.Data.Groups[0].Total, len(env.Data.Groups[0].Hits))
	}
	if env.Data.Truncated {
		t.Fatalf("truncated 应与原实现一致（false）")
	}
}

func TestSearchSkipsLaterTypesAfterGlobalLimitReached(t *testing.T) {
	s, d := newSearchRound2Services(t)
	seedSearchRound2Row(t, d, "c1", "p1", "", "pods", "alpha-pod")
	seedSearchRound2Row(t, d, "c1", "s1", "", "services", "alpha-svc")

	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/search?limit=1&globalLimit=1")
	sqls := captureSearchHitQueries(t, d, func() {
		s.search(context.Background(), c, &cluster.ClusterCacheControllerSearchReq{
			Keyword:     "alpha",
			Resources:   []string{"/pods", "/services"},
			Limit:       1,
			GlobalLimit: 1,
		})
	})
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	if got := countSearchHitQueries(sqls); got != 1 {
		t.Fatalf("命中行查询数 = %d, want 1（全局额度已满后 services 不应再查）; sqls=%v", got, sqls)
	}
	var env struct {
		Data struct {
			Groups []struct {
				Resource string            `json:"resource"`
				Hits     []json.RawMessage `json:"hits"`
			} `json:"groups"`
			SearchedTypes int  `json:"searchedTypes"`
			Truncated     bool `json:"truncated"`
		} `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(env.Data.Groups) != 1 || env.Data.Groups[0].Resource != "pods" || len(env.Data.Groups[0].Hits) != 1 {
		t.Fatalf("全局上限截断后的分组不符: %s", c.Response.Body())
	}
	if env.Data.SearchedTypes != 2 || !env.Data.Truncated {
		t.Fatalf("searchedTypes/truncated = %d/%v, want 2/true", env.Data.SearchedTypes, env.Data.Truncated)
	}
}
