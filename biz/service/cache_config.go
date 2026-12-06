package service

import (
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// ConfigCache（kb_system_config 行）→ Go 侧缓存实例的接线。
//
// 对齐上游 CaffeineConfig.initCacheManager / CacheUtil.initSimpleCacheManager：
// 缓存参数在启动（以及 ContextRefreshedEvent）时读一次，按参数建**新实例**；
// 复刻端没有 Nacos 刷新事件，等价接缝是启动路径（HealSecurityConfig，紧随
// EnsureSystemConfigs 之后——保证 ConfigCache 行已存在）。
//
// 映射面（上游 registerCustomCache 注册的缓存里，复刻端有同形实现的只有两项）：
//
//	KuboardUserAuthority → pkg/auth 权威缓存（@Cacheable("KuboardUserAuthority")）
//	KuboardMenu          → 菜单整树缓存（@Cacheable("KuboardMenu")）
//	SystemConfig         → sysconf.Store 读缓存（@Cacheable("SystemConfig")）
//
// 其余 item（clusterNameCache / clusterClientBuilder / groupsForUser /
// clusterIdCache / clusterClientBuilderPerUser）在复刻端没有同形 Caffeine 缓存
// （进程内 map 或直查），只建模不接线。
//
// ⚠️ KindToResourceName / ResourceNameToKind 两个缓存名也**故意不接**：CaffeineConfig
// 给它们注册的正是 kuboardUserAuthority 参数，但那是 Spring @Cacheable 的外层，内层
// 静态 map 无 TTL、外层过期不产生任何 apiserver 调用 ⇒ 接过来只会改变回源节奏而
// 不改变可观测行为。判据全文见 biz/service/cluster_cache2.go 的 kindMap 注释。
//
// 非正参数由 Configure* 回退默认：oekit LocalCache 的 TTL=0/MaxSize=0 表示
// 「不限制」，与 Caffeine 的 0（立即过期/不缓存）语义相反。
func (s *Services) applyRuntimeCacheConfig() {
	cc := s.Conf.LoadConfigCache()
	authTTL, authMax := cc.KuboardUserAuthority.TTL(), cc.KuboardUserAuthority.MaxEntries()
	menuTTL, menuMax := cc.KuboardMenu.TTL(), cc.KuboardMenu.MaxEntries()
	sysTTL, sysMax := cc.SystemConfig.TTL(), cc.SystemConfig.MaxEntries()
	auth.ConfigureAuthorityCache(authTTL, authMax)
	ConfigureMenuCache(menuTTL, menuMax)
	s.Conf.ConfigureReadCache(sysTTL, sysMax)
	// 对齐上游 CaffeineConfig 的 log.info("initCacheManager")：启动留痕，
	// 0 表示行值缺失/非正、已回退默认。
	logx.Info("ConfigCache 已应用",
		"authorityTTL", authTTL, "authorityMaxEntries", authMax,
		"menuTTL", menuTTL, "menuMaxEntries", menuMax,
		"systemConfigTTL", sysTTL, "systemConfigMaxEntries", sysMax)
}
