package service

import (
	"strings"
	"testing"
)

// 行为等价性基线：这些测试固化现有手写实现的行为，替换为 oekit 原语后必须仍全绿。

func TestMD5HexString(t *testing.T) {
	if got := md5HexString("abc"); got != "900150983cd24fb0d6963f7d28e17f72" {
		t.Fatalf("md5HexString(abc) = %q", got)
	}
}

func TestBase64Std(t *testing.T) {
	if got := base64Std([]byte("hi")); got != "aGk=" {
		t.Fatalf("base64Std(hi) = %q, want aGk=", got)
	}
}

func TestDerefNil(t *testing.T) {
	var sp *string
	if got := derefStr(sp); got != "" {
		t.Fatalf("derefStr(nil) = %q, want empty", got)
	}
	var ip *int
	if got := derefInt(ip); got != 0 {
		t.Fatalf("derefInt(nil) = %d, want 0", got)
	}
	s := "x"
	if got := derefStr(&s); got != "x" {
		t.Fatalf("derefStr(&x) = %q, want x", got)
	}
	n := 7
	if got := derefInt(&n); got != 7 {
		t.Fatalf("derefInt(&7) = %d, want 7", got)
	}
}

// 随机令牌：形状契约 = 2n 位小写十六进制（消费方按形状解析）。
func TestFmtRandomTokenShape(t *testing.T) {
	tok := fmtRandomToken(24)
	if len(tok) != 48 {
		t.Fatalf("fmtRandomToken(24) len = %d, want 48", len(tok))
	}
	for _, r := range tok {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			t.Fatalf("fmtRandomToken contains non-hex rune %q", r)
		}
	}
}

func TestRandomHexSaltShape(t *testing.T) {
	salt, err := randomHexSalt()
	if err != nil {
		t.Fatalf("randomHexSalt() error = %v", err)
	}
	if len(salt) != 32 {
		t.Fatalf("salt len = %d, want 32", len(salt))
	}
	if strings.ContainsAny(salt, "ABCDEF") {
		t.Fatalf("salt must be lowercase hex, got %q", salt)
	}
}
