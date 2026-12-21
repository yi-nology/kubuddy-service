package service

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	model_cluster "github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// 集群缓存（cluster-cache）域的路由。
//
// 这些接口是**前端启动必需**的：原版前端登录后会立刻调用
//
//	/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster
//
// 来决定顶栏显示哪些集群，缺了它整个控制台都进不去。
func init() {
	Register("ClusterCacheController.selectCluster", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().selectCluster(ctx, c, req)
	})
	Register("ClusterCacheController.selectNamespace", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().selectNamespace(ctx, c, req)
	})
	Register("ClusterCacheController.listCachedResources", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listCachedResources(ctx, c, req)
	})
	Register("ClusterCacheController.cacheStatus", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().cacheStatus(ctx, c, req)
	})
	Register("ClusterCacheController.searchableTypes", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().searchableTypes(ctx, c, req)
	})
}

// cachedResource 是一条「被缓存的 K8s 资源」配置。
//
// 对应原 ConfigClusterSyncCacheResource / CachedResourceConfig。
type cachedResource struct {
	APIGroup string `json:"apiGroup"`
	Resource string `json:"resource"`
	SyncType string `json:"syncType"`
}

// selectCluster 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/select-cluster。
//
// 返回当前用户**有权限**的集群列表（前端启动时无参调用一次，取 version/timeZone 填全局缓存；
// 各集群选择器组件带授权参数再调用）。
//
// 语义对齐原 SelectorService.selectCluster（差分台实测边界为准）：
//   - 过滤 import_status='success'；readyStatusOnly ⇒ cache_health_status='ready'；
//     deleted=0 由 GORM 软删除自动补；name 升序；
//   - version = cache_k8s_version JSON 的 gitVersion；JSON 无该 key ⇒ 字段不出现（NON_NULL）；
//   - timeZone = time_zone 列，null ⇒ spring.jackson.time-zone（Asia/Shanghai）；
//   - authApiGroup 查询键**缺席** ⇒ 无授权过滤；**空串在场** ⇒ 进授权分支
//     （实测 ?authApiGroup= ⇒ data:[]：Spring String 参数空串非 null）；
//   - authScopeType/authVerb 是 Spring 枚举绑定：缺席/空串 ⇒ null；trim 后非法值
//     ⇒ 400 ProblemDetail "Failed to convert '<name>' with value: '<原值>'"
//     （实测 authVerb=apply 也 400 —— @RequestParam 不走 fromString 别名；
//     authVerb=' get' ⇒ 200 —— 绑定前 trim）；
//   - namespace 作用域走 getAuthorizedClusterIdNamespace（X->* 折叠 / *->* 塌缩），
//     其余作用域走 evaluate（含三条硬编码特例放行）。
func (s *Services) selectCluster(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model_cluster.ClusterCacheControllerSelectClusterReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	scopeType, ok := selectClusterEnumParam(c, "authScopeType", []string{"kuboard", "cluster", "namespace"})
	if !ok {
		return
	}
	verb, ok := selectClusterEnumParam(c, "authVerb", []string{"get", "list", "create", "update", "delete"})
	if !ok {
		return
	}
	args := c.Request.URI().QueryArgs()
	apiGroupNull := !args.Has("authApiGroup")
	resourceNull := !args.Has("authResource")
	authApiGroup := ""
	authResource := ""
	if !apiGroupNull {
		authApiGroup = authQueryString(c, "authApiGroup")
	}
	if !resourceNull {
		authResource = authQueryString(c, "authResource")
	}

	var authority *authz.Authority
	if !apiGroupNull {
		u := auth.FromContext(ctx)
		if u == nil {
			response.Fail(c, http.StatusUnauthorized, "未登录或登录已过期")
			return
		}
		a, err := auth.GetAuthority(s.DB, u.Source, u.ID)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		authority = a
	}

	var rows []db.TableCluster
	// ⚠️ 上游 SelectorService.selectCluster:110-121 的列清单（含 4 个状态列）：
	//   id / name / cache_k8s_version / time_zone / import_status /
	//   cache_health_status / cache_health_status_reason / cache_health_status_last_check_time
	q := s.DB.Select("id", "name", "cache_k8s_version", "time_zone",
		"import_status", "cache_health_status", "cache_health_status_reason",
		"cache_health_status_last_check_time")
	// 上游：includeAllImportStatus=true ⇒ 连同「导入中 / 导入失败」的集群一起返回
	//（SelectorService.java:121-123）；默认 false ⇒ 只返回 import_status='success'。
	if !r.IncludeAllImportStatus {
		q = q.Where("import_status = ?", "success")
	}
	if r.ReadyStatusOnly {
		q = q.Where("cache_health_status = ?", "ready")
	}
	if err := q.Order("name asc").Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	// namespace 作用域的授权 scope 列表与集群行数无关：循环前算一次
	//（GetAuthorizedClusterIdNamespace 是纯函数、同入参同输出；原为每行重建
	// map + sort.Strings，N 个集群白算 N-1 次）。
	var nsScopes []string
	if !apiGroupNull && scopeType == "namespace" {
		nsScopes = authority.GetAuthorizedClusterIdNamespace(authApiGroup, authResource, true, authz.Verb(verb))
	}
	list := make([]*orderedmap.Map, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		if !apiGroupNull && !selectClusterGranted(authority, nsScopes, row.ID, scopeType, authApiGroup, authResource, verb) {
			continue
		}
		// ⚠️ 上游 parseGitVersion（SelectorService.java:186-198）**catch (Exception)**
		// ⇒ 任何坏数据都降级为「无版本」（version 键缺席），**不会**让端点 500。
		// 旧实现把坏数据当 500 ⇒ 一行集群的 cache_k8s_version 为 NULL（新建未同步集群的
		// 正常状态）就让整个 select-cluster 端点 500（实测 2026-12-02）。
		version, hasVersion := selectClusterVersion(row.CacheK8sVersion)
		// ⚠️ 键序 = 上游 SelectClusterItem 的**声明序**（SelectorService.java:130-137）：
		//   id / name / version / timeZone / importStatus / healthStatus /
		//   healthStatusReason / healthStatusLastCheckTime
		item := newOrderedMap()
		item.Put("id", row.ID).Put("name", row.Name)
		if hasVersion {
			item.Put("version", version)
		}
		tz := defaultSelectTimeZone
		if row.TimeZone != nil {
			tz = *row.TimeZone
		}
		item.Put("timeZone", tz)
		// importStatus 是枚举（null ⇒ 字段不出现，Jackson NON_NULL）。
		putStr(item, "importStatus", row.ImportStatus)
		// 上游：cache_health_status 为 null ⇒ 取 unknown（枚举恒有值 ⇒ 字段必现）。
		health := "unknown"
		if row.CacheHealthStatus != nil && *row.CacheHealthStatus != "" {
			health = *row.CacheHealthStatus
		}
		item.Put("healthStatus", health)
		putStr(item, "healthStatusReason", row.CacheHealthStatusReason)
		putAny(item, "healthStatusLastCheckTime", clusterTimePtr(row.CacheHealthStatusLastCheckTime))
		list = append(list, item)
	}
	response.OK(c, list)
}

