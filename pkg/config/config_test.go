package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConf(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write conf: %v", err)
	}
	return p
}

// Load 的三级优先级：env > 文件 > 内置默认。
func TestLoadDefaultsWithoutFile(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.Port != 9090 || c.DBMaxOpen != 50 || c.DBMaxIdle != 10 || !c.MCPEnabled {
		t.Fatalf("defaults wrong: %+v", c)
	}
	if c.RequestIdle != 30*time.Minute {
		t.Fatalf("RequestIdle = %v, want 30m", c.RequestIdle)
	}
	if c.SQLMode != SQLModeMySQL {
		t.Fatalf("SQLMode = %v, want mysql", c.SQLMode)
	}
}

func TestLoadFileProvidesServerAndSwagger(t *testing.T) {
	p := writeConf(t, "server:\n  port: 18080\nkuboard:\n  docs:\n    enable-swagger: true\n")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.Port != 18080 || !c.SwaggerOn {
		t.Fatalf("file values not applied: port=%d swagger=%v", c.Port, c.SwaggerOn)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	p := writeConf(t, "server:\n  port: 18080\n")
	t.Setenv("SERVER_PORT", "19090")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.Port != 19090 {
		t.Fatalf("env must win over file: port = %d, want 19090", c.Port)
	}
}

func TestEnvBoolFalseOverridesDefaultTrue(t *testing.T) {
	// 现网部署靠 KUBOARD_MCP_ENABLED=false 关 MCP——core/config 做不到的
	// 语义（Batch A 采纳阻断项之一），此处钉死本仓 loader 必须做到。
	t.Setenv("KUBOARD_MCP_ENABLED", "false")
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.MCPEnabled {
		t.Fatal("KUBOARD_MCP_ENABLED=false must override default true")
	}
}

func TestUnparseableEnvFallsBackSilently(t *testing.T) {
	// 第二条采纳阻断项：SERVER_PORT=abc 不得阻断启动（对齐 Spring ${ENV:default}）。
	t.Setenv("SERVER_PORT", "abc")
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load() must not fail on unparseable env, got %v", err)
	}
	if c.Port != 9090 {
		t.Fatalf("unparseable env must fall back to default, port = %d", c.Port)
	}
}

// normalize 的 sqlMode 推断（四分支）。
func TestNormalizeSQLMode(t *testing.T) {
	cases := []struct {
		driver, url string
		want        SQLMode
	}{
		{"mysql", "jdbc:mysql://h:3306/db", SQLModeMySQL},
		{"postgres", "jdbc:postgresql://h:5432/db", SQLModePostgre},
		{"mysql", "jdbc:postgresql://h:5432/db", SQLModePostgre}, // URL 优先
		{"opengauss", "jdbc:opengauss://h:5432/db", SQLModeOpenGauss},
		{"mariadb", "jdbc:mariadb://h:3306/db", SQLModeMySQL},
		{"", "", SQLModeMySQL}, // 缺省
	}
	for _, tc := range cases {
		c := &Config{DBDriver: tc.driver, DBURL: tc.url}
		c.normalize()
		if c.SQLMode != tc.want {
			t.Fatalf("normalize(%q,%q) = %v, want %v", tc.driver, tc.url, c.SQLMode, tc.want)
		}
	}
}

// GormDSN 的 JDBC→驱动 DSN 转换（已验证行为固化）。
func TestGormDSNMySQL(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db?serverTimezone=GMT%2B8"}
	dsn := c.GormDSN()
	// serverTimezone 翻译成 loc 后必须**丢弃**：它不是 MySQL 系统变量，
	// 留着会被 go-sql-driver 当系统变量下发（SET serverTimezone=…）
	// ⇒ MySQL 8 直接报 Error 1193 Unknown system variable，连接建不起来。
	if dsn != "u:p@tcp(h:3306)/db?loc=Asia%2FShanghai&parseTime=true" {
		t.Fatalf("mysql DSN = %q", dsn)
	}
}

// 默认 DBURL 自带 characterEncoding（JDBC 专有）⇒ 必须被丢掉，
// 否则**用仓内默认配置连 MySQL 8 必然启动失败**（Error 1193）。
func TestGormDSNMySQLDropsJDBCOnlyParams(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://localhost:3306/kuboard?serverTimezone=GMT%2B8&characterEncoding=UTF-8&useUnicode=true"}
	dsn := c.GormDSN()
	for _, bad := range []string{"characterEncoding", "serverTimezone", "useUnicode"} {
		if strings.Contains(dsn, bad) {
			t.Fatalf("DSN 不该含 JDBC 专有参数 %s: %q", bad, dsn)
		}
	}
	if !strings.Contains(dsn, "loc=Asia%2FShanghai") || !strings.Contains(dsn, "parseTime=true") {
		t.Fatalf("DSN 丢了 Go 侧等价参数: %q", dsn)
	}
}

// 合法 MySQL 系统变量 + 驱动自带参数必须保留 —— 不能一刀切丢 query 参数。
func TestGormDSNMySQLKeepsDriverAndSysvarParams(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db?multiStatements=true&sql_mode=STRICT_TRANS_TABLES"}
	dsn := c.GormDSN()
	for _, want := range []string{"multiStatements=true", "sql_mode=STRICT_TRANS_TABLES"} {
		if !strings.Contains(dsn, want) {
			t.Fatalf("DSN 丢了 %s: %q", want, dsn)
		}
	}
}

func TestGormDSNMySQLKeepsNativeForm(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "u:p@tcp(h:3306)/db?parseTime=true"}
	if got := c.GormDSN(); got != c.DBURL {
		t.Fatalf("native DSN must pass through, got %q", got)
	}
}

func TestGormDSNPostgre(t *testing.T) {
	c := &Config{SQLMode: SQLModePostgre, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:postgresql://h:5432/db"}
	dsn := c.GormDSN()
	want := "host=h port=5432 user=u password=p dbname=db sslmode=disable"
	if dsn != want {
		t.Fatalf("pg DSN = %q, want %q", dsn, want)
	}
}

func TestGormDSNPostgreKeepsKVForm(t *testing.T) {
	c := &Config{SQLMode: SQLModePostgre, DBURL: "host=h port=15432 dbname=x sslmode=disable"}
	if got := c.GormDSN(); got != c.DBURL {
		t.Fatalf("kv form must pass through, got %q", got)
	}
}
