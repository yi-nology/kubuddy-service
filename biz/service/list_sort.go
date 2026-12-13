package service

import (
	"strings"

	"gorm.io/gorm"
)

/**
 * 列表排序的统一实现（ISSUE-138）。
 *
 * 上游口径来自 cn/kuboard/utils/KbListSort.java：`sortBy` 去首尾空格后查**每个列表自己的
 * 白名单**（参数名 → 真实列名），命中就 `ORDER BY <列> ASC|DESC`；只有 `sortOrder` 等于
 * `desc`（忽略大小写与首尾空格）才降序，其余（含缺省/非法）都是升序；未命中回到该列表的
 * 缺省排序。列名只取自固定 map ⇒ 没有注入面。
 *
 * 参数名与列名的对应关系不是猜的，是 2026-12-08 在 43 环境点原版表头抓的包：
 *
 *	/auth/users        ?sortBy=username|fullName|email|status|createTime
 *	/auth/groups       ?sortBy=name|description|status|createTime|updateTime
 *	/auth/roles        ?sortBy=name|description|scopeType|createTime|updateTime（已有实现）
 *	/cluster/clusters  ?sortBy=name|k8sVersion|importStatus|healthStatus|createTime
 *	/config/license    ?sortBy=name|validUntil|createTime
 *	/audit/event       ?sortBy=reqTime|userName|verb|status|duration
 */
func listSortOrder(q *gorm.DB, sortBy, sortOrder, defaultOrder string, cols map[string]string) *gorm.DB {
	for _, clause := range listSortClauses(sortBy, sortOrder, defaultOrder, cols) {
		q = q.Order(clause)
	}
	return q
}

// listSortClauses 是 listSortOrder 的纯决策部分（便于单测，不依赖 DB）。
func listSortClauses(sortBy, sortOrder, defaultOrder string, cols map[string]string) []string {
	col, ok := cols[strings.TrimSpace(sortBy)]
	if !ok {
		// ISSUE-25：缺省排序同样要带唯一 tiebreaker（见 stableOrderClauses），
		// 否则同值行的相对次序未定义 ⇒ 并发写入下 offset 翻页会漏记录 / 重复记录。
		return stableOrderClauses(defaultOrder)
	}
	dir := "ASC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), "desc") {
		dir = "DESC"
	}
	return []string{col + " " + dir, listSortTiebreaker}
}

// listSortTiebreaker 是列表排序的**唯一 tiebreaker**：主键 id（各表唯一）。
//
// 为什么需要（ISSUE-25）：列表只按时间排序时，同值记录的相对次序由数据库决定（未定义）
// ⇒ 并发写入下 offset 翻页会漏记录 / 重复记录，平台侧增量同步拿到不一致快照。
// 补上主键后任意两行都有确定先后 ⇒ 列表是**全序**。
//
// 方向固定 ASC：与本仓既有口径（白名单命中路径的 "id ASC"）一致；
// tiebreaker 的职责是「唯一化」而不是「排序偏好」，方向不影响全序性。
const listSortTiebreaker = "id ASC"

// stableOrderClauses 给「主排序」补唯一 tiebreaker，返回可直接喂给 gorm 的 ORDER BY 子句。
//
// 主排序列本身已是唯一列（如 "id"）时不重复追加（否则 SQL 变成 ORDER BY id,id）。
func stableOrderClauses(primary string) []string {
	primary = strings.TrimSpace(primary)
	if primary == "" {
		return nil
	}
	lead := primary
	if i := strings.IndexAny(lead, " \t,"); i >= 0 {
		lead = lead[:i]
	}
	if strings.EqualFold(lead, "id") {
		return []string{primary}
	}
	return []string{primary, listSortTiebreaker}
}

// orderStable 给查询补上「唯一 tiebreaker」的 ORDER BY（见 stableOrderClauses）。
//
// 用法与 .Order() 链式一致：orderStable(q, "create_time DESC").Limit(10)
func orderStable(q *gorm.DB, primary string) *gorm.DB {
	for _, clause := range stableOrderClauses(primary) {
		q = q.Order(clause)
	}
	return q
}

// auditSessionSummaryOrderClauses 是审计「会话汇总」列表的排序子句（ISSUE-25）。
//
// 汇总行按 session_id 聚合 ⇒ **主键 id 不在结果集里**（PG 下 ORDER BY id 会报
// 「column id must appear in the GROUP BY clause or be used in an aggregate function」）
// ⇒ tiebreaker 用聚合键 session_id（每组唯一 ⇒ 仍是全序）。
func auditSessionSummaryOrderClauses() []string {
	return []string{"end_time DESC", "session_id ASC"}
}

// usersListSortableColumns 对齐原 UserService 的排序白名单。
var usersListSortableColumns = map[string]string{
	"username":   "username",
	"fullName":   "full_name",
	"email":      "email",
	"status":     "status",
	"createTime": "create_time",
}

// groupsListSortableColumns 对齐原 GroupService 的排序白名单。
var groupsListSortableColumns = map[string]string{
	"name":        "name",
	"description": "description",
	"status":      "status",
	"createTime":  "create_time",
	"updateTime":  "update_time",
}

// clusterListSortableColumns 对齐原 ClusterService 的排序白名单。
// healthStatus 落到 cache_health_status（列表展示的就是缓存健康态）。
var clusterListSortableColumns = map[string]string{
	"name":         "name",
	"k8sVersion":   "cache_k8s_version",
	"importStatus": "import_status",
	"healthStatus": "cache_health_status",
	"createTime":   "create_time",
}

// licenseListSortableColumns 对齐原 LicenseService 的排序白名单。
var licenseListSortableColumns = map[string]string{
	"name":       "name",
	"validUntil": "valid_until",
	"createTime": "create_time",
}

// auditListSortableColumns 对齐原 AuditEventService 的排序白名单。
var auditListSortableColumns = map[string]string{
	"reqTime":  "req_time",
	"userName": "user_name",
	"verb":     "verb",
	"status":   "status",
	"duration": "duration",
}
