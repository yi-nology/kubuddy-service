package service

// ClusterController.restartFullSync 的 scope 分派回归（ISSUE-121 第 2 条）。
//
// 上游真相源：
//   ClusterController.java:186-204（scope/taskIds 都是 @RequestParam + scope 分派）
//   KuboardClusterRestartScopeEnum.java:12-21（规范化：trim + 去 "-"/"_" + 小写）
//   ClusterService.java:661-693（restartFailed）、:696-751（restartSelected）、
//   :754-793（restartAll）、:795-812（detachTargets）、:820-877（listResourceTasks/rebuildTasks）
//   task/SyncTaskRetrySelector.java:15-70（重试判据）
//   task/ClusterSyncTaskFactory.java:14-38（重建口径）
//
// 决定性实测（10.10.10.20:30896，2026-12-02/04）：
//   无 scope 参数 ⇒ 200 {"scope":"retryFailed",…,"nothingToDo":true}
//   scope=all    ⇒ 500 Cannot invoke "…ClusterEntity.setImportStatus(…)" because "cluster" is null
//   scope=selected 无 taskIds ⇒ 400 scope=selected 时必须提供 taskIds
//   scope=selected&taskIds=abc,def ⇒ 200 skippedReasons{abc:notFound,def:notFound}
//   scope=bogus  ⇒ 400 不支持的 scope：bogus（可选 retryFailed / selected / all）

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// restartEnvelope 解析 KuboardResponse，返回 status + message + data **原文**
// （data 用 RawMessage 保留键序：本组用例要顺带钉住 Jackson 的字段声明序）。
func restartEnvelope(t *testing.T, c *app.RequestContext) (int, string, string) {
	t.Helper()
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("响应不是信封 JSON: %v (body=%s)", err, c.Response.Body())
	}
	return c.Response.StatusCode(), env.Message, string(env.Data)
}

// restartResultData 是 KuboardClusterRestartResult 的解码形态（顺序无关比较用）。
type restartResultData struct {
	Scope            string            `json:"scope"`
	RequestedCount   int               `json:"requestedCount"`
	RetriedResources []string          `json:"retriedResources"`
	SkippedResources []string          `json:"skippedResources"`
	RetriedCount     int               `json:"retriedCount"`
	SkippedCount     int               `json:"skippedCount"`
	SkippedReasons   map[string]string `json:"skippedReasons"`
	NothingToDo      bool              `json:"nothingToDo"`
}

func decodeRestartData(t *testing.T, raw string) restartResultData {
	t.Helper()
	var got restartResultData
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("data 不是重启结果 JSON: %v (data=%s)", err, raw)
	}
	return got
}

// TestClusterRestartScopeParse 钉住 KuboardClusterRestartScopeEnum.parse 的规范化口径。
func TestClusterRestartScopeParse(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "retryFailed"},
		{"   ", "retryFailed"},
		{"retryFailed", "retryFailed"},
		{"retry-failed", "retryFailed"},
		{"retry_failed", "retryFailed"},
		{"RETRY_FAILED", "retryFailed"},
		{"selected", "selected"},
		{" SELECTED ", "selected"},
		{"all", "all"},
		{"ALL", "all"},
		{"bogus", ""},
		{"retry", ""},
	}
	for _, tc := range cases {
		if got := clusterRestartScopeParse(tc.in); got != tc.want {
			t.Errorf("clusterRestartScopeParse(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestClusterRestartRetryFailedNothingToDo 钉住默认口径（无 scope 参数）：
// 不存在的集群也必须是 200 + nothingToDo（retryFailed 不触碰 cluster 实体）。
// 同时钉住**键序**与空集合渲染（[] / {} 而不是 null）。
func TestClusterRestartRetryFailedNothingToDo(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/zzz999/restart-full-sync")
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: "zzz999"})

	status, msg, data := restartEnvelope(t, c)
	if status != http.StatusOK || msg != "" {
		t.Fatalf("status=%d message=%q, want 200 + 无 message (body=%s)", status, msg, c.Response.Body())
	}
	want := `{"scope":"retryFailed","requestedCount":0,"retriedResources":[],"skippedResources":[],"retriedCount":0,"skippedCount":0,"skippedReasons":{},"nothingToDo":true}`
	if data != want {
		t.Fatalf("data =\n%s\nwant =\n%s", data, want)
	}
}

// TestClusterRestartRetryFailedRebuilds 钉住 retryFailed 的重建口径：
// 只重试需要重试的行（failed / created / stalled / 受限），健康行保持原样，
// 重建行按 ClusterSyncTaskFactory.rebuild 落库。
func TestClusterRestartRetryFailedRebuilds(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	uid := "uidrf01"
	now := time.Now()
	rows := []db.TableClusterSyncTask{
		{ID: uid + "_v1_pods", ClusterID: uid, K8sAPIGroup: "", K8sAPIVersion: "v1",
			K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "failed", CreateTime: now},
		{ID: uid + "_v1_nodes", ClusterID: uid, K8sAPIGroup: "", K8sAPIVersion: "v1",
			K8sKind: "Node", K8sResourceName: "nodes", FullSyncStatus: "success", CreateTime: now},
	}
	for i := range rows {
		if err := s.DB.Create(&rows[i]).Error; err != nil {
			t.Fatalf("插入任务失败: %v", err)
		}
	}

	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/"+uid+"/restart-full-sync")
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: uid})

	status, msg, data := restartEnvelope(t, c)
	if status != http.StatusOK || msg != "" {
		t.Fatalf("status=%d message=%q (body=%s)", status, msg, c.Response.Body())
	}
	got := decodeRestartData(t, data)
	if got.Scope != "retryFailed" || got.RetriedCount != 1 || got.SkippedCount != 1 || got.NothingToDo {
		t.Fatalf("计数不符: %+v", got)
	}
	if len(got.RetriedResources) != 1 || got.RetriedResources[0] != "pods" {
		t.Fatalf("retriedResources = %v, want [pods]", got.RetriedResources)
	}
	if len(got.SkippedResources) != 1 || got.SkippedResources[0] != "nodes" {
		t.Fatalf("skippedResources = %v, want [nodes]", got.SkippedResources)
	}

	var rebuilt db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", uid+"_v1_pods").First(&rebuilt).Error; err != nil {
		t.Fatalf("重建行不存在: %v", err)
	}
	if rebuilt.FullSyncStatus != "created" {
		t.Fatalf("重建行 full_sync_status = %q, want created", rebuilt.FullSyncStatus)
	}
	if rebuilt.FullSyncStartTime == nil {
		t.Fatal("重建行 full_sync_start_time 为空")
	}
	if rebuilt.ObjectCount != 0 || rebuilt.FullSyncEndTime != nil || rebuilt.IncrementalSyncStatus != nil {
		t.Fatalf("重建行其余列未置空: %+v", rebuilt)
	}
	var healthy db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", uid+"_v1_nodes").First(&healthy).Error; err != nil {
		t.Fatalf("健康行被删掉: %v", err)
	}
	if healthy.FullSyncStatus != "success" {
		t.Fatalf("健康行被改动: full_sync_status = %q", healthy.FullSyncStatus)
	}
}

