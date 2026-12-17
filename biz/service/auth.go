package service

// 认证域（auth）后端路由实现。
//
// 对齐原版 cn.kuboard.auth 包下的 5 个控制器（共 28 条路由）：
//
//	UserController(10)  GroupController(6)  RoleController(5)
//	UserGroupController(4)  GroupRoleController(3)
//
// AuthorityOptionController(2) 在 auth_authority.go。
//
// 关键语义（与原版逐条对齐）：
//   - Jackson 全局 NON_NULL ⇒ null 字段不出现，""/0/false 照常出现
//   - 响应信封 = KuboardResponse{code,message,exception,data,timestamp}
//   - 框架层错误（参数缺失 / 请求体非法）= RFC 7807 ProblemDetail
//   - 业务异常 = KuboardResponse + 对应的 HTTP 状态码

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/auth"
	pkauth "github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册认证域的全部路由。
func init() {
	// ---- UserController ----
	Register("UserController.resetMfa", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().resetMfa(ctx, c, req)
	})
	Register("UserController.createUser", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().createUser(ctx, c, req)
	})
	Register("UserController.prebindOidcUser", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().prebindOidcUser(ctx, c, req)
	})
	Register("UserController.listUser", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listUser(ctx, c, req)
	})
	Register("UserController.getUserByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getUserByUid(ctx, c, req)
	})
	Register("UserController.updateUser", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateUser(ctx, c, req)
	})
	Register("UserController.unlock", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().unlockUser(ctx, c, req)
	})
	Register("UserController.resetUserPassword", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().resetUserPassword(ctx, c, req)
	})
	Register("UserController.deleteUserByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteUserByUid(ctx, c, req)
	})
	Register("UserController.reviewUserAccessRule", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().reviewUserAccessRule(ctx, c, req)
	})

	// ---- GroupController ----
	Register("GroupController.createGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().createGroup(ctx, c, req)
	})
	Register("GroupController.listGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listGroup(ctx, c, req)
	})
	Register("GroupController.getGroupByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getGroupByUid(ctx, c, req)
	})
	Register("GroupController.updateGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateGroup(ctx, c, req)
	})
	Register("GroupController.reviewGroupAccessRule", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().reviewGroupAccessRule(ctx, c, req)
	})
	Register("GroupController.deleteGroupByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteGroupByUid(ctx, c, req)
	})

	// ---- RoleController ----
	Register("RoleController.createRole", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().createRole(ctx, c, req)
	})
	Register("RoleController.listRole", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listRole(ctx, c, req)
	})
	Register("RoleController.getRoleByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getRoleByUid(ctx, c, req)
	})
	Register("RoleController.deleteRoleByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteRoleByUid(ctx, c, req)
	})
	Register("RoleController.updateRole", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateRole(ctx, c, req)
	})

	// ---- UserGroupController ----
	Register("UserGroupController.createUserGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().createUserGroup(ctx, c, req)
	})
	Register("UserGroupController.listUserGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listUserGroup(ctx, c, req)
	})
	Register("UserGroupController.updateUserGroup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateUserGroup(ctx, c, req)
	})
	Register("UserGroupController.deleteUserGroupByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteUserGroupByUid(ctx, c, req)
	})

	// ---- GroupRoleController ----
	Register("GroupRoleController.createGroupRole", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().createGroupRole(ctx, c, req)
	})
	Register("GroupRoleController.listGroupRole", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listGroupRole(ctx, c, req)
	})
	Register("GroupRoleController.deleteGroupRoleByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteGroupRoleByUid(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 枚举与常量
// ---------------------------------------------------------------------------

// 用户来源（对齐 cn.kuboard.security.KuboardAuthenticationReader.KuboardUserSourceEnum）。
const (
	authSourceDAO     = "dao"
	authSourceWebhook = "webhook"
	authSourceOIDC    = "oidc"
)

// 用户/用户组状态。
const (
	authStatusEnabled  = "enabled"
	authStatusDisabled = "disabled"
)

// authMsgNotSystemObject 是原版 KbAssert.NotSystemObject 的文案。
const authMsgNotSystemObject = "不允许修改或删除系统保留的资源对象"

// authMsgUpdateConflict 是原版 KbDataAccessUtil.updateById 的失败文案。
const authMsgUpdateConflict = "有可能是其他人更新了此对象，或者对象已被删除，请刷新页面后，基于最新的数据进行更新。"

// authMsgNullResourceVersion 是原版在 metadata.resourceVersion 为 null 时抛出的 NPE 文案。
const authMsgNullResourceVersion = "Cannot invoke \"java.lang.Long.longValue()\" because the return value of \"cn.kuboard.model.KuboardMetadata.getResourceVersion()\" is null"

// authMinValidLoginTimeMs 是 lastLoginTime 的下界（1980-01-01）。
//
// 对齐原版 UserService.MIN_VALID_LOGIN_TIME_MS。
const authMinValidLoginTimeMs = 315532800000

// authDateLayout 是请求/响应里的日期格式。
const authDateLayout = "2006-01-02T15:04:05.000Z07:00"

// authScopeTypeOrder 返回授权作用域枚举的**声明序号**。
//
// 原版用 Java 枚举的 compareTo 排序 ⇒ 按声明顺序（kuboard, cluster, namespace），
// 而不是按名字的字典序。
func authScopeTypeOrder(scopeType string) int {
	switch scopeType {
	case "kuboard":
		return 0
	case "cluster":
		return 1
	case "namespace":
		return 2
	default:
		return 3
	}
}

// ---------------------------------------------------------------------------
// 请求体解析（区分「字段缺失」与「字段为 null」）
// ---------------------------------------------------------------------------

// authBodyCheck 表示请求体校验结果。
type authBodyCheck int

const (
	// authBodyOK：校验通过。
	authBodyOK authBodyCheck = iota
	// authBodyInvalid：@Valid 校验失败 ⇒ 400 KuboardResponse 信封 + Spring 校验 message
	// （原版 handleMethodArgumentNotValid 的覆写渲染；ProblemDetail 的
	// "Invalid request content." 是 getDetail() 路径，原版 advice 不走它）
	authBodyInvalid
	// authBodyUnreadable：JSON 无法反序列化 ⇒ ProblemDetail "Failed to read request"
	// （Jackson 层，形态保持不动）
	authBodyUnreadable
)

// authRawBody 解析请求体为通用 JSON 值。
func authRawBody(c *app.RequestContext) any {
	raw := c.Request.Body()
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := jsonUnmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

// authField 按路径逐层取出 body 中的字段。
//
// 返回 (值, 是否存在)。路径不存在时返回 (nil, false)；
// 存在但值为 JSON null 时返回 (nil, true)。
func authField(body any, path ...string) (any, bool) {
	cur := body
	for i, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[p]
		if !exists {
			return nil, false
		}
		if i == len(path)-1 {
			return v, true
		}
		cur = v
	}
	return nil, false
}

// authFieldNull 判断字段是否存在且值为 null。
func authFieldNull(body any, path ...string) bool {
	v, ok := authField(body, path...)
	return ok && v == nil
}

// authFieldMissing 判断字段是否缺失。
func authFieldMissing(body any, path ...string) bool {
	_, ok := authField(body, path...)
	return !ok
}

// authStringField 取字符串字段；不存在或非字符串返回 ("", false)。
func authStringField(body any, path ...string) (string, bool) {
	v, ok := authField(body, path...)
	if !ok || v == nil {
		return "", false
	}
	// Jackson 的 StringDeserializer **允许标量强转**（number/boolean ⇒ 字符串），
	// 原版实测：{"metadata":{"name":987654321}} ⇒ 200（名字变成 "987654321"）。
	// hz 的结构体绑定是严格的 ⇒ 复刻侧要么 400、要么拿不到值（ISSUE-077）。
	switch t := v.(type) {
	case string:
		return t, true
	case bool:
		return strconv.FormatBool(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case json.Number:
		return t.String(), true
	}
	return "", false
}

// authDateField 取日期字段；不存在/非字符串返回 (nil,false)，格式不对返回 (nil,false) 且不可读。
func authDateField(body any, path ...string) (*time.Time, bool, bool) {
	v, ok := authField(body, path...)
	if !ok || v == nil {
		return nil, false, true
	}
	s, ok := v.(string)
	if !ok {
		return nil, false, false
	}
	t, err := time.Parse(authDateLayout, s)
	if err != nil {
		return nil, false, false
	}
	return &t, true, true
}

// authWriteBodyCheck 把校验结果写成对应的 HTTP 响应。
//
// generic/index/fields 只在 authBodyInvalid（Bean 校验层）时使用：按原版
// handleMethodArgumentNotValid 写 400 + KuboardResponse 信封 + Spring 校验
// message；Jackson 层（authBodyUnreadable）保持 ProblemDetail 不动。
func authWriteBodyCheck(c *app.RequestContext, check authBodyCheck,
	generic string, index int, fields []authValidField) bool {
	switch check {
	case authBodyOK:
		return true
	case authBodyUnreadable:
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
	default:
		authValidationFail(c, generic, index, fields)
	}
	return false
}

// ---------------------------------------------------------------------------
// @Valid 校验失败：400 + KuboardResponse 信封（Spring 校验 message）
// ---------------------------------------------------------------------------
//
// 原版 Bean 校验失败抛 MethodArgumentNotValidException，由
// KuboardExceptionHandler.handleMethodArgumentNotValid（exception/
// KuboardExceptionHandler.java:169-186）覆写渲染成 **400 + KuboardResponse
// 信封**（message = 异常 getMessage()），不是 RFC 7807 ProblemDetail——
// 原版全仓没有 "Invalid request content. 字样。本组辅助按 Spring 6.1 源码
// 逐段重建该 message（做法同 docs/ISSUES.md ISSUE-045 第 2 条的 CD 面）。

// authValidKind 是一条 Bean 校验约束的类型（决定 codes 首段与 Hibernate 默认文案）。
type authValidKind string

const (
	// authValidNotEmpty 对应 @NotEmpty（jakarta 默认文案 must not be empty）。
	authValidNotEmpty authValidKind = "NotEmpty"
	// authValidNotNull 对应 @NotNull（must not be null）。
	authValidNotNull authValidKind = "NotNull"
	// authValidSize 对应 @Size（size must be between {min} and {max}）。
	authValidSize authValidKind = "Size"
	// authValidNotBlank 对应 @NotBlank（jakarta 默认文案 must not be blank）。
	authValidNotBlank authValidKind = "NotBlank"
	// authValidEmail 对应 @Email（HV 8.0.3 默认文案 must be a well-formed email address，
	// 实测探针 ProbeEmail）。
	authValidEmail authValidKind = "Email"
)

// authValidField 是重建一条 Spring FieldError.toString() 所需的全部要素。
type authValidField struct {
	obj      string // BindingResult objectName（Spring Conventions.variableNameFromClass）
	field    string
	kind     authValidKind
	javaType string // codes 第三段的 Java 类型名（java.lang.String / java.lang.Boolean）
	rejected string // rejected value（ObjectUtils.nullSafeToString 形态）
	sizeMin  int    // 仅 @Size：min（@Size 默认 0）
	sizeMax  int    // 仅 @Size：max
	msg      string // 约束自带 message 时的覆盖（如 "fullName 不能为空"），空则用默认文案
}

// defaultMessage 返回 Hibernate Validator 的英文默认文案。
//
// ⚠️ 原版随 Accept-Language 本地化，本仓与 ISSUE-045 的 CD 面同款取英文（记档差异）。
func (f authValidField) defaultMessage() string {
	if f.msg != "" {
		return f.msg // 注解 message 属性是字面量时（如 "email 不能为空"）原样参与渲染
	}
	switch f.kind {
	case authValidNotNull:
		return "must not be null"
	case authValidNotBlank:
		return "must not be blank"
	case authValidSize:
		return "size must be between " + strconv.Itoa(f.sizeMin) + " and " + strconv.Itoa(f.sizeMax)
	case authValidEmail:
		return "must be a well-formed email address"
	default:
		return "must not be empty"
	}
}

// fieldError 构造单条 FieldError.toString()（Spring 6.1 FieldError.java:126-132：
// "Field error in object '…' on field '…': rejected value […]; " + resolvableToString）。
func (f authValidField) fieldError() string {
	kind := string(f.kind)
	// codes 段（DefaultMessageCodesResolver，实测 spring-webmvc 6.2.17）：
	// 扁平字段四段 code.objectName.field / code.field / code.fieldType / code；
	// 嵌套字段（spec.email）在中间多一段「去掉首段前缀的属性名码」code.email
	// （实测 NotBlank.kuboardUser.spec.email,NotBlank.spec.email,NotBlank.email,...）。
	codes := kind + "." + f.obj + "." + f.field + "," +
		kind + "." + f.field
	if i := strings.IndexByte(f.field, '.'); i >= 0 {
		codes += "," + kind + "." + f.field[i+1:]
	}
	codes += "," + kind + "." + f.javaType + "," + kind
	args := "org.springframework.context.support.DefaultMessageSourceResolvable: codes [" +
		f.obj + "." + f.field + "," + f.field + "]; arguments []; default message [" + f.field + "]"
	if f.kind == authValidSize {
		// SpringValidatorAdapter.getArgumentsForConstraint：约束属性按 TreeMap
		// **字母序**追加 ⇒ @Size 是 (max, min)。
		args += "," + strconv.Itoa(f.sizeMax) + "," + strconv.Itoa(f.sizeMin)
	}
	if f.kind == authValidEmail {
		// 实测探针（ProbeEmail，spring-webmvc 6.2.17 + HV 8.0.3）：@Email 属性按
		// TreeMap 字母序 (flags, regexp) 追加 —— arg[1] = Pattern$Flag[] 空数组的
		// **JVM identity hash**（两轮实测 @39dcf4b0 / @74e47444 不同，原版自身
		// 也不可复现）⇒ 取固定占位 @00000000（结构/参数序对齐，记档差异）；
		// arg[2] = regexp 注解默认值 .*（jakarta.validation-api 3.0.2 常量池实测）。
		args += ",[Ljakarta.validation.constraints.Pattern$Flag;@00000000,.*"
	}
	return "Field error in object '" + f.obj + "' on field '" + f.field +
		"': rejected value [" + f.rejected + "]; codes [" + codes +
		"]; arguments [" + args + "]; default message [" + f.defaultMessage() + "]"
}

// authValidationMessage 重建 MethodArgumentNotValidException.getMessage()
// （spring-web 6.1.14："[index] in " + executable.toGenericString() + 可选
// " with N errors" + ": " + 逐条 "[FieldError] "（每条后带一个空格））。
func authValidationMessage(generic string, index int, fields []authValidField) string {
	var sb strings.Builder
	_, _ = fmt.Fprintf(&sb, "Validation failed for argument [%d] in %s", index, generic)
	if len(fields) > 1 {
		_, _ = fmt.Fprintf(&sb, " with %d errors", len(fields))
	}
	sb.WriteString(": ")
	for _, f := range fields {
		sb.WriteString("[" + f.fieldError() + "] ")
	}
	return sb.String()
}

// authValidationFail 输出「**请求体** @Valid 校验失败」：400 RFC 7807 ProblemDetail，
// detail 固定 "Invalid request content."。
//
// ⚠️ ISSUE-053 订正（2026-11-23）——**本条推翻 ISSUE-051 的结论**：
// ISSUE-051 当初按反编译源码推断「原版 handleMethodArgumentNotValid 覆写成
// KuboardResponse + Spring 校验 message」；真原版容器（kb-orig@19080）**实测不成立**，
// 请求体校验失败一律是 ProblemDetail。本轮逐端点实测过的调用面：
//
//	login / role create+update / user create+update / reset-mfa / prebind-oidc /
//	user-group update / user-key-secret create+update+status / mfa enroll+unbind /
//	recovery-codes / login-update-profile / cluster update+import / chart-repos /
//	change-plan reject / ping-apiserver(spec 空)
//
// **查询参数校验路径不受影响**（ISSUE-053 特别警告，勿一起改）：那些走
// authParse*Param / cdCheckNotBlank，原版两侧同为 KuboardResponse 且 message
// 逐字一致（如 `listRole.pageNum: must be greater than or equal to 1`）。
//
// 为什么仍计算 Spring message：ProblemDetail 的 detail 是**固定串**、不带字段级
// 信息，字段详情只进日志——否则线上只看到 "Invalid request content."，无从判断
// 是哪个字段不合规（原版 Spring 也在 DEBUG 级别记同一条异常）。
func authValidationFail(c *app.RequestContext, generic string, index int, fields []authValidField) {
	if msg := authValidationMessage(generic, index, fields); msg != "" {
		logx.Debug("请求体 @Valid 校验失败（响应为 ProblemDetail，字段级详情仅落日志）", "detail", msg)
	}
	problem.BadRequest(c, "Invalid request content.")
}

// ---------- @Email 判定（HV 8.0.3 AbstractEmailValidator 移植） ----------
//
// 语义取自原版 fat jar 反编译（hibernate-validator-8.0.3.Final 的
// AbstractEmailValidator + DomainNameUtil）并经 ProbeEmailBatch 39 个向量实测：
//   - null/空串 ⇒ 有效（@Email 不违规；空白串另有 @NotBlank，见 prebind 分支）；
//   - 按**最后一个** @ 切 local/domain；无 @ ⇒ 非法；
//   - local：码点长 ≤ 64 且匹配 LOCAL_PART 正则（允许带引号的 local part）；
//   - domain：不以 . 结尾、长 ≤ 255、匹配 DOMAIN 正则（普通标签 / [IPv4] /
//     [IPv6:…] 三分支）。
//
// 移植到 RE2 的三处等价改写（反编译 + pattern() 实测背书）：
//  1. Java Pattern flag=2 是 CASE_INSENSITIVE（仅 ASCII 折叠）⇒ 正则里的 a-z
//     显式扩成 a-zA-Z，不用 (?i)（Go 的 (?i) 连 Unicode 一起折，与原版不同）；
//  2. domain 的占有式量词 ++ ⇒ 普通 +（RE2 无占有量词；后随元素是 "." 或串尾，
//     与字符类无交集 ⇒ 全串匹配语义等价）；
//  3. IPv6 分支内的小写字面量（fe80/ffff）用 (?i:…) 包裹还原 ASCII 折叠。
//
// 残余差异（记档）：原版 domain 还过一遍 java.net.IDN.toASCII（非 ASCII 域名
// 可能被它额外拒绝/判长），本仓未移植——ASCII 域名（含 [IPv4]/[IPv6:]）行为
// 一致；常见非 ASCII 向量（exämple.com / 例子.com）两侧同判（探针实测），
// 生僻码点（如 emoji 域名）由正则 U+0080-U+FFFF 范围兜住同判非法。
const (
	// emailLocalAtom：HV LOCAL_PART_ATOM（a-z 已按 ASCII 折叠扩成 a-zA-Z）。
	// 反引号用字符串拼接切开（Go 反引号不能出现在原始字符串里）。
	emailLocalAtom = "[a-zA-Z0-9!#$%&'*+/=?^_" + "`" + "{|}~\\x{80}-\\x{FFFF}-]"
	// emailQuotedAtom：HV LOCAL_PART_INSIDE_QUOTES_ATOM（引号内允许 .(),<>[]:; 空格等）。
	emailQuotedAtom = "[a-zA-Z0-9!#$%&'*.(),<>\\[\\]:;  @+/=?^_" + "`" + "{|}~\\x{80}-\\x{FFFF}-]"
	// emailDomainAtom：HV DomainNameUtil DOMAIN_CHARS（a-z 已扩成 a-zA-Z）。
	emailDomainAtom = "[a-zA-Z\\x{80}-\\x{FFFF}0-9!#$%&'*+/=?^_" + "`" + "{|}~]"
	// emailIPv6Atom：HV EMAIL_DOMAIN_PATTERN 的 IPv6 分支原文（hex 类本就双分支大小写）。
	emailIPv6Atom = `(?:[0-9a-fA-F]{1,4}:){7,7}[0-9a-fA-F]{1,4}|(?:[0-9a-fA-F]{1,4}:){1,7}:|(?:[0-9a-fA-F]{1,4}:){1,6}:[0-9a-fA-F]{1,4}|(?:[0-9a-fA-F]{1,4}:){1,5}(?::[0-9a-fA-F]{1,4}){1,2}|(?:[0-9a-fA-F]{1,4}:){1,4}(?::[0-9a-fA-F]{1,4}){1,3}|(?:[0-9a-fA-F]{1,4}:){1,3}(?::[0-9a-fA-F]{1,4}){1,4}|(?:[0-9a-fA-F]{1,4}:){1,2}(?::[0-9a-fA-F]{1,4}){1,5}|[0-9a-fA-F]{1,4}:(?:(?::[0-9a-fA-F]{1,4}){1,6})|:(?:(?::[0-9a-fA-F]{1,4}){1,7}|:)|fe80:(?::[0-9a-fA-F]{0,4}){0,4}%[0-9a-zA-Z]{1,}|::(?:ffff(:0{1,4}){0,1}:){0,1}(?:(?:25[0-5]|(?:2[0-4]|1{0,1}[0-9]){0,1}[0-9])\.){3,3}(?:25[0-5]|(?:2[0-4]|1{0,1}[0-9]){0,1}[0-9])|(?:[0-9a-fA-F]{1,4}:){1,4}:(?:(?:25[0-5]|(?:2[0-4]|1{0,1}[0-9]){0,1}[0-9])\.){3,3}(?:25[0-5]|(?:2[0-4]|1{0,1}[0-9]){0,1}[0-9])`
)

// authEmailLocalRe / authEmailDomainRe：HV 两个正则的 RE2 移植（^$ 锚定 ==
// Java Matcher.matches() 全串匹配；反引号经常量拼接进入）。
var (
	authEmailLocalRe = regexp.MustCompile(
		`^(?:` + emailLocalAtom + `+|"` + `(?:` + emailQuotedAtom + `|\\\\|\\\")+` + `")` +
			`(?:\.(?:` + emailLocalAtom + `+|"` + `(?:` + emailQuotedAtom + `|\\\\|\\\")+` + `"))*$`)
	authEmailDomainRe = regexp.MustCompile(
		`^(?:(?:` + emailDomainAtom + `-*)*` + emailDomainAtom + `+(?:\.(?:` + emailDomainAtom + `-*)*` + emailDomainAtom + `+)*` +
			`|\[[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\]` +
			`|\[IPv6:(?i:` + emailIPv6Atom + `)])$`)
)

// authOidcPrebindEmailRe：上游 OidcUserPrebindService.normalizeEmail 的**服务层**
// 正则（比 Spring/HV 的 @Email 严一档：域名必须含点）。
// 原文：normalized.matches("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$")
// ⇒ "a@b" 过了 @Email 却在这里被拒（上游实测 400 EMAIL_INVALID）。
var authOidcPrebindEmailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// authEmailValid 对应 HV AbstractEmailValidator.isValid +
// DomainNameUtil.isValidEmailDomainAddress（见上方移植记档）。
func authEmailValid(v string) bool {
	if v == "" {
		return true // 原版 null/空串 ⇒ 有效
	}
	local, domain, found := strings.CutLast(v, "@")
	if !found {
		return false
	}
	if len([]rune(local)) > 64 {
		return false
	}
	if !authEmailLocalRe.MatchString(local) {
		return false
	}
	if strings.HasSuffix(domain, ".") {
		return false
	}
	if len([]rune(domain)) > 255 {
		return false
	}
	return authEmailDomainRe.MatchString(domain)
}

// authValidRejected 取字段在 rejected value 里的形态：
// 缺键 / null ⇒ "null"（Java 侧字段为 null）；字符串原样；其余按紧凑 JSON 文本
// （非字符串形态原版走 Jackson 反序列化失败面，此处按 Bean 校验兜底并保留原值，记档差异）。
func authValidRejected(body any, field string) string {
	v, ok := authField(body, field)
	if !ok || v == nil {
		return "null"
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, err := jsonMarshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// 各端点的 MethodParameter.getExecutable().toGenericString()（JDK Executable
// 形态：public <返回类型> <声明类>.<方法>(<参数类型，逗号无空格>)）。
// 形态用 javac/java 17 实测对拍：嵌套类参数类型用 $ 分隔、泛型返回类型带实参。
const (
	authGenericLogin = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.model.KuboardLoginResponse>" +
		" cn.kuboard.login.LoginController.login(cn.kuboard.auth.model.KuboardLoginRequest)"
	authGenericMfaPostEnroll = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.mfa.MfaEnrollmentResponse>" +
		" cn.kuboard.login.LoginControllerMfa.postEnroll(cn.kuboard.login.LoginControllerMfa$MfaEnrollRequest)"
	authGenericMfaDeleteEnroll = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.LoginControllerMfa.deleteEnroll(cn.kuboard.login.LoginControllerMfa$MfaUnbindRequest)"
	authGenericMfaRegenerate = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.mfa.MfaRecoveryCodesResponse>" +
		" cn.kuboard.login.LoginControllerMfa.postLoginMfaRecoveryCodesRegenerate(cn.kuboard.auth.mfa.RegenerateRecoveryCodesRequest)"
	authGenericResetMfa = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.AdminResetMfaResult>" +
		" cn.kuboard.auth.UserController.resetMfa(java.lang.String,cn.kuboard.auth.AdminResetMfaRequest)"
	authGenericCreateUser = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.UserController.createUser(cn.kuboard.auth.model.KuboardUser)"
	authGenericUpdateUser = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.UserController.updateUser(java.lang.String,cn.kuboard.auth.model.KuboardUser)"
	authGenericPrebindOidcUser = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.model.KuboardUser>" +
		" cn.kuboard.auth.UserController.prebindOidcUser(cn.kuboard.auth.model.KuboardOidcPrebindRequest)"
	authGenericCreateGroup = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.GroupController.createGroup(cn.kuboard.auth.model.KuboardGroup)"
	authGenericUpdateGroup = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.GroupController.updateGroup(java.lang.String,cn.kuboard.auth.model.KuboardGroup)"
	authGenericCreateRole = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.RoleController.createRole(cn.kuboard.auth.model.KuboardRole)"
	authGenericUpdateRole = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.RoleController.updateRole(java.lang.String,cn.kuboard.auth.model.KuboardRole)"
	authGenericCreateUserGroup = "public cn.kuboard.model.KuboardResponse<java.lang.Integer>" +
		" cn.kuboard.auth.UserGroupController.createUserGroup(java.util.List<cn.kuboard.auth.model.KuboardUserGroupCreate>)"
	authGenericUpdateUserGroup = "public cn.kuboard.model.KuboardResponse<java.lang.Integer>" +
		" cn.kuboard.auth.UserGroupController.updateUserGroup(java.lang.String,cn.kuboard.auth.model.KuboardUserGroup)"
	authGenericCreateGroupRole = "public cn.kuboard.model.KuboardResponse<java.lang.Integer>" +
		" cn.kuboard.auth.GroupRoleController.createGroupRole(java.util.List<cn.kuboard.auth.model.KuboardGroupRoleCreate>)"
	authGenericCreateUserKeySecret = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.UserKeySecretController.createUserKeySecret(cn.kuboard.login.model.KuboardUserKeySecret)"
	authGenericUpdateUserKeySecret = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.UserKeySecretController.updateUserKeySecret(java.lang.String,cn.kuboard.login.model.KuboardUserKeySecret)"
	authGenericUpdateUserKeySecretStatus = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.UserKeySecretController.updateUserKeySecretStatus(java.lang.String,cn.kuboard.login.model.KuboardUserKeySecretStatus)"
	authGenericUpdateUserProfile = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.LoginController.updateUserProfile(cn.kuboard.auth.model.KuboardUser)"
	authGenericHelmCreateRepo = "public org.springframework.http.ResponseEntity<cn.kuboard.model.KuboardResponse<cn.kuboard.helm.market.model.HelmChartRepo>>" +
		" cn.kuboard.helm.market.controller.HelmMarketController.createRepo(cn.kuboard.helm.market.model.HelmCreateRepoRequest)"
	authGenericRejectPlan = "public java.util.Map<java.lang.String, java.lang.Object>" +
		" cn.kuboard.mcp.plan.ChangePlanController.rejectPlan(java.lang.String,cn.kuboard.mcp.plan.ChangePlanController$RejectRequest)"
	authGenericImportCluster = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.cluster.ClusterController.importCluster(cn.kuboard.cluster.model.KuboardCluster)"
	authGenericUpdateCluster = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.cluster.ClusterController.updateCluster(java.lang.String,cn.kuboard.cluster.model.KuboardCluster)"
	authGenericPingApiServer = "public cn.kuboard.model.KuboardResponse<java.util.Map<java.lang.String, java.lang.Object>>" +
		" cn.kuboard.cluster.ClusterController.pingApiServer(java.lang.String,cn.kuboard.cluster.model.KuboardCluster)"
)

// authCheckUserBody 校验 KuboardUser 请求体（Default + OnCreate 两组），
// 返回 (结局, Bean 校验违规字段)。
//
// 对齐原版参数绑定的两段式顺序：**先 Jackson 解析**（形状/枚举/日期非法 ⇒
// authBodyUnreadable ⇒ ProblemDetail "Failed to read request"，形态不动），
// **再 Bean 校验**（收集全部违规 ⇒ authBodyInvalid ⇒ 400 信封）。
//
// 本函数是 **Default + OnCreate 两组** 的口径，对应上游
// `UserController.createUser(@Validated({Default.class, OnCreate.class}) ...)`：
//   - metadata / spec / status：@NotNull（KuboardObject:9-15，Default 组）
//   - spec 缺失时 Java 侧保留构造默认实例 ⇒ OnCreate 组级联出 spec 的 4 条 @NotNull
//     （fullName/email/source/userExpiryDate，都带自定义 message）
//   - spec 显式 null ⇒ 只有 spec @NotNull 一条
//   - metadata/status 缺失用默认实例 ⇒ 不违规；显式 null 才违规
//
// ⚠️ 只标 `@Valid`（不带 groups）的端点**不能**用本函数 —— 见 authCheckUserBodyDefault。
func authCheckUserBody(body any) (authBodyCheck, []authValidField) {
	return authCheckUserBodyGroups(body, true)
}

// authCheckUserBodyDefault 只按 **Default 组** 校验 KuboardUser 请求体。
//
// 用于上游只标 `@Valid @RequestBody KuboardUser`（不带 groups）的端点 —— 典型是
// LoginController.updateUserProfile（LoginController.java:129）。关键事实：
// KuboardUserSpec 的 4 条 @NotNull 全在 KuboardUserValidationGroups.OnCreate 组
// （KuboardUserSpec.java:11-46），Default 组**不生效** ⇒ 缺 spec、`spec:{}` 都不算违规；
// 而 KuboardObject 的 metadata/spec/status 三条 @NotNull 属 Default 组 ⇒ 只有显式 null 违规。
//
// 实测背书（上游 30896 / 复刻 30893 同批探针）：`{}`、`{"__probe__":true}`、`{"spec":{}}`、
// `{"metadata":{}}` 一律 403「只能修改当前登录用户自己的个人信息」；`{"metadata":null}`、
// `{"spec":null}`、`{"status":null}` 才是 400「Invalid request content.」。
func authCheckUserBodyDefault(body any) (authBodyCheck, []authValidField) {
	return authCheckUserBodyGroups(body, false)
}

// authCheckUserBodyGroups 是两组的共同实现。
//
// specOnCreate 决定 KuboardUserSpec 的 4 条 @NotNull 是否参与校验：
// true = Default + OnCreate（createUser），false = 仅 Default（updateUserProfile）。
// Jackson 层与组的划分无关，两条路径共用。
func authCheckUserBodyGroups(body any, specOnCreate bool) (authBodyCheck, []authValidField) {
	if !authJSONObject(body) {
		// 空体 / 非法 JSON / 字面量 null / 非对象 ⇒ 原版 HttpMessageNotReadableException
		return authBodyUnreadable, nil
	}
	// ---- Jackson 层：形状 ----
	if authFieldShapeBad(body, "metadata", "spec", "status") {
		return authBodyUnreadable, nil
	}
	// ---- Jackson 层：值（缺失/null 留给 Bean 层）----
	if v, ok := authField(body, "spec", "source"); ok && v != nil {
		s, isStr := v.(string)
		if !isStr || (s != authSourceDAO && s != authSourceWebhook && s != authSourceOIDC) {
			return authBodyUnreadable, nil
		}
	}
	if v, ok := authField(body, "spec", "userExpiryDate"); ok && v != nil {
		if _, _, readable := authDateField(body, "spec", "userExpiryDate"); !readable {
			return authBodyUnreadable, nil
		}
	}
	// ---- Bean 层：按声明序收集违规（metadata → spec → status）----
	var errs []authValidField
	if authFieldNull(body, "metadata") {
		errs = append(errs, authValidField{
			obj: "kuboardUser", field: "metadata", kind: authValidNotNull,
			javaType: "cn.kuboard.model.KuboardMetadata", rejected: "null",
		})
	}
	switch {
	case authFieldNull(body, "spec"):
		errs = append(errs, authValidField{
			obj: "kuboardUser", field: "spec", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardUserSpec", rejected: "null",
		})
	case authFieldMissing(body, "spec"):
		// 缺键 ⇒ Jackson 保留构造默认实例 ⇒ Default 组只看 @NotNull（通过）；
		// 只有 OnCreate 组才级联出那 4 条 @NotNull
		if specOnCreate {
			errs = append(errs, authUserSpecNotNullFields()...)
		}
	default:
		if specOnCreate {
			errs = append(errs, authUserSpecViolations(body)...)
		}
	}
	if authFieldNull(body, "status") {
		errs = append(errs, authValidField{
			obj: "kuboardUser", field: "status", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardUserStatus", rejected: "null",
		})
	}
	if len(errs) > 0 {
		return authBodyInvalid, errs
	}
	return authBodyOK, nil
}

// authJSONObject 判断请求体是否是 JSON 对象（对象端点的 Jackson 前置条件）。
func authJSONObject(body any) bool {
	_, ok := body.(map[string]any)
	return ok
}

// authFieldShapeBad 判断「存在且非 null 但不是 JSON 对象」的字段：
// 原版 Jackson 绑定到对象类型必失败 ⇒ HttpMessageNotReadableException。
func authFieldShapeBad(body any, names ...string) bool {
	for _, n := range names {
		if v, ok := authField(body, n); ok && v != nil {
			if _, isObj := v.(map[string]any); !isObj {
				return true
			}
		}
	}
	return false
}

// authUserSpecNotNullFields 返回 spec 键缺失时默认实例级联出的 4 条 @NotNull
// （KuboardUserSpec 声明序：fullName, email, source, userExpiryDate；均带自定义 message）。
func authUserSpecNotNullFields() []authValidField {
	return []authValidField{
		{obj: "kuboardUser", field: "spec.fullName", kind: authValidNotNull,
			javaType: "java.lang.String", rejected: "null", msg: "fullName 不能为空"},
		{obj: "kuboardUser", field: "spec.email", kind: authValidNotNull,
			javaType: "java.lang.String", rejected: "null", msg: "email 不能为空"},
		{obj: "kuboardUser", field: "spec.source", kind: authValidNotNull,
			javaType: "cn.kuboard.security.KuboardAuthenticationReader$KuboardUserSourceEnum",
			rejected: "null", msg: "source 不能为空"},
		{obj: "kuboardUser", field: "spec.userExpiryDate", kind: authValidNotNull,
			javaType: "java.util.Date", rejected: "null", msg: "userExpiryDate 不能为空"},
	}
}

// authUserSpecViolations 收集 spec 对象里实际缺失/null 的受约束字段（声明序）。
func authUserSpecViolations(body any) []authValidField {
	var errs []authValidField
	for _, f := range authUserSpecNotNullFields() {
		leaf := f.field[len("spec."):]
		if authFieldMissing(body, "spec", leaf) || authFieldNull(body, "spec", leaf) {
			errs = append(errs, f)
		}
	}
	return errs
}

// authCheckGroupBody 校验 KuboardGroup 请求体（返回结局 + Bean 违规字段）。
//
// KuboardGroupSpec 没有约束；KuboardObject.metadata 没有 @Valid
// ⇒ metadata.name 为 null 也能通过校验（随后在 INSERT 时被数据库拒绝）。
// 违规只有 KuboardObject 的三条 @NotNull（显式 null 才触发）。
func authCheckGroupBody(body any) (authBodyCheck, []authValidField) {
	if !authJSONObject(body) {
		return authBodyUnreadable, nil
	}
	if authFieldShapeBad(body, "metadata", "spec", "status") {
		return authBodyUnreadable, nil
	}
	var errs []authValidField
	if authFieldNull(body, "metadata") {
		errs = append(errs, authValidField{
			obj: "kuboardGroup", field: "metadata", kind: authValidNotNull,
			javaType: "cn.kuboard.model.KuboardMetadata", rejected: "null",
		})
	}
	if authFieldNull(body, "spec") {
		errs = append(errs, authValidField{
			obj: "kuboardGroup", field: "spec", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardGroupSpec", rejected: "null",
		})
	}
	if authFieldNull(body, "status") {
		errs = append(errs, authValidField{
			obj: "kuboardGroup", field: "status", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardGroupStatus", rejected: "null",
		})
	}
	if len(errs) > 0 {
		return authBodyInvalid, errs
	}
	return authBodyOK, nil
}

// authCheckRoleBody 校验 KuboardRole 请求体（返回结局 + Bean 违规字段）。
//
// 先 Jackson（形状/枚举/verbs）再 Bean，违规按声明序
// （KuboardObject.metadata → KuboardRoleSpec.description/scopeType/rules → status）。
// 注意 rules 字段带默认值 new ArrayList<>()（KuboardRoleSpec:14）：
// **键缺失 ⇒ 默认实例非 null ⇒ 不违规**；显式 null 才是 @NotNull 违规。
func authCheckRoleBody(body any) (authBodyCheck, []authValidField) {
	if !authJSONObject(body) {
		return authBodyUnreadable, nil
	}
	if authFieldShapeBad(body, "metadata", "spec", "status") {
		return authBodyUnreadable, nil
	}
	// ---- Jackson 层：scopeType 枚举（缺失/null 留给 Bean 层）----
	if v, ok := authField(body, "spec", "scopeType"); ok && v != nil {
		st, isStr := v.(string)
		if !isStr || authScopeTypeOrder(st) > 2 {
			return authBodyUnreadable, nil
		}
	}
	// rules[].verbs 必须是合法动词枚举（对齐 KuboardRoleSpecRuleVerbEnum 的
	// @JsonCreator：常量 get/list/create/update/delete + 别名 apply/patch→update、
	// deletecollection→delete；非法值 Jackson 在反序列化阶段抛 ⇒ 400
	// Failed to read request）。rules 缺失/null 不在此拦（分别走默认实例与 Bean 层）。
	if v, ok := authField(body, "spec", "rules"); ok && v != nil {
		if !authRoleRulesVerbsValid(body) {
			return authBodyUnreadable, nil
		}
	}
	// ---- Bean 层 ----
	var errs []authValidField
	if authFieldNull(body, "metadata") {
		errs = append(errs, authValidField{
			obj: "kuboardRole", field: "metadata", kind: authValidNotNull,
			javaType: "cn.kuboard.model.KuboardMetadata", rejected: "null",
		})
	}
	switch {
	case authFieldMissing(body, "spec"):
		// spec 键缺失 ⇒ 默认 KuboardRoleSpec 实例：description/scopeType 为 null、
		// rules 是默认 ArrayList ⇒ 只出 description 与 scopeType 两条（声明序）
		errs = append(errs,
			authValidField{obj: "kuboardRole", field: "spec.description", kind: authValidNotNull,
				javaType: "java.lang.String", rejected: "null"},
			authValidField{obj: "kuboardRole", field: "spec.scopeType", kind: authValidNotNull,
				javaType: "cn.kuboard.auth.model.KuboardAuthScopeTypeEnum", rejected: "null"})
	case authFieldNull(body, "spec"):
		errs = append(errs, authValidField{
			obj: "kuboardRole", field: "spec", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardRoleSpec", rejected: "null",
		})
	default:
		if authFieldMissing(body, "spec", "description") || authFieldNull(body, "spec", "description") {
			errs = append(errs, authValidField{
				obj: "kuboardRole", field: "spec.description", kind: authValidNotNull,
				javaType: "java.lang.String", rejected: "null",
			})
		}
		if authFieldMissing(body, "spec", "scopeType") || authFieldNull(body, "spec", "scopeType") {
			errs = append(errs, authValidField{
				obj: "kuboardRole", field: "spec.scopeType", kind: authValidNotNull,
				javaType: "cn.kuboard.auth.model.KuboardAuthScopeTypeEnum", rejected: "null",
			})
		}
		// rules 键缺失走默认 ArrayList（不违规）；显式 null 才违规
		if authFieldNull(body, "spec", "rules") {
			errs = append(errs, authValidField{
				obj: "kuboardRole", field: "spec.rules", kind: authValidNotNull,
				javaType: "java.util.List", rejected: "null",
			})
		}
	}
	if authFieldNull(body, "status") {
		errs = append(errs, authValidField{
			obj: "kuboardRole", field: "status", kind: authValidNotNull,
			javaType: "cn.kuboard.model.KuboardStatus", rejected: "null",
		})
	}
	if len(errs) > 0 {
		return authBodyInvalid, errs
	}
	return authBodyOK, nil
}

// authRoleRulesVerbsValid 校验 spec.rules[] 里出现的每个 verbs 元素都是
// KuboardRoleSpecRuleVerbEnum 接受的取值。
func authRoleRulesVerbsValid(body any) bool {
	raw, ok := authField(body, "spec", "rules")
	if !ok {
		return true // 缺失由前面的必填校验处理
	}
	list, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		rule, ok := item.(map[string]any)
		if !ok {
			return false
		}
		verbs, has := rule["verbs"]
		if !has || verbs == nil {
			continue // null 交给 authBuildRoleRules 丢弃（对齐 getRuleStr）
		}
		vl, ok := verbs.([]any)
		if !ok {
			return false
		}
		for _, v := range vl {
			s, ok := v.(string)
			if !ok {
				return false
			}
			switch s {
			case "get", "list", "create", "update", "delete",
				"apply", "patch", "deletecollection": // @JsonCreator 别名
			default:
				return false
			}
		}
	}
	return true
}

// authCheckUserGroupBody 校验 KuboardUserGroup 请求体（PUT user-group）。
//
// KuboardUserGroup 的 @NotNull 字段（KuboardUserGroup:9-35 声明序）：
// id / kbUserSource / kbUserId / kbGroupId / status / createTime / updateTime /
// expiryDate / username / groupName / userStatus / groupStatus（12 条，扁平字段）。
// 先 Jackson（形状/枚举/日期）再 Bean，违规按声明序收集。
func authCheckUserGroupBody(body any) (authBodyCheck, []authValidField) {
	if !authJSONObject(body) {
		return authBodyUnreadable, nil
	}
	// ---- Jackson 层：枚举与日期（缺失/null 留给 Bean 层）----
	if v, ok := authField(body, "kbUserSource"); ok && v != nil {
		s, isStr := v.(string)
		if !isStr || (s != authSourceDAO && s != authSourceWebhook && s != authSourceOIDC) {
			return authBodyUnreadable, nil
		}
	}
	if v, ok := authField(body, "status"); ok && v != nil {
		s, isStr := v.(string)
		if !isStr || (s != authStatusEnabled && s != authStatusDisabled) {
			return authBodyUnreadable, nil
		}
	}
	for _, f := range []string{"createTime", "updateTime", "expiryDate"} {
		if v, ok := authField(body, f); ok && v != nil {
			if _, _, readable := authDateField(body, f); !readable {
				return authBodyUnreadable, nil
			}
		}
	}
	// ---- Bean 层：12 条 @NotNull（声明序）----
	required := []struct {
		field    string
		javaType string
	}{
		{"id", "java.lang.String"},
		{"kbUserSource", "cn.kuboard.security.KuboardAuthenticationReader$KuboardUserSourceEnum"},
		{"kbUserId", "java.lang.String"},
		{"kbGroupId", "java.lang.String"},
		{"status", "cn.kuboard.auth.model.KuboardUserGroupStatusEnum"},
		{"createTime", "java.util.Date"},
		{"updateTime", "java.util.Date"},
		{"expiryDate", "java.util.Date"},
		{"username", "java.lang.String"},
		{"groupName", "java.lang.String"},
		{"userStatus", "cn.kuboard.auth.model.KuboardUserStatusEnum"},
		{"groupStatus", "cn.kuboard.auth.model.KuboardGroupStatusEnum"},
	}
	var errs []authValidField
	for _, f := range required {
		if authFieldMissing(body, f.field) || authFieldNull(body, f.field) {
			errs = append(errs, authValidField{
				obj: "kuboardUserGroup", field: f.field, kind: authValidNotNull,
				javaType: f.javaType, rejected: "null",
			})
		}
	}
	if len(errs) > 0 {
		return authBodyInvalid, errs
	}
	return authBodyOK, nil
}

// authListField 是数组体元素上一个 @NotNull 字段的重建要素。
type authListField struct {
	name     string
	javaType string
}

// authCheckCreateListBody 校验「数组体 + 每个元素必填字段」的请求体
// （返回结局 + 元素级违规，field 形如 "[0].userId"）。
//
// ⚠️ 实测（spring-webmvc 6.2.17 + HV 8.0.3）：@Valid 作用在 List 参数上时
// SpringValidatorAdapter 对 List 根对象校验**不级联元素**（count=0），原版到不了
// MethodArgumentNotValidException；本仓对元素缺字段返回 400 是**加严**行为，
// 信封 message 按 Spring 的容器元素路径形态重建（记档差异，见交付报告）。
// 体不是数组 ⇒ Jackson 反序列化失败 ⇒ authBodyUnreadable。
func authCheckCreateListBody(body any, obj string, required []authListField) (authBodyCheck, []authValidField) {
	arr, ok := body.([]any)
	if !ok {
		return authBodyUnreadable, nil
	}
	var errs []authValidField
	for i, item := range arr {
		for _, f := range required {
			if authFieldMissing(item, f.name) || authFieldNull(item, f.name) {
				errs = append(errs, authValidField{
					obj: obj, field: "[" + strconv.Itoa(i) + "]." + f.name,
					kind: authValidNotNull, javaType: f.javaType, rejected: "null",
				})
			}
		}
	}
	if len(errs) > 0 {
		return authBodyInvalid, errs
	}
	return authBodyOK, nil
}

// ---------------------------------------------------------------------------
// 查询参数解析（对齐 Spring 的类型转换与约束校验）
// ---------------------------------------------------------------------------

// authQueryPresent 判断查询参数是否存在且非空。
func authQueryPresent(c *app.RequestContext, name string) bool {
	values := c.Request.URI().QueryArgs().Peek(name)
	return len(values) > 0 && string(values) != ""
}

// authQueryString 取查询参数值。
func authQueryString(c *app.RequestContext, name string) string {
	return string(c.Request.URI().QueryArgs().Peek(name))
}

// authParseEnumParam 解析枚举查询参数。
//
// 非法值 ⇒ 400 ProblemDetail "Failed to convert 'x' with value: 'y'"。
func authParseEnumParam(c *app.RequestContext, name string, allowed []string) (string, bool) {
	if !authQueryPresent(c, name) {
		return "", true
	}
	value := authQueryString(c, name)
	if slices.Contains(allowed, value) {
		return value, true
	}
	problem.Write(c, http.StatusBadRequest, "Bad Request",
		"Failed to convert '"+name+"' with value: '"+value+"'")
	return "", false
}

// authParseDateParam 解析日期查询参数。
//
// 原版格式：yyyy-MM-dd'T'HH:mm:ss.SSSXXX。
func authParseDateParam(c *app.RequestContext, name string) (*time.Time, bool) {
	if !authQueryPresent(c, name) {
		return nil, true
	}
	value := authQueryString(c, name)
	t, err := time.Parse(authDateLayout, value)
	if err != nil {
		problem.Write(c, http.StatusBadRequest, "Bad Request",
			"Failed to convert '"+name+"' with value: '"+value+"'")
		return nil, false
	}
	return &t, true
}

// authParsePaging 解析分页参数并校验 @Min/@Max 约束。
//
// 约束失败 ⇒ 400 KuboardResponse（Spring 的 ConstraintViolationException 文案）。
func authParsePaging(c *app.RequestContext, method string) (int, int, bool) {
	num, size := 1, 10
	if authQueryPresent(c, "pageNum") {
		v, err := strconv.Atoi(authQueryString(c, "pageNum"))
		if err != nil {
			problem.Write(c, http.StatusBadRequest, "Bad Request",
				"Failed to convert 'pageNum' with value: '"+authQueryString(c, "pageNum")+"'")
			return 0, 0, false
		}
		if v < 1 {
			response.Fail(c, http.StatusBadRequest,
				method+".pageNum: must be greater than or equal to 1")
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
		if v < 1 {
			response.Fail(c, http.StatusBadRequest,
				method+".pageSize: must be greater than or equal to 1")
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

// ---------------------------------------------------------------------------
// uid 生成（对齐原版 KbUid.generateShortUid：SnowFlake + base36）
// ---------------------------------------------------------------------------

const (
	authUidEpoch    = 1480166465631
	authUidCharList = "0123456789abcdefghijklmnopqrstuvwxyz"
)

var (
	authUidMu   sync.Mutex
	authUidLast int64 = -1
	authUidSeq  int64
)

// authNextUid 生成一个新的短 uid。
func authNextUid() string {
	authUidMu.Lock()
	defer authUidMu.Unlock()

	now := max(time.Now().UnixMilli(), authUidLast)
	if now == authUidLast {
		authUidSeq = (authUidSeq + 1) & 0xFFF
		if authUidSeq == 0 {
			for now <= authUidLast {
				now = time.Now().UnixMilli()
			}
		}
	} else {
		authUidSeq = 0
	}
	authUidLast = now

	id := ((now - authUidEpoch) << 22) | (1 << 17) | (1 << 12) | authUidSeq
	return authEncodeBase36(id)
}

// authEncodeBase36 把正整数编码成 base36 字符串。
func authEncodeBase36(num int64) string {
	if num == 0 {
		return "0"
	}
	var sb []byte
	for num > 0 {
		sb = append([]byte{authUidCharList[num%36]}, sb...)
		num /= 36
	}
	return string(sb)
}

// ---------------------------------------------------------------------------
// DTO 构造
// ---------------------------------------------------------------------------

// authPutStr 写入可空字符串字段（null ⇒ 不出现，对齐 Jackson NON_NULL）。
func authPutStr(m *orderedmap.Map, key string, v *string) {
	if v == nil {
		return
	}
	m.Put(key, *v)
}

// authPutTime 写入可空时间字段。
func authPutTime(m *orderedmap.Map, key string, v *time.Time) {
	if v == nil {
		return
	}
	m.Put(key, response.FormatTime(authDBTime(*v)))
}

// authDBTime 把数据库读出的时间按「库里的墙钟时间」重新解释为 Asia/Shanghai。
//
// MySQL 驱动在没有 serverTimezone 参数时按 UTC 解析 DATE/DATETIME，
// 而库里存的是 Asia/Shanghai 的墙钟时间 ⇒ 需要重新解释时区，
// 否则日期列会整体偏 8 小时（原版是 00:00:00，复刻会变成 08:00:00）。
func authDBTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(),
		t.Nanosecond(), response.Location)
}

// authDBTimeParam 把查询参数里的时间转成数据库里的墙钟时间字符串。
//
// 直接传 time.Time 会被驱动按连接时区换算，偏 8 小时；
// 这里直接传墙钟字符串，绕开驱动时区，与原版 JDBC 的行为一致。
func authDBTimeParam(t time.Time) string {
	return t.In(response.Location).Format("2006-01-02 15:04:05.000")
}

// authPutDateTimeNoMillis 按原版 KbDateFormat.formatDateTime 的格式写入时间。
//
// 格式：yyyy-MM-dd'T'HH:mm:ssXXX（**没有毫秒**）。
func authPutDateTimeNoMillis(m *orderedmap.Map, key string, v *time.Time) {
	if v == nil {
		return
	}
	m.Put(key, authDBTime(*v).In(response.Location).Format("2006-01-02T15:04:05Z07:00"))
}

// authMetadataOut 构造 KuboardMetadata。
//
// 字段顺序 = KuboardMetadata 的声明顺序。
func authMetadataOut(name *string, uid string, resourceVersion int64,
	createTime, updateTime *time.Time) *orderedmap.Map {

	meta := orderedmap.New()
	authPutStr(meta, "name", name)
	meta.Put("uid", uid)
	meta.Put("resourceVersion", resourceVersion)
	authPutTime(meta, "createTime", createTime)
	authPutTime(meta, "updateTime", updateTime)
	return meta
}

// authUserOut 构造 KuboardUser（对齐 UserService.populateUser）。
func (s *Services) authUserOut(u *db.TableUser) *orderedmap.Map {
	meta := authMetadataOut(u.Username, u.ID, u.ResourceVer, &u.CreateTime, &u.UpdateTime)

	source := authSourceDAO
	if u.Source == authSourceOIDC {
		source = authSourceOIDC
	}

	spec := orderedmap.New()
	authPutStr(spec, "fullName", u.FullName)
	authPutStr(spec, "email", u.Email)
	spec.Put("password", "******")
	spec.Put("source", source)
	authPutTime(spec, "userExpiryDate", u.UserExpiryDate)
	authPutStr(spec, "terminalTheme", u.TerminalTheme)

	status := orderedmap.New()
	status.Put("status", u.Status)
	authPutTime(status, "passwordExpiryDate", u.PasswordExpiryDate)
	status.Put("passwordTryCount", u.PasswordTryCount)
	status.Put("accountLocked", s.authAccountLocked(u, time.Now()))
	authPutTime(status, "passwordTryTime", u.PasswordTryTime)
	authPutTime(status, "lastLoginTime", authNormalizeLastLoginTime(u.LastLoginTime))
	authPutStr(status, "lastLoginIp", u.LastLoginIP)
	status.Put("mfaEnabled", u.MFASecret != nil)
	authPutDateTimeNoMillis(status, "mfaBoundAt", u.MFABoundAt)
	status.Put("mfaRecoveryCodesRemaining", authCountMfaCodes(u.MFARecoveryCodes))
	status.Put("mfaEmergencyCodesRemaining", authCountMfaCodes(u.MFAEmergencyCodes))
	// 原版 UserStatus 还带 accessState / accessStateDetail（前端用户列表的状态列靠它）。
	state, detail := s.authAccessStateOf(u, time.Now())
	status.Put("accessState", state)
	if detail != nil {
		status.Put("accessStateDetail", detail)
	}

	out := orderedmap.New()
	out.Put("metadata", meta)
	out.Put("spec", spec)
	out.Put("status", status)
	out.Put("kind", "User")
	out.Put("apiVersion", "auth.kuboard.cn/v4")
	return out
}

// authNormalizeLastLoginTime 对齐原版 UserService.normalizeLastLoginTime。
func authNormalizeLastLoginTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	if t.UnixMilli() < authMinValidLoginTimeMs {
		return nil
	}
	return t
}

// authCountMfaCodes 统计 MFA 恢复码/紧急码的剩余数量。
//
// 对齐原版：以 "[" 开头 ⇒ 去掉首尾括号后按逗号计数；空内容 ⇒ 0。
func authCountMfaCodes(raw *string) int32 {
	if raw == nil {
		return 0
	}
	codes := *raw
	if !strings.HasPrefix(codes, "[") {
		return 0
	}
	inner := strings.TrimSpace(codes[1:])
	if len(inner) > 0 && inner[len(inner)-1] == ']' {
		inner = inner[:len(inner)-1]
	}
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return 0
	}
	return int32(strings.Count(inner, ",") + 1)
}

// authAccountLocked 对齐原版 UserEntity.accountLocked()。
func (s *Services) authAccountLocked(u *db.TableUser, now time.Time) bool {
	policy := s.Conf.LoadConfigLogin().PasswordPolicy
	lockCount := 0
	if u.PasswordLockCount != nil {
		lockCount = *u.PasswordLockCount
	}
	locked := lockCount >= policy.MaxPasswordRetryCount
	if u.PasswordLockTime != nil {
		locked = locked && u.PasswordLockTime.After(now.Add(-policy.LockWindow()))
	}
	return locked
}

// authAccessStateScanLimit 是「仅看不可用」扫描的候选行上限（用户量级小，够用）。
const authAccessStateScanLimit = 5000

// authAccessStateMatches 判断该行是否命中请求的 accessState。
//
// 「unavailable」= 当前**无法登录**的账号：被禁用 / 账号已过期 / 口令已过期 / 被锁定
// （原版 i18n：Show only accounts that cannot sign in now
//
//	(disabled / expired / password expired / locked)）。
//
// 其余取值按 accessState 精确匹配（locked / expired / passwordExpired / enabled）。
func authAccessStateMatches(u *db.TableUser, state, want string) bool {
	if want == "" {
		return true
	}
	if want == "unavailable" {
		if u.Status == authStatusDisabled {
			return true
		}
		return state != "enabled"
	}
	return state == want
}

// authAccessStateOf 对齐原版 status.accessState / status.accessStateDetail。
//
// 优先级（2026-12-08 在 30896 用真实账号实测）：
//
//	locked（password_lock_count ≥ 上限且在锁定窗口内）
//	  > expired（user_expiry_date 已过）
//	  > passwordExpired（password_expiry_date 已过）
//	  > enabled
//
// detail 只在非 enabled 时出现，键序与原版 JSON 一致：
//   - locked: lockUntil / failedAttempts / maxAttempts
//   - expired: expiredAt
//   - passwordExpired: passwordExpiredAt
func (s *Services) authAccessStateOf(u *db.TableUser, now time.Time) (string, *orderedmap.Map) {
	policy := s.Conf.LoadConfigLogin().PasswordPolicy
	if s.authAccountLocked(u, now) {
		detail := orderedmap.New()
		if u.PasswordLockTime != nil {
			until := authDBTime(*u.PasswordLockTime).Add(policy.LockWindow())
			detail.Put("lockUntil", response.FormatTime(until))
		}
		failed := 0
		if u.PasswordLockCount != nil {
			failed = *u.PasswordLockCount
		}
		detail.Put("failedAttempts", failed)
		detail.Put("maxAttempts", int32(policy.MaxPasswordRetryCount))
		return "locked", detail
	}
	if u.UserExpiryDate != nil && authDBTime(*u.UserExpiryDate).Before(now) {
		detail := orderedmap.New()
		detail.Put("expiredAt", response.FormatTime(authDBTime(*u.UserExpiryDate)))
		return "expired", detail
	}
	if u.PasswordExpiryDate != nil && authDBTime(*u.PasswordExpiryDate).Before(now) {
		detail := orderedmap.New()
		detail.Put("passwordExpiredAt", response.FormatTime(authDBTime(*u.PasswordExpiryDate)))
		return "passwordExpired", detail
	}
	return "enabled", nil
}

// authGroupOut 构造 KuboardGroup。
func authGroupOut(g *db.TableGroup) *orderedmap.Map {
	meta := authMetadataOut(&g.Name, g.ID, g.ResourceVer, &g.CreateTime, &g.UpdateTime)

	spec := orderedmap.New()
	spec.Put("description", g.Description)

	status := orderedmap.New()
	status.Put("status", g.Status)

	out := orderedmap.New()
	out.Put("metadata", meta)
	out.Put("spec", spec)
	out.Put("status", status)
	out.Put("kind", "Group")
	out.Put("apiVersion", "auth.kuboard.cn/v4")
	return out
}

// authRoleOut 构造 KuboardRole。
func authRoleOut(r *db.TableRole) *orderedmap.Map {
	meta := authMetadataOut(&r.Name, r.ID, r.ResourceVer, &r.CreateTime, &r.UpdateTime)

	spec := orderedmap.New()
	spec.Put("description", r.Description)
	spec.Put("scopeType", r.ScopeType)
	if rules := authParseRoleRules(r.Rules); rules != nil {
		spec.Put("rules", rules)
	}

	status := orderedmap.New()
	status.Put("status", "success")

	out := orderedmap.New()
	out.Put("metadata", meta)
	out.Put("spec", spec)
	out.Put("status", status)
	out.Put("kind", "Role")
	out.Put("apiVersion", "auth.kuboard.cn/v4")
	return out
}

// authParseRoleRules 解析 kb_u_role.role_rules（JSON 文本）里的 rules 数组。
func authParseRoleRules(raw string) []any {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var wrapper struct {
		Rules []map[string]any `json:"rules"`
	}
	if err := jsonUnmarshal([]byte(raw), &wrapper); err != nil {
		return nil
	}
	if wrapper.Rules == nil {
		return nil
	}
	out := make([]any, 0, len(wrapper.Rules))
	for _, rule := range wrapper.Rules {
		item := orderedmap.New()
		if v, ok := rule["apiGroup"]; ok {
			item.Put("apiGroup", v)
		}
		if v, ok := rule["resource"]; ok {
			item.Put("resource", v)
		}
		if v, ok := rule["verbs"]; ok {
			item.Put("verbs", v)
		}
		out = append(out, item)
	}
	return out
}

// authPageOut 构造 KuboardPage。
func authPageOut(list any, pageNum, pageSize, total int64) *response.Page {
	return &response.Page{List: list, PageNum: pageNum, PageSize: pageSize, Total: total}
}

// ---------------------------------------------------------------------------
// UserController
// ---------------------------------------------------------------------------

// listUser 实现 GET /api/auth.kuboard.cn/v4/users。
func (s *Services) listUser(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.UserControllerListUserReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := authParsePaging(c, "listUser")
	if !ok {
		return
	}
	source, ok := authParseEnumParam(c, "source",
		[]string{authSourceDAO, authSourceWebhook, authSourceOIDC})
	if !ok {
		return
	}
	if source == "" {
		source = authSourceDAO
	}
	status, ok := authParseEnumParam(c, "status",
		[]string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}
	startTime, ok := authParseDateParam(c, "startTime")
	if !ok {
		return
	}
	endTime, ok := authParseDateParam(c, "endTime")
	if !ok {
		return
	}

	if source == authSourceWebhook {
		// ISSUE-005：webhook 用户列表 = webhook.list(...) 分页 + 本地影子行合并
		//（对齐原 UserService.listUser webhook 分支）。
		// 原版经 webhook.list 内部判定：未开启 ⇒ 空页（pageNum/pageSize/total 全 0）。
		name := ""
		if authQueryPresent(c, "name") {
			name = authQueryString(c, "name")
		}
		page, st, msg := s.webhookList(int64(pageNum), int64(pageSize), name)
		if st != 0 {
			response.Fail(c, st, msg)
			return
		}

		usernames := make([]string, 0, len(page.List))
		for _, d := range page.List {
			usernames = append(usernames, d.Username)
		}
		localByUsername := map[string]db.TableUser{}
		if len(usernames) > 0 {
			var locals []db.TableUser
			if err := s.DB.Where("username IN ? AND source = ?", usernames, authSourceWebhook).
				Find(&locals).Error; err == nil {
				for _, u := range locals {
					localByUsername[derefStr(u.Username)] = u
				}
			}
		}

		// excludeGroup：只排除 kb_user_source=webhook 的绑定对应的影子行（按 username）
		excluded := map[string]bool{}
		if authQueryPresent(c, "excludeGroup") {
			var uids []string
			_ = s.DB.Model(&db.TableUserGroup{}).
				Where("kb_group_id = ?", authQueryString(c, "excludeGroup")).
				Pluck("kb_user_id", &uids).Error
			if len(uids) > 0 {
				var locals []db.TableUser
				_ = s.DB.Where("id IN ? AND source = ?", uids, authSourceWebhook).Find(&locals).Error
				for _, u := range locals {
					excluded[derefStr(u.Username)] = true
				}
			}
		}

		list := make([]any, 0, len(page.List))
		for i := range page.List {
			details := &page.List[i]
			if excluded[details.Username] {
				continue
			}
			list = append(list, s.authWebhookListUserOut(details, localByUsername[details.Username]))
		}
		response.OK(c, authPageOut(list, page.PageNum, page.PageSize, page.Total))
		return
	}

	q := s.DB.Model(&db.TableUser{})
	if source == authSourceOIDC {
		q = q.Where("source = ?", authSourceOIDC)
	} else {
		q = q.Where("source = ?", authSourceDAO)
	}
	if authQueryPresent(c, "uid") {
		q = q.Where("id = ?", authQueryString(c, "uid"))
	}
	if authQueryPresent(c, "excludeGroup") {
		var userIDs []string
		_ = s.DB.Model(&db.TableUserGroup{}).
			Where("kb_group_id = ?", authQueryString(c, "excludeGroup")).
			Pluck("kb_user_id", &userIDs).Error
		if len(userIDs) > 0 {
			q = q.Where("id NOT IN ?", userIDs)
		}
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if authQueryPresent(c, "name") {
		q = q.Where("username LIKE ?", "%"+authQueryString(c, "name")+"%")
	}
	if startTime != nil {
		q = q.Where("create_time >= ?", authDBTimeParam(*startTime))
	}
	if endTime != nil {
		q = q.Where("create_time <= ?", authDBTimeParam(*endTime))
	}

	// 「仅看不可用」（原版 accessState=unavailable，原版实现在服务端）：
	// accessState 是**逐行算出来**的（authAccessStateOf：locked > expired > passwordExpired > enabled），
	// 不是 DB 列 ⇒ 取出候选行后在 Go 里过滤 + 分页（用户量级小，可接受）。
	if accessState := authQueryString(c, "accessState"); accessState != "" {
		var candidates []db.TableUser
		if err := listSortOrder(q, authQueryString(c, "sortBy"), authQueryString(c, "sortOrder"),
			"id", usersListSortableColumns).
			Limit(authAccessStateScanLimit).Find(&candidates).Error; err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询用户失败")
			return
		}
		now := time.Now()
		filtered := make([]db.TableUser, 0, len(candidates))
		for i := range candidates {
			state, _ := s.authAccessStateOf(&candidates[i], now)
			if authAccessStateMatches(&candidates[i], state, accessState) {
				filtered = append(filtered, candidates[i])
			}
		}
		total := int64(len(filtered))
		start := (pageNum - 1) * pageSize
		start = min(start, len(filtered))
		end := start + pageSize
		end = min(end, len(filtered))
		list := make([]any, 0, end-start)
		for i := start; i < end; i++ {
			list = append(list, s.authUserOut(&filtered[i]))
		}
		response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
		return
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}

	var rows []db.TableUser
	if err := listSortOrder(q, authQueryString(c, "sortBy"), authQueryString(c, "sortOrder"),
		"id", usersListSortableColumns).
		Offset((pageNum - 1) * pageSize).Limit(pageSize).
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}

	list := make([]any, 0, len(rows))
	for i := range rows {
		list = append(list, s.authUserOut(&rows[i]))
	}
	response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
}

// getUserByUid 实现 GET /api/auth.kuboard.cn/v4/users/{uid}。
func (s *Services) getUserByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerGetUserByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	source, ok := authParseEnumParam(c, "source",
		[]string{authSourceDAO, authSourceWebhook, authSourceOIDC})
	if !ok {
		return
	}
	if source == "" {
		source = authSourceDAO
	}

	if source == authSourceWebhook {
		response.OK(c, s.authWebhookUserOut(r.UID))
		return
	}

	var user db.TableUser
	if err := s.DB.Where("id = ?", r.UID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusNotFound, "auth.kuboard.cn/v4/User/"+r.UID+" is not found.")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}
	response.OK(c, s.authUserOut(&user))
}

