package service

// 同步写路径性能钉测（2026-12-20）：
//
//   - 单条保存：一次 upsert 语句（旧：SELECT 整行旧内容 + UPDATE/INSERT = 2 条）
//   - 批量保存：200 行 1 条语句（全量同步一页 500 行 ⇒ 3 批），旧行就地更新不多出行
//   - stale 清理：只查 id / k8s_uid（不把 MEDIUMTEXT 的 k8s_object_content 拉回来），
//     且只删本轮没见到的旧行、不动其它资源

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func perfTestRawObj(uid, name, ns, phase string) (json.RawMessage, map[string]any) {
	obj := map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"uid": uid, "name": name, "namespace": ns, "resourceVersion": "1"},
		"status":     map[string]any{"phase": phase},
	}
	raw, _ := json.Marshal(obj)
	return raw, obj
}

func TestSaveSyncDataItemUsesSingleUpsertStatement(t *testing.T) {
	s := newScopeServices(t)
	row := &db.TableCluster{ID: "c-perf", Name: "c-perf"}
	raw, obj := perfTestRawObj("uid-1", "pod-a", "default", "Running")
	if _, err := s.saveSyncDataItemObj(raw, obj, row, "task-pods", "pods", "v1", "Pod"); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}

	// 已存在行的再次写入：旧实现 = SELECT 旧整行 + UPDATE（2 条），新实现 = 1 条 upsert。
	raw2, obj2 := perfTestRawObj("uid-1", "pod-a", "default", "Failed")
	n := countDBStatements(t, s.DB, func() {
		if _, err := s.saveSyncDataItemObj(raw2, obj2, row, "task-pods", "pods", "v1", "Pod"); err != nil {
			t.Fatalf("二次写入失败: %v", err)
		}
	})
	if n != 1 {
		t.Fatalf("已存在行写入语句数 = %d, want 1（单条 upsert）", n)
	}

	var got db.TableClusterSyncData
	if err := s.DB.Where("id = ?", "c-perf/uid-1").First(&got).Error; err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if got.K8sName != "pod-a" || got.HealthValue == nil || *got.HealthValue != 1 {
		t.Fatalf("upsert 后行状态不对: name=%q health=%v", got.K8sName, got.HealthValue)
	}
	if got.K8sObjectContent == nil || !strings.Contains(*got.K8sObjectContent, "Failed") {
		t.Fatalf("upsert 未更新对象内容: %v", got.K8sObjectContent)
	}
}

func TestSyncDataWriteBatchByDialectUpsertsManyRowsInOneStatement(t *testing.T) {
	s := newScopeServices(t)
	row := &db.TableCluster{ID: "c-batch", Name: "c-batch"}
	recs := make([]*db.TableClusterSyncData, 0, syncDataWriteBatchSize)
	for i := range syncDataWriteBatchSize {
		uid := fmt.Sprintf("batch-uid-%03d", i)
		raw, obj := perfTestRawObj(uid, fmt.Sprintf("pod-%03d", i), "default", "Running")
		rec, gotUID := buildSyncDataRecord(raw, obj, row, "task-pods", "pods", "v1", "Pod", false)
		if rec == nil || gotUID != uid {
			t.Fatalf("buildSyncDataRecord 返回异常: rec=%v uid=%q", rec, gotUID)
		}
		recs = append(recs, rec)
	}
	n := countDBStatements(t, s.DB, func() {
		if err := s.syncDataWriteBatchByDialect(recs); err != nil {
			t.Fatalf("批量写入失败: %v", err)
		}
	})
	if n != 1 {
		t.Fatalf("批量写入语句数 = %d, want 1（%d 行一批）", n, len(recs))
	}
	var cnt int64
	if err := s.DB.Model(&db.TableClusterSyncData{}).Where("cluster_id = ?", "c-batch").Count(&cnt).Error; err != nil {
		t.Fatalf("统计行数失败: %v", err)
	}
	if cnt != int64(len(recs)) {
		t.Fatalf("批量写入后行数 = %d, want %d", cnt, len(recs))
	}

	// 改其中一行再次批量写：仍是 1 条，且就地更新（行数不变）。
	raw, obj := perfTestRawObj("batch-uid-000", "pod-renamed", "default", "Failed")
	rec, _ := buildSyncDataRecord(raw, obj, row, "task-pods", "pods", "v1", "Pod", false)
	n = countDBStatements(t, s.DB, func() {
		if err := s.syncDataWriteBatchByDialect([]*db.TableClusterSyncData{rec}); err != nil {
			t.Fatalf("二次批量写入失败: %v", err)
		}
	})
	if n != 1 {
		t.Fatalf("二次批量写入语句数 = %d, want 1", n)
	}
	var got db.TableClusterSyncData
	if err := s.DB.Where("id = ?", "c-batch/batch-uid-000").First(&got).Error; err != nil {
		t.Fatalf("回读更新行失败: %v", err)
	}
	if got.K8sName != "pod-renamed" {
		t.Fatalf("批量 upsert 未更新 name = %q, want pod-renamed", got.K8sName)
	}
	if err := s.DB.Model(&db.TableClusterSyncData{}).Where("cluster_id = ?", "c-batch").Count(&cnt).Error; err != nil {
		t.Fatalf("统计行数失败: %v", err)
	}
	if cnt != int64(len(recs)) {
		t.Fatalf("批量 upsert 后行数 = %d, want %d（不得多出行）", cnt, len(recs))
	}
}

