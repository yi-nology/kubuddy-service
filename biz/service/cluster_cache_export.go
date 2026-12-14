// 集群缓存导出（CSV）。
//
// POST /api/cluster.kuboard.cn/v4/cluster-cache/export
//
// 上游真相源（cn/kuboard/cluster/cache/export/）：
//
//	控制器：  ClusterCacheExportController.java:44-78（响应头）+ :80-124（4 个 @ExceptionHandler）
//	服务：    ClusterCacheExportService.java:56-101（export）/:103-196（doExport）
//	          ClusterCacheExportService.java:198-241（fetchNodes）
//	          ClusterCacheExportService.java:243-283（fetchFromCache）
//	          ClusterCacheExportService.java:285-330（fetchDirect）
//	          ClusterCacheExportService.java:332-360（toRow）/:362-374（comparator）
//	列白名单：ExportColumns.java:9-35
//	CSV：    CsvWriter.java:8-79
//	投影：   ExportProjector.java / NodeExportProjector.java /
//	        PodExportProjector.java / DeploymentExportProjector.java
//	取值：   ExportValues.java
//
// ⚠️ 响应**不是** JSON 信封：成功时直接回 text/csv 正文 + 导出专用响应头
//
//	（X-Kuboard-Exported-Rows / X-Kuboard-Truncated / X-Kuboard-Skipped-Scopes …）。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"
	"gorm.io/gorm"

	model_cluster "github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册导出路由。
