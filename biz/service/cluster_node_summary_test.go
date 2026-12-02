package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// nodeSummaryDBSeq 给每个用例一份独立的内存库。
var nodeSummaryDBSeq atomic.Int64

// newNodeSummaryServices 起内存库并建 node-summary 触及的全部表。
func newNodeSummaryServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:nodesummary_%d?mode=memory&cache=shared", nodeSummaryDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(
		&db.TableCluster{}, &db.TableClusterSyncData{},
		&db.TableGroup{}, &db.TableUserGroup{}, &db.TableRole{}, &db.TableGroupRole{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Cfg: &config.Config{}, Conf: sysconf.New(d)}
}

// seedNodeSummaryCluster 造一个集群（health 可控）。
func seedNodeSummaryCluster(t *testing.T, s *Services, id, name, health string) {
	t.Helper()
	if err := s.DB.Create(&db.TableCluster{
		ID: id, Name: name, ImportType: "token", ImportSecretInfo: "tok",
		APIServerURL: "https://127.0.0.1:6443",
		ImportStatus: strPtr("success"), CacheHealthStatus: strPtr(health),
	}).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
}

// seedNodeSummaryNodesAuthority 给用户授「集群作用域 / api->nodes / list」。
func seedNodeSummaryNodesAuthority(t *testing.T, s *Services, userID, clusterID string) {
	t.Helper()
	if err := s.DB.Create(&db.TableGroup{
		ID: "g-" + userID, Name: "g-" + userID, Description: "", Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("造用户组失败: %v", err)
	}
	if err := s.DB.Create(&db.TableRole{
		ID: "r-" + userID, Name: "r-" + userID, Description: "", ScopeType: "cluster",
		Rules: `{"rules":[{"apiGroup":"api","resource":"nodes","verbs":["list"]}]}`,
	}).Error; err != nil {
		t.Fatalf("造角色失败: %v", err)
	}
	if err := s.DB.Create(&db.TableGroupRole{
		ID: "gr-" + userID, KBGroupID: "g-" + userID, KBRoleID: "r-" + userID,
		ScopeCluster: clusterID, ScopeNamespace: "",
	}).Error; err != nil {
		t.Fatalf("造组角色失败: %v", err)
	}
	expiry := time.Now().Add(time.Hour)
	if err := s.DB.Create(&db.TableUserGroup{
		ID: "ug-" + userID, KBUserID: userID, KBUserSource: "dao",
		KBGroupID: "g-" + userID, Status: "enabled", ExpiryDate: &expiry,
	}).Error; err != nil {
		t.Fatalf("造组成员失败: %v", err)
	}
	// ⚠️ kb_u_user_group.expiry_date 是 date 列（sqlite 下截断到天），
	//    而授权装配的条件是 "expiry_date > CURRENT_TIMESTAMP" ⇒ 必须把值推到
	//    明天之后，否则该成员行被判过期、授权装配为空集。
	if err := s.DB.Exec("UPDATE kb_u_user_group SET expiry_date = datetime('now', '+10 years') WHERE id = ?",
		"ug-"+userID).Error; err != nil {
		t.Fatalf("更新成员有效期失败: %v", err)
	}
}

// seedNodeSummaryNode 造一行节点缓存。
func seedNodeSummaryNode(t *testing.T, s *Services, clusterID, name, content string) {
	t.Helper()
	if err := s.DB.Create(&db.TableClusterSyncData{
		ID: clusterID + "-" + name, ClusterID: clusterID, ClusterSyncTaskID: "task",
		K8sUID: clusterID + "-" + name, K8sAPIGroup: "", K8sAPIVersion: "v1",
		K8sKind: "Node", K8sResourceName: "nodes",
		ClusterIDAndK8sNamespace: clusterID + "/", K8sName: name,
		K8sObjectContent: &content,
	}).Error; err != nil {
		t.Fatalf("造节点缓存行失败: %v", err)
	}
}

// nodeSummaryJSON 造一个节点对象 JSON。
func nodeSummaryJSON(name, ready, unschedulable, cpu, memory, pods, deletion string) string {
	condition := `{"type":"Ready","status":"` + ready + `"}`
	body := `{"metadata":{"name":"` + name + `"},"spec":{"unschedulable":` + unschedulable +
		`},"status":{"conditions":[` + condition + `],"allocatable":{"cpu":"` + cpu +
		`","memory":"` + memory + `","pods":"` + pods + `"}}}`
	if deletion != "" {
		body = `{"metadata":{"name":"` + name + `","deletionTimestamp":"` + deletion +
			`"},"spec":{"unschedulable":` + unschedulable +
			`},"status":{"conditions":[` + condition + `],"allocatable":{"cpu":"` + cpu +
			`","memory":"` + memory + `","pods":"` + pods + `"}}}`
	}
	return body
}

// nodeSummaryEnvelope 读响应信封里的 data。
func nodeSummaryEnvelope(t *testing.T, c *app.RequestContext) (int, map[string]any) {
	t.Helper()
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	body := c.Response.Body()
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("响应体不是信封 JSON: %v (body=%s)", err, body)
	}
	return env.Code, env.Data
}

