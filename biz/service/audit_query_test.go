package service

// 审计查询对外接口（ISSUE-27）的单测。
//
// 覆盖判据里能离线验证的部分：
//   - 判据 1：按时间范围 + 游标翻页返回事件，平台不需要知道物理分表
//     （跨两个月的表合并成一条流；不存在的月表被跳过）；
//   - 判据 3：事件带跨月唯一标识（event_id；存量月表缺该列时降级用主键 id）；
//   - 判据 4：排序 tiebreaker（req_time ASC, id ASC）+ 游标翻页不漏不重；
//   - 边界：参数非法 / 游标非法 / 游标与范围不匹配 / 游标越界 / 未认证 / 无权限。
//
// 测试不依赖真实数据库：sqlite 内存库（照抄仓内既有 sqlite 做法）。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/middleware"
)

// newAuditQueryServices 起一套内存库服务集合（sqlite）。
func newAuditQueryServices(t *testing.T) *Services {
	t.Helper()
	// 授权缓存是**进程内**的 ⇒ 用例之间必须清干净，否则互相污染。
	auth.EvictAllAuthority()
	t.Cleanup(auth.EvictAllAuthority)
	return newAuditTestServices(t, "postgres", &db.TableSystemConfig{},
		&db.TableGroup{}, &db.TableRole{}, &db.TableGroupRole{}, &db.TableUserGroup{})
}

// auditMonthTableDDL 是审计月表的**测试用**建表语句。
//
// ⚠ 为什么不直接用 ensureAuditTable 的生产 DDL：那份按 MySQL/PG 写，时间列声明成
// TIMESTAMP(3)；而 sqlite 驱动只在列类型**正好**是 DATETIME/TIMESTAMP 时才把 TEXT
// 回读成 time.Time（带 (3) 精度就不认）⇒ 回读拿到字符串，GORM 扫不进 *time.Time。
// 生产 DDL 本身由 audit_ddl_test.go 覆盖，这里只关心「列齐全 + 时间列可回读」。
func auditMonthTableDDL(table string, withEventID bool) string {
	ddl := `CREATE TABLE %s (
  id varchar(36) NOT NULL,
  request_id varchar(36) NOT NULL,
  app_name varchar(42) NOT NULL,
  host_name varchar(128),
  user_id varchar(36),
  user_name varchar(120),
  user_agent varchar(512),
  user_source varchar(10),
  remote_ip varchar(40),
  verb varchar(64),
  method varchar(64),
  scope_type varchar(10),
  api_group varchar(128),
  resource varchar(64),
  cluster_id varchar(36),
  namespace varchar(64),
  instance text,
  req_body blob,
  resp_body blob,
  request_uri text,
  status int,
  req_time datetime,
  resp_time datetime,
  duration bigint,
  uid varchar(36),
  client_kind varchar(32),
  client_name varchar(64),
  client_version varchar(64),
  session_id varchar(64),
  access_key_id varchar(64),
  session_id_origin varchar(128),
  plan_id varchar(64),
  plan_step_id varchar(64),
  event_id varchar(36),
  PRIMARY KEY (id))`
	if !withEventID {
		ddl = strings.Replace(ddl, "\n  event_id varchar(36),", "", 1)
	}
	return fmt.Sprintf(ddl, table)
}

// prepareAuditMonthTable 造一张审计月表。
//
// 必须清 DDL 缓存：ensureAuditTable 的「已建」缓存是**进程内**的 ⇒ 不清的话
// 第二个用例会跳过建表，在自己的库里找不到表。
func prepareAuditMonthTable(t *testing.T, s *Services, table string) {
	t.Helper()
	clearAuditEnsureCache(table)
	t.Cleanup(func() { clearAuditEnsureCache(table) })
	if err := s.DB.Exec(auditMonthTableDDL(table, true)).Error; err != nil {
		t.Fatalf("建月表 %s 失败: %v", table, err)
	}
}

// createOldAuditMonthTable 造一张「event_id 列还没有的年代」的月表。
//
// 与「本仓引入 event_id 之前建的月表」结构同形：其余列齐全，只少 event_id。
func createOldAuditMonthTable(t *testing.T, s *Services, table string) {
	t.Helper()
	clearAuditEnsureCache(table)
	t.Cleanup(func() { clearAuditEnsureCache(table) })
	if err := s.DB.Exec(auditMonthTableDDL(table, false)).Error; err != nil {
		t.Fatalf("建老月表失败: %v", err)
	}
}

