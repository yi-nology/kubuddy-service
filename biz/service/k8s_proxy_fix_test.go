package service

// 本文件钉住 K8s 代理 / 集群缓存面的 6 项行为修复。
//
// 断言口径：**具体行为**（状态码 / 响应头 / 响应体字段 / 转发出去的路径与请求头 /
// 缓存表最终状态），不是"没报错"。每项修复至少一条用例。

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	sqlitedriver "github.com/glebarez/go-sqlite"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// init 注册 sqlite 侧的 now() 函数。
//
// 授权装配 SQL（pkg/authz/authority.go:71）用的是 MySQL 语法的
// "expiry_date > now()"，而 sqlite 只有 datetime('now') ⇒ 直接跑授权判定
// 会报 "no such function: now"。这里补一个等价标量函数（UTC 文本，
// 与 sqlite 的 datetime('now') 同形，字符串比较才成立）。
func init() {
	sqlitedriver.MustRegisterScalarFunction("now", 0,
		func(ctx *sqlitedriver.FunctionContext, args []driver.Value) (driver.Value, error) {
			return time.Now().UTC().Format("2006-01-02 15:04:05"), nil
		})
}

// ---------- 公共脚手架 ----------

// fixTestDBSeq 给每个用例一份独立的内存库（sqlite shared-cache ⇒ 名字必须唯一）。
var fixTestDBSeq atomic.Int64

func newFixTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	// 权限缓存是**进程级**的（对齐上游 @Cacheable("KuboardUserAuthority")）：
	// 键 = (source, userId) ⇒ 换库不换键 ⇒ 上一用例的规则会被下一用例沿用。
	// 本仓的用例**直写库**造夹具（绕过服务层的驱逐点）⇒ 这里显式驱逐，
	// 等价于生产里「RBAC 写完驱逐」。
	auth.EvictAllAuthority()
	name := fmt.Sprintf("file:kubuddy_fix_%d?mode=memory&cache=shared", fixTestDBSeq.Add(1))
	d, err := sqlitedrv.Open(name)
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	return d
}

func fixMigrate(t *testing.T, d *gorm.DB, models ...any) {
	t.Helper()
	if err := d.AutoMigrate(models...); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
}

// newFixCtx 造一个可直接喂给 handler 的 Hertz 请求上下文。
//
// ⚠️ Hertz v0.10.6 的 RequestContext.Request/Response 是**值类型**（不是指针），
// app.NewContext 给的是零值 ⇒ 直接填方法与请求行即可，URI 会在首次访问时惰性解析。
func newFixCtx(method, uri string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.SetRequestURI(uri)
	return c
}

// recordedRequest 是假 apiserver 收到的一个请求。
type recordedRequest struct {
	Method string
	URI    string // r.RequestURI：原始请求行（含 query，未解码）
	Header http.Header
}

// fakeAPIServer 记录转发请求的假 apiserver。
type fakeAPIServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

func newFakeAPIServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *fakeAPIServer {
	t.Helper()
	f := &fakeAPIServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{
			Method: r.Method, URI: r.RequestURI, Header: r.Header.Clone(),
		})
		f.mu.Unlock()
		if handler != nil {
			handler(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAPIServer) recorded() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedRequest, len(f.requests))
	copy(out, f.requests)
	return out
}

// fixInsertCluster 插一行集群登记信息（token 导入 ⇒ 直接用 Bearer）。
func fixInsertCluster(t *testing.T, d *gorm.DB, id, name, apiServerURL string) {
	t.Helper()
	// 熔断是**进程级全局**状态（按 clusterID 维护）⇒ 跨用例残留会让后续用例
	// 全部 fast-fail（issue #30 起 5xx 也计失败 ⇒ 用例里的 5xx 会累积）。
	// ⇒ 每个用例建集群行时先复位（对齐生产的「集群恢复后手动复位」）。
	pkgcluster.ResetCircuit(id)
	row := db.TableCluster{
		ID: id, Name: name,
		ImportType: "token", ImportSecretInfo: "tok",
		APIServerURL: apiServerURL,
	}
	if err := d.Create(&row).Error; err != nil {
		t.Fatalf("插入集群行失败: %v", err)
	}
}