// authWebhookUserOut 构造 webhook 来源的用户详情（对齐原 UserService.findUserByUid
// 的 webhook 分支）：
//
//	uid 直查 → 未命中 ⇒ username=uid + source=webhook 回退（命中后 uid = 影子行 id）
//	username 解析（本地行 username 优先，否则原始 uid）
//	webhook.findByUsername(username)：成功 ⇒ spec 取详情 + status.externalGroups；
//	失败 ⇒ warn + 回落本地行数据
func (s *Services) authWebhookUserOut(uid string) *orderedmap.Map {
	var user db.TableUser
	found := s.DB.Where("id = ?", uid).First(&user).Error == nil
	if !found {
		if s.DB.Where("username = ? AND source = ?", uid, authSourceWebhook).
			First(&user).Error == nil {
			uid = user.ID // 对齐原版：回退命中后 uid = 影子行 id
		}
	}

	username := uid
	if user.Username != nil && *user.Username != "" {
		username = *user.Username
	}

	fullName, email := "", ""
	var externalGroups []string
	if wu, st, _ := s.webhookFindByUsername(username); st == 0 && wu != nil {
		if wu.FullName != nil {
			fullName = *wu.FullName
		}
		if wu.Email != nil {
			email = *wu.Email
		}
		externalGroups = wu.Groups
	} else if user.ID != "" {
		logx.Warn("webhook.findByUsername failed for username=" + username + ", falling back to DB data")
		fullName = derefStr(user.FullName)
		email = derefStr(user.Email)
	}

	meta := orderedmap.New()
	meta.Put("name", username)
	meta.Put("uid", uid)

	// spec 字段序 = KuboardUserSpec 声明序（fullName, email, password, source；
	// 原版 NON_NULL ⇒ 空值省略）
	spec := orderedmap.New()
	if fullName != "" {
		spec.Put("fullName", fullName)
	}
	if email != "" {
		spec.Put("email", email)
	}
	spec.Put("password", "******")
	spec.Put("source", authSourceWebhook)

	// status 字段序 = KuboardUserStatus 声明序（superclass status 字段不设置 ⇒ 省略）
	status := orderedmap.New()
	if externalGroups != nil {
		status.Put("externalGroups", externalGroups)
	}
	status.Put("passwordTryCount", 0)
	status.Put("accountLocked", false)
	status.Put("mfaEnabled", user.MFASecret != nil)
	authPutDateTimeNoMillis(status, "mfaBoundAt", user.MFABoundAt)
	status.Put("mfaRecoveryCodesRemaining", authCountMfaCodes(user.MFARecoveryCodes))
	status.Put("mfaEmergencyCodesRemaining", authCountMfaCodes(user.MFAEmergencyCodes))

	out := orderedmap.New()
	out.Put("metadata", meta)
	out.Put("spec", spec)
	out.Put("status", status)
	out.Put("kind", "User")
	out.Put("apiVersion", "auth.kuboard.cn/v4")
	return out
}

