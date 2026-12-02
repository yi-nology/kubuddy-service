// 节点 label key 补全（label-keys）。
//
// GET /api/cluster.kuboard.cn/v4/cluster-cache/label-keys
//
// 上游真相源：
//
//	控制器入口：cn/kuboard/cluster/cache/ClusterCacheController.java:163-178
//	业务实现：  cn/kuboard/cluster/cache/filter/NodeFilteredSearchService.java:169-192（labelKeys）
//	            cn/kuboard/cluster/cache/filter/NodeFilteredSearchService.java:207-231（loadLabelKeys）
//	            cn/kuboard/cluster/cache/filter/NodeFilteredSearchService.java:234-261（resolveClusterIds）
//	响应模型：  cn/kuboard/cluster/cache/model/LabelKeysResponse.java
//	scope 语义：cn/kuboard/cluster/cache/ClusterCacheService.java:255-281
//	            （computeQueryScopes / resolveQueryScopes / readyClustersForFilter）
//
// ⚠️ 本文件同时承载**三个端点共用**的 scope 解析原语
//
//	（decodeClusterIDNamespaces / resolveQueryScopes / resolveClusterIDs）——
//	cluster_cache_export.go 的导出 scope 判定用的是同一套语义。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册 label-keys 路由。
func init() {
	Register("ClusterCacheController.labelKeys", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().labelKeys(ctx, c, req)
	})
}

// labelKeysOut 是 LabelKeysResponse 的 Go 形态。
//
// 原版 LabelKeysResponse.keys 默认是**空列表**（不是 null）⇒ JSON 恒有 keys 字段。
type labelKeysOut struct {
	Keys []string `json:"keys"`
}

// labelKeyLimitDefault / labelKeyLimitMax 对齐原 NodeFilteredSearchService 的两个常量。
const (
	labelKeyLimitDefault = 200
	labelKeyLimitMax     = 500
)

// labelKeyCache 是 label key 的 60s 缓存（对齐原 Caffeine labelKeyCache）。
//
// 缓存键与原版一致：apiGroup | resource | namespaced | clusterIds | prefix | limit。
var labelKeyCache = struct {
	mu sync.Mutex
	m  map[string]labelKeyCacheEntry
}{m: map[string]labelKeyCacheEntry{}}

type labelKeyCacheEntry struct {
	keys     []string
	expireAt time.Time
}

// labelKeys 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/label-keys。
//
// 对齐原 ClusterCacheController.labelKeys + NodeFilteredSearchService.labelKeys：
//   - resource 缺省 "nodes"、apiGroup 缺省 ""、namespaced 缺省 false；
//   - limit 缺省 200，且**服务端夹到 [1,500]**（≤0 ⇒ 200）；
//   - prefix 会 trim；
//   - clusterIds 缺席 ⇒ 「当前用户授权的全部 ready 集群」；
//     在场 ⇒ 与授权 scope 求交（求交后为空 ⇒ 返回空 keys，**不是 403**）；
//   - 结果按 key 升序（上游 TreeSet）截断到 limit。
func (s *Services) labelKeys(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerLabelKeysReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	apiGroup := r.ApiGroup
	resource := r.Resource
	if !queryHas(c, "resource") {
		resource = "nodes"
	}
	namespaced := r.Namespaced
	prefix := strings.TrimSpace(r.Prefix)
	safeLimit := labelKeySafeLimit(r.Limit)

	// clusterIds：缺席 ⇒ nil（= 授权范围内全部）；在场 ⇒ 解码后的列表（可能为空）。
	// ⚠️ 上游 ClusterIdNamespacesParam.decode 对 null 返回 null、对空串返回空列表，
	//    二者在 computeQueryScopes 里语义不同（null ⇒ 全量授权）。
	var requested []string
	if queryHas(c, "clusterIds") {
		requested = decodeClusterIDNamespaces(r.ClusterIds)
	}

	scopes, err := s.resolveQueryScopes(ctx, apiGroup, resource, namespaced, requested)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	ready := s.readyClusters(nil)
	clusterIDs := resolveClusterIDs(scopes, ready)
	if len(clusterIDs) == 0 {
		// 上游：readyClusterIds 为空 ⇒ 直接返回空的 LabelKeysResponse（200）。
		response.OK(c, labelKeysOut{Keys: []string{}})
		return
	}

	cacheKey := strings.Join([]string{
		apiGroup, resource, strconv.FormatBool(namespaced),
		strings.Join(clusterIDs, ","), prefix, strconv.Itoa(safeLimit),
	}, "|")
	keys := labelKeyCacheGet(cacheKey)
	if keys == nil {
		keys = s.loadLabelKeys(apiGroup, resource, clusterIDs, prefix, safeLimit)
		labelKeyCachePut(cacheKey, keys)
	}
	if keys == nil {
		keys = []string{}
	}
	response.OK(c, labelKeysOut{Keys: keys})
}

