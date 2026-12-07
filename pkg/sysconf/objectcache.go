package sysconf

import (
	"context"
	"time"

	"github.com/oekit/pkg/cache"
)

// objectCache 缓存**已装载的配置对象**（上游 @Cacheable("SystemConfig") 缓存的
// 是对象本身，不是 JSON 原文）。读路径（CORS / MCP / 限流 / 审计写入 / 匿名接口）
// 每请求都调 Load*：命中对象缓存直接返回同一指针，不再把整份配置 json.Unmarshal
// 一遍（实测 LoadMcp 每次 ≈41.7µs / 2979B / 124 allocs）。
//
// 语义与 Store 原文缓存同源：TTL 由 ConfigCache.systemConfig 决定；
// Invalidate(name) 同时驱逐两级；写后失效的世代闸与同键并发合并交给
// oekit/pkg/cache（LocalCache + singleflight）。
//
// 返回的是**共享指针**：调用方只读（与上游 @Cacheable 同一约定——Spring 也把
// 同一个缓存对象发给所有调用方）。仓内全部 Load* 消费点均只读取值。
type objectCache[T any] struct {
	c *cache.SingleFlightCache[T]
}

func newObjectCache[T any](ttl time.Duration, source func(context.Context) (*T, error)) *objectCache[T] {
	inner := cache.NewLocalCache[T](cache.LocalConfig[T]{
		TTL:               ttl,
		MaxSize:           4, // 每类配置固定一个键；留余量只为防误用
		NoBackgroundSweep: true,
		// 行缺失/读失败不缓存：Source 返回 (nil, nil)，Load 每次回退默认值。
		// 否则「先读到默认值 → 行被外部写入」要等 TTL 才可见（旧行为是立即可见）。
		NullTTL: -1,
		Source: func(ctx context.Context, _ string) (*T, error) {
			return source(ctx)
		},
	})
	return &objectCache[T]{c: cache.NewSingleFlightCache[T](inner)}
}

func (o *objectCache[T]) load(ctx context.Context, key string) (*T, error) {
	return o.c.GetOrLoad(ctx, key)
}

func (o *objectCache[T]) evict(ctx context.Context, key string) {
	_ = o.c.Del(ctx, key)
}

// newObjectCaches 按给定 TTL 重建全部对象缓存（与原文缓存同批换新，对齐上游
// registerCustomCache：重建即新实例、旧对象全丢）。
func (s *Store) newObjectCaches(ttl time.Duration) {
	s.loginObj.Store(newObjectCache(ttl, s.loadConfigLogin))
	s.brandingObj.Store(newObjectCache(ttl, s.loadConfigBranding))
	s.backupObj.Store(newObjectCache(ttl, s.loadConfigBackup))
	s.auditObj.Store(newObjectCache(ttl, s.loadConfigAudit))
	s.menuObj.Store(newObjectCache(ttl, s.loadConfigMenu))
	s.mcpObj.Store(newObjectCache(ttl, s.loadConfigMcp))
	s.oidcObj.Store(newObjectCache(ttl, s.loadConfigOidc))
}

// evictObject 按配置名驱逐对应对象缓存（Invalidate 的分支）。
func (s *Store) evictObject(ctx context.Context, name string) {
	switch name {
	case "ConfigLogin":
		s.loginObj.Load().evict(ctx, name)
	case "ConfigBranding":
		s.brandingObj.Load().evict(ctx, name)
	case "ConfigBackup":
		s.backupObj.Load().evict(ctx, name)
	case "ConfigAudit":
		s.auditObj.Load().evict(ctx, name)
	case "ConfigMenu":
		s.menuObj.Load().evict(ctx, name)
	case "ConfigMcp":
		s.mcpObj.Load().evict(ctx, name)
	case "ConfigOidc":
		s.oidcObj.Load().evict(ctx, name)
	}
}
