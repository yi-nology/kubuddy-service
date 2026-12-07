package service

// KuboardProxyController 的 6 条路由实现。
//
// 对应原实现的 cn.kuboard.k8s.proxy.KuboardProxyController：
//
//	proxyDiscover  GET    /k8s-proxy/{clusterId}/api/v1/namespaces/{ns}/{res}/{name}/proxy-discover/{port}
//	get            GET    /k8s-proxy/{clusterIdOrName}/api/v1/namespaces/{ns}/{res}/{protocol}:{name}:{port}/proxy/{*path}
//	post           POST   同上
//	patch          PATCH  同上
//	delete         DELETE 同上
//	put            PUT    同上
//
// ⚠️ **响应形态**：
//
//   - proxyDiscover 直接返回 KuboardProxyDiscoveryResult（**无 KuboardResponse 信封**，
//     原版是 @RestController 方法直接返回对象）。
//   - get/post/patch/delete/put 是**字节流透传**：原样回写上游状态码与响应体，
//     **不加信封**（对齐 biz/service/k8s_proxy.go 的既有做法）。
//
// ⚠️ **合并路径段**：Spring 的 `{protocol}:{name}:{port}` 三变量在同一段，
// hz 生成时合并成单参数 `:protocol_name_port`，这里用 strings.SplitN(v, ":", 3) 拆回。

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func init() {
	Register("KubuddyProxyController.proxyDiscover", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().proxyDiscover(ctx, c, req)
	})
	Register("KubuddyProxyController.get", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().kubuddyProxy(ctx, c, req, http.MethodGet)
	})
	Register("KubuddyProxyController.post", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().kubuddyProxy(ctx, c, req, http.MethodPost)
	})
	Register("KubuddyProxyController.patch", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().kubuddyProxy(ctx, c, req, http.MethodPatch)
	})
	Register("KubuddyProxyController.delete", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().kubuddyProxy(ctx, c, req, http.MethodDelete)
	})
	Register("KubuddyProxyController.put", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().kubuddyProxy(ctx, c, req, http.MethodPut)
	})
}

// proxyClusterIDPattern 对齐原 ClusterNameCache.getClusterIdByName 里的
// `Pattern.matches("[a-zA-Z0-9]{11,13}", clusterName)`：查不到集群名时，
// 若形态像集群 ID 就直接当 ID 用。
var proxyClusterIDPattern = regexp.MustCompile(`^[a-zA-Z0-9]{11,13}$`)

// proxyTTLLayout 是原版 SimpleDateFormat("yyyy-MM-dd_HH:mm:ss") 的格式。
const proxyTTLLayout = "2006-01-02_15:04:05"

// proxyHTMLRewriteMaxSize 对齐原 HTML_REWRITE_MAX_SIZE。
const proxyHTMLRewriteMaxSize = 1048576

// proxyClusterIDByName 对齐原 cn.kuboard.k8s.api.ClusterNameCache.getClusterIdByName：
//
//	命中 1 个 ⇒ 返回它的 id
//	命中多个 ⇒ 409 "Found N cluster named X."
//	没命中且形态像集群 ID（[a-zA-Z0-9]{11,13}）⇒ 把名字本身当 id
//	否则 ⇒ 404 "cluster X is not found."
func (s *Services) proxyClusterIDByName(name string) (string, int, string) {
	var rows []db.TableCluster
	if err := s.DB.Where("name = ?", name).Find(&rows).Error; err != nil {
		return "", http.StatusInternalServerError, err.Error()
	}
	switch {
	case len(rows) == 1:
		return rows[0].ID, 0, ""
	case len(rows) > 1:
		return "", http.StatusConflict, fmt.Sprintf("Found %d cluster named %s.", len(rows), name)
	case proxyClusterIDPattern.MatchString(name):
		return name, 0, ""
	default:
		return "", http.StatusNotFound, "cluster " + name + " is not found."
	}
}

