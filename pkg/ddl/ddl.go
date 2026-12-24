// Package ddl 复刻原实现的建表/升级流程。
//
// 原实现：cn.kuboard.ddl.DdlService
//
//  1. 读 /ddl/script-list.yaml（install 列表 + upgrade 列表，单层平铺）
//  2. 按 sqlMode 选择目录：/ddl/{sqlMode}/{script}
//  3. 逐文件切分 SQL 语句并执行
//  4. 幂等处理：DuplicateKey 忽略；建表/建索引类语法错误（「已存在」）也忽略
//
// 关键点：script-list.yaml 是 **单层平铺** 的，mysql / postgre 共用同一份列表，
// 靠 sqlMode 前缀区分目录 —— 这也是 pkg/ddl/AGENTS.md 里强调的约定。
//
// 执行器实现已上移至 oekit/gormx/migrate（matrix 决策 U3，gormx v0.11.0 起）：
// 切分/幂等白名单/多列 ALTER 拆分语义逐字同源；本包保留清单装载与 embed FS 装配。
// gormx v0.16.0 起入口由 Run 改为 RunContext（ctx 贯穿到每条 Exec 与咨询锁
// 拿锁，DDL 卡住可被取消）；本包启动期调用无请求 ctx，按 Background 透传。
package ddl

import (
	"context"
	"embed"
	"fmt"
	"strings"

	"github.com/oekit/gormx/migrate"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

//go:embed mysql postgre script-list.yaml
var files embed.FS

// scriptList 对应 ddl/script-list.yaml。
type scriptList struct {
	Install []string `yaml:"install"`
	Upgrade []string `yaml:"upgrade"`
}

// Run 执行 install + upgrade 全量脚本。
//
// 之所以每次启动都全量执行（而不是记账只跑增量），是因为原实现就是这样：
// 所有脚本都被设计成幂等（CREATE TABLE IF NOT EXISTS / INSERT IGNORE 等），
// 重复执行靠幂等 + 异常兜底保证安全。
func Run(d *gorm.DB, sqlMode string) error {
	list, err := loadScriptList()
	if err != nil {
		return err
	}
	// openGauss 与 postgre 共用 ddl/postgre/ 一套脚本（内嵌目录无 opengauss/）；
	// Target 不映射会让 migrate 拼接不存在的 opengauss/install/... 必失败（#83）。
	target := ddlTarget(sqlMode)
	return migrate.RunContext(context.Background(), d, migrate.Options{
		Target:  target,
		Install: list.Install,
		Upgrade: list.Upgrade,
		FS:      files,
		Root:    ".",
		// 多副本同时首启的 DDL 串行化（gormx#98，v0.11.3）：全量执行包进会话级
		// 咨询锁，拿锁失败/执行失败 fail-closed 交重启策略重试；不支持的方言
		// 显式报 ErrAdvisoryLockUnsupported，不静默降级。
		LockKey: ddlLockKey(d, target),
	})
}

// ddlTarget 把 SQLMode 映射到内嵌 DDL 目录名：opengauss 与 postgre 共用 postgre/ 脚本目录。
func ddlTarget(sqlMode string) string {
	if sqlMode == "opengauss" {
		return "postgre"
	}
	return sqlMode
}

// ddlLockKey 生成 DDL 会话级咨询锁键：按「数据库方言 + 目标库名」区分（ISSUE-101）。
//
// 旧实现只拼 sqlMode ⇒ 同一个 MySQL/PG 服务端上、**不同库**的两个实例抢同一把锁：
// 一边做 DDL 时另一边首启会卡在 GET_LOCK 上干等。库名取当前连接的目标库
// （MySQL: DATABASE()；PG: current_database()；sqlite: main），拿不到时退回旧键
// 以保证启动不因探测失败而中断（此时行为与旧版一致，只会退化为跨库互锁）。
func ddlLockKey(d *gorm.DB, sqlMode string) string {
	base := "kuboard-ddl-" + sqlMode
	if d == nil {
		return base
	}
	dbName := strings.TrimSpace(d.Migrator().CurrentDatabase())
	if dbName == "" {
		return base
	}
	return base + "-" + dbName
}

func loadScriptList() (*scriptList, error) {
	buf, err := files.ReadFile("script-list.yaml")
	if err != nil {
		return nil, fmt.Errorf("读取 script-list.yaml: %w", err)
	}
	var l scriptList
	if err := yaml.Unmarshal(buf, &l); err != nil {
		return nil, fmt.Errorf("解析 script-list.yaml: %w", err)
	}
	return &l, nil
}
