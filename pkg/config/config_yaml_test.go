package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestShippedEtcConfigStrictLoads 钉住仓库统一配置文件 etc/config.yaml 能被严格
// 模式装载（未知键拒载）且默认值与内置默认一致。
func TestShippedEtcConfigStrictLoads(t *testing.T) {
	path := filepath.Join("..", "..", "etc", "config.yaml")
	c, err := Load(path)
	if err != nil {
		t.Fatalf("etc/config.yaml 严格装载失败: %v", err)
	}
	if c.Port != 9090 || c.RPCPort != 9091 || c.LogStreamPort != 19095 {
		t.Fatalf("端口默认值漂移: port=%d rpc=%d logstream=%d", c.Port, c.RPCPort, c.LogStreamPort)
	}
	if c.Timezone != "Asia/Shanghai" {
		t.Fatalf("Timezone = %q, want Asia/Shanghai", c.Timezone)
	}
	if !c.AccessLogEnabled() {
		t.Fatal("log.access_log 默认应为开启")
	}
	if c.AuthAcceptAccessKeyEnabled() {
		t.Fatal("auth.accept_access_key 默认应为关闭")
	}
}

// TestFullYAMLSchemaMapsAllSections 覆盖 etc/config.yaml 的全部分节键 → Config 字段。
func TestFullYAMLSchemaMapsAllSections(t *testing.T) {
	// CI workflow 全局设了 TZ=Asia/Shanghai；按「env > 文件」语义它会覆盖 YAML 里的
	// timezone: UTC。本用例验证的是 YAML 映射，故临时清掉 TZ 并在结束后恢复。
	if old, ok := os.LookupEnv("TZ"); ok {
		_ = os.Unsetenv("TZ")
		t.Cleanup(func() { _ = os.Setenv("TZ", old) })
	}
	p := writeConf(t, `
server:
  port: 18080
  rpc_port: 18091
  log_stream_port: 18095
  static_dir: /srv/public
  max_http_request_header_size: 64KB
  request_idle: 45m
  timezone: UTC
log:
  level: debug
  access_log: false
database:
  driver: postgres
  url: jdbc:postgresql://db:5432/kuboard
  user: kb
  password: secret
  max_open_conns: 20
  max_idle_conns: 5
  max_lifetime: 2h
cache:
  provider: redis
  redis:
    mode: sentinel
    nodes:
      - sentinel-1:26379
      - sentinel-2:26379
    master: mymaster
    password: redis-secret
    db: 3
outbound:
  max_idle_conns_per_host: 7
  max_conns_per_host: 3
  idle_conn_timeout: 40s
  connect_timeout: 5s
  retry_max: 4
  retry_backoff: 500ms
otel:
  endpoint: collector:4317
  insecure: false
  sample_rate: 0.25
  service_name: kb-test
mcp:
  enabled: false
  port: 19090
nacos:
  addr: nacos:8848
  context_path: /nacos
  namespace_id: prod
  group: KB
  service_name: kb-http
  rpc_service_name: kb-rpc
  data_id: kb-custom.yaml
  grpc_port: 9848
  username: u
  password: p
kuboard:
  docs:
    enable_swagger: true
  sync:
    deleted_data_ttl_days: 7
  admin_default_password: InitPass123!
helm:
  state_dir: /var/lib/kubuddy/helm
auth:
  accept_access_key: true
`)
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.Port != 18080 || c.RPCPort != 18091 || c.LogStreamPort != 18095 ||
		c.StaticDir != "/srv/public" || c.MaxHTTPRequestHeaderSize != "64KB" ||
		c.RequestIdle != 45*time.Minute || c.Timezone != "UTC" {
		t.Fatalf("server 段未正确映射: %+v", c)
	}
	if c.LogLevel != "debug" || c.AccessLogEnabled() {
		t.Fatalf("log 段未正确映射: level=%q accessLog=%v", c.LogLevel, c.AccessLogEnabled())
	}
	if c.DBDriver != "postgres" || c.DBURL != "jdbc:postgresql://db:5432/kuboard" ||
		c.DBUser != "kb" || c.DBPassword != "secret" || c.DBMaxOpen != 20 ||
		c.DBMaxIdle != 5 || c.DBMaxLife != 2*time.Hour || c.SQLMode != SQLModePostgre {
		t.Fatalf("database 段未正确映射: %+v", c)
	}
	if c.CacheProvider != "redis" || c.RedisMode != "sentinel" ||
		len(c.RedisNodes) != 2 || c.RedisNodes[0] != "sentinel-1:26379" ||
		c.RedisMaster != "mymaster" || c.RedisPassword != "redis-secret" || c.RedisDB != 3 {
		t.Fatalf("cache 段未正确映射: %+v", c)
	}
	if c.OutboundMaxIdleConnsPerHost != 7 || c.OutboundMaxConnsPerHost != 3 ||
		c.OutboundIdleConnTimeout != 40*time.Second || c.OutboundConnectTimeout != 5*time.Second ||
		c.OutboundRetryMax != 4 || c.OutboundRetryBackoff != 500*time.Millisecond {
		t.Fatalf("outbound 段未正确映射: %+v", c)
	}
	if c.OtelEndpoint != "collector:4317" || c.OtelInsecure || c.OtelSampleRate != 0.25 ||
		c.OtelServiceName != "kb-test" {
		t.Fatalf("otel 段未正确映射: %+v", c)
	}
	if c.MCPEnabled || c.MCPPort != 19090 {
		t.Fatalf("mcp 段未正确映射: enabled=%v port=%d", c.MCPEnabled, c.MCPPort)
	}
	if c.NacosAddr != "nacos:8848" || c.NacosContextPath != "/nacos" ||
		c.NacosNamespaceID != "prod" || c.NacosGroup != "KB" ||
		c.NacosServiceName != "kb-http" || c.NacosRPCServiceName != "kb-rpc" ||
		c.NacosDataId != "kb-custom.yaml" || c.NacosGrpcPort != 9848 ||
		c.NacosUsername != "u" || c.NacosPassword != "p" {
		t.Fatalf("nacos 段未正确映射: %+v", c)
	}
	if !c.SwaggerOn || c.SyncDeletedDataTTLDays != 7 || c.AdminDefaultPassword != "InitPass123!" {
		t.Fatalf("kuboard 段未正确映射: %+v", c)
	}
	if c.HelmStateDir != "/var/lib/kubuddy/helm" || !c.AuthAcceptAccessKeyEnabled() {
		t.Fatalf("helm/auth 段未正确映射: helm=%q auth=%v", c.HelmStateDir, c.AuthAcceptAccessKeyEnabled())
	}
}

