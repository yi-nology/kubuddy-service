package sysconf

import (
	"time"
)

// ConfigLoginPasswordPolicy 对应原实现的
// cn.kuboard.systemconfig.config.ConfigLoginPasswordPolicy。
type ConfigLoginPasswordPolicy struct {
	MinLength                            int  `json:"minLength"`
	MaxLength                            int  `json:"maxLength"`
	RequireUpperCase                     bool `json:"requireUpperCase"`
	RequireLowerCase                     bool `json:"requireLowerCase"`
	RequireNumber                        bool `json:"requireNumber"`
	RequireSpecialChar                   bool `json:"requireSpecialChar"`
	MaxPasswordRetryCount                int  `json:"maxPasswordRetryCount"`
	LockIntervalAfterPasswordTryCountHit int  `json:"lockIntervalAfterPasswordTryCountHit"`
	PasswordHistoryCount                 int  `json:"passwordHistoryCount"`
}

// DefaultPasswordPolicy 返回原实现的默认密码策略。
func DefaultPasswordPolicy() *ConfigLoginPasswordPolicy {
	return &ConfigLoginPasswordPolicy{
		MinLength:                            6,
		MaxLength:                            24,
		RequireUpperCase:                     true,
		RequireLowerCase:                     true,
		RequireNumber:                        true,
		RequireSpecialChar:                   false,
		MaxPasswordRetryCount:                5,
		LockIntervalAfterPasswordTryCountHit: 60,
		PasswordHistoryCount:                 3,
	}
}

// ConfigLogin 对应原实现的 cn.kuboard.systemconfig.config.ConfigLogin。
//
// 字段名与原版逐字一致（JSON 键名也一致）。
type ConfigLogin struct {
	EnableUserRepositoryWebhook      bool     `json:"enableUserRepositoryWebhook"`
	UserRepositoryWebhookURL         string   `json:"userRespositoryWebhookUrl"`
	HideUserNotFoundExceptions       bool     `json:"hideUserNotFoundExceptions"`
	WebhookSharedSecret              string   `json:"webhookSharedSecret"`
	InitPasswordValidDays            int      `json:"initPasswordValidDays"`
	ModifyPasswordValidDays          int      `json:"modifyPasswordValidDays"`
	SessionTimeoutInMinutes          int      `json:"sessionTimeoutInMinutes"`
	AllowMultipleLogins              bool     `json:"allowMultipleLogins"`
	LoginRateLimitPerIpPerMinute     *int     `json:"loginRateLimitPerIpPerMinute"`
	EnableMfa                        bool     `json:"enableMfa"`
	MfaBindRequired                  bool     `json:"mfaBindRequired"`
	MfaRecoveryCodesEnabled          bool     `json:"mfaRecoveryCodesEnabled"`
	EnableOidc                       bool     `json:"enableOidc"`
	OidcIssuerURI                    string   `json:"oidcIssuerUri"`
	OidcIssuerExternalURI            string   `json:"oidcIssuerExternalUri"`
	OidcClientID                     string   `json:"oidcClientId"`
	OidcClientSecret                 string   `json:"oidcClientSecret"`
	OidcScopes                       string   `json:"oidcScopes"`
	OidcUsernameClaim                string   `json:"oidcUsernameClaim"`
	OidcEmailClaim                   string   `json:"oidcEmailClaim"`
	OidcFullNameClaim                string   `json:"oidcFullNameClaim"`
	OidcTrustEmail                   bool     `json:"oidcTrustEmail"`
	OidcDisplayName                  string   `json:"oidcDisplayName"`
	OidcTrustIdpMfa                  bool     `json:"oidcTrustIdpMfa"`
	OidcRequireMfa                   bool     `json:"oidcRequireMfa"`
	OidcAcrValuesForMfa              string   `json:"oidcAcrValuesForMfa"`
	OidcAuthTimeMaxAgeSeconds        *int64   `json:"oidcAuthTimeMaxAgeSeconds"`
	OidcAllowedOrigins               []string `json:"oidcAllowedOrigins"`
	OidcRateLimitLoginStartPerMinute *int     `json:"oidcRateLimitLoginStartPerMinute"`
	OidcRateLimitCallbackPerMinute   *int     `json:"oidcRateLimitCallbackPerMinute"`
	OidcRateLimitLogoutPerMinute     *int     `json:"oidcRateLimitLogoutPerMinute"`
	OidcSilentRefreshEnabled         bool     `json:"oidcSilentRefreshEnabled"`
	// OidcBackchannelLogoutEnabled 是否启用 OIDC 背通道登出（上游 v4.3.7.1）。
	// 关闭时背通道端点返回 404（上游语义：功能未启用）。
	OidcBackchannelLogoutEnabled bool `json:"oidcBackchannelLogoutEnabled"`
	// OidcRateLimitBackchannelLogoutPerMinute 背通道登出的限流（次/分钟）。
	OidcRateLimitBackchannelLogoutPerMinute *int                       `json:"oidcRateLimitBackchannelLogoutPerMinute"`
	OidcSilentRefreshThresholdSeconds       *int                       `json:"oidcSilentRefreshThresholdSeconds"`
	PasswordPolicy                          *ConfigLoginPasswordPolicy `json:"passwordPolicy"`
}

