package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oekit/logx"

	"gorm.io/gorm"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/retry"

	"github.com/yi-nology/kubuddy-service/model/cluster"

	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// 集群缓存全量同步 —— 对齐原版 cn.kuboard.cluster.task.SyncTaskFullSyncResource。
//
// 原版语义（实测 + 源码）：
//  1. 导入集群后 import_status = 'importing'；
//  2. 后台跑**每种缓存资源**的全量同步任务
//     （kb_cluster_sync_task 一行一种资源：cluster_id + api_version + resource_name）：
//     从 apiserver 分页 list（limit=500，最多 200 页），把对象写进 kb_cluster_sync_data；
//  3. 同步成功后 ⇒ 集群 import_status = 'success'
//     （SyncTaskFullSyncResource:232 updateClusterImportStatus(success)）。
//
// ⚠️ 复刻原先只建任务行、**从不执行** ⇒ import_status 永远停在 'importing'，
//
//	而缓存查询按 import_status='success' 过滤 ⇒ K8s 页面永远空。
//
// mcpSyncTaskManagerVersion 是原版的「同步任务管理器」伪资源版本号
// （原版用 apiSyncTaskManger 标记它不对其做增量同步）。
const mcpSyncTaskManagerVersion = "apiSyncTaskManger"

const (
	// clusterSyncInterval 全量同步轮询间隔。
	clusterSyncInterval = 20 * time.Second
	// clusterSyncPageLimit 单页拉取条数（对齐原版 FULL_SYNC_PAGE_LIMIT=500）。
	clusterSyncPageLimit = 500
	// clusterSyncMaxPages 最多翻页数（对齐原版 FULL_SYNC_MAX_PAGES=200）。
	clusterSyncMaxPages = 200
)

