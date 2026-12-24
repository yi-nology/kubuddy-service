package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/oekit/concurrency/singleflight"
	"github.com/oekit/pkg/mathx"
	"github.com/oekit/pkg/pathx"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// ClusterCacheController 的 11 条路由（selectCluster / selectNamespace /
// listCachedResources / cacheStatus / searchableTypes 已在 cluster_cache.go 实现）。
//
// 对应原 cn.kuboard.cluster.cache.ClusterCacheController。
func init() {
	Register("ClusterCacheController.deleteClusterCacheItems", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteClusterCacheItems(ctx, c, req)
	})
	Register("ClusterCacheController.getClusterNamespaceTree", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getClusterNamespaceTree(ctx, c, req)
	})
	Register("ClusterCacheController.checkResourceAvailable", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().checkResourceAvailable(ctx, c, req)
	})
	Register("ClusterCacheController.crdPrinterColumns", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().crdPrinterColumns(ctx, c, req)
	})
	Register("ClusterCacheController.mapKindToResourceName", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mapKindToResourceName(ctx, c, req)
	})
	Register("ClusterCacheController.mapResourceNameToKind", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().mapResourceNameToKind(ctx, c, req)
	})
	Register("ClusterCacheController.listK8sObjectDirectly", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listK8sObjectDirectly(ctx, c, req)
	})
	Register("ClusterCacheController.search", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().search(ctx, c, req)
	})
	Register("ClusterCacheController.cacheDataCount", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().cacheDataCount(ctx, c, req)
	})
	Register("ClusterCacheController.podCountOnNodes", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().podCountOnNodes(ctx, c, req)
	})
	Register("ClusterCacheController.requestOnNodes", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().requestOnNodes(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 通用类型
// ---------------------------------------------------------------------------

// availabilityHint 对应原 KuboardResourceAvailabilityHint。
type availabilityHint struct {
	ResourceKey    string
	ComponentName  string
	Description    string
	Homepage       string
	InstallCommand string
	InstallDocUrl  string
}

// ingressControllerOption 对应原 IngressControllerOption。
type ingressControllerOption struct {
	ControllerName string
	DisplayName    string
	InstallCommand string
	InstallDocUrl  string
	Kinds          []string
	NamePatterns   []string
	MatchThreshold int
}

// kindInfo 对应原 KindToResourceNameItem。
type kindInfo struct {
	APIGroup   string
	APIVersion string
	Kind       string
	Resource   string
	Namespaced bool
}

// kbError 是带 HTTP 状态码的业务错误（对应原 KuboardException）。
type kbError struct {
	status  int
	message string
	// upstream4xxBody 非 nil ⇒ 该错误源自原版 HttpClientErrorException（4xx）：
	// 构造点在 service 深处拿不到请求上下文，message 只存状态行；targetUrl/response
	// 由 writeKBError 渲染时按 KuboardExceptionHandler.java:87-89 注入（原版 handler
	// 在渲染时读 request.getRequestURI()，Go 侧等价物是当前请求路径）。
	upstream4xxBody *string
}

func (e *kbError) Error() string { return e.message }

func newKBError(status int, message string) *kbError {
	return &kbError{status: status, message: message}
}

// writeKBError 把业务错误写回客户端（HTTP 状态码 + KuboardResponse 信封）。
//
// 4xx 上游错误（kbError.upstream4xxBody 非 nil）在这里补 targetUrl/response：
// 原版 handleHttpClientErrorException 也是在渲染时读 request.getRequestURI()
// 再改写 message（KuboardExceptionHandler.java:87-89），构造点拿不到请求上下文。
func writeKBError(c *app.RequestContext, err error) {
	e := &kbError{}
	if errors.As(err, &e) {
		msg := e.message
		if e.upstream4xxBody != nil {
			msg = msg + " targetUrl: " + string(c.Request.URI().Path()) + " response: " + *e.upstream4xxBody
		}
		response.Fail(c, e.status, msg)
		return
	}
	response.Fail(c, http.StatusInternalServerError, err.Error())
}

// queryHas 判断查询参数是否存在（用于还原 Spring 的 defaultValue）。
func queryHas(c *app.RequestContext, name string) bool {
	return c.Request.URI().QueryArgs().Has(name)
}

// ---------------------------------------------------------------------------
// apiserver I/O 错误与健康断路器
// ---------------------------------------------------------------------------

// apiIOFailureMessage 计算 I/O 错误文案。
//
// ISSUE-014 统一（2026-11-10）：原实现自带一套计数式断路器（2026-11-03 在
// transport 层 breaker.go 落地之前的观测近似——无窗口/无复位/打开后永不恢复）。
// 现删除本地计数，改为**观察 pkg/cluster 熔断状态**（orig 只有一套拦截器级熔断；
// `: null` 与 `fast-fail` 两种文案只是同一熔断在消息层的两种观测形态：
//
//	请求真实发出且 I/O 失败（熔断关闭或刚打开）⇒ ": null"（Java IOException null message）
//	熔断已打开、请求被拦截器拒发          ⇒ "…health circuit is open, fast-fail"
//
// 判定 = 错误链里是否是 CircuitOpenError（http.Client 会包 url.Error，errors.As 可穿透）。
func apiIOFailureMessage(clusterID, url string, err error) string {
	return apiIOFailureMessageMethod("GET", clusterID, url, err)
}

// apiIOFailureMessageMethod 与 apiIOFailureMessage 同语义，但**方法名可变**。
//
// 原版 Spring 的 ResourceAccessException 文案带真实方法名：
//
//	I/O error on <METHOD> request for "<url>": <cause>
//
// GET 侧固定 "GET"（健康检查）；写方法侧带 DELETE/POST/PUT/PATCH ——
// 原版写方法走 RestTemplate（KubeApiController.executeAndCache），
// 其 ResourceAccessException 用真实方法名。
func apiIOFailureMessageMethod(method, clusterID, url string, err error) string {
	if pkgcluster.IsCircuitOpenError(err) {
		return `I/O error on ` + method + ` request for "` + url + `": cluster ` + clusterID + ` health circuit is open, fast-fail`
	}
	return `I/O error on ` + method + ` request for "` + url + `": null`
}

// apiIOFailure 构造原版 apiserver I/O 错误（ResourceAccessException ⇒
// 全局 Exception 处理器输出 KuboardResponse.error(500, e.getMessage())）。
//
// 消息形态（实测原版）：
//
//	I/O error on GET request for "<url>": null                                     （首个真实失败）
//	I/O error on GET request for "<url>": cluster <id> health circuit is open, fast-fail（断路器打开后）
func apiIOFailure(clusterID, url string, err error) error {
	return newKBError(http.StatusInternalServerError, apiIOFailureMessage(clusterID, url, err))
}

// mapApiGroupCallError 映射 mapResourceNameToKindByApiVersion 里的 apiserver 调用失败。
//
// 原版该方法不捕获任何异常，按异常类型分流：
//   - HttpClientErrorException（4xx）⇒ handleHttpClientErrorException ⇒ 502 +
//     "<状态行> targetUrl: <请求URI> response: <响应体>"（KuboardExceptionHandler.java:
//     74-97，:87-89 在渲染时注入 targetUrl/response——构造点无请求上下文，存
//     upstream4xxBody 由 writeKBError 补）；
//   - HttpServerErrorException（5xx）⇒ 无专用 handler ⇒ Exception handler ⇒ 500 +
//     仅状态行（HttpStatusCodeException.getMessage() 不含响应体）；
//   - I/O ⇒ ResourceAccessException ⇒ Exception handler ⇒ 500 + I/O 文案。
func mapApiGroupCallError(clusterID, url string, err error) error {
	e := &apiServerError{}
	if errors.As(err, &e) {
		if e.status >= 500 {
			return newKBError(http.StatusInternalServerError, httpClientErrorMessage(e))
		}
		body := e.body
		return &kbError{
			status:          http.StatusBadGateway,
			message:         httpClientErrorMessage(e),
			upstream4xxBody: &body,
		}
	}
	return apiIOFailure(clusterID, url, err)
}

// httpClientErrorMessage 近似 Spring HttpClientErrorException.getMessage() 的
// "<status> <statusText>" 头部（原版完整文案依赖 Spring 内部截断规则，无法逐字还原）。
func httpClientErrorMessage(e *apiServerError) string {
	return strconv.Itoa(e.status) + " " + http.StatusText(e.status)
}

// ---------------------------------------------------------------------------
// deleteClusterCacheItems
// ---------------------------------------------------------------------------

// deleteClusterCacheItems 实现 DELETE /api/cluster.kuboard.cn/v4/cluster-cache/cluster-cache。
//
// 对应原 ClusterCacheService.deleteClusterCacheItems：按 id 硬删除缓存行，返回删除行数。
func (s *Services) deleteClusterCacheItems(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerDeleteClusterCacheItemsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	ids := r.Ids
	if len(ids) == 0 {
		response.OK(c, 0)
		return
	}
	res := s.DB.Where("id IN ?", ids).Delete(&db.TableClusterSyncData{})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, res.Error.Error())
		return
	}
	response.OK(c, int(res.RowsAffected))
}

// ---------------------------------------------------------------------------
// getClusterNamespaceTree
// ---------------------------------------------------------------------------

// getClusterNamespaceTree 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/cluster-namespace-tree。
//
// 对应原 ClusterCacheController.getClusterNamespaceTree：
// 返回「当前用户可见的集群 → 命名空间」树 + 该资源类型是否被缓存。
func (s *Services) getClusterNamespaceTree(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerGetClusterNamespaceTreeReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// 原版 defaultValue = "true"
	namespaced := r.Namespaced
	if !queryHas(c, "namespaced") {
		namespaced = true
	}

	items := s.clusterNamespaceTree(r.ApiGroupName, r.Resource, namespaced)

	tree := orderedmap.New().
		Put("apiGroup", r.ApiGroupName).
		Put("resource", r.Resource).
		Put("treeItems", items).
		Put("resourceCached", s.shouldCacheResource(r.ApiGroupName, r.Resource))
	response.OK(c, tree)
}

// clusterNamespaceTreeProbeConcurrency 是命名空间树构建时并发探测各集群
// 资源存在性（discovery）的上限。
const clusterNamespaceTreeProbeConcurrency = 8

// clusterNamespaceTree 构造集群/命名空间树。
func (s *Services) clusterNamespaceTree(apiGroup, resource string, namespaced bool) []*orderedmap.Map {
	var clusters []db.TableCluster
	_ = s.DB.Where("import_status = ? AND cache_health_status = ?", "success", "ready").
		Order("name ASC").Find(&clusters).Error

	items := make([]*orderedmap.Map, 0, len(clusters))
	byID := map[string]*orderedmap.Map{}
	for i := range clusters {
		cl := &clusters[i]
		item := orderedmap.New().
			Put("id", cl.ID).
			Put("name", cl.Name).
			Put("children", []*orderedmap.Map{})
		items = append(items, item)
		byID[cl.ID] = item
	}

	if !namespaced {
		// 集群作用域：只保留有 list 权限的集群
		return items
	}

	// 命名空间作用域：先过滤「集群里确实存在该资源类型」的集群。
	// 冷缓存时每个集群要打 1~2 次 apiserver discovery：有界并发（上限 8）避免
	// N 个集群串行 RTT 累加；结果按原集群顺序装配（输出顺序不变）。
	keptFlags := make([]bool, len(clusters))
	workers := min(len(clusters), clusterNamespaceTreeProbeConcurrency)
	jobs := make(chan int, len(clusters))
	for i := range clusters {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				keptFlags[idx] = s.resourceExistsInCluster(&clusters[idx], apiGroup, resource)
			}
		}()
	}
	wg.Wait()
	kept := make([]*orderedmap.Map, 0, len(items))
	for i := range clusters {
		if !keptFlags[i] {
			continue
		}
		kept = append(kept, byID[clusters[i].ID])
	}

	// 挂命名空间
	type nsRow struct {
		ClusterID string `gorm:"column:cluster_id"`
		Name      string `gorm:"column:k8s_name"`
	}
	var namespaces []nsRow
	_ = s.DB.Model(&db.TableClusterSyncData{}).
		Select("cluster_id, k8s_name").
		Where("k8s_api_version = ? AND k8s_api_group = ? AND k8s_resource_name = ?", "v1", "", "namespaces").
		Where("cluster_id IN (?)", s.DB.Model(&db.TableCluster{}).
			Select("id").Where("cache_health_status = ?", "ready")).
		Order("k8s_name ASC").Scan(&namespaces).Error

	for _, ns := range namespaces {
		item, ok := byID[ns.ClusterID]
		if !ok {
			continue
		}
		children, _ := item.Get("children")
		list, _ := children.([]*orderedmap.Map)
		list = append(list, orderedmap.New().
			Put("id", ns.ClusterID+"/"+ns.Name).
			Put("name", ns.Name).
			Put("clusterId", ns.ClusterID))
		item.Put("children", list)
	}

	// 原版：只保留有子节点的集群
	out := make([]*orderedmap.Map, 0, len(kept))
	for _, item := range kept {
		children, _ := item.Get("children")
		list, _ := children.([]*orderedmap.Map)
		if len(list) == 0 {
			continue
		}
		out = append(out, item)
	}
	return out
}

