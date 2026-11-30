package service

// MCP 限流 —— 对齐原 cn.kuboard.mcp.security.RateLimitFilter（原版运行态是
// Caffeine 本地模式：cache.provider=caffeine，启动日志 "MCP RateLimitFilter:
// Caffeine (local) mode enabled"）。
//
// 语义（逐条对照 Java）：
//   - 只有**认证成功**的 /mcp* 请求计数：原版认证失败在 McpAuthenticationFilter
//     即 401 中断，链走不到限流过滤器。计数键 = auth.getName()，而
//     KuboardAccessKeyAuthentication.getName() 返回 **kbUserId**（源码取证 +
//     burst 实测：同一用户的两把 Key 共享同一个限流窗）。Java 还有一条 fallback
//     （SecurityContext 缺失时取 Bearer 点前段即 AK id），单遍过滤器链下不可达，
//     不复刻。
//   - 权重：默认 1；tools/call 且工具是 prometheus_query(_range) 且 arguments.query
//     命中聚合函数（Pattern.CASE_INSENSITIVE）⇒ complexQueryRateMultiplier（默认 5）。
//   - 窗口：每键固定窗口 rateLimitWindowSeconds（默认 60s），请求即计数，
//     count > limit 截断（第 limit 个放行）。
//   - 清扫：窗口表 >10000 项才清，2 个窗口期未触碰即过期。
//   - 429 体是**手写 JSON-RPC 错误**（id 恒 null、code -32002）。Java 的
//     setContentType("application/json; charset=UTF-8") 经 Tomcat 落线去空格 ⇒
//     线上形态 application/json;charset=UTF-8（无空格，实测逐字）。
import (
	"encoding/json"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

type mcpUserWindow struct {
	startMs     int64
	count       int64
	lastTouched int64
}

var mcpRateWindows = struct {
	sync.Mutex
	wins map[string]*mcpUserWindow
}{wins: map[string]*mcpUserWindow{}}

// mcpAggPattern 对齐 Java AGGREGATION_TOKEN_PATTERN（Pattern.CASE_INSENSITIVE）。
var mcpAggPattern = regexp.MustCompile(`(?i)\b(sum|avg|count|min|max|stddev|stdvar|group|quantile|topk|bottomk)\s*\(`)

// mcpRateLimited 认证成功后调用：判定并（在截断时）落 429。
// userID 是 kbUserId（计数键，同一用户的多把 Key 共享窗口）。
func (s *Services) mcpRateLimited(c *app.RequestContext, userID string) bool {
	cfg := s.Conf.LoadMcp()
	if cfg == nil {
		return false
	}
	limit := cfg.RateLimitPerUser
	windowSeconds := cfg.RateLimitWindowSeconds
	weight := mcpRequestWeight(c.Request.Body(), cfg)
	if !mcpRateCheck(userID, limit, windowSeconds, weight) {
		return false
	}
	logx.Warn("rate limit exceeded for userId", "userId", userID, "limit", limit, "window", fmt.Sprintf("%ds", windowSeconds))
	mcpWriteRateLimited(c, limit, windowSeconds)
	return true
}

// mcpRateCheck 对齐 Java isRateLimitedLocal（UserWindow 固定窗口 + 权重）。
func mcpRateCheck(userID string, limit, windowSeconds, weight int) (limited bool) {
	now := time.Now().UnixMilli()
	windowMillis := int64(windowSeconds) * 1000
	mcpRateWindows.Lock()
	defer mcpRateWindows.Unlock()
	if len(mcpRateWindows.wins) > 10000 {
		for k, w := range mcpRateWindows.wins {
			if now-w.lastTouched >= windowMillis*2 {
				delete(mcpRateWindows.wins, k)
			}
		}
	}
	w, ok := mcpRateWindows.wins[userID]
	if !ok {
		mcpRateWindows.wins[userID] = &mcpUserWindow{startMs: now, count: int64(weight), lastTouched: now}
		return weight > limit
	}
	if now-w.startMs >= windowMillis {
		w.startMs = now
		w.count = int64(weight)
		w.lastTouched = now
		return weight > limit
	}
	w.count += int64(weight)
	w.lastTouched = now
	return w.count > int64(limit)
}

// mcpRequestWeight 对齐 Java resolveRequestWeight + isComplexFromRawBody。
func mcpRequestWeight(body []byte, cfg *sysconf.ConfigMcp) int {
	if !mcpBodyIsComplex(body) {
		return 1
	}
	mult := 1
	if cfg.Prometheus != nil && cfg.Prometheus.ComplexQueryRateMultiplier >= 1 {
		mult = cfg.Prometheus.ComplexQueryRateMultiplier
	}
	return mult
}

func mcpBodyIsComplex(body []byte) bool {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return false // 数组批量/坏 JSON ⇒ Java root.path("method") 也是空 ⇒ 非 complex
	}
	method, _ := root["method"].(string)
	if method != "tools/call" {
		return false
	}
	params, _ := root["params"].(map[string]any)
	if params == nil {
		return false
	}
	name, _ := params["name"].(string)
	if name != "prometheus_query" && name != "prometheus_query_range" {
		return false
	}
	args, _ := params["arguments"].(map[string]any)
	if args == nil {
		return false
	}
	query, _ := args["query"].(string)
	if query == "" {
		return false
	}
	return mcpAggPattern.MatchString(query)
}

// mcpWriteRateLimited 对齐 Java writeRateLimitExceeded（手写 JSON-RPC 错误）。
func mcpWriteRateLimited(c *app.RequestContext, limit, windowSeconds int) {
	body := fmt.Sprintf(
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32002,"message":"Rate limit exceeded: %d requests per %ds","data":{"retryAfterSeconds":%d,"limit":%d,"windowSeconds":%d}}}`,
		limit, windowSeconds, windowSeconds, limit, windowSeconds,
	)
	c.SetStatusCode(429)
	c.Response.Header.Set("Content-Type", "application/json;charset=UTF-8")
	c.Response.SetBodyString(body)
	c.Abort()
}
