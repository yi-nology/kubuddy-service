package service

// Redis 通道单测（ISSUE-007 后半：SSE pub/sub + 集群缓存驱逐广播）。
//
// 依赖测试 Redis（默认 127.0.0.1:16379，KB_TEST_REDIS_ADDR 可覆盖）；
// 不可达则跳过。起法：
//   docker run -d --name kb-redis-test -p 16379:6379 redis:7-alpine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// testRedis 返回可用的测试 Redis；不可达则跳过。
func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("KB_TEST_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:16379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("测试 Redis 不可达（%s）：%v", addr, err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// waitFor 轮询直到条件成立或超时（异步扇出/订阅建立都需要等待）。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

// subCount 查频道当前订阅数（服务端真实值）。
func subCount(rdb *redis.Client, channel string) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n, err := rdb.PubSubNumSub(ctx, channel).Result()
	if err != nil {
		return 0
	}
	return n[channel]
}

// buildCachedCluster 造一条已进缓存的集群客户端。
func buildCachedCluster(t *testing.T, id, url string) {
	t.Helper()
	row := &db.TableCluster{
		ID: id, Name: id, APIServerURL: url,
		ImportType: cluster.ImportTypeToken, ImportSecretInfo: "tok",
	}
	if _, err := cluster.BuildClient(row); err != nil {
		t.Fatalf("BuildClient(%s) 失败: %v", id, err)
	}
	if cluster.Cached(id) == 0 {
		t.Fatalf("前置失败：%s 未进缓存", id)
	}
}

// planSSEEvent 构造一条 topic 与 plan 订阅自洽的事件。
//
// 用赋值而非字面量：SseEvent 的内嵌 SseTopicName 若写成无名元素，
// 就不能与 ID/Data 这些具名元素混用（Go 规定复合字面量要么全具名、
// 要么全无名）；写成具名又会触发 embedlit 提示。赋值两头都不沾。
func planSSEEvent(id string, data any) SseEvent {
	var e SseEvent
	e.SseTopicName = SseTopicName{Scope: "kuboard", ClusterID: "default", Kind: planSseTopicKind}
	e.ID = id
	e.Data = data
	return e
}

// planEventJSON 拼一条 topic 与 plan 订阅自洽的事件帧。
func planEventJSON(id string) string {
	return fmt.Sprintf(
		`{"scope":"kuboard","clusterId":"default","kind":"%s","id":"%s"}`,
		planSseTopicKind, id,
	)
}

// TestRedisSseRoundTrip 钉住完整链路：发布 → Redis 频道 → 订阅 → 扇出 →
// SseManager 按 topic 路由到订阅者（等价于「两个实例靠 Redis 互通」）。
func TestRedisSseRoundTrip(t *testing.T) {
	rdb := testRedis(t)

	mgr := NewSseManager()
	em := &fakeEmitter{userID: "u1"}
	mgr.RegisterEmitter("c1", em)
	mgr.AddEmitter("c1", planTopic(), em)

	listener := NewRedisSseListener(rdb, mgr)
	defer listener.Close()

	// pub/sub 无服务端缓冲：订阅没建立前发出的帧会直接丢，必须先等就绪。
	waitFor(t, "SSE 订阅就绪", func() bool { return subCount(rdb, sseRedisChannel) > 0 })

	NewRedisSsePublisher(rdb).Send(planSSEEvent("evt-roundtrip", map[string]any{"planId": "p1"}))

	waitFor(t, "Redis SSE 事件抵达订阅者", func() bool { return len(em.events()) > 0 })
	got := em.events()
	if len(got) != 1 {
		t.Fatalf("收到 %d 帧, want 1", len(got))
	}
	if got[0].ID != "evt-roundtrip" {
		t.Fatalf("id = %q, want evt-roundtrip", got[0].ID)
	}
	if got[0].Kind != planSseTopicKind {
		t.Fatalf("kind = %q, want %q", got[0].Kind, planSseTopicKind)
	}
}

