package service

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// 复用 service.New 创建、StopWorkers 关闭的客户端。未启用 Redis 时只使用进程内存。
var runtimeRedis atomic.Pointer[redis.Client]

func setMCPSharedRedis(rdb *redis.Client) {
	runtimeRedis.Store(rdb)
}

func runtimeRedisContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}

func sweepTemporaryState(now time.Time) {
	helmSessions.mu.Lock()
	helmSessions.sweepLocked(now, helmSessionLimit)
	helmSessions.mu.Unlock()

	oidcStateKeyMu.Lock()
	pruneOIDCStatesLocked(now, oidcStateLimit)
	oidcStateKeyMu.Unlock()

	mcpSSERegistry.Lock()
	for id, sub := range mcpSSERegistry.items {
		if now.Sub(sub.createdAt) >= mcpSseSubscriptionTTL {
			deleteLocalMCPSubscription(id)
		}
	}
	mcpSSERegistry.Unlock()
}
