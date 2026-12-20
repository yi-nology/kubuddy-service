package service

// 本文件是**传输无关的只读查询核**（issue #14 的 Kitex RPC 面与 REST 面共用同一实现）。
//
// 为什么要有这一层：REST 面的 handler 直接往 Hertz 的 *app.RequestContext 写响应，
// 而 RPC 面（Kitex）的 handler 拿到的是 thrift 请求 + context.Context ⇒ 业务逻辑若
// 留在 handler 里，RPC 面只能复制一份（⇒ 两份实现必然漂移，且漂移不可见）。
// ⇒ 这里把「查库 + 构造载荷」抽成纯函数式的核，REST 与 RPC 两侧都调它。
//
// ⚠ **零漂移纪律**：REST handler 的状态码与文案由本层的错误类型决定；抽核时
// **逐字保留**原行为（状态码、错误文案、响应字段序一个都不改）。
// REST 面的响应形状以 main 干道上的黄金对拍（819 例矩阵）为准 —— 本层不得改口径。

import (
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ErrClusterNotFound 表示集群不存在。
//
// REST 面把它渲染成 404 + clusterNotFoundMessage(uid)（原版 KbAssert.Exists 文案）；
// RPC 面把它渲染成类型化业务错误（not found）。
var ErrClusterNotFound = errors.New("cluster not found")

// ErrPlanForbidden 表示变更计划的 owner 校验不通过（REST 面 403 / RPC 面 403）。
//
// 导出给 RPC 面（biz/rpc）：两个面都要按 owner 判定可见范围，错误语义必须同源。
var ErrPlanForbidden = errors.New("plan forbidden")

// ---------------------------------------------------------------------------
// 集群
// ---------------------------------------------------------------------------

// ClusterListQuery 是集群列表的查询条件（传输无关）。
type ClusterListQuery struct {
	UID          string
	Name         string
	ImportType   string
	ImportStatus string
	HealthStatus string
	SortBy       string
	SortOrder    string
	PageNum      int64
	PageSize     int64
}

// ClusterItem 是集群的传输无关视图。
//
// Payload 是 REST 面的原文载荷（orderedmap，字段序对齐原版 Jackson）；
// 其余是**类型化的常用字段**——RPC 契约（idl/rpc/kubuddy.thrift）按字段消费，
// 不必把整个 KuboardCluster 抄进 thrift（抄了就会随 REST 演进而漂移）。
type ClusterItem struct {
	Payload      *orderedmap.Map
	UID          string
	Name         string
	ImportType   string
	ImportStatus string
	HealthStatus string
	CreateTime   string
	UpdateTime   string
}

// ClusterListResult 是集群列表查询的结果。
type ClusterListResult struct {
	List     []ClusterItem
	PageNum  int64
	PageSize int64
	Total    int64
}

// ListClustersCore 是集群列表的查询核（REST 与 RPC 共用）。
//
// 口径逐字对齐原 ClusterController.listClusters：
//
//	· 分页默认 pageNum=1 / pageSize=10；
//	· 过滤：uid 等值 / name LIKE / importType / importStatus / healthStatus 等值；
//	· 排序白名单 clusterListSortableColumns，缺省 name ASC；
//	· 逐行 populateKuboardCluster（**不带** synchronizeStatus），
//	  且 populate 不吞异常 ⇒ 任一行 cache_k8s_version 是坏数据 ⇒ 整个请求失败。
func (s *Services) ListClustersCore(q ClusterListQuery) (*ClusterListResult, error) {
	pageNum, pageSize := q.PageNum, q.PageSize
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}

	tx := s.DB.Model(&db.TableCluster{})
	if q.UID != "" {
		tx = tx.Where("id = ?", q.UID)
	}
	if q.Name != "" {
		tx = tx.Where("name LIKE ?", "%"+q.Name+"%")
	}
	if q.ImportType != "" {
		tx = tx.Where("import_type = ?", q.ImportType)
	}
	if q.ImportStatus != "" {
		tx = tx.Where("import_status = ?", q.ImportStatus)
	}
	if q.HealthStatus != "" {
		tx = tx.Where("cache_health_status = ?", q.HealthStatus)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, errors.New("查询集群数量失败")
	}

	var rows []db.TableCluster
	// 原版：缺省 qw.orderByAsc("name")；带 sortBy/sortOrder 时按白名单（43 抓包口径）
	if err := listSortOrder(tx, q.SortBy, q.SortOrder,
		"name ASC", clusterListSortableColumns).
		Offset(int((pageNum - 1) * pageSize)).Limit(int(pageSize)).
		Find(&rows).Error; err != nil {
		return nil, errors.New("查询集群失败")
	}

	list := make([]ClusterItem, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		payload, err := s.kubuddyClusterPayload(row, nil, nil)
		if err != nil {
			return nil, err
		}
		list = append(list, clusterItemOf(row, payload))
	}

	return &ClusterListResult{
		List:     list,
		PageNum:  pageNum,
		PageSize: pageSize,
		Total:    total,
	}, nil
}

