package service

// 登录端点**错误面契约**的钉测（2026-12-02 第二十三轮 OIDC 组）。
//
// 上游真相源：
//   - cn/kuboard/login/LoginService.java:88-95（decodePassword ⇒ 400）
//     与 :129-134（userSource 校验 ⇒ 400）；
//   - cn/kuboard/security/CustomSecurityException.java:40-44 + 95-112
//     （AuthenticationException 族 ⇒ **HTTP 401** + 中文文案）。
//
// 实测坐实（原版实例 19080 逐字）：
//
//	错口令 / 用户不存在 ⇒ 401 「用户名或密码错误」
//	禁用                 ⇒ 401 「账号已被禁用」
//	账号到期             ⇒ 401 「账号已过期」
//	口令到期             ⇒ 401 「密码已过期」 + data.accessState=passwordExpired
//	锁定                 ⇒ 401 「账号已被锁定，请稍后再试」
//	webhook 未启用       ⇒ 401 「用户名或密码错误」
//	非 base64 口令       ⇒ 400 「密码格式不正确，请重新输入」
//	缺 userSource        ⇒ 400 「缺少 userSource 参数（仅支持 dao 或 webhook）」
//	不支持的 userSource  ⇒ 400 「不支持的 userSource 'X'（仅支持 dao 或 webhook）」
//
// ⚠️ 复刻端此前是 500 + 英文文案（Bad credentials / User account is locked …），
// 与上游不一致；本组用例把判据钉到上游口径。

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// loginEnvelopeFull 取完整信封（含 data 段）。
func loginEnvelopeFull(t *testing.T, c *app.RequestContext) (int, string, map[string]any) {
	t.Helper()
	var env struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	body := c.Response.Body()
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("响应体不是信封 JSON: %v (body=%s)", err, body)
	}
	return env.Code, env.Message, env.Data
}

// loginInvokeOK 直接调 login 处理器。
func loginInvokeOK(s *Services, c *app.RequestContext, username, password, userSource string) {
	loginTestInvoke(s, c, &login.LoginControllerLoginReq{
		UserSource: userSource, Username: username, Password: password,
	})
}

// TestLoginBadCredentialsIs401Chinese 钉住错口令 ⇒ 401 + 「用户名或密码错误」。
func TestLoginBadCredentialsIs401Chinese(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	insertLoginTestUser(t, s, "u-bad-cred", "bob", "Kuboard123")
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"d3Jvbmc=","username":"bob","userSource":"dao"}`)
	loginInvokeOK(s, c, "bob", "d3Jvbmc=", "dao")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("错口令应 401，实际 %d", code)
	}
	if msg != "用户名或密码错误" {
		t.Errorf("文案应逐字为「用户名或密码错误」，实际 %q", msg)
	}
}

// TestLoginUserNotFoundIs401 钉住用户不存在 ⇒ 401 + 「用户名或密码错误」。
func TestLoginUserNotFoundIs401(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw==","username":"ghost","userSource":"dao"}`)
	loginInvokeOK(s, c, "ghost", "cGFzcw==", "dao")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("用户不存在应 401，实际 %d", code)
	}
	if msg != "用户名或密码错误" {
		t.Errorf("文案应逐字为「用户名或密码错误」，实际 %q", msg)
	}
}

// TestLoginDisabledAccountIs401 钉住账号被禁用 ⇒ 401 + 「账号已被禁用」。
//
// 上游 CustomUserDetailsService.buildUserDetails：disabled = status != enabled；
// 与 accountExpired（user_expiry_date 已过）是**两个独立**判据 ⇒ 两种文案必须分开。
func TestLoginDisabledAccountIs401(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	insertLoginTestUser(t, s, "u-disabled", "bob", "Kuboard123")
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", "u-disabled").
		Update("status", "disabled").Error; err != nil {
		t.Fatalf("改状态失败: %v", err)
	}
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw==","username":"bob","userSource":"dao"}`)
	loginInvokeOK(s, c, "bob", "cGFzcw==", "dao")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("禁用账号应 401，实际 %d", code)
	}
	if msg != "账号已被禁用" {
		t.Errorf("文案应逐字为「账号已被禁用」，实际 %q", msg)
	}
}

// TestLoginExpiredAccountIs401 钉住账号到期 ⇒ 401 + 「账号已过期」。
func TestLoginExpiredAccountIs401(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	insertLoginTestUser(t, s, "u-expired", "bob", "Kuboard123")
	past := time.Now().AddDate(-1, 0, 0)
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", "u-expired").
		Update("user_expiry_date", past).Error; err != nil {
		t.Fatalf("改失效日期失败: %v", err)
	}
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw==","username":"bob","userSource":"dao"}`)
	loginInvokeOK(s, c, "bob", "cGFzcw==", "dao")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("到期账号应 401，实际 %d", code)
	}
	if msg != "账号已过期" {
		t.Errorf("文案应逐字为「账号已过期」，实际 %q", msg)
	}
}

// TestLoginPasswordExpiredIs401WithAccessState 钉住口令到期 ⇒ 401 + 「密码已过期」
// 且 data.accessState=passwordExpired（这一支**恒带** data，不受
// detailedLoginFailureMessages 开关约束 —— 上游 accessStateFor 的 CredentialsExpired 分支）。
func TestLoginPasswordExpiredIs401WithAccessState(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	insertLoginTestUser(t, s, "u-pwexp", "bob", "Kuboard123")
	past := time.Now().AddDate(-1, 0, 0)
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", "u-pwexp").
		Update("password_expiry_date", past).Error; err != nil {
		t.Fatalf("改口令失效日期失败: %v", err)
	}
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw==","username":"bob","userSource":"dao"}`)
	loginInvokeOK(s, c, "bob", "cGFzcw==", "dao")

	code, msg, data := loginEnvelopeFull(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("口令到期应 401，实际 %d", code)
	}
	if msg != "密码已过期" {
		t.Errorf("文案应逐字为「密码已过期」，实际 %q", msg)
	}
	if data["accessState"] != "passwordExpired" {
		t.Errorf("data.accessState 应为 passwordExpired，实际 %v", data)
	}
}

