package service

// CdController 的 2 条路由实现。
//
// 对应原实现的 cn.kuboard.k8s.cd.CdController：
//
//	updateImageTag  POST /api/cd.kuboard.cn/v4/update-image-tag
//	restartWorkload POST /api/cd.kuboard.cn/v4/restart-workload
//
// ⚠️ **原版有一个必须复刻的"坑"**：AuditFilter 在处理 cd.kuboard.cn 分组时会把
// 请求体当 Map 读，并直接 `reqObj.get("cluster").toString()` ——
// 请求体缺 cluster / namespace / kind / name 任一字段时抛 **NPE**，
// NPE 发生在 Filter 层 ⇒ 逃过 @ControllerAdvice ⇒ 由容器 /error 兜底 ⇒
// **500 + Spring 默认错误体**（不是 KuboardResponse 信封）：
//
//	{"timestamp":"…","status":500,"error":"Internal Server Error","path":"/api/cd.kuboard.cn/v4/update-image-tag"}
//
// 同样的 500 也出现在「请求体不是合法 JSON 对象」时（AuditFilter 的
// KbObjectMapper.readObject 抛异常）。
//
// 另外 kind 是 Java 枚举（deployments / statefulsets / daemonsets），
// 取值非法 ⇒ Jackson 反序列化失败 ⇒ 400 + RFC 7807 ProblemDetail。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// ---------------------------------------------------------------------------
// 以下为本批 5 个新文件共享的私有辅助（不改 pkg/**，能力自备）。
// ---------------------------------------------------------------------------

// problemAcceptHeader 是原版 ProblemDetail 响应里的 Accept 头（实测常量）。
const problemAcceptHeader = "application/json, application/yaml, application/*+json"

// emitProblemDetail 输出 RFC 7807 ProblemDetail（对齐原版 Spring 框架层错误）。
//
// 原版形态（实测）：Content-Type application/problem+json + 安全 6 头
// + Accept: application/json, application/yaml, application/*+json
// + Content-Length 交付（无 Vary、无 Server）；body 字段顺序
// type / title / status / detail / instance。
//
// ⚠️ 不用 pkg/problem.Write：它经 c.JSON 渲染，Content-Type 会被
// 覆盖成 application/json; charset=utf-8，与原版不符。
func emitProblemDetail(c *app.RequestContext, status int, title, detail string) {
	body := []byte(`{"type":"about:blank","title":` + nodeShellJSONString(title) +
		`,"status":` + strconv.Itoa(status) +
		`,"detail":` + nodeShellJSONString(detail) +
		`,"instance":` + nodeShellJSONString(string(c.Request.URI().Path())) + `}`)
	response.Emit(c, response.Shape{
		Status: status,
		CT:     "application/problem+json",
		Body:   body,
		Mode:   response.ModeCL,
		Extra:  [][2]string{{"Accept", problemAcceptHeader}},
	})
}

// emitErrorBody 输出 KuboardResponse 错误信封（message/code/timestamp，与原版字段序一致）。
func emitErrorBody(c *app.RequestContext, status, code int, msg string) {
	response.Emit(c, response.Shape{
		Status: status, CT: "application/json", Vary: "accept-encoding",
		Body: []byte(`{"message":` + nodeShellJSONString(msg) +
			`,"code":` + strconv.Itoa(code) +
			`,"timestamp":"` + response.NowStamp() + `"}`),
		Mode: response.ModeChunked,
	})
}