// defaultSelectTimeZone = spring.jackson.time-zone 的缺省值（application.yaml: ${TZ:Asia/Shanghai}）。
const defaultSelectTimeZone = "Asia/Shanghai"

// selectClusterEnumParam 对齐 Spring @RequestParam 的枚举绑定（实测）：
// 键缺席或值为空串 ⇒ null（不报错）；值 trim 后在枚举名内 ⇒ 取 trim 值；
// 否则 ⇒ 400 ProblemDetail，detail 里的 value 是**未 trim 的原值**（实测 ' xxx '）。
func selectClusterEnumParam(c *app.RequestContext, name string, allowed []string) (string, bool) {
	raw := authQueryString(c, name)
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", true
	}
	if slices.Contains(allowed, value) {
		return value, true
	}
	problem.Write(c, http.StatusBadRequest, "Bad Request",
		"Failed to convert '"+name+"' with value: '"+raw+"'")
	return "", false
}

// selectClusterGranted 对齐 SelectorService.selectCluster 的授权分支。
//
// namespace 作用域：getAuthorizedClusterIdNamespace 后逐项匹配
// （"*" 集群 ⇒ 全放；否则按 grantedClusterId==集群 id 比对，grantedNamespace 不参与判定）；
// 其余作用域：evaluate（scopeType/verb 为 null 时分别因 propNotFound / contains(null) 恒拒）。
func selectClusterGranted(authority *authz.Authority, nsScopes []string, clusterID, scopeType, apiGroup, resource, verb string) bool {
	if scopeType == "namespace" {
		// nsScopes 由调用方循环前计算（纯函数提升）；此处不再逐行重建。
		for _, scope := range nsScopes {
			before, _, ok := strings.Cut(scope, "/")
			if !ok {
				continue
			}
			grantedClusterID := before
			if grantedClusterID == "*" || grantedClusterID == clusterID {
				return true
			}
		}
		return false
	}
	return authority.Evaluate(&authz.ApiResource{
		Acceptable: true,
		ScopeType:  authz.ScopeType(scopeType),
		Group:      apiGroup,
		Resource:   resource,
		Verb:       authz.Verb(verb),
		Cluster:    clusterID,
	})
}