// shouldCacheResource 判断该 (apiGroup, resource) 是否被缓存。
//
// 对应原 ClusterCacheService.shouldCacheApiResource。
func (s *Services) shouldCacheResource(apiGroup, resource string) bool {
	cr, ok := cachedResourceByKey[apiGroup+"/"+resource]
	return ok && cr.SyncType != "nocache"
}

// resourceExistsInCluster 判断集群里是否存在该资源类型（需要连 apiserver）。
//
// 走 mapResourceNameToKindByApiVersion 的 discovery 缓存（kindMap：按集群 + apiGroup
// 缓存整份 discovery 文档的所有兄弟资源）。原实现每次请求实时打 apiserver discovery
// ⇒ clusterNamespaceTree 在 N 个集群上就是每集群 1~2 次 HTTP 往返（43 集群 ⇒ 43+ 次），
// 而这是打开「新建资源 / 作用域选择」面板的热路径。缓存后首次之后的请求零 HTTP 调用；
// 失败不缓存（与原行为同：集群不可达时下次仍会重试）。
//
// 判定与原实现等价：要求 discovery resources 里有同名条目
// （子资源名含 "/" 不属于可缓存资源类型，不在本函数调用口径内）。
func (s *Services) resourceExistsInCluster(cl *db.TableCluster, apiGroup, resource string) bool {
	info, err := s.mapResourceNameToKindByApiVersion(cl.ID, apiGroup, resource)
	return err == nil && info != nil
}

// ---------------------------------------------------------------------------
// checkResourceAvailable
// ---------------------------------------------------------------------------

// checkResourceAvailable 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/check-resource-available。
//
// ⚠️ 原版返回的是 **裸 KuboardAvailabilityResponse**（不走 KuboardResponse 信封）。
func (s *Services) checkResourceAvailable(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerCheckResourceAvailableReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// 两个分支都会给 out 赋值 ⇒ 初始化值不可观测，直接声明避免「假默认值」。
	var out *orderedmap.Map
	resourceKey := r.ApiGroup + "/" + r.Resource
	if strings.HasPrefix(resourceKey, "networking.k8s.io/ingressclasses/") {
		out = s.checkIngressControllerAvailable(r.ClusterId, resourceKey)
	} else {
		if _, err := s.mapResourceNameToKindByApiGroup(r.ClusterId, r.ApiGroup, r.Resource); err == nil {
			out = orderedmap.New().Put("available", true)
		} else {
			reason := resolveAvailabilityReason(err)
			hint := lookupAvailabilityHint(r.ApiGroup, r.Resource)
			out = orderedmap.New().
				Put("available", false).
				Put("reason", reason).
				Put("hint", availabilityHintPayload(hint))
		}
	}
	out.Put("timestamp", response.Now())

	body, err := json.Marshal(out)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	response.Emit(c, response.Shape{
		Status: http.StatusOK,
		CT:     "application/json;charset=UTF-8",
		Vary:   "accept-encoding",
		Body:   body,
		Mode:   response.ModeChunked,
	})
}

// checkIngressControllerAvailable 对应原 ClusterCacheService.checkIngressControllerAvailable。
func (s *Services) checkIngressControllerAvailable(clusterID, resourceKey string) *orderedmap.Map {
	controllerName := strings.TrimPrefix(resourceKey, "networking.k8s.io/ingressclasses/")
	if controllerName == "" {
		return orderedmap.New().
			Put("available", false).
			Put("reason", "RESOURCE_NOT_FOUND").
			Put("hint", availabilityHintPayload(&genericAvailabilityHint))
	}
	var matched *ingressControllerOption
	for i := range ingressControllerOptions {
		if ingressControllerOptions[i].ControllerName == controllerName {
			matched = &ingressControllerOptions[i]
			break
		}
	}
	if matched == nil {
		hint := availabilityHint{ResourceKey: resourceKey, ComponentName: controllerName}
		return orderedmap.New().
			Put("available", false).
			Put("reason", "RESOURCE_NOT_FOUND").
			Put("hint", availabilityHintPayload(&hint))
	}

	hint := availabilityHint{
		ResourceKey:    resourceKey,
		ComponentName:  matched.DisplayName,
		InstallCommand: matched.InstallCommand,
		InstallDocUrl:  matched.InstallDocUrl,
	}
	if s.reverseProbeMatches(clusterID, matched) {
		return orderedmap.New().Put("available", true)
	}
	return orderedmap.New().
		Put("available", false).
		Put("reason", "RESOURCE_NOT_FOUND").
		Put("hint", availabilityHintPayload(&hint))
}

// reverseProbeMatches 按 kinds + namePatterns 反查集群里是否已部署该组件。
func (s *Services) reverseProbeMatches(clusterID string, opt *ingressControllerOption) bool {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return false
	}
	cli, err := pkgcluster.BuildClient(&row)
	if err != nil {
		return false
	}
	matches := 0
	for _, kind := range opt.Kinds {
		info, err := s.lookupKindByKind(clusterID, "", kind)
		if err != nil || info == nil {
			continue
		}
		apiVersion := "v1"
		if info.APIGroup != "" {
			apiVersion = info.APIGroup + "/" + info.APIVersion
		}
		path := "/apis/" + apiVersion + "/" + info.Resource
		if info.Namespaced {
			path += "?limit=500"
		}
		body, err := clusterGet(cli, path)
		if err != nil {
			continue
		}
		var parsed struct {
			Items []struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			continue
		}
		for _, item := range parsed.Items {
			for _, pattern := range opt.NamePatterns {
				if simpleGlobMatch(pattern, item.Metadata.Name) {
					matches++
					break
				}
			}
		}
	}
	return matches >= opt.MatchThreshold
}

// simpleGlobMatch 复刻原 ClusterCacheService.simpleGlobMatch。
//
// 实现已上移至 oekit/pkg/pathx 的 MatchSimpleGlob（pkg v0.35.0 起）；
// 语义逐字一致（单星、空串不匹配、第二颗起字面量），2,000,000 例差分 fuzz 0 差异。
func simpleGlobMatch(pattern, name string) bool {
	return pathx.MatchSimpleGlob(pattern, name)
}

// resolveAvailabilityReason 复刻原 ClusterCacheService.resolveReason。
func resolveAvailabilityReason(err error) string {
	e := &kbError{}
	if errors.As(err, &e) {
		// 原版：cause 链里有 404 的 HttpClientErrorException ⇒ API_GROUP_NOT_FOUND
		if e.status == http.StatusNotFound && e.message == apiGroupNotFoundMarker {
			return "API_GROUP_NOT_FOUND"
		}
	}
	return "RESOURCE_NOT_FOUND"
}

// apiGroupNotFoundMarker 是内部标记：apiserver 返回 404（apiGroup 不存在）。
const apiGroupNotFoundMarker = "__api_group_not_found__"

// lookupAvailabilityHint 查询内置组件清单。
func lookupAvailabilityHint(apiGroup, resource string) *availabilityHint {
	key := apiGroup + "/" + resource
	for i := range availabilityHints {
		if availabilityHints[i].ResourceKey == key {
			return &availabilityHints[i]
		}
	}
	return &genericAvailabilityHint
}

