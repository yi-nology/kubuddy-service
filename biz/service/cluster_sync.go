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
	// syncClusterTimeout 单集群整轮全量同步的上界（#84：一个挂死集群不能永久冻结同步）。
	syncClusterTimeout = 10 * time.Minute
	// syncClusterConcurrency 全量同步的集群级并发上限（#84：单集群阻塞不拖死其它集群）。
	syncClusterConcurrency = 4
)

// StartClusterSyncWorker 启动集群缓存同步 worker。
func (s *Services) StartClusterSyncWorker() {
	if s.redisProbe != nil {
		s.goWorker(s.listenTemporarySync)
	}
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

// lastClusterSync 记录每个集群上次全量同步的尝试时间与连续失败次数（进程内）。
//
// #92：失败也必须记录尝试时间并按失败次数退避，否则就绪集群只要有一个资源
// 持续失败就会每 20s 全量重列全部资源（相对 5 分钟周期放大 15 倍）。
var lastClusterSync = struct {
	sync.Mutex
	at       map[string]time.Time
	failures map[string]int
}{at: map[string]time.Time{}, failures: map[string]int{}}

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
	// 每集群独立 goroutine（有界并发）：一个集群挂死不会阻塞其它集群的同步。
	var wg sync.WaitGroup
	sem := make(chan struct{}, syncClusterConcurrency)
	for i := range rows {
		if s.checkSync(s.workerContext()) != nil {
			break
		}
		row := rows[i]
		isReady := row.ImportStatus != nil && *row.ImportStatus == "success"
		// #92：就绪集群按 5 分钟周期（失败后按退避，至少 5 分钟）；导入未完成的
		// 集群无失败时每轮都跑（尽快推进到 success），失败后同样按退避重试。
		if (isReady || s.clusterSyncFailing(row.ID)) && !s.clusterSyncDue(row.ID, isReady) {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(row db.TableCluster) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := s.fullSyncCluster(&row); err != nil {
				logx.Warn("集群全量同步失败", "cluster", row.ID, "err", err)
				s.recordClusterSync(row.ID, err)
				return
			}
			s.recordClusterSync(row.ID, nil)
		}(row)
	}
	wg.Wait()
}

// clusterSyncDue 判断集群是否到了重同步时间（#92）。
//
//   - 连续失败 0 次：就绪集群按 clusterSyncIntervalDone（5 分钟）节拍；
//   - 连续失败 N 次：按 ConfigClusterSync 的 fsyncDelayFailedTaskInMinutes /
//     fsyncMaxDelayFailedTaskInMinutes 线性退避（默认 min(30, 1×N) 分钟）；
//     就绪集群再取不小于 5 分钟（不因退避比正常节拍更频繁地全量重列）。
func (s *Services) clusterSyncDue(clusterID string, ready bool) bool {
	lastClusterSync.Lock()
	last, ok := lastClusterSync.at[clusterID]
	failures := lastClusterSync.failures[clusterID]
	lastClusterSync.Unlock()
	if !ok {
		return true
	}
	wait := clusterSyncIntervalDone
	if failures > 0 {
		wait = s.clusterSyncFailureBackoff(failures)
		if ready && wait < clusterSyncIntervalDone {
			wait = clusterSyncIntervalDone
		}
	}
	return time.Since(last) >= wait
}

// clusterSyncFailing 报告集群上次全量同步是否失败（导入中集群据此启用失败退避）。
func (s *Services) clusterSyncFailing(clusterID string) bool {
	lastClusterSync.Lock()
	defer lastClusterSync.Unlock()
	return lastClusterSync.failures[clusterID] > 0
}

// recordClusterSync 记录一次全量同步尝试（成功清零连续失败计数；失败累加）。
func (s *Services) recordClusterSync(clusterID string, err error) {
	lastClusterSync.Lock()
	lastClusterSync.at[clusterID] = time.Now()
	if err != nil {
		lastClusterSync.failures[clusterID]++
	} else {
		delete(lastClusterSync.failures, clusterID)
	}
	lastClusterSync.Unlock()
}

// clusterSyncFailureBackoff 按 ConfigClusterSync 线性退避：min(maxDelay, base×failures) 分钟。
func (s *Services) clusterSyncFailureBackoff(failures int) time.Duration {
	if failures < 1 {
		failures = 1
	}
	base, maxDelay := s.Conf.ClusterSyncFailedBackoffMinutes()
	minutes := min(max(base*failures, base), maxDelay)
	return time.Duration(minutes) * time.Minute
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
	items, _ := discoverSyncResources(ctx, cli, cfg)
	return items
}

