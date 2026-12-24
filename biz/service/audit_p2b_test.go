package service

// 审计 P2 批（B）回归用例：health 取消 / 同步失败退避 / 归档保留期 /
// MCP 广播对象加工 / restart-full-sync 取消在途轮次。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------- #91 健康检查关停取消不写 error ----------

func TestHealthCheckCancelDoesNotWriteError(t *testing.T) {
	blocked := make(chan struct{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" {
			close(blocked)
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	fixInsertCluster(t, d, "hc1", "hc1", srv.URL)
	pkgcluster.Evict("hc1")
	defer pkgcluster.Evict("hc1")
	if err := d.Model(&db.TableCluster{}).Where("id = ?", "hc1").Updates(map[string]any{
		"cache_health_status":        "unknown",
		"cache_health_status_reason": "prev-reason",
	}).Error; err != nil {
		t.Fatal(err)
	}
	var row db.TableCluster
	if err := d.Where("id = ?", "hc1").First(&row).Error; err != nil {
		t.Fatal(err)
	}

	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.checkOneCluster(ctx, &row)
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("健康探测未发起")
	}
	// StopWorkers → workerCancel：在飞探测被取消。
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("取消后 checkOneCluster 未返回")
	}

	var after db.TableCluster
	if err := d.Where("id = ?", "hc1").First(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after.CacheHealthStatus == nil || *after.CacheHealthStatus != "unknown" {
		t.Fatalf("关停取消不应改写健康状态: %v", after.CacheHealthStatus)
	}
	if after.CacheHealthStatusReason == nil || *after.CacheHealthStatusReason != "prev-reason" {
		t.Fatalf("关停取消不应改写健康原因: %v", after.CacheHealthStatusReason)
	}
}

// ---------- #92 全量同步失败退避 ----------

func resetLastClusterSync() {
	lastClusterSync.Lock()
	lastClusterSync.at = map[string]time.Time{}
	lastClusterSync.failures = map[string]int{}
	lastClusterSync.Unlock()
}

func TestClusterSyncFailureBackoff(t *testing.T) {
	resetLastClusterSync()
	defer resetLastClusterSync()

	s := &Services{}
	if got := s.clusterSyncFailureBackoff(1); got != time.Minute {
		t.Fatalf("失败 1 次退避 = %v, want 1m", got)
	}
	if got := s.clusterSyncFailureBackoff(3); got != 3*time.Minute {
		t.Fatalf("失败 3 次退避 = %v, want 3m", got)
	}
	if got := s.clusterSyncFailureBackoff(100); got != 30*time.Minute {
		t.Fatalf("退避上限 = %v, want 30m", got)
	}

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableSystemConfig{})
	store := sysconf.New(d)
	if err := store.Set("ConfigClusterSync", "cn.kuboard.systemconfig.config.ConfigClusterSync", "kuboard-server",
		map[string]any{"fsyncDelayFailedTaskInMinutes": 2, "fsyncMaxDelayFailedTaskInMinutes": 5}); err != nil {
		t.Fatalf("写 ConfigClusterSync 失败: %v", err)
	}
	sc := &Services{Conf: store}
	for _, tc := range []struct {
		failures int
		want     time.Duration
	}{{1, 2 * time.Minute}, {2, 4 * time.Minute}, {3, 5 * time.Minute}, {10, 5 * time.Minute}} {
		if got := sc.clusterSyncFailureBackoff(tc.failures); got != tc.want {
			t.Fatalf("配置 2→5 分钟，失败 %d 次退避 = %v, want %v", tc.failures, got, tc.want)
		}
	}

	now := time.Now()
	lastClusterSync.Lock()
	lastClusterSync.at["ready-fail"] = now.Add(-2 * time.Minute)
	lastClusterSync.failures["ready-fail"] = 1 // 退避 2m 但就绪集群至少 5m
	lastClusterSync.at["importing-fail"] = now.Add(-3 * time.Minute)
	lastClusterSync.failures["importing-fail"] = 1 // 导入中按 2m 退避 ⇒ 3m 后应 due
	lastClusterSync.at["ready-ok"] = now.Add(-2 * time.Minute)
	lastClusterSync.Unlock()

	if sc.clusterSyncDue("ready-fail", true) {
		t.Fatal("就绪集群失败后至少等待 5 分钟才重同步")
	}
	if !sc.clusterSyncDue("importing-fail", false) {
		t.Fatal("导入中集群按配置退避 2 分钟，3 分钟后应 due")
	}
	if sc.clusterSyncDue("ready-ok", true) {
		t.Fatal("就绪集群成功节拍为 5 分钟")
	}

	// recordClusterSync：失败累加并记录尝试时间；成功清零。
	sc.recordClusterSync("cx", errors.New("boom"))
	sc.recordClusterSync("cx", errors.New("boom"))
	lastClusterSync.Lock()
	at := lastClusterSync.at["cx"]
	fails := lastClusterSync.failures["cx"]
	lastClusterSync.Unlock()
	if fails != 2 || at.IsZero() || !sc.clusterSyncFailing("cx") {
		t.Fatalf("失败记录不符: failures=%d at=%v", fails, at)
	}
	sc.recordClusterSync("cx", nil)
	if sc.clusterSyncFailing("cx") {
		t.Fatal("成功应清零连续失败计数")
	}
}

