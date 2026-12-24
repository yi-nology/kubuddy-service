package service

// 审计查询对外接口（ISSUE-27 判据 1 / 3 / 4）。
//
// 平台（fuxi）要对齐 kubuddy 的审计事件做对账，但审计表**按月分表**
//（kb_audit_event_<yyyyMM>）⇒ 平台若按单一表名同步，会随月份切换而失效；
// 跨月边界的数据（月初写、月初查）也易漏。
//
// 本接口把「物理分表」收进服务端：
//   · 请求给**时间范围**（startTime / endTime），服务端自己展开成该范围覆盖的月表；
//   · 翻页用**游标**（keyset），不是 offset ⇒ 并发写入下不漏不重；
//   · 排序是全序：req_time ASC, id ASC（id 是主键 ⇒ 唯一 tiebreaker）；
//   · 每条事件带**跨月唯一**的 eventId ⇒ 平台按它幂等入库。
//
// 落点：**19095 独立端口**（主端口的路径集合是 819 例黄金对拍的契约面，
// docs/ISSUES.md + README §7.2 ⇒ 新增对外接口一律不落主端口）。
// 鉴权与主端口审计列表同一把尺子：JWT 或（显式打开的）机器凭据 + 审计读权限。
//
// 对外契约（请求 / 响应 / 游标编码 / 边界）见 docs/audit-table-lifecycle.md。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/middleware"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

const (
	// auditQueryDefaultLimit 是单页默认条数。
	auditQueryDefaultLimit = 100
	// auditQueryMaxLimit 是单页最大条数。
	auditQueryMaxLimit = 1000
	// auditQueryMaxMonthsHard 是单次查询跨越月表数的硬上限。
	auditQueryMaxMonthsHard = 36
	// auditCursorVersion 是游标载荷版本（载荷不透明，版本只用于演进时的自检）。
	auditCursorVersion = 1
)

// errAuditCursorOutOfRange 表示游标指向的月表不在本次查询范围内。
var errAuditCursorOutOfRange = errors.New("游标指向的月表不在查询范围内")

