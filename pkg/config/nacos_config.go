package config

// 本文件承载 **Nacos 配置中心**接线（issue #16）：基础设施配置的托管面。
//
// 判据落点：
//
//	1. 仅基础设施配置接入 dataId ⇒ 托管面由 InfraOverrides **白名单**界定；
//	2. prod dataId 非 *-prod ⇒ 启动 fail-fast（ValidateConfigDataID）；
//	3. Listen 热更 + 失败回落本地 warn（StartNacosConfig）；
//	4. DB 内业务系统配置（登录策略 / 菜单等）**不在本文件的作用面** —— 那是
//	   对齐原版的契约面，由 sysconf 从 kb_system_config 读，本单**不动**；
//	5. 敏感值不以明文写入 Nacos ⇒ 由**类型**保证：InfraOverrides 里没有口令
//	   字段，远端 YAML 即使写了也不会被解析（yaml.v3 默认忽略未知键）。
//
// 命名口径：dataId = <svc>[-prod].yaml（kubuddy.yaml / kubuddy-prod.yaml）。
//
// ⚠ 依赖纪律：根包**不直接 import nacos-sdk-go** —— SDK 类型经
// github.com/oekit/registry/nacos 的嵌套模块隔离（NewConfigClient 的返回值
// 用 := 推断类型，全程不写 SDK 类型名）。
import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/oekit/logx"

	nacospkg "github.com/oekit/registry/nacos"
)

const (
	// ConfigDataIDService 是配置中心 dataId 的服务名前缀。
	ConfigDataIDService = "kubuddy"

	// ProdNamespaceID 是生产环境的 Nacos namespace 判定值。
	//
	// ⚠ 判定依据是 **namespace**（平台口径：prod 环境用 prod namespace），
	// 不是「机器名/环境变量」——部署清单里 namespace 与 dataId 是一对，
	// 拿 namespace 判定才能保证「prod namespace 必然配 prod dataId」。
	ProdNamespaceID = "prod"
)

// ResolveConfigDataID 按平台口径推导 dataId：<svc>[-prod].yaml。
//
// 非 prod namespace ⇒ kubuddy.yaml；prod namespace ⇒ kubuddy-prod.yaml。
func ResolveConfigDataID(namespace string) string {
	if namespace == ProdNamespaceID {
		return ConfigDataIDService + "-prod.yaml"
	}
	return ConfigDataIDService + ".yaml"
}

// ValidateConfigDataID prod 强校验（issue #16 判据 2）。
//
// 非 prod namespace ⇒ 一律放行；prod namespace ⇒ dataId 必须带 **-prod**
// 后缀（允许 .yaml 后缀，也允许裸 <svc>-prod）⇒ 否则返回错误，由调用方
// fail-fast（不静默用 dev dataId 起 prod 实例）。
func ValidateConfigDataID(namespace, dataID string) error {
	if namespace != ProdNamespaceID {
		return nil
	}
	base := strings.TrimSuffix(strings.TrimSpace(dataID), ".yaml")
	if !strings.HasSuffix(base, "-prod") {
		return fmt.Errorf("prod 环境的 dataId 必须是 %s-prod[.yaml] 口径（当前 %q）",
			ConfigDataIDService, dataID)
	}
	return nil
}

// InfraOverrides 是**允许由 Nacos 配置中心托管**的基础设施配置。
//
// ⚠ **白名单即安全边界**（判据 5）：本结构体**只有**下列字段 ⇒ 远端 YAML
// 即使写了 db_password / redis_password / jwt 密钥等敏感键也**不会被解析**
// （yaml.v3 默认忽略未知键）⇒ 敏感值不可能从配置中心进入进程。
//
// ⚠ 字段一律用**指针**：零值 = 「远端没给这个键」⇒ 不覆盖本地值；
// 指针非 nil = 远端显式给了 ⇒ 覆盖（连显式 0 也能表达）。
type InfraOverrides struct {
	// Port 是 HTTP 主端口（启动期生效：端口已 bind，改了要重启）。
	Port *int `yaml:"port"`
	// LogLevel 是日志级别（可热更）。
	LogLevel *string `yaml:"log_level"`
	// LogStreamPort 是独立端口（日志流 / exec 终端 / plan SSE / 探针 / metrics）。
	LogStreamPort *int `yaml:"logstream_port"`
	// RequestIdle 是请求空闲/读写超时（形如 "30m"）。
	RequestIdle *string `yaml:"request_idle"`
	// Database 是数据库**连接参数**（不含口令；口令只走 env / 本地文件）。
	Database *InfraDatabase `yaml:"database"`
	// Redis 是 Redis **连接参数**（不含口令）。
	Redis *InfraRedis `yaml:"redis"`
}