// TestNewConfigFieldsEnvOverride 钉住新收编配置项的 env 兼容语义。
func TestNewConfigFieldsEnvOverride(t *testing.T) {
	t.Setenv("KUBOARD_ACCESS_LOG", "off")
	t.Setenv("AUTH_ACCEPT_ACCESS_KEY", "yes")
	t.Setenv("HELM_STATE_DIR", "/tmp/helm-state")
	t.Setenv("KUBOARD_ADMIN_DEFAULT_PASSWORD", "EnvPass123!")
	t.Setenv("TZ", "UTC")
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.AccessLogEnabled() {
		t.Fatal("KUBOARD_ACCESS_LOG=off 应关闭访问日志")
	}
	if !c.AuthAcceptAccessKeyEnabled() {
		t.Fatal("AUTH_ACCEPT_ACCESS_KEY=yes 应开启机器凭据开关")
	}
	if c.HelmStateDir != "/tmp/helm-state" {
		t.Fatalf("HelmStateDir = %q", c.HelmStateDir)
	}
	if c.AdminDefaultPassword != "EnvPass123!" {
		t.Fatalf("AdminDefaultPassword = %q", c.AdminDefaultPassword)
	}
	if c.Timezone != "UTC" {
		t.Fatalf("Timezone = %q, want UTC", c.Timezone)
	}
}

// TestLegacyLogLevelCompat 钉住旧 KUBOARD_LOG_LEVEL=debug 兼容映射（LOG_LEVEL 未设
// 时才生效），与旧 main.setupLogger 语义一致。
func TestLegacyLogLevelCompat(t *testing.T) {
	t.Run("仅 KUBOARD_LOG_LEVEL=debug", func(t *testing.T) {
		t.Setenv("LOG_LEVEL", "")
		t.Setenv("KUBOARD_LOG_LEVEL", "debug")
		c, err := Load("")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if c.LogLevel != "debug" {
			t.Fatalf("LogLevel = %q, want debug", c.LogLevel)
		}
	})
	t.Run("LOG_LEVEL 已设时不覆盖", func(t *testing.T) {
		t.Setenv("LOG_LEVEL", "warn")
		t.Setenv("KUBOARD_LOG_LEVEL", "debug")
		c, err := Load("")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if c.LogLevel != "warn" {
			t.Fatalf("LogLevel = %q, want warn", c.LogLevel)
		}
	})
}

// TestToggleSemantics 钉住两个开关各自的历史解析口径。
func TestToggleSemantics(t *testing.T) {
	for _, v := range []Toggle{"1", "true", "TRUE", "yes", "on", " TrUe "} {
		if !v.IsTrue() {
			t.Errorf("Toggle(%q).IsTrue() = false, want true", v)
		}
	}
	for _, v := range []Toggle{"", "0", "off", "false", "no", "yes-please"} {
		if v.IsTrue() {
			t.Errorf("Toggle(%q).IsTrue() = true, want false", v)
		}
	}
	for _, v := range []Toggle{"", "on", "1", "true", "yes", "anything"} {
		if !v.IsOn() {
			t.Errorf("Toggle(%q).IsOn() = false, want true", v)
		}
	}
	for _, v := range []Toggle{"off", "OFF", " 0 ", "false", "no"} {
		if v.IsOn() {
			t.Errorf("Toggle(%q).IsOn() = true, want false", v)
		}
	}
}
