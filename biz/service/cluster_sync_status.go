package service

import (
	"strings"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------------------------------------------------------------------------
// 集群详情的「同步状态富化」—— 对齐上游 ClusterService.getClusterByUid。
//
// 上游真相源：
//   - cn/kuboard/cluster/ClusterService.java:376-415
//     （staleThresholdMinutes / cachedRowsByTask / 每个 task 的
//       degradedInfo + failureInfo + cachedRows + lastSuccessEndTime
//       + lastDataUpdateTime + stale；集群级 cachedRowsTotal /
//       cachedRowsUpdatedAt / staleThresholdMinutes / importFailureInfo /
//       failingResourceCount / pendingRetryCount）
//   - cn/kuboard/cluster/task/SyncFreshness.java:12-45（新鲜度三函数）
//   - cn/kuboard/cluster/task/SyncFailureEnricher.java:134-159（失败判定与计数）
//   - cn/kuboard/cluster/task/SyncTaskRetrySelector.java:15-70（待重试判定）
//   - cn/kuboard/cluster/task/SyncRowCountService.java:45-51,103-113（缓存行数快照）
//   - cn/kuboard/cluster/model/KuboardClusterStatus.java:9-22（字段声明序）
//   - cn/kuboard/cluster/model/KuboardClusterStatusSync.java:9-34（字段声明序）
//
// ⚠ 上游 KuboardClusterStatus.cachedRowsTotal(long) / staleThresholdMinutes(int)
// 与 KuboardClusterStatusSync.cachedRows(long) / stale(boolean) 都是 **primitive**
// ⇒ Jackson 的 NON_NULL 策略也**恒输出**（不设 ⇒ 恒 0 / false）。
// ⇒ list 路径（populateKuboardCluster 不设这两个字段）⇒ 恒 0 / 0；
//   detail 路径（getClusterByUid 显式 set）⇒ 真实值。
//
// ⚠ 本仓**未移植**的上游字段（见 docs/ISSUES.md ISSUE-123）：
//   degradedInfo / failureInfo / importFailureInfo / progress* 四组
//   （上游依赖 SyncFailureEnricher 详情 + KuboardSyncDegradedInfoAdvisor
//     + FullSyncRunRegistry，本仓无对应运行时状态）。
// ---------------------------------------------------------------------------

// syncMinValidTimeMillis 对齐上游 SyncFreshness.MIN_VALID_TIME_MILLIS。
const syncMinValidTimeMillis = 1_000_000

// syncStatusContext 是 getClusterByUid 富化所需的上下文。
type syncStatusContext struct {
	// cachedRowsByTask：每个同步任务在集群缓存里的行数（上游 SyncRowCountService）。
	cachedRowsByTask map[string]int64
	// cachedRowsUpdatedAt：行数快照的采集时刻（上游 snapshotTime）。
	cachedRowsUpdatedAt *time.Time
	// staleThresholdMinutes：过期阈值（上游 ConfigClusterSync.staleThresholdMinutes）。
	staleThresholdMinutes int
	// now：判定「过期」的基准时刻（上游 new Date()）。
	now time.Time
	// failingResourceCount：失败 / 受限的任务数（上游 countFailingResources）。
	failingResourceCount int
	// pendingRetryCount：待重试的任务数（上游 pendingRetryCount）。
	pendingRetryCount int
	// failureInfos：失败任务的失败详情（上游 SyncFailureEnricher.resolve）。
	failureInfos map[string]*orderedmap.Map
	// importFailureInfo：集群级导入失败详情（上游 pickImportFailureInfo）。
	importFailureInfo *orderedmap.Map
	// cacheWindowSeconds：受限同步判定的缓存窗口（上游 fsyncWatchCacheWindowSeconds）。
	cacheWindowSeconds int
}

// newSyncStatusContext 采集同步状态富化上下文。
//
// 上游 getClusterByUid:381-404 的对应物：
//
//	cachedRowsByTask ← SyncRowCountService.cachedRowsByTask(clusterId)
//	failureInfos     ← syncFailureEnricher.resolve(...)（本仓未移植，见 ISSUE-123）
//	每个 task 的 stale / pendingRetry 判定 ← SyncFreshness / SyncTaskRetrySelector
func (s *Services) newSyncStatusContext(clusterID string, tasks []db.TableClusterSyncTask) *syncStatusContext {
	return s.newSyncStatusContextWithName(clusterID, "", tasks)
}

// newSyncStatusContextWithName 是带集群名的版本：上游 getClusterByUid 传的是
// cluster.getMetadata().getName()，失败建议（advices.params.clusterName）要回显它。
func (s *Services) newSyncStatusContextWithName(clusterID, clusterName string, tasks []db.TableClusterSyncTask) *syncStatusContext {
	now := time.Now()
	snapshot := now
	ctx := &syncStatusContext{
		cachedRowsByTask:      s.clusterCachedRowsByTask(clusterID),
		cachedRowsUpdatedAt:   &snapshot,
		staleThresholdMinutes: s.Conf.ClusterSyncStaleThresholdMinutes(),
		cacheWindowSeconds:    s.Conf.ClusterSyncFsyncWatchCacheWindowSeconds(),
		now:                   now,
	}
	notFinished := s.clusterSyncNotFinishedMinutes()
	noProgress := s.Conf.ClusterSyncFsyncRestartOnNoProgressInMinutes()
	for i := range tasks {
		t := &tasks[i]
		if syncTaskIsFailed(t) || t.SyncDegraded != 0 {
			ctx.failingResourceCount++
		}
		if syncTaskPendingRetry(t, notFinished, noProgress, now) {
			ctx.pendingRetryCount++
		}
	}
	// 上游 getClusterByUid:386-389：failureInfos ← syncFailureEnricher.resolve(...)
	ctx.failureInfos = s.syncFailureResolve(tasks, clusterName, now)
	// 上游 getClusterByUid:413：importFailureInfo ← pickImportFailureInfo(...)
	ctx.importFailureInfo = syncPickImportFailureInfo(tasks, ctx.failureInfos)
	return ctx
}

// cachedRowsTotal 求所有任务的缓存行数之和（上游 ClusterService.java:384-393）。
func (c *syncStatusContext) cachedRowsTotal(tasks []db.TableClusterSyncTask) int64 {
	var total int64
	for i := range tasks {
		total += c.cachedRowsByTask[tasks[i].ID]
	}
	return total
}

// clusterCachedRowsTTL 是集群各任务缓存行数快照的缓存时长（上游 60s）。
const clusterCachedRowsTTL = 60 * time.Second

// cachedRowsEntry 是一次集群缓存行数快照（只读共享）。
type cachedRowsEntry struct {
	rows map[string]int64
	at   time.Time
}

// clusterCachedRowsByTask 统计每个同步任务在集群缓存里的行数。
//
// 对齐上游 SyncRowCountService.load → dataMapper.countRowsByTaskInCluster：
//
//	SELECT cluster_sync_task_id, COUNT(*) FROM kb_cluster_sync_data
//	WHERE cluster_id = ? GROUP BY cluster_sync_task_id
//
// 上游有 60s 快照缓存；本仓此前按需现算 ⇒ 集群详情每次请求都对整张
// kb_cluster_sync_data 做 GROUP BY（大集群明显）。这里按 Services 实例缓存
// 60s 快照（实例内零值可用），命中时直接复用；过期后重查。返回值只读消费。
func (s *Services) clusterCachedRowsByTask(clusterID string) map[string]int64 {
	out := map[string]int64{}
	if clusterID == "" {
		return out
	}
	now := time.Now()
	s.cachedRowsMu.Lock()
	if e, ok := s.cachedRowsCache[clusterID]; ok && now.Sub(e.at) < clusterCachedRowsTTL {
		s.cachedRowsMu.Unlock()
		return e.rows
	}
	s.cachedRowsMu.Unlock()
	type row struct {
		TaskID string
		Count  int64
	}
	var rows []row
	if err := s.DB.Model(&db.TableClusterSyncData{}).
		Select("cluster_sync_task_id AS task_id, COUNT(*) AS count").
		Where("cluster_id = ?", clusterID).
		Group("cluster_sync_task_id").
		Scan(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		out[r.TaskID] = r.Count
	}
	s.cachedRowsMu.Lock()
	if s.cachedRowsCache == nil {
		s.cachedRowsCache = map[string]cachedRowsEntry{}
	}
	s.cachedRowsCache[clusterID] = cachedRowsEntry{rows: out, at: now}
	s.cachedRowsMu.Unlock()
	return out
}

// clusterSyncNotFinishedMinutes 读 ConfigClusterSync 的
// fsyncRestartProcessingTaskNotFinishedInMinutes。
//
// 上游 ConfigClusterSync.java:233-235 的 getter **不做 <=0 回退**（原样返回字段值）；
// 配置行缺失 ⇒ syncConfig == null ⇒ 上游取 0 ⇒ isStalled 直接返 false。
func (s *Services) clusterSyncNotFinishedMinutes() int {
	var cfg struct {
		FsyncRestartProcessingTaskNotFinishedInMinutes int `json:"fsyncRestartProcessingTaskNotFinishedInMinutes"`
	}
	ok, err := s.Conf.Get("ConfigClusterSync", &cfg)
	if err != nil || !ok {
		return 0
	}
	return cfg.FsyncRestartProcessingTaskNotFinishedInMinutes
}

// syncValidTime 过滤「明显无效」的时间（上游 validOrNull：epoch 毫秒 <= 1000000 视为无效）。
func syncValidTime(t *time.Time) *time.Time {
	if t == nil || t.UnixMilli() <= syncMinValidTimeMillis {
		return nil
	}
	return t
}

// syncLater 取两个时间里较晚的一个（上游 later）。
func syncLater(a, b *time.Time) *time.Time {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if a.After(*b) {
		return a
	}
	return b
}

// syncLastSuccessEndTime 对齐上游 SyncFreshness.lastSuccessEndTime：
// 全量同步成功 ⇒ 全量结束时间；否则 nil。
func syncLastSuccessEndTime(t *db.TableClusterSyncTask) *time.Time {
	if t == nil || t.FullSyncStatus != "success" {
		return nil
	}
	return syncValidTime(t.FullSyncEndTime)
}

// syncLastDataUpdateTime 对齐上游 SyncFreshness.lastDataUpdateTime：
// 全量结束时间与增量结束时间里较晚者，且不晚于 now。
func syncLastDataUpdateTime(t *db.TableClusterSyncTask, now time.Time) *time.Time {
	if t == nil {
		return nil
	}
	latest := syncLater(syncValidTime(t.FullSyncEndTime), syncValidTime(t.IncrementalSyncEndTime))
	if latest == nil {
		return nil
	}
	if latest.After(now) {
		out := now
		return &out
	}
	return latest
}

// syncIsStale 对齐上游 SyncFreshness.isStale。
func syncIsStale(lastDataUpdateTime *time.Time, thresholdMinutes int, now time.Time) bool {
	if lastDataUpdateTime == nil {
		return false
	}
	if thresholdMinutes <= 0 {
		thresholdMinutes = 60
	}
	return now.Sub(*lastDataUpdateTime) > time.Duration(thresholdMinutes)*time.Minute
}

// syncTaskIsFailed 对齐上游 SyncFailureEnricher.isFailed。
func syncTaskIsFailed(t *db.TableClusterSyncTask) bool {
	if t == nil {
		return false
	}
	if t.FullSyncStatus == "failed" {
		return true
	}
	return t.IncrementalSyncStatus != nil && *t.IncrementalSyncStatus == "failed"
}

// syncIsAPIDiscoveryTask 对齐上游 SyncTaskRetrySelector.isApiDiscoveryTask。
func syncIsAPIDiscoveryTask(t *db.TableClusterSyncTask) bool {
	if t == nil {
		return false
	}
	if t.K8sAPIVersion == "apiSyncTaskManger" {
		return true
	}
	return t.K8sResourceName == "" || strings.TrimSpace(t.K8sResourceName) == ""
}

// syncTaskPendingRetry 对齐上游 SyncTaskRetrySelector.resolve(...) != null。
//
// ⚠ 上游的 isStalled 有两条分支：FullSyncRunRegistry 有运行记录时按「无进展」判，
//
//	没有记录时按「processing 超过 N 分钟未结束」判。本仓无运行注册表 ⇒ 恒走后者。
func syncTaskPendingRetry(t *db.TableClusterSyncTask, notFinishedMinutes, noProgressMinutes int, now time.Time) bool {
	if t == nil || syncIsAPIDiscoveryTask(t) {
		return false
	}
	if t.SyncDegraded == 1 {
		return true
	}
	switch t.FullSyncStatus {
	case "failed", "created":
		return true
	case "processing":
		// 有运行记录 ⇒ 上游按「无进展」判（run.isStale）。
		if run := fullSyncRuns.find(t.ClusterID, t.K8sResourceName); run != nil {
			return run.isStale(noProgressMinutes)
		}
		if notFinishedMinutes <= 0 {
			return false
		}
		if t.FullSyncStartTime == nil {
			return true
		}
		deadline := now.Add(-time.Duration(notFinishedMinutes) * time.Minute)
		return t.FullSyncStartTime.Before(deadline)
	default:
		return false
	}
}
