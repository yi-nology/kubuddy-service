package service

// GET /api/auth.kuboard.cn/v4/role 的列表排序口径单测。
//
// 上游真相源：
//   - cn/kuboard/auth/RoleController.java:59-60（接受 sortBy / sortOrder 参数）；
//   - cn/kuboard/auth/RoleService.java:46-48（ROLE_LIST_SORTABLE_COLUMNS 白名单：
//     name→name、description→description、scopeType→scope_type、
//     createTime→create_time、updateTime→update_time）；
//   - cn/kuboard/auth/RoleService.java:128-130
//     （KbListSort.apply 命中 ⇒ 按该列排序 + id 兜底；未命中 ⇒ name ASC, id ASC）；
//   - cn/kuboard/utils/KbListSort.java:10-17（resolveColumn：trim 后查白名单，
//     查不到/空串 ⇒ 未命中）、:19-21（isDescending：只有 "desc" 是降序）。

import "testing"

// TestRoleListSortColumn 钉住白名单命中口径。
func TestRoleListSortColumn(t *testing.T) {
	cases := []struct {
		sortBy string
		want   string
		hit    bool
	}{
		{sortBy: "name", want: "name", hit: true},
		{sortBy: "description", want: "description", hit: true},
		{sortBy: "scopeType", want: "scope_type", hit: true},
		{sortBy: "createTime", want: "create_time", hit: true},
		{sortBy: "updateTime", want: "update_time", hit: true},
		// 去首尾空格后命中（上游 resolveColumn 会 trim）
		{sortBy: "  createTime  ", want: "create_time", hit: true},
		// 未命中 ⇒ 走默认排序 name ASC, id ASC
		{sortBy: "", hit: false},
		{sortBy: "   ", hit: false},
		{sortBy: "id", hit: false},
		{sortBy: "create_time", hit: false},
		{sortBy: "nonexistent", hit: false},
	}
	for _, tc := range cases {
		col, ok := roleListSortColumn(tc.sortBy)
		if ok != tc.hit {
			t.Fatalf("roleListSortColumn(%q) hit = %v, want %v", tc.sortBy, ok, tc.hit)
		}
		if ok && col != tc.want {
			t.Fatalf("roleListSortColumn(%q) = %q, want %q", tc.sortBy, col, tc.want)
		}
	}
}

// TestRoleListSortDesc 钉住方向口径（只有 desc 是降序）。
func TestRoleListSortDesc(t *testing.T) {
	cases := []struct {
		sortOrder string
		want      bool
	}{
		{sortOrder: "desc", want: true},
		{sortOrder: "DESC", want: true},
		{sortOrder: "  Desc  ", want: true},
		{sortOrder: "asc", want: false},
		{sortOrder: "", want: false},
		{sortOrder: "descending", want: false},
		{sortOrder: "descx", want: false},
	}
	for _, tc := range cases {
		if got := roleListSortDesc(tc.sortOrder); got != tc.want {
			t.Fatalf("roleListSortDesc(%q) = %v, want %v", tc.sortOrder, got, tc.want)
		}
	}
}
