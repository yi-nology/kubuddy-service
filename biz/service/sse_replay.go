package service

// SSE 断点续传的历史与序号分配（issue #28）。
//
// 背景（issue 原文）：平台订阅 kubuddy 的变更计划事件时，链路中断（网络抖动、
// 滚动更新、实例切换）后重连 ⇒ **中断窗口内的事件永久丢失**，且无任何信号
// 告知平台「你缺了数据」⇒ 平台侧状态可能长期错位。
//
// 三件事的归属（本文件的分工）：
//
//	① 序号（seq）—— **发布侧**分配（publisher），不是路由侧（manager）。
//	   原因：Redis 模式下同一条事件会被广播到**所有**实例的 manager，
//	   若在 manager 侧分配 ⇒ 各实例各编一份号 ⇒ seq 跨实例重复 ⇒ 续传游标失效。
//	   发布侧分配（Redis 用 INCR）⇒ 全局单调唯一。
//	② 历史（回放缓冲）—— 与序号同侧：memory 模式在进程内，Redis 模式在
//	   Redis List（跨实例共享）⇒ 重连到**另一个**实例也能补发。
//	③ 回放语义（缺口判定）—— 由历史侧给出，消费侧只看状态帧。
//
// 序号语义对齐 MCP 工具面已有的 planEventLogReplay(planID, sinceSeq)
// （issue #28 需求 2 的下限口径）：游标 = 「已收到的最大 seq」，补发 seq > 游标。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"sync"

	"github.com/redis/go-redis/v9"

	"github.com/oekit/logx"
)

// defaultSseReplayBuffer 是每个 topic 保留的历史事件条数（有界）。
//
// 为什么有界：无界缓冲 = 无界内存/无界 Redis ⇒ 不可接受。溢出时滚掉最老的，
// 并在补发状态帧里**显式告知缺口区间**（truncated=true + missingFrom/To）。
const defaultSseReplayBuffer = 512

// SseReplaySource 是「按 topic + 游标回放历史事件」的能力面。
//
// 由 publisher 实现（memory / Redis 各一）：历史与序号同源 ⇒ 回放出来的
// 事件和实时事件用的是同一套 seq 体系。
type SseReplaySource interface {
	// Replay 返回 topic 上 seq > sinceSeq 的历史事件（按 seq 升序）与缺口状态。
	//
	// events 为空 + status.Truncated=true ⇒ 游标之后的事件已全部滚出缓冲。
	Replay(topic string, sinceSeq int64) ([]SseEvent, SseReplayStatus)
}

// newSseEventID 生成事件的全局唯一标识（16 字节随机数的 hex）。
//
// 跨实例唯一性靠随机数而非实例前缀 ⇒ 实例标识泄露不进事件载荷。
func newSseEventID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand.Read 自 Go 1.24 起不会失败（内部 panic）；
		// 这里仍处理 err ⇒ 兜底返回空串（eventId 字段 omitempty ⇒ 不进帧）。
		logx.Error("SSE 事件 ID 生成失败", "err", err)
		return ""
	}
	return hex.EncodeToString(b[:])
}

// sseTopicHistory 是单 topic 的历史与序号状态（memory 模式）。
type sseTopicHistory struct {
	seq    int64
	events []SseEvent
}

// memorySseHistory 是进程内历史实现（memory 通道）。
//
// 生命周期与进程一致 ⇒ **多副本部署下每个副本只有自己那份历史**
// ⇒ 客户端重连到另一个副本时补不到事件（issue #28 需求 5 的约束声明）。
// 需要跨副本补发 ⇒ 必须走 Redis 模式（历史在 Redis List）。
type memorySseHistory struct {
	mu     sync.Mutex
	cap    int
	topics map[string]*sseTopicHistory
}

// newMemorySseHistory 构造进程内历史（capacity ≤ 0 ⇒ 不保留历史）。
func newMemorySseHistory(capacity int) *memorySseHistory {
	return &memorySseHistory{
		cap:    capacity,
		topics: map[string]*sseTopicHistory{},
	}
}

// prepare 分配序号、填全局唯一 ID、并把事件追加进历史。
//
// 序号分配与入历史在**同一把锁**内 ⇒ seq 与历史位置一一对应（不会出现
// 「seq=5 的事件不在历史里」这种撕裂）。
func (h *memorySseHistory) prepare(topic string, e SseEvent) SseEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.topics[topic]
	if st == nil {
		st = &sseTopicHistory{}
		h.topics[topic] = st
	}
	st.seq++
	e.Seq = st.seq
	if e.EventID == "" {
		e.EventID = newSseEventID()
	}
	if h.cap > 0 {
		st.events = append(st.events, e)
		if len(st.events) > h.cap {
			st.events = st.events[len(st.events)-h.cap:]
		}
	}
	return e
}

