package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------------------------------------------------------------------------
// 集群载荷（list / detail）的同步状态富化 —— 回归用例。
//
// 上游真相源：
//   cn/kuboard/cluster/ClusterService.java:376-416
//   cn/kuboard/cluster/task/SyncFreshness.java:12-45
//   cn/kuboard/cluster/task/SyncFailureEnricher.java:134-159
//   cn/kuboard/cluster/task/SyncTaskRetrySelector.java:15-70
//   cn/kuboard/cluster/model/KuboardClusterStatus.java:9-22
//   cn/kuboard/cluster/model/KuboardClusterStatusSync.java:9-34
// ---------------------------------------------------------------------------

var clusterSyncStatusDBSeq atomic.Int64

func newClusterSyncStatusServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:clustersyncstatus_%d?mode=memory&cache=shared", clusterSyncStatusDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(
		&db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Cfg: &config.Config{}, Conf: sysconf.New(d)}
}

func clusterSyncStatusRow() *db.TableCluster {
	return &db.TableCluster{
		ID:                "c1",
		Name:              "fake-cluster",
		Description:       strPtr("desc"),
		ImportType:        "token",
		ImportSecretInfo:  "secret",
		ImportStatus:      strPtr("success"),
		APIServerURL:      "https://127.0.0.1:6443",
		CacheHealthStatus: strPtr("ready"),
	}
}