// StartClusterSyncWorker 启动集群缓存同步 worker。
func (s *Services) StartClusterSyncWorker() {
	// goWorker：挂在 workerCtx 上并计入 workerWG（ISSUE-046 关停顺序）；
	// panic 隔离由 goWorker 内部的 async.GoSafe 承担（与原 async.GoSafe 等价）。
	s.goWorker(func(ctx context.Context) {
		ticker := time.NewTicker(clusterSyncInterval)
		defer ticker.Stop()
		for {
			// 调度 leader 才跑集群同步（对齐原版 SyncTaskScheduler 的
			// SchedulerLeaderGate.isLeader() 前置判断）
			if s.isLeader() {
				s.syncPendingClusters()
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}

// clusterSyncIntervalDone 是「已就绪集群」的最小重同步间隔
// （原版靠 watch 做增量；复刻用周期性全量重列代替）。
const clusterSyncIntervalDone = 5 * time.Minute

// lastClusterSync 记录每个集群上次全量同步的时间（进程内）。
var lastClusterSync = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// syncPendingClusters 跑全量同步：
//
//	· 导入未完成的集群：每轮都同步（尽快把 import_status 推进到 success）；
//	· 已就绪的集群：每 5 分钟重同步一次（刷新缓存 + 维护 apiSyncTaskManger 计数）。
func (s *Services) syncPendingClusters() {
	// ⚠️ 只同步**缓存健康状态为 ready** 的集群
	//    （对齐原版 ClusterSyncTaskMapper.selectSyncTaskToSchedule：
	//      where cluster_id in (select id from kb_cluster where cache_health_status = 'ready')）
	//    失联集群（health=error）不建同步任务、不产生 findings。
	var rows []db.TableCluster
	if err := s.DB.Where("deleted = ? AND cache_health_status = ?", 0, "ready").Find(&rows).Error; err != nil {
		logx.Error("查询待同步集群失败", "err", err)
		return
	}
	for i := range rows {
		row := &rows[i]
		isReady := row.ImportStatus != nil && *row.ImportStatus == "success"
		if isReady && !s.clusterSyncDue(row.ID) {
			continue
		}
		if err := s.fullSyncCluster(row); err != nil {
			logx.Warn("集群全量同步失败", "cluster", row.ID, "err", err)
			continue
		}
		lastClusterSync.Lock()
		lastClusterSync.at[row.ID] = time.Now()
		lastClusterSync.Unlock()
	}
}

// clusterSyncDue 判断集群是否到了重同步时间。
func (s *Services) clusterSyncDue(clusterID string) bool {
	lastClusterSync.Lock()
	defer lastClusterSync.Unlock()
	last, ok := lastClusterSync.at[clusterID]
	return !ok || time.Since(last) >= clusterSyncIntervalDone
}

// mcpSyncSentinelTime 返回原版的哨兵时刻 new Date(100000L)。
//
// 100000ms = 1970-01-01T00:01:40Z ⇒ 按 Asia/Shanghai 墙钟是 1970-01-01 08:01:40。
func mcpSyncSentinelTime() time.Time {
	return time.Date(1970, 1, 1, 8, 1, 40, 0, time.FixedZone("CST", 8*3600))
}

// mcpDiscoveredResource 是 apiserver 发现出的一个可缓存资源。
type mcpDiscoveredResource struct {
	APIGroup   string
	APIVersion string
	Resource   string
	Kind       string
}

// mcpDiscoverCacheableResources 按 **apiserver 的发现顺序** 列出可缓存资源。
//
// 对齐原 SyncTaskFullSyncCacheKind.doFullSync：
//
//  1. GET /apis ⇒ group 列表（apiserver 按字母序返回）
//  2. 末尾追加 core group（name=""、url=/api/v1）
//  3. 逐 group GET 其 preferredVersion 的资源列表
//  4. 只保留在缓存配置里的资源（shouldCacheApiResource != nocache）
//
// ⇒ 产出顺序 = 原版建任务顺序 ⇒ 任务行的 create_time 顺序一致，
// 诊断接口里 syncTasks 数组的顺序也就一致。
func mcpDiscoverCacheableResources(ctx context.Context, cli *pkgcluster.Client, cfg map[string]string) []mcpDiscoveredResource {
	out := make([]mcpDiscoveredResource, 0, len(cfg))
	raw, err := mcpClusterGet(ctx, cli, "/apis")
	if err != nil {
		return out
	}
	var apis map[string]any
	if err := json.Unmarshal(raw, &apis); err != nil {
		return out
	}
	groupItems, _ := apis["groups"].([]any)
	type apiGroup struct {
		name         string
		groupVersion string
	}
	groups := make([]apiGroup, 0, len(groupItems)+1)
	for _, g := range groupItems {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		name, _ := gm["name"].(string)
		pv, _ := gm["preferredVersion"].(map[string]any)
		gv, _ := pv["groupVersion"].(string)
		if gv == "" {
			continue
		}
		groups = append(groups, apiGroup{name, gv})
	}
	// core group 追加在最后（对齐原 apiGroups.add(v1Group)）
	groups = append(groups, apiGroup{"", "v1"})
	if len(groups) == 0 {
		return out
	}

	// 各 group 的 discovery GET 用有界并发（k3s43 有 42 个 group；串行 RTT 累加是
	// 每次全量同步的主要延迟源）。结果按 /apis 原序 + core 末尾装配，失败跳过
	// 语义与原串行实现一致 ⇒ 任务行创建顺序不变。
	type groupFetchResult struct {
		resources []mcpDiscoveredResource
		failed    bool
	}
	results := make([]groupFetchResult, len(groups))
	workers := min(len(groups), mcpDiscoveryGroupConcurrency)
	jobs := make(chan int, len(groups))
	for i := range groups {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				g := groups[idx]
				url := "/apis/" + g.groupVersion
				if g.name == "" {
					url = "/api/v1"
				}
				body, err := mcpClusterGet(ctx, cli, url)
				if err != nil {
					results[idx] = groupFetchResult{failed: true}
					continue
				}
				var res map[string]any
				if err := json.Unmarshal(body, &res); err != nil {
					results[idx] = groupFetchResult{failed: true}
					continue
				}
				items, _ := res["resources"].([]any)
				discovered := make([]mcpDiscoveredResource, 0, len(items))
				for _, it := range items {
					im, ok := it.(map[string]any)
					if !ok {
						continue
					}
					name, _ := im["name"].(string)
					kind, _ := im["kind"].(string)
					if _, ok := cfg[g.name+"/"+name]; !ok {
						continue // nocache ⇒ 不建任务
					}
					discovered = append(discovered, mcpDiscoveredResource{
						APIGroup:   g.name,
						APIVersion: g.groupVersion,
						Resource:   name,
						Kind:       kind,
					})
				}
				results[idx] = groupFetchResult{resources: discovered}
			}
		}()
	}
	wg.Wait()
	for i := range results {
		if results[i].failed {
			continue
		}
		out = append(out, results[i].resources...)
	}
	return out
}

// mcpDiscoveryGroupConcurrency 是集群全量同步发现阶段并发拉取 API group 的上限
// （与授权目录 discovery 同款思路：有界并发避免 40+ 个 group 串行 RTT 累加）。
const mcpDiscoveryGroupConcurrency = 8

// cachedResourceSyncTypes 是 "apiGroup/resource" → syncType 的只读静态表
// （启动期构建一次；全量同步发现阶段只读消费）。
var cachedResourceSyncTypes = func() map[string]string {
	out := make(map[string]string, len(cachedResourceList))
	for _, cr := range cachedResourceList {
		out[cr.APIGroup+"/"+cr.Resource] = cr.SyncType
	}
	return out
}()

// cachedResourceMap 返回 "apiGroup/resource" → syncType 的缓存配置表（只读）。
func (s *Services) cachedResourceMap() map[string]string {
	return cachedResourceSyncTypes
}

// fullSyncCluster 对单个集群做全量同步：按 apiserver 发现顺序建任务 → 逐种落库。
func (s *Services) fullSyncCluster(row *db.TableCluster) error {
	// worker ctx：关停时能中止在飞的分页拉取（mcpClusterGet 的重试也用它）。
	ctx := s.workerContext()
	cli, err := pkgcluster.BuildClient(row)
	if err != nil {
		return err
	}

	cfg := s.cachedResourceMap()
	discovered := mcpDiscoverCacheableResources(ctx, cli, cfg)
	if len(discovered) == 0 {
		return errors.New("发现集群可缓存资源失败")
	}

	// 对齐原 deleteGeneratedTasksByClusterId：先删掉除 apiSyncTaskManger 外的任务行，
	// 再按**发现顺序**重建 ⇒ create_time 顺序与原版一致。
	_ = s.DB.Where("cluster_id = ? AND k8s_api_version <> ?", row.ID, mcpSyncTaskManagerVersion).
		Delete(&db.TableClusterSyncTask{}).Error

	syncSentinel := mcpSyncSentinelTime()
	discoveredSet := map[string]bool{}
	// ISSUE-155：受限集群（SA 只有部分权限 / 凭据失效 401）在每轮全量同步里会对每个
	// 被拒资源各打两条 WARN（拉取失败 + 全量同步失败）⇒ 43 环境实测一轮 50+ 条 WARN，
	// 把真正的故障淹掉。把 401/403 降级为 Debug，循环结束按集群汇总一条 Info。
	forbiddenCount := 0
	forbiddenStatus := 0
	for _, d := range discovered {
		key := d.APIGroup + "/" + d.Resource
		discoveredSet[key] = true

		// 1) 任务行（每种资源一行）
		//
		// ⚠️ now 必须**每种资源各自取一次**（ISSUE-058）：本循环是「建行 ⇒ 立刻
		// 跑该资源」的串行结构，行上的 full_sync_start/end 就是原版
		// SyncTaskFullSyncBase.lockFullSyncTask 在**该任务开跑时**写的锁时间戳。
		// 早前把 now 提到循环外共享 ⇒ 整批 28 行拿到同一个毫秒级 start，
		// duration 变成「批次开跑 → 该资源跑完」，排在后面的资源 duration 虚高
		//（实测 1200~2200s）⇒ diagnostics 按原版判据（duration>300s）把它们
		// 全部报成 full-sync-slow 虚警（原版同场景 0 条）。
		now := time.Now()
		taskID := mcpSyncTaskID(row.ID, d.APIVersion, d.Resource)
		task := db.TableClusterSyncTask{
			ID:              taskID,
			ClusterID:       row.ID,
			K8sAPIGroup:     d.APIGroup,
			K8sAPIVersion:   d.APIVersion,
			K8sKind:         d.Kind,
			K8sResourceName: d.Resource,
			// 对齐原 SyncTaskFullSyncBase.lockFullSyncTask：起跑即写
			// status=processing、start/end 都置 now（end 在锁任务时就被覆盖成 now）。
			// 枚举字面量是 created/processing/failed/success（不是 syncing）。
			FullSyncStatus:    "processing",
			FullSyncStartTime: &now,
			FullSyncEndTime:   &now,
			// 对齐原 SyncTaskFullSyncBase:79-80：全量同步时把增量同步的起止时间
			// 都写成哨兵 new Date(100000L) ⇒ 1970-01-01T08:01:40+08:00。
			// polling 类资源永远不做增量同步 ⇒ 这两个字段一直是哨兵值。
			IncrementalSyncStartTime: &syncSentinel,
			IncrementalSyncEndTime:   &syncSentinel,
		}
		if err := s.DB.Create(&task).Error; err != nil {
			return fmt.Errorf("创建同步任务失败: %w", err)
		}

		// 2) 拉取并落库（每种资源是**独立**任务：失败不影响其它资源）
		cr := &cluster.CachedResourceConfig{
			ApiGroup: d.APIGroup,
			Resource: d.Resource,
			SyncType: cfg[key],
		}
		// 全量同步在跑的运行态（对齐上游 FullSyncRunRegistry）：集群详情页的
		// progressObjectCount / progressPageCount / progressUpdatedAt 来自它。
		run := fullSyncRuns.register(row.ID, d.Resource)
		count, resourceVersion, err := s.syncResourceItems(ctx, cli, row, task.ID, cr, d.APIVersion, d.Kind, run)
		fullSyncRuns.unregister(run)
		if err != nil {
			// 对齐原 SyncTaskFullSyncBase.run 失败收尾：status=failed、end_time=now
			//（object_count 在锁任务时已归 0 ⇒ 失败行的计数是 0）。
			// 另外原版全量同步**开头先删光**该任务的缓存行
			//（SyncTaskFullSyncResource.doFullSync:96-103 deleteSyncRowsLocked），
			// 失败不补 ⇒ 失败终态是**数据洞**（cache-data-count 归 0）。
			// 复刻成功路径走「upsert + 删未见」避开中空窗，但失败路径必须补删，
			// 两边的失败终态才一致。
			nowEnd := time.Now()
			_ = s.DB.Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
				row.ID, cr.ApiGroup, cr.Resource).Delete(&db.TableClusterSyncData{}).Error
			_ = s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", task.ID).
				Updates(map[string]any{"full_sync_status": "failed", "full_sync_end_time": nowEnd}).Error
			// ⚠️ 对齐原 SyncTaskFullSyncResource:146 updateClusterImportStatus(failed)：
			//    原版这行在 **HttpStatusCodeException** 分支内 ⇒ 只有
			//    「apiserver 返回了错误状态码」才置 failed；
			//    传输类失败（连接超时 / IO 错误 / 熔断 fast-fail / 反序列化失败）
			//    走异常外抛 ⇒ import_status **不动**。
			//    复刻原先对**任何**失败都置 failed ⇒ 链路一抖集群 import_status
			//    变 failed ⇒ 集群被 import_status='success' 的过滤条件挡掉
			//    （selectCluster / searchable-types / cluster-cache 查询）⇒
			//    原版 success、复刻 failed，同一集群两套可见性。
			if isApiserverStatusError(err) {
				_ = s.DB.Model(&db.TableCluster{}).Where("id = ?", row.ID).
					Updates(map[string]any{"import_status": "failed"}).Error
			}
			if st, denied := apiserverDeniedStatus(err); denied {
				forbiddenCount++
				if forbiddenStatus == 0 {
					forbiddenStatus = st
				}
				logx.Debug("资源全量同步被拒绝（RBAC/凭据），本轮跳过", "cluster", row.ID, "resource", d.Resource, "status", st)
			} else {
				logx.Warn("资源全量同步失败", "cluster", row.ID, "resource", d.Resource, "err", err)
			}
			continue
		}

		end := time.Now()
		_ = s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"full_sync_status":   "success",
			"full_sync_end_time": end,
			"object_count":       count,
			// apiserver 的 resourceVersion（对齐原 SyncReport.getK8sResourceVersion）
			"k8s_resource_version": resourceVersion,
		}).Error

		// 对齐原 SyncTaskFullSyncResource:224-231：CRDs 全量同步成功 ⇒ 清菜单缓存
		if cr.ApiGroup == "apiextensions.k8s.io" && cr.Resource == "customresourcedefinitions" {
			evictKubuddyMenuCache()
		}

		// watch 类资源 ⇒ 启动增量同步循环
		//（对齐原版：watch 类型的资源有 incremental_sync_status=processing、
		//  incremental_sync_cycle_count 递增；polling 类型没有。）
		if cr.SyncType == "watch" {
			s.startIncrementalSync(row.ID, task.ID, cr)
		}

		// 3) 该资源的全量同步成功 ⇒ 集群 import_status = success
		//    （对齐原版 SyncTaskFullSyncResource:232 updateClusterImportStatus(success)）
		if err := s.DB.Model(&db.TableCluster{}).Where("id = ?", row.ID).
			Updates(map[string]any{"import_status": "success"}).Error; err != nil {
			return err
		}
	}

	if forbiddenCount > 0 {
		logx.Info("集群部分资源无权同步，本轮已跳过（RBAC/凭据）", "cluster", row.ID,
			"skipped", forbiddenCount, "status", forbiddenStatus)
	}

	// 4) 配置里有、但集群不支持的 kind ⇒ 不建任务。
	//    ⚠️ 缓存数据行**不删**：对齐原 SyncTaskFullSyncCacheKind——它只
	//    deleteGeneratedTasksByClusterId（删任务行），数据行永远不动。
	//    kind 重新被发现后，其 doFullSync「先删后插」/复刻的「删未见」
	//    会顺带清掉旧孤儿行；若永远不回来，孤儿行也保留（与原版一致）。
	//    早前这里连数据行一起删 ⇒ apiserver 发现偶发失败（隧道抖动）时
	//    误删整类缓存 ⇒ cache-data-count 凭空清零，是与原版的真实语义差。
	// 收集「配置里有、但本轮没发现」的任务行，合并为**一条** DELETE
	//（原实现按资源逐条删除 ⇒ 有 N 个不支持/消失的资源就多 N 次往返）。
	staleConds := make([]string, 0)
	staleArgs := make([]any, 0, 1+len(cachedResourceList)*2)
	staleArgs = append(staleArgs, row.ID)
	for _, cr := range cachedResourceList {
		if discoveredSet[cr.APIGroup+"/"+cr.Resource] {
			continue
		}
		staleConds = append(staleConds, "(k8s_resource_name = ? AND k8s_api_group = ?)")
		staleArgs = append(staleArgs, cr.Resource, cr.APIGroup)
	}
	if len(staleConds) > 0 {
		_ = s.DB.Where("cluster_id = ? AND ("+strings.Join(staleConds, " OR ")+")", staleArgs...).
			Delete(&db.TableClusterSyncTask{}).Error
	}

	// 5) 维护 apiSyncTaskManger 伪任务（对齐原版 SyncTaskFullSyncCacheKind）：
	//    它记录「本集群缓存了多少种 kind」，object_count = 其它任务行数。
	return s.refreshSyncTaskManager(row)
}

