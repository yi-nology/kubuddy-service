// Package config 承载 Kuboard 的运行期配置。
//
// 取值优先级（与原 Spring 的 ${ENV:default} 语义一致）：
//
//	环境变量 > 配置文件（conf/config.yaml） > 内置默认值
//
// 环境变量名沿用原 application.yaml 的命名，便于容器化部署时直接复用。
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SQLMode 对应原 DatabaseIdConfig.SqlMode，决定执行哪一套 DDL 目录。
type SQLMode string

const (
	// SQLModeMySQL 对应 ddl/mysql/
	SQLModeMySQL SQLMode = "mysql"
	// SQLModePostgre 对应 ddl/postgre/
	SQLModePostgre SQLMode = "postgre"
	// SQLModeOpenGauss 对应 ddl/postgre/（openGauss 与 postgre 共用一套 DDL 脚本，
	// 差异只在方言：写路径用 MERGE 而非 ON CONFLICT）。
	SQLModeOpenGauss SQLMode = "opengauss"
)

// Config 是全部运行期配置。
type Config struct {
	// Server
	Port        int
	StaticDir   string
	SwaggerOn   bool
	RequestIdle time.Duration

	// Database
	SQLMode    SQLMode
	DBDriver   string
	DBURL      string
	DBUser     string
	DBPassword string
	DBMaxOpen  int
	DBMaxIdle  int
	DBMaxLife  time.Duration

	// Cache
	CacheProvider string
	RedisMode     string
	RedisNodes    []string
	RedisMaster   string
	RedisPassword string
	RedisDB       int

	// MCP
	MCPEnabled bool
	MCPPort    int

	// MaxHTTPRequestHeaderSize 对应上游 application.yaml:90 的
	// server.max-http-request-header-size（默认 32KB）——
	// 上游 DiagnosticsService.parseMaxHttpRequestHeaderSize 用它算出诊断快照里的
	// maxRequestHeaderBytes（DataSize.parse → 字节数）。
	MaxHTTPRequestHeaderSize string
	// Sync 对应原 application.yaml 的 kuboard.sync.* 段（不在 kb_system_config 里）。
	// SyncDeletedDataTTLDays 即原 @Value("${kuboard.sync.deleted-data-ttl-days:30}")，
	// 决定 kb_cluster_sync_data_deleted 的保留天数。
	SyncDeletedDataTTLDays int
}

// Load 装载配置。
func Load(configFile string) (*Config, error) {
	c := &Config{
		Port:          9090,
		StaticDir:     "./public",
		RequestIdle:   30 * time.Minute,
		SQLMode:       SQLModeMySQL,
		DBDriver:      "mysql",
		DBURL:         "jdbc:mysql://localhost:3306/kuboard?serverTimezone=GMT%2B8&characterEncoding=UTF-8",
		DBUser:        "kuboard",
		DBPassword:    "Kuboard123",
		DBMaxOpen:     50,
		DBMaxIdle:     10,
		DBMaxLife:     time.Hour,
		CacheProvider: "caffeine",
		RedisMode:     "standalone",
		RedisNodes:    []string{"localhost:6379"},
		RedisMaster:   "master",
		MCPEnabled:    true,
		MCPPort:       9090,

		SyncDeletedDataTTLDays: 30,

		MaxHTTPRequestHeaderSize: "32KB",
	}

	if configFile != "" {
		if err := c.loadFile(configFile); err != nil {
			return nil, err
		}
	}
	c.applyEnv()
	c.normalize()
	return c, nil
}