// selectNamespace 实现 GET .../cluster-cache/select-namespace。
//
// 对齐原版 SelectorService.selectNamespace（cn/kuboard/cluster/cache/SelectorService.java:46-82）：
//   - 查 kb_cluster_sync_data（cluster_id=? AND k8s_api_group 为空串 AND
//     k8s_resource_name = namespaces），按 k8s_name 升序，同名去重
//     （原版 LinkedHashSet）；
//   - authApiGroup **缺席或空** ⇒ 全收（原版 authApiGroup == null 分支）；
//     在场 ⇒ 逐条用**命名空间作用域**的授权过滤：
//     cluster=clusterId、namespace=名字、containsUid=false、
//     group=authApiGroup、resource=authResource、verb=authVerb；
//   - authVerb 缺席/空 ⇒ 不做授权过滤（没有 verb 约束 ⇒ 无从判权）。
func (s *Services) selectNamespace(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model_cluster.ClusterCacheControllerSelectNamespaceReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	clusterID := r.ClusterId
	if clusterID == "" {
		// 原版：clusterId 为空 ⇒ SQL 条件 cluster_id='' 匹配不到任何行 ⇒ 返回空列表
		// （不是 400；参数**缺席**由胶水层的 required_query 校验拦成 400 ProblemDetail）。
		response.OK(c, []*model_cluster.SelectNamespaceItem{})
		return
	}

	// 授权过滤只在 authApiGroup 与 authVerb 都在场时生效。
	filterAuth := r.AuthApiGroup != "" && r.AuthVerb != ""
	var authority *authz.Authority
	if filterAuth {
		u := auth.FromContext(ctx)
		if u == nil {
			response.Fail(c, http.StatusUnauthorized, "未登录或登录已过期")
			return
		}
		a, err := auth.GetAuthority(s.DB, u.Source, u.ID)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		authority = a
	}

	var rows []db.TableClusterSyncData
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Select("k8s_name").
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
			clusterID, "", "namespaces").
		Order("k8s_name asc").
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	list := make([]*model_cluster.SelectNamespaceItem, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		name := rows[i].K8sName
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if filterAuth && !authority.Evaluate(&authz.ApiResource{
			ScopeType:   authz.ScopeNamespace,
			Group:       r.AuthApiGroup,
			Resource:    r.AuthResource,
			Verb:        authz.Verb(r.AuthVerb),
			Cluster:     clusterID,
			Namespace:   name,
			ContainsUID: false,
			Acceptable:  true,
		}) {
			continue
		}
		list = append(list, &model_cluster.SelectNamespaceItem{Name: name})
	}
	response.OK(c, list)
}

// listCachedResources 实现 GET .../cluster-cache/cache-resources。
//
// 返回被缓存的资源清单（apiGroup + resource + syncType）。
func (s *Services) listCachedResources(ctx context.Context, c *app.RequestContext, req any) {
	response.OK(c, s.cachedResources())
}

