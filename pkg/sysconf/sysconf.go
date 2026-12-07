// Package sysconf 存取 Kuboard 的系统配置。
//
// 原实现：cn.kuboard.systemconfig.SystemConfigService + SystemConfigLoader
//
// 存储形态（表 kb_system_config）：
//
//	name          配置项名（= 配置类的简单名，如 ConfigAuthToken）
//	value         配置内容的 **JSON 文本**
//	target_type   生效目标类型
//	target_service 生效目标服务
//	is_current    是否为当前生效版本
//
// 首次启动时按「不存在则插入、存在则保留用户改过的值」的策略初始化
// （对应原实现 SystemConfigLoader 的 InitSystemConfig 语义）。
package sysconf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/cache"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// 读缓存默认参数 = ConfigCache.systemConfig（上游 @Cacheable("SystemConfig")
// 的 Caffeine 参数：1 / 50 / 5 分钟，见 CaffeineConfig.initCacheManager）。
const (
	defaultSystemConfigTTL = 5 * time.Minute
	defaultSystemConfigMax = 50
)

// Store 读写系统配置。
type Store struct {
	db *gorm.DB
	// raw 按 name 缓存当前生效配置的 JSON 原文：读路径（每请求的审计配置、
	// 菜单、令牌签发等）免一次 SELECT + 解析。命中后 Unmarshal 的 bytes 就是
	// 上次查库的 row.Value——与现查现解析同源，结果与错误串逐字节一致。
	//
	// 语义对齐上游 @Cacheable("SystemConfig")：
	//   - **写后过期**（默认 5 分钟）+ 容量上限（默认 50）。TTL 不是可省略的
	//     优化：多副本部署时 A 改了配置，B 只靠本进程 Invalidate 永远看不到
	//     ⇒ 过期重载是跨实例一致性的唯一兜底（与上游同一机制）；
	//   - 本进程写入仍立即 Invalidate（对齐 @CacheEvict，比等 TTL 更快）。
	//
	// 实现用 oekit/pkg/cache（LocalCache + singleflight）：写后失效「世代闸」是
	// 它的内建语义（Del/Set 推进 per-key 世代，回源返回后复查、期间失效即放弃
	// 回填），同键并发冷读合并成一次 SELECT。参数由 ConfigureReadCache 按
	// kb_system_config 的 ConfigCache 行重建（对齐上游启动时 registerCustomCache）。
	raw atomic.Pointer[cache.SingleFlightCache[[]byte]]
	// readParams 与 raw 同批更新（诊断/接线测试读参数，不参与数据路径）。
	readParams atomic.Pointer[readCacheParams]
	// 对象级缓存：每类配置一条（key = 配置名），与原文缓存同 TTL、同失效。
	loginObj    atomic.Pointer[objectCache[ConfigLogin]]
	brandingObj atomic.Pointer[objectCache[ConfigBranding]]
	backupObj   atomic.Pointer[objectCache[ConfigBackup]]
	auditObj    atomic.Pointer[objectCache[ConfigAudit]]
	menuObj     atomic.Pointer[objectCache[ConfigMenu]]
	mcpObj      atomic.Pointer[objectCache[ConfigMcp]]
	oidcObj     atomic.Pointer[objectCache[ConfigOidc]]
	// oidcCipher 懒加载的 OIDC 字段加密器（密钥缓存随配置变更失效）。
	oidcCipher atomic.Pointer[OidcProviderConfigCipher]
}

// readCacheParams 是一代读缓存的有效参数。
type readCacheParams struct {
	ttl time.Duration
	max int
}

// New 创建 Store（读缓存先按默认参数就位；启动路径随后用库里的 ConfigCache 覆盖）。
func New(d *gorm.DB) *Store {
	s := &Store{db: d}
	s.raw.Store(newRawCache(s, defaultSystemConfigTTL, defaultSystemConfigMax))
	s.readParams.Store(&readCacheParams{ttl: defaultSystemConfigTTL, max: defaultSystemConfigMax})
	s.newObjectCaches(defaultSystemConfigTTL)
	return s
}