// TestRedisSsePublisherWireShape 钉住发布侧载荷：频道正确、是 JSON 对象、
// 且 topic 字段先于 id（对齐原版「父类字段先行」的帧序）。
func TestRedisSsePublisherWireShape(t *testing.T) {
	rdb := testRedis(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub := rdb.Subscribe(ctx, sseRedisChannel)
	defer func() { _ = sub.Close() }()

	waitFor(t, "订阅就绪", func() bool { return subCount(rdb, sseRedisChannel) > 0 })

	NewRedisSsePublisher(rdb).Send(planSSEEvent("wire-1", nil))

	select {
	case msg := <-sub.Channel():
		if msg.Channel != sseRedisChannel {
			t.Fatalf("频道 = %q, want %q", msg.Channel, sseRedisChannel)
		}
		if !strings.HasPrefix(msg.Payload, "{") {
			t.Fatalf("载荷不是 JSON 对象: %q", msg.Payload)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(msg.Payload), &m); err != nil {
			t.Fatalf("载荷反序列化失败: %v", err)
		}
		if m["id"] != "wire-1" {
			t.Fatalf("id = %v, want wire-1", m["id"])
		}
		idxScope := strings.Index(msg.Payload, `"scope"`)
		idxID := strings.Index(msg.Payload, `"id"`)
		if idxScope < 0 || idxID < 0 || idxScope > idxID {
			t.Fatalf("字段顺序不符（scope 应在 id 之前）: %s", msg.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("未收到发布帧")
	}
}

// TestRedisSseListenerRejectsBadInput 钉住三档容错：频道不符忽略、
// 坏 JSON 忽略且不中断、正常帧照常扇出。
func TestRedisSseListenerRejectsBadInput(t *testing.T) {
	rdb := testRedis(t)
	mgr := NewSseManager()
	em := &fakeEmitter{userID: "u1"}
	mgr.RegisterEmitter("c1", em)
	mgr.AddEmitter("c1", planTopic(), em)

	l := NewRedisSseListener(rdb, mgr)
	defer l.Close()

	l.onMessage("some-other-channel", planEventJSON("wrong-channel"))
	l.onMessage(sseRedisChannel, "not-json")
	time.Sleep(300 * time.Millisecond) // 给异步扇出时间——若被误处理这里会看到帧
	if n := len(em.events()); n != 0 {
		t.Fatalf("坏输入不应扇出任何帧, got %d", n)
	}

	l.onMessage(sseRedisChannel, planEventJSON("good"))
	waitFor(t, "正常帧扇出", func() bool { return len(em.events()) == 1 })
}

// TestClusterEvictBroadcastRoundTrip 钉住跨实例驱逐：A 发布 → 订阅端 →
// 按前缀清掉自己那份缓存。
func TestClusterEvictBroadcastRoundTrip(t *testing.T) {
	rdb := testRedis(t)

	buildCachedCluster(t, "evict-b", "https://10.7.7.1:6443")

	p := NewClusterClientEvictPublisher(rdb)
	defer p.Close()

	waitFor(t, "驱逐频道订阅就绪", func() bool { return subCount(rdb, clusterEvictChannel) > 0 })

	p.Publish("evict-b")
	waitFor(t, "广播后本地缓存被驱逐", func() bool { return cluster.Cached("evict-b") == 0 })
}

// TestClusterEvictWireShape 钉住载荷形态：单键 {"clusterId":"..."}——
// 与原版 ObjectMapper.writeValueAsString(Map.of("clusterId", uid)) 逐字一致。
func TestClusterEvictWireShape(t *testing.T) {
	rdb := testRedis(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub := rdb.Subscribe(ctx, clusterEvictChannel)
	defer func() { _ = sub.Close() }()

	// publisher 必须先建：等待条件是「我的订阅 + 它的订阅」= 2，
	// 顺序反了就永远等不到（本轮实测踩过）。
	p := NewClusterClientEvictPublisher(rdb)
	defer p.Close()
	waitFor(t, "订阅就绪", func() bool { return subCount(rdb, clusterEvictChannel) > 1 })

	p.Publish("shape-1")

	select {
	case msg := <-sub.Channel():
		var m map[string]string
		if err := json.Unmarshal([]byte(msg.Payload), &m); err != nil {
			t.Fatalf("载荷反序列化失败: %v (%s)", err, msg.Payload)
		}
		if len(m) != 1 || m["clusterId"] != "shape-1" {
			t.Fatalf("载荷 = %v, want 单键 clusterId=shape-1", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("未收到驱逐广播")
	}
}

// TestClusterEvictOnMessageTolerance 钉住三档容错（对齐原版 onMessage 分支）。
func TestClusterEvictOnMessageTolerance(t *testing.T) {
	rdb := testRedis(t)
	buildCachedCluster(t, "tolerant", "https://10.6.6.1:6443")

	p := NewClusterClientEvictPublisher(rdb)
	defer p.Close()

	p.onMessage("not-json")         // 坏 JSON ⇒ 忽略
	p.onMessage(`{"other":"x"}`)    // 缺 clusterId ⇒ 忽略
	p.onMessage(`{"clusterId":""}`) // 空 clusterId ⇒ 忽略
	if cluster.Cached("tolerant") == 0 {
		t.Fatal("坏消息不应驱逐任何缓存")
	}

	p.onMessage(`{"clusterId":"tolerant"}`) // 正常 ⇒ 驱逐
	if cluster.Cached("tolerant") != 0 {
		t.Fatal("正常消息应驱逐该集群缓存")
	}
}

// TestRedisCacheGating 钉住配置门控（对齐原版 @ConditionalOnProperty）。
func TestRedisCacheGating(t *testing.T) {
	cases := []struct {
		name string
		cfg  *config.Config
		want bool
	}{
		{"redis", &config.Config{CacheProvider: "redis"}, true},
		{"大小写不敏感", &config.Config{CacheProvider: "REDIS"}, true},
		{"caffeine 默认", &config.Config{CacheProvider: "caffeine"}, false},
		{"nil 配置", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isRedisCache(c.cfg); got != c.want {
				t.Fatalf("isRedisCache = %v, want %v", got, c.want)
			}
		})
	}
}

// TestNewRedisClientShape 钉住 standalone 构造与 sentinel 显式报错
// （不静默按 standalone 连——那会把配置意图吞掉）。
func TestNewRedisClientShape(t *testing.T) {
	if _, err := newRedisClient(&config.Config{RedisMode: "sentinel"}); err == nil {
		t.Fatal("sentinel 模式应显式报错")
	}
	rdb, err := newRedisClient(&config.Config{CacheProvider: "redis", RedisNodes: []string{"127.0.0.1:16379"}})
	if err != nil {
		t.Fatalf("standalone 构造失败: %v", err)
	}
	defer func() { _ = rdb.Close() }()
	if rdb.Options().Addr != "127.0.0.1:16379" {
		t.Fatalf("addr = %q", rdb.Options().Addr)
	}
}