// TestClusterRestartSelectedSkipReasons 钉住 selected 的两类跳过原因：
// 未知 id ⇒ notFound；API 发现伪任务 ⇒ apiDiscovery（skippedResources 放资源名，
// 资源名为空时回落到 taskId）。
func TestClusterRestartSelectedSkipReasons(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	uid := "uidsel01"
	now := time.Now()
	rows := []db.TableClusterSyncTask{
		{ID: "t1", ClusterID: uid, K8sAPIGroup: "apps", K8sAPIVersion: "v1",
			K8sKind: "Deployment", K8sResourceName: "deployments", FullSyncStatus: "success", CreateTime: now},
		{ID: uid, ClusterID: uid, K8sAPIGroup: "apiSyncTaskManger", K8sAPIVersion: "apiSyncTaskManger",
			K8sKind: "ApiSyncTaskManger", K8sResourceName: "", FullSyncStatus: "created", CreateTime: now},
	}
	for i := range rows {
		if err := s.DB.Create(&rows[i]).Error; err != nil {
			t.Fatalf("插入任务失败: %v", err)
		}
	}

	// ① 逗号分隔：一个存在的健康行 + 一个不存在的 id（健康行也允许被显式重试）
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/"+uid+
		"/restart-full-sync?scope=selected&taskIds=t1,abc")
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: uid})
	status, msg, data := restartEnvelope(t, c)
	if status != http.StatusOK || msg != "" {
		t.Fatalf("① status=%d message=%q (body=%s)", status, msg, c.Response.Body())
	}
	got := decodeRestartData(t, data)
	if got.Scope != "selected" || got.RequestedCount != 2 || got.RetriedCount != 1 ||
		got.SkippedCount != 1 || got.NothingToDo {
		t.Fatalf("① 计数不符: %+v", got)
	}
	if got.SkippedReasons["abc"] != "notFound" {
		t.Fatalf("① skippedReasons = %v, want abc:notFound", got.SkippedReasons)
	}

	// ② 只指定 API 发现伪任务 ⇒ 全部跳过 + nothingToDo
	c = newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/"+uid+
		"/restart-full-sync?scope=selected&taskIds="+uid)
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: uid})
	status, msg, data = restartEnvelope(t, c)
	if status != http.StatusOK || msg != "" {
		t.Fatalf("② status=%d message=%q (body=%s)", status, msg, c.Response.Body())
	}
	got = decodeRestartData(t, data)
	if !got.NothingToDo || got.RetriedCount != 0 || got.SkippedCount != 1 {
		t.Fatalf("② 计数不符: %+v", got)
	}
	if got.SkippedReasons[uid] != "apiDiscovery" {
		t.Fatalf("② skippedReasons = %v, want %s:apiDiscovery", got.SkippedReasons, uid)
	}
	if len(got.SkippedResources) != 1 || got.SkippedResources[0] != uid {
		t.Fatalf("② skippedResources = %v, want [%s]（资源名为空回落 taskId）", got.SkippedResources, uid)
	}
}