// authWebhookListUserOut 构造 webhook 用户列表行（对齐 UserService.listUser webhook
// 分支的行构造：metadata.createTime = webhook createTime；uid = 本地影子行 id 或
// username；本地行存在 ⇒ 补 mfa/登录/状态字段）。
func (s *Services) authWebhookListUserOut(details *webhookUser, existing db.TableUser) *orderedmap.Map {
	hasLocal := existing.ID != ""

	meta := orderedmap.New()
	authPutStr(meta, "name", &details.Username)
	meta.Put("uid", details.Username)
	if hasLocal {
		meta.Put("uid", existing.ID)
	}
	if t := webhookParseTime(details.CreateTime); t != nil {
		authPutTime(meta, "createTime", t)
	}

	spec := orderedmap.New()
	authPutStr(spec, "fullName", details.FullName)
	authPutStr(spec, "email", details.Email)
	spec.Put("password", "******")
	spec.Put("source", authSourceWebhook)

	// 字段序 = KuboardUserStatus 声明序（superclass status 在前）；
	// passwordTryCount/accountLocked/mfaEnabled/两个 Remaining 是 primitive ⇒ 常驻
	status := orderedmap.New()
	if hasLocal {
		status.Put("status", existing.Status)
	}
	if details.Groups != nil {
		status.Put("externalGroups", details.Groups)
	}
	if hasLocal {
		authPutTime(status, "passwordExpiryDate", existing.PasswordExpiryDate)
	}
	tryCount := 0
	if hasLocal {
		tryCount = existing.PasswordTryCount
	}
	status.Put("passwordTryCount", tryCount)
	locked := false
	if hasLocal {
		locked = s.authAccountLocked(&existing, time.Now())
	}
	status.Put("accountLocked", locked)
	if hasLocal {
		authPutTime(status, "passwordTryTime", existing.PasswordTryTime)
		status.Put("lastLoginTime", authNormalizeLastLoginTime(existing.LastLoginTime))
	}
	// lastLoginIp：orig webhook 列表分支不设置 ⇒ NON_NULL 省略
	status.Put("mfaEnabled", hasLocal && existing.MFASecret != nil)
	if hasLocal {
		authPutDateTimeNoMillis(status, "mfaBoundAt", existing.MFABoundAt)
	}
	var recovery, emergency int32
	if hasLocal {
		recovery = authCountMfaCodes(existing.MFARecoveryCodes)
		emergency = authCountMfaCodes(existing.MFAEmergencyCodes)
	}
	status.Put("mfaRecoveryCodesRemaining", recovery)
	status.Put("mfaEmergencyCodesRemaining", emergency)

	out := orderedmap.New()
	out.Put("metadata", meta)
	out.Put("spec", spec)
	out.Put("status", status)
	out.Put("kind", "User")
	out.Put("apiVersion", "auth.kuboard.cn/v4")
	return out
}