// cachedResources 返回缓存资源清单。
//
// ⚠️ 这份清单与顺序取自**上游真相源**
// cn.kuboard.systemconfig.loader.SystemConfigLoader 的默认缓存资源清单：
// 上游 SystemConfigLoader.java:189-254，按 cacheResources.add 调用顺序，共 33 项。
//
//	它并不等于 menu-k8s.yaml 的全部资源 —— 原版只缓存其中一部分。
var cachedResourceList = []cachedResource{
	{"", "pods", "watch"},
	{"", "namespaces", "polling"},
	{"", "nodes", "polling"},
	{"", "events", "watch"},
	{"apps", "deployments", "watch"},
	{"apps", "daemonsets", "watch"},
	{"apps", "statefulsets", "watch"},
	{"apiextensions.k8s.io", "customresourcedefinitions", "polling"},
	{"", "services", "watch"},
	{"", "endpoints", "watch"},
	{"discovery.k8s.io", "endpointslices", "watch"},
	{"", "configmaps", "polling"},
	{"", "secrets", "polling"},
	{"", "persistentvolumeclaims", "polling"},
	{"networking.k8s.io", "ingresses", "polling"},
	{"networking.k8s.io", "networkpolicies", "polling"},
	{"autoscaling", "horizontalpodautoscalers", "polling"},
	{"batch", "jobs", "polling"},
	{"batch", "cronjobs", "polling"},
	{"rbac.authorization.k8s.io", "roles", "polling"},
	{"rbac.authorization.k8s.io", "rolebindings", "polling"},
	{"", "serviceaccounts", "polling"},
	{"admissionregistration.k8s.io", "mutatingwebhookconfigurations", "polling"},
	{"admissionregistration.k8s.io", "validatingwebhookconfigurations", "polling"},
	{"admissionregistration.k8s.io", "validatingadmissionpolicies", "polling"},
	{"admissionregistration.k8s.io", "validatingadmissionpolicybindings", "polling"},
	{"flowcontrol.apiserver.k8s.io", "flowschemas", "polling"},
	{"flowcontrol.apiserver.k8s.io", "prioritylevelconfigurations", "polling"},
	{"node.k8s.io", "runtimeclasses", "polling"},
	{"resource.k8s.io", "resourceclaims", "watch"},
	{"resource.k8s.io", "resourceclaimtemplates", "watch"},
	{"resource.k8s.io", "resourceslices", "watch"},
	{"resource.k8s.io", "podschedulingreadiness", "watch"},
}

// cachedResourcesStatic 是启动期构建一次的只读缓存资源配置表
// （此前每次 cachedResources() 都重建 33 个对象；写请求的 scheduleTemporarySync、
// 搜索、缓存计数与命名空间树热路径都会调用它）。
var cachedResourcesStatic = func() []*model_cluster.CachedResourceConfig {
	out := make([]*model_cluster.CachedResourceConfig, 0, len(cachedResourceList))
	for _, cr := range cachedResourceList {
		out = append(out, &model_cluster.CachedResourceConfig{
			ApiGroup: cr.APIGroup,
			Resource: cr.Resource,
			SyncType: cr.SyncType,
		})
	}
	return out
}()

// cachedResourceByKey 是 "apiGroup/resource" → 配置的只读索引（热路径 O(1) 查找）。
var cachedResourceByKey = func() map[string]*model_cluster.CachedResourceConfig {
	m := make(map[string]*model_cluster.CachedResourceConfig, len(cachedResourcesStatic))
	for _, cr := range cachedResourcesStatic {
		m[cr.ApiGroup+"/"+cr.Resource] = cr
	}
	return m
}()

// cachedResources 返回只读的缓存资源配置清单（调用方不得修改元素/切片）。
func (s *Services) cachedResources() []*model_cluster.CachedResourceConfig {
	return cachedResourcesStatic
}

