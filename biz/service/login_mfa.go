package service

// LoginControllerMfa（/api/login.kuboard.cn/v4/login-mfa/**）的 4 条路由实现。
//
// 对齐原版 cn.kuboard.login.LoginControllerMfa + cn.kuboard.auth.mfa.MfaEnrollmentService：
//
//   - getEnroll                          GET    /login-mfa/enroll
//   - postEnroll                         POST   /login-mfa/enroll
//   - deleteEnroll                       DELETE /login-mfa/enroll
//   - postLoginMfaRecoveryCodesRegenerate POST  /login-mfa/recovery-codes/regenerate
//
// 关键语义（全部实测自原版）：
//   - 未启用 MFA（ConfigLogin.enableMfa=false）⇒ getEnroll 抛 412「管理员未启用 MFA」
//   - 已绑定 ⇒ 409「MFA 已绑定」
//   - 未绑定（解绑/重生成恢复码）⇒ 409「MFA 未绑定」
//   - 校验码无效 ⇒ 400「MFA 校验码无效」
//   - **TOTP 码不是 6 位数字** ⇒ 原版 TotpUtils.verifyCode 抛 IllegalArgumentException
//     ⇒ 500「code must be a 6-digit number」（不是 400）
//   - 请求体 @Valid：postEnroll 需要 totpCode、deleteEnroll 需要 currentPassword、
//     regenerate 需要 authCode ⇒ 缺失时是**绑定阶段**的 400：KuboardResponse
//     信封 + Spring 校验 message（handleMethodArgumentNotValid），不是业务错误
//     ——原版全仓没有 "Invalid request content. 字样
//   - 恢复码：10 个 × 16 位 Base32 字符，落库时逐个 bcrypt 后存成 JSON 数组
//   - recoveryCodesRemaining / remaining 是 Java 的 **int 基本类型** ⇒ 永远出现在 JSON 里
//     （恢复码关闭时值为 0）
//
// TOTP 原语（mfaGenerateSecret / mfaGenerateOtpauthUri / mfaVerifyCode / mfaCodeRe /
// mfaBase32Alphabet）复用同包的 mfa_totp.go。

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册 MFA 的 4 条路由。
func init() {
	Register("LoginControllerMfa.getEnroll", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mfaGetEnroll(ctx, c, req)
	})
	Register("LoginControllerMfa.postEnroll", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mfaPostEnroll(ctx, c, req)
	})
	Register("LoginControllerMfa.deleteEnroll", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mfaDeleteEnroll(ctx, c, req)
	})
	Register("LoginControllerMfa.postLoginMfaRecoveryCodesRegenerate", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mfaRegenerateRecoveryCodes(ctx, c, req)
	})
}

// mfaRecoveryCodeCount 与原版 MfaRecoveryCode.COUNT 一致。
const mfaRecoveryCodeCount = 10

// mfaRecoveryCodeLength 与原版 MfaRecoveryCode.CODE_LENGTH 一致。
const mfaRecoveryCodeLength = 16

// mfaPendingSecrets 保存「已生成但尚未确认」的 secret（对应原版 pendingSecrets）。
//
// 原版是进程内 ConcurrentHashMap ⇒ 重启后失效；复刻同语义。
var (
	mfaPendingMu      sync.Mutex
	mfaPendingSecrets = map[string]string{}
)

// mfaPendingSet 记录某个用户的待确认 secret。
func mfaPendingSet(userID, secret string) {
	mfaPendingMu.Lock()
	defer mfaPendingMu.Unlock()
	mfaPendingSecrets[userID] = secret
}

// mfaPendingTake 取出并删除某个用户的待确认 secret（没有则返回 ""）。
func mfaPendingTake(userID string) (string, bool) {
	mfaPendingMu.Lock()
	defer mfaPendingMu.Unlock()
	secret, ok := mfaPendingSecrets[userID]
	delete(mfaPendingSecrets, userID)
	return secret, ok
}

