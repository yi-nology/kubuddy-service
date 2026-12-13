package service

// 审计分表存在性探测的方言分流单测（kubuddy#44）。
//
// 缺陷背景：biz/service/audit.go 的 auditTableExists 此前只有 MySQL 口径
// （table_schema = DATABASE()），而 DATABASE() 是 MySQL 专有函数
// ⇒ PG/openGauss 上该语句直接报错（function database() does not exist）
// ⇒ 探测恒为「不存在」⇒ 审计列表 / 修订历史 / 会话汇总 / MCP 审计诊断
// 在 PG 部署上**恒返回空列表**（tableExists=false）。
//
// 本文件钉住修复后的三条判据：
//   - 判据 1：探测按方言分流 —— PG/openGauss 不得用 MySQL 专有的 DATABASE()
//   - 判据 2：探测失败 ≠「表不存在」（DB 抖动不得伪装成「没有审计数据」）
//   - 判据 3：两个方言口径各一条用例
//
// 验证手法：自建最小 database/sql 驱动记录**实际执行**的 SQL
// （不是只测一个纯函数的返回值）⇒ 实现若忘了接线或接错分支，本用例必红。
// 不引 sqlmock / 新第三方依赖（工程纪律，与 ws_authz_test.go 同口径）。

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/kubuddy-service/pkg/config"
)

// auditProbeDB 记录实际执行的 SQL，并按用例设定返回计数或错误。
type auditProbeDB struct {
	mu      sync.Mutex
	queries []string
	count   int64
	err     error
}

func (d *auditProbeDB) record(q string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queries = append(d.queries, q)
}

func (d *auditProbeDB) last() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.queries) == 0 {
		return ""
	}
	return d.queries[len(d.queries)-1]
}

type auditProbeDriver struct{ db *auditProbeDB }

func (d *auditProbeDriver) Open(string) (driver.Conn, error) {
	return &auditProbeConn{db: d.db}, nil
}

type auditProbeConn struct{ db *auditProbeDB }

func (c *auditProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("auditProbeConn 不支持 Prepare")
}

func (c *auditProbeConn) Close() error { return nil }

func (c *auditProbeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("auditProbeConn 不支持事务")
}

func (c *auditProbeConn) Ping(context.Context) error { return nil }

func (c *auditProbeConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, errors.New("auditProbeConn 不支持 Exec")
}

func (c *auditProbeConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.db.record(query)
	if c.db.err != nil {
		return nil, c.db.err
	}
	return &auditProbeRows{count: c.db.count}, nil
}

type auditProbeConnector struct{ db *auditProbeDB }

func (c auditProbeConnector) Connect(context.Context) (driver.Conn, error) {
	return &auditProbeConn{db: c.db}, nil
}

func (c auditProbeConnector) Driver() driver.Driver { return &auditProbeDriver{} }

type auditProbeRows struct {
	count int64
	done  bool
}

func (r *auditProbeRows) Columns() []string { return []string{"count"} }

func (r *auditProbeRows) Close() error { return nil }

func (r *auditProbeRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.count
	return nil
}

