package test

// E2E 套件入口：跑用例前先把 schema 铺好，让套件在**全新数据库**上也能自洽运行。
//
// 缺陷形态（2026-11-30 实测，PostgreSQL 上复现）：
//
//	全新库上 go test ./test/ 的**第一个**用例必红：
//	  authz_authority_e2e_test.go:58: 建角色失败: ERROR: relation "kb_u_role"
//	  does not exist (SQLSTATE 42P01)
//
//	根因：E2E 各用例隐含依赖「TestDDLApply 先跑过」——authz 用例要往 kb_u_role 等
//	表写夹具，但那些表**只有 DDL 用例会建**；而 Go 按**文件名字母序**排用例，
//	authz_authority_e2e_test.go 排在 ddl_e2e_test.go **之前** ⇒ 全新库上先炸。
//	⇒ 这是一条与代码无关的**假红**：任何从干净库起步的 CI 环境都会红。
//
//	修法：TestMain 里统一幂等铺一次 DDL（ddl.Run 幂等，重复执行安全——
//	TestDDLApply 本身就断言了「二次执行不报错」）。某个库不可达时只告警不判失败，
//	由具体用例自己报「连接失败」，语义与改造前一致（也允许只跑另一个库的分支）。

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/ddl"
)

// TestMain 预置 schema 后再跑用例。
func TestMain(m *testing.M) {
	for _, target := range []struct {
		name string
		cfg  *config.Config
	}{
		{"mysql", mysqlTestConfig()},
		{"postgres", postgresTestConfig()},
	} {
		if err := ensureTestSchema(target.cfg); err != nil {
			fmt.Fprintf(os.Stderr, "[e2e] %s 预置 schema 跳过（该库不可达时由具体用例报错）：%v\n",
				target.name, err)
		}
	}
	os.Exit(m.Run())
}

// mysqlTestConfig 构造 MySQL 模式的测试配置（DSN 与端口均可由环境变量覆盖）。
//
// ⚠ DBUser/DBPassword 必须与 DSN 里的账号**同源**：GORM 最终用的驱动 DSN 里
// user= 由 config.DBUser 决定（DSN 内嵌的账号会被它覆盖）——两者不一致时
// 会以「Access denied for user 'X'」的形式炸在连接阶段，而不是报错说配置矛盾。
func mysqlTestConfig() *config.Config {
	return &config.Config{
		SQLMode:  config.SQLModeMySQL,
		DBDriver: "mysql",
		DBURL:    "jdbc:" + mysqlTestDSN(),
		DBUser: testEnv("KB_TEST_MYSQL_USER",
			testEnv("KB_TEST_USER", defaultTestDBUser)),
		DBPassword: testEnv("KB_TEST_MYSQL_PASS",
			testEnv("KB_TEST_PASS", defaultTestDBPass)),
	}
}

// postgresTestConfig 构造 PostgreSQL 模式的测试配置。
//
// DBUser/DBPassword 与 DSN 同源（理由同 mysqlTestConfig 的注释）。
func postgresTestConfig() *config.Config {
	return &config.Config{
		SQLMode:  config.SQLModePostgre,
		DBDriver: "postgres",
		DBURL:    "jdbc:" + postgresTestDSN(),
		DBUser: testEnv("KB_TEST_PG_USER",
			testEnv("KB_TEST_USER", defaultTestDBUser)),
		DBPassword: testEnv("KB_TEST_PG_PASS",
			testEnv("KB_TEST_PASS", defaultTestDBPass)),
	}
}

// ensureTestSchema 连库并幂等执行 DDL；连不上时返回错误（由调用方决定是否致命）。
func ensureTestSchema(cfg *config.Config) error {
	d, err := db.New(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.Ping(ctx, d); err != nil {
		return err
	}
	return ddl.Run(d, string(cfg.SQLMode))
}
