// 集群健康熔断器 —— 对齐原版 cn.kuboard.cluster.client.RestTemplateInterceptorHealthGuard。
//
// 语义（逐条对照 Java 实现）：
//   - 全局按 clusterId 维护一个 State：失败时间戳队列 + openedUntil；
//   - 5 分钟窗口内累计 3 次失败 ⇒ 熔断打开 5 分钟（打开时清空失败队列）；
//   - 打开期间请求直接抛出 "cluster <id> health circuit is open, fast-fail"
//     （**不**记录失败），对应 Java intercept() 的 isOpen 分支；
//   - 成功 ⇒ reset（清队列、关熔断）；
//   - 熔断「刚刚打开」的那次失败（justOpened）回调 OnCircuitJustOpened，
//     对应 Java handleFailure → updateClusterStatus（写 error 状态；
//     注意 Java 写的 reason 是 e.getMessage() + " "，**带尾随空格**）。
//
// 与 Java 相同，拦截层只把**传输层 IO 异常**记为失败；HTTP 非 2xx 响应不触发熔断。
package cluster

import (
	"errors"
	"net/http"
	"sync"
	"time"
)

const (
	breakerFailureThreshold = 3
	breakerWindow           = 5 * time.Minute
	breakerOpen             = 5 * time.Minute
)

// CircuitOpenError 熔断打开时快速失败的错误（文案与 Java IOException 一致）。
type CircuitOpenError struct {
	ClusterID string
}

func (e *CircuitOpenError) Error() string {
	return "cluster " + e.ClusterID + " health circuit is open, fast-fail"
}

// OnCircuitJustOpened 熔断「刚刚打开」时的回调（写 kb_cluster error 状态）。
// 由 biz/service 注入（对应 Java 拦截器内经 ApplicationContext 取 ClusterMapper 落库）。
// 参数：clusterID、apiServerURL、触发错误。
var OnCircuitJustOpened func(clusterID, apiServerURL string, cause error)

// circuitState 对应 Java ClusterHealthBreaker.State。
type circuitState struct {
	mu                sync.Mutex
	failureTimestamps []int64 // 对应 ConcurrentLinkedDeque<Long>，升序
	openedUntil       int64   // epoch 毫秒；0 = 未打开
}

// healthBreaker 对应 Java 的 static CLUSTER_BREAKER（进程级全局）。
var healthBreaker = struct {
	mu     sync.Mutex
	states map[string]*circuitState
}{states: map[string]*circuitState{}}

func breakerState(clusterID string) *circuitState {
	healthBreaker.mu.Lock()
	defer healthBreaker.mu.Unlock()
	s, ok := healthBreaker.states[clusterID]
	if !ok {
		s = &circuitState{}
		healthBreaker.states[clusterID] = s
	}
	return s
}

func (s *circuitState) isOpen(now int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openedUntil > now
}

// recordFailure 对应 State.recordFailure(now, windowMs, threshold, openMs)。
func (s *circuitState) recordFailure(now int64) (justOpened bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	windowStart := now - breakerWindow.Milliseconds()
	for len(s.failureTimestamps) != 0 && s.failureTimestamps[0] < windowStart {

		s.failureTimestamps = s.failureTimestamps[1:]
	}
	s.failureTimestamps = append(s.failureTimestamps, now)
	if len(s.failureTimestamps) >= breakerFailureThreshold {
		s.failureTimestamps = nil
		s.openedUntil = now + breakerOpen.Milliseconds()
		return true
	}
	return false
}

func (s *circuitState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failureTimestamps = nil
	s.openedUntil = 0
}

// CircuitIsOpen 查询熔断是否打开（对应 ClusterHealthBreaker.isOpen）。
func CircuitIsOpen(clusterID string) bool {
	return breakerState(clusterID).isOpen(time.Now().UnixMilli())
}

// RecordCircuitSuccess 记录成功并复位（对应 recordSuccess）。
func RecordCircuitSuccess(clusterID string) {
	breakerState(clusterID).reset()
}

// RecordCircuitFailure 记录失败并返回是否「刚刚打开」（对应 recordFailureAndCheckOpened）。
func RecordCircuitFailure(clusterID string) (justOpened bool) {
	return breakerState(clusterID).recordFailure(time.Now().UnixMilli())
}

// breakerTransport 挂在集群 HTTP 客户端上（对应 Java 拦截器挂在共享 RestTemplate 上，
// 对该集群**所有**出站请求生效：k8s-api / proxy / mcp / 健康检查一视同仁）。
type breakerTransport struct {
	clusterID    string
	apiServerURL string
	base         http.RoundTripper
}

func (t *breakerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if CircuitIsOpen(t.clusterID) {
		// Java：isOpen ⇒ 直接抛 IOException，**不**经过 execution.execute、**不**记录失败
		return nil, &CircuitOpenError{ClusterID: t.clusterID}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		if justOpened := RecordCircuitFailure(t.clusterID); justOpened && OnCircuitJustOpened != nil {
			OnCircuitJustOpened(t.clusterID, t.apiServerURL, err)
		}
		return nil, err
	}
	RecordCircuitSuccess(t.clusterID)
	return resp, nil
}

// IsCircuitOpenError 判断错误链中是否含熔断快速失败错误。
func IsCircuitOpenError(err error) bool {
	var ce *CircuitOpenError
	return errors.As(err, &ce)
}