// refreshSyncTaskManager 更新 apiSyncTaskManger 伪任务（缓存 kind 数量）。
func (s *Services) refreshSyncTaskManager(row *db.TableCluster) error {
	var cnt int64
	if err := s.DB.Model(&db.TableClusterSyncTask{}).
		Where("cluster_id = ? AND k8s_api_version <> ?", row.ID, mcpSyncTaskManagerVersion).
		Count(&cnt).Error; err != nil {
		return err
	}
	now := time.Now()
	task := db.TableClusterSyncTask{
		ID:                       mcpSyncTaskID(row.ID, mcpSyncTaskManagerVersion, ""),
		ClusterID:                row.ID,
		K8sAPIGroup:              mcpSyncTaskManagerVersion,
		K8sAPIVersion:            mcpSyncTaskManagerVersion,
		K8sKind:                  mcpSyncTaskManagerVersion,
		K8sResourceName:          "",
		FullSyncStatus:           "success",
		FullSyncStartTime:        &now,
		FullSyncEndTime:          &now,
		ObjectCount:              cnt,
		IncrementalSyncStartTime: &now,
		IncrementalSyncEndTime:   &now,
	}
	var existing db.TableClusterSyncTask
	if err := s.DB.Where("cluster_id = ? AND k8s_api_version = ? AND k8s_resource_name = ?",
		row.ID, mcpSyncTaskManagerVersion, "").First(&existing).Error; err == nil {
		return s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"full_sync_status":     "success",
			"full_sync_start_time": now,
			"full_sync_end_time":   now,
			"object_count":         cnt,
			// 原版的调度器即便跳过 apiSyncTaskManger 的增量同步，也会打时间戳
			"incremental_sync_start_time": now,
			"incremental_sync_end_time":   now,
		}).Error
	}
	return s.DB.Create(&task).Error
}

// syncPageBuildConcurrency 是全量同步单页内并行构建待写记录的上限。
//
// 单条记录的构建包含两次 JSON 解析（字段 map + 保序内容）与派生列计算，
// 一页最多 500 个对象 ⇒ 页内并行可把这段纯 CPU 工作压到多核上；写库仍
// 按原顺序组装后批量 upsert。
const syncPageBuildConcurrency = 8

// syncPageBuildResult 是页内单条对象的构建结果（parseOk=false 表示 JSON 非法，
// 与原实现一样跳过且仍计入 total/run 计数）。
type syncPageBuildResult struct {
	rec     *db.TableClusterSyncData
	uid     string
	parseOk bool
}

// buildSyncPageRecords 并行（小页串行）构建一页对象的待落库记录。
//
// 输出下标与 items 一一对应；buildSyncDataRecord 及其调用的派生列函数均为
// 纯函数，不访问共享状态 ⇒ 并发安全。结果按原下标返回 ⇒ 调用方顺序消费时
// seenUIDs / pending 去重与批量边界与串行版逐项一致。
func buildSyncPageRecords(items []json.RawMessage, row *db.TableCluster, taskID, resource, apiVersion, kind string) []syncPageBuildResult {
	results := make([]syncPageBuildResult, len(items))
	if len(items) == 0 {
		return results
	}
	buildOne := func(idx int, item json.RawMessage) {
		var obj map[string]any
		if err := json.Unmarshal(item, &obj); err != nil {
			return
		}
		rec, uid := buildSyncDataRecord(item, obj, row, taskID, resource, apiVersion, kind, false)
		results[idx] = syncPageBuildResult{rec: rec, uid: uid, parseOk: true}
	}
	workers := min(len(items), syncPageBuildConcurrency)
	if len(items) < 32 || workers <= 1 {
		for i := range items {
			buildOne(i, items[i])
		}
		return results
	}
	jobs := make(chan int, len(items))
	for i := range items {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				buildOne(idx, items[idx])
			}
		}()
	}
	wg.Wait()
	return results
}