// mfaCurrentUser 取当前登录用户实体（对齐原版 getCurrentUserEntity）。
//
// 未认证 ⇒ 403「未登录」；用户不存在 ⇒ 404「用户不存在」。
func (s *Services) mfaCurrentUser(ctx context.Context, c *app.RequestContext) (*db.TableUser, bool) {
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusForbidden, "未登录")
		return nil, false
	}
	var user db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&user).Error; err != nil {
		response.Fail(c, http.StatusNotFound, "用户不存在")
		return nil, false
	}
	return &user, true
}

// mfaGetEnroll 实现 GET /api/login.kuboard.cn/v4/login-mfa/enroll。
//
// 原版：未启用 MFA ⇒ 412「管理员未启用 MFA」；已绑定 ⇒ 409「MFA 已绑定」；
// 否则生成 secret + otpauthUri（+ 恢复码）。
func (s *Services) mfaGetEnroll(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*model.LoginControllerMfaGetEnrollReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	user, ok := s.mfaCurrentUser(ctx, c)
	if !ok {
		return
	}
	policy := s.Conf.LoadConfigLogin()
	if !policy.EnableMfa {
		response.Fail(c, http.StatusPreconditionFailed, "管理员未启用 MFA")
		return
	}
	if user.MFASecret != nil {
		response.Fail(c, http.StatusConflict, "MFA 已绑定")
		return
	}
	secret, err := mfaGenerateSecret()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "生成 MFA secret 失败: "+err.Error())
		return
	}
	mfaPendingSet(user.ID, secret)

	out := orderedmap.New().
		Put("secret", secret).
		Put("otpauthUri", mfaGenerateOtpauthUri(derefStr(user.Username), secret, "KuBuddy"))
	if policy.MfaRecoveryCodesEnabled {
		codes := mfaGenerateRecoveryCodes()
		out.Put("recoveryCodes", codes).
			Put("recoveryCodesRemaining", len(codes))
	} else {
		// recoveryCodesRemaining 是 Java 的 int 基本类型 ⇒ 永远出现
		out.Put("recoveryCodesRemaining", 0)
	}
	response.OK(c, out)
}

// mfaPostEnroll 实现 POST /api/login.kuboard.cn/v4/login-mfa/enroll。
//
// 原版：已绑定 ⇒ 409；取（已生成的）pending secret，校验 TOTP ⇒ 失败 400；
// 成功后写 mfa_secret / mfa_bound_at / mfa_recovery_codes。
func (s *Services) mfaPostEnroll(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model.LoginControllerMfaPostEnrollReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// @Valid：totpCode 必填（@NotEmpty：null 或 "" 才失败）⇒ 400 KuboardResponse
	// + Spring 校验 message（handleMethodArgumentNotValid）
	if r.TotpCode == "" {
		authValidationFail(c, authGenericMfaPostEnroll, 0, []authValidField{{
			obj: "mfaEnrollRequest", field: "totpCode", kind: authValidNotEmpty,
			javaType: "java.lang.String", rejected: authValidRejected(authRawBody(c), "totpCode"),
		}})
		return
	}
	user, ok := s.mfaCurrentUser(ctx, c)
	if !ok {
		return
	}
	if user.MFASecret != nil {
		response.Fail(c, http.StatusConflict, "MFA 已绑定")
		return
	}
	secret, hasPending := mfaPendingTake(user.ID)
	if !hasPending || secret == "" {
		var err error
		secret, err = mfaGenerateSecret()
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成 MFA secret 失败: "+err.Error())
			return
		}
	}
	// 原版 TotpUtils.verifyCode：码不是 6 位数字 ⇒ IllegalArgumentException ⇒ 500
	if !mfaCodeRe.MatchString(r.TotpCode) {
		response.Fail(c, http.StatusInternalServerError, "code must be a 6-digit number")
		return
	}
	if !mfaVerifyCode(secret, r.TotpCode, time.Now().UnixMilli(), 1) {
		response.Fail(c, http.StatusBadRequest, "MFA 校验码无效")
		return
	}
	policy := s.Conf.LoadConfigLogin()
	updates := map[string]any{
		"mfa_secret":   secret,
		"mfa_bound_at": time.Now(),
	}
	out := orderedmap.New().
		Put("secret", secret).
		Put("otpauthUri", mfaGenerateOtpauthUri(derefStr(user.Username), secret, "KuBuddy"))
	if policy.MfaRecoveryCodesEnabled {
		codes := mfaGenerateRecoveryCodes()
		updates["mfa_recovery_codes"] = mfaHashRecoveryCodes(codes)
		out.Put("recoveryCodes", codes).
			Put("recoveryCodesRemaining", len(codes))
	} else {
		out.Put("recoveryCodesRemaining", 0)
	}
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "绑定 MFA 失败: "+err.Error())
		return
	}
	// 原版 confirmEnrollment 绑定成功后自写审计（MfaEnrollmentService.java:105）
	s.auditWriteMfaEvent(ctx, "login.kuboard.cn", "mfa-enroll", "create", "MFA enrolled")
	response.OK(c, out)
}

