package service

// MFA 面修复钉测（审计项 1-MFA 三处 + 项5 的三条业务审计）：
//
//   - postEnroll/deleteEnroll/regenerate 的 @Valid 失败 ⇒ 400 KuboardResponse
//     信封 + Spring 校验 message（含嵌套类 $ 参数类型）
//   - 绑定 / 解绑 / 重生成恢复码各落一条 kb_audit_event（原版
//     MfaEnrollmentService.writeAuditEvent 的三个调用点）
//
// 断言口径：逐字文案 / 审计表行的逐列取值。

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// mfaFixCtx 带已认证用户的请求上下文。
func mfaFixCtx(userID, username, source string) context.Context {
	return auth.WithUser(context.Background(),
		&auth.User{ID: userID, Username: username, Source: source})
}

// mfaFixCurrentCode 按 TOTP 原语算当前时间步的合法码。
func mfaFixCurrentCode(t *testing.T, secret string) string {
	t.Helper()
	key, err := mfaDecodeSecret(secret)
	if err != nil {
		t.Fatalf("解码 secret 失败: %v", err)
	}
	return mfaTruncate(mfaHMACSHA1(key, time.Now().UnixMilli()/mfaTimeStepMs))
}

// mfaAuditRow 是审计行的断言视图。
//
// ⚠️ 只取断言需要的列且按列类型映射：sqlite 把 time 写成文本，直接扫
// db.TableAuditEvent 的 *time.Time 会报 unsupported Scan ⇒ 不选 req_time 等时间列。
type mfaAuditRow struct {
	APIGroup   *string `gorm:"column:api_group"`
	Resource   *string `gorm:"column:resource"`
	Verb       *string `gorm:"column:verb"`
	Method     *string `gorm:"column:method"`
	ScopeType  *string `gorm:"column:scope_type"`
	Instance   *string `gorm:"column:instance"`
	UserID     *string `gorm:"column:user_id"`
	UserName   *string `gorm:"column:user_name"`
	UserSource *string `gorm:"column:user_source"`
	Status     *int    `gorm:"column:status"`
}

// mfaFixAuditRow 按 instance 取本次写入的审计行。
func mfaFixAuditRow(t *testing.T, s *Services, instance string) mfaAuditRow {
	t.Helper()
	var row mfaAuditRow
	if err := s.DB.Table(db.AuditEventTableName(time.Now())).
		Select("api_group", "resource", "verb", "method", "scope_type", "instance",
			"user_id", "user_name", "user_source", "status").
		Where("instance = ?", instance).First(&row).Error; err != nil {
		t.Fatalf("审计行未落库 (instance=%q): %v", instance, err)
	}
	return row
}

// mfaFixAssertAudit 断言审计行的字段口径（对齐 writeAuditEvent 逐项）。
func mfaFixAssertAudit(t *testing.T, row mfaAuditRow, wantGroup, wantResource, wantVerb, wantInstance, wantUserID string) {
	t.Helper()
	check := func(name string, got *string, want string) {
		t.Helper()
		if got == nil || *got != want {
			gotV := "<nil>"
			if got != nil {
				gotV = *got
			}
			t.Fatalf("%s = %q, want %q", name, gotV, want)
		}
	}
	check("api_group", row.APIGroup, wantGroup)
	check("resource", row.Resource, wantResource)
	check("verb", row.Verb, wantVerb)
	check("method", row.Method, wantVerb) // 原版 method = verb.name()
	check("scope_type", row.ScopeType, "kuboard")
	check("instance", row.Instance, wantInstance)
	check("user_id", row.UserID, wantUserID)
	if row.Status == nil || *row.Status != http.StatusOK {
		t.Fatalf("status = %v, want 200", row.Status)
	}
}

// ---------- 项1（MFA）：三处 @Valid 失败的逐字响应 ----------

