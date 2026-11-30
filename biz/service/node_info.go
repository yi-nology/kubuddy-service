package service

// NodeInfoController 的实现。
//
// 对应原实现的 cn.kuboard.k8s.api.v1.node.NodeInfoController：
//
//	listNodes  GET /api/k8s.kuboard.cn/v4/list-nodes
//
// ⚠️ **响应形态**：原版方法签名是 `Map<String, Object> listNodes(...)`，
// 直接返回集群的 /api/v1/nodes 响应体 ⇒ **没有 KuboardResponse 信封**。
//
// ⚠️ **执行顺序**（与直觉相反，务必对齐）：
//  1. 先用集群 apiserver 把 apiGroup+resource 解析成 kind（决定是否命名空间级）
//     ⇒ 这一步就会访问集群，**集群不存在 ⇒ 404**（早于鉴权）
//  2. 再做鉴权（命名空间级 / 集群级，verb=list）
//  3. 最后 GET /api/v1/nodes 并原样返回

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/yi-nology/kubuddy-service/model/kubuddy/model"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func init() {
	Register("NodeInfoController.listNodes", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().nodeInfoListNodes(ctx, c, req)
	})
}

// nodeInfoClusterClient 取集群客户端；集群不存在时返回 404 文案。
//
// 对齐原 ClusterBuilderCacheSupport 的
// KbAssert.Exists(KuboardCluster.class, …) ⇒ "cluster.kuboard.cn/v4/Cluster/{id} is not found."。
func (s *Services) nodeInfoClusterClient(clusterID string) (*cluster.Client, int, string) {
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

// nodeInfoELPreferredVersionMissing 是 preferredVersion 缺失时原版
// SpelEvaluationException.getMessage() 的逐字文案：用原版 fat jar 内的
// spring-expression-6.2.17（work/jar/BOOT-INF/lib）按 KbSpelWrapper 同构
// （StandardEvaluationContext + MapAccessor + parse("preferredVersion.groupVersion")
// + getValue(ctx, String.class)）在原版运行时 JDK 17 上实测所得。
//
// ⚠️ 与任务书引用的 "EL1007E: Property 'preferredVersion' not found on type …"
// 不符——该措辞在原版 SpelMessage 模板中不存在，以实测为准（代码/运行事实优先）。
const nodeInfoELPreferredVersionMissing = "EL1008E: Property or field 'preferredVersion' cannot be found on object of type 'java.util.LinkedHashMap' - maybe not public or not valid?"

// nodeInfoResolveKind 解析 apiGroup+resource ⇒ (namespaced, apiGroup)。
//
// 对齐原 ClusterCacheService.mapResourceNameToKindByApiVersion：
//  1. apiGroup 为空 ⇒ apiVersion = "v1"
//  2. apiVersion 既不是 "v1" 也不含 "/" ⇒ 先 GET /apis/{apiVersion} 取 preferredVersion.groupVersion
//  3. GET /apis/{apiVersion}/ 或 /api/v1/，在 resources[] 里找 name == resource
func (s *Services) nodeInfoResolveKind(cl *cluster.Client, apiGroup, resource string) (bool, string, error) {
	apiVersion := apiGroup
	if apiVersion == "" {
		apiVersion = "v1"
	}
	if apiVersion != "v1" && !strings.Contains(apiVersion, "/") {
		raw, err := nodeInfoGet(cl, "/apis/"+apiVersion)
		if err != nil {
			return false, "", err
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return false, "", err
		}
		preferred, _ := nodeInfoNested(body, "preferredVersion", "groupVersion").(string)
		if preferred == "" {
			// 原版 KbSpelWrapper.parse("preferredVersion.groupVersion") 不 catch
			// （KbSpelWrapper.java:26-29；调用点 ClusterCacheService.java:1146-1149）
			// ⇒ SpelEvaluationException 落 Exception handler ⇒ 500 + EL 文案。
			// 此前的 400「不能找到…」是 *resource not found* 分支（原版 :1172-1176
			// KuboardException BAD_REQUEST）的文案，用错了触发点——状态码与文案都错。
			// 文案实测见 nodeInfoELPreferredVersionMissing。
			return false, "", newKBError(http.StatusInternalServerError, nodeInfoELPreferredVersionMissing)
		}
		apiVersion = preferred
	}

	url := "/apis/" + apiVersion + "/"
	if apiVersion == "v1" {
		url = "/api/v1/"
	}
	raw, err := nodeInfoGet(cl, url)
	if err != nil {
		return false, "", err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return false, "", err
	}
	resources, _ := body["resources"].([]any)
	for _, item := range resources {
		res, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := res["name"].(string)
		if name != resource || strings.Contains(name, "/") {
			continue
		}
		namespaced, _ := res["namespaced"].(bool)
		group := ""
		if idx := strings.Index(apiVersion, "/"); idx > 0 {
			group = apiVersion[:idx]
		}
		return namespaced, group, nil
	}
	return false, "", fmt.Errorf("不能找到对应的 apiVersion 和 resource %s/%s", apiGroup, resource)
}

// nodeInfoUpstreamError 表示集群 apiserver 调用失败，对应原版 RestClient 异常族
// （状态码分流依据见 nodeInfoFailUpstream）。
//
// status=0 表示连接/IO 失败，原版对应 ResourceAccessException。
type nodeInfoUpstreamError struct {
	status int    // HTTP 状态码；0 = 连接/IO 失败
	detail string // >=400：响应体；连接失败：底层错误文本
}

func (e *nodeInfoUpstreamError) Error() string {
	if e.status == 0 {
		return e.detail
	}
	return fmt.Sprintf("%d %s: %s", e.status, http.StatusText(e.status), e.detail)
}

// nodeInfoGet 读集群 apiserver。
//
// 任何集群侧失败都包装成 nodeInfoUpstreamError：原版这些错误走 RestClient 异常
// （4xx ⇒ HttpClientErrorException、5xx ⇒ HttpServerErrorException、连不上 ⇒
// ResourceAccessException），与本地「不能找到 resource」的 KuboardException(400)
// 必须区分状态码。
func nodeInfoGet(cl *cluster.Client, url string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, cl.Host+url, nil)
	if err != nil {
		return nil, &nodeInfoUpstreamError{detail: err.Error()}
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, &nodeInfoUpstreamError{detail: err.Error()}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &nodeInfoUpstreamError{detail: err.Error()}
	}
	if resp.StatusCode >= 400 {
		return nil, &nodeInfoUpstreamError{status: resp.StatusCode, detail: string(raw)}
	}
	return raw, nil
}

