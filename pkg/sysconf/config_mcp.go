package sysconf

import "context"

// ConfigMcp 对应原实现的 cn.kuboard.systemconfig.config.ConfigMcp。
//
// 字段顺序与上游保持一致（ConfigMcp.java:16-101）。
// 默认 enabled=false ⇒ MCP 端点返回 404（对齐原 McpAuthenticationFilter）。
type ConfigMcp struct {
	Enabled                       bool     `json:"enabled"`
	ToolsWhiteList                []string `json:"toolsWhiteList"`
	CorsAllowedOrigins            []string `json:"corsAllowedOrigins"`
	MaxRequestBodyBytes           int64    `json:"maxRequestBodyBytes" default:"10485760"`
	RateLimitPerUser              int      `json:"rateLimitPerUser" default:"50"`
	RateLimitWindowSeconds        int      `json:"rateLimitWindowSeconds" default:"60"`
	MaxSubscriptionsPerUser       int      `json:"maxSubscriptionsPerUser" default:"100"`
	RequireApprovalForAgentWrites bool     `json:"requireApprovalForAgentWrites" default:"true"`

	// AutoContinueAfterApproval 审批通过后是否向 Agent 回传 approvalToken
	//（支持自动继续 apply；默认 true）——上游 ConfigMcp.java:53
	AutoContinueAfterApproval bool `json:"autoContinueAfterApproval" default:"true"`
	// PlanBatchWaitMaxPlans 批量等待单次可传入的 planId 上限（默认 20）
	//——上游 ConfigMcp.java:59
	PlanBatchWaitMaxPlans int `json:"planBatchWaitMaxPlans" default:"20"`
	// PlanBatchWaitMaxSeconds 批量等待单次阻塞上限（秒，默认 300）
	//——上游 ConfigMcp.java:65
	PlanBatchWaitMaxSeconds int `json:"planBatchWaitMaxSeconds" default:"300"`
	// PlanEventStreamEnabled 是否启用计划事件流（list_plan_events / await_plan_events；默认 true）
	//——上游 ConfigMcp.java:69
	PlanEventStreamEnabled bool `json:"planEventStreamEnabled" default:"true"`
	// PlanEventStreamDefaultScope 事件流默认作用域：task（默认）| user
	//——上游 ConfigMcp.java:73
	PlanEventStreamDefaultScope string `json:"planEventStreamDefaultScope" default:"task"`
	// PlanEventRetentionDays 计划事件保留天数（默认 7）——上游 ConfigMcp.java:79
	PlanEventRetentionDays int `json:"planEventRetentionDays" default:"7"`
	// PlanEventMaxPayloadBytes 单个计划事件的 payload 上限（字节，默认 16384）
	//——上游 ConfigMcp.java:85
	PlanEventMaxPayloadBytes int `json:"planEventMaxPayloadBytes" default:"16384"`
	// PlanEventIncludeApplyProgress 事件流是否包含 apply_progress（默认 true；高频客户端可关）
	//——上游 ConfigMcp.java:89
	PlanEventIncludeApplyProgress bool `json:"planEventIncludeApplyProgress" default:"true"`
	// PlanTaskAffinityEnabled apply 时是否要求 taskId 与 plan 的 clientTaskId 匹配（默认 true）
	//——上游 ConfigMcp.java:93
	PlanTaskAffinityEnabled bool `json:"planTaskAffinityEnabled" default:"true"`

	Prometheus *ConfigMcpPrometheus `json:"prometheus"`
	PodExec    *ConfigMcpPodExec    `json:"podExec"`
}

// ConfigMcpPrometheus 是 MCP 侧的 Prometheus 查询限制。
type ConfigMcpPrometheus struct {
	Enabled                       bool   `json:"enabled" default:"true"`
	MaxSeriesPerQuery             int    `json:"maxSeriesPerQuery" default:"10000"`
	MaxPointsPerRangeQuery        int    `json:"maxPointsPerRangeQuery" default:"100000"`
	QueryTimeoutSeconds           int    `json:"queryTimeoutSeconds" default:"30"`
	RBACPerQuery                  bool   `json:"rbacPerQuery" default:"true"`
	ComplexQueryPolicy            string `json:"complexQueryPolicy" default:"ALLOW_WITH_SCOPE_CHECK"`
	ComplexQueryMaxScopeExpansion int    `json:"complexQueryMaxScopeExpansion" default:"100"`
	// ComplexQueryRateMultiplier 复杂查询（聚合）的限流权重倍数（Java 默认 5）
	ComplexQueryRateMultiplier int `json:"complexQueryRateMultiplier" default:"5"`
	// Discovery Prometheus 服务发现配置（上游 ConfigMcp.java:787）
	Discovery *ConfigMcpPrometheusDiscovery `json:"discovery"`
}

// ConfigMcpPrometheusDiscovery 是 Prometheus 服务发现配置
// （上游 cn.kuboard.systemconfig.config.ConfigMcp.PrometheusDiscoveryConfig，
//
//	上游 ConfigMcp.java:983-1032）。
type ConfigMcpPrometheusDiscovery struct {
	// PerCluster 按集群覆盖服务发现规则（key=clusterId）——上游 ConfigMcp.java:987
	PerCluster map[string]ConfigMcpPerClusterDiscovery `json:"perCluster"`
}

