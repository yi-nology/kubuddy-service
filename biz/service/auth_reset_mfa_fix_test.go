package service

// resetMfa 面修复钉测（审计项 1-resetMfa / 5-管理员重置审计 / 10 / 11）：
//
//   - @Valid 失败（reason 缺失/null/空串、issueRecoveryCodes 缺失、reason 超长）
//     ⇒ 400 KuboardResponse + Spring 校验 message（argument [1]，两错合并 with 2 errors）
//   - 空白串 reason 过 Bean 校验 ⇒ 业务 trim 判空 ⇒ KuboardResponse 400「重置原因不能为空」
//   - 长度按 UTF-16 码元计（250 汉字 / 250 emoji 放行，501 汉字被 @Size 拦）
//   - issueRecoveryCodes=false ⇒ 响应省略 emergencyCodes 键（NON_NULL）
//   - 管理员重置落一条带明细的审计行
//
// 断言口径：逐字文案 / 键有无 / 审计表行逐列取值。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// resetMfaGeneric 是 resetMfa 端点的 toGenericString。
const resetMfaGeneric = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.AdminResetMfaResult>" +
	" cn.kuboard.auth.UserController.resetMfa(java.lang.String,cn.kuboard.auth.AdminResetMfaRequest)"

// resetMfaInsertBoundUser 落一个已绑定 MFA 的用户（重置才有实际变更）。
func resetMfaInsertBoundUser(t *testing.T, s *Services, id string) {
	t.Helper()
	uname := "target"
	secret := "JBSWY3DPEHPK3PXP"
	if err := s.DB.Create(&db.TableUser{
		ID: id, Username: &uname, Source: UserSourceDAO,
		Status: UserStatusEnabled, MFASecret: &secret,
	}).Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
}

// TestResetMfaMissingFieldsValidationMessage reason 与 issueRecoveryCodes 同时缺失
// ⇒ 一条异常合并两条 FieldError（argument [1]）。
func TestResetMfaMissingFieldsValidationMessage(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u1/reset-mfa")
	fixJSONBody(c, `{}`)
	s.resetMfa(context.Background(), c, &auth.UserControllerResetMfaReq{UID: "u1"})

	want := "Validation failed for argument [1] in " + resetMfaGeneric + " with 2 errors: " +
		"[Field error in object 'adminResetMfaRequest' on field 'reason': rejected value [null]; " +
		"codes [NotEmpty.adminResetMfaRequest.reason,NotEmpty.reason,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [adminResetMfaRequest.reason,reason]; arguments []; default message [reason]]; " +
		"default message [must not be empty]] " +
		"[Field error in object 'adminResetMfaRequest' on field 'issueRecoveryCodes': rejected value [null]; " +
		"codes [NotNull.adminResetMfaRequest.issueRecoveryCodes,NotNull.issueRecoveryCodes,NotNull.java.lang.Boolean,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [adminResetMfaRequest.issueRecoveryCodes,issueRecoveryCodes]; arguments []; default message [issueRecoveryCodes]]; " +
		"default message [must not be null]] "
	// ISSUE-053：请求体 @Valid 失败 ⇒ 400 ProblemDetail（want 只落日志）
	assertBodyValidationProblem(t, c, want)
}

// TestResetMfaBlankReasonBusiness400 空白串过 @NotEmpty ⇒ 业务 trim 判空 ⇒
// KuboardResponse 400「重置原因不能为空」（不是 ProblemDetail）。
func TestResetMfaBlankReasonBusiness400(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u1/reset-mfa")
	fixJSONBody(c, `{"reason":"   ","issueRecoveryCodes":false}`)
	s.resetMfa(context.Background(), c, &auth.UserControllerResetMfaReq{UID: "u1"})

	code, msg, ct := loginTestEnvelope(t, c)
	if code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", code)
	}
	if ct != "application/json" {
		t.Fatalf("content-type = %q, want application/json（KuboardResponse 信封）", ct)
	}
	if msg != "重置原因不能为空" {
		t.Fatalf("message = %q, want %q", msg, "重置原因不能为空")
	}
	if strings.Contains(string(c.Response.Body()), `"detail"`) {
		t.Fatalf("不得是 ProblemDetail 形态: %s", c.Response.Body())
	}
}

// TestResetMfaReasonLengthCountsUTF16 长度按 UTF-16 码元计：
// 250 汉字（500 码元 / 750 字节）与 250 emoji（500 码元 / 1000 字节）都放行；
// 501 汉字才被 @Size 拦（Spring 校验 message，不是「重置原因不能超过500字符」）。
func TestResetMfaReasonLengthCountsUTF16(t *testing.T) {
	cases := []struct {
		name       string
		reason     string
		wantStatus int
	}{
		{name: "250 汉字（500 UTF-16 码元）放行", reason: strings.Repeat("汉", 250), wantStatus: http.StatusOK},
		{name: "250 emoji（500 UTF-16 码元 / 1000 字节）放行", reason: strings.Repeat("😀", 250), wantStatus: http.StatusOK},
		{name: "501 汉字（501 码元）被 @Size 拦", reason: strings.Repeat("汉", 501), wantStatus: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newLoginTestServices(t, &db.TableUser{})
			resetMfaInsertBoundUser(t, s, "u-len")
			c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u-len/reset-mfa")
			fixJSONBody(c, `{"reason":"`+tc.reason+`","issueRecoveryCodes":false}`)
			s.resetMfa(context.Background(), c, &auth.UserControllerResetMfaReq{
				UID: "u-len", IssueRecoveryCodes: false,
			})

			code, msg, _ := loginTestEnvelope(t, c)
			if code != tc.wantStatus {
				t.Fatalf("code = %d, want %d (message=%q)", code, tc.wantStatus, msg)
			}
			if tc.wantStatus == http.StatusOK {
				return
			}
			want := "Validation failed for argument [1] in " + resetMfaGeneric + ": " +
				"[Field error in object 'adminResetMfaRequest' on field 'reason': rejected value [" + tc.reason + "]; " +
				"codes [Size.adminResetMfaRequest.reason,Size.reason,Size.java.lang.String,Size]; " +
				"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [adminResetMfaRequest.reason,reason]; arguments []; default message [reason],500,0]; " +
				"default message [size must be between 0 and 500]] "
			// ISSUE-053：@Size 拦下 ⇒ 400 ProblemDetail。500 码元放行走 200、
			// 501 被拦走 400 —— 状态码本身即区分 @Size 语义；want 只落日志。
			assertBodyValidationProblem(t, c, want)
		})
	}
}