// nodeInfoNested 取 obj.a.b 形式的值。
func nodeInfoNested(obj map[string]any, path ...string) any {
	cur := any(obj)
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[p]
	}
	return cur
}

// nodeInfoFailUpstream 按原版 RestClient 异常传播路径渲染集群调用失败。
//
// 证据（两侧）：
//   - KuboardExceptionHandler.java:74-97 handleHttpClientErrorException ⇒ 4xx 统一 502，
//     且在请求上下文里把 message 改写成 "<状态行> targetUrl: <请求URI> response: <响应体>"
//     （:87-89 无条件覆盖 :77 的初值）；
//   - 5xx 的 HttpServerErrorException 不匹配任何专用 handler ⇒ 落 :143-166 的
//     Exception handler ⇒ 500，message 取 getMessage()；HttpStatusCodeException.java:114-119
//     构造出的 message 只有 "<状态码> <状态行>"，**不含响应体**；
//   - 连接/IO 失败（原版 ResourceAccessException）同样落 Exception handler ⇒ 500，
//     message 是 Spring 的 I/O 文案，Go 侧无法逐字复刻 ⇒ 用底层错误文本（报告标未证实）。
//
// ⚠️ 与仓内既有 cdFailCluster（cd.go:349-359，4xx 缺 targetUrl、5xx 多带响应体）
// 口径不同——已按原版源码取齐，差异记入交付报告的新发现。
func nodeInfoFailUpstream(c *app.RequestContext, up *nodeInfoUpstreamError) {
	if up.status == 0 {
		response.Fail(c, http.StatusInternalServerError, up.detail)
		return
	}
	if up.status >= 500 {
		response.Fail(c, http.StatusInternalServerError,
			fmt.Sprintf("%d %s", up.status, http.StatusText(up.status)))
		return
	}
	response.Fail(c, http.StatusBadGateway,
		fmt.Sprintf("%d %s targetUrl: %s response: %s",
			up.status, http.StatusText(up.status),
			string(c.Request.URI().Path()), up.detail))
}

