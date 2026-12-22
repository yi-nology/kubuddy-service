package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/oekit/authx/uidgen"
	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/mcp"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// MCP 协议常量。
//
// ⚠ 协议版本 / 服务名 / 服务版本三个常量住在 **pkg/mcp**（协议包），不在这里。
// 机器可读工具清单（pkg/mcp/manifest.go，issue #26）要用同一组值 ⇒
// 单一真相，不各写一份（否则清单与运行时必然漂移）。
const (
	// mcpJSONRPCErrorDisabled 是 MCP 未启用时的错误码（对齐原 -32001）。
	mcpJSONRPCErrorDisabled = -32001
)

// mcpSession 是一个 MCP 会话。
type mcpSession struct {
	ID        string
	UserID    string
	Username  string
	CreatedAt time.Time
}

var (
	mcpSessionsMu sync.RWMutex
	mcpSessions   = map[string]*mcpSession{}
)

// MCP 会话与 clientInfo 的跨实例共享存储（KUBOARD_CACHE_PROVIDER=redis 时由 service.New 注入）。
//
// 多副本部署时 kube-proxy 会在副本间轮询：initialize 在副本 A 建的会话，后续 tools/list
// 可能落到副本 B ⇒ 无共享存储时必然 404 Session not found。Redis 模式把会话存在
// 「kubuddy:mcp:session:<id>」、clientInfo 存在「kubuddy:mcp:client:<userID>」，读写失败
// 回退进程内 map（与 SSE 通道的 fail-open 口径一致）。nil ⇒ 单实例/测试的进程内形态。
const (
	mcpRedisSessionPrefix = "kubuddy:mcp:session:"
	mcpRedisClientPrefix  = "kubuddy:mcp:client:"
	mcpRedisOpTimeout     = 2 * time.Second
)

var (
	mcpSharedRedisMu sync.RWMutex
	mcpSharedRedis   *redis.Client
)

// setMCPSharedRedis 注入（或清除）MCP 共享存储客户端。
func setMCPSharedRedis(rdb *redis.Client) {
	mcpSharedRedisMu.Lock()
	mcpSharedRedis = rdb
	mcpSharedRedisMu.Unlock()
}

func getMCPSharedRedis() *redis.Client {
	mcpSharedRedisMu.RLock()
	defer mcpSharedRedisMu.RUnlock()
	return mcpSharedRedis
}

// mcpStoreSession 登记会话：本地内存始终写入（Redis 故障时本实例仍可用），Redis 可用时同步写共享键。
func mcpStoreSession(sess *mcpSession) {
	mcpSessionsMu.Lock()
	mcpSessions[sess.ID] = sess
	mcpSessionsMu.Unlock()
	if rdb := getMCPSharedRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), mcpRedisOpTimeout)
		err := rdb.Set(ctx, mcpRedisSessionPrefix+sess.ID, sess.UserID, 0).Err()
		cancel()
		if err != nil {
			logx.Warn("MCP 会话共享存储写入失败（本实例内存仍可用）", "err", err)
		}
	}
}

// RegisterMCP 注册 MCP 端点。
//
// ⚠️ /mcp **不在** thrift IDL 里（原版是 Spring AI 单独注册的），
//
//	所以要在 router 的 customizedRegister 里挂上。
func (s *Services) RegisterMCP(c *app.RequestContext) {
	s.handleMCP(c)
}

// mcpVisibleTools 对齐原版 KuboardScopedToolCallbackProvider.getToolCallbacks
// 的已认证分支（:162-227），四道过滤按原顺序：
//
//  1. 白名单（toolsWhiteList 非空 ⇒ 只保留名单内的工具，:175）；
//  2. RBAC 裁剪（:178-197）：
//     - kuboard 作用域 ⇒ KubuddySkipRbac 或 evaluateKubuddyScopeAuthority
//     （构造 scopeType/group/resource/verb 的 ApiResource 求值）；
//     - cluster/namespace 作用域 ⇒ getAuthorizedClusterIdNamespace(...) 非空；
//  3. capability 门（:199-202）：capabilityGate != null && !isVisible(meta, null)
//     ⇒ continue——注意原版 isVisible 对 clusterId==null 恒放行（门 :26-27），
//     该过滤按原版语义在 list 侧**接上但不隐藏任何工具**，照抄；
//  4. 审批门（:204-217）：
//     - requireApprovalForAgentWrites=true（默认）⇒ 隐藏**写工具**（PlanOnlyTools）；
//     - =false ⇒ 隐藏 **plan 工具**、把写工具放出来。
//
// s 为门的宿主（nil ⇒ capabilityGate == null，跳过第 3 道，对应原版
// setCapabilityGate 未注入的形态）。
// ⚠️ 全量清单 = 对外 31 个 + plan-only 10 个 = 41 个：原版 allCallbacks 注册了
// 全部 41 个工具（v4.3.7.1 起 PlanToolRegistry 扩到 10 个），审批门关时写工具
// **会**出现在列表里 —— 只遍历 mcp.Tools 会漏。
//
// 机器可读的全量清单见 pkg/mcp/manifest.go（issue #26）：docs/mcp-tools.json
// 由运行时注册表现算，与 tools/list 逐字段一致。
func mcpVisibleTools(cfg *sysconf.ConfigMcp, authority *authz.Authority, s *Services) []*mcp.Tool {
	if cfg == nil {
		cfg = sysconf.DefaultMcp()
	}
	approvalGateOn := cfg.RequireApprovalForAgentWrites
	whiteList := cfg.ToolsWhiteList

	all := make([]mcp.Tool, 0, len(mcp.Tools)+len(mcp.PlanOnlyTools))
	all = append(all, mcp.Tools...)
	all = append(all, mcp.PlanOnlyTools...)

	out := make([]*mcp.Tool, 0, len(all))
	for i := range all {
		t := &all[i]
		if len(whiteList) > 0 && !mcpNameInList(whiteList, t.Name) {
			continue // 白名单过滤（原版 :175-176）
		}
		meta := t.Meta
		// 原版 scopeType 注解默认 kuboard（KuboardToolMeta.java:9）；
		// 本仓 33 个工具都显式声明了，空串只在数据缺失时出现 ⇒ 按默认值兜底。
		scope := authz.ScopeType(meta.ScopeType)
		if scope == "" {
			scope = authz.ScopeKubuddy
		}
		granted := false
		switch {
		case meta.KubuddySkipRbac:
			// plan 工具跳过 Kuboard 自身 RBAC（原版 kuboardSkipRbac 短路，:182）
			granted = true
		case scope == authz.ScopeKubuddy:
			// evaluateKubuddyScopeAuthority（原版 :376-388）
			granted = authority.Evaluate(&authz.ApiResource{
				ScopeType:  authz.ScopeKubuddy,
				Group:      meta.APIGroup,
				Resource:   meta.Resource,
				Verb:       authz.Verb(meta.Verb),
				Acceptable: true,
			})
		default:
			// getAuthorizedClusterIdNamespace（原版 :184-188）
			namespaced := scope == authz.ScopeNamespace
			authorized := authority.GetAuthorizedClusterIdNamespace(
				meta.APIGroup, meta.Resource, namespaced, authz.Verb(meta.Verb))
			granted = len(authorized) > 0
		}
		if !granted {
			continue // RBAC 裁剪（原版 :191-197）
		}
		if s != nil && !s.mcpCapabilityIsVisible(&t.Meta, "") {
			// capability 门（原版 :199-202，clusterId 恒 null ⇒ 按门语义放行；
			// 此处照接，保证过滤顺序与原版一致）
			logx.Debug("MCP 工具被 capability 门过滤", "tool", t.Name)
			continue
		}
		if approvalGateOn && t.PlanOnly {
			continue // 审批门开 ⇒ 写工具不进 tools/list（原版 :205-209）
		}
		if !approvalGateOn && mcp.IsPlanTool(t.Name) {
			continue // 审批门关 ⇒ plan 工具隐藏（原版 :213-217）
		}
		out = append(out, t)
	}
	return out
}

