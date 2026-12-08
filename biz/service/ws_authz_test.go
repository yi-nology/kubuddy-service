package service

// exec 终端 / 日志流 WebSocket 的 RBAC 鉴权回归测试。
//
// 缺陷背景：logstream / execws 两个 handler 此前**只做 JWT 认证**（证明"是谁"），
// 不做授权判定（证明"能做什么"）⇒ 任何持合法 JWT 的用户（哪怕对所有集群零授权）
// 都能读任意命名空间的 Pod 日志、或进入任意 Pod 执行命令。
//
// 本文件钉住修复后的行为：
//   - 无授权：logstream 返回 403 且**上游调用次数为 0**；execws 握手被拒（403）且上游未被连；
//   - 有授权：放行，上游被真实调用一次（假上游计数 > 0）；
//   - 授权语义细节：cluster 取 clusterId.split(".")[0]；exec 要的是 create 动词。
//
// 测试不依赖外部数据库：用自建的 database/sql 驱动做"内存假库"，只回答本用例
// 关心的三类查询（kb_system_config / kb_cluster / 授权 JOIN）。
// 为什么不引 sqlite / sqlmock：会新增第三方依赖（工程纪律），故自建最小驱动；
// 遇到未预期的 SQL 一律报错 ⇒ 断言不会假绿。

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

const (
	wsNamespace = "default"
	wsPodName   = "p1"
)

// wsClusterFixture 是一次用例的集群标识。
//
// clusterID 故意带域名后缀：授权模型按 split(".")[0] 匹配（原版同形），
// clusterKey 就是那一段。每个用例用独立 clusterID ⇒ 集群健康熔断器
// （按 clusterId 维护的进程级状态）不会在用例之间串扰。
type wsClusterFixture struct {
	clusterID  string
	clusterKey string
}

var wsClusterSeq atomic.Int64

func newWSClusterFixture(t *testing.T) wsClusterFixture {
	t.Helper()
	key := fmt.Sprintf("c1-%d", wsClusterSeq.Add(1))
	return wsClusterFixture{clusterID: key + ".test.local", clusterKey: key}
}

// ---------------------------------------------------------------------------
// 内存假库
// ---------------------------------------------------------------------------

// wsFakeAuthRow 是授权 JOIN 查询返回的一行（对齐 pkg/authz 的扫描行结构）。
type wsFakeAuthRow struct {
	scopeCluster   string
	scopeNamespace string
	roleScopeType  string
	roleRules      string
}

// wsFakeDB 是假库的查询路由表。
type wsFakeDB struct {
	clusterID  string // kb_cluster 行的 id
	clusterURL string // kb_cluster 行的 api_server_url（指向假上游）
	systemConf string // kb_system_config 行（ConfigAuthToken 的 JSON）
	// authRows：userID → 该用户的角色规则行（空 ⇒ 零授权）。
	authRows map[string][]wsFakeAuthRow
}

// query 按 SQL 文本里的表名路由到对应假数据。
func (f *wsFakeDB) query(query string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "kb_system_config"):
		return f.systemConfigRows(args), nil
	case strings.Contains(query, "kb_cluster"):
		return f.clusterRows(args), nil
	case strings.Contains(query, "kb_u_group_role"):
		return f.authRowsFor(args), nil
	}
	return nil, fmt.Errorf("wsFakeDB 遇到未预期的查询: %s", query)
}

func (f *wsFakeDB) systemConfigRows(args []driver.NamedValue) driver.Rows {
	cols := []string{"id", "name", "value", "is_current", "is_inject",
		"target_type", "target_service", "create_time", "update_time", "resource_version"}
	if wsArgString(args, 0) != "ConfigAuthToken" {
		return &wsFakeRows{cols: cols}
	}
	now := time.Now()
	return &wsFakeRows{cols: cols, vals: [][]driver.Value{{
		"00000000100", "ConfigAuthToken", f.systemConf, true, false,
		"kuboard", "kuboard", now, now, int64(0),
	}}}
}

