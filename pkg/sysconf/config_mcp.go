package sysconf

// ConfigMcp 对应原实现的 cn.kuboard.systemconfig.config.ConfigMcp。
//
// 默认 enabled=false ⇒ MCP 端点返回 404（对齐原 McpAuthenticationFilter）。
type ConfigMcp struct {
	Enabled                       bool                 `json:"enabled"`
	ToolsWhiteList                []string             `json:"toolsWhiteList"`
	CorsAllowedOrigins            []string             `json:"corsAllowedOrigins"`
	MaxRequestBodyBytes           int64                `json:"maxRequestBodyBytes"`
	RateLimitPerUser              int                  `json:"rateLimitPerUser"`
	RateLimitWindowSeconds        int                  `json:"rateLimitWindowSeconds"`
	MaxSubscriptionsPerUser       int                  `json:"maxSubscriptionsPerUser"`
	RequireApprovalForAgentWrites bool                 `json:"requireApprovalForAgentWrites"`
	Prometheus                    *ConfigMcpPrometheus `json:"prometheus"`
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
}

// DefaultMcp 返回原实现的默认 MCP 配置。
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
		Prometheus: &ConfigMcpPrometheus{
			Enabled:                       true,
			MaxSeriesPerQuery:             10000,
			MaxPointsPerRangeQuery:        100000,
			QueryTimeoutSeconds:           30,
			RBACPerQuery:                  true,
			ComplexQueryPolicy:            "ALLOW_WITH_SCOPE_CHECK",
			ComplexQueryMaxScopeExpansion: 100,
			ComplexQueryRateMultiplier:    5,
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
	return cfg
}