// seedAuditRow 写一行审计事件（走**生产写入路径** auditInsert ⇒ 顺带验证
// 事件标识的生成与缺列兜底）。
func seedAuditRow(t *testing.T, s *Services, table, id string, reqTime time.Time, mutate func(*db.TableAuditEvent)) {
	t.Helper()
	row := &db.TableAuditEvent{
		ID:        id,
		RequestID: "req-" + id,
		AppName:   "KuboardServer",
		ReqTime:   &reqTime,
	}
	if mutate != nil {
		mutate(row)
	}
	if err := s.auditInsert(row); err != nil {
		t.Fatalf("造审计行 %s 失败: %v", id, err)
	}
}

// TestAuditQueryEventsCrossMonthPaging 钉住判据 1 + 4：
// 跨两个月的月表被合并成一条事件流；排序是 (req_time ASC, id ASC) 全序；
// 游标翻页不漏不重；hasMore 在最后一页为 false。
func TestAuditQueryEventsCrossMonthPaging(t *testing.T) {
	s := newAuditQueryServices(t)
	nov := "kb_audit_event_202611"
	dec := "kb_audit_event_202612"
	prepareAuditMonthTable(t, s, nov)
	prepareAuditMonthTable(t, s, dec)

	// 11 月两行**同 req_time**（验 tiebreaker：按 id 升序）；12 月两行不同时间。
	base := time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC)
	seedAuditRow(t, s, nov, "a2", base, nil)
	seedAuditRow(t, s, nov, "a1", base, nil)
	seedAuditRow(t, s, dec, "b1", time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), nil)
	seedAuditRow(t, s, dec, "b2", time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC), nil)

	q := url.Values{}
	q.Set("startTime", "2026-11-01T00:00:00Z")
	q.Set("endTime", "2026-12-31T00:00:00Z")
	q.Set("limit", "2")

	page1, code, msg := s.auditQuery(q)
	if code != http.StatusOK {
		t.Fatalf("第一页查询失败: code=%d msg=%s", code, msg)
	}
	if len(page1.Items) != 2 {
		t.Fatalf("第一页条数 = %d, want 2", len(page1.Items))
	}
	// 同 req_time 的两行按 id 升序（tiebreaker）⇒ 平台拿到的是稳定全序。
	if page1.Items[0].ID != "a1" || page1.Items[1].ID != "a2" {
		t.Errorf("第一页顺序 = [%s %s], want [a1 a2]", page1.Items[0].ID, page1.Items[1].ID)
	}
	if !page1.HasMore {
		t.Errorf("第一页 hasMore 应为 true（后面还有 12 月的两行）")
	}
	if page1.NextCursor == "" {
		t.Fatalf("第一页必须给出 nextCursor")
	}

	q2 := url.Values{}
	q2.Set("startTime", "2026-11-01T00:00:00Z")
	q2.Set("endTime", "2026-12-31T00:00:00Z")
	q2.Set("limit", "2")
	q2.Set("cursor", page1.NextCursor)

	page2, code, msg := s.auditQuery(q2)
	if code != http.StatusOK {
		t.Fatalf("第二页查询失败: code=%d msg=%s", code, msg)
	}
	if len(page2.Items) != 2 {
		t.Fatalf("第二页条数 = %d, want 2", len(page2.Items))
	}
	if page2.Items[0].ID != "b1" || page2.Items[1].ID != "b2" {
		t.Errorf("第二页顺序 = [%s %s], want [b1 b2]", page2.Items[0].ID, page2.Items[1].ID)
	}
	if page2.HasMore {
		t.Errorf("最后一页 hasMore 应为 false")
	}

	// 不漏不重：两页合起来正好覆盖 4 行且互不重复。
	seen := map[string]bool{}
	for _, item := range append(append([]*auditQueryItem{}, page1.Items...), page2.Items...) {
		if seen[item.ID] {
			t.Errorf("行 %s 重复出现（游标翻页必须不重）", item.ID)
		}
		seen[item.ID] = true
	}
	if len(seen) != 4 {
		t.Errorf("两页覆盖行数 = %d, want 4", len(seen))
	}
}

