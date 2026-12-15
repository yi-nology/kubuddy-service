package rpc

// 本文件钉住 RPC 面的**服务身份校验**与**类型化业务错误**语义（issue #14 判据 4）。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bytedance/gopkg/cloud/metainfo"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

// TestResolveCaller_MissingCredential 缺凭据 ⇒ 401 业务错误（不静默放行）。
func TestResolveCaller_MissingCredential(t *testing.T) {
	_, err := resolveCaller(context.Background(), nil)
	assertBizCode(t, err, CodeUnauthorized)
}

// TestResolveCaller_InvalidCredential 凭据无效 ⇒ 401 业务错误。
func TestResolveCaller_InvalidCredential(t *testing.T) {
	ctx := metainfo.WithPersistentValue(context.Background(), rpcx.AccessKeyMetaKey, "ak.sk")
	_, err := resolveCaller(ctx, nil)
	assertBizCode(t, err, CodeUnauthorized)
}

// TestBizErrorMapper_UnknownError 未识别的错误 ⇒ 不映射（走原传输错误语义）。
func TestBizErrorMapper_UnknownError(t *testing.T) {
	code, msg, ok := BizErrorMapper(errors.New("boom"))
	if ok {
		t.Fatalf("未识别错误不应被映射: code=%d msg=%s", code, msg)
	}
}

// TestBizErrorMapper_BizError 类型化业务错误 ⇒ (code, msg) 原样映射。
func TestBizErrorMapper_BizError(t *testing.T) {
	code, msg, ok := BizErrorMapper(NewBizError(CodeNotFound, "cluster not found: c1"))
	if !ok || code != CodeNotFound || msg != "cluster not found: c1" {
		t.Fatalf("映射结果 = (%d, %q, %v)，期望 (%d, %q, true)",
			code, msg, ok, CodeNotFound, "cluster not found: c1")
	}
}

// TestMarshalPayload_NoHTMLEscape 载荷序列化不得做 HTML 转义（与 REST 面一致）。
//
// 原版 Jackson 不做 HTML 转义 ⇒ 菜单类文案 "Nodes & Runtime" 必须原样输出；
// 用 json.Marshal 会把它写成转义序列 ⇒ 两侧口径漂移。
func TestMarshalPayload_NoHTMLEscape(t *testing.T) {
	m := orderedmap.New().Put("title", "Nodes & Runtime")
	got, err := marshalPayload(m)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if strings.Contains(got, "\\u0026") {
		t.Fatalf("载荷被 HTML 转义: %s", got)
	}
	if !strings.Contains(got, "Nodes & Runtime") {
		t.Fatalf("载荷文案被改写: %s", got)
	}
}

// assertBizCode 断言错误是指定码的类型化业务错误。
func assertBizCode(t *testing.T, err error, code int32) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望业务错误（code=%d），实际为 nil", code)
	}
	be, ok := errors.AsType[*BizError](err)
	if !ok {
		t.Fatalf("错误类型 = %T，期望 *BizError", err)
	}
	if be.Code != code {
		t.Fatalf("业务错误码 = %d，期望 %d（msg=%s）", be.Code, code, be.Message)
	}
}
