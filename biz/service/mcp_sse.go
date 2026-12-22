package service

// McpResourceSubscriptionSseController 的实现。
//
// 对应原实现的 cn.kuboard.mcp.resource.McpResourceSubscriptionSseController：
//
//	subscribeSse  GET /mcp-subscriptions/{subscriptionId}
//
// ⚠️ **响应形态**：
//   - 订阅 id 非法 / 当前用户不是订阅的 owner ⇒ 403 +
//     {"error":"forbidden","reason":"not owner of subscriptionId","subscriptionId":"…"}
//     （普通 Map，**没有 KuboardResponse 信封**；由
//     McpSubscriptionExceptionHandler 渲染）
//   - 合法 ⇒ text/event-stream 流，先推一条 id=subscriptionId / event=connected
//     的事件，之后按需推送资源变更事件，25s 一次心跳注释。
//
// ⚠️ **部署形态说明**：本仓的契约闸（pkg/middleware/contract.go）对
// /mcp-subscriptions/* 在**无凭据**时先回 401 JSON-RPC 错误（对齐原
// McpAuthenticationFilter 的未认证分支）；带凭据的请求会走到本 handler，
// 由本 handler 自己做同一套 AK.SK 认证（JWT ⇒ 401 "Authentication failed"）。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"

	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func init() {
	Register("McpResourceSubscriptionSseController.subscribeSse", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mcpSubscribeSse(ctx, c, req)
	})
}

// mcpSubscriptionIDPattern 对齐原 SUBSCRIPTION_ID_PATTERN = ^[a-zA-Z0-9_-]{1,128}$。
var mcpSubscriptionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

const (
	mcpSseHeartbeatPeriod  = 25 * time.Second
	mcpSseInvalidSubIDText = "<invalid-subscription-id>"
)

// mcpSSESubscription 是一条订阅的登记信息。
type mcpSSESubscription struct {
	ownerUserID string
	createdAt   time.Time
	// uri 是订阅时声明的资源前缀（resources/subscribe 的 uri 参数），
	// 广播按原版 matchesUri（相等或 pushUri 以 subUri+"/" 前缀）过滤。
	uri string
	// 单实例的有界推送队列。注销时只关闭 done，不与广播方争用 push。
	push chan string
	done chan struct{}
}

// Redis 模式以共享登记为准，单机模式使用本地登记和推送通道。
var mcpSSERegistry = struct {
	sync.RWMutex
	items map[string]*mcpSSESubscription
}{items: map[string]*mcpSSESubscription{}}

func deleteLocalMCPSubscription(id string) {
	if sub := mcpSSERegistry.items[id]; sub != nil && sub.done != nil {
		close(sub.done)
	}
	delete(mcpSSERegistry.items, id)
}

func unregisterMcpSubscription(id string) {
	if rdb := runtimeRedis.Load(); rdb != nil {
		sub, err := sharedSubscription(rdb, id)
		if err == nil && sub != nil {
			err = unregisterSharedSubscription(rdb, id, sub.ownerUserID, "")
		}
		if err != nil {
			logx.Warn("MCP 注销订阅失败", "err", err)
		}
		return
	}
	mcpSSERegistry.Lock()
	defer mcpSSERegistry.Unlock()
	deleteLocalMCPSubscription(id)
}

func mcpUnsubscribe(owner, uri string) error {
	if rdb := runtimeRedis.Load(); rdb != nil {
		return unregisterSharedSubscription(rdb, "", owner, uri)
	}
	mcpSSERegistry.Lock()
	defer mcpSSERegistry.Unlock()
	for id, sub := range mcpSSERegistry.items {
		if sub.ownerUserID == owner && sub.uri == uri {
			deleteLocalMCPSubscription(id)
		}
	}
	return nil
}

func mcpSubscription(id string) (*mcpSSESubscription, error) {
	if rdb := runtimeRedis.Load(); rdb != nil {
		return sharedSubscription(rdb, id)
	}
	mcpSSERegistry.RLock()
	defer mcpSSERegistry.RUnlock()
	return mcpSSERegistry.items[id], nil
}

func (s *mcpSSESubscription) ownedBy(userID string) bool {
	return s != nil && userID != "" && s.ownerUserID == userID && time.Since(s.createdAt) < mcpSseSubscriptionTTL
}

func mcpSSEIsOwner(id, userID string) bool {
	sub, err := mcpSubscription(id)
	return err == nil && sub.ownedBy(userID)
}