// nodeInfoListNodes 实现 GET /api/k8s.kuboard.cn/v4/list-nodes。
func (s *Services) nodeInfoListNodes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model.NodeInfoControllerListNodesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	cl, status, msg := s.nodeInfoClusterClient(r.ClusterId)
	if status != 0 {
		response.Fail(c, status, msg)
		return
	}

	// ---- 1. 解析 resource ⇒ kind（决定鉴权作用域）----
	// 原版 NodeInfoController.java:48 是 @RequestParam(defaultValue="apps")，且
	// AbstractNamedValueMethodArgumentResolver 对「参数缺省」和「参数为空串」都回退
	// 默认值 ⇒ 省略 apiGroup 时按 apps 组解析与鉴权。IDL(thrift) 无 default 语义、
	// model 生成物不能手改、改 gen 流水线超范围 ⇒ 在 service 层对空值补 "apps"。
	apiGroup := r.ApiGroup
	if apiGroup == "" {
		apiGroup = "apps"
	}
	namespaced, _, err := s.nodeInfoResolveKind(cl, apiGroup, r.Resource)
	if err != nil {
		if up, ok := errors.AsType[*nodeInfoUpstreamError](err); ok {
			nodeInfoFailUpstream(c, up)
			return
		}
		// preferredVersion 解析失败（SpelEvaluationException ⇒ 原版 Exception
		// handler ⇒ 500 + EL 文案）：kbError 承载状态码，渲染复用 writeKBError。
		if _, ok := errors.AsType[*kbError](err); ok {
			writeKBError(c, err)
			return
		}
		// 本地解析失败 ⇒ 原版 KuboardException(BAD_REQUEST) ⇒ 400 + KuboardResponse 信封
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	// 原版 setGroup(apiGroup)：鉴权组取请求值（含默认值），不从解析结果反推。
	group := apiGroup

	// ---- 2. 鉴权 ----
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized,
			"Full authentication is required to access this resource")
		return
	}
	authority, err := authz.LoadAuthority(s.DB, u.ID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "计算权限失败")
		return
	}
	resource := &authz.ApiResource{
		Group:      group,
		Resource:   r.Resource,
		Verb:       authz.VerbList,
		Acceptable: true,
		Cluster:    r.ClusterId,
	}
	if namespaced {
		resource.ScopeType = authz.ScopeNamespace
		resource.Namespace = r.Namespace
	} else {
		resource.ScopeType = authz.ScopeCluster
	}
	if !authority.Evaluate(resource) {
		response.Fail(c, http.StatusForbidden,
			"当前用户 "+u.Username+" 没有权限查询集群 "+r.ClusterId+" 的 v1/"+r.Resource)
		return
	}

	// ---- 3. 读节点列表（原样返回，不套信封）----
	url := "/api/v1/nodes"
	raw, err := nodeInfoGet(cl, url)
	if err != nil {
		// 透传 typed 上游错误（4xx⇒502+targetUrl/response、5xx⇒500+状态行、
		// 连接失败⇒500+底层文本）；此前自拼 502 把上游真实状态整个抹掉。
		if up, ok := errors.AsType[*nodeInfoUpstreamError](err); ok {
			nodeInfoFailUpstream(c, up)
			return
		}
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		// 原版 Jackson 解析失败 ⇒ Exception 分支 ⇒ 500（底层 json 文案逐字未证实）。
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(consts.StatusOK, payload)
}
