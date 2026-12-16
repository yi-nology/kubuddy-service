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

	// 业务核在 rpc_query.go（REST 与 RPC 面共用同一实现，避免两份逻辑漂移）。
	res, err := s.ListK8sObjectsCore(K8sObjectQuery{
		ApiGroup:              r.ApiGroup,
		Resource:              r.Resource,
		Name:                  r.Name,
		ClusterID:             r.ClusterId,
		Column1:               r.Column1,
		Column2:               r.Column2,
		Column3:               r.Column3,
		OwnerUID1:             r.OwnerUid1,
		OwnerUID2:             r.OwnerUid2,
		OwnerUID3:             r.OwnerUid3,
		CreateTimeStart:       r.CreateTimeStart,
		CreateTimeEnd:         r.CreateTimeEnd,
		DeleteTimeStart:       r.DeleteTimeStart,
		DeleteTimeEnd:         r.DeleteTimeEnd,
		AliveType:             r.AliveType,
		OrderBy:               r.OrderBy,
		SortOrder:             r.SortOrder,
		AbnormalWorkloadFirst: r.AbnormalWorkloadFirst,
		OnlyAbnormal:          r.OnlyAbnormal,
		ClusterIDNamespaces:   r.ClusterIdNamespaces,
		PageNum:               int64(r.PageNum),
		PageSize:              int64(r.PageSize),
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	// 信封：KuboardPage{list, pageNum, pageSize, total}
	list := make([]*clusterCacheItemOut, 0, len(res.List))
	for i := range res.List {
		list = append(list, res.List[i].Payload)
	}
	response.OK(c, orderedmap.New().
		Put("list", list).
		Put("pageNum", res.PageNum).
		Put("pageSize", res.PageSize).
		Put("total", res.Total))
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
	ID          string `json:"id"`
	ClusterId   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	// Data 是对象本体：**保序**结构（*orderedmap.Map），不是 map[string]any
	// —— 后者在 encoding/json 输出时会按字母序排键，把 ISSUE-166 修好的
	// 桶序/嵌套原序又打乱。
	Data        any     `json:"data"`
	DeleteTime  *string `json:"deleteTime,omitempty"`
	HealthValue int32   `json:"healthValue"`
}

// toClusterCacheItem 把缓存行转成 API DTO。
//
// 对应原 ClusterCacheItem：id/clusterId/clusterName/data/deleteTime/healthValue
func toClusterCacheItem(row *db.TableClusterSyncData, clusterNames map[string]string) *clusterCacheItemOut {
	var data any = orderedmap.New()
	if row.K8sObjectContent != nil {
		if v, err := decodeJSONPreserveOrder([]byte(*row.K8sObjectContent)); err == nil {
			data = v
		}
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
