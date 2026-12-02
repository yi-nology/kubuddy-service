package ddl

import (
	"strings"
	"testing"
)

// TestRoleRulesRenameSQL 钉住改名语句（逐字对齐上游 install/1-create-tables.sql 末尾那条）。
//
// 上游真相源：
//   - MySQL：ALTER TABLE kb_u_role CHANGE COLUMN `rules` role_rules TEXT NOT NULL;
//   - PG   ：ALTER TABLE kb_u_role RENAME COLUMN rules TO role_rules;
func TestRoleRulesRenameSQL(t *testing.T) {
	cases := []struct {
		mode string
		want string
	}{
		{"mysql", "ALTER TABLE kb_u_role CHANGE COLUMN `rules` role_rules TEXT NOT NULL"},
		{"postgre", "ALTER TABLE kb_u_role RENAME COLUMN rules TO role_rules"},
	}
	for _, c := range cases {
		if got := roleRulesRenameSQL(c.mode); got != c.want {
			t.Errorf("roleRulesRenameSQL(%q) = %q, want %q", c.mode, got, c.want)
		}
	}
}

// TestRoleRulesColumnExistsSQL 钉住「老列是否还在」的判定语句分方言。
//
// 全新库上 kb_u_role 尚不存在 ⇒ information_schema 查不到 ⇒ 计数 0 ⇒ 跳过改名
// （所以判定语句必须容忍表不存在，不能用会报错的语句）。
func TestRoleRulesColumnExistsSQL(t *testing.T) {
	my := roleRulesColumnExistsSQL("mysql")
	if !strings.Contains(my, "table_schema = DATABASE()") {
		t.Errorf("mysql 判定语句应按当前库过滤: %q", my)
	}
	if !strings.Contains(my, "table_name = 'kb_u_role'") || !strings.Contains(my, "column_name = 'rules'") {
		t.Errorf("mysql 判定语句应定位 kb_u_role.rules: %q", my)
	}
	pg := roleRulesColumnExistsSQL("postgre")
	if !strings.Contains(pg, "table_catalog = current_database()") {
		t.Errorf("postgre 判定语句应按当前库过滤: %q", pg)
	}
	if !strings.Contains(pg, "column_name = 'rules'") {
		t.Errorf("postgre 判定语句应定位 kb_u_role.rules: %q", pg)
	}
}