// TestAuditQueryEventsOldTableUpgrades 钉住存量月表的补列迁移：
// 没有 event_id 列的老月表在首次写入时被补列，新行带 UUID 事件标识，查询按 event_id 返回。
func TestAuditQueryEventsOldTableUpgrades(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202610"
	createOldAuditMonthTable(t, s, table)
	ts2 := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	// 走生产写入路径：老月表缺 event_id ⇒ ensureAuditTable 补列后落库。
	seedAuditRow(t, s, table, "old-1", ts2, nil)

	q := url.Values{}
	q.Set("startTime", "2026-10-01T00:00:00Z")
	q.Set("endTime", "2026-10-31T00:00:00Z")

	res, code, msg := s.auditQuery(q)
	if code != http.StatusOK {
		t.Fatalf("查询失败: code=%d msg=%s", code, msg)
	}
	if len(res.Items) != 1 {
		t.Fatalf("条数 = %d, want 1", len(res.Items))
	}
	if len(res.Items[0].EventID) != 36 || res.Items[0].EventID == "old-1" {
		t.Errorf("补列后的月表事件标识应是 36 位 UUID, got %q", res.Items[0].EventID)
	}
}

// TestAuditQueryEventsEventIDUnique 钉住判据 3：新建月表的事件带 UUID 事件标识，
// 且两行互不相同（平台可拿它做幂等入库的键）。
func TestAuditQueryEventsEventIDUnique(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202609"
	prepareAuditMonthTable(t, s, table)
	ts2 := time.Date(2026, 9, 5, 8, 0, 0, 0, time.UTC)
	seedAuditRow(t, s, table, "e1", ts2, nil)
	seedAuditRow(t, s, table, "e2", ts2, nil)

	q := url.Values{}
	q.Set("startTime", "2026-09-01T00:00:00Z")
	q.Set("endTime", "2026-09-30T00:00:00Z")

	res, code, msg := s.auditQuery(q)
	if code != http.StatusOK {
		t.Fatalf("查询失败: code=%d msg=%s", code, msg)
	}
	if len(res.Items) != 2 {
		t.Fatalf("条数 = %d, want 2", len(res.Items))
	}
	ids := map[string]bool{}
	for _, item := range res.Items {
		if len(item.EventID) != 36 || item.EventID == item.ID {
			t.Errorf("事件标识应是 36 位 UUID, got %q（行 id=%q）", item.EventID, item.ID)
		}
		if ids[item.EventID] {
			t.Errorf("事件标识重复: %q", item.EventID)
		}
		ids[item.EventID] = true
	}
}

// TestAuditQueryParamValidation 钉住参数校验矩阵（全部 400）。
func TestAuditQueryParamValidation(t *testing.T) {
	s := newAuditQueryServices(t)
	cases := []struct {
		name string
		q    url.Values
		want int
	}{
		{"缺 startTime", url.Values{}, http.StatusBadRequest},
		{"startTime 非法", url.Values{"startTime": {"不是时间"}}, http.StatusBadRequest},
		{"endTime 非法", url.Values{"startTime": {"2026-11-01T00:00:00Z"}, "endTime": {"x"}}, http.StatusBadRequest},
		{"endTime 早于 startTime", url.Values{"startTime": {"2026-11-01T00:00:00Z"}, "endTime": {"2026-10-01T00:00:00Z"}}, http.StatusBadRequest},
		{"limit 非整数", url.Values{"startTime": {"2026-11-01T00:00:00Z"}, "limit": {"abc"}}, http.StatusBadRequest},
		{"limit 为 0", url.Values{"startTime": {"2026-11-01T00:00:00Z"}, "limit": {"0"}}, http.StatusBadRequest},
		{"limit 超上限", url.Values{"startTime": {"2026-11-01T00:00:00Z"}, "limit": {"1001"}}, http.StatusBadRequest},
		{"游标非法", url.Values{"startTime": {"2026-11-01T00:00:00Z"}, "cursor": {"不是base64!!"}}, http.StatusBadRequest},
		{"范围跨月超上限", url.Values{"startTime": {"2020-01-01T00:00:00Z"}, "endTime": {"2026-12-31T00:00:00Z"}}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, code, msg := s.auditQuery(tc.q)
			if code != tc.want {
				t.Errorf("code = %d, want %d（msg=%s）", code, tc.want, msg)
			}
		})
	}
}

