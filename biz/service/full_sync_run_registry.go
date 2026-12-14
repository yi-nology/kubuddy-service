package service

// ---------------------------------------------------------------------------
// 全量同步运行态登记簿 —— 对齐上游 FullSyncRunRegistry。
//
// 上游真相源：
//   - cn/kuboard/cluster/task/FullSyncRunRegistry.java:1-150
//     （key = clusterId + "/" + resource；register 取消同一 key 的上一轮；
//      Run 记 processedCount / pageCount / objectsWritten / lastProgressAt；
//      isStale(minutes)：minutes <= 0 时按 10 分钟兜底）
//   - cn/kuboard/cluster/task/SyncTaskFullSyncResource.java:288,554,1287,1772,1782
//     （run.progress(passCount, pageIndex) / run.addProcessed(1)）
//   - cn/kuboard/cluster/task/SyncProgressEnricher.java:10-16
//     （apply：run 非空且未取消 ⇒ 写 progressObjectCount / progressPageCount /
//      progressUpdatedAt）
//   - cn/kuboard/cluster/task/SyncTaskRetrySelector.java:47-62
//     （isStalled：run 存在 ⇒ 按「无进展」判 stalled，否则按「超时未结束」判）
//
// ⚠ 本仓全量同步是**串行**的（biz/service/cluster_sync.go 的 fullSyncCluster），
//   同一时刻每个集群只有一条资源在跑 ⇒ 不会出现同 key 并发。
// ---------------------------------------------------------------------------

import (
	"sync"
	"time"
)

// fullSyncRunKey 对齐上游 FullSyncRunRegistry.key(clusterId, resource)。
func fullSyncRunKey(clusterID, resource string) string {
	return clusterID + "/" + resource
}

// fullSyncRun 是一次在飞的全量同步的运行态（对齐上游 Run）。
type fullSyncRun struct {
	key            string
	startedAt      time.Time
	cancelled      bool
	lastProgress   time.Time
	pages          int64
	processed      int64
	objectsWritten int64
	mu             sync.Mutex
}

// newFullSyncRun 建一轮新的运行（上游 startedAt / lastProgressAt 同为建轮时刻）。
func newFullSyncRun(key string) *fullSyncRun {
	now := time.Now()
	return &fullSyncRun{key: key, startedAt: now, lastProgress: now}
}

// progress 整体设置已处理条数与页数（对齐上游 run.progress(processed, pages)）。
func (r *fullSyncRun) progress(processed, pages int64) {
	r.mu.Lock()
	r.processed = processed
	r.pages = pages
	r.lastProgress = time.Now()
	r.mu.Unlock()
}

// addProcessed 累加已处理条数（对齐上游 run.addProcessed(delta)）。
func (r *fullSyncRun) addProcessed(delta int64) int64 {
	r.mu.Lock()
	r.processed += delta
	r.lastProgress = time.Now()
	total := r.processed
	r.mu.Unlock()
	return total
}

// addObjectWritten 累加已落库对象数（对齐上游 run.addObjectWritten(delta)）。
func (r *fullSyncRun) addObjectWritten(delta int64) int64 {
	r.mu.Lock()
	r.objectsWritten += delta
	r.lastProgress = time.Now()
	total := r.objectsWritten
	r.mu.Unlock()
	return total
}

// processedCount 已处理条数（对齐上游 processedCount）。
func (r *fullSyncRun) processedCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.processed
}

// pageCount 已翻页数（对齐上游 pageCount）。
func (r *fullSyncRun) pageCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pages
}

// objectsWrittenCount 已落库对象数（对齐上游 objectsWritten）。
func (r *fullSyncRun) objectsWrittenCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.objectsWritten
}

// lastProgressAt 最近一次进展时刻（对齐上游 lastProgressAt）。
func (r *fullSyncRun) lastProgressAt() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastProgress
}

// isCancelled 是否已被取消（对齐上游 isCancelled）。
func (r *fullSyncRun) isCancelled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancelled
}

// cancel 取消本轮（对齐上游 cancel）。
func (r *fullSyncRun) cancel() {
	r.mu.Lock()
	r.cancelled = true
	r.mu.Unlock()
}

// isStale 对齐上游 Run.isStale(minutes)：minutes <= 0 时按 10 分钟兜底。
func (r *fullSyncRun) isStale(minutes int) bool {
	effective := minutes
	if effective <= 0 {
		effective = 10
	}
	r.mu.Lock()
	last := r.lastProgress
	r.mu.Unlock()
	return time.Since(last) > time.Duration(effective)*time.Minute
}

// fullSyncRunRegistry 是登记簿本体（对齐上游 ConcurrentHashMap<String, Run>）。
type fullSyncRunRegistry struct {
	mu   sync.Mutex
	runs map[string]*fullSyncRun
}

// newFullSyncRunRegistry 建空登记簿。
func newFullSyncRunRegistry() *fullSyncRunRegistry {
	return &fullSyncRunRegistry{runs: map[string]*fullSyncRun{}}
}

// register 登记一轮新的全量同步；同一 key 的上一轮会被取消（对齐上游 register）。
func (reg *fullSyncRunRegistry) register(clusterID, resource string) *fullSyncRun {
	run := newFullSyncRun(fullSyncRunKey(clusterID, resource))
	reg.mu.Lock()
	previous := reg.runs[run.key]
	reg.runs[run.key] = run
	reg.mu.Unlock()
	if previous != nil && !previous.isCancelled() {
		previous.cancel()
	}
	return run
}

// unregister 注销一轮（对齐上游 unregister：只移除自己那一轮）。
func (reg *fullSyncRunRegistry) unregister(run *fullSyncRun) {
	if run == nil {
		return
	}
	reg.mu.Lock()
	if cur, ok := reg.runs[run.key]; ok && cur == run {
		delete(reg.runs, run.key)
	}
	reg.mu.Unlock()
}

// find 查某集群某资源的在飞运行（对齐上游 find）。
func (reg *fullSyncRunRegistry) find(clusterID, resource string) *fullSyncRun {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return reg.runs[fullSyncRunKey(clusterID, resource)]
}

// cancel 取消并移除某集群某资源的在飞运行（对齐上游 cancel）。
func (reg *fullSyncRunRegistry) cancel(clusterID, resource string) bool {
	key := fullSyncRunKey(clusterID, resource)
	reg.mu.Lock()
	run := reg.runs[key]
	delete(reg.runs, key)
	reg.mu.Unlock()
	if run == nil {
		return false
	}
	run.cancel()
	return true
}

// cancelCluster 取消某集群的全部在飞运行（对齐上游 cancelCluster）。
func (reg *fullSyncRunRegistry) cancelCluster(clusterID string) int {
	if clusterID == "" {
		return 0
	}
	prefix := clusterID + "/"
	reg.mu.Lock()
	var victims []*fullSyncRun
	for key, run := range reg.runs {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			victims = append(victims, run)
			delete(reg.runs, key)
		}
	}
	reg.mu.Unlock()
	for _, run := range victims {
		run.cancel()
	}
	return len(victims)
}

// size 在飞运行数（对齐上游 size）。
func (reg *fullSyncRunRegistry) size() int {
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return len(reg.runs)
}

// reset 清空登记簿（仅测试用）。
func (reg *fullSyncRunRegistry) reset() {
	reg.mu.Lock()
	reg.runs = map[string]*fullSyncRun{}
	reg.mu.Unlock()
}

// fullSyncRuns 是进程级登记簿（上游是 Spring 单例，本仓是单进程部署）。
var fullSyncRuns = newFullSyncRunRegistry()