// auditQueryTimeLayouts 是审计查询接口接受的时间格式。
//
// 为什么不复用 auditDateLayouts：那份是**主端口的契约面**（解析失败 ⇒ 400
// "Failed to convert ..."）⇒ 不能顺手加格式（会改动已对拍的失败口径）。
// 本接口是新契约，可以更宽：额外接受 RFC3339 纳秒精度与纯日期。
var auditQueryTimeLayouts = []string{
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

// auditQueryFilters 是审计查询的过滤条件（平台对账常用的几列）。
//
// 为什么只有这几列：够平台按「谁 / 用哪把机器凭据 / 动了哪个集群资源」对账，
// 又不至于把查询面开成万能检索（每个过滤列都是月表上的一个条件）。
type auditQueryFilters struct {
	UserID      string
	ClientKind  string
	ClientName  string
	AccessKeyID string
	ClusterID   string
	Namespace   string
	Verb        string
}

// auditQueryItem 是对外的审计事件（扁平结构，平台按字段对账）。
//
// eventId 是**跨月唯一**的事件标识：优先取 event_id 列（RFC 4122 v4 UUID）；
// 存量月表没有该列时降级用行主键 id（雪花口径，跨月唯一）—— 详见
// docs/audit-table-lifecycle.md 的「事件 ID」一节。
//
// ⚠️ 不返回 req_body / resp_body：请求/响应体是审计留痕的体积大头
// （zlib 压缩后仍可达数 KB），对账用不上；平台要原文得走主端口的详情接口。
type auditQueryItem struct {
	EventID       string `json:"eventId"`
	ID            string `json:"id"`
	RequestID     string `json:"requestId"`
	ReqTime       string `json:"reqTime"`
	RespTime      string `json:"respTime,omitempty"`
	Duration      int64  `json:"duration"`
	Status        int    `json:"status,omitempty"`
	Method        string `json:"method,omitempty"`
	Verb          string `json:"verb,omitempty"`
	ScopeType     string `json:"scopeType,omitempty"`
	APIGroup      string `json:"apiGroup,omitempty"`
	Resource      string `json:"resource,omitempty"`
	ClusterID     string `json:"clusterId,omitempty"`
	Namespace     string `json:"namespace,omitempty"`
	Instance      string `json:"instance,omitempty"`
	UID           string `json:"uid,omitempty"`
	UserID        string `json:"userId,omitempty"`
	UserName      string `json:"userName,omitempty"`
	UserSource    string `json:"userSource,omitempty"`
	RemoteIP      string `json:"remoteIp,omitempty"`
	UserAgent     string `json:"userAgent,omitempty"`
	RequestURI    string `json:"requestUri,omitempty"`
	ClientKind    string `json:"clientKind,omitempty"`
	ClientName    string `json:"clientName,omitempty"`
	ClientVersion string `json:"clientVersion,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	AccessKeyID   string `json:"accessKeyId,omitempty"`
	PlanID        string `json:"planId,omitempty"`
	PlanStepID    string `json:"planStepId,omitempty"`
}

// auditQueryResponse 是审计查询的响应体。
//
// nextCursor 是**不透明**游标串：原样回传即可拿到下一页；空串表示没有更多。
// hasMore 表示「当前范围内是否还有未返回的行」。
type auditQueryResponse struct {
	Items      []*auditQueryItem `json:"items"`
	NextCursor string            `json:"nextCursor"`
	HasMore    bool              `json:"hasMore"`
	StartTime  string            `json:"startTime"`
	EndTime    string            `json:"endTime"`
}

// auditCursor 是游标载荷（对外是 base64url 的不透明串）。
//
// 为什么载荷里放「表名 + 行 id」而不是时间戳：水位比较必须用**库里存的那个值**，
// 若把 req_time 编码进游标再解回来，时区/精度口径会与服务端直接读库的值错位
// ⇒ 比较可能漏行或重行。改成记住「哪张表 + 哪一行」，水位时间由服务端回库读
// ⇒ 比较用的就是库里那个值，与写入侧逐字一致。
//
// Scope 是查询范围指纹：把游标钉在它产生的那个范围上（换范围翻页 ⇒ 400）。
// End 是生效的结束时间：请求省略 endTime 时由游标带回（否则每页的「now」都在变
// ⇒ 范围指纹对不上 ⇒ 游标永远失效）。
type auditCursor struct {
	Version int    `json:"v"`
	Table   string `json:"t"`
	ID      string `json:"i"`
	Scope   string `json:"s"`
	End     string `json:"e"`
}

// registerAuditQueryRoute 把审计查询路由挂到 19095 mux（与 logstream 同端口）。
//
// ⚠️ 不能挂主端口：主端口的路径集合是 819 例黄金对拍的契约面 ⇒ 新增对外接口
// 一律落 19095 独立端口（既有模式见 logstream_server.go 的各 register*Route）。
func (s *Services) registerAuditQueryRoute(mux *http.ServeMux) {
	mux.HandleFunc("/audit/events", s.handleAuditEvents)
}

// handleAuditEvents 实现 GET /audit/events（19095 独立端口）。
func (s *Services) handleAuditEvents(w http.ResponseWriter, r *http.Request) {
	// CORS：与同端口其它端点一致（浏览器跨端口访问）。
	origin := r.Header.Get("Origin")
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		auditQueryWriteError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}

	user, ok := s.auditQueryAuthenticate(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		auditQueryWriteError(w, http.StatusUnauthorized, "未认证")
		return
	}
	if !s.auditQueryAllowed(user) {
		auditQueryWriteError(w, http.StatusForbidden, "没有权限读取审计事件")
		return
	}

	res, code, msg := s.auditQuery(r.URL.Query())
	if code != http.StatusOK {
		auditQueryWriteError(w, code, msg)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

// auditQueryWriteError 写 JSON 错误体（机器客户端按 JSON 解析，不要 text/plain）。
func auditQueryWriteError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// auditQueryAuthenticate 认证审计查询请求。
//
// 两种凭证（与主端口一致）：
//  1. Authorization: Bearer <JWT>     —— 人类会话；
//  2. Authorization: Bearer <AK>.<SK> —— 机器凭据（需 AUTH_ACCEPT_ACCESS_KEY=1）。
//
// 为什么机器凭据要显式开关：README §7.1 已把「AK.SK 打普通 API 一律 401」
// 定为黄金对拍事实 ⇒ 默认关闭；审计查询面是对外新增面，机器凭据的启用口径
// 与 REST 面**共用同一个开关**，不另开一条（免得出现两套「机器凭据是否可用」）。
func (s *Services) auditQueryAuthenticate(r *http.Request) (*auth.User, bool) {
	if s == nil {
		return nil, false
	}
	token := auth.BearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return nil, false
	}
	// 机器凭据：<AK>.<SK> 是两段，JWT 是三段 ⇒ 形状先分。
	if strings.Count(token, ".") == 1 {
		if !middleware.AccessKeyRESTEnabled() {
			return nil, false
		}
		u, ok := auth.ResolveAccessKey(s.DB, token)
		if !ok {
			return nil, false
		}
		// #112：机器凭据同样过账号状态闸（CheckAuthority）。
		if code, _ := s.checkStreamSessionGate(u.ID, u.Username, u.Source, ""); code != 0 {
			return nil, false
		}
		return u, true
	}
	if s.Keys == nil {
		return nil, false
	}
	kp, err := s.Keys.Keys()
	if err != nil {
		return nil, false
	}
	claims, err := kp.Parse(token)
	if err != nil {
		return nil, false
	}
	// #112：JWT 同样过会话生命周期闸（黑名单 / StaleLogin / 账号禁用）。
	if code, _ := s.checkStreamSessionGate(claims.Subject, claims.Username, claims.Source, claims.ID); code != 0 {
		return nil, false
	}
	return &auth.User{ID: claims.Subject, Username: claims.Username, Source: claims.Source}, true
}

// auditQueryAllowed 判定调用方是否有权读取审计事件。
//
// 口径与主端口审计列表一致（pkg/middleware/apiauthz.go → authz.AnalyzeK8sApi
// 对 /api/audit.kuboard.cn/v4/audit-event 得出 group=audit.kuboard.cn /
// resource=audit-event / verb=list）⇒ 对外面用同一把尺子，不另开口子。
func (s *Services) auditQueryAllowed(u *auth.User) bool {
	if s == nil || u == nil {
		return false
	}
	authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
	if err != nil {
		return false
	}
	return authority.Evaluate(&authz.ApiResource{
		ScopeType:  authz.ScopeKubuddy,
		Group:      "audit.kuboard.cn",
		Resource:   "audit-event",
		Verb:       authz.VerbList,
		Acceptable: true,
	})
}

// auditQuery 解析参数并执行一次查询（返回响应体，或 HTTP 状态码 + 错误文案）。
func (s *Services) auditQuery(q url.Values) (*auditQueryResponse, int, string) {
	// ---- 时间范围 ----
	startRaw := strings.TrimSpace(q.Get("startTime"))
	if startRaw == "" {
		return nil, http.StatusBadRequest, "startTime 必填"
	}
	start, ok := parseAuditTimeValue(startRaw)
	if !ok {
		return nil, http.StatusBadRequest, "startTime 格式非法：" + startRaw
	}

	// ---- 游标 ----
	var cur *auditCursor
	if raw := strings.TrimSpace(q.Get("cursor")); raw != "" {
		c, err := decodeAuditCursor(raw)
		if err != nil {
			return nil, http.StatusBadRequest, "游标非法：" + err.Error()
		}
		cur = &c
	}

	// ---- 结束时间 ----
	// 省略 endTime 时优先用游标带回的值：否则每页的「now」都在变 ⇒ 范围指纹
	// 对不上 ⇒ 游标永远失效（第一页就没法翻页）。
	end := time.Time{}
	if raw := strings.TrimSpace(q.Get("endTime")); raw != "" {
		t, ok := parseAuditTimeValue(raw)
		if !ok {
			return nil, http.StatusBadRequest, "endTime 格式非法：" + raw
		}
		end = t
	} else if cur != nil && cur.End != "" {
		t, err := time.Parse(time.RFC3339Nano, cur.End)
		if err != nil {
			return nil, http.StatusBadRequest, "游标里的结束时间非法"
		}
		end = t
	} else {
		end = time.Now()
	}
	if end.Before(start) {
		return nil, http.StatusBadRequest, "endTime 不得早于 startTime"
	}

	// ---- 单页条数 ----
	limit := auditQueryDefaultLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > auditQueryMaxLimit {
			return nil, http.StatusBadRequest, "limit 必须是 1 - " + strconv.Itoa(auditQueryMaxLimit) + " 之间的整数"
		}
		limit = n
	}

	// ---- 过滤条件 ----
	f := auditQueryFilters{
		UserID:      strings.TrimSpace(q.Get("userId")),
		ClientKind:  strings.TrimSpace(q.Get("clientKind")),
		ClientName:  strings.TrimSpace(q.Get("clientName")),
		AccessKeyID: strings.TrimSpace(q.Get("accessKeyId")),
		ClusterID:   strings.TrimSpace(q.Get("clusterId")),
		Namespace:   strings.TrimSpace(q.Get("namespace")),
		Verb:        strings.TrimSpace(q.Get("verb")),
	}

	// ---- 范围指纹：游标只在自己产生的那个范围里有效 ----
	scope := auditQueryScope(start, end, f)
	if cur != nil && cur.Scope != scope {
		return nil, http.StatusBadRequest, "游标与查询范围不匹配（翻页期间 startTime / endTime / 过滤条件必须保持不变）"
	}

	// ---- 展开成月表（平台不需要知道物理分表）----
	tables := db.AuditEventTableNames(start, end)
	maxMonths := s.auditQueryMaxMonths()
	if len(tables) > maxMonths {
		return nil, http.StatusBadRequest, "查询范围跨 " + strconv.Itoa(len(tables)) + " 个月，超过上限 " +
			strconv.Itoa(maxMonths) + " 个月（请按月分段拉取）"
	}

	res, err := s.auditQueryEvents(tables, start, end, f, cur, limit, scope)
	if err != nil {
		if errors.Is(err, errAuditCursorOutOfRange) {
			return nil, http.StatusBadRequest, err.Error()
		}
		return nil, http.StatusInternalServerError, "查询审计事件失败：" + err.Error()
	}
	res.StartTime = response.FormatTime(start)
	res.EndTime = response.FormatTime(end)
	return res, http.StatusOK, ""
}

// auditQueryEvents 跨月表执行一次游标翻页查询。
func (s *Services) auditQueryEvents(tables []string, start, end time.Time, f auditQueryFilters, cur *auditCursor, limit int, scope string) (*auditQueryResponse, error) {
	res := &auditQueryResponse{Items: make([]*auditQueryItem, 0, limit)}

	// 游标指向的月表必须落在本次范围内（范围变了还拿旧游标来翻 ⇒ 400）。
	from := 0
	if cur != nil {
		idx := -1
		for i, t := range tables {
			if t == cur.Table {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, errAuditCursorOutOfRange
		}
		from = idx
	}

	budget := limit
	lastTable, lastID := "", ""
	for i := from; i < len(tables); i++ {
		table := tables[i]
		// 该月表不存在 ⇒ 该月没有审计数据，跳过（平台不必知道物理分表）。
		if exists, err := s.auditTableExistsProbe(table); err == nil && !exists {
			continue
		}

		var wm *auditWatermark
		if i == from && cur != nil {
			w, err := s.auditWatermark(cur.Table, cur.ID)
			switch {
			case err == nil:
				wm = w
			case isMissingTableErr(err):
				// 月表已被保留期清理 ⇒ 后续月表从头开始。
				wm = nil
			case errors.Is(err, gorm.ErrRecordNotFound):
				// 水位行不见了（行只随整表删，正常不会发生）⇒ 从该表头开始。
				wm = nil
			default:
				return nil, err
			}
		}

		rows, err := s.auditQueryTable(table, f, start, end, wm, budget+1)
		if err != nil {
			if isMissingTableErr(err) {
				continue
			}
			return nil, err
		}

		trimmed := false
		if len(rows) > budget {
			res.HasMore = true
			trimmed = true
			rows = rows[:budget]
		}
		for idx := range rows {
			res.Items = append(res.Items, newAuditQueryItem(&rows[idx]))
			lastTable, lastID = table, rows[idx].ID
		}
		budget -= len(rows)
		if budget <= 0 {
			if !trimmed {
				// 本页刚好填满、当前月表已取完 ⇒ 还要确认后面的月表里有没有数据，
				// 否则 hasMore 会被误报成 false（平台以为已经拉完）。
				res.HasMore = s.auditQueryHasMore(tables[i+1:], f, start, end)
			}
			break
		}
	}

	if len(res.Items) > 0 {
		res.NextCursor = encodeAuditCursor(auditCursor{
			Version: auditCursorVersion,
			Table:   lastTable,
			ID:      lastID,
			Scope:   scope,
			End:     end.Format(time.RFC3339Nano),
		})
	}
	return res, nil
}

// auditWatermark 是 keyset 翻页的水位（req_time + 行 id）。
type auditWatermark struct {
	ReqTime time.Time
	ID      string
}

// auditWatermark 回库读水位行的 req_time。
//
// 为什么回库读而不是从游标里解：水位比较必须用**库里存的那个值**（时区与精度
// 口径与写入侧逐字一致）⇒ 游标只记「哪张表 + 哪一行」。
func (s *Services) auditWatermark(table, id string) (*auditWatermark, error) {
	var row db.TableAuditEvent
	if err := s.DB.Table(table).Select("id, req_time").Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	if row.ReqTime == nil {
		// req_time 为空的行没有排序意义（写入口径恒有值）⇒ 视为水位缺失。
		return nil, gorm.ErrRecordNotFound
	}
	return &auditWatermark{ReqTime: *row.ReqTime, ID: row.ID}, nil
}

// auditQueryTable 在单张月表上按 keyset 取一页。
func (s *Services) auditQueryTable(table string, f auditQueryFilters, start, end time.Time, wm *auditWatermark, limit int) ([]db.TableAuditEvent, error) {
	q := s.DB.Table(table)
	q = applyAuditQueryFilters(q, f, start, end)
	if wm != nil {
		// keyset：严格大于水位 (req_time, id) ⇒ 与 ORDER BY 同一全序 ⇒ 并发写入下不漏不重。
		q = q.Where("(req_time > ? OR (req_time = ? AND id > ?))", wm.ReqTime, wm.ReqTime, wm.ID)
	}
	var rows []db.TableAuditEvent
	// req_time ASC + id ASC：主键做唯一 tiebreaker ⇒ 全序（与主端口列表同口径）。
	if err := q.Order("req_time ASC").Order("id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// applyAuditQueryFilters 追加审计查询的过滤条件与时间范围。
func applyAuditQueryFilters(q *gorm.DB, f auditQueryFilters, start, end time.Time) *gorm.DB {
	if f.UserID != "" {
		q = q.Where("user_id = ?", f.UserID)
	}
	if f.ClientKind != "" {
		q = q.Where("client_kind = ?", f.ClientKind)
	}
	if f.ClientName != "" {
		q = q.Where("client_name = ?", f.ClientName)
	}
	if f.AccessKeyID != "" {
		q = q.Where("access_key_id = ?", f.AccessKeyID)
	}
	if f.ClusterID != "" {
		q = q.Where("cluster_id = ?", f.ClusterID)
	}
	if f.Namespace != "" {
		q = q.Where("namespace = ?", f.Namespace)
	}
	if f.Verb != "" {
		q = q.Where("verb = ?", f.Verb)
	}
	q = q.Where("req_time >= ?", start)
	q = q.Where("req_time <= ?", end)
	return q
}

// auditQueryHasMore 判断后续月表里是否还有匹配行。
//
// 什么时候用：本页刚好被填满、而当前月表已被取完 —— 此时「后面还有没有数据」
// 取决于后续月表，不查就会把 hasMore 误报成 false。
func (s *Services) auditQueryHasMore(tables []string, f auditQueryFilters, start, end time.Time) bool {
	for _, table := range tables {
		if exists, err := s.auditTableExistsProbe(table); err == nil && !exists {
			continue
		}
		rows, err := s.auditQueryTable(table, f, start, end, nil, 1)
		if err != nil {
			if isMissingTableErr(err) {
				continue
			}
			return false
		}
		if len(rows) > 0 {
			return true
		}
	}
	return false
}

// newAuditQueryItem 把一行审计记录转成对外结构。
func newAuditQueryItem(e *db.TableAuditEvent) *auditQueryItem {
	item := &auditQueryItem{
		// 事件 ID 默认用主键 id；存量月表没有 event_id 列时就是它（跨月唯一）。
		EventID:       e.ID,
		ID:            e.ID,
		RequestID:     e.RequestID,
		Method:        derefStr(e.Method),
		Verb:          derefStr(e.Verb),
		ScopeType:     derefStr(e.ScopeType),
		APIGroup:      derefStr(e.APIGroup),
		Resource:      derefStr(e.Resource),
		ClusterID:     derefStr(e.ClusterID),
		Namespace:     derefStr(e.Namespace),
		Instance:      derefStr(e.Instance),
		UID:           derefStr(e.UID),
		UserID:        derefStr(e.UserID),
		UserName:      derefStr(e.UserName),
		UserSource:    derefStr(e.UserSource),
		RemoteIP:      derefStr(e.RemoteIP),
		UserAgent:     derefStr(e.UserAgent),
		RequestURI:    derefStr(e.RequestURI),
		ClientKind:    derefStr(e.ClientKind),
		ClientName:    derefStr(e.ClientName),
		ClientVersion: derefStr(e.ClientVersion),
		SessionID:     derefStr(e.SessionID),
		AccessKeyID:   derefStr(e.AccessKeyID),
		PlanID:        derefStr(e.PlanID),
		PlanStepID:    derefStr(e.PlanStepID),
	}
	// 有 event_id（新建月表）⇒ 用它当跨月唯一标识。
	if e.EventID != nil && *e.EventID != "" {
		item.EventID = *e.EventID
	}
	if e.Duration != nil {
		item.Duration = *e.Duration
	}
	if e.Status != nil {
		item.Status = *e.Status
	}
	if e.ReqTime != nil {
		item.ReqTime = response.FormatTime(*e.ReqTime)
	}
	if e.RespTime != nil {
		item.RespTime = response.FormatTime(*e.RespTime)
	}
	return item
}

// auditQueryScope 返回查询范围的指纹（把游标钉在它产生的那个范围上）。
func auditQueryScope(start, end time.Time, f auditQueryFilters) string {
	raw := strings.Join([]string{
		"start=" + start.Format(time.RFC3339Nano),
		"end=" + end.Format(time.RFC3339Nano),
		"user=" + f.UserID,
		"kind=" + f.ClientKind,
		"name=" + f.ClientName,
		"ak=" + f.AccessKeyID,
		"cluster=" + f.ClusterID,
		"ns=" + f.Namespace,
		"verb=" + f.Verb,
	}, "\n")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:16]
}

// encodeAuditCursor 把游标载荷编码成不透明串（base64url，无填充）。
func encodeAuditCursor(c auditCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeAuditCursor 解析游标串；载荷非法返回错误（调用方回 400）。
func decodeAuditCursor(s string) (auditCursor, error) {
	var c auditCursor
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return c, errors.New("不是合法的 base64url 串")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, errors.New("载荷不是合法 JSON")
	}
	if c.Version != auditCursorVersion || c.Table == "" || c.ID == "" {
		return c, errors.New("载荷字段缺失或版本不符")
	}
	return c, nil
}

// auditQueryMaxMonths 返回单次查询允许跨越的月表数上限。
//
// 口径与保留期对齐：审计月表按 monthsToReserve 滚动删除（默认 6 个月）
// ⇒ 更早的表本来就不存在。与其静默截断（平台会以为已经拿全），不如直接 400，
// 让平台按月分段拉。
func (s *Services) auditQueryMaxMonths() int {
	if s == nil || s.Conf == nil {
		return auditQueryMaxMonthsHard
	}
	cfg := s.Conf.LoadConfigAudit()
	if cfg == nil || cfg.MonthsToReserve <= 0 {
		return auditQueryMaxMonthsHard
	}
	// 保留 N 个月 ⇒ 可查 N 个月；多给 2 个月余量（保留期按整月滚动删，边界月可能还在）。
	return min(cfg.MonthsToReserve+2, auditQueryMaxMonthsHard)
}

// parseAuditTimeValue 解析审计查询接口的时间参数。
func parseAuditTimeValue(value string) (time.Time, bool) {
	for _, layout := range auditQueryTimeLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