// mcpNameInList 判定工具名是否在白名单里（对照原版 Set.contains）。
func mcpNameInList(list []string, name string) bool {
	return slices.Contains(list, name)
}

// handleMCP 处理 POST /mcp。
//
// 判定顺序（双库对打实测：原版 19080 vs 复刻 19090）：
//
//  1. 认证：原版 McpAuthenticationFilter —— 无凭据 ⇒ 401
//     "Authentication required: provide Authorization: Bearer <AK>.<SK> or Kb-Access-Key header"；
//     有凭据但无效（坏 secret / 不存在的 AK / JWT）⇒ 401 "Authentication failed"。
//     ⇒ **只认 API Key（<AK>.<SK>），JWT 一律失败**。
//  2. 会话：非 initialize 必须带 Mcp-Session-Id；
//     缺失 ⇒ 400 白标 "Session ID missing"；不匹配 ⇒ 404 白标 "Session not found: <id>"。
//  3. Accept：必须含 text/event-stream 或 application/json 之一；
//     都不含 ⇒ 400 白标 "Invalid Accept headers. Expected TEXT_EVENT_STREAM and APPLICATION_JSON"。
//     （顺序实测：坏 session + 缺 Accept ⇒ 报 404，即会话检查在 Accept 之前。）
//
// 响应形态：initialize 返 JSON（带 Mcp-Session-Id 头）；其余 method 返 SSE 帧
// （帧 id = 会话 id，不是随机 uuid）。
func (s *Services) handleMCP(c *app.RequestContext) {
	// ---- 认证 ----
	user, rateKey, err := s.authenticateMCP(c)
	if err != nil {
		// L2③：missing credentials 回原版 required 文案，凭据无效回
		// "Authentication failed"（此前两者都被压成 Authentication failed）。
		if errors.Is(err, errMCPAuthRequired) {
			mcpAuthFailedMsg(c, err.Error())
			return
		}
		mcpAuthFailed(c)
		return
	}
	// ---- 限流（对齐原 RateLimitFilter：认证成功后、进 handler 前计数）----
	if s.mcpRateLimited(c, rateKey) {
		return
	}

	// ---- GET 分流（审计 M9）----
	// 对齐原版 McpAuthenticationFilter:149 与 :281-285 的 isSseGet 分支：
	// GET **不读 body、不查 session、不查 Accept**，认证成功后直接进 SSE。
	// 此前 Go 对 GET 也做 json.Unmarshal(空体) ⇒ 解析失败即 401
	// "Authentication failed" ⇒ 有效凭据的 GET /mcp 恒 401。
	//
	// ⚠️ 完成度：原版 GET 由 Spring AI 传输层持有 text/event-stream 长连接
	//（该实现位于依赖 jar，本仓无源码 ⇒ 具体帧形态未证实）；本复刻的 /mcp 是
	// 请求-响应形态（POST 的 SSE 帧也是整帧写出即关连接），这里回
	// 200 + text/event-stream 头 + 空流，长连接保持未复刻。
	if string(c.Method()) == consts.MethodGet {
		c.Response.Header.Set("Vary", "origin,access-control-request-method,access-control-request-headers,accept-encoding")
		response.SecHeaders(c)
		c.Response.Header.Set("Content-Type", "text/event-stream")
		c.Response.Header.Set("Cache-Control", "no-cache")
		c.Data(consts.StatusOK, "text/event-stream", nil)
		return
	}

	// ---- 解析 JSON-RPC 请求 ----
	var req jsonRPCRequest
	if err := json.Unmarshal(c.Request.Body(), &req); err != nil {
		mcpAuthFailed(c)
		return
	}

	// ---- 会话检查（initialize 除外）----
	sessionID := strings.TrimSpace(string(c.GetHeader("Mcp-Session-Id")))
	if req.Method != "initialize" {
		if sessionID == "" {
			mcpWhiteLabel(c, 400, "Session ID missing", mcp.StackLineSessionIDMissed)
			return
		}
		if !mcpSessionExists(sessionID) {
			mcpWhiteLabel(c, 404, "Session not found: "+sessionID, mcp.StackLineSessionNotFound)
			return
		}
	}

	// ---- Accept 检查 ----
	if !mcpAcceptOK(string(c.GetHeader("Accept"))) {
		mcpWhiteLabel(c, 400,
			"Invalid Accept headers. Expected TEXT_EVENT_STREAM and APPLICATION_JSON",
			mcp.StackLineInvalidAccept)
		return
	}

	switch req.Method {
	case "initialize":
		sessionID = uidgen.UUIDWithHyphen()
		// 记录 params.clientInfo（对齐原 McpAuthenticationFilter:190-208 的
		// register + recordLastClientInfo）：plan.client_name 与审计的
		// client_name/client_version/user_agent 都取它。
		mcpRecordClientInfo(user.ID, req.Params)
		mcpStoreSession(&mcpSession{
			ID: sessionID, UserID: user.ID, Username: user.Username, CreatedAt: time.Now(),
		})

		c.Response.Header.Set("Mcp-Session-Id", sessionID)
		c.Response.Header.Set("Vary", "origin,access-control-request-method,access-control-request-headers,accept-encoding")
		response.SecHeaders(c)
		c.Response.Header.Set("Content-Type", "application/json")
		initBody, err := mcp.Marshal(jsonRPCResult(req.ID, mcpInitializeResult()))
		if err != nil {
			initBody = []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal error"}}`)
		}
		c.Data(consts.StatusOK, "application/json", initBody)

	case "notifications/initialized", "notifications/cancelled":
		// 通知：202 Accepted，无响应体
		c.Status(consts.StatusAccepted)

	case "ping":
		c.Response.Header.Set("Content-Type", "application/json")
		c.JSON(consts.StatusOK, jsonRPCResult(req.ID, map[string]any{}))

	case "tools/list":
		// 工具可见性对齐原版 KuboardScopedToolCallbackProvider.getToolCallbacks
		// 的已认证分支（:162-227）：白名单 → RBAC 裁剪 → 审批门。
		//
		// ⚠️ 2026-11-21 修复：此前 Go 侧既不裁 RBAC（低权限用户能枚举出
		// 自己没有权限的写操作及入参形状 ⇒ 信息泄露），requireApprovalForAgentWrites
		// / toolsWhiteList 两个开关也全是死配置。
		authority, err := mcpAuthority(user)
		if err != nil {
			// 原版评估失败 ⇒ 异常向上传播 ⇒ 调用方拿 JSON-RPC internal error。
			writeSSE(c, sessionID, req.ID, jsonRPCError(req.ID, -32603, "internal error"))
			return
		}
		visible := mcpVisibleTools(s.Conf.LoadMcp(), authority, s)
		listResult := orderedmap.New()
		listResult.Put("tools", visible)
		writeSSE(c, sessionID, req.ID, jsonRPCResult(req.ID, listResult))

	case "tools/call":
		name, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		result, callErr := s.callMCPTool(c, user, name, args)
		if callErr != nil {
			writeSSE(c, sessionID, req.ID, mcpToolError(req.ID, name, callErr))
			return
		}
		writeSSE(c, sessionID, req.ID, jsonRPCResult(req.ID, result))

	case "resources/subscribe":
		// ISSUE-010：MCP 资源订阅入口（对齐原 McpCustomHandlerRegistration
		// .buildSubscribeHandler）——生成 subscriptionId 并登记（owner=当前用户），
		// 返回 {subscriptionId, sseEndpoint, expiresAt}。
		uri, _ := req.Params["uri"].(string)
		if uri == "" {
			writeSSE(c, sessionID, req.ID, jsonRPCError(req.ID, -32603, "URI is required for resources/subscribe"))
			return
		}
		sessionIDSub := uidgen.UUIDWithHyphen()
		subID := uidgen.UUIDWithHyphen()
		if !mcpRegisterSubscription(subID, user.ID, uri) {
			// 原版配额超限 ⇒ JSON-RPC error -32005
			writeSSE(c, sessionID, req.ID, jsonRPCError(req.ID, -32005, "subscription quota exceeded"))
			return
		}
		result := orderedmap.New().
			Put("subscriptionId", subID).
			Put("sseEndpoint", "/mcp-subscriptions/"+subID+"?sessionId="+sessionIDSub).
			Put("expiresAt", time.Now().UTC().Add(30*time.Minute).Format(time.RFC3339))
		writeSSE(c, sessionID, req.ID, jsonRPCResult(req.ID, result))

	case "resources/unsubscribe":
		// 对齐原 buildUnsubscribeHandler：uri 必填（缺失 ⇒ -32603）；成功 ⇒ 空 result。
		uri, _ := req.Params["uri"].(string)
		if uri == "" {
			writeSSE(c, sessionID, req.ID, jsonRPCError(req.ID, -32603, "URI is required for resources/unsubscribe"))
			return
		}
		writeSSE(c, sessionID, req.ID, jsonRPCResult(req.ID, orderedmap.New()))

	default:
		// 实测原版：未知 method ⇒ 200 + **空体**（SSE 流保持打开但不发帧），
		// 不是 JSON-RPC error 帧。
		c.Response.Header.Set("Vary", "origin,access-control-request-method,access-control-request-headers,accept-encoding")
		response.SecHeaders(c)
		c.Response.Header.Set("Content-Type", "text/event-stream")
		c.Data(consts.StatusOK, "text/event-stream", nil)
	}
}

