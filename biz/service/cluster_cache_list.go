package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册集群缓存列表路由（首页事件列表用它）。
func init() {
	Register("ClusterCacheController.listK8sObjectInCache", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listK8sObjectInCache(ctx, c, req)
	})
}

// listK8sObjectInCache 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache。
//
// 对应原 ClusterCacheController.listK8sObjectInCache：
// 在集群缓存表 kb_cluster_sync_data 上按 apiGroup/resource/namespaced/列过滤，
// 分页返回 ClusterCacheItem 列表。
func (s *Services) listK8sObjectInCache(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerListK8sObjectInCacheReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize := int64(r.PageNum), int64(r.PageSize)
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}

	// 表名：aliveType=dead 走 kb_cluster_sync_data_deleted（原版同一套查询、不同表）。
	tableName := "kb_cluster_sync_data"
	if strings.EqualFold(r.AliveType, "dead") {
		tableName = "kb_cluster_sync_data_deleted"
	}

	// 过滤语义对齐原 ClusterCacheService.applyBaseConditions + searchByEw：
	//   · k8s_api_group 恒等值（空串也参与，不能省略条件）；
	//   · name / column2 是 LIKE %x%，column1 / column3 是等值；
	//   · namespaced 不过滤行（只影响授权范围推导）；
	//   · 只查 cache_health_status='ready' 的集群（join kb_cluster）；
	//   · clusterIdNamespaces 非空 ⇒ 按 cluster_id_and_k8s_namespace 范围过滤
	//     （"cid/*" 形态退化为整集群）。
	baseCond := func() *gorm.DB {
		q := s.DB.Table(tableName+" d").
			Joins("JOIN kb_cluster c ON d.cluster_id = c.id").
			Where("c.cache_health_status = ?", "ready").
			Where("d.k8s_api_group = ?", r.ApiGroup).
			Where("d.k8s_resource_name = ?", r.Resource)
		if r.Name != "" {
			q = q.Where("d.k8s_name LIKE ?", "%"+r.Name+"%")
		}
		if r.ClusterId != "" {
			q = q.Where("d.cluster_id = ?", r.ClusterId)
		}
		if r.Column1 != "" {
			q = q.Where("d.column_1 = ?", r.Column1)
		}
		if r.Column2 != "" {
			q = q.Where("d.column_2 LIKE ?", "%"+r.Column2+"%")
		}
		if r.Column3 != "" {
			q = q.Where("d.column_3 = ?", r.Column3)
		}
		if r.OwnerUid1 != "" {
			q = q.Where("d.k8s_owner_uid_1 = ?", r.OwnerUid1)
		}
		if r.OwnerUid2 != "" {
			q = q.Where("d.k8s_owner_uid_2 = ?", r.OwnerUid2)
		}
		if r.OwnerUid3 != "" {
			q = q.Where("d.k8s_owner_uid_3 = ?", r.OwnerUid3)
		}
		if r.CreateTimeStart != "" {
			q = q.Where("d.k8s_creation_timestamp >= ?", r.CreateTimeStart)
		}
		if r.CreateTimeEnd != "" {
			q = q.Where("d.k8s_creation_timestamp <= ?", r.CreateTimeEnd)
		}
		if r.DeleteTimeStart != "" {
			q = q.Where("d.delete_time >= ?", r.DeleteTimeStart)
		}
		if r.DeleteTimeEnd != "" {
			q = q.Where("d.delete_time <= ?", r.DeleteTimeEnd)
		}
		if r.OnlyAbnormal {
			q = q.Where("d.health_value = 1")
		}
		if len(r.ClusterIdNamespaces) > 0 {
			var clusterScopes, nsScopes []string
			for _, item := range r.ClusterIdNamespaces {
				if before, ok0 := strings.CutSuffix(item, "/*"); ok0 {
					clusterScopes = append(clusterScopes, before)
				} else {
					nsScopes = append(nsScopes, item)
				}
			}
			switch {
			case len(clusterScopes) > 0 && len(nsScopes) > 0:
				q = q.Where("(d.cluster_id IN ? OR d.cluster_id_and_k8s_namespace IN ?)", clusterScopes, nsScopes)
			case len(clusterScopes) > 0:
				q = q.Where("d.cluster_id IN ?", clusterScopes)
			case len(nsScopes) > 0:
				q = q.Where("d.cluster_id_and_k8s_namespace IN ?", nsScopes)
			}
		}
		// 排序（对齐原 searchByEw 分支）：
		//   · abnormalWorkloadFirst 且 apps/{deployments,statefulsets,daemonsets}
		//     ⇒ health_value DESC 打头；
		//   · orderBy 精确等于 "name" ⇒ (c.name, k8s_namespace, k8s_name) 升序；
		//   · 其余（含前端传的 "name,asc"！）⇒ k8s_creation_timestamp 降序。
		// ⚠️ 原版 "name".equals(orderBy) 对 "name,asc" 不成立 ⇒ 走 creation DESC，
		//    这是资源全景图节点序的根因，别按直觉改成 name 升序。
		if r.AbnormalWorkloadFirst && isWorkloadResource(r.ApiGroup, r.Resource) {
			q = q.Order("d.health_value DESC")
		}
		for _, order := range clusterCacheOrderClauses(r.OrderBy, r.SortOrder) {
			q = q.Order(order)
		}
		return q
	}

	var total int64
	if err := baseCond().Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询缓存数量失败")
		return
	}

	var rows []db.TableClusterSyncData
	if err := baseCond().Select("d.*").Offset(int((pageNum - 1) * pageSize)).Limit(int(pageSize)).
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询缓存失败")
		return
	}

	// clusterName：原版从 kb_cluster JOIN 出来（ClusterSyncDataExtEntity.clusterName）
	//
	// 只取**本页涉及的集群**：原实现无 WHERE 地全表拉 kb_cluster（每个集群一行），
	// 再在内存里映射到本页 N 行的 cluster_id ⇒ 集群数远大于页大小时白拉一遍。
	// 改为按本页行的 cluster_id 集合精确取 ⇒ 拉取量从「集群总数」降到「本页涉及数」
	//（≤ 页行数）。取值口径不变（同样来自 kb_cluster 的 id→name，缺名即空串）。
	clusterNames := map[string]string{}
	clusterIDs := make([]string, 0, len(rows))
	seenCluster := make(map[string]bool, len(rows))
	for i := range rows {
		if seenCluster[rows[i].ClusterID] {
			continue
		}
		seenCluster[rows[i].ClusterID] = true
		clusterIDs = append(clusterIDs, rows[i].ClusterID)
	}
	if len(clusterIDs) > 0 {
		var clusterRows []db.TableCluster
		if err := s.DB.Select("id", "name").Where("id IN ?", clusterIDs).Find(&clusterRows).Error; err == nil {
			for i := range clusterRows {
				clusterNames[clusterRows[i].ID] = clusterRows[i].Name
			}
		}
	}

	list := make([]*clusterCacheItemOut, 0, len(rows))
	for i := range rows {
		list = append(list, toClusterCacheItem(&rows[i], clusterNames))
	}

	// 信封：KuboardPage{list, pageNum, pageSize, total}
	response.OK(c, orderedmap.New().
		Put("list", list).
		Put("pageNum", pageNum).
		Put("pageSize", pageSize).
		Put("total", total))
}

