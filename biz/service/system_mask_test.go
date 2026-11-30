package service

import (
	"strings"
	"testing"
)

// maskSensitiveSystemConfig 委托 stringx.MaskJSONFields（pkg v0.35.0）后的
// 本仓等价性固化——上游若改语义，这里第一个红。

func TestMaskNonAuthConfigReturnsRaw(t *testing.T) {
	in := `{"jwtTokenPrivateKey":"secret","authTimeSalt":"salt"}`
	out, err := maskSensitiveSystemConfig("00000000600", in)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if string(out) != in {
		t.Fatalf("non-ConfigAuthToken uid must return value verbatim, got %s", out)
	}
}

func TestMaskConfigAuthTokenMasksOnlySensitiveFields(t *testing.T) {
	in := `{"jwtTokenPrivateKey":"secret","authTimeSalt":"salt","enableMfa":true}`
	out, err := maskSensitiveSystemConfig("00000000100", in)
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	s := string(out)
	if strings.Contains(s, "secret") || strings.Contains(s, `salt"`) {
		t.Fatalf("masked output leaks secret: %s", s)
	}
	if !strings.Contains(s, `"enableMfa":true`) {
		t.Fatalf("non-sensitive field lost: %s", s)
	}
	// 固定文案形态（json.Marshal HTML 转义，与原版逐字节一致）
	if !strings.Contains(s, `"jwtTokenPrivateKey":"\u003csensitive\u003e"`) ||
		!strings.Contains(s, `"authTimeSalt":"\u003csensitive\u003e"`) {
		t.Fatalf("mask text shape changed: %s", s)
	}
}

func TestMaskConfigAuthTokenPropagatesRawJSONError(t *testing.T) {
	_, err := maskSensitiveSystemConfig("00000000100", "not json")
	if err == nil {
		t.Fatal("invalid JSON must error")
	}
	// 错误透传 json 包原文案（响应可见，上层拼「解析系统配置失败: <raw>」）
	if !strings.Contains(err.Error(), "cannot unmarshal") &&
		!strings.Contains(err.Error(), "invalid character") {
		t.Fatalf("error must be raw json error for response passthrough, got %v", err)
	}
}