// availabilityHintPayload 构造 hint 的 JSON（null 字段不出现）。
//
// 原版 KuboardResourceAvailabilityHint 的未设置字段是 null（Jackson NON_NULL 省略）；
// Go 侧用空串表示「未设置」⇒ 空串跳过，generic hint 因此只出现三个字段。
func availabilityHintPayload(h *availabilityHint) *orderedmap.Map {
	if h == nil {
		return nil
	}
	out := orderedmap.New().
		Put("resourceKey", h.ResourceKey).
		Put("componentName", h.ComponentName)
	for _, kv := range [][2]string{
		{"description", h.Description},
		{"homepage", h.Homepage},
		{"installCommand", h.InstallCommand},
		{"installDocUrl", h.InstallDocUrl},
	} {
		if kv[1] != "" {
			out.Put(kv[0], kv[1])
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// crdPrinterColumns
// ---------------------------------------------------------------------------

// crdPrinterColumns 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/crd-printer-columns。
//
// 对应原 CrdPrinterColumnService.listPrinterColumns：从缓存里取 CRD 的
// additionalPrinterColumns。
func (s *Services) crdPrinterColumns(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerCrdPrinterColumnsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if strings.TrimSpace(r.ApiGroup) == "" || strings.TrimSpace(r.Resource) == "" {
		response.OK(c, []*cluster.CrdPrinterColumnItem{})
		return
	}

	crdName := r.Resource + "." + r.ApiGroup
	q := s.DB.Model(&db.TableClusterSyncData{}).
		Where("k8s_api_group = ? AND k8s_resource_name = ? AND k8s_name = ?",
			"apiextensions.k8s.io", "customresourcedefinitions", crdName)
	if strings.TrimSpace(r.ClusterId) != "" {
		q = q.Where("cluster_id = ?", r.ClusterId)
	} else {
		q = q.Where("cluster_id IN (?)", s.DB.Model(&db.TableCluster{}).
			Select("id").Where("cache_health_status = ?", "ready"))
	}

	var row db.TableClusterSyncData
	if err := q.Order("cluster_id ASC").Limit(1).First(&row).Error; err != nil {
		response.OK(c, []*cluster.CrdPrinterColumnItem{})
		return
	}

	columns := parseCrdPrinterColumns(derefStr(row.K8sObjectContent), r.ApiVersion)
	response.OK(c, columns)
}

// parseCrdPrinterColumns 从缓存的 CRD 内容里解析 additionalPrinterColumns。
func parseCrdPrinterColumns(content, apiVersion string) []*cluster.CrdPrinterColumnItem {
	out := make([]*cluster.CrdPrinterColumnItem, 0)
	if strings.TrimSpace(content) == "" {
		return out
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Name                     string `json:"name"`
				Storage                  bool   `json:"storage"`
				Served                   bool   `json:"served"`
				AdditionalPrinterColumns []struct {
					Name        string `json:"name"`
					Type        string `json:"type"`
					JSONPath    string `json:"jsonPath"`
					Description string `json:"description"`
					Priority    *int32 `json:"priority"`
					Format      string `json:"format"`
				} `json:"additionalPrinterColumns"`
			} `json:"versions"`
			AdditionalPrinterColumns []struct {
				Name        string `json:"name"`
				Type        string `json:"type"`
				JSONPath    string `json:"jsonPath"`
				Description string `json:"description"`
				Priority    *int32 `json:"priority"`
				Format      string `json:"format"`
			} `json:"additionalPrinterColumns"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(content), &crd); err != nil {
		return out
	}

	type column = struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		JSONPath    string `json:"jsonPath"`
		Description string `json:"description"`
		Priority    *int32 `json:"priority"`
		Format      string `json:"format"`
	}

	var selected []column
	if strings.TrimSpace(apiVersion) != "" {
		versionName := apiVersion
		if _, after, ok := strings.Cut(apiVersion, "/"); ok {
			versionName = after
		}
		for _, v := range crd.Spec.Versions {
			if v.Name == versionName {
				selected = v.AdditionalPrinterColumns
				break
			}
		}
	}
	if len(selected) == 0 {
		for _, v := range crd.Spec.Versions {
			if v.Storage {
				selected = v.AdditionalPrinterColumns
				break
			}
		}
	}
	if len(selected) == 0 {
		for _, v := range crd.Spec.Versions {
			if v.Served {
				selected = v.AdditionalPrinterColumns
				break
			}
		}
	}
	if len(selected) == 0 {
		selected = crd.Spec.AdditionalPrinterColumns
	}

	for _, col := range selected {
		if strings.TrimSpace(col.Name) == "" || strings.TrimSpace(col.JSONPath) == "" {
			continue
		}
		item := &cluster.CrdPrinterColumnItem{
			Name:        col.Name,
			Type:        col.Type,
			JsonPath:    col.JSONPath,
			Description: col.Description,
			Format:      col.Format,
		}
		if item.Type == "" {
			item.Type = "string"
		}
		if col.Priority != nil {
			item.Priority = *col.Priority
		}
		out = append(out, item)
	}
	return out
}

// ---------------------------------------------------------------------------
// mapKindToResourceName / mapResourceNameToKind
// ---------------------------------------------------------------------------

// mapKindToResourceName 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/kind-to-resource-name。
//
// 对应原 ClusterCacheService.mapKindToResourceName。
func (s *Services) mapKindToResourceName(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerMapKindToResourceNameReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	info, err := s.lookupKindByKind(r.ClusterId, r.ApiVersion, r.Kind)
	if err != nil {
		writeKBError(c, err)
		return
	}
	response.OK(c, kindInfoPayload(info))
}

// mapResourceNameToKind 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/resource-name-to-kind。
//
// 对应原 ClusterCacheService.mapResourceNameToKindByApiGroup。
func (s *Services) mapResourceNameToKind(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerMapResourceNameToKindReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	info, err := s.mapResourceNameToKindByApiGroup(r.ClusterId, r.ApiGroup, r.Resource)
	if err != nil {
		writeKBError(c, err)
		return
	}
	response.OK(c, kindInfoPayload(info))
}

// kindInfoPayload 构造 KindToResourceNameItem 的 JSON。
func kindInfoPayload(info *kindInfo) *orderedmap.Map {
	return orderedmap.New().
		Put("apiGroup", info.APIGroup).
		Put("apiVersion", info.APIVersion).
		Put("kind", info.Kind).
		Put("resource", info.Resource).
		Put("namespaced", info.Namespaced)
}

// ---------------------------------------------------------------------------
// kind ↔ resource 映射缓存（对齐原 ClusterCacheService 的两个静态 map）
// ---------------------------------------------------------------------------
//
// 原版 resourceNameToKindMap / kindToResourceNameMap 是**无 TTL** 的静态 map，
// 拉一次发现文档会把整组兄弟资源一并灌入（ClusterCacheService.java:1167 /
// 1037）；purge 只在超 2000 条时清 NOT_FOUND 哨兵，正命中永不过期。照抄：
// 成功映射不设 TTL + 兄弟灌入。否则 cacheDataCount 这类逐资源循环每分钟把同
// 一批发现文档全量重拉（40 资源 × 2 跳 × 隧道 RTT ⇒ 单请求 45s+ 挂死）。
//
// 错误缓存口径同样对齐原版：
//   - mapResourceNameToKindByApiGroup 的 400 落 NOT_FOUND 哨兵，5 分钟内
//     直接回 400 不打 apiserver（NOT_FOUND_EXPIRE_MS=300000）；
//   - mapResourceNameToKindByApiVersion 的 400 不缓存（@Cacheable 不缓存
//     异常、静态 map 也不写哨兵）⇒ 逐次重放。
//
// ⚠️ 不接 ConfigCache 的 500 条 / 30 分钟（CaffeineConfig 给 KindToResourceName /
// ResourceNameToKind 注册的是 kuboardUserAuthority 参数）：那是 Spring @Cacheable
// 的**外层**，key 含 clusterId（方法参数 SimpleKey），而方法体内先查上面两张静态
// map（ClusterCacheService.java:1168 / 1283）——外层过期只会重新进方法并命中静态
// map，不产生 apiserver 调用 ⇒ 对调用方不可观测（既不缩短陈旧窗口，也不增加负载）。
// 真正决定陈旧窗口的是静态 map 的「无 TTL + 超 2000 只清 NOT_FOUND 哨兵」
// （ClusterCacheService.java:1355-1361）。把 500 套到合并后的单张 map 上反而会：
//   - 给真映射加容量上限（Java 真实上限是 2000 且只清哨兵）⇒ CRD 多的大集群会
//     逐请求回源；
//   - 30 分钟 TTL 引入 Java 没有的周期性 apiserver 重拉（apiserver 抖动时把
//     「稳定返回」变成 400/502）。
// diagnostics 的 cache-evict=all 清这两个名字时，Java 清的是外层 Caffeine
// （DiagnosticsService.java:1003-1010），静态 map 不动 ⇒ 复刻端不清 kindMap 等价。

const notFoundExpire = 300 * time.Second

// maxKindMapEntries 是 kindMap 缓存的条目数上限（对齐原版 2000 条）。
//
// 用变量而非常量：单测要能临时压低阈值来触发清扫分支（常量不可赋值）。
var maxKindMapEntries = 2000

var kindMapCache sync.Map      // key -> *kindInfo（正命中；NOT_FOUND 哨兵也是 kindInfo）
var kindMapNotFoundAt sync.Map // key -> time.Time（NOT_FOUND 哨兵时间戳）

// kindMapSize 是 kindMapCache 的条目数（原子计数）。
//
// 为什么要有它：原实现每次写入都 Range 整个 map 数一遍条目（O(n)），
// 而写入发生在**每条兄弟资源**的灌入路径上 ⇒ 一次发现文档（数十个兄弟）
// 触发数十次全表扫描，条目上千后写入成本随 n 线性上升 ⇒ O(n²)。
//
// 现在写入只做 O(1) 的计数维护，判定是否清扫读计数器即可。
var kindMapSize atomic.Int64

// kindMapFlight 合并同键并发回源（oekit singleflight）：apiserver 报错时
// 同批等待者共享同一个错误，而不是各自拿锁后逐个重打——修掉原实现
// 「N 个并发请求 ⇒ N 次串行 apiserver 调用」的错误风暴。
var kindMapFlight = singleflight.New[*kindInfo]()

// kindMapStore 直接写入一条映射（兄弟灌入 / 哨兵）。整体替换、不取锁，
// 避免并发灌入的锁序死锁（原版就是无锁 ConcurrentHashMap.put）。
//
// 计数维护：写入前先看该 key 是否**首次**出现（Load 未命中）⇒ 只有首次出现
// 才 +1；重复写同 key（兄弟灌入的幂等重写）不重复计数 ⇒ 计数与实际条目数一致。
func kindMapStore(key string, info *kindInfo) {
	if _, existed := kindMapCache.Load(key); !existed {
		kindMapSize.Add(1)
	}
	kindMapCache.Store(key, info)
	if info != nil && info.Resource != "NOT_FOUND" {
		// 正命中覆盖了同 key 的旧哨兵 ⇒ 旧时间戳作废（否则它留在
		// kindMapNotFoundAt 里悬着：既占内存，又让清扫误判该 key 是哨兵）。
		kindMapNotFoundAt.Delete(key)
	}
	purgeKindMapIfNeeded()
}

// purgeKindMapIfNeeded 对齐原 purgeResourceNameToKindIfNeeded：超 2000 条时
// 只清 NOT_FOUND 哨兵，正命中保留。
//
// 判定读原子计数器（O(1)）而不是 Range 全表数（O(n)）——写入路径每条兄弟
// 资源都调一次，全表数 ⇒ 一次发现文档 O(n·m)，n 上千时写入成为瓶颈。
//
// ⚠ 清扫口径的修正：哨兵条目在 kindMapNotFoundAt 里有时间戳，但**哨兵本身**
// 也占据 kindMapCache 的一个槽位（info.Resource == "NOT_FOUND"）。原实现
// 按 kindMapNotFoundAt 的键去删 kindMapCache ⇒ 删掉的是「曾落过哨兵」的 key，
// 其中可能已被**后来的正命中覆盖**（同 key 先 400 哨兵、后成功命中 ⇒
// kindMapCache 里已是正命中，但 kindMapNotFoundAt 仍留有旧时间戳 ⇒
// 清扫时把这条正命中误删 ⇒ 下次请求又去打 apiserver）。
//
// 现在按**当前值判定**：只删当前值仍是哨兵（info.Resource == "NOT_FOUND"）
// 的条目 ⇒ 与原版「只清 NOT_FOUND 哨兵、正命中保留」逐字一致。
func purgeKindMapIfNeeded() {
	if kindMapSize.Load() <= int64(maxKindMapEntries) {
		return
	}
	kindMapCache.Range(func(k, v any) bool {
		info, ok := v.(*kindInfo)
		if !ok || info == nil || info.Resource != "NOT_FOUND" {
			return true // 正命中保留
		}
		if kindMapCache.CompareAndDelete(k, v) {
			kindMapSize.Add(-1)
		}
		kindMapNotFoundAt.Delete(k)
		return true
	})
}

// kindMapLoadTimeout 是单次 kind 映射回源的上界（#84：避免 singleflight
// 用 Background ctx 永久挂住同 key 的所有等待者）。
const kindMapLoadTimeout = 60 * time.Second

// kindMapCached 以 singleflight 方式取映射：并发同 key 只打一次 apiserver。
func kindMapCached(ctx context.Context, key string, fn func(context.Context) (*kindInfo, error)) (*kindInfo, error) {
	if info, ok := loadKindInfo(key); ok {
		return info, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loadCtx, cancel := context.WithTimeout(ctx, kindMapLoadTimeout)
	defer cancel()
	return kindMapFlight.Do(loadCtx, key, func(loadCtx context.Context) (*kindInfo, error) {
		// 双检：等锁期间兄弟可能已经灌入同一 key（apiservers 全量灌入）。
		if info, ok := loadKindInfo(key); ok {
			return info, nil
		}
		info, err := fn(loadCtx)
		if err != nil {
			return nil, err
		}
		kindMapStore(key, info)
		return info, nil
	})
}

// loadKindInfo 读正命中条目（未命中返回 false）。
func loadKindInfo(key string) (*kindInfo, bool) {
	v, ok := kindMapCache.Load(key)
	if !ok {
		return nil, false
	}
	info, ok := v.(*kindInfo)
	return info, ok && info != nil
}

// mapKindToResourceName 按 kind 反查 resource（原 ClusterCacheService.mapKindToResourceName）。
func (s *Services) lookupKindByKind(clusterID, apiVersion, kind string) (*kindInfo, error) {
	// key 不含 clusterId（原 kindToResourceNameMap 的 key 就是 apiVersion+"/"+kind，
	// 跨集群共享同一槽位——照抄该 quirk）。
	return kindMapCached(context.Background(), "k|"+apiVersion+"|"+kind, func(ctx context.Context) (*kindInfo, error) {
		return s.lookupKindByKindUncached(ctx, clusterID, apiVersion, kind)
	})
}

func (s *Services) lookupKindByKindUncached(ctx context.Context, clusterID, apiVersion, kind string) (*kindInfo, error) {
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		return nil, err
	}
	url := "/apis/" + apiVersion + "/"
	if apiVersion == "v1" || apiVersion == "" || apiVersion == "api/v1" {
		url = "/api/v1/"
	}
	body, err := clusterGetCtx(ctx, cli, url, 0)
	if err != nil {
		e := &apiServerError{}
		if errors.As(err, &e) {
			if e.status == http.StatusNotFound {
				return nil, newKBError(http.StatusNotFound, e.body)
			}
			// 原版 catch HttpClientErrorException ⇒ 502 + e.getMessage()
			return nil, newKBError(http.StatusBadGateway, httpClientErrorMessage(e))
		}
		return nil, apiIOFailure(clusterID, cli.Host+url, err)
	}
	var parsed struct {
		Resources []struct {
			Name       string `json:"name"`
			Kind       string `json:"kind"`
			Namespaced bool   `json:"namespaced"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		// 原版 Jackson 异常落 @ExceptionHandler(Exception) ⇒ 500 + e.getMessage()
		return nil, newKBError(http.StatusInternalServerError, err.Error())
	}
	// 原版 1022-1038：整份文档逐条灌入 kindToResourceNameMap（兄弟全命中）。
	var hit *kindInfo
	for _, res := range parsed.Resources {
		if strings.Index(res.Name, "/") > 0 {
			continue
		}
		item := &kindInfo{APIGroup: "", APIVersion: apiVersion, Kind: res.Kind,
			Resource: res.Name, Namespaced: res.Namespaced}
		if idx := strings.Index(apiVersion, "/"); idx > 0 {
			item.APIGroup = apiVersion[:idx]
		}
		kindMapStore("k|"+apiVersion+"|"+res.Kind, item)
		if res.Kind == kind {
			hit = item
		}
	}
	if hit != nil {
		return hit, nil
	}
	return nil, newKBError(http.StatusBadRequest,
		"不能找到对应的 apiVersion 和 kind "+apiVersion+"/"+kind)
}

// mapResourceNameToKindByApiGroup 按 apiGroup + resource 反查 kind。
//
// 对应原 ClusterCacheService.mapResourceNameToKindByApiGroup。
func (s *Services) mapResourceNameToKindByApiGroup(clusterID, apiGroup, resource string) (*kindInfo, error) {
	// 原版 1051-1118：与 mapResourceNameToKindByApiVersion 共用同一张
	// resourceNameToKindMap（key = clusterId/apiGroup/resource，apiGroup 与
	// apiGroupVersion 槽位相同 ⇒ 两入口缓存互相可见，NOT_FOUND 哨兵也互见）。
	// 任何 fetch 失败落 NOT_FOUND 哨兵 + 时间戳，5 分钟内直接 400 不打
	// apiserver（NOT_FOUND_EXPIRE_MS）；过期删哨兵后重探。
	key := "r|" + clusterID + "|" + apiGroup + "|" + resource
	fail := func() error {
		return newKBError(http.StatusBadRequest, "不能找到对应的 apiGroup 和 resource "+apiGroup+"/"+resource)
	}
	notFound := func() error {
		kindMapStore(key, &kindInfo{Resource: "NOT_FOUND"})
		kindMapNotFoundAt.Store(key, time.Now())
		return fail()
	}
	if info, ok := loadKindInfo(key); ok {
		if info.Resource != "NOT_FOUND" {
			return info, nil
		}
		if ts, ok2 := kindMapNotFoundAt.Load(key); ok2 && time.Since(ts.(time.Time)) < notFoundExpire {
			return nil, fail()
		}
		// 哨兵过期：删条目并同步维护计数（原实现只删不计数 ⇒ 计数会漂高）。
		if kindMapCache.CompareAndDelete(key, info) {
			kindMapSize.Add(-1)
		}
		kindMapNotFoundAt.Delete(key)
	}

	var apiVersions []string
	if apiGroup == "" {
		apiVersions = []string{"v1"}
	} else {
		cli, err := s.clusterClient(clusterID)
		if err != nil {
			// 原版：buildClusterRestClient 抛出的异常也在 try 里 ⇒ 统一 400
			return nil, notFound()
		}
		body, err := clusterGet(cli, "/apis/"+apiGroup)
		if err != nil {
			return nil, notFound()
		}
		apiVersions = append(apiVersions, apiserverPreferredGroupVersion(body))
		for _, v := range apiserverGroupVersions(body) {
			if !containsString(apiVersions, v) {
				apiVersions = append(apiVersions, v)
			}
		}
	}

	for _, v := range apiVersions {
		if v == "" {
			continue
		}
		info, err := s.mapResourceNameToKindByApiVersion(clusterID, v, resource)
		if err == nil {
			kindMapStore(key, info) // 原版 1103 put(key, result)
			return info, nil
		}
		// 原版 for 循环里只 catch KuboardException（400 类）空吞；
		// HttpClientErrorException/HttpServerErrorException 向上抛出 ⇒ 502/500。
		// 2026-11-22 订正：此前 errors.As 一律 continue，会把上游 4xx/5xx 的
		// kbError（本轮 mapApiGroupCallError 分型产物）吞成末位 notFound 400。
		// ISSUE-086：集群不存在（KbAssert.Exists → 404 KuboardException）**也**属
		// KuboardException ⇒ 原版同样空吞 ⇒ 最终落到末尾的 400「不能找到对应的
		// apiGroup 和 resource」。上游 HTTP 错由 mapApiGroupCallError 分型成
		// 502/500（不会是 404）⇒ 用 404 精确区分「集群不存在」。
		e := &kbError{}
		if errors.As(err, &e) {
			if e.status == http.StatusBadRequest || e.status == http.StatusNotFound {
				continue
			}
		}
		return nil, err
	}
	return nil, notFound()
}

// mapResourceNameToKindByApiVersion 按 apiGroupVersion + resource 反查 kind。
func (s *Services) mapResourceNameToKindByApiVersion(clusterID, apiGroupVersion, resource string) (*kindInfo, error) {
	return kindMapCached(context.Background(), "r|"+clusterID+"|"+apiGroupVersion+"|"+resource, func(ctx context.Context) (*kindInfo, error) {
		return s.mapResourceNameToKindByApiVersionUncached(ctx, clusterID, apiGroupVersion, resource)
	})
}

func (s *Services) mapResourceNameToKindByApiVersionUncached(ctx context.Context, clusterID, apiGroupVersion, resource string) (*kindInfo, error) {
	apiVersion := apiGroupVersion
	if apiGroupVersion == "" {
		apiVersion = "v1"
	}
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		return nil, err
	}
	if apiVersion != "v1" && !strings.Contains(apiVersion, "/") {
		body, err := clusterGetCtx(ctx, cli, "/apis/"+apiVersion, 0)
		if err != nil {
			return nil, mapApiGroupCallError(clusterID, cli.Host+"/apis/"+apiVersion, err)
		}
		apiVersion = apiserverPreferredGroupVersion(body)
	}
	url := "/apis/" + apiVersion + "/"
	if apiVersion == "v1" {
		url = "/api/v1/"
	}
	body, err := clusterGetCtx(ctx, cli, url, 0)
	if err != nil {
		return nil, mapApiGroupCallError(clusterID, cli.Host+url, err)
	}
	var parsed struct {
		Resources []struct {
			Name       string `json:"name"`
			Kind       string `json:"kind"`
			Namespaced bool   `json:"namespaced"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		// 原版 Jackson 异常落 @ExceptionHandler(Exception) ⇒ 500 + e.getMessage()
		return nil, newKBError(http.StatusInternalServerError, err.Error())
	}
	// 原版 1152-1168：整份文档逐条构造 item 灌入静态 map（key 用入参
	// apiGroupVersion），再按 key 取 requested resource ⇒ 同组兄弟资源一次
	// 拉取全部命中。过滤条件照抄 n.indexOf("/") <= 0。
	var hit *kindInfo
	for _, res := range parsed.Resources {
		if strings.Index(res.Name, "/") > 0 {
			continue
		}
		item := &kindInfo{APIGroup: "", APIVersion: apiVersion, Kind: res.Kind,
			Resource: res.Name, Namespaced: res.Namespaced}
		if idx := strings.Index(apiVersion, "/"); idx > 0 {
			item.APIGroup = apiVersion[:idx]
		}
		kindMapStore("r|"+clusterID+"|"+apiGroupVersion+"|"+res.Name, item)
		if res.Name == resource {
			hit = item
		}
	}
	if hit != nil {
		return hit, nil
	}
	return nil, newKBError(http.StatusBadRequest,
		"不能找到对应的 apiVersion 和 resource "+apiGroupVersion+"/"+resource)
}

// ---------------------------------------------------------------------------
// listK8sObjectDirectly
// ---------------------------------------------------------------------------

// listK8sObjectDirectly 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/direct。
//
// 对应原 ClusterCacheDirectService.listK8sObjectDirectly（分块版）。
func (s *Services) listK8sObjectDirectly(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerListK8sObjectDirectlyReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	kind, err := s.mapResourceNameToKindByApiVersion(r.ClusterId, r.ApiVersion, r.Resource)
	if err != nil {
		writeKBError(c, err)
		return
	}
	url := "/apis/" + r.ApiVersion
	if r.ApiVersion == "v1" {
		url = "/api/v1"
	}
	if r.Namespace != "" && r.Namespace != "*" {
		url += "/namespaces/" + r.Namespace
	}
	url += "/" + r.Resource
	if r.Limit > 0 {
		url += "?limit=" + strconv.Itoa(int(r.Limit))
		if r.ContinueToken != "" {
			url += "&continue=" + r.ContinueToken
		}
	}
	cli, err := s.clusterClient(r.ClusterId)
	if err != nil {
		// 原版 ClusterCacheDirectService.fetchRawList（155-179）：
		// buildClusterRestClient 在 try 内 ⇒ 集群不存在（KbAssert.Exists →
		// 404 KuboardException）被 catch(Throwable) 包成 502
		// 「调用集群 X 的接口失败 <url>」。实测原版日志 Caused by 链：
		//   KuboardException(404 cluster not found)
		//     ← ClusterBuilderCacheSupport.getClusterHttpClientBuilderFromSimpleCacheManager
		//     ← ClusterClientFactory.buildClusterRestClient
		//     ← ClusterCacheDirectService.fetchRawList
		writeKBError(c, newKBError(http.StatusBadGateway,
			"调用集群 "+r.ClusterId+" 的接口失败 "+url))
		return
	}
	body, err := clusterGet(cli, url)
	if err != nil {
		e := &apiServerError{}
		if errors.As(err, &e) {
			// 只有 **410** 才是「continue token 失效」；此前这里把任何 apiserver 错误
			// 都当成过期（2026-12-08 实测：受限 SA 读 secrets 的 403 被改写成 410
			// 「列表已过期」⇒ 前端 classifyStatus 拿不到 403，横幅显示「加载失败」
			// 而不是「无权限」，P2-5 因此失效）。
			if e.status == http.StatusGone {
				writeKBError(c, newKBError(http.StatusGone,
					"集群 "+r.ClusterId+" 的列表已过期（continue token 失效），请重新加载 "+url))
				return
			}
			// apiserver 的 403 原样透出：前端按「无权限」分类并禁用对应数据源。
			if e.status == http.StatusForbidden {
				writeKBError(c, newKBError(http.StatusForbidden,
					"无权限访问集群 "+r.ClusterId+" 的资源 "+r.Resource))
				return
			}
		}
		writeKBError(c, mapApiGroupCallError(r.ClusterId, cli.Host+url, err))
		return
	}

	var parsed struct {
		Metadata struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []json.RawMessage `json:"items"`
	}
	_ = json.Unmarshal([]byte(body), &parsed)

	var row db.TableCluster
	_ = s.DB.Where("id = ?", r.ClusterId).First(&row).Error

	// ISSUE-166：直连兜底路径同样要保序（原版 Jackson 绑 LinkedHashMap ⇒
	// 保持 apiserver 的键序；NON_NULL ⇒ null 字段不输出）。此前先解成
	// map[string]any 再输出 ⇒ 嵌套键序全被字母序化。
	list := make([]*orderedmap.Map, 0, len(parsed.Items))
	for _, rawItem := range parsed.Items {
		decoded, err := decodeJSONPreserveOrder(rawItem)
		if err != nil {
			continue
		}
		item, ok := decoded.(*orderedmap.Map)
		if !ok {
			continue
		}
		metaVal, _ := item.Get("metadata")
		meta, ok := metaVal.(*orderedmap.Map)
		if !ok || meta == nil {
			continue
		}
		objectName := orderedMapString(meta, "name")
		if r.Name != "" && !strings.Contains(objectName, r.Name) {
			continue
		}
		if r.OwnerUid != "" && !orderedOwnerUIDMatched(meta, r.OwnerUid) {
			continue
		}
		item.Put("apiVersion", r.ApiVersion)
		item.Put("kind", kind.Kind)
		uid := orderedMapString(meta, "uid")
		list = append(list, orderedmap.New().
			Put("id", uid).
			Put("clusterId", r.ClusterId).
			Put("clusterName", row.Name).
			Put("data", item).
			Put("healthValue", 0))
	}

	out := orderedmap.New().Put("list", list)
	if parsed.Metadata.Continue != "" {
		out.Put("continueToken", parsed.Metadata.Continue)
	}
	out.Put("limit", int64(r.Limit))
	response.OK(c, out)
}

// orderedMapString 从保序对象里取字符串字段。
func orderedMapString(m *orderedmap.Map, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m.Get(key)
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

// orderedOwnerUIDMatched 判断保序对象是否带匹配的 ownerReferences.uid。
func orderedOwnerUIDMatched(meta *orderedmap.Map, ownerUID string) bool {
	refsVal, ok := meta.Get("ownerReferences")
	if !ok {
		return false
	}
	refs, _ := refsVal.([]any)
	for _, raw := range refs {
		ref, _ := raw.(*orderedmap.Map)
		if ref == nil {
			continue
		}
		if orderedMapString(ref, "uid") == ownerUID {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// search
// ---------------------------------------------------------------------------

// search 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/search。
//
// 对应原 ClusterCacheSearchService.search：跨资源类型按名称检索，结果按 Kind 分组。
func (s *Services) search(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerSearchReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	startedAt := time.Now()

	// 原版 normalizeKeyword：trim 后为空 ⇒ KuboardException(400, "keyword 不能为空白字符")。
	// （空串本身在契约闸就被拦下：@NotEmpty ⇒ "search.keyword: must not be empty"）
	keyword := strings.TrimSpace(r.Keyword)
	if keyword == "" {
		response.Fail(c, http.StatusBadRequest, "keyword 不能为空白字符")
		return
	}
	perTypeLimit := 5
	if queryHas(c, "limit") {
		perTypeLimit = int(r.Limit)
	}
	perTypeLimit = clampInt(perTypeLimit, 1, 20)
	globalCap := 30
	if queryHas(c, "globalLimit") {
		globalCap = int(r.GlobalLimit)
	}
	globalCap = clampInt(globalCap, 1, 100)

	groups := make([]*orderedmap.Map, 0)
	searchedTypes := 0
	truncated := false

	types := s.searchTypeList(r.ApiGroups, r.Resources)
	clusters := s.readyClusters(r.ClusterIds)
	if len(types) > 0 && len(clusters) > 0 {
		type groupAccumulator struct {
			apiGroup   string
			resource   string
			kind       string
			namespaced bool
			total      int64
			hits       []*orderedmap.Map
		}
		acc := map[string]*groupAccumulator{}
		order := make([]string, 0)

		// 全部资源类型 × 全部候选集群的命中总数：**一条** GROUP BY 聚合查出
		//（原实现按类型循环、每类型一条 ⇒ len(types) 次 LIKE 全表扫，实测配置 28 次）。
		//
		// 口径等价性：每个 (类型, 集群) 的计数 WHERE 与下面取行的 WHERE 完全相同
		//（cluster_id + api_group + resource + name LIKE），聚合只是把同批 WHERE
		// 按 (cluster_id, k8s_api_group, k8s_resource_name) 分组求和 ⇒ 逐项相等。
		// 关键字含 % 或 _ 时 LIKE 语义不变（两侧同参）。
		keywordLike := "%" + keyword + "%"
		totalsByType := s.searchTypeTotalsBatch(clusters, types, keywordLike)

		// 已收集到的命中总数（按 types 顺序累计）：全局上限用尽后，后续类型
		// 只可能在最终裁剪阶段被丢弃 ⇒ 无需再为它们逐集群取行。
		cumulativeHits := 0
		for _, t := range types {
			key := t.apiGroup + "/" + t.resource
			typeTotals := totalsByType[key]

			if cumulativeHits >= globalCap {
				// 原实现在该分支会为有命中的后续类型照样取行建组，但最终裁剪在
				// 全局上限处 break ⇒ 结果只有「truncated=true / 组被丢弃 / 不进
				// groups」。这里只需判断该类型有没有命中来保持 truncated 与
				// searchedTypes 等价。
				for _, cl := range clusters {
					if typeTotals[cl.ID] > 0 {
						truncated = true
						break
					}
				}
				searchedTypes++
				continue
			}

			for _, cl := range clusters {
				total := typeTotals[cl.ID]
				if total == 0 {
					// 该 (类型 × 集群) 组合零命中 ⇒ 聚合已给出确证 ⇒ 跳过取行。
					//
					// 为什么可以跳：命中数与取行用**同一条 WHERE**（同表同软删口径），
					// 聚合为 0 ⇒ 该组合确实一行都没有 ⇒ 原实现取到的 rows 必为空 ⇒
					// 对输出的贡献是「0 条 hits、total += 0、不置 truncated」⇒ 跳过等价。
					//
					// 收益：原实现对**每个** (类型 × 集群) 组合都打一次 LIKE 取行
					//（实测配置约 28 类型 × 43 集群 ⇒ 1200 次全表扫），绝大多数组合
					// 零命中 ⇒ 改为「每类型 1 次聚合 + 仅对有命中的组合取行」。
					continue
				}
				g, exists := acc[key]
				if exists && len(g.hits) >= perTypeLimit {
					// 该类型命中数已达每类上限 perTypeLimit：原实现仍会对本集群
					// 再查一次（取到的行在 append 前就 break 掉了）⇒ 跳过这次查询，
					// 仅保留 total 累加与 truncated 判据 ⇒ 输出等价。
					g.total += total
					if total > int64(len(g.hits)) {
						truncated = true
					}
					continue
				}
				// 只取构造 hit 用到的 4 列（不取 MEDIUMTEXT 的 k8s_object_content）。
				q := s.DB.Model(&db.TableClusterSyncData{}).
					Select("k8s_namespace", "k8s_name", "k8s_uid", "k8s_creation_timestamp").
					Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
						cl.ID, t.apiGroup, t.resource).
					Where("k8s_name LIKE ?", keywordLike).
					Order("k8s_namespace ASC, k8s_name ASC").
					Limit(perTypeLimit + 1)
				var rows []db.TableClusterSyncData
				if err := q.Find(&rows).Error; err != nil {
					continue
				}

				if !exists {
					g = &groupAccumulator{apiGroup: t.apiGroup, resource: t.resource,
						kind: t.kind, namespaced: t.namespaced}
					acc[key] = g
					order = append(order, key)
				}
				g.total += total
				for i := range rows {
					if len(g.hits) >= perTypeLimit {
						break
					}
					g.hits = append(g.hits, orderedmap.New().
						Put("clusterId", cl.ID).
						Put("clusterName", cl.Name).
						Put("apiGroup", t.apiGroup).
						Put("resource", t.resource).
						Put("kind", t.kind).
						Put("apiVersion", t.apiVersion).
						Put("namespaced", t.namespaced).
						Put("namespace", derefStr(rows[i].K8sNamespace)).
						Put("name", rows[i].K8sName).
						Put("uid", rows[i].K8sUID).
						Put("healthValue", 0).
						Put("createTime", clusterTimePtr(rows[i].K8sCreationTimestamp)))
				}
				if total > int64(len(g.hits)) {
					truncated = true
				}
			}
			if g, ok := acc[key]; ok {
				cumulativeHits += len(g.hits)
			}
			searchedTypes++
		}

		for _, key := range order {
			g := acc[key]
			if len(g.hits) == 0 {
				continue
			}
			groups = append(groups, orderedmap.New().
				Put("apiGroup", g.apiGroup).
				Put("resource", g.resource).
				Put("kind", g.kind).
				Put("namespaced", g.namespaced).
				Put("total", g.total).
				Put("hits", g.hits))
		}
		// 全局条数上限
		kept := 0
		keptGroups := make([]*orderedmap.Map, 0, len(groups))
		for _, g := range groups {
			if kept >= globalCap {
				break
			}
			hits, _ := g.Get("hits")
			list, _ := hits.([]*orderedmap.Map)
			if len(list) > globalCap-kept {
				g.Put("hits", list[:globalCap-kept])
				truncated = true
			}
			kept += len(list)
			keptGroups = append(keptGroups, g)
		}
		if len(keptGroups) != len(groups) {
			truncated = true
		}
		groups = keptGroups
	}

	out := orderedmap.New().
		Put("groups", groups).
		Put("searchedTypes", searchedTypes).
		Put("truncated", truncated).
		Put("tookMs", time.Since(startedAt).Milliseconds())
	response.OK(c, out)
}

// searchTypeTotals 统计「该资源类型 × 各候选集群」上命中 keyword 的行数。
//
// 口径与逐集群 Count 完全一致：同表、同软删口径、同 WHERE
// （cluster_id IN 候选集 AND k8s_api_group = ? AND k8s_resource_name = ?
// AND k8s_name LIKE ?），按 cluster_id 分组求和。
//
// 为什么值得单独存在：原实现对每个 (类型 × 集群) 组合各打一次 Count ⇒
// 一次搜索请求的 LIKE 全表扫次数 = 类型数 × 集群数（实测配置约 28 类型 ×
// 43 集群 ⇒ 1200 次全表扫）。聚合后每类型 1 次 ⇒ 28 次。
//
// 查询失败 ⇒ 返回空表（全 0），与原实现「Count 出错则 total 保持 0」同口径。
func (s *Services) searchTypeTotals(clusters []db.TableCluster, t searchableType, keywordLike string) map[string]int64 {
	out := make(map[string]int64, len(clusters))
	if len(clusters) == 0 {
		return out
	}
	ids := make([]string, 0, len(clusters))
	for i := range clusters {
		ids = append(ids, clusters[i].ID)
	}
	type totalRow struct {
		ClusterID string `gorm:"column:cluster_id"`
		N         int64  `gorm:"column:n"`
	}
	var rows []totalRow
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Select("cluster_id, COUNT(*) AS n").
		Where("cluster_id IN ?", ids).
		Where("k8s_api_group = ? AND k8s_resource_name = ?", t.apiGroup, t.resource).
		Where("k8s_name LIKE ?", keywordLike).
		Group("cluster_id").
		Scan(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[r.ClusterID] = r.N
	}
	return out
}

// searchTypeTotalsBatch 一次聚合查询统计「全部候选资源类型 × 各候选集群」的命中行数。
//
// 返回 key = apiGroup + "/" + resource ⇒ clusterID ⇒ 命中数（缺键视为 0）。
//
// 为什么需要批量版：search() 按类型逐个调 searchTypeTotals 时，每个类型各打一条
// LIKE 全表扫（实测配置约 28 类型 ⇒ 28 次）；把所有 (api_group, resource) 用 OR
// 并进同一条 WHERE，按 (cluster_id, k8s_api_group, k8s_resource_name) 分组 ⇒ 1 次。
// 聚合口径与逐类型版逐项相等（同表、同 WHERE 条件、同分组）。查询失败 ⇒ 返回空表，
// 与原实现「聚合出错 ⇒ 计数全 0」同口径。
func (s *Services) searchTypeTotalsBatch(clusters []db.TableCluster, types []searchableType, keywordLike string) map[string]map[string]int64 {
	out := make(map[string]map[string]int64, len(types))
	if len(clusters) == 0 || len(types) == 0 {
		return out
	}
	ids := make([]string, 0, len(clusters))
	for i := range clusters {
		ids = append(ids, clusters[i].ID)
	}
	type batchRow struct {
		ClusterID string `gorm:"column:cluster_id"`
		APIGroup  string `gorm:"column:k8s_api_group"`
		Resource  string `gorm:"column:k8s_resource_name"`
		N         int64  `gorm:"column:n"`
	}
	conds := make([]string, 0, len(types))
	whereArgs := make([]any, 0, len(types)*2+2)
	whereArgs = append(whereArgs, ids, keywordLike)
	for _, t := range types {
		conds = append(conds, "(k8s_api_group = ? AND k8s_resource_name = ?)")
		whereArgs = append(whereArgs, t.apiGroup, t.resource)
	}
	var rows []batchRow
	where := "cluster_id IN ? AND k8s_name LIKE ? AND (" + strings.Join(conds, " OR ") + ")"
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Select("cluster_id, k8s_api_group, k8s_resource_name, COUNT(*) AS n").
		Where(where, whereArgs...).
		Group("cluster_id, k8s_api_group, k8s_resource_name").
		Scan(&rows).Error; err != nil {
		return map[string]map[string]int64{}
	}
	for _, r := range rows {
		key := r.APIGroup + "/" + r.Resource
		m := out[key]
		if m == nil {
			m = make(map[string]int64, len(clusters))
			out[key] = m
		}
		m[r.ClusterID] = r.N
	}
	return out
}

// searchableType 是一条可搜索的资源类型。
type searchableType struct {
	apiGroup   string
	resource   string
	kind       string
	apiVersion string
	namespaced bool
}

// searchResourceMetaByType 缓存资源类型 → (kind, apiVersion) 映射。
//
// 原版 ClusterCacheSearchService 返回的组 / 命中条里：
//   - kind 是 K8s 的**单数 Kind**（Pod / Deployment / CustomResourceDefinition …），
//     不是资源名（pods / deployments）；
//   - apiVersion 带版本（v1 / apps/v1 / autoscaling/v2 …），不是只有 apiGroup。
//
// 复刻此前错把 kind=resource、apiVersion=apiGroup 直接当元数据吐出去
// （2026-12-19 与 30895 的 /cluster-cache/search 实测逐组对拍发现）。
// key 口径与 TYPE_PRIORITY 一致：apiGroup + "/" + resource（core 组 apiGroup 为空 ⇒ "/pods"）。
var searchResourceMetaByType = map[string]struct {
	apiVersion string
	kind       string
}{
	"/pods":             {"v1", "Pod"},
	"/namespaces":       {"v1", "Namespace"},
	"/nodes":            {"v1", "Node"},
	"/events":           {"v1", "Event"},
	"apps/deployments":  {"apps/v1", "Deployment"},
	"apps/daemonsets":   {"apps/v1", "DaemonSet"},
	"apps/statefulsets": {"apps/v1", "StatefulSet"},
	"apiextensions.k8s.io/customresourcedefinitions": {"apiextensions.k8s.io/v1", "CustomResourceDefinition"},
	"/services":                              {"v1", "Service"},
	"/endpoints":                             {"v1", "Endpoints"},
	"discovery.k8s.io/endpointslices":        {"discovery.k8s.io/v1", "EndpointSlice"},
	"/configmaps":                            {"v1", "ConfigMap"},
	"/secrets":                               {"v1", "Secret"},
	"/persistentvolumeclaims":                {"v1", "PersistentVolumeClaim"},
	"networking.k8s.io/ingresses":            {"networking.k8s.io/v1", "Ingress"},
	"networking.k8s.io/networkpolicies":      {"networking.k8s.io/v1", "NetworkPolicy"},
	"autoscaling/horizontalpodautoscalers":   {"autoscaling/v2", "HorizontalPodAutoscaler"},
	"batch/jobs":                             {"batch/v1", "Job"},
	"batch/cronjobs":                         {"batch/v1", "CronJob"},
	"rbac.authorization.k8s.io/roles":        {"rbac.authorization.k8s.io/v1", "Role"},
	"rbac.authorization.k8s.io/rolebindings": {"rbac.authorization.k8s.io/v1", "RoleBinding"},
	"/serviceaccounts":                       {"v1", "ServiceAccount"},
	"admissionregistration.k8s.io/mutatingwebhookconfigurations":     {"admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration"},
	"admissionregistration.k8s.io/validatingwebhookconfigurations":   {"admissionregistration.k8s.io/v1", "ValidatingWebhookConfiguration"},
	"admissionregistration.k8s.io/validatingadmissionpolicies":       {"admissionregistration.k8s.io/v1", "ValidatingAdmissionPolicy"},
	"admissionregistration.k8s.io/validatingadmissionpolicybindings": {"admissionregistration.k8s.io/v1", "ValidatingAdmissionPolicyBinding"},
	"flowcontrol.apiserver.k8s.io/flowschemas":                       {"flowcontrol.apiserver.k8s.io/v1", "FlowSchema"},
	"flowcontrol.apiserver.k8s.io/prioritylevelconfigurations":       {"flowcontrol.apiserver.k8s.io/v1", "PriorityLevelConfiguration"},
	"node.k8s.io/runtimeclasses":                                     {"node.k8s.io/v1", "RuntimeClass"},
	"resource.k8s.io/resourceclaims":                                 {"resource.k8s.io/v1beta1", "ResourceClaim"},
	"resource.k8s.io/resourceclaimtemplates":                         {"resource.k8s.io/v1beta1", "ResourceClaimTemplate"},
	"resource.k8s.io/resourceslices":                                 {"resource.k8s.io/v1beta1", "ResourceSlice"},
	"resource.k8s.io/podschedulingreadiness":                         {"resource.k8s.io/v1beta1", "PodSchedulingReadiness"},
}

// searchableTypesAll 是启动期预构建并按原版顺序排好序的只读类型清单
// （搜索每次都会调用 searchTypeList；原实现每次重建 33 项并排序）。
var searchableTypesAll = func() []searchableType {
	out := make([]searchableType, 0, len(cachedResourcesStatic))
	for _, cr := range cachedResourcesStatic {
		if cr.SyncType == "nocache" {
			continue
		}
		// 原版 typeKey 恒为 apiGroup + "/" + resource（core 组带前导斜杠 ⇒ "/pods"），
		// 只认这个规范键；实测原版 resources=pods 返回 0 组、resources=/pods 才命中。
		key := cr.ApiGroup + "/" + cr.Resource
		meta, ok := searchResourceMetaByType[key]
		kind := cr.Resource
		apiVersion := cr.ApiGroup
		if ok {
			kind = meta.kind
			apiVersion = meta.apiVersion
		}
		out = append(out, searchableType{
			apiGroup:   cr.ApiGroup,
			resource:   cr.Resource,
			kind:       kind,
			apiVersion: apiVersion,
			namespaced: cacheSearchIsNamespaced(cr.ApiGroup, cr.Resource),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri := cacheSearchTypeRank(out[i].apiGroup, out[i].resource)
		rj := cacheSearchTypeRank(out[j].apiGroup, out[j].resource)
		if ri != rj {
			return ri < rj
		}
		if out[i].apiGroup != out[j].apiGroup {
			return out[i].apiGroup < out[j].apiGroup
		}
		return out[i].resource < out[j].resource
	})
	return out
}()

// searchableTypes 解析可搜索的资源类型清单。
//
// 顺序对齐原版：typeRank 升序（TYPE_PRIORITY），同权重再按 apiGroup、resource 升序。
func (s *Services) searchTypeList(apiGroups, resources []string) []searchableType {
	var wantedGroups map[string]bool
	if len(apiGroups) > 0 {
		wantedGroups = map[string]bool{}
		for _, g := range apiGroups {
			wantedGroups[strings.TrimSpace(g)] = true
		}
	}
	var wantedTypes map[string]bool
	for _, t := range resources {
		if strings.TrimSpace(t) == "" {
			continue
		}
		if wantedTypes == nil {
			wantedTypes = map[string]bool{}
		}
		wantedTypes[strings.TrimSpace(t)] = true
	}
	if wantedGroups == nil && wantedTypes == nil {
		return searchableTypesAll
	}
	out := make([]searchableType, 0, len(searchableTypesAll))
	for _, t := range searchableTypesAll {
		if wantedGroups != nil && !wantedGroups[t.apiGroup] {
			continue
		}
		if wantedTypes != nil && !wantedTypes[t.apiGroup+"/"+t.resource] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// readyClusters 取「导入成功且缓存健康」的集群。
func (s *Services) readyClusters(clusterIDs []string) []db.TableCluster {
	q := s.DB.Model(&db.TableCluster{}).Where("cache_health_status = ?", "ready")
	if len(clusterIDs) > 0 {
		q = q.Where("id IN ?", clusterIDs)
	}
	var rows []db.TableCluster
	_ = q.Order("name ASC").Find(&rows).Error
	return rows
}

// ---------------------------------------------------------------------------
// cacheDataCount
// ---------------------------------------------------------------------------

// cacheDataCount 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/cache-data-count。
//
// 对应原 ClusterCacheService.cacheDataCount：按资源类型统计缓存行数。
func (s *Services) cacheDataCount(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerCacheDataCountReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	type countRow struct {
		APIGroup string `gorm:"column:api_group"`
		Resource string `gorm:"column:resource"`
		Count    int64  `gorm:"column:count"`
	}
	q := s.DB.Model(&db.TableClusterSyncData{}).Where("cluster_id = ?", r.ClusterId)
	if r.Namespace != "" {
		q = q.Where("k8s_namespace = ?", r.Namespace)
	}
	var counts []countRow
	_ = q.Select("k8s_api_group as api_group, k8s_resource_name as resource, count(id) as count").
		Group("k8s_api_group, k8s_resource_name").Scan(&counts).Error

	out := make([]*cluster.ClusterSyncDataCount, 0)
	for _, cr := range s.cachedResources() {
		info, err := s.mapResourceNameToKindByApiVersion(r.ClusterId, cr.ApiGroup, cr.Resource)
		if err != nil || info == nil {
			// 原版：集群里没有该资源类型 ⇒ 跳过
			continue
		}
		if !info.Namespaced {
			continue
		}
		item := &cluster.ClusterSyncDataCount{ApiGroup: cr.ApiGroup, Resource: cr.Resource, Count: 0}
		for _, cnt := range counts {
			if item.ApiGroup == cnt.APIGroup && item.Resource == cnt.Resource {
				item.Count = cnt.Count
			}
		}
		out = append(out, item)
	}
	response.OK(c, out)
}

// ---------------------------------------------------------------------------
// podCountOnNodes / requestOnNodes
// ---------------------------------------------------------------------------

// podCountOnNodes 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/pod-count-on-nodes。
//
// 对应原 ClusterSyncDataMapper.podCountOnNodes 的 SQL。
func (s *Services) podCountOnNodes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerPodCountOnNodesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	type row struct {
		NodeName string `gorm:"column:nodeName"`
		Count    int64  `gorm:"column:count"`
	}
	q := s.DB.Model(&db.TableClusterSyncData{}).
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?", r.ClusterId, "", "pods")
	if r.NodeName != "" {
		q = q.Where("column_1 = ?", r.NodeName)
	}
	var rows []row
	_ = q.Select("column_1 as nodeName, count(id) as count").Group("column_1").Scan(&rows).Error

	out := make([]*cluster.PodCountOnNode, 0, len(rows))
	for _, item := range rows {
		out = append(out, &cluster.PodCountOnNode{NodeName: item.NodeName, Count: int32(item.Count)})
	}
	response.OK(c, out)
}

// requestOnNodes 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/request-on-nodes。
//
// 对应原 ClusterSyncDataMapper.requestOnNodes 的 SQL。
func (s *Services) requestOnNodes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerRequestOnNodesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if r.ClusterId == "" {
		response.OK(c, []*cluster.NodeRequestOnNode{})
		return
	}
	type row struct {
		NodeName          string `gorm:"column:nodeName"`
		CPURequestMilli   int64  `gorm:"column:cpuRequestMilli"`
		MemoryRequestByte int64  `gorm:"column:memoryRequestByte"`
		PodCount          int64  `gorm:"column:podCount"`
	}
	q := s.DB.Model(&db.TableClusterSyncData{}).
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?", r.ClusterId, "", "pods").
		Where("delete_time IS NULL AND column_1 IS NOT NULL")
	if r.NodeName != "" {
		q = q.Where("column_1 = ?", r.NodeName)
	}
	var rows []row
	_ = q.Select("column_1 as nodeName, COALESCE(SUM(request_cpu_milli), 0) as cpuRequestMilli, " +
		"COALESCE(SUM(request_memory_byte), 0) as memoryRequestByte, count(id) as podCount").
		Group("column_1").Scan(&rows).Error

	out := make([]*cluster.NodeRequestOnNode, 0, len(rows))
	for _, item := range rows {
		out = append(out, &cluster.NodeRequestOnNode{
			NodeName:          item.NodeName,
			CpuRequestMilli:   item.CPURequestMilli,
			MemoryRequestByte: item.MemoryRequestByte,
			PodCount:          item.PodCount,
		})
	}
	response.OK(c, out)
}

// ---------------------------------------------------------------------------
// apiserver 访问辅助
// ---------------------------------------------------------------------------

// clusterClient 构造集群 apiserver 客户端；集群不存在时返回 404 业务错误。
//
// ⚠️ 建客户端前必须解析 cache_k8s_version（坏值 ⇒ 500）。
//
// 上游 ClusterBuilderCacheSupport.populateKuboardCluster:113 在**装配客户端时**
// 无条件解析该列：
//
//	if (entity.getCacheK8sVersion() != null) {
//	   KuboardClusterCacheK8sVersion version =
//	       KbObjectMapper.readObject(entity.getCacheK8sVersion(), ...);   // 不吞异常
//
// KbObjectMapper.readObject:29-37 的异常统一包成 KuboardException(500)，而
// buildClusterRestClient（ClusterClientFactory.java:30-31）的第一步就是
// getClusterHttpClientBuilder ⇒ populateKuboardCluster。因此凡是走
// buildClusterRestClient 的端点，列值是坏 JSON 时一律 500，而不是继续访问 apiserver。
//
// 本函数只覆盖 buildClusterRestClient 这一等价面（全部调用点都是「建 apiserver
// 客户端」）；health/sync/logstream 等路径在上游各有不同的错误语义，不在此处收口。
func (s *Services) clusterClient(clusterID string) (*pkgcluster.Client, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, newKBError(http.StatusNotFound, clusterNotFoundMessage(clusterID))
	}
	if _, err := clusterK8sVersionPayload(row.CacheK8sVersion); err != nil {
		return nil, newKBError(http.StatusInternalServerError, err.Error())
	}
	cli, err := pkgcluster.BuildClient(&row)
	if err != nil {
		return nil, newKBError(http.StatusBadGateway, err.Error())
	}
	return cli, nil
}

// apiServerError 表示访问 apiserver 失败。
type apiServerError struct {
	status int
	body   string
}

func (e *apiServerError) Error() string {
	if e.body == "" {
		return "调用集群接口失败: HTTP " + strconv.Itoa(e.status)
	}
	return "调用集群接口失败: HTTP " + strconv.Itoa(e.status) + " " + e.body
}

// clusterGet 对集群 apiserver 发 GET。
func clusterGet(cli *pkgcluster.Client, path string) (string, error) {
	return clusterGetLimited(cli, path, 0)
}

// clusterGetLimited 同 clusterGet，但响应体上限为 maxBytes（0 = 不设上限）。
//
// 为什么要有限版本：Prometheus 的宽查询（小 step / 长区间 / 多 series）可返回
// 几百 MB；此前是「先 io.ReadAll 全读进内存，再比对上限」⇒ 上限只截断了
// 返回给调用方的内容，**完全不保护服务端内存**（OOM 风险）。
// 这里用 LimitReader 在读取阶段就封顶。
func clusterGetLimited(cli *pkgcluster.Client, path string, maxBytes int64) (string, error) {
	return clusterGetCtx(context.Background(), cli, path, maxBytes)
}

// clusterGetCtx 同 clusterGetLimited，但请求绑定调用方 ctx（#84）。
func clusterGetCtx(ctx context.Context, cli *pkgcluster.Client, path string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cli.Host+path, nil)
	if err != nil {
		return "", err
	}
	if cli.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cli.BearerToken)
	}
	resp, err := cli.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var reader io.Reader = resp.Body
	if maxBytes > 0 {
		// +1 用于判定「确实超限」还是「刚好等于上限」。
		reader = io.LimitReader(resp.Body, maxBytes+1)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", &apiServerError{status: resp.StatusCode, body: string(raw)}
	}
	if maxBytes > 0 && int64(len(raw)) > maxBytes {
		return "", &responseTooLargeError{limit: maxBytes}
	}
	return string(raw), nil
}

// responseTooLargeError 表示上游响应体超过调用方指定的上限（读取阶段即封顶）。
type responseTooLargeError struct{ limit int64 }

func (e *responseTooLargeError) Error() string {
	return fmt.Sprintf("upstream response exceeded %d bytes", e.limit)
}

// apiserverPreferredGroupVersion 取 apiserver 的 preferredVersion.groupVersion。
func apiserverPreferredGroupVersion(body string) string {
	var parsed struct {
		PreferredVersion struct {
			GroupVersion string `json:"groupVersion"`
		} `json:"preferredVersion"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return ""
	}
	return parsed.PreferredVersion.GroupVersion
}

// apiserverGroupVersions 取 apiserver 的全部 versions[].groupVersion。
func apiserverGroupVersions(body string) []string {
	var parsed struct {
		Versions []struct {
			GroupVersion string `json:"groupVersion"`
		} `json:"versions"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return nil
	}
	out := make([]string, 0, len(parsed.Versions))
	for _, v := range parsed.Versions {
		if v.GroupVersion != "" {
			out = append(out, v.GroupVersion)
		}
	}
	return out
}

// clampInt 把值夹到 [min, max]（oekit pkg/mathx）。
func clampInt(v, min, max int) int {
	return mathx.Clamp(v, min, max)
}

// availabilityHints 是原版 ResourceAvailabilityRegistry.HINTS 的逐条转写。
var availabilityHints = []availabilityHint{
	{
		ResourceKey:    "gateway.networking.k8s.io/gatewayclasses",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/gateways",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/httproutes",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/tlsroutes",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/tcproutes",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/udproutes",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/grpcroutes",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "gateway.networking.k8s.io/referencegrants",
		ComponentName:  "Kubernetes Gateway API",
		Description:    "用于 L4/L7 流量路由管理的官方 K8s API，提供 GatewayClass / Gateway / HTTPRoute 等资源",
		Homepage:       "https://gateway-api.sigs.k8s.io/",
		InstallCommand: "kubectl apply -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.2.0/standard-install.yaml",
		InstallDocUrl:  "https://gateway-api.sigs.k8s.io/guides/",
	},
	{
		ResourceKey:    "cert-manager.io/certificates",
		ComponentName:  "cert-manager",
		Description:    "云原生证书管理工具，自动签发和续期 TLS 证书",
		Homepage:       "https://cert-manager.io/",
		InstallCommand: "kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.16.0/cert-manager.yaml",
		InstallDocUrl:  "https://cert-manager.io/docs/installation/",
	},
	{
		ResourceKey:    "cert-manager.io/clusterissuers",
		ComponentName:  "cert-manager",
		Description:    "云原生证书管理工具，自动签发和续期 TLS 证书",
		Homepage:       "https://cert-manager.io/",
		InstallCommand: "kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.16.0/cert-manager.yaml",
		InstallDocUrl:  "https://cert-manager.io/docs/installation/",
	},
	{
		ResourceKey:    "cert-manager.io/issuers",
		ComponentName:  "cert-manager",
		Description:    "云原生证书管理工具，自动签发和续期 TLS 证书",
		Homepage:       "https://cert-manager.io/",
		InstallCommand: "kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.16.0/cert-manager.yaml",
		InstallDocUrl:  "https://cert-manager.io/docs/installation/",
	},
	{
		ResourceKey:    "cert-manager.io/certificaterequests",
		ComponentName:  "cert-manager",
		Description:    "云原生证书管理工具，自动签发和续期 TLS 证书",
		Homepage:       "https://cert-manager.io/",
		InstallCommand: "kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.16.0/cert-manager.yaml",
		InstallDocUrl:  "https://cert-manager.io/docs/installation/",
	},
	{
		ResourceKey:    "cert-manager.io/orders",
		ComponentName:  "cert-manager",
		Description:    "云原生证书管理工具，自动签发和续期 TLS 证书",
		Homepage:       "https://cert-manager.io/",
		InstallCommand: "kubectl apply -f https://github.com/cert-manager/cert-manager/releases/download/v1.16.0/cert-manager.yaml",
		InstallDocUrl:  "https://cert-manager.io/docs/installation/",
	},
	{
		ResourceKey:    "argoproj.io/applications",
		ComponentName:  "Argo CD",
		Description:    "基于 GitOps 的声明式持续交付工具，管理应用部署与同步",
		Homepage:       "https://argo-cd.readthedocs.io/",
		InstallCommand: "kubectl create namespace argocd && kubectl apply -n argocd -f https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml",
		InstallDocUrl:  "https://argo-cd.readthedocs.io/en/stable/getting_started/",
	},
	{
		ResourceKey:    "argoproj.io/appprojects",
		ComponentName:  "Argo CD",
		Description:    "基于 GitOps 的声明式持续交付工具，管理应用部署与同步",
		Homepage:       "https://argo-cd.readthedocs.io/",
		InstallCommand: "kubectl create namespace argocd && kubectl apply -n argocd -f https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml",
		InstallDocUrl:  "https://argo-cd.readthedocs.io/en/stable/getting_started/",
	},
	{
		ResourceKey:    "argoproj.io/argocds",
		ComponentName:  "Argo CD",
		Description:    "基于 GitOps 的声明式持续交付工具，管理应用部署与同步",
		Homepage:       "https://argo-cd.readthedocs.io/",
		InstallCommand: "kubectl create namespace argocd && kubectl apply -n argocd -f https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml",
		InstallDocUrl:  "https://argo-cd.readthedocs.io/en/stable/getting_started/",
	},
	{
		ResourceKey:    "argoproj.io/applicationsets",
		ComponentName:  "Argo CD",
		Description:    "基于 GitOps 的声明式持续交付工具，管理应用部署与同步",
		Homepage:       "https://argo-cd.readthedocs.io/",
		InstallCommand: "kubectl create namespace argocd && kubectl apply -n argocd -f https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml",
		InstallDocUrl:  "https://argo-cd.readthedocs.io/en/stable/getting_started/",
	},
	{
		ResourceKey:    "networking.istio.io/destinationrules",
		ComponentName:  "Istio",
		Description:    "服务网格流量管理与安全策略，提供细粒度的流量路由和可观测性",
		Homepage:       "https://istio.io/",
		InstallCommand: "curl -L https://istio.io/downloadIstio | sh - && istioctl install --set profile=demo -y",
		InstallDocUrl:  "https://istio.io/latest/docs/setup/getting-started/",
	},
	{
		ResourceKey:    "networking.istio.io/virtualservices",
		ComponentName:  "Istio",
		Description:    "服务网格流量管理与安全策略，提供细粒度的流量路由和可观测性",
		Homepage:       "https://istio.io/",
		InstallCommand: "curl -L https://istio.io/downloadIstio | sh - && istioctl install --set profile=demo -y",
		InstallDocUrl:  "https://istio.io/latest/docs/setup/getting-started/",
	},
	{
		ResourceKey:    "networking.istio.io/gateways",
		ComponentName:  "Istio",
		Description:    "服务网格流量管理与安全策略，提供细粒度的流量路由和可观测性",
		Homepage:       "https://istio.io/",
		InstallCommand: "curl -L https://istio.io/downloadIstio | sh - && istioctl install --set profile=demo -y",
		InstallDocUrl:  "https://istio.io/latest/docs/setup/getting-started/",
	},
	{
		ResourceKey:    "networking.istio.io/serviceentries",
		ComponentName:  "Istio",
		Description:    "服务网格流量管理与安全策略，提供细粒度的流量路由和可观测性",
		Homepage:       "https://istio.io/",
		InstallCommand: "curl -L https://istio.io/downloadIstio | sh - && istioctl install --set profile=demo -y",
		InstallDocUrl:  "https://istio.io/latest/docs/setup/getting-started/",
	},
	{
		ResourceKey:    "networking.istio.io/sidecars",
		ComponentName:  "Istio",
		Description:    "服务网格流量管理与安全策略，提供细粒度的流量路由和可观测性",
		Homepage:       "https://istio.io/",
		InstallCommand: "curl -L https://istio.io/downloadIstio | sh - && istioctl install --set profile=demo -y",
		InstallDocUrl:  "https://istio.io/latest/docs/setup/getting-started/",
	},
	{
		ResourceKey:    "networking.istio.io/envoyfilters",
		ComponentName:  "Istio",
		Description:    "服务网格流量管理与安全策略，提供细粒度的流量路由和可观测性",
		Homepage:       "https://istio.io/",
		InstallCommand: "curl -L https://istio.io/downloadIstio | sh - && istioctl install --set profile=demo -y",
		InstallDocUrl:  "https://istio.io/latest/docs/setup/getting-started/",
	},
	{
		ResourceKey:    "keda.sh/scaledobjects",
		ComponentName:  "KEDA",
		Description:    "基于事件驱动的自动伸缩组件，支持数十种事件源触发 HPA 伸缩",
		Homepage:       "https://keda.sh/",
		InstallCommand: "helm repo add kedacore https://kedacore.github.io/charts && helm install keda kedacore/keda --namespace keda --create-namespace",
		InstallDocUrl:  "https://keda.sh/docs/latest/deploy/",
	},
	{
		ResourceKey:    "keda.sh/triggerauthentications",
		ComponentName:  "KEDA",
		Description:    "基于事件驱动的自动伸缩组件，支持数十种事件源触发 HPA 伸缩",
		Homepage:       "https://keda.sh/",
		InstallCommand: "helm repo add kedacore https://kedacore.github.io/charts && helm install keda kedacore/keda --namespace keda --create-namespace",
		InstallDocUrl:  "https://keda.sh/docs/latest/deploy/",
	},
	{
		ResourceKey:    "monitoring.coreos.com/prometheuses",
		ComponentName:  "Prometheus Operator",
		Description:    "K8s 原生监控方案，自动化部署和管理 Prometheus / AlertManager / 指标采集",
		Homepage:       "https://prometheus-operator.dev/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/bundle.yaml",
		InstallDocUrl:  "https://prometheus-operator.dev/docs/prologue/quick-start/",
	},
	{
		ResourceKey:    "monitoring.coreos.com/alertmanagers",
		ComponentName:  "Prometheus Operator",
		Description:    "K8s 原生监控方案，自动化部署和管理 Prometheus / AlertManager / 指标采集",
		Homepage:       "https://prometheus-operator.dev/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/bundle.yaml",
		InstallDocUrl:  "https://prometheus-operator.dev/docs/prologue/quick-start/",
	},
	{
		ResourceKey:    "monitoring.coreos.com/servicemonitors",
		ComponentName:  "Prometheus Operator",
		Description:    "K8s 原生监控方案，自动化部署和管理 Prometheus / AlertManager / 指标采集",
		Homepage:       "https://prometheus-operator.dev/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/bundle.yaml",
		InstallDocUrl:  "https://prometheus-operator.dev/docs/prologue/quick-start/",
	},
	{
		ResourceKey:    "monitoring.coreos.com/podmonitors",
		ComponentName:  "Prometheus Operator",
		Description:    "K8s 原生监控方案，自动化部署和管理 Prometheus / AlertManager / 指标采集",
		Homepage:       "https://prometheus-operator.dev/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/bundle.yaml",
		InstallDocUrl:  "https://prometheus-operator.dev/docs/prologue/quick-start/",
	},
	{
		ResourceKey:    "monitoring.coreos.com/prometheusrules",
		ComponentName:  "Prometheus Operator",
		Description:    "K8s 原生监控方案，自动化部署和管理 Prometheus / AlertManager / 指标采集",
		Homepage:       "https://prometheus-operator.dev/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/main/bundle.yaml",
		InstallDocUrl:  "https://prometheus-operator.dev/docs/prologue/quick-start/",
	},
	{
		ResourceKey:    "velero.io/backups",
		ComponentName:  "Velero",
		Description:    "K8s 集群备份与恢复工具，支持按命名空间/标签选择备份和定时调度",
		Homepage:       "https://velero.io/",
		InstallCommand: "velero install --provider <provider> --bucket <bucket> --secret-file <credentials>",
		InstallDocUrl:  "https://velero.io/docs/latest/basic-install/",
	},
	{
		ResourceKey:    "velero.io/restores",
		ComponentName:  "Velero",
		Description:    "K8s 集群备份与恢复工具，支持按命名空间/标签选择备份和定时调度",
		Homepage:       "https://velero.io/",
		InstallCommand: "velero install --provider <provider> --bucket <bucket> --secret-file <credentials>",
		InstallDocUrl:  "https://velero.io/docs/latest/basic-install/",
	},
	{
		ResourceKey:    "velero.io/schedules",
		ComponentName:  "Velero",
		Description:    "K8s 集群备份与恢复工具，支持按命名空间/标签选择备份和定时调度",
		Homepage:       "https://velero.io/",
		InstallCommand: "velero install --provider <provider> --bucket <bucket> --secret-file <credentials>",
		InstallDocUrl:  "https://velero.io/docs/latest/basic-install/",
	},
	{
		ResourceKey:    "velero.io/downloadrequests",
		ComponentName:  "Velero",
		Description:    "K8s 集群备份与恢复工具，支持按命名空间/标签选择备份和定时调度",
		Homepage:       "https://velero.io/",
		InstallCommand: "velero install --provider <provider> --bucket <bucket> --secret-file <credentials>",
		InstallDocUrl:  "https://velero.io/docs/latest/basic-install/",
	},
	{
		ResourceKey:    "cilium.io/ciliumnetworkpolicies",
		ComponentName:  "Cilium",
		Description:    "基于 eBPF 的网络、安全和可观测性组件，提供 L3-L7 网络策略和负载均衡",
		Homepage:       "https://cilium.io/",
		InstallCommand: "helm repo add cilium https://helm.cilium.io && helm install cilium cilium/cilium --namespace kube-system",
		InstallDocUrl:  "https://docs.cilium.io/en/stable/gettingstarted/k8s-install-default/",
	},
	{
		ResourceKey:    "cilium.io/ciliumclusterwidenetworkpolicies",
		ComponentName:  "Cilium",
		Description:    "基于 eBPF 的网络、安全和可观测性组件，提供 L3-L7 网络策略和负载均衡",
		Homepage:       "https://cilium.io/",
		InstallCommand: "helm repo add cilium https://helm.cilium.io && helm install cilium cilium/cilium --namespace kube-system",
		InstallDocUrl:  "https://docs.cilium.io/en/stable/gettingstarted/k8s-install-default/",
	},
	{
		ResourceKey:    "cilium.io/ciliumendpoints",
		ComponentName:  "Cilium",
		Description:    "基于 eBPF 的网络、安全和可观测性组件，提供 L3-L7 网络策略和负载均衡",
		Homepage:       "https://cilium.io/",
		InstallCommand: "helm repo add cilium https://helm.cilium.io && helm install cilium cilium/cilium --namespace kube-system",
		InstallDocUrl:  "https://docs.cilium.io/en/stable/gettingstarted/k8s-install-default/",
	},
	{
		ResourceKey:    "cilium.io/ciliumidentities",
		ComponentName:  "Cilium",
		Description:    "基于 eBPF 的网络、安全和可观测性组件，提供 L3-L7 网络策略和负载均衡",
		Homepage:       "https://cilium.io/",
		InstallCommand: "helm repo add cilium https://helm.cilium.io && helm install cilium cilium/cilium --namespace kube-system",
		InstallDocUrl:  "https://docs.cilium.io/en/stable/gettingstarted/k8s-install-default/",
	},
	{
		ResourceKey:    "snapshot.storage.k8s.io/volumesnapshots",
		ComponentName:  "Kubernetes VolumeSnapshot",
		Description:    "K8s 原生卷快照能力，支持 CSI 驱动实现持久卷的快照创建和恢复",
		Homepage:       "https://kubernetes.io/docs/concepts/storage/volume-snapshots/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/kubernetes-csi/external-snapshotter/master/client/config/crd/snapshot.storage.k8s.io_volumesnapshotclasses.yaml && kubectl apply -f https://raw.githubusercontent.com/kubernetes-csi/external-snapshotter/master/client/config/crd/snapshot.storage.k8s.io_volumesnapshotcontents.yaml && kubectl apply -f https://raw.githubusercontent.com/kubernetes-csi/external-snapshotter/master/client/config/crd/snapshot.storage.k8s.io_volumesnapshots.yaml",
		InstallDocUrl:  "https://kubernetes.io/docs/concepts/storage/volume-snapshots/",
	},
	{
		ResourceKey:    "snapshot.storage.k8s.io/volumesnapshotcontents",
		ComponentName:  "Kubernetes VolumeSnapshot",
		Description:    "K8s 原生卷快照能力，支持 CSI 驱动实现持久卷的快照创建和恢复",
		Homepage:       "https://kubernetes.io/docs/concepts/storage/volume-snapshots/",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/kubernetes-csi/external-snapshotter/master/client/config/crd/snapshot.storage.k8s.io_volumesnapshotclasses.yaml && kubectl apply -f https://raw.githubusercontent.com/kubernetes-csi/external-snapshotter/master/client/config/crd/snapshot.storage.k8s.io_volumesnapshotcontents.yaml && kubectl apply -f https://raw.githubusercontent.com/kubernetes-csi/external-snapshotter/master/client/config/crd/snapshot.storage.k8s.io_volumesnapshots.yaml",
		InstallDocUrl:  "https://kubernetes.io/docs/concepts/storage/volume-snapshots/",
	},
	{
		ResourceKey:    "tekton.dev/pipelineruns",
		ComponentName:  "Tekton",
		Description:    "K8s 原生的 CI/CD 流水线框架，提供 Task / Pipeline / Trigger 等资源",
		Homepage:       "https://tekton.dev/",
		InstallCommand: "kubectl apply -f https://storage.googleapis.com/tekton-releases/pipeline/latest/release.yaml",
		InstallDocUrl:  "https://tekton.dev/docs/getting-started/",
	},
	{
		ResourceKey:    "tekton.dev/taskruns",
		ComponentName:  "Tekton",
		Description:    "K8s 原生的 CI/CD 流水线框架，提供 Task / Pipeline / Trigger 等资源",
		Homepage:       "https://tekton.dev/",
		InstallCommand: "kubectl apply -f https://storage.googleapis.com/tekton-releases/pipeline/latest/release.yaml",
		InstallDocUrl:  "https://tekton.dev/docs/getting-started/",
	},
	{
		ResourceKey:    "tekton.dev/tasks",
		ComponentName:  "Tekton",
		Description:    "K8s 原生的 CI/CD 流水线框架，提供 Task / Pipeline / Trigger 等资源",
		Homepage:       "https://tekton.dev/",
		InstallCommand: "kubectl apply -f https://storage.googleapis.com/tekton-releases/pipeline/latest/release.yaml",
		InstallDocUrl:  "https://tekton.dev/docs/getting-started/",
	},
	{
		ResourceKey:    "tekton.dev/pipelines",
		ComponentName:  "Tekton",
		Description:    "K8s 原生的 CI/CD 流水线框架，提供 Task / Pipeline / Trigger 等资源",
		Homepage:       "https://tekton.dev/",
		InstallCommand: "kubectl apply -f https://storage.googleapis.com/tekton-releases/pipeline/latest/release.yaml",
		InstallDocUrl:  "https://tekton.dev/docs/getting-started/",
	},
	{
		ResourceKey:    "tekton.dev/triggers",
		ComponentName:  "Tekton",
		Description:    "K8s 原生的 CI/CD 流水线框架，提供 Task / Pipeline / Trigger 等资源",
		Homepage:       "https://tekton.dev/",
		InstallCommand: "kubectl apply -f https://storage.googleapis.com/tekton-releases/pipeline/latest/release.yaml",
		InstallDocUrl:  "https://tekton.dev/docs/getting-started/",
	},
}

// ingressControllerOptions 是原版 ResourceAvailabilityRegistry.INGRESS_CONTROLLERS 的逐条转写。
var ingressControllerOptions = []ingressControllerOption{
	{
		ControllerName: "k8s.io/nginx",
		DisplayName:    "NGINX Ingress Controller",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/kubernetes/ingress-nginx/controller-v1.13.0/deploy/static/provider/cloud/deploy.yaml",
		InstallDocUrl:  "https://kubernetes.github.io/ingress-nginx/deploy/",
		Kinds:          []string{"Deployment", "DaemonSet"},
		NamePatterns:   []string{"*ingress-nginx*"},
		MatchThreshold: 1,
	},
	{
		ControllerName: "k8s.io/traefik",
		DisplayName:    "Traefik",
		InstallCommand: "helm repo add traefik https://traefik.github.io/charts && helm install traefik traefik/traefik",
		InstallDocUrl:  "https://doc.traefik.io/traefik/getting-started/install-kubernetes/",
		Kinds:          []string{"Deployment", "DaemonSet"},
		NamePatterns:   []string{"*traefik*"},
		MatchThreshold: 1,
	},
	{
		ControllerName: "k8s.io/haproxy",
		DisplayName:    "HAProxy Ingress",
		InstallCommand: "kubectl apply -f https://raw.githubusercontent.com/haproxytech/kubernetes-ingress/v1.12/deploy/haproxy-ingress.yaml",
		InstallDocUrl:  "https://haproxy-ingress.github.io/docs/getting-started/",
		Kinds:          []string{"Deployment"},
		NamePatterns:   []string{"*haproxy*"},
		MatchThreshold: 1,
	},
	{
		ControllerName: "projectcontour.io/contour",
		DisplayName:    "Contour",
		InstallCommand: "kubectl apply -f https://projectcontour.io/quickstart/contour.yaml",
		InstallDocUrl:  "https://projectcontour.io/docs/1.30/",
		Kinds:          []string{"Deployment"},
		NamePatterns:   []string{"*contour*"},
		MatchThreshold: 1,
	},
}

// genericAvailabilityHint 是原版 ResourceAvailabilityRegistry.GENERIC_HINT。
var genericAvailabilityHint = availabilityHint{
	ResourceKey:   "_generic_",
	ComponentName: "未识别的 K8s 扩展组件",
	Description:   "该 apiGroup 不在 KuBuddy 内置组件清单中",
}
