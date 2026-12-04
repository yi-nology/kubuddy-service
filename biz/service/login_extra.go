package service

// LoginController 的 4 条额外路由（已全部实现）：
//
//   - updateUserPassword      POST /api/login.kuboard.cn/v4/login-update-password?password=<base64>
//   - updateUserProfile       POST /api/login.kuboard.cn/v4/login-update-profile
//   - listLoginUserUserGroup  GET  /api/login.kuboard.cn/v4/login-list-user-group
//   - muteBackupReminder      POST /api/login.kuboard.cn/v4/login-backup-reminder/mute
//
// 关键语义（全部实测自原版）：
//   - 密码是 **Base64 编码**的，且用的是 java.util.Base64 的宽松解码器：
//     允许省略补位符，非法字符报 "Illegal base64 character <hex>"（500）。
//   - 密码策略检查的 if/else 链有先后顺序：requireUpperCase 单独一段，
//     之后 requireLowerCase / requireNumber / requireSpecialChar 是一条 else-if 链。
//   - 更新密码时校验「不能与当前密码相同 / 不能是默认密码 Kuboard123 / 不能用过历史密码」。
//   - updateUserProfile 用**请求里的 metadata.resourceVersion** 做乐观锁
//     （缺失 ⇒ 原版 NPE ⇒ 500）。
//   - listLoginUserUserGroup 的分页参数**没有** @Min（只有 pageSize 的 @Max(100)），
//     与 UserKeySecretController.listUserKeySecret 不同 ⇒ 不能复用 authParsePaging。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/crypto/bcrypt"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	model_login "github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// init 注册 LoginController 的 4 条路由。
func init() {
	Register("LoginController.updateUserPassword", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateUserPassword(ctx, c, req)
	})
	Register("LoginController.updateUserProfile", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateUserProfile(ctx, c, req)
	})
	Register("LoginController.listLoginUserUserGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listLoginUserUserGroup(ctx, c, req)
	})
	Register("LoginController.muteBackupReminder", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().muteBackupReminder(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// java.util.Base64 的宽松解码器
// ---------------------------------------------------------------------------

// javaBase64Value 返回字符在 Base64 字母表里的值：
// 0~63 = 合法；-1 = 非法字符；-2 = 补位符 '='。
func javaBase64Value(c byte) int {
	switch {
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 26
	case c >= '0' && c <= '9':
		return int(c-'0') + 52
	case c == '+':
		return 62
	case c == '/':
		return 63
	case c == '=':
		return -2
	}
	return -1
}

// javaBase64Decode 复刻 java.util.Base64.getDecoder().decode(String) 的行为与报错文案。
//
// 与 Go 标准库的两点差异（原版实测）：
//   - **允许省略补位符**（"S3Vib2FyZDEyMw" 是合法的）。
//   - 报错文案不同：Java 是 "Illegal base64 character 21" /
//     "Input byte array has wrong 4-byte ending unit" 等。
func javaBase64Decode(s string) ([]byte, error) {
	src := []byte(s)
	sl := len(src)
	dst := make([]byte, 0, (sl+3)/4*3)
	sp := 0
	bits := 0
	shiftto := 18
	for sp < sl {
		b1 := javaBase64Value(src[sp])
		sp++
		if b1 < 0 {
			if b1 == -2 { // '='
				bad := false
				if shiftto == 6 {
					if sp == sl {
						bad = true
					} else {
						c := src[sp]
						sp++
						if c != '=' {
							bad = true
						}
					}
				}
				if bad || shiftto == 18 {
					return nil, errors.New("Input byte array has wrong 4-byte ending unit")
				}
				break
			}
			return nil, errors.New("Illegal base64 character " +
				strconv.FormatInt(int64(src[sp-1]), 16))
		}
		bits |= b1 << shiftto
		shiftto -= 6
		if shiftto < 0 {
			dst = append(dst, byte(bits>>16), byte(bits>>8), byte(bits))
			shiftto = 18
			bits = 0
		}
	}
	switch shiftto {
	case 6:
		dst = append(dst, byte(bits>>16))
	case 0:
		dst = append(dst, byte(bits>>16), byte(bits>>8))
	case 12:
		return nil, errors.New("Last unit does not have enough valid bits")
	}
	if sp < sl {
		return nil, errors.New("Input byte array has incorrect ending byte at " +
			strconv.Itoa(sp))
	}
	return dst, nil
}

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

// loginExtraLineTerminators 是 Java 正则里 `.` 默认不匹配的换行符集合。
const loginExtraLineTerminators = "\n\r\u0085\u2028\u2029"

// loginExtraHasUpper 判断是否含有大写字母（对齐 Java 的 Pattern.matches(".*[A-Z].*", s)）。
//
// Java 的 `.` 默认不匹配换行符，且 Pattern.matches 要求**整串**匹配
// ⇒ 含换行符的字符串永远匹配不上 ".*[A-Z].*"。
func loginExtraHasUpper(s string) bool {
	if strings.ContainsAny(s, loginExtraLineTerminators) {
		return false
	}
	for i := range len(s) {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

// loginExtraHasLower 判断是否含有小写字母。
func loginExtraHasLower(s string) bool {
	if strings.ContainsAny(s, loginExtraLineTerminators) {
		return false
	}
	for i := range len(s) {
		if s[i] >= 'a' && s[i] <= 'z' {
			return true
		}
	}
	return false
}

// loginExtraHasDigit 判断是否含有数字。
func loginExtraHasDigit(s string) bool {
	if strings.ContainsAny(s, loginExtraLineTerminators) {
		return false
	}
	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

// loginExtraHasNonAlnumUnderscore 判断字符串里是否有 [A-Za-z0-9_] 之外的字符
// （对齐 Java 的 Pattern.matches(".*[^A-Za-z0-9_].*", s)）。
func loginExtraHasNonAlnumUnderscore(s string) bool {
	if strings.ContainsAny(s, loginExtraLineTerminators) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return true
	}
	return false
}

// loginExtraUTF16Len 返回 Java 的 String.length()（UTF-16 码元数）。
func loginExtraUTF16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// loginExtraCheckUserBody 校验 KuboardUser 请求体（返回结局 + Bean 违规字段）。
//
// 对齐原版 `@Valid @RequestBody KuboardUser`（LoginController.java:129，**不带 groups**），
// 并保证**顺序**与原版一致：
// 先 Jackson 解析（日期/枚举非法 ⇒ "Failed to read request" ProblemDetail，形态不动），
// 再 **Default 组** Bean 校验（⇒ 400 ProblemDetail "Invalid request content."）。
//
// ⚠️ 这里必须用 authCheckUserBodyDefault 而不是 authCheckUserBody：
// KuboardUserSpec 的 4 条 @NotNull 全在 OnCreate 组，Default 组不生效 ⇒ 缺 spec /
// `{"__probe__":true}` 这类体**不违规**，要进方法体再撞 uid 归属校验（403）。
// 复用 OnCreate 口径会让它们全部退回 400（ISSUE-121 第 3 条的真缺陷）。
func loginExtraCheckUserBody(body any) (authBodyCheck, []authValidField) {
	if body == nil {
		// 空体/非法 JSON/字面量 null ⇒ 原版 HttpMessageNotReadableException
		return authBodyUnreadable, nil
	}
	// ---- Jackson 解析层 ----
	if _, _, readable := uksecResourceVersion(body); !readable {
		return authBodyUnreadable, nil
	}
	if _, _, readable := loginExtraDateField(body, "spec", "userExpiryDate"); !readable {
		return authBodyUnreadable, nil
	}
	if v, ok := authField(body, "spec", "source"); ok && v != nil {
		s, isStr := v.(string)
		if !isStr {
			return authBodyUnreadable, nil
		}
		if s != authSourceDAO && s != authSourceWebhook && s != authSourceOIDC {
			return authBodyUnreadable, nil
		}
	}
	// ---- Bean 校验层（Default 组）----
	return authCheckUserBodyDefault(body)
}

// loginExtraDateField 取日期字段；不存在/为 null 返回 (nil,false,true)，格式不对返回 (nil,false,false)。
func loginExtraDateField(body any, path ...string) (*time.Time, bool, bool) {
	v, ok := authField(body, path...)
	if !ok || v == nil {
		return nil, false, true
	}
	s, ok := v.(string)
	if !ok {
		return nil, false, false
	}
	t, ok := uksecParseDate(s)
	if !ok {
		return nil, false, false
	}
	return &t, true, true
}

// loginExtraParsePaging 解析分页参数。
//
// 与 authParsePaging 的区别：原版 LoginController.listLoginUserUserGroup 的
// pageNum **没有** @Min(1)，pageSize 也**没有** @Min(1)，只有 @Max(100)。
func loginExtraParsePaging(c *app.RequestContext, method string) (int, int, bool) {
	num, size := 1, 10
	if authQueryPresent(c, "pageNum") {
		v, err := strconv.Atoi(authQueryString(c, "pageNum"))
		if err != nil {
			problem.Write(c, http.StatusBadRequest, "Bad Request",
				"Failed to convert 'pageNum' with value: '"+authQueryString(c, "pageNum")+"'")
			return 0, 0, false
		}
		num = v
	}
	if authQueryPresent(c, "pageSize") {
		v, err := strconv.Atoi(authQueryString(c, "pageSize"))
		if err != nil {
			problem.Write(c, http.StatusBadRequest, "Bad Request",
				"Failed to convert 'pageSize' with value: '"+authQueryString(c, "pageSize")+"'")
			return 0, 0, false
		}
		if v > 100 {
			response.Fail(c, http.StatusBadRequest,
				method+".pageSize: must be less than or equal to 100")
			return 0, 0, false
		}
		size = v
	}
	return num, size, true
}

// loginExtraPasswordHistory 解析 kb_u_user.password_modify_history（JSON 字符串数组）。
func loginExtraPasswordHistory(raw *string) []string {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(*raw), &list); err != nil {
		return nil
	}
	return list
}

// loginExtraMarshalHistory 把历史密码数组序列化回 JSON（对齐 KbObjectMapper.writeObjectAsString）。
func loginExtraMarshalHistory(list []string) string {
	buf, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(buf)
}

// loginExtraMaxDate 是原版 KbDateFormat 的 MAX_DATE（9999-12-31 00:00:00）。
var loginExtraMaxDate = time.Date(9999, 12, 31, 0, 0, 0, 0, response.Location)

// loginExtraPasswordExpiryDateAfterDays 对齐 KbDateFormat.passwordExpiryDateAfterDays。
func loginExtraPasswordExpiryDateAfterDays(days int) time.Time {
	t := time.Now().AddDate(0, 0, days)
	if t.After(loginExtraMaxDate) {
		return loginExtraMaxDate
	}
	return t
}

// ---------------------------------------------------------------------------
// 处理器
// ---------------------------------------------------------------------------

// updateUserPassword 实现 POST /api/login.kuboard.cn/v4/login-update-password。
//
// 对齐原版 LoginServiceUserInfo.updateUserPassword：
//  1. password 是 Base64 编码的新密码
//  2. 长度必须在 [minLength, maxLength] 之间
//  3. requireUpperCase 单独检查；随后 lower / number / specialChar 是一条 else-if 链
//  4. 不能与当前密码相同、不能是默认密码、不能用过历史密码
//  5. 成功后写密码、密码历史、密码有效期
func (s *Services) updateUserPassword(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model_login.LoginControllerUpdateUserPasswordReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}

	decoded, err := javaBase64Decode(r.Password)
	if err != nil {
		// 原版：IllegalArgumentException ⇒ 500
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	newPassword := string(decoded)

	login := s.Conf.LoadConfigLogin()
	policy := login.PasswordPolicy
	if policy == nil {
		policy = sysconfDefaultPasswordPolicy()
	}
	length := loginExtraUTF16Len(newPassword)
	if length < policy.MinLength || length > policy.MaxLength {
		response.Fail(c, http.StatusBadRequest,
			"密码长度必须在 "+strconv.Itoa(policy.MinLength)+" - "+
				strconv.Itoa(policy.MaxLength)+" 之间")
		return
	}
	if policy.RequireUpperCase && !loginExtraHasUpper(newPassword) {
		response.Fail(c, http.StatusBadRequest, "密码必须包含大写字母")
		return
	}
	if policy.RequireLowerCase && !loginExtraHasLower(newPassword) {
		response.Fail(c, http.StatusBadRequest, "密码必须包含小写字母")
		return
	} else if policy.RequireNumber && !loginExtraHasDigit(newPassword) {
		response.Fail(c, http.StatusBadRequest, "密码必须包含数字")
		return
	} else if policy.RequireSpecialChar && !loginExtraHasNonAlnumUnderscore(newPassword) {
		response.Fail(c, http.StatusBadRequest, "密码必须包含特殊字符")
		return
	}

	// ---- 成功路径 ----
	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "密码加密失败")
		return
	}
	var user db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&user).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}
	if user.Password != nil && *user.Password != "" &&
		bcrypt.CompareHashAndPassword([]byte(*user.Password), []byte(newPassword)) == nil {
		response.Fail(c, http.StatusBadRequest, "不能使用已有的密码进行更新，请使用新密码")
		return
	}
	if newPassword == "Kuboard123" {
		response.Fail(c, http.StatusBadRequest, "不能使用默认密码")
		return
	}
	history := loginExtraPasswordHistory(user.PasswordModifyHistory)
	for _, old := range history {
		if old == "" {
			continue
		}
		if bcrypt.CompareHashAndPassword([]byte(old), []byte(newPassword)) == nil {
			response.Fail(c, http.StatusBadRequest, "不能使用曾经用过的密码，请使用新密码")
			return
		}
	}
	history = append(history, string(newHash))
	for len(history) > policy.PasswordHistoryCount {
		history = history[1:]
	}

	res := s.DB.Model(&db.TableUser{}).
		Where("id = ? AND resource_version = ?", u.ID, user.ResourceVer).
		Updates(map[string]any{
			"password":                string(newHash),
			"password_modify_history": loginExtraMarshalHistory(history),
			"password_expiry_date":    loginExtraPasswordExpiryDateAfterDays(login.ModifyPasswordValidDays),
			"update_time":             time.Now(),
			"resource_version":        user.ResourceVer + 1,
		})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "更新密码失败")
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	response.OK(c, "success")
}

