package service

// 登录面修复钉测（审计项 1-login / 2 / 6 / 7）：
//
//   - @Valid 空字段 ⇒ 400 RFC 7807 ProblemDetail（detail 固定
//     "Invalid request content."）—— ISSUE-053 订正（原断言为 KuboardResponse）
//   - dao 用户不存在恒回 "Bad credentials"（hideUserNotFoundExceptions 只管 webhook code=2）
//   - 登录成功响应字段序 = Java 声明序（mfaBindRequired 在 mfaRecoveryCodesRemaining 之前）
//   - last_login_ip 按 XFF → Proxy-Client-IP → WL-Proxy-Client-IP → remoteAddr
//
// 断言口径：逐字文案 / 键序 / 落库列值，不是"没报错"。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/crypto/bcrypt"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// loginTestEnvelope 解出响应的 code/message/content-type。
//
// 兼容两种形态（ISSUE-053）：KuboardResponse 信封取 code/message；
// RFC 7807 ProblemDetail（请求体 @Valid 失败时原版即此形态）取 status/detail。
// 两族键不相交（信封是 code/message/exception/data/timestamp），不会误判。
func loginTestEnvelope(t *testing.T, c *app.RequestContext) (int, string, string) {
	t.Helper()
	body := c.Response.Body()
	var pd struct {
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &pd); err == nil && pd.Status != 0 && pd.Detail != "" {
		return pd.Status, pd.Detail, string(c.Response.Header.ContentType())
	}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("响应体不是信封 JSON: %v (body=%s)", err, body)
	}
	return env.Code, env.Message, string(c.Response.Header.ContentType())
}

// newLoginTestServices 起一套内存库上的服务集合。
//
// 无条件补三张表（缺表 ⇒ 删除路径直接失败）：
//
//   - kb_system_config：令牌密钥自愈与 ConfigLogin 读写都要它；
//   - kb_u_user_group / kb_u_key_secret：**删除用户**路径要碰它们
//     （原版 UserService.deleteUserByUid 也是先删这两张表的关联行再删主行），
//     复刻现在按原版语义走事务（ISSUE-079）⇒ 缺表会让整个删除回滚并报
//     "no such table"。
func newLoginTestServices(t *testing.T, models ...any) *Services {
	t.Helper()
	d := newFixTestDB(t)
	base := []any{&db.TableSystemConfig{}, &db.TableUserGroup{}, &db.TableUserKeySecret{}}
	fixMigrate(t, d, append(base, models...)...)
	store := sysconf.New(d)
	return &Services{DB: d, Cfg: &config.Config{}, Conf: store, Keys: auth.NewKeyManager(store)}
}

// insertLoginTestUser 落一个启用的 dao 用户（bcrypt 口令）。
func insertLoginTestUser(t *testing.T, s *Services, id, username, password string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt 失败: %v", err)
	}
	hashStr := string(hash)
	u := db.TableUser{
		ID: id, Username: &username, Source: UserSourceDAO,
		Status: UserStatusEnabled, Password: &hashStr,
	}
	if err := s.DB.Create(&u).Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
}

// setLoginTestConfig 写入 ConfigLogin（覆盖默认值）。
func setLoginTestConfig(t *testing.T, s *Services, mutate func(*sysconf.ConfigLogin)) {
	t.Helper()
	cfg := sysconf.DefaultConfigLogin()
	mutate(cfg)
	if err := s.Conf.Set("ConfigLogin", "kuboard-server", "kuboard-server", cfg); err != nil {
		t.Fatalf("写入 ConfigLogin 失败: %v", err)
	}
}

// loginTestInvoke 直接调 login 处理器（body 走 Hertz 请求体，req 由调用方按绑定结果构造）。
func loginTestInvoke(s *Services, c *app.RequestContext, req *login.LoginControllerLoginReq) {
	s.login(context.Background(), c, req)
}

// ---------- 项1（login）：@Valid 空字段 ⇒ 400 ProblemDetail（ISSUE-053 订正） ----------