// syncResourceItems 拉取一种资源的所有对象并写入 kb_cluster_sync_data。
//
// 返回写入条数与 apiserver 的 resourceVersion。
func (s *Services) syncResourceItems(ctx context.Context, cli *pkgcluster.Client, row *db.TableCluster, taskID string, cr *cluster.CachedResourceConfig, apiVersion, kind string, run *fullSyncRun) (int64, string, error) {
	resource := cr.Resource
	// ⚠️ 不要「先删后插」：全量同步要跑好几秒（分页拉 apiserver），
	// 先删会让 kb_cluster_sync_data 在这个窗口里**整段为空** ⇒
	// 前端 cluster-cache 页正好抓到空窗就渲染成「无数据」。
	// ⇒ 改成「先 upsert 新对象、拉完再删没见过的旧行」（终态与替换语义一致）。
	seenUIDs := map[string]bool{}

	// 批量落库缓冲：每批最多 syncDataWriteBatchSize 行（同 uid 本批内去重、后者覆盖）。
	var pending []*db.TableClusterSyncData
	pendingIdx := map[string]int{}
	flushPending := func() error {
		if len(pending) == 0 {
			return nil
		}
		if err := s.syncDataWriteBatchByDialect(pending); err != nil {
			return err
		}
		pending = pending[:0]
		pendingIdx = map[string]int{}
		return nil
	}

	path := mcpResourceListPathByVersion(cr.ApiGroup, apiVersion, resource)
	cont := ""
	total := int64(0)
	lastResourceVersion := ""
	pageIndex := int64(0)
	for range clusterSyncMaxPages {
		q := fmt.Sprintf("?limit=%d", clusterSyncPageLimit)
		if cont != "" {
			q += "&continue=" + cont
		}
		raw, err := mcpClusterGet(ctx, cli, path+q)
		if err != nil {
			return total, lastResourceVersion, err
		}
		var list struct {
			Metadata struct {
				Continue        string `json:"continue"`
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return total, lastResourceVersion, fmt.Errorf("解析列表失败: %w", err)
		}
		// 末页的 resourceVersion = 本次全量同步看到的 apiserver 位置
		// （对齐原 SyncReport.getK8sResourceVersion ⇒ 写回任务行 k8s_resource_version）
		if list.Metadata.ResourceVersion != "" {
			lastResourceVersion = list.Metadata.ResourceVersion
		}
		// 一页内的对象先组装成待落库行（单对象解析/派生列计算是纯 CPU，按页内
		// 有界并发构建；结果按原顺序消费以保持 pending 去重/批量语义不变），
		// 再按批 upsert（见 syncDataWriteBatchByDialect）。
		buildResults := buildSyncPageRecords(list.Items, row, taskID, resource, apiVersion, kind)
		for i := range buildResults {
			br := buildResults[i]
			if br.parseOk {
				if br.uid != "" {
					seenUIDs[br.uid] = true
				}
				if br.rec != nil {
					if idx, dup := pendingIdx[br.rec.ID]; dup {
						pending[idx] = br.rec
					} else {
						pendingIdx[br.rec.ID] = len(pending)
						pending = append(pending, br.rec)
					}
					if len(pending) >= syncDataWriteBatchSize {
						if err := flushPending(); err != nil {
							return total, lastResourceVersion, err
						}
					}
				}
			}
			total++
			if run != nil {
				// 对齐上游 run.addProcessed(1) / run.addObjectWritten(1)
				run.addProcessed(1)
				run.addObjectWritten(1)
			}
		}
		if err := flushPending(); err != nil {
			return total, lastResourceVersion, err
		}
		pageIndex++
		if run != nil {
			// 对齐上游 run.progress(passCount, pageIndex)
			run.progress(total, pageIndex)
		}
		cont = list.Metadata.Continue
		if cont == "" {
			break
		}
	}
	// 拉完了 ⇒ 删掉这次没见到的旧对象（集群里已被删除的）
	s.pruneStaleSyncData(row.ID, cr.ApiGroup, resource, seenUIDs)
	return total, lastResourceVersion, nil
}

// pruneStaleSyncData 删除某 (集群, apiGroup, resource) 下本次全量同步没见到的旧行。
//
// 只取 id / k8s_uid：原实现 Find 整行会把全部 MEDIUMTEXT 的 k8s_object_content
// 读回内存里、实际只用这两列。IN 删除按 syncDataDeleteChunkSize 分批。
// 查询/删除失败忽略（与原实现同口径：清理失败不影响本轮同步结果）。
func (s *Services) pruneStaleSyncData(clusterID, apiGroup, resource string, seenUIDs map[string]bool) {
	var stale []db.TableClusterSyncData
	if err := s.DB.Select("id", "k8s_uid").
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
			clusterID, apiGroup, resource).Find(&stale).Error; err != nil {
		return
	}
	staleIDs := make([]string, 0)
	for i := range stale {
		if seenUIDs[stale[i].K8sUID] {
			continue
		}
		staleIDs = append(staleIDs, stale[i].ID)
	}
	for start := 0; start < len(staleIDs); start += syncDataDeleteChunkSize {
		end := min(start+syncDataDeleteChunkSize, len(staleIDs))
		_ = s.DB.Where("id IN ?", staleIDs[start:end]).Delete(&db.TableClusterSyncData{}).Error
	}
}

// saveSyncDataItemObj 用已解析对象落库——增量轮要先取 uid 决定跳过/记 seen，
// 传 obj 入参避免对同一 bytes 二次 Unmarshal（原增量轮每对象解析两遍）。
// item 仅用于 mcpMarshalOrdered 失败时的原始字节回退（与原实现同源）。
// saveSyncDataItemObj 是全量同步（List 路径）的写入入口。
func (s *Services) saveSyncDataItemObj(item json.RawMessage, obj map[string]any, row *db.TableCluster, taskID, resource, apiVersion, kind string) (string, error) {
	return s.saveSyncDataItemWithContent(item, obj, row, taskID, resource, apiVersion, kind, false)
}

// saveSyncDataItemWatch 是增量同步（原版 watch 路径）的写入入口。
//
// ISSUE-170：原版 watch 事件是单对象 JSON（apiVersion、kind 在最前），
// 缓存里的键序因此与全量 List 路径不同。内容重建走 clusterObjectContentWatch。
func (s *Services) saveSyncDataItemWatch(item json.RawMessage, obj map[string]any, row *db.TableCluster, taskID, resource, apiVersion, kind string) (string, error) {
	return s.saveSyncDataItemWithContent(item, obj, row, taskID, resource, apiVersion, kind, true)
}

// buildSyncDataRecord 把一条 List/watch 对象组装成待落库行（纯内存，不访问数据库）。
//
// 返回 uid 供调用方记 seen / 统计；对象缺 metadata.uid 时返回 (nil, "")，
// 与原「静默跳过、不进 seen」语义一致。
func buildSyncDataRecord(item json.RawMessage, obj map[string]any, row *db.TableCluster, taskID, resource, apiVersion, kind string, watch bool) (*db.TableClusterSyncData, string) {
	// apiserver 的 List **item 不含 apiVersion/kind**（只在 List 对象上），
	// 原版用**任务元数据**补齐后再落库。复刻不补的话：
	// ① 缓存行的 k8s_api_group 为空 ⇒ cluster-cache 按 apiGroup 过滤时
	//    apps/networking 等组的资源**全部查不到**；② 内容 JSON 与原版不同形。
	if kind != "" {
		obj["kind"] = kind
	}
	if apiVersion != "" {
		obj["apiVersion"] = apiVersion
	}
	meta, _ := obj["metadata"].(map[string]any)
	if meta == nil {
		return nil, ""
	}
	uid, _ := meta["uid"].(string)
	if uid == "" {
		return nil, ""
	}
	name, _ := meta["name"].(string)
	ns, _ := meta["namespace"].(string)
	rv, _ := meta["resourceVersion"].(string)
	created, _ := meta["creationTimestamp"].(string)

	ownerUIDs := mcpOwnerUIDs(meta)
	// 内容 = 补齐 apiVersion/kind 后的对象（与原版同形）。
	// ISSUE-166：走保序重建（顶层/metadata 按 Java HashMap 桶序、嵌套保留
	// apiserver 原序、不写 null、去掉 metadata.managedFields）。失败时退回
	// 旧的字母序序列化（宁可序不对，也别丢对象）。
	var contentBytes []byte
	var err error
	if watch {
		contentBytes, err = clusterObjectContentWatch(item, kind, apiVersion)
	} else {
		contentBytes, err = clusterObjectContent(item, kind, apiVersion)
	}
	if err != nil {
		contentBytes, err = mcpMarshalOrdered(obj, kind, apiVersion)
		if err != nil {
			contentBytes = item
		}
	}
	content := string(contentBytes)

	rec := db.TableClusterSyncData{
		ID:                       mcpSyncDataID(row.ID, uid),
		ClusterID:                row.ID,
		ClusterSyncTaskID:        taskID,
		K8sUID:                   uid,
		K8sAPIGroup:              mcpAPIGroupOf(apiVersion),
		K8sAPIVersion:            apiVersion,
		K8sKind:                  kind,
		K8sResourceName:          resource,
		K8sNamespace:             mcpPtrIf(ns),
		ClusterIDAndK8sNamespace: mcpScopeColumn(row.ID, ns),
		K8sName:                  name,
		K8sResourceVersion:       mcpPtrIf(rv),
		K8sObjectContent:         mcpPtrIf(content),
	}
	// health_value：所有 kind 都算（对齐原 HealthValueCalculator）
	health := mcpHealthValue(kind, obj)
	rec.HealthValue = &health

	// ownerReferences → owner_uid_1/2/3（最多 3 个，对齐原版）
	if len(ownerUIDs) > 0 {
		rec.K8sOwnerUID1 = mcpPtrIf(ownerUIDs[0])
	}
	if len(ownerUIDs) > 1 {
		rec.K8sOwnerUID2 = mcpPtrIf(ownerUIDs[1])
	}
	if len(ownerUIDs) > 2 {
		rec.K8sOwnerUID3 = mcpPtrIf(ownerUIDs[2])
	}

	// column_1/2/3 + 请求量：只对 events / CRD / pods 有值
	//（对齐原 SyncTaskFullSyncResource.buildDataEntity 的分支）
	switch {
	case rec.K8sAPIGroup == "" && resource == "events":
		// events 覆盖 owner_uid_1/2 为 involvedObject 的 uid / resourceVersion
		rec.K8sOwnerUID1 = mcpPtrIf(mcpStringField(obj, "involvedObject.uid", ""))
		rec.K8sOwnerUID2 = mcpPtrIf(mcpStringField(obj, "involvedObject.resourceVersion", ""))
		rec.Column1 = mcpPtrIf(mcpStringField(obj, "type", ""))
	case rec.K8sAPIGroup == "apiextensions.k8s.io" && resource == "customresourcedefinitions":
		rec.Column1 = mcpPtrIf(mcpStringField(obj, "spec.scope", ""))
		rec.Column2 = mcpPtrIf(mcpStoredVersionsJSON(obj))
	case rec.K8sAPIGroup == "" && resource == "pods":
		rec.Column1 = mcpPtrIf(mcpStringField(obj, "spec.nodeName", ""))
		rec.Column2 = mcpPtrIf(mcpStringField(obj, "status.podIP", ""))
		rec.Column3 = mcpPtrIf(mcpPodStatus(obj))
		if cpu, mem, ok := mcpPodRequest(obj); ok {
			rec.RequestCPUMilli = &cpu
			rec.RequestMemoryByte = &mem
		}
	}

	if created != "" {
		if t, err := time.Parse(time.RFC3339, created); err == nil {
			rec.K8sCreationTimestamp = &t
		}
	}

	// 主键 id = clusterId/uid 且唯一键 (k8s_uid, cluster_id) 保证同一对象幂等；
	// 写入走单条 upsert（不再先 SELECT 整行旧内容回读再 UPDATE）。
	return &rec, uid
}

