// 集群健康检查后台 worker —— 对齐原版 cn.kuboard.cluster.task.health.ClusterHealthChecker。
//
// 语义（逐条对照 Java 实现）：
//   - @Scheduled(fixedRate=30s)：每 30 秒一轮（不重叠执行）；单实例部署
//     SchedulerLeaderGate.isLeader() 恒真，不复刻 leader 选举。
//   - 每轮只查 `cache_health_status <> 'ready'` 的集群（SQL 语义：NULL 行**不**匹配
//     `<> 'ready'`，故 status 为 NULL 的集群不检查 —— 与 Java QueryWrapper.ne 一致）。
//   - 对每个集群依次 GET {apiServerUrl}/api、GET {apiServerUrl}/healthz；
//     仅当 /healthz 响应体 == "ok" 时置 ready（status=ready、reason="ok"、
//     lastCheckTime=now）；/healthz 返回非 "ok" 但不抛异常时**不写库**（Java 同）。
//   - 任何异常 ⇒ status=error、reason=异常 getMessage() 原样、lastCheckTime=now。
//     两类形态（Spring 真栈 + 双库 E2E 定形）：
//     传输层 I/O ⇒ `I/O error on GET request for "<url>": <cause消息>`；
//     非 2xx ⇒ `<code> <statusText> on GET request for "<url>": "<body>"`（**无** I/O 前缀）。
//     cause 消息映射 Java getMessage()==null ⇒ 字面 "null"（见 causeMessage）；
//     熔断打开时 cause 为 "cluster <id> health circuit is open, fast-fail"，
//     与原版实测库值逐字一致。
//   - 健康检查请求自身也走熔断拦截（Java 经 buildClusterRestClient）：
//     熔断打开期间每轮 fast-fail 并把上述文案写进 reason，5 分钟后放行重试。
//   - 原版 ready 时还会 evict KuboardMenu 缓存 key "0000001"；复刻侧菜单每请求
//     现算（无该缓存），无需等价物。
//
// kb_cluster 的 error 状态写入还可能来自熔断「刚刚打开」（OnCircuitJustOpened 钩子，
// 对应 Java 拦截器 handleFailure→updateClusterStatus；注意 Java 写 reason 时
// 拼了尾随空格：e.getMessage() + " "）。
package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

const healthCheckInterval = 30 * time.Second