// mfaDeleteEnroll 实现 DELETE /api/login.kuboard.cn/v4/login-mfa/enroll。
//
// 原版：未绑定 ⇒ 409「MFA 未绑定」；webhook 来源跳过密码校验；
// 其余校验 base64 密码 ⇒ 失败 400「密码错误」；成功后清空 mfa_* 三个字段。
func (s *Services) mfaDeleteEnroll(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model.LoginControllerMfaDeleteEnrollReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// @Valid：currentPassword 必填 ⇒ 400 KuboardResponse + Spring 校验 message
	if r.CurrentPassword == "" {
		authValidationFail(c, authGenericMfaDeleteEnroll, 0, []authValidField{{
			obj: "mfaUnbindRequest", field: "currentPassword", kind: authValidNotEmpty,
			javaType: "java.lang.String", rejected: authValidRejected(authRawBody(c), "currentPassword"),
		}})
		return
	}
	user, ok := s.mfaCurrentUser(ctx, c)
	if !ok {
		return
	}
	if user.MFASecret == nil {
		response.Fail(c, http.StatusConflict, "MFA 未绑定")
		return
	}
	if user.Source == UserSourceWebhook {
		// 原版：webhook 用户跳过密码二次确认
	} else {
		decoded, err := javaBase64Decode(r.CurrentPassword)
		if err != nil {
			// 原版：Base64.getDecoder().decode 抛 IllegalArgumentException ⇒ 500
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		if user.Password == nil || *user.Password == "" ||
			bcrypt.CompareHashAndPassword([]byte(*user.Password), decoded) != nil {
			response.Fail(c, http.StatusBadRequest, "密码错误")
			return
		}
	}
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).Updates(map[string]any{
		"mfa_secret":         nil,
		"mfa_bound_at":       nil,
		"mfa_recovery_codes": nil,
	}).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "解绑 MFA 失败: "+err.Error())
		return
	}
	// 原版 unbindMfa 解绑成功后自写审计（MfaEnrollmentService.java:132）
	s.auditWriteMfaEvent(ctx, "login.kuboard.cn", "mfa-enroll", "delete", "MFA unbound")
	response.OK(c, "MFA 已解绑")
}