// jsonRequestContentType 复刻 Spring 消息转换器的 Content-Type 判定。
//
// 返回 true 表示放行；false 表示响应已写回。规则（原版实测）：
//   - CT 存在但非 application/json 或 application/*+json ⇒ 415，
//     detail 里的 mime 小写、无 charset 参数时补 ";charset=UTF-8"
//   - 无 CT 且 body 非空 ⇒ 415 'application/octet-stream'
//   - 无 CT 且 body 空 ⇒ 400 "Failed to read request"
func jsonRequestContentType(c *app.RequestContext, bodyPresent bool) bool {
	raw := strings.TrimSpace(string(c.Request.Header.ContentType()))
	if raw == "" {
		if !bodyPresent {
			emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return false
		}
		emitProblemDetail(c, http.StatusUnsupportedMediaType, "Unsupported Media Type",
			"Content-Type 'application/octet-stream' is not supported.")
		return false
	}
	if !ctMediaTypeParseable(raw) {
		// 原版：CT 解析失败 ⇒ InvalidMediaTypeException ⇒
		// 415 ProblemDetail detail="Could not parse Content-Type."（实测）
		emitProblemDetail(c, http.StatusUnsupportedMediaType, "Unsupported Media Type",
			"Could not parse Content-Type.")
		return false
	}
	mime := strings.TrimSpace(strings.SplitN(raw, ";", 2)[0])
	lower := strings.ToLower(mime)
	ok := strings.HasPrefix(lower, "application/") &&
		(lower == "application/json" || strings.HasSuffix(lower, "+json"))
	if ok {
		return true
	}
	params := strings.Split(raw, ";")[1:]
	joined := ""
	hasCharset := false
	var joinedSb113 strings.Builder
	for _, p := range params {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(p), "charset=") {
			hasCharset = true
		}
		joinedSb113.WriteString(";" + p)
	}
	joined += joinedSb113.String()
	if !hasCharset {
		joined += ";charset=UTF-8"
	}
	emitProblemDetail(c, http.StatusUnsupportedMediaType, "Unsupported Media Type",
		"Content-Type '"+lower+joined+"' is not supported.")
	return false
}

// jsonObjectBody 读取请求体并要求是 JSON 对象。
//
// 空 body / 字面量 null / 非对象 / 坏 JSON ⇒ false
// （原版 @RequestBody 绑定失败 ⇒ 400 "Failed to read request"）。
func jsonObjectBody(c *app.RequestContext) (map[string]any, bool) {
	raw := bytes.TrimSpace(c.Request.Body())
	if len(raw) == 0 {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

// bodyScalarString 按 Jackson 的标量强转规则取字符串值。
//
// 字符串原样；布尔/数字转字符串；对象/数组 ⇒ ok=false
// （Jackson 无法把对象/数组绑到 String 字段 ⇒ 400 "Failed to read request"）。
func bodyScalarString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case bool, float64:
		return fmt.Sprint(t), true
	}
	return "", false
}

// bodyStringField 取字符串字段；缺失/null ⇒ ""（绑定语义见 bodyScalarString）。
func bodyStringField(m map[string]any, key string) (string, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", true
	}
	return bodyScalarString(v)
}

func init() {
	Register("CdController.updateImageTag", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().cdUpdateImageTag(ctx, c, req)
	})
	Register("CdController.restartWorkload", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().cdRestartWorkload(ctx, c, req)
	})
}

// cdWorkloadKinds 是原 WorkloadKindEnum 的全部取值。
var cdWorkloadKinds = map[string]bool{
	"deployments":  true,
	"statefulsets": true,
	"daemonsets":   true,
}

// errCdImagesNPE 是原版 updateImageTag 在 images 缺失时抛出的 NPE 等价信号。
//
// 原 CdService.java:127,137 在容器循环里执行 req.getImages().entrySet()，images 为
// null ⇒ NPE；Java 17+（JEP 358）的 getMessage() 文案固定为此串。NPE 抛在控制器
// 方法内（非 Filter 层）⇒ 走 KuboardExceptionHandler 的 Exception 分支 ⇒ 500 +
// KuboardResponse 信封（不是 AuditFilter 那种逃过 advice 的白标 500）。
var errCdImagesNPE = errors.New(
	`Cannot invoke "java.util.Map.entrySet()" because the return value of "cn.kuboard.k8s.cd.model.UpdateImageTagRequest.getImages()" is null`)

// errCdGetChildNPE 是原版 CdService.updateImageTag 的 getChild 链在 spec/template
// 缺失时的 JEP 358 NPE 文案（CdService.java:119-121）：
//
//	spec 缺失    ⇒ getChild(workload,"spec") 返回 null ⇒ 下一层 getChild(null,…)
//	               在 parent.get 处 NPE（触发点在 getChild 方法内）；
//	tmpl 缺失    ⇒ 同上，NPE 在第三层 getChild。
//
// 文案用 JDK 17（原版运行时，fat jar manifest Created-By: 17.0.18）复刻原方法
// 实测所得；原工程带调试信息编译（仓内既有 NPE 文案均含形参名，golden 实证），
// 故参数名 "parent" 会出现。
var errCdGetChildNPE = errors.New(`Cannot invoke "java.util.Map.get(Object)" because "parent" is null`)