// mcpInitializeResult 构造 initialize 的 result（保序）。
//
// 实测原版字段顺序：protocolVersion / capabilities / serverInfo；
// capabilities：completions / logging / prompts / resources / tools；
// resources：subscribe / listChanged。
func mcpInitializeResult() *orderedmap.Map {
	completions := orderedmap.New()
	logging := orderedmap.New()
	prompts := orderedmap.New()
	prompts.Put("listChanged", true)
	resources := orderedmap.New()
	resources.Put("subscribe", false)
	resources.Put("listChanged", true)
	tools := orderedmap.New()
	tools.Put("listChanged", true)

	caps := orderedmap.New()
	caps.Put("completions", completions)
	caps.Put("logging", logging)
	caps.Put("prompts", prompts)
	caps.Put("resources", resources)
	caps.Put("tools", tools)

	serverInfo := orderedmap.New()
	serverInfo.Put("name", mcp.ServerName)
	serverInfo.Put("version", mcp.ServerVersion)

	out := orderedmap.New()
	out.Put("protocolVersion", mcp.ProtocolVersion)
	out.Put("capabilities", caps)
	out.Put("serverInfo", serverInfo)
	return out
}

// mcpSessionExists 判断会话是否有效：Redis 共享存储命中即有效（跨副本），
// 未命中或 Redis 异常时回退本实例进程内会话表。
func mcpSessionExists(id string) bool {
	if rdb := getMCPSharedRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), mcpRedisOpTimeout)
		n, err := rdb.Exists(ctx, mcpRedisSessionPrefix+id).Result()
		cancel()
		if err == nil && n > 0 {
			return true
		}
		if err != nil {
			logx.Warn("MCP 会话共享存储查询失败，回退进程内会话表", "err", err)
		}
	}
	mcpSessionsMu.RLock()
	defer mcpSessionsMu.RUnlock()
	_, ok := mcpSessions[id]
	return ok
}

