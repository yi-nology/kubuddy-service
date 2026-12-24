package config

import (
	"strings"
	"testing"
)

// TestRedactNeverLeaksPassword 钉住 P0 修复：Redact() 的任何输出都不得含 DB 口令。
//
// 触发路径是**每次启动**（main.go 的 logx.Info("配置就绪", "db", cfg.Redact())）
// 与每次连接失败（pkg/db/db.go 把 cfg.Redact() 拼进 error）⇒ 口令会进 stdout
// 与容器日志采集。函数名写着「脱敏」，实现必须真的脱敏。
func TestRedactNeverLeaksPassword(t *testing.T) {
	cases := []struct {
		name string
		cfg  *Config
		// keep 是排障必须保留的片段（host / db / user）
		keep []string
	}{
		{
			name: "MySQL JDBC 形态",
			cfg: &Config{SQLMode: SQLModeMySQL, DBDriver: "mysql", DBUser: "kuboard",
				DBPassword: "S3cret@Pass:word", DBURL: "jdbc:mysql://db-host:3306/kuboard"},
			keep: []string{"db-host:3306", "kuboard", "***"},
		},
		{
			name: "MySQL 原生 DSN 直通",
			cfg: &Config{SQLMode: SQLModeMySQL, DBDriver: "mysql", DBUser: "u",
				DBPassword: "p@ss w0rd", DBURL: "u:p@ss w0rd@tcp(h:3306)/db?parseTime=true"},
			keep: []string{"h:3306", "***"},
		},
		{
			name: "PostgreSQL 形态",
			cfg: &Config{SQLMode: SQLModePostgre, DBDriver: "postgresql", DBUser: "u",
				DBPassword: "pg secret", DBURL: "jdbc:postgresql://pg-host:5432/kb"},
			keep: []string{"pg-host", "5432", "kb", "***"},
		},
		{
			name: "openGauss 形态",
			cfg: &Config{SQLMode: SQLModeOpenGauss, DBDriver: "opengauss", DBUser: "u",
				DBPassword: "og-secret", DBURL: "jdbc:opengauss://og-host:5432/kb"},
			keep: []string{"og-host", "***"},
		},
		{
			name: "口令与库名同字（掩码会波及库名，但绝不能漏）",
			cfg: &Config{SQLMode: SQLModeMySQL, DBDriver: "mysql", DBUser: "u",
				DBPassword: "kuboard", DBURL: "jdbc:mysql://h:3306/kuboard"},
			keep: []string{"h:3306", "***"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cfg.Redact()
			if strings.Contains(got, tc.cfg.DBPassword) {
				t.Errorf("Redact() 泄漏了口令 %q: %s", tc.cfg.DBPassword, got)
			}
			for _, k := range tc.keep {
				if !strings.Contains(got, k) {
					t.Errorf("Redact() 丢了排障字段 %q: %s", k, got)
				}
			}
		})
	}
}

// TestRedactEmptyPasswordKeepsDSN 钉住空口令不被误伤：
// 空口令时不能往 DSN 里插 ***（ReplaceAll("") 会把每个字符间都插进去）。
func TestRedactEmptyPasswordKeepsDSN(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBDriver: "mysql", DBUser: "u",
		DBPassword: "", DBURL: "jdbc:mysql://h:3306/db"}
	got := c.Redact()
	if strings.Contains(got, "***") {
		t.Errorf("空口令不应被掩码: %s", got)
	}
	if !strings.Contains(got, "h:3306") {
		t.Errorf("DSN 应保持可读: %s", got)
	}
}

// TestRedactDoesNotChangeGormDSN 钉住「只改日志面」：GormDSN() 必须仍带真口令，
// 否则连接会被改坏（这是与 Redact 的分工边界）。
func TestRedactDoesNotChangeGormDSN(t *testing.T) {
	c := &Config{SQLMode: SQLModeMySQL, DBUser: "u", DBPassword: "p",
		DBURL: "jdbc:mysql://h:3306/db"}
	if dsn := c.GormDSN(); !strings.Contains(dsn, "u:p@tcp(") {
		t.Errorf("GormDSN() 必须保留真口令: %q", dsn)
	}
	if got := c.Redact(); strings.Contains(got, "u:p@tcp(") {
		t.Errorf("Redact() 不得原样带口令: %q", got)
	}
}

// TestMaskHelpers 钉住两个掩码函数的边界（不误伤 host/db/query）。
func TestMaskHelpers(t *testing.T) {
	if got := maskMySQLPassword("u:secret@tcp(h:3306)/db?parseTime=true"); got != "u:***@tcp(h:3306)/db?parseTime=true" {
		t.Errorf("maskMySQLPassword = %q", got)
	}
	if got := maskMySQLPassword("no-at-tcp"); got != "no-at-tcp" {
		t.Errorf("无 @tcp( 时应原样返回: %q", got)
	}
	if got := maskPGPassword("host=h password=secret dbname=db"); got != "host=h password=*** dbname=db" {
		t.Errorf("maskPGPassword = %q", got)
	}
	// password 在串尾
	if got := maskPGPassword("dbname=db password=secret"); got != "dbname=db password=***" {
		t.Errorf("串尾 password 未掩码: %q", got)
	}
	if got := maskPGPassword("host=h dbname=db"); got != "host=h dbname=db" {
		t.Errorf("无 password= 时应原样返回: %q", got)
	}
	// #88：libpq 引号 + 空格的口令必须整体掩码，不能只掩到第一个空格。
	if got := maskPGPassword("host=h password='pg secret' dbname=db"); got != "host=h password=*** dbname=db" {
		t.Errorf("带引号口令未完整掩码: %q", got)
	}
	if got := maskPGPassword("host=h password='a\\'b c' dbname=db"); got != "host=h password=*** dbname=db" {
		t.Errorf("带转义引号的口令未完整掩码: %q", got)
	}
}

// TestRedactPGPasswordNoFragmentLeak 钉住 #88：含空格口令被掩码后，后半段片段
// （secret）不得以任何形式残留在 Redact 输出里。
func TestRedactPGPasswordNoFragmentLeak(t *testing.T) {
	c := &Config{SQLMode: SQLModePostgre, DBDriver: "postgresql", DBUser: "u",
		DBPassword: "pg secret", DBURL: "jdbc:postgresql://pg-host:5432/kb"}
	got := c.Redact()
	if strings.Contains(got, "secret") || strings.Contains(got, "password=pg") {
		t.Fatalf("Redact() 泄漏口令片段: %s", got)
	}
	if !strings.Contains(got, "password=***") || !strings.Contains(got, "pg-host") {
		t.Fatalf("Redact() 应保留排障字段并掩码口令: %s", got)
	}
}