// TestLoginValidEmptyFieldsSpringMessage 钉住 username/password 为空串时的逐字响应。
func TestLoginValidEmptyFieldsSpringMessage(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"","username":"","userSource":"dao"}`)
	loginTestInvoke(s, c, &login.LoginControllerLoginReq{UserSource: "dao"})

	want := "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.model.KuboardLoginResponse>" +
		" cn.kuboard.login.LoginController.login(cn.kuboard.auth.model.KuboardLoginRequest) with 2 errors: " +
		"[Field error in object 'kuboardLoginRequest' on field 'password': rejected value []; " +
		"codes [NotEmpty.kuboardLoginRequest.password,NotEmpty.password,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardLoginRequest.password,password]; arguments []; default message [password]]; " +
		"default message [must not be empty]] " +
		"[Field error in object 'kuboardLoginRequest' on field 'username': rejected value []; " +
		"codes [NotEmpty.kuboardLoginRequest.username,NotEmpty.username,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardLoginRequest.username,username]; arguments []; default message [username]]; " +
		"default message [must not be empty]] "
	// ISSUE-053：请求体 @Valid 失败 ⇒ 400 ProblemDetail（want 只落日志）
	assertBodyValidationProblem(t, c, want)
}

// TestLoginValidMissingFieldRejectedNull 钉住「字段缺失 ⇒ rejected value [null]」
// （Java 侧缺失字段是 null，不是空串）。
func TestLoginValidMissingFieldRejectedNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw=="}`)
	loginTestInvoke(s, c, &login.LoginControllerLoginReq{Password: "cGFzcw=="})

	want := "Validation failed for argument [0] in public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.model.KuboardLoginResponse>" +
		" cn.kuboard.login.LoginController.login(cn.kuboard.auth.model.KuboardLoginRequest): " +
		"[Field error in object 'kuboardLoginRequest' on field 'username': rejected value [null]; " +
		"codes [NotEmpty.kuboardLoginRequest.username,NotEmpty.username,NotEmpty.java.lang.String,NotEmpty]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardLoginRequest.username,username]; arguments []; default message [username]]; " +
		"default message [must not be empty]] "
	// ISSUE-053：请求体 @Valid 失败 ⇒ 400 ProblemDetail（want 只落日志）
	assertBodyValidationProblem(t, c, want)
}

// ---------- 项2：dao 用户不存在恒回 Bad credentials ----------

// TestLoginDaoUserNotFoundAlwaysBadCredentials 钉住：hideUserNotFoundExceptions=false 时
// dao 分支也不再回「用户名 x 不存在」（该开关只作用于 webhook code=2）。
func TestLoginDaoUserNotFoundAlwaysBadCredentials(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.HideUserNotFoundExceptions = false // 修复前 Go 会走「用户名 ghost 不存在」
	})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
	fixJSONBody(c, `{"password":"cGFzcw==","username":"ghost","userSource":"dao"}`)
	loginTestInvoke(s, c, &login.LoginControllerLoginReq{
		Username: "ghost", Password: "cGFzcw==", UserSource: "dao",
	})

	// ⚠️ 状态码是 **401**（不是 500）：上游 BadCredentialsException / UsernameNotFoundException
	// 都由 CustomSecurityException.handleAuthenticationException 渲染成
	// ResponseEntity.status(UNAUTHORIZED) + KuboardResponse（code=401）。
	// 实测坐实（19080）：dao 错口令 / 用户不存在 ⇒ 401「用户名或密码错误」。
	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", code)
	}
	if msg != msgBadCredentials {
		t.Fatalf("message = %q, want %q（原版 provider 硬编码 hide=true ⇒ 恒 Bad credentials）", msg, msgBadCredentials)
	}
	if strings.Contains(msg, "不存在") {
		t.Fatalf("不得回「用户名不存在」文案（可枚举用户）: %q", msg)
	}
}

// ---------- 项6：登录成功响应字段序 ----------