// proxyClusterClient 按 clusterId 取集群客户端。
//
// 集群不存在时对齐原 ClusterBuilderCacheSupport 的
// KbAssert.Exists(KuboardCluster.class, …) ⇒ 404
// "cluster.kuboard.cn/v4/Cluster/{id} is not found."。
func (s *Services) proxyClusterClient(clusterID string) (*cluster.Client, int, string) {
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

// proxyHasAuthority 对齐原 KuboardProxyController.hasAuthority：
//
//	scopeType=namespace、group=""（evaluate 里转成 "api"）、
//	resource={resource}/proxy、containsUid=true、verb 由 HTTP 方法决定。
func (s *Services) proxyHasAuthority(ctx context.Context, clusterID, namespace, resource string, verb authz.Verb) bool {
	u := auth.FromContext(ctx)
	if u == nil {
		return false
	}
	authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
	if err != nil {
		return false
	}
	return authority.Evaluate(&authz.ApiResource{
		ScopeType:   authz.ScopeNamespace,
		Group:       "",
		Resource:    resource + "/proxy",
		Verb:        verb,
		Cluster:     clusterID,
		Namespace:   namespace,
		ContainsUID: true,
		Acceptable:  true,
	})
}

// proxyVerbForMethod 对齐原 KuboardProxyController.verbForMethod。
func proxyVerbForMethod(method string) authz.Verb {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return authz.VerbGet
	case http.MethodDelete:
		return authz.VerbDelete
	default:
		return authz.VerbUpdate
	}
}