func discoverSyncResources(ctx context.Context, cli *pkgcluster.Client, cfg map[string]string) ([]mcpDiscoveredResource, bool) {
	out := make([]mcpDiscoveredResource, 0, len(cfg))
	raw, err := mcpClusterGet(ctx, cli, "/apis")
	if err != nil {
		return out, false
	}
	var apis map[string]any
	if err := json.Unmarshal(raw, &apis); err != nil {
		return out, false
	}
	groupItems, complete := apis["groups"].([]any)
	type apiGroup struct {
		name         string
		groupVersion string
	}
	groups := make([]apiGroup, 0, len(groupItems)+1)
	for _, g := range groupItems {
		gm, ok := g.(map[string]any)
		if !ok {
			complete = false
			continue
		}
		name, _ := gm["name"].(string)
		pv, _ := gm["preferredVersion"].(map[string]any)
		gv, _ := pv["groupVersion"].(string)
		if name == "" || gv == "" {
			complete = false
			continue
		}
		groups = append(groups, apiGroup{name, gv})
	}
	// core group 追加在最后（对齐原 apiGroups.add(v1Group)）
	groups = append(groups, apiGroup{"", "v1"})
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
				items, ok := res["resources"].([]any)
				if !ok {
					results[idx].failed = true
					continue
				}
				discovered := make([]mcpDiscoveredResource, 0, len(items))
				for _, it := range items {
					im, ok := it.(map[string]any)
					if !ok {
						results[idx].failed = true
						continue
					}
					name, _ := im["name"].(string)
					kind, _ := im["kind"].(string)
					if name == "" || kind == "" {
						results[idx].failed = true
						continue
					}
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
				results[idx].resources = discovered
			}
		}()
	}
	wg.Wait()
	for i := range results {
		if results[i].failed {
			complete = false
		}
		out = append(out, results[i].resources...)
	}
	return out, complete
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
	ctx, cancel := context.WithTimeout(s.workerContext(), syncClusterTimeout)
	defer cancel()
	// #96：把集群当前同步代次绑到 ctx —— 重启全量同步（scope=all / restartSync）
	// 推进代次后，后续任何 checkSync 立即返回 errSyncRestarted：本轮不再重建
	// 已删除任务、更不会把 import_status 提前写回 success。
	ctx = withClusterSyncEpoch(ctx, row.ID)
	if err := s.checkSync(ctx); err != nil {
		return err
	}
	cli, err := pkgcluster.BuildClient(row)
	if err != nil {
		return err
	}
	cfg := s.cachedResourceMap()
	discovered, complete := discoverSyncResources(ctx, cli, cfg)
	if err := s.checkSync(ctx); err != nil {
		return err
	}
	if len(discovered) == 0 {
		return errors.New("发现集群可缓存资源失败")
	}

	// 逐资源登记，不在发现阶段清空整批任务。部分授权集群只要有同步成功的资源
	// 就可访问，失败明细保留在资源任务上，导入状态不受发现顺序影响。
	successful, denied := 0, 0
	ids := make([]string, 0, len(discovered))
	var failures []error
	if !complete {
		failures = append(failures, errors.New("集群资源发现不完整，保留已有任务"))
	}
	var statusError bool
	for _, d := range discovered {
		if err := s.checkSync(ctx); err != nil {
			return err
		}
		cr := &cluster.CachedResourceConfig{ApiGroup: d.APIGroup, Resource: d.Resource, SyncType: cfg[d.APIGroup+"/"+d.Resource]}
		taskID, err := s.syncDiscoveredResource(ctx, cli, row, cr, d)
		if interrupted := s.checkSync(ctx); interrupted != nil {
			return interrupted
		}
		if taskID != "" {
			ids = append(ids, taskID)
		}
		if errors.Is(err, errSyncRunCancelled) {
			// #96：本资源轮次已被 restart-full-sync 取消（任务行已由重启逻辑重建）
			// ⇒ 不计成功/失败，也不触及该任务行；继续其余资源。
			continue
		}
		if err == nil {
			successful++
			continue
		}
		status, isDenied := apiserverDeniedStatus(err)
		// 游标过期只影响本轮快照。保留上次可用的导入状态，下一轮从头重列。
		if status != http.StatusGone && isApiserverStatusError(err) {
			statusError = true
		}
		if isDenied {
			denied++
			continue
		}
		failures = append(failures, fmt.Errorf("%s/%s: %w", d.APIGroup, d.Resource, err))
	}
	if denied > 0 {
		logx.Info("集群部分资源无权同步，本轮已跳过", "cluster", row.ID, "skipped", denied)
	}
	if successful == 0 && denied > 0 {
		failures = append(failures, errors.New("没有可同步的已授权资源"))
	}
	if err := s.checkSync(ctx); err != nil {
		return err
	}
	// 纯传输或存储故障不改变已有的导入状态。部分成功时按任务报告异常。
	if successful > 0 || statusError {
		status := "success"
		if successful == 0 {
			status = "failed"
		}
		if err := s.DB.Model(&db.TableCluster{}).Where("id = ?", row.ID).Update("import_status", status).Error; err != nil {
			return err
		}
	}
	// 发现不完整或执行中断时无法判断资源是否真的不再支持，保留旧任务。
	if len(failures) == 0 && len(ids) == len(discovered) {
		if err := s.DB.Where("cluster_id = ? AND k8s_api_version <> ? AND id NOT IN ?", row.ID, mcpSyncTaskManagerVersion, ids).
			Delete(&db.TableClusterSyncTask{}).Error; err != nil {
			return err
		}
	}
	if err := s.refreshSyncTaskManager(row, len(failures) == 0); err != nil {
		return err
	}
	return errors.Join(failures...)
}

