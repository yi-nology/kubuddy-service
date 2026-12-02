package ddl

// 本文件实现上游 v4.3.7.1 的 kb_u_role.rules → kb_u_role.role_rules 改名（ISSUE-118）。
//
// 上游真相源：
//
//   - ddl/mysql/install/1-create-tables.sql:82        建表列名直接用 role_rules（非保留字）
//   - ddl/mysql/install/1-create-tables.sql:400-414   同一脚本末尾追加兼容改名语句
//   - ddl/postgre/install/1-create-tables.sql:85,366-377  PG 侧同款
//   - ddl/AGENTS.md:116
//
// 为什么复刻端不在 install 脚本里照抄那条 ALTER：
//
//	上游靠 DdlService.isIdempotentSkip 的「改名语句目标列不存在」窄口径白名单，
//	跳过「全新库 / 已迁移库上找不到老列 rules」的 ER 1054（PG 42703）。
//	复刻端的 DDL 执行器是 oekit/gormx/migrate，其幂等白名单只有
//	1050/1060/1061/1062/1091（MySQL）与 42P07/42P01/42701/42710/23505（PG），
//	**不含** 1054/42703 ⇒ 同一段 SQL 在复刻端会把启动直接打断（DDL 出错即 fail-closed）。
//
// 复刻端的做法（语义与上游等价）：
//
//  1. 查 information_schema：kb_u_role 是否还留着老列 rules；
//  2. 有 ⇒ 执行改名（MySQL CHANGE COLUMN / PG RENAME COLUMN；不动行数据）；
//  3. 无 ⇒ 跳过（全新库由建表语句直接建出 role_rules；已迁移库已是目标名）。
//
// 时序：改名必须早于 install/2-init-data.sql —— 种子数据用新列名写内置角色，
// 否则存量库会在种子阶段因「列不存在」中断启动（与上游 ddl/AGENTS.md:116 同因）。
//
// 并发首启：改名在 gormx 的会话级咨询锁**之外**执行（锁由 migrate.Run 内部获取），
// 多副本同时首启时可能两个都看到老列 ⇒ 后到者 ALTER 报「列已存在」。
// ⇒ 失败后复查目标列是否已就位，是则视为成功（与上游"另一副本已改完"的结局一致）。
import (
	"fmt"

	"gorm.io/gorm"
)

// roleRulesOldColumn 老列名（RULES 在部分 MySQL 兼容内核里是保留字）。
const roleRulesOldColumn = "rules"

// roleRulesNewColumn 新列名（上游 v4.3.7.1 起）。
const roleRulesNewColumn = "role_rules"

// roleRulesColumnExistsSQL 返回「kb_u_role 是否还有老列 rules」的判定语句。
//
// 全新库上 kb_u_role 尚不存在 ⇒ information_schema 里查不到 ⇒ 计数 0 ⇒ 跳过改名。
func roleRulesColumnExistsSQL(sqlMode string) string {
	switch sqlMode {
	case "postgre":
		return "SELECT COUNT(*) FROM information_schema.columns " +
			"WHERE table_catalog = current_database() AND table_name = 'kb_u_role' " +
			"AND column_name = '" + roleRulesOldColumn + "'"
	default:
		return "SELECT COUNT(*) FROM information_schema.columns " +
			"WHERE table_schema = DATABASE() AND table_name = 'kb_u_role' " +
			"AND column_name = '" + roleRulesOldColumn + "'"
	}
}

// roleRulesRenameSQL 返回改名语句（逐字对齐上游 install/1-create-tables.sql 末尾那条）。
func roleRulesRenameSQL(sqlMode string) string {
	switch sqlMode {
	case "postgre":
		return "ALTER TABLE kb_u_role RENAME COLUMN " + roleRulesOldColumn + " TO " + roleRulesNewColumn
	default:
		return "ALTER TABLE kb_u_role CHANGE COLUMN `" + roleRulesOldColumn + "` " +
			roleRulesNewColumn + " TEXT NOT NULL"
	}
}

// migrateRoleRulesColumn 把老库的 kb_u_role.rules 改名成 kb_u_role.role_rules（幂等）。
func migrateRoleRulesColumn(d *gorm.DB, sqlMode string) error {
	var n int64
	if err := d.Raw(roleRulesColumnExistsSQL(sqlMode)).Scan(&n).Error; err != nil {
		return fmt.Errorf("判定 kb_u_role.%s 是否存在失败: %w", roleRulesOldColumn, err)
	}
	if n == 0 {
		return nil
	}
	if err := d.Exec(roleRulesRenameSQL(sqlMode)).Error; err != nil {
		// 并发首启：另一副本可能已经完成改名 ⇒ 复查目标列，是则视为成功。
		var m int64
		if err2 := d.Raw(roleRulesColumnExistsSQL(sqlMode)).Scan(&m).Error; err2 == nil && m == 0 {
			return nil
		}
		return fmt.Errorf("kb_u_role.%s → %s 改名失败: %w", roleRulesOldColumn, roleRulesNewColumn, err)
	}
	return nil
}