// StartHealthWorker 启动集群健康检查循环（阻塞前的后台 goroutine）。
func (s *Services) StartHealthWorker() {
	// 熔断「刚刚打开」⇒ 写 error 状态（对应 Java 拦截器 updateClusterStatus）
	cluster.OnCircuitJustOpened = func(clusterID, apiServerURL string, cause error) {
		// Java: e.getMessage() + " "（e 为**裸**异常；getMessage()==null 时
		// 字符串拼接产出字面 "null "），保留尾随空格。
		reason := causeMessage(cause) + " "
		s.writeClusterHealth(clusterID, "error", reason, time.Now())
		logx.Debug("集群健康熔断打开", "cluster", clusterID, "url", apiServerURL, "reason", reason)
	}

	// goWorker：挂在 workerCtx 上并计入 workerWG（ISSUE-046 关停顺序）。
	// panic 隔离改由 goWorker 内部的 async.GoSafe 承担，与原 async.GoSafe 等价。
	s.goWorker(func(ctx context.Context) {
		run := func() {
			// 调度 leader 才跑健康检查（对齐原版 ClusterHealthChecker 的
			// SchedulerLeaderGate.isLeader() 前置判断）
			if !s.isLeader() {
				return
			}
			s.runHealthCheckOnce(ctx)
		}
		// 对齐原版 Spring @Scheduled(fixedRate) 无 initialDelay ⇒ **启动立即跑首轮**。
		// 旧实现 Ticker 首 tick 要等 30s，集群状态在启动后 30s 内一直停留在旧值。
		run()
		ticker := time.NewTicker(healthCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	})
}

// runHealthCheckOnce 执行一轮健康检查（对应 Java run()）。
// healthProbeTimeout 是**单次**集群健康探测的上限（/api 与 /healthz 都是小响应）。
//
// 为什么必须有界：pkg/cluster 的 http.Client 刻意没有总超时（对齐原版，
// 避免大资源列表被打成 failed）。但健康检查探的是小接口，一旦 apiserver
// 「TCP 连上但不回包」（黑洞 LB / 挂死的 TLS 终结代理），此前会永久阻塞 ⇒
// runHealthCheckOnce 是**串行**遍历所有集群的 ⇒ 一个挂死集群冻结**全部集群**
// 的健康刷新，且 worker goroutine 无法被 StopWorkers 取消。
// 加 ctx（workerCtx）+ 单次上限后，关停能穿透、故障只影响自己那一轮。
const healthProbeTimeout = 30 * time.Second

// healthCheckConcurrency 是一轮健康检查内并发探测集群的上限。
//
// 每个集群探测带 healthProbeTimeout（30s）；原实现串行遍历 ⇒ 多个失联集群
// （黑洞连接）会把整轮拖到 N×30s，其余集群（含已恢复集群）状态刷新被饿死。
// 有界并发（8）保持单集群探测语义不变，同时限制出站压力。
const healthCheckConcurrency = 8

func (s *Services) runHealthCheckOnce(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			logx.Error("检查集群健康状态失败", "panic", r)
		}
	}()

	var rows []db.TableCluster
	// Java: qw.ne("cache_health_status", ready) —— SQL `<> 'ready'`，NULL 不匹配
	if err := s.DB.
		Where("cache_health_status <> ?", "ready").
		Find(&rows).Error; err != nil {
		logx.Error("查询待健康检查集群失败", "err", err)
		return
	}
	if len(rows) == 0 {
		return
	}

	workers := min(len(rows), healthCheckConcurrency)
	jobs := make(chan int, len(rows))
	for i := range rows {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				// 每个集群探测前看一次关停信号：一个慢集群不得把整轮拖到
				// StopWorkers 超时（与串行实现的每轮检查语义一致）。
				select {
				case <-ctx.Done():
					return
				default:
				}
				s.checkOneCluster(ctx, &rows[idx])
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		logx.Info("健康检查轮次被关停中止")
	}
}

// checkOneCluster 检查单个集群（对应 Java 对单个 clusterEntity 的 try/catch）。
func (s *Services) checkOneCluster(ctx context.Context, row *db.TableCluster) {
	if ctx.Err() != nil {
		// #91：关停已开始 ⇒ 不再发起探测，也不写任何健康状态。
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, healthProbeTimeout)
	defer cancel()

	cli, err := cluster.BuildClient(row)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		s.writeClusterHealth(row.ID, "error", err.Error(), time.Now())
		return
	}

	base := cli.Host

	// GET /api（失败即走异常分支）
	if _, err := clusterHTTPGet(probeCtx, cli, base+"/api"); err != nil {
		s.failHealthCheck(ctx, row.ID, base+"/api", err, prevHealthStatus(row))
		return
	}

	// GET /healthz：仅 body == "ok" 才置 ready；非 ok 且不报错 ⇒ 不写库（Java 同）。
	// 精确比较（对齐原版 "ok".equals(resp)，不 trim）——带首尾空白的响应
	// 在 Java 侧不会被判 ready，Go 旧实现 trim 后会误判，这里收紧。
	body, err := clusterHTTPGet(probeCtx, cli, base+"/healthz")
	if err != nil {
		s.failHealthCheck(ctx, row.ID, base+"/healthz", err, prevHealthStatus(row))
		return
	}
	if ctx.Err() != nil {
		return
	}
	if body == "ok" {
		s.writeClusterHealth(row.ID, "ready", "ok", time.Now())
		// 对齐原版 ClusterHealthChecker.java:93-97：写 ready 后无条件
		// evict KuboardMenu 缓存（CRD 自定义资源菜单只取 ready 集群
		// ⇒ 不驱逐则集群恢复后其菜单要等全量同步才出现）。
		evictKubuddyMenuCache()
		logx.Debug("检查集群健康状态 success", "cluster", row.ID)
	}
}