func init() {
	Register("ClusterCacheExportController.export", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().exportClusterCache(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 导出常量（对齐原 ExportColumns / ClusterCacheExportService）
// ---------------------------------------------------------------------------

// exportMaxRows 是导出行数上限（对齐原 ExportColumns.MAX_ROWS）。
const exportMaxRows = 10000

// exportFetchChunkSize 是分块拉取大小（对齐原 ExportColumns.FETCH_CHUNK_SIZE）。
const exportFetchChunkSize = 1000

// exportSkippedDetailLimit 是跳过 scope 明细最多列出的条数（对齐原 SKIPPED_DETAIL_LIMIT）。
const exportSkippedDetailLimit = 5

// exportColumnNodes / exportColumnPods / exportColumnDeployments 是三张列白名单
// （对齐原 ExportColumns.NODES / PODS / DEPLOYMENTS，**顺序即 CSV 列序**）。
var (
	exportColumnNodes = []string{
		"name", "cluster", "status", "roles", "cordon", "internalIp",
		"kubeletVersion", "osImage", "kernelVersion", "containerRuntime",
		"architecture", "cpuCapacity", "cpuAllocatable", "memoryCapacity",
		"memoryAllocatable", "podsCapacity", "podsAllocatable", "labels",
		"taints", "podCidr", "providerId", "creationTimestamp",
	}
	exportColumnPods = []string{
		"name", "cluster", "namespace", "status", "restarts", "node",
		"podIp", "qos", "images", "creationTimestamp",
	}
	exportColumnDeployments = []string{
		"name", "cluster", "namespace", "ready", "updated", "available",
		"images", "strategy", "creationTimestamp",
	}
)

// acceptsTextCSV 判断请求的 Accept 头是否接受 text/csv。
//
// 对齐 Spring 的内容协商（MediaType.isCompatibleWith 忽略参数）：
//
//	· 无 Accept 头 ⇒ 视作 */* ⇒ 接受；
//	· */* 与 text/* ⇒ 接受；
//	· text/csv ⇒ 接受（charset 参数不参与比较）；
//	· 多个候选里**任一**兼容即接受；
//	· 其它 ⇒ 不接受。
func acceptsTextCSV(c *app.RequestContext) bool {
	accept := strings.TrimSpace(string(c.GetHeader("Accept")))
	if accept == "" {
		return true
	}
	for part := range strings.SplitSeq(accept, ",") {
		mt := strings.TrimSpace(part)
		if i := strings.IndexByte(mt, ';'); i >= 0 {
			mt = strings.TrimSpace(mt[:i])
		}
		// Spring 的 MediaType 解析对 type/subtype **大小写不敏感**。
		switch strings.ToLower(mt) {
		case "*/*", "text/*", "text/csv":
			return true
		}
	}
	return false
}

// exportFieldLabels 是字段错误文案表（对齐原 ClusterCacheExportController.FIELD_LABELS）。
var exportFieldLabels = map[string]string{
	"apiGroup": "API 组（apiGroup）",
	"resource": "资源名",
	"columns":  "导出列",
}

// ---------------------------------------------------------------------------
// 入口
// ---------------------------------------------------------------------------

// exportClusterCache 实现 POST /api/cluster.kuboard.cn/v4/cluster-cache/export。
//
// 对齐原 ClusterCacheExportController.export：
//   - 参数校验失败 ⇒ 400「导出参数不合法：…」（**不写审计**，原版校验在
//     @ExceptionHandler 里，服务根本没被调用）；
//   - 业务失败 ⇒ 对应状态码 + 原版文案（**写审计**，原版 service.export 捕获后 rethrow）；
//   - 成功 ⇒ 200 + text/csv 正文 + 导出响应头。
func (s *Services) exportClusterCache(ctx context.Context, c *app.RequestContext, req any) {
	// ⚠️ 内容协商先于一切（对齐上游 @PostMapping(produces = "text/csv;charset=UTF-8")，
	//    见 cn/kuboard/cluster/cache/export/ClusterCacheExportController.java:64-68）：
	//    Spring 在**映射阶段**按 produces 协商 Accept，协商失败 ⇒ 直接 406，
	//    **不进方法体** ⇒ 参数校验、业务逻辑都轮不到。
	//    实测原版（v4.3.7.1）：Accept: application/json ⇒ 406 +
	//    application/problem+json，detail = "Acceptable representations: [text/csv;charset=UTF-8]."
	//    （此时请求体本身是非法的，**仍然**是 406 ⇒ 证明 406 早于校验）。
	if !acceptsTextCSV(c) {
		problem.Write(c, http.StatusNotAcceptable, "Not Acceptable",
			"Acceptable representations: [text/csv;charset=UTF-8].")
		return
	}
	r, ok := req.(*model_cluster.ClusterCacheExportControllerExportReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if msg := exportValidationMessage(c, r); msg != "" {
		response.Fail(c, http.StatusBadRequest, msg)
		return
	}

	res, audit, err := s.doExport(ctx, c, r)
	if err != nil {
		status := http.StatusInternalServerError
		if kb, ok := errors.AsType[*kbError](err); ok {
			status = kb.status
		}
		s.auditExportEvent(ctx, r, audit, status)
		writeKBError(c, err)
		return
	}
	s.auditExportEvent(ctx, r, audit, http.StatusOK)

	// ⚠️ 这里**不能**用 response.OK：成功响应是 CSV 正文，不是 JSON 信封。
	//    响应头逐条对齐原 ClusterCacheExportController.export:56-72。
	extra := [][2]string{
		{"Content-Disposition", "attachment; filename*=UTF-8''" + javaURLEncode(res.fileName)},
		{"X-Kuboard-Exported-Rows", strconv.Itoa(res.rowCount)},
		{"X-Kuboard-Truncated", strconv.FormatBool(res.truncated)},
		{"X-Kuboard-Skipped-Scopes", strconv.Itoa(res.skippedScopes)},
	}
	if res.skippedDetail != "" {
		extra = append(extra, [2]string{"X-Kuboard-Skipped-Scopes-Detail", res.skippedDetail})
	}
	extra = append(extra, [2]string{
		"Access-Control-Expose-Headers",
		"Content-Disposition,X-Kuboard-Exported-Rows,X-Kuboard-Truncated," +
			"X-Kuboard-Skipped-Scopes,X-Kuboard-Skipped-Scopes-Detail",
	})
	response.Emit(c, response.Shape{
		Status: http.StatusOK,
		CT:     "text/csv;charset=UTF-8",
		Vary:   "accept-encoding",
		Body:   res.csv,
		Mode:   response.ModeCL,
		Extra:  extra,
	})
}

// exportResult 是一次导出的产物（对齐原 ClusterCacheExportResult）。
type exportResult struct {
	csv           []byte
	rowCount      int
	truncated     bool
	skippedScopes int
	skippedDetail string
	columns       []string
	fileName      string
}

// exportAuditContext 是审计用的中间态（对齐原 ExportContext）。
type exportAuditContext struct {
	resolvedScopes []string
	rows           int
	skipped        int
	truncated      bool
	columns        []string
}

// doExport 跑完整导出流程（对齐原 ClusterCacheExportService.doExport）。
//
// 返回 (结果, 审计上下文, 错误)。错误一律是 *kbError（带 HTTP 状态码）。
func (s *Services) doExport(ctx context.Context, c *app.RequestContext, r *model_cluster.ClusterCacheExportControllerExportReq) (*exportResult, *exportAuditContext, error) {
	auditCtx := &exportAuditContext{}

	apiGroup := strings.TrimSpace(r.ApiGroup)
	resource := strings.TrimSpace(r.Resource)
	namespaced := r.Namespaced

	filters := r.Filters
	if filters == nil {
		filters = &model_cluster.Filters{}
	}

	projector, ok := exportProjectorOf(apiGroup, resource)
	if !ok {
		return nil, auditCtx, newKBError(http.StatusBadRequest,
			"不支持导出的资源 "+apiGroup+"/"+resource+"，首版支持：nodes / pods / deployments")
	}

	// 列白名单过滤：不在白名单里的 key 被**忽略**（原版只 debug 日志）；
	// 一个都没命中 ⇒ 400。
	columns, headers, headerByKey := exportColumnPlan(projector, r.Columns)
	if len(headerByKey) == 0 {
		return nil, auditCtx, newKBError(http.StatusBadRequest,
			"导出列 key 都不在 "+resource+" 的白名单内："+exportKeysOf(r.Columns))
	}

	limit := exportLimit(c, r)
	orderBy := filters.OrderBy
	if orderBy == "" {
		orderBy = "name"
	}
	name := exportBlankToNull(filters.Name)
	clusterID := exportBlankToNull(r.ClusterId)

	// nodes 资源的三个筛选器**先做语法校验**（原版在 doExport 里就 parse，
	// 非法 ⇒ KuboardException(400)）。
	var labelSel *labelSelector
	var taintSel *taintSelector
	var statusFilter nodeStatusFilter
	if resource == "nodes" {
		var err error
		if labelSel, err = parseLabelSelector(filters.LabelSelector); err != nil {
			return nil, auditCtx, err
		}
		if taintSel, err = parseTaintSelector(filters.TaintSelector); err != nil {
			return nil, auditCtx, err
		}
		if statusFilter, err = parseNodeStatusFilter(filters.NodeStatus); err != nil {
			return nil, auditCtx, err
		}
	}

	createTimeStart, err := exportParseTime(filters.CreateTimeStart)
	if err != nil {
		return nil, auditCtx, err
	}
	createTimeEnd, err := exportParseTime(filters.CreateTimeEnd)
	if err != nil {
		return nil, auditCtx, err
	}

	// scope 解析：请求的 scopes 与授权 scope 求交。
	requestedScopes := exportNormalizeScopes(r.Scopes, namespaced)
	var scopeRequest []string
	if len(requestedScopes) > 0 {
		scopeRequest = requestedScopes
	}
	scopes, err := s.resolveQueryScopes(ctx, apiGroup, resource, namespaced, scopeRequest)
	if err != nil {
		return nil, auditCtx, newKBError(http.StatusInternalServerError, err.Error())
	}
	auditCtx.resolvedScopes = exportScopeKeys(scopes)
	if len(scopes) == 0 {
		if len(requestedScopes) == 0 {
			return nil, auditCtx, newKBError(http.StatusForbidden,
				"当前用户没有 "+resource+" 的列表权限")
		}
		return nil, auditCtx, newKBError(http.StatusForbidden,
			"请求的范围都没有 "+resource+" 的列表权限："+strings.Join(requestedScopes, ","))
	}

	// 被跳过的 scope = 请求的 − 授权的（保持请求顺序）。
	skipped := []string{}
	for _, scope := range requestedScopes {
		if !scopes[scope] {
			skipped = append(skipped, scope)
		}
	}
	if len(skipped) > 0 {
		logx.Warn("导出跳过无权限 scope", "count", len(skipped), "scopes", skipped)
	}

	expansion := s.expandExportScopes(scopes, namespaced, clusterID)
	cached := s.shouldCacheResource(apiGroup, resource)

	// 取数用的 scope 列表 = **已授权的** scope（对齐原 scopeList = new
	// ArrayList<>(resolvedScopes)）；三个取数路径内部会再解析一次（幂等）。
	scopeList := exportScopeKeys(scopes)

	var rows []*exportRow
	switch {
	case resource == "nodes" && cached:
		rows, err = s.fetchExportNodes(ctx, expansion, apiGroup, resource, namespaced, name,
			clusterID, scopeList, orderBy, labelSel, taintSel, statusFilter, projector, columns, limit)
	case cached:
		rows, err = s.fetchExportFromCache(ctx, apiGroup, resource, namespaced, name, clusterID,
			scopeList, createTimeStart, createTimeEnd, projector, columns, limit)
	default:
		rows, err = s.fetchExportDirect(expansion, apiGroup, resource, namespaced, name,
			filters.LabelSelector, projector, columns, limit)
	}
	if err != nil {
		return nil, auditCtx, err
	}

	sortExportRows(rows, orderBy)
	// 原版导出的四个范围里，「已选 N 项」「当前页 N 行」两档是**前端拼 CSV**。
	// 复刻端改成**服务端**按 id / 页码切片：列序与取值仍走服务端白名单投影，
	// 取数口径与原版一致（同 scope + 同 filters + 同 orderBy）⇒ CSV 结果等价。
	rows = applyExportSlice(rows, r.RowIds, r.PageNum, r.PageSize)
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}

	auditCtx.rows = len(rows)
	auditCtx.skipped = len(skipped)
	auditCtx.truncated = truncated
	auditCtx.columns = columns

	skippedDetail := ""
	if len(skipped) > 0 {
		if len(skipped) > exportSkippedDetailLimit {
			skipped = skipped[:exportSkippedDetailLimit]
		}
		skippedDetail = strings.Join(skipped, ",")
	}

	return &exportResult{
		csv:           exportCSV(headers, rows, len(r.RowIds) > 0 || r.PageSize > 0),
		rowCount:      len(rows),
		truncated:     truncated,
		skippedScopes: len(skipped),
		skippedDetail: skippedDetail,
		columns:       columns,
		fileName:      exportFileName(resource, clusterID, expansion),
	}, auditCtx, nil
}

// exportValidationMessage 复刻原 @Valid 校验（对齐原 ClusterCacheExportController
// 的 MethodArgumentNotValidException 处理与 describeFieldErrors / describeField）。
//
// 返回空串表示通过。校验顺序对齐原 bean 字段声明序：apiGroup → resource → columns。
func exportValidationMessage(c *app.RequestContext, r *model_cluster.ClusterCacheExportControllerExportReq) string {
	details := []string{}
	nulls := exportBodyNullFields(c)
	if nulls["apiGroup"] {
		details = append(details, exportFieldLabel("apiGroup")+"不能为空")
	}
	if r.Resource == "" {
		details = append(details, exportFieldLabel("resource")+"不能为空")
	}
	if len(r.Columns) == 0 {
		details = append(details, exportFieldLabel("columns")+"不能为空")
	} else {
		for _, col := range r.Columns {
			if col == nil || col.Key == "" {
				details = append(details, exportFieldLabel("columns")+"中的 key 不能为空")
				break
			}
		}
	}
	if len(details) == 0 {
		return ""
	}
	return "导出参数不合法：" + strings.Join(details, "；")
}

// exportFieldLabel 返回字段的中文标签（对齐原 describeField）。
func exportFieldLabel(field string) string {
	if label, ok := exportFieldLabels[field]; ok {
		return label
	}
	return field
}

// exportBodyNullFields 找出请求体里**显式为 null** 的字段。
//
// ⚠️ 上游 apiGroup 标注 @NotNull、但字段初值是 "" ⇒ 「键缺席」合法、
//
//	「显式 null」才触发校验；限流参数 limit 同理需要区分「缺席」与「0」。
func exportBodyNullFields(c *app.RequestContext) map[string]bool {
	out := map[string]bool{}
	raw := c.Request.Body()
	if len(raw) == 0 {
		return out
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return out
	}
	for key := range exportFieldLabels {
		if v, ok := obj[key]; ok && strings.TrimSpace(string(v)) == "null" {
			out[key] = true
		}
	}
	return out
}

// exportLimit 解析行数上限（对齐原 normalizeLimit）。
//
// 缺席 / null ⇒ 10000；否则夹到 [1, 10000]。
func exportLimit(c *app.RequestContext, r *model_cluster.ClusterCacheExportControllerExportReq) int {
	raw := c.Request.Body()
	if len(raw) > 0 {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err == nil {
			if v, ok := obj["limit"]; ok && strings.TrimSpace(string(v)) != "null" {
				var n int
				if err := json.Unmarshal(v, &n); err == nil {
					return exportClampLimit(n)
				}
			}
		}
	}
	if r.Limit == 0 {
		return exportMaxRows
	}
	return exportClampLimit(int(r.Limit))
}

// exportClampLimit 把行数上限夹到 [1, 10000]。
func exportClampLimit(limit int) int {
	if limit < 1 {
		return 1
	}
	if limit > exportMaxRows {
		return exportMaxRows
	}
	return limit
}

// exportColumnPlan 做列白名单过滤（对齐原 doExport 的 headerByKey 段）。
//
//   - key 为空 / 空白 ⇒ 忽略；
//   - key 不在白名单 ⇒ 忽略（原版只 debug 日志）；
//   - 同一 key 多次出现 ⇒ **首个生效**（原版 putIfAbsent）。
//
// 返回 (列 key 列表, 表头列表, key→表头映射)。
func exportColumnPlan(projector exportProjector, requested []*model_cluster.Column) ([]string, []string, map[string]string) {
	headerByKey := map[string]string{}
	order := []string{}
	for _, col := range requested {
		if col == nil || col.Key == "" {
			continue
		}
		key := strings.TrimSpace(col.Key)
		if key == "" {
			continue
		}
		if !containsString(projector.columns(), key) {
			continue
		}
		if _, exists := headerByKey[key]; exists {
			continue
		}
		header := col.Header
		if header == "" {
			header = key
		}
		headerByKey[key] = header
		order = append(order, key)
	}
	return order, exportHeaders(order, headerByKey), headerByKey
}

// exportHeaders 按列序取表头。
func exportHeaders(columns []string, headerByKey map[string]string) []string {
	out := make([]string, 0, len(columns))
	for _, key := range columns {
		out = append(out, headerByKey[key])
	}
	return out
}

// exportKeysOf 拼出「请求的列 key 列表」（对齐原 keysOf）。
//
// 上游拼的是**全部**请求 key（含不在白名单里的），形如 "[a,b]"。
func exportKeysOf(requested []*model_cluster.Column) string {
	keys := []string{}
	for _, col := range requested {
		if col == nil {
			continue
		}
		keys = append(keys, col.Key)
	}
	return "[" + strings.Join(keys, ",") + "]"
}

// exportNormalizeScopes 规整请求的 scope 列表（对齐原 normalizeScopes）。
//
//   - 逐项 trim、丢空；
//   - namespaced 且不含 "/" ⇒ 补成 "cluster/*"；
//   - 去重且**保持首次出现顺序**。
func exportNormalizeScopes(scopes []string, namespaced bool) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range scopes {
		if raw == "" {
			continue
		}
		scope := strings.TrimSpace(raw)
		if scope == "" {
			continue
		}
		if namespaced && !strings.Contains(scope, "/") {
			scope += "/*"
		}
		if seen[scope] {
			continue
		}
		seen[scope] = true
		out = append(out, scope)
	}
	return out
}

// exportScopeKeys 把 scope 集合转成有序列表（审计用）。
func exportScopeKeys(scopes map[string]bool) []string {
	out := make([]string, 0, len(scopes))
	for scope := range scopes {
		out = append(out, scope)
	}
	sort.Strings(out)
	return out
}

// exportBlankToNull 空串 ⇒ nil（对齐原 blankToNull）。
func exportBlankToNull(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	return trimmed
}

// exportParseTime 解析时间过滤值（对齐原 Jackson 绑定 java.util.Date）。
//
// 解析失败 ⇒ 400「导出请求体不是合法的 JSON」（原版 HttpMessageNotReadableException）。
func exportParseTime(raw string) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000Z07:00",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return &t, nil
		}
	}
	return nil, newKBError(http.StatusBadRequest, "导出请求体不是合法的 JSON")
}

