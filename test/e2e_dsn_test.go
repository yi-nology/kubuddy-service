package test

import (
	"fmt"
	"os"
)

// E2E 用的数据库连接串构造（2026-11-30 抽出）。
//
// ★ 为什么不再硬编码端口：
//
//	原先 4 个 E2E 文件把 13306/15432 写死 ⇒ **本机端口一旦被别的进程占用
//	（实测撞上 fuxi 的 `kubectl port-forward svc/fuxi-mysql 13306:3306`），
//	测试就连不上数据库**，表现为「连接失败 / invalid connection」的**假红**，
//	而代码本身没有任何问题。
//	⇒ 端口改为环境变量可配（默认仍是原值，不改变既有行为）。
const (
	defaultMySQLPort    = "13306"
	defaultPostgresPort = "15432"
	defaultTestDBHost   = "127.0.0.1"
	defaultTestDBUser   = "kuboard"
	defaultTestDBPass   = "Kuboard123"
	defaultTestDBName   = "kuboard"
)

// testEnv 取环境变量，空则回退到默认值。
func testEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// mysqlTestDSN 构造 E2E 用的 MySQL DSN。
func mysqlTestDSN() string {
	return fmt.Sprintf(
		"mysql://%s:%s@%s:%s/%s",
		testEnv("KB_TEST_USER", defaultTestDBUser),
		testEnv("KB_TEST_PASS", defaultTestDBPass),
		testEnv("KB_TEST_HOST", defaultTestDBHost),
		testEnv("KB_TEST_MYSQL_PORT", defaultMySQLPort),
		testEnv("KB_TEST_DB", defaultTestDBName),
	)
}

// postgresTestDSN 构造 E2E 用的 PostgreSQL DSN（key=value 形态）。
func postgresTestDSN() string {
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		testEnv("KB_TEST_HOST", defaultTestDBHost),
		testEnv("KB_TEST_PG_PORT", defaultPostgresPort),
		testEnv("KB_TEST_USER", defaultTestDBUser),
		testEnv("KB_TEST_PASS", defaultTestDBPass),
		testEnv("KB_TEST_DB", defaultTestDBName),
	)
}