func (s *Services) syncDiscoveredResource(ctx context.Context, cli *pkgcluster.Client, row *db.TableCluster, cr *cluster.CachedResourceConfig, d mcpDiscoveredResource) (string, error) {
	unlock, err := s.lockSync(ctx, row.ID, d.APIGroup, d.Resource)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := s.checkSync(ctx); err != nil {
		return "", err
	}

	var task db.TableClusterSyncTask
	lookup := s.DB.Where("cluster_id = ? AND k8s_api_group = ? AND k8s_api_version = ? AND k8s_resource_name = ?", row.ID, d.APIGroup, d.APIVersion, d.Resource).Limit(1).Find(&task)
	if lookup.Error != nil {
		return "", lookup.Error
	}
	now := time.Now()
	if lookup.RowsAffected == 0 {
		sentinel := mcpSyncSentinelTime()
		task = db.TableClusterSyncTask{
			ID: mcpSyncTaskID(row.ID, d.APIVersion, d.Resource), ClusterID: row.ID,
			K8sAPIGroup: d.APIGroup, K8sAPIVersion: d.APIVersion, K8sKind: d.Kind, K8sResourceName: d.Resource,
			FullSyncStatus: "processing", FullSyncStartTime: &now, FullSyncEndTime: &now,
			IncrementalSyncStartTime: &sentinel, IncrementalSyncEndTime: &sentinel,
		}
		if err := s.DB.Create(&task).Error; err != nil {
			return "", err
		}
	} else {
		// 保留已确认的 RV、计数和增量进度。代次阻止旧实例迟到的收尾覆盖新任务。
		update := s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ? AND resource_version = ?", task.ID, task.ResourceVer).
			Updates(map[string]any{"full_sync_status": "processing", "full_sync_start_time": now,
				"full_sync_end_time": now, "k8s_kind": d.Kind, "resource_version": task.ResourceVer + 1})
		if update.Error != nil {
			return "", update.Error
		}
		if update.RowsAffected != 1 {
			return "", errors.New("全量同步任务已由其他实例更新")
		}
		task.ResourceVer++
	}
	run := fullSyncRuns.register(row.ID, d.Resource)
	defer fullSyncRuns.unregister(run)
	count, rv, syncErr := s.syncResourceItems(withFullSyncRun(ctx, run), cli, row, task.ID, cr, d.APIVersion, d.Kind, run)
	if errors.Is(syncErr, errSyncRunCancelled) {
		// #96：轮次已被重启请求取消（任务行已被删除/重建）⇒ 不得覆盖新任务行
		// 状态，也不把取消记为 failed 或启动增量循环。
		return task.ID, errSyncRunCancelled
	}
	fields := map[string]any{"full_sync_end_time": time.Now()}
	if interrupted := s.checkSync(ctx); interrupted != nil {
		// created 是现有可重试状态，不能把取消误报为资源失败或删除缓存。
		fields["full_sync_status"] = "created"
		syncErr = interrupted
	} else if syncErr != nil {
		fields["full_sync_status"] = "failed"
	} else {
		fields["full_sync_status"] = "success"
		fields["object_count"] = count
		fields["k8s_resource_version"] = rv
	}
	finish := s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ? AND resource_version = ?", task.ID, task.ResourceVer).Updates(fields)
	if finish.Error != nil {
		return task.ID, errors.Join(syncErr, finish.Error)
	}
	if finish.RowsAffected != 1 {
		return task.ID, errors.New("全量同步任务已被替换")
	}
	if syncErr == nil {
		if cr.ApiGroup == "apiextensions.k8s.io" && cr.Resource == "customresourcedefinitions" {
			evictKubuddyMenuCache()
		}
		if cr.SyncType == "watch" {
			s.startIncrementalSync(row.ID, task.ID, cr)
		}
	}
	return task.ID, syncErr
}