// TestLoginResponseFieldOrder 钉住 data 键序 = Java 声明序：
// accessToken, tokenId, mfaBindRequired?, mfaRecoveryCodesRemaining, mfaVerified?
func TestLoginResponseFieldOrder(t *testing.T) {
	cases := []struct {
		name        string
		enableMfa   bool
		bindRequire bool
		wantKeys    []string
		absentKey   string
	}{
		{
			name:      "强制绑定：mfaBindRequired 排在 mfaRecoveryCodesRemaining 之前",
			enableMfa: true, bindRequire: true,
			wantKeys:  []string{"accessToken", "tokenId", "mfaBindRequired", "mfaRecoveryCodesRemaining"},
			absentKey: "mfaVerified",
		},
		{
			name:      "已通过校验：mfaRecoveryCodesRemaining 排在 mfaVerified 之前",
			enableMfa: true, bindRequire: false,
			wantKeys:  []string{"accessToken", "tokenId", "mfaRecoveryCodesRemaining", "mfaVerified"},
			absentKey: "mfaBindRequired",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newLoginTestServices(t, &db.TableUser{})
			setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
				cfg.EnableMfa = tc.enableMfa
				cfg.MfaBindRequired = tc.bindRequire
			})
			insertLoginTestUser(t, s, "u-order", "order_user", "Kuboard123")

			pw := base64.StdEncoding.EncodeToString([]byte("Kuboard123"))
			c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
			fixJSONBody(c, `{"password":"`+pw+`","username":"order_user","userSource":"dao"}`)
			loginTestInvoke(s, c, &login.LoginControllerLoginReq{
				Username: "order_user", Password: pw, UserSource: "dao",
			})

			code, msg, _ := loginTestEnvelope(t, c)
			if code != http.StatusOK {
				t.Fatalf("登录失败 code=%d message=%s", code, msg)
			}
			body := string(c.Response.Body())
			// 用 "key": 形态定位：JWT 是 base64url，不含引号与冒号，不会误命中。
			prev := -1
			for _, k := range tc.wantKeys {
				idx := strings.Index(body, `"`+k+`":`)
				if idx < 0 {
					t.Fatalf("响应缺少键 %s (body=%s)", k, body)
				}
				if idx < prev {
					t.Fatalf("键序错误：%s 出现在前一键之前 (body=%s)", k, body)
				}
				prev = idx
			}
			if tc.absentKey != "" && strings.Contains(body, `"`+tc.absentKey+`":`) {
				t.Fatalf("不应出现键 %s (body=%s)", tc.absentKey, body)
			}
		})
	}
}

// ---------- 项7：last_login_ip 口径 ----------

// TestLoginLastLoginIPUsesForwardedChain 钉住 last_login_ip 走原版
// X-Forwarded-For 首段 → Proxy-Client-IP → WL-Proxy-Client-IP → remoteAddr。
func TestLoginLastLoginIPUsesForwardedChain(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{
			name:    "XFF 首段（多跳取第一段）",
			headers: map[string]string{"X-Forwarded-For": "203.0.113.7, 10.1.2.3"},
			want:    "203.0.113.7",
		},
		{
			name:    "无 XFF 时退到 Proxy-Client-IP",
			headers: map[string]string{"Proxy-Client-IP": "198.51.100.9"},
			want:    "198.51.100.9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newLoginTestServices(t, &db.TableUser{})
			insertLoginTestUser(t, s, "u-ip", "ip_user", "Kuboard123")

			pw := base64.StdEncoding.EncodeToString([]byte("Kuboard123"))
			c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login")
			for k, v := range tc.headers {
				c.Request.Header.Set(k, v)
			}
			fixJSONBody(c, `{"password":"`+pw+`","username":"ip_user","userSource":"dao"}`)
			loginTestInvoke(s, c, &login.LoginControllerLoginReq{
				Username: "ip_user", Password: pw, UserSource: "dao",
			})
			code, msg, _ := loginTestEnvelope(t, c)
			if code != http.StatusOK {
				t.Fatalf("登录失败 code=%d message=%s", code, msg)
			}

			var row db.TableUser
			if err := s.DB.Where("id = ?", "u-ip").First(&row).Error; err != nil {
				t.Fatalf("查用户失败: %v", err)
			}
			if row.LastLoginIP == nil || *row.LastLoginIP != tc.want {
				got := "<nil>"
				if row.LastLoginIP != nil {
					got = *row.LastLoginIP
				}
				t.Fatalf("last_login_ip = %q, want %q", got, tc.want)
			}
		})
	}
}
