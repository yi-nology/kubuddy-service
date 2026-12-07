package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/oekit/logx"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// 用户状态（对应原 KuboardUserStatusEnum）。
const UserStatusEnabled = "enabled"

// 用户来源（与原 KuboardAuthenticationReader.KuboardUserSourceEnum 一致）。
const (
	UserSourceDAO     = "dao"
	UserSourceWebhook = "webhook"
)

// 登录失败时的中文文案（**逐字**取自上游 CustomSecurityException.messageFor）。
//
// 上游真相源：cn/kuboard/security/CustomSecurityException.java:40-44 + 95-112
//
//	BadCredentialsException / UsernameNotFoundException ⇒ 用户名或密码错误
//	LockedException            ⇒ 账号已被锁定，请稍后再试
//	AccountExpiredException    ⇒ 账号已过期
//	CredentialsExpiredException ⇒ 密码已过期（且恒带 data.accessState=passwordExpired）
//	DisabledException          ⇒ 账号已被禁用
//
// ⚠️ 状态码是 **401**（不是 500）：上游的 AuthenticationException 族一律由
// CustomSecurityException.handleAuthenticationException 渲染成
// ResponseEntity.status(UNAUTHORIZED) + KuboardResponse（code=401）。
// 实测坐实（19080）：错口令/用户不存在 ⇒ 401「用户名或密码错误」；
// 禁用 ⇒ 401「账号已被禁用」；账号到期 ⇒ 401「账号已过期」；
// 口令到期 ⇒ 401「密码已过期」+ data{accessState:passwordExpired}；
// 锁定 ⇒ 401「账号已被锁定，请稍后再试」。
const (
	msgBadCredentials  = "用户名或密码错误"
	msgUserLocked      = "账号已被锁定，请稍后再试"
	msgAccountExpired  = "账号已过期"
	msgAccountDisabled = "账号已被禁用"
	msgPasswordExpiry  = "密码已过期"
)