// TestNodeSummaryReadyCordonedCounts 钉住 ready / cordoned 计数与汇总口径：
// 带 deletionTimestamp 的节点**不计入**汇总，但仍出现在 nodes 列表。
func TestNodeSummaryReadyCordonedCounts(t *testing.T) {
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c1", "cluster-one", "ready")
	seedNodeSummaryNode(t, s, "c1", "n1", nodeSummaryJSON("n1", "True", "false", "4", "8Gi", "110", ""))
	seedNodeSummaryNode(t, s, "c1", "n2", nodeSummaryJSON("n2", "False", "true", "2", "4Gi", "110", ""))
	seedNodeSummaryNode(t, s, "c1", "n3", nodeSummaryJSON("n3", "True", "false", "8", "16Gi", "110", "2026-01-01T00:00:00Z"))

	entry := s.computeNodeSummary("c1")
	if !entry.cached {
		t.Fatalf("cached = false, want true")
	}
	totals := entry.totals
	if totals.NodeCount != 2 {
		t.Fatalf("nodeCount = %d, want 2（带 deletionTimestamp 的节点不计入）", totals.NodeCount)
	}
	if totals.ReadyCount != 1 {
		t.Fatalf("readyCount = %d, want 1", totals.ReadyCount)
	}
	if totals.CordonedCount != 1 {
		t.Fatalf("cordonedCount = %d, want 1", totals.CordonedCount)
	}
	if totals.AllocatableCPUMilli != 6000 {
		t.Fatalf("allocatableCpuMilli = %d, want 6000", totals.AllocatableCPUMilli)
	}
	if totals.AllocatableMemoryByte != 12884901888 {
		t.Fatalf("allocatableMemoryByte = %d, want 12884901888", totals.AllocatableMemoryByte)
	}
	if totals.AllocatablePods != 220 {
		t.Fatalf("allocatablePods = %d, want 220", totals.AllocatablePods)
	}
	if len(entry.nodes) != 3 {
		t.Fatalf("nodes = %d 行, want 3（删除中的节点仍出现在列表）", len(entry.nodes))
	}
}

// TestNodeSummaryNotCached 钉住「集群不 ready ⇒ cached=false、汇总全零」。
func TestNodeSummaryNotCached(t *testing.T) {
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c1", "cluster-one", "unknown")
	seedNodeSummaryNode(t, s, "c1", "n1", nodeSummaryJSON("n1", "True", "false", "4", "8Gi", "110", ""))

	entry := s.computeNodeSummary("c1")
	if entry.cached {
		t.Fatalf("cached = true, want false（集群未 ready）")
	}
	if entry.totals.NodeCount != 0 {
		t.Fatalf("nodeCount = %d, want 0", entry.totals.NodeCount)
	}
	if len(entry.nodes) != 0 {
		t.Fatalf("nodes = %d 行, want 0", len(entry.nodes))
	}
}

