package db

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/oekit/gormx"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/oekit/tracing/gormotel"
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
	// OTel 链路：GORM 操作打 span（issue #17 判据 2，含 gormotel）。
	//
	// ⚠ 用**全局** tracer provider（tracing.Init 已装）⇒ 不必在此传 provider
	// ⇒ pkg/db 不 import otel SDK 类型（依赖面最小）。
	// ⚠ 未配置 OTLP 端点 ⇒ **不装**插件（本地开发零开销、无 span）。
	if cfg.OtelEndpoint != "" {
		if err := d.Use(gormotel.NewPlugin()); err != nil {
			return nil, fmt.Errorf("注册 GORM 链路插件失败: %w", err)
		}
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

// 说明（2026-12-07 审计结论）：本包**不**提供 AutoMigrate 兜底。
//
// 曾经有一个 exported 的 AutoMigrate(d)，注释自称「脚本是 SSOT，AutoMigrate
// 只负责脚本没覆盖到的列」——但它在全仓（含测试）**零调用**，是一层不存在的
// 安全网；而且它的模型清单还漏了后来新增的两张 plan-event 表（即使接线也是
// 残缺兜底）。schema 的唯一真相源是 pkg/ddl 下的原始 SQL 脚本。
// 用 -skip-ddl 启动时 main.go 会打一条 Warn 说明「本次不做任何建表/升级」。

// MustOpen 是测试用的便捷入口。
func MustOpen(cfg *config.Config) *gorm.DB {
	d, err := New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return d
}
