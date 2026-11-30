package db

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/oekit/gormx"
	"github.com/oekit/logx"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/kubuddy-service/pkg/config"
)

// New 打开数据库连接。
//
// SQLMode 决定驱动：mysql → gorm.io/driver/mysql，postgre → gorm.io/driver/postgres。
// 与原实现一致，两种驱动可共存，切换只改 DB_DRIVER/DB_URL。
func New(cfg *config.Config) (*gorm.DB, error) {
	var dialector gorm.Dialector
	switch cfg.SQLMode {
	case config.SQLModePostgre:
		dialector = postgres.Open(cfg.GormDSN())
	default:
		dialector = mysql.Open(cfg.GormDSN())
	}

	gormCfg := &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
		NowFunc: func() time.Time {
			return time.Now()
		},
		DisableForeignKeyConstraintWhenMigrating: true,
		// 乐观锁：对应 MyBatis-Plus 的 @Version
		SkipDefaultTransaction: false,
	}

	d, err := gormx.Open(dialector,
		gormx.WithGormOptions(gormCfg),
		// ⚠️ 参数序 = (maxOpen, maxIdle, lifetime)——v0.9.0 的 #76 修复后 maxOpen 在前
		gormx.WithConnectionPool(cfg.DBMaxOpen, cfg.DBMaxIdle, cfg.DBMaxLife),
	)
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败 (%s): %w", cfg.Redact(), err)
	}
	return d, nil
}

// Ping 探活。
func Ping(ctx context.Context, d *gorm.DB) error {
	sqlDB, err := d.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

// AutoMigrate 用 GORM 依据实体补齐缺失的表/列。
//
// 原实现完全依赖 SQL 脚本（DdlService），此处保留 AutoMigrate 仅作为兜底：
// 脚本是 SSOT，AutoMigrate 只负责「脚本没覆盖到的列」。
func AutoMigrate(d *gorm.DB) error {
	models := []any{
		&TableSystemConfig{}, &TableUser{}, &TableGroup{}, &TableUserGroup{},
		&TableRole{}, &TableGroupRole{}, &TableCluster{}, &TableClusterSyncTask{},
		&TableClusterSyncTaskLog{}, &TableClusterSyncData{}, &TableMCPChangePlan{},
		&TableMCPChangePlanStep{}, &TableOidcSession{}, &TableInstanceRuntime{},
		&TableBackupRecord{}, &TableUserKeySecret{}, &TableLicense{},
		&TableHelmChartRepo{}, &TableJwtBlacklist{},
	}
	if err := d.AutoMigrate(models...); err != nil {
		return fmt.Errorf("AutoMigrate 失败: %w", err)
	}
	logx.Info("AutoMigrate 完成", "tables", len(models))
	return nil
}

// MustOpen 是测试用的便捷入口。
func MustOpen(cfg *config.Config) *gorm.DB {
	d, err := New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return d
}
