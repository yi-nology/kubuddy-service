package service

// ---------------------------------------------------------------------------
// 同步失败的分类与富化 —— 对齐上游 SyncFailureAdvisor（371 行）+ SyncFailureEnricher。
//
// 上游真相源：
//   - cn/kuboard/cluster/task/SyncFailureAdvisor.java:1-371
//     （classify / isClusterUnreachable / isAuthRejected / isPaginationExpired /
//      isClusterTimeout / isPayloadTooLarge / isDbWriteFailed / severityOf /
//      buildHints / buildAdvices / buildDetail / parseStatus / silentSeconds /
//      truncate）
//   - cn/kuboard/cluster/task/SyncFailureEnricher.java:29-199
//     （resolve / loadLatestFailedLogs / loadFailureCounts / attemptsOf /
//      isFailed / countFailingResources / pickImportFailureInfo）
//   - cn/kuboard/cluster/mapper/ClusterSyncLogMapper.java:22-30
//     （selectLatestFailedLogsByTaskIds 与 countRecentFailuresByTaskIds 的 SQL）
//   - cn/kuboard/cluster/model/KuboardSyncFailureInfo.java:1-30
//     （字段声明序：category / severity / failedAt / silentSeconds / attempts /
//      hints / advices / detail）
//   - cn/kuboard/cluster/model/KuboardSyncFailureHint.java:1-12
//     （code + params）
//   - cn/kuboard/cluster/model/KuboardSyncFailureDetail.java:1-13
//     （requestUrl / responseCode / message / logId / logTime）
//
// ⚠️ hints / advices / detail 三个字段在上游**恒非空**（构造即 new ArrayList /
//   new KuboardSyncFailureDetail）⇒ 即使列表为空也渲染成 []，字段不出现与否
//   只取决于对象本身为不为 nil。
// ---------------------------------------------------------------------------

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// 失败分类（对齐上游 SyncFailureAdvisor 的 CATEGORY_*）。
const (
	syncFailureCategoryClusterUnreachable = "clusterUnreachable"
	syncFailureCategoryAuthRejected       = "authRejected"
	syncFailureCategoryPaginationExpired  = "paginationExpired"
	syncFailureCategoryClusterTimeout     = "clusterTimeout"
	syncFailureCategoryUpstreamError      = "upstreamError"
	syncFailureCategoryPayloadTooLarge    = "payloadTooLarge"
	syncFailureCategoryDBWriteFailed      = "dbWriteFailed"
	syncFailureCategoryUnknown            = "unknown"
)

// 严重级别（对齐上游 SEVERITY_ERROR / SEVERITY_WARNING）。
const (
	syncFailureSeverityError   = "error"
	syncFailureSeverityWarning = "warning"
)

// 提示码（对齐上游 HINT_*）。
const (
	syncFailureHintNetwork        = "network"
	syncFailureHintClusterAddress = "clusterAddress"
	syncFailureHintSlowCluster    = "slowCluster"
	syncFailureHintHugeResource   = "hugeResource"
	syncFailureHintRateLimited    = "rateLimited"
	syncFailureHintHighChurn      = "highChurn"
	syncFailureHintUpstream       = "upstream"
	syncFailureHintCredentials    = "credentials"
	syncFailureHintPayload        = "payload"
	syncFailureHintDBPressure     = "dbPressure"
)

// syncFailureMaxMessageLength 对齐上游 MAX_MESSAGE_LENGTH = 512。
const syncFailureMaxMessageLength = 512

// syncFailureUnreachableMarkers 对齐上游 UNREACHABLE_MARKERS。
var syncFailureUnreachableMarkers = []string{
	"ResourceAccessException",
	"ConnectException",
	"UnknownHostException",
	"SSLHandshakeException",
	"HttpConnectTimeoutException",
	"SocketTimeoutException",
	"connection refused",
	"no route to host",
	"connect timed out",
	"read timed out",
}

// syncFailureDBMarkers 对齐上游 DB_FAILURE_MARKERS。
var syncFailureDBMarkers = []string{
	"SQLException",
	"CannotGetJdbcConnectionException",
	"CannotAcquireLockException",
	"DuplicateKeyException",
	"SQLIntegrityConstraintViolationException",
	"Deadlock",
	"Lock wait timeout",
	"Could not execute statement",
}

