package sysconf

import "context"

// OIDC 字段加密配置（ConfigOidc）。
//
// 对应原实现的 cn.kuboard.systemconfig.config.ConfigOidc。
//
// ⚠️ cipherKey 是**随机生成**的（32 字节 Base64）：
// 轮换该值会导致存量 OIDC 会话 / clientSecret 密文不可解密。

// ConfigOidc 是 OIDC 字段加密配置。
type ConfigOidc struct {
	CipherKey string `json:"cipherKey"`
}

// DefaultConfigOidc 返回默认的 OIDC 加密配置（cipherKey 为空）。
func DefaultConfigOidc() *ConfigOidc {
	return &ConfigOidc{}
}

// LoadConfigOidc 读取 OIDC 加密配置；未配置时返回默认值。
func (s *Store) LoadConfigOidc() *ConfigOidc {
	v, err := s.oidcObj.Load().load(context.Background(), "ConfigOidc")
	if err != nil || v == nil {
		return DefaultConfigOidc()
	}
	return v
}

func (s *Store) loadConfigOidc(context.Context) (*ConfigOidc, error) {
	cfg := &ConfigOidc{}
	ok, err := loadSystemConfig(s, "ConfigOidc", cfg, nil, nil)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return cfg, nil
}

// GenerateConfigOidc 生成 ConfigOidc 的默认 JSON 文本。
//
// 对应原实现 loader.Utils.generateOidcCipherConfig。
func GenerateConfigOidc() (string, error) {
	key, err := GenerateOidcCipherKey()
	if err != nil {
		return "", err
	}
	return `{"cipherKey":"` + key + `"}`, nil
}