func TestSyncPendingClustersBacksOffAfterFailure(t *testing.T) {
	resetLastClusterSync()
	defer resetLastClusterSync()

	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "apiserver down", http.StatusInternalServerError)
	})
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	pkgcluster.ResetCircuit("c1")
	defer pkgcluster.ResetCircuit("c1")
	if err := d.Model(&db.TableCluster{}).Where("id = ?", "c1").Updates(map[string]any{
		"cache_health_status": "ready", "import_status": "success",
	}).Error; err != nil {
		t.Fatal(err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}}

	s.syncPendingClusters()
	if !s.clusterSyncFailing("c1") {
		t.Fatal("首轮失败后应记录失败尝试并推进 lastClusterSync")
	}
	first := len(srv.recorded())
	if first == 0 {
		t.Fatal("首轮应发起同步请求")
	}
	// 立即再跑一轮：失败退避窗口内不得再全量重列。
	s.syncPendingClusters()
	if got := len(srv.recorded()); got != first {
		t.Fatalf("失败退避窗口内不应重试: before=%d after=%d", first, got)
	}
	// 拨回退避窗口之外（失败 1 次、就绪集群至少 5 分钟）⇒ 应重试。
	lastClusterSync.Lock()
	lastClusterSync.at["c1"] = time.Now().Add(-6 * time.Minute)
	lastClusterSync.Unlock()
	s.syncPendingClusters()
	if got := len(srv.recorded()); got == first {
		t.Fatal("超过退避窗口后应重新尝试全量同步")
	}
}

// ---------- #93 归档事件保留期 ----------

func TestSyncDeletedCleanupRetentionUsesEventsConfig(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableSystemConfig{})
	store := sysconf.New(d)
	s := &Services{DB: d, Cfg: &config.Config{}, Conf: store}

	if got := s.syncDeletedCleanupRetention(); got != 30*24*time.Hour {
		t.Fatalf("无配置行应回落全局 TTL 30 天，实际 %v", got)
	}
	setKeep := func(eventsKeep int) {
		t.Helper()
		if err := store.Set("ConfigClusterSync", "cn.kuboard.systemconfig.config.ConfigClusterSync", "kuboard-server",
			map[string]any{"cacheResources": []map[string]any{
				{"apiGroup": "", "resource": "pods", "keepForHoursAfterDeletedInK8s": 1},
				{"apiGroup": "", "resource": "events", "keepForHoursAfterDeletedInK8s": eventsKeep},
			}}); err != nil {
			t.Fatalf("写 ConfigClusterSync 失败: %v", err)
		}
	}
	setKeep(168)
	if got := s.syncDeletedCleanupRetention(); got != 168*time.Hour {
		t.Fatalf("事件归档保留期应为 168h，实际 %v", got)
	}
	setKeep(72)
	if got := s.syncDeletedCleanupRetention(); got != 72*time.Hour {
		t.Fatalf("事件归档保留期应跟随配置 72h，实际 %v", got)
	}
}

// ---------- #94 增量同步 MCP 广播对象加工 ----------