// cacheStatus 实现 GET .../cluster-cache/cache-status。
//
// 对齐原 ClusterCacheService.cacheStatus（Java 源：
// server/src/main/java/cn/kuboard/cluster/cache/ClusterCacheService.java:1222）。
//
// 原版 items 来自 selectSyncTaskByResourceName 的 SQL：
//
//	SELECT t.id, t.cluster_id, t.k8s_api_group, t.k8s_kind, t.k8s_resource_name,
//	       t.k8s_resource_version, t.object_count, t.full_sync_status,
//	       t.full_sync_start_time, t.full_sync_end_time, t.incremental_sync_status,
//	       t.incremental_sync_start_time, t.incremental_sync_end_time,
//	       t.incremental_sync_cycle_count,
//	       c.name AS cluster_name,
//	       c.cache_health_status AS health_status,
//	       c.cache_health_status_reason AS health_status_reason,
//	       c.cache_health_status_last_check_time AS health_status_last_check_time
//	FROM kb_cluster_sync_task t
//	LEFT JOIN kb_cluster c ON c.id = t.cluster_id
//	WHERE k8s_api_group = ? AND k8s_resource_name = ?
//	ORDER BY c.name
//
// ⇒ **每个集群一条**，带 clusterId + healthStatus。
// 原版首页正是靠 items[].clusterId + items[].healthStatus 聚合出集群健康徽标
// （含 error ⇒ 异常；全 ready ⇒ 健康；否则未知）—— items 恒空会让首页判不出健康状态。
func (s *Services) cacheStatus(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model_cluster.ClusterCacheControllerCacheStatusReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// ⚠️ 原版：只有 (apiGroup, resource) **命中缓存配置**时才带 type 字段；
	// 没命中 ⇒ type 保持 null ⇒ 序列化时整个键不出现（Jackson NON_NULL）。
	// 复刻原先默认 "watch" ⇒ 对未命中的查询多吐了一个键。
	var syncType *string
	for _, cr := range s.cachedResources() {
		if cr.ApiGroup == r.ApiGroup && cr.Resource == r.Resource {
			v := cr.SyncType
			syncType = &v
			break
		}
	}

	// ⚠️ 列清单必须与原版 selectSyncTaskByResourceName 的 SQL **逐列一致**：
	// 原版只 SELECT 13 个任务列 + 4 个集群列，**没有** k8s_api_version /
	// create_time / resource_version ⇒
	//   · k8sApiVersion、createTime 在原版响应里**恒缺席**（DTO 有字段但没值 ⇒
	//     Jackson NON_NULL 整键省略）；
	//   · resourceVersion 在原版是 **primitive long** 且该列未被 SELECT ⇒ **恒 0**。
	// 复刻原先多选了这三列 ⇒ 响应多吐 k8sApiVersion / createTime，
	// 且 resourceVersion 吐的是行里的真实值（原版恒 0，增量同步后两侧就会分叉）。
	type statusRow struct {
		ID                        string     `gorm:"column:id"`
		ClusterID                 string     `gorm:"column:cluster_id"`
		K8sAPIGroup               string     `gorm:"column:k8s_api_group"`
		K8sKind                   string     `gorm:"column:k8s_kind"`
		K8sResourceName           string     `gorm:"column:k8s_resource_name"`
		K8sResourceVersion        *string    `gorm:"column:k8s_resource_version"`
		ObjectCount               int64      `gorm:"column:object_count"`
		FullSyncStatus            string     `gorm:"column:full_sync_status"`
		FullSyncStartTime         *time.Time `gorm:"column:full_sync_start_time"`
		FullSyncEndTime           *time.Time `gorm:"column:full_sync_end_time"`
		IncrementalSyncStatus     *string    `gorm:"column:incremental_sync_status"`
		IncrementalSyncStartTime  *time.Time `gorm:"column:incremental_sync_start_time"`
		IncrementalSyncEndTime    *time.Time `gorm:"column:incremental_sync_end_time"`
		IncrementalSyncCycleCount int64      `gorm:"column:incremental_sync_cycle_count"`
		ClusterName               string     `gorm:"column:cluster_name"`
		HealthStatus              *string    `gorm:"column:health_status"`
		HealthStatusReason        *string    `gorm:"column:health_status_reason"`
		HealthStatusLastCheckTime *time.Time `gorm:"column:health_status_last_check_time"`
	}
	var rows []statusRow
	_ = s.DB.Table("kb_cluster_sync_task AS t").
		Select("t.id, t.cluster_id, t.k8s_api_group, t.k8s_kind, "+
			"t.k8s_resource_name, t.k8s_resource_version, t.object_count, t.full_sync_status, "+
			"t.full_sync_start_time, t.full_sync_end_time, t.incremental_sync_status, "+
			"t.incremental_sync_start_time, t.incremental_sync_end_time, t.incremental_sync_cycle_count, "+
			"c.name as cluster_name, c.cache_health_status as health_status, "+
			"c.cache_health_status_reason as health_status_reason, "+
			"c.cache_health_status_last_check_time as health_status_last_check_time").
		Joins("LEFT JOIN kb_cluster c ON c.id = t.cluster_id").
		Where("t.k8s_api_group = ? AND t.k8s_resource_name = ?", r.ApiGroup, r.Resource).
		Order("c.name asc").
		Scan(&rows).Error

	// 字段顺序 = 原版 CacheStatusItem 的声明序（Jackson 序列化序）；
	// 可空值 ⇒ **整个键不出现**（Jackson NON_NULL）。
	items := make([]*orderedmap.Map, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		item := orderedmap.New().
			Put("id", row.ID).
			Put("clusterId", row.ClusterID).
			Put("k8sApiGroup", row.K8sAPIGroup).
			Put("k8sKind", row.K8sKind).
			Put("k8sResourceName", row.K8sResourceName)
		putStr(item, "k8sResourceVersion", row.K8sResourceVersion)
		item.Put("objectCount", row.ObjectCount)
		putStr(item, "fullSyncStatus", mcpPtrIf(row.FullSyncStatus))
		putCacheTime(item, "fullSyncStartTime", row.FullSyncStartTime)
		putCacheTime(item, "fullSyncEndTime", row.FullSyncEndTime)
		putStr(item, "incrementalSyncStatus", row.IncrementalSyncStatus)
		putCacheTime(item, "incrementalSyncStartTime", row.IncrementalSyncStartTime)
		putCacheTime(item, "incrementalSyncEndTime", row.IncrementalSyncEndTime)
		item.Put("incrementalSyncCycleCount", row.IncrementalSyncCycleCount).
			// ⚠️ 原版 resourceVersion 是 primitive long 且该列未被 SELECT ⇒ 恒 0
			Put("resourceVersion", 0).
			Put("clusterName", row.ClusterName)
		putStr(item, "healthStatus", row.HealthStatus)
		putStr(item, "healthStatusReason", row.HealthStatusReason)
		putCacheTime(item, "healthStatusLastCheckTime", row.HealthStatusLastCheckTime)
		items = append(items, item)
	}

	out := orderedmap.New().
		Put("items", items).
		Put("type", syncType).
		Put("pollingIntervalInMinutes", 0).
		// 上游 CacheStatus.staleThresholdMinutes
		// （cn/kuboard/cluster/cache/model/CacheStatus.java:13，声明序在
		//  cachedRowsUpdatedAt 之后 ⇒ 序列化序里是最后一个键）：
		// 取 ConfigClusterSync.staleThresholdMinutes，配置缺失 ⇒ 60
		// （cn/kuboard/cluster/cache/ClusterCacheService.java:1396-1401）。
		Put("staleThresholdMinutes", s.Conf.ClusterSyncStaleThresholdMinutes())
	response.OK(c, out)
}

