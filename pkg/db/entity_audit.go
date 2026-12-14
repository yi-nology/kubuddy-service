package db

import (
	"time"
)

// 审计事件表（按月分表：kb_audit_event_<yyyyMM>）。
//
// 对应原实现的 cn.kuboard.audit.entity.AuditEventEntry。
//
// ⚠️ 表名由请求时间决定（原 AuditLogUtils.getTableName）：
//
//	kb_audit_event_202611
//
// 因此本实体不绑定固定表名，查询时用 TableName(prefix) 动态指定。

// TableAuditEvent 对应 kb_audit_event_<yyyyMM>。
type TableAuditEvent struct {
	ID string `gorm:"column:id;primaryKey;type:varchar(36)"`
	// EventID 是**跨月唯一**的事件标识（RFC 4122 v4 UUID，36 字符）。
	//
	// 为什么不能直接拿主键 id 当对外标识：id 是雪花口径（KbUid.generateShortUid），
	// 多实例部署下两个进程「同毫秒 + 同序号」会撞（该撞已会先撞同表主键），
	// 且平台侧要的是「与物理分表无关」的稳定标识 ⇒ 另起一列 UUID。
	//
	// ⚠️ 存量月表（本列引入前建的）**没有**这一列：
	//   · 写入侧对缺列兜底（省略该列照写，见 biz/service/audit_write.go 的
	//     auditInsertWithColumnFallback）—— 缺列只降级字段，不丢事件；
	//   · 查询侧降级用 id 兜底（见 biz/service/audit_query.go 的 auditQueryItem）。
	// 完整口径见 docs/audit-table-lifecycle.md。
	EventID        *string    `gorm:"column:event_id;type:varchar(36)"`
	RequestID      string     `gorm:"column:request_id;type:varchar(36);not null"`
	AppName        string     `gorm:"column:app_name;type:varchar(42);not null"`
	HostName       *string    `gorm:"column:host_name;type:varchar(128)"`
	UserID         *string    `gorm:"column:user_id;type:varchar(36)"`
	UserName       *string    `gorm:"column:user_name;type:varchar(120)"`
	UserAgent      *string    `gorm:"column:user_agent;type:varchar(512)"`
	UserSource     *string    `gorm:"column:user_source;type:varchar(10)"`
	RemoteIP       *string    `gorm:"column:remote_ip;type:varchar(40)"`
	Verb           *string    `gorm:"column:verb;type:varchar(64)"`
	Method         *string    `gorm:"column:method;type:varchar(64)"`
	ScopeType      *string    `gorm:"column:scope_type;type:varchar(10)"`
	APIGroup       *string    `gorm:"column:api_group;type:varchar(128)"`
	Resource       *string    `gorm:"column:resource;type:varchar(64)"`
	ClusterID      *string    `gorm:"column:cluster_id;type:varchar(36)"`
	Namespace      *string    `gorm:"column:namespace;type:varchar(64)"`
	Instance       *string    `gorm:"column:instance;type:text"`
	ReqBody        []byte     `gorm:"column:req_body;type:mediumblob"`
	RespBody       []byte     `gorm:"column:resp_body;type:mediumblob"`
	RequestURI     *string    `gorm:"column:request_uri;type:text"`
	Status         *int       `gorm:"column:status"`
	ReqTime        *time.Time `gorm:"column:req_time;type:timestamp(3)"`
	RespTime       *time.Time `gorm:"column:resp_time;type:timestamp(3)"`
	Duration       *int64     `gorm:"column:duration"`
	UID            *string    `gorm:"column:uid;type:varchar(36)"`
	ClientKind     *string    `gorm:"column:client_kind;type:varchar(32)"`
	ClientName     *string    `gorm:"column:client_name;type:varchar(64)"`
	ClientVersion  *string    `gorm:"column:client_version;type:varchar(64)"`
	SessionID      *string    `gorm:"column:session_id;type:varchar(64)"`
	AccessKeyID    *string    `gorm:"column:access_key_id;type:varchar(64)"`
	SessionIDOrigi *string    `gorm:"column:session_id_origin;type:varchar(128)"`
	PlanID         *string    `gorm:"column:plan_id;type:varchar(64)"`
	PlanStepID     *string    `gorm:"column:plan_step_id;type:varchar(64)"`
}

// TableName 返回按月分表的表名（yyyyMM）。
func (TableAuditEvent) TableName() string { return "kb_audit_event" }

// AuditEventTableName 返回指定时间所属的审计事件表名。
//
// 对应原 AuditLogUtils.getTableName（Asia/Shanghai 时区，格式 yyyyMM）。
func AuditEventTableName(t time.Time) string {
	return "kb_audit_event_" + t.In(auditLocation).Format("200601")
}

// AuditEventTableNames 返回时间范围 [from, to] 覆盖到的月表名（升序）。
//
// 用途：对外审计查询接口只给「时间范围」，由服务端自己把它展开成该范围
// 落在哪几张物理月表上 —— 平台不需要知道物理分表（ISSUE-27 判据 1）。
//
// 口径：月份按 auditLocation（Asia/Shanghai）切分，与写入侧一致
// （AuditEventTableName 同口径）⇒ 同一时刻算出的月表名不会分叉。
// from > to ⇒ 返回空切片（调用方按「空范围」处理）。
func AuditEventTableNames(from, to time.Time) []string {
	start, end := auditMonthStart(from), auditMonthStart(to)
	if end.Before(start) {
		return nil
	}
	out := make([]string, 0, 8)
	for t := start; !t.After(end); t = t.AddDate(0, 1, 0) {
		out = append(out, AuditEventTableName(t))
	}
	return out
}

// auditMonthStart 把时间截到所在月的起点（auditLocation 时区）。
func auditMonthStart(t time.Time) time.Time {
	l := t.In(auditLocation)
	return time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, auditLocation)
}

// auditLocation 是审计分表使用的时区（与原 SimpleDateFormat 的时区一致）。
var auditLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()