// failHealthCheck 对应 Java catch(Throwable)：写 error + 异常 getMessage() 原样。
//
// 两类形态（Spring 真栈 + 双库 E2E 定形）：
//   - 非 2xx（RestClientResponseException 家族）⇒
//     "<code> <statusText> on GET request for \"<url>\": \"<body>\""，**不加** I/O 前缀；
//   - 传输层 I/O（ResourceAccessException）⇒
//     "I/O error on GET request for \"<url>\": <cause.getMessage()>"。
func (s *Services) failHealthCheck(ctx context.Context, clusterID, requestURL string, err error, prevStatus string) {
	// #91：workerCtx 被 StopWorkers 取消时，在飞探测会以 context canceled 返回；
	// 这是关停动作本身中止的请求，不是集群故障 ⇒ 直接返回、不写 error。
	// probeCtx 自身 30s 超时不算（父 ctx 仍存活）⇒ 照常写 error 保留真实故障。
	if ctx != nil && ctx.Err() != nil {
		logx.Debug("健康检查因关停中止，不覆盖集群健康状态", "cluster", clusterID)
		return
	}
	reason := javaExceptionMessage(requestURL, err)
	s.writeClusterHealth(clusterID, "error", reason, time.Now())
	// 分级：状态**从非 error 转成 error**（或首次失败）⇒ Warn —— 这是运维要
	// 知道的「集群掉了」事件；持续 error 每 30s 复检只记 Debug，避免刷屏。
	// 此前一律 Debug ⇒ 生产通常不开 Debug，集群不可达在日志里完全不可见。
	if prevStatus != "error" {
		logx.Warn("集群健康检查失败（状态转 error）", "cluster", clusterID, "prev", prevStatus, "reason", reason)
		return
	}
	logx.Debug("检查集群健康状态失败", "cluster", clusterID, "reason", reason)
}

// prevHealthStatus 取本轮更新前的健康状态（NULL ⇒ "unknown"）。
func prevHealthStatus(row *db.TableCluster) string {
	if row == nil || row.CacheHealthStatus == nil || *row.CacheHealthStatus == "" {
		return "unknown"
	}
	return *row.CacheHealthStatus
}

// httpStatusError 非 2xx 响应（对应 Spring DefaultResponseErrorHandler
// getErrorMessage 配方 —— 字节码常量池 + 双库 E2E 定形）：
//
//	"<code> <statusText> on GET request for \"<url>\": \"<body>\""
//
// body 为空 ⇒ ": [no body]"（无引号）；URL 去 query；body 原样包直双引号
// （LogFormatUtils.formatValue(-1, true)：不截断、不转义）。
type httpStatusError struct {
	code int
	url  string
	body string
}

func (e *httpStatusError) Error() string {
	// 配方分隔符逐字节对齐常量池：" on " + "GET" + " request" + " for \"" + url + "\"" + ": "
	head := strconv.Itoa(e.code) + " " + http.StatusText(e.code) +
		" on GET request for \"" + stripQuery(e.url) + "\": "
	if e.body == "" {
		return head + "[no body]"
	}
	return head + "\"" + e.body + "\""
}

// stripQuery 去掉 URL 的 query 部分（Spring 两个消息构造器都先 indexOf('?') 截断）。
func stripQuery(u string) string {
	if before, _, ok := strings.Cut(u, "?"); ok {
		return before
	}
	return u
}

// javaExceptionMessage 复刻 Java 异常 getMessage() 的最终文案。
func javaExceptionMessage(requestURL string, err error) string {
	if st, ok := errors.AsType[*httpStatusError](err); ok {
		return st.Error()
	}
	return fmt.Sprintf("I/O error on GET request for %q: %s", stripQuery(requestURL), causeMessage(err))
}

