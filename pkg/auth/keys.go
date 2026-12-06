package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/oekit/logx"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/oekit/authx/uidgen"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// 弱密钥自愈阈值（对齐原 KeyRotationService 常量）。
const (
	// MinRSAKeyBits 是 JWT RSA 私钥的最小模数位长。
	MinRSAKeyBits = 2048
	// MinAuthSaltBytes 是 authTimeSalt 的最小字节数。
	MinAuthSaltBytes = 32
)

// ConfigAuthToken 对应原实现的 cn.kuboard.systemconfig.config.ConfigAuthToken。
type ConfigAuthToken struct {
	AuthTimeSalt       string `json:"authTimeSalt"`
	JWTTokenPrivateKey string `json:"jwtTokenPrivateKey"`
	JWTTokenPublicKey  string `json:"jwtTokenPublicKey"`
}

// KeyManager 负责加载/自举 JWT 密钥对。
//
// 密钥保存在系统配置 kb_system_config 的 ConfigAuthToken 项里；
// 首次启动时若不存在则生成一对 RSA-2048 密钥并落库。
type KeyManager struct {
	store *sysconf.Store

	mu   sync.RWMutex
	keys *KeyPair
}

// NewKeyManager 创建 KeyManager。
func NewKeyManager(store *sysconf.Store) *KeyManager {
	return &KeyManager{store: store}
}

