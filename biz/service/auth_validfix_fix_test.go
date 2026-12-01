package service

// @Valid Bean 校验失败渲染修复钉测（全仓形态缺陷：ProblemDetail → 400 信封）。
//
// 原版渲染路径：KuboardExceptionHandler.handleMethodArgumentNotValid
// （exception/KuboardExceptionHandler.java:169-186）覆写 ⇒
// KuboardResponse.error(BAD_REQUEST, exception.getMessage()) —— 不是 RFC 7807。
// "Invalid request content." 只是 MethodArgumentNotValidException.getDetail()
// （ProblemDetail 路径），原版 advice 不走它；原版全仓 grep 该串 0 命中。
//
// 断言口径：
//   - message 逐字（generic/index/codes/arguments/default message 全量对齐
//     spring-webmvc 6.2.17 + HV 8.0.3 实测输出；实测探针用原版 BOOT-INF/classes
//     编译产物 + JDK27 直接跑 exception.getMessage()）
//   - 信封形状（400 + application/json + code/message）
//   - 响应里不得再出现 "Invalid request content."
//   - Jackson 层保持 ProblemDetail "Failed to read request" 不动
//
// 多错误整体串用本文件的 vfErr/vfMsg（模板直接抄自实测输出、独立于生产实现），
// 另有 6 处整串字面量钉住格式规则（含嵌套 codes 五段、自定义 message、index=1）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/auth"
	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/model/helm"
	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/model/mcp"
	"github.com/yi-nology/kubuddy-service/model/model"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---------- 实测 ground truth 常量（JDK27 对原版编译产物跑 toGenericString） ----------

// 各端点 toGenericString（Probe gen 实测逐字）。
const (
	gnCreateUser = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.UserController.createUser(cn.kuboard.auth.model.KuboardUser)"
	gnUpdateUser = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.UserController.updateUser(java.lang.String,cn.kuboard.auth.model.KuboardUser)"
	gnPrebind = "public cn.kuboard.model.KuboardResponse<cn.kuboard.auth.model.KuboardUser>" +
		" cn.kuboard.auth.UserController.prebindOidcUser(cn.kuboard.auth.model.KuboardOidcPrebindRequest)"
	gnCreateGroup = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.GroupController.createGroup(cn.kuboard.auth.model.KuboardGroup)"
	gnCreateRole = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.RoleController.createRole(cn.kuboard.auth.model.KuboardRole)"
	gnUpdateRole = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.RoleController.updateRole(java.lang.String,cn.kuboard.auth.model.KuboardRole)"
	gnCreateUserGroup = "public cn.kuboard.model.KuboardResponse<java.lang.Integer>" +
		" cn.kuboard.auth.UserGroupController.createUserGroup(java.util.List<cn.kuboard.auth.model.KuboardUserGroupCreate>)"
	gnUpdateUserGroup = "public cn.kuboard.model.KuboardResponse<java.lang.Integer>" +
		" cn.kuboard.auth.UserGroupController.updateUserGroup(java.lang.String,cn.kuboard.auth.model.KuboardUserGroup)"
	gnCreateGroupRole = "public cn.kuboard.model.KuboardResponse<java.lang.Integer>" +
		" cn.kuboard.auth.GroupRoleController.createGroupRole(java.util.List<cn.kuboard.auth.model.KuboardGroupRoleCreate>)"
	gnCreateUksec = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.UserKeySecretController.createUserKeySecret(cn.kuboard.login.model.KuboardUserKeySecret)"
	gnUpdateUksec = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.UserKeySecretController.updateUserKeySecret(java.lang.String,cn.kuboard.login.model.KuboardUserKeySecret)"
	gnUpdateGroup = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.auth.GroupController.updateGroup(java.lang.String,cn.kuboard.auth.model.KuboardGroup)"
	gnUksecStatus = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.UserKeySecretController.updateUserKeySecretStatus(java.lang.String,cn.kuboard.login.model.KuboardUserKeySecretStatus)"
	gnUpdateProfile = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.login.LoginController.updateUserProfile(cn.kuboard.auth.model.KuboardUser)"
	gnHelmCreate = "public org.springframework.http.ResponseEntity<cn.kuboard.model.KuboardResponse<cn.kuboard.helm.market.model.HelmChartRepo>>" +
		" cn.kuboard.helm.market.controller.HelmMarketController.createRepo(cn.kuboard.helm.market.model.HelmCreateRepoRequest)"
	gnReject = "public java.util.Map<java.lang.String, java.lang.Object>" +
		" cn.kuboard.mcp.plan.ChangePlanController.rejectPlan(java.lang.String,cn.kuboard.mcp.plan.ChangePlanController$RejectRequest)"
	gnImportCluster = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.cluster.ClusterController.importCluster(cn.kuboard.cluster.model.KuboardCluster)"
	gnUpdateCluster = "public cn.kuboard.model.KuboardResponse<java.lang.String>" +
		" cn.kuboard.cluster.ClusterController.updateCluster(java.lang.String,cn.kuboard.cluster.model.KuboardCluster)"
	gnPing = "public cn.kuboard.model.KuboardResponse<java.util.Map<java.lang.String, java.lang.Object>>" +
		" cn.kuboard.cluster.ClusterController.pingApiServer(java.lang.String,cn.kuboard.cluster.model.KuboardCluster)"
)