// proxyDiscover 实现 GET /k8s-proxy/{clusterId}/api/v1/namespaces/{ns}/{res}/{name}/proxy-discover/{port}。
//
// 流程（对齐原实现）：
//  1. 命名空间级鉴权（resource/proxy + get）⇒ 不通过则 401
//  2. 取集群客户端（集群不存在 ⇒ 404）
//  3. 读对象（services/pods），从 annotations 里取代理头名 / TTL / disable-rebase
//  4. 用 authTimeSalt 做 HMAC-SHA256 签名，Base64 后返回
func (s *Services) proxyDiscover(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*k8s.KubuddyProxyControllerProxyDiscoverReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// 对齐原 hasAuthority → authorityCache.getKuboardUserAuthority()：缓存重建时的
	// [StaleLogin]/[AccountExpired] 在控制器内抛出 ⇒ 500 形态（先于鉴权 401 与集群 404）；
	// missing-row 是 KbAssert 的 KuboardException ⇒ @ExceptionHandler ⇒ 401 + code 401。
	if err := auth.CheckAuthority(s.DB, auth.FromContext(ctx)); err != nil {
		if _, ok := errors.AsType[*auth.UserRowMissingError](err); ok {
			response.Fail(c, http.StatusUnauthorized, err.Error())
		} else {
			response.Fail(c, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if !s.proxyHasAuthority(ctx, r.ClusterId, r.Namespace, r.Resource, authz.VerbGet) {
		response.Fail(c, http.StatusUnauthorized, "Unauthorized to access the proxy")
		return
	}
	cl, status, msg := s.proxyClusterClient(r.ClusterId)
	if status != 0 {
		response.Fail(c, status, msg)
		return
	}

	url := "/api/v1/namespaces/" + r.Namespace + "/" + r.Resource + "/" + r.Name
	// ⚠️ 必须显式带集群凭据：pkg/cluster 的 http.Client 不带默认头，
	// token 形态集群匿名访问 apiserver 一律 401 ⇒ proxy-discover 恒失败。
	// 写法与本文件 kubuddyProxy 的兄弟调用一致。
	upReq, err := http.NewRequest(http.MethodGet, cl.Host+url, nil)
	if err != nil {
		nodeInfoFailUpstream(c, &nodeInfoUpstreamError{status: 0, detail: err.Error()})
		return
	}
	if cl.BearerToken != "" {
		upReq.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(upReq)
	if err != nil {
		logx.Warn("proxy-discover 上游请求失败", "cluster", r.ClusterId, "namespace", r.Namespace,
			"resource", r.Resource, "name", r.Name, "port", r.Port, "status", 0, "err", err)
		// 原版 .retrieve() 连接失败 ⇒ ResourceAccessException ⇒ Exception 分支 ⇒
		// 500；消息口径同 CD 连接失败（nodeInfoFailUpstream status=0 底层错误文本，
		// 与 Spring I/O 文案的逐字差异未证实——同本轮 CD 偏离 3 记档）。
		nodeInfoFailUpstream(c, &nodeInfoUpstreamError{status: 0, detail: err.Error()})
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		logx.Warn("proxy-discover 上游读响应失败", "cluster", r.ClusterId, "namespace", r.Namespace,
			"resource", r.Resource, "name", r.Name, "port", r.Port, "status", resp.StatusCode, "err", err)
		nodeInfoFailUpstream(c, &nodeInfoUpstreamError{status: 0, detail: err.Error()})
		return
	}
	if resp.StatusCode >= 400 {
		logx.Warn("proxy-discover 上游返回错误", "cluster", r.ClusterId, "namespace", r.Namespace,
			"resource", r.Resource, "name", r.Name, "port", r.Port, "status", resp.StatusCode)
		// 原版 proxyDiscover 的 .retrieve() 不 catch ⇒ HttpClientErrorException ⇒
		// 502 + "<状态行> targetUrl: <请求URI> response: <响应体>"（KuboardExceptionHandler:
		// 87-89 渲染时注入 targetUrl）；HttpServerErrorException ⇒ Exception handler ⇒
		// 500 + 仅状态行（getMessage() 不含响应体）。分型与文案同源复用
		// nodeInfoFailUpstream（node_info 上轮已按原版核过口径）。
		nodeInfoFailUpstream(c, &nodeInfoUpstreamError{status: resp.StatusCode, detail: string(raw)})
		return
	}

	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		response.Fail(c, http.StatusInternalServerError, "解析集群返回失败 "+err.Error())
		return
	}

	annotations := map[string]string{}
	if md, ok := obj["metadata"].(map[string]any); ok {
		if ann, ok := md["annotations"].(map[string]any); ok {
			for k, v := range ann {
				annotations[k] = fmt.Sprint(v)
			}
		}
	}
	userHeader := annotations["proxy.kuboard.cn/auth-header-user-"+r.Port]
	groupsHeader := annotations["proxy.kuboard.cn/auth-header-groups-"+r.Port]
	cookieTTLStr := annotations["proxy.kuboard.cn/cookie-ttl-"+r.Port]
	if cookieTTLStr == "" {
		cookieTTLStr = "3600"
	}
	disableRebase := annotations["proxy.kuboard.cn/disable-rebase-"+r.Port]
	if disableRebase == "" {
		disableRebase = "false"
	}

	clusterIP := ""
	switch r.Resource {
	case "services":
		clusterIP = proxyNestedString(obj, "spec", "clusterIP")
	case "pods":
		clusterIP = proxyNestedString(obj, "status", "podIP")
	}

	ttlSeconds, err := strconv.Atoi(cookieTTLStr)
	if err != nil {
		// 原版 Integer.parseInt 抛 NumberFormatException ⇒ 500
		response.Fail(c, http.StatusInternalServerError,
			`For input string: "`+cookieTTLStr+`"`)
		return
	}
	cookieTTL := time.Now().Add(time.Duration(ttlSeconds) * time.Second).Format(proxyTTLLayout)

	salt, err := s.Keys.AuthTimeSalt()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "KuboardProxy signing key is not configured (authTimeSalt)")
		return
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(clusterIP))
	data := userHeader + "." + groupsHeader + "." + cookieTTL + "." + encoded + "." + disableRebase
	hash := auth.SignHex(data, salt)
	sign := base64.StdEncoding.EncodeToString([]byte(data + "." + hash))

	// 原版 KuboardProxyDiscoveryResult 的字段顺序：
	// service / sign / cookieTTL / clusterIP / userHeader / groupsHeader / disableRebase / clusterName
	out := newOrderedMap().
		Put("service", json.RawMessage(raw)).
		Put("sign", sign).
		Put("cookieTTL", cookieTTL).
		Put("clusterIP", clusterIP).
		Put("userHeader", userHeader).
		Put("groupsHeader", groupsHeader).
		Put("disableRebase", disableRebase).
		Put("clusterName", proxyClusterName(s, r.ClusterId))
	c.JSON(consts.StatusOK, out)
}

// proxyClusterName 对齐原 ClusterNameCache.getClusterNameById（取不到时返回空串）。
func proxyClusterName(s *Services, clusterID string) string {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return ""
	}
	return row.Name
}