// syncFailureStatus 是上游 SyncFailureAdvisor.StatusPayload 的等价物。
type syncFailureStatus struct {
	Message *string
	Reason  *string
	Code    *int
}

// syncFailureParseStatus 对齐上游 parseStatus：响应体不是以 { 开头的 JSON ⇒ 按无 Status 处理。
//
// 上游用 KbObjectMapper.readObject(trimmed, Map.class) ⇒ 数字按 Number 处理；
// 这里用 json.Number 保留原始文本（Jackson 对 Integer/Double 的 String.valueOf
// 与原始字面量一致，例如 42 / 42.5）。
func syncFailureParseStatus(response *string) *syncFailureStatus {
	if response == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*response)
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	var raw map[string]any
	if err := decoder.Decode(&raw); err != nil || raw == nil {
		return nil
	}
	status := &syncFailureStatus{}
	if v, ok := raw["message"]; ok && v != nil {
		status.Message = syncFailureStringValue(v)
	}
	if v, ok := raw["reason"]; ok && v != nil {
		status.Reason = syncFailureStringValue(v)
	}
	if v, ok := raw["code"]; ok && v != nil {
		if num, ok := v.(json.Number); ok {
			if i, err := num.Int64(); err == nil {
				code := int(i)
				status.Code = &code
			}
		}
	}
	return status
}

// syncFailureStringValue 把 JSON 值转成字符串（对齐上游 String.valueOf）。
func syncFailureStringValue(v any) *string {
	switch t := v.(type) {
	case string:
		s := t
		return &s
	case json.Number:
		s := t.String()
		return &s
	case bool:
		s := strconv.FormatBool(t)
		return &s
	default:
		s := fmt.Sprint(t)
		return &s
	}
}

// syncFailureExceptionText 对齐上游 exceptionText：异常消息 + 换行 + 异常栈。
func syncFailureExceptionText(log *db.TableClusterSyncTaskLog) string {
	if log == nil {
		return ""
	}
	var sb strings.Builder
	if log.ExceptionMessage != nil {
		sb.WriteString(*log.ExceptionMessage)
	}
	if log.ExceptionStack != nil {
		sb.WriteString("\n")
		sb.WriteString(*log.ExceptionStack)
	}
	return sb.String()
}

// syncFailureLower 对齐上游 lower（null ⇒ 空串）。
func syncFailureLower(v string) string {
	return strings.ToLower(v)
}

// syncFailureReasonOf 取 status.reason（可能为 nil）。
func syncFailureReasonOf(status *syncFailureStatus) string {
	if status == nil || status.Reason == nil {
		return ""
	}
	return *status.Reason
}

// syncFailureIsClusterUnreachable 对齐上游 isClusterUnreachable。
func syncFailureIsClusterUnreachable(responseCode *int, responseBody *string, exceptionText string) bool {
	text := syncFailureLower(exceptionText)
	for _, marker := range syncFailureUnreachableMarkers {
		if strings.Contains(text, syncFailureLower(marker)) {
			return true
		}
	}
	noResponse := (responseCode == nil || *responseCode == 0) &&
		(responseBody == nil || strings.TrimSpace(*responseBody) == "")
	return noResponse && strings.Contains(text, "ioexception")
}

// syncFailureIsAuthRejected 对齐上游 isAuthRejected。
func syncFailureIsAuthRejected(responseCode *int, reason string) bool {
	if responseCode == nil || (*responseCode != 401 && *responseCode != 403) {
		return syncFailureLower(reason) == "unauthorized" || syncFailureLower(reason) == "forbidden"
	}
	return true
}

// syncFailureIsPaginationExpired 对齐上游 isPaginationExpired。
func syncFailureIsPaginationExpired(responseCode *int, reason string, responseBody *string, exceptionText string) bool {
	if responseCode != nil && *responseCode == 410 {
		return true
	}
	if syncFailureLower(reason) == "expired" {
		return true
	}
	if responseCode != nil && *responseCode == 504 {
		return syncFailureIsResourceVersionTooLargeBody(responseBody) ||
			syncFailureIsResourceVersionTooLargeBody(&exceptionText)
	}
	return false
}