// TestNodeSummaryEndpointShape 钉住端点响应形态：includeNodes 开关与 nodes 缺席语义。
func TestNodeSummaryEndpointShape(t *testing.T) {
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c1", "cluster-one", "ready")
	seedNodeSummaryNodesAuthority(t, s, "u1", "c1")
	seedNodeSummaryNode(t, s, "c1", "n1", nodeSummaryJSON("n1", "True", "false", "4", "8Gi", "110", ""))

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "tester"})

	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/node-summary?clusterId=c1")
	s.nodeSummary(ctx, c, &cluster.ClusterCacheControllerNodeSummaryReq{ClusterId: "c1"})
	code, data := nodeSummaryEnvelope(t, c)
	if code != http.StatusOK {
		t.Fatalf("code = %d, want 200", code)
	}
	if _, has := data["nodes"]; has {
		t.Fatalf("includeNodes=false 时 nodes 字段不应出现: %v", data)
	}
	summary, _ := data["summary"].(map[string]any)
	if summary == nil || summary["nodeCount"].(float64) != 1 {
		t.Fatalf("summary = %v, want nodeCount=1", data["summary"])
	}

	c2 := app.NewContext(0)
	c2.Request.SetMethod(http.MethodGet)
	c2.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/node-summary?clusterId=c1&includeNodes=true")
	s.nodeSummary(ctx, c2, &cluster.ClusterCacheControllerNodeSummaryReq{ClusterId: "c1", IncludeNodes: true})
	code2, data2 := nodeSummaryEnvelope(t, c2)
	if code2 != http.StatusOK {
		t.Fatalf("code = %d, want 200", code2)
	}
	nodes, ok := data2["nodes"].([]any)
	if !ok || len(nodes) != 1 {
		t.Fatalf("nodes = %v, want 1 行", data2["nodes"])
	}
}

// TestNodeSummaryForbidden 钉住 403 文案逐字对齐上游。
func TestNodeSummaryForbidden(t *testing.T) {
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c1", "cluster-one", "ready")

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u-none", Username: "tester"})
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/node-summary?clusterId=c1")
	s.nodeSummary(ctx, c, &cluster.ClusterCacheControllerNodeSummaryReq{ClusterId: "c1"})

	body := string(c.Response.Body())
	want := "当前用户 tester 没有权限查询集群 c1 的 api/nodes"
	if !strings.Contains(body, want) {
		t.Fatalf("body = %s, want 含 %q", body, want)
	}
	if c.Response.StatusCode() != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", c.Response.StatusCode())
	}
}

// TestNodeSummaryEmptyNodesArray 钉住「includeNodes=true 但无节点 ⇒ nodes 是**空数组**」
// （不是字段缺席）：上游 setNodes(空列表) ⇒ Jackson 输出 []。
func TestNodeSummaryEmptyNodesArray(t *testing.T) {
	s := newNodeSummaryServices(t)
	seedNodeSummaryCluster(t, s, "c9", "cluster-empty", "ready")
	seedNodeSummaryNodesAuthority(t, s, "u9", "c9")

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u9", Username: "tester"})
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/node-summary?clusterId=c9&includeNodes=true")
	s.nodeSummary(ctx, c, &cluster.ClusterCacheControllerNodeSummaryReq{ClusterId: "c9", IncludeNodes: true})
	code, data := nodeSummaryEnvelope(t, c)
	if code != http.StatusOK {
		t.Fatalf("code = %d, want 200", code)
	}
	nodes, ok := data["nodes"].([]any)
	if !ok {
		t.Fatalf("nodes = %v, want 空数组（字段须出现）", data["nodes"])
	}
	if len(nodes) != 0 {
		t.Fatalf("nodes = %v, want 空数组", nodes)
	}
}

