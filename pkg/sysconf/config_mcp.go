package sysconf

// ConfigMcp 对应原实现的 cn.kuboard.systemconfig.config.ConfigMcp。
//
// 字段顺序与上游保持一致（ConfigMcp.java:16-101）。
// 默认 enabled=false ⇒ MCP 端点返回 404（对齐原 McpAuthenticationFilter）。
type ConfigMcp struct {
	Enabled                       bool     `json:"enabled"`
	ToolsWhiteList                []string `json:"toolsWhiteList"`
	CorsAllowedOrigins            []string `json:"corsAllowedOrigins"`
	MaxRequestBodyBytes           int64    `json:"maxRequestBodyBytes"`
	RateLimitPerUser              int      `json:"rateLimitPerUser"`
	RateLimitWindowSeconds        int      `json:"rateLimitWindowSeconds"`
	MaxSubscriptionsPerUser       int      `json:"maxSubscriptionsPerUser"`
	RequireApprovalForAgentWrites bool     `json:"requireApprovalForAgentWrites"`

	// AutoContinueAfterApproval 审批通过后是否向 Agent 回传 approvalToken
	//（支持自动继续 apply；默认 true）——上游 ConfigMcp.java:53
	AutoContinueAfterApproval bool `json:"autoContinueAfterApproval"`
	// PlanBatchWaitMaxPlans 批量等待单次可传入的 planId 上限（默认 20）
	//——上游 ConfigMcp.java:59
	PlanBatchWaitMaxPlans int `json:"planBatchWaitMaxPlans"`
	// PlanBatchWaitMaxSeconds 批量等待单次阻塞上限（秒，默认 300）
	//——上游 ConfigMcp.java:65
	PlanBatchWaitMaxSeconds int `json:"planBatchWaitMaxSeconds"`
	// PlanEventStreamEnabled 是否启用计划事件流（list_plan_events / await_plan_events；默认 true）
	//——上游 ConfigMcp.java:69
	PlanEventStreamEnabled bool `json:"planEventStreamEnabled"`
	// PlanEventStreamDefaultScope 事件流默认作用域：task（默认）| user
	//——上游 ConfigMcp.java:73
	PlanEventStreamDefaultScope string `json:"planEventStreamDefaultScope"`
	// PlanEventRetentionDays 计划事件保留天数（默认 7）——上游 ConfigMcp.java:79
	PlanEventRetentionDays int `json:"planEventRetentionDays"`
	// PlanEventMaxPayloadBytes 单个计划事件的 payload 上限（字节，默认 16384）
	//——上游 ConfigMcp.java:85
	PlanEventMaxPayloadBytes int `json:"planEventMaxPayloadBytes"`
	// PlanEventIncludeApplyProgress 事件流是否包含 apply_progress（默认 true；高频客户端可关）
	//——上游 ConfigMcp.java:89
	PlanEventIncludeApplyProgress bool `json:"planEventIncludeApplyProgress"`
	// PlanTaskAffinityEnabled apply 时是否要求 taskId 与 plan 的 clientTaskId 匹配（默认 true）
	//——上游 ConfigMcp.java:93
	PlanTaskAffinityEnabled bool `json:"planTaskAffinityEnabled"`

	Prometheus *ConfigMcpPrometheus `json:"prometheus"`
	PodExec    *ConfigMcpPodExec    `json:"podExec"`
}

