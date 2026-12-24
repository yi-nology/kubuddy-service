// Package config 承载 Kuboard 的运行期配置。
//
// 配置文件统一位置：etc/config.yaml（仓库根目录；与 oekit LoadBootstrap 及同族
// 项目约定一致）。亦可经 -config 指定任意路径。
//
// 取值优先级（与原 Spring 的 ${ENV:default} 语义一致）：
//
//	环境变量 > 配置文件（etc/config.yaml） > 字段默认值
//
// 装载管线（oekit/core/config）：FillDefaults（default tag = 字段初始化器）→
// LoadFile（严格模式解码完整 YAML schema，未知键拒载）→ ApplyEnvOverlay（env tag
// 命中即覆盖，含显式 false/0）。环境变量名沿用原 application.yaml 的命名（env
// tag），便于容器化部署时直接复用。
package config

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	coreconfig "github.com/oekit/core/config"
	nacospkg "github.com/oekit/registry/nacos"
	"gopkg.in/yaml.v3"
)

// DefaultPath 是配置文件的统一位置（仓库根目录，与同族项目一致）。
const DefaultPath = "etc/config.yaml"

// Toggle 是兼容 YAML 原生布尔与既有字符串写法的开关值。
//
// 既有部署的 env 开关文案是 "1/true/yes/on" 与 "off/0/false/no"（strconv.ParseBool
// 不认 yes/on/no），为保持老环境变量语义同时让 YAML 可写原生 true/false，统一用
// 字符串承载原始值，由 IsTrue/IsOn 按各自历史口径判定。
type Toggle string

// UnmarshalYAML 接受任意标量（YAML 布尔 / 字符串 / 数字）并保留字面值。
func (t *Toggle) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("第 %d 行：期望标量，实际是 %s", node.Line, node.ShortTag())
	}
	*t = Toggle(strings.TrimSpace(node.Value))
	return nil
}

