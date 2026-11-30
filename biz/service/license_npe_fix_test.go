package service

// ISSUE-058②：importLicense 空 content 的 500 文案参数名对齐原版。
//
// 原版取证（2026-11-23 对 kb-orig 活体实测，POST /api/license.kuboard.cn/v4/license
// body={"spec":{}}）：
//   500 {"message":"Cannot invoke \"String.getBytes(java.nio.charset.Charset)\" because \"<parameter1>\" is null",...}
// 链路：LicenseService.importLicense → checkSignature(String content, String signData)
// （LicenseService.java:96-102）→ java.util.Base64.Decoder.decode(String)
// → src.getBytes(UTF_8) ⇒ NPE；JVM 取不到该参数名 ⇒ 占位 "<parameter1>"。
// 复刻此前写成 "src"（仿真细节偏差）。
//
// 只钉这条脏数据分支：正常签名校验路径不经过本分支、不受影响。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func TestImportLicenseNullContentNPEText(t *testing.T) {
	const want = `Cannot invoke "String.getBytes(java.nio.charset.Charset)" because "<parameter1>" is null`
	s := &Services{}
	c := newFixCtx(http.MethodPost, "/api/license.kuboard.cn/v4/license")
	fixJSONBody(c, `{"spec":{}}`)
	s.importLicense(context.Background(), c)

	if got := c.Response.StatusCode(); got != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, want 500 (body=%s)", got, c.Response.Body())
	}
	var body response.Response
	if err := json.Unmarshal(c.Response.Body(), &body); err != nil {
		t.Fatalf("解析响应失败: %v (body=%s)", err, c.Response.Body())
	}
	if body.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d, want 500", body.Code)
	}
	if body.Message == nil || *body.Message != want {
		t.Fatalf("message = %v, want %q", body.Message, want)
	}
}
