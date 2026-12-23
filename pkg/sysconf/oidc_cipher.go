package sysconf

// OIDC 字段加密（对齐原实现 cn.kuboard.auth.oidc.OidcFieldCipher 与
// cn.kuboard.auth.oidc.OidcProviderConfigCipher）。
//
// 规格（与原版逐项对齐）：
//
//	算法      AES/GCM/NoPadding，认证标签 128bit
//	IV        12 字节随机（crypto/rand）
//	密文布局  base64url(无 padding)(IV || 密文 || tag)
//	密钥 v2   Base64 解码 ConfigOidc.cipherKey（kb_system_config uid=00000001100）
//	密钥 v1   SHA-256(ConfigAuthToken.jwtTokenPrivateKey)（回退，用于密钥轮换期）
//	前缀      加密值带 "ENC:" 前缀
//
// ⚠️ 明文兼容已移除：解密要求密文带 "ENC:" 前缀，缺前缀或解不开一律失败
// （fail-closed）。写入侧仍幂等（已带前缀的值原样保存），前端「读出来再存回去」
// 不会二次加密。
//
// ⚠️ 轮换 ConfigOidc.cipherKey 会让存量密文解不开——此时回退密钥 v1
// （SHA-256(JWT 私钥)）仍可解开历史密文；两者都失效即解密失败（fail-closed）。
//
// ⚠️ 密文与明文都只在进程内短暂驻留；本文件不写日志、不返回明文给调用方
// 之外的路径（对齐原版：解密只发生在构造 provider 时）。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const (
	// oidcCipherIVLength 是 GCM 初始向量长度（对齐原版 IV_LENGTH = 12）。
	oidcCipherIVLength = 12
	// oidcCipherTagBits 是 GCM 认证标签位数（对齐原版 TAG_BITS = 128）。
	oidcCipherTagBits = 128
	// OidcCipherPrefix 是加密值前缀（对齐原版 OidcProviderConfigCipher.CIPHER_PREFIX）。
	OidcCipherPrefix = "ENC:"
	// oidcClientSecretField 是 ConfigLogin 里需要加密落盘的字段名。
	oidcClientSecretField = "oidcClientSecret"
)

// configAuthTokenKeys 是 ConfigAuthToken 的密钥字段子集。
//
// 对齐原实现 cn.kuboard.systemconfig.config.ConfigAuthToken 的
// jwtTokenPrivateKey（本仓 pkg/auth 也有同名结构体，但 pkg/auth 依赖
// pkg/sysconf ⇒ 这里不能反向引用）。
type configAuthTokenKeys struct {
	JWTTokenPrivateKey string `json:"jwtTokenPrivateKey"`
}

// OidcFieldCipher 对齐原实现 cn.kuboard.auth.oidc.OidcFieldCipher。
type OidcFieldCipher struct {
	store *Store

	// mu 保护 keyV2 / keyV1 的懒派生与失效（对齐原版的 volatile + synchronized）。
	mu    sync.Mutex
	keyV2 []byte
	keyV1 []byte
}

// NewOidcFieldCipher 创建字段加密器（store 用于读取 ConfigOidc / ConfigAuthToken）。
func NewOidcFieldCipher(store *Store) *OidcFieldCipher {
	return &OidcFieldCipher{store: store}
}

// Encrypt 用 AES/GCM 加密明文，返回 base64url(无 padding) 密文。
//
// 对齐原版 OidcFieldCipher.encrypt：空串原样返回；其余走
// 「随机 12B IV → AES/GCM → IV||密文||tag → base64url 无 padding」。
func (c *OidcFieldCipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return plaintext, nil
	}
	key, err := c.keyV2Bytes()
	if err != nil {
		return "", err
	}
	gcm, err := newOIDCGCM(key)
	if err != nil {
		return "", err
	}
	iv := make([]byte, oidcCipherIVLength)
	if _, err := rand.Read(iv); err != nil {
		return "", fmt.Errorf("生成 OIDC 字段加密 IV: %w", err)
	}
	sealed := gcm.Seal(nil, iv, []byte(plaintext), nil)
	combined := make([]byte, 0, len(iv)+len(sealed))
	combined = append(combined, iv...)
	combined = append(combined, sealed...)
	return base64.RawURLEncoding.EncodeToString(combined), nil
}