// login 实现 POST /api/login.kuboard.cn/v4/login。
//
// 严格对齐原实现 cn.kuboard.login.LoginService.login：
//  1. **密码是 Base64 编码的**（原实现 `Base64.getDecoder().decode(password)`）
//  2. userSource 必填，且只能是 dao / webhook，否则 400
//  3. 账号锁定 / 账号过期 / 密码过期 / 密码错 —— 一律 **HTTP 500**（原 CustomSecurityException）
//  4. 锁定判定基于 password_lock_count + 锁定窗口（默认 5 次 / 60 分钟）
//  5. 成功后重置 password_try_count，并写 last_login_*
func (s *Services) login(ctx context.Context, c *app.RequestContext, req any) {
	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415。
	// ⚠️ 「CT 头缺席 + 空体」在原版**走不到 CT 判定**（⇒ 下面的白标 500 分支），
	// 所以门只在「CT 头存在」或「有体」时生效（实测口径，见 auth_list_body.go）。
	if requestCTPresent(c) || len(bytes.TrimSpace(c.Request.Body())) > 0 {
		if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
			return
		}
	}
	// 空 body：原版 @RequestBody(required=true) 在 JSON 反序列化阶段就抛
	// "Required request body is missing"（HttpMessageNotReadableException）⇒
	// 白标 500，**到不了** @Valid 的 Bean 校验（那才是 400 ProblemDetail）。
	// hz 对全可选字段的结构体 bind 零值即"成功" ⇒ 必须在此显式分流。
	if len(c.Request.Body()) == 0 {
		white500(c, "/api/login.kuboard.cn/v4/login")
		return
	}
	r, ok := req.(*login.LoginControllerLoginReq)
	if !ok {
		// 请求体不是合法 JSON 对象 ⇒ 原版 HttpMessageNotReadableException ⇒ 白标 500
		white500(c, "/api/login.kuboard.cn/v4/login")
		return
	}

	// ---- @Valid @NotEmpty：username / password 必填 ----
	// 原版 KuboardLoginRequest 的 password 与 username 都带 @NotEmpty ⇒
	// 缺失或空串时在参数绑定阶段就抛 MethodArgumentNotValidException ⇒
	// handleMethodArgumentNotValid 渲染 **400 + KuboardResponse 信封**
	// （message = Spring 校验文案），不进 Controller 主体；原版全仓没有
	// "Invalid request content. 字样（ProblemDetail 形态不对，已按 ISSUE-045
	// 第 2 条的 CD 面口径重建）。
	if r.Password == "" || r.Username == "" {
		body := authRawBody(c)
		errs := make([]authValidField, 0, 2)
		// 字段序 = DTO 声明序（password, username）。原版违规集合是 HashSet，
		// 多字段时顺序本就不稳定 ⇒ 取声明序作为稳定口径（记档）。
		if r.Password == "" {
			errs = append(errs, authValidField{
				obj: "kuboardLoginRequest", field: "password", kind: authValidNotEmpty,
				javaType: "java.lang.String", rejected: authValidRejected(body, "password"),
			})
		}
		if r.Username == "" {
			errs = append(errs, authValidField{
				obj: "kuboardLoginRequest", field: "username", kind: authValidNotEmpty,
				javaType: "java.lang.String", rejected: authValidRejected(body, "username"),
			})
		}
		authValidationFail(c, authGenericLogin, 0, errs)
		return
	}

	// ---- 密码 Base64 解码（原版 LoginService.decodePassword）----
	// 非法 Base64 ⇒ IllegalArgumentException ⇒ KuboardException(BAD_REQUEST,
	// 「密码格式不正确，请重新输入」)（LoginService.java:88-95；实测 19080 逐字一致）。
	decoded, err := base64.StdEncoding.DecodeString(r.Password)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "密码格式不正确，请重新输入")
		return
	}

	// ---- userSource 校验（顺序与文案对齐原版 LoginService.java:129-134）----
	userSource := strings.TrimSpace(r.UserSource)
	if userSource == "" {
		response.Fail(c, http.StatusBadRequest,
			"缺少 userSource 参数（仅支持 dao 或 webhook）")
		return
	}
	if userSource != UserSourceDAO && userSource != UserSourceWebhook {
		response.Fail(c, http.StatusBadRequest,
			"不支持的 userSource '"+userSource+"'（仅支持 dao 或 webhook）")
		return
	}

	policy := s.Conf.LoadConfigLogin()
	if userSource == UserSourceWebhook && !policy.EnableUserRepositoryWebhook {
		// 上游：BadCredentialsException("Webhook user repository is disabled")
		// ⇒ AuthenticationException 族 ⇒ 401「用户名或密码错误」（实测 19080）。
		logx.Warn("登录失败", "username", strings.TrimSpace(r.Username), "reason", "webhook-repository-disabled")
		response.Fail(c, http.StatusUnauthorized, msgBadCredentials)
		return
	}

	username := strings.TrimSpace(r.Username)
	var user db.TableUser
	if userSource == UserSourceWebhook {
		// ---- ISSUE-005 webhook 用户源登录（对齐 LoginService webhook 分支）----
		// 原版走 webhookAuthenticationProvider：POST 认证给外部 webhook 服务，
		// 本地不做密码/锁定/过期校验（webhook 行 password=NULL，DaoAuthenticationProvider
		// 的 preAuthenticationChecks 不参与）。
		if st, msg := s.webhookAuthenticate(username, string(decoded)); st != 0 {
			response.Fail(c, st, msg)
			return
		}

		// 最佳努力取用户详情（LoginService.java:121-137：任何异常 ⇒ trace，fullName/email 留空串）
		fullName, email := "", ""
		if wu, _, _ := s.webhookFindByUsername(username); wu != nil {
			if wu.FullName != nil {
				fullName = *wu.FullName
			}
			if wu.Email != nil {
				email = *wu.Email
			}
		}

		// 本地影子行（WebhookUserProvisioningService.ensureWebhookUserRow）
		provUser, provSt, provMsg := s.webhookEnsureUserRow(username, fullName, email)
		if provSt != 0 {
			response.Fail(c, provSt, provMsg)
			return
		}
		user = provUser
	} else {
		// ---- dao 用户查询 ----
		err = s.DB.Where("username = ?", username).First(&user).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// 原版 daoAuthenticationManager **硬编码**
				// setHideUserNotFoundExceptions(true)（security/ConfigSecurity.java:87）
				// ⇒ UsernameNotFoundException 恒被 provider 改写成
				// BadCredentialsException("Bad credentials")；ConfigLogin.hideUserNotFoundExceptions
				// 只作用于 webhook code=2 分支（webhook/KuboardUserDetailsWebhook.java:140-146）。
				// 此前 Go 按该开关回「用户名 x 不存在」⇒ 可枚举存在的用户名，已对齐恒 Bad credentials。
				// 状态码：上游 AuthenticationException 族 ⇒ **401**（实测 19080）。
				logx.Warn("登录失败", "username", username, "reason", "user-not-found")
				response.Fail(c, http.StatusUnauthorized, msgBadCredentials)
				return
			}
			response.Fail(c, http.StatusInternalServerError, "查询用户失败")
			return
		}
	}

	// ---- 账号状态判定（对齐 UserEntity.accountLocked/passwordExpired/accountExpired）----
	// webhook 来源：本地影子行 password=NULL、状态由远端认证决定 ⇒ 跳过本地状态/密码校验
	//（原版 webhook 分支不走 DaoAuthenticationProvider 的 preAuthenticationChecks）。
	now := time.Now()
	isWebhook := userSource == UserSourceWebhook
	if !isWebhook {
		accountLocked := s.accountLocked(user, policy.PasswordPolicy, now)
		passwordExpired := user.PasswordExpiryDate != nil && user.PasswordExpiryDate.Before(now)
		// 上游 CustomUserDetailsService.buildUserDetails：**disabled 与 accountExpired 分开**
		//	disabled       = status != enabled
		//	accountExpired = expiryReached()（user_expiry_date 已过）
		// （UserEntity.accountExpired() 是两者**合并**版，只用于「要不要更新登录计数」判断。）
		accountDisabled := user.Status != UserStatusEnabled
		accountExpired := user.UserExpiryDate != nil && user.UserExpiryDate.Before(now)

		// 计数更新（对齐 CustomUserDetailsService.loadUserByUsername）——用**合并版**
		// accountExpired（status != enabled || expiryReached）。
		s.recordLoginAttempt(&user, accountLocked, passwordExpired,
			accountDisabled || accountExpired, policy, now)

		// ---- Spring Security 校验顺序（DefaultUserDetailsChecker → preAuthenticationChecks）----
		//	locked → accountExpired → credentialsExpired → disabled → 口令比对
		// 全部是 AuthenticationException 族 ⇒ 上游 CustomSecurityException 统一渲染成
		// **HTTP 401** + 中文文案（实测 19080 逐字一致）。
		if accountLocked {
			logx.Warn("登录失败", "username", username, "reason", "account-locked")
			failAuthState(c, http.StatusUnauthorized, msgUserLocked, loginAccessState(policy, "locked"))
			return
		}
		if accountExpired {
			logx.Warn("登录失败", "username", username, "reason", "account-expired")
			failAuthState(c, http.StatusUnauthorized, msgAccountExpired, loginAccessState(policy, "expired"))
			return
		}
		if passwordExpired {
			// CredentialsExpiredException 这一支**恒带** data.accessState=passwordExpired
			//（CustomSecurityException.accessStateFor：不受 detailedLoginFailureMessages 约束）。
			logx.Warn("登录失败", "username", username, "reason", "password-expired")
			response.FailData(c, http.StatusUnauthorized, msgPasswordExpiry,
				map[string]string{"accessState": "passwordExpired"})
			return
		}
		if accountDisabled {
			logx.Warn("登录失败", "username", username, "reason", "account-disabled")
			failAuthState(c, http.StatusUnauthorized, msgAccountDisabled, loginAccessState(policy, "disabled"))
			return
		}

		// ---- 密码校验 ----
		if user.Password == nil || *user.Password == "" {
			logx.Warn("登录失败", "username", username, "reason", "no-password-on-record")
			response.Fail(c, http.StatusUnauthorized, msgBadCredentials)
			return
		}
		if err := bcrypt.CompareHashAndPassword([]byte(*user.Password), decoded); err != nil {
			// 只记分类，**不打口令 / base64 口令 / 哈希**。
			logx.Warn("登录失败", "username", username, "reason", "bad-credentials")
			response.Fail(c, http.StatusUnauthorized, msgBadCredentials)
			return
		}
	}

	// ---- MFA（对齐 MfaValidator.validateOnLogin + LoginService.java:135-174）----
	mfaVerified := false
	bindRequired := false
	if policy.EnableMfa {
		if user.MFASecret != nil { // Java 只判 null（isBound = getMfaSecret() != null）
			code := r.TotpCode
			if code == "" {
				// MfaRequiredException + data={mfaRequired:true} ⇒ 400 错误体带 data
				logx.Warn("登录失败", "username", username, "reason", "mfa-code-required")
				response.FailData(c, http.StatusBadRequest, "MFA 校验码必填", map[string]bool{"mfaRequired": true})
				return
			}
			valid := false
			// 6 位数字 ⇒ 先试 TOTP（stepRange=window*2 ⇒ window=1 时 ±2 个时间步）；
			// 非 6 位数字直接落恢复码/紧急码
			if mfaCodeRe.MatchString(code) {
				valid = mfaVerifyCode(*user.MFASecret, code, time.Now().UnixMilli(), 1)
			}
			// 紧急码（管理员重置 MFA 时签发）⇒ 命中即消费
			if !valid && user.MFAEmergencyCodes != nil {
				if left, hit := mfaVerifyAndConsumeRecoveryCode(*user.MFAEmergencyCodes, code); hit {
					valid = true
					_ = s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).
						Update("mfa_emergency_codes", left).Error
				}
			}
			// 恢复码 ⇒ 命中即消费
			if !valid && user.MFARecoveryCodes != nil {
				if left, hit := mfaVerifyAndConsumeRecoveryCode(*user.MFARecoveryCodes, code); hit {
					valid = true
					_ = s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).
						Update("mfa_recovery_codes", left).Error
				}
			}
			if !valid {
				// MfaInvalidCodeException ⇒ 400（LoginService.java:144-145 原样抛出）
				// 只记分类，**不打 TOTP 码 / 恢复码 / 紧急码**。
				logx.Warn("登录失败", "username", username, "reason", "mfa-invalid-code")
				response.Fail(c, http.StatusBadRequest, "MFA 校验码无效")
				return
			}
			mfaVerified = true
		} else if policy.MfaBindRequired {
			// MfaBindRequiredException **不抛出** ⇒ resp.mfaBindRequired=true，
			// 照常发 token、mfaVerified=false（LoginService.java:146-149）
			bindRequired = true
		} else {
			// 未绑定且不强制绑定 ⇒ validateOnLogin 正常返回 ⇒ mfaVerified=true
			mfaVerified = true
		}
	}

	// 剩余恢复码数（对齐 LoginService.java:152-173：取的是**消费前**的行 ——
	// userEntity 在 validateOnLogin 消费恢复码之前已加载 ⇒ 含本次刚消费的那条）。
	recoveryRemaining := int32(0)
	if mfaVerified && user.MFARecoveryCodes != nil {
		if s := *user.MFARecoveryCodes; strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			inner := strings.TrimSpace(s[1 : len(s)-1])
			if inner != "" {
				// Java 按字符数 ','（BCrypt 哈希不含逗号 ⇒ 等价）
				recoveryRemaining = int32(1 + strings.Count(inner, ","))
			}
		}
	}

	// tokenId 对齐原版 KbUid.generateShortUid()（12 位短 uid，同时进 JWT jti）；
	// un claim 用请求里的 username（LoginService.java:176 claim("un", loginRequest.getUsername())）
	tokenID := authNextUid()
	token, err := s.issueToken(user.ID, username, userSource, tokenID, mfaVerified, policy)
	if err != nil {
		logx.Error("签发令牌失败", "err", err, "user", user.ID)
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}

	// last_login_ip 与原版 KuboardAuthenticationReader.getRemoteIp 同口径：
	// X-Forwarded-For 首段 → Proxy-Client-IP → WL-Proxy-Client-IP → remoteAddr
	//（复用 auditRemoteIP；此前 c.ClientIP() 走 Hertz 的 trusted-proxy 解析，
	// 伪造头与远端地址的取舍都与原版不同）。
	remoteIP := auditRemoteIP(c)
	// 对齐 LoginService.java:202-207：成功登录把 try 与 lock 两组计数**全部归零**
	//（loadUserByUsername 每次加载都会 +1，含成功登录 ⇒ 漏掉 lock 组归零会导致
	// 窗口内连续成功登录 maxPasswordRetryCount 次后把自己锁死）。
	// webhook 来源：只更新 last_login_*（LoginService.java:205-210 isWebhook 分支）。
	updates := map[string]any{
		"last_login_token_id": tokenID,
		"last_login_time":     now,
		"last_login_ip":       remoteIP,
	}
	if !isWebhook {
		updates["password_try_count"] = 0
		updates["password_try_time"] = now
		updates["password_lock_count"] = 0
		updates["password_lock_time"] = now
	}
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
		logx.Error("更新登录信息失败", "err", err, "user", user.ID)
	}

	// 响应字段序 = Java 声明序（Jackson 按声明序序列化 + NON_NULL 省略 null）：
	// accessToken, tokenId, mfaRequired?, mfaBindRequired?, mfaRecoveryCodesRemaining, mfaVerified?
	//（mfaRequired 原版从未 set ⇒ 恒省略）。此前 mfaRecoveryCodesRemaining 排在
	// mfaBindRequired 之前，与声明序相反，已调正。
	out := orderedmap.New().
		Put("accessToken", token).
		Put("tokenId", tokenID)
	if bindRequired {
		out.Put("mfaBindRequired", true)
	}
	out.Put("mfaRecoveryCodesRemaining", recoveryRemaining)
	if mfaVerified {
		out.Put("mfaVerified", true)
	}
	// 安全日志：**不打 accessToken / tokenId(jti) / 口令**。
	logx.Info("登录成功", "user", user.ID, "userSource", userSource, "remoteIP", remoteIP, "mfaVerified", mfaVerified)
	response.OK(c, out)
}