// refreshSyncTaskManager 更新 apiSyncTaskManger 伪任务（缓存 kind 数量）。
func (s *Services) refreshSyncTaskManager(row *db.TableCluster, success bool) error {
	status := "success"
	if !success {
		status = "failed"
	}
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
		FullSyncStatus:           status,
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
			"full_sync_status":     status,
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

// syncPageBuildResult 是页内单条对象的构建结果。解析失败时整轮不执行清理。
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
		if err := json.Unmarshal(item, &obj); err != nil || obj == nil {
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
	if run != nil && run.isCancelled() {
		return 0, "", errSyncRunCancelled
	}
	resource := cr.Resource
	path := mcpResourceListPathByVersion(cr.ApiGroup, apiVersion, resource)
	seen := map[string]bool{}
	var total, pageIndex int64
	incomplete := false
	rv, err := s.walkSyncPages(ctx, cli, path, func(items []json.RawMessage) error {
		if run != nil && run.isCancelled() {
			return errSyncRunCancelled
		}
		results := buildSyncPageRecords(items, row, taskID, resource, apiVersion, kind)
		batch := make([]*db.TableClusterSyncData, 0, len(results))
		positions := make(map[string]int, len(results))
		for i := range results {
			result := &results[i]
			if !result.parseOk || result.rec == nil || result.uid == "" {
				incomplete = true
				continue
			}
			if index, exists := positions[result.uid]; exists {
				batch[index] = result.rec
			} else {
				positions[result.uid] = len(batch)
				batch = append(batch, result.rec)
			}
			seen[result.uid] = true
		}
		for start := 0; start < len(batch); start += syncDataWriteBatchSize {
			if err := s.checkSync(ctx); err != nil {
				return err
			}
			chunk := batch[start:min(start+syncDataWriteBatchSize, len(batch))]
			if err := s.syncDataWriteBatchByDialect(chunk); err != nil {
				return err
			}
			total += int64(len(chunk))
			if run != nil {
				run.addProcessed(int64(len(chunk)))
				run.addObjectWritten(int64(len(chunk)))
			}
		}
		pageIndex++
		if run != nil {
			run.progress(total, pageIndex)
		}
		return nil
	})
	if err != nil {
		return total, "", err
	}
	if incomplete {
		return total, "", errInvalidSyncItem
	}
	if run != nil && run.isCancelled() {
		return total, "", errSyncRunCancelled
	}
	if err := s.pruneStaleSyncData(ctx, row.ID, cr.ApiGroup, resource, seen); err != nil {
		return total, "", err
	}
	if run != nil && run.isCancelled() {
		return total, "", errSyncRunCancelled
	}
	return total, rv, nil
}

// 全量扫描只读 ID。对象内容在数据库内归档，不拉回进程。
func (s *Services) pruneStaleSyncData(ctx context.Context, clusterID, apiGroup, resource string, seen map[string]bool) error {
	var rows []db.TableClusterSyncData
	if err := s.DB.WithContext(ctx).Select("id", "k8s_uid").Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?", clusterID, apiGroup, resource).Find(&rows).Error; err != nil {
		return err
	}
	return s.archiveSyncRows(ctx, missingSyncIDs(rows, seen), "", apiGroup, resource)
}