// Decrypt 解密密文：先用密钥 v2，失败回退密钥 v1；两者都失败即报错（fail-closed）。
//
// 对齐原版 OidcFieldCipher.decrypt：密钥 v2 的**派生失败**也算一次失败
// （原版 keyV2() 抛异常时同样落进 catch 分支去试 v1）。
func (c *OidcFieldCipher) Decrypt(ciphertext string) (string, error) {
	if ciphertext == "" {
		return ciphertext, nil
	}
	combined, err := decodeOIDCBase64URL(ciphertext)
	if err != nil {
		return "", fmt.Errorf("OIDC 字段密文解码失败: %w", err)
	}
	if len(combined) < oidcCipherIVLength+1 {
		return "", errors.New("OIDC 字段密文过短")
	}
	iv := combined[:oidcCipherIVLength]
	body := combined[oidcCipherIVLength:]

	if key, err := c.keyV2Bytes(); err == nil {
		if plain, err := decryptOIDCWithKey(key, iv, body); err == nil {
			return plain, nil
		}
	}
	if key, err := c.keyV1Bytes(); err == nil {
		if plain, err := decryptOIDCWithKey(key, iv, body); err == nil {
			return plain, nil
		}
	}
	return "", errors.New("OIDC 字段解密失败：密文损坏或加密密钥已轮换")
}

// InvalidateCachedKeys 清空密钥缓存（对齐原版 invalidateCachedKeys）。
func (c *OidcFieldCipher) InvalidateCachedKeys() {
	c.mu.Lock()
	c.keyV2 = nil
	c.keyV1 = nil
	c.mu.Unlock()
}

// keyV2Bytes 派生密钥 v2：Base64 解码 ConfigOidc.cipherKey。
func (c *OidcFieldCipher) keyV2Bytes() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keyV2 != nil {
		return c.keyV2, nil
	}
	var cfg ConfigOidc
	ok, err := c.store.Get("ConfigOidc", &cfg)
	if err != nil {
		return nil, fmt.Errorf("读取 ConfigOidc: %w", err)
	}
	if !ok || cfg.CipherKey == "" {
		return nil, errors.New("ConfigOidc.cipherKey 缺失，无法派生 OIDC 字段加密密钥" +
			"（请检查 kb_system_config uid=00000001100，独立 OIDC 加密密钥不应为空）")
	}
	key, err := decodeOIDCBase64Std(cfg.CipherKey)
	if err != nil {
		return nil, fmt.Errorf("ConfigOidc.cipherKey 不是合法 Base64，无法派生 OIDC 字段加密密钥: %w", err)
	}
	c.keyV2 = key
	return key, nil
}

// keyV1Bytes 派生密钥 v1：SHA-256(ConfigAuthToken.jwtTokenPrivateKey)。
func (c *OidcFieldCipher) keyV1Bytes() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keyV1 != nil {
		return c.keyV1, nil
	}
	var cfg configAuthTokenKeys
	ok, err := c.store.Get("ConfigAuthToken", &cfg)
	if err != nil {
		return nil, fmt.Errorf("读取 ConfigAuthToken: %w", err)
	}
	if !ok || cfg.JWTTokenPrivateKey == "" {
		return nil, errors.New("ConfigAuthToken.jwtTokenPrivateKey 缺失，无法派生 OIDC 字段回退密钥")
	}
	sum := sha256.Sum256([]byte(cfg.JWTTokenPrivateKey))
	key := sum[:]
	c.keyV1 = key
	return key, nil
}

// OidcProviderConfigCipher 对齐原实现 cn.kuboard.auth.oidc.OidcProviderConfigCipher。
type OidcProviderConfigCipher struct {
	field *OidcFieldCipher
}

// NewOidcProviderConfigCipher 创建 provider 配置加密器。
func NewOidcProviderConfigCipher(store *Store) *OidcProviderConfigCipher {
	return &OidcProviderConfigCipher{field: NewOidcFieldCipher(store)}
}