// loadFile 从 YAML 文件读取配置（字段名与原 application.yaml 语义对应）。
func (c *Config) loadFile(path string) error {
	buf, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置文件 %s: %w", path, err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(buf, &raw); err != nil {
		return fmt.Errorf("解析配置文件 %s: %w", path, err)
	}
	sec := func(key string) map[string]any {
		if v, ok := raw[key].(map[string]any); ok {
			return v
		}
		return map[string]any{}
	}
	pick := func(m map[string]any, key string) (string, bool) {
		if v, ok := m[key]; ok {
			return fmt.Sprintf("%v", v), true
		}
		return "", false
	}

	if m := sec("server"); len(m) > 0 {
		if v, ok := pick(m, "port"); ok {
			if n, err := strconv.Atoi(v); err == nil {
				c.Port = n
			}
		}
		if v, ok := pick(m, "max-http-request-header-size"); ok {
			c.MaxHTTPRequestHeaderSize = v
		}
	}
	if m := sec("kuboard"); len(m) > 0 {
		if docs, ok := m["docs"].(map[string]any); ok {
			if v, ok := pick(docs, "enable-swagger"); ok {
				c.SwaggerOn = v == "true"
			}
		}
		if sync, ok := m["sync"].(map[string]any); ok {
			if v, ok := pick(sync, "deleted-data-ttl-days"); ok {
				if n, err := strconv.Atoi(v); err == nil {
					c.SyncDeletedDataTTLDays = n
				}
			}
		}
	}
	return nil
}

// applyEnv 用环境变量覆盖配置。
func (c *Config) applyEnv() {
	setInt(&c.Port, "SERVER_PORT")
	setInt(&c.DBMaxOpen, "DB_MAX_OPEN_CONNS")
	setInt(&c.DBMaxIdle, "DB_MAX_IDLE_CONNS")
	setInt(&c.MCPPort, "KUBOARD_MCP_PORT")
	setBool(&c.SwaggerOn, "KUBOARD_SWAGGER_ENABLED")
	setBool(&c.MCPEnabled, "KUBOARD_MCP_ENABLED")

	if v := os.Getenv("STATIC_LOCATIONS"); v != "" {
		c.StaticDir = v
	}
	if v := os.Getenv("DB_DRIVER"); v != "" {
		c.DBDriver = v
	}
	if v := os.Getenv("DB_URL"); v != "" {
		c.DBURL = v
	}
	if v := os.Getenv("DB_USERNAME"); v != "" {
		c.DBUser = v
	}
	if v := os.Getenv("DB_PASSWORD"); v != "" {
		c.DBPassword = v
	}
	if v := os.Getenv("KUBOARD_CACHE_PROVIDER"); v != "" {
		c.CacheProvider = v
	}
	if v := os.Getenv("KUBOARD_CACHE_REDIS_MODE"); v != "" {
		c.RedisMode = v
	}
	if v := os.Getenv("KUBOARD_CACHE_REDIS_NODES"); v != "" {
		c.RedisNodes = splitAndTrim(v)
	}
	if v := os.Getenv("KUBOARD_CACHE_REDIS_SENTINEL_MASTER"); v != "" {
		c.RedisMaster = v
	}
	if v := os.Getenv("KUBOARD_CACHE_REDIS_PASSWORD"); v != "" {
		c.RedisPassword = v
	}
	setInt(&c.RedisDB, "KUBOARD_CACHE_REDIS_DATABASE")
	// Spring 松散绑定 kuboard.sync.deleted-data-ttl-days ⇒ KUBOARD_SYNC_DELETED_DATA_TTL_DAYS
	setInt(&c.SyncDeletedDataTTLDays, "KUBOARD_SYNC_DELETED_DATA_TTL_DAYS")
	// 上游 application.yaml:90 的 server.max-http-request-header-size
	// （默认 32KB ⇒ 诊断快照里 maxRequestHeaderBytes = 32768）。
	if v := os.Getenv("KUBOARD_MAX_HTTP_REQUEST_HEADER_SIZE"); v != "" {
		c.MaxHTTPRequestHeaderSize = v
	}
}

// normalize 把 JDBC 风格的 URL 归一化成各驱动认识的形态，并推断 SQLMode。
func (c *Config) normalize() {
	switch {
	case strings.Contains(c.DBDriver, "postgresql"), strings.Contains(c.DBURL, "jdbc:postgresql"):
		c.SQLMode = SQLModePostgre
	case strings.Contains(c.DBDriver, "opengauss"), strings.Contains(c.DBURL, "jdbc:opengauss"):
		c.SQLMode = SQLModeOpenGauss
	case strings.Contains(c.DBDriver, "mariadb"), strings.Contains(c.DBURL, "jdbc:mariadb"):
		c.SQLMode = SQLModeMySQL
	default:
		c.SQLMode = SQLModeMySQL
	}
}

