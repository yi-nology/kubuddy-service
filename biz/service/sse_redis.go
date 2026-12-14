package service

// Redis 模式的 SSE 通道（ISSUE-007 后半，对齐原版 cn.kuboard.sse.redis.*）：
//
//	cn.kuboard.sse.redis.RedisSsePublisher  convertAndSend("channel:kuboard-sse-event", event)
//	cn.kuboard.sse.redis.RedisSseListener   onMessage → KbObjectMapper.readObject → SseManager.send
//
// 装配点在 service.New（按 cfg.CacheProvider 二选一，对齐原版的
// @ConditionalOnProperty）；发布方只认 SsePublisher 接口，**零改动**——
// 这正是 sse_publisher.go 当初把接口拆出来的目的。

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"
)

// sseRedisChannel 对齐原版 ChannelTopic("channel:kuboard-sse-event")。
const sseRedisChannel = "channel:kuboard-sse-event"

// RedisSsePublisher 对齐原版 RedisSsePublisher：整帧 JSON 发到 Redis 频道。
//
// ⚠️ 扩展（issue #28）：发布侧额外承担**序号分配（INCR）+ 历史留存
// （List）+ 回放**——序号必须在发布侧分配（INCR 全局单调），否则多实例
// 各编一份号、续传游标跨实例失效（详见 sse_replay.go 的归属说明）。
type RedisSsePublisher struct {
	rdb     *redis.Client
	history *redisSseHistory
}

// NewRedisSsePublisher 构造 Redis 发布者。
func NewRedisSsePublisher(rdb *redis.Client) *RedisSsePublisher {
	return &RedisSsePublisher{
		rdb:     rdb,
		history: newRedisSseHistory(rdb, defaultSseReplayBuffer),
	}
}

// Send 对齐 RedisSsePublisher.send：把整帧发到频道。
//
// 序列化走 SseEvent 自己的 json 标签（字段顺序与原版帧一致，见 sse_model.go）；
// 失败**只告警**——原版调用点 ChangePlanSseNotifier.publish 也是 try/catch 后
// 仅告警，发布失败绝不影响 plan 状态变更主流程。
func (p *RedisSsePublisher) Send(event SseEvent) {
	if p == nil || p.rdb == nil {
		return
	}
	// 先分配序号并入历史（跨实例共享）⇒ 补发与实时帧同一套 seq 体系。
	event = p.history.prepare(sseTopicNameOfEvent(event), event)
	buf, err := json.Marshal(event)
	if err != nil {
		logx.Warn("Redis SSE 事件序列化失败", "id", event.ID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), redisCmdTimeout)
	defer cancel()
	if err := p.rdb.Publish(ctx, sseRedisChannel, buf).Err(); err != nil {
		logx.Warn("Redis SSE 发布失败", "id", event.ID, "err", err)
	}
}

// Replay 返回 topic 上 seq > sinceSeq 的历史事件与缺口状态（issue #28）。
//
// 跨实例：历史在 Redis List ⇒ 客户端重连到任意实例都能补发同一份。
func (p *RedisSsePublisher) Replay(topic string, sinceSeq int64) ([]SseEvent, SseReplayStatus) {
	if p == nil {
		return nil, SseReplayStatus{Type: sseReplayStatusType, Topic: topic, SinceSeq: sinceSeq}
	}
	return p.history.replay(topic, sinceSeq)
}

// RedisSseListener 对齐原版 RedisSseListener：订阅频道 → 反序列化 → 本地扇出。
type RedisSseListener struct {
	rdb    *redis.Client
	fanout *MemorySseListener
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// NewRedisSseListener 构造订阅者并**立即开始订阅**（对齐原版
// RedisMessageListenerContainer 在 bean 初始化时挂监听的行为）。
//
// fanout 复用 MemorySseListener 的有界队列——它本质是「本地扇出队列」，
// 与事件来自进程内还是 Redis 无关。
// **有意偏离**：原版 RedisSseListener 直连 SseManager.send（同步）；这里经
// 有界队列异步化，避免慢客户端把 Redis 订阅协程拖死（一条协程阻塞会连带
// 拖住同连接上其它频道）。原版靠 Spring 监听容器线程池缓解同一问题，
// 本仓用既有口径「单进程通道缓冲满即丢 + 告警」承接。
func NewRedisSseListener(rdb *redis.Client, mgr *SseManager) *RedisSseListener {
	l := &RedisSseListener{
		rdb:    rdb,
		fanout: NewMemorySseListener(mgr),
		done:   make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	go l.loop(ctx)
	return l
}

func (l *RedisSseListener) loop(ctx context.Context) {
	defer close(l.done)
	sub := l.rdb.Subscribe(ctx, sseRedisChannel)
	defer func() { _ = sub.Close() }()
	logRedisSubscribe(sseRedisChannel)
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			l.onMessage(msg.Channel, msg.Payload)
		}
	}
}

// onMessage 对齐 RedisSseListener.onMessage：校验频道 → 反序列化 → 扇出。
//
// 频道校验与原版一致（equals 判断，不匹配则忽略）；反序列化失败只告警，
// 不中断订阅循环——一条坏消息不能打死整条通道。
func (l *RedisSseListener) onMessage(channel, body string) {
	if channel != sseRedisChannel {
		return
	}
	var event SseEvent
	if err := json.Unmarshal([]byte(body), &event); err != nil {
		logx.Warn("Redis SSE 事件反序列化失败", "err", err)
		return
	}
	l.fanout.Handle(event)
}

// Close 停止订阅并释放 fanout（关停钩子调用；测试也可用）。
func (l *RedisSseListener) Close() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.cancel()
		<-l.done
		l.fanout.Close()
	})
}