// DefaultConfigLogin 返回原实现的默认登录配置。
//
// ⚠️ 默认值必须与原版 cn.kuboard.systemconfig.config.ConfigLogin 的**字段初始值**
// 逐字一致：读路径按目标类型反序列化时（对齐原 SystemConfigService.populate），
// 存储 JSON 里缺失的字段就是用这些初始值补齐的 ⇒ 默认值错了，响应体的键值就错了。
func DefaultConfigLogin() *ConfigLogin {
	return &ConfigLogin{
		EnableUserRepositoryWebhook: false,
		HideUserNotFoundExceptions:  true,
		InitPasswordValidDays:       3,
		ModifyPasswordValidDays:     90,
		SessionTimeoutInMinutes:     30,
		AllowMultipleLogins:         false,
		EnableMfa:                   false,
		MfaBindRequired:             false,
		MfaRecoveryCodesEnabled:     true,
		EnableOidc:                  false,
		// scope 是**空格分隔**的（OAuth2 规范）—— 逗号分隔会让 IdP 拒认 scope。
		OidcScopes:                        "openid profile email",
		OidcUsernameClaim:                 "preferred_username",
		OidcEmailClaim:                    "email",
		OidcFullNameClaim:                 "name",
		OidcTrustEmail:                    true,
		OidcDisplayName:                   "OIDC",
		OidcTrustIdpMfa:                   true,
		OidcRequireMfa:                    false,
		OidcAcrValuesForMfa:               "mfa",
		OidcAuthTimeMaxAgeSeconds:         new(int64(300)),
		OidcAllowedOrigins:                []string{},
		OidcSilentRefreshEnabled:          true,
		OidcSilentRefreshThresholdSeconds: new(300),
		PasswordPolicy:                    DefaultPasswordPolicy(),
	}
}

// LoadConfigLogin 读取登录配置；未配置时返回默认值。
func (s *Store) LoadConfigLogin() *ConfigLogin {
	cfg := DefaultConfigLogin()
	ok, err := s.Get("ConfigLogin", cfg)
	if err != nil || !ok {
		return DefaultConfigLogin()
	}
	if cfg.PasswordPolicy == nil {
		cfg.PasswordPolicy = DefaultPasswordPolicy()
	}
	if cfg.SessionTimeoutInMinutes <= 0 {
		cfg.SessionTimeoutInMinutes = 30
	}
	return cfg
}

// TerminalTheme 对应原实现的 TerminalTheme。
type TerminalTheme struct {
	FontSize          int     `json:"fontSize"`
	FontColor         string  `json:"fontColor"`
	LineHeight        float64 `json:"lineHeight"`
	ThemeType         string  `json:"themeType"`
	ThemeName         string  `json:"themeName"`
	TerminalTailLines int     `json:"terminalTailLines"`
}

// DefaultTerminalTheme 返回原实现的默认终端主题。
func DefaultTerminalTheme() *TerminalTheme {
	return &TerminalTheme{
		FontSize:          14,
		FontColor:         "#eee",
		LineHeight:        1.2,
		ThemeType:         "dark",
		ThemeName:         "AtelierSulphurpool",
		TerminalTailLines: 500,
	}
}