// TestAuditQueryCursorBinding 钉住游标与查询范围的绑定：
//   - 换了时间范围还拿旧游标来翻 ⇒ 400（范围指纹对不上）；
//   - 游标指向的月表不在本次范围内 ⇒ 400（不能拿别的范围的游标接着翻）。
func TestAuditQueryCursorBinding(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202611"
	prepareAuditMonthTable(t, s, table)
	seedAuditRow(t, s, table, "c1", time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC), nil)

	q := url.Values{}
	q.Set("startTime", "2026-11-01T00:00:00Z")
	q.Set("endTime", "2026-11-30T00:00:00Z")
	page, code, msg := s.auditQuery(q)
	if code != http.StatusOK {
		t.Fatalf("查询失败: code=%d msg=%s", code, msg)
	}
	if page.NextCursor == "" {
		t.Fatalf("必须给出 nextCursor")
	}

	// 换范围 ⇒ 400
	q2 := url.Values{}
	q2.Set("startTime", "2026-10-01T00:00:00Z")
	q2.Set("endTime", "2026-11-30T00:00:00Z")
	q2.Set("cursor", page.NextCursor)
	if _, code, _ := s.auditQuery(q2); code != http.StatusBadRequest {
		t.Errorf("换了范围的游标应被拒, code = %d", code)
	}

	// 游标指向范围外的月表 ⇒ 400
	cur, err := decodeAuditCursor(page.NextCursor)
	if err != nil {
		t.Fatalf("解析游标失败: %v", err)
	}
	cur.Table = "kb_audit_event_202001"
	q3 := url.Values{}
	q3.Set("startTime", "2026-11-01T00:00:00Z")
	q3.Set("endTime", "2026-11-30T00:00:00Z")
	q3.Set("cursor", encodeAuditCursor(cur))
	if _, code, _ := s.auditQuery(q3); code != http.StatusBadRequest {
		t.Errorf("范围外的游标应被拒, code = %d", code)
	}
}