// fixInsertNamespaceCache 插一行命名空间缓存（kb_cluster_sync_data）。
func fixInsertNamespaceCache(t *testing.T, d *gorm.DB, id, clusterID, group, resource, name string) {
	t.Helper()
	row := db.TableClusterSyncData{
		ID: id, ClusterID: clusterID, ClusterSyncTaskID: "task-" + id,
		K8sUID: "uid-" + id, K8sAPIGroup: group, K8sAPIVersion: "v1",
		K8sKind: "Namespace", K8sResourceName: resource,
		K8sName:                  name,
		ClusterIDAndK8sNamespace: clusterID + "/" + name,
	}
	if err := d.Create(&row).Error; err != nil {
		t.Fatalf("插入命名空间缓存行失败: %v", err)
	}
}

// fixGrantScope 给用户授一条角色规则（scopeType=namespace/cluster）。
func fixGrantScope(t *testing.T, d *gorm.DB, userID, scopeType, scopeCluster, scopeNamespace, rules string) {
	t.Helper()
	group := db.TableGroup{ID: "g-" + userID, Name: "g-" + userID, Status: "enabled"}
	if err := d.Create(&group).Error; err != nil {
		t.Fatalf("插入用户组失败: %v", err)
	}
	role := db.TableRole{
		ID: "r-" + userID, Name: "r-" + userID, ScopeType: scopeType, Rules: rules,
	}
	if err := d.Create(&role).Error; err != nil {
		t.Fatalf("插入角色失败: %v", err)
	}
	// kb_u_group_role.scope_namespace 是 NOT NULL，模型又带 default 标签
	// ⇒ gorm 会省略零值列，sqlite 直接报 NOT NULL 约束失败 ⇒ 这里用裸 SQL 显式写值。
	if err := d.Exec(
		"INSERT INTO kb_u_group_role (id, kb_group_id, kb_role_id, scope_cluster, scope_namespace, create_time, resource_version, deleted) "+
			"VALUES (?, ?, ?, ?, ?, datetime('now'), 0, 0)",
		"gr-"+userID, group.ID, role.ID, scopeCluster, scopeNamespace,
	).Error; err != nil {
		t.Fatalf("插入用户组角色失败: %v", err)
	}
	member := db.TableUserGroup{
		ID: "ug-" + userID, KBUserID: userID, KBUserSource: "dao",
		KBGroupID: group.ID, Status: "enabled",
	}
	if err := d.Create(&member).Error; err != nil {
		t.Fatalf("插入用户组成员失败: %v", err)
	}
	// 授权装配的 SQL 是 "expiry_date > now()"（sqlite 的 now() 返回 UTC 文本），
	// 这里直接写成 sqlite 的 datetime 文本，避免时区/类型差异把成员行滤掉。
	if err := d.Exec("UPDATE kb_u_user_group SET expiry_date = datetime('now', '+10 years') WHERE id = ?",
		member.ID).Error; err != nil {
		t.Fatalf("更新成员有效期失败: %v", err)
	}
}

