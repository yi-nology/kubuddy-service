package test

import (
	"context"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/kuboard/kubuddy/pkg/config"
	"github.com/kuboard/kubuddy/pkg/db"
	"github.com/kuboard/kubuddy/pkg/ddl"
)

// TestDDLApply 用**原始 DDL 脚本**建库，验证 Go 侧执行器与双轨方言。
func TestDDLApply(t *testing.T) {
	cases := []struct {
		name    string
		driver  string
		url     string
		sqlMode config.SQLMode
	}{
		{"mysql", "mysql", "mysql://kuboard:Kuboard123@127.0.0.1:13306/kuboard", config.SQLModeMySQL},
		{"postgres", "postgres", "host=127.0.0.1 port=15432 user=kuboard password=Kuboard123 dbname=kuboard sslmode=disable", config.SQLModePostgre},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				SQLMode:    tc.sqlMode,
				DBDriver:   tc.driver,
				DBURL:      "jdbc:" + tc.url,
				DBUser:     "kuboard",
				DBPassword: "Kuboard123",
			}
			d, err := db.New(cfg)
			if err != nil {
				t.Fatalf("连接失败: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if err := db.Ping(ctx, d); err != nil {
				t.Fatalf("探活失败: %v", err)
			}
			if err := ddl.Run(d, string(tc.sqlMode)); err != nil {
				t.Fatalf("执行 DDL 失败: %v", err)
			}
			// 幂等：再跑一遍必须不报错
			if err := ddl.Run(d, string(tc.sqlMode)); err != nil {
				t.Fatalf("DDL 二次执行（幂等）失败: %v", err)
			}
			assertTables(t, d, tc.sqlMode)
		})
	}
}

// assertTables 校验 20 张表都已建立，且初始 admin 用户已写入。
func assertTables(t *testing.T, d *gorm.DB, mode config.SQLMode) {
	t.Helper()
	var n int64
	for _, tbl := range db.AllTables() {
		if err := d.Table(tbl).Count(&n).Error; err != nil {
			t.Errorf("表 %s 不可访问: %v", tbl, err)
			continue
		}
		t.Logf("表 %-28s 行数 %d", tbl, n)
	}
	// kb_cluster_sync_data_deleted 不在 AllTables（它是历史归档表），单独确认
	if err := d.Table("kb_cluster_sync_data_deleted").Count(&n).Error; err != nil {
		t.Errorf("归档表 kb_cluster_sync_data_deleted 不可访问: %v", err)
	}
	// 初始 admin 用户
	var admins int64
	if err := d.Table("kb_u_user").Where("username = ?", "admin").Count(&admins).Error; err != nil {
		t.Errorf("查询初始用户失败: %v", err)
	}
	if admins == 0 {
		t.Errorf("初始 admin 用户缺失")
	}
}

// TestSoftDelete 验证整型软删除：删除后默认查询不可见，Unscoped 可见。
func TestSoftDelete(t *testing.T) {
	if os.Getenv("KB_TEST_DSN") == "" {
		t.Skip("未设置 KB_TEST_DSN")
	}
	cfg := &config.Config{
		SQLMode:    config.SQLModeMySQL,
		DBDriver:   "mysql",
		DBURL:      "jdbc:" + os.Getenv("KB_TEST_DSN"),
		DBUser:     os.Getenv("KB_TEST_USER"),
		DBPassword: os.Getenv("KB_TEST_PASS"),
	}
	d, err := db.New(cfg)
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	u := db.TableUser{ID: "soft-delete-test", Username: new("sdt"), Source: "dao", Status: "active"}
	if err := d.Create(&u).Error; err != nil {
		t.Fatalf("插入失败: %v", err)
	}
	if err := d.Where("id = ?", u.ID).Delete(&db.TableUser{}).Error; err != nil {
		t.Fatalf("软删除失败: %v", err)
	}
	var cnt int64
	d.Model(&db.TableUser{}).Where("id = ?", u.ID).Count(&cnt)
	if cnt != 0 {
		t.Errorf("软删除后默认查询仍可见（count=%d）", cnt)
	}
	d.Unscoped().Model(&db.TableUser{}).Where("id = ?", u.ID).Count(&cnt)
	if cnt != 1 {
		t.Errorf("Unscoped 查询不可见（count=%d）", cnt)
	}
	d.Unscoped().Where("id = ?", u.ID).Delete(&db.TableUser{})
}
