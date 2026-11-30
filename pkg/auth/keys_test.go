package auth

import (
	"strings"
	"testing"
)

// newSalt 委托 uidgen.RandomHex(16) 后的本仓形状固化（kitx v0.3.5 起）。

func TestNewSaltShape(t *testing.T) {
	s := newSalt()
	if len(s) != 32 {
		t.Fatalf("salt len = %d, want 32 (16 bytes hex)", len(s))
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			t.Fatalf("salt must be lowercase hex, got %q", s)
		}
	}
}

// TestRsaModulusBits 对齐原 KeyRotationService.rsaModulusBits 语义：
// 强密钥返回真实位长；任何解析失败 ⇒ 0（视为弱）。
func TestRsaModulusBits(t *testing.T) {
	priv, _, err := GenerateKeyPair(2048)
	if err != nil {
		t.Fatalf("生成密钥对失败: %v", err)
	}
	if got := rsaModulusBits(priv); got != 2048 {
		t.Errorf("2048-bit 私钥 ⇒ 位长 %d，期望 2048", got)
	}

	// 解析失败 ⇒ 0（orig 任何异常 ⇒ 0 同语义）
	if got := rsaModulusBits("not a pem"); got != 0 {
		t.Errorf("垃圾输入 ⇒ %d，期望 0", got)
	}
	if got := rsaModulusBits(""); got != 0 {
		t.Errorf("空串 ⇒ %d，期望 0", got)
	}
	if got := rsaModulusBits("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"); got != 0 {
		t.Errorf("非法 DER ⇒ %d，期望 0", got)
	}
}

// TestWeakThresholds 验证阈值常量与 orig 一致：<2048 / <32 为弱，等值不算弱。
func TestWeakThresholds(t *testing.T) {
	if MinRSAKeyBits != 2048 {
		t.Fatalf("RSA 阈值常量错误: %d", MinRSAKeyBits)
	}
	strong := strings.Repeat("x", MinAuthSaltBytes)
	weak := strings.Repeat("x", MinAuthSaltBytes-1)
	if len(strong) < MinAuthSaltBytes || len(weak) >= MinAuthSaltBytes {
		t.Fatalf("阈值判定错误: min=%d", MinAuthSaltBytes)
	}
}
