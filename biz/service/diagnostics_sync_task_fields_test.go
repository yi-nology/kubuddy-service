package service

// 诊断页 clusters[].syncTasks[] 的字段补齐 —— 回归用例。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/model/KuboardDiagnosticsSyncTask.java:6-28
//     （字段声明序：id、apiGroup、resource、kind、syncType、fullSyncStatus、
//       fullSyncStartTime、fullSyncEndTime、incrementalSyncStatus、
//       incrementalSyncStartTime、incrementalSyncEndTime、incrementalSyncCycleCount、
//       objectCount、k8sResourceVersion、degraded、degradedSince、degradedReason、
//       lastFailureSyncType、lastFailureResponseCode、lastFailureAt、degradedInfo、failureInfo）
//   - cn/kuboard/diagnostics/DiagnosticsService.java:646-661
//     （setK8sResourceVersion / setDegraded(degradedInfo != null) /
//       degradedSince / degradedReason / lastFailure*）
//   - cn/kuboard/cluster/model/KuboardSyncDegradedInfoAdvisor.java:22-120
//     （受限同步的判据与 degradedInfo 的字段装配）
//
// ⚠️ 关键语义：
//   · k8sResourceVersion 可空 ⇒ NULL 时字段不出现（Jackson NON_NULL）；
//   · degraded 是布尔 ⇒ **恒出现**（false 也输出）；
//   · degradedSince / degradedReason / degradedInfo 只在受限同步时出现；
//   · lastFailure* 只在「最近一条失败日志」存在时出现。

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

var diagSyncTaskDBSeq atomic.Int64

func newDiagSyncTaskServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:diagsynctask_%d?mode=memory&cache=shared", diagSyncTaskDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(
		&db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncTaskLog{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Cfg: &config.Config{}, Conf: sysconf.New(d)}
}