// TestLoginInvalidBase64PasswordIs400 钉住非 base64 口令 ⇒ 400 + 上游文案。
//
// 上游 LoginService.decodePassword：IllegalArgumentException ⇒ KuboardException(BAD_REQUEST,
// 「密码格式不正确，请重新输入」)（不是 500，也不是 base64 库的英文报错）。
func TestLoginInvalidBase64PasswordIs400(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"!!!not-base64!!!","username":"bob","userSource":"dao"}`)
	loginInvokeOK(s, c, "bob", "!!!not-base64!!!", "dao")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusBadRequest {
		t.Fatalf("非 base64 口令应 400，实际 %d", code)
	}
	if msg != "密码格式不正确，请重新输入" {
		t.Errorf("文案应逐字为「密码格式不正确，请重新输入」，实际 %q", msg)
	}
}

// TestLoginUserSourceValidationMessages 钉住 userSource 两条 400 的逐字文案。
func TestLoginUserSourceValidationMessages(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})

	c1 := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c1, `{"password":"cGFzcw==","username":"bob"}`)
	loginInvokeOK(s, c1, "bob", "cGFzcw==", "")
	code1, msg1, _ := loginTestEnvelope(t, c1)
	if code1 != http.StatusBadRequest || msg1 != "缺少 userSource 参数（仅支持 dao 或 webhook）" {
		t.Errorf("缺 userSource 应 400 + 上游文案，实际 %d %q", code1, msg1)
	}

	c2 := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c2, `{"password":"cGFzcw==","username":"bob","userSource":"oidc"}`)
	loginInvokeOK(s, c2, "bob", "cGFzcw==", "oidc")
	code2, msg2, _ := loginTestEnvelope(t, c2)
	if code2 != http.StatusBadRequest ||
		msg2 != "不支持的 userSource 'oidc'（仅支持 dao 或 webhook）" {
		t.Errorf("不支持的 userSource 应 400 + 上游文案，实际 %d %q", code2, msg2)
	}
}

// TestLoginWebhookRepositoryDisabledIs401 钉住 webhook 未启用 ⇒ 401「用户名或密码错误」。
//
// 上游：BadCredentialsException("Webhook user repository is disabled")
// ⇒ AuthenticationException 族 ⇒ 401 + 通用文案（不暴露「webhook 未启用」）。
func TestLoginWebhookRepositoryDisabledIs401(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableUserRepositoryWebhook = false
	})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw==","username":"bob","userSource":"webhook"}`)
	loginInvokeOK(s, c, "bob", "cGFzcw==", "webhook")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("webhook 未启用应 401，实际 %d", code)
	}
	if msg != "用户名或密码错误" {
		t.Errorf("文案应逐字为「用户名或密码错误」，实际 %q", msg)
	}
}

// TestLoginAccessStateFollowsDetailedFailureMessages 钉住 ConfigLogin.
// detailedLoginFailureMessages 的消费面（上游 CustomSecurityException.accessStateFor：
// 该开关只影响 accessState，不影响中文文案）：
//   - 关闭（默认）⇒ 禁用/锁定/到期三类失败**不带** data；
//   - 打开 ⇒ 带 data.accessState = disabled / locked / expired。
//
// 密码过期那一支恒带 passwordExpired，不受开关约束（另有用例钉住）。
func TestLoginAccessStateFollowsDetailedFailureMessages(t *testing.T) {
	const passwordB64 = "S3Vib2FyZDEyMw==" // base64("Kuboard123")

	invokeDisabled := func(t *testing.T, detailed bool) (int, string, map[string]any) {
		t.Helper()
		s := newLoginTestServices(t, &db.TableUser{})
		insertLoginTestUser(t, s, "u-disabled", "carol", "Kuboard123")
		if err := s.DB.Model(&db.TableUser{}).Where("id = ?", "u-disabled").
			Update("status", "disabled").Error; err != nil {
			t.Fatalf("置禁用失败: %v", err)
		}
		if detailed {
			setLoginTestConfig(t, s, func(c *sysconf.ConfigLogin) {
				c.DetailedLoginFailureMessages = true
			})
		}
		c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
		fixJSONBody(c, `{"password":"`+passwordB64+`","username":"carol","userSource":"dao"}`)
		loginInvokeOK(s, c, "carol", passwordB64, "dao")
		return loginEnvelopeFull(t, c)
	}

	t.Run("开关关闭时不带 data", func(t *testing.T) {
		code, msg, data := invokeDisabled(t, false)
		if code != http.StatusUnauthorized || msg != "账号已被禁用" {
			t.Fatalf("code=%d msg=%q, want 401 + 账号已被禁用", code, msg)
		}
		if data != nil {
			t.Fatalf("开关关闭时不应带 data: %v", data)
		}
	})

	t.Run("开关打开时带 accessState=disabled", func(t *testing.T) {
		code, msg, data := invokeDisabled(t, true)
		if code != http.StatusUnauthorized || msg != "账号已被禁用" {
			t.Fatalf("code=%d msg=%q, want 401 + 账号已被禁用", code, msg)
		}
		if data["accessState"] != "disabled" {
			t.Fatalf("data.accessState = %v, want disabled (data=%v)", data["accessState"], data)
		}
	})
}