// accountLocked 对齐 UserEntity.accountLocked()：
//
//	locked = passwordLockCount >= maxPasswordRetryCount
//	         && (passwordLockTime == nil || passwordLockTime > now - lockInterval)
func (s *Services) accountLocked(user db.TableUser, policy *sysconf.ConfigLoginPasswordPolicy, now time.Time) bool {
	lockCount := 0
	if user.PasswordLockCount != nil {
		lockCount = *user.PasswordLockCount
	}
	locked := lockCount >= policy.MaxPasswordRetryCount
	if user.PasswordLockTime != nil {
		window := now.Add(-policy.LockWindow())
		locked = locked && user.PasswordLockTime.After(window)
	}
	return locked
}

// recordLoginAttempt 对齐 CustomUserDetailsService.loadUserByUsername 的计数更新。
//
//	· password_try_count 每次加载用户都 +1
//	· password_lock_count 在锁定窗口内 +1；不在窗口内则重置为 1
//	· 密码过期 / 账号过期时不做任何更新
func (s *Services) recordLoginAttempt(user *db.TableUser, accountLocked, passwordExpired, accountExpired bool,
	policy *sysconf.ConfigLogin, now time.Time) {

	if passwordExpired || accountExpired {
		return
	}
	updates := map[string]any{
		"password_try_count": user.PasswordTryCount + 1,
		"password_try_time":  now,
	}
	if !accountLocked {
		lockCount := 0
		if user.PasswordLockCount != nil {
			lockCount = *user.PasswordLockCount
		}
		inLockWindow := user.PasswordLockTime != nil &&
			user.PasswordLockTime.After(now.Add(-policy.PasswordPolicy.LockWindow()))
		if !inLockWindow {
			updates["password_lock_count"] = 1
			updates["password_lock_time"] = now
		} else {
			updates["password_lock_count"] = lockCount + 1
			updates["password_lock_time"] = now
		}
	}
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
		logx.Warn("更新登录计数失败", "err", err, "user", user.ID)
	}
}

