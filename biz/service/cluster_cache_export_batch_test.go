package service

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestNodeCandidateContentsOnlyRequestedIDs 钉住分批取内容的口径：
// 只返回请求的 id（本批内存驻留面 = 批大小，而不是全部候选）。
//
// 背景（本轮改动）：候选阶段不再把 k8s_object_content 带回内存
// （一次查询拉全部命中行的完整 JSON，大集群 GB 级放大），改为按批取。
// 本测试钉住「按 id 取内容」这一步的正确性。
func TestNodeCandidateContentsOnlyRequestedIDs(t *testing.T) {
	s := newExportServices(t)
	seedExportCluster(t, s, "c-batch", "batch")
	seedExportPod(t, s, "c-batch", "ns", "p1", "Running")
	seedExportPod(t, s, "c-batch", "ns", "p2", "Running")
	seedExportPod(t, s, "c-batch", "ns", "p3", "Running")

	// 取 p1 / p2 的 id。
	var ids []string
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Where("cluster_id = ? AND k8s_name IN ?", "c-batch", []string{"p1", "p2"}).
		Pluck("id", &ids).Error; err != nil {
		t.Fatalf("取 id 失败: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("前置失败：id 数 = %d, want 2", len(ids))
	}

	contents := s.nodeCandidateContents(ids)
	if len(contents) != 2 {
		t.Fatalf("内容条数 = %d, want 2（应恰好等于请求的 id 数）", len(contents))
	}
	for _, id := range ids {
		c, ok := contents[id]
		if !ok || c == nil || *c == "" {
			t.Fatalf("id %s 缺内容", id)
		}
	}

	// 反向断言：未请求的 id 不得出现（否则等于全量拉取）。
	var extraIDs []string
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Where("cluster_id = ? AND k8s_name = ?", "c-batch", "p3").
		Pluck("id", &extraIDs).Error; err != nil || len(extraIDs) != 1 {
		t.Fatalf("取 p3 id 失败: %v", err)
	}
	if _, leaked := contents[extraIDs[0]]; leaked {
		t.Fatal("未请求的 p3 内容也返回了 ⇒ 分批失效（全量拉取）")
	}
}

// TestNodeCandidateContentsEmptyIDs 钉住空批不查库（零成本短路）。
func TestNodeCandidateContentsEmptyIDs(t *testing.T) {
	s := newExportServices(t)
	if got := s.nodeCandidateContents(nil); len(got) != 0 {
		t.Fatalf("空批应返回空表, got %d 条", len(got))
	}
}
