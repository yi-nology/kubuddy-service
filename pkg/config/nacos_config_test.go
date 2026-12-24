package config

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// TestResolveConfigDataID 钉住平台口径：<svc>[-prod].yaml。
func TestResolveConfigDataID(t *testing.T) {
	if got := ResolveConfigDataID("dev"); got != "kubuddy.yaml" {
		t.Fatalf("dev namespace 的 dataId 应为 kubuddy.yaml，实际 %q", got)
	}
	if got := ResolveConfigDataID("default"); got != "kubuddy.yaml" {
		t.Fatalf("非 prod namespace 的 dataId 应为 kubuddy.yaml，实际 %q", got)
	}
	if got := ResolveConfigDataID(ProdNamespaceID); got != "kubuddy-prod.yaml" {
		t.Fatalf("prod namespace 的 dataId 应为 kubuddy-prod.yaml，实际 %q", got)
	}
}

// TestValidateConfigDataID 钉住 prod 强校验（判据 2）。
func TestValidateConfigDataID(t *testing.T) {
	// 非 prod：一律放行。
	if err := ValidateConfigDataID("dev", "kubuddy.yaml"); err != nil {
		t.Fatalf("非 prod namespace 不应报错: %v", err)
	}
	// prod + 非 -prod ⇒ 报错（fail-fast 的依据）。
	if err := ValidateConfigDataID(ProdNamespaceID, "kubuddy.yaml"); err == nil {
		t.Fatal("prod namespace 用 dev dataId 应报错")
	}
	if err := ValidateConfigDataID(ProdNamespaceID, ""); err == nil {
		t.Fatal("prod namespace 空 dataId 应报错")
	}
	// prod + -prod 口径 ⇒ 放行（带或不带 .yaml 都接受）。
	if err := ValidateConfigDataID(ProdNamespaceID, "kubuddy-prod.yaml"); err != nil {
		t.Fatalf("prod dataId 应放行: %v", err)
	}
	if err := ValidateConfigDataID(ProdNamespaceID, "kubuddy-prod"); err != nil {
		t.Fatalf("prod dataId（无 .yaml）应放行: %v", err)
	}
}

// TestConfigDataIDPrefersExplicit 显式 NACOS_DATA_ID 优先于推导。
func TestConfigDataIDPrefersExplicit(t *testing.T) {
	c := &Config{NacosNamespaceID: "dev"}
	if got := c.ConfigDataID(); got != "kubuddy.yaml" {
		t.Fatalf("应推导为 kubuddy.yaml，实际 %q", got)
	}
	c.NacosDataId = "custom.yaml"
	if got := c.ConfigDataID(); got != "custom.yaml" {
		t.Fatalf("显式配置应优先，实际 %q", got)
	}
}

// TestApplyInfraOverrides 应用白名单内的远端配置。
func TestApplyInfraOverrides(t *testing.T) {
	c := &Config{
		Port:          9090,
		LogLevel:      "info",
		LogStreamPort: 19095,
		RequestIdle:   30 * time.Minute,
		DBURL:         "jdbc:mysql://localhost:3306/kuboard",
		DBUser:        "kuboard",
		DBPassword:    "local-secret",
		DBMaxOpen:     50,
		DBMaxIdle:     10,
		RedisNodes:    []string{"localhost:6379"},
		RedisDB:       0,
	}
	port := 8080
	logLevel := "debug"
	logStreamPort := 19096
	idle := "45m"
	url := "jdbc:mysql://db.internal:3306/kuboard"
	maxOpen := 120
	maxIdle := 30
	nodes := []string{"redis-a:6379", "redis-b:6379"}
	redisDB := 3
	c.ApplyInfraOverrides(&InfraOverrides{
		Port:          &port,
		LogLevel:      &logLevel,
		LogStreamPort: &logStreamPort,
		RequestIdle:   &idle,
		Database: &InfraDatabase{
			URL:          &url,
			MaxOpenConns: &maxOpen,
			MaxIdleConns: &maxIdle,
		},
		Redis: &InfraRedis{Nodes: &nodes, DB: &redisDB},
	})
	if c.Port != 8080 {
		t.Fatalf("Port 应被远端覆盖，实际 %d", c.Port)
	}
	if c.LogLevel != "debug" {
		t.Fatalf("LogLevel 应被远端覆盖，实际 %q", c.LogLevel)
	}
	if c.LogStreamPort != 19096 {
		t.Fatalf("LogStreamPort 应被远端覆盖，实际 %d", c.LogStreamPort)
	}
	if c.RequestIdle != 45*time.Minute {
		t.Fatalf("RequestIdle 应被远端覆盖，实际 %s", c.RequestIdle)
	}
	if c.DBURL != url {
		t.Fatalf("DBURL 应被远端覆盖，实际 %q", c.DBURL)
	}
	if c.DBMaxOpen != 120 || c.DBMaxIdle != 30 {
		t.Fatalf("连接池上限应被远端覆盖，实际 open=%d idle=%d", c.DBMaxOpen, c.DBMaxIdle)
	}
	if len(c.RedisNodes) != 2 || c.RedisNodes[0] != "redis-a:6379" {
		t.Fatalf("Redis 节点应被远端覆盖，实际 %v", c.RedisNodes)
	}
	if c.RedisDB != 3 {
		t.Fatalf("RedisDB 应被远端覆盖，实际 %d", c.RedisDB)
	}
	// ⚠ 敏感值**不在白名单** ⇒ 远端改不了。
	if c.DBPassword != "local-secret" {
		t.Fatalf("DB 口令不应被远端改动，实际 %q", c.DBPassword)
	}
	if c.DBUser != "kuboard" {
		t.Fatalf("DB 用户名不应被远端改动，实际 %q", c.DBUser)
	}
}

