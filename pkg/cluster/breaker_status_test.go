package cluster

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// 本文件钉住 issue #30 判据 2 的**熔断失败判据**（相对原版 Java 的行为变更）：
//
//	网络错误 ⇒ 计失败
//	5xx      ⇒ 计失败（但响应原样交回调用方）
//	4xx      ⇒ 既不计失败、也不复位
//	2xx/3xx  ⇒ 成功复位
//
// 与 pkg/cluster/breaker_test.go 的分工：那边钉**状态机**（窗口/阈值/复位/错误
// 穿透），这边钉**判据**（哪些响应算失败）。

// resetBreaker 复位某集群的熔断状态（测试之间隔离）。
func resetBreaker(id string) { RecordCircuitSuccess(id) }

// TestBreakerCounts5xxAsFailure 同一集群 5 分钟内 3 次 5xx ⇒ 打开熔断。
func TestBreakerCounts5xxAsFailure(t *testing.T) {
	id := "brk-5xx-count"
	defer resetBreaker(id)

	stub := &stubRoundTripper{statuses: []int{500}}
	bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}

	for i := range 3 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("第 %d 次不应报错（真实响应交回调用方）: %v", i+1, err)
		}
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("状态码应保持 500，实际 %d", resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
	if !CircuitIsOpen(id) {
		t.Fatal("3 次 5xx 应打开熔断")
	}
	// 打开后 ⇒ fast-fail 且不再发请求。
	before := stub.attempts
	resp, err := bt.RoundTrip(newGetReq(t))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !IsCircuitOpenError(err) {
		t.Fatalf("熔断打开时应 fast-fail，实际 err=%v", err)
	}
	if stub.attempts != before {
		t.Fatalf("熔断打开后不应再发请求（实际多发 %d 次）", stub.attempts-before)
	}
}

// TestBreakerIgnores4xx 4xx **不计熔断失败** ⇒ 连打 5 次也不打开。
func TestBreakerIgnores4xx(t *testing.T) {
	id := "brk-4xx-ignore"
	defer resetBreaker(id)

	stub := &stubRoundTripper{statuses: []int{404}}
	bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}

	for range 5 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		_ = resp.Body.Close()
	}
	if CircuitIsOpen(id) {
		t.Fatal("4xx 不应触发熔断")
	}
}

// TestBreaker4xxDoesNotResetFailureCount 4xx 是**中性**的：既不计失败也不复位
// ⇒ 「5xx、5xx、404、5xx」仍能在第 3 次失败时打开熔断。
//
// 为什么不是「4xx 复位」：复位会让「5xx、5xx、404」永远攒不到阈值 ⇒ 对端明明
// 在持续 5xx，熔断却永远打不开。
func TestBreaker4xxDoesNotResetFailureCount(t *testing.T) {
	id := "brk-4xx-neutral"
	defer resetBreaker(id)

	stub := &stubRoundTripper{statuses: []int{500, 500, 404, 500}}
	bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}

	for range 3 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		_ = resp.Body.Close()
	}
	if CircuitIsOpen(id) {
		t.Fatal("2 次 5xx + 1 次 404 不应打开熔断")
	}
	resp, err := bt.RoundTrip(newGetReq(t))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	_ = resp.Body.Close()
	if !CircuitIsOpen(id) {
		t.Fatal("第 3 次失败（5xx）应打开熔断（404 未复位计数）")
	}
}

// TestBreakerSuccessResets 2xx ⇒ 复位 ⇒ 之前的失败不再计入。
func TestBreakerSuccessResets(t *testing.T) {
	id := "brk-success-reset"
	defer resetBreaker(id)

	stub := &stubRoundTripper{statuses: []int{500, 500, 200, 500, 500}}
	bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}

	for range 3 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		_ = resp.Body.Close()
	}
	if CircuitIsOpen(id) {
		t.Fatal("2 次 5xx 后有 1 次成功 ⇒ 不应打开熔断")
	}
	for range 2 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		_ = resp.Body.Close()
	}
	if CircuitIsOpen(id) {
		t.Fatal("成功后计数已复位，2 次 5xx 不应打开熔断")
	}
}

// TestBreakerCountsNetworkError 网络错误（传输层失败）计失败。
func TestBreakerCountsNetworkError(t *testing.T) {
	id := "brk-net-error"
	defer resetBreaker(id)

	stub := &stubRoundTripper{errs: []error{errors.New("dial tcp: 连接被拒绝")}}
	bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}

	for range 3 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatal("网络错误应原样返回")
		}
	}
	if !CircuitIsOpen(id) {
		t.Fatal("3 次网络错误应打开熔断")
	}
}

// TestBreakerJustOpenedCallback 熔断刚打开时回调 OnCircuitJustOpened
// （写 kb_cluster 的 error 状态）。
func TestBreakerJustOpenedCallback(t *testing.T) {
	id := "brk-callback"
	defer resetBreaker(id)

	var gotID, gotURL string
	var gotErr error
	OnCircuitJustOpened = func(clusterID, apiServerURL string, cause error) {
		gotID, gotURL, gotErr = clusterID, apiServerURL, cause
	}
	t.Cleanup(func() { OnCircuitJustOpened = nil })

	stub := &stubRoundTripper{statuses: []int{500}}
	bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}

	for range 3 {
		resp, err := bt.RoundTrip(newGetReq(t))
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		_ = resp.Body.Close()
	}
	if gotID != id {
		t.Fatalf("回调应带 clusterID=%s，实际 %q", id, gotID)
	}
	if gotURL != "https://api.example.com" {
		t.Fatalf("回调应带 apiserver URL，实际 %q", gotURL)
	}
	if gotErr == nil {
		t.Fatal("回调应带触发原因")
	}
}

// #85：请求上下文取消/超时不计熔断失败（浏览器断开/日志流关闭/关停会触发）。
func TestBreakerIgnoresContextCanceled(t *testing.T) {
	id := "brk-ctx-cancel"
	defer resetBreaker(id)
	OnCircuitJustOpened = func(string, string, error) {
		t.Fatal("ctx 取消不应触发熔断回调")
	}
	t.Cleanup(func() { OnCircuitJustOpened = nil })

	for _, err := range []error{context.Canceled, context.DeadlineExceeded} {
		stub := &stubRoundTripper{errs: []error{err, err, err, err, err}}
		bt := &breakerTransport{clusterID: id, apiServerURL: "https://api.example.com", base: stub}
		for range 5 {
			resp, got := bt.RoundTrip(newGetReq(t))
			if got == nil {
				t.Fatalf("ctx 错误应原样返回，实际 nil")
			}
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
		}
	}
	if CircuitIsOpen(id) {
		t.Fatal("5 次 context 取消/超时不应打开熔断")
	}
}
