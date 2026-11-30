package service

import (
	"errors"
	"fmt"
	"testing"
)

// TestIsApiserverStatusError 钉住 ISSUE-089 的判据：
//
// 原版 SyncTaskFullSyncResource:146 的 updateClusterImportStatus(failed)
// 位于 **HttpStatusCodeException** 分支内 ⇒ 只有「apiserver 返回了错误状态码」
// 才把集群 import_status 置 failed；传输类失败（连接超时 / IO / 熔断 / 反序列化）
// 走异常外抛 ⇒ import_status 不动。
func TestIsApiserverStatusError(t *testing.T) {
	statusErr := &apiserverStatusError{status: 404, path: "/api/v1/pods", body: "not found"}
	wrapped := noRetryError{statusErr}

	if !isApiserverStatusError(wrapped) {
		t.Fatal("noRetryError{apiserverStatusError} 应判定为 apiserver 状态码错误")
	}
	if !isApiserverStatusError(statusErr) {
		t.Fatal("裸 apiserverStatusError 应判定为 apiserver 状态码错误")
	}
	// 错误串逐字不变（原手写循环的文案）
	want := "apiserver /api/v1/pods: 404 not found"
	if got := wrapped.Error(); got != want {
		t.Fatalf("错误串 = %q, want %q", got, want)
	}

	cases := []struct {
		name string
		err  error
	}{
		{"传输类失败", errors.New("Get \"https://10.10.10.20:6443/api/v1/pods\": dial tcp: i/o timeout")},
		{"反序列化失败", fmt.Errorf("解析列表失败: %w", errors.New("unexpected EOF"))},
		{"熔断 fast-fail", errors.New("cluster a29g4mbwn75s health circuit is open, fast-fail")},
	}
	for _, c := range cases {
		if isApiserverStatusError(c.err) {
			t.Fatalf("%s 不应判定为 apiserver 状态码错误", c.name)
		}
	}
}