func missingSyncIDs(rows []db.TableClusterSyncData, seen map[string]bool) []string {
	var ids []string
	for i := range rows {
		if !seen[rows[i].K8sUID] {
			ids = append(ids, rows[i].ID)
		}
	}
	return ids
}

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
	if obj == nil {
		return nil, ""
	}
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
	// gen 是每个 key 的登记代次（#96）：循环退出时只在代次未变时摘除 key，
	// 防止旧循环的 defer 误删重启后新注册的同类循环。
	gen map[string]uint64
}{keys: map[string]bool{}, gen: map[string]uint64{}}

// incrementalLoopActive 报告某增量循环 key 是否仍被登记（#96）。
func incrementalLoopActive(key string) bool {
	runningIncremental.Lock()
	defer runningIncremental.Unlock()
	return runningIncremental.keys[key]
}

// incrementalLoopStopped 报告增量循环是否应退出：key 被重启动作摘除，或集群
// 同步代次已被推进（restart-full-sync?scope=all / restartSync）。
func incrementalLoopStopped(key, clusterID string, epoch uint64) bool {
	return !incrementalLoopActive(key) || clusterSyncEpochOf(clusterID) != epoch
}

// cancelIncrementalLoops 摘除前缀匹配的全部增量循环登记（#96）：循环在下一拍
// 发现 key 不在登记表后退出。
func cancelIncrementalLoops(prefix string) int {
	if prefix == "" {
		return 0
	}
	runningIncremental.Lock()
	defer runningIncremental.Unlock()
	if runningIncremental.gen == nil {
		runningIncremental.gen = map[string]uint64{}
	}
	n := 0
	for key := range runningIncremental.keys {
		if strings.HasPrefix(key, prefix) {
			delete(runningIncremental.keys, key)
			runningIncremental.gen[key]++
			n++
		}
	}
	return n
}

// cancelClusterSync 取消某集群全部在途全量轮次与增量循环
// （#96，对齐上游 restartAll / restartSync 的 cancelCluster + cancelWatchesForCluster）。
func (s *Services) cancelClusterSync(clusterID string) {
	if clusterID == "" {
		return
	}
	bumpClusterSyncEpoch(clusterID)
	fullSyncRuns.cancelCluster(clusterID)
	cancelIncrementalLoops(clusterID + "/")
}

// cancelResourceSync 取消某集群某资源的在途全量轮次与增量循环
// （#96，对齐上游 detachTargets 逐 task cancel）。
func cancelResourceSync(clusterID, apiGroup, resource string) {
	if clusterID == "" || resource == "" {
		return
	}
	fullSyncRuns.cancel(clusterID, resource)
	cancelIncrementalLoops(clusterID + "/" + apiGroup + "/" + resource + "/")
}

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
	s.goWorker(func(ctx context.Context) {
		if !s.isLeader() {
			s.forwardTemporarySync(ctx, taskID)
			return
		}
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
	key := clusterID + "/" + cr.ApiGroup + "/" + cr.Resource + "/" + taskID
	runningIncremental.Lock()
	if runningIncremental.keys[key] {
		runningIncremental.Unlock()
		return
	}
	if runningIncremental.gen == nil {
		runningIncremental.gen = map[string]uint64{}
	}
	runningIncremental.gen[key]++
	token := runningIncremental.gen[key]
	runningIncremental.keys[key] = true
	runningIncremental.Unlock()
	epoch := clusterSyncEpochOf(clusterID)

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
			if runningIncremental.gen[key] == token {
				delete(runningIncremental.keys, key)
				delete(runningIncremental.gen, key)
			}
			runningIncremental.Unlock()
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			// #96：restart-full-sync / 集群重启摘除本循环 key 或推进集群代次 ⇒
			// 下一拍直接退出，不再写缓存/计数（旧实现会与新轮次并行双写）。
			if incrementalLoopStopped(key, clusterID, epoch) {
				return
			}
			// 只有调度 leader 才推进增量（健康检查 / 全量同步 / 清理等其它 worker 同款）。
			if !s.isLeader() {
				continue
			}
			if removed := s.incrementalSyncOnce(clusterID, taskID, cr); removed {
				return
			}
		}
	})
	if !started {
		// 关停中：goWorker 拒绝登记 ⇒ 必须撤回上面的 key，否则该集群的增量
		// 同步在本进程内永久被判定为「已在跑」。
		runningIncremental.Lock()
		if runningIncremental.gen[key] == token {
			delete(runningIncremental.keys, key)
			delete(runningIncremental.gen, key)
		}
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

// incrementalSyncOnce 仅在集群或任务确已删除时通知常驻循环退出。临时数据库故障允许下轮重试。
func (s *Services) incrementalSyncOnce(clusterID, taskID string, cr *cluster.CachedResourceConfig) (removed bool) {
	// #96：同样绑定集群代次 —— 增量轮次执行中若遇到 restartSync 推进代次，
	// 后续 checkSync 会中止并返回 errSyncRestarted，不再把旧进度写回新任务行。
	ctx := withClusterSyncEpoch(s.workerContext(), clusterID)
	unlock, err := s.lockSync(ctx, clusterID, cr.ApiGroup, cr.Resource)
	if err != nil {
		return false
	}
	defer unlock()
	if s.checkSync(ctx) != nil {
		return false
	}
	err = s.syncIncrementalResource(ctx, clusterID, taskID, cr)
	if err == nil || s.checkSync(ctx) != nil {
		return false
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true
	}
	logx.Warn("增量同步失败，保留缓存及上次同步进度", "cluster", clusterID, "resource", cr.Resource, "err", err)
	if updateErr := s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", taskID).Update("incremental_sync_status", "failed").Error; updateErr != nil {
		logx.Warn("记录增量同步失败状态异常", "err", updateErr)
	}
	return false
}