// clusterCacheOrderClauses 决定列表的 ORDER BY 子句。
//
// 2026-12-08 ISSUE-138 取证：原版列表页的「创建时间」表头是**服务端排序** ——
// 点一下发 `orderBy=creationTime&sortOrder=asc`（43 活体抓包），复刻此前只认
// orderBy=name、其余一律创建时间倒序 ⇒ 点表头一个请求都不发。
//
// 口径（保持原版行为，别按直觉改）：
//   - orderBy=name ⇒ (集群名, 名称空间, 对象名) 升序 —— 这是列表默认值，
//     也是「大体积 helm Secret 不会挤在第 1 页」的那条路径；
//   - orderBy=creationTime ⇒ 创建时间 ASC/DESC（sortOrder 只有 asc 才是升序，
//     其余含空/非法一律降序，与原版字符串比较语义一致）；
//   - 其余 ⇒ 创建时间降序。
func clusterCacheOrderClauses(orderBy, sortOrder string) []string {
	switch orderBy {
	case "name":
		return []string{"c.name ASC", "d.k8s_namespace ASC", "d.k8s_name ASC"}
	case "creationTime":
		dir := "DESC"
		if strings.EqualFold(strings.TrimSpace(sortOrder), "asc") {
			dir = "ASC"
		}
		return []string{"d.k8s_creation_timestamp " + dir}
	default:
		return []string{"d.k8s_creation_timestamp DESC"}
	}
}

// isWorkloadResource 对齐原 ClusterCacheService.isWorkload：
// apiGroup==apps 且 resource ∈ WorkloadKindEnum{deployments, statefulsets, daemonsets}。
func isWorkloadResource(apiGroup, resource string) bool {
	if apiGroup != "apps" {
		return false
	}
	switch resource {
	case "deployments", "statefulsets", "daemonsets":
		return true
	}
	return false
}

// clusterCacheItemOut 是 ClusterCacheItem 的线上形态。
//
// ⚠️ **不能用生成的 model.ClusterCacheItem**：hz 的 thrift 代码生成把
//
//	Java 的 Map<String,Object> 映射成 map[string]string ⇒ 嵌套的
//	metadata/spec/status 会被解析成空串（原版是完整对象）。
//	这里用本地结构体直出，字段顺序与原版 DTO 一致
//	（id / clusterId / clusterName / data / deleteTime / healthValue）。
type clusterCacheItemOut struct {
	ID          string         `json:"id"`
	ClusterId   string         `json:"clusterId"`
	ClusterName string         `json:"clusterName"`
	Data        map[string]any `json:"data"`
	DeleteTime  *string        `json:"deleteTime,omitempty"`
	HealthValue int32          `json:"healthValue"`
}

// toClusterCacheItem 把缓存行转成 API DTO。
//
// 对应原 ClusterCacheItem：id/clusterId/clusterName/data/deleteTime/healthValue
func toClusterCacheItem(row *db.TableClusterSyncData, clusterNames map[string]string) *clusterCacheItemOut {
	data := map[string]any{}
	if row.K8sObjectContent != nil {
		_ = jsonUnmarshal([]byte(*row.K8sObjectContent), &data)
	}
	item := &clusterCacheItemOut{
		ID:          row.ID,
		ClusterId:   row.ClusterID,
		ClusterName: clusterNames[row.ClusterID],
		Data:        data,
	}
	if row.DeleteTime != nil {
		v := formatTime(*row.DeleteTime)
		item.DeleteTime = &v
	}
	if row.HealthValue != nil {
		item.HealthValue = int32(*row.HealthValue)
	}
	return item
}

var (
	_ = orderedmap.New
	_ = gorm.ErrRecordNotFound
)
