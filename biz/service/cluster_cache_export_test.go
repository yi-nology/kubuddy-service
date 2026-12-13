package service

import (
	"context"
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

// exportDBSeq 给每个用例一份独立的内存库。
var exportDBSeq atomic.Int64

// newExportServices 起内存库并建导出触及的全部表。
func newExportServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:clusterexport_%d?mode=memory&cache=shared", exportDBSeq.Add(1))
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

// seedExportCluster 造一个就绪集群。
func seedExportCluster(t *testing.T, s *Services, id, name string) {
	t.Helper()
	if err := s.DB.Create(&db.TableCluster{
		ID: id, Name: name, ImportType: "token", ImportSecretInfo: "tok",
		APIServerURL: "https://127.0.0.1:6443",
		ImportStatus: strPtr("success"), CacheHealthStatus: strPtr("ready"),
	}).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
}

// seedExportNamespaceAuthority 给用户授「命名空间作用域 / api->pods / list」。
func seedExportNamespaceAuthority(t *testing.T, s *Services, userID, clusterID, namespace string) {
	t.Helper()
	if err := s.DB.Create(&db.TableGroup{
		ID: "g-" + userID, Name: "g-" + userID, Description: "", Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("造用户组失败: %v", err)
	}
	if err := s.DB.Create(&db.TableRole{
		ID: "r-" + userID, Name: "r-" + userID, Description: "", ScopeType: "namespace",
		Rules: `{"rules":[{"apiGroup":"api","resource":"pods","verbs":["list"]}]}`,
	}).Error; err != nil {
		t.Fatalf("造角色失败: %v", err)
	}
	if err := s.DB.Create(&db.TableGroupRole{
		ID: "gr-" + userID, KBGroupID: "g-" + userID, KBRoleID: "r-" + userID,
		ScopeCluster: clusterID, ScopeNamespace: namespace,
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

// seedExportPod 造一行 Pod 缓存。
func seedExportPod(t *testing.T, s *Services, clusterID, namespace, name, phase string) {
	t.Helper()
	content := `{"metadata":{"name":"` + name + `","namespace":"` + namespace +
		`"},"status":{"phase":"` + phase + `"}}`
	if err := s.DB.Create(&db.TableClusterSyncData{
		ID: clusterID + "-" + namespace + "-" + name, ClusterID: clusterID, ClusterSyncTaskID: "task",
		K8sUID: clusterID + "-" + namespace + "-" + name, K8sAPIGroup: "", K8sAPIVersion: "v1",
		K8sKind: "Pod", K8sResourceName: "pods", K8sNamespace: &namespace,
		ClusterIDAndK8sNamespace: clusterID + "/" + namespace, K8sName: name,
		K8sObjectContent: &content,
	}).Error; err != nil {
		t.Fatalf("造 Pod 缓存行失败: %v", err)
	}
}

// newExportCtx 造一个带 JSON 请求体的 Hertz 上下文。
func newExportCtx(body string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodPost)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster-cache/export")
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))
	if body != "" {
		c.Request.SetBody([]byte(body))
		c.Request.Header.SetContentLength(len(body))
	}
	return c
}

// TestExportColumnPlanWhitelist 钉住列白名单过滤：白名单外的 key 被忽略，
// 同 key 多次出现取首个，表头缺省回退成 key。
func TestExportColumnPlanWhitelist(t *testing.T) {
	projector, ok := exportProjectorOf("", "pods")
	if !ok {
		t.Fatal("pods 应有投影器")
	}
	requested := []*cluster.Column{
		{Key: "name", Header: "名称"},
		{Key: "not-a-column"},
		{Key: "name", Header: "另一个名称"},
		{Key: "namespace"},
	}
	columns, headers, headerByKey := exportColumnPlan(projector, requested)
	if len(columns) != 2 || columns[0] != "name" || columns[1] != "namespace" {
		t.Fatalf("columns = %v, want [name namespace]", columns)
	}
	if headers[0] != "名称" {
		t.Fatalf("headers[0] = %q, want 名称（首个生效）", headers[0])
	}
	if headers[1] != "namespace" {
		t.Fatalf("headers[1] = %q, want namespace（缺省回退成 key）", headers[1])
	}
	if len(headerByKey) != 2 {
		t.Fatalf("headerByKey = %v, want 2 项", headerByKey)
	}
}

// TestExportColumnPlanAllIllegal 钉住「列全不在白名单 ⇒ 400 + 原版文案」。
func TestExportColumnPlanAllIllegal(t *testing.T) {
	projector, _ := exportProjectorOf("", "pods")
	columns, _, headerByKey := exportColumnPlan(projector, []*cluster.Column{{Key: "x"}, {Key: "y"}})
	if len(headerByKey) != 0 || len(columns) != 0 {
		t.Fatalf("columns = %v, want 空", columns)
	}
	if got := exportKeysOf([]*cluster.Column{{Key: "x"}, {Key: "y"}}); got != "[x,y]" {
		t.Fatalf("exportKeysOf = %q, want [x,y]", got)
	}
}

// TestExportValidationMessage 钉住参数校验文案（对齐原 describeFieldErrors）。
func TestExportValidationMessage(t *testing.T) {
	cases := []struct {
		name string
		body string
		req  *cluster.ClusterCacheExportControllerExportReq
		want string
	}{
		{
			name: "缺资源名",
			body: `{"columns":[{"key":"name"}]}`,
			req:  &cluster.ClusterCacheExportControllerExportReq{Columns: []*cluster.Column{{Key: "name"}}},
			want: "导出参数不合法：资源名不能为空",
		},
		{
			name: "缺导出列",
			body: `{"resource":"pods"}`,
			req:  &cluster.ClusterCacheExportControllerExportReq{Resource: "pods"},
			want: "导出参数不合法：导出列不能为空",
		},
		{
			name: "列缺 key",
			body: `{"resource":"pods","columns":[{"header":"x"}]}`,
			req: &cluster.ClusterCacheExportControllerExportReq{
				Resource: "pods", Columns: []*cluster.Column{{Header: "x"}},
			},
			want: "导出参数不合法：导出列中的 key 不能为空",
		},
		{
			name: "apiGroup 显式 null",
			body: `{"apiGroup":null,"resource":"pods","columns":[{"key":"name"}]}`,
			req: &cluster.ClusterCacheExportControllerExportReq{
				Resource: "pods", Columns: []*cluster.Column{{Key: "name"}},
			},
			want: "导出参数不合法：API 组（apiGroup）不能为空",
		},
	}
	for _, c := range cases {
		ctx := newExportCtx(c.body)
		got := exportValidationMessage(ctx, c.req)
		if got != c.want {
			t.Fatalf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestExportLimitClamp 钉住 limit 的缺省与夹取。
func TestExportLimitClamp(t *testing.T) {
	cases := []struct {
		body  string
		limit int32
		want  int
	}{
		{body: `{"resource":"pods"}`, limit: 0, want: 10000},
		{body: `{"resource":"pods","limit":5}`, limit: 5, want: 5},
		{body: `{"resource":"pods","limit":0}`, limit: 0, want: 1},
		{body: `{"resource":"pods","limit":99999}`, limit: 99999, want: 10000},
	}
	for _, c := range cases {
		ctx := newExportCtx(c.body)
		got := exportLimit(ctx, &cluster.ClusterCacheExportControllerExportReq{Limit: c.limit})
		if got != c.want {
			t.Fatalf("exportLimit(%s) = %d, want %d", c.body, got, c.want)
		}
	}
}

// TestExportCSVEscape 钉住 CSV 转义（逗号/引号/换行 ⇒ 加引号，引号翻倍）。
func TestExportCSVEscape(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"plain", "plain"},
		{"a,b", "\"a,b\""},
		{"say \"hi\"", "\"say \"\"hi\"\"\""},
		{"line1\nline2", "\"line1\nline2\""},
	}
	for _, c := range cases {
		if got := exportCSVEscape(c.in); got != c.want {
			t.Fatalf("exportCSVEscape(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestExportCSVBody 钉住 CSV 整体形态：BOM 开头 + CRLF 行尾。
func TestExportCSVBody(t *testing.T) {
	rows := []*exportRow{{cells: []string{"a", "b"}}}
	out := string(exportCSV([]string{"h1", "h2"}, rows, false))
	if !strings.HasPrefix(out, "\ufeffh1,h2\r\n") {
		t.Fatalf("CSV = %q, want 以 BOM + 表头 + CRLN 开头", out)
	}
	if !strings.HasSuffix(out, "a,b\r\n") {
		t.Fatalf("CSV = %q, want 以数据行结尾", out)
	}
}

// TestSortExportRows 钉住两种排序口径：name（集群/命名空间/名字）与
// creationTime（倒序、空值最后）。
func TestSortExportRows(t *testing.T) {
	rows := []*exportRow{
		{id: "3", clusterName: "b", namespace: "ns", name: "x", creationTimestamp: "2026-01-03T00:00:00Z"},
		{id: "1", clusterName: "a", namespace: "ns", name: "y", creationTimestamp: "2026-01-01T00:00:00Z"},
		{id: "2", clusterName: "a", namespace: "ns", name: "z", creationTimestamp: ""},
	}
	sortExportRows(rows, "name")
	if rows[0].id != "1" || rows[1].id != "2" || rows[2].id != "3" {
		t.Fatalf("name 排序结果错位: %v", []string{rows[0].id, rows[1].id, rows[2].id})
	}
	sortExportRows(rows, "creationTime")
	if rows[0].id != "3" {
		t.Fatalf("creationTime 倒序首位应是最新: %s", rows[0].id)
	}
	if rows[2].id != "2" {
		t.Fatalf("creationTime 为空的行应排最后: %s", rows[2].id)
	}
}

// TestExportNormalizeScopes 钉住 scope 规整（补 /*、去重、保序）。
func TestExportNormalizeScopes(t *testing.T) {
	got := exportNormalizeScopes([]string{"c1", " c2 ", "c1", ""}, true)
	want := []string{"c1/*", "c2/*"}
	if len(got) != len(want) {
		t.Fatalf("got = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got = %v, want %v", got, want)
		}
	}
	clusterScoped := exportNormalizeScopes([]string{"c1/default"}, false)
	if len(clusterScoped) != 1 || clusterScoped[0] != "c1/default" {
		t.Fatalf("got = %v, want [c1/default]", clusterScoped)
	}
}

// TestExportUnsupportedResource 钉住不支持的资源的 400 文案。
func TestExportUnsupportedResource(t *testing.T) {
	s := newExportServices(t)
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "tester"})
	c := newExportCtx(`{"resource":"services","columns":[{"key":"name"}]}`)
	_, _, err := s.doExport(ctx, c, &cluster.ClusterCacheExportControllerExportReq{
		Resource: "services", Columns: []*cluster.Column{{Key: "name"}},
	})
	if err == nil {
		t.Fatal("不支持的资源应报错")
	}
	want := "不支持导出的资源 /services，首版支持：nodes / pods / deployments"
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
}

// TestExportDoExportCSV 钉住导出主流程：列序、行数、截断标记、跳过 scope。
func TestExportDoExportCSV(t *testing.T) {
	s := newExportServices(t)
	seedExportCluster(t, s, "c1", "cluster-one")
	seedExportNamespaceAuthority(t, s, "u1", "c1", "default")
	seedExportPod(t, s, "c1", "default", "p1", "Running")
	seedExportPod(t, s, "c1", "default", "p2", "Pending")

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "tester"})
	body := `{"resource":"pods","namespaced":true,"limit":1,"scopes":["c1/default","c9/other"],"columns":[{"key":"name"},{"key":"cluster"},{"key":"namespace"},{"key":"status"}]}`
	c := newExportCtx(body)
	res, audit, err := s.doExport(ctx, c, &cluster.ClusterCacheExportControllerExportReq{
		Resource: "pods", Namespaced: true, Limit: 1,
		Scopes:  []string{"c1/default", "c9/other"},
		Columns: []*cluster.Column{{Key: "name"}, {Key: "cluster"}, {Key: "namespace"}, {Key: "status"}},
	})
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if res.rowCount != 1 {
		t.Fatalf("rowCount = %d, want 1（limit=1）", res.rowCount)
	}
	if !res.truncated {
		t.Fatalf("truncated = false, want true（源有 2 行）")
	}
	if res.skippedScopes != 1 {
		t.Fatalf("skippedScopes = %d, want 1", res.skippedScopes)
	}
	if res.skippedDetail != "c9/other" {
		t.Fatalf("skippedDetail = %q, want c9/other", res.skippedDetail)
	}
	text := string(res.csv)
	if !strings.HasPrefix(text, "\ufeffname,cluster,namespace,status\r\n") {
		t.Fatalf("CSV = %q, want 表头行", text)
	}
	if !strings.Contains(text, "cluster-one") {
		t.Fatalf("CSV = %q, want 含集群名", text)
	}
	if audit == nil || audit.rows != 1 || !audit.truncated {
		t.Fatalf("audit = %+v, want rows=1 truncated=true", audit)
	}
}

// TestExportDoExportEmpty 钉住空结果：只有表头、truncated=false。
func TestExportDoExportEmpty(t *testing.T) {
	s := newExportServices(t)
	seedExportCluster(t, s, "c1", "cluster-one")
	seedExportNamespaceAuthority(t, s, "u1", "c1", "default")

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "tester"})
	c := newExportCtx(`{"resource":"pods","namespaced":true,"columns":[{"key":"name"}]}`)
	res, _, err := s.doExport(ctx, c, &cluster.ClusterCacheExportControllerExportReq{
		Resource: "pods", Namespaced: true, Columns: []*cluster.Column{{Key: "name"}},
	})
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if res.rowCount != 0 {
		t.Fatalf("rowCount = %d, want 0", res.rowCount)
	}
	if res.truncated {
		t.Fatalf("truncated = true, want false")
	}
	if got := string(res.csv); got != "\ufeffname\r\n" {
		t.Fatalf("CSV = %q, want 只有 BOM + 表头", got)
	}
}