// mcpAcceptOK 判断 Accept 头是否被 MCP 传输接受。
//
// 原版 WebMvcStreamableServerTransportProvider 要求 TEXT_EVENT_STREAM 或
// APPLICATION_JSON **至少一个**（实测：只给 application/json 或只给
// text/event-stream 都是 200；都不给 ⇒ 400）。
func mcpAcceptOK(accept string) bool {
	a := strings.ToLower(accept)
	return strings.Contains(a, "text/event-stream") || strings.Contains(a, "application/json")
}

// mcpAuthFailed 输出 401 "Authentication failed"（实测形态：仅 Content-Type，无安全头）。
func mcpAuthFailed(c *app.RequestContext) {
	mcpAuthFailedMsg(c, "Authentication failed")
}

// mcpAuthFailedMsg 同 mcpAuthFailed，但可指定 message。
//
// 对齐原 McpAuthenticationFilter.writeJsonRpcError(:140-142/:289)：
// missing credentials ⇒ 401 用 required 文案；凭据无效 ⇒ "Authentication failed"。
func mcpAuthFailedMsg(c *app.RequestContext, message string) {
	// 安全日志：MCP 认证失败此前无任何服务端留痕。只记 IP 与失败分类，
	// **绝不打** SK / 完整 AK.SK 凭据 / Authorization 头。
	logx.Warn("MCP 认证失败", "ip", c.ClientIP(), "reason", message)
	response.Emit(c, response.Shape{
		Status: consts.StatusUnauthorized,
		CT:     "application/json;charset=UTF-8",
		Body:   jsonRPCErrorBytes(nil, mcpJSONRPCErrorDisabled, message),
		Mode:   response.ModeClose,
		NoSec:  true,
	})
}

// errMCPAuthRequired 是「没有可用凭据」的哨兵（原版 missing credentials 分支）。
var errMCPAuthRequired = errors.New("Authentication required: provide Authorization: Bearer <AK>.<SK> or Kb-Access-Key header")

// mcpWhiteLabel 输出 Spring 白标错误体（实测：带安全 6 头 + Vary，Content-Type: application/json）。
func mcpWhiteLabel(c *app.RequestContext, status int, message string, firstLine int) {
	c.Response.Header.Set("Vary", "origin,access-control-request-method,access-control-request-headers,accept-encoding")
	response.SecHeaders(c)
	response.Emit(c, response.Shape{
		Status: status,
		CT:     "application/json",
		Body:   mcp.SpringWhiteLabel(message, firstLine),
		Mode:   response.ModeChunked,
	})
}

// callMCPTool 分派一次 tools/call。
//
// 原版语义：**工具级失败不是 JSON-RPC error**，而是 result 里 isError=true
// （或 success=false 的信封）；只有「工具名不存在」才是 JSON-RPC error 帧。
//
// 判定顺序对齐原版 KuboardScopedToolCallbackProvider 的注册期过滤(:175)
// + 调用期能力门(:275-281) + 审批门(:325)：
//
//  1. 工具不存在 ⇒ Unknown tool（JSON-RPC error 帧）；
//  2. 白名单非空且不在名单 ⇒ 同样按 Unknown tool（原版注册期就过滤掉了，
//     tools/call 只会拿到「未知工具」——此前 Go 的 call 路径**不查白名单**）；
//  3. capability 门：!isVisible(meta, clusterId) ⇒ 返回逐字固定串
//     {"success":false,"summary":"tool hidden by capability gate","data":null}
//     并落 MCP/gate_hidden 审计（原版 :275-281，门在审批门**之前**）；
//  4. 审批门：gate ON ⇒ 拦写工具(PlanOnly)；gate OFF ⇒ 拦 plan 工具
//     （原版 blocked = gateOn ? isWriteTool : isPlanTool——此前 Go 对
//     PlanOnly **无条件**拦截 ⇒ gate OFF 时 list 展示写工具但 call 全拒，
//     还被渲染成 Unknown tool 帧）；拦截返回 success:false 的**正常结果**，
//     并落一条 gate_blocked 审计；
//  4. 出入口落 tools/call 成功/失败审计。
func (s *Services) callMCPTool(c *app.RequestContext, user *auth.User, name string, args map[string]any) (*orderedmap.Map, error) {
	tool, ok := mcp.Find(name)
	if !ok {
		return nil, fmt.Errorf("Unknown tool: %s", name)
	}
	cfg := s.Conf.LoadMcp()
	if len(cfg.ToolsWhiteList) > 0 && !mcpNameInList(cfg.ToolsWhiteList, name) {
		return nil, fmt.Errorf("Unknown tool: %s", name)
	}

	// capability 门（原版 :275-281）：门命中 ⇒ 工具不执行，返回逐字固定串
	// 并落 gate_hidden 审计；判定在审批门之前（原版 call() 顺序：能力门 →
	// 运行时 RBAC → 审批门）。
	clusterID, _ := args["clusterId"].(string)
	if !s.mcpCapabilityIsVisible(&tool.Meta, clusterID) {
		logx.Debug("MCP 工具被 capability 门隐藏", "tool", name, "clusterId", clusterID)
		s.mcpAuditGateHidden(c, user, name, args)
		return mcpGateHiddenResult(), nil
	}

	gateOn := cfg.RequireApprovalForAgentWrites
	blocked := tool.PlanOnly
	if !gateOn {
		blocked = mcp.IsPlanTool(name)
	}
	if blocked {
		s.mcpAuditGateBlocked(c, user, name, args)
		return mcpGateBlockedResult(name, tool, gateOn), nil
	}

	h, ok := mcpHandlers[name]
	if !ok {
		s.mcpAuditToolCall(c, user, name, args, "工具 "+name+" 尚未实现", consts.StatusInternalServerError)
		return nil, fmt.Errorf("工具 %s 尚未实现", name)
	}
	result, herr := h(c, user, args)
	if herr != nil {
		s.mcpAuditToolCall(c, user, name, args, herr.Error(), consts.StatusInternalServerError)
		return nil, herr
	}
	s.mcpAuditToolCall(c, user, name, args, mcpToolCallRespText(result), consts.StatusOK)
	return result, nil
}