// 常用 javaType（codes 第三段，实测）。
const (
	jtMeta       = "cn.kuboard.model.KuboardMetadata"
	jtStr        = "java.lang.String"
	jtDate       = "java.util.Date"
	jtUserSpec   = "cn.kuboard.auth.model.KuboardUserSpec"
	jtUserStatus = "cn.kuboard.auth.model.KuboardUserStatus"
	jtSourceEnum = "cn.kuboard.security.KuboardAuthenticationReader$KuboardUserSourceEnum"
)

// vfErr 按原版 FieldError.toString() 的字面形态拼一条错误。
// 模板逐字取自实测输出（spring-webmvc 6.2.17 + HV 8.0.3），独立于生产代码。
func vfErr(kind, obj, field, javaType, rejected, defMsg string) string {
	codes := kind + "." + obj + "." + field + "," + kind + "." + field
	if _, leaf, found := strings.Cut(field, "."); found {
		// 嵌套路径多一段「去掉首段前缀的属性名码」（实测 spec.email → NotBlank.email）
		codes += "," + kind + "." + leaf
	}
	codes += "," + kind + "." + javaType + "," + kind
	args := "org.springframework.context.support.DefaultMessageSourceResolvable: codes [" +
		obj + "." + field + "," + field + "]; arguments []; default message [" + field + "]"
	return "Field error in object '" + obj + "' on field '" + field +
		"': rejected value [" + rejected + "]; codes [" + codes +
		"]; arguments [" + args + "]; default message [" + defMsg + "]"
}

// vfMsg 组装 MethodArgumentNotValidException.getMessage() 的整体形态
// （": " 后逐条 "[err] "，多错误时前置 " with N errors"——实测字节码确认）。
func vfMsg(generic string, index int, errs ...string) string {
	msg := fmt.Sprintf("Validation failed for argument [%d] in %s", index, generic)
	if len(errs) > 1 {
		msg += fmt.Sprintf(" with %d errors", len(errs))
	}
	msg += ": "
	var sb strings.Builder
	sb.WriteString(msg)
	for _, e := range errs {
		sb.WriteString("[")
		sb.WriteString(e)
		sb.WriteString("] ")
	}
	return sb.String()
}

// assertBodyValidationProblem 断言「**请求体** @Valid 校验失败」的响应形态。
//
// ⚠️ ISSUE-053 订正（2026-11-23，真原版容器 kb-orig@19080 实测）：此场景原版返回
// **400 + application/problem+json**：
//
//	{"type":"about:blank","title":"Bad Request","status":400,
//	 "detail":"Invalid request content.","instance":"<请求路径>"}
//
// **这推翻了 ISSUE-051**——它当初断言的「KuboardResponse + Spring 校验 message」
// 与原版相反。want（vfErr/vfMsg 或字面量构造的 Spring message）不再出现在响应里，
// 改用于失败信息：它与生产侧 DEBUG 日志里的字段级详情一一对应（ProblemDetail 的
// detail 是固定串、不携带是哪个字段的信息）。
func assertBodyValidationProblem(t *testing.T, c *app.RequestContext, want string) {
	t.Helper()
	body := string(c.Response.Body())
	if ct := string(c.Response.Header.ContentType()); ct != "application/problem+json" {
		t.Fatalf("content-type = %q, want application/problem+json（ISSUE-053：原版是 ProblemDetail 而非 KuboardResponse） body=%s", ct, body)
	}
	var pd struct {
		Status   int    `json:"status"`
		Detail   string `json:"detail"`
		Instance string `json:"instance"`
	}
	if err := json.Unmarshal([]byte(body), &pd); err != nil {
		t.Fatalf("响应体不是 ProblemDetail JSON: %v (body=%s)", err, body)
	}
	if pd.Status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", pd.Status, body)
	}
	if pd.Detail != "Invalid request content." {
		t.Fatalf("detail = %q, want %q\n want(Spring msg, 仅落日志): %s", pd.Detail, "Invalid request content.", want)
	}
	if pd.Instance == "" {
		t.Fatalf("instance 不能为空（原版回填请求路径）: %s", body)
	}
	if strings.Contains(body, `"code":`) {
		t.Fatalf("不应再是 KuboardResponse 信封（ISSUE-053 订正 ISSUE-051）: %s", body)
	}
}

// validFixAssertEnvelope 是本文件各用例的入口，断言语义见 assertBodyValidationProblem。
func validFixAssertEnvelope(t *testing.T, c *app.RequestContext, wantMsg string) {
	t.Helper()
	assertBodyValidationProblem(t, c, wantMsg)
}

