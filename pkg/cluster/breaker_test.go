package cluster

import (
	"errors"
	"net/url"
	"testing"
	"time"
)

// TestCircuitWindowThreshold 钉住滑动窗口语义（对齐 Java State.recordFailure）：
// 窗口内第 3 次失败开熔断；成功复位；窗口外旧失败不计入。
func TestCircuitWindowThreshold(t *testing.T) {
	st := &circuitState{}
	base := time.Now().UnixMilli()

	if justOpened := st.recordFailure(base); justOpened {
		t.Fatal("第 1 次失败不应开熔断")
	}
	if justOpened := st.recordFailure(base + 1000); justOpened {
		t.Fatal("第 2 次失败不应开熔断")
	}
	if st.isOpen(base + 1000) {
		t.Fatal("阈值未到应保持关闭")
	}
	if justOpened := st.recordFailure(base + 2000); !justOpened {
		t.Fatal("第 3 次失败应开熔断")
	}
	if !st.isOpen(base + 2000) {
		t.Fatal("刚打开应 isOpen")
	}
	// open 5min 内 isOpen，超时关闭
	if st.isOpen(base + 2000 + 5*60*1000) {
		t.Fatal("5 分钟后应关闭")
	}
	// 成功复位
	st.recordFailure(base + 3000) // 重新累积
	st.reset()
	if st.isOpen(base + 4000) {
		t.Fatal("成功复位后应关闭")
	}
	// 窗口外旧失败不计入（2 次 6 分钟前 + 1 次现在 ⇒ 不开）
	st2 := &circuitState{}
	_ = st2.recordFailure(base - 6*60*1000)
	_ = st2.recordFailure(base - 6*60*1000 + 1000)
	if justOpened := st2.recordFailure(base); justOpened {
		t.Fatal("窗口外旧失败不应计入阈值")
	}
}

// TestCircuitOpenErrorUnwrap url.Error 包装下 errors.As 仍可穿透
// （http.Client 会把 RoundTrip 错误包成 *url.Error——消息层判定依赖这一点）。
func TestCircuitOpenErrorUnwrap(t *testing.T) {
	orig := &CircuitOpenError{ClusterID: "c1"}
	wrapped := &url.Error{Op: "Get", URL: "https://x", Err: orig}
	if !IsCircuitOpenError(wrapped) {
		t.Fatal("url.Error 包装后应仍识别为 CircuitOpenError")
	}
	if IsCircuitOpenError(errors.New("connection refused")) {
		t.Fatal("普通 IO 错误不应识别为熔断")
	}
	if IsCircuitOpenError(nil) {
		t.Fatal("nil 不应识别为熔断")
	}
}
