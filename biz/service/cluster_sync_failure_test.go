package service

// 集群载荷面的「失败详情 / 受限同步详情 / 全量同步进度」移植回归用例。
//
// 上游真相源：
//   - cn/kuboard/cluster/task/SyncFailureAdvisor.java（分类 + hints + advices + detail）
//   - cn/kuboard/cluster/task/SyncFailureEnricher.java（resolve / attempts / importFailureInfo）
//   - cn/kuboard/cluster/task/FullSyncRunRegistry.java（运行态与进度）
//   - cn/kuboard/cluster/task/SyncProgressEnricher.java（progress* 三字段）
//
// ⚠️ 关键语义：
//   · category 的判定**顺序**不可调换（上游 classify 的 if/else 链）；
//   · severity 只对 clusterUnreachable / authRejected / dbWriteFailed 是 error；
//   · hints / advices / detail 三个字段恒存在（列表为空也渲染成 []）；
//   · attempts = 窗口内失败条数（同 syncType 优先，否则取总和），最小 1；
//   · importFailureInfo 取失败任务里 failedAt 最晚的那条。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// syncFailureLogPtr 造一条失败日志（可空字段按需给）。
func syncFailureLogPtr(id, taskID, syncType string, code *int, response, message string, created time.Time) *db.TableClusterSyncTaskLog {
	log := &db.TableClusterSyncTaskLog{
		ID:                id,
		ClusterSyncTaskID: taskID,
		SyncType:          syncType,
		ResponseCode:      code,
		CreateTime:        created,
	}
	if response != "" {
		log.Response = &response
	}
	if message != "" {
		log.ExceptionMessage = &message
	}
	return log
}

// TestSyncFailureClassify 钉住失败分类的判定顺序。
func TestSyncFailureClassify(t *testing.T) {
	cases := []struct {
		name   string
		code   *int
		body   string
		exc    string
		reason string
		want   string
	}{
		{name: "连接异常 ⇒ clusterUnreachable", exc: "java.net.ConnectException: Connection refused", want: syncFailureCategoryClusterUnreachable},
		{name: "401 ⇒ authRejected", code: new(401), want: syncFailureCategoryAuthRejected},
		{name: "403 ⇒ authRejected", code: new(403), want: syncFailureCategoryAuthRejected},
		{name: "410 ⇒ paginationExpired", code: new(410), want: syncFailureCategoryPaginationExpired},
		{name: "504 + ResourceVersionTooLarge ⇒ paginationExpired", code: new(504), body: "ResourceVersionTooLarge", want: syncFailureCategoryPaginationExpired},
		{name: "504 普通 ⇒ clusterTimeout", code: new(504), want: syncFailureCategoryClusterTimeout},
		{name: "429 ⇒ clusterTimeout", code: new(429), want: syncFailureCategoryClusterTimeout},
		{name: "500 ⇒ upstreamError", code: new(500), want: syncFailureCategoryUpstreamError},
		{name: "413 ⇒ payloadTooLarge", code: new(413), want: syncFailureCategoryPayloadTooLarge},
		{name: "0 + SQLException ⇒ dbWriteFailed", code: new(0), exc: "java.sql.SQLException: deadlock", want: syncFailureCategoryDBWriteFailed},
		{name: "其它 ⇒ unknown", code: new(404), want: syncFailureCategoryUnknown},
		// 判定顺序：上游 classify 里 authRejected 在 paginationExpired **之前** ⇒
		// 「410 + reason=unauthorized」判 authRejected（不是 paginationExpired）。
		{name: "410 + unauthorized ⇒ authRejected（顺序敏感）", code: new(410), reason: "unauthorized", want: syncFailureCategoryAuthRejected},
		{name: "504+RVTooLarge + unauthorized ⇒ authRejected（顺序敏感）", code: new(504), body: "ResourceVersionTooLarge", reason: "unauthorized", want: syncFailureCategoryAuthRejected},
		{name: "429 + unauthorized ⇒ authRejected（顺序敏感）", code: new(429), reason: "unauthorized", want: syncFailureCategoryAuthRejected},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var body *string
			if c.body != "" {
				b := c.body
				body = &b
			}
			var status *syncFailureStatus
			if c.reason != "" {
				r := c.reason
				status = &syncFailureStatus{Reason: &r}
			}
			got := syncFailureClassify(c.code, status, body, c.exc)
			if got != c.want {
				t.Fatalf("分类应为 %s，实际 %s", c.want, got)
			}
		})
	}
}