// newRawCache 建一代读缓存实例。
func newRawCache(s *Store, ttl time.Duration, maxEntries int) *cache.SingleFlightCache[[]byte] {
	inner := cache.NewLocalCache[[]byte](cache.LocalConfig[[]byte]{
		TTL:     ttl,
		MaxSize: maxEntries,
		// 行缺失/空值**不缓存**：GetOrCreate 的插入判定依赖每次确认缺失。
		NullTTL:           -1,
		NoBackgroundSweep: true,
		Source: func(_ context.Context, name string) (*[]byte, error) {
			return s.loadRaw(name)
		},
	})
	return cache.NewSingleFlightCache[[]byte](inner)
}

func currentReadCache(s *Store) *cache.SingleFlightCache[[]byte] { return s.raw.Load() }

// ConfigureReadCache 用 ConfigCache.systemConfig 重建读缓存（对齐上游
// CaffeineConfig 在启动/上下文刷新时 registerCustomCache：重建即新实例、
// 旧条目全丢）。非正参数回退默认（LocalCache 的 TTL=0/MaxSize=0 表示不限制，
// 与 Caffeine 的 0 语义相反，不能直传）。
func (s *Store) ConfigureReadCache(ttl time.Duration, maxEntries int) {
	if ttl <= 0 {
		ttl = defaultSystemConfigTTL
	}
	if maxEntries <= 0 {
		maxEntries = defaultSystemConfigMax
	}
	s.raw.Store(newRawCache(s, ttl, maxEntries))
	s.readParams.Store(&readCacheParams{ttl: ttl, max: maxEntries})
	s.newObjectCaches(ttl)
}

// ReadCacheParams 返回当前读缓存的 (ttl, max)（诊断与接线测试用）。
func (s *Store) ReadCacheParams() (time.Duration, int) {
	p := s.readParams.Load()
	if p == nil {
		return defaultSystemConfigTTL, defaultSystemConfigMax
	}
	return p.ttl, p.max
}

// loadRaw 是读缓存回源：读当前生效行。行缺失 / value 为空返回 (nil, nil)，
// 配合 NullTTL=-1 ⇒ 不写 null 标记、下次仍查库。
func (s *Store) loadRaw(name string) (*[]byte, error) {
	var row db.TableSystemConfig
	err := s.db.Where("name = ?", name).Order("is_current DESC, update_time DESC").First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取系统配置 %s: %w", name, err)
	}
	if row.Value == "" {
		return nil, nil
	}
	raw := []byte(row.Value)
	return &raw, nil
}

// DB 暴露底层连接（KeyManager 弱密钥自愈的行级锁事务用）。
func (s *Store) DB() *gorm.DB { return s.db }

// GetRaw 读取配置项原始 JSON 文本。配置不存在返回 (nil, false, nil)。
//
// 命中读缓存时直接返回缓存原文（= 上次查库的 row.Value，与现查现解析同源
// ⇒ 结果与错误串逐字节一致）；未命中走原查询。不存在的行不缓存
// （保持原「每次查库确认缺失」的行为——GetOrCreate 的插入判定依赖它）。
//
// 拆出 GetRaw 是配置装载管线（load.go）的入口：装载要先把原始字节交给
// oekit/core/config 的默认值填充，再按 JSON 覆盖，不能先解码成结构体。
func (s *Store) GetRaw(name string) ([]byte, bool, error) {
	v, err := currentReadCache(s).GetOrLoad(context.Background(), name)
	if err != nil {
		return nil, false, err
	}
	if v == nil {
		return nil, false, nil
	}
	return *v, true, nil
}