func TestPruneStaleSyncDataLeansQueryAndDeletesStale(t *testing.T) {
	s := newScopeServices(t)
	row := &db.TableCluster{ID: "c-prune", Name: "c-prune"}
	for _, uid := range []string{"keep", "stale-1", "stale-2"} {
		raw, obj := perfTestRawObj(uid, uid, "default", "Running")
		if _, err := s.saveSyncDataItemObj(raw, obj, row, "task-pods", "pods", "v1", "Pod"); err != nil {
			t.Fatalf("造 pods 行失败: %v", err)
		}
	}
	raw, obj := perfTestRawObj("other-res", "other", "default", "Running")
	if _, err := s.saveSyncDataItemObj(raw, obj, row, "task-cm", "configmaps", "v1", "ConfigMap"); err != nil {
		t.Fatalf("造 configmaps 行失败: %v", err)
	}

	var selectSQL []string
	cb := s.DB.Callback()
	cbName := "test:prune:select"
	if err := cb.Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
		selectSQL = append(selectSQL, tx.Statement.SQL.String())
	}); err != nil {
		t.Fatalf("注册回调失败: %v", err)
	}
	createArchiveTable(t, s.DB)
	if err := s.pruneStaleSyncData(t.Context(), "c-prune", "", "pods", map[string]bool{"keep": true}); err != nil {
		t.Fatal(err)
	}
	_ = cb.Query().Remove(cbName)

	if len(selectSQL) == 0 {
		t.Fatal("没有捕获到 stale 清理查询 SQL")
	}
	for _, q := range selectSQL {
		if strings.Contains(q, "k8s_object_content") {
			t.Fatalf("stale 清理查询不应取 k8s_object_content: %s", q)
		}
	}

	var pods []db.TableClusterSyncData
	if err := s.DB.Where("cluster_id = ? AND k8s_resource_name = ?", "c-prune", "pods").Find(&pods).Error; err != nil {
		t.Fatalf("回读 pods 行失败: %v", err)
	}
	if len(pods) != 1 || pods[0].K8sUID != "keep" {
		t.Fatalf("pods 剩余行 = %d 行（%+v）, want 仅 keep 一行", len(pods), pods)
	}
	var others int64
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Where("cluster_id = ? AND k8s_resource_name = ?", "c-prune", "configmaps").Count(&others).Error; err != nil {
		t.Fatalf("统计 configmaps 行失败: %v", err)
	}
	if others != 1 {
		t.Fatalf("configmaps 行数 = %d, want 1（不得误删其它资源）", others)
	}
}