// issueToken 签发 JWT（claims 与原实现一致）。tokenID 由调用方传入
// （对齐原版 KbUid.generateShortUid：12 位短 uid，同时进 jti 与响应）。
func (s *Services) issueToken(userID, username, source, tokenID string, mfaVerified bool, policy *sysconf.ConfigLogin) (string, error) {
	keys, err := s.Keys.Keys()
	if err != nil {
		return "", err
	}
	return keys.Issue(userID, username, source, tokenID, mfaVerified,
		policy.SessionTimeout(), time.Now())
}

// white500 是 Spring 默认错误页 JSON（NPE/未受控异常的白标 500）。
func white500(c *app.RequestContext, path string) {
	response.WhiteLabel(c, 500, "Internal Server Error", path, false, false, response.ModeChunked)
}

// White500 是 white500 的导出版，供 handler 层使用（登录端点的 body 绑定失败
// 在原版就是白标 500，见 login_body_gate.go 的实测口径）。
func White500(c *app.RequestContext, path string) { white500(c, path) }

// loginAccessState 对齐上游 CustomSecurityException.accessStateFor：仅在
// ConfigLogin.detailedLoginFailureMessages 开启时，locked / expired / disabled 三类
// 登录失败附带 data.accessState（默认关闭 ⇒ 不带 data）。密码过期那一支恒带，
// 不走这里（上游 accessStateFor 的第一个分支不受开关约束）。
func loginAccessState(policy *sysconf.ConfigLogin, state string) map[string]string {
	if policy == nil || !policy.DetailedLoginFailureMessages {
		return nil
	}
	return map[string]string{"accessState": state}
}

// failAuthState 按是否带 accessState 选择信封形态：上游只有 accessState 非 null
// 时才 setData（KuboardResponse 的 NON_NULL 序列化 ⇒ 关闭时响应里没有 data 段）。
func failAuthState(c *app.RequestContext, status int, message string, extra map[string]string) {
	if extra == nil {
		response.Fail(c, status, message)
		return
	}
	response.FailData(c, status, message, extra)
}