// createUser 实现 POST /api/auth.kuboard.cn/v4/users。
func (s *Services) createUser(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerCreateUserReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := authCheckUserBody(body)
	if !authWriteBodyCheck(c, check, authGenericCreateUser, 0, fields) {
		return
	}
	if r.Spec == nil {
		// 防御分支：raw 校验已过而 typed spec 仍为 null（原版 spec @NotNull ⇒ 信封）
		authValidationFail(c, authGenericCreateUser, 0, []authValidField{{
			obj: "kuboardUser", field: "spec", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardUserSpec", rejected: "null",
		}})
		return
	}

	password := "Kuboard123"
	if strings.TrimSpace(r.Spec.Password) != "" {
		decoded, err := base64.StdEncoding.DecodeString(r.Spec.Password)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "密码必须是 Base64 编码")
			return
		}
		password = string(decoded)
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "密码加密失败")
		return
	}

	// 原版 UserService.createUser：username = metadata.name。
	// metadata.name 缺失/null ⇒ username 为 null ⇒ MyBatis-Plus（NOT_NULL 策略）
	// 让该列不进 INSERT ⇒ MySQL 落 NULL（kb_u_user.username 可空）⇒ 插入成功。
	// ⚠️ 不能落空串：username 上有唯一索引（username, source）⇒ 第二个无名用户
	// 会撞 409，而原版是 200（ISSUE-074 实测）。
	var username *string
	if v, ok := authStringField(body, "metadata", "name"); ok {
		username = &v
	}
	user := db.TableUser{
		ID:                 authNextUid(),
		Username:           username,
		FullName:           strPtr(r.Spec.FullName),
		Email:              strPtr(r.Spec.Email),
		Password:           strPtr(string(hashed)),
		Status:             authStatusEnabled,
		PasswordExpiryDate: new(s.authPasswordExpiry()),
		UserExpiryDate:     new(authParseDateOrZero(r.Spec.UserExpiryDate)),
	}

	if err := s.DB.Create(&user).Error; err != nil {
		if authIsDuplicateKey(err) {
			// 原版 KbDataAccessUtil.insert：实体有 getName() 且 name 非 null ⇒
			// "<实体类名> <name> AlreadyExist"；**否则**（UserEntity 没有 getName，
			// 它只有 getUsername）⇒ "<实体类名>AlreadyExist"（**中间无空格**）。
			response.Fail(c, http.StatusConflict, "UserEntityAlreadyExist")
			return
		}
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	response.OK(c, user.ID)
}

