package sysconf

import (
	"context"
	"time"
)

// ConfigLoginPasswordPolicy 对应原实现的
// cn.kuboard.systemconfig.config.ConfigLoginPasswordPolicy。
type ConfigLoginPasswordPolicy struct {
	MinLength                            int  `json:"minLength" default:"6"`
	MaxLength                            int  `json:"maxLength" default:"24"`
	RequireUpperCase                     bool `json:"requireUpperCase" default:"true"`
	RequireLowerCase                     bool `json:"requireLowerCase" default:"true"`
	RequireNumber                        bool `json:"requireNumber" default:"true"`
	RequireSpecialChar                   bool `json:"requireSpecialChar"`
	MaxPasswordRetryCount                int  `json:"maxPasswordRetryCount" default:"5"`
	LockIntervalAfterPasswordTryCountHit int  `json:"lockIntervalAfterPasswordTryCountHit" default:"60"`
	PasswordHistoryCount                 int  `json:"passwordHistoryCount" default:"3"`
}

// DefaultPasswordPolicy 返回原实现的默认密码策略。
func DefaultPasswordPolicy() *ConfigLoginPasswordPolicy {
	return mustDecodeDefaults(&ConfigLoginPasswordPolicy{}, nil, nil)
}

// ConfigLogin 对应原实现的 cn.kuboard.systemconfig.config.ConfigLogin。
//
// 字段名与原版逐字一致（JSON 键名也一致）。
type ConfigLogin struct {
	EnableUserRepositoryWebhook  bool   `json:"enableUserRepositoryWebhook"`
	UserRepositoryWebhookURL     string `json:"userRespositoryWebhookUrl"`
	HideUserNotFoundExceptions   bool   `json:"hideUserNotFoundExceptions" default:"true"`
	WebhookSharedSecret          string `json:"webhookSharedSecret"`
	InitPasswordValidDays        int    `json:"initPasswordValidDays" default:"3"`
	ModifyPasswordValidDays      int    `json:"modifyPasswordValidDays" default:"90"`
	SessionTimeoutInMinutes      int    `json:"sessionTimeoutInMinutes" default:"30"`
	AllowMultipleLogins          bool   `json:"allowMultipleLogins"`
	LoginRateLimitPerIpPerMinute *int   `json:"loginRateLimitPerIpPerMinute"`
	EnableMfa                    bool   `json:"enableMfa"`
	MfaBindRequired              bool   `json:"mfaBindRequired"`
	MfaRecoveryCodesEnabled      bool   `json:"mfaRecoveryCodesEnabled" default:"true"`
	// DetailedLoginFailureMessages 登录失败是否回显细节（上游 v4.3.7.1 字段，默认 false）。
	DetailedLoginFailureMessages     bool     `json:"detailedLoginFailureMessages"`
	EnableOidc                       bool     `json:"enableOidc"`
	OidcIssuerURI                    string   `json:"oidcIssuerUri"`
	OidcIssuerExternalURI            string   `json:"oidcIssuerExternalUri"`
	OidcClientID                     string   `json:"oidcClientId"`
	OidcClientSecret                 string   `json:"oidcClientSecret"`
	OidcScopes                       string   `json:"oidcScopes" default:"openid profile email"`
	OidcUsernameClaim                string   `json:"oidcUsernameClaim" default:"preferred_username"`
	OidcEmailClaim                   string   `json:"oidcEmailClaim" default:"email"`
	OidcFullNameClaim                string   `json:"oidcFullNameClaim" default:"name"`
	OidcTrustEmail                   bool     `json:"oidcTrustEmail" default:"true"`
	OidcDisplayName                  string   `json:"oidcDisplayName" default:"OIDC"`
	OidcTrustIdpMfa                  bool     `json:"oidcTrustIdpMfa" default:"true"`
	OidcRequireMfa                   bool     `json:"oidcRequireMfa"`
	OidcAcrValuesForMfa              string   `json:"oidcAcrValuesForMfa" default:"mfa"`
	OidcAuthTimeMaxAgeSeconds        *int64   `json:"oidcAuthTimeMaxAgeSeconds"`
	OidcAllowedOrigins               []string `json:"oidcAllowedOrigins"`
	OidcRateLimitLoginStartPerMinute *int     `json:"oidcRateLimitLoginStartPerMinute"`
	OidcRateLimitCallbackPerMinute   *int     `json:"oidcRateLimitCallbackPerMinute"`
	OidcRateLimitLogoutPerMinute     *int     `json:"oidcRateLimitLogoutPerMinute"`
	OidcSilentRefreshEnabled         bool     `json:"oidcSilentRefreshEnabled" default:"true"`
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
	return mustDecodeDefaults(&ConfigLogin{}, loginPreseed, loginNullGuards)
}

// loginPreseed 在解码**之前**补齐 tag 表达不了的字段初始值（指针 / 空切片）：
// 上游是字段初始化器先生效、行值里的显式 null 随后把它置空（Jackson 同形）。
//
// 上游字段初始值：oidcAuthTimeMaxAgeSeconds = 300、oidcSilentRefreshThresholdSeconds
// = 300、oidcAllowedOrigins = new ArrayList<>()（序列化成 [] 而不是 null）。
func loginPreseed(c *ConfigLogin) {
	if c.OidcAuthTimeMaxAgeSeconds == nil {
		c.OidcAuthTimeMaxAgeSeconds = new(int64(300))
	}
	if c.OidcSilentRefreshThresholdSeconds == nil {
		c.OidcSilentRefreshThresholdSeconds = new(300)
	}
	if c.OidcAllowedOrigins == nil {
		c.OidcAllowedOrigins = []string{}
	}
}