// exportFileName 拼文件名（对齐原 buildFileName）。
//
// 单集群时带集群名；时间戳格式 yyyyMMdd-HHmmss。
func exportFileName(resource, clusterID string, scopes []exportScope) string {
	cluster := ""
	if clusterID != "" {
		cluster = clusterID
	} else if len(scopes) == 1 {
		cluster = scopes[0].clusterID
	}
	stamp := time.Now().Format("20060102-150405")
	if cluster != "" {
		return resource + "-" + cluster + "-" + stamp + ".csv"
	}
	return resource + "-" + stamp + ".csv"
}

// javaURLEncode 复刻 Java 的 URLEncoder.encode(s, UTF-8)。
//
// ⚠️ Java 版保留 "-_.*"，**不保留 "~"**；空格编码成 "+"
//
//	（原版随后把 "+" 全换成 "%20"）。
func javaURLEncode(s string) string {
	var b strings.Builder
	for i := range len(s) {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			ch == '-', ch == '_', ch == '.', ch == '*':
			b.WriteByte(ch)
		case ch == ' ':
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return strings.ReplaceAll(b.String(), "+", "%20")
}

// ---------------------------------------------------------------------------
// scope 展开与三种取数路径
// ---------------------------------------------------------------------------

// exportScope 是一个「集群 +（可选）命名空间」的取数范围
// （对齐原 ClusterCacheExportService.ClusterScope）。
type exportScope struct {
	clusterID string
	namespace string
}

// expandExportScopes 把授权 scope 展开成取数范围（对齐原 expandScopes）。
//
//   - scope 含 "*" / "*/*" ⇒ 全部就绪集群；
//   - 否则逐个 scope 拆出集群与命名空间（命名空间为空或 "*" ⇒ nil）；
//   - 非命名空间级资源 ⇒ 命名空间一律 nil；
//   - clusterId 过滤：只保留匹配的集群。
func (s *Services) expandExportScopes(scopes map[string]bool, namespaced bool, clusterIDFilter string) []exportScope {
	result := []exportScope{}
	seen := map[string]bool{}
	add := func(clusterID, namespace string) {
		if clusterID == "" {
			return
		}
		if clusterIDFilter != "" && clusterIDFilter != clusterID {
			return
		}
		key := clusterID + "|" + namespace
		if seen[key] {
			return
		}
		seen[key] = true
		result = append(result, exportScope{clusterID: clusterID, namespace: namespace})
	}
	wildcard := scopes["*"] || scopes["*/*"]
	if wildcard {
		for _, cl := range s.readyClusters(nil) {
			add(cl.ID, "")
		}
		return result
	}
	keys := exportScopeKeys(scopes)
	for _, scope := range keys {
		cluster := scope
		namespace := ""
		if before, after, ok := strings.Cut(scope, "/"); ok {
			cluster = before
			namespace = after
		}
		if namespace == "" || namespace == "*" {
			namespace = ""
		}
		if !namespaced {
			namespace = ""
		}
		add(cluster, namespace)
	}
	return result
}

// exportCacheItem 是取到的一行（对齐原 ClusterCacheItem 的取数用子集）。
type exportCacheItem struct {
	ID          string
	ClusterID   string
	ClusterName string
	HealthValue int32
	Data        map[string]any
}

// fetchExportFromCache 从缓存取数（对齐原 fetchFromCache + exportCacheChunk）。
//
// 按 id 升序分块拉取（每块 1000 行），直到取满 limit 或没有更多数据。
func (s *Services) fetchExportFromCache(ctx context.Context, apiGroup, resource string, namespaced bool, name, clusterID string,
	scopeRequest []string, createTimeStart, createTimeEnd *time.Time, projector exportProjector,
	columns []string, limit int) ([]*exportRow, error) {
	rows := []*exportRow{}
	afterID := ""
	for len(rows) <= limit {
		chunk, err := s.exportCacheChunk(ctx, apiGroup, resource, namespaced, name, scopeRequest,
			clusterID, createTimeStart, createTimeEnd, afterID, exportFetchChunkSize)
		if err != nil {
			return nil, err
		}
		if len(chunk) == 0 {
			return rows, nil
		}
		for _, item := range chunk {
			rows = append(rows, exportRowOf(item, projector, columns))
		}
		afterID = chunk[len(chunk)-1].ID
		if len(chunk) < exportFetchChunkSize {
			return rows, nil
		}
	}
	return rows, nil
}

// exportCacheChunk 取一块缓存行（对齐原 ClusterCacheService.exportCacheChunk:283-346）。
//
// scope 过滤对齐原 applyBaseConditions:355-446：
//   - 命名空间级资源 ⇒ "cluster/*" 走 cluster_id、"cluster/ns" 走
//     cluster_id_and_k8s_namespace；
//   - 集群级资源 ⇒ 按集群 id 过滤。
//
// ⚠️ 实现差异（写入侧已于 ISSUE-111 修正）：上游集群级资源用
// cluster_id_and_k8s_namespace IN (集群 id)（上游把该列写成纯 cluster id）；
// 复刻端现在**也**写纯 cluster id（namespace 为空 ⇒ 裸 clusterId，
// 见 biz/service/cluster_sync.go 的 mcpScopeColumn），
// 但这里仍按 cluster_id 过滤——**语义等价**（scope 就是集群 id），
// 且对集群级资源 cluster_id 与该列一一对应。
func (s *Services) exportCacheChunk(ctx context.Context, apiGroup, resource string, namespaced bool, name string,
	scopeRequest []string, clusterID string, createTimeStart, createTimeEnd *time.Time,
	afterID string, limit int) ([]*exportCacheItem, error) {
	scopes, err := s.resolveQueryScopes(ctx, apiGroup, resource, namespaced, scopeRequest)
	if err != nil {
		return nil, newKBError(http.StatusInternalServerError, err.Error())
	}
	if len(scopes) == 0 {
		return nil, nil
	}
	ready := s.readyClusters(nil)
	if len(ready) == 0 {
		return nil, nil
	}
	readyIDs := make([]string, 0, len(ready))
	for i := range ready {
		readyIDs = append(readyIDs, ready[i].ID)
	}

	type chunkRow struct {
		ID               string  `gorm:"column:id"`
		ClusterID        string  `gorm:"column:cluster_id"`
		ClusterName      string  `gorm:"column:cluster_name"`
		K8sObjectContent *string `gorm:"column:k8s_object_content"`
		HealthValue      *int    `gorm:"column:health_value"`
	}
	q := s.DB.Table("kb_cluster_sync_data d").
		Select("d.id, d.cluster_id, d.k8s_object_content, c.name as cluster_name, d.health_value as health_value").
		Joins("JOIN kb_cluster c ON d.cluster_id = c.id").
		Where("d.k8s_api_group = ?", apiGroup).
		Where("d.k8s_resource_name = ?", resource).
		Where("d.cluster_id IN ?", readyIDs)
	if name != "" {
		q = q.Where("d.k8s_name LIKE ?", "%"+name+"%")
	}
	if clusterID != "" {
		q = q.Where("d.cluster_id = ?", clusterID)
	}
	if createTimeStart != nil {
		q = q.Where("d.k8s_creation_timestamp >= ?", *createTimeStart)
	}
	if createTimeEnd != nil {
		q = q.Where("d.k8s_creation_timestamp <= ?", *createTimeEnd)
	}
	q = applyExportScopeCondition(q, scopes, namespaced)
	if afterID != "" {
		q = q.Where("d.id > ?", afterID)
	}
	var rows []chunkRow
	if err := q.Order("d.id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, newKBError(http.StatusInternalServerError, "查询缓存失败")
	}
	out := make([]*exportCacheItem, 0, len(rows))
	for i := range rows {
		item := &exportCacheItem{
			ID:          rows[i].ID,
			ClusterID:   rows[i].ClusterID,
			ClusterName: rows[i].ClusterName,
		}
		if rows[i].HealthValue != nil {
			item.HealthValue = int32(*rows[i].HealthValue)
		}
		if rows[i].K8sObjectContent != nil {
			var data map[string]any
			if err := json.Unmarshal([]byte(*rows[i].K8sObjectContent), &data); err == nil {
				item.Data = data
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// applyExportScopeCondition 把 scope 集合翻译成 SQL 条件
// （对齐原 applyBaseConditions 的 scope 段）。
func applyExportScopeCondition(q *gorm.DB, scopes map[string]bool, namespaced bool) *gorm.DB {
	if scopes["*"] || scopes["*/*"] {
		return q
	}
	if namespaced {
		clusterScopes := []string{}
		nsScopes := []string{}
		for scope := range scopes {
			if trimmed, ok := strings.CutSuffix(scope, "/*"); ok {
				clusterScopes = append(clusterScopes, trimmed)
			} else {
				nsScopes = append(nsScopes, scope)
			}
		}
		switch {
		case len(clusterScopes) > 0 && len(nsScopes) > 0:
			return q.Where("(d.cluster_id IN ? OR d.cluster_id_and_k8s_namespace IN ?)", clusterScopes, nsScopes)
		case len(clusterScopes) > 0:
			return q.Where("d.cluster_id IN ?", clusterScopes)
		case len(nsScopes) > 0:
			return q.Where("d.cluster_id_and_k8s_namespace IN ?", nsScopes)
		}
		return q
	}
	clusterScopes := []string{}
	for scope := range scopes {
		cluster := scope
		if before, _, ok := strings.Cut(scope, "/"); ok {
			cluster = before
		}
		if cluster != "" {
			clusterScopes = append(clusterScopes, cluster)
		}
	}
	if len(clusterScopes) == 0 {
		return q
	}
	return q.Where("d.cluster_id IN ?", clusterScopes)
}

// fetchExportNodes 从缓存取节点并施加节点筛选（对齐原 fetchNodes）。
//
// 走的是 NodeFilteredSearchService.search 的语义：label / taint / nodeStatus
// 过滤在内存里做（上游在 SQL 切片上做，语义等价）。
func (s *Services) fetchExportNodes(ctx context.Context, scopes []exportScope, apiGroup, resource string, namespaced bool,
	name, clusterID string, scopeRequest []string, orderBy string, labelSel *labelSelector,
	taintSel *taintSelector, statusFilter nodeStatusFilter, projector exportProjector,
	columns []string, limit int) ([]*exportRow, error) {
	rows := []*exportRow{}
	if len(scopes) == 0 {
		return rows, nil
	}
	for page := 1; len(rows) <= limit; page++ {
		items, err := s.nodeFilteredPage(ctx, apiGroup, resource, namespaced, name, clusterID,
			scopeRequest, orderBy, labelSel, taintSel, statusFilter, page, exportFetchChunkSize)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return rows, nil
		}
		for _, item := range items {
			rows = append(rows, exportRowOf(item, projector, columns))
		}
		if len(items) < exportFetchChunkSize {
			return rows, nil
		}
	}
	return rows, nil
}

// nodeCandidateContents 按 id 批量取候选行的完整对象内容（id → content）。
//
// 只取本批（调用方按批切分）⇒ 内存里同时只驻留一批内容，而不是全部候选。
// 查询失败 ⇒ 空表（调用方按「无内容」处理，与逐行读取失败同口径）。
func (s *Services) nodeCandidateContents(ids []string) map[string]*string {
	out := make(map[string]*string, len(ids))
	if len(ids) == 0 {
		return out
	}
	type contentRow struct {
		ID               string  `gorm:"column:id"`
		K8sObjectContent *string `gorm:"column:k8s_object_content"`
	}
	var rows []contentRow
	if err := s.DB.Table("kb_cluster_sync_data").
		Select("id, k8s_object_content").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return out
	}
	for i := range rows {
		out[rows[i].ID] = rows[i].K8sObjectContent
	}
	return out
}

// nodeCandidate 是节点筛选候选行（对齐原 NodeFilterCandidate）。
type nodeCandidate struct {
	ID          string
	ClusterID   string
	K8sName     string
	HealthValue *int
	Content     *string
}

// nodeFilteredPage 取一页节点筛选结果（对齐原 NodeFilteredSearchService.search）。
//
// scope 集合为空 ⇒ 空页；候选行按 id 升序扫，逐行施加 label/taint/status 过滤，
// 命中后按上游 comparator 排序并切页。
func (s *Services) nodeFilteredPage(ctx context.Context, apiGroup, resource string, namespaced bool, name, clusterID string,
	scopeRequest []string, orderBy string, labelSel *labelSelector, taintSel *taintSelector,
	statusFilter nodeStatusFilter, pageNum, pageSize int) ([]*exportCacheItem, error) {
	scopes, err := s.resolveQueryScopes(ctx, apiGroup, resource, namespaced, scopeRequest)
	if err != nil {
		return nil, newKBError(http.StatusInternalServerError, err.Error())
	}
	if len(scopes) == 0 {
		return nil, nil
	}
	ready := s.readyClusters(nil)
	clusterIDs := resolveClusterIDs(scopes, ready)
	if len(clusterIDs) == 0 {
		return nil, nil
	}
	clusterNames := map[string]string{}
	for i := range ready {
		clusterNames[ready[i].ID] = ready[i].Name
	}

	// candidateRow 是候选行的**轻量投影**：只取筛选所需列。
	//
	// ⚠ 不要在这里取 k8s_object_content：筛选（labels / taints / status）需要的是
	// 对象内容，但**只有命中筛选的那部分行**才需要完整内容 ⇒ 完整内容在下面的
	// 第二段查询里按页内 id 取。候选阶段就带 content ⇒ 一次搜索把所有命中行
	// 的完整 JSON 拉进内存（大集群几十万行 ⇒ 内存放大到 GB 级），而后只用几十行。
	type candidateRow struct {
		ID          string `gorm:"column:id"`
		ClusterID   string `gorm:"column:cluster_id"`
		K8sName     string `gorm:"column:k8s_name"`
		HealthValue *int   `gorm:"column:health_value"`
	}
	q := s.DB.Table("kb_cluster_sync_data d").
		Select("d.id, d.cluster_id, d.k8s_name, d.health_value").
		Where("d.k8s_api_group = ?", apiGroup).
		Where("d.k8s_resource_name = ?", resource).
		Where("d.cluster_id IN ?", clusterIDs)
	if name != "" {
		q = q.Where("d.k8s_name LIKE ?", "%"+name+"%")
	}
	if clusterID != "" {
		q = q.Where("d.cluster_id = ?", clusterID)
	}
	var rows []candidateRow
	if err := q.Order("d.id ASC").Find(&rows).Error; err != nil {
		return nil, newKBError(http.StatusInternalServerError, "查询缓存失败")
	}

	// 候选分批取内容做筛选（内存有界）。
	//
	// 为什么要分批：筛选（labels / taints / status）要看**完整对象内容**，而筛选
	// 又必须对**全部候选**做（排序后全局切页，不能只看一页）⇒ 一次查询把全部候选的
	// content 拉进内存，在大集群上是 GB 级放大。改为按批取：内存只驻留一批内容，
	// 命中项才留下 content 引用。
	candidates := []*nodeCandidate{}
	const candidateContentBatch = 500
	for start := 0; start < len(rows); start += candidateContentBatch {
		end := min(start+candidateContentBatch, len(rows))
		batchIDs := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			batchIDs = append(batchIDs, rows[i].ID)
		}
		contents := s.nodeCandidateContents(batchIDs)
		for i := start; i < end; i++ {
			cand := &nodeCandidate{
				ID:          rows[i].ID,
				ClusterID:   rows[i].ClusterID,
				K8sName:     rows[i].K8sName,
				HealthValue: rows[i].HealthValue,
			}
			node := map[string]any{}
			if content, ok := contents[cand.ID]; ok && content != nil {
				cand.Content = content
				_ = json.Unmarshal([]byte(*content), &node)
			}
			labels := nodeStringMap(node, "metadata.labels")
			if !labelSel.matches(labels) {
				continue
			}
			taints := nodeTaints(node)
			if !taintSel.matches(taints) {
				continue
			}
			if statusFilter != nodeStatusNone {
				ready2 := nodeCandidateIsReady(cand.HealthValue)
				cordoned := nodeCandidateIsCordoned(node, taints)
				if !statusFilter.matches(ready2, cordoned) {
					continue
				}
			}
			candidates = append(candidates, cand)
		}
	}
	sortNodeCandidates(candidates, orderBy, clusterNames)

	from := (pageNum - 1) * pageSize
	from = max(from, 0)
	if from >= len(candidates) {
		return nil, nil
	}
	to := from + pageSize
	to = min(to, len(candidates))
	page := candidates[from:to]

	ids := make([]string, 0, len(page))
	for _, cand := range page {
		ids = append(ids, cand.ID)
	}
	type fullRow struct {
		ID               string  `gorm:"column:id"`
		ClusterID        string  `gorm:"column:cluster_id"`
		ClusterName      string  `gorm:"column:cluster_name"`
		K8sObjectContent *string `gorm:"column:k8s_object_content"`
		HealthValue      *int    `gorm:"column:health_value"`
	}
	var full []fullRow
	if err := s.DB.Table("kb_cluster_sync_data d").
		Select("d.id, d.cluster_id, d.k8s_object_content, c.name as cluster_name, d.health_value as health_value").
		Joins("JOIN kb_cluster c ON d.cluster_id = c.id").
		Where("d.id IN ?", ids).
		Find(&full).Error; err != nil {
		return nil, newKBError(http.StatusInternalServerError, "查询缓存失败")
	}
	byID := map[string]*fullRow{}
	for i := range full {
		byID[full[i].ID] = &full[i]
	}
	out := make([]*exportCacheItem, 0, len(page))
	for _, cand := range page {
		row, ok := byID[cand.ID]
		if !ok {
			continue
		}
		item := &exportCacheItem{
			ID:          row.ID,
			ClusterID:   row.ClusterID,
			ClusterName: row.ClusterName,
		}
		if row.HealthValue != nil {
			item.HealthValue = int32(*row.HealthValue)
		}
		if row.K8sObjectContent != nil {
			var data map[string]any
			if err := json.Unmarshal([]byte(*row.K8sObjectContent), &data); err == nil {
				item.Data = data
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// nodeCandidateIsReady 判定候选行是否就绪（对齐原 NodeFilteredSearchService.isReady）。
//
// ⚠️ 上游口径：**health_value == 1 ⇒ 不就绪**（与 node-summary 的 Ready 条件不同）。
func nodeCandidateIsReady(healthValue *int) bool {
	return healthValue == nil || *healthValue != 1
}

// nodeCandidateIsCordoned 判定候选行是否封禁（对齐原 NodeFilteredSearchService.isCordoned）。
func nodeCandidateIsCordoned(node map[string]any, taints []map[string]any) bool {
	if nodeBool(node, "spec.unschedulable", false) {
		return true
	}
	for _, taint := range taints {
		k, _ := taint["key"].(string)
		e, _ := taint["effect"].(string)
		if k == "node.kubernetes.io/unschedulable" && e == "NoSchedule" {
			return true
		}
	}
	for _, cond := range nodeConditions(node) {
		t, _ := cond["type"].(string)
		s, _ := cond["status"].(string)
		if t == "SchedulingDisabled" && s == "True" {
			return true
		}
	}
	return false
}

// sortNodeCandidates 按上游 comparator 排序（对齐原 NodeFilteredSearchService.comparator）。
//
//   - orderBy == "name" ⇒ 集群名 → 节点名 → id；
//   - 其余 ⇒ 节点名 → id（创建时间排序在导出行排序里再做一次）。
func sortNodeCandidates(candidates []*nodeCandidate, orderBy string, clusterNames map[string]string) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if orderBy == "name" {
			an, _ := clusterNames[a.ClusterID]
			bn, _ := clusterNames[b.ClusterID]
			if an != bn {
				return an < bn
			}
		}
		if a.K8sName != b.K8sName {
			return a.K8sName < b.K8sName
		}
		return a.ID < b.ID
	})
}

// fetchExportDirect 直连 apiserver 取数（对齐原 fetchDirect）。
//
// ⚠️ 上游的 do/while 条件是「continueToken 为空**或**行数超限就继续」，
//
//	空 continueToken 时会**重复拉同一页**（上游既有行为）。
//	这里保留同样的循环形态，但加了「本页为空 ⇒ 停止」与迭代上限，
//	避免 apiserver 返回空页时死循环；continueToken 为空时**不再重复拉同一页**
//	（否则同一批对象会在 CSV 里出现多遍）。
func (s *Services) fetchExportDirect(scopes []exportScope, apiGroup, resource string, namespaced bool,
	name, labelSelector string, projector exportProjector, columns []string, limit int) ([]*exportRow, error) {
	rows := []*exportRow{}
	fieldSelector := ""
	if name != "" {
		fieldSelector = "metadata.name=" + name
	}
	for _, scope := range scopes {
		if len(rows) > limit {
			break
		}
		kind, err := s.mapResourceNameToKindByApiGroup(scope.clusterID, apiGroup, resource)
		if err != nil {
			return nil, err
		}
		namespace := ""
		if namespaced {
			namespace = scope.namespace
			if namespace == "" {
				namespace = "*"
			}
		}
		continueToken := ""
		for range 200 {
			items, next, err := s.fetchK8sListDirect(scope.clusterID, kind.APIVersion, resource,
				namespace, exportFetchChunkSize, continueToken, fieldSelector, labelSelector)
			if err != nil {
				return nil, err
			}
			if len(items) == 0 {
				break
			}
			for _, item := range items {
				rows = append(rows, exportRowOf(&exportCacheItem{
					ID:        exportItemID(item),
					Data:      item,
					ClusterID: scope.clusterID,
				}, projector, columns))
			}
			continueToken = next
			if continueToken == "" || len(rows) > limit {
				break
			}
		}
	}
	return rows, nil
}

// fetchK8sListDirect 直连 apiserver 拉一页列表（对齐原 ClusterCacheDirectService）。
//
// 返回 (对象列表, 透出的 continue token)。
func (s *Services) fetchK8sListDirect(clusterID, apiVersion, resource, namespace string,
	limit int, continueToken, fieldSelector, labelSelector string) ([]map[string]any, string, error) {
	cli, err := s.clusterClient(clusterID)
	if err != nil {
		return nil, "", err
	}
	target := "/apis/" + apiVersion
	if apiVersion == "v1" {
		target = "/api/v1"
	}
	if namespace != "" && namespace != "*" {
		target += "/namespaces/" + namespace
	}
	target += "/" + resource
	if limit > 0 {
		target += "?limit=" + strconv.Itoa(limit)
		if continueToken != "" {
			target += "&continue=" + url.QueryEscape(continueToken)
		}
	}
	if fieldSelector != "" {
		target += exportQuerySep(target) + "fieldSelector=" + url.QueryEscape(fieldSelector)
	}
	if labelSelector != "" {
		target += exportQuerySep(target) + "labelSelector=" + url.QueryEscape(labelSelector)
	}
	body, err := clusterGet(cli, target)
	if err != nil {
		e := &apiServerError{}
		if errors.As(err, &e) && e.status == http.StatusGone {
			return nil, "", newKBError(http.StatusGone,
				"集群 "+clusterID+" 的列表已过期（continue token 失效），请重新加载 "+target)
		}
		return nil, "", mapApiGroupCallError(clusterID, cli.Host+target, err)
	}
	var parsed struct {
		Metadata struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal([]byte(body), &parsed)
	return parsed.Items, parsed.Metadata.Continue, nil
}

// exportQuerySep 返回追加查询参数时该用的分隔符（对齐原 buildListUrl 的取值逻辑）。
func exportQuerySep(target string) string {
	if strings.Contains(target, "?") {
		return "&"
	}
	return "?"
}

// exportItemID 取对象的 uid（对齐原 ClusterCacheItem.id = metadata.uid）。
func exportItemID(item map[string]any) string {
	meta, _ := item["metadata"].(map[string]any)
	if meta == nil {
		return ""
	}
	uid, _ := meta["uid"].(string)
	return uid
}

// ---------------------------------------------------------------------------
// 行构造、排序与 CSV
// ---------------------------------------------------------------------------

// exportRow 是一行导出数据（对齐原 ExportRow）。
type exportRow struct {
	id                string
	clusterName       string
	namespace         string
	name              string
	creationTimestamp string
	cells             []string
}

// applyExportSlice 按「已选 N 项 / 当前页 N 行」两档裁剪导出行。
//
// 语义（对齐原版导出的前两档，原版是前端拼 CSV）：
//   - rowIds 非空 ⇒ 只保留这些缓存行 id（保持取数顺序）；
//   - 否则 pageSize > 0 ⇒ 取第 pageNum 页（pageNum 从 1 起，越界返回空）。
//
// 两档都缺省（rowIds 空且 pageSize <= 0）⇒ 原样返回（当前筛选结果 / 全部）。
func applyExportSlice(rows []*exportRow, rowIds []string, pageNum, pageSize int32) []*exportRow {
	if len(rowIds) > 0 {
		keep := make(map[string]bool, len(rowIds))
		for _, id := range rowIds {
			if id != "" {
				keep[id] = true
			}
		}
		// ⚠️ 不要复用 rows 的底层数组（rows[:0] + append 会把原数组前段覆盖掉
		//    ⇒ 后续再按页切片时拿到的是被改写过的行）。这里另起新切片。
		picked := make([]*exportRow, 0, len(rows))
		for _, row := range rows {
			if keep[row.id] {
				picked = append(picked, row)
			}
		}
		return picked
	}
	if pageSize <= 0 {
		return rows
	}
	page := int(pageNum)
	if page <= 0 {
		page = 1
	}
	size := int(pageSize)
	start := (page - 1) * size
	start = min(start, len(rows))
	end := start + size
	end = min(end, len(rows))
	return rows[start:end]
}

// exportRowOf 把取到的一行投影成导出行（对齐原 toRow:332-360）。
func exportRowOf(item *exportCacheItem, projector exportProjector, columns []string) *exportRow {
	row := &exportRow{}
	if item == nil {
		row.cells = make([]string, 0, len(columns))
		return row
	}
	row.id = item.ID
	row.clusterName = item.ClusterName
	cells := make([]string, 0, len(columns))
	for _, key := range columns {
		value := projector.value(item.Data, item.ClusterName, key)
		cells = append(cells, value)
	}
	row.cells = cells
	if item.Data != nil {
		row.namespace = exportTextAt(item.Data, "metadata.namespace")
		row.name = exportTextAt(item.Data, "metadata.name")
		row.creationTimestamp = exportTextAt(item.Data, "metadata.creationTimestamp")
	}
	return row
}

// sortExportRows 按上游 comparator 排序（对齐原 comparator:362-374）。
//
//   - orderBy == "name" ⇒ 集群名 → 命名空间 → 名字 → id；
//   - 其余 ⇒ 创建时间**倒序**（空串排最后）→ 集群名 → 命名空间 → 名字 → id。
func sortExportRows(rows []*exportRow, orderBy string) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if orderBy != "name" {
			if a.creationTimestamp != b.creationTimestamp {
				if a.creationTimestamp == "" {
					return false
				}
				if b.creationTimestamp == "" {
					return true
				}
				return a.creationTimestamp > b.creationTimestamp
			}
		}
		if a.clusterName != b.clusterName {
			return a.clusterName < b.clusterName
		}
		if a.namespace != b.namespace {
			return a.namespace < b.namespace
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})
}

// exportCSV 生成 CSV 字节（对齐原 CsvWriter.writeBom/writeHeader/writeRow）。
//
// BOM（U+FEFF）开头、行尾 CRLF、含逗号/引号/换行的单元格加引号（引号翻倍）。
//
// ⚠️ trimTrailing：原版有两套 CSV 产出方式，**文件尾字节不同**（实测 2026-12-13）：
//   - 服务端导出（原版 ExportCsvController）⇒ 末行后**有** CRLF；
//   - 前端拼 CSV（原版「已选 N 项 / 当前页 N 行」两档）⇒ 末行后**没有**换行。
//
// 复刻端这两档改走服务端 ⇒ 要按原版去掉尾部 CRLF（rowIds / pageSize 命中时）。
func exportCSV(headers []string, rows []*exportRow, trimTrailing bool) []byte {
	var b strings.Builder
	b.WriteRune('\uFEFF')
	appendExportCSVLine(&b, headers)
	for _, row := range rows {
		appendExportCSVLine(&b, row.cells)
	}
	out := b.String()
	if trimTrailing {
		out = strings.TrimSuffix(out, "\r\n")
	}
	return []byte(out)
}

// appendExportCSVLine 写一行 CSV。
func appendExportCSVLine(b *strings.Builder, cells []string) {
	for i, cell := range cells {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(exportCSVEscape(cell))
	}
	b.WriteString("\r\n")
}

// exportCSVEscape 转义单元格（对齐原 CsvWriter.escape）。
func exportCSVEscape(value string) string {
	if value == "" {
		return ""
	}
	if !strings.ContainsAny(value, ",\"\r\n") {
		return value
	}
	return "\"" + strings.ReplaceAll(value, "\"", "\"\"") + "\""
}

// ---------------------------------------------------------------------------
// 投影器（projector）
// ---------------------------------------------------------------------------

// exportProjector 是资源投影器（对齐原 ExportProjector 接口）。
type exportProjector interface {
	apiGroup() string
	resource() string
	columns() []string
	value(node map[string]any, clusterName string, key string) string
}

// exportProjectorOf 找资源对应的投影器（对齐原 doExport 的 projector 选择）。
//
// 支持：core/nodes、core/pods、apps/deployments。
func exportProjectorOf(apiGroup, resource string) (exportProjector, bool) {
	switch apiGroup + "|" + resource {
	case "|nodes":
		return nodeExportProjector{}, true
	case "|pods":
		return podExportProjector{}, true
	case "apps|deployments":
		return deploymentExportProjector{}, true
	}
	return nil, false
}

// nodeExportProjector 是节点投影器（对齐原 NodeExportProjector）。
type nodeExportProjector struct{}

func (nodeExportProjector) apiGroup() string  { return "" }
func (nodeExportProjector) resource() string  { return "nodes" }
func (nodeExportProjector) columns() []string { return exportColumnNodes }

func (nodeExportProjector) value(node map[string]any, clusterName string, key string) string {
	if node == nil {
		return ""
	}
	switch key {
	case "name":
		return exportTextAt(node, "metadata.name")
	case "cluster":
		return clusterName
	case "status":
		return exportNodeReady(exportArrayAt(node, "status.conditions"))
	case "roles":
		return exportNodeRoles(exportObjectAt(node, "metadata.labels"))
	case "cordon":
		return exportNodeCordon(exportAt(node, "spec.unschedulable"),
			exportArrayAt(node, "spec.taints"), exportArrayAt(node, "status.conditions"))
	case "internalIp":
		return exportInternalIP(exportArrayAt(node, "status.addresses"))
	case "kubeletVersion":
		return exportTextAt(node, "status.nodeInfo.kubeletVersion")
	case "osImage":
		return exportTextAt(node, "status.nodeInfo.osImage")
	case "kernelVersion":
		return exportTextAt(node, "status.nodeInfo.kernelVersion")
	case "containerRuntime":
		return exportTextAt(node, "status.nodeInfo.containerRuntimeVersion")
	case "architecture":
		return exportTextAt(node, "status.nodeInfo.architecture")
	case "cpuCapacity":
		return exportCPUCores(exportAt(node, "status.capacity.cpu"))
	case "cpuAllocatable":
		return exportCPUCores(exportAt(node, "status.allocatable.cpu"))
	case "memoryCapacity":
		return exportMemoryGiB(exportAt(node, "status.capacity.memory"))
	case "memoryAllocatable":
		return exportMemoryGiB(exportAt(node, "status.allocatable.memory"))
	case "podsCapacity":
		return exportIntegerText(exportAt(node, "status.capacity.pods"))
	case "podsAllocatable":
		return exportIntegerText(exportAt(node, "status.allocatable.pods"))
	case "labels":
		return exportLabels(exportObjectAt(node, "metadata.labels"))
	case "taints":
		return exportTaints(exportArrayAt(node, "spec.taints"))
	case "podCidr":
		return exportTextAt(node, "spec.podCIDR")
	case "providerId":
		return exportTextAt(node, "spec.providerID")
	case "creationTimestamp":
		return exportTextAt(node, "metadata.creationTimestamp")
	}
	return ""
}

// podExportProjector 是 Pod 投影器（对齐原 PodExportProjector）。
type podExportProjector struct{}

func (podExportProjector) apiGroup() string  { return "" }
func (podExportProjector) resource() string  { return "pods" }
func (podExportProjector) columns() []string { return exportColumnPods }

func (podExportProjector) value(node map[string]any, clusterName string, key string) string {
	if node == nil {
		return ""
	}
	switch key {
	case "name":
		return exportTextAt(node, "metadata.name")
	case "cluster":
		return clusterName
	case "namespace":
		return exportTextAt(node, "metadata.namespace")
	case "status":
		return exportTextAt(node, "status.phase")
	case "restarts":
		return exportRestartCount(exportArrayAt(node, "status.containerStatuses"))
	case "node":
		return exportTextAt(node, "spec.nodeName")
	case "podIp":
		return exportTextAt(node, "status.podIP")
	case "qos":
		return exportTextAt(node, "status.qosClass")
	case "images":
		return exportImages(exportArrayAt(node, "spec.containers"))
	case "creationTimestamp":
		return exportTextAt(node, "metadata.creationTimestamp")
	}
	return ""
}

// deploymentExportProjector 是 Deployment 投影器（对齐原 DeploymentExportProjector）。
type deploymentExportProjector struct{}

func (deploymentExportProjector) apiGroup() string  { return "apps" }
func (deploymentExportProjector) resource() string  { return "deployments" }
func (deploymentExportProjector) columns() []string { return exportColumnDeployments }

func (deploymentExportProjector) value(node map[string]any, clusterName string, key string) string {
	if node == nil {
		return ""
	}
	switch key {
	case "name":
		return exportTextAt(node, "metadata.name")
	case "cluster":
		return clusterName
	case "namespace":
		return exportTextAt(node, "metadata.namespace")
	case "ready":
		return exportReplicaRatio(exportAt(node, "status.readyReplicas"), exportAt(node, "spec.replicas"))
	case "updated":
		return exportIntegerText(exportAt(node, "status.updatedReplicas"))
	case "available":
		return exportIntegerText(exportAt(node, "status.availableReplicas"))
	case "images":
		return exportImages(exportArrayAt(node, "spec.template.spec.containers"))
	case "strategy":
		return exportTextAt(node, "spec.strategy.type")
	case "creationTimestamp":
		return exportTextAt(node, "metadata.creationTimestamp")
	}
	return ""
}

// ---------------------------------------------------------------------------
// 取值原语（对齐原 ExportValues）
// ---------------------------------------------------------------------------

// exportAt 按点路径取值（对齐原 ExportValues.at）。
func exportAt(node map[string]any, path string) any {
	v, ok := jsonPathValue(node, path)
	if !ok {
		return nil
	}
	return v
}

// exportTextAt 按点路径取文本（对齐原 ExportValues.textAt）。
func exportTextAt(node map[string]any, path string) string {
	return exportText(exportAt(node, path))
}

// exportText 把 JSON 标量转成文本（对齐原 ExportValues.text）。
//
// 文本 ⇒ 原值；布尔 ⇒ "true"/"false"；数字 ⇒ 整数形态或最短十进制；其它 ⇒ ""。
func exportText(value any) string {
	switch t := value.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return exportPlainNumber(t)
	case json.Number:
		return t.String()
	}
	return ""
}

// exportPlainNumber 数字转文本（对齐原 ExportValues.plainNumber）。
func exportPlainNumber(value float64) string {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return ""
	}
	if value == math.Trunc(value) && math.Abs(value) < 1e15 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// exportObjectAt 按点路径取对象（对齐原 ExportValues.objectAt）。
func exportObjectAt(node map[string]any, path string) map[string]any {
	v, ok := jsonPathValue(node, path)
	if !ok || v == nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m
}

// exportArrayAt 按点路径取数组（对齐原 ExportValues.arrayAt）。
func exportArrayAt(node map[string]any, path string) []any {
	v, ok := jsonPathValue(node, path)
	if !ok || v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	return list
}

// exportLabels 拼 labels 文本（对齐原 ExportValues.labels：按 key 升序，k=v,k2=v2）。
func exportLabels(labels map[string]any) string {
	if len(labels) == 0 {
		return ""
	}
	parts := []string{}
	for _, key := range sortedKeys(labels) {
		if key == "" {
			continue
		}
		parts = append(parts, key+"="+exportText(labels[key]))
	}
	return strings.Join(parts, ",")
}

// exportTaints 拼 taints 文本（对齐原 ExportValues.taints：按 key/effect 排序，';' 分隔）。
func exportTaints(taints []any) string {
	if len(taints) == 0 {
		return ""
	}
	type taintPart struct {
		key    string
		effect string
		text   string
	}
	parts := []taintPart{}
	for _, raw := range taints {
		taint, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		key := exportTextAt(taint, "key")
		value := exportTextAt(taint, "value")
		effect := exportTextAt(taint, "effect")
		text := key
		if value != "" {
			text += "=" + value
		}
		if effect != "" {
			text += ":" + effect
		}
		if text != "" {
			parts = append(parts, taintPart{key: key, effect: effect, text: text})
		}
	}
	sort.SliceStable(parts, func(i, j int) bool {
		if parts[i].key != parts[j].key {
			return parts[i].key < parts[j].key
		}
		return parts[i].effect < parts[j].effect
	})
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.text)
	}
	return strings.Join(texts, ";")
}