// Get 读取配置项并反序列化到 out。配置不存在返回 (false, nil)。
//
// 解码保持 encoding/json（逐条对齐 Jackson：显式键覆盖、显式零值保留、
// 未知键忽略、重复键后者胜）——不换 YAML 解码器，理由见 load.go 的包内注释。
func (s *Store) Get(name string, out any) (bool, error) {
	raw, ok, err := s.GetRaw(name)
	if err != nil || !ok {
		return ok, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return false, fmt.Errorf("解析系统配置 %s: %w", name, err)
	}
	return true, nil
}

// OidcProviderCipher 返回 OIDC provider 配置加密器（懒加载，进程内单例）。
func (s *Store) OidcProviderCipher() *OidcProviderConfigCipher {
	if c := s.oidcCipher.Load(); c != nil {
		return c
	}
	c := NewOidcProviderConfigCipher(s)
	if s.oidcCipher.CompareAndSwap(nil, c) {
		return c
	}
	return s.oidcCipher.Load()
}

// InvalidateOidcCipherKeys 清空 OIDC 字段加密器的密钥缓存。
//
// 对齐原实现 cn.kuboard.auth.oidc.OidcFieldCipherCacheEvictListener：
// ConfigOidc / ConfigAuthToken 变更时触发（密钥来源变了 ⇒ 缓存必须作废）。
func (s *Store) InvalidateOidcCipherKeys() {
	if c := s.oidcCipher.Load(); c != nil {
		c.InvalidateCachedKeys()
	}
}

// Invalidate 删除某配置项的读缓存并作废在途回填。
//
// 纪律：全部 kb_system_config 写方必须在**写库成功后**调用——Store.Set、
// EnsureSystemConfigs、system 更新 API（system.go）、backup 恢复
// （backup.go）、KeyManager 轮换（keys.go，事务提交后）。
func (s *Store) Invalidate(name string) {
	ctx := context.Background()
	_ = currentReadCache(s).Del(ctx, name)
	s.evictObject(ctx, name)
}

// Set 写入（存在则更新，不存在则插入）配置项。
func (s *Store) Set(name, targetType, targetService string, in any) error {
	buf, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("序列化系统配置 %s: %w", name, err)
	}
	now := time.Now()

	var row db.TableSystemConfig
	err = s.db.Where("name = ?", name).First(&row).Error
	if err == nil {
		err = s.db.Model(&db.TableSystemConfig{}).Where("id = ?", row.ID).Updates(map[string]any{
			"value":          string(buf),
			"target_type":    targetType,
			"target_service": targetService,
			"is_current":     true,
			"update_time":    now,
		}).Error
		if err == nil {
			s.Invalidate(name)
		}
		return err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("读取系统配置 %s: %w", name, err)
	}
	row = db.TableSystemConfig{
		ID:            newID(),
		Name:          name,
		Value:         string(buf),
		IsCurrent:     true,
		IsInject:      false,
		TargetType:    targetType,
		TargetService: targetService,
		CreateTime:    now,
		UpdateTime:    now,
	}
	if err := s.db.Create(&row).Error; err != nil {
		return fmt.Errorf("写入系统配置 %s: %w", name, err)
	}
	s.Invalidate(name)
	return nil
}

// GetOrCreate 读取配置；不存在时用 defaultValue 初始化并落库。
//
// 语义对齐原实现 SystemConfigLoader.InitSystemConfig：
// 「已存在则跳过插入，以保留用户改过的值」。
func (s *Store) GetOrCreate(name, targetType, targetService string, out any, defaultValue func() any) (created bool, err error) {
	ok, err := s.Get(name, out)
	if err != nil {
		return false, err
	}
	if ok {
		return false, nil
	}
	if defaultValue == nil {
		return false, nil
	}
	if err := s.Set(name, targetType, targetService, defaultValue()); err != nil {
		return false, err
	}
	logx.Info("初始化系统配置", "name", name)
	return true, nil
}

func newID() string {
	// 与原实现一致：10 位十进制字符串（用户/组等内置实体的 ID 是 "00000000001"）
	return fmt.Sprintf("%010d", time.Now().UnixNano()%10000000000)
}