// ConfigMcpPrometheus 是 MCP 侧的 Prometheus 查询限制。
type ConfigMcpPrometheus struct {
	Enabled                       bool   `json:"enabled"`
	MaxSeriesPerQuery             int    `json:"maxSeriesPerQuery"`
	MaxPointsPerRangeQuery        int    `json:"maxPointsPerRangeQuery"`
	QueryTimeoutSeconds           int    `json:"queryTimeoutSeconds"`
	RBACPerQuery                  bool   `json:"rbacPerQuery"`
	ComplexQueryPolicy            string `json:"complexQueryPolicy"`
	ComplexQueryMaxScopeExpansion int    `json:"complexQueryMaxScopeExpansion"`
	// ComplexQueryRateMultiplier 复杂查询（聚合）的限流权重倍数（Java 默认 5）
	ComplexQueryRateMultiplier int `json:"complexQueryRateMultiplier"`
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
	Enabled bool `json:"enabled"`
	// Policy Pod exec 策略：APPROVAL（只读直通 + 变更走审批，默认）| READONLY（仅只读）| DISABLED（关闭）
	//——上游 ConfigMcp.java:591
	Policy string `json:"policy"`
	// ReadOnlyCommands 只读命令白名单（可执行文件名，不含路径；空列表 = 使用内置默认清单）
	//——上游 ConfigMcp.java:595
	ReadOnlyCommands []string `json:"readOnlyCommands"`
	// MaxTimeoutSeconds 单次执行超时上限秒数（默认 120）——上游 ConfigMcp.java:601
	MaxTimeoutSeconds int `json:"maxTimeoutSeconds"`
	// MaxOutputBytes 单次 stdout+stderr 合计字节上限（默认 256KB）——上游 ConfigMcp.java:607
	MaxOutputBytes int `json:"maxOutputBytes"`
	// MaxConcurrentPerUser 单用户并发 exec 上限（默认 4）——上游 ConfigMcp.java:613
	MaxConcurrentPerUser int `json:"maxConcurrentPerUser"`
}

// DefaultMcp 返回原实现的默认 MCP 配置。
//
// 默认值逐字对齐上游 ConfigMcp 的字段初始值（ConfigMcp.java:16-101）
// 与 PodExecConfig 字段初始值（ConfigMcp.java:587-613）。
func DefaultMcp() *ConfigMcp {
	return &ConfigMcp{
		Enabled:                       false,
		ToolsWhiteList:                []string{},
		CorsAllowedOrigins:            []string{},
		MaxRequestBodyBytes:           10485760,
		RateLimitPerUser:              50,
		RateLimitWindowSeconds:        60,
		MaxSubscriptionsPerUser:       100,
		RequireApprovalForAgentWrites: true,
		AutoContinueAfterApproval:     true,
		PlanBatchWaitMaxPlans:         20,
		PlanBatchWaitMaxSeconds:       300,
		PlanEventStreamEnabled:        true,
		PlanEventStreamDefaultScope:   "task",
		PlanEventRetentionDays:        7,
		PlanEventMaxPayloadBytes:      16384,
		PlanEventIncludeApplyProgress: true,
		PlanTaskAffinityEnabled:       true,
		Prometheus: &ConfigMcpPrometheus{
			Enabled:                       true,
			MaxSeriesPerQuery:             10000,
			MaxPointsPerRangeQuery:        100000,
			QueryTimeoutSeconds:           30,
			RBACPerQuery:                  true,
			ComplexQueryPolicy:            "ALLOW_WITH_SCOPE_CHECK",
			ComplexQueryMaxScopeExpansion: 100,
			ComplexQueryRateMultiplier:    5,
			Discovery: &ConfigMcpPrometheusDiscovery{
				PerCluster: map[string]ConfigMcpPerClusterDiscovery{},
			},
		},
		PodExec: &ConfigMcpPodExec{
			Enabled:              true,
			Policy:               "APPROVAL",
			ReadOnlyCommands:     []string{},
			MaxTimeoutSeconds:    120,
			MaxOutputBytes:       262144,
			MaxConcurrentPerUser: 4,
		},
	}
}

// LoadMcp 读取 MCP 配置；未配置时返回默认值。
func (s *Store) LoadMcp() *ConfigMcp {
	cfg := DefaultMcp()
	ok, err := s.Get("ConfigMcp", cfg)
	if err != nil || !ok {
		return DefaultMcp()
	}
	if cfg.Prometheus == nil {
		cfg.Prometheus = DefaultMcp().Prometheus
	}
	if cfg.PodExec == nil {
		cfg.PodExec = DefaultMcp().PodExec
	}
	return cfg
}
