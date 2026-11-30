package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// 日志流向上游 apiserver 请求必须带上集群凭据。
//
// 缺陷形态（2026-11-30 实测）：logstream handler 构造上游请求后从未设置
// Authorization 头 ⇒ apiserver 收到匿名请求 ⇒ 返 401 Unauthorized。
// ★ 迷惑之处：401 响应体是 **K8s Status**（{"kind":"Status",...,"reason":"Unauthorized"}）
// 而不是本服务的错误文案 ⇒ 极易被误判成「RBAC 不通过 / 集群 token 失效」。
//
// 判据：假上游收到 Authorization: Bearer <集群凭据>（假库行的 import_secret_info）。
// 变异验证：把 biz/service/logstream_server.go 里设置该头的两行删掉，本用例必红。
func TestLogStreamHandler_SendsClusterCredentialToUpstream(t *testing.T) {
	cf := newWSClusterFixture(t)
	clusterID := cf.clusterID

	// 假上游：记录收到的 Authorization 头。
	var gotAuth atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "fake-log-line\n")
	}))
	defer up.Close()

	fake := &wsFakeDB{
		clusterID:  clusterID,
		clusterURL: up.URL,
		authRows: map[string][]wsFakeAuthRow{
			"u-log": {{
				scopeCluster:   cf.clusterKey,
				scopeNamespace: wsNamespace,
				roleScopeType:  "namespace",
				roleRules:      wsRoleRule("pods/log", "get"),
			}},
		},
	}
	svc := wsTestServices(t, fake)
	kp := wsTestKeyPair(t)

	ts := httptest.NewServer(http.HandlerFunc(svc.handleLogStream))
	defer ts.Close()

	resp := wsDoLogStream(t, ts.URL, clusterID, wsTestToken(t, kp, "u-log"))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("有 pods/log+get 授权的用户应被放行，实际 %d", resp.StatusCode)
	}

	v, _ := gotAuth.Load().(string)
	// 假库的 import_type=token、import_secret_info="fake-token"
	// ⇒ BuildClient 走 token 分支 ⇒ 客户端 BearerToken="fake-token"。
	if want := "Bearer fake-token"; v != want {
		t.Fatalf("上游未收到集群凭据：Authorization=%q，期望 %q（缺该头 ⇒ apiserver 返 401 Unauthorized）", v, want)
	}
}
