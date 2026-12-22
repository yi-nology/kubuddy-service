package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"
)

const (
	helmSessionTTL    = time.Hour
	helmSessionLimit  = 1024
	helmEventLimit    = 2048
	helmSessionPrefix = "kubuddy:helm:session:"
)

// 执行上下文只留在执行实例。其他副本只需要操作目标、事件历史和终态。
type helmSession struct {
	sessionID, userID, clusterID, release, namespace, action string
	createdAt                                                time.Time
	ctx                                                      context.Context
	cancel                                                   context.CancelFunc
	shared                                                   *redis.Client

	mu       sync.Mutex
	events   []*helmEvent
	total    int
	terminal string
}

type helmSessionRegistry struct {
	mu       sync.Mutex
	sessions map[string]*helmSession
}

var helmSessions = &helmSessionRegistry{sessions: map[string]*helmSession{}}

func (r *helmSessionRegistry) create(userID, clusterID, release, namespace, action string) *helmSession {
	s := &helmSession{
		sessionID: helmShortUID(), userID: userID, clusterID: clusterID, release: release,
		namespace: namespace, action: action, createdAt: time.Now(), shared: runtimeRedis.Load(),
	}
	s.ctx, s.cancel = context.WithTimeout(context.Background(), helmSessionTTL)
	r.mu.Lock()
	r.sweepLocked(s.createdAt, helmSessionLimit-1)
	if len(r.sessions) >= helmSessionLimit {
		r.mu.Unlock()
		s.cancel()
		return nil
	}
	r.sessions[s.sessionID] = s
	r.mu.Unlock()
	if s.shared != nil {
		if err := s.createShared(); err != nil {
			logx.Warn("Helm 会话登记失败", "err", err)
			r.invalidate(s.sessionID)
			return nil
		}
		async.GoSafe(s.watchCancellation)
	}
	return s
}

// 优先回收过期项，达到容量时仅淘汰已经完成的会话，避免中断仍在执行的操作。
func (r *helmSessionRegistry) sweepLocked(now time.Time, limit int) {
	var oldest *helmSession
	for id, s := range r.sessions {
		if now.Sub(s.createdAt) >= helmSessionTTL {
			delete(r.sessions, id)
			s.cancelContext()
			continue
		}
		if len(r.sessions) > limit && (oldest == nil || s.createdAt.Before(oldest.createdAt)) {
			s.mu.Lock()
			done := s.terminal != ""
			s.mu.Unlock()
			if done {
				oldest = s
			}
		}
	}
	if len(r.sessions) > limit && oldest != nil {
		delete(r.sessions, oldest.sessionID)
		oldest.cancelContext()
	}
}

func (r *helmSessionRegistry) local(id string) *helmSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	if s != nil && time.Since(s.createdAt) >= helmSessionTTL {
		delete(r.sessions, id)
		s.cancelContext()
		return nil
	}
	return s
}

func (r *helmSessionRegistry) lookup(id string) *helmSession {
	if s := r.local(id); s != nil {
		return s
	}
	if rdb := runtimeRedis.Load(); rdb != nil {
		return lookupSharedHelmSession(rdb, id)
	}
	return nil
}

func (s *helmSession) matches(userID, clusterID, namespace, name string) bool {
	return s != nil && s.userID == userID && s.clusterID == clusterID && s.namespace == namespace && s.release == name
}

func (r *helmSessionRegistry) invalidate(id string) {
	r.mu.Lock()
	s := r.sessions[id]
	delete(r.sessions, id)
	r.mu.Unlock()
	if s != nil {
		s.cancelContext()
	}
}

func (s *helmSession) cancelContext() {
	if s.cancel != nil {
		s.cancel()
	}
}

// 仅工作池拒绝的会话需要从共享存储删除。已受理的会话保留终态，允许跨副本重连。
func (r *helmSessionRegistry) reject(s *helmSession) {
	r.invalidate(s.sessionID)
	if s.shared != nil {
		ctx, cancel := runtimeRedisContext()
		defer cancel()
		if err := s.shared.Del(ctx, helmSessionPrefix+s.sessionID).Err(); err != nil {
			logx.Warn("Helm 清理未受理会话失败", "err", err)
		}
	}
}

func (r *helmSessionRegistry) push(id string, ev *helmEvent) {
	if s := r.local(id); s != nil {
		if _, err := s.appendEvent(ev); err != nil {
			logx.Warn("Helm 事件写入失败", "err", err)
		}
	}
}