// syncFailureIsResourceVersionTooLargeBody 对齐上游 isResourceVersionTooLargeBody。
func syncFailureIsResourceVersionTooLargeBody(body *string) bool {
	if body == nil {
		return false
	}
	return strings.Contains(*body, "ResourceVersionTooLarge") ||
		strings.Contains(*body, "Too large resource version")
}

// syncFailureIsClusterTimeout 对齐上游 isClusterTimeout。
func syncFailureIsClusterTimeout(responseCode *int, reason string) bool {
	if responseCode == nil || (*responseCode != 504 && *responseCode != 429) {
		return syncFailureLower(reason) == "timeout" || syncFailureLower(reason) == "toomanyrequests"
	}
	return true
}

// syncFailureIsPayloadTooLarge 对齐上游 isPayloadTooLarge。
func syncFailureIsPayloadTooLarge(responseCode *int, reason string) bool {
	if responseCode != nil && *responseCode == 413 {
		return true
	}
	return syncFailureLower(reason) == "requestentitytoolarge"
}

// syncFailureIsDBWriteFailed 对齐上游 isDbWriteFailed。
func syncFailureIsDBWriteFailed(responseCode *int, exceptionText string) bool {
	if responseCode != nil && *responseCode != 0 {
		return false
	}
	text := syncFailureLower(exceptionText)
	for _, marker := range syncFailureDBMarkers {
		if strings.Contains(text, syncFailureLower(marker)) {
			return true
		}
	}
	return false
}

// syncFailureClassify 对齐上游 classify：判定顺序不可调换。
func syncFailureClassify(responseCode *int, status *syncFailureStatus, responseBody *string, exceptionText string) string {
	reason := syncFailureReasonOf(status)
	switch {
	case syncFailureIsClusterUnreachable(responseCode, responseBody, exceptionText):
		return syncFailureCategoryClusterUnreachable
	case syncFailureIsAuthRejected(responseCode, reason):
		return syncFailureCategoryAuthRejected
	case syncFailureIsPaginationExpired(responseCode, reason, responseBody, exceptionText):
		return syncFailureCategoryPaginationExpired
	case syncFailureIsClusterTimeout(responseCode, reason):
		return syncFailureCategoryClusterTimeout
	case responseCode != nil && *responseCode >= 500:
		return syncFailureCategoryUpstreamError
	case syncFailureIsPayloadTooLarge(responseCode, reason):
		return syncFailureCategoryPayloadTooLarge
	case syncFailureIsDBWriteFailed(responseCode, exceptionText):
		return syncFailureCategoryDBWriteFailed
	default:
		return syncFailureCategoryUnknown
	}
}

// syncFailureSeverityOf 对齐上游 severityOf。
func syncFailureSeverityOf(category string) string {
	switch category {
	case syncFailureCategoryClusterUnreachable, syncFailureCategoryAuthRejected, syncFailureCategoryDBWriteFailed:
		return syncFailureSeverityError
	default:
		return syncFailureSeverityWarning
	}
}

// syncFailureHint 造一个提示对象（code + params）。
func syncFailureHint(code string, params *orderedmap.Map) *orderedmap.Map {
	if params == nil {
		params = orderedmap.New()
	}
	return orderedmap.New().Put("code", code).Put("params", params)
}

// syncFailureAdvice 造一条建议对象（code / level / actionPath / params）。
func syncFailureAdvice(code, level, actionPath string, params *orderedmap.Map) *orderedmap.Map {
	if params == nil {
		params = orderedmap.New()
	}
	item := orderedmap.New().Put("code", code).Put("level", level)
	if actionPath != "" {
		item.Put("actionPath", actionPath)
	}
	return item.Put("params", params)
}

// syncFailureHugeResourceHint 对齐上游 addHugeResourceHint。
func syncFailureHugeResourceHint(task *db.TableClusterSyncTask) *orderedmap.Map {
	if task == nil {
		return nil
	}
	params := orderedmap.New().
		Put("resource", task.K8sResourceName).
		Put("apiGroup", task.K8sAPIGroup)
	if task.ObjectCount > 0 {
		params.Put("objectCount", task.ObjectCount)
	}
	return syncFailureHint(syncFailureHintHugeResource, params)
}