// TestMfaEnrollValidationMessage postEnroll 的 totpCode @NotEmpty。
func TestMfaEnrollValidationMessage(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-mfa/enroll")
	fixJSONBody(c, `{"totpCode":""}`)
	s.mfaPostEnroll(mfaFixCtx("u1", "alice", "dao"), c,
		&model.LoginControllerMfaPostEnrollReq{})

	want := "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.mfa.MfaEnrollmentResponse>" +
		" cn.kuboard.login.LoginControllerMfa.postEnroll(cn.kuboard.login.LoginControllerMfa$MfaEnrollRequest): " +
		"[Field error in object 'mfaEnrollRequest' on field 'totpCode': rejected value []; " +
		"codes [NotEmpty.mfaEnrollRequest.totpCode,NotEmpty.totpCode,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [mfaEnrollRequest.totpCode,totpCode]; arguments []; default message [totpCode]]; " +
		"default message [must not be empty]] "
	// ISSUE-053：请求体校验失败 ⇒ 400 ProblemDetail（want 只落日志，见助手注释）
	assertBodyValidationProblem(t, c, want)
}

// TestMfaUnbindValidationMessage deleteEnroll 的 currentPassword @NotEmpty。
func TestMfaUnbindValidationMessage(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodDelete, "/api/login.kuboard.cn/v4/login-mfa/enroll")
	fixJSONBody(c, `{"currentPassword":""}`)
	s.mfaDeleteEnroll(mfaFixCtx("u1", "alice", "dao"), c,
		&model.LoginControllerMfaDeleteEnrollReq{})

	want := "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.LoginControllerMfa.deleteEnroll(cn.kuboard.login.LoginControllerMfa$MfaUnbindRequest): " +
		"[Field error in object 'mfaUnbindRequest' on field 'currentPassword': rejected value []; " +
		"codes [NotEmpty.mfaUnbindRequest.currentPassword,NotEmpty.currentPassword,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [mfaUnbindRequest.currentPassword,currentPassword]; arguments []; default message [currentPassword]]; " +
		"default message [must not be empty]] "
	// ISSUE-053：请求体校验失败 ⇒ 400 ProblemDetail（want 只落日志，见助手注释）
	assertBodyValidationProblem(t, c, want)
}

// TestMfaRegenerateValidationMessage regenerate 的 authCode @NotEmpty。
func TestMfaRegenerateValidationMessage(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-mfa/recovery-codes/regenerate")
	fixJSONBody(c, `{"authCode":""}`)
	s.mfaRegenerateRecoveryCodes(mfaFixCtx("u1", "alice", "dao"), c,
		&model.LoginControllerMfaPostLoginMfaRecoveryCodesRegenerateReq{})

	want := "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.mfa.MfaRecoveryCodesResponse>" +
		" cn.kuboard.login.LoginControllerMfa.postLoginMfaRecoveryCodesRegenerate(cn.kuboard.auth.mfa.RegenerateRecoveryCodesRequest): " +
		"[Field error in object 'regenerateRecoveryCodesRequest' on field 'authCode': rejected value []; " +
		"codes [NotEmpty.regenerateRecoveryCodesRequest.authCode,NotEmpty.authCode,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [regenerateRecoveryCodesRequest.authCode,authCode]; arguments []; default message [authCode]]; " +
		"default message [must not be empty]] "
	// ISSUE-053：请求体校验失败 ⇒ 400 ProblemDetail（want 只落日志，见助手注释）
	assertBodyValidationProblem(t, c, want)
}

// ---------- 项5（MFA）：三条业务审计 ----------

