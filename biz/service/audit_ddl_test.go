package service

// 审计写入面单测（审计项 2/3/7/8/9）：
//
//   - 项2：PG 月表 DDL「已存在类错误」判定矩阵（isTableAlreadyExists 复刻）
//   - 项2：ensureAuditTable 锁覆盖整段（并发建表不报错）+ 幂等
//   - 项3：PG 分支建表后补 12 个二级索引（createIndex×11 + session_id）
//   - 项7：GET user-key-secret 响应体 data.spec.secret 掩码
//   - 项8：access_key_id 解析矩阵（Bearer <AK>.<SK> / Kb-Access-Key / 普通 JWT）
//   - 项9：kb_jwt_blacklist 过期行清理
//
// 验证边界：sqlite 内存库只能跑 PG 分支 DDL（MySQL 分支的内联 INDEX 语法
// sqlite 不认 ⇒ MySQL DDL 本身需真 MySQL 验证，见报告）。

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newAuditTestServices 起一套内存库上的服务集合（driver 决定 DDL 分支）。
func newAuditTestServices(t *testing.T, driver string, models ...any) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:auditddl_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if len(models) > 0 {
		if err := d.AutoMigrate(models...); err != nil {
			t.Fatalf("建表失败: %v", err)
		}
	}
	store := sysconf.New(d)
	return &Services{
		DB:   d,
		Cfg:  &config.Config{DBDriver: driver},
		Conf: store,
		Keys: auth.NewKeyManager(store),
	}
}

// clearAuditEnsureCache 清掉指定月表的「已建」缓存，便于重复触发 DDL。
func clearAuditEnsureCache(table string) {
	auditEnsureTablesMu.Lock()
	delete(auditEnsureTablesDone, table)
	auditEnsureTablesMu.Unlock()
}

// fakePGErr 模拟 pgx 的 PgError（带 SQLState()）。
type fakePGErr struct {
	state string
	msg   string
}

func (e *fakePGErr) Error() string    { return e.msg }
func (e *fakePGErr) SQLState() string { return e.state }

// ---------------------------------------------------------------------------
// 项2：已存在类错误判定
// ---------------------------------------------------------------------------