func (s *Services) syncIncrementalResource(ctx context.Context, clusterID, taskID string, cr *cluster.CachedResourceConfig) error {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return err
	}
	cli, err := pkgcluster.BuildClient(&row)
	if err != nil {
		return err
	}
	var task db.TableClusterSyncTask
	if err := s.DB.Where("id = ? AND cluster_id = ?", taskID, clusterID).First(&task).Error; err != nil {
		return err
	}
	apiVersion, kind := task.K8sAPIVersion, task.K8sKind
	if apiVersion == "" || kind == "" {
		apiVersion, kind = mcpResourceAPIVersionKind(cr.ApiGroup, cr.Resource)
	}
	path := mcpResourceListPathByVersion(cr.ApiGroup, apiVersion, cr.Resource)
	var old []db.TableClusterSyncData
	if err := s.DB.Select("id", "k8s_uid", "k8s_resource_version").
		Where("cluster_id = ? AND k8s_resource_name = ? AND k8s_api_group = ?", clusterID, cr.Resource, cr.ApiGroup).Find(&old).Error; err != nil {
		return err
	}
	versions := make(map[string]string, len(old))
	for i := range old {
		row := &old[i]
		versions[row.K8sUID] = ""
		if row.K8sResourceVersion != nil {
			versions[row.K8sUID] = *row.K8sResourceVersion
		}
	}
	seen := make(map[string]bool, len(old))
	rv, err := s.walkSyncPages(ctx, cli, path, func(items []json.RawMessage) error {
		for _, item := range items {
			var meta incrementalListItemMeta
			if err := json.Unmarshal(item, &meta); err != nil || meta.Metadata.UID == "" {
				return errInvalidSyncItem
			}
			uid := meta.Metadata.UID
			seen[uid] = true
			previous, exists := versions[uid]
			if previous != "" && previous == meta.Metadata.ResourceVersion {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(item, &obj); err != nil {
				return err
			}
			if err := s.checkSync(ctx); err != nil {
				return err
			}
			if _, err := s.saveSyncDataItemWatch(item, obj, &row, taskID, cr.Resource, apiVersion, kind); err != nil {
				return err
			}
			event := "MODIFIED"
			if !exists {
				event = "ADDED"
			}
			// #94：广播对象按上游广播口径加工（补齐 kind/apiVersion，剥离
			// spec/message/metadata.managedFields/metadata.labels），不再直接
			// 发原始 List item（缺 kind/apiVersion 且携带大字段）。
			McpBroadcastResourceChange("k8s://"+row.Name+"/"+meta.Metadata.Namespace+"/"+kind+"/"+meta.Metadata.Name,
				event, syncBroadcastObject(obj, kind, apiVersion))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.archiveSyncRows(ctx, missingSyncIDs(old, seen), row.Name, cr.ApiGroup, cr.Resource); err != nil {
		return err
	}
	if err := s.checkSync(ctx); err != nil {
		return err
	}
	now := time.Now()
	return s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", taskID).Updates(map[string]any{
		"k8s_resource_version":         rv,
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
// 隧道瞬断时单页仍能完成。HTTP >=400 不重试，游标过期时等待下一轮重列。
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