// syncFailureBuildHints 对齐上游 buildHints。
func syncFailureBuildHints(category string, task *db.TableClusterSyncTask, responseCode *int) []any {
	hints := []any{}
	switch category {
	case syncFailureCategoryClusterUnreachable:
		hints = append(hints, syncFailureHint(syncFailureHintNetwork, nil),
			syncFailureHint(syncFailureHintClusterAddress, nil))
	case syncFailureCategoryAuthRejected:
		hints = append(hints, syncFailureHint(syncFailureHintCredentials, nil))
	case syncFailureCategoryPaginationExpired:
		hints = append(hints, syncFailureHint(syncFailureHintHighChurn, nil))
		if hint := syncFailureHugeResourceHint(task); hint != nil {
			hints = append(hints, hint)
		}
	case syncFailureCategoryClusterTimeout:
		if responseCode != nil && *responseCode == 429 {
			hints = append(hints, syncFailureHint(syncFailureHintRateLimited, nil))
		} else {
			hints = append(hints, syncFailureHint(syncFailureHintSlowCluster, nil))
		}
		if hint := syncFailureHugeResourceHint(task); hint != nil {
			hints = append(hints, hint)
		}
	case syncFailureCategoryUpstreamError:
		hints = append(hints, syncFailureHint(syncFailureHintUpstream, nil))
	case syncFailureCategoryPayloadTooLarge:
		hints = append(hints, syncFailureHint(syncFailureHintPayload, nil))
		if hint := syncFailureHugeResourceHint(task); hint != nil {
			hints = append(hints, hint)
		}
	case syncFailureCategoryDBWriteFailed:
		hints = append(hints, syncFailureHint(syncFailureHintDBPressure, nil))
	}
	return hints
}

// syncFailureBuildAdvices 对齐上游 buildAdvices。
func syncFailureBuildAdvices(category string, task *db.TableClusterSyncTask, clusterName string, attempts int) []any {
	advices := []any{}
	clusterID := ""
	apiGroup := ""
	resource := ""
	if task != nil {
		clusterID = task.ClusterID
		apiGroup = task.K8sAPIGroup
		resource = task.K8sResourceName
	}
	clusterEditPath := ""
	if clusterID != "" {
		clusterEditPath = "/cluster/clusters/" + clusterID + "/edit"
	}
	switch category {
	case syncFailureCategoryClusterUnreachable:
		advices = append(advices, syncFailureClusterAdvice("checkClusterConnection", clusterEditPath, clusterID, clusterName))
	case syncFailureCategoryAuthRejected:
		advices = append(advices, syncFailureClusterAdvice("updateCredentials", clusterEditPath, clusterID, clusterName))
	case syncFailureCategoryClusterTimeout:
		advices = append(advices,
			syncFailureAdvice("retryLater", "recommended", "", orderedmap.New().Put("attempts", attempts)),
			syncFailureAdvice("switchToNocache", "optional", "/config/systemconfigs?tab=00000000200",
				orderedmap.New().Put("apiGroup", apiGroup).Put("resource", resource)))
	case syncFailureCategoryPaginationExpired:
		advices = append(advices, syncFailureAdvice("retryLater", "recommended", "", orderedmap.New().Put("attempts", attempts)))
	case syncFailureCategoryUpstreamError:
		advices = append(advices, syncFailureAdvice("retryLater", "recommended", "", orderedmap.New().Put("attempts", attempts)))
	case syncFailureCategoryPayloadTooLarge:
		advices = append(advices, syncFailureAdvice("reducePageSize", "optional", "/config/systemconfigs?tab=00000000200",
			orderedmap.New().Put("apiGroup", apiGroup).Put("resource", resource)))
	case syncFailureCategoryDBWriteFailed:
		advices = append(advices, syncFailureAdvice("raiseDbCapacity", "recommended", "", nil))
	default:
		advices = append(advices, syncFailureAdvice("checkSyncLogs", "recommended", "", nil))
	}
	return advices
}

// syncFailureClusterAdvice 对齐上游 clusterAdvice。
func syncFailureClusterAdvice(code, actionPath, clusterID, clusterName string) *orderedmap.Map {
	params := orderedmap.New()
	if clusterID != "" {
		params.Put("clusterId", clusterID)
	}
	if clusterName != "" {
		params.Put("clusterName", clusterName)
	}
	return syncFailureAdvice(code, "recommended", actionPath, params)
}