func (f *wsFakeDB) clusterRows(args []driver.NamedValue) driver.Rows {
	cols := []string{"id", "name", "import_type", "import_secret_info", "api_server_url",
		"api_server_skip_verify_hostname", "create_time", "update_time", "resource_version"}
	// 只认完整 clusterId ⇒ 顺带钉住"查库用完整 id、鉴权用第一段"这一既有语义。
	if wsArgString(args, 0) != f.clusterID {
		return &wsFakeRows{cols: cols}
	}
	now := time.Now()
	return &wsFakeRows{cols: cols, vals: [][]driver.Value{{
		f.clusterID, "fake-cluster", "token", "fake-token", f.clusterURL, false,
		now, now, int64(0),
	}}}
}

func (f *wsFakeDB) authRowsFor(args []driver.NamedValue) driver.Rows {
	cols := []string{"scope_cluster", "scope_namespace", "role_scope_type", "role_rules"}
	rows := f.authRows[wsArgString(args, 0)]
	if len(rows) == 0 {
		return &wsFakeRows{cols: cols}
	}
	vals := make([][]driver.Value, 0, len(rows))
	for _, r := range rows {
		vals = append(vals, []driver.Value{r.scopeCluster, r.scopeNamespace, r.roleScopeType, r.roleRules})
	}
	return &wsFakeRows{cols: cols, vals: vals}
}

// wsArgString 取第 i 个查询参数（字符串）。
func wsArgString(args []driver.NamedValue, i int) string {
	if i >= len(args) {
		return ""
	}
	v, _ := args[i].Value.(string)
	return v
}

// wsFakeRows 是 driver.Rows 的最小实现。
type wsFakeRows struct {
	cols []string
	vals [][]driver.Value
	pos  int
}

func (r *wsFakeRows) Columns() []string { return r.cols }
func (r *wsFakeRows) Close() error      { return nil }

func (r *wsFakeRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.vals) {
		return io.EOF
	}
	copy(dest, r.vals[r.pos])
	r.pos++
	return nil
}

// wsFakeDriver / wsFakeConn / wsFakeConnector：自建 database/sql 驱动。
type wsFakeDriver struct{ db *wsFakeDB }

func (d *wsFakeDriver) Open(string) (driver.Conn, error) {
	return &wsFakeConn{db: d.db}, nil
}

type wsFakeConn struct{ db *wsFakeDB }