// mcpGateBlockedResult 构造审批门拦截的工具结果。
//
// 对齐原版 :334-359：工具**正常返回**一个 success:false 的 JSON 文本
// （不是 JSON-RPC error 帧），meta 带 planRequired/dangerLevel/hint。
func mcpGateBlockedResult(name string, tool mcp.Tool, gateOn bool) *orderedmap.Map {
	danger := tool.Meta.DangerLevel
	if danger == "" {
		danger = "MEDIUM"
	}
	reason := "plan tools are unavailable while approval gate is OFF"
	hint := "enable requireApprovalForAgentWrites to use plan tools"
	if gateOn {
		reason = "agent writes require plan approval"
		hint = "use PlanToolset: create_plan -> append_step_to_plan -> finalize_plan -> wait for user approval -> apply_plan"
	}
	body := orderedmap.New().
		Put("success", false).
		Put("summary", "tool '"+name+"' is blocked: "+reason).
		Put("data", nil).
		Put("meta", orderedmap.New().
			Put("planRequired", gateOn).
			Put("dangerLevel", danger).
			Put("hint", hint))
	return mcpPlanText(mcpPlanJSON(body))
}

// mcpGateHiddenResult 构造 capability 门隐藏的工具结果——文本必须与原版
// KuboardScopedToolCallbackProvider.java:281 的返回串**逐字**一致：
// {"success":false,"summary":"tool hidden by capability gate","data":null}
// （键序 success → summary → data 与原版 LinkedHashMap 构造顺序一致。）
func mcpGateHiddenResult() *orderedmap.Map {
	body := orderedmap.New().
		Put("success", false).
		Put("summary", mcpGateHiddenSummary).
		// data:null 必须显式出现（原版是手写串字面量；orderedmap.Put 按
		// Jackson NON_NULL 会吞掉 nil ⇒ 用 PutKeep 保留 null 字段）。
		PutKeep("data", nil)
	return mcpPlanText(mcpPlanJSON(body))
}

// mcpToolCallRespText 把 tools/call 的结果序列化成审计 resp_body 文本。
func mcpToolCallRespText(result *orderedmap.Map) string {
	if result == nil {
		return ""
	}
	b, err := mcp.Marshal(result)
	if err != nil {
		return ""
	}
	return string(b)
}

// ---- MCP 审计（M6：tools/call 出入口 + 审批门拦截） ----

// mcpAuditInsertHook 是 MCP 侧审计写入接缝（对齐 helm.go 的 helmAuditInsertHook：
// 默认 s.auditInsert 落库，单测可替换观察；audit_write.go 本身只调用不修改）。
var mcpAuditInsertHook func(s *Services, e *db.TableAuditEvent)

// mcpAuditWrite 落一条 MCP 审计行：写失败仅记日志（原版 persistEntry catch）。
func (s *Services) mcpAuditWrite(e *db.TableAuditEvent, what string) {
	if mcpAuditInsertHook != nil {
		mcpAuditInsertHook(s, e)
		return
	}
	if err := s.auditInsert(e); err != nil {
		logx.Warn("MCP 审计事件写入失败", "what", what, "err", err)
	}
}

// mcpAuditToolCall 记一条 tools/call 审计，对齐原 McpAuditAppender.buildBaseEntry(:546)
// + recordToolCall(:405-443) + KuboardScopedToolCallbackProvider.buildAuditContext(:390)：
//
//   - app_name=kuboard-server、client_kind='mcp'、request_uri='/mcp/tools/<name>'
//   - status=200（成功）/500（失败）
//   - verb/apiGroup/resource/scopeType 取工具 meta，入参 apiGroup/resource 覆盖；
//     kuboard 作用域且 apiGroup/resource 皆空 ⇒ mcp.kuboard.cn/plans（原 :415-418）
//   - req_body/resp_body 按原版上限截断（req 16384 / resp 65536）后 zlib 压缩
//     （AuditLogDbAppender:42-43 落库前压缩）
//
// ⚠️ 有意偏离 1：原版 resp_body 过 AuditRedactionFilter 脱敏，Go 侧无等价脱敏器
// ⇒ 原文落库（与本仓 /api 审计的现行为一致）。
// ⚠️ 有意偏离 2：原版直调路径只记 200/true（:363 硬编码）、异常不落行；按审计要求
// 补记失败行（status=500），字段口径沿用 McpToolInvoker(:99) 的 success?200:500。
func (s *Services) mcpAuditToolCall(c *app.RequestContext, user *auth.User, name string, args map[string]any, respBody string, status int) {
	start := time.Now()
	tool, _ := mcp.Find(name)
	meta := tool.Meta

	scope := meta.ScopeType
	if scope == "" {
		scope = string(authz.ScopeKubuddy)
	}
	apiGroup, resource := meta.APIGroup, meta.Resource
	if v, ok := args["apiGroup"].(string); ok && v != "" {
		apiGroup = v
	}
	if v, ok := args["resource"].(string); ok && v != "" {
		resource = v
	}
	namespace, _ := args["namespace"].(string)
	clusterID, _ := args["clusterId"].(string)
	if namespace != "" && scope == string(authz.ScopeCluster) {
		scope = string(authz.ScopeNamespace)
	}
	if scope == string(authz.ScopeKubuddy) && apiGroup == "" && resource == "" {
		apiGroup, resource = "mcp.kuboard.cn", "plans"
	}
	verb := meta.Verb
	if verb == "" {
		verb = string(authz.VerbList)
	}

	instance := ""
	if kind, ok := args["kind"].(string); ok && kind != "" {
		instance = kind
		if n, ok := args["name"].(string); ok && n != "" {
			instance += "/" + n
		}
	} else if n, ok := args["name"].(string); ok && n != "" {
		instance = n
	}

	userID, userName, source := "unknown", "unknown", "dao"
	if user != nil {
		userID = user.ID
		userName = user.Username
		if user.Source != "" {
			source = user.Source
		}
	}
	client := mcpLastClient(userID)
	userAgent := "mcp/unknown"
	if client.name != "unknown" {
		userAgent = client.name + "/" + client.version
	}
	reqID := strings.TrimSpace(string(c.GetHeader("X-Request-Id")))
	if reqID == "" {
		reqID = response.NewRequestID()
	}
	argsJSON, _ := json.Marshal(args)
	st := status
	now := time.Now()
	dur := time.Since(start).Milliseconds()
	entry := &db.TableAuditEvent{
		ID:            authNextUid(),
		RequestID:     reqID,
		AppName:       "kuboard-server",
		HostName:      strPtr(auditHostName),
		UserID:        strPtr(userID),
		UserName:      strPtr(userName),
		UserSource:    strPtr(source),
		UserAgent:     strPtr(userAgent),
		RemoteIP:      strPtr(auditRemoteIP(c)),
		AccessKeyID:   mcpAuditAccessKeyID(c),
		Verb:          strPtr(verb),
		Method:        strPtr(mcpToolHTTPMethod(name)),
		ScopeType:     strPtr(scope),
		APIGroup:      strPtr(apiGroup),
		Resource:      strPtr(resource),
		Namespace:     mcpStrPtrNS(namespace),
		ClusterID:     mcpStrPtrNS(clusterID),
		Instance:      mcpStrPtrNS(instance),
		RequestURI:    strPtr("/mcp/tools/" + name),
		Status:        &st,
		ReqTime:       &now,
		RespTime:      &now,
		Duration:      &dur,
		ClientKind:    strPtr("mcp"),
		ClientName:    strPtr(client.name),
		ClientVersion: strPtr(client.version),
		SessionID:     mcpStrPtrNS(string(c.GetHeader("Mcp-Session-Id"))),
		// 落库前先脱敏（移植原版 AuditRedactionFilter，见 mcp_audit_redact.go）：
		// 审计表可能被 admin 与「审计读」端点读到，Secret / 凭据不得以明文进入。
		// 顺序：脱敏 → 截断，避免截断把敏感值切一半而绕过键名匹配。
		ReqBody:  zlibCompress([]byte(mcpTruncateAudit(mcpAuditRedactJSON(string(argsJSON)), 16384, "reqBody"))),
		RespBody: zlibCompress([]byte(mcpTruncateAudit(mcpAuditRedactJSON(respBody), 65536, "respBody"))),
	}
	s.mcpAuditWrite(entry, "tools/call")
}