// TestSyncFailureSeverity 钉住 severity 只对三类失败是 error。
func TestSyncFailureSeverity(t *testing.T) {
	for _, c := range []struct {
		category string
		want     string
	}{
		{syncFailureCategoryClusterUnreachable, syncFailureSeverityError},
		{syncFailureCategoryAuthRejected, syncFailureSeverityError},
		{syncFailureCategoryDBWriteFailed, syncFailureSeverityError},
		{syncFailureCategoryUpstreamError, syncFailureSeverityWarning},
		{syncFailureCategoryUnknown, syncFailureSeverityWarning},
	} {
		if got := syncFailureSeverityOf(c.category); got != c.want {
			t.Fatalf("%s 的 severity 应为 %s，实际 %s", c.category, c.want, got)
		}
	}
}

// TestSyncFailureHintsAndAdvices 钉住每类失败的提示码与建议码。
func TestSyncFailureHintsAndAdvices(t *testing.T) {
	task := &db.TableClusterSyncTask{ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "deployments", ObjectCount: 12}

	hints := syncFailureBuildHints(syncFailureCategoryClusterUnreachable, task, nil)
	if len(hints) != 2 {
		t.Fatalf("clusterUnreachable 应有 2 条提示，实际 %d", len(hints))
	}
	hints = syncFailureBuildHints(syncFailureCategoryClusterTimeout, task, new(429))
	if len(hints) != 2 {
		t.Fatalf("clusterTimeout 应有 2 条提示（rateLimited + hugeResource），实际 %d", len(hints))
	}
	hints = syncFailureBuildHints(syncFailureCategoryUpstreamError, task, nil)
	if len(hints) != 1 {
		t.Fatalf("upstreamError 应只有 1 条提示，实际 %d", len(hints))
	}

	advices := syncFailureBuildAdvices(syncFailureCategoryClusterUnreachable, task, "k3s43", 3)
	if len(advices) != 1 {
		t.Fatalf("clusterUnreachable 应只有 1 条建议，实际 %d", len(advices))
	}
	first, _ := advices[0].(interface{ Get(string) (any, bool) })
	if first == nil {
		t.Fatalf("建议对象类型异常")
	}
	code, _ := first.Get("code")
	if code != "checkClusterConnection" {
		t.Fatalf("建议码应为 checkClusterConnection，实际 %v", code)
	}
	level, _ := first.Get("level")
	if level != "recommended" {
		t.Fatalf("建议级别应为 recommended，实际 %v", level)
	}
	actionPath, _ := first.Get("actionPath")
	if actionPath != "/cluster/clusters/c1/edit" {
		t.Fatalf("建议路径应为 /cluster/clusters/c1/edit，实际 %v", actionPath)
	}
	params, _ := first.Get("params")
	pm, _ := params.(interface{ Get(string) (any, bool) })
	clusterName, _ := pm.Get("clusterName")
	if clusterName != "k3s43" {
		t.Fatalf("建议参数 clusterName 应为 k3s43，实际 %v", clusterName)
	}

	advices = syncFailureBuildAdvices(syncFailureCategoryUpstreamError, task, "k3s43", 3)
	first, _ = advices[0].(interface{ Get(string) (any, bool) })
	code, _ = first.Get("code")
	if code != "retryLater" {
		t.Fatalf("upstreamError 的建议码应为 retryLater，实际 %v", code)
	}
}

