package ddl

import "testing"

// #83：openGauss 与 postgre 共用内嵌的 postgre/ DDL 目录，Target 必须映射，
// 否则 migrate 拼接 opengauss/install/... 必然 file does not exist。
func TestDDLTarget(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"opengauss", "postgre"},
		{"postgre", "postgre"},
		{"mysql", "mysql"},
	}
	for _, tc := range tests {
		if got := ddlTarget(tc.in); got != tc.want {
			t.Errorf("ddlTarget(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