// mcpAuditGateBlocked 记一条审批门拦截审计，逐字段对齐原
// McpAuditAppender.recordWriteBlockedByGate(:357-399)：
// verb=update、method='MCP/gate_blocked'、status=403、duration=0。
//
// ⚠️ 原版该行**不写 client_kind**（独立构造 entry，未走 buildBaseEntry）——照抄。
func (s *Services) mcpAuditGateBlocked(c *app.RequestContext, user *auth.User, name string, args map[string]any) {
	var durZero int64
	userID, userName, source := "unknown", "unknown", "dao"
	if user != nil {
		userID = user.ID
		userName = user.Username
		if user.Source != "" {
			source = user.Source
		}
	}
	client := mcpLastClient(userID)
	clusterID, _ := args["clusterId"].(string)
	reqID := strings.TrimSpace(string(c.GetHeader("X-Request-Id")))
	if reqID == "" {
		reqID = response.NewRequestID()
	}
	st := http.StatusForbidden
	now := time.Now()
	entry := &db.TableAuditEvent{
		ID:          authNextUid(),
		RequestID:   reqID,
		AppName:     "kuboard-server",
		HostName:    strPtr(auditHostName),
		UserID:      strPtr(userID),
		UserName:    strPtr(userName),
		UserSource:  strPtr(source),
		UserAgent:   strPtr(client.name + "/" + client.version),
		RemoteIP:    strPtr(auditRemoteIP(c)),
		AccessKeyID: mcpAuditAccessKeyID(c),
		Verb:        strPtr("update"),
		Method:      strPtr("MCP/gate_blocked"),
		ClusterID:   mcpStrPtrNS(clusterID),
		RequestURI:  strPtr("/mcp/tools/" + name),
		Status:      &st,
		ReqTime:     &now,
		RespTime:    &now,
		Duration:    &durZero,
		SessionID:   mcpStrPtrNS(string(c.GetHeader("Mcp-Session-Id"))),
	}
	s.mcpAuditWrite(entry, "gate_blocked")
}

// mcpAuditGateHidden 记一条 capability 门隐藏审计，逐字段对齐原
// McpAuditAppender.recordHiddenByGate（McpAuditAppender.java:312-355）：
// verb=list、method='MCP/gate_hidden'、request_uri='/mcp/tools/<name>'、
// status=403、duration=0、namespace=null（原版唯一调用点
// KuboardScopedToolCallbackProvider:278 传的就是 null）。
//
// ⚠️ 与 gate_blocked 同款：原版该行独立构造 entry、不走 buildBaseEntry
// ⇒ 不写 client_kind/scopeType/apiGroup/resource —— 照抄；
// dangerLevel 参数只喂原版 metrics.recordHiddenByGate，本仓无 MCP metrics ⇒ 忽略。
func (s *Services) mcpAuditGateHidden(c *app.RequestContext, user *auth.User, name string, args map[string]any) {
	var durZero int64
	userID, userName, source := "unknown", "unknown", "dao"
	if user != nil {
		userID = user.ID
		userName = user.Username
		if user.Source != "" {
			source = user.Source
		}
	}
	client := mcpLastClient(userID)
	clusterID, _ := args["clusterId"].(string)
	reqID := strings.TrimSpace(string(c.GetHeader("X-Request-Id")))
	if reqID == "" {
		reqID = response.NewRequestID()
	}
	st := http.StatusForbidden
	now := time.Now()
	entry := &db.TableAuditEvent{
		ID:          authNextUid(),
		RequestID:   reqID,
		AppName:     "kuboard-server",
		HostName:    strPtr(auditHostName),
		UserID:      strPtr(userID),
		UserName:    strPtr(userName),
		UserSource:  strPtr(source),
		UserAgent:   strPtr(client.name + "/" + client.version),
		RemoteIP:    strPtr(auditRemoteIP(c)),
		AccessKeyID: mcpAuditAccessKeyID(c),
		Verb:        strPtr("list"),
		Method:      strPtr("MCP/gate_hidden"),
		ClusterID:   mcpStrPtrNS(clusterID),
		RequestURI:  strPtr("/mcp/tools/" + name),
		Status:      &st,
		ReqTime:     &now,
		RespTime:    &now,
		Duration:    &durZero,
		SessionID:   mcpStrPtrNS(string(c.GetHeader("Mcp-Session-Id"))),
	}
	s.mcpAuditWrite(entry, "gate_hidden")
}