// TestApplyInfraOverridesRecomputesSQLMode 钉住 #98：Nacos 远端把 database.url
// 跨方言覆盖后必须重算 SQLMode，否则 db.New 会按旧方言拼出错误驱动的 DSN。
func TestApplyInfraOverridesRecomputesSQLMode(t *testing.T) {
	c := &Config{
		DBDriver: "mysql", DBURL: "jdbc:mysql://localhost:3306/kuboard",
		DBUser: "kuboard", DBPassword: "p", Timezone: "Asia/Shanghai",
	}
	c.normalize()
	if c.SQLMode != SQLModeMySQL {
		t.Fatalf("初始 SQLMode = %q, want mysql", c.SQLMode)
	}

	pgURL := "jdbc:postgresql://pgh:5432/kb?sslmode=require"
	c.ApplyInfraOverrides(&InfraOverrides{Database: &InfraDatabase{URL: &pgURL}})
	if c.SQLMode != SQLModePostgre {
		t.Fatalf("远端改成 PG URL 后 SQLMode = %q, want postgre", c.SQLMode)
	}
	if dsn := c.GormDSN(); strings.Contains(dsn, "@tcp(") ||
		!strings.Contains(dsn, "host=pgh") || !strings.Contains(dsn, "sslmode=require") {
		t.Fatalf("PG DSN 仍按 MySQL 形态生成: %q", dsn)
	}

	ogURL := "jdbc:opengauss://ogh:5432/kb"
	c.ApplyInfraOverrides(&InfraOverrides{Database: &InfraDatabase{URL: &ogURL}})
	if c.SQLMode != SQLModeOpenGauss {
		t.Fatalf("远端改成 openGauss URL 后 SQLMode = %q, want opengauss", c.SQLMode)
	}

	myURL := "jdbc:mysql://myh:3306/kb"
	c.ApplyInfraOverrides(&InfraOverrides{Database: &InfraDatabase{URL: &myURL}})
	if c.SQLMode != SQLModeMySQL {
		t.Fatalf("远端切回 MySQL 后 SQLMode = %q, want mysql", c.SQLMode)
	}
	if dsn := c.GormDSN(); !strings.Contains(dsn, "@tcp(myh:3306)") {
		t.Fatalf("MySQL DSN 生成错误: %q", dsn)
	}

	// 热更只告警不改 SQLMode（连接已建、方言切换需重启生效）。
	hotURL := "jdbc:postgresql://late:5432/kb"
	c.ApplyHotOverrides(&InfraOverrides{Database: &InfraDatabase{URL: &hotURL}})
	if c.SQLMode != SQLModeMySQL {
		t.Fatalf("热更不应改变运行中 SQLMode，实际 %q", c.SQLMode)
	}
}

