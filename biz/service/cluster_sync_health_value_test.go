package service

// #741 滚动发布进行中的工作负载计为异常并置顶 —— 规则与排序的回归测试。
//
// 真相源：原版 v4.3.7.3 实测（30895 上 1510 条 Deployment 样本 0 偏差）：
//   · healthValue 新增取值 2 = 滚动发布进行中；
//   · abnormalWorkloadFirst：health_value 非 0（1 与 2 同组）打头，组内按 orderBy；
//   · onlyAbnormal=true 仍只筛 health_value = 1（实测不含 2，别改成 > 0）。

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func depObj(spec map[string]any, status map[string]any) map[string]any {
	obj := map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
	}
	if spec != nil {
		obj["spec"] = spec
	}
	if status != nil {
		obj["status"] = status
	}
	return obj
}

func cond(typ, status, reason string) map[string]any {
	return map[string]any{"type": typ, "status": status, "reason": reason}
}

// TestMcpHealthValueDeploymentRolling 钉住 Deployment 的 0 / 1 / 2 三档口径。
func TestMcpHealthValueDeploymentRolling(t *testing.T) {
	cases := []struct {
		name string
		obj  map[string]any
		want int
	}{
		{
			"status 缺失 → 0",
			depObj(map[string]any{"replicas": int64(1)}, nil),
			0,
		},
		{
			"paused → 0",
			depObj(
				map[string]any{"replicas": int64(1), "paused": true},
				map[string]any{"availableReplicas": int64(0), "conditions": []any{cond("Progressing", "False", "DeploymentPaused")}},
			),
			0,
		},
		{
			"spec.replicas 缺省按 1；就绪 1 → 0",
			depObj(
				map[string]any{},
				map[string]any{"availableReplicas": int64(1), "conditions": []any{cond("Progressing", "True", "NewReplicaSetAvailable")}},
			),
			0,
		},
		{
			"spec.replicas = 0（缩容到 0）→ 0",
			depObj(
				map[string]any{"replicas": int64(0)},
				map[string]any{"availableReplicas": int64(0), "conditions": []any{cond("Progressing", "True", "NewReplicaSetAvailable")}},
			),
			0,
		},
		{
			"Progressing=False（滚动失败）→ 1",
			depObj(
				map[string]any{"replicas": int64(2)},
				map[string]any{"availableReplicas": int64(2), "conditions": []any{cond("Progressing", "False", "ProgressDeadlineExceeded")}},
			),
			1,
		},
		{
			"Available=False → 1",
			depObj(
				map[string]any{"replicas": int64(1)},
				map[string]any{"availableReplicas": int64(1), "conditions": []any{cond("Available", "False", "MinimumReplicasUnavailable")}},
			),
			1,
		},
		{
			"可用数不足 → 1",
			depObj(
				map[string]any{"replicas": int64(2)},
				map[string]any{"availableReplicas": int64(1), "conditions": []any{cond("Progressing", "True", "ReplicaSetUpdated")}},
			),
			1,
		},
		{
			"Progressing=True + ReplicaSetUpdated 且可用数足 → 2（滚动进行中）",
			depObj(
				map[string]any{"replicas": int64(1)},
				map[string]any{"availableReplicas": int64(1), "conditions": []any{cond("Progressing", "True", "ReplicaSetUpdated")}},
			),
			2,
		},
		{
			"Progressing=True 但 reason 已是 NewReplicaSetAvailable → 0（滚动完成）",
			depObj(
				map[string]any{"replicas": int64(1)},
				map[string]any{"availableReplicas": int64(1), "conditions": []any{cond("Progressing", "True", "NewReplicaSetAvailable")}},
			),
			0,
		},
	}
	for _, tc := range cases {
		if got := mcpHealthValue("Deployment", tc.obj); got != tc.want {
			t.Errorf("%s: healthValue = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestMcpHealthValueOtherWorkloadsUnchanged 钉住 StatefulSet / DaemonSet 仍只出 0 / 1
// （原版实测 STS / DS 样本未见 2，别把 Deployment 的 2 扩散过去）。
func TestMcpHealthValueOtherWorkloadsUnchanged(t *testing.T) {
	sts := map[string]any{
		"kind":   "StatefulSet",
		"spec":   map[string]any{"replicas": int64(2)},
		"status": map[string]any{"readyReplicas": int64(2), "conditions": []any{cond("Progressing", "True", "ReplicaSetUpdated")}},
	}
	if got := mcpHealthValue("StatefulSet", sts); got != 0 {
		t.Errorf("StatefulSet 就绪充足 ⇒ 0，got %d", got)
	}
	ds := map[string]any{
		"kind":   "DaemonSet",
		"status": map[string]any{"desiredNumberScheduled": int64(3), "numberReady": int64(3)},
	}
	if got := mcpHealthValue("DaemonSet", ds); got != 0 {
		t.Errorf("DaemonSet 就绪充足 ⇒ 0，got %d", got)
	}
}

// TestAbnormalWorkloadFirstGroupsHealthValue1And2 钉住排序与 onlyAbnormal 的口径：
//
//   - abnormalWorkloadFirst 时 health_value 非 0（1 与 2 一组）排在前面，组内按 name；
//   - onlyAbnormal=true 只返回 health_value = 1（2 不算）。
func TestAbnormalWorkloadFirstGroupsHealthValue1And2(t *testing.T) {
	dsn := fmt.Sprintf("file:health741_%d?mode=memory&cache=shared", scopeDBSeq.Add(1))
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
	if err := d.Create(&db.TableCluster{ID: "c1", Name: "c1", CacheHealthStatus: &ready, CreateTime: now}).Error; err != nil {
		t.Fatalf("建集群失败: %v", err)
	}

	save := func(name string, hv int32) {
		t.Helper()
		obj := map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"uid": "uid-" + name, "name": name, "namespace": "ns-a"},
			"spec":       map[string]any{"replicas": int64(1)},
			"status": map[string]any{
				"availableReplicas": int64(1),
				"conditions":        []any{cond("Progressing", "True", "ReplicaSetUpdated")},
			},
		}
		raw, _ := json.Marshal(obj)
		row := &db.TableCluster{ID: "c1", Name: "c1"}
		if _, err := s.saveSyncDataItemObj(raw, obj, row, "task-dep", "deployments", "apps/v1", "Deployment"); err != nil {
			t.Fatalf("写入 %s 缓存失败: %v", name, err)
		}
		// 直接压 health_value，避免用例依赖真实 k8s 状态机。
		if err := d.Model(&db.TableClusterSyncData{}).
			Where("k8s_uid = ?", "uid-"+name).Update("health_value", hv).Error; err != nil {
			t.Fatalf("改写 health_value 失败: %v", err)
		}
	}
	save("a-normal", 0)
	save("b-rolling-2", 2)
	save("c-broken-1", 1)
	save("d-normal2", 0)

	q := K8sObjectQuery{
		ApiGroup: "apps", Resource: "deployments",
		OrderBy: "name", SortOrder: "asc",
		AbnormalWorkloadFirst: true,
		PageNum:               1, PageSize: 10,
	}
	res, err := s.ListK8sObjectsCore(q)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	names := make([]string, 0, len(res.List))
	for _, it := range res.List {
		names = append(names, it.ID)
	}
	want := []string{"c1/uid-b-rolling-2", "c1/uid-c-broken-1", "c1/uid-a-normal", "c1/uid-d-normal2"}
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Fatalf("异常优先排序 = %v, want %v", names, want)
	}

	q.OnlyAbnormal = true
	res2, err := s.ListK8sObjectsCore(q)
	if err != nil {
		t.Fatalf("onlyAbnormal 查询失败: %v", err)
	}
	if len(res2.List) != 1 || res2.List[0].ID != "c1/uid-c-broken-1" {
		t.Fatalf("onlyAbnormal 应只含 health_value = 1 的 c-broken-1，got %d 行", len(res2.List))
	}
}