// mcpStrPtrNS 空串返回 nil（原版 null 字段语义）。
func mcpStrPtrNS(v string) *string {
	if v == "" {
		return nil
	}
	return strPtr(v)
}

// mcpAuditAccessKeyID 解析请求的 access_key_id（对齐 AuditAccessKeyResolver：
// Authorization 取点号前段 / Kb-Access-Key 原样）。
func mcpAuditAccessKeyID(c *app.RequestContext) *string {
	ak := auditResolveAccessKey(
		string(c.GetHeader("Authorization")),
		string(c.GetHeader("Kb-Access-Key")))
	if ak == "" {
		return nil
	}
	return strPtr(ak)
}

// mcpTruncateAudit 按原版 truncateForAudit 截断（超限加同样的后缀）。
func mcpTruncateAudit(raw string, maxBytes int, field string) string {
	if len(raw) <= maxBytes {
		return raw
	}
	n := maxBytes
	for n > 0 && len(raw[:n]) > maxBytes {
		n--
	}
	// 按 UTF-8 边界回退，避免截出半个 rune
	for n > 0 && raw[n]&0xC0 == 0x80 {
		n--
	}
	return fmt.Sprintf("%s...[truncated, total=%d bytes, %s capped at %d bytes]",
		raw[:n], len(raw), field, maxBytes)
}

// ---- initialize clientInfo 登记（对齐原 McpSessionRegistry） ----

// mcpClientInfo 是 initialize 上报的客户端信息。
type mcpClientInfo struct {
	name    string
	version string
}

var (
	mcpClientInfoMu sync.RWMutex
	// mcpLastClientInfo 是 userID → 最近一次 initialize 上报的 clientInfo
	//（对齐原 McpSessionRegistry.recordLastClientInfo 的按用户留存）。
	mcpLastClientInfo = map[string]mcpClientInfo{}
)

// mcpRecordClientInfo 记录 params.clientInfo（对齐原
// McpAuthenticationFilter:190-208：有 clientInfo 才登记，缺字段落 unknown）。
func mcpRecordClientInfo(userID string, params map[string]any) {
	ci, ok := params["clientInfo"].(map[string]any)
	if !ok {
		return
	}
	info := mcpClientInfo{name: "unknown", version: "unknown"}
	if v, ok := ci["name"].(string); ok && v != "" {
		info.name = v
	}
	if v, ok := ci["version"].(string); ok && v != "" {
		info.version = v
	}
	mcpClientInfoMu.Lock()
	mcpLastClientInfo[userID] = info
	mcpClientInfoMu.Unlock()
	if rdb := getMCPSharedRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), mcpRedisOpTimeout)
		payload, _ := json.Marshal(map[string]string{"name": info.name, "version": info.version})
		err := rdb.Set(ctx, mcpRedisClientPrefix+userID, payload, 0).Err()
		cancel()
		if err != nil {
			logx.Warn("MCP clientInfo 共享存储写入失败（本实例内存仍可用）", "err", err)
		}
	}
}

// mcpLastClient 取该用户最近一次上报的 clientInfo；无记录 ⇒ unknown/unknown
// （对齐原 PlanToolset.resolveClientName 的 "unknown" 兜底）。Redis 共享存储优先，未命中回退内存。
func mcpLastClient(userID string) mcpClientInfo {
	if rdb := getMCPSharedRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), mcpRedisOpTimeout)
		b, err := rdb.Get(ctx, mcpRedisClientPrefix+userID).Bytes()
		cancel()
		switch {
		case err == nil:
			var m map[string]string
			if json.Unmarshal(b, &m) == nil && m["name"] != "" {
				return mcpClientInfo{name: m["name"], version: m["version"]}
			}
		case !errors.Is(err, redis.Nil):
			logx.Warn("MCP clientInfo 共享存储查询失败，回退进程内缓存", "err", err)
		}
	}
	mcpClientInfoMu.RLock()
	defer mcpClientInfoMu.RUnlock()
	if info, ok := mcpLastClientInfo[userID]; ok {
		return info
	}
	return mcpClientInfo{name: "unknown", version: "unknown"}
}

// mcpToolHTTPMethod 对齐原 KuboardScopedToolCallbackProvider.toolNameToHttpMethod(:435-492)。
func mcpToolHTTPMethod(name string) string {
	switch name {
	case "apply_k8s", "evict_pod", "apply_plan":
		return http.MethodPost
	case "patch_k8s", "restart_workload", "scale_workload", "drain_node":
		return http.MethodPatch
	case "delete_k8s", "delete_k8s_collection":
		return http.MethodDelete
	case "rollback_workload":
		return "ROLLBACK"
	default:
		return http.MethodGet
	}
}

// mcpHandler 是一个 MCP 工具的实现。
//
// 返回值是 MCP result 对象（保序）；error 仅用于「工具不存在」这类协议级失败。
type mcpHandler func(c *app.RequestContext, user *auth.User, args map[string]any) (*orderedmap.Map, error)

// mcpHandlers 注册已实现的工具。
var mcpHandlers = map[string]mcpHandler{}

// RegisterMCPHandler 注册一个 MCP 工具实现。
func RegisterMCPHandler(name string, h mcpHandler) {
	mcpHandlers[name] = h
}

