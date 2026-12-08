package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// 日志流必须把浏览器侧的 container 参数透传给上游 apiserver。
//
// 缺陷形态（2026-12-09 缺口扫描发现）：前端 views/k8s/api/pods/terminal/
// K8sTerminalLogs.vue 早已把 container 放进 /k8s-ws/logstream 的 query
// （容器下拉 @change 直接 reload 重连），但后端 handler 只读
// clusterId/namespace/podName/tailLines，container 被静默丢弃。
// ★ 后果不是"看起来还能用"：Pod 有多个容器时 apiserver 收到不带 container
//
//	的 pods/log 请求会直接回 400「a container name must be specified for
//	pod <pod>, choose one of: [...]」⇒ 多容器 Pod 的日志页只剩一条错误。
//
// 判据：假上游收到的 query 里 container 就是浏览器给的那个值，且 follow
// 仍是 true（不能被 container 里的 & 改写）。
// 变异验证：把 biz/service/logstream_server.go 里 upQuery.Set("container",
// containerName) 那段删掉，本用例的两个 container 分支必红。
func TestLogStreamHandler_ForwardsContainerToUpstream(t *testing.T) {
	cf := newWSClusterFixture(t)

	// 假上游：记录收到的原始 query，并回一行日志让泵出循环正常结束。
	var gotRawQuery string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRawQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "fake-log-line\n")
	}))
	defer up.Close()

	fake := &wsFakeDB{
		clusterID:  cf.clusterID,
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

	for _, tc := range []struct {
		name         string
		container    string
		wantPresent  bool
		wantFollowOK bool
	}{
		{name: "不带 container ⇒ 上游也不带", container: "", wantPresent: false},
		{name: "单容器名原样透传", container: "app", wantPresent: true},
		{
			name:         "container 里的 & 只属于 container，不能改写 follow",
			container:    "x&follow=false",
			wantPresent:  true,
			wantFollowOK: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotRawQuery = ""
			q := url.Values{}
			q.Set("clusterId", cf.clusterID)
			q.Set("namespace", wsNamespace)
			q.Set("podName", wsPodName)
			if tc.container != "" {
				q.Set("container", tc.container)
			}
			req, err := http.NewRequest(http.MethodGet, ts.URL+"/k8s-ws/logstream?"+q.Encode(), nil)
			if err != nil {
				t.Fatalf("构造请求失败: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+wsTestToken(t, kp, "u-log"))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("请求失败: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("有 pods/log+get 授权的用户应被放行，实际 %d", resp.StatusCode)
			}

			upQ, err := url.ParseQuery(gotRawQuery)
			if err != nil {
				t.Fatalf("上游 query 解析失败: %v（raw=%q）", err, gotRawQuery)
			}
			if got := upQ.Get("follow"); got != "true" {
				t.Fatalf("上游 follow 被改写：%q（raw=%q）", got, gotRawQuery)
			}
			if got := upQ.Get("tailLines"); got != "2000" {
				t.Fatalf("上游 tailLines 缺省应为 2000，实际 %q", got)
			}
			if tc.wantPresent {
				if got := upQ.Get("container"); got != tc.container {
					t.Fatalf("上游 container=%q，期望 %q（raw=%q）", got, tc.container, gotRawQuery)
				}
			} else if _, has := upQ["container"]; has {
				t.Fatalf("浏览器未给 container 时上游不应带该参数：raw=%q", gotRawQuery)
			}
		})
	}
}