// exportNodeRoles 拼节点角色（对齐原 ExportValues.nodeRoles）。
//
// 只取 node-role.kubernetes.io/ 前缀（且前缀后还有内容）的标签 key，按序逗号分隔。
func exportNodeRoles(labels map[string]any) string {
	if len(labels) == 0 {
		return ""
	}
	const prefix = "node-role.kubernetes.io/"
	roles := []string{}
	for _, key := range sortedKeys(labels) {
		if strings.HasPrefix(key, prefix) && len(key) > len(prefix) {
			roles = append(roles, strings.TrimPrefix(key, prefix))
		}
	}
	return strings.Join(roles, ",")
}

// exportInternalIP 拼内部 IP（对齐原 ExportValues.internalIp）。
func exportInternalIP(addresses []any) string {
	ips := []string{}
	for _, raw := range addresses {
		address, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if exportTextAt(address, "type") != "InternalIP" {
			continue
		}
		value := exportTextAt(address, "address")
		if value != "" {
			ips = append(ips, value)
		}
	}
	return strings.Join(ips, ",")
}

// exportImages 拼镜像列表（对齐原 ExportValues.images：去重且保持首次出现顺序）。
func exportImages(containers []any) string {
	seen := map[string]bool{}
	images := []string{}
	for _, raw := range containers {
		container, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		image := exportTextAt(container, "image")
		if image == "" || seen[image] {
			continue
		}
		seen[image] = true
		images = append(images, image)
	}
	return strings.Join(images, ",")
}

