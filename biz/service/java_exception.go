package service

import (
	"crypto/tls"
	"errors"
	"net"
	"net/url"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
)

// javaExceptionSimpleName 把 Go 传输层错误映射成原版（Spring WebClient）抛出的
// 异常**简单名**，用于复刻 k8s-api 代理 502 的错误文案。
//
// 原版取证（cn/kuboard/k8s/api/KubeApiController.java:240-243）：
//
//	responseStatus.setStatus(HttpStatus.BAD_GATEWAY.value());
//	KuboardResponse<Void> r = KuboardResponse.error(
//	    HttpStatus.BAD_GATEWAY,
//	    "连接[" + clusterIdFinal + " - " + client.getApiServer() + "]失败" + t.getMessage());
//
// t 是 Reactor 的异常（cause = Spring 的 WebClientRequestException）。Spring 的
// buildMessage 规则：底层异常 message == null 时只取**简单名**，否则拼成
// "<简单名>: <消息>"。
// ⇒ 线上实测（连接被拒，2026-11-28 对拍台活体）：
//
//	连接[deadbeef0001 - https://127.0.0.1:1]失败java.net.ConnectException
//
// 复刻此前直接拼 Go 的 err.Error()（带 URL 与 Go 措辞）⇒ 与原版不一致。
//
// ⚠️ 熔断打开（cluster.CircuitOpenError）不是传输层错误：原版此时拿到的是
// 代理自己的 502 响应体（Spring 包成 WebClientResponseException），文案形态
// 尚未取证 ⇒ 熔断分支**保持原样**（透传 err.Error()）。
func javaExceptionSimpleName(err error) string {
	if err == nil {
		return ""
	}
	// 熔断 fast-fail：非传输层异常，保持原文
	if _, ok := errors.AsType[*cluster.CircuitOpenError](err); ok {
		return err.Error()
	}
	inner := err
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		inner = ue.Err
	}
	// DNS 解析失败 ⇒ java.net.UnknownHostException
	if _, ok := errors.AsType[*net.DNSError](inner); ok {
		return "java.net.UnknownHostException"
	}
	// TLS 握手失败（连到明文端口）⇒ javax.net.ssl.SSLException
	if _, ok := errors.AsType[tls.RecordHeaderError](inner); ok {
		return "javax.net.ssl.SSLException"
	}
	// 超时 ⇒ java.net.SocketTimeoutException
	var ne net.Error
	if errors.As(inner, &ne) && ne.Timeout() {
		return "java.net.SocketTimeoutException"
	}
	// 其余（连接被拒 / 网络不可达 / 连接重置）⇒ java.net.ConnectException
	return "java.net.ConnectException"
}
