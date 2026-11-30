package service

import (
	"errors"
	"net/url"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
)

// TestApiIOFailureMessageUnified（ISSUE-014）钉住消息两形态：
// CircuitOpenError ⇒ fast-fail；其它 ⇒ ": null"；url.Error 包装穿透。
func TestApiIOFailureMessageUnified(t *testing.T) {
	const rawURL = "https://10.10.10.21:6443/api/v1"
	fast := apiIOFailureMessage("c1", rawURL, &cluster.CircuitOpenError{ClusterID: "c1"})
	if fast != `I/O error on GET request for "`+rawURL+`": cluster c1 health circuit is open, fast-fail` {
		t.Fatalf("fast-fail 文案不符: %s", fast)
	}
	nullMsg := apiIOFailureMessage("c1", rawURL, errors.New("connection refused"))
	if nullMsg != `I/O error on GET request for "`+rawURL+`": null` {
		t.Fatalf("null 文案不符: %s", nullMsg)
	}
	wrapped := &url.Error{Op: "Get", URL: rawURL, Err: &cluster.CircuitOpenError{ClusterID: "c1"}}
	if !cluster.IsCircuitOpenError(wrapped) {
		t.Fatal("url.Error 包装应穿透")
	}
}