// closeWSResp 关闭握手响应体（bodyclose 闸）。
// 成功路径 gorilla 已把 resp.Body 换成 NopCloser（client.go:421），关闭无副作用。
func closeWSResp(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func (c *wsFakeConn) Prepare(query string) (driver.Stmt, error) {
	return nil, fmt.Errorf("wsFakeConn 不支持 Prepare: %s", query)
}
func (c *wsFakeConn) Close() error { return nil }
func (c *wsFakeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("wsFakeConn 不支持事务")
}

// QueryContext / ExecContext 是 database/sql 的可选接口，实现了就能短路到假数据。
func (c *wsFakeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.db.query(query, args)
}
func (c *wsFakeConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	return nil, fmt.Errorf("wsFakeConn 不支持 Exec: %s", query)
}
func (c *wsFakeConn) Ping(context.Context) error { return nil }

type wsFakeConnector struct{ db *wsFakeDB }

func (c wsFakeConnector) Connect(context.Context) (driver.Conn, error) {
	return &wsFakeConn{db: c.db}, nil
}
func (c wsFakeConnector) Driver() driver.Driver { return &wsFakeDriver{} }

// ---------------------------------------------------------------------------
// 测试脚手架
// ---------------------------------------------------------------------------

var (
	wsKeyOnce sync.Once
	wsKeyPEM  struct {
		priv string
		pub  string
		err  error
	}
)

// wsTestKeyPair 返回全套用例共用的 RSA 密钥对（只生成一次）。
func wsTestKeyPair(t *testing.T) *auth.KeyPair {
	t.Helper()
	wsKeyOnce.Do(func() {
		wsKeyPEM.priv, wsKeyPEM.pub, wsKeyPEM.err = auth.GenerateKeyPair(2048)
	})
	if wsKeyPEM.err != nil {
		t.Fatalf("生成测试密钥对失败: %v", wsKeyPEM.err)
	}
	priv, err := auth.ParsePrivateKey(wsKeyPEM.priv)
	if err != nil {
		t.Fatalf("解析测试私钥失败: %v", err)
	}
	pub, err := auth.ParsePublicKey(wsKeyPEM.pub)
	if err != nil {
		t.Fatalf("解析测试公钥失败: %v", err)
	}
	return &auth.KeyPair{Private: priv, Public: pub}
}

// wsTestServices 用假库装配 Services（JWT 密钥也走 kb_system_config）。
func wsTestServices(t *testing.T, fake *wsFakeDB) *Services {
	t.Helper()
	// 权限缓存是**进程级**、按 (source, userID) 复用（pkg/auth/authority.go:228
	// GetAuthority）：本包多个用例都用同一个 "u-log" + 各自的假库 ⇒ 先跑的
	// 用例会把它的授权结果留在缓存里，后跑的用例拿着别人的权威判定 ⇒ 403。
	// 症状是「单独跑都绿、一起跑必红」，与业务代码无关。
	// 每个用例装配假库前清空缓存，夹具之间零耦合。
	auth.EvictAllAuthority()
	wsTestKeyPair(t) // 确保密钥对已生成（下面直接取 PEM 文本写入系统配置）
	conf := auth.ConfigAuthToken{
		AuthTimeSalt:       strings.Repeat("s", 32),
		JWTTokenPrivateKey: wsKeyPEM.priv,
		JWTTokenPublicKey:  wsKeyPEM.pub,
	}
	buf, err := json.Marshal(conf)
	if err != nil {
		t.Fatalf("序列化 ConfigAuthToken 失败: %v", err)
	}
	fake.systemConf = string(buf)

	sqlDB := sql.OpenDB(wsFakeConnector{db: fake})
	gormDB, err := gorm.Open(mysql.New(mysql.Config{
		Conn: sqlDB,
		// 跳过 SELECT VERSION()：假库不提供该查询。
		SkipInitializeWithVersion: true,
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("构造假库失败: %v", err)
	}
	store := sysconf.New(gormDB)
	return &Services{DB: gormDB, Keys: auth.NewKeyManager(store), Conf: store}
}

// wsTestToken 用测试密钥签一个合法 JWT（sub = 用户 ID，与生产口径一致）。
func wsTestToken(t *testing.T, kp *auth.KeyPair, userID string) string {
	t.Helper()
	tok, err := kp.Issue(userID, "tester", "dao", "tok-"+userID, false, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("签发测试令牌失败: %v", err)
	}
	return tok
}

// wsRoleRule 生成一条命名空间作用域的角色规则 JSON。
//
// apiGroup 用 "api"：核心资源（pods/log、pods/exec）在原版权限项里
// groupName 就是 "api"（AuthorityOptionServiceNamespace.json）；
// 原版 evaluate 只把**请求侧**的 group "" 归一成 "api"，规则侧原样建键。
func wsRoleRule(resource string, verbs ...string) string {
	quoted := make([]string, 0, len(verbs))
	for _, v := range verbs {
		quoted = append(quoted, fmt.Sprintf("%q", v))
	}
	return fmt.Sprintf("{\"rules\":[{\"apiGroup\":\"api\",\"resource\":%q,\"verbs\":[%s]}]}",
		resource, strings.Join(quoted, ","))
}

// wsNewLogUpstream 起假日志上游并返回调用计数指针。
func wsNewLogUpstream(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "fake-log-line\n")
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// wsNewExecUpstream 起假 apiserver exec 上游（可升级为 WS）并返回连接计数指针。
func wsNewExecUpstream(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	up := websocket.Upgrader{
		Subprotocols: []string{k8sExecSubProtocol},
		CheckOrigin:  func(*http.Request) bool { return true },
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		// 立刻收尾：让后端泵 A 结束、handler 返回（测试不依赖终端输出内容）。
		time.Sleep(50 * time.Millisecond)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// wsDoLogStream 打一次日志流请求。
func wsDoLogStream(t *testing.T, baseURL, clusterID, token string) *http.Response {
	t.Helper()
	u := baseURL + "/k8s-ws/logstream?clusterId=" + clusterID +
		"&namespace=" + wsNamespace + "&podName=" + wsPodName
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	return resp
}

// wsExecURL 生成 exec 终端的浏览器侧 URL。
func wsExecURL(baseURL, clusterID, token string) string {
	return "ws" + strings.TrimPrefix(baseURL, "http") +
		"/k8s-ws/" + clusterID + "/api/v1/namespaces/" + wsNamespace +
		"/pods/" + wsPodName + "/exec" +
		"?stdin=true&stdout=true&stderr=true&tty=true&access_token=" + token
}

// ---------------------------------------------------------------------------
// 日志流：鉴权
// ---------------------------------------------------------------------------

// 零授权用户 ⇒ 403，且**绝不能**发起上游 pods/log 请求。
func TestLogStreamHandlerDenied_NoUpstreamCall(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	up, hits := wsNewLogUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: up.URL,
		authRows:   map[string][]wsFakeAuthRow{"u-none": nil},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	ts := httptest.NewServer(http.HandlerFunc(svc.handleLogStream))
	defer ts.Close()

	resp := wsDoLogStream(t, ts.URL, clusterID, wsTestToken(t, kp, "u-none"))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("零授权用户应得 403，实际 %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被调用了 %d 次（零授权时必须为 0）", got)
	}
}

// 有 pods/log + get 授权 ⇒ 放行，上游被真实调用一次。
func TestLogStreamHandlerAllowed_UpstreamCalled(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	clusterKey := cf.clusterKey
	up, hits := wsNewLogUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: up.URL,
		authRows: map[string][]wsFakeAuthRow{
			"u-log": {{
				scopeCluster:   clusterKey,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/log", "get"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	ts := httptest.NewServer(http.HandlerFunc(svc.handleLogStream))
	defer ts.Close()

	resp := wsDoLogStream(t, ts.URL, clusterID, wsTestToken(t, kp, "u-log"))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("有 pods/log+get 授权的用户应被放行，实际 %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "fake-log-line") {
		t.Fatalf("未透传上游日志内容: %q", body)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("上游应被调用 1 次，实际 %d", got)
	}
}

// 授权按 clusterId.split(".")[0] 匹配：授权挂在完整 clusterId 上不命中。
func TestLogStreamHandlerAuthzUsesFirstSegmentOfClusterID(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	up, hits := wsNewLogUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: up.URL,
		authRows: map[string][]wsFakeAuthRow{
			// 授权挂在完整 clusterId（c1.test.local）⇒ 与第一段（c1）不匹配 ⇒ 必须拒绝。
			"u-full-cluster": {{
				scopeCluster:   clusterID,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/log", "get"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	ts := httptest.NewServer(http.HandlerFunc(svc.handleLogStream))
	defer ts.Close()

	resp := wsDoLogStream(t, ts.URL, clusterID, wsTestToken(t, kp, "u-full-cluster"))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("授权挂在完整 clusterId 上时不应放行，实际 %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被调用了 %d 次（应被拒绝，必须为 0）", got)
	}
}

// 动词必须是 get：只授 list 不放行。
func TestLogStreamHandlerRequiresGetVerb(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	clusterKey := cf.clusterKey
	up, hits := wsNewLogUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: up.URL,
		authRows: map[string][]wsFakeAuthRow{
			"u-list": {{
				scopeCluster:   clusterKey,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/log", "list"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	ts := httptest.NewServer(http.HandlerFunc(svc.handleLogStream))
	defer ts.Close()

	resp := wsDoLogStream(t, ts.URL, clusterID, wsTestToken(t, kp, "u-list"))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("只有 list 动词时不应放行，实际 %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被调用了 %d 次（应被拒绝，必须为 0）", got)
	}
}

// 未认证（无令牌）⇒ 401，且不触达上游。
func TestLogStreamHandlerUnauthenticated_NoUpstreamCall(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	up, hits := wsNewLogUpstream(t)
	fake := &wsFakeDB{clusterID: clusterID, clusterURL: up.URL}
	svc := wsTestServices(t, fake)

	ts := httptest.NewServer(http.HandlerFunc(svc.handleLogStream))
	defer ts.Close()

	resp := wsDoLogStream(t, ts.URL, clusterID, "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应得 401，实际 %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被调用了 %d 次（未认证时必须为 0）", got)
	}
}

// ---------------------------------------------------------------------------
// exec 终端：鉴权
// ---------------------------------------------------------------------------

// 零授权用户 ⇒ 握手被拒（403），且上游 apiserver 未被连接。
func TestExecWSHandlerDenied_HandshakeRejected(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	kube, hits := wsNewExecUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: kube.URL,
		authRows:   map[string][]wsFakeAuthRow{"u-none": nil},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerExecWSRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsExecURL(ts.URL, clusterID, wsTestToken(t, kp, "u-none")), nil)
	defer closeWSResp(resp)
	if err == nil {
		_ = conn.Close()
		t.Fatal("零授权用户的 exec 握手应被拒绝")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("握手应以 403 被拒，实际 resp=%v err=%v", resp, err)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被连接了 %d 次（零授权时必须为 0）", got)
	}
}

// 有 pods/exec + create 授权 ⇒ 握手成功，上游被真实连接一次。
func TestExecWSHandlerAllowed_HandshakeAccepted(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	clusterKey := cf.clusterKey
	kube, hits := wsNewExecUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: kube.URL,
		authRows: map[string][]wsFakeAuthRow{
			"u-exec": {{
				scopeCluster:   clusterKey,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/exec", "create"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerExecWSRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsExecURL(ts.URL, clusterID, wsTestToken(t, kp, "u-exec")), nil)
	defer closeWSResp(resp)
	if err != nil {
		t.Fatalf("有 pods/exec+create 授权的用户握手应成功: err=%v resp=%v", err, resp)
	}
	defer func() { _ = conn.Close() }()

	deadline := time.Now().Add(3 * time.Second)
	for atomic.LoadInt32(hits) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("上游未收到 exec 连接")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// exec 要的是 create 动词：只授 get 必须拒绝。
func TestExecWSHandlerRequiresCreateVerb(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	clusterKey := cf.clusterKey
	kube, hits := wsNewExecUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: kube.URL,
		authRows: map[string][]wsFakeAuthRow{
			"u-exec-get": {{
				scopeCluster:   clusterKey,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/exec", "get"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerExecWSRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsExecURL(ts.URL, clusterID, wsTestToken(t, kp, "u-exec-get")), nil)
	defer closeWSResp(resp)
	if err == nil {
		_ = conn.Close()
		t.Fatal("只有 get 动词时 exec 握手应被拒绝")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("握手应以 403 被拒，实际 resp=%v err=%v", resp, err)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被连接了 %d 次（应被拒绝，必须为 0）", got)
	}
}

// pods/log 的授权不能用来进 exec 终端（资源维度必须分开）。
func TestExecWSHandlerRejectsPodsLogAuthority(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID
	clusterKey := cf.clusterKey
	kube, hits := wsNewExecUpstream(t)
	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: kube.URL,
		authRows: map[string][]wsFakeAuthRow{
			"u-log-only": {{
				scopeCluster:   clusterKey,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/log", "get"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	mux := http.NewServeMux()
	svc.registerExecWSRoute(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(wsExecURL(ts.URL, clusterID, wsTestToken(t, kp, "u-log-only")), nil)
	defer closeWSResp(resp)
	if err == nil {
		_ = conn.Close()
		t.Fatal("只有 pods/log 授权时 exec 握手应被拒绝")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("握手应以 403 被拒，实际 resp=%v err=%v", resp, err)
	}
	if got := atomic.LoadInt32(hits); got != 0 {
		t.Fatalf("上游被连接了 %d 次（应被拒绝，必须为 0）", got)
	}
}

// 兜底：鉴权用的 ApiResource 形态与原版同形（防止将来被改歪）。
func TestWSApiResourceShapeMatchesOriginal(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterKey := cf.clusterKey
	authority := &authz.Authority{
		Kubuddy: map[string]map[string]bool{},
		Cluster: map[string]map[string]map[string]bool{},
		Namespace: map[string]map[string]map[string]bool{
			"api->pods/log":  {clusterKey + "->" + wsNamespace: {"get": true}},
			"api->pods/exec": {clusterKey + "->" + wsNamespace: {"create": true}},
		},
	}
	logRes := &authz.ApiResource{
		ScopeType:   authz.ScopeNamespace,
		Group:       "",
		Resource:    "pods/log",
		Verb:        authz.VerbGet,
		Cluster:     clusterKey,
		Namespace:   wsNamespace,
		ContainsUID: true,
		Acceptable:  true,
	}
	if !authority.Evaluate(logRes) {
		t.Fatal("pods/log + get 应被放行")
	}
	execRes := &authz.ApiResource{
		ScopeType:   authz.ScopeNamespace,
		Group:       "",
		Resource:    "pods/exec",
		Verb:        authz.VerbCreate,
		Cluster:     clusterKey,
		Namespace:   wsNamespace,
		ContainsUID: true,
		Acceptable:  true,
	}
	if !authority.Evaluate(execRes) {
		t.Fatal("pods/exec + create 应被放行")
	}
}