// TestMfaEnrollWritesAuditEvent 绑定成功 ⇒ instance="MFA enrolled" 的审计行。
func TestMfaEnrollWritesAuditEvent(t *testing.T) {
	s := newAuditTestServices(t, "postgres", &db.TableUser{})
	// 每例都是新内存库：清掉进程级「月表已建」缓存，强制在本库跑 DDL
	clearAuditEnsureCache(db.AuditEventTableName(time.Now()))
	uname := "alice"
	if err := s.DB.Create(&db.TableUser{
		ID: "u-mfa", Username: &uname, Source: UserSourceDAO, Status: UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
	secret, err := mfaGenerateSecret()
	if err != nil {
		t.Fatalf("生成 secret 失败: %v", err)
	}
	mfaPendingSet("u-mfa", secret)
	code := mfaFixCurrentCode(t, secret)

	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-mfa/enroll")
	fixJSONBody(c, `{"totpCode":"`+code+`"}`)
	s.mfaPostEnroll(mfaFixCtx("u-mfa", "alice", "dao"), c,
		&model.LoginControllerMfaPostEnrollReq{TotpCode: code})

	if st, msg, _ := loginTestEnvelope(t, c); st != http.StatusOK {
		t.Fatalf("绑定失败 code=%d message=%s", st, msg)
	}
	row := mfaFixAuditRow(t, s, "MFA enrolled")
	mfaFixAssertAudit(t, row, "login.kuboard.cn", "mfa-enroll", "create", "MFA enrolled", "u-mfa")
	if row.UserName == nil || *row.UserName != "alice" || row.UserSource == nil || *row.UserSource != "dao" {
		t.Fatalf("user 三元组不符: name=%v source=%v", row.UserName, row.UserSource)
	}
}

// TestMfaUnbindWritesAuditEvent 解绑成功 ⇒ instance="MFA unbound"（verb=delete）。
func TestMfaUnbindWritesAuditEvent(t *testing.T) {
	s := newAuditTestServices(t, "postgres", &db.TableUser{})
	// 每例都是新内存库：清掉进程级「月表已建」缓存，强制在本库跑 DDL
	clearAuditEnsureCache(db.AuditEventTableName(time.Now()))
	uname := "bob"
	secret := "JBSWY3DPEHPK3PXP"
	if err := s.DB.Create(&db.TableUser{
		ID: "u-unbind", Username: &uname, Source: UserSourceWebhook,
		Status: UserStatusEnabled, MFASecret: &secret,
	}).Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}

	c := newFixCtx(http.MethodDelete, "/api/login.kuboard.cn/v4/login-mfa/enroll")
	fixJSONBody(c, `{"currentPassword":"whatever"}`)
	// webhook 用户跳过密码二次确认（原版同款）
	s.mfaDeleteEnroll(mfaFixCtx("u-unbind", "bob", "webhook"), c,
		&model.LoginControllerMfaDeleteEnrollReq{CurrentPassword: "whatever"})

	if st, msg, _ := loginTestEnvelope(t, c); st != http.StatusOK {
		t.Fatalf("解绑失败 code=%d message=%s", st, msg)
	}
	row := mfaFixAuditRow(t, s, "MFA unbound")
	mfaFixAssertAudit(t, row, "login.kuboard.cn", "mfa-enroll", "delete", "MFA unbound", "u-unbind")
}

// TestMfaRegenerateWritesAuditEvent 重生成恢复码 ⇒ instance="User regenerated MFA recovery codes"。
func TestMfaRegenerateWritesAuditEvent(t *testing.T) {
	s := newAuditTestServices(t, "postgres", &db.TableUser{})
	// 每例都是新内存库：清掉进程级「月表已建」缓存，强制在本库跑 DDL
	clearAuditEnsureCache(db.AuditEventTableName(time.Now()))
	uname := "carol"
	secret, err := mfaGenerateSecret()
	if err != nil {
		t.Fatalf("生成 secret 失败: %v", err)
	}
	if err := s.DB.Create(&db.TableUser{
		ID: "u-re", Username: &uname, Source: UserSourceDAO,
		Status: UserStatusEnabled, MFASecret: &secret,
	}).Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
	code := mfaFixCurrentCode(t, secret)

	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-mfa/recovery-codes/regenerate")
	fixJSONBody(c, `{"authCode":"`+code+`"}`)
	s.mfaRegenerateRecoveryCodes(mfaFixCtx("u-re", "carol", "dao"), c,
		&model.LoginControllerMfaPostLoginMfaRecoveryCodesRegenerateReq{AuthCode: code})

	if st, msg, _ := loginTestEnvelope(t, c); st != http.StatusOK {
		t.Fatalf("重生成失败 code=%d message=%s", st, msg)
	}
	row := mfaFixAuditRow(t, s, "User regenerated MFA recovery codes")
	mfaFixAssertAudit(t, row, "login.kuboard.cn", "mfa", "update",
		"User regenerated MFA recovery codes", "u-re")
}