func diagTaskJSON(t *testing.T, task *diagSyncTask) (string, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(serializeDiagSyncTask(task))
	if err != nil {
		t.Fatalf("渲染 syncTask 失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("解析 syncTask 失败: %v", err)
	}
	return string(raw), got
}

// TestDiagSyncTaskAlwaysHasResourceVersionAndDegraded 钉住两个「恒有」字段。
//
// 上游 setK8sResourceVersion 传的是可空 String ⇒ NULL 时字段不出现；
// setDegraded(degradedInfo != null) 传的是 boolean ⇒ 恒出现（false 也输出）。
func TestDiagSyncTaskAlwaysHasResourceVersionAndDegraded(t *testing.T) {
	raw, got := diagTaskJSON(t, &diagSyncTask{ID: "t1"})

	if _, ok := got["degraded"]; !ok {
		t.Fatalf("syncTask 缺 degraded 键（应恒出现）：%s", raw)
	}
	if got["degraded"] != false {
		t.Fatalf("degraded 应为 false，实际 %v", got["degraded"])
	}
	if _, ok := got["k8sResourceVersion"]; ok {
		t.Fatalf("k8sResourceVersion 为 NULL 时不应出现（对齐 Jackson NON_NULL）：%s", raw)
	}
}

// TestDiagSyncTaskResourceVersionOmittedWhenNull 有值时必须出现。
func TestDiagSyncTaskResourceVersionOmittedWhenNull(t *testing.T) {
	rv := "55656286"
	raw, got := diagTaskJSON(t, &diagSyncTask{ID: "t1", K8sResourceVersion: &rv})
	if got["k8sResourceVersion"] != rv {
		t.Fatalf("k8sResourceVersion 应为 %q，实际 %v：%s", rv, got["k8sResourceVersion"], raw)
	}
}

// TestDiagSyncTaskKeyOrder 钉住字段序 = 上游 DTO 声明序。
func TestDiagSyncTaskKeyOrder(t *testing.T) {
	rv := "123"
	reason := "handoff_expired"
	since := time.Now()
	typ := "incrementalSync"
	code := int32(410)
	inc := "processing"
	raw, _ := diagTaskJSON(t, &diagSyncTask{
		ID:                       "t1",
		FullSyncStartTime:        &since,
		FullSyncEndTime:          &since,
		IncrementalSyncStatus:    &inc,
		IncrementalSyncStartTime: &since,
		IncrementalSyncEndTime:   &since,
		K8sResourceVersion:       &rv,
		Degraded:                 true,
		DegradedSince:            &since,
		DegradedReason:           &reason,
		LastFailureSyncType:      &typ,
		LastFailureResponseCode:  &code,
		LastFailureAt:            &since,
	})

	want := []string{
		"id", "apiGroup", "resource", "kind", "syncType",
		"fullSyncStatus", "fullSyncStartTime", "fullSyncEndTime",
		"incrementalSyncStatus", "incrementalSyncStartTime", "incrementalSyncEndTime",
		"incrementalSyncCycleCount", "objectCount",
		"k8sResourceVersion", "degraded", "degradedSince", "degradedReason",
		"lastFailureSyncType", "lastFailureResponseCode", "lastFailureAt",
	}
	pos := 0
	for _, key := range want {
		idx := strings.Index(raw[pos:], "\""+key+"\":")
		if idx < 0 {
			t.Fatalf("syncTask JSON 里找不到键 %q 或顺序不对：%s", key, raw)
		}
		pos += idx
	}
}

// TestDiagSyncTaskDegradedOnlyWhenRestricted 钉住「非受限同步 ⇒ 无 degradedInfo」。
func TestDiagSyncTaskDegradedOnlyWhenRestricted(t *testing.T) {
	// sync_degraded = 0 ⇒ 非受限 ⇒ advisor 返回 null ⇒ 无 degradedInfo。
	info := diagSyncDegradedInfo(&db.TableClusterSyncTask{ID: "t1"}, 0)
	if info != nil {
		t.Fatalf("非受限同步时 degradedInfo 应为 nil，实际 %v", info)
	}

	// sync_degraded != 0 ⇒ 受限 ⇒ degradedInfo 非 nil 且 degraded=true。
	info = diagSyncDegradedInfo(&db.TableClusterSyncTask{ID: "t1", SyncDegraded: 1}, 0)
	if info == nil {
		t.Fatalf("受限同步时 degradedInfo 不应为 nil")
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("渲染 degradedInfo 失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("解析 degradedInfo 失败: %v", err)
	}
	if got["degraded"] != true {
		t.Fatalf("degradedInfo.degraded 应为 true，实际 %v", got["degraded"])
	}
	// advice 的第一条恒是 switchToNocache（上游 buildAdvices 的第一条）。
	advices, ok := got["advices"].([]any)
	if !ok || len(advices) == 0 {
		t.Fatalf("degradedInfo.advices 应非空：%s", raw)
	}
	first, _ := advices[0].(map[string]any)
	if first["code"] != "switchToNocache" {
		t.Fatalf("第一条 advice 应为 switchToNocache，实际 %v", first["code"])
	}
}

// TestDiagDegradedInfoFromEvidence 钉住受限同步证据 → degradedInfo 的装配。
func TestDiagDegradedInfoFromEvidence(t *testing.T) {
	reason := "fullsync_eta_exceeded"
	evidence := `{"criterion":"projected_eta","projectedMillis":600000,"cacheWindowMillis":300000,"etaRatio":10,"objectCount":1200,"throughputPerSecond":2.0,"fullSyncCount":3,"longestStableMillis":120000}`
	task := &db.TableClusterSyncTask{
		ID:                   "t1",
		K8sAPIGroup:          "apps",
		K8sResourceName:      "deployments",
		ObjectCount:          1200,
		SyncDegraded:         1,
		SyncDegradedReason:   &reason,
		SyncDegradedEvidence: &evidence,
	}
	info := diagSyncDegradedInfo(task, 0)
	if info == nil {
		t.Fatalf("受限同步时 degradedInfo 不应为 nil")
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("渲染 degradedInfo 失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("解析 degradedInfo 失败: %v", err)
	}
	if got["reason"] != reason {
		t.Fatalf("reason 应为 %q，实际 %v", reason, got["reason"])
	}
	if got["objectCount"] != float64(1200) {
		t.Fatalf("objectCount 应为 1200，实际 %v", got["objectCount"])
	}
	if got["fullSyncCount"] != float64(3) {
		t.Fatalf("fullSyncCount 应为 3，实际 %v", got["fullSyncCount"])
	}
	if got["longestStableMillis"] != float64(120000) {
		t.Fatalf("longestStableMillis 应为 120000，实际 %v", got["longestStableMillis"])
	}
	// cacheWindowSeconds：配置为 0 ⇒ 回落到证据里的 cacheWindowMillis（300000ms ⇒ 300s）。
	if got["cacheWindowSeconds"] != float64(300) {
		t.Fatalf("cacheWindowSeconds 应为 300，实际 %v", got["cacheWindowSeconds"])
	}
	// projectedMillis 来自证据（600000ms）。
	if got["projectedMillis"] != float64(600000) {
		t.Fatalf("projectedMillis 应为 600000，实际 %v", got["projectedMillis"])
	}
	// fullSyncMillis：无 lastFullSyncMillis ⇒ 回落 projectedMillis。
	if got["fullSyncMillis"] != float64(600000) {
		t.Fatalf("fullSyncMillis 应为 600000，实际 %v", got["fullSyncMillis"])
	}
	// fullSyncMinutes：600000ms ⇒ 10.0 分钟。
	if got["fullSyncMinutes"] != 10.0 {
		t.Fatalf("fullSyncMinutes 应为 10，实际 %v", got["fullSyncMinutes"])
	}
	// longestStableMinutes：120000ms ⇒ 2.0 分钟。
	if got["longestStableMinutes"] != 2.0 {
		t.Fatalf("longestStableMinutes 应为 2，实际 %v", got["longestStableMinutes"])
	}
	// 证据里有 throughputPerSecond=2.0 且 count>0 且 window>0 ⇒ 有 raiseDbCapacity。
	advices, _ := got["advices"].([]any)
	codes := []string{}
	for _, a := range advices {
		m, _ := a.(map[string]any)
		codes = append(codes, fmt.Sprint(m["code"]))
	}
	joined := strings.Join(codes, ",")
	if !strings.Contains(joined, "raiseDbCapacity") {
		t.Fatalf("advices 应含 raiseDbCapacity，实际 %v", codes)
	}
}

// TestDiagDegradedInfoCacheWindowFromConfig 配置优先于证据。
func TestDiagDegradedInfoCacheWindowFromConfig(t *testing.T) {
	evidence := `{"cacheWindowMillis":300000,"objectCount":10}`
	task := &db.TableClusterSyncTask{ID: "t1", SyncDegraded: 1, SyncDegradedEvidence: &evidence}
	info := diagSyncDegradedInfo(task, 600)
	raw, _ := json.Marshal(info)
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	if got["cacheWindowSeconds"] != float64(600) {
		t.Fatalf("cacheWindowSeconds 应取配置的 600，实际 %v", got["cacheWindowSeconds"])
	}
}

// TestDiagSyncTaskRowsOldTableWithoutDegradedColumn 钉住旧库（没有受限同步列）不炸。
//
// 上游旧库实体字段为 null ⇒ degraded=false；复刻端列不存在 ⇒ 同样按非受限处理。
func TestDiagSyncTaskRowsOldTableWithoutDegradedColumn(t *testing.T) {
	// 旧库场景：**不**迁移 db.TableClusterSyncTask（那会把受限同步四列建出来），
	// 手工建一张只有上游 install DDL 列的表。
	dsn := fmt.Sprintf("file:diagsynctaskold_%d?mode=memory&cache=shared", diagSyncTaskDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}, Conf: sysconf.New(d)}

	if err := d.Exec(`CREATE TABLE kb_cluster_sync_task (
		id varchar(128) NOT NULL,
		cluster_id varchar(36) NOT NULL,
		k8s_api_group varchar(128) NOT NULL,
		k8s_api_version varchar(512) NOT NULL,
		k8s_kind varchar(128) NOT NULL,
		k8s_resource_name varchar(128) NOT NULL,
		k8s_resource_version varchar(128),
		object_count bigint DEFAULT 0,
		full_sync_status varchar(36) NOT NULL,
		full_sync_start_time datetime,
		full_sync_end_time datetime,
		incremental_sync_status varchar(36),
		incremental_sync_start_time datetime,
		incremental_sync_end_time datetime,
		incremental_sync_cycle_count bigint DEFAULT 0,
		create_time datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (id)
	)`).Error; err != nil {
		t.Fatalf("建旧表失败: %v", err)
	}
	if err := d.Exec(`INSERT INTO kb_cluster_sync_task
		(id, cluster_id, k8s_api_group, k8s_api_version, k8s_kind, k8s_resource_name,
		 k8s_resource_version, object_count, full_sync_status)
		VALUES ('old1','c1','apps','v1','Deployment','deployments','999',7,'success')`).Error; err != nil {
		t.Fatalf("插旧表数据失败: %v", err)
	}

	// 探测：受限同步四列不在旧表 ⇒ 走基本列集。
	if s.diagTaskHasDegradedColumns() {
		t.Fatalf("旧表不应含受限同步四列")
	}

	// 旧库查询不应报错（模拟旧库降级路径）。
	rows, err := s.diagSyncTaskRows()
	if err != nil {
		t.Fatalf("旧库任务查询失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("旧库查询应返回 1 行，实际 %d", len(rows))
	}
	if rows[0].K8sResourceVersion == nil || *rows[0].K8sResourceVersion != "999" {
		t.Fatalf("旧库查询应取到 k8s_resource_version，实际 %v", rows[0].K8sResourceVersion)
	}
	// 旧库没有受限同步列 ⇒ 非受限 ⇒ degradedInfo 为 nil。
	if info := diagSyncDegradedInfo(&rows[0], 0); info != nil {
		t.Fatalf("旧库场景 degradedInfo 应为 nil，实际 %v", info)
	}
	// 旧库场景序列化也不该缺 degraded 键。
	_, got := diagTaskJSON(t, &diagSyncTask{ID: rows[0].ID, Degraded: false})
	if _, ok := got["degraded"]; !ok {
		t.Fatalf("旧库场景 syncTask 仍应含 degraded 键")
	}
}

// TestDiagSyncTaskRowsNewTableWithDegradedColumn 钉住新库（有受限同步四列）能读到受限同步数据。
//
// 与上面的旧库用例互为对照：列齐全 ⇒ 读全列 ⇒ 受限同步信息可装配；
// 列缺失（旧库）⇒ 回落基本列集 ⇒ 按非受限处理。
func TestDiagSyncTaskRowsNewTableWithDegradedColumn(t *testing.T) {
	s := newDiagSyncTaskServices(t)
	if !s.diagTaskHasDegradedColumns() {
		t.Fatalf("新库应含受限同步四列")
	}

	rv := "777"
	reason := "handoff_expired"
	evidence := `{"objectCount":12,"cacheWindowMillis":300000}`
	if err := s.DB.Create(&db.TableClusterSyncTask{
		ID:                   "new1",
		ClusterID:            "c1",
		K8sAPIGroup:          "apps",
		K8sAPIVersion:        "v1",
		K8sKind:              "Deployment",
		K8sResourceName:      "deployments",
		K8sResourceVersion:   &rv,
		ObjectCount:          12,
		FullSyncStatus:       "success",
		SyncDegraded:         1,
		SyncDegradedReason:   &reason,
		SyncDegradedEvidence: &evidence,
	}).Error; err != nil {
		t.Fatalf("插入新表数据失败: %v", err)
	}

	rows, err := s.diagSyncTaskRows()
	if err != nil {
		t.Fatalf("新库任务查询失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("新库查询应返回 1 行，实际 %d", len(rows))
	}
	if rows[0].K8sResourceVersion == nil || *rows[0].K8sResourceVersion != rv {
		t.Fatalf("新库查询应取到 k8s_resource_version=%s，实际 %v", rv, rows[0].K8sResourceVersion)
	}
	if rows[0].SyncDegraded != 1 {
		t.Fatalf("新库查询应取到 sync_degraded=1，实际 %d", rows[0].SyncDegraded)
	}
	if rows[0].SyncDegradedReason == nil || *rows[0].SyncDegradedReason != reason {
		t.Fatalf("新库查询应取到 sync_degraded_reason=%s，实际 %v", reason, rows[0].SyncDegradedReason)
	}
	// 受限同步 ⇒ advisor 能装配出 degradedInfo。
	if info := diagSyncDegradedInfo(&rows[0], 0); info == nil {
		t.Fatalf("受限同步时 degradedInfo 不应为 nil")
	}
}