// causeMessage 复刻 Java cause.getMessage()（探针实测定形；Java getMessage()==null
// 时字符串拼接产出**字面 "null"**）：
//   - 熔断 fast-fail（CircuitOpenError）⇒ 原文案 passthrough；
//   - TLS 对明文端口（SSLException）⇒ "Unrecognized SSL message, plaintext connection?"；
//   - DNS 失败（ConnectException，getMessage()==null）⇒ 字面 "null"；
//   - connect 超时（HttpConnectTimeoutException）⇒ "HTTP connect timed out"；
//   - 读超时（SocketTimeoutException）⇒ "Read timed out"；
//   - connect 级失败（拒绝/网络不可达，ConnectException）⇒ 字面 "null"；
//   - 其余取传输层内层错误文本。
//
// Go 错误链形状已实测钉死（/tmp/GoErrChainProbe）：黑洞 dial 超时是
// *http.timeoutError + context.DeadlineExceeded（链里**没有** net.OpError），
// 故超时判定不能只看 net.OpError{Op:"dial"}。
func causeMessage(err error) string {
	if ce, ok := errors.AsType[*cluster.CircuitOpenError](err); ok {
		return ce.Error()
	}
	// TLS 握手碰到明文端口：Go 两种实测形态（RecordHeaderError /
	// "http: server gave HTTP response to HTTPS client"）都映射 Java SSLException 文案
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return "Unrecognized SSL message, plaintext connection?"
	}
	if strings.Contains(err.Error(), "http: server gave HTTP response to HTTPS client") {
		return "Unrecognized SSL message, plaintext connection?"
	}
	inner := err
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		inner = ue.Err
	}
	// DNS 失败 ⇒ Java ConnectException.getMessage()==null ⇒ 字面 "null"
	if _, ok := errors.AsType[*net.DNSError](inner); ok {
		return "null"
	}
	// 超时
	var ne net.Error
	if errors.As(inner, &ne) && ne.Timeout() {
		var oe *net.OpError
		if errors.As(inner, &oe) && oe.Op == "dial" {
			return "HTTP connect timed out"
		}
		if errors.Is(inner, context.DeadlineExceeded) {
			// http.Client.Timeout（黑洞 dial 未完成或响应头挂起）——
			// 健康检查场景以 connect 相位为主，对齐 Java HttpConnectTimeoutException
			return "HTTP connect timed out"
		}
		return "Read timed out"
	}
	// connect 级失败（拒绝/网络不可达）⇒ 字面 "null"
	var oe *net.OpError
	if errors.As(inner, &oe) && oe.Op == "dial" {
		return "null"
	}
	return inner.Error()
}

// clusterHTTPGet 发 GET 并读取响应体；非 2xx 视为错误（Java RestClient
// retrieve() 对非 2xx 抛 RestClientResponseException）。
func clusterHTTPGet(ctx context.Context, cli *cluster.Client, rawURL string) (string, error) {
	// ctx 有界（见 healthProbeTimeout），让挂死 apiserver 只能影响自己这一轮，
	// 且 StopWorkers 取消 workerCtx 时能立刻穿透。
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	if cli.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cli.BearerToken)
	}
	resp, err := cli.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// Java RestClient/RestTemplate 对非 2xx 抛 RestClientResponseException 子类，
		// getMessage() 形态 "<code> <statusText> on GET request for \"<url>\": \"<body>\""
		return "", &httpStatusError{code: resp.StatusCode, url: rawURL, body: string(body)}
	}
	return string(body), nil
}

// writeClusterHealth 写 kb_cluster 健康三列（status/reason/lastCheckTime）。
func (s *Services) writeClusterHealth(clusterID, status, reason string, at time.Time) {
	if err := s.DB.Model(&db.TableCluster{}).
		Where("id = ?", clusterID).
		Updates(map[string]any{
			"cache_health_status":                 status,
			"cache_health_status_reason":          reason,
			"cache_health_status_last_check_time": at,
		}).Error; err != nil {
		logx.Error("写集群健康状态失败", "cluster", clusterID, "err", err)
	}
}
