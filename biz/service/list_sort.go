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
		return []string{defaultOrder}
	}
	dir := "ASC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), "desc") {
		dir = "DESC"
	}
	return []string{col + " " + dir, "id ASC"}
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