// syncFailureBuildDetail 对齐上游 buildDetail。
func syncFailureBuildDetail(log *db.TableClusterSyncTaskLog, status *syncFailureStatus, exceptionText string) *orderedmap.Map {
	detail := orderedmap.New()
	if log.RequestURL != nil {
		detail.Put("requestUrl", *log.RequestURL)
	}
	if log.ResponseCode != nil {
		detail.Put("responseCode", *log.ResponseCode)
	}
	message := ""
	if status != nil && status.Message != nil {
		message = *status.Message
	}
	if strings.TrimSpace(message) == "" && log.ExceptionMessage != nil {
		message = *log.ExceptionMessage
	}
	if strings.TrimSpace(message) == "" {
		message = exceptionText
	}
	// 上游：message 的取值链是 status.message → exceptionMessage → exceptionText，
	// 最后一步的 exceptionText **永不为 null**（两个可空字段都空时是空串）
	// ⇒ Jackson NON_NULL 也不会省略 ⇒ **空串也要输出**（实测原版输出 "message":""）。
	detail.Put("message", syncFailureTruncate(message))
	if log.ID != "" {
		detail.Put("logId", log.ID)
	}
	detail.Put("logTime", clusterFormatTime(log.CreateTime))
	return detail
}

// syncFailureTruncate 对齐上游 truncate：超长截到 512（空串原样返回）。
func syncFailureTruncate(message string) string {
	runes := []rune(message)
	if len(runes) <= syncFailureMaxMessageLength {
		return message
	}
	return string(runes[:syncFailureMaxMessageLength])
}

// syncFailureSilentSeconds 对齐上游 silentSeconds（失败到现在的秒数，下限 0）。
func syncFailureSilentSeconds(failedAt time.Time, now time.Time) int64 {
	seconds := int64(now.Sub(failedAt).Seconds())
	return max(seconds, int64(0))
}

// syncFailureInfoOf 对齐上游 SyncFailureAdvisor.of：装配 failureInfo。
func syncFailureInfoOf(log *db.TableClusterSyncTaskLog, task *db.TableClusterSyncTask,
	clusterName string, attempts int, now time.Time) *orderedmap.Map {
	if log == nil {
		return nil
	}
	status := syncFailureParseStatus(log.Response)
	exceptionText := syncFailureExceptionText(log)
	category := syncFailureClassify(log.ResponseCode, status, log.Response, exceptionText)

	// 上游 failedAt：latestLog.getCreateTime() 优先，为 null 时**才**回落
	// task.getFullSyncEndTime()（#89：此前实现写反——只要 FullSyncEndTime 非 nil
	// 就覆盖掉本次失败日志时间，导致 failedAt/silentSeconds 用的是陈旧全量结束时间）。
	// 日志行的 create_time 是 NOT NULL ⇒ 实际只有 CreateTime 零值时回落。
	failedAt := log.CreateTime
	if failedAt.IsZero() && task != nil && task.FullSyncEndTime != nil {
		failedAt = *task.FullSyncEndTime
	}

	attemptCount := max(attempts, 1)

	info := orderedmap.New().
		Put("category", category).
		Put("severity", syncFailureSeverityOf(category))
	info.Put("failedAt", clusterFormatTime(failedAt))
	info.Put("silentSeconds", syncFailureSilentSeconds(failedAt, now))
	info.Put("attempts", attemptCount)
	info.Put("hints", syncFailureBuildHints(category, task, log.ResponseCode))
	info.Put("advices", syncFailureBuildAdvices(category, task, clusterName, attemptCount))
	info.Put("detail", syncFailureBuildDetail(log, status, exceptionText))
	return info
}