// GormDSN 产出 GORM 使用的 DSN。
//
// 原实现用 JDBC URL（jdbc:mysql://host:port/db?opts / jdbc:postgresql://...），
// 而 GORM 两种驱动的 DSN 语法完全不同：
//
//	MySQL : user:pass@tcp(host:port)/db?opts
//	PG    : host=host port=port user=... password=... dbname=... sslmode=disable
//
// 因此这里做一次显式转换，而不是简单剥掉 "jdbc:" 前缀。
func (c *Config) GormDSN() string {
	raw := strings.TrimPrefix(c.DBURL, "jdbc:")
	if c.SQLMode == SQLModePostgre || c.SQLMode == SQLModeOpenGauss {
		return c.pgDSN(raw)
	}
	return c.mysqlDSN(raw)
}

func (c *Config) mysqlDSN(raw string) string {
	// 已经是 GORM 原生 DSN 就原样使用
	if strings.Contains(raw, "@tcp(") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}

	q := u.Query()
	// MySQL 驱动默认把 DATE/DATETIME 当字节返回 ⇒ 必须开 parseTime，
	// 否则 GORM 扫进 *time.Time 会报 "unsupported Scan"。
	if q.Get("parseTime") == "" {
		q.Set("parseTime", "true")
	}
	// JDBC 的 serverTimezone=GMT+8 → Go 驱动的 loc=Asia/Shanghai
	if tz := q.Get("serverTimezone"); tz != "" && q.Get("loc") == "" {
		switch strings.ReplaceAll(tz, "%2B", "+") {
		case "GMT+8", "GMT+08:00", "Asia/Shanghai":
			q.Set("loc", "Asia/Shanghai")
		}
	}
	// 原版 JDBC 的时间契约是「connectionTimeZone=GMT+8 + MySQL 会话沿用 SYSTEM」
	// 这对组合：TIMESTAMP 列的 wire 墙钟被 JDBC 按 GMT+8 解读（= 列里存的 UTC 墙钟
	// 直接贴 +08:00 标签输出）。Go 侧等价映射是 loc=Asia/Shanghai + 不改会话时区：
	// 驱动把 wire 墙钟按 +08:00 解读，与 JDBC 逐字段一致（实测审计 reqTime 对打差
	// 8 小时的根因就是曾给会话强设 time_zone='+08:00'，令 TIMESTAMP 被 MySQL 先
	// 换算一次，与原版 JDBC 的读法错位）。DEFAULT current_timestamp 同理跟随 SYSTEM。
	if q.Get("loc") == "" {
		q.Set("loc", "Asia/Shanghai")
	}
	dropJDBCOnlyParams(q)

	dsn := fmt.Sprintf("%s:%s@tcp(%s)/%s", c.DBUser, c.DBPassword, u.Host, strings.TrimPrefix(u.Path, "/"))
	if enc := q.Encode(); enc != "" {
		dsn += "?" + enc
	}
	return dsn
}

