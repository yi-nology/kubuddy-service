package rpcx

// 本文件钉住 rpcx 客户端包的**构造契约**（issue #29 判据 4）。

import (
	"errors"
	"testing"
)

// TestNewClient_RequiresAccessKey 缺服务身份凭据 ⇒ 构造失败（不建无身份客户端）。
func TestNewClient_RequiresAccessKey(t *testing.T) {
	_, err := NewClient()
	if !errors.Is(err, ErrMissingAccessKey) {
		t.Fatalf("错误 = %v，期望 ErrMissingAccessKey", err)
	}
}

// TestNewClient_FallbackAddr 直连形态可构造（本地/联调冒烟用）。
func TestNewClient_FallbackAddr(t *testing.T) {
	cli, err := NewClient(WithAccessKey("ak.sk"), WithFallbackAddr("127.0.0.1:19091"))
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	if cli == nil {
		t.Fatal("客户端为 nil")
	}
}

// TestNewClient_CustomTimeout 自定义超时可生效（构造不报错）。
func TestNewClient_CustomTimeout(t *testing.T) {
	if _, err := NewClient(WithAccessKey("ak.sk"), WithRPCTimeout(0), WithConnectTimeout(0)); err != nil {
		t.Fatalf("构造失败: %v", err)
	}
}

// TestDiscoveryName 钉住发现名（NNS 注册/发现两侧共用同一常量）。
func TestDiscoveryName(t *testing.T) {
	if DiscoveryName != "kubuddy-rpc" {
		t.Fatalf("发现名 = %q，期望 kubuddy-rpc", DiscoveryName)
	}
	if DefaultFallbackAddr != "127.0.0.1:9091" {
		t.Fatalf("兜底地址 = %q，期望 127.0.0.1:9091", DefaultFallbackAddr)
	}
}