// putCacheTime 写时间字段：指针为 nil ⇒ **整个键不出现**（对齐 Jackson NON_NULL）。
// ⚠️ 不能用 formatTimePtr（nil → 空串）——那样会吐 "key": "" 而不是省略键。
func putCacheTime(m *orderedmap.Map, key string, t *time.Time) *orderedmap.Map {
	if t == nil {
		return m
	}
	return m.Put(key, formatTimePtr(t))
}

// cacheSearchTypePriority 对齐原 ClusterCacheSearchService.TYPE_PRIORITY
// （cn/kuboard/cluster/cache/ClusterCacheSearchService.java:59-105）：
// key = apiGroup + "/" + resource（core 组 apiGroup 为空 ⇒ "/pods"）。
var cacheSearchTypePriority = map[string]int{
	"/pods":                                          100,
	"apps/deployments":                               200,
	"apps/statefulsets":                              210,
	"apps/daemonsets":                                220,
	"batch/jobs":                                     300,
	"batch/cronjobs":                                 310,
	"/services":                                      400,
	"networking.k8s.io/ingresses":                    410,
	"/configmaps":                                    500,
	"/secrets":                                       510,
	"/persistentvolumeclaims":                        600,
	"/persistentvolumes":                             610,
	"storage.k8s.io/storageclasses":                  620,
	"/namespaces":                                    700,
	"/nodes":                                         710,
	"autoscaling/horizontalpodautoscalers":           800,
	"policy/poddisruptionbudgets":                    810,
	"/limitranges":                                   820,
	"/resourcequotas":                                830,
	"scheduling.k8s.io/priorityclasses":              840,
	"networking.k8s.io/networkpolicies":              900,
	"/serviceaccounts":                               1000,
	"rbac.authorization.k8s.io/roles":                1010,
	"rbac.authorization.k8s.io/rolebindings":         1020,
	"rbac.authorization.k8s.io/clusterroles":         1030,
	"rbac.authorization.k8s.io/clusterrolebindings":  1040,
	"/events":                                        1200,
	"/endpoints":                                     1300,
	"discovery.k8s.io/endpointslices":                1310,
	"apiextensions.k8s.io/customresourcedefinitions": 1400,
	"admissionregistration.k8s.io/mutatingwebhookconfigurations":     1410,
	"admissionregistration.k8s.io/validatingwebhookconfigurations":   1410,
	"admissionregistration.k8s.io/validatingadmissionpolicies":       1410,
	"admissionregistration.k8s.io/validatingadmissionpolicybindings": 1410,
	"flowcontrol.apiserver.k8s.io/flowschemas":                       1420,
	"flowcontrol.apiserver.k8s.io/prioritylevelconfigurations":       1420,
	"node.k8s.io/runtimeclasses":                                     1430,
	"resource.k8s.io/resourceclaims":                                 1440,
	"resource.k8s.io/resourceclaimtemplates":                         1440,
	"resource.k8s.io/resourceslices":                                 1440,
	"apiregistration.k8s.io/apiservices":                             1460,
	"storage.k8s.io/volumeattachments":                               1460,
	"storage.k8s.io/csidrivers":                                      1460,
	"storage.k8s.io/csinodes":                                        1460,
	"storage.k8s.io/csistoragecapacities":                            1460,
	"coordination.k8s.io/leases":                                     1470,
}

