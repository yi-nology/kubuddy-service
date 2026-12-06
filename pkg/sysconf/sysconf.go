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
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/logx"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// Store 读写系统配置。
type Store struct {
	db *gorm.DB
	// raw 按 name 缓存当前生效配置的 JSON 原文：读路径（每请求的审计配置、
	// 菜单、令牌签发等）免一次 SELECT + 解析。命中后 Unmarshal 的 bytes 就是
	// 上次查库的 row.Value——与现查现解析同源，结果与错误串逐字节一致。
	// 失效纪律：全部 kb_system_config 写方在写库成功后调用 Invalidate。
	raw sync.Map
	// gen 与 Invalidate 配对：回填前 gen 变过 ⇒ 放弃回填，堵
	// 「SELECT 读到旧值 → 失效之后才回填」的读-写竞态。
	gen atomic.Uint64
	// oidcCipher 懒加载的 OIDC 字段加密器（密钥缓存随配置变更失效）。
	oidcCipher atomic.Pointer[OidcProviderConfigCipher]
}

// New 创建 Store。
func New(d *gorm.DB) *Store { return &Store{db: d} }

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
	if v, ok := s.raw.Load(name); ok {
		return v.([]byte), true, nil
	}
	gen := s.gen.Load()
	var row db.TableSystemConfig
	err := s.db.Where("name = ?", name).Order("is_current DESC, update_time DESC").First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("读取系统配置 %s: %w", name, err)
	}
	if row.Value == "" {
		return nil, false, nil
	}
	// 回填前校验 gen：期间发生过 Invalidate ⇒ 本次读数可能已过期，放弃回填
	if s.gen.Load() == gen {
		s.raw.Store(name, []byte(row.Value))
	}
	return []byte(row.Value), true, nil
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
	s.raw.Delete(name)
	s.gen.Add(1)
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