// mcpSseForbidden 渲染原 McpSubscriptionExceptionHandler 的 403 响应。
func mcpSseForbidden(c *app.RequestContext, subscriptionID string) {
	body := newOrderedMap().
		Put("error", "forbidden").
		Put("reason", "not owner of subscriptionId").
		Put("subscriptionId", subscriptionID)
	c.JSON(http.StatusForbidden, body)
}

// mcpSubscribeSse 实现 GET /mcp-subscriptions/{subscriptionId}。
func (s *Services) mcpSubscribeSse(ctx context.Context, c *app.RequestContext, req any) {
	// ⚠️ 原版的 McpAuthenticationFilter 覆盖 /mcp **与** /mcp-subscriptions：
	// 只认 API Key（<AK>.<SK>），JWT 一律 401 "Authentication failed"。
	// 契约闸只在**无凭据**时先回 401；带凭据的请求落到这里 ⇒ 补上同一套认证。
	mcu, rateKey, err := s.authenticateMCP(c)
	if err != nil {
		mcpAuthFailed(c)
		return
	}
	// ---- 限流（原 RateLimitFilter 覆盖 /mcp-subscriptions，同一计数口径）----
	if s.mcpRateLimited(c, rateKey) {
		return
	}

	r, ok := req.(*mcp.McpResourceSubscriptionSseControllerSubscribeSseReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if !mcpSubscriptionIDPattern.MatchString(r.SubscriptionId) {
		mcpSseForbidden(c, mcpSseInvalidSubIDText)
		return
	}
	// ISSUE-010：AK.SK 认证不注入 auth context ⇒ 从 authenticateMCP 返回值取 owner
	//（e2e R19 实测：AK.SK 路径 context user 为空 ⇒ 非 owner 403）
	if mcu == nil || mcu.ID == "" {
		if u := auth.FromContext(ctx); u != nil {
			mcu = u
		}
	}
	id := r.SubscriptionId
	sub, err := mcpSubscription(id)
	if err != nil {
		response.Fail(c, http.StatusServiceUnavailable, "MCP 订阅暂时不可用")
		return
	}
	if mcu == nil || !sub.ownedBy(mcu.ID) {
		mcpSseForbidden(c, id)
		return
	}
	var remote <-chan *redis.Message
	var closeFeed func()
	if rdb := runtimeRedis.Load(); rdb != nil {
		ps, err := openSharedSubscription(rdb, id, sub.uri)
		if err != nil {
			response.Fail(c, http.StatusServiceUnavailable, "MCP 事件连接暂时不可用")
			return
		}
		// 订阅与建流之间可能发生了注销。先建立监听再复核，避免漏掉关闭消息。
		if !mcpSSEIsOwner(id, mcu.ID) {
			_ = ps.Close()
			mcpSseForbidden(c, id)
			return
		}
		remote = ps.Channel()
		closeFeed = func() { _ = ps.Close() }
	} else {
		closeFeed = func() { unregisterMcpSubscription(id) }
	}
	owner := mcu.ID

	// ---- 建立 SSE 流 ----
	pr, pw := io.Pipe()
	h := &c.Response.Header
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	c.Response.SetBodyStream(pr, -1)

	// ⚠️ 必须脱离 handler ctx（P1，2026-12-07 审计）：
	//
	//	middleware.Timeout 用 defer cancel()，而 hertz 的响应写出（body stream
	//	消费）发生在整条链返回之后。handler 设好流、起 goroutine 后立即返回
	//	⇒ 链回卷即 cancel ⇒ 下面的 select 立刻命中 ctx.Done() ⇒ 客户端只拿到
	//	一条 connected 事件就 EOF，resources/updated 永不送达。
	//
	// 因此这里用 context.WithoutCancel：生命周期由 pw 写失败（客户端断连）
	// 与订阅到期计时器承担（两者都不受 ctx 影响）。
	sseCtx := context.WithoutCancel(ctx)
	async.GoSafe(func() {
		defer func() {
			_ = pw.Close()
			closeFeed()
		}()
		// 初始事件
		initMsg := fmt.Sprintf(`{"type":"connected","subscriptionId":%s}`, mcpSseJSONString(id))
		if _, err := fmt.Fprintf(pw, "id:%s\nevent:connected\ndata:%s\n\n", id, initMsg); err != nil {
			return
		}
		ticker := time.NewTicker(mcpSseHeartbeatPeriod)
		defer ticker.Stop()
		timeout := time.NewTimer(time.Until(sub.createdAt.Add(mcpSseSubscriptionTTL)))
		defer timeout.Stop()
		for {
			var data string
			select {
			case <-sseCtx.Done():
				// WithoutCancel 下永不触发；保留是为了将来若改回可取消 ctx 时行为明确。
				return
			case <-timeout.C:
				return
			case <-sub.done:
				return
			case <-ticker.C:
				if remote != nil && !mcpSSEIsOwner(id, owner) {
					return
				}
				if _, err := fmt.Fprint(pw, ":heartbeat\n\n"); err != nil {
					return
				}
				continue
			case msg := <-remote:
				if msg == nil || msg.Payload == "" {
					return
				}
				data = msg.Payload
			case data = <-sub.push:
			}
			if _, err := fmt.Fprintf(pw, "id:%s\nevent:resources/updated\ndata:%s\n\n", id, data); err != nil {
				return
			}
		}
	})
}

// mcpSseMatchesURI 对齐原版 McpResourceSubscriptionManager.matchesUri（:217-223）：
// 相等，或 pushUri 以 subUri+"/" 为前缀；任一为空 ⇒ 不匹配。
func mcpSseMatchesURI(pushURI, subURI string) bool {
	if pushURI == "" || subURI == "" {
		return false
	}
	return pushURI == subURI || strings.HasPrefix(pushURI, subURI+"/")
}

// McpBroadcastResourceChange 对齐原版 broadcastResourceChangeLocal
// Redis 模式由订阅连接接收广播，本地模式直接进入订阅队列。
// 事件 JSON = {uri, type, object?}（LinkedHashMap 序 ⇒ 用 orderedmap 保序），
// 只推给 matchesUri 命中的订阅；通道缓冲满 ⇒ 丢弃本次（突发合并，见 struct 注释）。
func McpBroadcastResourceChange(uri, typ string, object json.RawMessage) {
	if uri == "" {
		return
	}
	ev := newOrderedMap().Put("uri", uri).Put("type", typ)
	if len(object) > 0 && json.Valid(object) {
		ev = ev.Put("object", object)
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	if rdb := runtimeRedis.Load(); rdb != nil {
		publishSharedResource(rdb, uri, data)
		return
	}
	mcpSSERegistry.RLock()
	defer mcpSSERegistry.RUnlock()
	for _, e := range mcpSSERegistry.items {
		if !mcpSseMatchesURI(uri, e.uri) {
			continue
		}
		select {
		case e.push <- string(data):
		default:
		}
	}
}

// mcpSseJSONString 把字符串转成 JSON 字符串字面量。
func mcpSseJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// MCP 资源订阅配额/TTL（对齐原 McpResourceSubscriptionManager：
// DEFAULT_QUOTA=100/user、TTL 30min）。
const (
	mcpSseSubscriptionQuota = 100
	mcpSseSubscriptionTTL   = 30 * time.Minute
)

// mcpRegisterSubscription 带配额与 TTL 清扫的订阅登记（ISSUE-010 resources/subscribe
// 入口用）：先惰性清扫过期条目，再按 owner 统计活跃数，≥ 配额 ⇒ false。
//
// M8：配额读 ConfigMcp.maxSubscriptionsPerUser（原版
// McpServerAutoConfiguration.java:223 把配置灌进 manager）——此前硬编码
// 常量 ⇒ 运维改配置无效。经 Current() 取服务（避开对 mcp.go 的并发编辑）；
// 服务未就绪时回落常量 100（原版字段默认值）。显式配 0 ⇒ 恒拒（原版同）。
func mcpRegisterSubscription(subscriptionID, ownerUserID, uri string) bool {
	ok, err := mcpCreateSubscription(subscriptionID, ownerUserID, uri)
	return err == nil && ok
}

func mcpCreateSubscription(subscriptionID, ownerUserID, uri string) (bool, error) {
	quota := mcpSseSubscriptionQuota
	if svc := Current(); svc != nil && svc.Conf != nil {
		quota = svc.Conf.LoadMcp().MaxSubscriptionsPerUser
	}
	if rdb := runtimeRedis.Load(); rdb != nil {
		return registerSharedSubscription(rdb, subscriptionID, ownerUserID, uri, quota)
	}
	mcpSSERegistry.Lock()
	defer mcpSSERegistry.Unlock()
	now := time.Now()
	for id, e := range mcpSSERegistry.items {
		if now.Sub(e.createdAt) >= mcpSseSubscriptionTTL {
			deleteLocalMCPSubscription(id)
		}
	}
	count := 0
	for _, e := range mcpSSERegistry.items {
		if e.ownerUserID == ownerUserID {
			count++
		}
	}
	if count >= quota {
		return false, nil
	}
	mcpSSERegistry.items[subscriptionID] = &mcpSSESubscription{
		ownerUserID: ownerUserID, createdAt: now, uri: uri,
		push: make(chan string, 16), done: make(chan struct{}),
	}
	return true, nil
}
