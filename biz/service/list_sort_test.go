package service

import (
	"reflect"
	"testing"
)

// TestListSortClauses 钉住 ISSUE-138 各列表的服务端排序口径。
//
// 参数名来自 2026-12-08 在 43 环境点原版表头的抓包（见 list_sort.go 顶部注释）。
func TestListSortClauses(t *testing.T) {
	cases := []struct {
		name      string
		cols      map[string]string
		sortBy    string
		sortOrder string
		def       string
		want      []string
	}{
		{"users 用户名 desc", usersListSortableColumns, "username", "desc", "id", []string{"username DESC", "id ASC"}},
		{"users 姓名 asc（缺省方向）", usersListSortableColumns, "fullName", "", "id", []string{"full_name ASC", "id ASC"}},
		{"users 未知键 ⇒ 缺省排序", usersListSortableColumns, "password", "desc", "id", []string{"id"}},
		{"groups 更新时间 desc", groupsListSortableColumns, "updateTime", "DESC", "id", []string{"update_time DESC", "id ASC"}},
		{"clusters 健康态 → cache_health_status", clusterListSortableColumns, "healthStatus", "asc", "name ASC", []string{"cache_health_status ASC", "id ASC"}},
		// ISSUE-25：缺省排序也要带唯一 tiebreaker，否则同值行的相对次序未定义
		// ⇒ 并发写入下 offset 翻页会漏记录 / 重复记录。
		{"clusters 未知键 ⇒ name 升序", clusterListSortableColumns, "", "", "name ASC", []string{"name ASC", "id ASC"}},
		{"license 到期日期 desc", licenseListSortableColumns, "validUntil", " desc ", "valid_until DESC", []string{"valid_until DESC", "id ASC"}},
		{"audit 耗时 asc", auditListSortableColumns, "duration", "asc", "req_time DESC", []string{"duration ASC", "id ASC"}},
		{"audit 未知键 ⇒ req_time DESC", auditListSortableColumns, "verbX", "asc", "req_time DESC", []string{"req_time DESC", "id ASC"}},
	}
	for _, tc := range cases {
		got := listSortClauses(tc.sortBy, tc.sortOrder, tc.def, tc.cols)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
