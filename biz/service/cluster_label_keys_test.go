package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

// labelKeysDBSeq 给每个用例一份独立的内存库。
var labelKeysDBSeq atomic.Int64

// newLabelKeysServices 起内存库并建 label-keys 触及的全部表。
func newLabelKeysServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:labelkeys_%d?mode=memory&cache=shared", labelKeysDBSeq.Add(1))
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

// seedLabelKeysCluster 造一个就绪集群。
func seedLabelKeysCluster(t *testing.T, s *Services, id, name string) {
	t.Helper()
	if err := s.DB.Create(&db.TableCluster{
		ID: id, Name: name, ImportType: "token", ImportSecretInfo: "tok",
		APIServerURL: "https://127.0.0.1:6443",
		ImportStatus: strPtr("success"), CacheHealthStatus: strPtr("ready"),
	}).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
}

// seedClusterNodesAuthority 给用户授「集群作用域 / api->nodes / list」。
func seedClusterNodesAuthority(t *testing.T, s *Services, userID, clusterID string) {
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

// seedLabelKeysNode 造一行节点缓存（含 metadata.labels）。
func seedLabelKeysNode(t *testing.T, s *Services, clusterID, name, labelsJSON string) {
	t.Helper()
	content := `{"metadata":{"name":"` + name + `","labels":` + labelsJSON + `}}`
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

// labelKeysEnvelope 读响应信封里的 data.keys。
func labelKeysEnvelope(t *testing.T, c *app.RequestContext) []string {
	t.Helper()
	var env struct {
		Code int `json:"code"`
		Data struct {
			Keys []string `json:"keys"`
		} `json:"data"`
	}
	body := c.Response.Body()
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("响应体不是信封 JSON: %v (body=%s)", err, body)
	}
	if env.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body=%s)", env.Code, body)
	}
	return env.Data.Keys
}

// TestLabelKeysPrefixFilter 钉住 label-keys 的前缀过滤 + 升序语义。
func TestLabelKeysPrefixFilter(t *testing.T) {
	s := newLabelKeysServices(t)
	seedLabelKeysCluster(t, s, "c1", "cluster-one")
	seedClusterNodesAuthority(t, s, "u1", "c1")
	seedLabelKeysNode(t, s, "c1", "n1", `{"app":"web","tier":"frontend"}`)
	seedLabelKeysNode(t, s, "c1", "n2", `{"app":"db","tier":"backend"}`)

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "tester"})
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/label-keys?prefix=app")
	s.labelKeys(ctx, c, &cluster.ClusterCacheControllerLabelKeysReq{Resource: "nodes", Prefix: "app"})

	keys := labelKeysEnvelope(t, c)
	if len(keys) != 1 || keys[0] != "app" {
		t.Fatalf("keys = %v, want [app]", keys)
	}
}

// TestLabelKeysAllKeysSorted 钉住「无前缀 ⇒ 全部 key、升序」。
func TestLabelKeysAllKeysSorted(t *testing.T) {
	s := newLabelKeysServices(t)
	seedLabelKeysCluster(t, s, "c2", "cluster-two")
	seedClusterNodesAuthority(t, s, "u2", "c2")
	seedLabelKeysNode(t, s, "c2", "n1", `{"tier":"frontend","app":"web"}`)
	seedLabelKeysNode(t, s, "c2", "n2", `{"app":"db"}`)

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u2", Username: "tester"})
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/label-keys")
	s.labelKeys(ctx, c, &cluster.ClusterCacheControllerLabelKeysReq{Resource: "nodes"})

	keys := labelKeysEnvelope(t, c)
	want := []string{"app", "tier"}
	if len(keys) != len(want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("keys = %v, want %v（须升序）", keys, want)
		}
	}
}

