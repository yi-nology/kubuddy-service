package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"
)

const (
	mcpSubscriptionKey = "kubuddy:mcp:subscription:"
	mcpQuotaKey        = "kubuddy:mcp:quota:"
)

type mcpSubscriptionRecord struct {
	Owner     string    `json:"owner"`
	URI       string    `json:"uri"`
	CreatedAt time.Time `json:"createdAt"`
}

// 配额与写入在同一条 Redis 脚本中完成，避免两个副本同时通过配额判断。
// 有序集合仅保留活跃 ID，订阅和配额索引均有过期时间。
var registerMCPRedis = redis.NewScript(`
redis.call("ZREMRANGEBYSCORE", KEYS[2], "-inf", ARGV[1])
if redis.call("ZCARD", KEYS[2]) >= tonumber(ARGV[2]) then return 0 end
if not redis.call("SET", KEYS[1], ARGV[3], "PX", ARGV[4], "NX") then return 0 end
redis.call("ZADD", KEYS[2], tonumber(ARGV[1]) + tonumber(ARGV[4]), ARGV[5])
redis.call("PEXPIRE", KEYS[2], ARGV[4])
return 1
`)

func registerSharedSubscription(rdb *redis.Client, id, owner, uri string, quota int) (bool, error) {
	now := time.Now()
	data, err := json.Marshal(mcpSubscriptionRecord{Owner: owner, URI: uri, CreatedAt: now})
	if err != nil {
		return false, err
	}
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	n, err := registerMCPRedis.Run(ctx, rdb, []string{mcpSubscriptionKey + id, mcpQuotaKey + owner},
		now.UnixMilli(), quota, data, mcpSseSubscriptionTTL.Milliseconds(), id).Int()
	return n == 1, err
}

func sharedSubscription(rdb *redis.Client, id string) (*mcpSSESubscription, error) {
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	raw, err := rdb.Get(ctx, mcpSubscriptionKey+id).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	var record mcpSubscriptionRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	return &mcpSSESubscription{ownerUserID: record.Owner, uri: record.URI, createdAt: record.CreatedAt}, nil
}

// Redis Pub/Sub 不按 DB 隔离。频道显式包含 DB，避免同一 Redis 上的多个部署相互串流。
func mcpTopic(rdb *redis.Client) string {
	return fmt.Sprintf("kubuddy:%d:mcp:", rdb.Options().DB)
}

// 每个资源只传输一次到 Redis。按路径分段扇出，匹配规则与 mcpSseMatchesURI 一致。
// 每条流只订阅一个完全匹配的 URI 频道，无需把所有集群的对象发往每个副本。
var publishMCPRedis = redis.NewScript(`
for _, channel in ipairs(KEYS) do redis.call("PUBLISH", channel, ARGV[1]) end
return 1
`)

func publishSharedResource(rdb *redis.Client, uri string, data []byte) {
	prefix := mcpTopic(rdb) + "resource:"
	channels := []string{prefix + uri}
	for i, c := range uri {
		if i > 0 && c == '/' {
			channels = append(channels, prefix+uri[:i])
		}
	}
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	if err := publishMCPRedis.Run(ctx, rdb, channels, data).Err(); err != nil {
		logx.Warn("MCP 资源事件发送失败", "err", err)
	}
}

// 确认订阅建立后才向浏览器发送 connected，防止刚连接就错过首个变更。
func openSharedSubscription(rdb *redis.Client, id, uri string) (*redis.PubSub, error) {
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	prefix := mcpTopic(rdb)
	ps := rdb.Subscribe(ctx, prefix+"resource:"+uri, prefix+"end:"+id)
	for range 2 {
		if _, err := ps.ReceiveTimeout(ctx, 2*time.Second); err != nil {
			_ = ps.Close()
			return nil, err
		}
	}
	return ps, nil
}

// 主动取消时按当前用户的配额集合查找，关闭所有副本上的对应流。
// 空 URI 只用于由内部代码按 ID 清理单条订阅。
var unsubscribeMCPRedis = redis.NewScript(`
local ids = {ARGV[1]}
if ARGV[1] == "" then ids = redis.call("ZRANGE", KEYS[1], 0, -1) end
for _, id in ipairs(ids) do
  local key = ARGV[2] .. id
  local value = redis.call("GET", key)
  if value then
    local record = cjson.decode(value)
    if record.owner == ARGV[3] and (ARGV[1] ~= "" or record.uri == ARGV[4]) then
      redis.call("DEL", key)
      redis.call("ZREM", KEYS[1], id)
      redis.call("PUBLISH", ARGV[5] .. id, "")
    end
  else
    redis.call("ZREM", KEYS[1], id)
  end
end
return 1
`)

func unregisterSharedSubscription(rdb *redis.Client, id, owner, uri string) error {
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	return unsubscribeMCPRedis.Run(ctx, rdb, []string{mcpQuotaKey + owner}, id, mcpSubscriptionKey, owner, uri, mcpTopic(rdb)+"end:").Err()
}