// TestResetMfaEmergencyCodesOmittedWhenFalse 钉住 NON_NULL 语义：
// false ⇒ 只有 emergencyCodesCount=0；true ⇒ emergencyCodes(10) + count 且落库。
func TestResetMfaEmergencyCodesOmittedWhenFalse(t *testing.T) {
	t.Run("false 省略 emergencyCodes", func(t *testing.T) {
		s := newLoginTestServices(t, &db.TableUser{})
		resetMfaInsertBoundUser(t, s, "u-no")
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u-no/reset-mfa")
		fixJSONBody(c, `{"reason":"r","issueRecoveryCodes":false}`)
		s.resetMfa(context.Background(), c, &auth.UserControllerResetMfaReq{
			UID: "u-no", IssueRecoveryCodes: false,
		})
		code, _, _ := loginTestEnvelope(t, c)
		if code != http.StatusOK {
			t.Fatalf("code = %d, want 200", code)
		}
		body := string(c.Response.Body())
		if strings.Contains(body, `"emergencyCodes":`) {
			t.Fatalf("issueRecoveryCodes=false 不得输出 emergencyCodes 键: %s", body)
		}
		if !strings.Contains(body, `"emergencyCodesCount":0`) {
			t.Fatalf("缺 emergencyCodesCount=0: %s", body)
		}
	})

	t.Run("true 输出 10 个紧急码并落库", func(t *testing.T) {
		s := newLoginTestServices(t, &db.TableUser{})
		resetMfaInsertBoundUser(t, s, "u-yes")
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u-yes/reset-mfa")
		fixJSONBody(c, `{"reason":"r","issueRecoveryCodes":true}`)
		s.resetMfa(context.Background(), c, &auth.UserControllerResetMfaReq{
			UID: "u-yes", IssueRecoveryCodes: true,
		})
		code, _, _ := loginTestEnvelope(t, c)
		if code != http.StatusOK {
			t.Fatalf("code = %d, want 200", code)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, `"emergencyCodes":`) || !strings.Contains(body, `"emergencyCodesCount":10`) {
			t.Fatalf("应输出 emergencyCodes 与 count=10: %s", body)
		}
		var row db.TableUser
		if err := s.DB.Where("id = ?", "u-yes").First(&row).Error; err != nil {
			t.Fatalf("查用户失败: %v", err)
		}
		if row.MFAEmergencyCodes == nil || *row.MFAEmergencyCodes == "" {
			t.Fatal("mfa_emergency_codes 应已落库")
		}
	})
}

// TestResetMfaWritesAuditEvent 管理员重置 ⇒ 带明细的审计行
// （MfaEnrollmentService.adminResetMfa 的 writeAuditEvent 调用点 :227）。
func TestResetMfaWritesAuditEvent(t *testing.T) {
	s := newAuditTestServices(t, "postgres", &db.TableUser{})
	// 每例都是新内存库：清掉进程级「月表已建」缓存，强制在本库跑 DDL
	clearAuditEnsureCache(db.AuditEventTableName(time.Now()))
	resetMfaInsertBoundUser(t, s, "u-audit")

	ctx := mfaFixCtx("u-audit", "admin", "dao")
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u-audit/reset-mfa")
	fixJSONBody(c, `{"reason":"r1","issueRecoveryCodes":true}`)
	s.resetMfa(ctx, c, &auth.UserControllerResetMfaReq{
		UID: "u-audit", IssueRecoveryCodes: true,
	})
	if code, msg, _ := loginTestEnvelope(t, c); code != http.StatusOK {
		t.Fatalf("重置失败 code=%d message=%s", code, msg)
	}

	wantInstance := "Admin reset MFA for uid=u-audit, reason='r1', issueRecoveryCodes=true, emergencyCodesCount=10"
	row := mfaFixAuditRow(t, s, wantInstance)
	mfaFixAssertAudit(t, row, "auth.kuboard.cn", "users", "create", wantInstance, "u-audit")
	if row.UserName == nil || *row.UserName != "admin" {
		t.Fatalf("user_name = %v, want admin", row.UserName)
	}
}

// TestResetMfaEmptyBodyIsUnreadable 空请求体 ⇒ 400 ProblemDetail "Failed to read request"
// （原版 Jackson @RequestBody 不可读，先于 @Valid 校验；2026-12-17 43 双侧实测）。
func TestResetMfaEmptyBodyIsUnreadable(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/u1/reset-mfa")
	fixJSONBody(c, "")
	s.resetMfa(context.Background(), c, &auth.UserControllerResetMfaReq{UID: "u1"})
	if c.Response.StatusCode() != http.StatusBadRequest ||
		!strings.Contains(string(c.Response.Body()), `"detail":"Failed to read request"`) {
		t.Fatalf("空体应为 400 Failed to read request，实际 status=%d body=%s", c.Response.StatusCode(), c.Response.Body())
	}
}
