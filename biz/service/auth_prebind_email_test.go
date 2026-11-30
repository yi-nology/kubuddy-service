package service

// prebind @Email 缺口修复钉测（台账 ISSUE-051 记档「非法格式 email 本仓仍不拦」）。
//
// 实测证据（openjdk@27 + 原版 fat jar BOOT-INF/classes + spring-webmvc 6.2.17
// + HV 8.0.3，探针 work/probe-tails/ProbeEmail(.java)/ProbeEmailBatch/ProbeQuoted）：
//   - codes = Email.kuboardOidcPrebindRequest.email,Email.email,Email.java.lang.String,Email
//     （扁平字段四段，ProbeEmail 实测）；
//   - arguments = [resolvable, Pattern$Flag[] identity hash, regexp 默认 .*]；
//     Flag[] 哈希两轮实测不同（@39dcf4b0 / @74e47444）⇒ 原版自身不可复现，
//     本仓重建取固定占位 @00000000（结构/参数序对齐，记档差异）；
//   - default message = must be a well-formed email address（HV 8.0.3 实测）；
//   - 判定向量 = ProbeEmailBatch + ProbeQuoted 共 46 例 ground truth（下表逐条镜像）。

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestPrebindEmailInvalidFormatEnvelope 钉住非法格式 email ⇒ 400 信封整串
// （ProbeEmail MSG 实测逐字，仅 Flag[] identity hash 换固定占位）。
func TestPrebindEmailInvalidFormatEnvelope(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, `{"email":"abc@"}`)
	s.prebindOidcUser(context.Background(), c, &model.UserControllerPrebindOidcUserReq{Email: "abc@"})

	want := "Validation failed for argument [0] in " + gnPrebind + ": " +
		"[Field error in object 'kuboardOidcPrebindRequest' on field 'email': rejected value [abc@]; " +
		"codes [Email.kuboardOidcPrebindRequest.email,Email.email,Email.java.lang.String,Email]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: " +
		"codes [kuboardOidcPrebindRequest.email,email]; arguments []; default message [email]," +
		"[Ljakarta.validation.constraints.Pattern$Flag;@00000000,.*]; " +
		"default message [must be a well-formed email address]] "
	validFixAssertEnvelope(t, c, want)
}

// TestPrebindEmailInvalidBeatsOidcPolicy 钉住校验先于策略判断：
// 默认 EnableOidc=false，但非法 email 必须先命中 @Email 校验（原版
// @Valid 在参数绑定阶段先于控制器主体），不得落到 OIDC_NOT_ENABLED。
func TestPrebindEmailInvalidBeatsOidcPolicy(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, `{"email":"x"}`)
	s.prebindOidcUser(context.Background(), c, &model.UserControllerPrebindOidcUserReq{Email: "x"})

	// ISSUE-053：响应不再携带字段级 message ⇒ 判据换成「是校验层的 ProblemDetail
	// 而非 OIDC_NOT_ENABLED 的业务信封」，同样证明 @Email 校验先于策略判断。
	want := "Validation failed for argument [0] in " + gnPrebind + "（@Email 须先于 OIDC 策略）"
	assertBodyValidationProblem(t, c, want)
}

// TestPrebindEmailValidPassesValidation 钉住合法格式过校验层：
// 落到 OIDC 策略判断（默认 EnableOidc=false ⇒ OIDC_NOT_ENABLED），不再有
// Validation failed 字样——证明格式判定没有把合法地址误杀。
func TestPrebindEmailValidPassesValidation(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, `{"email":"user@example.com"}`)
	s.prebindOidcUser(context.Background(), c, &model.UserControllerPrebindOidcUserReq{Email: "user@example.com"})

	code, msg, _ := loginTestEnvelope(t, c)
	if strings.Contains(msg, "Validation failed") {
		t.Errorf("合法 email 不应被校验拦: %s", msg)
	}
	if code != http.StatusBadRequest || !strings.Contains(msg, "OIDC_NOT_ENABLED") {
		t.Errorf("应落到 OIDC 策略判断 (code=%d msg=%s)", code, msg)
	}
}

// TestAuthEmailValidVectors 钉住 authEmailValid 判定向量表——逐条镜像
// ProbeEmailBatch/ProbeQuoted 的原版实测 ground truth（HV 8.0.3）。
func TestAuthEmailValidVectors(t *testing.T) {
	long64 := strings.Repeat("a", 64)
	long65 := strings.Repeat("a", 65)
	// ProbeEmailBatch vs[38]：while(len<250) append "abcd" ⇒ 252 + ".com" = 256 > 255
	longDomain := "a@" + strings.Repeat("abcd", 63) + ".com"

	cases := []struct {
		in   string
		ok   bool
		note string
	}{
		// ---- 探针判合法 ----
		{"a@b", true, "单标签域名合法"},
		{"user@example.com", true, ""},
		{"user@localhost", true, ""},
		{"user@192.168.1.1", true, "裸 IPv4 合法"},
		{"a@b.c", true, ""},
		{`"quoted"@example.com`, true, "引号 local 合法"},
		{`"a b"@x.com`, true, "引号内空格合法"},
		{`"a\\b"@x.com`, true, "引号内双反斜杠合法（ProbeQuoted 实测）"},
		{`"a..b"@x.com`, true, "引号内连续点合法"},
		{`"a\"b"@x.com`, true, "引号内转义引号合法"},
		{"a@b_c.com", true, "域名下划线合法"},
		{"a@[192.168.1.1]", true, "[IPv4] 合法"},
		{"a@[IPv6:::1]", true, "[IPv6:] 合法"},
		{"a@[999.1.1.1]", true, "正则不校验 octet 上限"},
		{"a@exämple.com", true, "IDN 合法"},
		{"a@例子.com", true, "IDN 合法"},
		{long64 + "@x.com", true, "local 恰 64"},
		{"", true, "空串原版判有效（@Email 不违规）"},
		// ---- 探针判非法 ----
		{"abc@", false, "domain 空"},
		{"x", false, "无 @"},
		{"not-an-email", false, "无 @"},
		{" user@example.com", false, "local 前导空格"},
		{"user@example..com", false, "域名连续点"},
		{"a b@c.com", false, "local 空格"},
		{"user@example.com.", false, "域名尾点"},
		{"a@-ab.com", false, "标签前导连字符"},
		{"a@ab-.com", false, "标签尾连字符"},
		{"a@😀.com", false, "emoji 域名"},
		{"a@b..c", false, ""},
		{"a@@b.com", false, "双 @（按最后一个切）"},
		{".a@b.com", false, "local 前导点"},
		{"a.@b.com", false, "local 尾点"},
		{"a@.b.com", false, "域名前导点"},
		{"a@b-.c", false, ""},
		{"a@b.c-", false, ""},
		{`""@x.com`, false, "空引号对"},
		{`"unterminated@x.com`, false, "引号未闭合"},
		{long65 + "@x.com", false, "local 65 超限"},
		{longDomain, false, "域名 256 超限"},
	}
	for _, tc := range cases {
		if got := authEmailValid(tc.in); got != tc.ok {
			t.Errorf("authEmailValid(%q) = %v, want %v（%s）", tc.in, got, tc.ok, tc.note)
		}
	}
}