// authenticateMCP 校验 MCP 请求的凭证。
//
// 逐条对齐原 McpAuthenticationFilter(:117-142)：
//
//  1. **优先级**：先 Authorization（且必须 `Bearer ` 前缀——**大小写敏感**、
//     令牌必须含点号才采纳），取不到再看 Kb-Access-Key（同样必须含点号）；
//     此前 Go 先看 Kb-Access-Key、Bearer 前缀大小写不敏感 ⇒ 与原版相反/过宽。
//  2. 两处都取不到（含「Bearer 无点号」这种半截凭据）⇒ 走原版 missing credentials
//     的 required 文案；此前 Go 对无点号令牌回 "Authentication failed"。
//  3. 取到了但校验不过（坏 secret / 不存在的 AK / JWT 三段串）⇒ Authentication failed
//     （调用方 handleMCP 统一渲染 401 "Authentication failed"）。
func (s *Services) authenticateMCP(c *app.RequestContext) (*auth.User, string, error) {
	raw := strings.TrimSpace(string(c.GetHeader("Authorization")))

	// ① Authorization: Bearer <AK>.<SK>（原 :119-124：startsWith("Bearer ") 大小写敏感）
	accessKey := ""
	if strings.HasPrefix(raw, "Bearer ") {
		token := strings.TrimSpace(raw[len("Bearer "):])
		if strings.Contains(token, ".") {
			accessKey = token
		}
	}
	// ② Kb-Access-Key: <AK>.<SK>（原 :126-131：必须含点号）
	if accessKey == "" {
		kb := strings.TrimSpace(string(c.GetHeader("Kb-Access-Key")))
		if strings.Contains(kb, ".") {
			accessKey = kb
		}
	}
	// ③ missing credentials（原 :133-142）
	if accessKey == "" {
		return nil, "", errMCPAuthRequired
	}
	user, err := s.authenticateByAccessKey(accessKey)
	// 第二返回值是 MCP 限流的计数键：对齐原 RateLimitFilter.resolveUserId 的
	// auth.getName() = KuboardAccessKeyAuthentication.getName() = **kbUserId**
	//（不是凭据串！实测同一用户的两把 Key 共享同一个限流窗）。
	rateKey := ""
	if user != nil {
		rateKey = user.ID
	}
	return user, rateKey, err
}

// authenticateByAccessKey 用 API Key 认证（对齐原 KuboardAccessKeyAuthenticationManager）。
//
// 格式必须是 `<AK>.<SK>` 两段；secret 常量时间比较；检查过期。
func (s *Services) authenticateByAccessKey(accessKey string) (*auth.User, error) {
	parts := strings.Split(accessKey, ".")
	if len(parts) != 2 {
		return nil, errors.New("Kb-Access-Key is in wrong format")
	}
	key, secret := parts[0], parts[1]

	var row db.TableUserKeySecret
	if err := s.DB.Where("id = ? AND status = ?", key, "active").First(&row).Error; err != nil {
		return nil, errors.New("Access Key is not found.")
	}
	if !auth.ConstantTimeEqualsHex(row.Secret, secret) {
		return nil, errors.New("Access Secret is not valid.")
	}
	if row.ExpiryDate != nil && row.ExpiryDate.Before(time.Now()) {
		return nil, errors.New("Access Key is expired.")
	}

	var user db.TableUser
	if err := s.DB.Where("id = ?", row.KBUserID).First(&user).Error; err != nil {
		return nil, errors.New("Access Key owner not found.")
	}
	username := ""
	if user.Username != nil {
		username = *user.Username
	}
	return &auth.User{
		ID: user.ID, Username: username, Source: row.UserSource,
	}, nil
}

// ---- JSON-RPC/SSE 基础构件 ----

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  map[string]any  `json:"params,omitempty"`
}

func jsonRPCResult(id json.RawMessage, result any) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("jsonrpc", "2.0")
	if len(id) > 0 {
		out.Put("id", rawJSON(id))
	}
	out.Put("result", result)
	return out
}

func jsonRPCError(id json.RawMessage, code int, message string) *orderedmap.Map {
	errObj := orderedmap.New()
	errObj.Put("code", code)
	errObj.Put("message", message)

	out := orderedmap.New()
	out.Put("jsonrpc", "2.0")
	// 实测原版：401 的错误体里也有 "id":null ⇒ id 恒出现（缺失时为 null）
	if len(id) > 0 {
		out.Put("id", rawJSON(id))
	} else {
		out.PutKeep("id", nil)
	}
	out.Put("error", errObj)
	return out
}

// jsonRPCErrorBytes 是 jsonRPCError 的字节版（响应体需精确控制字节时用）。
func jsonRPCErrorBytes(id json.RawMessage, code int, message string) []byte {
	b, err := mcp.Marshal(jsonRPCError(id, code, message))
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal error"}}`)
	}
	return b
}

// mcpToolError 构造「未知工具」的 JSON-RPC 错误帧。
//
// 实测原版形态（tools/call 传不存在的工具名）：
//
//	{"jsonrpc":"2.0","id":4,"error":{"code":-32602,"message":"Unknown tool: invalid_tool_name",
//	 "data":"Tool not found: no_such_tool"}}
//
// 即 message 是固定文案、data 里才是真实工具名。
func mcpToolError(id json.RawMessage, name string, err error) *orderedmap.Map {
	errObj := orderedmap.New()
	errObj.Put("code", -32602)
	errObj.Put("message", "Unknown tool: invalid_tool_name")
	errObj.Put("data", "Tool not found: "+name)

	out := orderedmap.New()
	out.Put("jsonrpc", "2.0")
	out.Put("id", rawJSON(id))
	out.Put("error", errObj)
	return out
}

// rawJSON 让 id 保持原始 JSON（数字/字符串都能原样回传）。
func rawJSON(b json.RawMessage) any {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return v
}

// writeSSE 以 SSE 帧写出一个 JSON-RPC 响应。
//
// 对齐原 Spring AI STREAMABLE 的响应形态（实测原版 19080）：
//
//	id: <Mcp-Session-Id>
//	event:message
//	data:<json>
//
// ⚠️ 帧 id 是**会话 id**（不是随机 uuid）。
func writeSSE(c *app.RequestContext, sessionID string, id json.RawMessage, payload any) {
	body, err := mcp.Marshal(payload)
	if err != nil {
		body = []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal error"}}`)
	}
	frame := fmt.Sprintf("id:%s\nevent:message\ndata:%s\n\n", sessionID, body)

	c.Response.Header.Set("Vary", "origin,access-control-request-method,access-control-request-headers,accept-encoding")
	response.SecHeaders(c)
	c.Response.Header.Set("Content-Type", "text/event-stream")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Data(consts.StatusOK, "text/event-stream", []byte(frame))
}