// TestAuditQueryFilters 钉住过滤条件生效。
func TestAuditQueryFilters(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202608"
	prepareAuditMonthTable(t, s, table)
	ts2 := time.Date(2026, 8, 5, 8, 0, 0, 0, time.UTC)
	seedAuditRow(t, s, table, "f1", ts2, func(row *db.TableAuditEvent) {
		kind := "platform"
		row.ClientKind = &kind
		ak := "ak-1"
		row.AccessKeyID = &ak
	})
	seedAuditRow(t, s, table, "f2", ts2, func(row *db.TableAuditEvent) {
		kind := "web"
		row.ClientKind = &kind
	})

	q := url.Values{}
	q.Set("startTime", "2026-08-01T00:00:00Z")
	q.Set("endTime", "2026-08-31T00:00:00Z")
	q.Set("clientKind", "platform")
	res, code, msg := s.auditQuery(q)
	if code != http.StatusOK {
		t.Fatalf("查询失败: code=%d msg=%s", code, msg)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "f1" {
		t.Fatalf("过滤结果条数/内容不对: %d 条", len(res.Items))
	}

	q.Set("clientKind", "")
	q.Set("accessKeyId", "ak-1")
	res, code, msg = s.auditQuery(q)
	if code != http.StatusOK {
		t.Fatalf("查询失败: code=%d msg=%s", code, msg)
	}
	if len(res.Items) != 1 || res.Items[0].ID != "f1" {
		t.Fatalf("accessKeyId 过滤结果不对: %d 条", len(res.Items))
	}
}

// TestAuditQueryAuthenticate 钉住鉴权矩阵。
func TestAuditQueryAuthenticate(t *testing.T) {
	s := newAuditQueryServices(t)

	newReq := func(token string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/audit/events", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req
	}

	if _, ok := s.auditQueryAuthenticate(newReq("")); ok {
		t.Errorf("无令牌必须被拒")
	}
	if _, ok := s.auditQueryAuthenticate(newReq("ak.sk")); ok {
		t.Errorf("机器凭据默认必须关闭（AUTH_ACCEPT_ACCESS_KEY 未打开）")
	}
	prevAccept := middleware.AccessKeyRESTEnabled()
	middleware.SetAccessKeyRESTEnabled(true)
	t.Cleanup(func() { middleware.SetAccessKeyRESTEnabled(prevAccept) })
	if _, ok := s.auditQueryAuthenticate(newReq("ak.sk")); ok {
		t.Errorf("不存在的机器凭据必须被拒")
	}
	if _, ok := s.auditQueryAuthenticate(newReq("a.b.c")); ok {
		t.Errorf("畸形 JWT 必须被拒")
	}

	kp, err := s.Keys.Keys()
	if err != nil {
		t.Fatalf("取密钥对失败: %v", err)
	}
	tok, err := kp.Issue("u-audit", "tester", "dao", "tok-u-audit", false, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("签发令牌失败: %v", err)
	}
	u, ok := s.auditQueryAuthenticate(newReq(tok))
	if !ok {
		t.Fatalf("合法 JWT 必须通过鉴权")
	}
	if u.ID != "u-audit" {
		t.Errorf("鉴权用户 = %q, want u-audit", u.ID)
	}
}

// TestAuditQueryAllowed 钉住授权判定：有审计读权限 ⇒ 放行；没有 ⇒ 拒。
func TestAuditQueryAllowed(t *testing.T) {
	s := newAuditQueryServices(t)
	if s.auditQueryAllowed(&auth.User{ID: "u-none", Source: "dao"}) {
		t.Errorf("无角色用户不得读审计事件")
	}

	grantAuditRead(t, s, "u-audit")
	if !s.auditQueryAllowed(&auth.User{ID: "u-audit", Source: "dao"}) {
		t.Errorf("有 audit-event 读权限的用户应放行")
	}
}

// grantAuditRead 给用户授予 audit.kuboard.cn/audit-event 的 list 权限。
func grantAuditRead(t *testing.T, s *Services, userID string) {
	t.Helper()
	group := &db.TableGroup{ID: "g-" + userID, Name: "g-" + userID, Description: "", Status: "enabled"}
	if err := s.DB.Create(group).Error; err != nil {
		t.Fatalf("造用户组失败: %v", err)
	}
	role := &db.TableRole{
		ID: "r-" + userID, Name: "r-" + userID, Description: "",
		// ⚠ scope_type 取值是 "kuboard"（authz.ScopeKubuddy 的字面值）。
		ScopeType: "kuboard",
		Rules:     `{"rules":[{"apiGroup":"audit.kuboard.cn","resource":"audit-event","verbs":["list"]}]}`,
	}
	if err := s.DB.Create(role).Error; err != nil {
		t.Fatalf("造角色失败: %v", err)
	}
	gr := &db.TableGroupRole{ID: "gr-" + userID, KBGroupID: group.ID, KBRoleID: role.ID}
	if err := s.DB.Create(gr).Error; err != nil {
		t.Fatalf("造组角色失败: %v", err)
	}
	expiry := time.Now().Add(24 * time.Hour)
	ug := &db.TableUserGroup{
		ID: "ug-" + userID, KBUserID: userID, KBUserSource: "dao",
		KBGroupID: group.ID, Status: "enabled", ExpiryDate: &expiry,
	}
	if err := s.DB.Create(ug).Error; err != nil {
		t.Fatalf("造组成员失败: %v", err)
	}
}

// TestAuditQueryHandlerRoundTrip 端到端钉住对外接口的**接线**：
// HTTP 处理器 → 鉴权 → 授权 → 查询 → JSON 响应体（items / nextCursor / hasMore）。
func TestAuditQueryHandlerRoundTrip(t *testing.T) {
	s := newAuditQueryServices(t)
	table := "kb_audit_event_202605"
	prepareAuditMonthTable(t, s, table)
	seedAuditRow(t, s, table, "h1", time.Date(2026, 5, 5, 8, 0, 0, 0, time.UTC), nil)
	grantAuditRead(t, s, "u-audit")

	kp, err := s.Keys.Keys()
	if err != nil {
		t.Fatalf("取密钥对失败: %v", err)
	}
	tok, err := kp.Issue("u-audit", "tester", "dao", "tok-handler", false, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("签发令牌失败: %v", err)
	}

	do := func(token string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet,
			"/audit/events?startTime=2026-05-01T00:00:00Z&endTime=2026-05-31T00:00:00Z", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		s.handleAuditEvents(rec, req)
		return rec
	}

	rec := do(tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200（body=%s）", rec.Code, rec.Body.String())
	}
	var body auditQueryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应体失败: %v（body=%s）", err, rec.Body.String())
	}
	if len(body.Items) != 1 || body.Items[0].ID != "h1" {
		t.Fatalf("响应 items 不对: %d 条", len(body.Items))
	}
	if body.Items[0].EventID == "" || body.Items[0].EventID == body.Items[0].ID {
		t.Errorf("响应里的事件标识应是 UUID, got %q", body.Items[0].EventID)
	}
	if body.HasMore {
		t.Errorf("单条结果时 hasMore 应为 false")
	}
	if body.NextCursor == "" {
		t.Errorf("有数据时必须给出 nextCursor")
	}

	// 无令牌 ⇒ 401
	if rec := do(""); rec.Code != http.StatusUnauthorized {
		t.Errorf("无令牌的状态码 = %d, want 401", rec.Code)
	}
}