// saveSyncDataItemWithContent 把已解析对象落库（全量/增量共用的单条写入）。
//
// ISSUE-170（已实测，别再加回「同 rv 沿用」之类的优化）：
//   - 全量同步（List 路径，watch=false）每次都会把对象重写成 **List 形态**
//     （kind、apiVersion 在末尾）——对齐原版周期性全量同步把整批缓存
//     归一成 List 序的行为。
//   - 增量同步（对应原版 watch 事件，watch=true）写 **watch 形态**
//     （apiVersion、kind 在最前）——对齐原版 watch 事件里单对象的字段序。
//     ⇒ 一个对象的键序取决于「最后写它的是哪条路径」，两侧都随时间自然漂移；
//     实测 260 个共有对象里只有最近变更过的少数几个不同（见 ISSUE-170 台账）。
//
// 性能：原实现每次写入前先 SELECT 旧行（整行，含 MEDIUMTEXT 的 k8s_object_content）
// 只为复用旧主键再 UPDATE；主键与唯一键本就保证幂等 ⇒ 改为直接单条 upsert：
// 每对象语句数 2 → 1，且不再把大字段读回来。
func (s *Services) saveSyncDataItemWithContent(item json.RawMessage, obj map[string]any, row *db.TableCluster, taskID, resource, apiVersion, kind string, watch bool) (string, error) {
	rec, uid := buildSyncDataRecord(item, obj, row, taskID, resource, apiVersion, kind, watch)
	if rec == nil {
		return "", nil
	}
	return uid, s.syncDataWriteByDialect(rec)
}

// incrementalSyncInterval 增量同步轮询间隔。
//
// 原版用 watch 长连接；复刻用**周期性 list + 按 resourceVersion 增量比对**
// （语义等价：缓存始终与集群一致，且任务行的
//
//	incremental_sync_status / incremental_sync_cycle_count 与原版同形）。
const incrementalSyncInterval = 15 * time.Second

// runningIncremental 记录已在跑的增量同步（cluster + resource）。
var runningIncremental = struct {
	sync.Mutex
	keys map[string]bool
}{keys: map[string]bool{}}

// runningIncrementalCount 返回在途增量同步循环数。
//
// 对齐原 IncrementalSyncWatchRegistry.size()（上游 DiagnosticsService.java:504
// 用它填诊断快照的 watchesHeld）：上游数的是 K8s watch 长连接数；本仓用
// 「周期性 list + resourceVersion 比对」代替 watch（见 incrementalSyncInterval）
// ⇒ 同一语义下的计数口径就是在跑的增量同步循环数。
func runningIncrementalCount() int {
	runningIncremental.Lock()
	defer runningIncremental.Unlock()
	return len(runningIncremental.keys)
}

// scheduleTemporarySync 对齐原版 SyncTaskScheduler.scheduleTemporarySyncTask：
// 写操作（POST/PUT/PATCH/DELETE）成功后**立即**补一次增量同步，
// 让集群缓存马上反映这次写入，而不是等下一轮轮询。
//
// 原版口径（三条，缺一不可）：
//  1. 只有 **polling** 类缓存资源才触发（watch 类靠长连接实时更新，不需要）；
//  2. 该 (cluster, apiGroup, resource) 必须**已有同步任务行**，没有则不触发；
//  3. 触发的是**一次**增量同步，不是常驻循环。
//
// 异步执行：不能阻塞代理请求（原版跑在独立线程池里）。
// 集群/缓存不可用时静默跳过（不 panic、不影响请求本身）。
func (s *Services) scheduleTemporarySync(clusterID, apiGroup, resource string) {
	if clusterID == "" || resource == "" {
		return
	}
	cr := s.cachedResourceConfig(apiGroup, resource)
	if cr == nil || cr.SyncType != "polling" {
		return
	}
	var task db.TableClusterSyncTask
	if err := s.DB.Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
		clusterID, apiGroup, resource).First(&task).Error; err != nil {
		// 没有同步任务 ⇒ 原版 log.debug("没有同步任务") 后直接返回
		return
	}
	taskID := task.ID
	// async.GoSafe：同步 goroutine 内 panic 不带崩进程
	async.GoSafe(func() {
		s.incrementalSyncOnce(clusterID, taskID, cr)
	})
}

// cachedResourceConfig 按 (apiGroup, resource) 找缓存资源配置（找不到返回 nil）。
//
// 对齐原版 SystemConfig.clusteSyncCacheResourceConfigByName。
func (s *Services) cachedResourceConfig(apiGroup, resource string) *cluster.CachedResourceConfig {
	return cachedResourceByKey[apiGroup+"/"+resource]
}

// startIncrementalSync 启动某集群某资源的增量同步循环（幂等）。
func (s *Services) startIncrementalSync(clusterID, taskID string, cr *cluster.CachedResourceConfig) {
	key := clusterID + "/" + cr.Resource
	runningIncremental.Lock()
	if runningIncremental.keys[key] {
		runningIncremental.Unlock()
		return
	}
	runningIncremental.keys[key] = true
	runningIncremental.Unlock()

	// 登记到 workerWG/workerCtx（goWorker）而不是裸 async.GoSafe：
	//
	//   · 关停：此前这条常驻循环不在 workerWG 里 ⇒ StopWorkers 返回后它仍在
	//     list/upsert/删除 kb_cluster_sync_data，与「先停 worker → 释放租约 →
	//     关 HTTP」的次序声明不符；
	//   · 多实例：此前**没有 leader 门控**（其余 5 个 worker 都有）⇒ 失主实例
	//     继续每 15s 对同一 (cluster, resource) 做「list → upsert → 删除消失项」，
	//     与新 leader 并发双写，一方刚写的对象可能被另一方当消失项删掉。
	//
	// 集群被删除时 goroutine 自行退出并摘除 key（原为 keys 只增不删的空转泄漏）。
	started := s.goWorker(func(ctx context.Context) {
		ticker := time.NewTicker(incrementalSyncInterval)
		defer func() {
			ticker.Stop()
			runningIncremental.Lock()
			delete(runningIncremental.keys, key)
			runningIncremental.Unlock()
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			// 只有调度 leader 才推进增量（健康检查 / 全量同步 / 清理等其它 worker 同款）。
			if !s.isLeader() {
				continue
			}
			var exists int64
			if err := s.DB.Model(&db.TableCluster{}).Where("id = ?", clusterID).Count(&exists).Error; err != nil || exists == 0 {
				// 集群行不存在 ⇒ 集群已删除 ⇒ 退出本轮（defer 摘除 key）
				return
			}
			s.incrementalSyncOnce(clusterID, taskID, cr)
		}
	})
	if !started {
		// 关停中：goWorker 拒绝登记 ⇒ 必须撤回上面的 key，否则该集群的增量
		// 同步在本进程内永久被判定为「已在跑」。
		runningIncremental.Lock()
		delete(runningIncremental.keys, key)
		runningIncremental.Unlock()
	}
}