// newAuditProbeServices 起一套「会记录 SQL」的假库服务集合。
func newAuditProbeServices(t *testing.T, cfg *config.Config, count int64, qErr error) (*Services, *auditProbeDB) {
	t.Helper()
	db := &auditProbeDB{count: count, err: qErr}
	sqlDB := sql.OpenDB(auditProbeConnector{db: db})
	gormDB, err := gorm.Open(mysql.New(mysql.Config{
		Conn: sqlDB,
		// 跳过 SELECT VERSION()：假库不提供该查询。
		SkipInitializeWithVersion: true,
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("构造假库失败: %v", err)
	}
	return &Services{DB: gormDB, Cfg: cfg}, db
}

// TestAuditTableExistsDialect 钉住「探测按方言分流」（kubuddy#44 判据 1 / 判据 3）。
//
// 断言的是**实际执行的 SQL**（假库记录），不是某个纯函数的返回值
// ⇒ 实现若忘了接线、或接线接错分支，本用例必红。
func TestAuditTableExistsDialect(t *testing.T) {
	cases := []struct {
		name   string
		cfg    *config.Config
		wantPG bool
	}{
		{"postgres", &config.Config{DBDriver: "postgres"}, true},
		{"postgresql", &config.Config{DBDriver: "postgresql"}, true},
		{"opengauss", &config.Config{DBDriver: "opengauss"}, true},
		{"sqlmode-postgre", &config.Config{DBDriver: "mysql", SQLMode: config.SQLModePostgre}, true},
		{"mysql", &config.Config{DBDriver: "mysql"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, db := newAuditProbeServices(t, c.cfg, 1, nil)
			if !s.auditTableExists("kb_audit_event_202612") {
				t.Fatalf("计数 1 ⇒ 表应存在")
			}
			q := db.last()
			if q == "" {
				t.Fatalf("未记录到任何探测 SQL")
			}
			hasMySQLOnly := strings.Contains(q, "DATABASE()")
			if c.wantPG && hasMySQLOnly {
				t.Errorf("PG/openGauss 口径不得用 MySQL 专有的 DATABASE(): %q", q)
			}
			if !c.wantPG && !hasMySQLOnly {
				t.Errorf("MySQL 口径应保留 table_schema = DATABASE(): %q", q)
			}
			if !strings.Contains(q, "table_name = ?") {
				t.Errorf("探测语句应按表名过滤: %q", q)
			}
		})
	}
}

// TestAuditTableExistsProbeErrorNotMissing 钉住判据 2：
// 探测失败（DB 不可用等）不得被当成「表不存在」
// ⇒ 否则 DB 抖动会伪装成「没有审计数据」，排查方向被带偏。
func TestAuditTableExistsProbeErrorNotMissing(t *testing.T) {
	s, _ := newAuditProbeServices(t, &config.Config{DBDriver: "postgres"}, 0,
		errors.New("connection reset by peer"))
	exists, err := s.auditTableExistsProbe("kb_audit_event_202612")
	if err == nil {
		t.Fatalf("探测失败必须返回错误（要与「表不存在」区分开）")
	}
	if exists {
		t.Fatalf("探测失败时 exists 应为 false（此时无意义），错误由 err 承载")
	}
	if !s.auditTableExists("kb_audit_event_202612") {
		t.Fatalf("探测失败时 auditTableExists 应按「存在」处理，让后续查询暴露真实错误")
	}
}

// TestAuditTableExistsMissingTable 钉住「计数 0 ⇒ 表不存在」
// （当月确实没有审计数据时的正常口径，不能被上面的错误分支误伤）。
func TestAuditTableExistsMissingTable(t *testing.T) {
	s, _ := newAuditProbeServices(t, &config.Config{DBDriver: "postgres"}, 0, nil)
	if s.auditTableExists("kb_audit_event_202612") {
		t.Fatalf("计数 0 ⇒ 表不存在")
	}
}

// TestAuditUsesPG 钉住方言判定（DBDriver 原始值 + SQLMode 归一口径都认）。
func TestAuditUsesPG(t *testing.T) {
	cases := []struct {
		name string
		cfg  *config.Config
		want bool
	}{
		{"mysql", &config.Config{DBDriver: "mysql"}, false},
		{"mysql+sqlmode-mysql", &config.Config{DBDriver: "mysql", SQLMode: config.SQLModeMySQL}, false},
		{"postgres", &config.Config{DBDriver: "postgres"}, true},
		{"postgresql", &config.Config{DBDriver: "postgresql"}, true},
		{"opengauss", &config.Config{DBDriver: "opengauss"}, true},
		{"sqlmode-postgre", &config.Config{SQLMode: config.SQLModePostgre}, true},
		{"sqlmode-opengauss", &config.Config{SQLMode: config.SQLModeOpenGauss}, true},
		{"nil-cfg", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Services{Cfg: c.cfg}
			if got := s.auditUsesPG(); got != c.want {
				t.Errorf("auditUsesPG() = %v, want %v", got, c.want)
			}
		})
	}
}

// TestAuditMonthTableExistsSameSQL 钉住「建表侧与查询侧同源」：
// 两边必须发出**同一条**探测 SQL ⇒ 读写两侧对「表是否存在」不会分叉。
// （旧实现建表侧认方言、查询侧不认 ⇒ PG 上建表侧认为已存在、查询侧认为不存在。）
func TestAuditMonthTableExistsSameSQL(t *testing.T) {
	for _, driver := range []string{"postgres", "mysql"} {
		s1, db1 := newAuditProbeServices(t, &config.Config{DBDriver: driver}, 1, nil)
		s1.auditTableExists("kb_audit_event_202612")
		s2, db2 := newAuditProbeServices(t, &config.Config{DBDriver: driver}, 1, nil)
		s2.auditMonthTableExists("kb_audit_event_202612")
		if db1.last() != db2.last() {
			t.Errorf("driver=%s: 查询侧与建表侧探测语句不一致:\n  查询侧 %q\n  建表侧 %q",
				driver, db1.last(), db2.last())
		}
	}
}