// replay 返回 topic 上 seq > sinceSeq 的事件与缺口状态。
func (h *memorySseHistory) replay(topic string, sinceSeq int64) ([]SseEvent, SseReplayStatus) {
	h.mu.Lock()
	defer h.mu.Unlock()
	status := SseReplayStatus{
		Type:     sseReplayStatusType,
		Topic:    topic,
		SinceSeq: sinceSeq,
	}
	st := h.topics[topic]
	if st == nil {
		return nil, status
	}
	status.LatestSeq = st.seq

	events := make([]SseEvent, 0, len(st.events))
	for _, e := range st.events {
		if e.Seq > sinceSeq {
			events = append(events, e)
		}
	}
	if len(events) > 0 {
		status.Replayed = len(events)
		status.FromSeq = events[0].Seq
		status.ToSeq = events[len(events)-1].Seq
	}
	sseReplayGap(&status, sinceSeq, st.seq, oldestSeq(st.events))
	return events, status
}

// oldestSeq 取历史里最老事件的 seq（空历史 ⇒ 0）。
func oldestSeq(events []SseEvent) int64 {
	if len(events) == 0 {
		return 0
	}
	return events[0].Seq
}

// sseQueryInt64 读取 URL query 里的整型参数（不存在或非法 ⇒ 0）。
func sseQueryInt64(r *http.Request, key string) int64 {
	if r == nil {
		return 0
	}
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// sseSubscribeSinceSeq 取本次订阅的续传游标。
//
// 优先取指令里的 sinceSeq（显式携带，指针形态 ⇒ 能区分「未携带」与
// 「显式携带 0」）；未携带时退回握手 query 的 lastSeq（⇒ 客户端只需在
// 重连 URL 上带一次 lastSeq，不必改订阅指令）。
func sseSubscribeSinceSeq(cmd SseChannelCommand, conn *sseConn) (int64, bool) {
	if cmd.SinceSeq != nil {
		return *cmd.SinceSeq, true
	}
	if conn != nil && conn.lastSeq > 0 {
		return conn.lastSeq, true
	}
	return 0, false
}

// sseReplayTopics 为每个 topic 补发 seq > sinceSeq 的历史事件（issue #28）。
//
// 顺序保证（三段）：
//
//	① 先入订阅表再补发（调用方负责）⇒ 补发窗口内到达的新事件也会被路由
//	   到本连接（进 pending）⇒ 不漏；
//	② 补发期间实时事件只进 pending，补发结束后才冲刷 ⇒ 历史帧严格在实时帧之前；
//	③ 每帧按 topic 的已发水位去重 ⇒ 补发与实时重叠的那一条不会双发。
//
// owner 过滤：只补发属主自己的事件（与实时路由同款语义）——非属主补了也收不到。
func (s *Services) sseReplayTopics(conn *sseConn, topics []SseTopicName, sinceSeq int64) {
	if s == nil || s.sseReplay == nil || conn == nil {
		return
	}
	conn.beginReplay()
	defer conn.endReplay()
	for _, topic := range topics {
		name := sseTopicNameOf(topic)
		events, status := s.sseReplay.Replay(name, sinceSeq)
		filtered := make([]SseEvent, 0, len(events))
		for _, e := range events {
			if owner := sseEventOwner(e.Data); owner != "" && owner != conn.userID {
				continue
			}
			filtered = append(filtered, e)
		}
		status.Replayed = len(filtered)
		conn.flushReplayTopic(status, filtered)
	}
}

// sseReplayGap 判定缺口并写入 status。
//
// 判据：缓冲最老事件的 seq > sinceSeq+1 ⇒ [sinceSeq+1, oldest-1] 这段
// 已经滚出缓冲 ⇒ 有缺口。
//
// ⚠️ sinceSeq=0（客户端从未收过任何事件）时同样按此判据算缺口：若缓冲
// 最老 seq > 1，说明开头的几条确实没给出去 ⇒ 报缺口是对的（消费侧据此
// 触发全量快照对齐，而不是以为「从 1 开始全拿到了」）。
func sseReplayGap(status *SseReplayStatus, sinceSeq, latestSeq, oldest int64) {
	if oldest > 0 {
		if sinceSeq+1 < oldest {
			status.Truncated = true
			status.MissingFrom = sinceSeq + 1
			status.MissingTo = oldest - 1
		}
		return
	}
	// 历史为空：游标之后的事件全部滚出（或本就没有）。
	if sinceSeq > 0 && sinceSeq < latestSeq {
		status.Truncated = true
		status.MissingFrom = sinceSeq + 1
		status.MissingTo = latestSeq
	}
}

// redisSseSeqKey 是 topic 的序号计数器 key（Redis INCR ⇒ 跨实例全局单调）。
func redisSseSeqKey(topic string) string {
	return "kuboard:sse:seq:" + topic
}

// redisSseHistoryKey 是 topic 的历史 List key（RPUSH + LTRIM ⇒ 有界）。
func redisSseHistoryKey(topic string) string {
	return "kuboard:sse:history:" + topic
}

// redisSseHistory 是 Redis 模式的历史实现（跨实例共享）。
//
// seq 用 INCR（全局单调，跨实例唯一）；历史用 List（RPUSH 追加、LTRIM 截断
// 保留最近 cap 条）⇒ 重连到**任意**实例都能补发同一份历史。
type redisSseHistory struct {
	rdb *redis.Client
	cap int
}

// newRedisSseHistory 构造 Redis 历史实现。
func newRedisSseHistory(rdb *redis.Client, capacity int) *redisSseHistory {
	return &redisSseHistory{rdb: rdb, cap: capacity}
}

// prepare 分配序号（INCR）、填全局唯一 ID、写入历史 List。
//
// ⚠️ Redis 故障时的降级口径：INCR 失败 ⇒ **不分配 seq**（保持 0）⇒ 事件
// 仍照常发布，但这一帧没有续传游标 ⇒ 消费侧据此知道该通道不可续传
// （而不是拿一个错误的序号当真）。失败必告警（不静默）。
func (r *redisSseHistory) prepare(topic string, e SseEvent) SseEvent {
	if r == nil || r.rdb == nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), redisCmdTimeout)
	defer cancel()

	seq, err := r.rdb.Incr(ctx, redisSseSeqKey(topic)).Result()
	if err != nil {
		logx.Warn("Redis SSE 序号分配失败，该帧不带 seq（不可续传）", "topic", topic, "err", err)
		return e
	}
	e.Seq = seq
	if e.EventID == "" {
		e.EventID = newSseEventID()
	}
	if r.cap <= 0 {
		return e
	}
	buf, err := json.Marshal(e)
	if err != nil {
		logx.Warn("Redis SSE 事件序列化失败，未入历史", "id", e.EventID, "err", err)
		return e
	}
	pipe := r.rdb.Pipeline()
	pipe.RPush(ctx, redisSseHistoryKey(topic), buf)
	pipe.LTrim(ctx, redisSseHistoryKey(topic), int64(-r.cap), -1)
	if _, err := pipe.Exec(ctx); err != nil {
		logx.Warn("Redis SSE 事件入历史失败", "id", e.EventID, "err", err)
	}
	return e
}