// clusterItemOf 把集群行 + 载荷组装成传输无关视图。
func clusterItemOf(row *db.TableCluster, payload *orderedmap.Map) ClusterItem {
	return ClusterItem{
		Payload:      payload,
		UID:          row.ID,
		Name:         row.Name,
		ImportType:   row.ImportType,
		ImportStatus: derefStr(row.ImportStatus),
		HealthStatus: derefStr(row.CacheHealthStatus),
		CreateTime:   clusterFormatTime(row.CreateTime),
		UpdateTime:   clusterFormatTime(row.UpdateTime),
	}
}

// GetClusterCore 是集群详情的查询核（REST 与 RPC 共用）。
//
// 对应原 ClusterService.getClusterByUid：查集群 + 附带同步任务列表。
// synchronizeStatus **恒输出**（无任务 ⇒ []，不是缺字段）。
// 集群不存在 ⇒ ErrClusterNotFound（REST 面渲染 404 文案）。
func (s *Services) GetClusterCore(uid string) (*ClusterItem, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", uid).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrClusterNotFound
		}
		return nil, err
	}

	tasks := []db.TableClusterSyncTask{}
	_ = s.DB.Where("cluster_id = ?", row.ID).Order("create_time ASC").Find(&tasks).Error

	payload, err := s.kubuddyClusterPayload(&row, tasks, s.newSyncStatusContextWithName(row.ID, row.Name, tasks))
	if err != nil {
		// 上游 populateKuboardCluster 不吞异常 ⇒ KuboardException(500, Jackson 文案)。
		return nil, err
	}
	item := clusterItemOf(&row, payload)
	return &item, nil
}

// ---------------------------------------------------------------------------
// 资源查询（集群缓存）
// ---------------------------------------------------------------------------

// K8sObjectQuery 是集群缓存资源列表的查询条件（传输无关）。
type K8sObjectQuery struct {
	ApiGroup              string
	Resource              string
	Name                  string
	ClusterID             string
	Column1               string
	Column2               string
	Column3               string
	OwnerUID1             string
	OwnerUID2             string
	OwnerUID3             string
	CreateTimeStart       string
	CreateTimeEnd         string
	DeleteTimeStart       string
	DeleteTimeEnd         string
	AliveType             string
	OrderBy               string
	SortOrder             string
	AbnormalWorkloadFirst bool
	OnlyAbnormal          bool
	ClusterIDNamespaces   []string
	PageNum               int64
	PageSize              int64
}

// K8sObjectItem 是集群缓存里的一个 K8s 对象的传输无关视图。
type K8sObjectItem struct {
	Payload     *clusterCacheItemOut
	ID          string
	ClusterID   string
	ClusterName string
	DeleteTime  string
	HealthValue int32
}

// K8sObjectListResult 是资源列表查询的结果。
type K8sObjectListResult struct {
	List     []K8sObjectItem
	PageNum  int64
	PageSize int64
	Total    int64
}