// errCdPodSpecNPE 是 template.spec 缺失时的 JEP 358 NPE 文案：第三层 getChild
// 返回 null（其 parent 非空、不 NPE）⇒ podTemplateSpec.getOrDefault 处解引用 null。
// 同上 JDK 17 实测。
var errCdPodSpecNPE = errors.New(`Cannot invoke "java.util.Map.getOrDefault(Object, Object)" because "podTemplateSpec" is null`)

// cdEndpoint 描述 @RequestBody 校验错误里引用的控制器方法坐标。
//
// 对齐原版 MethodParameter.toGenericString()（方法签名）与
// Conventions.getVariableNameForParameter()（binding 对象名＝类名首字母小写）。
type cdEndpoint struct {
	method  string // CdController 方法名
	reqType string // 请求类型全限定名
	objName string // 校验错误里的 object name
}

var (
	cdUpdateImageTagEP = cdEndpoint{
		method:  "updateImageTag",
		reqType: "cn.kuboard.k8s.cd.model.UpdateImageTagRequest",
		objName: "updateImageTagRequest",
	}
	cdRestartWorkloadEP = cdEndpoint{
		method:  "restartWorkload",
		reqType: "cn.kuboard.k8s.cd.model.RestartWorkloadRequest",
		objName: "restartWorkloadRequest",
	}
)

// cdAuditRequiredFields 是原 AuditFilter 在 cd.kuboard.cn 分组里无保护解引用的字段。
var cdAuditRequiredFields = []string{"cluster", "namespace", "kind", "name"}

// cdRequestBody 解析原始请求体。
func cdRequestBody(c *app.RequestContext) (map[string]any, bool) {
	var m map[string]any
	raw := c.Request.Body()
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	return m, true
}

// cdAuditApplies 复刻原 AuditFilter 的读体条件（AuditFilter.java:107-108）。
//
//	String reqContentType = request.getContentType();
//	if (reqContentType == null || reqContentType.contains("text") || reqContentType.contains("json"))
//
// ⇒ 头缺席（null）⇒ 读体；头存在 ⇒ 只有值里含 "text" 或 "json" 才读体
// （**空值 "" 不含 ⇒ 不读**；contains 大小写敏感，与 Java String.contains 一致）。
//
// 后果（ISSUE-075 实测）：CT 为 form / application/octet-stream / 空值时
// 审计**不读体** ⇒ 请求直接落消息转换器 ⇒ 415，而不是审计 NPE 的 500。
func cdAuditApplies(c *app.RequestContext) bool {
	if !requestCTPresent(c) {
		return true
	}
	ct := string(c.Request.Header.ContentType())
	return strings.Contains(ct, "text") || strings.Contains(ct, "json")
}

// cdAuditGuard 复刻原 AuditFilter 的 NPE 行为。
//
// 返回 true 表示请求已经被"拦截"并已写回响应。
func cdAuditGuard(c *app.RequestContext, body map[string]any, bodyOK bool) bool {
	if !cdAuditApplies(c) {
		// 原版：该 Content-Type 不进 AuditFilter 的读体分支 ⇒ 审计不碰请求体
		// ⇒ 后面直接落消息转换器（415）。
		return false
	}
	if !bodyOK {
		// 请求体不是合法 JSON 对象 ⇒ AuditFilter 读体失败 ⇒ 500 白标
		response.WhiteLabel(c, http.StatusInternalServerError, "Internal Server Error",
			string(c.Request.URI().Path()), false, false, response.ModeChunked)
		return true
	}
	for _, f := range cdAuditRequiredFields {
		v, ok := body[f]
		if !ok || v == nil {
			response.WhiteLabel(c, http.StatusInternalServerError, "Internal Server Error",
				string(c.Request.URI().Path()), false, false, response.ModeChunked)
			return true
		}
	}
	return false
}

// cdDryRun 取 dryRun 查询参数（原版只有查询参数生效，请求体里的 dryRun 被忽略）。
func cdDryRun(c *app.RequestContext) bool {
	v := c.Query("dryRun")
	if v == "" {
		return false
	}
	return strings.EqualFold(v, "true")
}