// Keys 返回当前密钥对，必要时从系统配置加载或自举。
func (m *KeyManager) Keys() (*KeyPair, error) {
	m.mu.RLock()
	kp := m.keys
	m.mu.RUnlock()
	if kp != nil {
		return kp, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keys != nil {
		return m.keys, nil
	}

	var cfg ConfigAuthToken
	created, err := m.store.GetOrCreate("ConfigAuthToken", "kuboard", "kuboard", &cfg, func() any {
		priv, pub, err := GenerateKeyPair(2048)
		if err != nil {
			logx.Error("生成 JWT 密钥对失败", "err", err)
			return &ConfigAuthToken{}
		}
		return &ConfigAuthToken{
			AuthTimeSalt:       newSalt(),
			JWTTokenPrivateKey: priv,
			JWTTokenPublicKey:  pub,
		}
	})
	if err != nil {
		return nil, err
	}
	if created {
		// GetOrCreate 只在缺失时写入默认值；这里重新读一次拿到刚写入的内容
		if ok, err := m.store.Get("ConfigAuthToken", &cfg); err != nil {
			return nil, err
		} else if !ok {
			return nil, errors.New("系统配置 ConfigAuthToken 缺失且初始化失败")
		}
	}

	if cfg.JWTTokenPrivateKey == "" || cfg.JWTTokenPublicKey == "" {
		return nil, errors.New("系统配置 ConfigAuthToken 缺少 JWT 密钥")
	}
	priv, err := ParsePrivateKey(cfg.JWTTokenPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("解析 JWT 私钥失败: %w", err)
	}
	pub, err := ParsePublicKey(cfg.JWTTokenPublicKey)
	if err != nil {
		return nil, fmt.Errorf("解析 JWT 公钥失败: %w", err)
	}
	m.keys = &KeyPair{Private: priv, Public: pub}
	return m.keys, nil
}

// AuthTimeSalt 返回签名时间戳用的盐。
func (m *KeyManager) AuthTimeSalt() (string, error) {
	var cfg ConfigAuthToken
	ok, err := m.store.Get("ConfigAuthToken", &cfg)
	if err != nil {
		return "", err
	}
	if !ok || cfg.AuthTimeSalt == "" {
		return "", errors.New("系统配置 ConfigAuthToken 缺少 authTimeSalt")
	}
	return cfg.AuthTimeSalt, nil
}

// newSalt 生成 authTimeSalt（十六进制随机串；oekit kitx/uidgen）。
func newSalt() string {
	return uidgen.RandomHex(16)
}

// Reload 丢弃缓存的密钥（配置热更新后调用）。
func (m *KeyManager) Reload() {
	m.mu.Lock()
	m.keys = nil
	m.mu.Unlock()
}

// ---------------------------------------------------------------------------
// 弱密钥自愈（ISSUE-012，对齐原 KeyRotationService.ensureStrongAuthToken）
// ---------------------------------------------------------------------------

// rsaModulusBits 对齐原 KeyRotationService.rsaModulusBits：
// 解析 PKCS#8 私钥取模数位长；**任何解析异常 ⇒ 0（视为弱）**。
func rsaModulusBits(privateKeyPem string) int {
	priv, err := ParsePrivateKey(privateKeyPem)
	if err != nil {
		return 0
	}
	return priv.N.BitLen()
}

// EnsureStrongKeys 启动期一次性弱密钥检测 + 自动轮换。
//
// 语义对齐原 DelegateJwtEncoder/Decoder @PostConstruct → ensureStrongAuthToken：
//
//   - SELECT id=00000000100 **FOR UPDATE**（原 selectByIdForUpdate + @Transactional）
//   - weakRsa = 私钥缺失/解析失败/模数 < 2048 bit
//   - weakSalt = authTimeSalt 缺失或字节数 < 32
//   - 两者皆强 ⇒ 原样返回（不写库）
//   - 任一弱 ⇒ 生成全新配置，**只换弱的部分**：
//     weakRsa && !weakSalt ⇒ 保留旧盐；!weakRsa && weakSalt ⇒ 保留旧 RSA 对
//   - 写回 + 失效内存密钥缓存（等价 systemConfig.evict）+ log.warn（文案逐字对齐）
//
// 行缺失 ⇒ 返回与原 IllegalStateException 一致的错误文案（调用方应终止启动）。
// 返回值 (rotated, err)：rotated 表示本轮是否发生了轮换。
func (m *KeyManager) EnsureStrongKeys() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	d := m.store.DB()

	rotated := false
	var weakRsa, weakSalt bool
	err := d.Transaction(func(tx *gorm.DB) error {
		var row db.TableSystemConfig
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", sysconf.UIDConfigAuthToken).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("SECURITY: kb_system_config row id=00000000100 (ConfigAuthToken) not found; verify SystemConfigLoader initialized the row.")
			}
			return fmt.Errorf("读取 ConfigAuthToken: %w", err)
		}

		var current ConfigAuthToken
		if row.Value != "" {
			if err := json.Unmarshal([]byte(row.Value), &current); err != nil {
				// 解析失败 ⇒ 全弱（orig readObject 抛异常 ⇒ 事务回滚；
				// 这里按同语义返回错误终止启动，比静默轮换更安全）
				return fmt.Errorf("SECURITY: ConfigAuthToken 解析失败: %w", err)
			}
		}

		bits := rsaModulusBits(current.JWTTokenPrivateKey)
		weakRsa = bits < MinRSAKeyBits
		weakSalt = len(current.AuthTimeSalt) < MinAuthSaltBytes
		if !weakRsa && !weakSalt {
			return nil
		}

		freshPriv, freshPub, err := GenerateKeyPair(MinRSAKeyBits)
		if err != nil {
			return fmt.Errorf("生成轮换密钥对失败: %w", err)
		}
		fresh := ConfigAuthToken{
			AuthTimeSalt:       newSalt(),
			JWTTokenPrivateKey: freshPriv,
			JWTTokenPublicKey:  freshPub,
		}
		if weakRsa && !weakSalt {
			fresh.AuthTimeSalt = current.AuthTimeSalt
		} else if !weakRsa {
			fresh.JWTTokenPrivateKey = current.JWTTokenPrivateKey
			fresh.JWTTokenPublicKey = current.JWTTokenPublicKey
		}

		buf, err := json.Marshal(fresh)
		if err != nil {
			return fmt.Errorf("序列化轮换配置失败: %w", err)
		}
		if err := tx.Model(&db.TableSystemConfig{}).Where("id = ?", sysconf.UIDConfigAuthToken).
			Updates(map[string]any{"value": string(buf), "update_time": time.Now()}).Error; err != nil {
			return fmt.Errorf("写回轮换配置失败: %w", err)
		}

		rotated = true
		m.keys = nil // 失效缓存（下次 Keys() 重读轮换后的密钥）
		return nil
	})
	if err != nil {
		return rotated, err
	}
	if rotated {
		// 读缓存失效必须在事务提交之后（提交前失效会被仍读旧值的在途
		// Get 回填钻空子）；m.keys 已在事务内清掉解析缓存。
		m.store.Invalidate("ConfigAuthToken")
		// 文案逐字对齐原 log.warn 三段条件拼接（只有弱的部分才输出对应句）。
		msg := "SECURITY: ConfigAuthToken 弱配置已在启动期自动轮换。"
		if weakRsa {
			msg += " JWT RSA 密钥已升级为 2048 bit（已签发 JWT 失效，用户需重新登录）。"
		}
		if weakSalt {
			msg += " authTimeSalt 已升级为 32 字节（旧 KuboardProxy cookie 失效，刷新页面重签一次）。"
		}
		logx.Warn(msg)
	}
	return rotated, nil
}