// InfraDatabase 是可托管的数据库连接参数。
//
// ⚠ URL 用 JDBC 形态（jdbc:mysql://host:port/db?params）——**不含** user/password
// （本仓的口令是独立字段 DBUser / DBPassword）⇒ URL 本身不是敏感值。
type InfraDatabase struct {
	URL          *string `yaml:"url"`
	MaxOpenConns *int    `yaml:"max_open_conns"`
	MaxIdleConns *int    `yaml:"max_idle_conns"`
	MaxLifetime  *string `yaml:"max_lifetime"`
}

// InfraRedis 是可托管的 Redis 连接参数（不含口令）。
type InfraRedis struct {
	Nodes  *[]string `yaml:"nodes"`
	DB     *int      `yaml:"db"`
	Master *string   `yaml:"master"`
}

// ConfigDataID 返回配置中心 dataId（显式配置优先，否则按 namespace 推导）。
func (c *Config) ConfigDataID() string {
	if c.NacosDataId != "" {
		return c.NacosDataId
	}
	return ResolveConfigDataID(c.NacosNamespaceID)
}

// NacosConfigBootstrap 组装**配置中心**的 Bootstrap（含 dataId）。
//
// ok=false ⇒ 未启用（NacosAddr 为空）⇒ 调用方不要连 Nacos（本地开发零副作用）。
func (c *Config) NacosConfigBootstrap() (nacospkg.Bootstrap, bool) {
	b, ok := c.NacosBootstrap()
	if !ok {
		return nacospkg.Bootstrap{}, false
	}
	b.DataId = c.ConfigDataID()
	return b, true
}

// ApplyInfraOverrides 把远端托管的基础设施配置应用到本地配置（启动期）。
//
// ⚠ **只动白名单内的字段**：DB 口令 / Redis 口令 / 静态目录 / 认证开关等
// 一律**不在白名单** ⇒ 远端改不了。
func (c *Config) ApplyInfraOverrides(o *InfraOverrides) {
	if o == nil {
		return
	}
	if o.Port != nil && *o.Port > 0 {
		c.Port = *o.Port
	}
	if o.LogLevel != nil && strings.TrimSpace(*o.LogLevel) != "" {
		c.LogLevel = strings.TrimSpace(*o.LogLevel)
	}
	if o.LogStreamPort != nil && *o.LogStreamPort > 0 {
		c.LogStreamPort = *o.LogStreamPort
	}
	if o.RequestIdle != nil {
		if d, err := time.ParseDuration(strings.TrimSpace(*o.RequestIdle)); err == nil && d > 0 {
			c.RequestIdle = d
		} else {
			logx.Warn("Nacos 远端 request_idle 非法，保留本地值", "value", *o.RequestIdle, "err", err)
		}
	}
	if o.Database != nil {
		if o.Database.URL != nil && strings.TrimSpace(*o.Database.URL) != "" {
			c.DBURL = strings.TrimSpace(*o.Database.URL)
		}
		if o.Database.MaxOpenConns != nil && *o.Database.MaxOpenConns > 0 {
			c.DBMaxOpen = *o.Database.MaxOpenConns
		}
		if o.Database.MaxIdleConns != nil && *o.Database.MaxIdleConns >= 0 {
			c.DBMaxIdle = *o.Database.MaxIdleConns
		}
		if o.Database.MaxLifetime != nil {
			if d, err := time.ParseDuration(strings.TrimSpace(*o.Database.MaxLifetime)); err == nil && d > 0 {
				c.DBMaxLife = d
			} else {
				logx.Warn("Nacos 远端 database.max_lifetime 非法，保留本地值", "value", *o.Database.MaxLifetime, "err", err)
			}
		}
	}
	if o.Redis != nil {
		if o.Redis.Nodes != nil && len(*o.Redis.Nodes) > 0 {
			c.RedisNodes = *o.Redis.Nodes
		}
		if o.Redis.DB != nil && *o.Redis.DB >= 0 {
			c.RedisDB = *o.Redis.DB
		}
		if o.Redis.Master != nil && strings.TrimSpace(*o.Redis.Master) != "" {
			c.RedisMaster = strings.TrimSpace(*o.Redis.Master)
		}
	}
	// #98：远端可能把 database.url 从 MySQL 改成 postgresql/opengauss（或反之）。
	// Load 阶段的 normalize 已按本地 URL 推断过 SQLMode ⇒ 覆盖后必须重算，
	// 否则 db.New 会用旧方言分支拼出错误驱动的 DSN。normalize 幂等。
	c.normalize()
}