// cacheSearchUnknownTypeRank 对齐原 UNKNOWN_TYPE_RANK
// （cn/kuboard/cluster/cache/ClusterCacheSearchService.java:106）。
const cacheSearchUnknownTypeRank = 1100

// cacheSearchTypeRank 对齐原 typeRank
// （cn/kuboard/cluster/cache/ClusterCacheSearchService.java:157-160）：
// 命中 TYPE_PRIORITY 取权重；未命中一律 1100（不是 0，也不是排到最后）。
func cacheSearchTypeRank(apiGroup, resource string) int {
	if rank, ok := cacheSearchTypePriority[apiGroup+"/"+resource]; ok {
		return rank
	}
	return cacheSearchUnknownTypeRank
}

// searchableTypes 实现 GET .../cluster-cache/searchable-types。
//
// 对齐原 ClusterCacheSearchService.listSearchableTypes：
//
//	· 集群集合 = ready 集群（cache_health_status='ready'，name 升序）；
//	  clusterIds 非空 ⇒ 按 id 过滤
//	· 每种缓存资源一项 {apiGroup, resource, syncType}
//	· 每个集群一项状态 {clusterId, clusterName, state}：
//	  syncType=nocache ⇒ unsupported；该集群没有任何已缓存类型 ⇒ unknown；
//	  该类型未缓存 ⇒ unsupported；否则按授权 ⇒ supported / noPermission
func (s *Services) searchableTypes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*model_cluster.ClusterCacheControllerSearchableTypesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	clusters := s.readyClusters(r.ClusterIds)

	// 已缓存类型：cluster_id → {apiGroup/resource}
	type cachedTypeRow struct {
		ClusterID string `gorm:"column:cluster_id"`
		APIGroup  string `gorm:"column:k8s_api_group"`
		Resource  string `gorm:"column:k8s_resource_name"`
	}
	var typeRows []cachedTypeRow
	_ = s.DB.Model(&db.TableClusterSyncTask{}).
		Select("DISTINCT cluster_id, k8s_api_group, k8s_resource_name").
		Where("k8s_resource_name <> '' AND k8s_api_version <> ?", "apiSyncTaskManger").
		Find(&typeRows).Error
	cachedTypes := map[string]map[string]bool{}
	for _, row := range typeRows {
		set, ok := cachedTypes[row.ClusterID]
		if !ok {
			set = map[string]bool{}
			cachedTypes[row.ClusterID] = set
		}
		set[row.APIGroup+"/"+row.Resource] = true
	}

	// 当前用户的授权范围（每个资源类型算一次，对齐原 getAuthorizedClusterIdNamespace）
	var authority *authz.Authority
	if u := auth.FromContext(ctx); u != nil {
		if a, err := auth.GetAuthority(s.DB, u.Source, u.ID); err == nil {
			authority = a
		}
	}

	out := make([]*model_cluster.SearchableTypeItem, 0)
	for _, cr := range s.cachedResources() {
		if cr.Resource == "" {
			continue
		}
		namespaced := cacheSearchIsNamespaced(cr.ApiGroup, cr.Resource)
		var scopes []string
		if authority != nil {
			scopes = authority.GetAuthorizedClusterIdNamespace(cr.ApiGroup, cr.Resource, namespaced, authz.VerbList)
		}
		item := &model_cluster.SearchableTypeItem{
			ApiGroup: cr.ApiGroup,
			Resource: cr.Resource,
			SyncType: cr.SyncType,
			Clusters: make([]*model_cluster.SearchableTypeClusterState, 0, len(clusters)),
		}
		for i := range clusters {
			cluster := &clusters[i]
			item.Clusters = append(item.Clusters, &model_cluster.SearchableTypeClusterState{
				ClusterId:   cluster.ID,
				ClusterName: cluster.Name,
				State: cacheSearchClusterState(cr.SyncType, cachedTypes[cluster.ID],
					cr.ApiGroup+"/"+cr.Resource, scopes, cluster.ID),
			})
		}
		out = append(out, item)
	}
	// 对齐原 ClusterCacheSearchService.listSearchableTypes:451-455：
	// 按 typeRank 升序，同权重再按 apiGroup、resource 升序。
	sortSearchableTypes(out)
	response.OK(c, out)
}