// ConfigBranding 对应原实现的 ConfigBranding。
//
// 字段顺序 = 原版 Jackson 的输出键序（按字段声明序）：
//
//	cn/kuboard/systemconfig/config/ConfigBranding.java:10-34
//	  title / paletteId / productName / foot / favicon / terminalTheme / gaEnabled
//
// ⇒ Go 结构体必须按同一顺序声明（encoding/json 按声明序输出）。
//
// paletteId：原版 SPA **零使用**（bundle 里 grep 不到消费点），但匿名接口
// 会把整个对象序列化出去（AnonymousController.java:43-49）⇒ 为了响应体键集合
// 与上游一致，这里照实体字段搬回来，默认值取上游实测值（原版 19080 的
// GET /api/anonymous.kuboard.cn/v4/branding 返回 "paletteId":"kuboard"）。
type ConfigBranding struct {
	Title         string         `json:"title"`
	PaletteID     string         `json:"paletteId"`
	ProductName   string         `json:"productName"`
	Foot          string         `json:"foot"`
	Favicon       string         `json:"favicon"`
	TerminalTheme *TerminalTheme `json:"terminalTheme"`
	GaEnabled     *bool          `json:"gaEnabled"`
}

// DefaultBranding 返回原实现的默认品牌配置。
//
// Title 取 KuBuddy（本项目改名口径）；ProductName / Foot / PaletteID 与上游默认一致
// ⇒ 侧栏与页脚渲染结果不变（foot 不等于字面量 "kuboard.cn" ⇒ 原版 SPA 渲染纯文本，
// 见 app-extracted/public/assets/js/index-B2288723.js @25637）。
// Favicon 保持空串：原版由安装器把 data URI 写进 DB，复刻端不预置图片
// ⇒ 前端在 favicon 为空时回落本地静态 logo（store/branding.ts 注释）。
func DefaultBranding() *ConfigBranding {
	return &ConfigBranding{
		Title:         "KuBuddy",
		PaletteID:     "kuboard",
		ProductName:   "Kubernetes 多集群管理",
		Foot:          "https://kuboard.cn",
		TerminalTheme: DefaultTerminalTheme(),
		GaEnabled:     new(true),
	}
}

// LoadBranding 读取品牌配置；未配置时返回默认值。
func (s *Store) LoadBranding() *ConfigBranding {
	cfg := DefaultBranding()
	ok, err := s.Get("ConfigBranding", cfg)
	if err != nil || !ok {
		return DefaultBranding()
	}
	if cfg.TerminalTheme == nil {
		cfg.TerminalTheme = DefaultTerminalTheme()
	}
	return cfg
}

// LockWindow 返回账号锁定窗口。
func (p *ConfigLoginPasswordPolicy) LockWindow() time.Duration {
	return time.Duration(p.LockIntervalAfterPasswordTryCountHit) * time.Minute
}

// SessionTimeout 返回会话超时。
func (c *ConfigLogin) SessionTimeout() time.Duration {
	return time.Duration(c.SessionTimeoutInMinutes) * time.Minute
}

// OidcSilentRefreshThreshold 返回 OIDC 静默刷新阈值（秒），默认 300。
func (c *ConfigLogin) OidcSilentRefreshThreshold() int {
	if c.OidcSilentRefreshThresholdSeconds == nil {
		return 300
	}
	return *c.OidcSilentRefreshThresholdSeconds
}

// ConfigBackup 对应原实现的 ConfigBackup。
type ConfigBackup struct {
	Enabled               bool `json:"enabled"`
	ReminderIntervalDays  int  `json:"reminderIntervalDays"`
	CriticalThresholdDays int  `json:"criticalThresholdDays"`
}

// DefaultBackup 返回原实现的默认备份提醒配置。
func DefaultBackup() *ConfigBackup {
	return &ConfigBackup{
		Enabled:               true,
		ReminderIntervalDays:  7,
		CriticalThresholdDays: 30,
	}
}

// LoadBackup 读取备份提醒配置。
func (s *Store) LoadBackup() *ConfigBackup {
	cfg := DefaultBackup()
	ok, err := s.Get("ConfigBackup", cfg)
	if err != nil || !ok {
		return DefaultBackup()
	}
	return cfg
}