// proxyNestedString 取 obj.a.b 形式的字符串值（缺失时返回空串）。
func proxyNestedString(obj map[string]any, path ...string) string {
	cur := any(obj)
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[p]
		if !ok {
			return ""
		}
	}
	if cur == nil {
		return ""
	}
	if s, ok := cur.(string); ok {
		return s
	}
	return fmt.Sprint(cur)
}

// kubuddyProxyReq 是 5 条 proxy 路由共用的参数视图。
type kubuddyProxyReq struct {
	clusterIDOrName  string
	namespace        string
	resource         string
	protocolNamePort string
	path             string
}

// kubuddyProxyExtract 从 5 个不同的请求结构体里抽出公共字段。
func kubuddyProxyExtract(req any) (kubuddyProxyReq, bool) {
	var out kubuddyProxyReq
	switch r := req.(type) {
	case *k8s.KubuddyProxyControllerGetReq:
		out = kubuddyProxyReq{r.ClusterIdOrName, r.Namespace, r.Resource, r.ProtocolNamePort, r.Path}
	case *k8s.KubuddyProxyControllerPostReq:
		out = kubuddyProxyReq{r.ClusterIdOrName, r.Namespace, r.Resource, r.ProtocolNamePort, r.Path}
	case *k8s.KubuddyProxyControllerPatchReq:
		out = kubuddyProxyReq{r.ClusterIdOrName, r.Namespace, r.Resource, r.ProtocolNamePort, r.Path}
	case *k8s.KubuddyProxyControllerDeleteReq:
		out = kubuddyProxyReq{r.ClusterIdOrName, r.Namespace, r.Resource, r.ProtocolNamePort, r.Path}
	case *k8s.KubuddyProxyControllerPutReq:
		out = kubuddyProxyReq{r.ClusterIdOrName, r.Namespace, r.Resource, r.ProtocolNamePort, r.Path}
	default:
		return out, false
	}
	return out, true
}

// proxyHasCookieHeader 判定请求是否带 Cookie 头（哪怕值为空）。
//
// 区分「无 Cookie 头」（原版 getCookies() 返回 null ⇒ NPE ⇒ 500）与
// 「有 Cookie 头但无 KuboardProxy cookie」（400）。
func proxyHasCookieHeader(c *app.RequestContext) bool {
	found := false
	c.Request.Header.VisitAll(func(k, v []byte) {
		if bytes.EqualFold(k, []byte("Cookie")) {
			found = true
		}
	})
	return found
}

// proxyNoStaticResource 输出 Spring 的「无此静态资源」404 ProblemDetail。
func proxyNoStaticResource(c *app.RequestContext) {
	path := string(c.Request.URI().Path())
	trimmed := strings.TrimPrefix(path, "/")
	emitProblemDetail(c, http.StatusNotFound, "Not Found", "No static resource "+trimmed+".")
}