// sysconfDefaultPasswordPolicy 返回默认密码策略。
func sysconfDefaultPasswordPolicy() *sysconf.ConfigLoginPasswordPolicy {
	return sysconf.DefaultPasswordPolicy()
}

// updateUserProfile 实现 POST /api/login.kuboard.cn/v4/login-update-profile。
//
// 对齐原版 LoginController.updateUserProfile + LoginServiceUserInfo.updateUserProfile：
//  0. 参数绑定：Jackson 解析 → Default 组 Bean 校验（顺序见 loginExtraCheckUserBody）
//  1. 只能改自己的资料（metadata.uid 必须等于当前登录用户）⇒ 否则 403
//  2. metadata.resourceVersion 缺失 ⇒ 原版 NPE ⇒ 500
//  3. 只更新 spec.fullName / spec.email / spec.terminalTheme（可为 null ⇒ 不更新）
func (s *Services) updateUserProfile(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*model_login.LoginControllerUpdateUserProfileReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := loginExtraCheckUserBody(body)
	if !authWriteBodyCheck(c, check, authGenericUpdateUserProfile, 0, fields) {
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}

	bodyUID, _ := uksecStringField(body, "metadata", "uid")
	if bodyUID != u.ID {
		response.Fail(c, http.StatusForbidden, "只能修改当前登录用户自己的个人信息")
		return
	}
	rv, ok, _ := uksecResourceVersion(body)
	if !ok {
		// 原版：metadata.resourceVersion 为 null ⇒ MP 乐观锁解包 ⇒ NPE ⇒ 500
		response.Fail(c, http.StatusInternalServerError, authMsgNullResourceVersion)
		return
	}

	updates := map[string]any{
		"update_time":      time.Now(),
		"resource_version": rv + 1,
	}
	if v, ok := authField(body, "spec", "fullName"); ok && v != nil {
		if s, ok := uksecStringField(body, "spec", "fullName"); ok {
			updates["full_name"] = s
		}
	}
	if v, ok := authField(body, "spec", "email"); ok && v != nil {
		if s, ok := uksecStringField(body, "spec", "email"); ok {
			updates["email"] = s
		}
	}
	if v, ok := authField(body, "spec", "terminalTheme"); ok && v != nil {
		if s, ok := uksecStringField(body, "spec", "terminalTheme"); ok {
			updates["terminal_theme"] = s
		}
	}

	res := s.DB.Model(&db.TableUser{}).
		Where("id = ? AND resource_version = ?", u.ID, rv).
		Updates(updates)
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "更新个人信息失败")
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	response.OK(c, "success")
}

