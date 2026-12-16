package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------------------------------------------------------------------------
// ISSUE-166：落库对象内容的重建口径
//
// 上游真相源：ClusterCacheItem.data 是 Jackson 绑定的 Map<String,Object>，
// 顶层与 metadata 走 HashMap（桶序），嵌套结构原样透传 apiserver 的键序，
// 且 default-property-inclusion = NON_NULL（null 字段不输出）。
// 43 双侧实测判据（/tmp/cache_orig.json、/tmp/cache_ours.json）：
//   · 原版 Pod 顶层 metadata→apiVersion→spec→kind→status，我们曾是字母序；
//   · 原版 spec 键序与 apiserver 完全一致（含 containers[0] 等深层）；
//   · 原版缓存里 managedFields 与 ":null" 都是 0 次。
// ---------------------------------------------------------------------------

const issue166PodItem = `{
  "metadata": {
    "name": "kb-browser",
    "namespace": "kuboard",
    "uid": "b31188ba-0170-49bf-b56c-dda7e061553e",
    "resourceVersion": "54439599",
    "creationTimestamp": "2026-11-23T06:50:21Z",
    "labels": {"app": "kb-browser"},
    "annotations": {"cni.projectcalico.org/podIP": "10.42.0.9"},
    "managedFields": [{"manager": "kubelet", "operation": "Update"}]
  },
  "spec": {
    "volumes": [{"name": "kube-api-access", "projected": {"sources": []}}],
    "containers": [{"name": "kb-browser", "image": "nginx:1.25",
      "resources": {}, "terminationMessagePath": "/dev/termination-log"}],
    "restartPolicy": "Always",
    "dnsPolicy": "ClusterFirst",
    "nodeName": "ubuntu-2404-k3s-master01",
    "serviceAccountName": "default",
    "priority": 0
  },
  "status": {
    "phase": "Running",
    "conditions": [{"lastProbeTime": null, "lastTransitionTime": "2026-11-23T16:50:24Z",
      "status": "False", "type": "PodReadyToStartContainers"}],
    "qosClass": "BestEffort"
  }
}`

// orderedKeysAt 解出 JSON 对象某条路径下的键序（保序解码，不受字母序影响）。
func orderedKeysAt(t *testing.T, body []byte, path ...string) []string {
	t.Helper()
	decoded, err := decodeJSONPreserveOrder(body)
	if err != nil {
		t.Fatalf("解析输出失败: %v (%s)", err, body)
	}
	cur := decoded
	for _, seg := range path {
		m, ok := cur.(*orderedmap.Map)
		if !ok {
			t.Fatalf("路径 %v 处不是对象: %T", path, cur)
		}
		v, ok := m.Get(seg)
		if !ok {
			t.Fatalf("路径 %v 缺少键 %q", path, seg)
		}
		cur = v
	}
	m, ok := cur.(*orderedmap.Map)
	if !ok {
		t.Fatalf("路径 %v 处不是对象: %T", path, cur)
	}
	return m.Keys()
}

// TestClusterObjectContentKeyOrder 钉住顶层/metadata 的桶序与嵌套原序。
func TestClusterObjectContentKeyOrder(t *testing.T) {
	got, err := clusterObjectContent([]byte(issue166PodItem), "Pod", "v1")
	if err != nil {
		t.Fatalf("重建对象内容失败: %v", err)
	}
	text := string(got)

	// 顶层：桶序 = metadata, apiVersion, spec, kind, status（43 实测原版）。
	wantTop := []string{"metadata", "apiVersion", "spec", "kind", "status"}
	if keys := orderedKeysAt(t, got); strings.Join(keys, ",") != strings.Join(wantTop, ",") {
		t.Fatalf("顶层键序 = %v, want %v", keys, wantTop)
	}
	// metadata：桶序，且 managedFields 必须被删掉。
	wantMeta := []string{"uid", "resourceVersion", "name", "namespace",
		"creationTimestamp", "annotations", "labels"}
	if keys := orderedKeysAt(t, got, "metadata"); strings.Join(keys, ",") != strings.Join(wantMeta, ",") {
		t.Fatalf("metadata 键序 = %v, want %v", keys, wantMeta)
	}
	if strings.Contains(text, "managedFields") {
		t.Fatalf("输出里仍有 managedFields: %s", text)
	}
	// 嵌套：spec / containers 保留 apiserver 原序（不许被重排）。
	wantSpec := []string{"volumes", "containers", "restartPolicy", "dnsPolicy",
		"nodeName", "serviceAccountName", "priority"}
	if keys := orderedKeysAt(t, got, "spec"); strings.Join(keys, ",") != strings.Join(wantSpec, ",") {
		t.Fatalf("spec 键序 = %v, want %v（apiserver 原序）", keys, wantSpec)
	}
	wantContainer := []string{"name", "image", "resources", "terminationMessagePath"}
	decoded, err := decodeJSONPreserveOrder(got)
	if err != nil {
		t.Fatalf("解析输出失败: %v", err)
	}
	spec, _ := decoded.(*orderedmap.Map).Get("spec")
	containers, _ := spec.(*orderedmap.Map).Get("containers")
	arr, ok := containers.([]any)
	if !ok || len(arr) == 0 {
		t.Fatalf("spec.containers 不是数组: %T", containers)
	}
	c0, ok := arr[0].(*orderedmap.Map)
	if !ok {
		t.Fatalf("containers[0] 不是对象: %T", arr[0])
	}
	if strings.Join(c0.Keys(), ",") != strings.Join(wantContainer, ",") {
		t.Fatalf("containers[0] 键序 = %v, want %v", c0.Keys(), wantContainer)
	}
	// NON_NULL：值为 null 的字段不输出（apiserver 的 lastProbeTime:null）。
	if strings.Contains(text, `"lastProbeTime"`) {
		t.Fatalf("值为 null 的字段应被丢弃: %s", text)
	}
}

