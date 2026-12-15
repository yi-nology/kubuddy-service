package ddl

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"
)

// ISSUE-101：DDL 咨询锁键必须带目标库维度。
//
// 旧实现 LockKey = "kuboard-ddl-" + sqlMode ⇒ 同一 MySQL 服务端上不同库的两个实例
// 共用同一把锁（互相阻塞）。这里用 sqlite 内存库（CurrentDatabase() = "main"）钉住
// 「库名真的被拼进键里」；拿不到库名时退回旧键。
func TestDDLLockKeyIncludesDatabase(t *testing.T) {
	dsn := fmt.Sprintf("file:ddllock_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	key := ddlLockKey(d, "mysql")
	if key == "kuboard-ddl-mysql" {
		t.Fatalf("锁键只有 sqlMode、缺库名维度（ISSUE-101 回归）: %q", key)
	}
	if !strings.HasPrefix(key, "kuboard-ddl-mysql-") || !strings.HasSuffix(key, "-main") {
		t.Fatalf("锁键结构应为 kuboard-ddl-<sqlMode>-<db>，实际 %q", key)
	}

	// 不同方言必须得到不同键（同一库上 mysql / postgre 不能互锁）。
	if key == ddlLockKey(d, "postgre") {
		t.Fatalf("不同 sqlMode 不应得到同一锁键: %q", key)
	}

	// 空 DB / 取不到库名时退回旧键，不因探测失败阻断启动。
	if got := ddlLockKey(nil, "mysql"); got != "kuboard-ddl-mysql" {
		t.Fatalf("nil DB 应退回旧键，实际 %q", got)
	}
}