// TestClusterRestartBadRequest 钉住三条 400 文案（逐字，含客户端原值）。
func TestClusterRestartBadRequest(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	cases := []struct{ uri, want string }{
		{"/restart-full-sync?scope=selected", "scope=selected 时必须提供 taskIds"},
		{"/restart-full-sync?scope=selected&taskIds=", "scope=selected 时必须提供 taskIds"},
		{"/restart-full-sync?scope=selected&taskIds=+,+", "scope=selected 时必须提供 taskIds"},
		{"/restart-full-sync?scope=bogus", "不支持的 scope：bogus（可选 retryFailed / selected / all）"},
	}
	for _, tc := range cases {
		c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/uidbad1"+tc.uri)
		s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: "uidbad1"})
		status, msg, _ := restartEnvelope(t, c)
		if status != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400 (body=%s)", tc.uri, status, c.Response.Body())
		}
		if msg != tc.want {
			t.Fatalf("%s message=%q, want %q", tc.uri, msg, tc.want)
		}
	}
}

// TestClusterRestartAllMissingCluster 钉住 scope=all 的 500 NPE 文案（集群不存在）。
func TestClusterRestartAllMissingCluster(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/zzz999/restart-full-sync?scope=all")
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: "zzz999"})
	status, msg, _ := restartEnvelope(t, c)
	if status != http.StatusInternalServerError {
		t.Fatalf("status=%d, want 500 (body=%s)", status, c.Response.Body())
	}
	if msg != clusterRestartNPEImportStatus {
		t.Fatalf("message=%q want %q", msg, clusterRestartNPEImportStatus)
	}
}

// TestClusterRestartAllRebuilds 钉住 scope=all 的旧语义：
// retriedResources 取**删除前**的资源名列表，资源行被删掉，集群回到 importing，
// apiSyncTaskManger 伪任务被重置。
func TestClusterRestartAllRebuilds(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	uid := "uidall01"
	now := time.Now()
	if err := s.DB.Create(&db.TableCluster{
		ID: uid, Name: "all-cluster", ImportType: "kubeconfig",
		ImportSecretInfo: "x", APIServerURL: "https://127.0.0.1", CreateTime: now, UpdateTime: now,
	}).Error; err != nil {
		t.Fatalf("插入集群失败: %v", err)
	}
	rows := []db.TableClusterSyncTask{
		{ID: uid + "_v1_pods", ClusterID: uid, K8sAPIGroup: "", K8sAPIVersion: "v1",
			K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "success", CreateTime: now},
		{ID: uid, ClusterID: uid, K8sAPIGroup: "apiSyncTaskManger", K8sAPIVersion: "apiSyncTaskManger",
			K8sKind: "ApiSyncTaskManger", K8sResourceName: "", FullSyncStatus: "success",
			FullSyncEndTime: &now, CreateTime: now},
	}
	for i := range rows {
		if err := s.DB.Create(&rows[i]).Error; err != nil {
			t.Fatalf("插入任务失败: %v", err)
		}
	}

	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/"+uid+"/restart-full-sync?scope=all")
	s.restartFullSync(context.Background(), c, &cluster.ClusterControllerRestartFullSyncReq{UID: uid})

	statusCode, msg, data := restartEnvelope(t, c)
	if statusCode != http.StatusOK || msg != "" {
		t.Fatalf("status=%d message=%q (body=%s)", statusCode, msg, c.Response.Body())
	}
	got := decodeRestartData(t, data)
	if got.Scope != "all" || got.RetriedCount != 1 || got.NothingToDo {
		t.Fatalf("计数不符: %+v", got)
	}
	if len(got.RetriedResources) != 1 || got.RetriedResources[0] != "pods" {
		t.Fatalf("retriedResources = %v, want [pods]", got.RetriedResources)
	}

	var gone db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", uid+"_v1_pods").First(&gone).Error; err == nil {
		t.Fatal("资源任务行未被删除")
	}
	var manager db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", uid).First(&manager).Error; err != nil {
		t.Fatalf("apiSyncTaskManger 行不存在: %v", err)
	}
	if manager.FullSyncStatus != "created" {
		t.Fatalf("apiSyncTaskManger 未重置: full_sync_status = %q", manager.FullSyncStatus)
	}
	var row db.TableCluster
	if err := s.DB.Where("id = ?", uid).First(&row).Error; err != nil {
		t.Fatalf("集群行不存在: %v", err)
	}
	if row.ImportStatus == nil || *row.ImportStatus != "importing" {
		t.Fatalf("import_status = %v, want importing", row.ImportStatus)
	}
}
