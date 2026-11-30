package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
)

// TestK8sProxyWriteFailureBody 钉住 ISSUE-091 的判据：
//
// 原版 KubeApiController 有**两条**传输失败渲染：
//
//	· GET（WebClient + emitter，KubeApiController.java:234-250）
//	    ⇒ 502 + Kuboard 信封（"连接[...]失败<异常简单名>"，响应头不带 Content-Type）；
//	· 写方法（RestTemplate，KubeApiController.java:489-493）
//	    ⇒ 502 + k8s Status 体（reason=ProxyError，Content-Type=application/octet-stream）。
//
// 复刻此前对写方法也用了 GET 分支 ⇒ 集群不可达（最常见的真实故障）时响应体形状不同。
func TestK8sProxyWriteFailureBody(t *testing.T) {
	const (
		clusterID = "a29g3g20iayo"
		upstream  = "https://10.10.10.20:6443/api/v1/namespaces/kube-system"
	)

	// 1) 熔断打开（请求被拦截器拒发）⇒ cause 是 fast-fail 文案
	got := k8sProxyWriteFailureBody("DELETE", clusterID, upstream,
		&cluster.CircuitOpenError{ClusterID: clusterID})
	want := `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure",` +
		`"message":"Kuboard proxy failed to connect to cluster: I/O error on DELETE request for ` +
		`\"https://10.10.10.20:6443/api/v1/namespaces/kube-system\": cluster ` + clusterID +
		` health circuit is open, fast-fail","reason":"ProxyError","code":502}`
	if got != want {
		t.Fatalf("熔断打开时的响应体不符\n got: %s\nwant: %s", got, want)
	}

	// 2) 真实传输失败 ⇒ cause 是 Java IOException 的 null message
	got2 := k8sProxyWriteFailureBody("POST", clusterID, upstream, errors.New("dial tcp: i/o timeout"))
	want2 := `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure",` +
		`"message":"Kuboard proxy failed to connect to cluster: I/O error on POST request for ` +
		`\"https://10.10.10.20:6443/api/v1/namespaces/kube-system\": null","reason":"ProxyError","code":502}`
	if got2 != want2 {
		t.Fatalf("传输失败时的响应体不符\n got: %s\nwant: %s", got2, want2)
	}

	// 3) 形状断言：必须是 k8s Status 体（含 reason=ProxyError / code=502），
	//    且**不是** Kuboard 信封（不应有顶层 timestamp）
	for _, body := range []string{got, got2} {
		for _, must := range []string{`"kind":"Status"`, `"apiVersion":"v1"`, `"status":"Failure"`,
			`"reason":"ProxyError"`, `"code":502`, `"metadata":{}`} {
			if !strings.Contains(body, must) {
				t.Fatalf("响应体缺少 %s：%s", must, body)
			}
		}
		if strings.Contains(body, `"timestamp"`) {
			t.Fatalf("写方法失败体不应带 Kuboard 信封的 timestamp：%s", body)
		}
	}
}