// TestSyncFailureInfoShape 钉住 failureInfo 的字段序与必备字段。
func TestSyncFailureInfoShape(t *testing.T) {
	now := time.Now()
	created := now.Add(-90 * time.Second)
	task := &db.TableClusterSyncTask{ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "deployments"}
	log := syncFailureLogPtr("log1", "t1", "fullSync", new(401), "", "unauthorized", created)

	info := syncFailureInfoOf(log, task, "k3s43", 2, now)
	if info == nil {
		t.Fatalf("failureInfo 不应为 nil")
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("渲染 failureInfo 失败: %v", err)
	}
	text := string(raw)
	want := []string{"category", "severity", "failedAt", "silentSeconds", "attempts", "hints", "advices", "detail"}
	pos := 0
	for _, key := range want {
		idx := strings.Index(text[pos:], "\""+key+"\":")
		if idx < 0 {
			t.Fatalf("failureInfo 缺键 %s 或顺序不对：%s", key, text)
		}
		pos += idx
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("解析 failureInfo 失败: %v", err)
	}
	if got["category"] != syncFailureCategoryAuthRejected {
		t.Fatalf("category 应为 authRejected，实际 %v", got["category"])
	}
	if got["attempts"] != float64(2) {
		t.Fatalf("attempts 应为 2，实际 %v", got["attempts"])
	}
	if got["silentSeconds"] != float64(90) {
		t.Fatalf("silentSeconds 应为 90，实际 %v", got["silentSeconds"])
	}
	if _, ok := got["hints"]; !ok {
		t.Fatalf("hints 恒存在（上游构造即 new ArrayList）")
	}
	if _, ok := got["advices"]; !ok {
		t.Fatalf("advices 恒存在（上游构造即 new ArrayList）")
	}
	if _, ok := got["detail"]; !ok {
		t.Fatalf("detail 恒存在（上游构造即 new KuboardSyncFailureDetail）")
	}
}

// TestSyncFailureInfoFailedAtPrefersLogTime 钉住 #89：failedAt 对齐上游
// SyncFailureAdvisor.of —— 优先 latestLog.createTime，只有它为零值（Java null
// 等价）时才回落 task.fullSyncEndTime。旧实现只要 FullSyncEndTime 非 nil 就覆盖，
// 导致增量失败时 failedAt/silentSeconds 用的是陈旧的全量结束时间。
func TestSyncFailureInfoFailedAtPrefersLogTime(t *testing.T) {
	now := time.Now()
	oldEnd := now.Add(-2 * time.Hour)
	task := &db.TableClusterSyncTask{ID: "t1", FullSyncEndTime: &oldEnd}
	created := now.Add(-2 * time.Minute)
	log := syncFailureLogPtr("l1", "t1", "incrementalSync", new(500), "", "boom", created)

	info := syncFailureInfoOf(log, task, "k3s43", 1, now)
	if got, _ := info.Get("failedAt"); got != clusterFormatTime(created) {
		t.Fatalf("failedAt = %v, want 日志时间 %v（fullSyncEndTime=%v 不得覆盖）",
			got, clusterFormatTime(created), clusterFormatTime(oldEnd))
	}
	if silent, _ := info.Get("silentSeconds"); silent != int64(120) {
		t.Fatalf("silentSeconds = %v, want 120", silent)
	}

	// createTime 为零值（Java null 等价）时才回落 FullSyncEndTime。
	zeroLog := syncFailureLogPtr("l2", "t1", "incrementalSync", new(500), "", "boom", time.Time{})
	info = syncFailureInfoOf(zeroLog, task, "k3s43", 1, now)
	if got, _ := info.Get("failedAt"); got != clusterFormatTime(oldEnd) {
		t.Fatalf("零值 createTime 应回落 fullSyncEndTime=%v，实际 %v", clusterFormatTime(oldEnd), got)
	}
}