// incrementalListItemMeta 是增量同步只需要从 list item 里读的元数据（轻量解码）。
//
// 为什么单独定义：常态（rv 未变）下对象内容不需要重建，用全量
// map[string]any 解码每个对象是 15s 轮询里最大的 CPU/分配浪费。
type incrementalListItemMeta struct {
	Metadata struct {
		Name            string `json:"name"`
		Namespace       string `json:"namespace"`
		UID             string `json:"uid"`
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
}

// incrementalSyncOnce 跑一轮增量同步：list → upsert 变化项 → 删除消失项 → 计数 +1。
func (s *Services) incrementalSyncOnce(clusterID, taskID string, cr *cluster.CachedResourceConfig) {
	// worker ctx：关停时能中止在飞的分页拉取，避免 incremental_sync_status
	// 永久停在 processing。
	ctx := s.workerContext()
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return
	}
	cli, err := pkgcluster.BuildClient(&row)
	if err != nil {
		return
	}
	// apiVersion / kind 以**任务行**为准（来自 apiserver 发现结果）
	apiVersion, kind := mcpResourceAPIVersionKind(cr.ApiGroup, cr.Resource)
	var taskRow db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", taskID).First(&taskRow).Error; err == nil {
		if taskRow.K8sAPIVersion != "" {
			apiVersion = taskRow.K8sAPIVersion
		}
		if taskRow.K8sKind != "" {
			kind = taskRow.K8sKind
		}
	}
	path := mcpResourceListPathByVersion(cr.ApiGroup, apiVersion, cr.Resource)
	// rv 快照（写放大消除）：一次查询取本资源现存行的轻量列（id/uid/rv/ns/kind/name，
	// 不含 MEDIUMTEXT 的 k8s_object_content）。同时复用为本轮「消失对象」判定与
	// DELETED 广播所需的行信息 ⇒ 每 15s 一轮只扫一次 kb_cluster_sync_data
	//（原先后两次全量扫描：先 uid+rv，列表返回后再 id+uid+ns+kind+name）。
	// rv 相等 ⇒ 对象字节未变 ⇒ 全部派生列由同一输入经同一代码生成必然同值
	// ⇒ 跳过逐对象写入；5min 全量同步仍全量重写，派生逻辑升级的过期窗口 ≤5min。
	// 快照查询失败 ⇒ 空表 ⇒ 全部按变更写（= 原行为），消失对象判定退回列表后查询。
	snapCols := []string{"id", "k8s_uid", "k8s_resource_version", "k8s_namespace", "k8s_kind", "k8s_name"}
	var snapRows []db.TableClusterSyncData
	snapErr := s.DB.Model(&db.TableClusterSyncData{}).
		Select(snapCols).
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?",
			clusterID, cr.ApiGroup, cr.Resource).
		Find(&snapRows).Error
	existingRV := make(map[string]string, len(snapRows))
	for i := range snapRows {
		if snapRows[i].K8sResourceVersion != nil {
			existingRV[snapRows[i].K8sUID] = *snapRows[i].K8sResourceVersion
		}
	}
	// 必须翻完全部页再删旧对象：早前单发 ?limit=500 不跟 continue ⇒
	// 超过一页的资源会把第二页起的对象全当「消失」删掉（大集群必炸）。
	seen := map[string]bool{}
	lastResourceVersion := ""
	cont := ""
	gotPage := false
	for range clusterSyncMaxPages {
		q := fmt.Sprintf("?limit=%d", clusterSyncPageLimit)
		if cont != "" {
			q += "&continue=" + cont
		}
		raw, err := mcpClusterGet(ctx, cli, path+q)
		if err != nil {
			if !gotPage {
				return
			}
			break
		}
		var list struct {
			Metadata struct {
				Continue        string `json:"continue"`
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			if !gotPage {
				return
			}
			break
		}
		gotPage = true
		if list.Metadata.ResourceVersion != "" {
			lastResourceVersion = list.Metadata.ResourceVersion
		}
		for _, item := range list.Items {
			// 常态（rv 未变）占绝大多数：只按轻量元数据结构解码 metadata，
			// 不再把整个对象解码成 map[string]any（原实现对每个对象全量建树 ⇒
			// 大集群 15s 一轮的大量分配/GC）。变化项才做完整的 map 解码。
			var meta incrementalListItemMeta
			if err := json.Unmarshal(item, &meta); err != nil {
				continue
			}
			uid := meta.Metadata.UID
			if uid == "" {
				continue
			}
			seen[uid] = true
			// rv 相等且非空 ⇒ 行内容与现写入结果逐列相同，跳过写入
			//（rv 为空的退化情形不跳，保持原「每次都写」行为）。
			if rv := meta.Metadata.ResourceVersion; rv != "" {
				if prev, ok := existingRV[uid]; ok && prev == rv {
					continue
				}
			}
			var obj map[string]any
			if err := json.Unmarshal(item, &obj); err != nil {
				continue
			}
			// M7：变更对象广播 MCP 资源变更（对齐原版
			// SyncTaskIncrementalSyncResource:541-547 的 uri 构造：
			// k8s://<clusterName>/<namespace>/<Kind>/<name>）。
			// 类型按 rv 快照推断 ADDED/MODIFIED——轮询架构没有 watch 事件流，
			// 这是单进程近似（原版从 watch 事件取类型），有意偏离记档。
			ns := meta.Metadata.Namespace
			name := meta.Metadata.Name
			evType := "MODIFIED"
			if _, ok := existingRV[uid]; !ok {
				evType = "ADDED"
			}
			McpBroadcastResourceChange("k8s://"+row.Name+"/"+ns+"/"+kind+"/"+name, evType, item)

			// 传已解析 obj：save 内不再二次 Unmarshal（原每对象解析两遍）
			_, _ = s.saveSyncDataItemWatch(item, obj, &row, taskID, cr.Resource, apiVersion, kind)
		}
		cont = list.Metadata.Continue
		if cont == "" {
			break
		}
	}
	if !gotPage {
		return
	}

	// 消失的对象 ⇒ 删除缓存行（对齐 watch 的 DELETED 事件）
	// 默认复用列表前的轻量快照 snapRows（只扫一次表）；快照查询失败时退回
	// 列表后补查同一组轻量列（保持「快照失败仍能清理消失对象」的原有韧性）。
	// 只有确实有对象消失时，才按消失行的 id 分批回读 k8s_object_content 用于
	// DELETED 广播（不读 MEDIUMTEXT 常态路径）。删除合并为分批 IN。
	old := snapRows
	oldErr := snapErr
	if snapErr != nil {
		old = nil
		oldErr = s.DB.Select(snapCols).
			Where("cluster_id = ? AND k8s_resource_name = ? AND k8s_api_group = ?",
				clusterID, cr.Resource, cr.ApiGroup).Find(&old).Error
	}
	if oldErr == nil {
		deletedIDs := make([]string, 0)
		deletedRows := make([]int, 0)
		for i := range old {
			if seen[old[i].K8sUID] {
				continue
			}
			deletedIDs = append(deletedIDs, old[i].ID)
			deletedRows = append(deletedRows, i)
		}
		deletedContent := map[string]json.RawMessage{}
		for start := 0; start < len(deletedIDs); start += syncDataDeleteChunkSize {
			end := min(start+syncDataDeleteChunkSize, len(deletedIDs))
			var chunk []db.TableClusterSyncData
			if err := s.DB.Model(&db.TableClusterSyncData{}).
				Select("id", "k8s_object_content").
				Where("id IN ?", deletedIDs[start:end]).Find(&chunk).Error; err != nil {
				continue
			}
			for i := range chunk {
				if chunk[i].K8sObjectContent != nil {
					deletedContent[chunk[i].ID] = json.RawMessage(*chunk[i].K8sObjectContent)
				}
			}
		}
		for _, i := range deletedRows {
			// M7：消失对象按原版 watch DELETED 广播（ns/kind 取行内字段，
			// object 用行内缓存的最后对象字节；非法 JSON 由广播侧丢 object）。
			ns := ""
			if old[i].K8sNamespace != nil {
				ns = *old[i].K8sNamespace
			}
			McpBroadcastResourceChange(
				"k8s://"+row.Name+"/"+ns+"/"+old[i].K8sKind+"/"+old[i].K8sName,
				"DELETED", deletedContent[old[i].ID])
		}
		for start := 0; start < len(deletedIDs); start += syncDataDeleteChunkSize {
			end := min(start+syncDataDeleteChunkSize, len(deletedIDs))
			_ = s.DB.Where("id IN ?", deletedIDs[start:end]).Delete(&db.TableClusterSyncData{}).Error
		}
	}

	now := time.Now()
	_ = s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", taskID).Updates(map[string]any{
		// apiserver 当前位置（对齐原 watch 事件里的 resourceVersion）
		"k8s_resource_version":         lastResourceVersion,
		"incremental_sync_status":      "processing",
		"incremental_sync_start_time":  now,
		"incremental_sync_end_time":    now,
		"incremental_sync_cycle_count": gorm.Expr("incremental_sync_cycle_count + 1"),
		"object_count":                 len(seen),
	}).Error
}