// exportRestartCount 汇总重启次数（对齐原 ExportValues.restartCount）。
func exportRestartCount(statuses []any) string {
	total := int64(0)
	for _, raw := range statuses {
		status, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		value, ok := status["restartCount"]
		if !ok {
			continue
		}
		switch t := value.(type) {
		case float64:
			total += int64(t)
		case json.Number:
			if n, err := t.Int64(); err == nil {
				total += n
			}
		default:
			raw := strings.TrimSpace(exportText(value))
			if raw == "" {
				continue
			}
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
				total += n
			}
		}
	}
	return strconv.FormatInt(total, 10)
}

// exportNodeReady 节点就绪文本（对齐原 ExportValues.nodeReady）。
func exportNodeReady(conditions []any) string {
	for _, raw := range conditions {
		condition, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if exportTextAt(condition, "type") == "Ready" {
			if exportTextAt(condition, "status") == "True" {
				return "Ready"
			}
			return "NotReady"
		}
	}
	return "NotReady"
}

// exportNodeCordon 节点封禁文本（对齐原 ExportValues.nodeCordon）。
func exportNodeCordon(unschedulable any, taints []any, conditions []any) string {
	cordoned := false
	if b, ok := unschedulable.(bool); ok && b {
		cordoned = true
	}
	if !cordoned {
		for _, raw := range taints {
			taint, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if exportTextAt(taint, "key") == "node.kubernetes.io/unschedulable" &&
				exportTextAt(taint, "effect") == "NoSchedule" {
				cordoned = true
				break
			}
		}
	}
	if !cordoned {
		for _, raw := range conditions {
			condition, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if exportTextAt(condition, "type") == "SchedulingDisabled" &&
				exportTextAt(condition, "status") == "True" {
				cordoned = true
				break
			}
		}
	}
	if cordoned {
		return "Cordoned"
	}
	return "Schedulable"
}