// 返回已有终态，空串表示本次写入成功。正常收尾、失败和取消共用同一处竞争判定。
func (s *helmSession) appendEvent(ev *helmEvent) (string, error) {
	if s.shared != nil {
		prior, err := s.appendShared(ev)
		if err == nil {
			switch {
			case prior != "":
				s.markTerminal(prior)
			case ev.Terminated:
				s.markTerminal(ev.Type)
			}
		}
		return prior, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal != "" {
		return s.terminal, nil
	}
	if len(s.events) == helmEventLimit {
		s.events[0] = nil
		s.events = s.events[1:]
	}
	s.events = append(s.events, ev)
	s.total++
	if ev.Terminated {
		s.terminal = ev.Type
	}
	return "", nil
}

func (s *helmSession) markTerminal(status string) {
	s.mu.Lock()
	s.terminal = status
	s.mu.Unlock()
	if status == "CANCELED" {
		s.cancelContext()
	}
}

// cursor 是绝对序号，历史窗口滚动后也不会使在线订阅者重复收到旧事件。
func (s *helmSession) eventsSince(cursor int) ([]*helmEvent, int, error) {
	if s.shared != nil {
		return s.sharedEventsSince(cursor)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	first := max(0, len(s.events)-(s.total-cursor))
	first = min(first, len(s.events))
	return append([]*helmEvent(nil), s.events[first:]...), s.total, nil
}

func (s *helmSession) history() []*helmEvent {
	events, _, _ := s.eventsSince(0)
	return events
}

type sharedHelmSession struct {
	UserID, ClusterID, Release, Namespace, Action string
	CreatedAt                                     time.Time
}

// 一个会话的元信息、事件和终态放在同一个带 TTL 的 Hash 中。
// 追加事件不会续期，客户端断连或执行进程退出后也能自动回收。
var createHelmHash = redis.NewScript(`
if redis.call("EXISTS",KEYS[1]) ~= 0 then return 0 end
redis.call("HSET", KEYS[1], "meta", ARGV[1], "terminal", "", "total", 0)
redis.call("PEXPIRE", KEYS[1], ARGV[2])
return 1
`)

func (s *helmSession) createShared() error {
	data, err := json.Marshal(sharedHelmSession{
		UserID: s.userID, ClusterID: s.clusterID, Release: s.release, Namespace: s.namespace,
		Action: s.action, CreatedAt: s.createdAt,
	})
	if err != nil {
		return err
	}
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	n, err := createHelmHash.Run(ctx, s.shared, []string{helmSessionPrefix + s.sessionID}, data, helmSessionTTL.Milliseconds()).Int()
	if err == nil && n != 1 {
		return errors.New("Helm 会话 ID 已存在")
	}
	return err
}

func lookupSharedHelmSession(rdb *redis.Client, id string) *helmSession {
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	payload, err := rdb.HGet(ctx, helmSessionPrefix+id, "meta").Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			logx.Warn("Helm 读取会话失败", "err", err)
		}
		return nil
	}
	var meta sharedHelmSession
	if json.Unmarshal(payload, &meta) != nil {
		return nil
	}
	return &helmSession{
		sessionID: id, userID: meta.UserID, clusterID: meta.ClusterID, release: meta.Release,
		namespace: meta.Namespace, action: meta.Action, createdAt: meta.CreatedAt, shared: rdb,
	}
}

var appendHelmEvent = redis.NewScript(`
local terminal = redis.call("HGET",KEYS[1],"terminal")
if not terminal then return false end
if terminal ~= "" then return terminal end
local n = redis.call("HINCRBY",KEYS[1],"total",1)
redis.call("HSET",KEYS[1],n,ARGV[1])
local expired = n - tonumber(ARGV[3])
if expired > 0 then redis.call("HDEL",KEYS[1],expired) end
if ARGV[2] ~= "" then redis.call("HSET",KEYS[1],"terminal",ARGV[2]) end
return ""
`)

func (s *helmSession) appendShared(ev *helmEvent) (string, error) {
	data, err := json.Marshal(ev)
	if err != nil {
		return "", err
	}
	terminal := ""
	if ev.Terminated {
		terminal = ev.Type
	}
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	return appendHelmEvent.Run(ctx, s.shared, []string{helmSessionPrefix + s.sessionID}, data, terminal, helmEventLimit).Text()
}

var readHelmEvents = redis.NewScript(`
local total = tonumber(redis.call("HGET",KEYS[1],"total"))
if not total then return false end
local out = {total}
local first = math.max(tonumber(ARGV[1]),total-tonumber(ARGV[2])) + 1
for i=first,total do out[#out+1] = redis.call("HGET",KEYS[1],i) end
return out
`)

func (s *helmSession) sharedEventsSince(cursor int) ([]*helmEvent, int, error) {
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	result, err := readHelmEvents.Run(ctx, s.shared, []string{helmSessionPrefix + s.sessionID}, cursor, helmEventLimit).Slice()
	if err != nil {
		return nil, cursor, err
	}
	total, ok := result[0].(int64)
	if !ok {
		return nil, cursor, errors.New("无效的 Helm 事件位置")
	}
	out := make([]*helmEvent, 0, len(result)-1)
	for _, value := range result[1:] {
		var ev helmEvent
		payload, ok := value.(string)
		if !ok || json.Unmarshal([]byte(payload), &ev) != nil {
			return nil, cursor, errors.New("无效的 Helm 事件")
		}
		out = append(out, &ev)
	}
	return out, int(total), nil
}

// 取消标记随终态持久保存。执行实例短暂断开 Redis 后仍能补读，
// 不依赖一次性的 Pub/Sub 消息。只有实际执行操作的实例持有 cancel。
func (s *helmSession) watchCancellation() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			status, err := s.shared.HGet(ctx, helmSessionPrefix+s.sessionID, "terminal").Result()
			cancel()
			if errors.Is(err, redis.Nil) {
				// Redis 重启或淘汰会话不代表用户要求取消。继续执行，由操作本身的超时负责收尾。
				logx.Warn("Helm 会话记录已丢失，无法继续监听远程取消", "sessionId", s.sessionID)
				return
			}
			if err != nil || status == "" {
				continue
			}
			s.markTerminal(status)
			return
		}
	}
}