// TestInfraOverridesIgnoreSensitiveKeys 远端 YAML 写了敏感键也**不会被解析**
// （判据 5 的类型级保证）。
func TestInfraOverridesIgnoreSensitiveKeys(t *testing.T) {
	raw := "" +
		"port: 8080\n" +
		"db_password: leaked-from-nacos\n" +
		"database:\n" +
		"  url: jdbc:mysql://db.internal:3306/kuboard\n" +
		"  password: leaked-too\n" +
		"redis:\n" +
		"  nodes: [redis-a:6379]\n" +
		"  password: leaked-redis\n"
	var ov InfraOverrides
	if err := yaml.Unmarshal([]byte(raw), &ov); err != nil {
		t.Fatalf("解析远端 YAML 失败: %v", err)
	}
	c := &Config{DBPassword: "local-secret", RedisPassword: "local-redis"}
	c.ApplyInfraOverrides(&ov)
	if c.DBPassword != "local-secret" {
		t.Fatalf("远端 db_password 不应进入进程，实际 %q", c.DBPassword)
	}
	if c.RedisPassword != "local-redis" {
		t.Fatalf("远端 redis password 不应进入进程，实际 %q", c.RedisPassword)
	}
	if c.Port != 8080 {
		t.Fatalf("非敏感字段应被应用，实际 %d", c.Port)
	}
	if c.DBURL != "jdbc:mysql://db.internal:3306/kuboard" {
		t.Fatalf("database.url 应被应用，实际 %q", c.DBURL)
	}
}

// TestApplyHotOverrides 热更只应用可热更子集。
func TestApplyHotOverrides(t *testing.T) {
	c := &Config{Port: 9090, LogLevel: "info", LogStreamPort: 19095, DBMaxOpen: 50, DBMaxIdle: 10}
	port := 8080
	logLevel := "debug"
	logStreamPort := 19096
	maxOpen := 200
	url := "jdbc:mysql://other:3306/kuboard"
	c.ApplyHotOverrides(&InfraOverrides{
		Port:          &port,
		LogLevel:      &logLevel,
		LogStreamPort: &logStreamPort,
		Database:      &InfraDatabase{URL: &url, MaxOpenConns: &maxOpen},
	})
	// 可热更：日志级别 + 连接池上限。
	if c.LogLevel != "debug" {
		t.Fatalf("LogLevel 应可热更，实际 %q", c.LogLevel)
	}
	if c.DBMaxOpen != 200 {
		t.Fatalf("连接池上限应可热更，实际 %d", c.DBMaxOpen)
	}
	// 需重启：端口与 DSN **不**被热更改写（只记 WARN）。
	if c.Port != 9090 {
		t.Fatalf("端口不应被热更改写，实际 %d", c.Port)
	}
	if c.LogStreamPort != 19095 {
		t.Fatalf("探针端口不应被热更改写，实际 %d", c.LogStreamPort)
	}
	if c.DBURL != "" {
		t.Fatalf("DSN 不应被热更改写，实际 %q", c.DBURL)
	}
}

// TestApplyInfraOverridesIllegalDuration 非法时长 ⇒ 保留本地值（不写坏配置）。
func TestApplyInfraOverridesIllegalDuration(t *testing.T) {
	c := &Config{RequestIdle: 30 * time.Minute, DBMaxLife: time.Hour}
	bad := "not-a-duration"
	c.ApplyInfraOverrides(&InfraOverrides{RequestIdle: &bad})
	if c.RequestIdle != 30*time.Minute {
		t.Fatalf("非法 request_idle 应保留本地值，实际 %s", c.RequestIdle)
	}
	badLife := "xx"
	c.ApplyInfraOverrides(&InfraOverrides{Database: &InfraDatabase{MaxLifetime: &badLife}})
	if c.DBMaxLife != time.Hour {
		t.Fatalf("非法 max_lifetime 应保留本地值，实际 %s", c.DBMaxLife)
	}
}

// TestNacosConfigBootstrapDisabled 未配置 Nacos ⇒ 零副作用。
func TestNacosConfigBootstrapDisabled(t *testing.T) {
	c := &Config{}
	if _, ok := c.NacosConfigBootstrap(); ok {
		t.Fatal("未配置 NACOS_ADDR 时不应启用配置中心")
	}
	c.NacosAddr = "nacos.internal:8848"
	c.NacosNamespaceID = "dev"
	b, ok := c.NacosConfigBootstrap()
	if !ok {
		t.Fatal("配置了 NACOS_ADDR 应启用配置中心")
	}
	if b.DataId != "kubuddy.yaml" {
		t.Fatalf("dataId 应为 kubuddy.yaml，实际 %q", b.DataId)
	}
}
