package service

// /k8s-api 无限流（watch=true / follow=true）流式透传回归（#106 / #110）。

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestK8sProxyIsStreaming 钉住流式判定口径。
func TestK8sProxyIsStreaming(t *testing.T) {
	cases := []struct {
		name   string
		method string
		query  string
		want   bool
	}{
		{"watch=true 任意资源", http.MethodGet, "watch=true", true},
		{"watch=1 等价", http.MethodGet, "watch=1", true},
		{"watch=true 带其它参数", http.MethodGet, "labelSelector=a%3Db&watch=true&resourceVersion=1", true},
		{"follow=true 日志流", http.MethodGet, "follow=true&tailLines=100", true},
		{"follow=true 非 /log 路径也按流式", http.MethodGet, "follow=true", true},
		{"watch=false 非流式", http.MethodGet, "watch=false", false},
		{"普通 list", http.MethodGet, "", false},
		{"普通 get 带 query", http.MethodGet, "limit=10", false},
		{"POST watch=true 非流式", http.MethodPost, "watch=true", false},
		{"DELETE follow=true 非流式", http.MethodDelete, "follow=true", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := k8sProxyIsStreaming(tc.method, tc.query); got != tc.want {
				t.Fatalf("k8sProxyIsStreaming(%s, %q) = %v, want %v", tc.method, tc.query, got, tc.want)
			}
		})
	}
}

// TestK8sProxyWatchStreamsWithoutBuffering 钉住 #106：
// GET ?watch=true 必须走 hijack 流式透传并立刻返回；修复前该请求会落进
// io.ReadAll 全量缓冲（面对无限流永不返回、客户端 0 字节）。
func TestK8sProxyWatchStreamsWithoutBuffering(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})

	release := make(chan struct{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"type\":\"ADDED\"}\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// 模拟无限 watch 流：一直不结束，直到测试显式放行或客户端取消。
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/k8s-api/c1/api/v1/namespaces/ns/pods?watch=true")
	done := make(chan struct{})
	go func() {
		s.k8sProxy(context.Background(), c, &k8s.KubeApiControllerGetReq{ClusterId: "c1"}, http.MethodGet)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("watch=true 请求被 io.ReadAll 阻塞：未走流式 hijack 透传")
	}
	if !c.Hijacked() {
		t.Fatal("watch=true 响应应走 hijack 流式透传")
	}
}

// TestK8sProxyStreamMaxDurationIs600s 钉住 #110 的总时长上限口径与原版一致（600000ms）。
func TestK8sProxyStreamMaxDurationIs600s(t *testing.T) {
	if k8sProxyStreamMaxDuration != 10*time.Minute {
		t.Fatalf("k8sProxyStreamMaxDuration = %s, want 10m", k8sProxyStreamMaxDuration)
	}
}