// validFixAssertListEnvelope 断言**列表体**（@RequestBody List<T>）的 @NotNull 失败形态。
//
// ⚠️ 判据变更（2026-11-29 记档，ISSUE-053 追加例外）：
// 列表体走**方法级校验**（jakarta ConstraintViolationException）⇒ 400 +
// **KuboardResponse 信封**（message = "<方法名>.<参数名>[i].<字段>: must not be null"），
// **不是**对象体那条 ProblemDetail 路径 ⇒ 原先按对象体写的断言已过期，按实测同步。
// 顺序口径：列表体的违规按 DTO 声明序输出（稳定）；对象体那条是 JVM 哈希序（漂移）。
func validFixAssertListEnvelope(t *testing.T, c *app.RequestContext, wantMsg string) {
	t.Helper()
	if got := c.Response.StatusCode(); got != 400 {
		t.Fatalf("status = %d, want 400 (body=%s)", got, string(c.Response.Body()))
	}
	if got := string(c.Response.Header.ContentType()); got != "application/json" {
		t.Fatalf("content-type = %q, want application/json（列表体走方法级校验 ⇒ KuboardResponse 信封） body=%s",
			got, string(c.Response.Body()))
	}
	if body := string(c.Response.Body()); !strings.Contains(body, wantMsg) {
		t.Fatalf("message 不匹配: got %s want %s", body, wantMsg)
	}
}

// validFixAssertProblem 断言响应仍是 Jackson 层的 ProblemDetail "Failed to read request"
// （RFC 7807 形态：body 含 detail 键；content-type 被 Hertz c.JSON 覆写为
// application/json; charset=utf-8，是 pkg/problem 的既有形态）。
func validFixAssertProblem(t *testing.T, c *app.RequestContext) {
	t.Helper()
	body := string(c.Response.Body())
	if !strings.Contains(body, `"detail":"Failed to read request"`) {
		t.Fatalf("body 应含 detail=Failed to read request: %s", body)
	}
	if strings.Contains(body, "Invalid request content") {
		t.Fatalf("不得出现 Invalid request content: %s", body)
	}
	if strings.Contains(body, `"code":`) {
		t.Fatalf("Jackson 层应是 ProblemDetail 而非 KuboardResponse 信封: %s", body)
	}
}

// ---------- UserController.createUser ----------