// loginNullGuards 保持原 LoadConfigLogin 的防御语义：passwordPolicy 显式 null ⇒
// 复原默认（上游此处会 NPE，复刻端历来兜底）。
func loginNullGuards(c *ConfigLogin) {
	if c.PasswordPolicy == nil {
		c.PasswordPolicy = DefaultPasswordPolicy()
	}
}

// LoadConfigLogin 读取登录配置；未配置时返回默认值。
func (s *Store) LoadConfigLogin() *ConfigLogin {
	v, err := s.loginObj.Load().load(context.Background(), "ConfigLogin")
	if err != nil || v == nil {
		return DefaultConfigLogin()
	}
	return v
}

// loadConfigLogin 是无缓存装载（对象缓存 Source）；行缺失/读失败走默认值，
// 与原 Load 的兜底口径一致。
func (s *Store) loadConfigLogin(context.Context) (*ConfigLogin, error) {
	cfg := &ConfigLogin{}
	ok, err := loadSystemConfig(s, "ConfigLogin", cfg, loginPreseed, loginNullGuards)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	// 运行期兜底（非 Jackson 语义，原实现即有）：超时 <= 0 视为未配置。
	if cfg.SessionTimeoutInMinutes <= 0 {
		cfg.SessionTimeoutInMinutes = 30
	}
	return cfg, nil
}

// TerminalTheme 对应原实现的 TerminalTheme。
type TerminalTheme struct {
	FontSize          int     `json:"fontSize" default:"14"`
	FontColor         string  `json:"fontColor" default:"#eee"`
	LineHeight        float64 `json:"lineHeight" default:"1.2"`
	ThemeType         string  `json:"themeType" default:"dark"`
	ThemeName         string  `json:"themeName" default:"AtelierSulphurpool"`
	TerminalTailLines int     `json:"terminalTailLines" default:"500"`
}

// DefaultTerminalTheme 返回原实现的默认终端主题。
func DefaultTerminalTheme() *TerminalTheme {
	return mustDecodeDefaults(&TerminalTheme{}, nil, nil)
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
	Title         string         `json:"title" default:"KuBuddy"`
	PaletteID     string         `json:"paletteId" default:"kuboard"`
	ProductName   string         `json:"productName" default:"Kubernetes 多集群管理"`
	Foot          string         `json:"foot" default:"https://yi-nology.github.io/kubuddy/"`
	Favicon       string         `json:"favicon"`
	TerminalTheme *TerminalTheme `json:"terminalTheme"`
	GaEnabled     *bool          `json:"gaEnabled"`
}

// DefaultBranding 返回默认品牌配置（本项目品牌口径）。
//
// Title = KuBuddy；Foot = kubuddy 官网地址（上游默认是 kuboard.cn ⇒ 本轮按品牌统一改掉，
// 否则页脚链接会把用户带到上游站点）；PaletteID 是调色板标识（协议字段，保持 kuboard）；
// Favicon 留空 ⇒ 前端回落本地 KuBuddy 静态图标（store/branding.ts）。
// Favicon 保持空串：原版由安装器把 data URI 写进 DB，复刻端不预置图片
// ⇒ 前端在 favicon 为空时回落本地静态 logo（store/branding.ts 注释）。
func DefaultBranding() *ConfigBranding {
	return mustDecodeDefaults(&ConfigBranding{}, brandingPreseed, brandingNullGuards)
}

// brandingPreseed 解码前补齐指针默认值（同 Jackson 字段初始化器）。
// favicon 保持空串：原版由安装器写入 data URI，复刻端不预置图片。
func brandingPreseed(c *ConfigBranding) {
	if c.TerminalTheme == nil {
		c.TerminalTheme = DefaultTerminalTheme()
	}
	if c.GaEnabled == nil {
		c.GaEnabled = new(true)
	}
}

// brandingNullGuards 保持原 LoadBranding 的防御：terminalTheme 显式 null ⇒ 复原默认。
func brandingNullGuards(c *ConfigBranding) {
	if c.TerminalTheme == nil {
		c.TerminalTheme = DefaultTerminalTheme()
	}
}

// LoadBranding 读取品牌配置；未配置时返回默认值。
func (s *Store) LoadBranding() *ConfigBranding {
	v, err := s.brandingObj.Load().load(context.Background(), "ConfigBranding")
	if err != nil || v == nil {
		return DefaultBranding()
	}
	return v
}

func (s *Store) loadConfigBranding(context.Context) (*ConfigBranding, error) {
	cfg := &ConfigBranding{}
	ok, err := loadSystemConfig(s, "ConfigBranding", cfg, brandingPreseed, brandingNullGuards)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return cfg, nil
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
	Enabled               bool `json:"enabled" default:"true"`
	ReminderIntervalDays  int  `json:"reminderIntervalDays" default:"7"`
	CriticalThresholdDays int  `json:"criticalThresholdDays" default:"30"`
}

// DefaultBackup 返回原实现的默认备份提醒配置。
func DefaultBackup() *ConfigBackup {
	return mustDecodeDefaults(&ConfigBackup{}, nil, nil)
}

// LoadBackup 读取备份提醒配置。
func (s *Store) LoadBackup() *ConfigBackup {
	v, err := s.backupObj.Load().load(context.Background(), "ConfigBackup")
	if err != nil || v == nil {
		return DefaultBackup()
	}
	return v
}

func (s *Store) loadConfigBackup(context.Context) (*ConfigBackup, error) {
	cfg := &ConfigBackup{}
	ok, err := loadSystemConfig(s, "ConfigBackup", cfg, nil, nil)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return cfg, nil
}