// Encrypt 加密明文：空串原样返回；已带 "ENC:" 前缀的值原样返回（幂等）。
func (c *OidcProviderConfigCipher) Encrypt(plain string) (string, error) {
	if plain == "" {
		return plain, nil
	}
	if strings.HasPrefix(plain, OidcCipherPrefix) {
		return plain, nil
	}
	body, err := c.field.Encrypt(plain)
	if err != nil {
		return "", err
	}
	return OidcCipherPrefix + body, nil
}

// Decrypt 解密：空串原样返回；没有 "ENC:" 前缀的值不再兼容（明文已退役，fail-closed）。
func (c *OidcProviderConfigCipher) Decrypt(cipher string) (string, error) {
	if cipher == "" {
		return cipher, nil
	}
	if !strings.HasPrefix(cipher, OidcCipherPrefix) {
		return "", errors.New("OIDC 配置密文缺少 ENC: 前缀（明文不再兼容，请通过系统配置接口重新保存）")
	}
	return c.field.Decrypt(strings.TrimPrefix(cipher, OidcCipherPrefix))
}

// InvalidateCachedKeys 清空密钥缓存（对齐原版 invalidateCachedKeys）。
func (c *OidcProviderConfigCipher) InvalidateCachedKeys() {
	c.field.InvalidateCachedKeys()
}

// EncryptOidcClientSecretInJSON 就地把 JSON 顶层的 oidcClientSecret 字段替换为密文。
//
// 只替换该字段的**值**（其余字节原样保留）——系统配置原文是契约可见面
// （GET /system-config/{uid} 直接返回它），不能因为一次 map 往返就重排键序。
//
// 字段缺失 / 为 null / 为空串 ⇒ 原样返回（对齐原版：null/空串不加密）。
func (c *OidcProviderConfigCipher) EncryptOidcClientSecretInJSON(data []byte) ([]byte, error) {
	start, end, ok := jsonTopLevelFieldSpan(data, oidcClientSecretField)
	if !ok {
		return data, nil
	}
	// null 值原样保留（对齐原版：encrypt(null) 返回 null，序列化后仍是 null）
	if strings.TrimSpace(string(data[start:end])) == "null" {
		return data, nil
	}
	var plain string
	if err := json.Unmarshal(data[start:end], &plain); err != nil {
		return nil, fmt.Errorf("解析 %s 字段失败: %w", oidcClientSecretField, err)
	}
	enc, err := c.Encrypt(plain)
	if err != nil {
		return nil, err
	}
	buf, err := json.Marshal(enc)
	if err != nil {
		return nil, fmt.Errorf("序列化 %s 密文失败: %w", oidcClientSecretField, err)
	}
	// 容量取上界 len(data)+len(buf)：原式带减法，理论上可能算出负数
	// （end-start > len(data)）⇒ make 负容量 panic。实际不可能（上面已用
	// data[start:end] 保证 start≤end≤len(data)），但写成上界后这一项
	// 不依赖那个前提，CodeQL 的 allocation-size-overflow 也不再命中。
	out := make([]byte, 0, len(data)+len(buf))
	out = append(out, data[:start]...)
	out = append(out, buf...)
	out = append(out, data[end:]...)
	return out, nil
}

// newOIDCGCM 按 128bit 标签构造 GCM。
func newOIDCGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("OIDC 字段加密密钥非法: %w", err)
	}
	gcm, err := cipher.NewGCMWithTagSize(block, oidcCipherTagBits/8)
	if err != nil {
		return nil, fmt.Errorf("初始化 OIDC 字段加密: %w", err)
	}
	return gcm, nil
}

// decryptOIDCWithKey 用指定密钥解密（IV 与密文分离传入）。
func decryptOIDCWithKey(key, iv, body []byte) (string, error) {
	gcm, err := newOIDCGCM(key)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, iv, body, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// decodeOIDCBase64Std 解码标准 Base64。
//
// 对齐 Java Base64.getDecoder()：容忍缺 padding（Java 的解码器接受无填充输入）。
func decodeOIDCBase64Std(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// decodeOIDCBase64URL 解码 URL-safe Base64。
//
// 对齐 Java Base64.getUrlDecoder()：容忍有 padding 的输入。
func decodeOIDCBase64URL(s string) ([]byte, error) {
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}