// IsTrue 按「1/true/yes/on 为真，其余为假」口径解析（REST 机器凭据开关）。
func (t Toggle) IsTrue() bool {
	switch strings.ToLower(strings.TrimSpace(string(t))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// IsOn 按「off/0/false/no 为关，其余为开」口径解析（访问日志开关，默认开）。
func (t Toggle) IsOn() bool {
	switch strings.ToLower(strings.TrimSpace(string(t))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

func toggleFromBool(b bool) Toggle {
	if b {
		return "true"
	}
	return "false"
}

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
//
// 默认值 = default tag（原字面量默认值），环境变量名 = env tag（沿用原
// application.yaml 的命名）。装载顺序见 Load。
type Config struct {
	// Server
	Port        int           `default:"9090" env:"SERVER_PORT"`
	StaticDir   string        `default:"./public" env:"STATIC_LOCATIONS"`
	SwaggerOn   bool          `env:"KUBOARD_SWAGGER_ENABLED"`
	RequestIdle time.Duration `default:"30m" env:"KUBOARD_REQUEST_IDLE"`
	// Timezone 是响应时间戳时区（原 TZ 环境变量，默认 Asia/Shanghai 对齐原版
	// spring.jackson.time-zone）。
	Timezone string `default:"Asia/Shanghai" env:"TZ"`

	// LogLevel 是日志级别（issue #16 的 Nacos 托管面之一）。
	//
	// ⚠ env 名沿用 logx 的 LOG_LEVEL（logx 自己读它）⇒ 本字段与日志门面读的是
	// **同一个** env，不会出现「配置说 info、日志门面说 debug」的分叉。
	LogLevel string `env:"LOG_LEVEL"`
	// AccessLog 是访问日志开关（原 KUBOARD_ACCESS_LOG 环境变量；默认开）。
	AccessLog Toggle `default:"on" env:"KUBOARD_ACCESS_LOG"`
	// LogStreamPort 是独立端口（日志流 / exec 终端 / plan SSE / 探针 / metrics）。
	//
	// ⚠ env 名沿用既有的 LOGSTREAM_PORT（原实现直接读 env）⇒ 行为不变，
	// 只是把读取点收敛到配置层（Nacos 托管面需要它）。
	LogStreamPort int `default:"19095" env:"LOGSTREAM_PORT"`
	// RPCPort 是 Kitex RPC 端点的监听端口（issue #14）。
	//
	// ⚠ **为什么不是 9090**（issue 原文写「Kitex server 落 9090」）：本仓的 HTTP
	// 主端口**就是 9090** —— SERVER_PORT 默认值、部署清单（deploy/k8s-home/10-kuboard.yaml
	// 的 containerPort/Service targetPort）、探针口径与 819 例黄金对拍矩阵全部锚在
	// 9090 ⇒ 同进程不能在 9090 再起第二个 listener（端口独占）。
	// ⇒ RPC 落**独立端口**（默认 9091，可用 SERVER_RPC_PORT 覆盖）：主端口路由与
	// 对拍契约零变化（issue 判据 5），且 RPC 端口经 NNS 注册名「kubuddy-rpc」下发
	// ⇒ 消费方按 rpcx.DiscoveryName 发现即可，无须写死端口。
	RPCPort int `default:"9091" env:"SERVER_RPC_PORT"`

	// Database
	SQLMode    SQLMode
	DBDriver   string        `default:"mysql" env:"DB_DRIVER"`
	DBURL      string        `default:"jdbc:mysql://localhost:3306/kuboard?serverTimezone=GMT%2B8&characterEncoding=UTF-8" env:"DB_URL"`
	DBUser     string        `default:"kuboard" env:"DB_USERNAME"`
	DBPassword string        `default:"Kuboard123" env:"DB_PASSWORD"`
	DBMaxOpen  int           `default:"50" env:"DB_MAX_OPEN_CONNS"`
	DBMaxIdle  int           `default:"10" env:"DB_MAX_IDLE_CONNS"`
	DBMaxLife  time.Duration `default:"1h" env:"DB_MAX_LIFETIME"`

	// Cache
	CacheProvider string   `default:"caffeine" env:"KUBOARD_CACHE_PROVIDER"`
	RedisMode     string   `default:"standalone" env:"KUBOARD_CACHE_REDIS_MODE"`
	RedisNodes    []string `default:"localhost:6379" env:"KUBOARD_CACHE_REDIS_NODES"`
	RedisMaster   string   `default:"master" env:"KUBOARD_CACHE_REDIS_SENTINEL_MASTER"`
	RedisPassword string   `env:"KUBOARD_CACHE_REDIS_PASSWORD"`
	RedisDB       int      `env:"KUBOARD_CACHE_REDIS_DATABASE"`

	// 出站 apiserver 调用的可配置参数（issue #30 判据 4）。
	//
	// ⚠ pkg/config **不能** import pkg/cluster（pkg/cluster → pkg/db → pkg/config
	// 已构成环）⇒ 映射在 main.go 手写装配（仓内唯一起点）。
	//
	// 默认值与 pkg/cluster.DefaultOutboundOptions() **逐条一致**（由 pkg/cluster 的
	// TestOutboundDefaultsMatchConfigLayer 钉住 ⇒ 两层不会各改一处而漂移）。
	//
	//   · KUBOARD_OUTBOUND_RETRY_MAX=0 ⇒ 关闭只读重试（0 是合法值，不是「未配置」）；
	//   · KUBOARD_OUTBOUND_MAX_CONNS_PER_HOST=0 ⇒ 每 host 不限连接数。
	OutboundMaxIdleConnsPerHost   int           `default:"10" env:"KUBOARD_OUTBOUND_MAX_IDLE_CONNS_PER_HOST"`
	OutboundMaxConnsPerHost       int           `default:"0" env:"KUBOARD_OUTBOUND_MAX_CONNS_PER_HOST"`
	OutboundIdleConnTimeout       time.Duration `default:"90s" env:"KUBOARD_OUTBOUND_IDLE_CONN_TIMEOUT"`
	OutboundConnectTimeout        time.Duration `default:"10s" env:"KUBOARD_OUTBOUND_CONNECT_TIMEOUT"`
	OutboundResponseHeaderTimeout time.Duration `default:"60s" env:"KUBOARD_OUTBOUND_RESPONSE_HEADER_TIMEOUT"`
	OutboundRetryMax              int           `default:"1" env:"KUBOARD_OUTBOUND_RETRY_MAX"`
	OutboundRetryBackoff          time.Duration `default:"200ms" env:"KUBOARD_OUTBOUND_RETRY_BACKOFF"`

	// OTel 链路（issue #17）。
	//
	// ⚠ **默认不启用**：OtelEndpoint 为空 ⇒ 不装 provider、不连 collector ⇒
	// 本地开发零开销（全局 tracer/propagator 仍是 noop ⇒ 出站 span 不产生、
	// traceparent 不注入）。
	OtelEndpoint string `env:"KUBOARD_OTEL_ENDPOINT"`
	// OtelInsecure 是否跳过 TLS（本地开发 true，生产 false）。
	OtelInsecure bool `default:"true" env:"KUBOARD_OTEL_INSECURE"`
	// OtelSampleRate 是采样率（0~1；1 = 全量）。
	OtelSampleRate float64 `default:"1" env:"KUBOARD_OTEL_SAMPLE_RATE"`
	// OtelServiceName 是 resource 的 service.name（平台按它聚合链路）。
	OtelServiceName string `default:"kubuddy" env:"KUBOARD_OTEL_SERVICE_NAME"`

	// MCP
	MCPEnabled bool `default:"true" env:"KUBOARD_MCP_ENABLED"`
	MCPPort    int  `default:"9090" env:"KUBOARD_MCP_PORT"`

	// Nacos 是服务注册与发现（NNS）的接入配置（issue #15）。
	//
	// ⚠ **零值（NacosAddr 为空）⇒ 不启用注册** ⇒ 本地开发与无 Nacos 环境
	// **零副作用**（不连 Nacos、不注册实例、不反注册）。
	//
	// 字段口径对齐 oekit registry/nacos 的 Bootstrap；YAML 与 env tag 双通道
	// （env 命中覆盖 etc/config.yaml；见本文件头）。
	//
	// · NacosNamespaceID：namespace 按环境隔离 —— 每个环境部署各自设置
	//   （dev / prod 各用自己的 namespace），默认值只给本地开发用；
	// · NacosServiceName：注册到 NNS 的服务名（平台按此名发现实例）；
	// · NacosGrpcPort：NodePort 形态下 gRPC 端口覆写（容器端口 9848）。
	NacosAddr        string `env:"NACOS_ADDR"`
	NacosContextPath string `env:"NACOS_CONTEXT_PATH"`
	NacosNamespaceID string `default:"dev" env:"NACOS_NAMESPACE_ID"`
	NacosGroup       string `default:"DEFAULT_GROUP" env:"NACOS_GROUP"`
	NacosServiceName string `default:"kubuddy-service" env:"NACOS_SERVICE_NAME"`
	// NacosDataId 是**配置中心**的 dataId（issue #16）。
	//
	// 空 = 按 namespace 推导（kubuddy.yaml / kubuddy-prod.yaml，见
	// ResolveConfigDataID）；显式配置优先。
	//
	// ⚠ 判据 2：prod namespace 下 dataId 必须带 -prod 后缀，否则**启动 fail-fast**
	// （见 ValidateConfigDataID）—— 不用 dev dataId 起 prod 实例。
	NacosDataId   string `env:"NACOS_DATA_ID"`
	NacosGrpcPort uint64 `env:"NACOS_GRPC_PORT"`
	NacosUsername string `env:"NACOS_USERNAME"`
	NacosPassword string `env:"NACOS_PASSWORD"`
	// NacosRPCServiceName 是 RPC 端点在 NNS 的注册名（issue #14）。
	//
	// 与 HTTP 服务名（NacosServiceName，默认 kubuddy-service）**分名注册**：NNS 的
	// Instance 是单端口模型，一个进程的 HTTP 端点与 RPC 端点各占一个名字 ⇒
	// 平台按名发现时不会把两个端点混出（octopus 同款口径）。
	NacosRPCServiceName string `default:"kubuddy-rpc" env:"NACOS_RPC_SERVICE_NAME"`

	// MaxHTTPRequestHeaderSize 对应上游 application.yaml:90 的
	// server.max-http-request-header-size（默认 32KB）——
	// 上游 DiagnosticsService.parseMaxHttpRequestHeaderSize 用它算出诊断快照里的
	// maxRequestHeaderBytes（DataSize.parse → 字节数）。
	MaxHTTPRequestHeaderSize string `default:"32KB" env:"KUBOARD_MAX_HTTP_REQUEST_HEADER_SIZE"`
	// Sync 对应原 application.yaml 的 kuboard.sync.* 段（不在 kb_system_config 里）。
	// SyncDeletedDataTTLDays 即原 @Value("${kuboard.sync.deleted-data-ttl-days:30}")，
	// 决定 kb_cluster_sync_data_deleted 的保留天数。
	SyncDeletedDataTTLDays int `default:"30" env:"KUBOARD_SYNC_DELETED_DATA_TTL_DAYS"`
	// AdminDefaultPassword 是内置 admin 初始密码（原 KUBOARD_ADMIN_DEFAULT_PASSWORD
	// 环境变量；空/空白 = 跳过，不报错）。
	AdminDefaultPassword string `env:"KUBOARD_ADMIN_DEFAULT_PASSWORD"`
	// HelmStateDir 是 Helm 仓库清单与索引缓存根目录（原 HELM_STATE_DIR 环境变量；
	// 空 = os.TempDir()）。
	HelmStateDir string `env:"HELM_STATE_DIR"`
	// AuthAcceptAccessKey 是 REST 机器凭据（<AK>.<SK>）只读面开关（原
	// AUTH_ACCEPT_ACCESS_KEY 环境变量；默认关闭，保持对拍契约）。
	AuthAcceptAccessKey Toggle `env:"AUTH_ACCEPT_ACCESS_KEY"`
}

// AccessLogEnabled 报告访问日志是否开启（默认开启）。
func (c *Config) AccessLogEnabled() bool { return c.AccessLog.IsOn() }

// AuthAcceptAccessKeyEnabled 报告 REST 机器凭据开关是否开启。
func (c *Config) AuthAcceptAccessKeyEnabled() bool { return c.AuthAcceptAccessKey.IsTrue() }

// NacosBootstrap 组装 oekit registry/nacos 的 Bootstrap 配置。
//
// ok=false ⇒ **未启用注册**（NacosAddr 为空）⇒ 调用方**不要**挂 WithNNS
// （挂了就会进注册流程 ⇒ 本地开发会连 Nacos、注册失败刷日志）。
//
// DataId **不填**：配置中心面（dataId 拉配置、热更）是 issue #16 的范围，
// 本单只做**服务注册与发现** ⇒ 两者不混。
func (c *Config) NacosBootstrap() (nacospkg.Bootstrap, bool) {
	if c.NacosAddr == "" {
		return nacospkg.Bootstrap{}, false
	}
	return nacospkg.Bootstrap{
		Addr:        c.NacosAddr,
		ContextPath: c.NacosContextPath,
		NamespaceId: c.NacosNamespaceID,
		Group:       c.NacosGroup,
		ServiceName: c.NacosServiceName,
		GrpcPort:    c.NacosGrpcPort,
		Username:    c.NacosUsername,
		Password:    c.NacosPassword,
	}, true
}

// NacosRPCBootstrap 组装 RPC 端点的 NNS Bootstrap（issue #14）。
//
// 与 NacosBootstrap 同源（同一 Nacos / namespace / group），**只有服务名不同**
// （NacosRPCServiceName，默认 kubuddy-rpc）⇒ HTTP 端点与 RPC 端点分名注册。
//
// ok=false ⇒ 未启用注册（NacosAddr 为空）⇒ 调用方**不要**挂 WithNNS
// （挂了就会进注册流程 ⇒ 本地开发会连 Nacos、注册失败刷日志）。
func (c *Config) NacosRPCBootstrap() (nacospkg.Bootstrap, bool) {
	b, ok := c.NacosBootstrap()
	if !ok {
		return nacospkg.Bootstrap{}, false
	}
	b.ServiceName = c.NacosRPCServiceName
	return b, true
}

// Load 装载配置：字段默认值（default tag）→ 配置文件（etc/config.yaml，完整
// YAML schema，严格模式：未知键拒载）→ 环境变量（env tag，命中即覆盖，含显式
// false/0）。
//
// 三级优先级与原 Spring 的 ${ENV:default} 语义一致：环境变量 > 配置文件 > 默认值。
//
// 两个历史行为由 core/config 的对应能力承接（此前 Batch A 曾因此阻断采纳，
// 现版本已补齐：core#50 的环境 overlay + WithLenientEnv）：
//
//   - KUBOARD_MCP_ENABLED=false 必须压过默认 true —— ApplyEnvOverlay「env 命中
//     即覆盖（含显式零值）」；ApplyEnv 的「只填零值」语义做不到这一点。
//   - SERVER_PORT=abc 不得阻断启动 —— WithLenientEnv：非法 env 值 WARN 后跳过，
//     保留文件/默认值（对齐 Spring ${ENV:default} 的宽松回退）。
func Load(configFile string) (*Config, error) {
	c := &Config{}
	if err := coreconfig.FillDefaults(c); err != nil {
		return nil, fmt.Errorf("填充配置默认值: %w", err)
	}
	if configFile != "" {
		var fc fileConfig
		if err := coreconfig.LoadFile(configFile, &fc, coreconfig.WithStrict()); err != nil {
			return nil, err
		}
		fc.applyTo(c)
	}
	if err := coreconfig.ApplyEnvOverlay(c, coreconfig.WithLenientEnv()); err != nil {
		return nil, fmt.Errorf("应用环境变量: %w", err)
	}
	c.normalize()
	return c, nil
}

// fileConfig 镜像 etc/config.yaml 的完整 YAML schema（分节 snake_case）。
//
// 字段用指针区分「键缺失」与「显式零值」：键缺失 ⇒ 保留字段默认值；显式写 0/false
// ⇒ 按文件值覆盖（与旧实现一致）。
//
// 用原生 YAML 类型解码（int/bool/float/string）：不再兼容 Spring 松散绑定的
// 带引号标量（`port: "8080"` 一类直接 fail-closed）。严格模式（WithStrict）下
// 未知键直接拒载，报错带嵌套路径与该层合法键清单。
type fileConfig struct {
	Server   *fileServer   `yaml:"server"`
	Log      *fileLog      `yaml:"log"`
	Database *fileDatabase `yaml:"database"`
	Cache    *fileCache    `yaml:"cache"`
	Outbound *fileOutbound `yaml:"outbound"`
	OTel     *fileOTel     `yaml:"otel"`
	MCP      *fileMCP      `yaml:"mcp"`
	Nacos    *fileNacos    `yaml:"nacos"`
	Kuboard  *fileKuboard  `yaml:"kuboard"`
	Helm     *fileHelm     `yaml:"helm"`
	Auth     *fileAuth     `yaml:"auth"`
}

type fileServer struct {
	Port                     *int           `yaml:"port"`
	RPCPort                  *int           `yaml:"rpc_port"`
	LogStreamPort            *int           `yaml:"log_stream_port"`
	StaticDir                *string        `yaml:"static_dir"`
	MaxHTTPRequestHeaderSize *string        `yaml:"max_http_request_header_size"`
	RequestIdle              *time.Duration `yaml:"request_idle"`
	Timezone                 *string        `yaml:"timezone"`
}

type fileLog struct {
	Level     *string `yaml:"level"`
	AccessLog *bool   `yaml:"access_log"`
}

type fileDatabase struct {
	Driver       *string        `yaml:"driver"`
	URL          *string        `yaml:"url"`
	User         *string        `yaml:"user"`
	Password     *string        `yaml:"password"`
	MaxOpenConns *int           `yaml:"max_open_conns"`
	MaxIdleConns *int           `yaml:"max_idle_conns"`
	MaxLifetime  *time.Duration `yaml:"max_lifetime"`
}

type fileCache struct {
	Provider *string    `yaml:"provider"`
	Redis    *fileRedis `yaml:"redis"`
}

type fileRedis struct {
	Mode     *string   `yaml:"mode"`
	Nodes    *[]string `yaml:"nodes"`
	Master   *string   `yaml:"master"`
	Password *string   `yaml:"password"`
	DB       *int      `yaml:"db"`
}

type fileOutbound struct {
	MaxIdleConnsPerHost   *int           `yaml:"max_idle_conns_per_host"`
	MaxConnsPerHost       *int           `yaml:"max_conns_per_host"`
	IdleConnTimeout       *time.Duration `yaml:"idle_conn_timeout"`
	ConnectTimeout        *time.Duration `yaml:"connect_timeout"`
	ResponseHeaderTimeout *time.Duration `yaml:"response_header_timeout"`
	RetryMax              *int           `yaml:"retry_max"`
	RetryBackoff          *time.Duration `yaml:"retry_backoff"`
}

type fileOTel struct {
	Endpoint    *string  `yaml:"endpoint"`
	Insecure    *bool    `yaml:"insecure"`
	SampleRate  *float64 `yaml:"sample_rate"`
	ServiceName *string  `yaml:"service_name"`
}

type fileMCP struct {
	Enabled *bool `yaml:"enabled"`
	Port    *int  `yaml:"port"`
}

type fileNacos struct {
	Addr           *string `yaml:"addr"`
	ContextPath    *string `yaml:"context_path"`
	NamespaceID    *string `yaml:"namespace_id"`
	Group          *string `yaml:"group"`
	ServiceName    *string `yaml:"service_name"`
	RPCServiceName *string `yaml:"rpc_service_name"`
	DataID         *string `yaml:"data_id"`
	GrpcPort       *uint64 `yaml:"grpc_port"`
	Username       *string `yaml:"username"`
	Password       *string `yaml:"password"`
}

type fileKuboard struct {
	Docs                 *fileDocs `yaml:"docs"`
	Sync                 *fileSync `yaml:"sync"`
	AdminDefaultPassword *string   `yaml:"admin_default_password"`
}

type fileDocs struct {
	EnableSwagger *bool `yaml:"enable_swagger"`
}

type fileSync struct {
	DeletedDataTTLDays *int `yaml:"deleted_data_ttl_days"`
}

type fileHelm struct {
	StateDir *string `yaml:"state_dir"`
}

type fileAuth struct {
	AcceptAccessKey *bool `yaml:"accept_access_key"`
}

// applyTo 把文件里**显式出现**的键覆盖到已填默认值的 Config 上（env 在之后覆盖）。
func (fc *fileConfig) applyTo(c *Config) {
	if s := fc.Server; s != nil {
		if s.Port != nil {
			c.Port = *s.Port
		}
		if s.RPCPort != nil {
			c.RPCPort = *s.RPCPort
		}
		if s.LogStreamPort != nil {
			c.LogStreamPort = *s.LogStreamPort
		}
		if s.StaticDir != nil {
			c.StaticDir = *s.StaticDir
		}
		if s.MaxHTTPRequestHeaderSize != nil {
			c.MaxHTTPRequestHeaderSize = *s.MaxHTTPRequestHeaderSize
		}
		if s.RequestIdle != nil {
			c.RequestIdle = *s.RequestIdle
		}
		if s.Timezone != nil {
			c.Timezone = *s.Timezone
		}
	}
	if l := fc.Log; l != nil {
		if l.Level != nil {
			c.LogLevel = *l.Level
		}
		if l.AccessLog != nil {
			c.AccessLog = toggleFromBool(*l.AccessLog)
		}
	}
	if d := fc.Database; d != nil {
		if d.Driver != nil {
			c.DBDriver = *d.Driver
		}
		if d.URL != nil {
			c.DBURL = *d.URL
		}
		if d.User != nil {
			c.DBUser = *d.User
		}
		if d.Password != nil {
			c.DBPassword = *d.Password
		}
		if d.MaxOpenConns != nil {
			c.DBMaxOpen = *d.MaxOpenConns
		}
		if d.MaxIdleConns != nil {
			c.DBMaxIdle = *d.MaxIdleConns
		}
		if d.MaxLifetime != nil {
			c.DBMaxLife = *d.MaxLifetime
		}
	}
	if ca := fc.Cache; ca != nil {
		if ca.Provider != nil {
			c.CacheProvider = *ca.Provider
		}
		if r := ca.Redis; r != nil {
			if r.Mode != nil {
				c.RedisMode = *r.Mode
			}
			if r.Nodes != nil {
				nodes := make([]string, 0, len(*r.Nodes))
				for _, n := range *r.Nodes {
					if s := strings.TrimSpace(n); s != "" {
						nodes = append(nodes, s)
					}
				}
				c.RedisNodes = nodes
			}
			if r.Master != nil {
				c.RedisMaster = *r.Master
			}
			if r.Password != nil {
				c.RedisPassword = *r.Password
			}
			if r.DB != nil {
				c.RedisDB = *r.DB
			}
		}
	}
	if o := fc.Outbound; o != nil {
		if o.MaxIdleConnsPerHost != nil {
			c.OutboundMaxIdleConnsPerHost = *o.MaxIdleConnsPerHost
		}
		if o.MaxConnsPerHost != nil {
			c.OutboundMaxConnsPerHost = *o.MaxConnsPerHost
		}
		if o.IdleConnTimeout != nil {
			c.OutboundIdleConnTimeout = *o.IdleConnTimeout
		}
		if o.ConnectTimeout != nil {
			c.OutboundConnectTimeout = *o.ConnectTimeout
		}
		if o.ResponseHeaderTimeout != nil {
			c.OutboundResponseHeaderTimeout = *o.ResponseHeaderTimeout
		}
		if o.RetryMax != nil {
			c.OutboundRetryMax = *o.RetryMax
		}
		if o.RetryBackoff != nil {
			c.OutboundRetryBackoff = *o.RetryBackoff
		}
	}
	if ot := fc.OTel; ot != nil {
		if ot.Endpoint != nil {
			c.OtelEndpoint = *ot.Endpoint
		}
		if ot.Insecure != nil {
			c.OtelInsecure = *ot.Insecure
		}
		if ot.SampleRate != nil {
			c.OtelSampleRate = *ot.SampleRate
		}
		if ot.ServiceName != nil {
			c.OtelServiceName = *ot.ServiceName
		}
	}
	if m := fc.MCP; m != nil {
		if m.Enabled != nil {
			c.MCPEnabled = *m.Enabled
		}
		if m.Port != nil {
			c.MCPPort = *m.Port
		}
	}
	if n := fc.Nacos; n != nil {
		if n.Addr != nil {
			c.NacosAddr = *n.Addr
		}
		if n.ContextPath != nil {
			c.NacosContextPath = *n.ContextPath
		}
		if n.NamespaceID != nil {
			c.NacosNamespaceID = *n.NamespaceID
		}
		if n.Group != nil {
			c.NacosGroup = *n.Group
		}
		if n.ServiceName != nil {
			c.NacosServiceName = *n.ServiceName
		}
		if n.RPCServiceName != nil {
			c.NacosRPCServiceName = *n.RPCServiceName
		}
		if n.DataID != nil {
			c.NacosDataId = *n.DataID
		}
		if n.GrpcPort != nil {
			c.NacosGrpcPort = *n.GrpcPort
		}
		if n.Username != nil {
			c.NacosUsername = *n.Username
		}
		if n.Password != nil {
			c.NacosPassword = *n.Password
		}
	}
	if k := fc.Kuboard; k != nil {
		if k.Docs != nil && k.Docs.EnableSwagger != nil {
			c.SwaggerOn = *k.Docs.EnableSwagger
		}
		if k.Sync != nil && k.Sync.DeletedDataTTLDays != nil {
			c.SyncDeletedDataTTLDays = *k.Sync.DeletedDataTTLDays
		}
		if k.AdminDefaultPassword != nil {
			c.AdminDefaultPassword = *k.AdminDefaultPassword
		}
	}
	if h := fc.Helm; h != nil && h.StateDir != nil {
		c.HelmStateDir = *h.StateDir
	}
	if a := fc.Auth; a != nil && a.AcceptAccessKey != nil {
		c.AuthAcceptAccessKey = toggleFromBool(*a.AcceptAccessKey)
	}
}

// resolveSQLMode 由驱动名与 JDBC URL 推断 SQLMode（DBURL 优先于 DBDriver）。
func resolveSQLMode(driver, dbURL string) SQLMode {
	switch {
	case strings.Contains(dbURL, "jdbc:postgresql"), strings.Contains(driver, "postgresql"):
		return SQLModePostgre
	case strings.Contains(dbURL, "jdbc:opengauss"), strings.Contains(driver, "opengauss"):
		return SQLModeOpenGauss
	case strings.Contains(dbURL, "jdbc:mariadb"), strings.Contains(driver, "mariadb"):
		return SQLModeMySQL
	default:
		return SQLModeMySQL
	}
}

// normalize 把 JDBC 风格的 URL 归一化成各驱动认识的形态，并推断 SQLMode。
func (c *Config) normalize() {
	c.SQLMode = resolveSQLMode(c.DBDriver, c.DBURL)

	// Nacos 的三个标识字段兜底：**显式传空串**（env 命中即覆盖，含空值）
	// 会把注册面打成空服务名/空 namespace ⇒ 注册必然失败且难排查 ⇒ 回落默认。
	// 仅在启用注册时兜底（未启用时这些字段无意义）。
	if c.NacosAddr != "" {
		if c.NacosServiceName == "" {
			c.NacosServiceName = "kubuddy-service"
		}
		if c.NacosNamespaceID == "" {
			c.NacosNamespaceID = "dev"
		}
		if c.NacosGroup == "" {
			c.NacosGroup = "DEFAULT_GROUP"
		}
	}
}

// GormDSN 产出 GORM 使用的 DSN。
//
// 原实现用 JDBC URL（jdbc:mysql://host:port/db?opts / jdbc:postgresql://...），
// 而 GORM 两种驱动的 DSN 语法完全不同：
//
//	MySQL : user:pass@tcp(host:port)/db?opts（默认带 transaction_isolation='READ-COMMITTED'）
//	PG    : host=host port=port user=... password=... dbname=... sslmode=prefer（引号转义值）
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
	// #95：对齐上游 ReadCommittedIsolationPostProcessor —— 每条连接会话隔离级别
	// 设为 READ COMMITTED，避免 MySQL 默认 REPEATABLE READ 的 next-key/gap 锁
	// 在并发 upsert/归档时触发 InnoDB 死锁（go-sql-driver 会把该参数作为
	// 系统变量下发：SET transaction_isolation='READ-COMMITTED'）。URL 显式带
	// transaction_isolation / tx_isolation 时尊重之（白名单保留）。
	if q.Get("transaction_isolation") == "" && q.Get("tx_isolation") == "" {
		q.Set("transaction_isolation", "'READ-COMMITTED'")
	}
	dropJDBCOnlyParams(q)

	dsn := fmt.Sprintf("%s:%s@tcp(%s)/%s", c.DBUser, c.DBPassword, u.Host, strings.TrimPrefix(u.Path, "/"))
	if enc := q.Encode(); enc != "" {
		dsn += "?" + enc
	}
	return dsn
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

// safeMySQLSystemVars 是允许透传给 go-sql-driver（作为 MySQL 系统变量下发）的
// 白名单。go-sql-driver 会把所有不认识的 query 参数拼成 SET 系统变量执行，
// 未知参数会让 MySQL 8 直接报 Error 1193（#87：JDBC 的 allowPublicKeyRetrieval /
// cachePrepStmts 等黑名单遗漏项曾导致连接建立即失败）⇒ 改为白名单：只保留
// 驱动参数与明确合法的少数 MySQL 系统变量，其余一律丢弃。
var safeMySQLSystemVars = map[string]bool{
	"sql_mode":                 true,
	"time_zone":                true,
	"transaction_isolation":    true,
	"tx_isolation":             true,
	"innodb_lock_wait_timeout": true,
	"autocommit":               true,
	"sql_select_limit":         true,
	"sql_safe_updates":         true,
	"sql_big_selects":          true,
	"sql_notes":                true,
	"sql_warnings":             true,
	"group_concat_max_len":     true,
	"max_execution_time":       true,
	"wait_timeout":             true,
	"interactive_timeout":      true,
	"lock_wait_timeout":        true,
	"net_write_timeout":        true,
	"net_read_timeout":         true,
	"character_set_client":     true,
	"character_set_connection": true,
	"character_set_results":    true,
	"character_set_server":     true,
}

// dropJDBCOnlyParams 只保留 go-sql-driver 驱动参数与合法 MySQL 系统变量白名单，
// 其余 JDBC/连接池查询参数一律丢弃（#87：黑名单式漏项多，白名单 fail-safe）。
func dropJDBCOnlyParams(q url.Values) {
	for k := range q {
		lk := strings.ToLower(k)
		if driverParams[lk] || safeMySQLSystemVars[lk] {
			continue
		}
		q.Del(k)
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
	q := u.Query()
	// #88：口令/用户等值按 libpq key=value 规则做引号 + 反斜杠转义，
	// 否则含空格/引号/反斜杠的口令会被 pgconn 截断解析失败。
	parts := []string{
		"host=" + pgDSNQuote(host),
		"port=" + pgDSNQuote(port),
		"user=" + pgDSNQuote(c.DBUser),
		"password=" + pgDSNQuote(c.DBPassword),
		"dbname=" + pgDSNQuote(dbName),
		"sslmode=" + pgDSNSSLMode(q),
	}
	if s := q.Get("currentSchema"); s != "" {
		parts = append(parts, "search_path="+pgDSNQuote(s))
	}
	// PG 的 TIMESTAMP（无时区）列若 DSN 不带 timezone，pgx 默认以 UTC 重建墙钟，
	// TZ=Asia/Shanghai 下往返整体偏 +8h（#86）。带 timezone 后 GORM 注册
	// TimestampCodec.ScanLocation 并对齐会话时区，往返回到真实瞬间。
	tz := c.Timezone
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	if q.Get("timezone") == "" && q.Get("TimeZone") == "" && q.Get("time_zone") == "" {
		parts = append(parts, "timezone="+pgDSNQuote(tz))
	}
	// #95：对齐上游 ReadCommittedIsolationPostProcessor（PG/openGauss 分支）：
	// 会话默认隔离级别设为 READ COMMITTED，作为启动包运行期参数下发。
	iso := strings.TrimSpace(q.Get("default_transaction_isolation"))
	if iso == "" {
		iso = "read committed"
	}
	parts = append(parts, "default_transaction_isolation="+pgDSNQuote(iso))
	return strings.Join(parts, " ")
}

// pgDSNQuote 按 libpq key=value 规则转义一个连接参数值：
// 空串、含空白/单引号/反斜杠的值用单引号包裹，内部 ' 与 \ 用反斜杠转义。
// 与 pgconn.parseKeywordValueSettings 的解析规则一一对应。
func pgDSNQuote(v string) string {
	if v == "" {
		return "''"
	}
	needs := false
	for i := range len(v) {
		if v[i] <= ' ' || v[i] == '\'' || v[i] == '\\' {
			needs = true
			break
		}
	}
	if !needs {
		return v
	}
	var b strings.Builder
	b.Grow(len(v) + 2)
	b.WriteByte('\'')
	for i := range len(v) {
		if v[i] == '\'' || v[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(v[i])
	}
	b.WriteByte('\'')
	return b.String()
}

// pgDSNSSLMode 从 JDBC URL query 解析 sslmode：
//   - 显式 sslmode 合法值直接采用；
//   - ssl=true/1/yes ⇒ require；ssl=false/0/no ⇒ disable；
//   - 未指定时回落 prefer（与 libpq/pgjdbc 默认一致：能 SSL 则 SSL，
//     否则回落明文）——不再无条件 disable（#88：要求 SSL 的托管 PG 会被
//     直接判失败或被迫降级）。
func pgDSNSSLMode(q url.Values) string {
	if s := strings.ToLower(strings.TrimSpace(q.Get("sslmode"))); s != "" {
		switch s {
		case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
			return s
		}
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("ssl"))) {
	case "true", "1", "yes":
		return "require"
	case "false", "0", "no":
		return "disable"
	}
	return "prefer"
}

// Redact 返回**脱敏后**的 DSN，用于日志与错误信息。
//
// 背景（P0，2026-12-07 审计）：此前本函数直接返回 GormDSN()，而两种 DSN 形态
// 都内嵌口令（MySQL `user:pass@tcp(...)`、PG `password=...`）⇒ main.go 的启动
// 日志与 db.New 的连接失败错误都会把 DB 口令**明文**写进 stdout / 容器日志采集。
// 函数名与注释说的是「脱敏」，实现却相反，且全仓无任何断言钉住它。
//
// 现在：口令一律掩码，保留 driver / host / port / db / user 便于排障。
// 只影响日志面 —— 全仓仅 main.go 与 pkg/db/db.go 两处消费，都不进响应体，
// 与原版对拍零影响。
func (c *Config) Redact() string {
	dsn := c.GormDSN()
	if pw := c.DBPassword; pw != "" {
		switch {
		case strings.Contains(dsn, "password="):
			dsn = maskPGPassword(dsn)
		case strings.Contains(dsn, "@tcp("):
			dsn = maskMySQLPassword(dsn)
		}
		// 兜底：任何形态（含原生 DSN 直通、带空格/分隔符的口令）下口令仍出现
		// ⇒ 全文掩码。宁可日志难读，不可泄漏。
		if strings.Contains(dsn, pw) {
			dsn = strings.ReplaceAll(dsn, pw, "***")
		}
	}
	return fmt.Sprintf("driver=%s url=%s user=%s", c.DBDriver, dsn, c.DBUser)
}

// maskMySQLPassword 掩码 `user:pass@tcp(...)` 里的 pass 段（只动 @tcp( 之前的部分，
// 因此 host / db / query 不受影响）。
func maskMySQLPassword(dsn string) string {
	at := strings.Index(dsn, "@tcp(")
	if at <= 0 {
		return dsn
	}
	head := dsn[:at]
	colon := strings.Index(head, ":")
	if colon < 0 {
		return dsn
	}
	return head[:colon+1] + "***" + dsn[at:]
}

// maskPGPassword 掩码 `password=...` 的完整值。
//
// #88：值可能按 libpq 规则带单引号并含空格（`password='pg secret'`）。
// 旧实现只掩到第一个空格 ⇒ 口令后半段（secret）原样留在日志/错误信息里。
// 现在按 token 边界识别：带引号则扫到未转义的闭合引号（含引号整体掩码），
// 否则扫到空白/串尾。
func maskPGPassword(dsn string) string {
	const key = "password="
	search := 0
	for {
		rel := strings.Index(dsn[search:], key)
		if rel < 0 {
			return dsn
		}
		i := search + rel
		// 只匹配独立关键字（前面是空白或串首），避免误伤 xpassword=。
		if i > 0 && !isPGDSNSpace(dsn[i-1]) {
			search = i + len(key)
			continue
		}
		start := i + len(key)
		end := pgDSNValueEnd(dsn, start)
		return dsn[:start] + "***" + dsn[end:]
	}
}

func isPGDSNSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// pgDSNValueEnd 返回 key=value 串中从 start 开始的值结束位置（不含）。
func pgDSNValueEnd(dsn string, start int) int {
	if start < len(dsn) && dsn[start] == '\'' {
		for i := start + 1; i < len(dsn); i++ {
			if dsn[i] == '\\' {
				i++
				continue
			}
			if dsn[i] == '\'' {
				return i + 1
			}
		}
		return len(dsn)
	}
	end := start
	for end < len(dsn) && !isPGDSNSpace(dsn[end]) {
		end++
	}
	return end
}