// cdCheckKind 校验 kind 枚举；非法 ⇒ 400 ProblemDetail（对齐原 HttpMessageNotReadable）。
func cdCheckKind(c *app.RequestContext, kind string) bool {
	if cdWorkloadKinds[kind] {
		return true
	}
	emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
	return false
}

// cdReadFields 按 Jackson 规则从请求体取 4 个必填字段 + images。
//
// 取值失败（对象/数组绑到字符串字段、images 形态不对）⇒ 400 "Failed to read request"
// （对齐原 @RequestBody 反序列化失败）。images 缺失/null ⇒ nil。
func cdReadFields(c *app.RequestContext, body map[string]any) (cluster, namespace, kind, name string, images map[string]string, ok bool) {
	ok = true
	for _, f := range []struct {
		key string
		dst *string
	}{{"cluster", &cluster}, {"namespace", &namespace}, {"kind", &kind}, {"name", &name}} {
		v, good := bodyStringField(body, f.key)
		if !good {
			ok = false
			break
		}
		*f.dst = v
	}
	if ok {
		if raw, exists := body["images"]; exists && raw != nil {
			m, good := raw.(map[string]any)
			if !good {
				ok = false
			} else {
				images = map[string]string{}
				for k := range m {
					s, good := bodyStringField(m, k)
					if !good {
						ok = false
						break
					}
					images[k] = s
				}
			}
		}
	}
	if !ok {
		emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
	}
	return
}

// generic 返回原版 MethodParameter.toGenericString() 形态的方法签名。
func (ep cdEndpoint) generic() string {
	return "public cn.kuboard.model.KuboardResponse<?> cn.kuboard.k8s.cd.CdController." +
		ep.method + "(" + ep.reqType + ",java.lang.Boolean)"
}

// cdFieldError 构造单条 FieldError.toString()（Spring 6.1 FieldError.java:124-130）：
//
//   - codes 由 DefaultMessageCodesResolver 按「code.objectName.field / code.field /
//     code.fieldType / code」四段生成（fieldType 取约束对应类型：NotBlank=
//     java.lang.String、NotNull=字段声明类型 FQN）；
//   - arguments[0] 是 getResolvableField 的 DefaultMessageSourceResolvable，其 toString
//     带类名前缀（DefaultMessageSourceResolvable.toString）；单属性约束除 message/
//     groups/payload 外无属性 ⇒ 后续无附加参数；
//   - default message 取 Hibernate 英文默认文案（原版随 Accept-Language 本地化，
//     该差异在交付报告标注）。
func cdFieldError(ep cdEndpoint, constraint, javaType, field, rejected, defMsg string) string {
	codes := constraint + "." + ep.objName + "." + field +
		"," + constraint + "." + field +
		"," + constraint + "." + javaType +
		"," + constraint
	args := "org.springframework.context.support.DefaultMessageSourceResolvable: codes [" +
		ep.objName + "." + field + "," + field + "]; arguments []; default message [" + field + "]"
	return "Field error in object '" + ep.objName + "' on field '" + field +
		"': rejected value [" + rejected + "]; codes [" + codes +
		"]; arguments [" + args + "]; default message [" + defMsg + "]"
}

// cdNotBlankFieldError @NotBlank（CdRequest.cluster/namespace/name）。
func cdNotBlankFieldError(ep cdEndpoint, field, rejected string) string {
	return cdFieldError(ep, "NotBlank", "java.lang.String", field, rejected, "must not be blank")
}