// payloadJSON 把载荷渲染成 JSON（orderedmap.MarshalJSON 保持声明序）。
func payloadJSON(t *testing.T, payload any) (string, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("渲染载荷失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	return string(raw), got
}

// TestClusterListPayloadPrimitiveStatusFields 钉住 list 路径的两个 primitive 字段。
//
// 上游 KuboardClusterStatus.cachedRowsTotal(long) / staleThresholdMinutes(int)
// 是 primitive ⇒ Jackson NON_NULL 也恒输出；list 路径的 populateKuboardCluster
// 不设 ⇒ 恒 0 / 0。
func TestClusterListPayloadPrimitiveStatusFields(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	raw, got := payloadJSON(t, clusterPayloadOrFail(t, s, clusterSyncStatusRow(), nil, nil))

	status, _ := got["status"].(map[string]any)
	if status == nil {
		t.Fatal("status 缺失")
	}
	if v, ok := status["cachedRowsTotal"]; !ok {
		t.Errorf("list 路径 status 缺 cachedRowsTotal（primitive ⇒ 恒输出）")
	} else if v.(float64) != 0 {
		t.Errorf("cachedRowsTotal = %v, want 0", v)
	}
	if v, ok := status["staleThresholdMinutes"]; !ok {
		t.Errorf("list 路径 status 缺 staleThresholdMinutes（primitive ⇒ 恒输出）")
	} else if v.(float64) != 0 {
		t.Errorf("staleThresholdMinutes = %v, want 0", v)
	}
	if _, ok := status["synchronizeStatus"]; ok {
		t.Errorf("list 路径不该有 synchronizeStatus（上游 populate 不带）")
	}

	// spec 键序 = 上游 KuboardClusterSpec 声明序：description 在 importType 之前。
	di := strings.Index(raw, "\"description\"")
	ii := strings.Index(raw, "\"importType\"")
	if di < 0 || ii < 0 || di > ii {
		t.Errorf("spec 键序不对：description@%d importType@%d（上游声明序 description 在前）", di, ii)
	}
	if strings.Contains(raw, "importSecretInfo") {
		t.Errorf("spec 不该出现 importSecretInfo（上游 populate 不带敏感字段）")
	}
}

// TestClusterDetailPayloadSyncEnrichment 钉住 detail 路径的同步状态富化。
func TestClusterDetailPayloadSyncEnrichment(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	now := time.Now().Add(-2 * time.Hour)
	tasks := []db.TableClusterSyncTask{
		{
			ID:                    "t-success",
			ClusterID:             "c1",
			K8sAPIGroup:           "apps",
			K8sAPIVersion:         "apps/v1",
			K8sKind:               "Deployment",
			K8sResourceName:       "deployments",
			ObjectCount:           2,
			FullSyncStatus:        "success",
			FullSyncEndTime:       &now,
			ResourceVer:           7,
			IncrementalSyncStatus: strPtr("success"),
		},
		{
			ID:                    "t-failed",
			ClusterID:             "c1",
			K8sAPIGroup:           "batch",
			K8sAPIVersion:         "batch/v1",
			K8sKind:               "Job",
			K8sResourceName:       "jobs",
			ObjectCount:           0,
			FullSyncStatus:        "failed",
			IncrementalSyncStatus: strPtr("failed"),
		},
		{
			// API 发现任务：上游 SyncTaskRetrySelector 跳过它 ⇒ 不计入待重试。
			ID:              "t-discovery",
			ClusterID:       "c1",
			K8sAPIGroup:     "apiSyncTaskManger",
			K8sAPIVersion:   "apiSyncTaskManger",
			K8sKind:         "ApiSyncTaskManger",
			K8sResourceName: "",
			ObjectCount:     0,
			FullSyncStatus:  "created",
		},
	}
	// 缓存行：给 t-success 造 2 行。
	for i, uid := range []string{"uid-1", "uid-2"} {
		if err := s.DB.Create(&db.TableClusterSyncData{
			ID:                       fmt.Sprintf("d%d", i),
			ClusterID:                "c1",
			ClusterSyncTaskID:        "t-success",
			K8sUID:                   uid,
			K8sAPIGroup:              "apps",
			K8sAPIVersion:            "apps/v1",
			K8sKind:                  "Deployment",
			K8sResourceName:          "deployments",
			ClusterIDAndK8sNamespace: "c1",
			K8sName:                  fmt.Sprintf("dep-%d", i),
		}).Error; err != nil {
			t.Fatalf("造缓存行失败: %v", err)
		}
	}

	ctx := s.newSyncStatusContext("c1", tasks)
	raw, got := payloadJSON(t, clusterPayloadOrFail(t, s, clusterSyncStatusRow(), tasks, ctx))

	status, _ := got["status"].(map[string]any)
	if status == nil {
		t.Fatal("status 缺失")
	}
	if v, ok := status["cachedRowsTotal"]; !ok || v.(float64) != 2 {
		t.Errorf("cachedRowsTotal = %v（want 2）", v)
	}
	if _, ok := status["cachedRowsUpdatedAt"]; !ok {
		t.Errorf("detail 路径 status 缺 cachedRowsUpdatedAt（上游 ClusterService.java:411）")
	}
	if v, ok := status["staleThresholdMinutes"]; !ok || v.(float64) != 60 {
		t.Errorf("staleThresholdMinutes = %v（want 60，配置缺失回退）", v)
	}
	// failingResourceCount：failed 任务计 1（上游 countFailingResources）。
	if v, ok := status["failingResourceCount"]; !ok || v.(float64) != 1 {
		t.Errorf("failingResourceCount = %v（want 1）", v)
	}
	// pendingRetryCount：failed 计 1；API 发现任务跳过（上游 SyncTaskRetrySelector）。
	if v, ok := status["pendingRetryCount"]; !ok || v.(float64) != 1 {
		t.Errorf("pendingRetryCount = %v（want 1）", v)
	}

	syncList, ok := status["synchronizeStatus"].([]any)
	if !ok || len(syncList) != len(tasks) {
		t.Fatalf("synchronizeStatus = %v（want %d 项）", status["synchronizeStatus"], len(tasks))
	}
	first, _ := syncList[0].(map[string]any)
	if v, ok := first["cachedRows"]; !ok || v.(float64) != 2 {
		t.Errorf("任务级 cachedRows = %v（want 2）", v)
	}
	if _, ok := first["stale"]; !ok {
		t.Errorf("任务级缺 stale（上游 primitive ⇒ 恒输出）")
	}
	if _, ok := first["lastDataUpdateTime"]; !ok {
		t.Errorf("任务级缺 lastDataUpdateTime（上游 SyncFreshness）")
	}
	// 键序：cachedRows 在 resourceVersion 之后、stale 在其后。
	ri := strings.Index(raw, "\"resourceVersion\":7")
	cri := strings.Index(raw, "\"cachedRows\"")
	if ri < 0 || cri < 0 || ri > cri {
		t.Errorf("任务级键序不对：resourceVersion@%d cachedRows@%d", ri, cri)
	}
}

// TestClusterDetailPayloadEmptySyncStatus 钉住「无任务 ⇒ synchronizeStatus 是 []」。
//
// 上游 getClusterByUid 恒 setSynchronizeStatus（空列表也输出 []），
// 不是「字段不出现」。
func TestClusterDetailPayloadEmptySyncStatus(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	tasks := []db.TableClusterSyncTask{}
	raw, got := payloadJSON(t, clusterPayloadOrFail(t, s, clusterSyncStatusRow(), tasks, s.newSyncStatusContext("c1", tasks)))
	status, _ := got["status"].(map[string]any)
	v, ok := status["synchronizeStatus"]
	if !ok {
		t.Fatalf("detail 路径 status 缺 synchronizeStatus（上游恒输出 []）：%s", raw)
	}
	list, ok := v.([]any)
	if !ok || len(list) != 0 {
		t.Errorf("synchronizeStatus = %v（want []）", v)
	}
}

// TestSyncFreshness 钉住上游 SyncFreshness 三函数。
func TestSyncFreshness(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	// 明显无效的时间（epoch 毫秒 <= 1000000）。
	old := time.UnixMilli(999)
	ok1 := now.Add(-30 * time.Minute)

	task := &db.TableClusterSyncTask{FullSyncStatus: "success", FullSyncEndTime: &ok1}
	if got := syncLastSuccessEndTime(task); got == nil || !got.Equal(ok1) {
		t.Errorf("lastSuccessEndTime = %v, want %v", got, ok1)
	}
	// 全量未成功 ⇒ nil。
	task2 := &db.TableClusterSyncTask{FullSyncStatus: "failed", FullSyncEndTime: &ok1}
	if got := syncLastSuccessEndTime(task2); got != nil {
		t.Errorf("lastSuccessEndTime(failed) = %v, want nil", got)
	}
	// 无效时间 ⇒ nil。
	task3 := &db.TableClusterSyncTask{FullSyncStatus: "success", FullSyncEndTime: &old}
	if got := syncLastSuccessEndTime(task3); got != nil {
		t.Errorf("lastSuccessEndTime(无效时间) = %v, want nil", got)
	}

	// lastDataUpdateTime = later(full, incremental)，且不晚于 now。
	inc := now.Add(-10 * time.Minute)
	task4 := &db.TableClusterSyncTask{FullSyncStatus: "success", FullSyncEndTime: &ok1, IncrementalSyncEndTime: &inc}
	if got := syncLastDataUpdateTime(task4, now); got == nil || !got.Equal(inc) {
		t.Errorf("lastDataUpdateTime = %v, want %v", got, inc)
	}
	// 未来时间被压到 now。
	future := now.Add(time.Hour)
	task5 := &db.TableClusterSyncTask{FullSyncStatus: "success", FullSyncEndTime: &future}
	if got := syncLastDataUpdateTime(task5, now); got == nil || !got.Equal(now) {
		t.Errorf("lastDataUpdateTime(未来) = %v, want %v", got, now)
	}

	// isStale：超过阈值才算过期。
	if syncIsStale(&ok1, 60, now) {
		t.Errorf("30 分钟前的数据不该算 stale（阈值 60 分钟）")
	}
	if !syncIsStale(&ok1, 10, now) {
		t.Errorf("30 分钟前的数据在阈值 10 分钟下该算 stale")
	}
	if syncIsStale(nil, 10, now) {
		t.Errorf("无 lastDataUpdateTime ⇒ 不算 stale（上游 isStale）")
	}
}

// TestSyncTaskPendingRetry 钉住上游 SyncTaskRetrySelector.resolve 的判定分支。
func TestSyncTaskPendingRetry(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	old := now.Add(-30 * time.Minute)
	cases := []struct {
		name string
		task *db.TableClusterSyncTask
		want bool
	}{
		{"API 发现任务跳过", &db.TableClusterSyncTask{K8sAPIVersion: "apiSyncTaskManger", FullSyncStatus: "created"}, false},
		{"空资源名视为 API 发现任务", &db.TableClusterSyncTask{K8sAPIVersion: "apps/v1", K8sResourceName: " ", FullSyncStatus: "created"}, false},
		{"受限同步", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "success", SyncDegraded: 1}, true},
		{"全量失败", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "failed"}, true},
		{"从未成功", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "created"}, true},
		{"成功", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "success"}, false},
		{"processing 未超时", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "processing", FullSyncStartTime: &now}, false},
		{"processing 超时", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "processing", FullSyncStartTime: &old}, true},
		{"processing 无开始时间", &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "processing"}, true},
	}
	for _, c := range cases {
		if got := syncTaskPendingRetry(c.task, 5, 10, now); got != c.want {
			t.Errorf("%s：pendingRetry = %v, want %v", c.name, got, c.want)
		}
	}
	// 阈值 <= 0 ⇒ 不算超时（上游 isStalled 的 <=0 分支）。
	proc := &db.TableClusterSyncTask{K8sResourceName: "deployments", FullSyncStatus: "processing", FullSyncStartTime: &old}
	if syncTaskPendingRetry(proc, 0, 10, now) {
		t.Errorf("阈值 0 ⇒ 不该判为待重试")
	}
}

// clusterPayloadOrFail 调载荷构造器并把错误转成用例失败。
//
// 载荷构造器现在会返回 error（对齐上游 populateKuboardCluster 不吞异常 ⇒ 500），
// 但这几个用例只关心成功路径的字段形态。
func clusterPayloadOrFail(t *testing.T, s *Services, row *db.TableCluster, tasks []db.TableClusterSyncTask, ctx *syncStatusContext) any {
	t.Helper()
	payload, err := s.kubuddyClusterPayload(row, tasks, ctx)
	if err != nil {
		t.Fatalf("构造载荷失败: %v", err)
	}
	return payload
}
