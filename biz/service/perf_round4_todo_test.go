package service

// 待办备份提醒短路钉测（2026-12-20 第四轮）：
//   - 最近已备份（未到提醒间隔）时直接返回 nil，不再查用户组/角色权限规则
//   - 输出与原顺序一致（无提醒）

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

func TestBackupReminderTodoShortCircuitsBeforeAccessRules(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d,
		&db.TableSystemConfig{}, &db.TableBackupRecord{},
		&db.TableUserGroup{}, &db.TableGroupRole{}, &db.TableRole{}, &db.TableGroup{}, &db.TableCluster{})
	store := sysconf.New(d)
	s := &Services{DB: d, Cfg: &config.Config{}, Conf: store}
	_ = s.Conf.LoadBackup() // 预热配置读取，不计入下面的语句数

	rec := db.TableBackupRecord{ID: "b1", ExportTime: time.Now().Add(-time.Hour)}
	if err := d.Create(&rec).Error; err != nil {
		t.Fatalf("插入备份记录失败: %v", err)
	}
	user := &db.TableUser{ID: "u1", Source: "dao"}
	c := newFixCtx(http.MethodGet, "/api/login.kuboard.cn/v4/login-todo-list")
	sqls := captureIncrementalSQL(t, d, func() {
		if todo := s.backupReminderTodo(c, user); todo != nil {
			t.Fatalf("最近已备份不应产生提醒待办: %+v", todo)
		}
	})
	backupQueries := 0
	for _, q := range sqls {
		for _, table := range []string{"kb_u_user_group", "kb_u_group_role", "kb_u_role", "kb_u_group", "kb_cluster"} {
			if strings.Contains(q, table) {
				t.Fatalf("最近已备份时不应查询权限规则表 %s: %s", table, q)
			}
		}
		if strings.Contains(q, "FROM `kb_backup_record`") {
			backupQueries++
		}
	}
	if backupQueries != 1 {
		t.Fatalf("最近备份查询数 = %d, want 1; sqls=%v", backupQueries, sqls)
	}
}