// mfaRegenerateRecoveryCodes 实现 POST /api/login.kuboard.cn/v4/login-mfa/recovery-codes/regenerate。
//
// 原版：未绑定 ⇒ 409「MFA 未绑定」；authCode 是 6 位数字 ⇒ 按 TOTP 校验；
// 否则按恢复码校验；都不通过 ⇒ 400「MFA 校验码无效」。
//
// 注意：原版 `verifyAndConsume` 的返回值**被丢弃**（只用来置 verified 标记），
// 落库的始终是**新生成的**恢复码集合。
func (s *Services) mfaRegenerateRecoveryCodes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model.LoginControllerMfaPostLoginMfaRecoveryCodesRegenerateReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// @Valid：authCode 必填 ⇒ 400 KuboardResponse + Spring 校验 message
	if r.AuthCode == "" {
		authValidationFail(c, authGenericMfaRegenerate, 0, []authValidField{{
			obj: "regenerateRecoveryCodesRequest", field: "authCode", kind: authValidNotEmpty,
			javaType: "java.lang.String", rejected: authValidRejected(authRawBody(c), "authCode"),
		}})
		return
	}
	user, ok := s.mfaCurrentUser(ctx, c)
	if !ok {
		return
	}
	if user.MFASecret == nil {
		response.Fail(c, http.StatusConflict, "MFA 未绑定")
		return
	}
	verified := false
	if mfaCodeRe.MatchString(r.AuthCode) {
		verified = mfaVerifyCode(*user.MFASecret, r.AuthCode, time.Now().UnixMilli(), 1)
	} else if user.MFARecoveryCodes != nil {
		_, verified = mfaVerifyAndConsumeRecoveryCode(*user.MFARecoveryCodes, r.AuthCode)
	}
	if !verified {
		response.Fail(c, http.StatusBadRequest, "MFA 校验码无效")
		return
	}
	codes := mfaGenerateRecoveryCodes()
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).
		Updates(map[string]any{"mfa_recovery_codes": mfaHashRecoveryCodes(codes)}).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "重新生成恢复码失败: "+err.Error())
		return
	}
	// 原版 regenerateRecoveryCodes 重生成成功后自写审计（MfaEnrollmentService.java:177）
	s.auditWriteMfaEvent(ctx, "login.kuboard.cn", "mfa", "update", "User regenerated MFA recovery codes")
	response.OK(c, orderedmap.New().
		Put("recoveryCodes", codes).
		Put("remaining", len(codes)))
}

// mfaGenerateRecoveryCodes 生成 10 个 16 位 Base32 恢复码（对齐原版 MfaRecoveryCode.generate）。
func mfaGenerateRecoveryCodes() []string {
	codes := make([]string, 0, mfaRecoveryCodeCount)
	for range mfaRecoveryCodeCount {
		b := make([]byte, mfaRecoveryCodeLength)
		for j := range b {
			b[j] = mfaBase32Alphabet[mfaRandomIndex(len(mfaBase32Alphabet))]
		}
		codes = append(codes, string(b))
	}
	return codes
}

// mfaRandomIndex 返回 [0,n) 的随机下标（原版 SecureRandom.nextInt(n)）。
func mfaRandomIndex(n int) int {
	if n <= 0 {
		return 0
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	return int(binary.BigEndian.Uint32(b[:]) % uint32(n))
}

// mfaHashRecoveryCodes 逐个 bcrypt 后存成 JSON 数组（对齐原版 hashAll）。
func mfaHashRecoveryCodes(codes []string) string {
	hashed := make([]string, 0, len(codes))
	for _, c := range codes {
		h, err := bcrypt.GenerateFromPassword([]byte(c), bcrypt.DefaultCost)
		if err != nil {
			h = []byte(c)
		}
		hashed = append(hashed, string(h))
	}
	b, err := json.Marshal(hashed)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// mfaVerifyAndConsumeRecoveryCode 校验并消费一个恢复码。
//
// 返回（消费后的哈希 JSON, 是否命中）。对齐原版 verifyAndConsume：
// 命中则把该条从数组里去掉并重新序列化。
func mfaVerifyAndConsumeRecoveryCode(hashedJSON, input string) (string, bool) {
	if input == "" {
		return "", false
	}
	var hashes []string
	if err := json.Unmarshal([]byte(hashedJSON), &hashes); err != nil {
		return "", false
	}
	for i, h := range hashes {
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(input)) == nil {
			rest := append(append([]string{}, hashes[:i]...), hashes[i+1:]...)
			b, err := json.Marshal(rest)
			if err != nil {
				return "", false
			}
			return string(b), true
		}
	}
	return "", false
}