// mcpClusterGet 通过集群客户端发一个 GET（返回原始响应体）。
//
// 韧性（对齐原版重试语义）：传输层失败重试 2 次（指数退避 2s/4s）——
// 隧道瞬断时单页仍能完成，避免整轮作废；HTTP >=400 不重试（RV 过期类
// 在复刻架构下不存在——增量本身就是周期全量重列）。
func mcpClusterGet(ctx context.Context, cli *pkgcluster.Client, path string) ([]byte, error) {
	// 退避节奏与原手写循环逐拍一致：3 次尝试、第 1/2 次失败后各退 2s/4s
	//（Exponential: Delay*2^(i-1)）、第 3 次失败不退避直接返回最后一次错误。
	//
	// ⚠️ 必须用调用方 ctx（P1，2026-12-07 审计）：此前硬编码
	// context.Background() ⇒ 关停时 workerCancel 穿不透，卡住的集群让该轮
	// 永久挂住、incremental_sync_status 永久停在 processing。
	if ctx == nil {
		ctx = context.Background()
	}
	body, err := retry.DoValue(ctx, retry.Config{
		Attempts:    3,
		Delay:       2 * time.Second,
		Exponential: true,
		Retryable:   func(err error) bool { var nr noRetryError; return !errors.As(err, &nr) },
	}, func(_ int) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cli.Host+path, nil)
		if err != nil {
			return nil, noRetryError{err}
		}
		req.Header.Set("Accept", "application/json")
		if cli.BearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+cli.BearerToken)
		}
		resp, err := cli.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		body, rerr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if resp.StatusCode >= 400 {
			// HTTP 错误不重试（410 RV 过期在复刻的重列架构下不会出现）
			return nil, noRetryError{&apiserverStatusError{
				status: resp.StatusCode,
				path:   path,
				body:   truncate(string(body), 200),
			}}
		}
		return body, nil
	})
	if err != nil {
		// 重试已耗尽（或不可重试的 4xx）⇒ 记一条，便于定位「某个集群同步卡住/失败」。
		// 调用方各有自己的状态机，此前这些失败在服务端日志里完全不可见。
		// 401/403 是权限/凭据事实（受限集群每轮都会撞），降级 Debug，由 fullSyncCluster
		// 在循环结束时汇总一条 Info（ISSUE-155）；其它失败仍记 WARN。
		if _, denied := apiserverDeniedStatus(err); denied {
			logx.Debug("集群同步拉取被拒绝（RBAC/凭据）", "host", cli.Host, "path", path, "err", err)
		} else {
			logx.Warn("集群同步拉取失败", "host", cli.Host, "path", path, "err", err)
		}
	}
	return body, err
}

// apiserverStatusError 表示 **apiserver 返回了错误状态码（>=400）**。
//
// ⚠️ 必须与「传输类失败」（连接失败 / 读超时 / 熔断 fast-fail / 反序列化失败）
// 严格区分 —— 原版只在 HttpStatusCodeException 分支里把集群 import_status
// 置 failed（SyncTaskFullSyncResource:146）；传输类失败走异常外抛，
// import_status **不动**（实测：同一集群原版 import_status=success、复刻=failed
// ⇒ 集群被 selectCluster/searchable-types 的 import_status='success' 过滤掉）。
type apiserverStatusError struct {
	status int
	path   string
	body   string
}

func (e *apiserverStatusError) Error() string {
	return fmt.Sprintf("apiserver %s: %d %s", e.path, e.status, e.body)
}

// isApiserverStatusError 判定错误是否为「apiserver 返回了错误状态码」。
func isApiserverStatusError(err error) bool {
	var se *apiserverStatusError
	return errors.As(err, &se)
}

// apiserverDeniedStatus 判定错误是否为「apiserver 拒绝访问」（401/403）。
//
// 受限 SA 的 RBAC 拒绝与失效凭据会反复命中，属可预期的权限事实而不是链路故障；
// 调用方据此把日志从 WARN 降级并汇总（ISSUE-155），业务状态机口径不变。
func apiserverDeniedStatus(err error) (status int, denied bool) {
	var se *apiserverStatusError
	if !errors.As(err, &se) {
		return 0, false
	}
	if se.status == 401 || se.status == 403 {
		return se.status, true
	}
	return se.status, false
}

// noRetryError 标记「不可重试」错误（请求构造失败 / HTTP >=400）：Retryable 据此
// 短路立即返回，Error() 逐字委托内层错误——对外错误串与原手写循环逐字节一致。
type noRetryError struct{ error }

// Unwrap 让 errors.As 能穿透到内层错误（否则 apiserverStatusError 判不出来）。
func (e noRetryError) Unwrap() error { return e.error }

// mcpResourceListPath (apiGroup, resource) → apiserver 列表路径。
//
// ⚠️ 必须带 apiGroup：同名资源在不同 group 下路径不同
// （如 mutatingwebhookconfigurations 在 admissionregistration.k8s.io 组）。
func mcpResourceListPath(apiGroup, resource string) string {
	switch apiGroup {
	case "":
		return "/api/v1/" + resource
	case "apps":
		return "/apis/apps/v1/" + resource
	case "batch":
		return "/apis/batch/v1/" + resource
	case "rbac.authorization.k8s.io":
		return "/apis/rbac.authorization.k8s.io/v1/" + resource
	case "networking.k8s.io":
		return "/apis/networking.k8s.io/v1/" + resource
	case "storage.k8s.io":
		return "/apis/storage.k8s.io/v1/" + resource
	case "autoscaling":
		return "/apis/autoscaling/v2/" + resource
	case "apiextensions.k8s.io":
		return "/apis/apiextensions.k8s.io/v1/" + resource
	case "discovery.k8s.io":
		return "/apis/discovery.k8s.io/v1/" + resource
	case "policy":
		return "/apis/policy/v1/" + resource
	case "scheduling.k8s.io":
		return "/apis/scheduling.k8s.io/v1/" + resource
	case "coordination.k8s.io":
		return "/apis/coordination.k8s.io/v1/" + resource
	case "admissionregistration.k8s.io":
		return "/apis/admissionregistration.k8s.io/v1/" + resource
	case "resource.k8s.io":
		return "/apis/resource.k8s.io/v1/" + resource
	case "flowcontrol.apiserver.k8s.io":
		return "/apis/flowcontrol.apiserver.k8s.io/v1/" + resource
	case "certificates.k8s.io":
		return "/apis/certificates.k8s.io/v1/" + resource
	case "authentication.k8s.io":
		return "/apis/authentication.k8s.io/v1/" + resource
	case "authorization.k8s.io":
		return "/apis/authorization.k8s.io/v1/" + resource
	case "events.k8s.io":
		return "/apis/events.k8s.io/v1/" + resource
	case "node.k8s.io":
		return "/apis/node.k8s.io/v1/" + resource
	case "snapshot.storage.k8s.io":
		return "/apis/snapshot.storage.k8s.io/v1/" + resource
	}
	return "/api/v1/" + resource
}

// mcpResourceListPathByVersion 用**实际 apiVersion** 拼列表路径。
//
// 优先于 mcpResourceListPath 的硬编码表：apiserver 的 preferredVersion 才是准的。
func mcpResourceListPathByVersion(apiGroup, apiVersion, resource string) string {
	if apiGroup == "" {
		return "/api/v1/" + resource
	}
	if apiVersion == "" {
		return mcpResourceListPath(apiGroup, resource)
	}
	return "/apis/" + apiVersion + "/" + resource
}