// ListK8sObjectsCore 是集群缓存资源列表的查询核（REST 与 RPC 共用）。
//
// 对应原 ClusterCacheController.listK8sObjectInCache：
// 在集群缓存表 kb_cluster_sync_data 上按 apiGroup/resource/namespaced/列过滤，
// 分页返回 ClusterCacheItem 列表。
func (s *Services) ListK8sObjectsCore(q K8sObjectQuery) (*K8sObjectListResult, error) {
	pageNum, pageSize := q.PageNum, q.PageSize
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}

	// 表名：aliveType=dead 走 kb_cluster_sync_data_deleted（原版同一套查询、不同表）。
	tableName := "kb_cluster_sync_data"
	if strings.EqualFold(q.AliveType, "dead") {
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
		tx := s.DB.Table(tableName+" d").
			Joins("JOIN kb_cluster c ON d.cluster_id = c.id").
			Where("c.cache_health_status = ?", "ready").
			Where("d.k8s_api_group = ?", q.ApiGroup).
			Where("d.k8s_resource_name = ?", q.Resource)
		if q.Name != "" {
			tx = tx.Where("d.k8s_name LIKE ?", "%"+q.Name+"%")
		}
		if q.ClusterID != "" {
			tx = tx.Where("d.cluster_id = ?", q.ClusterID)
		}
		if q.Column1 != "" {
			tx = tx.Where("d.column_1 = ?", q.Column1)
		}
		if q.Column2 != "" {
			tx = tx.Where("d.column_2 LIKE ?", "%"+q.Column2+"%")
		}
		if q.Column3 != "" {
			tx = tx.Where("d.column_3 = ?", q.Column3)
		}
		if q.OwnerUID1 != "" {
			tx = tx.Where("d.k8s_owner_uid_1 = ?", q.OwnerUID1)
		}
		if q.OwnerUID2 != "" {
			tx = tx.Where("d.k8s_owner_uid_2 = ?", q.OwnerUID2)
		}
		if q.OwnerUID3 != "" {
			tx = tx.Where("d.k8s_owner_uid_3 = ?", q.OwnerUID3)
		}
		if q.CreateTimeStart != "" {
			tx = tx.Where("d.k8s_creation_timestamp >= ?", q.CreateTimeStart)
		}
		if q.CreateTimeEnd != "" {
			tx = tx.Where("d.k8s_creation_timestamp <= ?", q.CreateTimeEnd)
		}
		if q.DeleteTimeStart != "" {
			tx = tx.Where("d.delete_time >= ?", q.DeleteTimeStart)
		}
		if q.DeleteTimeEnd != "" {
			tx = tx.Where("d.delete_time <= ?", q.DeleteTimeEnd)
		}
		if q.OnlyAbnormal {
			tx = tx.Where("d.health_value = 1")
		}
		if len(q.ClusterIDNamespaces) > 0 {
			var clusterScopes, nsScopes []string
			for _, item := range q.ClusterIDNamespaces {
				if before, ok0 := strings.CutSuffix(item, "/*"); ok0 {
					clusterScopes = append(clusterScopes, before)
				} else {
					nsScopes = append(nsScopes, item)
				}
			}
			switch {
			case len(clusterScopes) > 0 && len(nsScopes) > 0:
				tx = tx.Where("(d.cluster_id IN ? OR d.cluster_id_and_k8s_namespace IN ?)", clusterScopes, nsScopes)
			case len(clusterScopes) > 0:
				tx = tx.Where("d.cluster_id IN ?", clusterScopes)
			case len(nsScopes) > 0:
				tx = tx.Where("d.cluster_id_and_k8s_namespace IN ?", nsScopes)
			}
		}
		// 排序（对齐原 v4.3.7.3 的 searchByEwFanOut splitAbnormal 分支）：
		//   · abnormalWorkloadFirst 且 apps/{deployments,statefulsets,daemonsets}
		//     ⇒ 「异常组」（health_value 非 0 / 非空）打头，组内不再区分 1 与 2，
		//       仍旧按下面的 orderBy 排（实测原版：hv=2 夹在 hv=1 之间按名字交错）；
		//   · orderBy 精确等于 "name" ⇒ (c.name, k8s_namespace, k8s_name) 升序；
		//   · 其余（含前端传的 "name,asc"！）⇒ k8s_creation_timestamp 降序。
		if q.AbnormalWorkloadFirst && isWorkloadResource(q.ApiGroup, q.Resource) {
			tx = tx.Order("CASE WHEN d.health_value IS NULL OR d.health_value = 0 THEN 1 ELSE 0 END ASC")
		}
		for _, order := range clusterCacheOrderClauses(q.OrderBy, q.SortOrder) {
			tx = tx.Order(order)
		}
		return tx
	}

	var rows []db.TableClusterSyncData
	if err := baseCond().Select("d.*").Offset(int((pageNum - 1) * pageSize)).Limit(int(pageSize)).
		Find(&rows).Error; err != nil {
		return nil, errors.New("查询缓存失败")
	}

	// total：首页且返回不足一页（pageNum==1 && len(rows) < pageSize）⇒ 不可能还有
	// 下一页 ⇒ total 就是本页行数，省掉一次带 JOIN 与全部过滤条件的 COUNT 查询。
	// 其余情况（翻页 / 满页）仍查总数，口径不变。
	var total int64
	if pageNum == 1 && len(rows) < int(pageSize) {
		total = int64(len(rows))
	} else if err := baseCond().Count(&total).Error; err != nil {
		return nil, errors.New("查询缓存数量失败")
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

	list := make([]K8sObjectItem, 0, len(rows))
	for i := range rows {
		item := toClusterCacheItem(&rows[i], clusterNames)
		list = append(list, K8sObjectItem{
			Payload:     item,
			ID:          item.ID,
			ClusterID:   item.ClusterId,
			ClusterName: item.ClusterName,
			DeleteTime:  derefStr(item.DeleteTime),
			HealthValue: item.HealthValue,
		})
	}

	return &K8sObjectListResult{
		List:     list,
		PageNum:  pageNum,
		PageSize: pageSize,
		Total:    total,
	}, nil
}

// ---------------------------------------------------------------------------
// 变更计划
// ---------------------------------------------------------------------------

// PlanListQuery 是变更计划列表的查询条件（传输无关）。
type PlanListQuery struct {
	Status     string
	PlanID     string
	ClientName string
	PageNum    int64
	PageSize   int64
}