// ApplyHotOverrides 只应用**可热更**的子集（issue #16 判据 3）。
//
// 可热更：日志级别（重建日志门面）、DB 连接池上限（sql.DB.SetMaxOpenConns）。
// 需重启：HTTP 主端口与探针端口（已 bind）、DSN 与 Redis 节点（连接已建）
// ⇒ 远端改了这些 ⇒ 只记 WARN 说明「需重启生效」，**不**静默丢弃。
func (c *Config) ApplyHotOverrides(o *InfraOverrides) {
	if o == nil {
		return
	}
	if o.LogLevel != nil && strings.TrimSpace(*o.LogLevel) != "" {
		c.LogLevel = strings.TrimSpace(*o.LogLevel)
	}
	if o.Database != nil {
		if o.Database.MaxOpenConns != nil && *o.Database.MaxOpenConns > 0 {
			c.DBMaxOpen = *o.Database.MaxOpenConns
		}
		if o.Database.MaxIdleConns != nil && *o.Database.MaxIdleConns >= 0 {
			c.DBMaxIdle = *o.Database.MaxIdleConns
		}
	}
	// 需重启生效的项：显式说明，避免运维以为改了没生效。
	if o.Port != nil && *o.Port != c.Port {
		logx.Warn("Nacos 远端修改了 HTTP 主端口，需重启进程才生效", "value", *o.Port)
	}
	if o.LogStreamPort != nil && *o.LogStreamPort != c.LogStreamPort {
		logx.Warn("Nacos 远端修改了探针端口，需重启进程才生效", "value", *o.LogStreamPort)
	}
	if o.Database != nil && o.Database.URL != nil {
		nextURL := strings.TrimSpace(*o.Database.URL)
		if nextURL != "" && nextURL != c.DBURL {
			logx.Warn("Nacos 远端修改了数据库 DSN，需重启进程才生效")
			// #98：跨方言 URL 会连带改变 SQLMode（驱动/DDL 目录）⇒ 明确提示。
			if nextMode := resolveSQLMode(c.DBDriver, nextURL); nextMode != c.SQLMode {
				logx.Warn("Nacos 远端修改了数据库方言，需重启进程才生效",
					"current", string(c.SQLMode), "next", string(nextMode))
			}
		}
	}
	if o.Redis != nil && o.Redis.Nodes != nil {
		logx.Warn("Nacos 远端修改了 Redis 节点，需重启进程才生效")
	}
}

// StartNacosConfig 接入 Nacos 配置中心（issue #16）。
//
// 语义：
//
//   - 启动期：拉取 dataId → 合并进本地配置（**只合并白名单内的非敏感字段**）；
//   - 运行期：监听变更 → 热更（可热更子集：日志级别 + DB 连接池上限）；
//   - 失败（连不上 / 拉取失败 / 解析失败）⇒ **保留本地配置**并 WARN（回落本地，
//     不阻断启动）；
//   - prod 的 dataId 口径不合规 ⇒ **返回错误**，由调用方 fail-fast。
//
// hotApply 是热更后的回调（收到**已应用可热更子集**的配置）；nil = 不回调。
//
// 返回值：远端配置是否在启动期生效（false = 用本地配置启动）。
func StartNacosConfig(ctx context.Context, c *Config, hotApply func(*Config)) (bool, error) {
	b, ok := c.NacosConfigBootstrap()
	if !ok {
		// 未配置 NACOS_ADDR ⇒ 零副作用（不连 Nacos、不拉配置、不监听）。
		return false, nil
	}
	if err := ValidateConfigDataID(c.NacosNamespaceID, b.DataId); err != nil {
		return false, err
	}
	client, err := nacospkg.NewConfigClient(b)
	if err != nil {
		logx.Warn("Nacos 配置中心客户端创建失败，回落本地配置", "dataId", b.DataId, "err", err)
		return false, nil
	}
	var ov InfraOverrides
	if err := nacospkg.LoadAndMerge(ctx, client, b, &ov); err != nil {
		logx.Warn("Nacos 配置拉取失败，回落本地配置", "dataId", b.DataId, "err", err)
		return false, nil
	}
	c.ApplyInfraOverrides(&ov)

	// 热更监听：注册失败只告警（启动期配置已生效，不因监听挂不上而白跑）。
	if err := nacospkg.ListenCtx(ctx, client, b, &ov, func(next *InfraOverrides) {
		c.ApplyHotOverrides(next)
		if hotApply != nil {
			hotApply(c)
		}
	}); err != nil {
		logx.Warn("Nacos 配置热更监听注册失败（启动期配置仍生效）", "dataId", b.DataId, "err", err)
	}
	return true, nil
}