// kubuddyProxy 实现 get/post/patch/delete/put 五条同形路由。
//
// 流程（对齐原 KuboardProxyController.proxy）：
//  1. 名字 ⇒ 集群 id（ClusterNameCache）
//  2. 命名空间级鉴权（resource/proxy + 方法对应 verb）
//  3. 校验 KuboardProxy Cookie（6 段 base64，内含 HMAC 签名与 TTL）
//  4. 转发到集群 apiserver，原样回写状态码/响应体
func (s *Services) kubuddyProxy(ctx context.Context, c *app.RequestContext, req any, method string) {
	pr, ok := kubuddyProxyExtract(req)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// Spring 的 {protocol}:{name}:{port} 必须落在同一段；hz 合并成单参数后由这里拆回。
	seg := strings.SplitN(pr.protocolNamePort, ":", 3)
	if len(seg) != 3 {
		// 原版该路径不匹配任何路由 ⇒ 404（Spring 的 No static resource …）
		proxyNoStaticResource(c)
		return
	}
	protocol, name, port := seg[0], seg[1], seg[2]

	clusterID, status, msg := s.proxyClusterIDByName(pr.clusterIDOrName)
	if status != 0 {
		response.Fail(c, status, msg)
		return
	}
	if !s.proxyHasAuthority(ctx, clusterID, pr.namespace, pr.resource, proxyVerbForMethod(method)) {
		response.Fail(c, http.StatusUnauthorized, "Unauthorized to access the proxy")
		return
	}

	urlPrefix := "/api/v1/namespaces/" + pr.namespace + "/" + pr.resource + "/" + protocol + ":" + name + ":" + port + "/proxy"
	url := urlPrefix + pr.path
	if qs := string(c.Request.URI().QueryString()); qs != "" {
		url = url + "?" + qs
	}

	// ---- KuboardProxy Cookie 校验 ----
	//
	// 原版 request.getCookies() 在**完全没有 Cookie 头**时返回 null，
	// for-each 抛 NPE ⇒ 500（KuboardResponse，message 为 JVM 的 helpful NPE 文案）；
	// 有 Cookie 头但没有 KuboardProxy cookie ⇒ 400。
	cookieValue := string(c.Request.Header.Cookie("KuboardProxy"))
	if cookieValue == "" {
		if !proxyHasCookieHeader(c) {
			emitErrorBody(c, http.StatusInternalServerError, http.StatusInternalServerError,
				`Cannot read the array length because "<local18>" is null`)
			return
		}
		response.Fail(c, http.StatusBadRequest, "KuboardProxy Cookie is not found in the request")
		return
	}
	cdBytes, err := proxyBase64Decode(cookieValue)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "KuboardProxy Cookie is not valid in the request")
		return
	}
	cd := string(cdBytes)
	discover := strings.Split(cd, ".")
	if len(discover) != 6 {
		response.Fail(c, http.StatusBadRequest, "KuboardProxy Cookie structure is not valid in the request")
		return
	}
	if _, err := proxyBase64Decode(discover[3]); err != nil {
		response.Fail(c, http.StatusBadRequest, "KuboardProxy Cookie [ClusterIP] is not valid in the request")
		return
	}

	salt, err := s.Keys.AuthTimeSalt()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "KuboardProxy signing key is not configured (authTimeSalt)")
		return
	}
	signData := discover[0] + "." + discover[1] + "." + discover[2] + "." + discover[3] + "." + discover[4]
	hash := auth.SignHex(signData, salt)
	if !auth.ConstantTimeEqualsHex(hash, discover[5]) {
		response.Fail(c, http.StatusBadRequest, "KuboardProxy Cookie is tampered")
		return
	}
	ttl, err := time.Parse(proxyTTLLayout, discover[2])
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "Cookie TTL format error: "+discover[2])
		return
	}
	if time.Now().After(ttl) {
		response.Fail(c, http.StatusBadRequest, "Cookie is outdated. TTL: "+discover[2])
		return
	}

	// ---- 取集群客户端 ----
	cl, status, msg := s.proxyClusterClient(clusterID)
	if status != 0 {
		response.Fail(c, status, msg)
		return
	}

	// ---- 构造转发请求 ----
	var bodyReader io.Reader
	if raw := c.Request.Body(); len(raw) > 0 {
		bodyReader = bytes.NewReader(raw)
	}
	req2, err := http.NewRequestWithContext(ctx, method, cl.Host+url, bodyReader)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "Failed to invoke upstream: "+err.Error())
		return
	}
	// 原版：除 Authorization 外全部请求头都透传（Accept-Encoding 去掉 br）。
	c.Request.Header.VisitAll(func(k, v []byte) {
		key := string(k)
		if strings.EqualFold(key, "Authorization") {
			return
		}
		if strings.EqualFold(key, "Accept-Encoding") {
			sanitized := proxySanitizeAcceptEncoding(string(v))
			if sanitized == "" {
				return
			}
			req2.Header.Add(key, sanitized)
			return
		}
		req2.Header.Add(key, string(v))
	})
	if cl.BearerToken != "" {
		req2.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	// 原版追加的转发头
	if u := auth.FromContext(ctx); u != nil {
		if discover[0] != "" {
			req2.Header.Add(discover[0], u.Username)
		}
		if discover[1] != "" {
			req2.Header.Add(discover[1], proxyUserGroups(s, u.ID))
		}
	}
	req2.Header.Add("X-Forwarded-Uri", string(c.Request.RequestURI()))
	req2.Header.Add("X-Forwarded-Host", c.ClientIP())
	req2.Header.Add("X-Forwarded-Proto", string(c.Request.Scheme()))

	resp, err := cl.HTTP.Do(req2)
	if err != nil {
		logx.Warn("Kuboard 代理转发失败", "cluster", clusterID, "method", method, "subPath", url,
			"status", 0, "err", err)
		response.Fail(c, http.StatusBadGateway, "Failed to invoke upstream: "+err.Error())
		return
	}
	defer resp.Body.Close()

	// ---- 回写响应 ----
	isHTML := proxyShouldRewriteHTML(resp.Header)
	for key, values := range resp.Header {
		if strings.EqualFold(key, "Connection") {
			continue
		}
		if isHTML && (strings.EqualFold(key, "Content-Encoding") || strings.EqualFold(key, "Content-Length")) {
			continue
		}
		if strings.EqualFold(key, "Transfer-Encoding") {
			continue
		}
		for _, v := range values {
			out := v
			if strings.EqualFold(key, "Location") {
				out = strings.Replace(out, urlPrefix, "", 1)
			}
			c.Response.Header.Add(key, out)
		}
	}
	c.Response.Header.Set("Kb-Cluster-Name", proxyClusterName(s, clusterID))
	c.Response.Header.Set("Kuboard-Proxy-Status", "Success")

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		logx.Warn("Kuboard 代理读上游响应失败", "cluster", clusterID, "method", method, "subPath", url,
			"status", resp.StatusCode, "err", err)
		response.Fail(c, http.StatusInternalServerError, "FailedToWriteResponse")
		return
	}
	if isHTML {
		content := proxyDecodeBody(data, resp.Header)
		content = strings.ReplaceAll(content, "\""+urlPrefix, "\"")
		c.Data(resp.StatusCode, resp.Header.Get("Content-Type"), []byte(content))
		return
	}
	c.Data(resp.StatusCode, resp.Header.Get("Content-Type"), data)
}

