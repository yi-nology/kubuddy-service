package service

// kubuddy#10：importSecretInfo 内容格式错误时的错误渲染分流。
//
// 实测（2026-12-13，v0.1.1-71-g64c7a7a）：importType=kubeconfig 却传入完整
// kubeconfig YAML/JSON（kubectl 导出原样）时 json.Unmarshal 失败，BuildClient
// 明确返回「解析集群 … 的 kubeconfig 失败: …」，但导入路径把 err 吞掉、统一
// 渲染成 `I/O error on GET request for "…/version": null` —— 报错指向根本没
// 发出的请求，排查方向被带偏到网络/TLS/证书。
//
// 钉四点：
//  1. 构造阶段失败 ⇒ 400（对齐原版 KuboardException.BAD_REQUEST）+ 消息含真实根因
//     （kubeconfig 失败），不含 I/O error 文案；
//  2. 请求阶段失败（客户端建得起来、GET /version 打不通）⇒ 保持原版 I/O 文案
//     （复刻口径不动，不误伤）；
//  3. clusterK8sVersion 用 clientBuildError 类型区分两阶段（errors.As 可辨）；
//  4. handler 面两条路径的状态码分别钉住：构造 400 / 请求 500。

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// fullKubeconfigText 模拟 kubectl 导出的完整 kubeconfig 形态（含 clusters/contexts/users）。
const fullKubeconfigText = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: Q0E=
    server: https://127.0.0.1:6443
  name: kind
contexts:
- context:
    cluster: kind
    user: kind
  name: kind
current-context: kind
kind: Config
users:
- name: kind
  user:
    client-certificate-data: Q0VSVA==
    client-key-data: S0VZ
`

func importSecretSpec(secret string) *clusterSpecBody {
	return &clusterSpecBody{
		ImportType:       strPtr("kubeconfig"),
		ImportSecretInfo: strPtr(secret),
		APIServerURL:     strPtr("https://127.0.0.1:6443"),
	}
}

// TestClusterK8sVersionWrapsBuildStageError 钉「构造阶段失败 = clientBuildError」。
func TestClusterK8sVersionWrapsBuildStageError(t *testing.T) {
	s := newClusterClientServices(t)

	_, err := s.clusterK8sVersion(importSecretSpec(fullKubeconfigText), "kc-bad")
	if err == nil {
		t.Fatal("完整 kubeconfig 文本（非精简四字段 JSON）构造客户端竟成功了")
	}
	buildErr, ok := errors.AsType[*clientBuildError](err)
	if !ok {
		t.Fatalf("构造阶段失败应是 *clientBuildError，got %T: %v", err, err)
	}
	if buildErr.err == nil {
		t.Fatal("clientBuildError 不应包 nil")
	}
	if !strings.Contains(err.Error(), "kubeconfig 失败") {
		t.Errorf("错误应含 BuildClient 真实根因，got %q", err.Error())
	}
}

// TestClusterK8sVersionRequestStageErrorStaysPlain 钉「请求阶段失败不包 clientBuildError」。
func TestClusterK8sVersionRequestStageErrorStaysPlain(t *testing.T) {
	s := newClusterClientServices(t)

	// 精简 JSON 只带 token（CA/客户端证书字段缺省 ⇒ 构造阶段不解析它们，成功）；
	// apiserver 指向必然打不通的环回端口 ⇒ GET /version 失败（请求阶段）。
	secret := `{"token":"dG9r"}`
	_, err := s.clusterK8sVersion(importSecretSpec(secret), "kc-unreachable")
	if err == nil {
		t.Fatal("打不通的 apiserver 竟返回成功")
	}
	if _, ok := errors.AsType[*clientBuildError](err); ok {
		t.Fatalf("请求阶段失败不应是 clientBuildError，got %v", err)
	}
}

// TestImportClusterFullKubeconfigSurfacesRealCause 钉 handler 面：
// 导入完整 kubeconfig ⇒ 400 + 真实根因，不再渲染不存在的 /version I/O 错误。
//
// 状态码依据原版 ClientBuilderUtils.getSslContext：kubeconfig 形态下解析失败抛
// KuboardException(BAD_REQUEST, 真实消息) ⇒ HTTP 400（不是 500）。
func TestImportClusterFullKubeconfigSurfacesRealCause(t *testing.T) {
	s := newClusterClientServices(t)

	body := `{"metadata":{"name":"kc-bad"},"spec":{"importType":"kubeconfig",` +
		`"importSecretInfo":` + jsonString(fullKubeconfigText) + `,` +
		`"apiServerUrl":"https://127.0.0.1:6443"}}`
	c := newHelmFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster")
	c.Request.SetBodyString(body)

	s.importCluster(context.Background(), c)

	if got := c.Response.StatusCode(); got != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", got, c.Response.Body())
	}
	got := string(c.Response.Body())
	if !strings.Contains(got, "kubeconfig 失败") {
		t.Errorf("响应应含真实根因「kubeconfig 失败」，got %s", got)
	}
	if strings.Contains(got, "I/O error on GET request") {
		t.Errorf("请求未发出不得渲染 /version I/O 错误文案，got %s", got)
	}
	// 错误消息里的集群名必须是真实名（请求体的 metadata.name），不得是内部占位符
	if !strings.Contains(got, "kc-bad") {
		t.Errorf("错误消息应含真实集群名 kc-bad，got %s", got)
	}
	if strings.Contains(got, "集群 test ") {
		t.Errorf("错误消息不得出现内部占位符「test」，got %s", got)
	}
}

// TestImportClusterUnreachableAPIServerKeepsIOError 钉 handler 面「不误伤」：
// 客户端建得起来但 GET /version 打不通 ⇒ 保持原版 RestClientException 形态
// （500 + I/O error on GET request for "<url>/version": null）。
func TestImportClusterUnreachableAPIServerKeepsIOError(t *testing.T) {
	s := newClusterClientServices(t)

	// 精简四字段 JSON（只带 token）⇒ 构造阶段成功；环回端口必然拒连 ⇒ 请求阶段失败。
	body := `{"metadata":{"name":"kc-unreachable"},"spec":{"importType":"kubeconfig",` +
		`"importSecretInfo":` + jsonString(`{"token":"dG9r"}`) + `,` +
		`"apiServerUrl":"https://127.0.0.1:6443"}}`
	c := newHelmFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster")
	c.Request.SetBodyString(body)

	s.importCluster(context.Background(), c)

	if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
	}
	got := string(c.Response.Body())
	if !strings.Contains(got, "I/O error on GET request") {
		t.Errorf("请求阶段失败应保持原版 I/O 文案，got %s", got)
	}
	if strings.Contains(got, "kubeconfig 失败") {
		t.Errorf("构造成功时不得出现 kubeconfig 解析错误，got %s", got)
	}
}

// jsonString 把文本转成 JSON 字符串字面量（测试内避免再引 encoding/json）。
func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(` `)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
