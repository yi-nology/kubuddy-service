package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---- node-summary 摘要缓存回归测试 ----
//
// 背景（本轮修的缺陷）：原实现的条目带 expireAt 但全仓从未赋值 ⇒
// 读路径 `now.Before(expireAt)`（零值时间）恒 false ⇒ 缓存从未命中，
// 每个 node-summary 请求都全量重算。改造为 oekit LocalCache（TTL 15s +
// MaxSize 64）+ singleflight 后，这组测试钉住三件事：
//   1. TTL 内命中（不重算）；
//   2. TTL 过期后重算（假时钟驱动，不 sleep）；
//   3. 容量有界（对齐上游 maximumSize=64）；
//   4. 并发冷启动只算一次（singleflight）。

// resetNodeSummaryTestState 清缓存 + 恢复时钟（每用例自清理）。
func resetNodeSummaryTestState(t *testing.T) {
	t.Helper()
	nodeSummaryCache.Clear()
	prevNow := nodeSummaryNow
	t.Cleanup(func() {
		nodeSummaryNow = prevNow
		nodeSummaryCache.Clear()
	})
}

// fakeNodeSummaryClock 返回一个可推进的假时钟。
func fakeNodeSummaryClock(t *testing.T, start time.Time) func() time.Time {
	t.Helper()
	now := start
	nodeSummaryNow = func() time.Time { return now }
	return func() time.Time { return now }
}

// TestNodeSummaryCacheHitWithinTTL 钉住「TTL 内命中 ⇒ 不重算」：
// 算完后把集群行删掉，TTL 内再取仍应拿到原结果（重算会因集群缺失返回 notCached）。
func TestNodeSummaryCacheHitWithinTTL(t *testing.T) {
	resetNodeSummaryTestState(t)
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c-hit", "hit", "ready")
	seedNodeSummaryNode(t, s, "c-hit", "n1", `{"metadata":{"name":"n1"}}`)

	first := s.nodeSummaryCached("c-hit")
	if !first.cached {
		t.Fatal("前置失败：首次计算应产出带数据的摘要")
	}
	if len(first.nodes) != 1 {
		t.Fatalf("首次 nodes = %d, want 1", len(first.nodes))
	}

	// 把数据源删掉：若第二次被重算 ⇒ notCached。
	if err := s.DB.Where("cluster_id = ?", "c-hit").Delete(&db.TableClusterSyncData{}).Error; err != nil {
		t.Fatalf("删缓存行失败: %v", err)
	}
	if err := s.DB.Unscoped().Where("id = ?", "c-hit").Delete(&db.TableCluster{}).Error; err != nil {
		t.Fatalf("删集群行失败: %v", err)
	}

	second := s.nodeSummaryCached("c-hit")
	if !second.cached || len(second.nodes) != 1 {
		t.Fatalf("TTL 内应命中缓存（不重算）：cached=%v nodes=%d", second.cached, len(second.nodes))
	}
}

// TestNodeSummaryCacheExpiresAfterTTL 钉住「TTL 过期 ⇒ 重算」：
// 假时钟推过 15s 后必须重算（数据源已删 ⇒ 落 notCached）。
func TestNodeSummaryCacheExpiresAfterTTL(t *testing.T) {
	resetNodeSummaryTestState(t)
	fakeNodeSummaryClock(t, time.Now())
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c-exp", "exp", "ready")
	seedNodeSummaryNode(t, s, "c-exp", "n1", `{"metadata":{"name":"n1"}}`)

	first := s.nodeSummaryCached("c-exp")
	if !first.cached {
		t.Fatal("前置失败：首次计算应产出带数据的摘要")
	}

	// 数据源删掉 + 时钟推过 TTL ⇒ 必须重算并落 notCached。
	if err := s.DB.Where("cluster_id = ?", "c-exp").Delete(&db.TableClusterSyncData{}).Error; err != nil {
		t.Fatalf("删缓存行失败: %v", err)
	}
	if err := s.DB.Unscoped().Where("id = ?", "c-exp").Delete(&db.TableCluster{}).Error; err != nil {
		t.Fatalf("删集群行失败: %v", err)
	}
	nodeSummaryNow = func() time.Time { return time.Now().Add(nodeSummaryCacheTTL + time.Second) }

	second := s.nodeSummaryCached("c-exp")
	if second.cached {
		t.Fatal("TTL 过期后应重算（数据源已删 ⇒ notCached），旧结果不应仍命中")
	}
}

// TestNodeSummaryCacheMaxSizeBounded 钉住容量上界（对齐上游 Caffeine maximumSize=64）。
// 原实现是无上界 map ⇒ 条目数随集群数无限增长。
func TestNodeSummaryCacheMaxSizeBounded(t *testing.T) {
	resetNodeSummaryTestState(t)
	for i := range nodeSummaryCacheMaxEntries + 20 {
		entry := nodeSummaryEntry{cached: true, totals: &nodeSummaryTotals{}, nodes: []*nodeSlimOut{}}
		if err := nodeSummaryCache.Set(context.Background(), fmt.Sprintf("k-%d", i), &entry); err != nil {
			t.Fatalf("Set 失败: %v", err)
		}
	}
	if got := nodeSummaryCache.Size(); got > nodeSummaryCacheMaxEntries {
		t.Fatalf("缓存条目数 = %d, 超过上限 %d（容量未受控）", got, nodeSummaryCacheMaxEntries)
	}
}

// TestNodeSummaryFlightCoalescesConcurrentComputes 钉住并发冷启动只算一次：
// 同一集群的并发请求不得各自查库（原实现无 singleflight ⇒ N 个并发 N 次全量重算）。
//
// 判据用查询计数：一次计算 = 少量 SELECT；N 个并发各算 = 查询数线性放大。
func TestNodeSummaryFlightCoalescesConcurrentComputes(t *testing.T) {
	resetNodeSummaryTestState(t)
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c-fly", "fly", "ready")
	seedNodeSummaryNode(t, s, "c-fly", "n1", `{"metadata":{"name":"n1"}}`)

	var queries atomic.Int64
	callback := s.DB.Callback().Query().After("gorm:query").Register("test:count", func(db *gorm.DB) {
		queries.Add(1)
	})
	defer func() { _ = s.DB.Callback().Query().Remove("test:count") }()
	_ = callback

	const concurrency = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]nodeSummaryEntry, concurrency)
	for i := range concurrency {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = s.nodeSummaryCached("c-fly")
		}(i)
	}
	close(start)
	wg.Wait()

	for i := range results {
		if !results[i].cached || len(results[i].nodes) != 1 {
			t.Fatalf("并发结果[%d] 异常: cached=%v nodes=%d", i, results[i].cached, len(results[i].nodes))
		}
	}
	if got := queries.Load(); got >= concurrency {
		t.Fatalf("并发 %d 次调用触发了 %d 次查询（合并失效，N 次全量重算）", concurrency, got)
	}
	t.Logf("并发 %d 次调用共 %d 次查询（合并后）", concurrency, queries.Load())
}