// exportReplicaRatio 副本比文本（对齐原 ExportValues.replicaRatio："ready/replicas"）。
func exportReplicaRatio(readyReplicas, replicas any) string {
	return exportIntegerTextWithDefault(readyReplicas, 0) + "/" + exportIntegerTextWithDefault(replicas, 0)
}

// exportCPUCores CPU 数量文本（对齐原 ExportValues.cpuCores：核数，3 位小数去尾零）。
func exportCPUCores(quantity any) string {
	cores, ok := exportParseCPUCores(exportText(quantity))
	if !ok {
		return ""
	}
	return exportFormatDecimal(cores)
}

// exportMemoryGiB 内存数量文本（对齐原 ExportValues.memoryGib：GiB，3 位小数去尾零）。
func exportMemoryGiB(quantity any) string {
	bytes, ok := exportParseMemoryBytes(exportText(quantity))
	if !ok {
		return ""
	}
	return exportFormatDecimal(bytes / 1024.0 / 1024.0 / 1024.0)
}

// exportIntegerText 整数文本（对齐原 ExportValues.integerText 单参版：缺失 ⇒ ""）。
func exportIntegerText(value any) string {
	switch t := value.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case json.Number:
		return t.String()
	}
	raw := strings.TrimSpace(exportText(value))
	if raw == "" {
		return ""
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return strconv.FormatInt(n, 10)
	}
	return raw
}

