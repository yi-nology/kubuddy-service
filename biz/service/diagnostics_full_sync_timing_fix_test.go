package service

// ISSUE-058① 根因钉：fullSyncCluster 必须**每种资源各自取 now**。
//
// 原版判据（DiagnosticsDetector.java:125-135）与复刻逐行相同：任务的
// full_sync_start/end 都在、都 ≥2000-01-01、duration>300s ⇒ 报 full-sync-slow
// （warning）。原版**不**去重、不只报 critical、没有更严的阈值——
// 原版同场景报 0 条是因为它的数据里没有 duration>300s 的行
//（kuboard_orig.kb_cluster_sync_task 实测 0 行，最长 193s）。
//
// 复刻的虚警来自数据写入：整批 now 提到循环外共享 ⇒ 28 行拿到同一个
// 毫秒级 start ⇒ duration 变成「批次开跑 → 该资源跑完」（实测虚高到
// 1200~2200s）。原版是在**每个任务开跑时**才写锁时间戳
//（SyncTaskFullSyncBase.lockFullSyncTask:74-77）。
//
// 行为级验证：假 apiserver 上两种 core 资源——namespaces 的列表请求故意
// 延迟 1.2s、configmaps 立即返回——跑完整全量同步后断言：
//  1. namespaces 自己的 duration ≥ 1s（写的是自己的运行时长）；
//  2. configmaps 的 start ≥ namespaces 的 end（= 各自开跑时写入）。
// 若把 now 提回循环外共享：configmaps.start == namespaces.start < end ⇒ 判红。

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestFullSyncClusterPerResourceStartTime 是本条的主断言。
func TestFullSyncClusterPerResourceStartTime(t *testing.T) {
	const delay = 1200 * time.Millisecond

	mux := http.NewServeMux()
	// 发现面：只有 core group（/apis 空 ⇒ 追加 /api/v1）。
	mux.HandleFunc("/apis", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"groups":[]}`))
	})
	mux.HandleFunc("/api/v1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resources":[
			{"name":"namespaces","kind":"Namespace","namespaced":false},
			{"name":"configmaps","kind":"ConfigMap","namespaced":true}
		]}`))
	})
	listJSON := []byte(`{"apiVersion":"v1","kind":"List","metadata":{"resourceVersion":"1"},"items":[]}`)
	mux.HandleFunc("/api/v1/namespaces", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "" {
			time.Sleep(delay) // 第一种资源跑得慢：钉 duration 与 start 的写入时机
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(listJSON)
	})
	mux.HandleFunc("/api/v1/configmaps", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(listJSON)
	})
	stub := httptest.NewServer(mux)
	defer stub.Close()

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})
	row := &db.TableCluster{
		ID: "c-timing", Name: "timing", ImportType: "token",
		ImportSecretInfo: "tok", APIServerURL: stub.URL,
	}
	if err := d.Create(row).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}}
	if err := s.fullSyncCluster(row); err != nil {
		t.Fatalf("fullSyncCluster 失败: %v", err)
	}

	var tasks []db.TableClusterSyncTask
	if err := d.Where("cluster_id = ? AND k8s_api_version <> ?", row.ID, "apiSyncTaskManger").
		Find(&tasks).Error; err != nil {
		t.Fatalf("查任务行失败: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务行数 = %d, want 2（%+v）", len(tasks), tasks)
	}
	// 按资源名定位（不依赖 create_time 是否被 GORM 自动填充）
	var ns, cm *db.TableClusterSyncTask
	for i := range tasks {
		switch tasks[i].K8sResourceName {
		case "namespaces":
			ns = &tasks[i]
		case "configmaps":
			cm = &tasks[i]
		}
	}
	if ns == nil || cm == nil {
		t.Fatalf("缺任务行: namespaces=%v configmaps=%v（%+v）", ns, cm, tasks)
	}
	if ns.FullSyncStatus != "success" || cm.FullSyncStatus != "success" {
		t.Fatalf("状态 = %s/%s, want success/success", ns.FullSyncStatus, cm.FullSyncStatus)
	}
	if ns.FullSyncStartTime == nil || ns.FullSyncEndTime == nil ||
		cm.FullSyncStartTime == nil || cm.FullSyncEndTime == nil {
		t.Fatalf("起止时间有空值: ns=(%v,%v) cm=(%v,%v)",
			ns.FullSyncStartTime, ns.FullSyncEndTime, cm.FullSyncStartTime, cm.FullSyncEndTime)
	}

	// 1) namespaces 的 duration = 自己的运行时长（含 1.2s 延迟）
	if got := ns.FullSyncEndTime.Sub(*ns.FullSyncStartTime); got < delay {
		t.Fatalf("namespaces duration = %v, want ≥ %v（start 未写在本资源开跑时）", got, delay)
	}
	// 2) configmaps 的 start 必须在 namespaces 结束之后（= 各自开跑时写入）
	//    整批共享 now 时 configmaps.start == namespaces.start ⇒ 这里判红。
	if cm.FullSyncStartTime.Before(*ns.FullSyncEndTime) {
		t.Fatalf("configmaps start=%v 早于 namespaces end=%v：整批共享了同一个 now（ISSUE-058 虚警根因）",
			cm.FullSyncStartTime, ns.FullSyncEndTime)
	}
}