// cdCheckNotBlank 复刻 CdRequest(cluster/namespace/name) 的 @NotBlank bean 校验。
//
// 原版链路：Jackson 读体（含 kind 枚举）成功后，RequestResponseBodyMethodProcessor
// 才触发 @Valid 校验抛 MethodArgumentNotValidException，由
// KuboardExceptionHandler.handleMethodArgumentNotValid（KuboardExceptionHandler.java:
// 168-184）渲染成 **400 + KuboardResponse 信封**（message＝异常 getMessage()），
// 不是 ProblemDetail "Failed to read request"（那只属于 HttpMessageNotReadable，
// 即 kind 枚举读取失败，已由 cdCheckKind 承担）。
//
// 因此调用点必须排在 cdCheckKind 之后、鉴权之前（与原版「读体⇒校验⇒控制器方法」
// 的次序一致）。kind 不列入：空串/非法值在 cdCheckKind 拦（读体失败，先于 bean
// 校验）；**缺失/null 在 cdAuditGuard 就已 500**（原 AuditFilter 无保护解引用先于
// DispatcherServlet ⇒ bean 校验永远轮不到 kind 缺失这一支）。
//
// 只收 cluster/namespace/name 且保持其声明相对序（kind 缺失到不了这里，
// 空串/非法值在 cdCheckKind 已拦）⇒ 多违规时 message 顺序与 Hibernate 一致。
func cdCheckNotBlank(c *app.RequestContext, ep cdEndpoint, cluster, namespace, name string) bool {
	fields := [...]struct {
		field string
		val   string
	}{{"cluster", cluster}, {"namespace", namespace}, {"name", name}}
	errs := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.TrimSpace(f.val) == "" {
			errs = append(errs, cdNotBlankFieldError(ep, f.field, f.val))
		}
	}
	if len(errs) == 0 {
		return true
	}
	// 对齐 MethodArgumentNotValidException.getMessage()（Spring 6.1 源码）。
	var msg strings.Builder
	msg.WriteString("Validation failed for argument [0] in " + ep.generic())
	if len(errs) > 1 {
		_, _ = fmt.Fprintf(&msg, " with %d errors", len(errs))
	}
	msg.WriteString(": ")
	for _, e := range errs {
		msg.WriteString("[" + e + "] ")
	}
	response.Fail(c, http.StatusBadRequest, msg.String())
	return false
}

// cdCheckAuthority 对齐原 CdService.checkAuthority：
// 命名空间级、group=apps、resource=kind、verb=update。
func (s *Services) cdCheckAuthority(ctx context.Context, clusterID, namespace, kind string) bool {
	u := auth.FromContext(ctx)
	if u == nil {
		return false
	}
	authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
	if err != nil {
		return false
	}
	return authority.Evaluate(&authz.ApiResource{
		ScopeType:  authz.ScopeNamespace,
		Group:      "apps",
		Resource:   kind,
		Verb:       authz.VerbUpdate,
		Cluster:    clusterID,
		Namespace:  namespace,
		Acceptable: true,
	})
}

// cdClusterClient 取集群客户端；集群不存在时返回 404 文案。
func (s *Services) cdClusterClient(clusterID string) (*cluster.Client, int, string) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, http.StatusNotFound, "cluster.kuboard.cn/v4/Cluster/" + clusterID + " is not found."
	}
	cl, err := cluster.BuildClient(&row)
	if err != nil {
		return nil, http.StatusInternalServerError, err.Error()
	}
	return cl, 0, ""
}

// cdDo 对集群 apiserver 发一次请求，返回状态码与响应体。
func cdDo(cl *cluster.Client, method, url, contentType string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, cl.Host+url, reader)
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// cdFailCluster 按原 RestClientResponseException 的传播路径渲染集群 HTTP 错误：
// 4xx ⇒ HttpClientErrorException ⇒ 502 + "targetUrl/response" 文案；
// 5xx ⇒ HttpServerErrorException ⇒ 落 Exception handler ⇒ 500 + 仅状态行（无响应体）。
//
// 证据两侧：KuboardExceptionHandler.java:74-97（4xx 分支 :87-89 在请求上下文里
// 无条件把 message 改写成 "<状态行> targetUrl: <请求URI> response: <响应体>"）；
// HttpStatusCodeException.getMessage() 只有 "<状态码> <状态行>"（不含 body），
// 5xx 无专用 handler ⇒ 落 :143-166 Exception 分支 ⇒ 500。
//
// 直接复用同包 nodeInfoFailUpstream（node_info 上轮已按原版核过口径），避免两处
// 文案漂移——它需要的 (status, detail) 正是本函数的入参。
func cdFailCluster(c *app.RequestContext, status int, raw []byte) {
	nodeInfoFailUpstream(c, &nodeInfoUpstreamError{status: status, detail: string(raw)})
}

// ---------------------------------------------------------------------------
// POST /api/cd.kuboard.cn/v4/update-image-tag
// ---------------------------------------------------------------------------

