// Kuboard v4 — Go (cloudwego/hz) 复刻版服务端入口。
//
// ⚠️ 本文件是**模板**：hz new 会重新生成 main.go，
//
//	因此真实内容放在 tools/templates/main.go.tmpl，由 tools/gen.sh 在生成后拷回 main.go。
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	hzconfig "github.com/cloudwego/hertz/pkg/common/config"
	kitexutils "github.com/cloudwego/kitex/pkg/utils"
	kitexserver "github.com/cloudwego/kitex/server"

	"github.com/oekit/bootstrap"
	nacos "github.com/oekit/bootstrap/nacos"
	"github.com/oekit/hertz"
	"github.com/oekit/hertz/hertzotel"
	ekitkitex "github.com/oekit/kitex"
	"github.com/oekit/logx"
	"github.com/oekit/tracing"

	"gorm.io/gorm"

	rpcrepo "github.com/yi-nology/kubuddy-service/biz/rpc"
	"github.com/yi-nology/kubuddy-service/biz/service"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/ddl"
	"github.com/yi-nology/kubuddy-service/pkg/middleware"
	"github.com/yi-nology/kubuddy-service/pkg/obs"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/static"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
	"github.com/yi-nology/kubuddy-service/pkg/version"
)

var (
	// -config 是主配置路径（默认 etc/config.yaml，与同族项目/oekit 约定一致）。
	configFile = flag.String("config", config.DefaultPath, "配置文件路径")
	// -conf 是已废弃别名（旧部署脚本用），等价于 -config。
	legacyConfigFile = flag.String("conf", "", "已废弃：请改用 -config")
	skipDDL          = flag.Bool("skip-ddl", false, "跳过数据库建表/升级脚本")
)

