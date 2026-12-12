package sysconf

// ConfigClusterSyncStaleThreshold 是上游 ConfigClusterSync 的 staleThresholdMinutes
// 字段子集（上游 cn/kuboard/systemconfig/config/ConfigClusterSync.java:74：
//
//	private int staleThresholdMinutes = 60;
//	public static final int DEFAULT_STALE_THRESHOLD_MINUTES = 60;
//
// 读取方式与复刻端既有 sysconf 约定一致：系统配置行名就是 "ConfigClusterSync"
// （pkg/sysconf/config_system.go:62 的 CanonicalSystemConfigs），
// 值是配置类的 JSON 文本，字段名与上游逐字一致。
type ConfigClusterSyncStaleThreshold struct {
	StaleThresholdMinutes int `json:"staleThresholdMinutes"`
}

// DefaultStaleThresholdMinutes 对齐上游 DEFAULT_STALE_THRESHOLD_MINUTES
// （cn/kuboard/systemconfig/config/ConfigClusterSync.java:75）。
const DefaultStaleThresholdMinutes = 60

// ConfigClusterSyncFsyncWatchWindow 是上游 ConfigClusterSync 的
// fsyncWatchCacheWindowSeconds 字段子集。
//
// 上游 cn/kuboard/systemconfig/config/ConfigClusterSync.java:61 + :158-160：
//
//	private int fsyncWatchCacheWindowSeconds;   // 无初值 ⇒ 默认 0
//	public int getFsyncWatchCacheWindowSeconds() {
//	   return this.fsyncWatchCacheWindowSeconds <= 0 ? 0 : this.fsyncWatchCacheWindowSeconds;
//	}
//
// ⚠️ 该值是「受限同步」判定里全量同步耗时的缓存窗口（诊断页 degradedInfo 用）。
type ConfigClusterSyncFsyncWatchWindow struct {
	FsyncWatchCacheWindowSeconds int `json:"fsyncWatchCacheWindowSeconds"`
}

// ClusterSyncFsyncWatchCacheWindowSeconds 读 ConfigClusterSync 的
// fsyncWatchCacheWindowSeconds（<=0 ⇒ 0，对齐上游 getter）。
//
// 读出错（配置行损坏等）时同样回退 0：上游 getSystemConfig 读失败返回 null
// ⇒ 走同一个 0 兜底。
func (s *Store) ClusterSyncFsyncWatchCacheWindowSeconds() int {
	if s == nil {
		return 0
	}
	var cfg ConfigClusterSyncFsyncWatchWindow
	ok, err := s.Get("ConfigClusterSync", &cfg)
	if err != nil || !ok {
		return 0
	}
	if cfg.FsyncWatchCacheWindowSeconds <= 0 {
		return 0
	}
	return cfg.FsyncWatchCacheWindowSeconds
}

// ClusterSyncStaleThresholdMinutes 读 ConfigClusterSync 的 staleThresholdMinutes。
//
// 语义对齐上游（逐条）：
//   - ClusterCacheService.java:1397：
//     `clusterSyncConfig == null ? 60 : clusterSyncConfig.getStaleThresholdMinutes()`
//     ⇒ **配置行缺失 ⇒ 60**；
//   - ConfigClusterSync.java:194-196：`getStaleThresholdMinutes()` 对 <= 0 回退 60；
//   - ConfigClusterSync.java:74：Jackson 缺该键时字段保留初始化值 60
//     ⇒ 配置行里没有该键 ⇒ 也是 60。
//
// ⚠️ 读出错（配置行损坏等）时同样回退 60：上游 getSystemConfig 读失败返回 null
// ⇒ 走同一个 60 兜底。
func (s *Store) ClusterSyncStaleThresholdMinutes() int {
	if s == nil {
		return DefaultStaleThresholdMinutes
	}
	var cfg ConfigClusterSyncStaleThreshold
	ok, err := s.Get("ConfigClusterSync", &cfg)
	if err != nil || !ok {
		return DefaultStaleThresholdMinutes
	}
	if cfg.StaleThresholdMinutes <= 0 {
		return DefaultStaleThresholdMinutes
	}
	return cfg.StaleThresholdMinutes
}
