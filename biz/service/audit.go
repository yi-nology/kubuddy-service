package service

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/audit"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册审计日志相关路由。
func init() {
	Register("AuditEventController.listAuditEvent", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listAuditEvent(ctx, c, req)
	})
	Register("AuditEventController.listRevisionHistory", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listRevisionHistory(ctx, c, req)
	})
	Register("AuditEventController.getAuditEvent", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getAuditEvent(ctx, c, req)
	})
	Register("AuditEventController.listAuditSessionSummary", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listAuditSessionSummary(ctx, c, req)
	})
}

// auditDateLayouts 是原版 @DateTimeFormat(pattern = "yyyy-MM-dd'T'HH:mm:ss.SSSXXX") 的等价解析格式。
var auditDateLayouts = []string{
	"2006-01-02T15:04:05.000Z07:00",
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02T15:04:05.000",
	"2006-01-02T15:04:05",
}

// parseAuditDate 解析审计接口的时间参数。
//
// 解析失败时返回 Spring 的原文：Failed to convert 'xxx' with value: 'yyy'
func parseAuditDate(c *app.RequestContext, name, value string) (time.Time, bool) {
	for _, layout := range auditDateLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	problem.BadRequest(c, fmt.Sprintf("Failed to convert '%s' with value: '%s'", name, value))
	return time.Time{}, false
}

// auditPageParams 解析并校验分页参数。
//
// 对应原版 @Min(1) / @Max(100) 的校验消息（Spring 的默认文案）。
//
// ⚠️ 原版的 pageNum/pageSize 有 defaultValue（1 / 10）——**缺省**用默认值；
// 显式传 0 则触发 @Min(1) ⇒ 400。生成的模型把两者都变成 0，
// 这里用原始 query 参数区分「缺省」与「显式 0」。
func auditPageParams(c *app.RequestContext, method string, pageNum, pageSize int32) (int, int, bool) {
	if c.Query("pageNum") == "" {
		pageNum = 1
	}
	if c.Query("pageSize") == "" {
		pageSize = 10
	}
	if pageNum < 1 {
		response.Fail(c, http.StatusBadRequest, method+".pageNum: must be greater than or equal to 1")
		return 0, 0, false
	}
	if pageSize < 1 {
		response.Fail(c, http.StatusBadRequest, method+".pageSize: must be greater than or equal to 1")
		return 0, 0, false
	}
	if pageSize > 100 {
		response.Fail(c, http.StatusBadRequest, method+".pageSize: must be less than or equal to 100")
		return 0, 0, false
	}
	return int(pageNum), int(pageSize), true
}

// auditEventMetadataOut 是 AuditEvent 的 metadata。
type auditEventMetadataOut struct {
	UID string `json:"uid"`
}

