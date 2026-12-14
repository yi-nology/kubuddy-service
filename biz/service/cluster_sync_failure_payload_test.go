package service

// 集群详情载荷面的接线回归：failureInfo / degradedInfo / progress* 三组字段。
//
// 上游真相源：
//   - cn/kuboard/cluster/ClusterService.java:376-415（getClusterByUid 的装配顺序）
//   - cn/kuboard/cluster/model/KuboardClusterStatusSync.java:9-34（字段声明序）

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestSyncStatusPayloadFailureInfoWiring 钉住 failureInfo 只出现在失败任务上。
func TestSyncStatusPayloadFailureInfoWiring(t *testing.T) {
	s := newDiagSyncTaskServices(t)
	now := time.Now()

	failed := db.TableClusterSyncTask{ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "deployments", FullSyncStatus: "failed"}
	okTask := db.TableClusterSyncTask{ID: "t2", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "pods", FullSyncStatus: "success"}
	if err := s.DB.Create(&failed).Error; err != nil {
		t.Fatalf("建任务失败: %v", err)
	}
	if err := s.DB.Create(&okTask).Error; err != nil {
		t.Fatalf("建任务失败: %v", err)
	}
	log := syncFailureLogPtr("l1", "t1", "fullSync", new(500), "", "boom", now.Add(-time.Minute))
	if err := s.DB.Create(log).Error; err != nil {
		t.Fatalf("写日志失败: %v", err)
	}

	tasks := []db.TableClusterSyncTask{failed, okTask}
	ctx := s.newSyncStatusContextWithName("c1", "k3s43", tasks)
	items := syncStatusPayload(tasks, ctx)
	if len(items) != 2 {
		t.Fatalf("应有 2 条同步任务，实际 %d", len(items))
	}

	rawFailed, _ := json.Marshal(items[0])
	if !strings.Contains(string(rawFailed), `"failureInfo"`) {
		t.Fatalf("失败任务应带 failureInfo：%s", string(rawFailed))
	}
	rawOK, _ := json.Marshal(items[1])
	if strings.Contains(string(rawOK), `"failureInfo"`) {
		t.Fatalf("成功任务不应带 failureInfo：%s", string(rawOK))
	}
	// 非受限任务不应带 degradedInfo。
	if strings.Contains(string(rawFailed), `"degradedInfo"`) {
		t.Fatalf("非受限任务不应带 degradedInfo：%s", string(rawFailed))
	}
	// 集群级 importFailureInfo：失败集群应带。
	if ctx.importFailureInfo == nil {
		t.Fatalf("失败集群应带 importFailureInfo")
	}
}

// TestSyncStatusPayloadProgressWiring 钉住 progress* 只在有在飞全量同步时出现，
// 且字段序在 stale 之后（上游 KuboardClusterStatusSync 声明序）。
func TestSyncStatusPayloadProgressWiring(t *testing.T) {
	s := newDiagSyncTaskServices(t)
	task := db.TableClusterSyncTask{ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "deployments", FullSyncStatus: "processing"}
	if err := s.DB.Create(&task).Error; err != nil {
		t.Fatalf("建任务失败: %v", err)
	}
	tasks := []db.TableClusterSyncTask{task}
	ctx := s.newSyncStatusContextWithName("c1", "k3s43", tasks)

	raw, _ := json.Marshal(syncStatusPayload(tasks, ctx)[0])
	if strings.Contains(string(raw), "progressObjectCount") {
		t.Fatalf("没有在飞全量同步时不应带 progress*：%s", string(raw))
	}

	run := fullSyncRuns.register("c1", "deployments")
	run.progress(42, 2)
	raw, _ = json.Marshal(syncStatusPayload(tasks, ctx)[0])
	text := string(raw)
	for _, key := range []string{"progressObjectCount", "progressPageCount", "progressUpdatedAt"} {
		if !strings.Contains(text, fmt.Sprintf("%q", key)) {
			t.Fatalf("在飞全量同步时应带 %s：%s", key, text)
		}
	}
	staleIdx := strings.Index(text, fmt.Sprintf("%q", "stale")+":")
	progressIdx := strings.Index(text, fmt.Sprintf("%q", "progressObjectCount")+":")
	if staleIdx < 0 || progressIdx < 0 || staleIdx > progressIdx {
		t.Fatalf("progress* 应排在 stale 之后（上游声明序）：%s", text)
	}
	fullSyncRuns.unregister(run)
}

// TestSyncStatusPayloadDegradedInfoWiring 钉住受限同步时 degradedInfo 出现。
func TestSyncStatusPayloadDegradedInfoWiring(t *testing.T) {
	s := newDiagSyncTaskServices(t)
	reason := "handoff_expired"
	task := db.TableClusterSyncTask{
		ID:                 "t1",
		ClusterID:          "c1",
		K8sAPIGroup:        "apps",
		K8sResourceName:    "deployments",
		FullSyncStatus:     "processing",
		SyncDegraded:       1,
		SyncDegradedReason: &reason,
	}
	if err := s.DB.Create(&task).Error; err != nil {
		t.Fatalf("建任务失败: %v", err)
	}
	tasks := []db.TableClusterSyncTask{task}
	ctx := s.newSyncStatusContextWithName("c1", "k3s43", tasks)
	raw, _ := json.Marshal(syncStatusPayload(tasks, ctx)[0])
	if !strings.Contains(string(raw), `"degradedInfo"`) {
		t.Fatalf("受限同步任务应带 degradedInfo：%s", string(raw))
	}
}