func main() {
	flag.Parse()
	if *legacyConfigFile != "" {
		*configFile = *legacyConfigFile
	}
	setupLogger()

	// 统一位置是 etc/config.yaml；它不存在时回退同级的旧路径 conf/config.yaml
	// （兼容升级中的现网 PVC，旧键名亦在 pkg/config 保留别名）。
	resolvedConfigFile := *configFile
	if _, err := os.Stat(resolvedConfigFile); err != nil && os.IsNotExist(err) {
		if legacy := legacyConfigPath(resolvedConfigFile); legacy != "" {
			if _, legacyErr := os.Stat(legacy); legacyErr == nil {
				logx.Warn("未找到统一配置文件，回退旧路径（请迁移到 etc/config.yaml）",
					"missing", *configFile, "legacy", legacy)
				resolvedConfigFile = legacy
			}
		}
	}

	cfg, err := config.Load(resolvedConfigFile)
	if err != nil {
		logx.Error("加载配置失败", "err", err)
		os.Exit(1)
	}

	// ---- Nacos 配置中心（issue #16）----
	//
	// 基础设施配置的托管面：启动期拉 dataId 合并 + 运行期 Listen 热更。
	// ⚠ 未配置 NACOS_ADDR ⇒ 零副作用（不连 Nacos、不拉配置、不监听）。
	// ⚠ prod 的 dataId 口径不合规 ⇒ fail-fast（平台强校验：不用 dev dataId 起 prod）。
	// ⚠ 其它失败（连不上 / 拉取失败 / 解析失败）⇒ 回落本地配置 + WARN，不阻断启动。
	//
	// dbHandle 用原子指针：热更回调跑在监听 goroutine 里，而连接池在主 goroutine
	// 里建 ⇒ 直接捕获变量会构成数据竞争。
	var dbHandle atomic.Pointer[gorm.DB]
	remoteApplied, err := config.StartNacosConfig(context.Background(), cfg, func(c *config.Config) {
		// 热更回调：日志级别立即生效；DB 连接池上限落到已建的连接池。
		applyLogLevel(c.LogLevel)
		if d := dbHandle.Load(); d != nil {
			// gorm v1.31 的 DB 是**方法**（返回底层 *sql.DB）⇒ 连接池上限
			// 要落到 *sql.DB 上（SetMaxOpenConns / SetMaxIdleConns）。
			if sqlDB, err := d.DB(); err == nil && sqlDB != nil {
				sqlDB.SetMaxOpenConns(c.DBMaxOpen)
				sqlDB.SetMaxIdleConns(c.DBMaxIdle)
			}
		}
	})
	if err != nil {
		logx.Error("Nacos 配置中心强校验失败，终止启动", "err", err)
		os.Exit(1)
	}
	if remoteApplied {
		logx.Info("Nacos 配置中心已应用远端基础设施配置", "dataId", cfg.ConfigDataID())
	}
	applyLogLevel(cfg.LogLevel)
	logx.Info("配置就绪", "port", cfg.Port, "db", cfg.Redact(), "sqlMode", cfg.SQLMode)

	// 散落在各包的环境变量读取统一收敛到 pkg/config（YAML 与 env 统一解析），
	// 启动时把最终值注入消费方（详见 etc/config.yaml）。
	response.SetTimezone(cfg.Timezone)
	middleware.SetAccessLogEnabled(cfg.AccessLogEnabled())
	middleware.SetAccessKeyRESTEnabled(cfg.AuthAcceptAccessKeyEnabled())
	service.SetHelmStateDir(cfg.HelmStateDir)

	// 指标面（issue #17 判据 1）：注册到 oekit/metrics 的 Registry —— 与平台
	// 5 服务同款抓取面（kube-prometheus-stack 抓 19095 的 /metrics）。
	// ⚠ 抓取面**只在 19095 独立端口**（主端口不能新增路径 ⇒ 对拍契约零影响）。
	obs.Init()

	// ---- OTel 链路（issue #17 判据 2）----
	//
	// ⚠ **默认不启用**：未配置 KUBOARD_OTEL_ENDPOINT ⇒ 不装 provider、不连
	// collector ⇒ 本地开发零开销（全局 tracer/propagator 仍是 noop ⇒ 出站
	// span 不产生、traceparent 不注入）。
	// ⚠ 启用后：入站 Hertz 走 hertzotel（**提取** traceparent ⇒ 跨服务传播的
	// 接收端）、出站 apiserver/Helm 走 pkg/cluster 的 traceTransport（**注入**）、
	// DB 走 gormotel、Redis 走 redisotel、OIDC 走 httpotel。
	var otelProvider tracing.Provider
	otelEnabled := false
	if strings.TrimSpace(cfg.OtelEndpoint) != "" {
		provider, err := tracing.Init(tracing.Config{
			ServiceName: cfg.OtelServiceName,
			Endpoint:    cfg.OtelEndpoint,
			Insecure:    cfg.OtelInsecure,
			SampleRate:  cfg.OtelSampleRate,
		})
		if err != nil {
			logx.Error("初始化 OTel 链路失败，终止启动", "err", err)
			os.Exit(1)
		}
		otelProvider = provider
		otelEnabled = true
		logx.Info("OTel 链路已启用", "endpoint", cfg.OtelEndpoint,
			"sampleRate", cfg.OtelSampleRate, "service", cfg.OtelServiceName)
	}

	// 出站 apiserver 调用的可配置参数（issue #30 判据 4）。
	//
	// ⚠ pkg/config **不能** import pkg/cluster（pkg/cluster → pkg/db → pkg/config
	// 已构成环）⇒ 映射在这里手写装配（仓内唯一起点）。
	cluster.SetOutboundOptions(cluster.OutboundOptions{
		MaxIdleConnsPerHost: cfg.OutboundMaxIdleConnsPerHost,
		MaxConnsPerHost:     cfg.OutboundMaxConnsPerHost,
		IdleConnTimeout:     cfg.OutboundIdleConnTimeout,
		ConnectTimeout:      cfg.OutboundConnectTimeout,
		RetryMax:            cfg.OutboundRetryMax,
		RetryBackoff:        cfg.OutboundRetryBackoff,
	})
	logx.Info("出站 apiserver 参数已生效",
		"maxIdleConnsPerHost", cfg.OutboundMaxIdleConnsPerHost,
		"maxConnsPerHost", cfg.OutboundMaxConnsPerHost,
		"idleConnTimeout", cfg.OutboundIdleConnTimeout,
		"connectTimeout", cfg.OutboundConnectTimeout,
		"retryMax", cfg.OutboundRetryMax,
		"retryBackoff", cfg.OutboundRetryBackoff)

	// ---- 数据库 ----
	database, err := db.New(cfg)
	if err != nil {
		logx.Error("连接数据库失败", "err", err)
		os.Exit(1)
	}
	// 交给配置热更回调（issue #16）：连接池建好后才能被热更调整。
	dbHandle.Store(database)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := db.Ping(ctx, database); err != nil {
		cancel()
		logx.Error("数据库探活失败", "err", err)
		os.Exit(1)
	}
	cancel()

	if !*skipDDL {
		if err := ddl.Run(database, string(cfg.SQLMode)); err != nil {
			logx.Error("执行数据库脚本失败", "err", err)
			os.Exit(1)
		}
	} else {
		// 显式声明：本次启动不建表、不升级 schema（库里缺表/缺列会在用到时
		// 报错）。以前这里静默，容易被误认为「脚本已经跑过了」。
		logx.Warn("已跳过数据库建表/升级（-skip-ddl）：schema 需由外部负责", "sqlMode", cfg.SQLMode)
	}

	// 系统配置默认值回填（幂等）：存量行的默认值快照会落后于代码的默认值
	// （2026-12-10 43 环境实测：ConfigClusterSync 只有 11 个键，代码默认值 45 个，
	// 缺 degrade* / fsyncWatch* / isyncReconcile* 与 cacheResources.nodes）。
	// GetOrCreate 的语义是「有行就保留」，不会补新键 ⇒ 配置页看不到、改不了，
	// 备份快照跟着丢字段。这里只补缺失键，已有值（含用户改过的）一律不动；
	// 失败不阻断启动 —— 配置装载本就有默认值兜底。
	if changes, err := sysconf.BackfillConfigDefaults(database); err != nil {
		logx.Warn("系统配置默认值回填失败（不阻断启动）", "err", err)
	} else {
		for _, ch := range changes {
			logx.Info("系统配置默认值已回填",
				"name", ch.Name, "addedKeys", len(ch.AddedKeys), "addedCacheItems", ch.AddedCacheItems)
		}
	}

	svc := service.New(database, cfg)
	service.SetGlobal(svc)
	// 多端登录开关（对齐原版 KuboardUserAuthorityCacheSupport:91-97 的
	// staleLoginEnabled = !configLogin.isAllowMultipleLogins()）：
	// 置 true ⇒ 不再把"其他窗口登录"的旧会话踢出。
	auth.SetAllowMultipleLoginsProvider(func() bool {
		return svc.Conf.LoadConfigLogin().AllowMultipleLogins
	})
	// 弱密钥自愈（ISSUE-012，原 DelegateJwtEncoder/Decoder @PostConstruct）：
	// 行缺失 ⇒ 终止启动（IllegalStateException 等价）；其余失败不阻断。
	if err := svc.HealSecurityConfig(); err != nil {
		logx.Error("SECURITY: JWT 密钥自愈失败，终止启动", "err", err)
		os.Exit(1)
	}

	// 原版 AdminDefaultPasswordInitializer（@EventListener(ApplicationReadyEvent)）：
	// 环境变量 KUBOARD_ADMIN_DEFAULT_PASSWORD 设置内置 admin 初始密码。
	// **不阻断启动**（原版 catch 全部异常只打日志）。
	svc.StartAdminDefaultPasswordHook()
	// 调度 leader 租约（ISSUE-007）：抢占 kb_instance_runtime 单槽位。
	// 单实例部署 ⇒ 恒为 leader（与原版 SingleInstanceSchedulerLeader 恒真一致）；
	// 多实例部署 ⇒ 只有租约持有者执行调度类 worker。
	svc.StartLeaderLease()
	// 集群健康检查后台 worker（原版 ClusterHealthChecker @Scheduled(fixedRate=30s)）
	svc.StartHealthWorker()
	svc.StartClusterSyncWorker()
	// 审计月表运维 worker（原 AuditEventTableOperator @Scheduled(cron 每小时)）
	svc.StartAuditTableWorker()
	// deleted-data 清理 worker（原 SyncTaskDeletedDataCleanup @Scheduled(cron 每日3:15)）
	svc.StartSyncDeletedCleanupWorker()
	// 变更计划崩溃恢复（ISSUE-010，原 McpChangePlanRecoveryTask @Scheduled(fixedDelay=60s)）
	svc.StartChangePlanRecoveryWorker()
	// plan 事件日志清理（原 McpPlanEventCleanupTask @Scheduled(fixedDelay=1h, initialDelay=5min)）
	svc.StartPlanEventCleanupWorker()
	// Helm 上传临时文件清扫：用户放弃表单后 uploadID 不再被访问 ⇒ 原本的
	// 「按 ID 访问才判过期」永不触发，/tmp 里的 .tgz 永久堆积。
	svc.StartHelmUploadSweepWorker()
	// 独立日志流式端口（ISSUE-004：Hertz(netpoll) 下 chunked/hijack 不工作，标准库实现）
	svc.StartLogStreamServer()

	// ---- HTTP 服务 ----
	//
	// ⚠ OTel 入站链路组件（issue #17）：**仅在启用链路时**挂 —— 未启用时入站
	// 路径与改动前逐字一致（对拍契约零影响）。
	serverOpts := []hzconfig.Option{
		server.WithHostPorts(":" + strconv.Itoa(cfg.Port)),
		// 原 spring.servlet.multipart.max-file-size=50MB / max-request-size=55MB，
		// 这里留出余量；读写超时对齐原 request-timeout: 1800000（30 分钟）。
		server.WithMaxRequestBodySize(64 << 20),
		server.WithReadTimeout(cfg.RequestIdle),
		server.WithWriteTimeout(cfg.RequestIdle),
		// Spring 的 PathPatternParser 默认**不匹配尾斜杠**（/api/x/ → 404），
		// 而 Hertz 默认会把 /api/x/ 301 重定向到 /api/x。关掉才与原版一致。
		server.WithRedirectTrailingSlash(false),
		// 原版（Tomcat）响应无 Server 头；hertz 默认写 "Server: hertz" ⇒ 关掉。
		{F: func(o *hzconfig.Options) { o.NoDefaultServerHeader = true }},
	}
	var serverTracing hertzotel.ServerTracing
	if otelEnabled {
		// Option 与 Middleware 必须**成对**装（只挂 Middleware 不装 Option ⇒
		// 静默不产 span；hertzotel 自带缺失诊断）。
		serverTracing = hertzotel.NewServerTracing()
		serverOpts = append(serverOpts, serverTracing.Option)
	}
	h := server.New(serverOpts...)
	if otelEnabled {
		h.Use(serverTracing.Middleware)
	}
	h.Use(middleware.RequestID())
	// 访问日志：紧跟 RequestID（rid 已写进 KV 可关联）、排在 Recovery 之前
	//（整条链含 Contract 短路与 panic→500 都在其内，被闸拦掉的请求也有日志）。
	// 只读中间件 —— 不改状态码/响应头/响应体，与原版对拍零影响；
	// 开关见配置项 log.access_log（etc/config.yaml；旧环境变量 KUBOARD_ACCESS_LOG 仍兼容）。
	// ⚠️ 本段必须与 tools/templates/main.go.tmpl 逐字一致（gen.sh 门禁）。
	h.Use(middleware.AccessLog())
	// 请求耗时/计数观测（issue #17 判据 1：请求延迟分位）；**只读中间件**
	// （不改状态码 / 响应体 / 响应头）⇒ 对拍契约零影响。
	h.Use(middleware.Metrics())
	h.Use(middleware.Recovery())
	// 域名别名层：把品牌域名段（*.kubuddy.cn）改写为契约域名段（*.kuboard.cn），
	// 使新旧两套域名共用同一棵路由树与同一套框架判定（认证/RBAC/限流/审计）。
	// ⚠️ 必须排在 Contract 之前 —— Contract 内部的路径判定以契约域名段为准。
	h.Use(middleware.DomainAlias())
	// MCP 总开关与请求体上限（对齐原版 McpAuthenticationFilter 的前两个分支）。
	// 必须排在 Contract 之前：原版「未启用 ⇒ 404」与「请求体超限 ⇒ 413」
	// 都排在「无凭据 ⇒ 401」之前。
	h.Use(middleware.McpGuard(svc.Conf))
	// CORS：原版只在 MCP 安全链上注册 CorsFilter（白名单取自
	// ConfigMcp.corsAllowedOrigins，空表 ⇒ 全部跨域请求 403）；
	// 非 MCP 路径**不发任何** Access-Control-* 头。
	h.Use(middleware.McpCORS(svc.Conf))
	h.Use(middleware.Timeout(cfg.RequestIdle))
	// 登录/OIDC 限流（对齐原 LoginRateLimitFilter / OidcRateLimitFilter）。
	// 429 直接短路 ⇒ 不带 RID/安全 6 头（与原版过滤器落盘形态一致）。
	h.Use(middleware.LoginRateLimit(svc.Conf))
	h.Use(middleware.OidcRateLimit(svc.Conf))
	// 契约预检闸：方法闸/mcp 闸/RID+安全6+Bearer/CSRF/授权/at/K8s 边界/
	// 405·400 预检（对齐原 Spring SecurityFilterChain + AuditFilter + 框架层）。
	// 终止链路在此内联发响应（形态见 pkg/response/render.go）。
	h.Use(middleware.Contract(svc.Keys, cfg.StaticDir, database))
	// gzip 响应压缩（ISSUE-048，原版 Tomcat compression.enabled）：紧跟 Contract
	// 之后、业务 handler 之前——本中间件的 c.Next 包住 Auth/审计/静态/路由，
	// 后置压缩在响应全部成型后执行；Hertz 的响应头序列化发生在整条链跑完之后
	// （http1/resp/response.go Write，按最终 body 长度回填 CL），此时改 CL 有效。
	// ⚠️ Hertz c.Abort 语义：Contract 自身短路的响应不再推进链 ⇒ 不经本中间件
	//（其短路体均为固定小 JSON 或 problem+json，不在 7-mime 列表，无实际缺口）。
	// ⚠️ 本段必须与 tools/templates/main.go.tmpl 逐字一致（gen.sh 门禁）。
	h.Use(middleware.Gzip())
	h.Use(middleware.NewAuth(svc.Keys, database).Handler())
	// 审计写入（对齐原 AuditFilter：/api/* + /k8s-api/*，认证后收集，同步落月表）
	h.Use(svc.NewAudit())

	// 静态资源 + SPA 兜底（forward:/index.html）
	h.Use(static.New(cfg.StaticDir).Handler())

	register(h)
	svc.RegisterRoutes(h)
	// 无路由命中（POST/PUT/… 页面域、未注册路径）⇒ 静态资源处理器（404nost / 405spa）
	h.NoRoute(func(ctx context.Context, c *app.RequestContext) { static.NotFound(c) })

	// ⚠️ 这行必须引用 version.Commit()/version.BuildTime()：
	//   pkg/version 里的 commit/buildTime 是**没有任何业务代码引用的包级变量**，
	//   链接器把它们当死代码删掉 ⇒ ldflags 的
	//   -X .../pkg/version.commit=... 与 -X .../pkg/version.buildTime=...
	//   目标符号不存在 ⇒ **静默失效**（2026-12-12 实测：发布产物里既没有 commit
	//   也没有 buildTime，只有 version；go tool nm 里也只有 version 一个符号）。
	//   ⇒ 产物无法回溯到构建提交。引用一次即可让符号存活，注入值才会进二进制。
	logx.Info("KuBuddy 服务启动",
		"addr", ":"+strconv.Itoa(cfg.Port),
		"version", service.Version(),
		"commit", version.Commit(),
		"buildTime", version.BuildTime())

	// ---- 生命周期（oekit bootstrap + hertz RunServer）----
	// bootstrap.Run 阻塞到 SIGINT/SIGTERM 后执行优雅关闭序列；
	// h.Shutdown 经 RunServer 注册为生命周期资源。
	// ⚠️ RunServer 之后必须阻塞到 app.Context().Done()——直接 return
	// 等于主动关机，服务会启动即退出。
	// 生命周期选项：服务治理（NNS 注册）与本服务的关停钩子按注册顺序入列。
	//
	// ⚠ NNS 组件的反注册 closer 由组件自己在 Init 阶段挂载（**晚于** userFn
	// 注册的 server 资源）⇒ 关停按**注册逆序**释放 ⇒ 关停序为
	// **nns-deregister → server.Shutdown**（bootstrap/nacos 的既有纪律），
	// 满足 issue #15 判据「反注册先于 server 关闭」。
	opts := []bootstrap.BootstrapperOption{
		bootstrap.WithServiceName("kuboard"),
		// 原 Shutdown 用 context.Background()（无超时上限）；这里保守取 30s 兜底，
		// 避免 SSE 长连接把关停拖到不确定时长。
		bootstrap.WithShutdownTimeout(30 * time.Second),
		// 优雅关闭时释放 leader 单槽位（对齐原版 MultiInstanceDetector.stop → release）：
		// 另一实例可立即接管，不必等 TTL 自然过期。
		// 关停次序（ISSUE-046）：先停后台 worker → 释放租约 → 关 HTTP。
		// bootstrap 钩子按注册顺序（FIFO）执行，故本钩子必须排在 leader-lease 之前。
		bootstrap.WithShutdownHook("stop-workers", func(ctx context.Context) error {
			return svc.StopWorkers(ctx)
		}),
		bootstrap.WithShutdownHook("leader-lease", func(ctx context.Context) error {
			return svc.ReleaseLeaderLease()
		}),
		// OTel provider 关闭（issue #17）：排**最后** ⇒ 先停 worker、再关链路
		// ⇒ 在途 span 能被 flush 出去（关链路后再停 worker 会丢在途 span）。
		bootstrap.WithShutdownHook("otel-shutdown", func(ctx context.Context) error {
			if otelProvider == nil {
				return nil
			}
			return otelProvider.Shutdown(ctx)
		}),
	}
	// 服务注册与发现（issue #15）：平台按服务名发现实例（滚动更新摘除、换址不改配置）。
	//
	// ⚠ **未配置 NACOS_ADDR ⇒ 不挂 NNS 组件** ⇒ 本地开发 / 无 Nacos 环境零副作用
	// （不连 Nacos、不注册、不反注册）。
	// 注册与反注册的时序由 bootstrap/nacos 组件负责：注册等就绪门（app.Ready，
	// 由 hertz.WithOnReady 触发），反注册在 server 关闭之前。
	if nacosCfg, ok := cfg.NacosBootstrap(); ok {
		opts = append(opts, nacos.WithNNS(nacosCfg, cfg.Port, nil))
		logx.Info("Nacos 服务注册已启用",
			"service", nacosCfg.ServiceName, "namespace", nacosCfg.NamespaceId, "port", cfg.Port)
	}
	// RPC 端点分名注册（issue #14）：NNS 的 Instance 是单端口模型 ⇒ HTTP 端点与
	// RPC 端点各占一个服务名（kubuddy-service / kubuddy-rpc），消费方按
	// rpcx.DiscoveryName 发现即可（端口随实例元数据下发，无须写死）。
	//
	// ⚠ 与 HTTP 面的注册组件是**两个组件各建一个 NNS 客户端**：bootstrap/nacos 的
	// 组件只管一个服务名 ⇒ 两个端点各挂一个组件（同一 Nacos / namespace / group）。
	if rpcNacosCfg, ok := cfg.NacosRPCBootstrap(); ok {
		opts = append(opts, nacos.WithNNS(rpcNacosCfg, cfg.RPCPort, nil))
		logx.Info("Nacos RPC 端点注册已启用",
			"service", rpcNacosCfg.ServiceName, "namespace", rpcNacosCfg.NamespaceId, "port", cfg.RPCPort)
	}
	b, err := bootstrap.New(opts...)
	if err != nil {
		logx.Error("初始化生命周期失败", "err", err)
		os.Exit(1)
	}
	if err := b.Run(func(app *bootstrap.App) error {
		hertz.RunServer(app, "hertz", h, hertz.WithOnReady(func(context.Context) { app.Ready() }))
		// ---- Kitex RPC 服务（issue #14）----
		//
		// 独立端口（默认 9091）：HTTP 主端口 9090 是黄金对拍契约面（819 例矩阵锚在
		// 9090，部署清单与探针口径同）⇒ 主端口既不能新增路由，也不能换端口。
		//
		// 契约：idl/rpc/kubuddy.thrift（只读面：集群列表/详情、资源查询、变更计划
		// 状态）；生成产物 kitex_gen/kubuddyrpc；客户端包 rpcx/（平台侧消费方引它）。
		// 服务身份：机器凭据（AK.SK）经 RPC metadata 传递，与 REST 面同一套凭据表。
		ekitkitex.RunServer(app, "kubuddy-rpc", rpcrepo.NewServer(svc, kitexserver.WithServiceAddr(kitexutils.NewNetAddr("tcp", ":"+strconv.Itoa(cfg.RPCPort)))),
			ekitkitex.WithOnReady(func(context.Context) {
				logx.Info("Kitex RPC 服务已就绪",
					"addr", ":"+strconv.Itoa(cfg.RPCPort), "service", rpcrepo.DiscoveryName)
			}))
		<-app.Context().Done()
		return nil
	}); err != nil {
		logx.Error("服务异常退出", "err", err)
		os.Exit(1)
	}
}