// TestLabelKeysNoAuthority 钉住「无 list 授权 ⇒ 200 + 空 keys」（**不是** 403）。
func TestLabelKeysNoAuthority(t *testing.T) {
	s := newLabelKeysServices(t)
	seedLabelKeysCluster(t, s, "c1", "cluster-one")
	seedLabelKeysNode(t, s, "c1", "n1", `{"app":"web"}`)

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u-none", Username: "nobody"})
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/label-keys")
	s.labelKeys(ctx, c, &cluster.ClusterCacheControllerLabelKeysReq{Resource: "nodes"})

	keys := labelKeysEnvelope(t, c)
	if len(keys) != 0 {
		t.Fatalf("keys = %v, want 空列表", keys)
	}
}

// TestLabelKeySafeLimit 钉住 limit 的缺省与上限夹取。
func TestLabelKeySafeLimit(t *testing.T) {
	cases := []struct {
		limit int32
		want  int
	}{
		{0, 200},   // 缺省（上游 limit <= 0 ⇒ 200）
		{-1, 200},  // 非法负数也回落缺省
		{50, 50},   // 区间内原值
		{500, 500}, // 上界
		{501, 500}, // 超上限 ⇒ 夹到 500
		{9999, 500},
	}
	for _, c := range cases {
		if got := labelKeySafeLimit(c.limit); got != c.want {
			t.Fatalf("labelKeySafeLimit(%d) = %d, want %d", c.limit, got, c.want)
		}
	}
}

// TestCollectLabelKeysPrefixAndLimit 钉住纯函数形态：前缀过滤 + 升序 + limit 截断。
func TestCollectLabelKeysPrefixAndLimit(t *testing.T) {
	contents := []*string{
		strPtr(`{"metadata":{"labels":{"app":"web","tier":"front","zone":"a"}}}`),
		strPtr(`{"metadata":{"labels":{"app":"db","tier":"back"}}}`),
		strPtr(`{"metadata":{"name":"no-labels"}}`),
		strPtr(`not-json`),
	}
	keys := collectLabelKeys(contents, "tier", 10)
	if len(keys) != 1 || keys[0] != "tier" {
		t.Fatalf("keys = %v, want [tier]", keys)
	}
	all := collectLabelKeys(contents, "", 10)
	want := []string{"app", "tier", "zone"}
	if len(all) != len(want) {
		t.Fatalf("keys = %v, want %v", all, want)
	}
	for i := range want {
		if all[i] != want[i] {
			t.Fatalf("keys = %v, want %v（须升序）", all, want)
		}
	}
	if got := collectLabelKeys(contents, "", 2); len(got) != 2 {
		t.Fatalf("limit 截断失效: %v", got)
	}
}

// TestDecodeClusterIDNamespaces 钉住 scope 参数解码（逐项 trim、丢空、逗号切分）。
func TestDecodeClusterIDNamespaces(t *testing.T) {
	got := decodeClusterIDNamespaces([]string{"c1/ns1, c2/ns2", "", "  ", "c3"})
	want := []string{"c1/ns1", "c2/ns2", "c3"}
	if len(got) != len(want) {
		t.Fatalf("got = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got = %v, want %v", got, want)
		}
	}
	if empty := decodeClusterIDNamespaces(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("空输入应得非 nil 空列表, got %#v", empty)
	}
}

// TestComputeQueryScopes 钉住 scope 求交语义（缺席 ⇒ 全量；命名空间 ⇒ 精确/通配）。
func TestComputeQueryScopes(t *testing.T) {
	authorized := []string{"c1/default", "c2/default"}
	all := computeQueryScopes(authorized, nil, true)
	if len(all) != 2 {
		t.Fatalf("参数缺席应取全部授权: %v", all)
	}
	hit := computeQueryScopes(authorized, []string{"c1/default"}, true)
	if len(hit) != 1 || !hit["c1/default"] {
		t.Fatalf("精确命中失败: %v", hit)
	}
	miss := computeQueryScopes(authorized, []string{"c9/other"}, true)
	if len(miss) != 0 {
		t.Fatalf("未授权 scope 应被过滤: %v", miss)
	}
	clusterWide := computeQueryScopes([]string{"c1/*"}, []string{"c1/default"}, true)
	if len(clusterWide) != 1 {
		t.Fatalf("cluster/* 应覆盖命名空间 scope: %v", clusterWide)
	}
}