// TestExportForbiddenNoListPermission 钉住无 list 权限时的 403 文案。
func TestExportForbiddenNoListPermission(t *testing.T) {
	s := newExportServices(t)
	seedExportCluster(t, s, "c1", "cluster-one")

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u-none", Username: "tester"})
	c := newExportCtx(`{"resource":"pods","columns":[{"key":"name"}]}`)
	_, _, err := s.doExport(ctx, c, &cluster.ClusterCacheExportControllerExportReq{
		Resource: "pods", Columns: []*cluster.Column{{Key: "name"}},
	})
	if err == nil {
		t.Fatal("无权限应报错")
	}
	if err.Error() != "当前用户没有 pods 的列表权限" {
		t.Fatalf("err = %q, want %q", err.Error(), "当前用户没有 pods 的列表权限")
	}
}

// TestExportProjectorValues 钉住三个投影器的取值口径。
func TestExportProjectorValues(t *testing.T) {
	node := map[string]any{
		"metadata": map[string]any{
			"name": "n1",
			"labels": map[string]any{
				"node-role.kubernetes.io/worker": "",
				"tier":                           "front",
			},
		},
		"spec": map[string]any{
			"unschedulable": true,
			"taints": []any{
				map[string]any{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"},
			},
		},
		"status": map[string]any{
			"conditions": []any{map[string]any{"type": "Ready", "status": "True"}},
			"addresses": []any{
				map[string]any{"type": "InternalIP", "address": "10.0.0.1"},
				map[string]any{"type": "Hostname", "address": "n1"},
			},
			"capacity":    map[string]any{"cpu": "4", "memory": "8Gi", "pods": "110"},
			"allocatable": map[string]any{"cpu": "3500m", "memory": "7Gi", "pods": "110"},
			"nodeInfo":    map[string]any{"kubeletVersion": "v1.30.0", "architecture": "amd64"},
		},
	}
	nodeProj, _ := exportProjectorOf("", "nodes")
	if got := nodeProj.value(node, "cluster-one", "status"); got != "Ready" {
		t.Fatalf("status = %q, want Ready", got)
	}
	if got := nodeProj.value(node, "cluster-one", "cordon"); got != "Cordoned" {
		t.Fatalf("cordon = %q, want Cordoned", got)
	}
	if got := nodeProj.value(node, "cluster-one", "roles"); got != "worker" {
		t.Fatalf("roles = %q, want worker", got)
	}
	if got := nodeProj.value(node, "cluster-one", "internalIp"); got != "10.0.0.1" {
		t.Fatalf("internalIp = %q, want 10.0.0.1", got)
	}
	if got := nodeProj.value(node, "cluster-one", "cpuAllocatable"); got != "3.5" {
		t.Fatalf("cpuAllocatable = %q, want 3.5", got)
	}
	if got := nodeProj.value(node, "cluster-one", "memoryCapacity"); got != "8" {
		t.Fatalf("memoryCapacity = %q, want 8", got)
	}
	if got := nodeProj.value(node, "cluster-one", "podsCapacity"); got != "110" {
		t.Fatalf("podsCapacity = %q, want 110", got)
	}
	if got := nodeProj.value(node, "cluster-one", "labels"); got != "node-role.kubernetes.io/worker=,tier=front" {
		t.Fatalf("labels = %q", got)
	}
	if got := nodeProj.value(node, "cluster-one", "taints"); got != "dedicated=gpu:NoSchedule" {
		t.Fatalf("taints = %q", got)
	}

	pod := map[string]any{
		"metadata": map[string]any{"name": "p1", "namespace": "default"},
		"spec": map[string]any{
			"nodeName": "n1",
			"containers": []any{
				map[string]any{"image": "nginx:1"},
				map[string]any{"image": "nginx:1"},
			},
		},
		"status": map[string]any{
			"phase": "Running",
			"podIP": "10.1.2.3",
			"containerStatuses": []any{
				map[string]any{"restartCount": float64(2)},
				map[string]any{"restartCount": float64(1)},
			},
		},
	}
	podProj, _ := exportProjectorOf("", "pods")
	if got := podProj.value(pod, "c1", "restarts"); got != "3" {
		t.Fatalf("restarts = %q, want 3", got)
	}
	if got := podProj.value(pod, "c1", "images"); got != "nginx:1" {
		t.Fatalf("images = %q, want nginx:1", got)
	}

	deploy := map[string]any{
		"metadata": map[string]any{"name": "d1", "namespace": "default"},
		"spec": map[string]any{
			"replicas": float64(3),
			"strategy": map[string]any{"type": "RollingUpdate"},
			"template": map[string]any{"spec": map[string]any{
				"containers": []any{map[string]any{"image": "app:v1"}},
			}},
		},
		"status": map[string]any{"readyReplicas": float64(2), "updatedReplicas": float64(3)},
	}
	deployProj, _ := exportProjectorOf("apps", "deployments")
	if got := deployProj.value(deploy, "c1", "ready"); got != "2/3" {
		t.Fatalf("ready = %q, want 2/3", got)
	}
	if got := deployProj.value(deploy, "c1", "strategy"); got != "RollingUpdate" {
		t.Fatalf("strategy = %q, want RollingUpdate", got)
	}
}

// TestExportResponseHeaders 钉住导出的响应头族（成功时不是 JSON 信封，而是 CSV + 导出头）。
func TestExportResponseHeaders(t *testing.T) {
	s := newExportServices(t)
	seedExportCluster(t, s, "c1", "cluster-one")
	seedExportNamespaceAuthority(t, s, "u1", "c1", "default")
	seedExportPod(t, s, "c1", "default", "p1", "Running")

	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "tester"})
	c := newExportCtx(`{"resource":"pods","namespaced":true,"columns":[{"key":"name"}]}`)
	s.exportClusterCache(ctx, c, &cluster.ClusterCacheExportControllerExportReq{
		Resource: "pods", Namespaced: true, Columns: []*cluster.Column{{Key: "name"}},
	})
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("status = %d, want 200", c.Response.StatusCode())
	}
	if ct := string(c.Response.Header.ContentType()); ct != "text/csv;charset=UTF-8" {
		t.Fatalf("content-type = %q, want text/csv;charset=UTF-8", ct)
	}
	header := &c.Response.Header
	if got := header.Get("X-Kuboard-Exported-Rows"); got != "1" {
		t.Fatalf("X-Kuboard-Exported-Rows = %q, want 1", got)
	}
	if got := header.Get("X-Kuboard-Truncated"); got != "false" {
		t.Fatalf("X-Kuboard-Truncated = %q, want false", got)
	}
	if got := header.Get("X-Kuboard-Skipped-Scopes"); got != "0" {
		t.Fatalf("X-Kuboard-Skipped-Scopes = %q, want 0", got)
	}
	if got := header.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment; filename*=UTF-8''pods-") {
		t.Fatalf("Content-Disposition = %q", got)
	}
	if got := header.Get("Access-Control-Expose-Headers"); !strings.Contains(got, "X-Kuboard-Exported-Rows") {
		t.Fatalf("Access-Control-Expose-Headers = %q", got)
	}
	body := string(c.Response.Body())
	if !strings.HasPrefix(body, "\ufeffname\r\n") {
		t.Fatalf("body = %q, want CSV（BOM + 表头）", body)
	}
}

// TestJavaURLEncode 钉住文件名编码（对齐 Java URLEncoder + "+"→"%20"）。
func TestJavaURLEncode(t *testing.T) {
	if got := javaURLEncode("nodes-c1-20260101-000000.csv"); got != "nodes-c1-20260101-000000.csv" {
		t.Fatalf("got = %q", got)
	}
	if got := javaURLEncode("a b.csv"); got != "a%20b.csv" {
		t.Fatalf("got = %q, want a%%20b.csv", got)
	}
	if got := javaURLEncode("节点.csv"); !strings.HasPrefix(got, "%E8%8A%82") {
		t.Fatalf("got = %q, want 百分号编码", got)
	}
}