// exportIntegerTextWithDefault 整数文本（对齐原 ExportValues.integerText 双参版）。
func exportIntegerTextWithDefault(value any, def int64) string {
	text := exportIntegerText(value)
	if text == "" {
		return strconv.FormatInt(def, 10)
	}
	return text
}

// exportParseCPUCores 解析 CPU 数量串（对齐原 ExportValues.parseCpuCores）。
//
// 只认 m / k / M / G 后缀（与 KbQuantityUtil 的 n/u 不同）。
func exportParseCPUCores(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	switch {
	case strings.HasSuffix(raw, "m"):
		v, err := strconv.ParseFloat(raw[:len(raw)-1], 64)
		if err != nil {
			return 0, false
		}
		return v / 1000, true
	case strings.HasSuffix(raw, "k"):
		v, err := strconv.ParseFloat(raw[:len(raw)-1], 64)
		if err != nil {
			return 0, false
		}
		return v * 1000, true
	case strings.HasSuffix(raw, "M"):
		v, err := strconv.ParseFloat(raw[:len(raw)-1], 64)
		if err != nil {
			return 0, false
		}
		return v * 1e6, true
	case strings.HasSuffix(raw, "G"):
		v, err := strconv.ParseFloat(raw[:len(raw)-1], 64)
		if err != nil {
			return 0, false
		}
		return v * 1e9, true
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// exportParseMemoryBytes 解析内存数量串（对齐原 ExportValues.parseMemoryBytes）。
func exportParseMemoryBytes(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	multiplier := 1.0
	numberPart := raw
	binary := []string{"Ki", "Mi", "Gi", "Ti", "Pi", "Ei"}
	for i, suffix := range binary {
		if strings.HasSuffix(raw, suffix) {
			multiplier = float64(int64(1) << (10 * (i + 1)))
			numberPart = raw[:len(raw)-len(suffix)]
			break
		}
	}
	if numberPart == raw {
		decimal := []string{"k", "M", "G", "T", "P", "E"}
		values := []float64{1000, 1e6, 1e9, 1e12, 1e15, 1e18}
		for i, suffix := range decimal {
			if strings.HasSuffix(raw, suffix) {
				multiplier = values[i]
				numberPart = raw[:len(raw)-1]
				break
			}
		}
	}
	v, err := strconv.ParseFloat(numberPart, 64)
	if err != nil {
		return 0, false
	}
	return v * multiplier, true
}

// exportFormatDecimal 保留 3 位小数并去尾零（对齐原 ExportValues.formatDecimal）。
//
// ⚠️ 原版用 BigDecimal.setScale(3, HALF_UP)；这里用最短十进制串做 HALF_UP 进位，
//
//	语义一致（仅在「恰好 .xxx5」的二进制边界上可能差 1 个最小单位）。
func exportFormatDecimal(value float64) string {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return ""
	}
	return exportRoundHalfUp3(strconv.FormatFloat(value, 'f', -1, 64))
}

// exportRoundHalfUp3 对十进制串做 HALF_UP 的 3 位小数舍入并去尾零。
func exportRoundHalfUp3(text string) string {
	negative := false
	if strings.HasPrefix(text, "-") {
		negative = true
		text = text[1:]
	}
	intPart := text
	fracPart := ""
	if i := strings.IndexByte(text, '.'); i >= 0 {
		intPart = text[:i]
		fracPart = text[i+1:]
	}
	if len(fracPart) > 3 {
		keep := []byte(fracPart[:3])
		if fracPart[3] >= '5' {
			i := len(keep) - 1
			for i >= 0 {
				if keep[i] < '9' {
					keep[i]++
					break
				}
				keep[i] = '0'
				i--
			}
			if i < 0 {
				intPart = exportAddOne(intPart)
			}
		}
		fracPart = string(keep)
	} else {
		for len(fracPart) < 3 {
			fracPart += "0"
		}
	}
	fracPart = strings.TrimRight(fracPart, "0")
	out := intPart
	if fracPart != "" {
		out = intPart + "." + fracPart
	}
	if negative && out != "0" {
		out = "-" + out
	}
	return out
}

// exportAddOne 给十进制整数字符串加一。
func exportAddOne(text string) string {
	digits := []byte(text)
	for i := len(digits) - 1; i >= 0; i-- {
		if digits[i] < '9' {
			digits[i]++
			return string(digits)
		}
		digits[i] = '0'
	}
	return "1" + string(digits)
}

// ---------------------------------------------------------------------------
// 审计（对齐原 ClusterCacheExportService.record）
// ---------------------------------------------------------------------------

// auditExportEvent 写导出审计事件（对齐原 record:395-455）。
//
// 原版把 metadata JSON 压缩后放进审计行的 req_body；失败只 warn（不影响导出）。
func (s *Services) auditExportEvent(ctx context.Context, r *model_cluster.ClusterCacheExportControllerExportReq,
	auditCtx *exportAuditContext, status int) {
	defer func() {
		if rec := recover(); rec != nil {
			logx.Warn("记录导出审计失败", "panic", rec)
		}
	}()
	metadata := map[string]any{
		"apiGroup": r.ApiGroup,
		"resource": r.Resource,
	}
	scopeCount := 0
	skipped := 0
	rows := 0
	truncated := false
	columns := []string{}
	if auditCtx != nil {
		scopeCount = len(auditCtx.resolvedScopes)
		skipped = auditCtx.skipped
		rows = auditCtx.rows
		truncated = auditCtx.truncated
		if len(auditCtx.columns) > 0 {
			columns = auditCtx.columns
		}
	}
	if len(columns) == 0 {
		for _, col := range r.Columns {
			if col != nil && col.Key != "" {
				columns = append(columns, col.Key)
			}
		}
	}
	metadata["scopeCount"] = scopeCount
	metadata["skippedScopes"] = skipped
	metadata["limit"] = exportClampLimit(int(r.Limit))
	metadata["rows"] = rows
	metadata["truncated"] = truncated
	metadata["columns"] = columns
	if r.Filters != nil {
		filterSummary := map[string]any{}
		putIfNotEmpty(filterSummary, "name", r.Filters.Name)
		putIfNotEmpty(filterSummary, "labelSelector", r.Filters.LabelSelector)
		putIfNotEmpty(filterSummary, "taintSelector", r.Filters.TaintSelector)
		putIfNotEmpty(filterSummary, "nodeStatus", r.Filters.NodeStatus)
		putIfNotEmpty(filterSummary, "orderBy", r.Filters.OrderBy)
		filterSummary["hasCreateTimeRange"] = r.Filters.CreateTimeStart != "" || r.Filters.CreateTimeEnd != ""
		metadata["filters"] = filterSummary
	}

	payload := jsonMarshalNoEscape(metadata)
	now := time.Now()
	entry := &db.TableAuditEvent{
		ID:        authNextUid(),
		RequestID: response.NewRequestID(),
		AppName:   auditAppName,
		HostName:  strPtr(auditHostName),
		Method:    strPtr("create"),
		Verb:      strPtr("create"),
		ScopeType: strPtr("kuboard"),
		APIGroup:  strPtr("cluster.kuboard.cn"),
		Resource:  strPtr("cluster-cache/export"),
		Instance:  strPtr(r.Resource + "@" + r.ApiGroup),
		Status:    &status,
		ReqTime:   &now,
		RespTime:  &now,
		ReqBody:   zlibCompress(payload),
	}
	if u := auth.FromContext(ctx); u != nil {
		entry.UserID = strPtr(u.ID)
		entry.UserName = strPtr(u.Username)
		source := u.Source
		if source == "" {
			source = "dao"
		}
		entry.UserSource = strPtr(source)
	}
	if clusterID := exportSingleClusterID(auditCtx); clusterID != "" {
		entry.ClusterID = strPtr(clusterID)
	}
	if err := s.auditInsert(entry); err != nil {
		logx.Warn("记录导出审计失败", "resource", r.Resource, "err", err)
	}
}

// putIfNotEmpty 写入非空值（对齐原 putIfPresent）。
func putIfNotEmpty(target map[string]any, key, value string) {
	if value != "" {
		target[key] = value
	}
}

// exportSingleClusterID 取唯一集群 id（对齐原 singleClusterId）。
func exportSingleClusterID(auditCtx *exportAuditContext) string {
	if auditCtx == nil || len(auditCtx.resolvedScopes) == 0 {
		return ""
	}
	ids := map[string]bool{}
	for _, scope := range auditCtx.resolvedScopes {
		cluster := scope
		if before, _, ok := strings.Cut(scope, "/"); ok {
			cluster = before
		}
		if cluster != "*" {
			ids[cluster] = true
		}
	}
	if len(ids) != 1 {
		return ""
	}
	for id := range ids {
		return id
	}
	return ""
}