// labelKeySafeLimit 计算 label key 的返回上限（对齐原 NodeFilteredSearchService.labelKeys）。
//
// ⚠️ 上游是 limit <= 0 ? 200 : min(limit, 500)；控制器上的 @Min(1)/@Max(500)
//
//	是另一道校验闸（非法值由 Spring 先拦），服务层仍按上面的夹取语义兜底。
func labelKeySafeLimit(limit int32) int {
	if limit <= 0 {
		return labelKeyLimitDefault
	}
	if int(limit) > labelKeyLimitMax {
		return labelKeyLimitMax
	}
	return int(limit)
}

// labelKeyCacheGet 取 60s 缓存（未命中 ⇒ nil）。
func labelKeyCacheGet(key string) []string {
	labelKeyCache.mu.Lock()
	defer labelKeyCache.mu.Unlock()
	e, ok := labelKeyCache.m[key]
	if !ok || time.Now().After(e.expireAt) {
		return nil
	}
	return e.keys
}

// labelKeyCachePut 写 60s 缓存。
func labelKeyCachePut(key string, keys []string) {
	labelKeyCache.mu.Lock()
	defer labelKeyCache.mu.Unlock()
	labelKeyCache.m[key] = labelKeyCacheEntry{keys: keys, expireAt: time.Now().Add(60 * time.Second)}
}

// loadLabelKeys 读缓存行的 labels 并汇总 key（对齐原 loadLabelKeys）。
//
// ⚠️ 实现差异：上游用 SQL 切片取 labels（MySQL: JSON_EXTRACT / PG: ->>），
//
//	这里是「取 k8s_object_content 后在 Go 侧解析 metadata.labels」——
//	跨方言可移植，代价是传输量更大；**输出集合与上游一致**。
func (s *Services) loadLabelKeys(apiGroup, resource string, clusterIDs []string, prefix string, limit int) []string {
	type labelRow struct {
		K8sObjectContent *string `gorm:"column:k8s_object_content"`
	}
	var rows []labelRow
	_ = s.DB.Table("kb_cluster_sync_data").
		Select("k8s_object_content").
		Where("k8s_api_group = ? AND k8s_resource_name = ?", apiGroup, resource).
		Where("cluster_id IN ?", clusterIDs).
		Find(&rows).Error
	contents := make([]*string, 0, len(rows))
	for i := range rows {
		contents = append(contents, rows[i].K8sObjectContent)
	}
	return collectLabelKeys(contents, prefix, limit)
}

