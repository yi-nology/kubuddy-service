package service

// k8s-api 代理的 **502 连接失败**响应口径（2026-11-28 对拍台活体取证）。
//
// 原版实测（kb-orig@19080，打到不可达 apiserver 的集群行）：
//
//	HTTP/1.1 502 （**无 Content-Type**）
//	{"message":"连接[deadbeef0001 - https://127.0.0.1:1]失败java.net.ConnectException",
//	 "code":502,"timestamp":"..."}
//
// 两处口径点：
//  1. message 后缀是**底层异常的简单名**（Spring 的 WebClientRequestException：
//     底层 message==null ⇒ 只取 clazz.getSimpleName()）⇒ "java.net.ConnectException"；
//     复刻此前拼 Go 的 err.Error()（带 URL 与 Go 措辞）。
//  2. 这条 502 **不带 Content-Type**（原版的 WebFlux emitter 分支；对比全局
//     异常处理器的 404/400 都带 application/json）。
//     影响面不是洁癖：client-go 的 newUnstructuredResponseError 只在
//     isTextResponse（Content-Type 为空或 text/*）时把响应体嵌进错误消息，
//     否则一律 "unknown" ⇒ helm CLI 读到的错误会从
//     "an error on the server (\"{...原文...}\") has prevented ..." 退化成
//     "an error on the server (\"unknown\") has prevented ..."。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestK8sProxyBadGatewayTextMatchesOriginal 钉代理 502 的 message 与 Content-Type。
func TestK8sProxyBadGatewayTextMatchesOriginal(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	// 127.0.0.1:1 ⇒ 连接被拒（Connection refused）⇒ 底层异常是 ConnectException。
	fixInsertCluster(t, d, "c-dead", "dead-cluster", "https://127.0.0.1:1")

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/k8s-api/c-dead/api/v1/namespaces")
	s.k8sProxy(context.Background(), c, &model.KubeApiControllerGetReq{ClusterId: "c-dead"}, http.MethodGet)

	if got := c.Response.StatusCode(); got != http.StatusBadGateway {
		t.Fatalf("状态码 = %d, want 502 (body=%s)", got, c.Response.Body())
	}
	if ct := c.Response.Header.Get("Content-Type"); ct != "" {
		t.Fatalf("Content-Type = %q, want 空（原版这条 502 不带 Content-Type）", ct)
	}
	var body struct {
		Message string `json:"message"`
		Code    int    `json:"code"`
	}
	if err := json.Unmarshal(c.Response.Body(), &body); err != nil {
		t.Fatalf("解析响应失败: %v (body=%s)", err, c.Response.Body())
	}
	want := "连接[c-dead - https://127.0.0.1:1]失败java.net.ConnectException"
	if body.Message != want {
		t.Fatalf("message = %q, want %q（原版实测：Spring 异常简单名）", body.Message, want)
	}
	if body.Code != http.StatusBadGateway {
		t.Fatalf("信封 code = %d, want 502", body.Code)
	}
}