// ConfigMcpPerClusterDiscovery 是单个集群的 Prometheus 服务发现覆盖规则
// （上游 cn.kuboard.systemconfig.config.ConfigMcp.PerClusterDiscovery，
//
//	上游 ConfigMcp.java:453-469）。
type ConfigMcpPerClusterDiscovery struct {
	// LabelSelector K8s Service labelSelector（与 ServiceName 二选一，同时设置时优先）
	//——上游 ConfigMcp.java:457
	LabelSelector *string `json:"labelSelector"`
	// ServiceName K8s Service 名称（与 LabelSelector 二选一）——上游 ConfigMcp.java:461
	ServiceName *string `json:"serviceName"`
	// Namespace Service 所在命名空间（可选，仅 serviceName 模式生效）——上游 ConfigMcp.java:465
	Namespace *string `json:"namespace"`
	// Port Service 端口（缺省 9090）——上游 ConfigMcp.java:469
	Port *int `json:"port"`
}

// ConfigMcpPodExec 是 MCP 侧的 Pod exec 工具子配置，
// 对应上游 cn.kuboard.systemconfig.config.ConfigMcp.PodExecConfig
// （上游 ConfigMcp.java:583-613）。
type ConfigMcpPodExec struct {
	// Enabled Pod exec 工具是否启用（默认 true）——上游 ConfigMcp.java:587
	Enabled bool `json:"enabled" default:"true"`
	// Policy Pod exec 策略：APPROVAL（只读直通 + 变更走审批，默认）| READONLY（仅只读）| DISABLED（关闭）
	//——上游 ConfigMcp.java:591
	Policy string `json:"policy" default:"APPROVAL"`
	// ReadOnlyCommands 只读命令白名单（可执行文件名，不含路径；空列表 = 使用内置默认清单）
	//——上游 ConfigMcp.java:595
	ReadOnlyCommands []string `json:"readOnlyCommands"`
	// MaxTimeoutSeconds 单次执行超时上限秒数（默认 120）——上游 ConfigMcp.java:601
	MaxTimeoutSeconds int `json:"maxTimeoutSeconds" default:"120"`
	// MaxOutputBytes 单次 stdout+stderr 合计字节上限（默认 256KB）——上游 ConfigMcp.java:607
	MaxOutputBytes int `json:"maxOutputBytes" default:"262144"`
	// MaxConcurrentPerUser 单用户并发 exec 上限（默认 4）——上游 ConfigMcp.java:613
	MaxConcurrentPerUser int `json:"maxConcurrentPerUser" default:"4"`
}

// DefaultMcp 返回原实现的默认 MCP 配置。
//
// 默认值逐字对齐上游 ConfigMcp 的字段初始值（ConfigMcp.java:16-101）
// 与 PodExecConfig 字段初始值（ConfigMcp.java:587-613）。
func DefaultMcp() *ConfigMcp {
	return mustDecodeDefaults(&ConfigMcp{}, mcpPreseed, mcpNullGuards)
}

// DefaultMcpPrometheus 返回 Prometheus 子配置的默认值。
func DefaultMcpPrometheus() *ConfigMcpPrometheus {
	return mustDecodeDefaults(&ConfigMcpPrometheus{}, prometheusPreseed, nil)
}

// DefaultMcpPodExec 返回 Pod exec 子配置的默认值。
func DefaultMcpPodExec() *ConfigMcpPodExec {
	return mustDecodeDefaults(&ConfigMcpPodExec{}, podExecPreseed, nil)
}

// mcpPreseed 解码前补齐 tag 表达不了的初始值（空切片 / 嵌套对象 / 空 map）。
func mcpPreseed(c *ConfigMcp) {
	if c.ToolsWhiteList == nil {
		c.ToolsWhiteList = []string{}
	}
	if c.CorsAllowedOrigins == nil {
		c.CorsAllowedOrigins = []string{}
	}
	if c.Prometheus == nil {
		c.Prometheus = DefaultMcpPrometheus()
	} else {
		prometheusPreseed(c.Prometheus)
	}
	if c.PodExec == nil {
		c.PodExec = DefaultMcpPodExec()
	} else {
		podExecPreseed(c.PodExec)
	}
}

// mcpNullGuards 保持原 LoadMcp 的防御：prometheus / podExec 显式 null ⇒ 复原默认
// （旧实现只在 LoadMcp 里兜这两项；discovery 的显式 null 保持 null，与旧行为一致）。
func mcpNullGuards(c *ConfigMcp) {
	if c.Prometheus == nil {
		c.Prometheus = DefaultMcpPrometheus()
	}
	if c.PodExec == nil {
		c.PodExec = DefaultMcpPodExec()
	}
}

// prometheusPreseed 补齐 discovery 的嵌套默认值（上游 new ...PerCluster）。
func prometheusPreseed(c *ConfigMcpPrometheus) {
	if c.Discovery == nil {
		c.Discovery = &ConfigMcpPrometheusDiscovery{}
	}
	if c.Discovery.PerCluster == nil {
		c.Discovery.PerCluster = map[string]ConfigMcpPerClusterDiscovery{}
	}
}

// podExecPreseed 补齐只读命令清单（上游 new ArrayList<>() ⇒ [] 而非 null）。
func podExecPreseed(c *ConfigMcpPodExec) {
	if c.ReadOnlyCommands == nil {
		c.ReadOnlyCommands = []string{}
	}
}

// LoadMcp 读取 MCP 配置；未配置时返回默认值。
func (s *Store) LoadMcp() *ConfigMcp {
	v, err := s.mcpObj.Load().load(context.Background(), "ConfigMcp")
	if err != nil || v == nil {
		return DefaultMcp()
	}
	return v
}

func (s *Store) loadConfigMcp(context.Context) (*ConfigMcp, error) {
	cfg := &ConfigMcp{}
	ok, err := loadSystemConfig(s, "ConfigMcp", cfg, mcpPreseed, mcpNullGuards)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return cfg, nil
}