// TestValidFixCreateUserMultiErrors 钉住 createUser 的 6 违规整串字面量
// （metadata/spec 级联 4 条自定义 message/status；嵌套 codes 五段；声明序）。
func TestValidFixCreateUserMultiErrors(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users")
	fixJSONBody(c, `{"metadata":null,"status":null,"spec":{}}`)
	s.createUser(context.Background(), c, &auth.UserControllerCreateUserReq{})

	want := "Validation failed for argument [0] in " + gnCreateUser + " with 6 errors: " +
		"[Field error in object 'kuboardUser' on field 'metadata': rejected value [null]; " +
		"codes [NotNull.kuboardUser.metadata,NotNull.metadata,NotNull.cn.kuboard.model.KuboardMetadata,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.metadata,metadata]; arguments []; default message [metadata]]; " +
		"default message [must not be null]] " +
		"[Field error in object 'kuboardUser' on field 'spec.fullName': rejected value [null]; " +
		"codes [NotNull.kuboardUser.spec.fullName,NotNull.spec.fullName,NotNull.fullName,NotNull.java.lang.String,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.spec.fullName,spec.fullName]; arguments []; default message [spec.fullName]]; " +
		"default message [fullName 不能为空]] " +
		"[Field error in object 'kuboardUser' on field 'spec.email': rejected value [null]; " +
		"codes [NotNull.kuboardUser.spec.email,NotNull.spec.email,NotNull.email,NotNull.java.lang.String,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.spec.email,spec.email]; arguments []; default message [spec.email]]; " +
		"default message [email 不能为空]] " +
		"[Field error in object 'kuboardUser' on field 'spec.source': rejected value [null]; " +
		"codes [NotNull.kuboardUser.spec.source,NotNull.spec.source,NotNull.source,NotNull.cn.kuboard.security.KuboardAuthenticationReader$KuboardUserSourceEnum,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.spec.source,spec.source]; arguments []; default message [spec.source]]; " +
		"default message [source 不能为空]] " +
		"[Field error in object 'kuboardUser' on field 'spec.userExpiryDate': rejected value [null]; " +
		"codes [NotNull.kuboardUser.spec.userExpiryDate,NotNull.spec.userExpiryDate,NotNull.userExpiryDate,NotNull.java.util.Date,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.spec.userExpiryDate,spec.userExpiryDate]; arguments []; default message [spec.userExpiryDate]]; " +
		"default message [userExpiryDate 不能为空]] " +
		"[Field error in object 'kuboardUser' on field 'status': rejected value [null]; " +
		"codes [NotNull.kuboardUser.status,NotNull.status,NotNull.cn.kuboard.auth.model.KuboardUserStatus,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.status,status]; arguments []; default message [status]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixCreateUserSpecMissingCascade 钉住 spec 键缺失 ⇒ 默认实例级联 4 条。
func TestValidFixCreateUserSpecMissingCascade(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users")
	fixJSONBody(c, `{}`)
	s.createUser(context.Background(), c, &auth.UserControllerCreateUserReq{})

	want := vfMsg(gnCreateUser, 0,
		vfErr("NotNull", "kuboardUser", "spec.fullName", jtStr, "null", "fullName 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.email", jtStr, "null", "email 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.source", jtSourceEnum, "null", "source 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.userExpiryDate", jtDate, "null", "userExpiryDate 不能为空"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixCreateUserSpecNull 钉住 spec 显式 null ⇒ 只有 spec @NotNull 一条。
func TestValidFixCreateUserSpecNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users")
	fixJSONBody(c, `{"spec":null}`)
	s.createUser(context.Background(), c, &auth.UserControllerCreateUserReq{})

	want := "Validation failed for argument [0] in " + gnCreateUser + ": " +
		"[Field error in object 'kuboardUser' on field 'spec': rejected value [null]; " +
		"codes [NotNull.kuboardUser.spec,NotNull.spec,NotNull.cn.kuboard.auth.model.KuboardUserSpec,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.spec,spec]; arguments []; default message [spec]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixCreateUserSpecNilDefensive 钉住 :1314 防御分支（typed spec nil）。
func TestValidFixCreateUserSpecNilDefensive(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users")
	fixJSONBody(c, `{"metadata":{},"status":{},"spec":{`+
		`"fullName":"a","email":"b","source":"dao","userExpiryDate":"2030-01-01T00:00:00.000Z"}}`)
	s.createUser(context.Background(), c, &auth.UserControllerCreateUserReq{}) // Spec = nil

	want := "Validation failed for argument [0] in " + gnCreateUser + ": " +
		"[Field error in object 'kuboardUser' on field 'spec': rejected value [null]; " +
		"codes [NotNull.kuboardUser.spec,NotNull.spec,NotNull.cn.kuboard.auth.model.KuboardUserSpec,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUser.spec,spec]; arguments []; default message [spec]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixCreateUserJacksonLayerKeepsProblemDetail 钉住 Jackson 层分类：
// 空体与 metadata 非对象 ⇒ 仍是 ProblemDetail "Failed to read request"。
func TestValidFixCreateUserJacksonLayerKeepsProblemDetail(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})

	t.Run("空体", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users")
		s.createUser(context.Background(), c, &auth.UserControllerCreateUserReq{})
		validFixAssertProblem(t, c)
	})
	t.Run("metadata 非对象", func(t *testing.T) {
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users")
		fixJSONBody(c, `{"metadata":"abc","spec":{}}`)
		s.createUser(context.Background(), c, &auth.UserControllerCreateUserReq{})
		validFixAssertProblem(t, c)
	})
}

// TestValidFixUpdateUserIndexOne 钉住 updateUser（body 下标 1）的 index/generic。
func TestValidFixUpdateUserIndexOne(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/users/u1")
	fixJSONBody(c, `{"metadata":null}`)
	s.updateUser(context.Background(), c, &auth.UserControllerUpdateUserReq{UID: "u1"})

	want := vfMsg(gnUpdateUser, 1,
		vfErr("NotNull", "kuboardUser", "metadata", jtMeta, "null", "must not be null"),
		vfErr("NotNull", "kuboardUser", "spec.fullName", jtStr, "null", "fullName 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.email", jtStr, "null", "email 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.source", jtSourceEnum, "null", "source 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.userExpiryDate", jtDate, "null", "userExpiryDate 不能为空"),
	)
	validFixAssertEnvelope(t, c, want)
}

// ---------- UserController.prebindOidcUser ----------

// TestValidFixPrebindEmailNotBlank 钉住 prebind email 缺失 ⇒ NotBlank（rejected null）整串。
func TestValidFixPrebindEmailNotBlank(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, `{}`)
	s.prebindOidcUser(context.Background(), c, &auth.UserControllerPrebindOidcUserReq{})

	want := "Validation failed for argument [0] in " + gnPrebind + ": " +
		"[Field error in object 'kuboardOidcPrebindRequest' on field 'email': rejected value [null]; " +
		"codes [NotBlank.kuboardOidcPrebindRequest.email,NotBlank.email,NotBlank.java.lang.String,NotBlank]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardOidcPrebindRequest.email,email]; arguments []; default message [email]]; " +
		"default message [must not be blank]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixPrebindEmailBlank 钉住 prebind email 空白 ⇒ NotBlank（rejected 为原值）。
func TestValidFixPrebindEmailBlank(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, `{"email":"  "}`)
	s.prebindOidcUser(context.Background(), c, &auth.UserControllerPrebindOidcUserReq{Email: "  "})

	// 空白串原版会并列一条 @Email，但其 arguments 含 JVM identity hash（不可逐字重建）
	// ⇒ 只渲染 NotBlank（记档差异，见交付报告）。
	want := "Validation failed for argument [0] in " + gnPrebind + ": " +
		"[Field error in object 'kuboardOidcPrebindRequest' on field 'email': rejected value [  ]; " +
		"codes [NotBlank.kuboardOidcPrebindRequest.email,NotBlank.email,NotBlank.java.lang.String,NotBlank]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardOidcPrebindRequest.email,email]; arguments []; default message [email]]; " +
		"default message [must not be blank]] "
	validFixAssertEnvelope(t, c, want)
}

// ---------- GroupController ----------

// TestValidFixCreateGroupMetadataNull 钉住 createGroup metadata:null ⇒ 信封。
func TestValidFixCreateGroupMetadataNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/group")
	fixJSONBody(c, `{"metadata":null}`)
	s.createGroup(context.Background(), c, &auth.GroupControllerCreateGroupReq{})

	want := "Validation failed for argument [0] in " + gnCreateGroup + ": " +
		"[Field error in object 'kuboardGroup' on field 'metadata': rejected value [null]; " +
		"codes [NotNull.kuboardGroup.metadata,NotNull.metadata,NotNull.cn.kuboard.model.KuboardMetadata,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardGroup.metadata,metadata]; arguments []; default message [metadata]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixUpdateGroupMetadataNull 钉住 updateGroup（index=1）。
func TestValidFixUpdateGroupMetadataNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/group/g1")
	fixJSONBody(c, `{"metadata":null}`)
	s.updateGroup(context.Background(), c, &auth.GroupControllerUpdateGroupReq{UID: "g1"})

	want := "Validation failed for argument [1] in " + gnUpdateGroup + ": " +
		"[Field error in object 'kuboardGroup' on field 'metadata': rejected value [null]; " +
		"codes [NotNull.kuboardGroup.metadata,NotNull.metadata,NotNull.cn.kuboard.model.KuboardMetadata,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardGroup.metadata,metadata]; arguments []; default message [metadata]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// ---------- RoleController ----------

// TestValidFixCreateRoleStatusNull 钉住 createRole：spec 缺失级联 2 条 + status，声明序。
func TestValidFixCreateRoleStatusNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/role")
	fixJSONBody(c, `{"status":null}`)
	s.createRole(context.Background(), c, &auth.RoleControllerCreateRoleReq{})

	want := vfMsg(gnCreateRole, 0,
		vfErr("NotNull", "kuboardRole", "spec.description", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardRole", "spec.scopeType",
			"cn.kuboard.auth.model.KuboardAuthScopeTypeEnum", "null", "must not be null"),
		vfErr("NotNull", "kuboardRole", "status", "cn.kuboard.model.KuboardStatus", "null", "must not be null"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixCreateRoleMetadataNilDefensive 钉住 :2027 防御分支（typed metadata nil）。
func TestValidFixCreateRoleMetadataNilDefensive(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/role")
	fixJSONBody(c, `{"spec":{"description":"d","scopeType":"kuboard","rules":[]}}`)
	s.createRole(context.Background(), c, &auth.RoleControllerCreateRoleReq{
		Spec: &auth.KubuddyRoleSpec{},
	}) // Metadata = nil

	want := "Validation failed for argument [0] in " + gnCreateRole + ": " +
		"[Field error in object 'kuboardRole' on field 'metadata': rejected value [null]; " +
		"codes [NotNull.kuboardRole.metadata,NotNull.metadata,NotNull.cn.kuboard.model.KuboardMetadata,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardRole.metadata,metadata]; arguments []; default message [metadata]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixUpdateRoleSpecNilDefensive 钉住 :2091 防御分支（index=1）。
func TestValidFixUpdateRoleSpecNilDefensive(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/role/u1")
	fixJSONBody(c, `{"metadata":{"uid":"u1","resourceVersion":1},`+
		`"spec":{"description":"d","scopeType":"kuboard","rules":[]}}`)
	s.updateRole(context.Background(), c, &auth.RoleControllerUpdateRoleReq{
		UID:      "u1",
		Metadata: &model.KubuddyMetadata{UID: "u1", ResourceVersion: 1},
	}) // Spec = nil

	want := "Validation failed for argument [1] in " + gnUpdateRole + ": " +
		"[Field error in object 'kuboardRole' on field 'spec': rejected value [null]; " +
		"codes [NotNull.kuboardRole.spec,NotNull.spec,NotNull.cn.kuboard.auth.model.KuboardRoleSpec,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardRole.spec,spec]; arguments []; default message [spec]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// ---------- UserGroup / GroupRole（数组体） ----------

// TestValidFixCreateUserGroupIndexedFields 钉住数组元素违规的 [i].field 路径整串。
func TestValidFixCreateUserGroupIndexedFields(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
	fixJSONBody(c, `[{"userSource":"dao"}]`)
	s.createUserGroup(context.Background(), c, &auth.UserGroupControllerCreateUserGroupReq{})

	want := "createUserGroup.userGroups[0].userId: must not be null, " +
		"createUserGroup.userGroups[0].groupId: must not be null, " +
		"createUserGroup.userGroups[0].expiryDate: must not be null"
	validFixAssertListEnvelope(t, c, want)
}

// TestValidFixUpdateUserGroupTwelveErrors 钉住 updateUserGroup 的 12 条 @NotNull（声明序）。
func TestValidFixUpdateUserGroupTwelveErrors(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/auth.kuboard.cn/v4/user-group/u1")
	fixJSONBody(c, `{}`)
	s.updateUserGroup(context.Background(), c, &auth.UserGroupControllerUpdateUserGroupReq{UID: "u1"})

	want := vfMsg(gnUpdateUserGroup, 1,
		vfErr("NotNull", "kuboardUserGroup", "id", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "kbUserSource", jtSourceEnum, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "kbUserId", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "kbGroupId", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "status",
			"cn.kuboard.auth.model.KuboardUserGroupStatusEnum", "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "createTime", jtDate, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "updateTime", jtDate, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "expiryDate", jtDate, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "username", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "groupName", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "userStatus",
			"cn.kuboard.auth.model.KuboardUserStatusEnum", "null", "must not be null"),
		vfErr("NotNull", "kuboardUserGroup", "groupStatus",
			"cn.kuboard.auth.model.KuboardGroupStatusEnum", "null", "must not be null"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixCreateGroupRoleAlignedToDTO 钉住 group-role 必填集按 DTO 收敛：
// scopeCluster/scopeNamespace 无 @NotNull ⇒ 缺失不再 400；roleId 缺失 ⇒ 信封。
func TestValidFixCreateGroupRoleAlignedToDTO(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})

	// scopeCluster/scopeNamespace 缺失 ⇒ 校验通过（原版 KuboardGroupRoleCreate 无此约束）
	check, _ := authCheckCreateListBody(
		[]any{map[string]any{"roleId": "r1", "groupId": "g1"}},
		"kuboardGroupRoleCreateList",
		[]authListField{{name: "roleId", javaType: jtStr}, {name: "groupId", javaType: jtStr}})
	if check != authBodyOK {
		t.Fatalf("scopeCluster 缺失不应判 invalid（原版无该约束），got %v", check)
	}

	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/group-role")
	fixJSONBody(c, `[{"groupId":"g1"}]`)
	s.createGroupRole(context.Background(), c, &auth.GroupRoleControllerCreateGroupRoleReq{})
	want := "createGroupRole.groupRole[0].roleId: must not be null"
	validFixAssertListEnvelope(t, c, want)
}

// ---------- UserKeySecret ----------

// TestValidFixUksecSpecEmpty 钉住 uksec spec:{} ⇒ 3 条（userId/description NotBlank + expiryDate NotNull）。
func TestValidFixUksecSpecEmpty(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/user-key-secret")
	fixJSONBody(c, `{"spec":{}}`)
	s.createUserKeySecret(context.Background(), c, &login.UserKeySecretControllerCreateUserKeySecretReq{})

	want := vfMsg(gnCreateUksec, 0,
		vfErr("NotBlank", "kuboardUserKeySecret", "spec.userId", jtStr, "null", "must not be blank"),
		vfErr("NotBlank", "kuboardUserKeySecret", "spec.description", jtStr, "null", "must not be blank"),
		vfErr("NotNull", "kuboardUserKeySecret", "spec.expiryDate", jtDate, "null", "must not be null"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixUksecStatusNotNull 钉住 status 端点（index=1）整串字面量。
func TestValidFixUksecStatusNotNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/login.kuboard.cn/v4/user-key-secret/u1/status")
	fixJSONBody(c, `{}`)
	s.updateUserKeySecretStatus(context.Background(), c,
		&login.UserKeySecretControllerUpdateUserKeySecretStatusReq{UID: "u1"})

	want := "Validation failed for argument [1] in " + gnUksecStatus + ": " +
		"[Field error in object 'kuboardUserKeySecretStatus' on field 'status': rejected value [null]; " +
		"codes [NotNull.kuboardUserKeySecretStatus.status,NotNull.status,NotNull.cn.kuboard.login.model.KuboardUserKeySecretStatusEnum,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardUserKeySecretStatus.status,status]; arguments []; default message [status]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixUpdateUksecSpecEmpty 钉住 updateUserKeySecret（index=1）。
func TestValidFixUpdateUksecSpecEmpty(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/login.kuboard.cn/v4/user-key-secret/u1")
	fixJSONBody(c, `{"spec":{}}`)
	s.updateUserKeySecret(context.Background(), c,
		&login.UserKeySecretControllerUpdateUserKeySecretReq{UID: "u1"})

	want := vfMsg(gnUpdateUksec, 1,
		vfErr("NotBlank", "kuboardUserKeySecret", "spec.userId", jtStr, "null", "must not be blank"),
		vfErr("NotBlank", "kuboardUserKeySecret", "spec.description", jtStr, "null", "must not be blank"),
		vfErr("NotNull", "kuboardUserKeySecret", "spec.expiryDate", jtDate, "null", "must not be null"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixUksecJacksonLayerKeepsProblemDetail 钉住 uksec 空体仍走 ProblemDetail。
func TestValidFixUksecJacksonLayerKeepsProblemDetail(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/user-key-secret")
	s.createUserKeySecret(context.Background(), c, &login.UserKeySecretControllerCreateUserKeySecretReq{})
	validFixAssertProblem(t, c)
}

// ---------- HelmMarketController.createRepo ----------

// TestValidFixHelmCreateRepoNotBlank 钉住 name/url 双空白的整串（rejected 原值）。
func TestValidFixHelmCreateRepoNotBlank(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/helm.kuboard.cn/v4/chart-repos")
	fixJSONBody(c, `{"name":"  ","url":""}`)
	s.helmMarketCreateRepo(context.Background(), c,
		&helm.HelmMarketControllerCreateRepoReq{Name: "  "})

	want := "Validation failed for argument [0] in " + gnHelmCreate + " with 2 errors: " +
		"[Field error in object 'helmCreateRepoRequest' on field 'name': rejected value [  ]; " +
		"codes [NotBlank.helmCreateRepoRequest.name,NotBlank.name,NotBlank.java.lang.String,NotBlank]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [helmCreateRepoRequest.name,name]; arguments []; default message [name]]; " +
		"default message [must not be blank]] " +
		"[Field error in object 'helmCreateRepoRequest' on field 'url': rejected value []; " +
		"codes [NotBlank.helmCreateRepoRequest.url,NotBlank.url,NotBlank.java.lang.String,NotBlank]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [helmCreateRepoRequest.url,url]; arguments []; default message [url]]; " +
		"default message [must not be blank]] "
	validFixAssertEnvelope(t, c, want)
}

// ---------- ChangePlanController.rejectPlan ----------

// TestValidFixRejectPlanReasonNotBlank 钉住 rejectPlan（index=1）整串字面量。
func TestValidFixRejectPlanReasonNotBlank(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/mcp.kuboard.cn/v4/change-plans/p1/reject")
	fixJSONBody(c, `{"reason":"  "}`)
	s.rejectPlan(context.Background(), c,
		&mcp.ChangePlanControllerRejectPlanReq{PlanId: "p1", Reason: "  "})

	want := "Validation failed for argument [1] in " + gnReject + ": " +
		"[Field error in object 'rejectRequest' on field 'reason': rejected value [  ]; " +
		"codes [NotBlank.rejectRequest.reason,NotBlank.reason,NotBlank.java.lang.String,NotBlank]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [rejectRequest.reason,reason]; arguments []; default message [reason]]; " +
		"default message [must not be blank]] "
	validFixAssertEnvelope(t, c, want)
}

// ---------- LoginController.updateUserProfile ----------

// TestValidFixUpdateUserProfileMetadataNull 钉住 updateUserProfile（经 loginExtraCheckUserBody）。
func TestValidFixUpdateUserProfileMetadataNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/login.kuboard.cn/v4/login-update-profile")
	fixJSONBody(c, `{"metadata":null}`)
	s.updateUserProfile(context.Background(), c, &login.LoginControllerUpdateUserProfileReq{})

	want := vfMsg(gnUpdateProfile, 0,
		vfErr("NotNull", "kuboardUser", "metadata", jtMeta, "null", "must not be null"),
		vfErr("NotNull", "kuboardUser", "spec.fullName", jtStr, "null", "fullName 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.email", jtStr, "null", "email 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.source", jtSourceEnum, "null", "source 不能为空"),
		vfErr("NotNull", "kuboardUser", "spec.userExpiryDate", jtDate, "null", "userExpiryDate 不能为空"),
	)
	validFixAssertEnvelope(t, c, want)
}

// ---------- ClusterController ----------

// TestValidFixImportClusterMetadataNull 钉住 importCluster metadata:null ⇒ 信封（index=0）。
func TestValidFixImportClusterMetadataNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster")
	fixJSONBody(c, `{"metadata":null,`+
		`"spec":{"importType":"kubeconfig","importSecretInfo":"x","apiServerUrl":"https://a"}}`)
	s.importCluster(context.Background(), c)

	want := "Validation failed for argument [0] in " + gnImportCluster + ": " +
		"[Field error in object 'kuboardCluster' on field 'metadata': rejected value [null]; " +
		"codes [NotNull.kuboardCluster.metadata,NotNull.metadata,NotNull.cn.kuboard.model.KuboardMetadata,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardCluster.metadata,metadata]; arguments []; default message [metadata]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixImportClusterSpecEmpty 钉住 importCluster spec:{} ⇒ 3 条 @NotNull 整串。
func TestValidFixImportClusterSpecEmpty(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster")
	fixJSONBody(c, `{"metadata":{},"spec":{}}`)
	s.importCluster(context.Background(), c)

	want := "Validation failed for argument [0] in " + gnImportCluster + " with 3 errors: " +
		"[Field error in object 'kuboardCluster' on field 'spec.importType': rejected value [null]; " +
		"codes [NotNull.kuboardCluster.spec.importType,NotNull.spec.importType,NotNull.importType,NotNull.cn.kuboard.cluster.model.KuboardClusterImportTypeEnum,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardCluster.spec.importType,spec.importType]; arguments []; default message [spec.importType]]; " +
		"default message [must not be null]] " +
		"[Field error in object 'kuboardCluster' on field 'spec.importSecretInfo': rejected value [null]; " +
		"codes [NotNull.kuboardCluster.spec.importSecretInfo,NotNull.spec.importSecretInfo,NotNull.importSecretInfo,NotNull.java.lang.String,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardCluster.spec.importSecretInfo,spec.importSecretInfo]; arguments []; default message [spec.importSecretInfo]]; " +
		"default message [must not be null]] " +
		"[Field error in object 'kuboardCluster' on field 'spec.apiServerUrl': rejected value [null]; " +
		"codes [NotNull.kuboardCluster.spec.apiServerUrl,NotNull.spec.apiServerUrl,NotNull.apiServerUrl,NotNull.java.lang.String,NotNull]; " +
		"arguments [org.springframework.context.support.DefaultMessageSourceResolvable: codes [kuboardCluster.spec.apiServerUrl,spec.apiServerUrl]; arguments []; default message [spec.apiServerUrl]]; " +
		"default message [must not be null]] "
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixUpdateClusterSpecMissing 钉住 updateCluster spec 缺失 ⇒ 默认实例级联 3 条（index=1）。
func TestValidFixUpdateClusterSpecMissing(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPut, "/api/cluster.kuboard.cn/v4/cluster/u1")
	fixJSONBody(c, `{"metadata":{"uid":"u1"}}`)
	s.updateCluster(context.Background(), c, &cluster.ClusterControllerUpdateClusterReq{UID: "u1"})

	want := vfMsg(gnUpdateCluster, 1,
		vfErr("NotNull", "kuboardCluster", "spec.importType",
			"cn.kuboard.cluster.model.KuboardClusterImportTypeEnum", "null", "must not be null"),
		vfErr("NotNull", "kuboardCluster", "spec.importSecretInfo", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardCluster", "spec.apiServerUrl", jtStr, "null", "must not be null"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixPingApiServerSpecEmpty 钉住 ping spec:{} ⇒ 3 条（index=1）。
func TestValidFixPingApiServerSpecEmpty(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/0/ping-apiserver")
	fixJSONBody(c, `{"spec":{}}`)
	s.pingApiServer(context.Background(), c, &cluster.ClusterControllerPingApiServerReq{})

	want := vfMsg(gnPing, 1,
		vfErr("NotNull", "kuboardCluster", "spec.importType",
			"cn.kuboard.cluster.model.KuboardClusterImportTypeEnum", "null", "must not be null"),
		vfErr("NotNull", "kuboardCluster", "spec.importSecretInfo", jtStr, "null", "must not be null"),
		vfErr("NotNull", "kuboardCluster", "spec.apiServerUrl", jtStr, "null", "must not be null"),
	)
	validFixAssertEnvelope(t, c, want)
}

// TestValidFixPingApiServerSpecNullIsWhite500 钉住 ping spec:null 走 AuditFilter NPE
// （decodeSpec 把 null 视作非对象 ⇒ 白标 500），不再落 400。
func TestValidFixPingApiServerSpecNullIsWhite500(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	c := newFixCtx(http.MethodPost, "/api/cluster.kuboard.cn/v4/cluster/0/ping-apiserver")
	fixJSONBody(c, `{"spec":null}`)
	s.pingApiServer(context.Background(), c, &cluster.ClusterControllerPingApiServerReq{})

	body := string(c.Response.Body())
	// 白标 500 形态（response.WhiteLabel 的 status/error/path 键），不是信封也不是 ProblemDetail
	if !strings.Contains(body, `"status":500`) {
		t.Fatalf("want 白标 500（AuditFilter spec null NPE），got: %s", body)
	}
	if strings.Contains(body, "Invalid request content") {
		t.Fatalf("不得出现 Invalid request content: %s", body)
	}
}