// cdUpdateImageTag 实现更新工作负载镜像标签。
//
// 请求字段不取 hz 绑定结果而取原始 body：原版 @RequestBody 支持任意
// application/*+json 的 Content-Type，而 hz 胶水只在 application/json 时绑定。
func (s *Services) cdUpdateImageTag(ctx context.Context, c *app.RequestContext, req any) {
	body, bodyOK := cdRequestBody(c)
	if cdAuditGuard(c, body, bodyOK) {
		return
	}
	if !jsonRequestContentType(c, true) {
		return
	}
	cluster, namespace, kind, name, images, ok := cdReadFields(c, body)
	if !ok {
		return
	}
	// 原版顺序：Jackson 读体（含 kind 枚举）⇒ @Valid bean 校验 ⇒ 控制器方法体。
	// kind 缺失已在 cdAuditGuard 500（AuditFilter 先于读体），此处 kind 恒有值。
	if !cdCheckKind(c, kind) {
		return
	}
	if !cdCheckNotBlank(c, cdUpdateImageTagEP, cluster, namespace, name) {
		return
	}
	if !s.cdCheckAuthority(ctx, cluster, namespace, kind) {
		response.Fail(c, http.StatusForbidden,
			"You are not authorized to update deployments in namespace ["+namespace+"], cluster ["+cluster+"].")
		return
	}

	dryRun := cdDryRun(c)
	cl, status, msg := s.cdClusterClient(cluster)
	if status != 0 {
		response.Fail(c, status, msg)
		return
	}

	url := "/apis/apps/v1/namespaces/" + namespace + "/" + kind + "/" + name
	writeURL := url
	if dryRun {
		writeURL += "?dryRun=All"
	}

	// ---- 读现有工作负载 ----
	var workload map[string]any
	code, raw, err := cdDo(cl, http.MethodGet, url, "", nil)
	if err != nil {
		cdFailUpstreamIO(c, err)
		return
	}
	if code >= 400 {
		if !dryRun || code != http.StatusUnprocessableEntity {
			cdFailCluster(c, code, raw)
			return
		}
	} else {
		if err := json.Unmarshal(raw, &workload); err != nil {
			response.Fail(c, http.StatusInternalServerError, "解析工作负载失败: "+err.Error())
			return
		}
	}

	if workload == nil {
		if !dryRun {
			response.Fail(c, http.StatusNotFound, kind+" "+name+" is not found.")
			return
		}
	} else {
		if err := cdApplyImages(workload, images); err != nil {
			// 原版 NPE 抛在控制器方法内 ⇒ KuboardExceptionHandler(Exception)
			// ⇒ 500 + KuboardResponse 信封（message 为 JEP 358 文案）。
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
	}

	// ---- 写回 ----
	var putBody []byte
	if workload != nil {
		putBody, err = json.Marshal(workload)
	} else {
		putBody = []byte("{}")
	}
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "序列化工作负载失败: "+err.Error())
		return
	}
	code, raw, err = cdDo(cl, http.MethodPut, writeURL, "application/json", putBody)
	if err != nil {
		cdFailUpstreamIO(c, err)
		return
	}
	if code >= 400 {
		if dryRun && code == http.StatusUnprocessableEntity {
			// 原版：集群不支持 dryRun ⇒ {"applied":false,"dryRunUnsupported":true}
			data := newOrderedMap().
				Put("applied", false).
				Put("dryRunUnsupported", true)
			response.OK(c, data)
			return
		}
		cdFailCluster(c, code, raw)
		return
	}
	response.OK(c, cdJSONToAny(raw))
}

// cdApplyImages 按「镜像名以 key 开头」替换镜像标签（对齐原 CdService.updateImageTag）。
//
// 返回 errCdImagesNPE 表示原版 NPE 的触发条件成立：images 缺失（null）且即将进入
// 非空容器列表——原版在循环体内对 req.getImages() 解引用，列表为空时循环体不执行、
// 不会 NPE（原样 PUT ⇒ 200），与原版逐分支一致。
//
// 返回 errCdGetChildNPE / errCdPodSpecNPE 表示 structure 缺失：原版 getChild 链
// （CdService.java:119-121）先于容器循环执行，任一层缺失即在控制器内 NPE ⇒
// Exception handler ⇒ 500（不是静默 PUT ⇒ 200）。缺失/为 null 两态在原版等价
// （get 返回 null、cast null 恒过），故合并判定；值存在但非对象时原版是
// ClassCastException（同为 500，文案依 JSON→Java 类型而变、不可逐字复刻）——
// 统一按同触发点 NPE 文案渲染，该子情形文案标未证实。
func cdApplyImages(workload map[string]any, images map[string]string) error {
	spec, ok := workload["spec"].(map[string]any)
	if !ok {
		return errCdGetChildNPE
	}
	tmpl, ok := spec["template"].(map[string]any)
	if !ok {
		return errCdGetChildNPE
	}
	podSpec, ok := tmpl["spec"].(map[string]any)
	if !ok {
		return errCdPodSpecNPE
	}
	for _, key := range []string{"initContainers", "containers"} {
		list, ok := podSpec[key].([]any)
		if !ok {
			continue
		}
		if images == nil && len(list) > 0 {
			return errCdImagesNPE
		}
		for _, item := range list {
			container, ok := item.(map[string]any)
			if !ok {
				continue
			}
			image, _ := container["image"].(string)
			for k, v := range images {
				if strings.HasPrefix(image, k) {
					container["image"] = v
				}
			}
		}
	}
	return nil
}