// TestSyncFailureDetailMessageChain 钉住 detail.message 的取值链与 512 截断。
func TestSyncFailureDetailMessageChain(t *testing.T) {
	now := time.Now()
	task := &db.TableClusterSyncTask{ID: "t1"}

	// 1) status.message 优先
	body := "{\"message\":\"boom\",\"reason\":\"InternalError\",\"code\":500}"
	log := syncFailureLogPtr("l1", "t1", "fullSync", new(500), body, "stack-message", now)
	info := syncFailureInfoOf(log, task, "", 1, now)
	detail, _ := info.Get("detail")
	detailMap, _ := detail.(interface{ Get(string) (any, bool) })
	msg, _ := detailMap.Get("message")
	if msg != "boom" {
		t.Fatalf("detail.message 应取 status.message，实际 %v", msg)
	}

	// 2) status 无 message ⇒ 取 exception_message
	log = syncFailureLogPtr("l2", "t1", "fullSync", new(500), "{\"code\":500}", "exc-message", now)
	info = syncFailureInfoOf(log, task, "", 1, now)
	detail, _ = info.Get("detail")
	detailMap, _ = detail.(interface{ Get(string) (any, bool) })
	msg, _ = detailMap.Get("message")
	if msg != "exc-message" {
		t.Fatalf("detail.message 应取 exception_message，实际 %v", msg)
	}

	// 3) 超长截断到 512
	long := strings.Repeat("x", 600)
	log = syncFailureLogPtr("l3", "t1", "fullSync", new(500), "", long, now)
	info = syncFailureInfoOf(log, task, "", 1, now)
	detail, _ = info.Get("detail")
	detailMap, _ = detail.(interface{ Get(string) (any, bool) })
	msg, _ = detailMap.Get("message")
	if s, _ := msg.(string); len([]rune(s)) != syncFailureMaxMessageLength {
		t.Fatalf("detail.message 应截断到 512，实际 %d", len([]rune(s)))
	}

	// 4) 全空 ⇒ 上游 exceptionText 是**空串**（非 null）⇒ 输出 "message":""，
	//    不是省略该键（43 环境与原版对拍实测到的差异点）。
	log = syncFailureLogPtr("l4", "t1", "fullSync", new(410), "", "", now)
	info = syncFailureInfoOf(log, task, "", 1, now)
	detail, _ = info.Get("detail")
	detailMap, _ = detail.(*orderedmap.Map)
	msg, hasMsg := detailMap.Get("message")
	if !hasMsg {
		t.Fatalf("detail.message 键必须存在（上游空串也输出）")
	}
	if s, _ := msg.(string); s != "" {
		t.Fatalf("detail.message 应为空串，实际 %q", s)
	}
}

// TestSyncFailureResolveAttempts 钉住 attempts 的取值口径与「只对失败任务装配」。
func TestSyncFailureResolveAttempts(t *testing.T) {
	s := newDiagSyncTaskServices(t)
	now := time.Now()

	taskFailed := db.TableClusterSyncTask{ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "deployments", FullSyncStatus: "failed"}
	taskOK := db.TableClusterSyncTask{ID: "t2", ClusterID: "c1", K8sAPIGroup: "apps", K8sResourceName: "pods", FullSyncStatus: "success"}
	if err := s.DB.Create(&taskFailed).Error; err != nil {
		t.Fatalf("建任务失败: %v", err)
	}
	if err := s.DB.Create(&taskOK).Error; err != nil {
		t.Fatalf("建任务失败: %v", err)
	}

	// t1 两条 fullSync 失败日志（窗口内）⇒ attempts = 2
	for i := range 2 {
		log := syncFailureLogPtr("l"+string(rune('a'+i)), "t1", "fullSync", new(500), "", "boom", now.Add(-time.Duration(i+1)*time.Minute))
		if err := s.DB.Create(log).Error; err != nil {
			t.Fatalf("写日志失败: %v", err)
		}
	}
	// t2 是成功任务 ⇒ 不应装配 failureInfo
	log := syncFailureLogPtr("l9", "t2", "fullSync", new(500), "", "boom", now.Add(-time.Minute))
	if err := s.DB.Create(log).Error; err != nil {
		t.Fatalf("写日志失败: %v", err)
	}

	infos := s.syncFailureResolve([]db.TableClusterSyncTask{taskFailed, taskOK}, "k3s43", now)
	if len(infos) != 1 {
		t.Fatalf("只应对失败任务装配 failureInfo，实际 %d 条", len(infos))
	}
	info := infos["t1"]
	if info == nil {
		t.Fatalf("t1 应有 failureInfo")
	}
	attempts, _ := info.Get("attempts")
	if attempts != 2 {
		t.Fatalf("attempts 应为 2，实际 %v", attempts)
	}
}

// TestSyncFailureAttemptsOfFallback 钉住「无该 syncType ⇒ 取各 syncType 之和」。
func TestSyncFailureAttemptsOfFallback(t *testing.T) {
	if got := syncFailureAttemptsOf(nil, "fullSync"); got != 1 {
		t.Fatalf("无计数时 attempts 应为 1，实际 %d", got)
	}
	if got := syncFailureAttemptsOf(map[string]int{"fullSync": 3}, "fullSync"); got != 3 {
		t.Fatalf("命中 syncType 时 attempts 应为 3，实际 %d", got)
	}
	if got := syncFailureAttemptsOf(map[string]int{"fullSync": 2, "incrementalSync": 5}, "watch"); got != 7 {
		t.Fatalf("未命中 syncType 时 attempts 应取总和 7，实际 %d", got)
	}
}