// proxyBase64Decode 解 Base64（容忍标准 / URL 编码与缺失填充，对齐 Java 的宽松解码）。
func proxyBase64Decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("illegal base64 data")
}

// proxySanitizeAcceptEncoding 对齐原 sanitizeAcceptEncodingForUpstream：去掉 br。
func proxySanitizeAcceptEncoding(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	kept := make([]string, 0, 4)
	for enc := range strings.SplitSeq(v, ",") {
		trimmed := strings.TrimSpace(enc)
		lower := strings.ToLower(trimmed)
		if lower == "br" || strings.HasPrefix(lower, "br;") {
			continue
		}
		if lower == "*" {
			kept = append(kept, "gzip")
			continue
		}
		kept = append(kept, trimmed)
	}
	return strings.Join(kept, ", ")
}

// proxyShouldRewriteHTML 对齐原 shouldRewriteHtml。
func proxyShouldRewriteHTML(h http.Header) bool {
	ct := h.Get("Content-Type")
	if ct == "" || !strings.HasPrefix(ct, "text/html") {
		return false
	}
	cl := h.Get("Content-Length")
	if cl == "" {
		return true
	}
	n, err := strconv.ParseInt(cl, 10, 64)
	if err != nil {
		return true
	}
	return n <= proxyHTMLRewriteMaxSize
}

// proxyDecodeBody 按 Content-Encoding 解压响应体（gzip / deflate）。
func proxyDecodeBody(data []byte, h http.Header) string {
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Encoding"))) {
	case "gzip":
		if r, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
			defer func() { _ = r.Close() }()
			if out, err := io.ReadAll(r); err == nil {
				return string(out)
			}
		}
	case "deflate":
		if r := flate.NewReader(bytes.NewReader(data)); r != nil {
			defer func() { _ = r.Close() }()
			if out, err := io.ReadAll(r); err == nil {
				return string(out)
			}
		}
	}
	return string(data)
}

// proxyUserGroups 返回用户所属用户组（逗号分隔），对齐原 UserGroupService.groupsForUser。
func proxyUserGroups(s *Services, userID string) string {
	var rows []db.TableUserGroup
	if err := s.DB.Where("kb_user_id = ? AND status = ?", userID, "enabled").Find(&rows).Error; err != nil {
		return ""
	}
	if len(rows) == 0 {
		return ""
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.KBGroupID)
	}
	var groups []db.TableGroup
	if err := s.DB.Where("id IN ?", ids).Find(&groups).Error; err != nil {
		return ""
	}
	names := make([]string, 0, len(groups))
	for _, g := range groups {
		names = append(names, g.Name)
	}
	return strings.Join(names, ", ")
}