// fixEnvelopeMessage 取信封里的 message 字段。
func fixEnvelopeMessage(t *testing.T, c *app.RequestContext) string {
	t.Helper()
	var env struct {
		Message *string `json:"message"`
		Code    int     `json:"code"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, c.Response.Body())
	}
	if env.Message == nil {
		return ""
	}
	return *env.Message
}

// fixSelectNamespaceNames 从响应信封里取出命名空间名列表。
func fixSelectNamespaceNames(t *testing.T, c *app.RequestContext) []string {
	t.Helper()
	var env struct {
		Code int `json:"code"`
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, c.Response.Body())
	}
	if env.Code != http.StatusOK {
		t.Fatalf("信封 code = %d, want 200 (body=%s)", env.Code, c.Response.Body())
	}
	out := make([]string, 0, len(env.Data))
	for _, item := range env.Data {
		out = append(out, item.Name)
	}
	return out
}

// ---------- 修复 1：select-namespace 不再恒返回空数组 ----------

// 断言 select-namespace 的数据面：本集群 + 核心组 + namespaces 资源、
// 按名字升序、同名去重。
func TestSelectNamespaceListsCachedNamespaces(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableClusterSyncData{})
	fixInsertNamespaceCache(t, d, "1", "c1", "", "namespaces", "default")
	fixInsertNamespaceCache(t, d, "2", "c1", "", "namespaces", "default") // 同名 ⇒ 去重
	fixInsertNamespaceCache(t, d, "3", "c1", "", "namespaces", "kube-system")
	fixInsertNamespaceCache(t, d, "4", "c1", "", "namespaces", "aaa")           // 排序：aaa 在最前
	fixInsertNamespaceCache(t, d, "5", "c2", "", "namespaces", "other-cluster") // 别的集群
	fixInsertNamespaceCache(t, d, "6", "c1", "", "pods", "zzz-pod")             // 别的资源
	fixInsertNamespaceCache(t, d, "7", "c1", "apps", "namespaces", "app-ns")    // 非核心组

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/select-namespace?clusterId=c1")
	s.selectNamespace(context.Background(), c, &cluster.ClusterCacheControllerSelectNamespaceReq{ClusterId: "c1"})

	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	got := fixSelectNamespaceNames(t, c)
	want := []string{"aaa", "default", "kube-system"}
	if len(got) != len(want) {
		t.Fatalf("命名空间列表 = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("命名空间列表 = %v, want %v", got, want)
		}
	}
}

// 未知集群 ⇒ 空列表（原版 SQL 匹配不到任何行）。
func TestSelectNamespaceUnknownClusterReturnsEmptyList(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableClusterSyncData{})
	fixInsertNamespaceCache(t, d, "1", "c1", "", "namespaces", "default")

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/select-namespace?clusterId=unknown")
	s.selectNamespace(context.Background(), c, &cluster.ClusterCacheControllerSelectNamespaceReq{ClusterId: "unknown"})

	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	if got := fixSelectNamespaceNames(t, c); len(got) != 0 {
		t.Fatalf("未知集群的命名空间列表 = %v, want []", got)
	}
}

// authApiGroup 缺席 ⇒ 全收（不做授权过滤）。
func TestSelectNamespaceWithoutAuthApiGroupReturnsAll(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableClusterSyncData{})
	fixInsertNamespaceCache(t, d, "1", "c1", "", "namespaces", "default")
	fixInsertNamespaceCache(t, d, "2", "c1", "", "namespaces", "kube-system")

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/select-namespace?clusterId=c1")
	s.selectNamespace(context.Background(), c, &cluster.ClusterCacheControllerSelectNamespaceReq{ClusterId: "c1"})

	got := fixSelectNamespaceNames(t, c)
	if len(got) != 2 || got[0] != "default" || got[1] != "kube-system" {
		t.Fatalf("命名空间列表 = %v, want [default kube-system]", got)
	}
}

// authApiGroup 在场 ⇒ 逐条按命名空间作用域授权过滤。
func TestSelectNamespaceFiltersByNamespaceAuthority(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableClusterSyncData{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{})
	fixInsertNamespaceCache(t, d, "1", "c1", "", "namespaces", "default")
	fixInsertNamespaceCache(t, d, "2", "c1", "", "namespaces", "kube-system")
	// 只授 apps/deployments 在 c1 的 default 命名空间上的 list 权限。
	fixGrantScope(t, d, "u1", "namespace", "c1", "default",
		"{\"rules\":[{\"apiGroup\":\"apps\",\"resource\":\"deployments\",\"verbs\":[\"get\",\"list\"]}]}")

	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
	c := newFixCtx(http.MethodGet,
		"/api/cluster.kuboard.cn/v4/cluster-cache/select-namespace?clusterId=c1&authApiGroup=apps&authResource=deployments&authVerb=list")
	s.selectNamespace(ctx, c, &cluster.ClusterCacheControllerSelectNamespaceReq{
		ClusterId:    "c1",
		AuthApiGroup: "apps",
		AuthResource: "deployments",
		AuthVerb:     "list",
	})

	got := fixSelectNamespaceNames(t, c)
	if len(got) != 1 || got[0] != "default" {
		t.Fatalf("授权过滤后命名空间 = %v, want [default]", got)
	}
}

// authApiGroup 在场但未登录 ⇒ 401（与 selectCluster 同一口径）。
func TestSelectNamespaceWithAuthApiGroupRequiresLogin(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableClusterSyncData{})
	fixInsertNamespaceCache(t, d, "1", "c1", "", "namespaces", "default")

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster-cache/select-namespace?clusterId=c1&authApiGroup=apps")
	s.selectNamespace(context.Background(), c, &cluster.ClusterCacheControllerSelectNamespaceReq{
		ClusterId:    "c1",
		AuthApiGroup: "apps",
		AuthResource: "deployments",
		AuthVerb:     "list",
	})

	if c.Response.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d, want 401 (body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
}

// ---------- 修复 2：写操作后触发临时增量同步 ----------

// polling 类资源（namespaces）写成功后应立刻补一次增量同步：
// 缓存表出现该对象，且同步任务的 incremental_sync_cycle_count +1。
func TestK8sProxyWriteTriggersTemporarySync(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})

	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("{\"kind\":\"Namespace\"}"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"metadata\":{\"resourceVersion\":\"7\"},\"items\":[{\"metadata\":{\"uid\":\"ns-uid-1\",\"name\":\"default\",\"resourceVersion\":\"7\"}}]}"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)
	task := db.TableClusterSyncTask{
		ID: "t1", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1",
		K8sKind: "Namespace", K8sResourceName: "namespaces", FullSyncStatus: "success",
	}
	if err := d.Create(&task).Error; err != nil {
		t.Fatalf("插入同步任务行失败: %v", err)
	}

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodPost, "/k8s-api/c1/api/v1/namespaces")
	fixJSONBody(c, "{\"kind\":\"Namespace\"}")
	s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerPostReq{ClusterId: "c1"}, http.MethodPost)

	if c.Response.StatusCode() != http.StatusCreated {
		t.Fatalf("状态码 = %d, want 201（上游状态原样透传）(body=%s)", c.Response.StatusCode(), c.Response.Body())
	}
	reqs := srv.recorded()
	if len(reqs) == 0 || reqs[0].Method != http.MethodPost || reqs[0].URI != "/api/v1/namespaces" {
		t.Fatalf("转发请求 = %+v, want POST /api/v1/namespaces", reqs)
	}

	// 临时增量同步是异步触发的 ⇒ 轮询等缓存行出现。
	rows := fixWaitSyncData(t, d, "c1", "namespaces", 5*time.Second)
	if rows[0].K8sName != "default" {
		t.Fatalf("缓存行 k8s_name = %q, want default", rows[0].K8sName)
	}
	// ⚠️ 计数器的自增发生在**缓存行写完之后**（biz/service/cluster_sync.go 末尾
	// 那条 Updates 把 incremental_sync_cycle_count + 1）⇒ 「缓存行已出现」
	// **不等于**「计数器已自增」⇒ 读一次就断言会读到窗口里的旧值 0
	// ⇒ 用例偶发红（主干 CI 实测中招：k8s_proxy_fix_test.go:395）。
	// ⇒ 这里等计数器到位再断言。
	if got := fixWaitSyncCycleCount(t, d, "t1", 1, 5*time.Second); got != 1 {
		t.Fatalf("incremental_sync_cycle_count = %d, want 1（临时同步应跑过一轮）", got)
	}
}

// watch 类资源（pods）写成功后**不**触发临时同步（原版只对 polling 类触发）。
// 同一环境里 polling 类确实触发了 ⇒ 两条断言合起来说明判定按 syncType 生效。
func TestK8sProxyWriteDoesNotTriggerSyncForWatchResource(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})

	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"metadata\":{\"resourceVersion\":\"7\"},\"items\":[{\"metadata\":{\"uid\":\"ns-uid-1\",\"name\":\"default\",\"resourceVersion\":\"7\"}}]}"))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pods":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"metadata\":{\"resourceVersion\":\"8\"},\"items\":[{\"metadata\":{\"uid\":\"pod-uid-1\",\"name\":\"p1\",\"resourceVersion\":\"8\"}}]}"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)
	for _, task := range []db.TableClusterSyncTask{
		{ID: "t1", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1",
			K8sKind: "Namespace", K8sResourceName: "namespaces", FullSyncStatus: "success"},
		{ID: "t2", ClusterID: "c1", K8sAPIGroup: "", K8sAPIVersion: "v1",
			K8sKind: "Pod", K8sResourceName: "pods", FullSyncStatus: "success"},
	} {
		row := task
		if err := d.Create(&row).Error; err != nil {
			t.Fatalf("插入同步任务行失败: %v", err)
		}
	}

	s := &Services{DB: d, Cfg: &config.Config{}}
	// polling 资源：应触发
	c1 := newFixCtx(http.MethodPost, "/k8s-api/c1/api/v1/namespaces")
	s.k8sProxy(context.Background(), c1, &k8s.KubeApiControllerPostReq{ClusterId: "c1"}, http.MethodPost)
	// watch 资源：不应触发
	c2 := newFixCtx(http.MethodPost, "/k8s-api/c1/api/v1/namespaces/ns/pods")
	s.k8sProxy(context.Background(), c2, &k8s.KubeApiControllerPostReq{ClusterId: "c1"}, http.MethodPost)

	fixWaitSyncData(t, d, "c1", "namespaces", 5*time.Second)

	var pods []db.TableClusterSyncData
	if err := d.Where("cluster_id = ? AND k8s_resource_name = ?", "c1", "pods").Find(&pods).Error; err != nil {
		t.Fatalf("查询 pods 缓存行失败: %v", err)
	}
	if len(pods) != 0 {
		t.Fatalf("pods 是 watch 类资源，不应触发临时同步，却有 %d 行缓存", len(pods))
	}
}

// ---------- 修复 3：转发路径与 RBAC 判定都用原始请求路径 ----------

// 转发路径必须保留原始转义：%2F 不能被解码成 "/"（Servlet 原始 URI 语义）。
func TestK8sProxyForwardsOriginalEscapedPath(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/pods%2Ffoo")
	s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)

	reqs := srv.recorded()
	if len(reqs) != 1 {
		t.Fatalf("转发请求数 = %d, want 1", len(reqs))
	}
	if reqs[0].URI != "/api/v1/pods%2Ffoo" {
		t.Fatalf("转发路径 = %q, want %q（原始转义必须保留，不能被解码成 /）",
			reqs[0].URI, "/api/v1/pods%2Ffoo")
	}
}

// RBAC 判定对象必须是**原始路径**解析出的资源名：
// "pods%2Ffoo" 是独立资源（无规则 ⇒ 拒绝），不能被解码成 pods 的子资源。
func TestK8sProxyRBACUsesOriginalPathResource(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)
	// 只授 api->pods 的 list 权限（核心组在授权规则里写作 "api"，与原版一致）。
	fixGrantScope(t, d, "u1", "cluster", "c1", "",
		"{\"rules\":[{\"apiGroup\":\"api\",\"resource\":\"pods\",\"verbs\":[\"get\",\"list\"]}]}")

	s := &Services{DB: d, Cfg: &config.Config{}}
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})

	// 对照组：普通 pods 路径 ⇒ 放行
	ok := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/pods")
	s.k8sProxy(ctx, ok, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)
	if ok.Response.StatusCode() != http.StatusOK {
		t.Fatalf("普通 pods 路径状态码 = %d, want 200 (body=%s)", ok.Response.StatusCode(), ok.Response.Body())
	}

	// 变体：%2F 形态 ⇒ 资源名 "pods%2Ffoo" 无规则 ⇒ 401
	denied := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/pods%2Ffoo")
	s.k8sProxy(ctx, denied, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)
	if denied.Response.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("pods%%2Ffoo 状态码 = %d, want 401（资源名未被解码 ⇒ 无规则 ⇒ 拒绝）(body=%s)",
			denied.Response.StatusCode(), denied.Response.Body())
	}
}

// ---------- 修复 4：/k8s-api 响应带 Kb-Cluster-Name ----------

// 5 个方法都要带 Kb-Cluster-Name（原版 setClusterNameHeader）。
func TestK8sProxyResponseHasKbClusterNameHeader(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	cases := []struct {
		name   string
		method string
		uri    string
	}{
		{"GET", http.MethodGet, "/k8s-api/c1/api/v1/pods"},
		{"POST", http.MethodPost, "/k8s-api/c1/api/v1/namespaces"},
		{"PUT", http.MethodPut, "/k8s-api/c1/api/v1/namespaces/ns"},
		{"PATCH", http.MethodPatch, "/k8s-api/c1/api/v1/namespaces/ns"},
		{"DELETE", http.MethodDelete, "/k8s-api/c1/api/v1/namespaces/ns"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFixCtx(tc.method, tc.uri)
			s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, tc.method)
			if got := c.Response.Header.Get("Kb-Cluster-Name"); got != "cluster-one" {
				t.Fatalf("Kb-Cluster-Name = %q, want %q", got, "cluster-one")
			}
		})
	}
}

// ---------- 修复 5：转发头过滤口径 ----------

// Upgrade 与 Kb-Log-Level 不得转发给 apiserver；普通头原样转发。
func TestK8sProxyFiltersUpgradeAndKbLogLevelHeaders(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/pods")
	c.Request.Header.Set("Upgrade", "websocket")
	c.Request.Header.Set("Kb-Log-Level", "debug")
	c.Request.Header.Set("X-Keep", "yes")
	s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)

	reqs := srv.recorded()
	if len(reqs) != 1 {
		t.Fatalf("转发请求数 = %d, want 1", len(reqs))
	}
	h := reqs[0].Header
	if v := h.Get("Upgrade"); v != "" {
		t.Fatalf("Upgrade 头不应转发给 apiserver，实际 = %q", v)
	}
	if v := h.Get("Kb-Log-Level"); v != "" {
		t.Fatalf("Kb-Log-Level 头不应转发给 apiserver，实际 = %q", v)
	}
	if v := h.Get("X-Keep"); v != "yes" {
		t.Fatalf("普通请求头应原样转发，实际 X-Keep = %q", v)
	}
}

// ---------- 修复 6：requestPath 的两个 400 分支 + %3D 替换 ----------

// 原版 requestPath()：路径长度 < 20，或剥掉集群段后没有 "/" ⇒ 400「请求路径不合法」。
func TestK8sProxyRejectsInvalidRequestPath(t *testing.T) {
	cases := []struct {
		name string
		uri  string
	}{
		{"路径不足 20 字符", "/k8s-api/c1"},
		{"集群段后只有一段", "/k8s-api/c1/x"},
		{"集群段后没有斜杠", "/k8s-api/clusterid12345"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFixTestDB(t)
			fixMigrate(t, d, &db.TableCluster{})
			s := &Services{DB: d, Cfg: &config.Config{}}
			c := newFixCtx(http.MethodGet, tc.uri)
			s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)

			if c.Response.StatusCode() != http.StatusBadRequest {
				t.Fatalf("状态码 = %d, want 400 (body=%s)", c.Response.StatusCode(), c.Response.Body())
			}
			if msg := fixEnvelopeMessage(t, c); msg != "请求路径不合法" {
				t.Fatalf("message = %q, want %q", msg, "请求路径不合法")
			}
		})
	}
}

// 原版 requestPath() 末尾把 "%3D" 换成 "="（对 path 与 query 都生效）。
func TestK8sProxyReplacesPercent3DInForwardPath(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/namespaces/ns/pods?labelSelector=a%3Db")
	s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)

	reqs := srv.recorded()
	if len(reqs) != 1 {
		t.Fatalf("转发请求数 = %d, want 1", len(reqs))
	}
	want := "/api/v1/namespaces/ns/pods?labelSelector=a=b"
	if reqs[0].URI != want {
		t.Fatalf("转发路径 = %q, want %q（原版把 %%3D 换成 =）", reqs[0].URI, want)
	}
}

// %25→% 是**原版缺陷**（裸 % 不是合法转义 ⇒ URL 解析失败）：
// 行为照抄原版 ⇒ 转发构造失败 ⇒ 502，且请求不会到达 apiserver。
func TestK8sProxyPercent25FollowsOriginalDefect(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/namespaces/ns/pods%25foo")
	s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)

	if c.Response.StatusCode() != http.StatusBadGateway {
		t.Fatalf("状态码 = %d, want 502（%%25→%% 造出裸 %% ⇒ URL 非法）(body=%s)",
			c.Response.StatusCode(), c.Response.Body())
	}
	if reqs := srv.recorded(); len(reqs) != 0 {
		t.Fatalf("转发请求数 = %d, want 0（URL 非法 ⇒ 不应发出请求）", len(reqs))
	}
}

// fixWaitSyncData 轮询等待某资源的缓存行出现（临时同步是异步触发的）。
func fixWaitSyncData(t *testing.T, d *gorm.DB, clusterID, resource string, timeout time.Duration) []db.TableClusterSyncData {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var rows []db.TableClusterSyncData
		if err := d.Where("cluster_id = ? AND k8s_resource_name = ?", clusterID, resource).Find(&rows).Error; err == nil && len(rows) > 0 {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待缓存行超时：cluster=%s resource=%s 未出现（写操作后未触发临时增量同步）", clusterID, resource)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// fixWaitSyncCycleCount 轮询等待某同步任务的增量同步轮次计数达到 want，返回读到的值。
//
// 为什么必须轮询而不是读一次：临时增量同步的落库顺序是
// **先写缓存行、后自增 incremental_sync_cycle_count**
// （biz/service/cluster_sync.go 末尾那条 Updates）⇒ 两个动作之间存在窗口，
// 「缓存行已出现」并不代表「这一轮已计数」。
// ⇒ 只等缓存行就断言计数器，会读到窗口里的旧值 ⇒ 用例偶发红。
func fixWaitSyncCycleCount(t *testing.T, d *gorm.DB, taskID string, want int64, timeout time.Duration) int64 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last int64
	for {
		var taskRow db.TableClusterSyncTask
		if err := d.Where("id = ?", taskID).First(&taskRow).Error; err == nil {
			last = taskRow.IncrementalSyncCycleCount
			if last >= want {
				return last
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 incremental_sync_cycle_count 达到 %d 超时：task=%s 当前=%d", want, taskID, last)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
