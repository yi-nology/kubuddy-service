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
// ⚠️ **判据变更（issue #30 判据 2，与原版 Java 不同）**：原版只把**传输层 IO
// 异常**记为失败、HTTP 非 2xx 一律不触发熔断；issue #30 要求「4xx 不计熔断失败、
// 5xx/网络错误计失败」⇒ 5xx 从「复位」改为「计失败」。
//
//	· 网络错误 ⇒ 计失败；
//	· 5xx ⇒ 计失败（但**响应原样交回调用方**：不改成 error ⇒ 调用方的错误
//	  语义 / 文案 / 状态码逐字不变）；
//	· 4xx ⇒ **既不计失败、也不复位**（对端活着且给出了确定性答复；复位会让
//	  「5xx、5xx、404」永远攒不到阈值 ⇒ 反而打不开熔断）；
//	· 2xx / 3xx ⇒ 成功复位。
//
// ⚠️ **偏离声明（影响面）**：这是相对原版 Java 的**行为变更** —— 同一集群 5 分钟内
// 连续 3 次 5xx ⇒ 该集群的后续请求 fast-fail 5 分钟（此前不会）。819 例黄金对拍
// 矩阵是本地/手工台架（不在 CI）⇒ 若对拍期间 apiserver 返回 5xx，后续请求会从
// 「真实 5xx」变成「circuit is open」⇒ 对拍需在 apiserver 健康时进行。
package cluster

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/obs"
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

// ResetCircuit 复位指定集群的熔断状态（清失败队列、关熔断）。
//
// 存在的理由：熔断是**进程级全局**状态（按 clusterID 维护）⇒
//
//	① 运维手动复位（集群恢复后不必干等 5 分钟）；
//	② 测试夹具在每个用例前复位（issue #30 起 5xx 也计失败 ⇒ 用例里的 5xx
//	   会累积成熔断打开，跨用例残留会让后续用例全部 fast-fail）。
func ResetCircuit(clusterID string) {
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
		obs.ObserveAPIServerRequest(t.clusterID, "circuit_open")
		return nil, &CircuitOpenError{ClusterID: t.clusterID}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		// 调用方上下文取消/超时不是上游故障（#85）：浏览器断开标签页、日志流关闭、
		// 服务关停都会让 RoundTrip 返回 context.Canceled / DeadlineExceeded；计入熔断
		// 会被正常运维操作误打开熔断并把集群写成 error。这类错误不计数也不复位。
		if req.Context().Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			obs.ObserveAPIServerRequest(t.clusterID, "canceled")
			return nil, err
		}
		// 传输层错误（网络错误）⇒ 计失败（issue #30 判据 2）。
		obs.ObserveAPIServerRequest(t.clusterID, "io_error")
		t.recordFailure(err)
		return nil, err
	}
	switch {
	case resp.StatusCode >= 500:
		// 5xx ⇒ 计失败（issue #30 判据 2）；但**响应原样交回调用方**
		// （不改成 error）⇒ 调用方的状态码 / 文案 / 语义逐字不变。
		obs.ObserveAPIServerRequest(t.clusterID, "server_error")
		t.recordFailure(fmt.Errorf("apiserver 返回 %d", resp.StatusCode))
	case resp.StatusCode >= 400:
		// 4xx ⇒ **既不计失败、也不复位**（理由见文件头的「判据变更」块）。
		obs.ObserveAPIServerRequest(t.clusterID, "client_error")
	default:
		// 2xx / 3xx ⇒ 成功复位。
		obs.ObserveAPIServerRequest(t.clusterID, "success")
		RecordCircuitSuccess(t.clusterID)
	}
	return resp, nil
}

// recordFailure 记录一次失败，并在熔断「刚刚打开」时回调 OnCircuitJustOpened
// （写 kb_cluster 的 error 状态）。
func (t *breakerTransport) recordFailure(cause error) {
	if justOpened := RecordCircuitFailure(t.clusterID); justOpened && OnCircuitJustOpened != nil {
		OnCircuitJustOpened(t.clusterID, t.apiServerURL, cause)
	}
}

// IsCircuitOpenError 判断错误链中是否含熔断快速失败错误。
func IsCircuitOpenError(err error) bool {
	var ce *CircuitOpenError
	return errors.As(err, &ce)
}