// updateUser 实现 PUT /api/auth.kuboard.cn/v4/users/{uid}。
func (s *Services) updateUser(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerUpdateUserReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	// 上游 UserController.updateUser 是 `@Valid @RequestBody KuboardUser`
	// （UserController.java:116）—— **不带 groups** ⇒ 只用 Default 组；
	// KuboardUserSpec 的 4 条 @NotNull 全在 OnCreate 组 ⇒ Default 组**不生效**
	// ⇒ 缺 spec / spec 为空对象 / 未知键都不算违规，请求要进方法体再撞
	// KbAssert.MetadataUid（400「请求路径中的 uid 与请求报文体中的 .metadata.uid
	// 字段不匹配」）。
	//
	// ⚠️ 这里**不能**用 authCheckUserBody（那是 Default + OnCreate 两组，对应上游
	// createUser 的 @Validated({Default, OnCreate})）—— 那是 ISSUE-121 第 3 条的后半段
	// 真缺陷：复刻端把 `{"spec":{}}` / `{}` 提前打成 400 ProblemDetail
	// 「Invalid request content.」，而原版是进方法体后的 400 信封文案。
	// 实测（2026-12-14，原版 :30895 vs 复刻 :30893，uid 取不存在的 00000009999）：
	//   {"spec":{}} / {} ⇒ 原版「请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配」
	//                    复刻「Invalid request content.」（修复前）
	//   {"metadata":null} ⇒ 两侧同为「Invalid request content.」（Default 组违规，无差异）
	check, fields := authCheckUserBodyDefault(body)
	if !authWriteBodyCheck(c, check, authGenericUpdateUser, 1, fields) {
		return
	}

	uid := ""
	version := int64(0)
	versionPresent := false
	if r.Metadata != nil {
		uid = r.Metadata.UID
		version = r.Metadata.ResourceVersion
	}
	if v, present := authField(body, "metadata", "resourceVersion"); present && v != nil {
		versionPresent = true
		if f, ok := v.(float64); ok {
			version = int64(f)
		}
	}
	if uid != r.UID {
		// 原版：Controller 里先做 KbAssert.MetadataUid（400），再做乐观锁。
		response.Fail(c, http.StatusBadRequest,
			"请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配")
		return
	}
	if !versionPresent {
		// 原版：metadata.resourceVersion 为 null ⇒ MyBatis-Plus 的乐观锁在取
		// longValue() 时抛 NullPointerException（500）。
		response.Fail(c, http.StatusInternalServerError, authMsgNullResourceVersion)
		return
	}

	// 原版：MyBatis-Plus 的 updateById 只写「非 null」的字段
	// ⇒ 请求体里没带的列保持原值，不被空串覆盖。
	updates := map[string]any{"update_time": time.Now()}
	if v, ok := authStringField(body, "spec", "fullName"); ok {
		updates["full_name"] = v
	}
	if v, ok := authStringField(body, "spec", "email"); ok {
		updates["email"] = v
	}
	if v, ok := authStringField(body, "spec", "terminalTheme"); ok {
		updates["terminal_theme"] = v
	}
	// 原版：系统内置用户（uid 以 000000 开头）不允许改状态与有效期。
	if !strings.HasPrefix(r.UID, "000000") {
		if v, ok := authStringField(body, "status", "status"); ok {
			updates["status"] = v
		}
		if v, present, readable := authDateField(body, "spec", "userExpiryDate"); present && readable {
			updates["user_expiry_date"] = v
		}
	}

	res := s.authVersionedUpdate(&db.TableUser{}, r.UID, version, versionPresent, updates)
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	response.OK(c, "success")
}

// deleteUserByUid 实现 DELETE /api/auth.kuboard.cn/v4/users。
// ISSUE-079（事务回滚）+ ISSUE-080（物理删除）说明（2026-11-29 第十一轮盘点）：
//
// 原版这批删除方法都带 @Transactional ⇒ 方法内任何异常 ⇒ 全部写操作回滚。
// 原版用 MyBatis-Plus 的 deleteByIds / deleteByMap，而相关实体
// （UserEntity / GroupEntity / RoleEntity / UserGroupEntity / GroupRoleEntity）
// 都没有 @TableLogic ⇒ MyBatis-Plus 生成的是**物理 DELETE**，行直接消失。
//
// 复刻此前两处都不对：
//
//   - 无事务边界 ⇒ 「先删关联行、再删主行」中途失败会留下半截副作用；
//   - 用 GORM 软删（deleted=1）⇒ 行还在，仍占唯一键 ⇒ 删除后同名重建报
//     409（实测：原版 DELETE 角色后同名重建 200，复刻 409）。
//
// 现在统一：Unscoped() 物理删除 + txRun() 事务包裹。

func (s *Services) deleteUserByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerDeleteUserByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if slices.ContainsFunc(r.UID, authIsSystemObject) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}
	count := 0
	err := s.txRun(func(tx *gorm.DB) error {
		if len(r.UID) == 0 {
			return nil
		}
		// 批量子句：原为逐个 uid 各 1 条 DELETE，同事务内顺序无关 ⇒ 合并为 IN ?。
		// kb_u_user_group：原版 userGroupMapper.deleteByMap ⇒ 物理 DELETE
		if err := tx.Unscoped().Where("kb_user_id IN ?", r.UID).
			Delete(&db.TableUserGroup{}).Error; err != nil {
			return err
		}
		// kb_u_key_secret 没有 deleted 列 ⇒ 普通 Delete 即物理删除
		if err := tx.Where("kb_user_id IN ?", r.UID).
			Delete(&db.TableUserKeySecret{}).Error; err != nil {
			return err
		}
		res := tx.Unscoped().Where("id IN ?", r.UID).Delete(&db.TableUser{})
		if res.Error != nil {
			return res.Error
		}
		count = int(res.RowsAffected)
		return nil
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	response.OK(c, count)
}

// unlockUser 实现 POST /api/auth.kuboard.cn/v4/users/{uid}/unlock。
func (s *Services) unlockUser(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerUnlockReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	res := s.DB.Model(&db.TableUser{}).Where("id = ?", r.UID).Updates(map[string]any{
		"password_try_count":  0,
		"password_lock_count": 0,
		"update_time":         time.Now(),
	})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusNotFound, " 用户 ID "+r.UID+" 未找到，解锁失败")
		return
	}
	logx.Warn("管理员解锁账号", "target", r.UID, "operator", operatorID(ctx))
	response.OK(c, "User account is unlocked")
}

// operatorID 取当前操作者 ID（未认证返回空串）；仅用于安全日志。
func operatorID(ctx context.Context) string {
	if u := pkauth.FromContext(ctx); u != nil {
		return u.ID
	}
	return ""
}

// resetUserPassword 实现 POST /api/auth.kuboard.cn/v4/users/{uid}/reset-password。
func (s *Services) resetUserPassword(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerResetUserPasswordReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte("Kuboard123"), bcrypt.DefaultCost)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "密码加密失败")
		return
	}
	res := s.DB.Model(&db.TableUser{}).Where("id = ?", r.UID).Updates(map[string]any{
		"password":             string(hashed),
		"password_try_count":   0,
		"password_try_time":    nil,
		"password_expiry_date": s.authPasswordExpiry(),
		"update_time":          time.Now(),
	})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusNotFound, " 用户 ID "+r.UID+" 未找到，重置密码失败")
		return
	}
	// 管理员敏感操作：记录操作者与目标（**不打新口令**）。
	logx.Warn("管理员重置他人密码", "target", r.UID, "operator", operatorID(ctx))
	response.OK(c, "Password is reset to Kuboard123")
}

// resetMfa 实现 POST /api/auth.kuboard.cn/v4/users/{uid}/reset-mfa。
func (s *Services) resetMfa(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerResetMfaReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// 空体：原版 Jackson @RequestBody 读不到内容 ⇒ HttpMessageNotReadableException ⇒
	// 400 ProblemDetail "Failed to read request"（先于 @Valid 校验）。
	if len(bytes.TrimSpace(c.Request.Body())) == 0 {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	body := authRawBody(c)
	// ---- @Valid AdminResetMfaRequest：reason @NotEmpty @Size(max=500)、issueRecoveryCodes @NotNull ----
	// 任一失败 ⇒ MethodArgumentNotValidException ⇒ 400 + KuboardResponse 信封
	// （Spring 校验 message），不进 Controller 主体（原版 AdminResetMfaRequest.java:12-16）。
	errs := make([]authValidField, 0, 2)
	reason, reasonIsStr := authStringField(body, "reason")
	// reason：缺失 / null / 空串 / 非字符串 ⇒ @NotEmpty 失败
	//（非字符串原版走 Jackson 反序列化失败面，此处按 @NotEmpty 兜底并保留原值，记档差异）
	if !reasonIsStr || reason == "" {
		errs = append(errs, authValidField{
			obj: "adminResetMfaRequest", field: "reason", kind: authValidNotEmpty,
			javaType: "java.lang.String", rejected: authValidRejected(body, "reason"),
		})
	} else if loginExtraUTF16Len(reason) > 500 {
		// @Size(max=500) 按 **Java char（UTF-16 码元）** 计数：Go 的 len() 是字节，
		// 250 汉字（750 字节）会被误拒；emoji 按码元对折（1 个 emoji = 2 码元）。
		// 原版业务层的 reason.length()>500 永远到不了——@Size 先拦（不可达，故不再写）。
		errs = append(errs, authValidField{
			obj: "adminResetMfaRequest", field: "reason", kind: authValidSize,
			javaType: "java.lang.String", rejected: authValidRejected(body, "reason"),
			sizeMin: 0, sizeMax: 500,
		})
	}
	// issueRecoveryCodes：缺失 / null ⇒ @NotNull 失败
	if authFieldMissing(body, "issueRecoveryCodes") || authFieldNull(body, "issueRecoveryCodes") {
		errs = append(errs, authValidField{
			obj: "adminResetMfaRequest", field: "issueRecoveryCodes", kind: authValidNotNull,
			javaType: "java.lang.Boolean", rejected: authValidRejected(body, "issueRecoveryCodes"),
		})
	}
	if len(errs) > 0 {
		// 请求体是第 1 个参数（uid 是第 0 个）⇒ argument [1]
		authValidationFail(c, authGenericResetMfa, 1, errs)
		return
	}
	// Bean 校验通过后走业务判定（MfaEnrollmentService.adminResetMfa）：
	// 空白串（如 "   "）能过 @NotEmpty ⇒ 业务 trim 判空 ⇒ KuboardResponse 400
	//（原版 KuboardException(BAD_REQUEST, "重置原因不能为空")，不是 ProblemDetail）。
	if strings.TrimSpace(reason) == "" {
		response.Fail(c, http.StatusBadRequest, "重置原因不能为空")
		return
	}

	var user db.TableUser
	if err := s.DB.Where("id = ?", r.UID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusNotFound, "用户 ID "+r.UID+" 未找到")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}

	res := s.DB.Model(&db.TableUser{}).Where("id = ?", r.UID).Updates(map[string]any{
		"mfa_secret":         nil,
		"mfa_bound_at":       nil,
		"mfa_recovery_codes": nil,
	})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusNotFound, "用户 ID "+r.UID+" 未找到")
		return
	}

	codes := []string{}
	if r.IssueRecoveryCodes {
		codes = authGenerateEmergencyCodes()
		_ = s.DB.Model(&db.TableUser{}).Where("id = ?", r.UID).
			Update("mfa_emergency_codes", authHashMfaCodes(codes)).Error
	}
	result := orderedmap.New()
	// 原版 AdminResetMfaResult 的 emergencyCodes 是 List（NON_NULL）：
	// issueRecoveryCodes=false 时该键**省略**，只有 int 基本类型的
	// emergencyCodesCount（=0）出现（AdminResetMfaResult.java:13-16）。
	if r.IssueRecoveryCodes {
		result.Put("emergencyCodes", codes)
	}
	result.Put("emergencyCodesCount", len(codes))

	// 原版 MfaEnrollmentService.adminResetMfa 在返回前自写一条 kb_audit_event
	// （MfaEnrollmentService.java:258-285 的 writeAuditEvent 调用点 :227）：
	// instance 带 uid/reason/issueRecoveryCodes/emergencyCodesCount 明细。
	detail := "Admin reset MFA for uid=" + r.UID + ", reason='" + reason +
		"', issueRecoveryCodes=" + strconv.FormatBool(r.IssueRecoveryCodes) +
		", emergencyCodesCount=" + strconv.Itoa(len(codes))
	s.auditWriteMfaEvent(ctx, "auth.kuboard.cn", "users", "create", detail)
	response.OK(c, result)
}

// prebindOidcUser 实现 POST /api/auth.kuboard.cn/v4/users/prebind-oidc。
func (s *Services) prebindOidcUser(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerPrebindOidcUserReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	body := authRawBody(c)
	// @Valid KuboardOidcPrebindRequest：email @NotBlank @Size(max=180) @Email。
	// 缺失/null/空白 ⇒ handleMethodArgumentNotValid ⇒ 400 信封（NotBlank 违规）。
	// 注：空白串（如 "  "）原版还会并列一条 @Email 违规，但其 arguments 含
	// Pattern$Flag 数组的 JVM identity hash（实测每次运行都变），无法逐字重建
	// ⇒ 只渲染 NotBlank 一条（记档差异）。@Email 格式错（非空白）本仓不在此拦
	// （既有行为），记档。
	blankField := authValidField{
		obj: "kuboardOidcPrebindRequest", field: "email", kind: authValidNotBlank,
		javaType: "java.lang.String",
	}
	v, exists := authField(body, "email")
	if !exists || v == nil {
		blankField.rejected = "null"
		authValidationFail(c, authGenericPrebindOidcUser, 0, []authValidField{blankField})
		return
	}
	email, isStr := v.(string)
	if !isStr {
		// 非字符串形状（对象/数组）⇒ Jackson 绑定失败 ⇒ Failed to read request
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	if strings.TrimSpace(email) == "" {
		blankField.rejected = email
		authValidationFail(c, authGenericPrebindOidcUser, 0, []authValidField{blankField})
		return
	}
	// @Email：非空白但格式非法 ⇒ 400 信封 + 单条 Email 违规（探针 ProbeEmail：
	// codes/arguments/default message 逐字，见 fieldError 的 Email 分支）。
	// Spring 校验在参数绑定阶段先于控制器主体 ⇒ 必须在 OIDC 策略判断之前拦。
	// 空白串仍只渲染 NotBlank（原版会并列 @Email 但 arguments 含 identity hash，
	// 051 记档差异保持不变）。
	if !authEmailValid(email) {
		authValidationFail(c, authGenericPrebindOidcUser, 0, []authValidField{{
			obj: "kuboardOidcPrebindRequest", field: "email", kind: authValidEmail,
			javaType: "java.lang.String", rejected: email,
		}})
		return
	}

	// 上游 OidcUserPrebindService.prebind 的**语句顺序**：normalizeEmail 在前，
	// OIDC 策略判断在后 ⇒ email 形态非法时先报 EMAIL_INVALID（实测坐实：
	// 上游 a@b ⇒ "EMAIL_INVALID: email 格式不正确"，不是 OIDC_NOT_ENABLED）。
	normalized := strings.ToLower(strings.TrimSpace(email))
	if !authOidcPrebindEmailRe.MatchString(normalized) {
		response.Fail(c, http.StatusBadRequest, "EMAIL_INVALID: email 格式不正确")
		return
	}

	policy := s.Conf.LoadConfigLogin()
	if !policy.EnableOidc {
		response.Fail(c, http.StatusBadRequest, "OIDC_NOT_ENABLED: OIDC 未启用，请在系统配置中开启")
		return
	}
	if !policy.OidcTrustEmail {
		response.Fail(c, http.StatusBadRequest,
			"OIDC_TRUST_EMAIL_REQUIRED: OIDC 预绑定要求 trustEmail=true，请在系统配置中开启")
		return
	}

	// 上游按 **email 单独**查（不限 source）⇒ 命中非 oidc 来源的行 ⇒ 409 冲突。
	var user db.TableUser
	err := s.DB.Where("email = ?", normalized).First(&user).Error
	if err == nil {
		if user.Source != authSourceOIDC {
			response.Fail(c, http.StatusConflict, fmt.Sprintf(
				"USER_EMAIL_EXISTS: email【%s】已被 source=%s 的用户占用（uid=%s）",
				normalized, user.Source, user.ID))
			return
		}
		// 幂等命中（同 email 的 oidc 占位行）⇒ 上游 backfillFullName：
		// fullName 非空且与现值不同才写库。
		if r.FullName != "" && (user.FullName == nil || *user.FullName != r.FullName) {
			_ = s.DB.Model(&db.TableUser{}).Where("id = ?", user.ID).Updates(map[string]any{
				"full_name": r.FullName, "update_time": time.Now(),
			}).Error
			user.FullName = strPtr(r.FullName)
		}
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		user = db.TableUser{
			ID: authNextUid(),
			// 上游占位行 **username = NULL**（KuboardOidcPrebindRequest 的语义：
			// 「提前建占位行，用户首次 OIDC 登录后按 email 合并到本行」）。
			// ⚠️ 不能拿 email 当 username：上游 OidcUserProvisioningService 的
			// pickEmailMergeTarget **只认 username 为空的 oidc 行**（占位行首选）
			// ⇒ username 非空 ⇒ 首次登录匹配不上 ⇒ 预绑定承诺的
			// 「用户组绑定无缝生效」不成立。
			Username: nil,
			FullName: strPtr(r.FullName),
			Email:    strPtr(normalized),
			Source:   authSourceOIDC,
			Status:   authStatusEnabled,
		}
		if err := s.DB.Create(&user).Error; err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
	} else {
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}
	response.OK(c, s.authUserOut(&user))
}

// ---------------------------------------------------------------------------
// GroupController
// ---------------------------------------------------------------------------

// listGroup 实现 GET /api/auth.kuboard.cn/v4/group。
func (s *Services) listGroup(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.GroupControllerListGroupReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := authParsePaging(c, "listGroup")
	if !ok {
		return
	}
	status, ok := authParseEnumParam(c, "status",
		[]string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}
	startTime, ok := authParseDateParam(c, "startTime")
	if !ok {
		return
	}
	endTime, ok := authParseDateParam(c, "endTime")
	if !ok {
		return
	}

	q := s.DB.Model(&db.TableGroup{})
	if authQueryPresent(c, "uid") {
		q = q.Where("id = ?", authQueryString(c, "uid"))
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if authQueryPresent(c, "name") {
		q = q.Where("name LIKE ?", "%"+authQueryString(c, "name")+"%")
	}
	if startTime != nil {
		q = q.Where("create_time >= ?", authDBTimeParam(*startTime))
	}
	if endTime != nil {
		q = q.Where("create_time <= ?", authDBTimeParam(*endTime))
	}
	if authQueryPresent(c, "excludeUser") {
		var groupIDs []string
		_ = s.DB.Model(&db.TableUserGroup{}).
			Where("kb_user_id = ?", authQueryString(c, "excludeUser")).
			Pluck("kb_group_id", &groupIDs).Error
		if len(groupIDs) > 0 {
			q = q.Where("id NOT IN ?", groupIDs)
		}
	}
	if authQueryPresent(c, "excludeRole") {
		var groupIDs []string
		_ = s.DB.Model(&db.TableGroupRole{}).
			Where("kb_role_id = ?", authQueryString(c, "excludeRole")).
			Pluck("kb_group_id", &groupIDs).Error
		if len(groupIDs) > 0 {
			q = q.Where("id NOT IN ?", groupIDs)
		}
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组失败")
		return
	}
	var rows []db.TableGroup
	if err := listSortOrder(q, authQueryString(c, "sortBy"), authQueryString(c, "sortOrder"),
		"id", groupsListSortableColumns).
		Offset((pageNum - 1) * pageSize).Limit(pageSize).
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组失败")
		return
	}
	list := make([]any, 0, len(rows))
	for i := range rows {
		list = append(list, authGroupOut(&rows[i]))
	}
	response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
}

// getGroupByUid 实现 GET /api/auth.kuboard.cn/v4/group/{uid}。
func (s *Services) getGroupByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.GroupControllerGetGroupByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	var group db.TableGroup
	if err := s.DB.Where("id = ?", r.UID).First(&group).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusNotFound, "auth.kuboard.cn/v4/Group/"+r.UID+" is not found.")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询用户组失败")
		return
	}
	response.OK(c, authGroupOut(&group))
}