// cdFailUpstreamIO 渲染 CD 侧连接/IO 失败：原版 RestClient 的连接错误是
// ResourceAccessException，无专用 handler ⇒ 落 KuboardExceptionHandler:143-166
// Exception 分支 ⇒ 500（不是 502）。
//
// 分型与文案复用同包 nodeInfoFailUpstream 的 status=0 分支（底层错误文本；
// 与 Spring I/O 文案的逐字差异沿用 node_info 的「未证实」口径）。
func cdFailUpstreamIO(c *app.RequestContext, err error) {
	nodeInfoFailUpstream(c, &nodeInfoUpstreamError{detail: err.Error()})
}

// cdJSONToAny 把 JSON 文本转成可序列化的值（保持对象/数组结构）。
func cdJSONToAny(raw []byte) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

// ---------------------------------------------------------------------------
// POST /api/cd.kuboard.cn/v4/restart-workload
// ---------------------------------------------------------------------------

// cdRestartWorkload 实现重启工作负载。
//
// 字段取值方式同 cdUpdateImageTag（取原始 body，兼容 application/*+json）。
func (s *Services) cdRestartWorkload(ctx context.Context, c *app.RequestContext, req any) {
	body, bodyOK := cdRequestBody(c)
	if cdAuditGuard(c, body, bodyOK) {
		return
	}
	if !jsonRequestContentType(c, true) {
		return
	}
	cluster, namespace, kind, name, _, ok := cdReadFields(c, body)
	if !ok {
		return
	}
	// 同 cdUpdateImageTag：读体成功后才做 bean 校验。
	if !cdCheckKind(c, kind) {
		return
	}
	if !cdCheckNotBlank(c, cdRestartWorkloadEP, cluster, namespace, name) {
		return
	}
	if !s.cdCheckAuthority(ctx, cluster, namespace, kind) {
		response.Fail(c, http.StatusForbidden,
			"You are not authorized to update deployments in namespace ["+namespace+"], cluster ["+cluster+"].")
		return
	}

	dryRun := cdDryRun(c)
	cl, status, msg := s.cdClusterClient(cluster)
	if status != 0 {
		response.Fail(c, status, msg)
		return
	}

	url := "/apis/apps/v1/namespaces/" + namespace + "/" + kind + "/" + name
	if dryRun {
		url += "?dryRun=All"
	}

	// 原版 body：{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"TIME"}}}}}
	stamp := time.Now().Format("2006-01-02T15:04:05Z07:00")
	patch := map[string]any{
		"spec": map[string]any{
			"template": map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{
						"kubectl.kubernetes.io/restartedAt": stamp,
					},
				},
			},
		},
	}
	patchBody, err := json.Marshal(patch)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "序列化失败: "+err.Error())
		return
	}

	code, raw, err := cdDo(cl, http.MethodPatch, url, "application/strategic-merge-patch+json", patchBody)
	if err != nil {
		cdFailUpstreamIO(c, err)
		return
	}
	if code >= 400 {
		if dryRun && code == http.StatusUnprocessableEntity {
			data := newOrderedMap().
				Put("applied", false).
				Put("dryRunUnsupported", true)
			response.OK(c, data)
			return
		}
		cdFailCluster(c, code, raw)
		return
	}
	response.OK(c, cdJSONToAny(raw))
}

// 保留 consts 引用，避免 import 未使用（与其它 service 文件保持一致）。
var _ = consts.StatusOK
