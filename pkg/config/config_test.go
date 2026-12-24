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
	p := writeConf(t, "server:\n  port: 18080\nkuboard:\n  docs:\n    enable_swagger: true\n")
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
	// 现网部署靠 KUBOARD_MCP_ENABLED=false 关 MCP。历史 Batch A 曾判定 core/config
	// 做不到（ApplyEnv 只填零值 ⇒ false 压不过 default true）；core#50 的
	// ApplyEnvOverlay 改为「env 命中即覆盖（含显式零值）」后该阻断项解除，
	// 本用例钉死迁移后仍保持这条语义。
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
	// 第二条历史阻断项：SERVER_PORT=abc 不得阻断启动（对齐 Spring ${ENV:default}）。
	// 迁移后由 core/config 的 WithLenientEnv 承接：非法值 WARN 后跳过、保留默认。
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
	if dsn != "u:p@tcp(h:3306)/db?loc=Asia%2FShanghai&parseTime=true&transaction_isolation=%27READ-COMMITTED%27" {
		t.Fatalf("mysql DSN = %q", dsn)
	}
}

// #95：MySQL 默认会话隔离级别必须为 READ COMMITTED（对齐上游
// ReadCommittedIsolationPostProcessor，避免 InnoDB next-key 锁死锁）；
// URL 已显式指定隔离级别时尊重之。
func TestGormDSNMySQLIsolationLevel(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db"}
	if dsn := c.GormDSN(); !strings.Contains(dsn, "transaction_isolation=%27READ-COMMITTED%27") {
		t.Fatalf("mysql DSN 缺 READ COMMITTED 隔离级别: %q", dsn)
	}
	explicit := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db?transaction_isolation=%27REPEATABLE-READ%27"}
	if dsn := explicit.GormDSN(); !strings.Contains(dsn, "transaction_isolation=%27REPEATABLE-READ%27") {
		t.Fatalf("显式隔离级别被覆盖: %q", dsn)
	}
	txExplicit := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db?tx_isolation=%27READ-COMMITTED%27"}
	if dsn := txExplicit.GormDSN(); strings.Contains(dsn, "transaction_isolation=") {
		t.Fatalf("已显式指定 tx_isolation 时不应再注入 transaction_isolation: %q", dsn)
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
		Timezone: "Asia/Shanghai", DBURL: "jdbc:postgresql://h:5432/db"}
	dsn := c.GormDSN()
	want := "host=h port=5432 user=u password=p dbname=db sslmode=prefer timezone=Asia/Shanghai default_transaction_isolation='read committed'"
	if dsn != want {
		t.Fatalf("pg DSN = %q, want %q", dsn, want)
	}
}

// #88：PG key=value DSN 的值必须按 libpq 规则引号 + 反斜杠转义（含空格/引号/
// 反斜杠口令不再被截断解析失败），Redact 不得泄露口令任何片段。
func TestGormDSNPostgreQuotesPassword(t *testing.T) {
	cases := []struct {
		name, password, want string
	}{
		{"含空格", "pg secret", "password='pg secret'"},
		{"含单引号", "p'g", "password='p\\'g'"},
		{"含反斜杠", "p\\g", "password='p\\\\g'"},
		{"普通值不加引号", "secret", "password=secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{SQLMode: SQLModePostgre, DBUser: "u", DBPassword: tc.password,
				Timezone: "Asia/Shanghai", DBURL: "jdbc:postgresql://h:5432/db"}
			dsn := c.GormDSN()
			if !strings.Contains(dsn, tc.want) {
				t.Fatalf("pg DSN = %q, want contains %q", dsn, tc.want)
			}
			got := c.Redact()
			if strings.Contains(got, "secret") || strings.Contains(got, "p'g") || strings.Contains(got, "p\\g") {
				t.Fatalf("Redact 泄漏口令片段: %q", got)
			}
			if !strings.Contains(got, "password=***") {
				t.Fatalf("Redact 未掩码口令: %q", got)
			}
		})
	}
}

// #88：JDBC URL 的 sslmode / ssl 必须映射进 PG DSN，默认回落 prefer（不再无条件 disable）。
func TestGormDSNPostgreSSLMode(t *testing.T) {
	cases := []struct {
		name, query, want string
	}{
		{"显式 require", "?sslmode=require", "sslmode=require"},
		{"显式 verify-full", "?sslmode=verify-full", "sslmode=verify-full"},
		{"显式 disable", "?sslmode=disable", "sslmode=disable"},
		{"ssl=true 映射 require", "?ssl=true", "sslmode=require"},
		{"ssl=false 映射 disable", "?ssl=false", "sslmode=disable"},
		{"非法 sslmode 回落 prefer", "?sslmode=bogus", "sslmode=prefer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{SQLMode: SQLModePostgre, DBUser: "u", DBPassword: "p",
				DBURL: "jdbc:postgresql://h:5432/db" + tc.query}
			if dsn := c.GormDSN(); !strings.Contains(dsn, tc.want) {
				t.Fatalf("pg DSN = %q, want contains %q", dsn, tc.want)
			}
		})
	}
}

// #86：DSN 缺 timezone 会让 PG TIMESTAMP 列读写丢时区（往返 +8h）。
func TestGormDSNPostgreTimezone(t *testing.T) {
	c := &Config{SQLMode: SQLModePostgre, DBUser: "u", DBPassword: "p",
		Timezone: "Asia/Shanghai", DBURL: "jdbc:postgresql://h:5432/db"}
	if dsn := c.GormDSN(); !strings.Contains(dsn, "timezone=Asia/Shanghai") {
		t.Fatalf("pg DSN 缺 timezone: %q", dsn)
	}
	// 未显式配置 Timezone 时沿默认时区口径（Asia/Shanghai）。
	c.Timezone = ""
	if dsn := c.GormDSN(); !strings.Contains(dsn, "timezone=Asia/Shanghai") {
		t.Fatalf("pg DSN 默认时区 = %q", dsn)
	}
}