// sortSearchableTypes 对齐原 ClusterCacheSearchService.listSearchableTypes:451-455
// 的排序：typeRank 升序 → apiGroup 升序 → resource 升序。
func sortSearchableTypes(out []*model_cluster.SearchableTypeItem) {
	sort.SliceStable(out, func(i, j int) bool {
		ri := cacheSearchTypeRank(out[i].ApiGroup, out[i].Resource)
		rj := cacheSearchTypeRank(out[j].ApiGroup, out[j].Resource)
		if ri != rj {
			return ri < rj
		}
		if out[i].ApiGroup != out[j].ApiGroup {
			return out[i].ApiGroup < out[j].ApiGroup
		}
		return out[i].Resource < out[j].Resource
	})
}

// cacheSearchClusterState 对齐原 ClusterCacheSearchService.resolveClusterState。
func cacheSearchClusterState(syncType string, cachedTypeKeys map[string]bool, typeKey string,
	scopes []string, clusterID string) string {
	switch {
	case syncType == "nocache":
		return "unsupported"
	case len(cachedTypeKeys) == 0:
		return "unknown"
	case !cachedTypeKeys[typeKey]:
		return "unsupported"
	case cacheSearchHasClusterAccess(scopes, clusterID):
		return "supported"
	default:
		return "noPermission"
	}
}

// cacheSearchHasClusterAccess 对齐原 ClusterCacheSearchService.hasClusterAccess。
func cacheSearchHasClusterAccess(scopes []string, clusterID string) bool {
	for _, scope := range scopes {
		if scope == "" {
			continue
		}
		if scope != "*" && scope != "*/*" {
			if scope != clusterID && !strings.HasPrefix(scope, clusterID+"/") {
				continue
			}
			return true
		}
		return true
	}
	return false
}

// clusterScopedResources 是集群级（非命名空间）资源清单，
// 对齐原 ClusterCacheSearchService.CLUSTER_SCOPED_RESOURCES。
var clusterScopedResources = map[string]bool{
	"/nodes":             true,
	"/namespaces":        true,
	"/persistentvolumes": true,
	"/componentstatuses": true,
	"apiservices.apiregistration.k8s.io/apiservices":                 true,
	"rbac.authorization.k8s.io/clusterroles":                         true,
	"rbac.authorization.k8s.io/clusterrolebindings":                  true,
	"storage.k8s.io/storageclasses":                                  true,
	"storage.k8s.io/volumeattachments":                               true,
	"storage.k8s.io/csidrivers":                                      true,
	"storage.k8s.io/csinodes":                                        true,
	"storage.k8s.io/csistoragecapacities":                            true,
	"apiextensions.k8s.io/customresourcedefinitions":                 true,
	"admissionregistration.k8s.io/validatingwebhookconfigurations":   true,
	"admissionregistration.k8s.io/mutatingwebhookconfigurations":     true,
	"admissionregistration.k8s.io/validatingadmissionpolicies":       true,
	"admissionregistration.k8s.io/validatingadmissionpolicybindings": true,
	"scheduling.k8s.io/priorityclasses":                              true,
	"node.k8s.io/runtimeclasses":                                     true,
	"certificates.k8s.io/certificatesigningrequests":                 true,
	"flowcontrol.apiserver.k8s.io/flowschemas":                       true,
	"flowcontrol.apiserver.k8s.io/prioritylevelconfigurations":       true,
	"networking.k8s.io/ingressclasses":                               true,
	"networking.k8s.io/ippools":                                      true,
	"gateway.networking.k8s.io/gatewayclasses":                       true,
	"metrics.k8s.io/nodes":                                           true,
	"resource.k8s.io/deviceclasses":                                  true,
	"resource.k8s.io/resourceslices":                                 true,
	"storagemigration.k8s.io/storageversionmigrations":               true,
}

// cacheSearchIsNamespaced 对齐原 ClusterCacheSearchService.isNamespaced。
func cacheSearchIsNamespaced(apiGroup, resource string) bool {
	if apiGroup != "" {
		return !clusterScopedResources[apiGroup+"/"+resource]
	}
	return !clusterScopedResources["/"+resource]
}

var _ = strings.TrimSpace