// createGroup 实现 POST /api/auth.kuboard.cn/v4/group。
func (s *Services) createGroup(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.GroupControllerCreateGroupReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := authCheckGroupBody(body)
	if !authWriteBodyCheck(c, check, authGenericCreateGroup, 0, fields) {
		return
	}

	name := ""
	namePresent := false
	if v, ok := authField(body, "metadata", "name"); ok && v != nil {
		namePresent = true
		if str, ok := v.(string); ok {
			name = str
		}
	}
	description := ""
	descriptionPresent := false
	if v, ok := authField(body, "spec", "description"); ok && v != nil {
		descriptionPresent = true
		if str, ok := v.(string); ok {
			description = str
		}
	}

	group := db.TableGroup{
		ID:          authNextUid(),
		Name:        name,
		Description: description,
		Status:      authStatusEnabled,
	}

	// 原版：metadata.name / spec.description 为 null 时，MyBatis-Plus 的 INSERT
	// **不包含这两列** ⇒ MySQL 因「NOT NULL 且无默认值」报错 1364（500）。
	cols := []string{"id"}
	values := []any{group.ID}
	if namePresent {
		cols = append(cols, "name")
		values = append(values, name)
	}
	if descriptionPresent {
		cols = append(cols, "description")
		values = append(values, description)
	}
	cols = append(cols, "status", "resource_version")
	values = append(values, group.Status, 0)

	placeholders := make([]string, len(cols))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	err := s.DB.Exec("INSERT INTO kb_u_group ("+strings.Join(cols, ", ")+") VALUES ("+
		strings.Join(placeholders, ", ")+")", values...).Error
	if err != nil {
		if authIsDuplicateKey(err) {
			response.Fail(c, http.StatusConflict, "GroupEntity "+name+" AlreadyExist")
			return
		}
		// 原版：MyBatis-Plus 把数据库异常原样抛出（500）。
		response.Fail(c, http.StatusInternalServerError,
			authMybatisInsertMessage(err, "kb_u_group",
				authGroupInsertFields(namePresent, descriptionPresent)))
		return
	}
	response.OK(c, group.ID)
}

// updateGroup 实现 PUT /api/auth.kuboard.cn/v4/group/{uid}。
func (s *Services) updateGroup(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.GroupControllerUpdateGroupReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := authCheckGroupBody(body)
	if !authWriteBodyCheck(c, check, authGenericUpdateGroup, 1, fields) {
		return
	}

	uid := ""
	version := int64(0)
	versionPresent := false
	if r.Metadata != nil {
		uid = r.Metadata.UID
		version = r.Metadata.ResourceVersion
	}
	if v, present := authField(body, "metadata", "resourceVersion"); present && v != nil {
		versionPresent = true
		if f, ok := v.(float64); ok {
			version = int64(f)
		}
	}
	if uid != r.UID {
		// 原版：Controller 里先做 KbAssert.MetadataUid（400），再做乐观锁。
		response.Fail(c, http.StatusBadRequest,
			"请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配")
		return
	}
	if !versionPresent {
		// 原版：metadata.resourceVersion 为 null ⇒ MyBatis-Plus 的乐观锁在取
		// longValue() 时抛 NullPointerException（500）。
		response.Fail(c, http.StatusInternalServerError, authMsgNullResourceVersion)
		return
	}
	if authIsSystemObject(uid) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}

	// 原版：只写「非 null」的字段（未带的列保持原值）。
	updates := map[string]any{"update_time": time.Now()}
	if v, ok := authStringField(body, "spec", "description"); ok {
		updates["description"] = v
	}
	if v, ok := authStringField(body, "status", "status"); ok {
		updates["status"] = v
	}

	// 上游 GroupService.updateGroup 更新后逐用户驱逐该组下的用户
	// （GroupService.java:206-208）⇒ 这里照抄。
	affected := s.authAffectedGroupUsers(r.UID)
	res := s.authVersionedUpdate(&db.TableGroup{}, r.UID, version, versionPresent, updates)
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	s.authEvictUsers(affected)
	response.OK(c, "success")
}

// deleteGroupByUid 实现 DELETE /api/auth.kuboard.cn/v4/group。
// ISSUE-079（事务回滚）+ ISSUE-080（物理删除）说明（2026-11-29 第十一轮盘点）：
//
// 原版这批删除方法都带 @Transactional ⇒ 方法内任何异常 ⇒ 全部写操作回滚。
// 原版用 MyBatis-Plus 的 deleteByIds / deleteByMap，而相关实体
// （UserEntity / GroupEntity / RoleEntity / UserGroupEntity / GroupRoleEntity）
// 都没有 @TableLogic ⇒ MyBatis-Plus 生成的是**物理 DELETE**，行直接消失。
//
// 复刻此前两处都不对：
//
//   - 无事务边界 ⇒ 「先删关联行、再删主行」中途失败会留下半截副作用；
//   - 用 GORM 软删（deleted=1）⇒ 行还在，仍占唯一键 ⇒ 删除后同名重建报
//     409（实测：原版 DELETE 角色后同名重建 200，复刻 409）。
//
// 现在统一：Unscoped() 物理删除 + txRun() 事务包裹。

func (s *Services) deleteGroupByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.GroupControllerDeleteGroupByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if slices.ContainsFunc(r.UID, authIsSystemObject) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}
	// 上游 GroupService.deleteGroup 先收集该组下的用户、再删关联行与主行、
	// 最后逐用户驱逐（GroupService.java:187-192）⇒ 删除**前**收集。
	affected := s.authAffectedGroupUsers(r.UID...)
	count := 0
	err := s.txRun(func(tx *gorm.DB) error {
		if len(r.UID) == 0 {
			return nil
		}
		// 批量 IN 删除（原为逐个 uid 各一条 DELETE）。
		if err := tx.Unscoped().Where("kb_group_id IN ?", r.UID).
			Delete(&db.TableUserGroup{}).Error; err != nil {
			return err
		}
		if err := tx.Unscoped().Where("kb_group_id IN ?", r.UID).
			Delete(&db.TableGroupRole{}).Error; err != nil {
			return err
		}
		res := tx.Unscoped().Where("id IN ?", r.UID).Delete(&db.TableGroup{})
		if res.Error != nil {
			return res.Error
		}
		count = int(res.RowsAffected)
		return nil
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 上游：删除成功后逐用户驱逐该组下的用户（GroupService.java:192）。
	s.authEvictUsers(affected)
	response.OK(c, count)
}

// ---------------------------------------------------------------------------
// RoleController
// ---------------------------------------------------------------------------

// listRole 实现 GET /api/auth.kuboard.cn/v4/role。
func (s *Services) listRole(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.RoleControllerListRoleReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := authParsePaging(c, "listRole")
	if !ok {
		return
	}
	scopeType, ok := authParseEnumParam(c, "scopeType",
		[]string{"kuboard", "cluster", "namespace"})
	if !ok {
		return
	}
	startTime, ok := authParseDateParam(c, "startTime")
	if !ok {
		return
	}
	endTime, ok := authParseDateParam(c, "endTime")
	if !ok {
		return
	}

	q := s.DB.Model(&db.TableRole{})
	if authQueryPresent(c, "uid") {
		q = q.Where("id = ?", authQueryString(c, "uid"))
	}
	if authQueryPresent(c, "name") {
		q = q.Where("name LIKE ?", "%"+authQueryString(c, "name")+"%")
	}
	if scopeType != "" {
		q = q.Where("scope_type = ?", scopeType)
	}
	if authQueryPresent(c, "excludeGroup") {
		var roleIDs []string
		_ = s.DB.Model(&db.TableGroupRole{}).
			Where("kb_group_id = ?", authQueryString(c, "excludeGroup")).
			Pluck("kb_role_id", &roleIDs).Error
		if len(roleIDs) > 0 {
			q = q.Where("id NOT IN ?", roleIDs)
		}
	}
	if startTime != nil {
		q = q.Where("create_time >= ?", authDBTimeParam(*startTime))
	}
	if endTime != nil {
		q = q.Where("create_time <= ?", authDBTimeParam(*endTime))
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询角色失败")
		return
	}
	// 对齐原 RoleService.java:128-130（配合 cn/kuboard/utils/KbListSort.java:23-34）：
	//   sortBy 命中白名单 ⇒ ORDER BY <列> ASC|DESC, id ASC
	//   sortBy 未命中（含空 / 非法值）⇒ ORDER BY name ASC, id ASC
	q = applyRoleListSort(q, authQueryString(c, "sortBy"), authQueryString(c, "sortOrder"))
	var rows []db.TableRole
	if err := q.Offset((pageNum - 1) * pageSize).Limit(pageSize).
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询角色失败")
		return
	}
	list := make([]any, 0, len(rows))
	for i := range rows {
		list = append(list, authRoleOut(&rows[i]))
	}
	response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
}

// roleListSortableColumns 对齐原 RoleService.ROLE_LIST_SORTABLE_COLUMNS
// （cn/kuboard/auth/RoleService.java:46-48）：参数名 → 真实列名。
var roleListSortableColumns = map[string]string{
	"name":        "name",
	"description": "description",
	"scopeType":   "scope_type",
	"createTime":  "create_time",
	"updateTime":  "update_time",
}

// applyRoleListSort 对齐原 KbListSort.apply + RoleService 的默认排序。
//
// 上游口径（cn/kuboard/auth/RoleService.java:128-130）：
//
//	sortBy 命中白名单 ⇒ ORDER BY <列> [ASC|DESC], id ASC
//	sortBy 未命中/为空 ⇒ ORDER BY name ASC, id ASC
//
// 方向只有 sortOrder == "desc"（忽略大小写、去首尾空格）才是降序，其余
// （含缺省）都是升序（cn/kuboard/utils/KbListSort.java:19-21）。
// 列名只取自上面的固定白名单 ⇒ 不存在注入面。
func applyRoleListSort(q *gorm.DB, sortBy, sortOrder string) *gorm.DB {
	col, ok := roleListSortColumn(sortBy)
	if !ok {
		return q.Order("name ASC").Order("id ASC")
	}
	if roleListSortDesc(sortOrder) {
		return q.Order(col + " DESC").Order("id ASC")
	}
	return q.Order(col + " ASC").Order("id ASC")
}

// roleListSortColumn 解析 sortBy ⇒ 真实列名。
//
// 对齐原 KbListSort.resolveColumn（cn/kuboard/utils/KbListSort.java:10-17）：
// sortBy 去首尾空格后查白名单，查不到（含空串）⇒ 未命中。
func roleListSortColumn(sortBy string) (string, bool) {
	col, ok := roleListSortableColumns[strings.TrimSpace(sortBy)]
	return col, ok
}

// roleListSortDesc 判断是否降序。
//
// 对齐原 KbListSort.isDescending（cn/kuboard/utils/KbListSort.java:19-21）：
// 只有 sortOrder == "desc"（忽略大小写、去首尾空格）才是降序。
func roleListSortDesc(sortOrder string) bool {
	return strings.EqualFold(strings.TrimSpace(sortOrder), "desc")
}

// getRoleByUid 实现 GET /api/auth.kuboard.cn/v4/role/{uid}。
func (s *Services) getRoleByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.RoleControllerGetRoleByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	var role db.TableRole
	if err := s.DB.Where("id = ?", r.UID).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusNotFound, "auth.kuboard.cn/v4/Role/"+r.UID+" is not found.")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询角色失败")
		return
	}
	response.OK(c, authRoleOut(&role))
}

// createRole 实现 POST /api/auth.kuboard.cn/v4/role。
func (s *Services) createRole(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.RoleControllerCreateRoleReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := authCheckRoleBody(body)
	if !authWriteBodyCheck(c, check, authGenericCreateRole, 0, fields) {
		return
	}
	if r.Spec == nil || r.Metadata == nil {
		// 防御分支：typed 字段为 null 而 raw 校验已过 ⇒ 按原版 @NotNull 渲染信封
		// （声明序 metadata → spec）
		var nilFields []authValidField
		if r.Metadata == nil {
			nilFields = append(nilFields, authValidField{
				obj: "kuboardRole", field: "metadata", kind: authValidNotNull,
				javaType: "cn.kuboard.model.KuboardMetadata", rejected: "null",
			})
		}
		if r.Spec == nil {
			nilFields = append(nilFields, authValidField{
				obj: "kuboardRole", field: "spec", kind: authValidNotNull,
				javaType: "cn.kuboard.auth.model.KuboardRoleSpec", rejected: "null",
			})
		}
		authValidationFail(c, authGenericCreateRole, 0, nilFields)
		return
	}

	// 原版 MyBatis-Plus 的 insert 策略是 NOT_NULL：**null 字段整列不进 INSERT**。
	// metadata.name 缺失/null ⇒ name 列缺席 ⇒ MySQL 因「NOT NULL 且无默认值」
	// 报 1364 ⇒ 原版把该异常原样抛出（500 + MyBatis 报文，ISSUE-074 实测）。
	name, namePresent := authStringField(body, "metadata", "name")
	description, descriptionPresent := authStringField(body, "spec", "description")
	scopeType, scopeTypePresent := authStringField(body, "spec", "scopeType")
	// rules 由原版 RoleService.getRuleStr 推导 ⇒ 恒非 null ⇒ 列恒在。
	rules := authBuildRoleRules(r.Spec.Rules)

	roleID := authNextUid()
	cols := []string{"id"}
	values := []any{roleID}
	if namePresent {
		cols = append(cols, "name")
		values = append(values, name)
	}
	if descriptionPresent {
		cols = append(cols, "description")
		values = append(values, description)
	}
	if scopeTypePresent {
		cols = append(cols, "scope_type")
		values = append(values, scopeType)
	}
	cols = append(cols, "role_rules", "resource_version")
	values = append(values, rules, 0)

	placeholders := make([]string, len(cols))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	err := s.DB.Exec("INSERT INTO kb_u_role ("+strings.Join(cols, ", ")+") VALUES ("+
		strings.Join(placeholders, ", ")+")", values...).Error
	if err != nil {
		if authIsDuplicateKey(err) {
			response.Fail(c, http.StatusConflict, "RoleEntity "+name+" AlreadyExist")
			return
		}
		// 原版：MyBatis-Plus 把数据库异常原样抛出（500）。
		response.Fail(c, http.StatusInternalServerError,
			authMybatisInsertMessage(err, "kb_u_role",
				authRoleInsertFields(namePresent, descriptionPresent, scopeTypePresent)))
		return
	}
	response.OK(c, roleID)
}

// updateRole 实现 PUT /api/auth.kuboard.cn/v4/role/{uid}。
func (s *Services) updateRole(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.RoleControllerUpdateRoleReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := authCheckRoleBody(body)
	if !authWriteBodyCheck(c, check, authGenericUpdateRole, 1, fields) {
		return
	}

	uid := ""
	version := int64(0)
	versionPresent := false
	if r.Metadata != nil {
		uid = r.Metadata.UID
		version = r.Metadata.ResourceVersion
	}
	if v, present := authField(body, "metadata", "resourceVersion"); present && v != nil {
		versionPresent = true
		if f, ok := v.(float64); ok {
			version = int64(f)
		}
	}
	if uid != r.UID {
		// 原版：Controller 里先做 KbAssert.MetadataUid（400），再做乐观锁。
		response.Fail(c, http.StatusBadRequest,
			"请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配")
		return
	}
	if !versionPresent {
		// 原版：metadata.resourceVersion 为 null ⇒ MyBatis-Plus 的乐观锁在取
		// longValue() 时抛 NullPointerException（500）。
		response.Fail(c, http.StatusInternalServerError, authMsgNullResourceVersion)
		return
	}
	if authIsSystemObject(uid) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}
	if r.Spec == nil {
		// 防御分支：原版 spec @NotNull ⇒ 信封
		authValidationFail(c, authGenericUpdateRole, 1, []authValidField{{
			obj: "kuboardRole", field: "spec", kind: authValidNotNull,
			javaType: "cn.kuboard.auth.model.KuboardRoleSpec", rejected: "null",
		}})
		return
	}

	// 原版：只写「非 null」的字段；rules 由 spec.rules 推导，恒非 null。
	// ⚠ map 的键是**列名**（GORM Updates(map)）⇒ 必须是 role_rules 而不是 rules
	// （上游 v4.3.7.1 已把 kb_u_role.rules 改名 role_rules，见 ISSUE-118）。
	updates := map[string]any{
		"role_rules":  authBuildRoleRules(r.Spec.Rules),
		"update_time": time.Now(),
	}
	if v, ok := authStringField(body, "spec", "description"); ok {
		updates["description"] = v
	}
	// 上游 RoleService.updateRole 更新后逐用户驱逐该角色下的用户
	// （RoleService.java:206-209）⇒ 这里照抄。
	affected := s.authAffectedRoleUsers(r.UID)
	res := s.authVersionedUpdate(&db.TableRole{}, r.UID, version, versionPresent, updates)
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	s.authEvictUsers(affected)
	response.OK(c, "success")
}

// deleteRoleByUid 实现 DELETE /api/auth.kuboard.cn/v4/role。
// ISSUE-079（事务回滚）+ ISSUE-080（物理删除）说明（2026-11-29 第十一轮盘点）：
//
// 原版这批删除方法都带 @Transactional ⇒ 方法内任何异常 ⇒ 全部写操作回滚。
// 原版用 MyBatis-Plus 的 deleteByIds / deleteByMap，而相关实体
// （UserEntity / GroupEntity / RoleEntity / UserGroupEntity / GroupRoleEntity）
// 都没有 @TableLogic ⇒ MyBatis-Plus 生成的是**物理 DELETE**，行直接消失。
//
// 复刻此前两处都不对：
//
//   - 无事务边界 ⇒ 「先删关联行、再删主行」中途失败会留下半截副作用；
//   - 用 GORM 软删（deleted=1）⇒ 行还在，仍占唯一键 ⇒ 删除后同名重建报
//     409（实测：原版 DELETE 角色后同名重建 200，复刻 409）。
//
// 现在统一：Unscoped() 物理删除 + txRun() 事务包裹。