// TestAuditTableAlreadyExists 钉住 isTableAlreadyExists 复刻的判定矩阵。
func TestAuditTableAlreadyExists(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "SQLState 42P07", err: &fakePGErr{state: "42P07", msg: "relation already exists"}, want: true},
		{name: "SQLState 23505", err: &fakePGErr{state: "23505", msg: "duplicate key value violates unique constraint"}, want: true},
		{name: "其它SQLState但消息命中", err: &fakePGErr{state: "42501", msg: "DDL: table already exists"}, want: true},
		{name: "same table in parallel", err: errors.New("canceling statement due to same table in parallel"), want: true},
		{name: "pg_type_typname_nsp_index", err: errors.New("unexpected unique constraint violation: pg_type_typname_nsp_index"), want: true},
		{name: "消息大小写不敏感", err: errors.New("Table 'kb_audit_event_202611' Already Exists"), want: true},
		{name: "错误链包装42P07", err: fmt.Errorf("create table: %w", &fakePGErr{state: "42P07", msg: "boom"}), want: true},
		{name: "错误链包装消息命中", err: fmt.Errorf("ddl: %w", errors.New("relation already exists")), want: true},
		{name: "语法错误", err: errors.New("syntax error at or near \"TABLE\""), want: false},
		{name: "权限错误", err: &fakePGErr{state: "42501", msg: "permission denied for schema public"}, want: false},
		{name: "表不存在", err: errors.New("relation \"kb_audit_event_209912\" does not exist"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := auditTableAlreadyExists(tc.err); got != tc.want {
				t.Errorf("auditTableAlreadyExists(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 项2+3：建表并发 / 幂等 / PG 索引
// ---------------------------------------------------------------------------

// TestEnsureAuditTablePGConcurrentIdempotentAndIndexed 同时 8 个请求触发同一张
// PG 月表的 ensure：锁覆盖「读缓存→DDL→写缓存」整段 ⇒ 0 个报错、表只建一次、
// 12 个二级索引齐备；清缓存后重跑仍然幂等。
func TestEnsureAuditTablePGConcurrentIdempotentAndIndexed(t *testing.T) {
	s := newAuditTestServices(t, "postgres")
	table := "kb_audit_event_209912"
	clearAuditEnsureCache(table)
	t.Cleanup(func() { clearAuditEnsureCache(table) })

	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	for i := range workers {
		wg.Go(func() {
			errs[i] = s.ensureAuditTable(table)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("并发建表第 %d 个请求报错: %v", i, err)
		}
	}

	var tables int64
	if err := s.DB.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&tables).Error; err != nil {
		t.Fatalf("查表失败: %v", err)
	}
	if tables != 1 {
		t.Errorf("表数量 = %d, want 1", tables)
	}

	// 13 个二级索引（原版 createIndex×11 + addSessionIdIndex + ISSUE-25 的
	// (req_time, id) 复合索引：审计列表按 req_time DESC, id ASC 排序 ⇒
	// 排序键与唯一 tiebreaker 同进索引，避免同值行再走文件排序）
	var idxCount int64
	if err := s.DB.Raw(
		"SELECT count(*) FROM sqlite_master WHERE type='index' AND name LIKE ?",
		table+"_%_IDX",
	).Scan(&idxCount).Error; err != nil {
		t.Fatalf("查索引失败: %v", err)
	}
	if idxCount != 13 {
		t.Errorf("二级索引数量 = %d, want 13", idxCount)
	}
	var composite int64
	if err := s.DB.Raw(
		"SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?",
		table+"_req_time_id_IDX",
	).Scan(&composite).Error; err != nil {
		t.Fatalf("查复合索引失败: %v", err)
	}
	if composite != 1 {
		t.Errorf("ISSUE-25 的 (req_time, id) 复合索引缺失")
	}
	for _, col := range auditPGIndexCols {
		name := table + "_" + col + "_IDX"
		var n int64
		if err := s.DB.Raw(
			"SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?", name,
		).Scan(&n).Error; err != nil {
			t.Fatalf("查索引 %s 失败: %v", name, err)
		}
		if n != 1 {
			t.Errorf("索引 %s 缺失", name)
		}
	}

	// 清缓存重跑：IF NOT EXISTS 幂等，索引数不变
	clearAuditEnsureCache(table)
	if err := s.ensureAuditTable(table); err != nil {
		t.Errorf("幂等重跑报错: %v", err)
	}
	if err := s.DB.Raw(
		"SELECT count(*) FROM sqlite_master WHERE type='index' AND name LIKE ?",
		table+"_%_IDX",
	).Scan(&idxCount).Error; err != nil {
		t.Fatalf("查索引失败: %v", err)
	}
	if idxCount != 13 {
		t.Errorf("重跑后索引数量 = %d, want 13", idxCount)
	}
}

// TestEnsureAuditTableErrorNotCached DDL 失败（非已存在类错误）必须上抛且不写缓存，
// 下次调用会重试；成功则写缓存。
func TestEnsureAuditTableErrorNotCached(t *testing.T) {
	s := newAuditTestServices(t, "postgres")
	bad := "kb_audit_event bad"
	clearAuditEnsureCache(bad)
	if err := s.ensureAuditTable(bad); err == nil {
		t.Fatal("非法表名的 DDL 应报错")
	}
	auditEnsureTablesMu.Lock()
	cached := auditEnsureTablesDone[bad]
	auditEnsureTablesMu.Unlock()
	if cached {
		t.Error("DDL 失败后不得写缓存")
	}

	good := "kb_audit_event_209911"
	clearAuditEnsureCache(good)
	t.Cleanup(func() { clearAuditEnsureCache(good) })
	if err := s.ensureAuditTable(good); err != nil {
		t.Fatalf("首次建表失败: %v", err)
	}
	auditEnsureTablesMu.Lock()
	ok := auditEnsureTablesDone[good]
	auditEnsureTablesMu.Unlock()
	if !ok {
		t.Error("成功后应写缓存")
	}
}

// ---------------------------------------------------------------------------
// 项9：JWT 黑名单清理
// ---------------------------------------------------------------------------

// TestCleanupExpiredJwtBlacklist 过期行删除、未过期行保留（对齐 deleteExpiredBefore）。
func TestCleanupExpiredJwtBlacklist(t *testing.T) {
	s := newAuditTestServices(t, "sqlite", &db.TableJwtBlacklist{})
	rows := []db.TableJwtBlacklist{
		{JTI: "expired1", UserID: "u1", ExpiresAt: time.Now().Add(-time.Hour), CreatedAt: time.Now().Add(-2 * time.Hour)},
		{JTI: "expired2", UserID: "u1", ExpiresAt: time.Now().Add(-time.Second), CreatedAt: time.Now().Add(-2 * time.Hour)},
		{JTI: "valid1", UserID: "u1", ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now()},
	}
	for i := range rows {
		if err := s.DB.Create(&rows[i]).Error; err != nil {
			t.Fatalf("造黑名单行失败: %v", err)
		}
	}
	s.cleanupExpiredJwtBlacklist()

	var got []string
	if err := s.DB.Model(&db.TableJwtBlacklist{}).Order("jti").Pluck("jti", &got).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(got) != 1 || got[0] != "valid1" {
		t.Errorf("清理后剩余 = %v, want [valid1]", got)
	}
}

// ---------------------------------------------------------------------------
// 项8：access_key_id 解析
// ---------------------------------------------------------------------------

// TestAuditResolveAccessKey 解析矩阵（对齐 AuditAccessKeyResolver 逐分支语义，
// 含原版两处「看着像 bug 但照抄」的行为：普通 JWT 取 header 段、Kb-Access-Key
// 无点号返回整段）。
func TestAuditResolveAccessKey(t *testing.T) {
	cases := []struct {
		name string
		auth string
		kb   string
		want string
	}{
		{name: "Bearer AK.SK 取点号前段", auth: "Bearer ak1.sk1", want: "ak1"},
		{name: "bearer前缀忽略大小写", auth: "bearer ak1.sk1", want: "ak1"},
		{name: "普通JWT取header段(原版同款)", auth: "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig", want: "eyJhbGciOiJIUzI1NiJ9"},
		{name: "Bearer无点号落到Kb头", auth: "Bearer nosignature", kb: "kbak.sk", want: "kbak"},
		{name: "非Bearer头落到Kb头", auth: "Basic dXNlcjpwYXNz", kb: "kbak.sk", want: "kbak"},
		{name: "点号在首位落到Kb头", auth: "Bearer .lead", kb: "kbak.sk", want: "kbak"},
		{name: "仅Kb头", kb: "kbak.sk", want: "kbak"},
		{name: "Kb头无点号返回整段(原版不对称)", kb: "kbak", want: "kbak"},
		{name: "Kb头去首尾空白", kb: "  kbak.sk  ", want: "kbak"},
		{name: "Bearer尾点", auth: "Bearer ak.", want: "ak"},
		{name: "两头都空", want: ""},
		{name: "Kb头空白", kb: "   ", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := auditResolveAccessKey(tc.auth, tc.kb); got != tc.want {
				t.Errorf("auditResolveAccessKey(%q, %q) = %q, want %q", tc.auth, tc.kb, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 项7：user-key-secret 响应掩码
// ---------------------------------------------------------------------------

// TestAuditBodiesMasksUserKeySecret GET user-key-secret/{uid} 的响应体
// data.spec.secret 必须掩成原版占位串（typo 照抄）；非 get 动词与其它路径不动。//nolint:misspell
func TestAuditBodiesMasksUserKeySecret(t *testing.T) {
	const secretPath = "/api/login.kuboard.cn/v4/user-key-secret/u1"
	const respJSON = "{\"data\":{\"spec\":{\"name\":\"my-key\",\"secret\":\"REALSECRET\"}}}"

	newCtx := func() *app.RequestContext {
		c := app.NewContext(0)
		fixJSONBody(c, "{\"username\":\"u1\"}")
		c.Request.Header.SetContentTypeBytes([]byte("application/json"))
		c.Response.Header.SetContentType("application/json")
		c.Set(response.AuditRespBodyKey, []byte(respJSON))
		return c
	}
	s := &Services{}

	t.Run("GET掩码", func(t *testing.T) {
		_, resp := s.auditBodies(newCtx(), secretPath, "kuboard", "login.kuboard.cn", "user-key-secret", "get")
		body := string(resp)
		if !strings.Contains(body, "\"secret\":\"<encrpyted>\"") { //nolint:misspell // 原版 typo 占位串
			t.Errorf("secret 未掩码: %s", body)
		}
		if strings.Contains(body, "REALSECRET") {
			t.Errorf("密钥明文泄漏: %s", body)
		}
	})
	t.Run("list动词不掩码", func(t *testing.T) {
		_, resp := s.auditBodies(newCtx(), "/api/login.kuboard.cn/v4/user-key-secret", "kuboard", "login.kuboard.cn", "user-key-secret", "list")
		if !strings.Contains(string(resp), "REALSECRET") {
			t.Errorf("原版仅掩 get 动词, list 应原样: %s", resp)
		}
	})
	t.Run("其它路径不动", func(t *testing.T) {
		_, resp := s.auditBodies(newCtx(), "/api/other.kuboard.cn/v4/thing", "kuboard", "other.kuboard.cn", "thing", "get")
		if !strings.Contains(string(resp), "REALSECRET") {
			t.Errorf("无关路径不应被改写: %s", resp)
		}
	})
}