// legacyConfigPath 把 .../etc/config.yaml 映射到同级的 .../conf/config.yaml
// （旧配置位置）；其它路径返回空串。仅用于统一位置迁移期的兼容回退。
func legacyConfigPath(path string) string {
	clean := filepath.Clean(path)
	if filepath.Base(clean) != "config.yaml" || filepath.Base(filepath.Dir(clean)) != "etc" {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(clean)), "conf", "config.yaml")
}

// applyLogLevel 用配置里的日志级别重建日志门面（issue #16 的 Nacos 托管面）。
//
// 为什么要在 setupLogger 之后再做一次：setupLogger 必须在 config.Load 之前跑
// （配置装载失败的报错也要有日志门面）⇒ 那时还没有配置里的级别 ⇒ 这里在配置
// 就绪后按**最终**配置（本地 + Nacos 远端）重建一次。
func applyLogLevel(level string) {
	v := strings.ToLower(strings.TrimSpace(level))
	switch v {
	case "":
		return
	case "debug", "info", "warn", "error":
	default:
		// 非法级别：保持现状（不猜、不静默降级成 debug）。
		return
	}
	_ = os.Setenv("LOG_LEVEL", strings.ToUpper(v))
	handler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})
	logx.SetDefault(logx.NewSlogLogger("kuboard", logx.WithHandler(handler)))
}

func setupLogger() {
	// 日志门面 = oekit logx：业务调用统一经 logx 分发，后端仍是原 TextHandler
	//（日志格式不变）；logx 每行附加 service/caller 字段（logx 标准口径）。
	// 级别双闸门等价：logx 在 emit 前 ShouldLog 判级（BaseLogger.Level，
	// 由 NewSlogLogger 构造时读 LOG_LEVEL），slog Handler 端再判一次
	//（恒 Debug = 不拦）——原版语义是 Handler 单闸，两闸对最终输出的过滤
	// 效果一致，差别只是双保险。KUBOARD_LOG_LEVEL 兼容映射在 pkg/config 收敛。
	handler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})
	logx.SetDefault(logx.NewSlogLogger("kuboard", logx.WithHandler(handler)))
}