// jdbcOnlyParams 是 **JDBC 专有**参数：MySQL 服务端没有同名系统变量。
//
// go-sql-driver 对「自己不认识的参数」的处理是当成系统变量下发
// （SET <param>=<value>）⇒ MySQL 8 直接报
//
//	Error 1193 (HY000): Unknown system variable 'characterEncoding'
//
// ⇒ 连接根本建立不起来（实测：仓内默认 DBURL 里就带 characterEncoding，
// 用默认配置连 MySQL 8 必然启动失败）。转换后必须丢弃。
//
// ⚠️ 但**合法 MySQL 系统变量**（sql_mode / time_zone / innodb_lock_wait_timeout …）
// 必须保留 —— 它们走同一条「当系统变量下发」的路径且服务端认得 ⇒ 不能一刀切。
var jdbcOnlyParams = map[string]bool{
	"characterencoding":           true,
	"charactersetresults":         true,
	"connectiontimezone":          true,
	"servertimezone":              true, // 已翻译成 loc
	"useunicode":                  true,
	"zerodatetimebehavior":        true,
	"nullcatalogmeanscurrent":     true,
	"usessl":                      true,
	"sslmode":                     true,
	"autoreconnect":               true,
	"cacheserverconfiguration":    true,
	"elidesetautocommits":         true,
	"maintaintimestats":           true,
	"uselocalsessionstate":        true,
	"uselocaltransactionstate":    true,
	"useoldaliasmetadatabehavior": true,
	"transformedbitisboolean":     true,
	"yearfordatetype":             true,
	"nodatetimestringsync":        true,
	"querytimeoutkillsconnection": true,
	"sockettimeout":               true,
	"connecttimeout":              true,
	"allowmultiqueries":           true,
	"usecolumnnames":              true,
	"useconfigs":                  true,
	"clientinfoprovider":          true,
	"passwordcharacterencoding":   true,
}

// driverParams 是 go-sql-driver **自己认得**的参数（驱动会自己消费，不会当系统变量
// 下发）⇒ 永不禁用，即使它同时也是 JDBC 侧的同名参数。
var driverParams = map[string]bool{
	"allowallfiles":            true,
	"allownativepasswords":     true,
	"allowoldpasswords":        true,
	"allowcleartextpasswords":  true,
	"allowfallbacktoplaintext": true,
	"allowloadlocalinfile":     true,
	"allowurlinlocalinfile":    true,
	"checkconnliveness":        true,
	"clientfoundrows":          true,
	"charset":                  true,
	"collation":                true,
	"columnswithalias":         true,
	"compress":                 true,
	"connectionattributes":     true,
	"interpolateparams":        true,
	"loc":                      true,
	"maxallowedpacket":         true,
	"maxidleconns":             true,
	"maxopenconns":             true,
	"multistatements":          true,
	"parsetime":                true,
	"prepstmtcachesize":        true,
	"prepstmtcachesqllimit":    true,
	"readtimeout":              true,
	"rejectreadonly":           true,
	"rewritebatchedstatements": true,
	"serverpubkey":             true,
	"strict":                   true,
	"timeout":                  true,
	"tls":                      true,
	"timetruncate":             true,
	"useserverprepstmts":       true,
	"writetimeout":             true,
}

// dropJDBCOnlyParams 丢掉 JDBC 专有参数，保留驱动参数与合法 MySQL 系统变量。
func dropJDBCOnlyParams(q url.Values) {
	for k := range q {
		lk := strings.ToLower(k)
		if driverParams[lk] {
			continue
		}
		if jdbcOnlyParams[lk] {
			q.Del(k)
		}
	}
}

func (c *Config) pgDSN(raw string) string {
	// 已经是 key=value 形式（如 "host=... port=..."）就原样使用
	if strings.Contains(raw, "host=") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	host, port, _ := net.SplitHostPort(u.Host)
	if port == "" {
		host, port = u.Host, "5432"
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	parts := []string{
		"host=" + host,
		"port=" + port,
		"user=" + c.DBUser,
		"password=" + c.DBPassword,
		"dbname=" + dbName,
		"sslmode=disable",
	}
	if q := u.Query(); q.Get("currentSchema") != "" {
		parts = append(parts, "search_path="+q.Get("currentSchema"))
	}
	return strings.Join(parts, " ")
}

// Redact 返回脱敏后的 DSN，用于日志。
func (c *Config) Redact() string {
	return fmt.Sprintf("driver=%s url=%s user=%s", c.DBDriver, c.GormDSN(), c.DBUser)
}

func setInt(dst *int, key string) {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			*dst = n
		}
	}
}

func setBool(dst *bool, key string) {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			*dst = b
		}
	}
}

func splitAndTrim(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