// PlanItem 是变更计划的传输无关视图。
type PlanItem struct {
	Payload     *orderedmap.Map
	PlanID      string
	UserID      string
	ClientName  string
	Status      string
	DangerLevel string
	CreatedAt   string
	ExpiresAt   string
	ApprovedAt  string
}

// PlanListResult 是变更计划列表查询的结果。
type PlanListResult struct {
	List     []PlanItem
	PageNum  int64
	PageSize int64
	Total    int64
}

// ListChangePlansCore 是变更计划列表的查询核（REST 与 RPC 共用）。
//
// 对应原 ChangePlanController.listPlans：**只看自己的计划**（user_id 过滤）。
// userID 由调用方给出（REST 面取自登录态；RPC 面取自机器凭据归属的用户），
// ⇒ 两个面的可见范围口径完全一致。
func (s *Services) ListChangePlansCore(userID string, q PlanListQuery) (*PlanListResult, error) {
	pageNum, pageSize := q.PageNum, q.PageSize
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}

	tx := s.DB.Model(&db.TableMCPChangePlan{}).Where("user_id = ?", userID)
	if q.Status != "" {
		tx = tx.Where("status = ?", q.Status)
	}
	if q.PlanID != "" {
		tx = tx.Where("id = ?", q.PlanID)
	}
	if q.ClientName != "" {
		tx = tx.Where("client_name = ?", q.ClientName)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, errors.New("查询变更计划失败")
	}

	var rows []db.TableMCPChangePlan
	// ISSUE-25：create_time DESC 后补唯一 tiebreaker（id ASC）⇒ 全序；
	// 并发写入下 offset 翻页不漏不重（平台侧协议见 README §8）。
	if err := orderStable(tx, "create_time DESC").
		Offset(int((pageNum - 1) * pageSize)).Limit(int(pageSize)).
		Find(&rows).Error; err != nil {
		return nil, errors.New("查询变更计划失败")
	}

	// 步骤行一次性批量取（原为逐条计划各查一次 planSteps ⇒ 一页 N 条 = N 次查询）。
	planIDs := make([]string, 0, len(rows))
	for i := range rows {
		planIDs = append(planIDs, rows[i].ID)
	}
	stepsByPlan, err := s.planStepsByPlanIDs(planIDs)
	if err != nil {
		return nil, err
	}

	list := make([]PlanItem, 0, len(rows))
	for i := range rows {
		plan := &rows[i]
		steps, err := planStepsFromRows(stepsByPlan[plan.ID])
		if err != nil {
			return nil, err
		}
		view := planViewWithSteps(plan, steps)
		list = append(list, planItemOf(plan, view))
	}

	return &PlanListResult{
		List:     list,
		PageNum:  pageNum,
		PageSize: pageSize,
		Total:    total,
	}, nil
}

// planItemOf 把计划行 + 视图组装成传输无关视图。
func planItemOf(plan *db.TableMCPChangePlan, view *orderedmap.Map) PlanItem {
	return PlanItem{
		Payload:     view,
		PlanID:      plan.ID,
		UserID:      plan.UserID,
		ClientName:  derefStr(plan.ClientName),
		Status:      plan.Status,
		DangerLevel: derefStr(plan.DangerLevel),
		CreatedAt:   formatTime(plan.CreateTime),
		ExpiresAt:   formatTimePtr(plan.ExpiresAt),
		ApprovedAt:  formatTimePtr(plan.ApprovedAt),
	}
}

// LoadChangePlan 按 ID 取变更计划（传输无关；导出给 RPC 面）。
//
// RPC 面同样要「先查计划、再校验身份」的次序 ⇒ 计划加载与详情构造拆成两步。
func (s *Services) LoadChangePlan(planID string) (*db.TableMCPChangePlan, error) {
	return s.loadPlan(planID)
}

// GetChangePlanCore 是变更计划详情的查询核（REST 与 RPC 共用）。
//
// 对应原 ChangePlanController.getPlan 的次序：
// 先查 plan（未命中 ⇒ not found），再校验 owner（不匹配 ⇒ 禁止）。
// 详情视图含 approvalToken（对齐原 toPlanView(plan, true)）。
//
// plan 由调用方经 LoadChangePlan 加载：REST 面需要「计划不存在 ⇒ 不查身份」的
// 原版次序（ChangePlanController.java:85-101），故加载与详情构造拆成两步。
func (s *Services) GetChangePlanCore(userID string, plan *db.TableMCPChangePlan) (*PlanItem, error) {
	if plan.UserID != userID {
		return nil, ErrPlanForbidden
	}
	view, err := s.planDetailView(plan)
	if err != nil {
		return nil, err
	}
	item := planItemOf(plan, view)
	return &item, nil
}