// syncFailureResolve 对齐上游 SyncFailureEnricher.resolve：
// 只对**失败**的任务取最近一条失败日志，装配 failureInfo。
func (s *Services) syncFailureResolve(tasks []db.TableClusterSyncTask, clusterName string, now time.Time) map[string]*orderedmap.Map {
	result := map[string]*orderedmap.Map{}
	if len(tasks) == 0 {
		return result
	}
	taskIDs := make([]string, 0, len(tasks))
	for i := range tasks {
		if tasks[i].ID != "" && syncTaskIsFailed(&tasks[i]) {
			taskIDs = append(taskIDs, tasks[i].ID)
		}
	}
	if len(taskIDs) == 0 {
		return result
	}
	latest := s.latestFailedLogsByTaskIDs(taskIDs)
	if len(latest) == 0 {
		return result
	}
	counts := s.syncFailureCountRecentFailures(taskIDs, now)
	for i := range tasks {
		task := &tasks[i]
		log := latest[task.ID]
		if log == nil {
			continue
		}
		attempts := syncFailureAttemptsOf(counts[task.ID], log.SyncType)
		if info := syncFailureInfoOf(log, task, clusterName, attempts, now); info != nil {
			result[task.ID] = info
		}
	}
	return result
}

// syncFailureAttemptsOf 对齐上游 attemptsOf。
func syncFailureAttemptsOf(countsBySyncType map[string]int, syncType string) int {
	if len(countsBySyncType) == 0 {
		return 1
	}
	if v, ok := countsBySyncType[syncType]; ok {
		return max(v, 1)
	}
	sum := 0
	for _, v := range countsBySyncType {
		sum += v
	}
	return max(sum, 1)
}

// syncFailureCountRecentFailures 对齐上游 loadFailureCounts：
// 统计窗口内的失败条数（按 task_id + sync_type 分组）。
func (s *Services) syncFailureCountRecentFailures(taskIDs []string, now time.Time) map[string]map[string]int {
	result := map[string]map[string]int{}
	if len(taskIDs) == 0 {
		return result
	}
	windowMinutes := s.Conf.ClusterSyncDegradeWindowMinutes()
	since := now.Add(-time.Duration(windowMinutes) * time.Minute)

	type countRow struct {
		TaskID       string
		SyncType     string
		FailureCount int
	}
	var rows []countRow
	if err := s.DB.Model(&db.TableClusterSyncTaskLog{}).
		Select("cluster_sync_task_id AS task_id, sync_type, COUNT(*) AS failure_count").
		Where("create_time > ?", since).
		Where("(response_code >= 400 OR exception_message IS NOT NULL)").
		Where("cluster_sync_task_id IN ?", taskIDs).
		Group("cluster_sync_task_id, sync_type").
		Scan(&rows).Error; err != nil {
		return result
	}
	for _, row := range rows {
		if row.TaskID == "" {
			continue
		}
		if result[row.TaskID] == nil {
			result[row.TaskID] = map[string]int{}
		}
		result[row.TaskID][row.SyncType] += row.FailureCount
	}
	return result
}

// syncPickImportFailureInfo 对齐上游 pickImportFailureInfo：
// 在**失败**任务里挑失败时刻最晚的那条 failureInfo（上游按 task id 排序后遍历）。
func syncPickImportFailureInfo(tasks []db.TableClusterSyncTask, failureInfos map[string]*orderedmap.Map) *orderedmap.Map {
	if len(failureInfos) == 0 {
		return nil
	}
	candidates := make([]string, 0, len(failureInfos))
	for i := range tasks {
		if tasks[i].ID == "" || !syncTaskIsFailed(&tasks[i]) {
			continue
		}
		if _, ok := failureInfos[tasks[i].ID]; ok {
			candidates = append(candidates, tasks[i].ID)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Strings(candidates)
	var latest *orderedmap.Map
	var latestAt *time.Time
	for _, id := range candidates {
		info := failureInfos[id]
		if info == nil {
			continue
		}
		at := syncFailureFailedAtOf(info)
		if at == nil {
			continue
		}
		if latest == nil || latestAt == nil || at.After(*latestAt) {
			latest = info
			latestAt = at
		}
	}
	return latest
}

// syncFailureFailedAtOf 从已装配的 failureInfo 里取回 failedAt（便于挑「最晚」）。
func syncFailureFailedAtOf(info *orderedmap.Map) *time.Time {
	if info == nil {
		return nil
	}
	v, ok := info.Get("failedAt")
	if !ok {
		return nil
	}
	s, ok := v.(string)
	if !ok || s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}