// TestParseLabelSelectorSemantics 钉住 label 选择器的解析与匹配语义。
func TestParseLabelSelectorSemantics(t *testing.T) {
	labels := map[string]string{"app": "web", "tier": "front", "env": "prod"}

	cases := []struct {
		selector string
		want     bool
	}{
		{"app", true},
		{"app=web", true},
		{"app=db", false},
		{"!missing", true},
		{"missing", false},
		{"app!=db", true},
		{"app!=web", false},
		{"app in (web,db)", true},
		{"app in (db)", false},
		{"app notin (db)", true},
		{"app=web,tier=front", true},
		{"app=web,tier=back", false},
	}
	for _, c := range cases {
		sel, err := parseLabelSelector(c.selector)
		if err != nil {
			t.Fatalf("parseLabelSelector(%q) 报错: %v", c.selector, err)
		}
		if got := sel.matches(labels); got != c.want {
			t.Fatalf("parseLabelSelector(%q).matches = %v, want %v", c.selector, got, c.want)
		}
	}
}

// TestParseLabelSelectorInvalid 钉住非法 labelSelector 的 400 文案。
func TestParseLabelSelectorInvalid(t *testing.T) {
	_, err := parseLabelSelector("app in web")
	if err == nil {
		t.Fatal("非法选择器应报错")
	}
	// 上游的位置取**操作符起点**（"app in web" 里 "in" 在下标 4）。
	want := "非法的 labelSelector 'app in web'：位置 4 处的集合缺少 '('（支持 key、!key、key=value、key!=value、key in (a,b)、key notin (a,b)）"
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
}

// TestParseTaintSelectorSemantics 钉住 taint 选择器的语义（同一条 taint 满足同一条件）。
func TestParseTaintSelectorSemantics(t *testing.T) {
	taints := []map[string]any{
		{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"},
		{"key": "other", "value": "x", "effect": "NoExecute"},
	}
	sel, err := parseTaintSelector("dedicated=gpu:NoSchedule")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !sel.matches(taints) {
		t.Fatal("dedicated=gpu:NoSchedule 应命中")
	}
	sel2, err := parseTaintSelector("dedicated:NoExecute")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if sel2.matches(taints) {
		t.Fatal("dedicated:NoExecute 不应命中（dedicated 的 effect 是 NoSchedule）")
	}
	if _, err := parseTaintSelector("k:BadEffect"); err == nil {
		t.Fatal("非法 effect 应报错")
	}
}

// TestParseNodeStatusFilter 钉住 nodeStatus 的解析与匹配。
func TestParseNodeStatusFilter(t *testing.T) {
	f, err := parseNodeStatusFilter("ready")
	if err != nil || f != nodeStatusReady {
		t.Fatalf("parseNodeStatusFilter(ready) = %v, %v", f, err)
	}
	if !f.matches(true, false) {
		t.Fatal("ready 应匹配 ready=true")
	}
	if f.matches(false, true) {
		t.Fatal("ready 不应匹配 ready=false")
	}
	cord, _ := parseNodeStatusFilter("cordoned")
	if !cord.matches(false, true) {
		t.Fatal("cordoned 应匹配 cordoned=true")
	}
	if _, err := parseNodeStatusFilter("weird"); err == nil {
		t.Fatal("非法 nodeStatus 应报错")
	} else if err.Error() != "非法的 nodeStatus 'weird'（允许 ready / notready / cordoned / schedulable）" {
		t.Fatalf("err = %q", err.Error())
	}
}

// TestParseQuantityHelpers 钉住 CPU / 内存数量解析。
func TestParseQuantityHelpers(t *testing.T) {
	if got := parseCPUMillicores("4"); got != 4000 {
		t.Fatalf("parseCPUMillicores(4) = %d, want 4000", got)
	}
	if got := parseCPUMillicores("500m"); got != 500 {
		t.Fatalf("parseCPUMillicores(500m) = %d, want 500", got)
	}
	if got := parseMemoryBytes("8Gi"); got != 8589934592 {
		t.Fatalf("parseMemoryBytes(8Gi) = %d, want 8589934592", got)
	}
	if got := parseMemoryBytes("1024"); got != 1024 {
		t.Fatalf("parseMemoryBytes(1024) = %d, want 1024", got)
	}
	if got := parseMemoryBytes("bogus"); got != 0 {
		t.Fatalf("parseMemoryBytes(bogus) = %d, want 0", got)
	}
}