// replay 从 Redis List 取回历史并判定缺口。
func (r *redisSseHistory) replay(topic string, sinceSeq int64) ([]SseEvent, SseReplayStatus) {
	status := SseReplayStatus{
		Type:     sseReplayStatusType,
		Topic:    topic,
		SinceSeq: sinceSeq,
	}
	if r == nil || r.rdb == nil {
		return nil, status
	}
	ctx, cancel := context.WithTimeout(context.Background(), redisCmdTimeout)
	defer cancel()

	items, err := r.rdb.LRange(ctx, redisSseHistoryKey(topic), 0, -1).Result()
	if err != nil {
		logx.Warn("Redis SSE 历史读取失败，无法补发", "topic", topic, "err", err)
		return nil, status
	}
	events := make([]SseEvent, 0, len(items))
	for _, item := range items {
		var e SseEvent
		if err := json.Unmarshal([]byte(item), &e); err != nil {
			// 一条坏记录不能拖垮整次补发 ⇒ 跳过并继续。
			continue
		}
		if e.Seq > sinceSeq {
			events = append(events, e)
		}
	}
	// List 的顺序是追加序（= seq 序），但排序一次更稳（不依赖写入端保证）。
	sort.SliceStable(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })

	if latest, err := r.rdb.Get(ctx, redisSseSeqKey(topic)).Int64(); err == nil {
		status.LatestSeq = latest
	} else if len(events) > 0 {
		status.LatestSeq = events[len(events)-1].Seq
	}
	if len(events) > 0 {
		status.Replayed = len(events)
		status.FromSeq = events[0].Seq
		status.ToSeq = events[len(events)-1].Seq
	}
	sseReplayGap(&status, sinceSeq, status.LatestSeq, oldestSeq(events))
	return events, status
}