// auditEventSpecOut 是 AuditEventSpec。
type auditEventSpecOut struct {
	RequestID      string `json:"requestId,omitempty"`
	UserID         string `json:"userId,omitempty"`
	UserName       string `json:"userName,omitempty"`
	UserSource     string `json:"userSource,omitempty"`
	RemoteIP       string `json:"remoteIp,omitempty"`
	ScopeType      string `json:"scopeType,omitempty"`
	ClusterID      string `json:"clusterId,omitempty"`
	Namespace      string `json:"namespace,omitempty"`
	Instance       string `json:"instance,omitempty"`
	UID            string `json:"uid,omitempty"`
	APIGroup       string `json:"apiGroup,omitempty"`
	Resource       string `json:"resource,omitempty"`
	Method         string `json:"method,omitempty"`
	Verb           string `json:"verb,omitempty"`
	ReqTime        string `json:"reqTime,omitempty"`
	Duration       int64  `json:"duration"`
	ClientKind     string `json:"clientKind,omitempty"`
	ClientName     string `json:"clientName,omitempty"`
	ClientVersion  string `json:"clientVersion,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	SessionIDOrigi string `json:"sessionIdOrigin,omitempty"`
	AccessKeyID    string `json:"accessKeyId,omitempty"`
	PlanID         string `json:"planId,omitempty"`
	PlanStepID     string `json:"planStepId,omitempty"`
}

// auditEventStatusOut 是 AuditEventStatus。
type auditEventStatusOut struct {
	Status     int      `json:"status,omitempty"`
	AppName    string   `json:"appName,omitempty"`
	HostName   string   `json:"hostName,omitempty"`
	UserAgent  string   `json:"userAgent,omitempty"`
	URL        string   `json:"url,omitempty"`
	Request    string   `json:"request,omitempty"`
	Response   string   `json:"response,omitempty"`
	ClientKind string   `json:"clientKind,omitempty"`
	ClientName string   `json:"clientName,omitempty"`
	ClientVer  string   `json:"clientVersion,omitempty"`
	SessionID  string   `json:"sessionId,omitempty"`
	PlanID     string   `json:"planId,omitempty"`
	PlanStepID string   `json:"planStepId,omitempty"`
	_          struct{} `json:"-"`
}

// auditEventOut 是 AuditEvent。
type auditEventOut struct {
	Metadata   auditEventMetadataOut `json:"metadata"`
	Spec       auditEventSpecOut     `json:"spec"`
	Status     auditEventStatusOut   `json:"status"`
	Kind       string                `json:"kind"`
	ApiVersion string                `json:"apiVersion"`
}

// auditResponseOut 是 AuditResponse（KuboardPage<AuditEvent> + tableExists）。
type auditResponseOut struct {
	List        []*auditEventOut `json:"list"`
	PageNum     int64            `json:"pageNum"`
	PageSize    int64            `json:"pageSize"`
	Total       int64            `json:"total"`
	TableExists bool             `json:"tableExists"`
}

// populateAuditEvent 把一行审计记录转成输出结构。
//
// 对应原 AuditEventService.populateAuditEvent。
func populateAuditEvent(e *db.TableAuditEvent) *auditEventOut {
	out := &auditEventOut{
		Metadata:   auditEventMetadataOut{UID: e.ID},
		Kind:       "AuditEvent",
		ApiVersion: "audit.kuboard.cn/v4",
	}
	out.Spec.RequestID = e.RequestID
	out.Spec.UserID = derefStr(e.UserID)
	out.Spec.UserName = derefStr(e.UserName)
	out.Spec.UserSource = derefStr(e.UserSource)
	out.Spec.RemoteIP = derefStr(e.RemoteIP)
	out.Spec.ScopeType = derefStr(e.ScopeType)
	out.Spec.ClusterID = derefStr(e.ClusterID)
	out.Spec.Namespace = derefStr(e.Namespace)
	out.Spec.Instance = derefStr(e.Instance)
	out.Spec.UID = derefStr(e.UID)
	out.Spec.APIGroup = derefStr(e.APIGroup)
	out.Spec.Resource = derefStr(e.Resource)
	out.Spec.Method = derefStr(e.Method)
	out.Spec.Verb = derefStr(e.Verb)
	if e.ReqTime != nil {
		out.Spec.ReqTime = response.FormatTime(*e.ReqTime)
	}
	if e.Duration != nil {
		out.Spec.Duration = *e.Duration
	}
	out.Spec.ClientKind = derefStr(e.ClientKind)
	out.Spec.ClientName = derefStr(e.ClientName)
	out.Spec.ClientVersion = derefStr(e.ClientVersion)
	out.Spec.SessionID = derefStr(e.SessionID)
	out.Spec.SessionIDOrigi = derefStr(e.SessionIDOrigi)
	out.Spec.AccessKeyID = derefStr(e.AccessKeyID)
	out.Spec.PlanID = derefStr(e.PlanID)
	out.Spec.PlanStepID = derefStr(e.PlanStepID)

	out.Status.AppName = e.AppName
	out.Status.HostName = derefStr(e.HostName)
	out.Status.UserAgent = derefStr(e.UserAgent)
	out.Status.URL = derefStr(e.RequestURI)
	if e.Status != nil {
		out.Status.Status = *e.Status
	}
	if len(e.ReqBody) > 0 {
		out.Status.Request = decompressAuditBody(e.ReqBody)
	}
	if len(e.RespBody) > 0 {
		out.Status.Response = decompressAuditBody(e.RespBody)
	}
	return out
}

// populateAuditEventSlim 是「列表 / 历史」投影：不带 appName / hostName / url / userAgent。
//
// 上游 listAuditEvents 与 listRevisionHistory 的 QueryWrapper 都显式 qw.select(...) 了一份
// **不含** app_name / host_name / request_uri / user_agent 的列清单
// （AuditEventService.java:194-226 与 :374-406）；被裁掉的列在 entry 上为 null，
// 再经 @JsonInclude(NON_NULL) 从报文里消失。只有 retrieveAuditEvent 的 selectById
// 走全列（AuditEventService.java:696-707），所以详情里才有这四项。
//
// 复刻端原先两处共用 populateAuditEvent ⇒ 列表比原版多出 4 个 status 键
// （2026-12-02 第二十五轮对拍实测，ISSUE-122 ⑥ 组一并收口）。
func populateAuditEventSlim(e *db.TableAuditEvent) *auditEventOut {
	out := populateAuditEvent(e)
	out.Status.AppName = ""
	out.Status.HostName = ""
	out.Status.UserAgent = ""
	out.Status.URL = ""
	return out
}

// decompressAuditBody 解压审计请求 / 响应体（Java Deflater ⇒ zlib 格式）。
func decompressAuditBody(raw []byte) string {
	r, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "Failed to decompress req_body"
	}
	defer r.Close()
	buf, err := io.ReadAll(r)
	if err != nil {
		return "Failed to decompress req_body"
	}
	return string(buf)
}

// auditTableExistsSQL 返回分表存在性探测语句（按方言分流）。
//
// ⚠ 历史缺陷（kubuddy#44）：旧实现只有 MySQL 口径（table_schema = DATABASE()），
// 而 DATABASE() 是 MySQL 专有函数 ⇒ PG/openGauss 上该语句直接报错
// （function database() does not exist）⇒ 探测恒为「不存在」
// ⇒ 审计列表 / 修订历史 / 会话汇总 / MCP 审计诊断在 PG 部署上**恒空**。
//
// PG/openGauss 口径**不加 schema 限定**，与建表侧判定同源
// （auditMonthTableExists 走同一条 auditTableExistsSQL）
// ⇒ 读写两侧对「表是否存在」不会分叉。
func auditTableExistsSQL(pg bool) string {
	if pg {
		return "SELECT COUNT(*) FROM information_schema.tables WHERE table_name = ?"
	}
	return "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?"
}

// auditUsesPG 判断当前部署是否走 PG/openGauss 方言（审计面的**唯一**方言口径）。
//
// 两个来源都认：DBDriver 是原始 env 值（可能是 postgres / postgresql /
// opengauss），SQLMode 是 config.normalize 归一后的口径（postgre /
// opengauss / mysql）—— 只认其一会漏掉一半部署形态（DB_DRIVER=mysql +
// DB_URL=jdbc:postgresql 归一后 SQLMode=postgre）。
func (s *Services) auditUsesPG() bool {
	if s == nil || s.Cfg == nil {
		return false
	}
	d := strings.ToLower(s.Cfg.DBDriver)
	if strings.Contains(d, "postgres") || strings.Contains(d, "opengauss") {
		return true
	}
	switch s.Cfg.SQLMode {
	case config.SQLModePostgre, config.SQLModeOpenGauss:
		return true
	}
	return false
}

// auditTableExists 判断分表是否存在。
//
// ⚠ 探测**失败**（DB 不可用 / 方言不支持 information_schema）≠「表不存在」：
// 旧实现把探测错误一律当「不存在」⇒ DB 抖动会伪装成「没有审计数据」。
// 现在探测失败按「存在」处理 ⇒ 调用点继续查，让后续查询暴露**真实错误**。
func (s *Services) auditTableExists(table string) bool {
	exists, err := s.auditTableExistsProbe(table)
	if err != nil {
		return true
	}
	return exists
}

// auditTableExistsProbe 是 auditTableExists 的可区分版本：返回 (存在?, 探测错误)。
// err != nil ⇒ 探测本身失败（**不是**「表不存在」），调用方可据此区分两种语义。
func (s *Services) auditTableExistsProbe(table string) (bool, error) {
	var count int64
	err := s.DB.Raw(auditTableExistsSQL(s.auditUsesPG()), table).Scan(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// isMissingTableErr 判断 GORM 错误是否是「表不存在」。
func isMissingTableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "1146") ||
		strings.Contains(msg, "42S02") ||
		strings.Contains(msg, "no such table")
}

// listAuditEvent 实现 GET /api/audit.kuboard.cn/v4/audit-event。
//
// 对应原 AuditEventController.listAuditEvent → AuditEventService.listAuditEvents。
func (s *Services) listAuditEvent(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*audit.AuditEventControllerListAuditEventReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := auditPageParams(c, "listAuditEvent", r.PageNum, r.PageSize)
	if !ok {
		return
	}
	startTime, ok := parseAuditDate(c, "startTime", r.StartTime)
	if !ok {
		return
	}
	var endTime *time.Time
	if r.EndTime != "" {
		t, ok := parseAuditDate(c, "endTime", r.EndTime)
		if !ok {
			return
		}
		endTime = &t
	}

	table := db.AuditEventTableName(startTime)
	if !s.auditTableExists(table) {
		response.OK(c, &auditResponseOut{
			List:        []*auditEventOut{},
			PageNum:     int64(pageNum),
			PageSize:    int64(pageSize),
			Total:       0,
			TableExists: false,
		})
		return
	}

	q := s.DB.Table(table)
	q = applyAuditFilters(q, r.UserId, r.ScopeType, r.ScopeCluster, r.ScopeNamespace, r.ApiGroup, r.Resource, r.Resources, r.Name,
		r.ClientKind, r.ClientName, r.PlanId, r.SessionId, r.AccessKeyId, r.Verb, r.Verbs, r.Status, startTime, endTime)

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询审计日志表失败 "+table)
		return
	}

	var rows []db.TableAuditEvent
	// 缺省 req_time DESC；带 sortBy/sortOrder 时走白名单（43 抓包口径：
	// reqTime/userName/verb/status/duration）。revision-history 那条不排序，保持原样。
	if err := listSortOrder(q, c.Query("sortBy"), c.Query("sortOrder"),
		"req_time DESC", auditListSortableColumns).
		Offset((pageNum - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询审计日志表失败 "+table)
		return
	}

	list := make([]*auditEventOut, 0, len(rows))
	for i := range rows {
		// 列表投影：上游列清单不含 app_name / host_name / request_uri / user_agent
		list = append(list, populateAuditEventSlim(&rows[i]))
	}
	response.OK(c, &auditResponseOut{
		List:        list,
		PageNum:     int64(pageNum),
		PageSize:    int64(pageSize),
		Total:       total,
		TableExists: true,
	})
}

// applyAuditFilters 追加审计事件的过滤条件（对应原 listAuditEvents 的 qw.eq / qw.in）。
func applyAuditFilters(q *gorm.DB, userId, scopeType, scopeCluster, scopeNamespace, apiGroup, resource string,
	resources []string, name, clientKind, clientName, planId, sessionId, accessKeyId, verb string,
	verbs []string, status int32, startTime time.Time, endTime *time.Time) *gorm.DB {
	if userId != "" {
		q = q.Where("user_id = ?", userId)
	}
	if scopeType != "" {
		q = q.Where("scope_type = ?", scopeType)
	}
	if scopeCluster != "" {
		q = q.Where("cluster_id = ?", scopeCluster)
	}
	if scopeNamespace != "" {
		q = q.Where("namespace = ?", scopeNamespace)
	}
	if apiGroup != "" {
		q = q.Where("api_group = ?", apiGroup)
	}
	if resource != "" {
		q = q.Where("resource = ?", resource)
	}
	if len(resources) > 0 {
		q = q.Where("resource IN ?", resources)
	}
	if name != "" {
		q = q.Where("instance = ?", name)
	}
	if clientKind != "" {
		q = q.Where("client_kind = ?", clientKind)
	}
	if clientName != "" {
		q = q.Where("client_name = ?", clientName)
	}
	if planId != "" {
		q = q.Where("plan_id = ?", planId)
	}
	if sessionId != "" {
		q = q.Where("session_id = ?", sessionId)
	}
	if accessKeyId != "" {
		q = q.Where("access_key_id = ?", accessKeyId)
	}
	if verb != "" {
		q = q.Where("verb = ?", verb)
	}
	if len(verbs) > 0 {
		q = q.Where("verb IN ?", verbs)
	}
	if status != 0 {
		q = q.Where("status = ?", status)
	}
	q = q.Where("req_time >= ?", startTime)
	if endTime != nil {
		q = q.Where("req_time <= ?", *endTime)
	}
	return q
}

// auditRevisionHistoryGranted 复现原版 evaluator.evaluate(apiResourceRuntime)。
//
// 对应原 KuboardUserAuthority.evaluate（31-140）：
//
//	group == "" ⇒ 置 "api"
//	scopeType / resource / cluster / namespace 任一为 **null** ⇒ 无权限
//	  （原版 propNotFound 只判 null，空串不算「缺」）
//	kuboard 作用域：查 "<group>-><resource>" / "<group>->*" / "*->*"
//	  外加特例 group=="audit.kuboard.cn" && verb==get && resource=="audit-event"
//	cluster 作用域：同三条 key，再按 cluster / "*" 取 verbs
//	namespace 作用域：同三条 key，再按 "<cluster>-><ns>" / "<cluster>->*" / "*->*" 取 verbs
//
// 这里按原版逐条实现（不直接复用 authz.Authority.Evaluate）：后者把
// resource=="" 提前判否，而原版空串 resource 仍会走 "<group>->*" / "*->*"
// 两条兜底 key ⇒ 持 *->* 的管理员在原版会被放行。
func (s *Services) auditRevisionHistoryGranted(ctx context.Context, c *app.RequestContext, r *audit.AuditEventControllerListRevisionHistoryReq) (bool, error) {
	u := auth.FromContext(ctx)
	if u == nil {
		return false, nil
	}
	a, err := auth.GetAuthority(s.DB, u.Source, u.ID)
	if err != nil {
		return false, err
	}
	args := c.Request.URI().QueryArgs()
	// propNotFound(scopeType) / propNotFound(resource)：只有 null 算「缺」。
	if !args.Has("scopeType") || !args.Has("resource") {
		return false, nil
	}
	group := r.ApiGroup
	if group == "" {
		group = "api"
	}
	const verb = string(authz.VerbGet)
	key0 := group + "->" + r.Resource
	key1 := group + "->*"
	key2 := "*->*"
	switch authz.ScopeType(r.ScopeType) {
	case authz.ScopeKubuddy:
		for _, k := range []string{key0, key1, key2} {
			if verbs, ok := a.Kubuddy[k]; ok && verbs[verb] {
				return true, nil
			}
		}
		if group == "audit.kuboard.cn" && r.Resource == "audit-event" {
			return true, nil
		}
	case authz.ScopeCluster:
		if !args.Has("scopeCluster") {
			return false, nil
		}
		for _, k := range []string{key0, key1, key2} {
			m, ok := a.Cluster[k]
			if !ok {
				continue
			}
			for _, cl := range []string{r.ScopeCluster, "*"} {
				if verbs, ok := m[cl]; ok && verbs[verb] {
					return true, nil
				}
			}
		}
	case authz.ScopeNamespace:
		if !args.Has("scopeCluster") || !args.Has("scopeNamespace") {
			return false, nil
		}
		nsKeys := []string{r.ScopeCluster + "->" + r.ScopeNamespace, r.ScopeCluster + "->*", key2}
		for _, k := range []string{key0, key1, key2} {
			m, ok := a.Namespace[k]
			if !ok {
				continue
			}
			for _, nk := range nsKeys {
				if verbs, ok := m[nk]; ok && verbs[verb] {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// listRevisionHistory 实现 GET /api/audit.kuboard.cn/v4/revision-history。
//
// 对应原 AuditEventController.listRevisionHistory → AuditEventService.listRevisionHistory。
func (s *Services) listRevisionHistory(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*audit.AuditEventControllerListRevisionHistoryReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize, ok := auditPageParams(c, "listRevisionHistory", r.PageNum, r.PageSize)
	if !ok {
		return
	}
	startTime, ok := parseAuditDate(c, "startTime", r.StartTime)
	if !ok {
		return
	}
	var endTime *time.Time
	if r.EndTime != "" {
		t, ok := parseAuditDate(c, "endTime", r.EndTime)
		if !ok {
			return
		}
		endTime = &t
	}

	// 原实现 AuditEventService.listRevisionHistory（282-296 / 414-417）：
	//   KuboardUrlApiResourceRuntime.builder().scopeType(..).cluster(..)
	//     .namespace(..).group(apiGroup).resource(..).containsUid(true).verb(get)
	//   boolean grant = evaluator.evaluate(apiResourceRuntime);
	//   · apiGroup **缺省**（null）⇒ evaluate 第一行 getGroup().equals("") 抛 NPE ⇒ 500
	//   · 授权不通过 ⇒ KuboardException(403, " 没有访问权限")
	//
	// 「缺省」与「空串」是两回事：空串 ⇒ group 被置成 "api" ⇒ 继续走授权判定。
	// ISSUE-085：此前复刻把两者混为一谈、且**完全没做授权判定** ⇒ 越权（200）。
	if !c.Request.URI().QueryArgs().Has("apiGroup") {
		response.Fail(c, http.StatusInternalServerError,
			`Cannot invoke "String.equals(Object)" because the return value of "cn.kuboard.security.KuboardUrlApiResourceRuntime.getGroup()" is null`)
		return
	}
	granted, err := s.auditRevisionHistoryGranted(ctx, c, r)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !granted {
		response.Fail(c, http.StatusForbidden, " 没有访问权限")
		return
	}

	table := db.AuditEventTableName(startTime)
	if !s.auditTableExists(table) {
		response.OK(c, &auditResponseOut{
			List:        []*auditEventOut{},
			PageNum:     int64(pageNum),
			PageSize:    int64(pageSize),
			Total:       0,
			TableExists: false,
		})
		return
	}

	q := s.DB.Table(table)
	if r.ScopeCluster != "" {
		q = q.Where("cluster_id = ?", r.ScopeCluster)
	}
	if r.ScopeNamespace != "" {
		q = q.Where("namespace = ?", r.ScopeNamespace)
	}
	if r.ApiGroup == "apps" && isApplicationResource(r.Resource) {
		q = q.Where("scope_type IN ?", []string{"namespace", "kuboard"})
		q = q.Where("api_group IN ?", []string{"cd.kuboard.cn", "apps"})
		q = q.Where("resource IN ?", []string{r.Resource, r.Resource + "/scale", "update-image-tag", "restart-workload"})
		q = q.Where("instance IN ?", []string{r.Name, r.Resource + "/" + r.Name})
	} else {
		if r.ScopeType != "" {
			q = q.Where("scope_type = ?", r.ScopeType)
		}
		q = q.Where("api_group = ?", r.ApiGroup)
		if r.Resource != "" {
			q = q.Where("resource = ?", r.Resource)
		}
		if r.Name != "" {
			q = q.Where("instance = ?", r.Name)
		}
	}
	if len(r.Verbs) > 0 {
		q = q.Where("verb IN ?", r.Verbs)
	}
	if r.Status != 0 {
		q = q.Where("status = ?", r.Status)
	}
	q = q.Where("req_time >= ?", startTime)
	if endTime != nil {
		q = q.Where("req_time <= ?", *endTime)
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询审计日志表失败 "+table)
		return
	}
	var rows []db.TableAuditEvent
	// ISSUE-25：排序补唯一 tiebreaker（id ASC）⇒ 全序。审计是持续写入的数据，
	// offset 翻页在并发写入下会漏记录 / 重复记录（平台侧协议见 README §8）。
	if err := orderStable(q, "req_time DESC").Offset((pageNum - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询审计日志表失败 "+table)
		return
	}

	list := make([]*auditEventOut, 0, len(rows))
	for i := range rows {
		// 历史投影同上：上游 listRevisionHistory 的列清单与列表一致（AuditEventService.java:374-406）
		list = append(list, populateAuditEventSlim(&rows[i]))
	}
	response.OK(c, &auditResponseOut{
		List:        list,
		PageNum:     int64(pageNum),
		PageSize:    int64(pageSize),
		Total:       total,
		TableExists: true,
	})
}

// isApplicationResource 判断是否属于「应用类」资源（原 APPLICATION_RESOURCES）。
func isApplicationResource(resource string) bool {
	switch resource {
	case "deployments", "statefulsets", "daemonsets":
		return true
	}
	return false
}

// getAuditEvent 实现 GET /api/audit.kuboard.cn/v4/audit-event/{uid}。
//
// 对应原 AuditEventController.getAuditEvent → AuditEventService.retrieveAuditEvent。
func (s *Services) getAuditEvent(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*audit.AuditEventControllerGetAuditEventReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	reqTime, ok := parseAuditDate(c, "requestTime", r.RequestTime)
	if !ok {
		return
	}
	table := db.AuditEventTableName(reqTime)
	if !s.auditTableExists(table) {
		response.Fail(c, http.StatusInternalServerError, auditMissingTableMessage(table))
		return
	}
	var row db.TableAuditEvent
	if err := s.DB.Table(table).Where("id = ?", r.UID).First(&row).Error; err != nil {
		if isMissingTableErr(err) {
			response.Fail(c, http.StatusInternalServerError, auditMissingTableMessage(table))
			return
		}
		// 原实现：selectById 返回 null ⇒ populateAuditEvent(null) ⇒ NPE ⇒ 500
		response.Fail(c, http.StatusInternalServerError,
			`Cannot invoke "cn.kuboard.audit.entity.AuditEventEntry.getId()" because "entry" is null`)
		return
	}
	response.OK(c, populateAuditEvent(&row))
}

// auditMissingTableMessage 构造「审计分表不存在」的错误消息。
func auditMissingTableMessage(table string) string {
	return fmt.Sprintf("\n### Error querying database.  Cause: java.sql.SQLSyntaxErrorException: Table '%s' doesn't exist\n"+
		"### The error may exist in cn/kuboard/audit/appender/AuditEventMapper.java (best guess)\n"+
		"### The error may involve defaultParameterMap\n"+
		"### The error occurred while setting parameters\n"+
		"### SQL: SELECT id,request_id,app_name,host_name,user_id,user_name,user_agent,user_source,remote_ip,scope_type,"+
		"cluster_id,namespace,instance,uid,api_group,resource,verb,method,client_kind,client_name,client_version,"+
		"session_id,session_id_origin,access_key_id,plan_id,plan_step_id,req_body,resp_body,request_uri,status,req_time,"+
		"resp_time,duration FROM %s WHERE id=?\n"+
		"### Cause: java.sql.SQLSyntaxErrorException: Table '%s' doesn't exist\n; bad SQL grammar []", table, table, table)
}

// auditSessionSummaryOut 是 AuditSessionSummary。
type auditSessionSummaryOut struct {
	SessionID       string `json:"sessionId,omitempty"`
	SessionIDOrigin string `json:"sessionIdOrigin,omitempty"`
	UserID          string `json:"userId,omitempty"`
	UserName        string `json:"userName,omitempty"`
	ClientName      string `json:"clientName,omitempty"`
	ClientVersion   string `json:"clientVersion,omitempty"`
	AccessKeyID     string `json:"accessKeyId,omitempty"`
	StartTime       string `json:"startTime,omitempty"`
	EndTime         string `json:"endTime,omitempty"`
	OpCount         int64  `json:"opCount"`
	SuccessCount    int64  `json:"successCount"`
	FailCount       int64  `json:"failCount"`
	PlanCount       int64  `json:"planCount"`
	ClusterCount    int64  `json:"clusterCount"`
}

// auditSessionPageOut 是 KuboardPage<AuditSessionSummary>。
type auditSessionPageOut struct {
	List     []*auditSessionSummaryOut `json:"list"`
	PageNum  int64                     `json:"pageNum"`
	PageSize int64                     `json:"pageSize"`
	Total    int64                     `json:"total"`
}

// listAuditSessionSummary 实现 GET /api/audit.kuboard.cn/v4/audit-event/session-summary。
//
// 对应原 AuditEventController.listAuditSessionSummary → AuditEventService.listSessionSummaries。
//
// 会话聚合固定为 mcp：client_kind='mcp' AND session_id IS NOT NULL AND session_id <> ”。
func (s *Services) listAuditSessionSummary(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*audit.AuditEventControllerListAuditSessionSummaryReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	pageNum, pageSize, ok := auditPageParams(c, "listAuditSessionSummary", r.PageNum, r.PageSize)
	if !ok {
		return
	}
	startTime, ok := parseAuditDate(c, "startTime", r.StartTime)
	if !ok {
		return
	}
	var endTime *time.Time
	if r.EndTime != "" {
		t, ok := parseAuditDate(c, "endTime", r.EndTime)
		if !ok {
			return
		}
		endTime = &t
	}

	table := db.AuditEventTableName(startTime)
	if !s.auditTableExists(table) {
		response.OK(c, &auditSessionPageOut{
			List:     []*auditSessionSummaryOut{},
			PageNum:  int64(pageNum),
			PageSize: int64(pageSize),
			Total:    0,
		})
		return
	}

	q := s.DB.Table(table).
		Where("client_kind = ?", "mcp").
		Where("session_id IS NOT NULL").
		Where("session_id <> ''")
	if r.UserId != "" {
		q = q.Where("user_id = ?", r.UserId)
	}
	if r.ScopeType != "" {
		q = q.Where("scope_type = ?", r.ScopeType)
	}
	if r.ScopeCluster != "" {
		q = q.Where("cluster_id = ?", r.ScopeCluster)
	}
	if r.ScopeNamespace != "" {
		q = q.Where("namespace = ?", r.ScopeNamespace)
	}
	if r.ApiGroup != "" {
		q = q.Where("api_group = ?", r.ApiGroup)
	}
	if r.Resource != "" {
		q = q.Where("resource = ?", r.Resource)
	}
	if len(r.Resources) > 0 {
		q = q.Where("resource IN ?", r.Resources)
	}
	if r.Name != "" {
		q = q.Where("instance = ?", r.Name)
	}
	if r.ClientName != "" {
		q = q.Where("client_name = ?", r.ClientName)
	}
	if r.PlanId != "" {
		q = q.Where("plan_id = ?", r.PlanId)
	}
	if r.SessionId != "" {
		q = q.Where("session_id = ?", r.SessionId)
	}
	if r.AccessKeyId != "" {
		q = q.Where("access_key_id = ?", r.AccessKeyId)
	}
	if r.Verb != "" {
		q = q.Where("verb = ?", r.Verb)
	}
	if len(r.Verbs) > 0 {
		q = q.Where("verb IN ?", r.Verbs)
	}
	if r.Status != 0 {
		q = q.Where("status = ?", r.Status)
	}
	q = q.Where("req_time >= ?", startTime)
	if endTime != nil {
		q = q.Where("req_time <= ?", *endTime)
	}

	// 原 mapper 的聚合 SQL：
	//   SELECT session_id, MAX(user_id) …, MIN(req_time) start_time, MAX(req_time) end_time,
	//          COUNT(*) op_count, SUM(CASE WHEN status>=200 AND status<300 THEN 1 ELSE 0 END) success_count,
	//          COUNT(DISTINCT plan_id) plan_count, COUNT(DISTINCT cluster_id) cluster_count
	//   FROM kb_audit_event GROUP BY session_id ORDER BY end_time DESC
	type aggRow struct {
		SessionID       *string
		UserID          *string
		UserName        *string
		ClientName      *string
		ClientVersion   *string
		AccessKeyID     *string
		SessionIDOrigin *string
		StartTime       *time.Time
		EndTime         *time.Time
		OpCount         int64
		SuccessCount    int64
		PlanCount       int64
		ClusterCount    int64
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Distinct("session_id").Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询审计日志表失败 "+table)
		return
	}

	var rows []aggRow
	q = q.Select(`session_id, MAX(user_id) AS user_id, MAX(user_name) AS user_name,
		MAX(client_name) AS client_name, MAX(client_version) AS client_version,
		MAX(access_key_id) AS access_key_id, MAX(session_id_origin) AS session_id_origin,
		MIN(req_time) AS start_time, MAX(req_time) AS end_time, COUNT(*) AS op_count,
		SUM(CASE WHEN status >= 200 AND status < 300 THEN 1 ELSE 0 END) AS success_count,
		COUNT(DISTINCT plan_id) AS plan_count, COUNT(DISTINCT cluster_id) AS cluster_count`).
		Group("session_id")
	// ISSUE-25：聚合行的 tiebreaker 用 session_id（主键 id 不在 GROUP BY 里）。
	for _, clause := range auditSessionSummaryOrderClauses() {
		q = q.Order(clause)
	}
	err := q.Offset((pageNum - 1) * pageSize).
		Limit(pageSize).
		Scan(&rows).Error
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询审计日志表失败 "+table)
		return
	}

	list := make([]*auditSessionSummaryOut, 0, len(rows))
	for _, row := range rows {
		item := &auditSessionSummaryOut{
			SessionID:       derefStr(row.SessionID),
			SessionIDOrigin: derefStr(row.SessionIDOrigin),
			UserID:          derefStr(row.UserID),
			UserName:        derefStr(row.UserName),
			ClientName:      derefStr(row.ClientName),
			ClientVersion:   derefStr(row.ClientVersion),
			AccessKeyID:     derefStr(row.AccessKeyID),
			OpCount:         row.OpCount,
			SuccessCount:    row.SuccessCount,
			PlanCount:       row.PlanCount,
			ClusterCount:    row.ClusterCount,
		}
		if row.StartTime != nil {
			item.StartTime = response.FormatTime(*row.StartTime)
		}
		if row.EndTime != nil {
			item.EndTime = response.FormatTime(*row.EndTime)
		}
		item.FailCount = item.OpCount - item.SuccessCount
		list = append(list, item)
	}

	response.OK(c, &auditSessionPageOut{
		List:     list,
		PageNum:  int64(pageNum),
		PageSize: int64(pageSize),
		Total:    total,
	})
}