// TestClusterObjectContentAddedKindAPIVersion 钉住 kind/apiVersion 由任务元数据补齐。
func TestClusterObjectContentAddedKindAPIVersion(t *testing.T) {
	item := `{"metadata":{"name":"cm","namespace":"default","uid":"u1"},"data":{"a":"1"}}`
	got, err := clusterObjectContent([]byte(item), "ConfigMap", "v1")
	if err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	// 原版 ConfigMap 实测序：metadata, apiVersion, data, kind。
	want := []string{"metadata", "apiVersion", "data", "kind"}
	if keys := orderedKeysAt(t, got); strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("ConfigMap 顶层键序 = %v, want %v（%s）", keys, want, got)
	}
}

// TestClusterObjectContentRejectsBadInput 非法输入返回错误（调用方回退旧路径）。
func TestClusterObjectContentRejectsBadInput(t *testing.T) {
	if _, err := clusterObjectContent([]byte(`[1,2]`), "Pod", "v1"); err == nil {
		t.Fatal("数组输入应报错")
	}
	if _, err := clusterObjectContent([]byte(`{oops`), "Pod", "v1"); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

// TestToClusterCacheItemKeepsDataKeyOrder 钉住 REST 输出的 data 键序不乱
// （encoding/json 对 map 会按字母序排键 ⇒ data 必须是保序结构）。
func TestToClusterCacheItemKeepsDataKeyOrder(t *testing.T) {
	contentBytes, err := clusterObjectContent([]byte(issue166PodItem), "Pod", "v1")
	if err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	content := string(contentBytes)
	row := &db.TableClusterSyncData{ClusterID: "c1", K8sObjectContent: &content}
	item := toClusterCacheItem(row, map[string]string{"c1": "k3s43"})

	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(item); err != nil {
		t.Fatalf("序列化 DTO 失败: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "managedFields") {
		t.Fatalf("DTO 输出含 managedFields: %s", out)
	}
	// data 的第一个键必须是顶层桶序的首键 metadata，而不是字母序的 apiVersion。
	if !strings.Contains(out, `"data":{"metadata":{`) {
		t.Fatalf("data 键序被 encoding/json 字母序化: %s", out)
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(out), &probe); err != nil {
		t.Fatalf("DTO 输出不是合法 JSON: %v (%s)", err, out)
	}
}

// TestClusterObjectContentHashMapIterationOrder 钉住 ISSUE-170 的键序口径：
// 同桶内是**插入序**（apiserver 原始字段序），不是规范字段序。
func TestClusterObjectContentHashMapIterationOrder(t *testing.T) {
	// ① metadata 无 managedFields（ServiceAccount default 实测）：保持原序。
	sa := `{"metadata":{"name":"default","namespace":"kuboard","uid":"u1","resourceVersion":"42","creationTimestamp":"2026-12-06T10:22:12Z"}}`
	got, err := clusterObjectContent([]byte(sa), "ServiceAccount", "v1")
	if err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	if keys := orderedKeysAt(t, got); strings.Join(keys, ",") != "metadata,kind,apiVersion" {
		t.Fatalf("ServiceAccount 顶层键序 = %v, want metadata,kind,apiVersion", keys)
	}
	wantMeta := "name,namespace,uid,resourceVersion,creationTimestamp"
	if keys := orderedKeysAt(t, got, "metadata"); strings.Join(keys, ",") != wantMeta {
		t.Fatalf("ServiceAccount metadata 键序 = %v, want %s", keys, wantMeta)
	}

	// ② Deployment（原版实测）：metadata, apiVersion, kind, spec, status。
	dep := `{"metadata":{"name":"kubuddy-service","namespace":"kuboard","uid":"u2","resourceVersion":"57192548","creationTimestamp":"2026-12-06T10:22:12Z"},"spec":{"replicas":1},"status":{"readyReplicas":1}}`
	got2, err := clusterObjectContent([]byte(dep), "Deployment", "apps/v1")
	if err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	// 全量 List 顺序（原版重同步后的实测）：metadata, apiVersion, spec, kind, status。
	wantTop := "metadata,apiVersion,spec,kind,status"
	if keys := orderedKeysAt(t, got2); strings.Join(keys, ",") != wantTop {
		t.Fatalf("Deployment 顶层键序 = %v, want %s", keys, wantTop)
	}
}

// TestClusterObjectContentWatchOrder 钉住 ISSUE-170 的 watch 路径键序：
// 原版 watch 事件是单对象 JSON（apiVersion、kind 在最前），缓存里看到的顺序
// 因此是 metadata, apiVersion, kind, spec, status。
func TestClusterObjectContentWatchOrder(t *testing.T) {
	dep := `{"metadata":{"name":"kubuddy-service","namespace":"kuboard","uid":"u2","resourceVersion":"57192548","creationTimestamp":"2026-12-06T10:22:12Z"},"spec":{"replicas":1},"status":{"readyReplicas":1}}`
	got, err := clusterObjectContentWatch([]byte(dep), "Deployment", "apps/v1")
	if err != nil {
		t.Fatalf("重建失败: %v", err)
	}
	want := "metadata,apiVersion,kind,spec,status"
	if keys := orderedKeysAt(t, got); strings.Join(keys, ",") != want {
		t.Fatalf("watch 顶层键序 = %v, want %s", keys, want)
	}
}