// mcpResourceKindMap 资源 → 标准 K8s Kind（**首字母大写**）。
//
// ⚠️ 不能用「去尾 s」推导：原版写的是标准 Kind（ConfigMap / Pod / Deployment …），
// 去尾 s 会得到 configmap / pod / deployment ⇒ 与原版逐字不一致。
var mcpResourceKindMap = map[string]string{
	"pods": "Pod", "namespaces": "Namespace", "events": "Event", "services": "Service",
	"endpoints": "Endpoints", "configmaps": "ConfigMap", "secrets": "Secret",
	"persistentvolumes": "PersistentVolume", "persistentvolumeclaims": "PersistentVolumeClaim",
	"serviceaccounts": "ServiceAccount", "limitranges": "LimitRange",
	"resourcequotas": "ResourceQuota", "replicationcontrollers": "ReplicationController",
	"deployments": "Deployment", "statefulsets": "StatefulSet", "daemonsets": "DaemonSet",
	"replicasets": "ReplicaSet", "jobs": "Job", "cronjobs": "CronJob",
	"roles": "Role", "rolebindings": "RoleBinding", "clusterroles": "ClusterRole",
	"clusterrolebindings": "ClusterRoleBinding", "ingresses": "Ingress",
	"networkpolicies": "NetworkPolicy", "storageclasses": "StorageClass",
	"horizontalpodautoscalers":  "HorizontalPodAutoscaler",
	"customresourcedefinitions": "CustomResourceDefinition",
	"endpointslices":            "EndpointSlice", "mutatingwebhookconfigurations": "MutatingWebhookConfiguration",
	"validatingwebhookconfigurations":   "ValidatingWebhookConfiguration",
	"validatingadmissionpolicies":       "ValidatingAdmissionPolicy",
	"validatingadmissionpolicybindings": "ValidatingAdmissionPolicyBinding",
	"flowschemas":                       "FlowSchema", "prioritylevelconfigurations": "PriorityLevelConfiguration",
	"runtimeclasses": "RuntimeClass", "resourceclaims": "ResourceClaim",
	"resourceclaimtemplates": "ResourceClaimTemplate", "resourceslices": "ResourceSlice",
	"poddisruptionbudgets": "PodDisruptionBudget", "priorityclasses": "PriorityClass",
	"leases": "Lease", "podtemplates": "PodTemplate",
	"controllerrevisions": "ControllerRevision",
}

// mcpResourceAPIVersionKind 资源 → (apiVersion, kind)。
func mcpResourceAPIVersionKind(apiGroup, resource string) (string, string) {
	kind := mcpResourceKindMap[resource]
	if kind == "" {
		kind = strings.TrimSuffix(resource, "s")
	}
	switch apiGroup {
	case "":
		return "v1", kind
	case "apps":
		return "apps/v1", kind
	case "batch":
		return "batch/v1", kind
	case "rbac.authorization.k8s.io":
		return "rbac.authorization.k8s.io/v1", kind
	case "networking.k8s.io":
		return "networking.k8s.io/v1", kind
	case "storage.k8s.io":
		return "storage.k8s.io/v1", kind
	case "autoscaling":
		return "autoscaling/v2", kind
	case "apiextensions.k8s.io":
		return "apiextensions.k8s.io/v1", kind
	case "discovery.k8s.io":
		return "discovery.k8s.io/v1", kind
	case "policy":
		return "policy/v1", kind
	case "scheduling.k8s.io":
		return "scheduling.k8s.io/v1", kind
	case "coordination.k8s.io":
		return "coordination.k8s.io/v1", kind
	}
	return apiGroup + "/v1", kind
}

// mcpAPIGroupOf 从 apiVersion 取 group。
func mcpAPIGroupOf(apiVersion string) string {
	if i := strings.Index(apiVersion, "/"); i > 0 {
		return apiVersion[:i]
	}
	return ""
}

// mcpOwnerUIDs 取 ownerReferences 里的 uid（最多 3 个，对齐原版 owner_uid_1..3）。
func mcpOwnerUIDs(meta map[string]any) []string {
	out := make([]string, 0, 3)
	refs, _ := meta["ownerReferences"].([]any)
	for _, r := range refs {
		if len(out) >= 3 {
			break
		}
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		if uid, _ := rm["uid"].(string); uid != "" {
			out = append(out, uid)
		}
	}
	return out
}

// mcpSyncTaskID 生成同步任务 id（对齐原版格式）。
//
// 原版：<clusterId>_<apiVersion>_<resourceName>（apiVersion 里的 '/' 原样保留，
// 例如 9zpreu01jqww_apps/v1_daemonsets）；apiSyncTaskManger 伪任务直接用 clusterId。
func mcpSyncTaskID(clusterID, apiVersion, resource string) string {
	if apiVersion == mcpSyncTaskManagerVersion {
		return clusterID
	}
	return fmt.Sprintf("%s_%s_%s", clusterID, apiVersion, resource)
}

// mcpSyncDataID 生成缓存数据行 id（按 k8s uid 派生，稳定可重放）。
// mcpSyncDataID 生成缓存行主键。
//
// 对齐原 SyncTaskFullSyncResource.buildDataEntity：
//
//	dataEntity.setId(task.getClusterId() + "/" + meta.getUid())
//
// ⇒ **clusterId/uid**，不是 "sync-<uid>"（原版的集群详情/缓存列表都按这个 id 展示）。
func mcpSyncDataID(clusterID, k8sUID string) string {
	return clusterID + "/" + k8sUID
}

// mcpScopeColumn 生成 cluster_id_and_k8s_namespace（作用域索引列）的写入值。
//
// 对齐原版（真相源，两处写法相同）：
//
//	SyncTaskFullSyncResource.buildDataEntity:1050-1052
//	SyncTaskIncrementalSyncResource:1012-1014
//		dataEntity.setClusterIdAndK8sNamespace(task.getClusterId() + "/" + meta.getNamespace());
//		if (meta.getNamespace() == null) {
//			dataEntity.setClusterIdAndK8sNamespace(task.getClusterId());
//		}
//
// ⇒ 命名空间为空 ⇒ 写**裸 clusterId**；命名空间非空 ⇒ 写 "clusterId/namespace"。
//
// 「空」的判定口径（nil 与空串同义）：
//
//	· 原版判的是 Java null：K8sMetadata.namespace 是普通 String 字段，metadata 里
//	  没有 namespace 键时 Jackson 留 null，而 K8s **集群级资源**
//	  （nodes/namespaces/persistentvolumes…）本来就不带该键 ⇒ null。
//	· 复刻端 ns 是 meta["namespace"] 的类型断言结果（普通 string，非 *string）：
//	  键不存在或为 JSON null 时都落成 "" ⇒ 与原版 null 同义；同一行的
//	  K8sNamespace: mcpPtrIf(ns) 也是按 "" ⇒ NULL 落的（口径已对齐）。
//	· 原版若真拿到**显式空串** namespace，会走第一个分支写成 "clusterId/"——
//	  而 "clusterId/" 同样匹配不上原版自己的集群级 scope 查询（原版用裸 clusterId）
//	  ⇒ 那行在原版也是取不到的；而 apiserver 实际不会下发 "namespace": ""
//	  （集群级资源省略该键，命名空间级资源 namespace 必非空）⇒ 该分支不可达。
//	  故复刻端把 "" 当作集群级（写裸 clusterId），与原版**实际可达**的行为一致。
//
// ⚠️ 该列是**查询侧的 IN 过滤键**：原版对集群级资源用
// `in("d.cluster_id_and_k8s_namespace", queryScopes)`（ClusterCacheService.java:443、
// ClusterCacheSearchService.java:339），而集群级 scope 的值就是**裸 clusterId**
// ⇒ 写入口径若写成 "clusterId/"，与查询值永远匹配不上，集群级资源缓存查不到。
func mcpScopeColumn(clusterID, ns string) string {
	if ns == "" {
		return clusterID
	}
	return clusterID + "/" + ns
}

// mcpMarshalOrdered 把对象序列化成 JSON，kind / apiVersion 放在最前（对齐原版 Jackson 序）。
func mcpMarshalOrdered(obj map[string]any, kind, apiVersion string) ([]byte, error) {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		if k == "kind" || k == "apiVersion" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	write := func(k string, v any) error {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		kb, err := json.Marshal(k)
		if err != nil {
			return err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Write(vb)
		return nil
	}
	if kind != "" {
		if err := write("kind", kind); err != nil {
			return nil, err
		}
	}
	if apiVersion != "" {
		if err := write("apiVersion", apiVersion); err != nil {
			return nil, err
		}
	}
	for _, k := range keys {
		if err := write(k, obj[k]); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// mcpPtrIf 空串返回 nil，否则返回指针。
func mcpPtrIf(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
