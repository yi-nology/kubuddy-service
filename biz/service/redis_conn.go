package service

// Redis 连接装配（ISSUE-007 Redis 模式后半）。
//
// 对齐原版 cn.kuboard.config.cache.RedisConfig：按 kuboard.application.cache.provider
// 决定是否启用 Redis 通道。本仓的对应配置面是 config.CacheProvider（YAML
// kuboard.cache.provider，默认 caffeine）。

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"

	"github.com/oekit/tracing/redisotel"

	"github.com/yi-nology/kubuddy-service/pkg/config"
)

// redisCmdTimeout 是单次发布命令的上下文预算。
//
// 有意偏离：原版 RedisTemplate 依赖连接池默认超时、无显式命令级 deadline；
// 这里显式给 3s——Redis 挂掉时**发布方主流程**（plan 状态变更、集群增删改）
// 不能被拖住，与本仓「SSE/广播失败绝不影响主流程」的既有口径一致。
const redisCmdTimeout = 3 * time.Second

// newRedisClient 按配置构造 Redis 客户端。
//
// standalone：RedisNodes 取第一个地址（原版 single-node 形态）；
// 构造**不发起连接**（go-redis 懒连接）⇒ 配置错也能启动，与原版
// @ConditionalOnProperty 只看 provider、不校验连通性的行为一致；
// 连不通只会在真正发布/订阅时报错并被上层告警吞掉。
//
// sentinel（RedisMode=sentinel）本轮不接线：原版该分支需要故障转移组语义，
// 单测与 e2e 都没有该形态的对拍对象，贸然实现等于自造未证实行为。
// 返回明确错误，由调用方降级告警——不静默吞掉配置意图。
func newRedisClient(cfg *config.Config) (*redis.Client, error) {
	if cfg == nil {
		return nil, errors.New("配置为空，无法构造 Redis 客户端")
	}
	if strings.EqualFold(cfg.RedisMode, "sentinel") {
		return nil, fmt.Errorf("sentinel 模式本轮未接线：RedisMode=%s", cfg.RedisMode)
	}
	nodes := cfg.RedisNodes
	if len(nodes) == 0 {
		nodes = []string{"localhost:6379"}
	}
	rdb := redis.NewClient(&redis.Options{
		Addr:     nodes[0],
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	// OTel 链路：Redis 操作打 span（issue #17 判据 2，含 redisotel）。
	// ⚠ 未配置 OTLP 端点 ⇒ 不插桩（本地开发零开销）；插桩失败也**不阻断**
	// （链路是观测面，不是功能依赖）。
	if cfg.OtelEndpoint != "" {
		if err := redisotel.InstrumentTracing(rdb); err != nil {
			logx.Warn("Redis 链路插桩失败（不影响功能）", "err", err)
		}
	}
	return rdb, nil
}

// isRedisCache 判断是否启用 Redis 通道（对齐原版
// @ConditionalOnProperty(prefix="kuboard.application.cache", name="provider", havingValue="redis")）。
func isRedisCache(cfg *config.Config) bool {
	return cfg != nil && strings.EqualFold(cfg.CacheProvider, "redis")
}

// logRedisSubscribe 记录订阅成功（对齐原版 ClusterClientEvictPublisher
// @PostConstruct 里的那条 info 日志口径）。
func logRedisSubscribe(channel string) {
	logx.Info("已订阅 Redis 频道", "channel", channel)
}