// collectLabelKeys 汇总 label key（对齐原 loadLabelKeys 的集合语义）。
//
//   - 逐行解析 JSON；解析失败 / 非对象 ⇒ 跳过该行（上游按缺失处理）；
//   - prefix 非空 ⇒ 只保留 startsWith(prefix) 的 key；
//   - 结果**升序**（上游 TreeSet）并截断到 limit。
func collectLabelKeys(contents []*string, prefix string, limit int) []string {
	set := map[string]bool{}
	for _, content := range contents {
		if content == nil {
			continue
		}
		raw := strings.TrimSpace(*content)
		if raw == "" {
			continue
		}
		var node map[string]any
		if err := json.Unmarshal([]byte(raw), &node); err != nil || node == nil {
			continue
		}
		labels, ok := jsonPathValue(node, "metadata.labels")
		if !ok || labels == nil {
			continue
		}
		m, ok := labels.(map[string]any)
		if !ok {
			continue
		}
		for key := range m {
			if prefix == "" || strings.HasPrefix(key, prefix) {
				set[key] = true
			}
		}
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys
}

// ---------------------------------------------------------------------------
// scope 解析原语（label-keys / export 共用）
// ---------------------------------------------------------------------------

// decodeClusterIDNamespaces 解码 clusterId/clusterIdNamespaces 参数
// （对齐原 ClusterIdNamespacesParam.decode）。
//
// 语义：每个元素按 ',' 再切、逐项 trim、**丢空**；结果恒非 nil
// （空列表 ⇒ 「显式传了但没有有效项」，与 nil「参数缺席」语义不同）。
func decodeClusterIDNamespaces(raw []string) []string {
	out := []string{}
	for _, item := range raw {
		if item == "" {
			continue
		}
		for part := range strings.SplitSeq(item, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

// resolveQueryScopes 解析本次请求可查的 scope 集合
// （对齐原 ClusterCacheService.resolveQueryScopes:273-277）。
//
// requested 为 nil ⇒「参数缺席」⇒ 取**全部**授权 scope；
// requested 非 nil（可为空）⇒ 与授权 scope 求交（对齐 computeQueryScopes）。
func (s *Services) resolveQueryScopes(ctx context.Context, apiGroup, resource string, namespaced bool, requested []string) (map[string]bool, error) {
	authorized := []string{}
	if u := auth.FromContext(ctx); u != nil {
		authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
		if err != nil {
			return nil, err
		}
		authorized = authority.GetAuthorizedClusterIdNamespace(apiGroup, resource, namespaced, authz.VerbList)
	}
	return computeQueryScopes(authorized, requested, namespaced), nil
}

// computeQueryScopes 对齐原 ClusterCacheService.computeQueryScopes:255-271。
//
//   - requested == nil（参数缺席）⇒ 全部授权 scope；
//   - namespaced ⇒ 逐项保留（全局通配 "*/*" 或精确命中或被 "cluster/*" 覆盖）；
//   - 非 namespaced ⇒ 逐项保留（授权里有 "*" 或精确命中）。
func computeQueryScopes(authorized []string, requested []string, namespaced bool) map[string]bool {
	out := map[string]bool{}
	if requested == nil {
		for _, scope := range authorized {
			out[scope] = true
		}
		return out
	}
	if namespaced {
		globalWildcard := containsString(authorized, "*/*")
		for _, item := range requested {
			if globalWildcard || containsString(authorized, item) || isCoveredByClusterWildcard(authorized, item) {
				out[item] = true
			}
		}
		return out
	}
	for _, item := range requested {
		if containsString(authorized, "*") || containsString(authorized, item) {
			out[item] = true
		}
	}
	return out
}

// isCoveredByClusterWildcard 判断 scope 是否被 "cluster/*" 覆盖
// （对齐原 ClusterCacheService.isCoveredByClusterWildcard:348-353）。
func isCoveredByClusterWildcard(authorized []string, clusterIDNamespace string) bool {
	slash := strings.IndexByte(clusterIDNamespace, '/')
	if slash <= 0 || slash == len(clusterIDNamespace)-1 {
		return false
	}
	return containsString(authorized, clusterIDNamespace[:slash]+"/*")
}

// resolveClusterIDs 从 scope 集合里解出**就绪集群** id 列表
// （对齐原 NodeFilteredSearchService.resolveClusterIds:234-261）。
//
//   - scope 集合为空或没有就绪集群 ⇒ 空列表；
//   - scope 含 "*" / "*/*" ⇒ 全部就绪集群；
//   - 否则取 scope 的集群部分，**按就绪集群的顺序**返回命中的 id。
func resolveClusterIDs(scopes map[string]bool, ready []db.TableCluster) []string {
	out := []string{}
	if len(scopes) == 0 || len(ready) == 0 {
		return out
	}
	wildcard := scopes["*"] || scopes["*/*"]
	scopeClusterIDs := map[string]bool{}
	for scope := range scopes {
		if scope == "" {
			continue
		}
		if before, _, ok := strings.Cut(scope, "/"); ok {
			scopeClusterIDs[before] = true
		} else {
			scopeClusterIDs[scope] = true
		}
	}
	seen := map[string]bool{}
	for i := range ready {
		id := ready[i].ID
		if (wildcard || scopeClusterIDs[id]) && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
