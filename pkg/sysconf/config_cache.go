package sysconf

import "time"

// ConfigCache 对应原实现的 cn.kuboard.systemconfig.config.ConfigCache。
//
// 每个 item 的三元组就是 Caffeine 的构造参数：
//
//	initialCapacity  初始容量提示（Go 侧无对应物，仅建模，不参与运行）
//	maximumSize      容量上限
//	expireAfterWrite 写后过期（**分钟**，对齐 TimeUnit.MINUTES）
//
// ⚠️ 8 个 item 里复刻端只有两个有同形缓存，其余 item 上游注册的 @Cacheable
// 缓存（SystemConfig / ClusterNameCache / ClusterClientBuilder / …）在复刻端
// 走进程内 map 或直查 ⇒ 只建模不接线。映射面见 biz/service/cache_config.go。
type ConfigCacheItem struct {
	InitialCapacity  int `json:"initialCapacity"`
	MaximumSize      int `json:"maximumSize"`
	ExpireAfterWrite int `json:"expireAfterWrite"` // 分钟
}

// ConfigCache 是全部缓存参数（键名与上游 JSON 逐字一致）。
type ConfigCache struct {
	SystemConfig                *ConfigCacheItem `json:"systemConfig"`
	KuboardUserAuthority        *ConfigCacheItem `json:"kuboardUserAuthority"`
	ClusterNameCache            *ConfigCacheItem `json:"clusterNameCache"`
	KuboardMenu                 *ConfigCacheItem `json:"kuboardMenu"`
	ClusterClientBuilder        *ConfigCacheItem `json:"clusterClientBuilder"`
	GroupsForUser               *ConfigCacheItem `json:"groupsForUser"`
	ClusterIdCache              *ConfigCacheItem `json:"clusterIdCache"`
	ClusterClientBuilderPerUser *ConfigCacheItem `json:"clusterClientBuilderPerUser"`
}

// javaDefaultCacheItem 是上游 ConfigCacheItem 的**字段初始值**（10/200/5 分钟，
// ConfigCache.java:207-209）：行里缺某个 item、或 item 里缺某个键时，Jackson
// 保留字段初始化器 ⇒ 用这三个值。
// 注意它与「首次启动写库的 canonical 值」不是一回事（后者每个 item 不同）。
func javaDefaultCacheItem() *ConfigCacheItem {
	return &ConfigCacheItem{InitialCapacity: 10, MaximumSize: 200, ExpireAfterWrite: 5}
}

// DefaultConfigCache 返回首次启动写库的 canonical 默认值（= defaultConfigCache
// 的逐项展开，见 config_system.go）。配置行缺失时的兜底口径与其它 Default* 一致。
func DefaultConfigCache() *ConfigCache {
	return &ConfigCache{
		SystemConfig:                &ConfigCacheItem{InitialCapacity: 1, MaximumSize: 50, ExpireAfterWrite: 5},
		KuboardUserAuthority:        &ConfigCacheItem{InitialCapacity: 50, MaximumSize: 500, ExpireAfterWrite: 30},
		ClusterNameCache:            &ConfigCacheItem{InitialCapacity: 2, MaximumSize: 200, ExpireAfterWrite: 5},
		KuboardMenu:                 &ConfigCacheItem{InitialCapacity: 1, MaximumSize: 10, ExpireAfterWrite: 30},
		ClusterClientBuilder:        &ConfigCacheItem{InitialCapacity: 2, MaximumSize: 200, ExpireAfterWrite: 5},
		GroupsForUser:               &ConfigCacheItem{InitialCapacity: 10, MaximumSize: 200, ExpireAfterWrite: 5},
		ClusterIdCache:              &ConfigCacheItem{InitialCapacity: 10, MaximumSize: 200, ExpireAfterWrite: 5},
		ClusterClientBuilderPerUser: &ConfigCacheItem{InitialCapacity: 10, MaximumSize: 200, ExpireAfterWrite: 5},
	}
}

// cachePreseed 解码前补 Java 字段初始化器：行存在但缺 item ⇒ 10/200/5（Jackson
// 保留字段初始化器，而不是用 canonical 的逐项值）。
func cachePreseed(c *ConfigCache) {
	if c.SystemConfig == nil {
		c.SystemConfig = javaDefaultCacheItem()
	}
	if c.KuboardUserAuthority == nil {
		c.KuboardUserAuthority = javaDefaultCacheItem()
	}
	if c.ClusterNameCache == nil {
		c.ClusterNameCache = javaDefaultCacheItem()
	}
	if c.KuboardMenu == nil {
		c.KuboardMenu = javaDefaultCacheItem()
	}
	if c.ClusterClientBuilder == nil {
		c.ClusterClientBuilder = javaDefaultCacheItem()
	}
	if c.GroupsForUser == nil {
		c.GroupsForUser = javaDefaultCacheItem()
	}
	if c.ClusterIdCache == nil {
		c.ClusterIdCache = javaDefaultCacheItem()
	}
	if c.ClusterClientBuilderPerUser == nil {
		c.ClusterClientBuilderPerUser = javaDefaultCacheItem()
	}
}

// LoadConfigCache 读取缓存参数；行缺失/解析失败回退 canonical 默认值。
func (s *Store) LoadConfigCache() *ConfigCache {
	cfg := &ConfigCache{}
	ok, err := loadSystemConfig(s, "ConfigCache", cfg, cachePreseed, nil)
	if err != nil || !ok {
		return DefaultConfigCache()
	}
	return cfg
}

// TTL 把 expireAfterWrite（分钟）转成 Duration；非正值返回 0，由调用方按
// 「未配置」回退默认——oekit LocalCache 的 TTL=0 表示**不过期**，与 Caffeine 的
// 0（立即过期/不缓存）语义相反，不能直传。
func (i *ConfigCacheItem) TTL() time.Duration {
	if i == nil || i.ExpireAfterWrite <= 0 {
		return 0
	}
	return time.Duration(i.ExpireAfterWrite) * time.Minute
}

// MaxEntries 返回 maximumSize；非正值返回 0 并同样由调用方回退默认（理由同 TTL：
// LocalCache 的 MaxSize=0 表示不限制，与 Caffeine 的 0 相反）。
func (i *ConfigCacheItem) MaxEntries() int {
	if i == nil || i.MaximumSize <= 0 {
		return 0
	}
	return i.MaximumSize
}