func TestIncrementalBroadcastStripsFieldsAndAddsTypeMeta(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"100"},"items":[{"metadata":{"name":"pod-a","namespace":"default","uid":"u1","resourceVersion":"8","labels":{"app":"x"},"managedFields":[{"manager":"kubectl"}]},"spec":{"containers":[]},"message":"hello","status":{}}]}`)
	})
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	task := db.TableClusterSyncTask{ID: "t1", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1",
		K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "success"}
	if err := d.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	ch := make(chan string, 4)
	mcpSSERegistry.Lock()
	mcpSSERegistry.items["p2b-broadcast"] = &mcpSSESubscription{ownerUserID: "u", uri: "k8s://cluster1", push: ch}
	mcpSSERegistry.Unlock()
	defer unregisterMcpSubscription("p2b-broadcast")

	s := &Services{DB: d, Cfg: &config.Config{}}
	s.incrementalSyncOnce("c1", "t1", &cluster.CachedResourceConfig{Resource: "pods", SyncType: "watch"})

	var ev string
	select {
	case ev = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("新增对象应广播 ADDED 事件")
	}
	var payload struct {
		URI    string         `json:"uri"`
		Type   string         `json:"type"`
		Object map[string]any `json:"object"`
	}
	if err := json.Unmarshal([]byte(ev), &payload); err != nil {
		t.Fatalf("解析广播事件失败: %v (%s)", err, ev)
	}
	if payload.Type != "ADDED" || payload.URI != "k8s://cluster1/default/Pod/pod-a" {
		t.Fatalf("广播事件类型/URI 不符: %s", ev)
	}
	if payload.Object["kind"] != "Pod" || payload.Object["apiVersion"] != "v1" {
		t.Fatalf("广播 object 必须补齐 kind/apiVersion: %s", ev)
	}
	if _, ok := payload.Object["spec"]; ok {
		t.Fatalf("广播 object 应剥离 spec: %s", ev)
	}
	if _, ok := payload.Object["message"]; ok {
		t.Fatalf("广播 object 应剥离 message: %s", ev)
	}
	meta, _ := payload.Object["metadata"].(map[string]any)
	if meta == nil {
		t.Fatalf("广播 object 缺 metadata: %s", ev)
	}
	if _, ok := meta["managedFields"]; ok {
		t.Fatalf("广播 object 应剥离 metadata.managedFields: %s", ev)
	}
	if _, ok := meta["labels"]; ok {
		t.Fatalf("广播 object 应剥离 metadata.labels: %s", ev)
	}
	if meta["name"] != "pod-a" {
		t.Fatalf("广播 object 丢了 metadata.name: %s", ev)
	}
}

// ---------- #96 restart-full-sync 取消在途轮次 / 增量循环 ----------

func TestIncrementalLoopStoppedOnEpochAndKeyRemoval(t *testing.T) {
	key := "c-epoch/apps/deployments/t1"
	runningIncremental.Lock()
	runningIncremental.keys[key] = true
	runningIncremental.Unlock()
	defer func() {
		runningIncremental.Lock()
		delete(runningIncremental.keys, key)
		runningIncremental.Unlock()
	}()

	epoch := clusterSyncEpochOf("c-epoch")
	if incrementalLoopStopped(key, "c-epoch", epoch) {
		t.Fatal("未重启前增量循环不应退出")
	}
	bumpClusterSyncEpoch("c-epoch")
	if !incrementalLoopStopped(key, "c-epoch", epoch) {
		t.Fatal("集群代次推进后旧增量循环应退出")
	}
	if incrementalLoopStopped(key, "c-epoch", clusterSyncEpochOf("c-epoch")) {
		t.Fatal("新代次增量循环不应被旧 epoch 误杀")
	}
	// key 被重启逻辑摘除：即使代次相同也应退出。
	cancelIncrementalLoops("c-epoch/")
	if !incrementalLoopStopped(key, "c-epoch", clusterSyncEpochOf("c-epoch")) {
		t.Fatal("key 被摘除后增量循环应退出")
	}
}

func TestClusterRestartAllCancelsInFlightRunsAndIncrementalLoops(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	uid := "uidp2b01"
	now := time.Now()
	row := clusterSyncStatusRow()
	row.ID = uid
	row.Name = "c-" + uid
	if err := s.DB.Create(row).Error; err != nil {
		t.Fatal(err)
	}
	tasks := []db.TableClusterSyncTask{
		{ID: uid + "_v1_pods", ClusterID: uid, K8sAPIGroup: "", K8sAPIVersion: "v1",
			K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "success", CreateTime: now},
		{ID: uid, ClusterID: uid, K8sAPIGroup: mcpSyncTaskManagerVersion,
			K8sAPIVersion: mcpSyncTaskManagerVersion, K8sKind: "ApiSyncTaskManger",
			K8sResourceName: "", FullSyncStatus: "success", CreateTime: now},
	}
	for i := range tasks {
		if err := s.DB.Create(&tasks[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	run := fullSyncRuns.register(uid, "pods")
	incKey := uid + "/apps/deployments/t9"
	otherKey := "othercluster/apps/deployments/t9"
	runningIncremental.Lock()
	runningIncremental.keys[incKey] = true
	runningIncremental.keys[otherKey] = true
	runningIncremental.Unlock()
	defer func() {
		fullSyncRuns.unregister(run)
		runningIncremental.Lock()
		delete(runningIncremental.keys, incKey)
		delete(runningIncremental.keys, otherKey)
		runningIncremental.Unlock()
	}()

	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/"+uid+"/restart-full-sync?scope=all")
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: uid})
	status, msg, data := restartEnvelope(t, c)
	if status != http.StatusOK || msg != "" {
		t.Fatalf("status=%d message=%q data=%s", status, msg, data)
	}
	if !run.isCancelled() {
		t.Fatal("scope=all 应取消该集群在途全量轮次")
	}
	if fullSyncRuns.find(uid, "pods") != nil {
		t.Fatal("在途全量轮次应从登记簿移除")
	}
	if incrementalLoopActive(incKey) {
		t.Fatal("scope=all 应摘除该集群的增量循环登记")
	}
	if !incrementalLoopActive(otherKey) {
		t.Fatal("其它集群的增量循环不应受影响")
	}
}

func TestRebuildSyncTasksCancelsTargetResourceRun(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	uid := "uidp2b02"
	now := time.Now()
	target := db.TableClusterSyncTask{ID: uid + "_apps/v1_deployments", ClusterID: uid,
		K8sAPIGroup: "apps", K8sAPIVersion: "apps/v1", K8sKind: "Deployment",
		K8sResourceName: "deployments", FullSyncStatus: "failed", CreateTime: now}
	run := fullSyncRuns.register(uid, "deployments")
	other := fullSyncRuns.register(uid, "pods")
	key := uid + "/apps/deployments/" + target.ID
	runningIncremental.Lock()
	runningIncremental.keys[key] = true
	runningIncremental.Unlock()
	defer func() {
		fullSyncRuns.unregister(run)
		fullSyncRuns.unregister(other)
		runningIncremental.Lock()
		delete(runningIncremental.keys, key)
		runningIncremental.Unlock()
	}()

	result := newClusterRestartResult("selected")
	if err := s.rebuildSyncTasks(uid, []db.TableClusterSyncTask{target}, now, result); err != nil {
		t.Fatal(err)
	}
	if !run.isCancelled() {
		t.Fatal("目标资源的在途全量轮次应被取消")
	}
	if other.isCancelled() || fullSyncRuns.find(uid, "pods") == nil {
		t.Fatal("非目标资源的在途轮次不应被取消")
	}
	if incrementalLoopActive(key) {
		t.Fatal("目标资源的增量循环应被摘除")
	}
}

func TestSyncResourceItemsStopsWhenRunCancelled(t *testing.T) {
	f := newIncrementalPerfFixture(t, false)
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	var row db.TableCluster
	if err := f.db.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	cli, err := pkgcluster.BuildClient(&row)
	if err != nil {
		t.Fatal(err)
	}
	run := newFullSyncRun("c1/pods")
	run.cancel()
	total, rv, err := f.s.syncResourceItems(context.Background(), cli, &row, "t1",
		&cluster.CachedResourceConfig{Resource: "pods"}, "v1", "Pod", run)
	if !errors.Is(err, errSyncRunCancelled) {
		t.Fatalf("已取消轮次应返回 errSyncRunCancelled，实际 %v", err)
	}
	if total != 0 || rv != "" {
		t.Fatalf("已取消轮次不应继续写入: total=%d rv=%q", total, rv)
	}
	if got := len(f.server.recorded()); got != 0 {
		t.Fatalf("已取消轮次不应发起 list 请求，实际 %d 次", got)
	}
}

func TestFullSyncAbortsOnClusterRestartEpoch(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis":
			_, _ = fmt.Fprint(w, `{"groups":[]}`)
		case "/api/v1":
			_, _ = fmt.Fprint(w, `{"resources":[{"name":"pods","kind":"Pod"}]}`)
		case "/api/v1/pods":
			close(started)
			<-release
			_, _ = fmt.Fprint(w, `{"metadata":{"resourceVersion":"101"},"items":[]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)
	pkgcluster.Evict("c1")
	defer pkgcluster.Evict("c1")
	if err := d.Model(&db.TableCluster{}).Where("id = ?", "c1").
		Update("import_status", "importing").Error; err != nil {
		t.Fatal(err)
	}
	var row db.TableCluster
	if err := d.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}}
	resultCh := make(chan error, 1)
	s.goWorker(func(context.Context) {
		resultCh <- s.fullSyncCluster(&row)
	})
	defer func() { _ = s.StopWorkers(context.Background()) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("全量同步未开始")
	}
	// 模拟 restart-full-sync?scope=all：推进集群代次并取消在途轮次。
	s.cancelClusterSync("c1")
	close(release)

	select {
	case err := <-resultCh:
		if !errors.Is(err, errSyncRestarted) {
			t.Fatalf("重启后旧全量同步应返回 errSyncRestarted，实际 %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消后旧全量同步未返回")
	}
	if err := d.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ImportStatus == nil || *row.ImportStatus != "importing" {
		t.Fatalf("旧轮次不得把 import_status 写回 success: %v", row.ImportStatus)
	}
}
