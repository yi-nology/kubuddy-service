package service

// UserKeySecretController（访问密钥）的 6 条路由实现。
//
// 对齐原版 cn.kuboard.login.UserKeySecretController + UserKeySecretService：
//
//   - createUserKeySecret          POST   /api/login.kuboard.cn/v4/user-key-secret
//   - listUserKeySecret            GET    /api/login.kuboard.cn/v4/user-key-secret
//   - getUserKeySecretByUid        GET    /api/login.kuboard.cn/v4/user-key-secret/{uid}
//   - updateUserKeySecret          PUT    /api/login.kuboard.cn/v4/user-key-secret/{uid}
//   - updateUserKeySecretStatus    PUT    /api/login.kuboard.cn/v4/user-key-secret/{uid}/status
//   - deleteUserKeySecretByUid     DELETE /api/login.kuboard.cn/v4/user-key-secret?uid=...
//
// 关键语义（全部实测自原版）：
//   - 表 kb_u_key_secret **没有 deleted 列** ⇒ 删除是物理删除。
//   - resource_version 用 MyBatis-Plus 的 @Version 乐观锁：UPDATE 的 WHERE 带
//     `resource_version = <请求里的值>`，SET 写 `<值>+1`；不匹配 ⇒ 0 行 ⇒ 500 冲突文案。
//   - updateUserKeySecret 会把实体的 id 改成 **spec.key** ⇒ UPDATE 的 WHERE 用的是
//     spec.key 而不是路径里的 uid（实测：spec.key 指向别的行时按那行的版本号判定冲突）。
//   - 请求体里的日期必须匹配 spring.jackson.date-format
//     （yyyy-MM-dd'T'HH:mm:ss.SSSXXX），否则 400 "Failed to read request"。
//   - Bean 校验失败 ⇒ 400 KuboardResponse 信封 + Spring 校验 message
//     （handleMethodArgumentNotValid 的覆写渲染；ProblemDetail 形态不对）。
//   - 记录不存在时原版是 Java NPE ⇒ 500，且文案里带变量名（keySecretEntity / entity）。

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册访问密钥的 6 条路由。
func init() {
	Register("UserKeySecretController.createUserKeySecret", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().createUserKeySecret(ctx, c, req)
	})
	Register("UserKeySecretController.listUserKeySecret", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listUserKeySecret(ctx, c, req)
	})
	Register("UserKeySecretController.getUserKeySecretByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getUserKeySecretByUid(ctx, c, req)
	})
	Register("UserKeySecretController.updateUserKeySecret", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateUserKeySecret(ctx, c, req)
	})
	Register("UserKeySecretController.updateUserKeySecretStatus", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateUserKeySecretStatus(ctx, c, req)
	})
	Register("UserKeySecretController.deleteUserKeySecretByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteUserKeySecretByUid(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 常量
// ---------------------------------------------------------------------------

// uksecStatusValues 是 KuboardUserKeySecretStatusEnum 的合法取值（声明顺序）。
var uksecStatusValues = []string{"expired", "active", "disabled"}

// uksecSecretAlphabet 是 RandomStringUtils.secure().nextAlphabetic 使用的字母表。
const uksecSecretAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// uksecDateRe 匹配 spring.jackson.date-format（yyyy-MM-dd'T'HH:mm:ss.SSSXXX）。
//
// SimpleDateFormat 的 S 会吃掉 1~3 位毫秒 ⇒ 这里允许 1~3 位小数。
var uksecDateRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})\.(\d{1,3})([+-]\d{2}:\d{2}|Z)$`)

// 原版在「记录不存在」时抛 Java NPE，500 的文案里带 Java 变量名。
const (
	// uksecNPEMsgKeySecretEntity 对应 updateUserKeySecret 里的局部变量 keySecretEntity。
	uksecNPEMsgKeySecretEntity = `Cannot invoke "cn.kuboard.login.entity.UserKeySecretEntity.getKbUserId()" because "keySecretEntity" is null`
	// uksecNPEMsgEntity 对应 updateUserKeySecretStatus / deleteUserKeySecretByUid 里的局部变量 entity。
	uksecNPEMsgEntity = `Cannot invoke "cn.kuboard.login.entity.UserKeySecretEntity.getKbUserId()" because "entity" is null`
)

// ---------------------------------------------------------------------------
// 工具
// ---------------------------------------------------------------------------

// uksecParseDate 解析请求体里的日期（对齐原版 Jackson + date-format）。
//
// 解析失败 ⇒ 请求体不可读（原版 400 "Failed to read request"）。
func uksecParseDate(s string) (time.Time, bool) {
	m := uksecDateRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	frac := m[2]
	for len(frac) < 3 {
		frac += "0"
	}
	t, err := time.Parse("2006-01-02T15:04:05.000Z07:00", m[1]+"."+frac+m[3])
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// uksecValidStatus 判断是否是合法的 KuboardUserKeySecretStatusEnum 取值。
func uksecValidStatus(s string) bool {
	return slices.Contains(uksecStatusValues, s)
}

// uksecRandomSecret 生成 n 个随机字母（对齐 RandomStringUtils.secure().nextAlphabetic）。
func uksecRandomSecret(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = uksecSecretAlphabet[int(b)%len(uksecSecretAlphabet)]
	}
	return string(out)
}

// uksecResourceVersion 取 metadata.resourceVersion（对齐 Jackson 对 Long 的反序列化）：
//   - 缺失或为 null ⇒ (0,false,true)：原版 setResourceVersion(long) 解包 NPE ⇒ 500；
//   - 非数字（且不是纯数字串）⇒ (0,false,false)：Jackson 反序列化失败 ⇒ 400 Failed to read request；
//   - 正常 ⇒ (值,true,true)。JSON 数字与纯数字字符串都接受（Jackson 会把数字串强转成 Long）。
func uksecResourceVersion(body any) (int64, bool, bool) {
	v, ok := authField(body, "metadata", "resourceVersion")
	if !ok || v == nil {
		return 0, false, true
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true, true
	case int64:
		return n, true, true
	case int:
		return int64(n), true, true
	case string:
		if iv, err := strconv.ParseInt(n, 10, 64); err == nil {
			return iv, true, true
		}
		return 0, false, false
	}
	return 0, false, false
}

// formatFloat 把 JSON 数字（float64）渲染成最短十进制表示。
//
// Jackson 把 JSON 数字反序列化成 Integer/Long（整数）或 Double；
// 渲染回字符串时整数不带小数点。Go 的 float64 默认渲染成 "1e+06" 之类，
// 这里用 'f' 格式 + 去掉末尾 ".0" 对齐 Jackson 的整数形态。
func formatFloat(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// uksecStringField 取字符串字段，兼容 JSON 数字（Jackson 会把数字转成字符串）。
func uksecStringField(body any, path ...string) (string, bool) {
	v, ok := authField(body, path...)
	if !ok || v == nil {
		return "", false
	}
	switch s := v.(type) {
	case string:
		return s, true
	case float64:
		return formatFloat(s), true
	}
	return "", false
}

// uksecCheckBody 校验 KuboardUserKeySecret 请求体。
//
// 对齐原版 `@Valid @RequestBody KuboardUserKeySecret`（返回结局 + Bean 违规字段）：
//   - **先 Jackson 解析**（形状/日期/枚举非法 ⇒ "Failed to read request" ProblemDetail，
//     形态保持不动）
//   - **再 Bean 校验**（⇒ 400 KuboardResponse 信封 + Spring 校验 message）
//
// Bean 约束（KuboardObject 的级联规则，声明序 metadata → spec → status）：
//   - metadata / status：@NotNull，但**没有** @Valid ⇒ 显式 null 才失败，缺省用默认实例。
//   - spec：@NotNull @Valid ⇒ userId @NotBlank、description @NotBlank、expiryDate @NotNull；
//     spec 键缺失时默认实例级联出这 3 条（实测 3 errors），显式 null 只有 spec @NotNull。
//   - status.status：status 字段没有 @Valid ⇒ **不级联校验**（空串/缺省都放过）。
func uksecCheckBody(body any) (authBodyCheck, []authValidField) {
	if !authJSONObject(body) {
		// 空体/非法 JSON/字面量 null/非对象 ⇒ HttpMessageNotReadableException
		return authBodyUnreadable, nil
	}

	// ---- Jackson 解析层 ----
	if authFieldShapeBad(body, "metadata", "spec", "status") {
		return authBodyUnreadable, nil
	}
	if _, _, readable := uksecResourceVersion(body); !readable {
		return authBodyUnreadable, nil
	}
	if _, _, readable := uksecDateField(body, "spec", "expiryDate"); !readable {
		return authBodyUnreadable, nil
	}
	if _, _, readable := uksecDateField(body, "metadata", "createTime"); !readable {
		return authBodyUnreadable, nil
	}
	if _, _, readable := uksecDateField(body, "metadata", "updateTime"); !readable {
		return authBodyUnreadable, nil
	}
	if v, ok := authField(body, "status", "status"); ok && v != nil {
		s, isStr := v.(string)
		if !isStr {
			return authBodyUnreadable, nil
		}
		if !uksecValidStatus(s) {
			return authBodyUnreadable, nil
		}
	}

	// ---- Bean 校验层 ----
	var errs []authValidField
	if authFieldNull(body, "metadata") {
		errs = append(errs, authValidField{
			obj: "kuboardUserKeySecret", field: "metadata", kind: authValidNotNull,
			javaType: "cn.kuboard.model.KuboardMetadata", rejected: "null",
		})
	}
	switch {
	case authFieldMissing(body, "spec"):
		// spec 键缺失 ⇒ 默认 KuboardUserKeySecretSpec 实例的 3 个受约束字段全 null
		errs = append(errs,
			authValidField{obj: "kuboardUserKeySecret", field: "spec.userId", kind: authValidNotBlank,
				javaType: "java.lang.String", rejected: "null"},
			authValidField{obj: "kuboardUserKeySecret", field: "spec.description", kind: authValidNotBlank,
				javaType: "java.lang.String", rejected: "null"},
			authValidField{obj: "kuboardUserKeySecret", field: "spec.expiryDate", kind: authValidNotNull,
				javaType: "java.util.Date", rejected: "null"})
	case authFieldNull(body, "spec"):
		errs = append(errs, authValidField{
			obj: "kuboardUserKeySecret", field: "spec", kind: authValidNotNull,
			javaType: "cn.kuboard.login.model.KuboardUserKeySecretSpec", rejected: "null",
		})
	default:
		for _, name := range []string{"userId", "description"} {
			if authFieldMissing(body, "spec", name) || authFieldNull(body, "spec", name) {
				errs = append(errs, authValidField{
					obj: "kuboardUserKeySecret", field: "spec." + name, kind: authValidNotBlank,
					javaType: "java.lang.String", rejected: "null",
				})
				continue
			}
			s, ok := uksecStringField(body, "spec", name)
			if !ok {
				// 非字符串形状（对象/数组/布尔）⇒ Jackson 绑定失败
				return authBodyUnreadable, nil
			}
			if strings.TrimSpace(s) == "" {
				errs = append(errs, authValidField{
					obj: "kuboardUserKeySecret", field: "spec." + name, kind: authValidNotBlank,
					javaType: "java.lang.String", rejected: s,
				})
			}
		}
		if authFieldMissing(body, "spec", "expiryDate") || authFieldNull(body, "spec", "expiryDate") {
			errs = append(errs, authValidField{
				obj: "kuboardUserKeySecret", field: "spec.expiryDate", kind: authValidNotNull,
				javaType: "java.util.Date", rejected: "null",
			})
		}
	}
	if authFieldNull(body, "status") {
		errs = append(errs, authValidField{
			obj: "kuboardUserKeySecret", field: "status", kind: authValidNotNull,
			javaType: "cn.kuboard.login.model.KuboardUserKeySecretStatus", rejected: "null",
		})
	}
	if len(errs) > 0 {
		return authBodyInvalid, errs
	}
	return authBodyOK, nil
}

// uksecDateField 取日期字段；不存在/为 null 返回 (nil,false,true)，格式不对返回 (nil,false,false)。
func uksecDateField(body any, path ...string) (*time.Time, bool, bool) {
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

// uksecOut 构造 KuboardUserKeySecret（对齐原版 UserKeySecretService.populateUserKeySecret）。
func uksecOut(e *db.TableUserKeySecret) *orderedmap.Map {
	meta := orderedmap.New().
		Put("name", e.ID).
		Put("uid", e.ID).
		Put("resourceVersion", e.ResourceVer)
	authPutTime(meta, "createTime", &e.CreateTime)
	authPutTime(meta, "updateTime", &e.UpdateTime)

	spec := orderedmap.New().
		Put("userId", e.KBUserID).
		Put("key", e.ID).
		Put("secret", base64Std([]byte(e.Secret)))
	authPutStr(spec, "description", e.Description)
	authPutTime(spec, "expiryDate", e.ExpiryDate)

	status := orderedmap.New().Put("status", uksecEffectiveStatus(e))

	out := orderedmap.New()
	out.Put("metadata", meta)
	out.Put("spec", spec)
	out.Put("status", status)
	out.Put("kind", "UserKeySecret")
	out.Put("apiVersion", "auth.kuboard.cn/v4")
	return out
}

// uksecEffectiveStatus 计算对外暴露的状态：过期日期早于当前时间 ⇒ expired。
func uksecEffectiveStatus(e *db.TableUserKeySecret) string {
	if e.ExpiryDate != nil && e.ExpiryDate.Before(time.Now()) {
		return "expired"
	}
	return e.Status
}

// ---------------------------------------------------------------------------
// 处理器
// ---------------------------------------------------------------------------

// createUserKeySecret 实现 POST /api/login.kuboard.cn/v4/user-key-secret。
//
// 对齐原版 UserKeySecretService.createUserKeySecret：
//  1. 只能给自己建（spec.userId 必须等于当前登录用户）⇒ 否则 400
//  2. secret 是 32 位随机字母；status 固定 active；user_source 取当前认证来源
//  3. 返回新建记录的 uid
func (s *Services) createUserKeySecret(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*login.UserKeySecretControllerCreateUserKeySecretReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := uksecCheckBody(body)
	if !authWriteBodyCheck(c, check, authGenericCreateUserKeySecret, 0, fields) {
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}

	specUserID, _ := uksecStringField(body, "spec", "userId")
	if u.ID != specUserID {
		response.Fail(c, http.StatusBadRequest,
			"You are not authorized to create UserKeySecret for user "+specUserID)
		return
	}
	description, _ := uksecStringField(body, "spec", "description")
	expiryRaw, _ := uksecStringField(body, "spec", "expiryDate")
	expiry, ok := uksecParseDate(expiryRaw)
	if !ok {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	source := u.Source
	if source == "" {
		source = authSourceDAO
	}
	entity := db.TableUserKeySecret{
		ID:          authNextUid(),
		KBUserID:    u.ID,
		UserSource:  source,
		Secret:      uksecRandomSecret(32),
		Description: &description,
		Status:      "active",
		ExpiryDate:  &expiry,
	}
	if err := s.DB.Create(&entity).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 安全日志：只记 user / key id / status / expiry，**不打 secret**。
	logx.Info("签发访问密钥", "user", u.ID, "key", entity.ID, "status", entity.Status, "expiry", expiry)
	response.OK(c, entity.ID)
}

// listUserKeySecret 实现 GET /api/login.kuboard.cn/v4/user-key-secret。
//
// 对齐原版 UserKeySecretService.listUserKeySecret：
//   - 恒定按 kb_user_id = 当前登录用户过滤
//   - uid ⇒ id LIKE %uid%；description ⇒ description LIKE %description%；status ⇒ 等值
func (s *Services) listUserKeySecret(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*login.UserKeySecretControllerListUserKeySecretReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	pageNum, pageSize, ok := authParsePaging(c, "listUserKeySecret")
	if !ok {
		return
	}
	status, ok := authParseEnumParam(c, "status", uksecStatusValues)
	if !ok {
		return
	}

	q := s.DB.Model(&db.TableUserKeySecret{}).Where("kb_user_id = ?", u.ID)
	if authQueryPresent(c, "uid") {
		q = q.Where("id LIKE ?", "%"+authQueryString(c, "uid")+"%")
	}
	if authQueryPresent(c, "description") {
		q = q.Where("description LIKE ?", "%"+authQueryString(c, "description")+"%")
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询访问密钥失败")
		return
	}
	var rows []db.TableUserKeySecret
	if err := q.Order("id").Offset((pageNum - 1) * pageSize).Limit(pageSize).
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询访问密钥失败")
		return
	}
	list := make([]any, 0, len(rows))
	for i := range rows {
		list = append(list, uksecOut(&rows[i]))
	}
	response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
}

// getUserKeySecretByUid 实现 GET /api/login.kuboard.cn/v4/user-key-secret/{uid}。
func (s *Services) getUserKeySecretByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*login.UserKeySecretControllerGetUserKeySecretByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	var entity db.TableUserKeySecret
	if err := s.DB.Where("id = ?", r.UID).First(&entity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusNotFound,
				"User key secret with id "+r.UID+" cannot be found.")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询访问密钥失败")
		return
	}
	if entity.KBUserID != u.ID {
		response.Fail(c, http.StatusForbidden,
			"You are not authorized to access UserKeySecret: "+r.UID)
		return
	}
	response.OK(c, uksecOut(&entity))
}

// updateUserKeySecret 实现 PUT /api/login.kuboard.cn/v4/user-key-secret/{uid}。
//
// 对齐原版：
//  1. KbAssert.MetadataUid：路径 uid 必须等于 body.metadata.uid，否则 400
//  2. 记录不存在 ⇒ 原版 NPE ⇒ 500
//  3. 非本人 ⇒ 403
//  4. UPDATE 的 WHERE 用 **spec.key**（原版 setId(spec.key)）+ 请求里的 resourceVersion
func (s *Services) updateUserKeySecret(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*login.UserKeySecretControllerUpdateUserKeySecretReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := uksecCheckBody(body)
	if !authWriteBodyCheck(c, check, authGenericUpdateUserKeySecret, 1, fields) {
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}

	bodyUID, _ := uksecStringField(body, "metadata", "uid")
	if bodyUID != r.UID {
		response.Fail(c, http.StatusBadRequest,
			"请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配")
		return
	}

	var entity db.TableUserKeySecret
	if err := s.DB.Where("id = ?", bodyUID).First(&entity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusInternalServerError, uksecNPEMsgKeySecretEntity)
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询访问密钥失败")
		return
	}
	if entity.KBUserID != u.ID {
		response.Fail(c, http.StatusForbidden,
			"You are not authorized to access UserKeySecret: "+bodyUID)
		return
	}

	rv, ok, _ := uksecResourceVersion(body)
	if !ok {
		// 原版：setResourceVersion(long) 解包 null ⇒ NPE ⇒ 500
		// （发生在 selectById 与 403 校验之后）
		response.Fail(c, http.StatusInternalServerError, authMsgNullResourceVersion)
		return
	}
	description, _ := uksecStringField(body, "spec", "description")
	expiryRaw, _ := uksecStringField(body, "spec", "expiryDate")
	expiry, ok := uksecParseDate(expiryRaw)
	if !ok {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	// 原版 keySecretEntity.setId(spec.key) 后 updateById ⇒ WHERE id = spec.key。
	// spec.key 缺失/为空时不回退：匹配不到行 ⇒ 0 行 ⇒ 冲突文案。
	// updateById 会把实体的全部非空列写出去（实体从 metadata.uid 行读出后仅改
	// description/expiryDate/updateTime/resourceVersion），跨行指向时是整行覆盖。
	//
	// ⚠️ P1 越权修复（2026-12-07）：归属校验走的是 metadata.uid（bodyUID）那行，
	// UPDATE 却按 spec.key（targetID）定位 ⇒ 用自己的行过校验、把 spec.key 填成
	// 他人的 key id 即可整行覆盖他人那行。WHERE 追加 kb_user_id = 当前用户：
	// 跨行指向 ⇒ 0 行 ⇒ 报错（不报告成功）。改自己的行行为不变。
	targetID, _ := uksecStringField(body, "spec", "key")

	res := s.DB.Model(&db.TableUserKeySecret{}).
		Where("id = ? AND resource_version = ? AND kb_user_id = ?", targetID, rv, u.ID).
		Updates(map[string]any{
			"kb_user_id":       entity.KBUserID,
			"user_source":      entity.UserSource,
			"secret":           entity.Secret,
			"status":           entity.Status,
			"create_time":      entity.CreateTime,
			"description":      description,
			"expiry_date":      expiry,
			"update_time":      time.Now(),
			"resource_version": rv + 1,
		})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "更新访问密钥失败")
		return
	}
	if res.RowsAffected == 0 {
		// 0 行 = 版本冲突 **或** spec.key 指向的不是本人那行（越权尝试）⇒ 不报告成功。
		logx.Warn("访问密钥更新未命中本人行", "user", u.ID, "key", targetID, "resourceVersion", rv)
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	response.OK(c, "success")
}

// updateUserKeySecretStatus 实现 PUT /api/login.kuboard.cn/v4/user-key-secret/{uid}/status。
func (s *Services) updateUserKeySecretStatus(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*login.UserKeySecretControllerUpdateUserKeySecretStatusReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	// @Valid KuboardUserKeySecretStatus：status @NotNull（KuboardStatus:7-8）。
	// 缺失/null ⇒ handleMethodArgumentNotValid ⇒ 400 信封；
	// 非字符串形状/非法枚举 ⇒ Jackson 层 ⇒ "Failed to read request"（形态不动）。
	statusValue, exists := authField(body, "status")
	if !exists || statusValue == nil {
		authValidationFail(c, authGenericUpdateUserKeySecretStatus, 1, []authValidField{{
			obj: "kuboardUserKeySecretStatus", field: "status", kind: authValidNotNull,
			javaType: "cn.kuboard.login.model.KuboardUserKeySecretStatusEnum", rejected: "null",
		}})
		return
	}
	status, ok := statusValue.(string)
	if !ok {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	if !uksecValidStatus(status) {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}

	var entity db.TableUserKeySecret
	if err := s.DB.Where("id = ?", r.UID).First(&entity).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusInternalServerError, uksecNPEMsgEntity)
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询访问密钥失败")
		return
	}
	if entity.KBUserID != u.ID {
		response.Fail(c, http.StatusForbidden,
			"You are not authorized to access UserKeySecret: "+r.UID)
		return
	}

	res := s.DB.Model(&db.TableUserKeySecret{}).
		Where("id = ? AND resource_version = ?", entity.ID, entity.ResourceVer).
		Updates(map[string]any{
			"status":           status,
			"update_time":      time.Now(),
			"resource_version": entity.ResourceVer + 1,
		})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "更新访问密钥失败")
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	// 安全日志：只记 user / key id / status / expiry，**不打 secret**。
	expiryStr := ""
	if entity.ExpiryDate != nil {
		expiryStr = entity.ExpiryDate.Format(time.RFC3339)
	}
	logx.Info("变更访问密钥状态", "user", u.ID, "key", entity.ID, "status", status, "expiry", expiryStr)
	response.OK(c, "success")
}

// deleteUserKeySecretByUid 实现 DELETE /api/login.kuboard.cn/v4/user-key-secret?uid=...
//
// 表 kb_u_key_secret 没有 deleted 列 ⇒ 物理删除；返回值是删除的行数。
func (s *Services) deleteUserKeySecretByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*login.UserKeySecretControllerDeleteUserKeySecretByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	if len(r.UID) > 0 {
		// 一次 IN 查询取齐待删密钥（原为逐个 id 一次 First）；仍按入参顺序判
		// 缺失 / 归属，首个失败即返回（文案与逐个查询时一致）。
		var entities []db.TableUserKeySecret
		if err := s.DB.Where("id IN ?", r.UID).Find(&entities).Error; err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询访问密钥失败")
			return
		}
		byID := make(map[string]db.TableUserKeySecret, len(entities))
		for i := range entities {
			byID[entities[i].ID] = entities[i]
		}
		for _, id := range r.UID {
			entity, ok := byID[id]
			if !ok {
				response.Fail(c, http.StatusInternalServerError, uksecNPEMsgEntity)
				return
			}
			if entity.KBUserID != u.ID {
				response.Fail(c, http.StatusForbidden,
					"You are not authorized to delete KeySecret with id "+id+".")
				return
			}
		}
	}
	count := 0
	if len(r.UID) > 0 {
		res := s.DB.Where("id IN ?", r.UID).Delete(&db.TableUserKeySecret{})
		if res.Error != nil {
			response.Fail(c, http.StatusInternalServerError, "删除访问密钥失败")
			return
		}
		count = int(res.RowsAffected)
	}
	// 安全日志：只记 user / key id / 行数，**不打 secret**。
	logx.Info("删除访问密钥", "user", u.ID, "keys", r.UID, "count", count)
	response.OK(c, count)
}