// #87：JDBC 连接池/驱动常见参数（黑名单遗漏项）必须被白名单丢弃，不得进入 DSN。
func TestGormDSNMySQLDropsUnsafeJDBCParams(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db?useSSL=false&allowPublicKeyRetrieval=true&cachePrepStmts=true&connectionCollation=utf8mb4_general_ci&useAffectedRows=true&tinyInt1isBit=false&useInformationSchema=true"}
	dsn := c.GormDSN()
	for _, bad := range []string{"allowPublicKeyRetrieval", "cachePrepStmts", "connectionCollation", "useAffectedRows", "tinyInt1isBit", "useInformationSchema"} {
		if strings.Contains(dsn, bad) {
			t.Fatalf("DSN 不该含 JDBC 参数 %s: %q", bad, dsn)
		}
	}
	if !strings.Contains(dsn, "loc=Asia%2FShanghai") || !strings.Contains(dsn, "parseTime=true") {
		t.Fatalf("DSN 丢了 Go 侧等价参数: %q", dsn)
	}
}

func TestGormDSNPostgreKeepsKVForm(t *testing.T) {
	c := &Config{SQLMode: SQLModePostgre, DBURL: "host=h port=15432 dbname=x sslmode=disable"}
	if got := c.GormDSN(); got != c.DBURL {
		t.Fatalf("kv form must pass through, got %q", got)
	}
}

// TestFileStrictScalarTypes 钉住文件标量按 YAML 原生类型严格解析：
// 不再兼容 Spring 松散绑定的带引号数字/布尔与整值浮点；真错值 fail-closed。
func TestFileStrictScalarTypes(t *testing.T) {
	t.Run("带引号数字被拒", func(t *testing.T) {
		p := writeConf(t, "server:\n  port: \"18081\"\n")
		if _, err := Load(p); err == nil {
			t.Fatal("带引号数字不再兼容，应绑定失败")
		}
	})
	t.Run("带引号布尔被拒", func(t *testing.T) {
		p := writeConf(t, "kuboard:\n  docs:\n    enable_swagger: \"true\"\n")
		if _, err := Load(p); err == nil {
			t.Fatal("带引号布尔不再兼容，应绑定失败")
		}
	})
	t.Run("整值浮点（yaml.v3 原生行为）", func(t *testing.T) {
		p := writeConf(t, "server:\n  port: 18080.0\n")
		c, err := Load(p)
		if err != nil || c.Port != 18080 {
			t.Fatalf("port=%d err=%v, want 18080/nil", c.Port, err)
		}
	})
	t.Run("非法值 fail-closed", func(t *testing.T) {
		p := writeConf(t, "server:\n  port: abc\n")
		if _, err := Load(p); err == nil {
			t.Fatal("port: abc 应绑定失败（Spring 同结局），实际静默通过")
		}
	})
	t.Run("未知键严格拒载", func(t *testing.T) {
		p := writeConf(t, "server:\n  port: 18082\n  unknown-key: 1\n")
		if _, err := Load(p); err == nil {
			t.Fatal("严格模式（WithStrict）下未知键应拒载")
		}
	})
	t.Run("旧键名不再兼容（严格拒载）", func(t *testing.T) {
		for _, body := range []string{
			"server:\n  max-http-request-header-size: 32KB\n",
			"kuboard:\n  docs:\n    enable-swagger: true\n",
			"kuboard:\n  sync:\n    deleted-data-ttl-days: 7\n",
		} {
			p := writeConf(t, body)
			if _, err := Load(p); err == nil {
				t.Fatalf("旧键名应被严格模式拒载: %q", body)
			}
		}
	})
}

// TestFileExplicitZeroPreserved 钉住「键缺失 ≠ 显式零值」：文件显式写 0 必须压过
// default tag（30），与旧实现的指针/存在性判定一致。
func TestFileExplicitZeroPreserved(t *testing.T) {
	p := writeConf(t, "kuboard:\n  sync:\n    deleted_data_ttl_days: 0\n")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.SyncDeletedDataTTLDays != 0 {
		t.Fatalf("显式 0 被默认值覆盖: %d", c.SyncDeletedDataTTLDays)
	}
}

// TestEnvEmptyDoesNotOverride 钉住「空串环境变量视同未设置」（旧 setInt/setBool +
// Getenv!= "" 判定；core/config 同口径）。
func TestEnvEmptyDoesNotOverride(t *testing.T) {
	p := writeConf(t, "server:\n  port: 18083\n")
	t.Setenv("SERVER_PORT", "")
	t.Setenv("KUBOARD_MCP_ENABLED", "")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Port != 18083 || !c.MCPEnabled {
		t.Fatalf("port=%d mcp=%v, want 18083/true", c.Port, c.MCPEnabled)
	}
}

// TestRedisNodesEnvAndDefault 钉住 []string 的两种来源：default tag 单元素；
// env 逗号切分 + 去空白 + 丢空项（与旧 splitAndTrim 逐条等价）。
func TestRedisNodesEnvAndDefault(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.RedisNodes) != 1 || c.RedisNodes[0] != "localhost:6379" {
		t.Fatalf("默认 RedisNodes = %v", c.RedisNodes)
	}
	t.Setenv("KUBOARD_CACHE_REDIS_NODES", " a:1 , ,b:2 ")
	c, err = Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.RedisNodes) != 2 || c.RedisNodes[0] != "a:1" || c.RedisNodes[1] != "b:2" {
		t.Fatalf("env RedisNodes = %v, want [a:1 b:2]", c.RedisNodes)
	}
}
