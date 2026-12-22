package service

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/oekit/logx"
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

// 旧版本给这两类键写入了永久 TTL。分批处理，原子判断保证不延长已在倒计时的键。
var expirePermanentMCPKeys = redis.NewScript(`
for _, key in ipairs(KEYS) do
  if redis.call("TTL", key) == -1 then redis.call("EXPIRE", key, ARGV[1]) end
end
return 1
`)

func expireLegacyMCPKeys(ctx context.Context, rdb *redis.Client, prefix string) error {
	var cursor uint64
	for {
		keys, next, err := rdb.Scan(ctx, cursor, prefix+"*", 100).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err := expirePermanentMCPKeys.Run(ctx, rdb, keys, int(mcpSessionTTL/time.Second)).Err(); err != nil {
				return err
			}
		}
		if next == 0 {
			return nil
		}
		cursor = next
	}
}

func migrateMCPExpiry(ctx context.Context, rdb *redis.Client) bool {
	if rdb != nil {
		for _, prefix := range []string{mcpRedisSessionPrefix, mcpRedisClientPrefix} {
			if err := expireLegacyMCPKeys(ctx, rdb, prefix); err != nil {
				if ctx.Err() == nil {
					logx.Warn("补充旧 MCP 键过期时间失败，下轮清理时重试", "err", err)
				}
				return false
			}
		}
	}
	return true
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