// TestSyncPickImportFailureInfo 钉住「取失败时刻最晚的那条」。
func TestSyncPickImportFailureInfo(t *testing.T) {
	now := time.Now()
	t1 := db.TableClusterSyncTask{ID: "t1", FullSyncStatus: "failed"}
	t2 := db.TableClusterSyncTask{ID: "t2", FullSyncStatus: "failed"}
	t3 := db.TableClusterSyncTask{ID: "t3", FullSyncStatus: "success"}

	older := syncFailureInfoOf(syncFailureLogPtr("l1", "t1", "fullSync", new(500), "", "a", now.Add(-10*time.Minute)), &t1, "", 1, now)
	newer := syncFailureInfoOf(syncFailureLogPtr("l2", "t2", "fullSync", new(500), "", "b", now.Add(-2*time.Minute)), &t2, "", 1, now)
	success := syncFailureInfoOf(syncFailureLogPtr("l3", "t3", "fullSync", new(500), "", "c", now.Add(-time.Minute)), &t3, "", 1, now)

	picked := syncPickImportFailureInfo([]db.TableClusterSyncTask{t1, t2, t3}, map[string]*orderedmap.Map{
		"t1": older, "t2": newer, "t3": success,
	})
	if picked == nil {
		t.Fatalf("importFailureInfo 不应为 nil")
	}
	// 应挑 failedAt 最晚的那条（t2 的 message 是 b）。
	detail, _ := picked.Get("detail")
	detailMap, _ := detail.(*orderedmap.Map)
	msg, _ := detailMap.Get("message")
	if msg != "b" {
		t.Fatalf("importFailureInfo 应取 failedAt 最晚的一条（message=b），实际 %v", msg)
	}
}

// TestFullSyncRunRegistry 钉住登记簿的注册 / 进度 / 取消 / 过期判定。
func TestFullSyncRunRegistry(t *testing.T) {
	reg := newFullSyncRunRegistry()
	run := reg.register("c1", "pods")
	if reg.size() != 1 {
		t.Fatalf("登记后应有 1 条在飞运行，实际 %d", reg.size())
	}
	run.progress(120, 3)
	if run.processedCount() != 120 || run.pageCount() != 3 {
		t.Fatalf("进度应为 120/3，实际 %d/%d", run.processedCount(), run.pageCount())
	}
	run.addProcessed(1)
	if run.processedCount() != 121 {
		t.Fatalf("addProcessed 后应为 121，实际 %d", run.processedCount())
	}
	run.addObjectWritten(2)
	if run.objectsWrittenCount() != 2 {
		t.Fatalf("addObjectWritten 后应为 2，实际 %d", run.objectsWrittenCount())
	}
	fullSyncRuns.reset()
	if fullSyncRuns.size() != 0 {
		t.Fatalf("reset 后登记簿应为空")
	}
	if run.isStale(10) {
		t.Fatalf("刚有进展不应判 stale")
	}
	if run.isStale(0) {
		t.Fatalf("isStale(0) 应按 10 分钟兜底，刚有进展不算 stale")
	}

	// 同 key 再注册 ⇒ 上一轮被取消
	run2 := reg.register("c1", "pods")
	if !run.isCancelled() {
		t.Fatalf("同 key 再注册应取消上一轮")
	}
	if run2.isCancelled() {
		t.Fatalf("新轮不应被取消")
	}

	if !reg.cancel("c1", "pods") {
		t.Fatalf("cancel 应返回 true")
	}
	if reg.size() != 0 {
		t.Fatalf("cancel 后应无在飞运行")
	}

	// cancelCluster
	reg.register("c1", "pods")
	reg.register("c1", "services")
	reg.register("c2", "pods")
	if n := reg.cancelCluster("c1"); n != 2 {
		t.Fatalf("cancelCluster 应取消 2 条，实际 %d", n)
	}
	if reg.size() != 1 {
		t.Fatalf("c2 的运行应保留")
	}
}