// listLoginUserUserGroup 实现 GET /api/login.kuboard.cn/v4/login-list-user-group。
//
// 对齐原版 LoginController.listLoginUserUserGroup：
// 只查**当前登录用户**所属的用户组（groupUid 传 null、userStatus 传 null）。
func (s *Services) listLoginUserUserGroup(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*model_login.LoginControllerListLoginUserUserGroupReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	pageNum, pageSize, ok := loginExtraParsePaging(c, "listLoginUserUserGroup")
	if !ok {
		return
	}
	status, ok := authParseEnumParam(c, "status", []string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}
	groupStatus, ok := authParseEnumParam(c, "groupStatus", []string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}
	expiryStart, ok := authParseDateParam(c, "expiryStartDate")
	if !ok {
		return
	}
	expiryEnd, ok := authParseDateParam(c, "expiryEndDate")
	if !ok {
		return
	}

	q := s.DB.Model(&db.TableUserGroup{}).
		Select("kb_u_user_group.id AS id, kb_u_user_group.kb_user_id AS kb_user_id, "+
			"kb_u_user_group.kb_group_id AS kb_group_id, kb_u_user_group.kb_user_source AS kb_user_source, "+
			"kb_u_user_group.status AS status, kb_u_user_group.create_time AS create_time, "+
			"kb_u_user_group.update_time AS update_time, kb_u_user_group.expiry_date AS expiry_date, "+
			"kb_u_user_group.resource_version AS resource_ver, "+
			"u.username AS username, u.full_name AS user_full_name, u.email AS user_email, "+
			"u.status AS user_status, g.name AS group_name, g.status AS group_status").
		Joins("LEFT JOIN kb_u_user u ON u.id = kb_u_user_group.kb_user_id").
		Joins("LEFT JOIN kb_u_group g ON g.id = kb_u_user_group.kb_group_id").
		Where("kb_u_user_group.kb_user_id = ?", u.ID)

	if status != "" {
		q = q.Where("kb_u_user_group.status = ?", status)
	}
	if groupStatus != "" {
		q = q.Where("g.status = ?", groupStatus)
	}
	if expiryStart != nil {
		q = q.Where("kb_u_user_group.expiry_date >= ?", authDBTimeParam(*expiryStart))
	}
	if expiryEnd != nil {
		q = q.Where("kb_u_user_group.expiry_date <= ?", authDBTimeParam(*expiryEnd))
	}
	// 原版：userUid != null ⇒ orderByAsc("group_name", "expiry_date")
	q = q.Order("g.name ASC, kb_u_user_group.expiry_date ASC")

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组绑定失败")
		return
	}
	var rows []authUserGroupRow
	if err := q.Offset((pageNum - 1) * pageSize).Limit(pageSize).
		Scan(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组绑定失败")
		return
	}
	list := make([]any, 0, len(rows))
	for i := range rows {
		list = append(list, authUserGroupOut(&rows[i]))
	}
	response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
}

// muteBackupReminder 实现 POST /api/login.kuboard.cn/v4/login-backup-reminder/mute。
//
// 对齐原版 BackupReminderService.mute：
// 静音截止时间 = 当前时间 + 提醒周期（ConfigBackup.reminderIntervalDays，最小 1 天）。
func (s *Services) muteBackupReminder(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*model_login.LoginControllerMuteBackupReminderReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}

	intervalDays := 7
	if backup := s.Conf.LoadBackup(); backup != nil && backup.ReminderIntervalDays > 0 {
		intervalDays = backup.ReminderIntervalDays
	}
	mutedUntil := time.Now().AddDate(0, 0, intervalDays)

	var current db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&current).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 原版：用户不存在时直接返回静音时间，不落库
			response.OK(c, response.FormatTime(mutedUntil))
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}

	res := s.DB.Model(&db.TableUser{}).
		Where("id = ? AND resource_version = ?", u.ID, current.ResourceVer).
		Updates(map[string]any{
			"backup_reminder_muted_until": mutedUntil,
			"update_time":                 time.Now(),
			"resource_version":            current.ResourceVer + 1,
		})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "静音配置备份提醒失败")
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	response.OK(c, response.FormatTime(mutedUntil))
}