func (s *Services) deleteRoleByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.RoleControllerDeleteRoleByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if slices.ContainsFunc(r.UID, authIsSystemObject) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}
	// 上游 RoleService.deleteRoleByUid 先查该角色下的用户、再删除、最后逐用户驱逐
	// （RoleService.java:175-181）⇒ 删除**前**收集（删完就查不到了）。
	affected := s.authAffectedRoleUsers(r.UID...)
	count := 0
	err := s.txRun(func(tx *gorm.DB) error {
		if len(r.UID) == 0 {
			return nil
		}
		// 批量 IN 删除（原为逐个 uid 各一条 DELETE）。
		res := tx.Unscoped().Where("id IN ?", r.UID).Delete(&db.TableRole{})
		if res.Error != nil {
			return res.Error
		}
		count = int(res.RowsAffected)
		return nil
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 上游：删除成功后逐用户驱逐该角色下的用户（RoleService.java:180）。
	s.authEvictUsers(affected)
	response.OK(c, count)
}

// authBuildRoleRules 按原版 RoleService.getRuleStr 的规则生成 rules 文本。
//
// 原版逻辑：
//  1. 丢掉 verbs 为空/为 null 的规则
//  2. 存在 apiGroup=* 且 resource=* 的规则 ⇒ 其它 apiGroup 的相同 verb 被移除
//  3. 存在 apiGroup≠* 且 resource=* 的规则 ⇒ 同 apiGroup 的其它规则中相同 verb 被移除
func authBuildRoleRules(rules []*auth.KubuddyRoleSpecRule) string {
	type rule struct {
		apiGroup string
		resource string
		verbs    []string
	}
	cleaned := make([]*rule, 0, len(rules))
	for _, r := range rules {
		if r == nil || len(r.Verbs) == 0 {
			continue
		}
		verbs := make([]string, 0, len(r.Verbs))
		for _, v := range r.Verbs {
			if v != "" {
				verbs = append(verbs, v)
			}
		}
		if len(verbs) == 0 {
			continue
		}
		cleaned = append(cleaned, &rule{apiGroup: r.ApiGroup, resource: r.Resource, verbs: verbs})
	}

	for _, wildcard := range cleaned {
		if wildcard.apiGroup == "*" && wildcard.resource == "*" {
			for _, other := range cleaned {
				if other.apiGroup == "*" {
					continue
				}
				other.verbs = authRemoveVerbs(other.verbs, wildcard.verbs)
			}
		}
	}
	for _, wildcard := range cleaned {
		if wildcard.apiGroup != "*" && wildcard.resource == "*" {
			for _, other := range cleaned {
				if other.apiGroup == "*" || other == wildcard || other.apiGroup != wildcard.apiGroup {
					continue
				}
				other.verbs = authRemoveVerbs(other.verbs, wildcard.verbs)
			}
		}
	}

	out := make([]any, 0, len(cleaned))
	for _, r := range cleaned {
		if len(r.verbs) == 0 {
			continue
		}
		item := orderedmap.New().
			Put("apiGroup", r.apiGroup).
			Put("resource", r.resource).
			Put("verbs", r.verbs)
		out = append(out, item)
	}
	buf, err := jsonMarshal(orderedmap.New().Put("rules", out))
	if err != nil {
		return "{}"
	}
	return string(buf)
}

// authRemoveVerbs 从 verbs 中移除 target 里出现的 verb。
func authRemoveVerbs(verbs, target []string) []string {
	out := make([]string, 0, len(verbs))
	for _, v := range verbs {
		skip := slices.Contains(target, v)
		if !skip {
			out = append(out, v)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// UserGroupController
// ---------------------------------------------------------------------------

// authUserGroupRow 是 listUserGroup 的联表结果。
type authUserGroupRow struct {
	ID           string
	KBUserID     string
	KBGroupID    string
	KBUserSource string
	Status       string
	CreateTime   time.Time
	UpdateTime   time.Time
	ExpiryDate   *time.Time
	ResourceVer  int64
	Username     *string
	UserFullName *string
	UserEmail    *string
	GroupName    *string
	UserStatus   *string
	GroupStatus  *string
}

// authUserGroupOut 构造 KuboardUserGroup。
func authUserGroupOut(row *authUserGroupRow) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("id", row.ID)
	out.Put("kbUserSource", row.KBUserSource)
	out.Put("kbUserId", row.KBUserID)
	out.Put("kbGroupId", row.KBGroupID)
	out.Put("status", row.Status)
	authPutTime(out, "createTime", &row.CreateTime)
	authPutTime(out, "updateTime", &row.UpdateTime)
	authPutTime(out, "expiryDate", row.ExpiryDate)
	out.Put("resourceVersion", row.ResourceVer)
	authPutStr(out, "username", row.Username)
	authPutStr(out, "userFullName", row.UserFullName)
	authPutStr(out, "userEmail", row.UserEmail)
	authPutStr(out, "groupName", row.GroupName)
	authPutStr(out, "userStatus", row.UserStatus)
	authPutStr(out, "groupStatus", row.GroupStatus)
	return out
}

// listUserGroup 实现 GET /api/auth.kuboard.cn/v4/user-group。
func (s *Services) listUserGroup(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.UserGroupControllerListUserGroupReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := authParsePaging(c, "listUserGroup")
	if !ok {
		return
	}
	status, ok := authParseEnumParam(c, "status",
		[]string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}
	userStatus, ok := authParseEnumParam(c, "userStatus",
		[]string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}
	groupStatus, ok := authParseEnumParam(c, "groupStatus",
		[]string{authStatusEnabled, authStatusDisabled})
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
		Select("kb_u_user_group.id AS id, kb_u_user_group.kb_user_id AS kb_user_id, " +
			"kb_u_user_group.kb_group_id AS kb_group_id, kb_u_user_group.kb_user_source AS kb_user_source, " +
			"kb_u_user_group.status AS status, kb_u_user_group.create_time AS create_time, " +
			"kb_u_user_group.update_time AS update_time, kb_u_user_group.expiry_date AS expiry_date, " +
			"kb_u_user_group.resource_version AS resource_ver, " +
			"u.username AS username, u.full_name AS user_full_name, u.email AS user_email, " +
			"u.status AS user_status, g.name AS group_name, g.status AS group_status").
		Joins("LEFT JOIN kb_u_user u ON u.id = kb_u_user_group.kb_user_id").
		Joins("LEFT JOIN kb_u_group g ON g.id = kb_u_user_group.kb_group_id")

	if authQueryPresent(c, "groupUid") {
		q = q.Where("kb_u_user_group.kb_group_id = ?", authQueryString(c, "groupUid"))
	}
	if authQueryPresent(c, "userUid") {
		q = q.Where("kb_u_user_group.kb_user_id = ?", authQueryString(c, "userUid"))
	}
	if status != "" {
		q = q.Where("kb_u_user_group.status = ?", status)
	}
	if groupStatus != "" {
		q = q.Where("g.status = ?", groupStatus)
	}
	if userStatus != "" {
		q = q.Where("u.status = ?", userStatus)
	}
	if expiryStart != nil {
		q = q.Where("kb_u_user_group.expiry_date >= ?", authDBTimeParam(*expiryStart))
	}
	if expiryEnd != nil {
		q = q.Where("kb_u_user_group.expiry_date <= ?", authDBTimeParam(*expiryEnd))
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组绑定失败")
		return
	}

	if authQueryPresent(c, "userUid") {
		q = q.Order("g.name ASC, kb_u_user_group.expiry_date ASC")
	} else if authQueryPresent(c, "groupUid") {
		q = q.Order("u.username ASC, kb_u_user_group.expiry_date ASC")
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

// createUserGroup 实现 POST /api/auth.kuboard.cn/v4/user-group。
//
// 原版签名：createUserGroup(@Valid @RequestBody List<KuboardUserGroupCreate> userGroups)
// ⇒ body 是**顶层 JSON 数组**（不是 {"body":[...]} 包裹，包裹形态原版 400）。
//
// 三条与对象体不同的语义见 auth_list_body.go 的注释：
//
//	· Content-Type 门（415）
//	· 元素级 @NotNull 违规 ⇒ **400 + KuboardResponse 信封**（不是 ProblemDetail）
//	· Jackson 标量强转（number/boolean ⇒ 字符串）
func (s *Services) createUserGroup(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.UserGroupControllerCreateUserGroupReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	elems, ok := authListBody(c)
	if !ok {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	type ugItem struct {
		userSource string
		userID     string
		groupID    string
		expiry     string
		nullElem   bool
	}
	items := make([]ugItem, 0, len(elems))
	var violations []string
	for i, el := range elems {
		obj, isObj := el.(map[string]any)
		if !isObj {
			if el == nil {
				// null 元素：校验阶段跳过（HV 忽略 null 元素）⇒ 进服务层才 NPE
				items = append(items, ugItem{nullElem: true})
				continue
			}
			// 非对象元素 ⇒ Jackson MismatchedInput ⇒ 不可读
			problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		userSource, sourceNull, ok1 := authListString(obj, "userSource")
		userID, userNull, ok2 := authListString(obj, "userId")
		groupID, groupNull, ok3 := authListString(obj, "groupId")
		expiry, expiryNull, ok4 := authListDate(obj, "expiryDate")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		if sourceNull {
			violations = append(violations, authListViolation("createUserGroup", "userGroups", i, "userSource"))
		}
		if userNull {
			violations = append(violations, authListViolation("createUserGroup", "userGroups", i, "userId"))
		}
		if groupNull {
			violations = append(violations, authListViolation("createUserGroup", "userGroups", i, "groupId"))
		}
		if expiryNull {
			violations = append(violations, authListViolation("createUserGroup", "userGroups", i, "expiryDate"))
		}
		items = append(items, ugItem{userSource: userSource, userID: userID,
			groupID: groupID, expiry: expiry})
	}
	if len(violations) > 0 {
		authListNotNullFail(c, "createUserGroup", "userGroups", violations)
		return
	}

	// 预取：本条请求涉及的 user / group 各用一条 IN 查询取齐（原为逐项
	// 各查一次 ⇒ 2N 次查询）。错误仍在下面按 items 顺序逐项判定 ——
	// 首个失败项的文案与「前面已写入的绑定保留」语义不变。
	daoIDs := make([]string, 0, len(items))
	oidcEmails := make([]string, 0, len(items))
	webhookKeys := make([]string, 0, len(items))
	groupIDs := make([]string, 0, len(items))
	for i := range items {
		it := &items[i]
		if it.nullElem {
			continue
		}
		groupIDs = append(groupIDs, it.groupID)
		switch it.userSource {
		case authSourceDAO:
			daoIDs = append(daoIDs, it.userID)
		case authSourceOIDC:
			oidcEmails = append(oidcEmails, strings.ToLower(strings.TrimSpace(it.userID)))
		default:
			webhookKeys = append(webhookKeys, it.userID)
		}
	}
	daoUsers := map[string]db.TableUser{}
	if len(daoIDs) > 0 {
		var rows []db.TableUser
		if err := s.DB.Where("id IN ?", daoIDs).Find(&rows).Error; err == nil {
			for i := range rows {
				daoUsers[rows[i].ID] = rows[i]
			}
		}
	}
	oidcUsers := map[string]db.TableUser{}
	if len(oidcEmails) > 0 {
		var rows []db.TableUser
		if err := s.DB.Where("source = ? AND email IN ?", authSourceOIDC, oidcEmails).
			Order("id ASC").Find(&rows).Error; err == nil {
			for i := range rows {
				key := derefStr(rows[i].Email)
				if _, ok := oidcUsers[key]; !ok {
					oidcUsers[key] = rows[i]
				}
			}
		}
	}
	webhookUsers := map[string]db.TableUser{}
	if len(webhookKeys) > 0 {
		var rows []db.TableUser
		if err := s.DB.Where("source = ? AND (id IN ? OR username IN ?)",
			authSourceWebhook, webhookKeys, webhookKeys).Order("id ASC").Find(&rows).Error; err == nil {
			for i := range rows {
				if _, ok := webhookUsers[rows[i].ID]; !ok {
					webhookUsers[rows[i].ID] = rows[i]
				}
				if name := rows[i].Username; name != nil {
					if _, ok := webhookUsers[*name]; !ok {
						webhookUsers[*name] = rows[i]
					}
				}
			}
		}
	}
	groupExists := map[string]bool{}
	if len(groupIDs) > 0 {
		var rows []db.TableGroup
		if err := s.DB.Where("id IN ?", groupIDs).Find(&rows).Error; err == nil {
			for i := range rows {
				groupExists[rows[i].ID] = true
			}
		}
	}

	count := 0
	for i := range items {
		item := &items[i]
		if item.nullElem {
			// 原版：服务层首次解引用即 NPE ⇒ 500 + 信封（JVM 文案，实测）
			response.Fail(c, http.StatusInternalServerError,
				authListNullElementMsg("KuboardUserGroupCreate", "getUserSource"))
			return
		}
		// 三个分支都会用查库结果覆盖 userID ⇒ 初值不可观测。
		var userID string
		switch item.userSource {
		case authSourceDAO:
			user, ok := daoUsers[item.userID]
			if !ok {
				response.Fail(c, http.StatusBadRequest, "用户【"+item.userID+"】未找到")
				return
			}
			userID = user.ID
		case authSourceOIDC:
			normalized := strings.ToLower(strings.TrimSpace(item.userID))
			user, ok := oidcUsers[normalized]
			if !ok {
				response.Fail(c, http.StatusBadRequest,
					"OIDC 用户【"+item.userID+"】未找到。请先调用 POST /users/prebind-oidc 预创建，或确认 email 与 IdP 中该用户的 email claim 一致。")
				return
			}
			userID = user.ID
		default:
			user, ok := webhookUsers[item.userID]
			if !ok {
				response.Fail(c, http.StatusBadRequest,
					"Webhook 用户【"+item.userID+"】尚未在系统内存在，请先让该用户登录后再绑定用户组")
				return
			}
			userID = user.ID
		}

		if !groupExists[item.groupID] {
			response.Fail(c, http.StatusBadRequest, "用户组【"+item.groupID+"】未找到")
			return
		}

		expiry := authParseDateOrZero(item.expiry)
		binding := db.TableUserGroup{
			ID:           authNextUid(),
			KBUserID:     userID,
			KBUserSource: item.userSource,
			KBGroupID:    item.groupID,
			Status:       authStatusEnabled,
			ExpiryDate:   &expiry,
		}
		if err := s.DB.Create(&binding).Error; err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		// 上游 UserGroupService.createUserGroup 写入后逐用户驱逐权限缓存
		// （UserGroupService.java:136-139）⇒ 这里照抄。
		s.authEvictUser(item.userSource, userID)
		count++
		_ = i
	}
	response.OK(c, count)
}

// updateUserGroup 实现 PUT /api/auth.kuboard.cn/v4/user-group/{uid}。
//
// 原版用的是**请求体里的 id**（不是路径里的 uid）。
func (s *Services) updateUserGroup(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserGroupControllerUpdateUserGroupReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Content-Type 门（415）：原版对非 JSON 的 Content-Type 一律 415（实测口径）
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	body := authRawBody(c)
	check, fields := authCheckUserGroupBody(body)
	if !authWriteBodyCheck(c, check, authGenericUpdateUserGroup, 1, fields) {
		return
	}
	if authIsSystemObject(r.ID) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}

	updates := map[string]any{
		"status":      r.Status,
		"expiry_date": authParseDateOrZero(r.ExpiryDate),
		"update_time": time.Now(),
	}
	// 上游 UserGroupService.updateUserGroup 先取绑定行拿到 kb_user_id /
	// kb_user_source，更新后逐用户驱逐（UserGroupService.java:365-368）⇒ 照抄。
	var ubinding db.TableUserGroup
	_ = s.DB.Where("id = ?", r.ID).First(&ubinding).Error
	res := s.authVersionedUpdate(&db.TableUserGroup{}, r.ID, r.ResourceVersion, true, updates)
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	s.authEvictUser(ubinding.KBUserSource, ubinding.KBUserID)
	response.OK(c, 1)
}

// deleteUserGroupByUid 实现 DELETE /api/auth.kuboard.cn/v4/user-group。
// ISSUE-079（事务回滚）+ ISSUE-080（物理删除）说明（2026-11-29 第十一轮盘点）：
//
// 原版这批删除方法都带 @Transactional ⇒ 方法内任何异常 ⇒ 全部写操作回滚。
// 原版用 MyBatis-Plus 的 deleteByIds / deleteByMap，而相关实体
// （UserEntity / GroupEntity / RoleEntity / UserGroupEntity / GroupRoleEntity）
// 都没有 @TableLogic ⇒ MyBatis-Plus 生成的是**物理 DELETE**，行直接消失。
//
// 复刻此前两处都不对：
//
//   - 无事务边界 ⇒ 「先删关联行、再删主行」中途失败会留下半截副作用；
//   - 用 GORM 软删（deleted=1）⇒ 行还在，仍占唯一键 ⇒ 删除后同名重建报
//     409（实测：原版 DELETE 角色后同名重建 200，复刻 409）。
//
// 现在统一：Unscoped() 物理删除 + txRun() 事务包裹。

func (s *Services) deleteUserGroupByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserGroupControllerDeleteUserGroupByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if slices.ContainsFunc(r.UID, authIsSystemObject) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}
	// 原版：先 selectById 取 kb_user_id，再删除；记录不存在 ⇒ NullPointerException（500）。
	// select 放在事务内：原版同在 @Transactional 方法内，语义一致。
	// 上游 UserGroupService.deleteUserGroupByUid 先取绑定行的 kb_user_id、再删除、
	// 最后逐用户驱逐（UserGroupService.java:345-352）⇒ 删除**前**收集（删完查不到）。
	affected := s.authAffectedUserGroupUsers(r.UID...)
	count := 0
	err := s.txRun(func(tx *gorm.DB) error {
		if len(r.UID) == 0 {
			return nil
		}
		// 存在性校验批量取（原为逐个 uid 一次 First）：按入参顺序判缺失，
		// 首个缺失即返回同一哨兵错误（事务回滚、一行不删）。
		var bindings []db.TableUserGroup
		if err := tx.Where("id IN ?", r.UID).Find(&bindings).Error; err != nil {
			return err
		}
		found := make(map[string]bool, len(bindings))
		for i := range bindings {
			found[bindings[i].ID] = true
		}
		for _, uid := range r.UID {
			if !found[uid] {
				return errUserGroupBindingNotFound
			}
		}
		res := tx.Unscoped().Where("id IN ?", r.UID).Delete(&db.TableUserGroup{})
		if res.Error != nil {
			return res.Error
		}
		count = int(res.RowsAffected)
		return nil
	})
	if err != nil {
		if errors.Is(err, errUserGroupBindingNotFound) {
			response.Fail(c, http.StatusInternalServerError,
				"Cannot invoke \"cn.kuboard.auth.entity.UserGroupEntity.getKbUserId()\" because \"ug\" is null")
			return
		}
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 上游：删除成功后逐用户驱逐（UserGroupService.java:349-352）。
	s.authEvictUsers(affected)
	response.OK(c, count)
}

// ---------------------------------------------------------------------------
// GroupRoleController
// ---------------------------------------------------------------------------

// authGroupRoleRow 是 listGroupRole 的联表结果。
type authGroupRoleRow struct {
	ID               string
	KBGroupID        string
	KBRoleID         string
	ScopeCluster     string
	ScopeClusterName *string
	ScopeNamespace   string
	CreateTime       time.Time
	GroupName        *string
	GroupStatus      *string
	RoleName         *string
	ScopeType        *string
}

// authGroupRoleOut 构造 KuboardGroupRole。
func authGroupRoleOut(row *authGroupRoleRow) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("id", row.ID)
	out.Put("kbGroupId", row.KBGroupID)
	out.Put("kbRoleId", row.KBRoleID)
	out.Put("scopeCluster", row.ScopeCluster)
	authPutStr(out, "scopeClusterName", row.ScopeClusterName)
	out.Put("scopeNamespace", row.ScopeNamespace)
	authPutTime(out, "createTime", &row.CreateTime)
	authPutStr(out, "groupName", row.GroupName)
	authPutStr(out, "groupStatus", row.GroupStatus)
	authPutStr(out, "roleName", row.RoleName)
	authPutStr(out, "scopeType", row.ScopeType)
	return out
}

// listGroupRole 实现 GET /api/auth.kuboard.cn/v4/group-role。
func (s *Services) listGroupRole(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.GroupRoleControllerListGroupRoleReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := authParsePaging(c, "listGroupRole")
	if !ok {
		return
	}
	groupStatus, ok := authParseEnumParam(c, "groupStatus",
		[]string{authStatusEnabled, authStatusDisabled})
	if !ok {
		return
	}

	q := s.DB.Model(&db.TableGroupRole{}).
		Select("kb_u_group_role.id AS id, kb_u_group_role.kb_group_id AS kb_group_id, " +
			"kb_u_group_role.kb_role_id AS kb_role_id, kb_u_group_role.scope_cluster AS scope_cluster, " +
			"kb_u_group_role.scope_namespace AS scope_namespace, kb_u_group_role.create_time AS create_time, " +
			"c.name AS scope_cluster_name, r.name AS role_name, r.scope_type AS scope_type, " +
			"g.name AS group_name, g.status AS group_status").
		Joins("LEFT JOIN kb_u_role r ON r.id = kb_u_group_role.kb_role_id").
		Joins("LEFT JOIN kb_u_group g ON g.id = kb_u_group_role.kb_group_id").
		Joins("LEFT JOIN kb_cluster c ON c.id = kb_u_group_role.scope_cluster")

	if authQueryPresent(c, "groupUid") {
		q = q.Where("kb_u_group_role.kb_group_id = ?", authQueryString(c, "groupUid"))
	}
	if authQueryPresent(c, "roleUid") {
		q = q.Where("kb_u_group_role.kb_role_id = ?", authQueryString(c, "roleUid"))
	}
	if groupStatus != "" {
		q = q.Where("g.status = ?", groupStatus)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组角色绑定失败")
		return
	}

	if authQueryPresent(c, "groupUid") {
		q = q.Order("c.name ASC, kb_u_group_role.scope_cluster ASC, " +
			"kb_u_group_role.scope_namespace ASC, g.name ASC")
	} else if authQueryPresent(c, "roleUid") {
		q = q.Order("g.name ASC, c.name ASC, kb_u_group_role.scope_cluster ASC, " +
			"kb_u_group_role.scope_namespace ASC")
	}

	var rows []authGroupRoleRow
	if err := q.Offset((pageNum - 1) * pageSize).Limit(pageSize).
		Scan(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户组角色绑定失败")
		return
	}
	list := make([]any, 0, len(rows))
	for i := range rows {
		row := rows[i]
		// 原版 GroupRoleExtEntity.getScopeClusterName：* 与 "" 特殊处理。
		switch row.ScopeCluster {
		case "*":
			name := "*"
			row.ScopeClusterName = &name
		case "":
			name := ""
			row.ScopeClusterName = &name
		}
		list = append(list, authGroupRoleOut(&row))
	}
	response.OK(c, authPageOut(list, int64(pageNum), int64(pageSize), total))
}

// createGroupRole 实现 POST /api/auth.kuboard.cn/v4/group-role。
//
// 原版签名：createGroupRole(@Valid @RequestBody List<KuboardGroupRoleCreate> groupRole)
// ⇒ body 是**顶层 JSON 数组**；语义差异见 auth_list_body.go 的注释。
func (s *Services) createGroupRole(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*auth.GroupRoleControllerCreateGroupRoleReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if !jsonRequestContentType(c, len(bytes.TrimSpace(c.Request.Body())) > 0) {
		return
	}
	elems, ok := authListBody(c)
	if !ok {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	type grItem struct {
		roleID         string
		groupID        string
		scopeCluster   string
		scopeNamespace string
		nullElem       bool
	}
	items := make([]grItem, 0, len(elems))
	var violations []string
	for i, el := range elems {
		obj, isObj := el.(map[string]any)
		if !isObj {
			if el == nil {
				items = append(items, grItem{nullElem: true})
				continue
			}
			problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		roleID, roleNull, ok1 := authListString(obj, "roleId")
		groupID, groupNull, ok2 := authListString(obj, "groupId")
		scopeCluster, _, ok3 := authListString(obj, "scopeCluster")
		scopeNamespace, _, ok4 := authListString(obj, "scopeNamespace")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		if roleNull {
			violations = append(violations, authListViolation("createGroupRole", "groupRole", i, "roleId"))
		}
		if groupNull {
			violations = append(violations, authListViolation("createGroupRole", "groupRole", i, "groupId"))
		}
		items = append(items, grItem{roleID: roleID, groupID: groupID,
			scopeCluster: scopeCluster, scopeNamespace: scopeNamespace})
	}
	if len(violations) > 0 {
		authListNotNullFail(c, "createGroupRole", "groupRole", violations)
		return
	}

	// 预取：本条请求涉及的 role / group 各用一条 IN 查询取齐（原为逐项各查
	// 一次 ⇒ 2N 次查询）。错误仍按 items 顺序逐项判定，首个失败项的文案与
	// 「前面已写入的绑定保留」语义不变。
	roleIDs := make([]string, 0, len(items))
	groupIDs := make([]string, 0, len(items))
	for i := range items {
		it := &items[i]
		if it.nullElem {
			continue
		}
		roleIDs = append(roleIDs, it.roleID)
		groupIDs = append(groupIDs, it.groupID)
	}
	rolesByID := map[string]db.TableRole{}
	if len(roleIDs) > 0 {
		var rows []db.TableRole
		if err := s.DB.Where("id IN ?", roleIDs).Find(&rows).Error; err == nil {
			for i := range rows {
				rolesByID[rows[i].ID] = rows[i]
			}
		}
	}
	groupExists := map[string]bool{}
	if len(groupIDs) > 0 {
		var rows []db.TableGroup
		if err := s.DB.Where("id IN ?", groupIDs).Find(&rows).Error; err == nil {
			for i := range rows {
				groupExists[rows[i].ID] = true
			}
		}
	}

	realCount := 0
	// 受影响组先攒着，返回前一次批量收集 + 驱逐（原为每成功一项各查一次
	// authAffectedGroupUsers ⇒ N 条绑定 N 次查询）。defer 在任一失败 return
	// 时同样执行 ⇒ 「已写入的绑定对应的用户缓存仍被驱逐」语义不变。
	evictGroups := make([]string, 0, len(items))
	defer func() {
		if len(evictGroups) > 0 {
			s.authEvictUsers(s.authAffectedGroupUsers(evictGroups...))
		}
	}()
	for i := range items {
		item := &items[i]
		if item.nullElem {
			// 原版：服务层首次解引用即 NPE ⇒ 500 + 信封（JVM 文案）
			response.Fail(c, http.StatusInternalServerError,
				authListNullElementMsg("KuboardGroupRoleCreate", "getRoleId"))
			return
		}
		role, ok := rolesByID[item.roleID]
		if !ok {
			response.Fail(c, http.StatusBadRequest, "角色【"+item.roleID+"】未找到")
			return
		}
		if role.ScopeType == "cluster" && item.scopeCluster == "" {
			response.Fail(c, http.StatusBadRequest,
				"角色【"+role.ID+"】为 cluster 类型，创建角色-用户组绑定时必须指定 scopeCluster 参数")
			return
		}
		if role.ScopeType == "namespace" {
			if item.scopeCluster == "" {
				response.Fail(c, http.StatusBadRequest,
					"角色【"+role.ID+"】为 namespace 类型，创建角色-用户组绑定时必须指定 scopeCluster 参数")
				return
			}
			if item.scopeNamespace == "" {
				response.Fail(c, http.StatusBadRequest,
					"角色【"+role.ID+"】为 namespace 类型，创建角色-用户组绑定时必须指定 scopeNamespace 参数")
				return
			}
		}
		if !groupExists[item.groupID] {
			response.Fail(c, http.StatusBadRequest, "用户组【"+item.groupID+"】未找到")
			return
		}

		binding := db.TableGroupRole{
			ID:             authNextUid(),
			KBGroupID:      item.groupID,
			KBRoleID:       item.roleID,
			ScopeCluster:   item.scopeCluster,
			ScopeNamespace: item.scopeNamespace,
		}
		if err := s.DB.Create(&binding).Error; err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		// 上游 GroupRoleService.createGroupRole 写入后逐用户驱逐该组下的用户
		// （GroupRoleService.java:109-114）⇒ 这里照抄（组收集后批量驱逐）。
		evictGroups = append(evictGroups, item.groupID)
		realCount++
	}
	response.OK(c, realCount)
}

// deleteGroupRoleByUid 实现 DELETE /api/auth.kuboard.cn/v4/group-role。
// ISSUE-079（事务回滚）+ ISSUE-080（物理删除）说明（2026-11-29 第十一轮盘点）：
//
// 原版这批删除方法都带 @Transactional ⇒ 方法内任何异常 ⇒ 全部写操作回滚。
// 原版用 MyBatis-Plus 的 deleteByIds / deleteByMap，而相关实体
// （UserEntity / GroupEntity / RoleEntity / UserGroupEntity / GroupRoleEntity）
// 都没有 @TableLogic ⇒ MyBatis-Plus 生成的是**物理 DELETE**，行直接消失。
//
// 复刻此前两处都不对：
//
//   - 无事务边界 ⇒ 「先删关联行、再删主行」中途失败会留下半截副作用；
//   - 用 GORM 软删（deleted=1）⇒ 行还在，仍占唯一键 ⇒ 删除后同名重建报
//     409（实测：原版 DELETE 角色后同名重建 200，复刻 409）。
//
// 现在统一：Unscoped() 物理删除 + txRun() 事务包裹。

func (s *Services) deleteGroupRoleByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.GroupRoleControllerDeleteGroupRoleByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if slices.ContainsFunc(r.UID, authIsSystemObject) {
		response.Fail(c, http.StatusConflict, authMsgNotSystemObject)
		return
	}
	// 原版：先 selectById 取 kb_group_id，再删除；记录不存在 ⇒ NullPointerException（500）。
	// 上游 GroupRoleService.deleteGroupRoleByUid 先取绑定行的 kb_group_id、再删除、
	// 最后驱逐该组下的用户（GroupRoleService.java:177-182）⇒ 删除**前**收集。
	affected := s.authAffectedGroupRoleUsers(r.UID...)
	count := 0
	err := s.txRun(func(tx *gorm.DB) error {
		if len(r.UID) == 0 {
			return nil
		}
		// 存在性校验批量取（原为逐个 uid 一次 First）：按入参顺序判缺失，
		// 首个缺失即返回同一哨兵错误（事务回滚、一行不删）。
		var bindings []db.TableGroupRole
		if err := tx.Where("id IN ?", r.UID).Find(&bindings).Error; err != nil {
			return err
		}
		found := make(map[string]bool, len(bindings))
		for i := range bindings {
			found[bindings[i].ID] = true
		}
		for _, uid := range r.UID {
			if !found[uid] {
				return errGroupRoleBindingNotFound
			}
		}
		res := tx.Unscoped().Where("id IN ?", r.UID).Delete(&db.TableGroupRole{})
		if res.Error != nil {
			return res.Error
		}
		count = int(res.RowsAffected)
		return nil
	})
	if err != nil {
		if errors.Is(err, errGroupRoleBindingNotFound) {
			response.Fail(c, http.StatusInternalServerError,
				"Cannot invoke \"cn.kuboard.auth.entity.GroupRoleEntity.getKbGroupId()\" because \"gr\" is null")
			return
		}
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 上游：删除成功后逐用户驱逐该组下的用户（GroupRoleService.java:181-182）。
	s.authEvictUsers(affected)
	response.OK(c, count)
}

// ---------------------------------------------------------------------------
// 公共小工具
// ---------------------------------------------------------------------------

// authIsSystemObject 判断是否为系统保留对象（uid 以 000000 开头）。
func authIsSystemObject(uid string) bool {
	return strings.HasPrefix(uid, "000000")
}

// authParseDateOrZero 解析请求体里的日期；失败返回零值时间。
func authParseDateOrZero(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(authDateLayout, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

// authPasswordExpiry 计算密码过期时间（对齐 KbDateFormat.passwordExpiryDateAfterDays）。
func (s *Services) authPasswordExpiry() time.Time {
	days := s.Conf.LoadConfigLogin().InitPasswordValidDays
	if days <= 0 {
		days = 3
	}
	base := time.Now()
	d := base.AddDate(0, 0, days)
	max := time.Date(9999, 12, 31, 0, 0, 0, 0, response.Location)
	if d.After(max) {
		return max
	}
	return d
}

// authVersionedUpdate 执行带乐观锁的更新。
//
// 原版用 MyBatis-Plus 的 @Version：
//   - resourceVersion 为 null ⇒ 跳过乐观锁
//   - 非 null ⇒ UPDATE ... WHERE id = ? AND resource_version = ?，并把版本号 +1
func (s *Services) authVersionedUpdate(target any, id string, version int64,
	versionPresent bool, updates map[string]any) *gorm.DB {

	q := s.DB.Model(target).Where("id = ?", id)
	if versionPresent {
		q = q.Where("resource_version = ?", version)
		updates["resource_version"] = gorm.Expr("resource_version + 1")
	}
	return q.Updates(updates)
}

// authIsDuplicateKey 判断是否是唯一键冲突。
func authIsDuplicateKey(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Duplicate entry")
}

// authMybatisInsertMessage 复刻原版 MyBatis-Plus 插入失败时的异常文案。
//
// 原版把数据库异常原样抛出，消息形如：
//
//	\n### Error updating database.  Cause: java.sql.SQLException: <原因>
//	### The error may exist in cn/kuboard/auth/mapper/GroupMapper.java (best guess)
//	### The error may involve cn.kuboard.auth.mapper.GroupMapper.insert-Inline
//	### The error occurred while setting parameters
//	### SQL: <SQL>
//	### Cause: java.sql.SQLException: <原因>
//	; <原因>
//
// 其中 <原因> 取自 MySQL 的 1364 错误（Field 'x' doesn't have a default value）。
func authMybatisInsertMessage(err error, table string, fields []authInsertField) string {
	cause := authMySQLCause(err)
	if cause == "" {
		return err.Error()
	}
	sql := authInsertSQL(table, fields)
	mapper := "cn/kuboard/auth/mapper/" + authMapperName(table) + ".java"
	involve := "cn.kuboard.auth.mapper." + authMapperName(table) + ".insert-Inline"
	return "\n### Error updating database.  Cause: java.sql.SQLException: " + cause +
		"\n### The error may exist in " + mapper + " (best guess)" +
		"\n### The error may involve " + involve +
		"\n### The error occurred while setting parameters" +
		"\n### SQL: " + sql +
		"\n### Cause: java.sql.SQLException: " + cause +
		"\n; " + cause
}

// authInsertField 是复刻原版 MyBatis-Plus 动态 INSERT 的一个字段。
//
// sep 是「该字段缺席时并入后继字段前缀的分隔空白」：原版的动态 SQL 每个字段
// 都包在 <if> 中，字段缺席时被整体移除，但**分隔空白保留**
// ⇒ 列清单里的空格数取决于哪些字段存在（实测口径，见 authInsertSQL）。
type authInsertField struct {
	text    string
	present bool
	sep     string
}

// authGroupInsertFields 返回 kb_u_group 的字段顺序与分隔空白。
func authGroupInsertFields(withName, withDescription bool) []authInsertField {
	return []authInsertField{
		{text: "id", present: true, sep: " "},
		{text: "name", present: withName, sep: " "},
		{text: "description", present: withDescription, sep: " "},
		{text: "status", present: true, sep: "    "},
		{text: "resource_version", present: true},
	}
}

// authRoleInsertFields 返回 kb_u_role 的字段顺序与分隔空白。
//
// 实测（原版 metadata.name 缺席那一档）：
//
//	INSERT INTO kb_u_role  ( id,  description, scope_type, role_rules,    resource_version )
func authRoleInsertFields(withName, withDescription, withScopeType bool) []authInsertField {
	return []authInsertField{
		{text: "id", present: true, sep: " "},
		{text: "name", present: withName, sep: " "},
		{text: "description", present: withDescription, sep: " "},
		{text: "scope_type", present: withScopeType, sep: " "},
		{text: "role_rules", present: true, sep: "    "},
		{text: "resource_version", present: true},
	}
}

// authInsertSQL 复刻原版 MyBatis-Plus 生成的 INSERT 语句文本。
//
// 原版的动态 SQL 里每个字段都包在 <if> 中：缺失字段被整体移除，
// 但**字段之间的空白保留** ⇒ 列清单里的空白取决于哪些字段存在。
//
//	(id, status, resource_version)              ⇒ ( id,   status,    resource_version )
//	(id, name, status, resource_version)         ⇒ ( id, name,  status,    resource_version )
//	(id, description, status, resource_version)  ⇒ ( id,  description, status,    resource_version )
func authInsertSQL(table string, fields []authInsertField) string {

	var cols strings.Builder
	var values strings.Builder
	pending := ""
	for i, f := range fields {
		last := i == len(fields)-1
		if f.present {
			cols.WriteString(pending + f.text)
			values.WriteString(pending + "?")
			if !last {
				cols.WriteString(",")
				values.WriteString(",")
			}
			pending = f.sep
		} else {
			pending += f.sep
		}
	}
	return "INSERT INTO " + table + "  ( " + cols.String() + " )  VALUES (  " + values.String() + "  )"
}

// authMapperName 由表名推出 MyBatis Mapper 名。
func authMapperName(table string) string {
	switch table {
	case "kb_u_group":
		return "GroupMapper"
	case "kb_u_role":
		return "RoleMapper"
	case "kb_u_user":
		return "UserMapper"
	case "kb_u_user_group":
		return "UserGroupMapper"
	case "kb_u_group_role":
		return "GroupRoleMapper"
	}
	return "UnknownMapper"
}

// authMySQLCause 从 Go 的 MySQL 错误里取出 "Field 'x' doesn't have a default value"。
func authMySQLCause(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	const marker = "Field '"
	_, after, ok := strings.Cut(msg, marker)
	if !ok {
		return ""
	}
	rest := after
	before0, _, ok0 := strings.Cut(rest, "'")
	if !ok0 {
		return ""
	}
	field := before0
	return "Field '" + field + "' doesn't have a default value"
}

// authGenerateEmergencyCodes 生成 10 个一次性紧急恢复码。
func authGenerateEmergencyCodes() []string {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	codes := make([]string, 0, 10)
	for range 10 {
		b := make([]byte, 16)
		for j := range b {
			b[j] = chars[authRandomInt(len(chars))]
		}
		codes = append(codes, string(b))
	}
	return codes
}

// authHashMfaCodes 把恢复码做 bcrypt 哈希后存成 JSON 数组文本。
func authHashMfaCodes(codes []string) string {
	parts := make([]string, 0, len(codes))
	for _, code := range codes {
		hashed, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
		if err != nil {
			continue
		}
		parts = append(parts, `"`+string(hashed)+`"`)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// authRandomInt 返回 [0, n) 的随机整数。
func authRandomInt(n int) int {
	if n <= 0 {
		return 0
	}
	authUidMu.Lock()
	if authRandState == 0 {
		authRandState = uint64(time.Now().UnixNano())
	}
	authRandState = authRandState*6364136223846793005 + 1442695040888963407
	v := int((authRandState >> 33) % uint64(n))
	authUidMu.Unlock()
	return v
}

// authRandState 是 authRandomInt 的伪随机状态。
var authRandState uint64

// 注：原版的 createUserGroup / createGroupRole 收的是**顶层 JSON 数组**；
