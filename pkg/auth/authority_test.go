package auth

// 权威缓存（TTL/容量）与「已删除用户」踢出闸的钉测。
//
// 断言口径：具体行为（缓存命中/过期/淘汰、CheckAuthority 的返回值与文案），
// 不是"没报错"。

import (
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	sqlitedrv "github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// newAuthorityTestDB 每个用例一份独立内存库（sqlite shared-cache ⇒ 名字必须唯一）。
// 计数后缀：-count=N 复跑时 t.Name() 不变，同名 shared-cache 内存库会带上一轮
// 的残留行 ⇒ 第二轮起必红；进程内原子计数保证每轮新建。
var authorityTestDBSeq atomic.Uint64

func newAuthorityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := "file:authority_" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) +
		"_" + strconv.FormatUint(authorityTestDBSeq.Add(1), 10) +
		"?mode=memory&cache=shared"
	d, err := sqlitedrv.Open(name)
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableUser{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return d
}

// TestCheckAuthorityMissingRowReturns401 钉住「dao 行不存在且无 webhook 兜底 ⇒ 401 文案」。
//
// 修复前 Go 直接 return nil（放行）；本仓删除是软删 ⇒ 被删用户恒走这条分支。
func TestCheckAuthorityMissingRowReturns401(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	u := &User{ID: "u-gone", Source: SourceDAO}
	err := CheckAuthority(d, u)
	if err == nil {
		t.Fatal("行不存在且无 webhook 兜底 ⇒ 必须报错，不能放行")
	}
	want := "不能根据用户 ID u-gone 查找到用户信息"
	if err.Error() != want {
		t.Fatalf("错误文案 = %q, want %q", err.Error(), want)
	}
	// 错误路径不得写缓存：再跑一次仍是同样的错（不会被缓存盾洗白）。
	if err2 := CheckAuthority(d, u); err2 == nil || err2.Error() != want {
		t.Fatalf("第二次 CheckAuthority = %v, want 同一 401 文案", err2)
	}
}

// TestCheckAuthorityFallsBackToWebhookRow 钉住 dao 行缺失时的 webhook 兜底：
// 命中 ⇒ 放行且不跑 staleLogin/accountExpired 判定（原版同款）。
func TestCheckAuthorityFallsBackToWebhookRow(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	uname := "u-dao"
	if err := d.Create(&db.TableUser{
		ID: "w-1", Username: &uname, Source: SourceWebhook, Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("插入 webhook 行失败: %v", err)
	}
	// dao 行不存在，但 webhook 行按 username=userId 能查到 ⇒ 放行。
	if err := CheckAuthority(d, &User{ID: uname, Source: SourceDAO}); err != nil {
		t.Fatalf("webhook 兜底命中应放行, got %v", err)
	}
}

// TestCheckAuthorityCacheShieldAndExpiry 钉住缓存盾与过期重跑：
// 命中 ⇒ 行被删也不再判定；expireAfterWrite 到期 ⇒ 视为未命中并重跑判定（401）。
func TestCheckAuthorityCacheShieldAndExpiry(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	token := "tok-1"
	if err := d.Create(&db.TableUser{
		ID: "u1", Username: new("alice"), Source: SourceDAO, Status: "enabled",
		LastLoginTokenID: &token,
	}).Error; err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
	u := &User{ID: "u1", Source: SourceDAO, TokenID: "tok-1"}
	if err := CheckAuthority(d, u); err != nil {
		t.Fatalf("首跑应放行, got %v", err)
	}

	// 行被硬删（等价软删后查不到）⇒ 缓存盾内仍放行。
	if err := d.Exec("DELETE FROM kb_u_user WHERE id = ?", "u1").Error; err != nil {
		t.Fatalf("删除用户失败: %v", err)
	}
	if err := CheckAuthority(d, u); err != nil {
		t.Fatalf("缓存盾内应放行, got %v", err)
	}

	// 把写入时刻拨到 TTL 之前 ⇒ 命中过期条目必须视为未命中并重跑判定。
	defaultAuthorityCache.mu.Lock()
	defaultAuthorityCache.m[authKey(u.Source, u.ID)] =
		time.Now().Add(-authorityCacheTTL - time.Second)
	defaultAuthorityCache.mu.Unlock()
	err := CheckAuthority(d, u)
	if err == nil {
		t.Fatal("过期条目必须重跑判定 ⇒ 行已删 ⇒ 报错")
	}
	if want := "不能根据用户 ID u1 查找到用户信息"; err.Error() != want {
		t.Fatalf("错误文案 = %q, want %q", err.Error(), want)
	}
}

// TestAuthorityCacheTTLAndCapacity 钉住缓存三件套的独立语义：
// TTL 内命中 / 过期即失联（并就地删除）/ 容量打满按最早写入淘汰。
func TestAuthorityCacheTTLAndCapacity(t *testing.T) {
	now := time.Now()
	c := &authorityCache{
		m:   map[string]time.Time{},
		ttl: 5 * time.Minute,
		max: 3,
		now: func() time.Time { return now },
	}

	c.put("dao", "a")
	if !c.hit("dao", "a") {
		t.Fatal("TTL 内应命中")
	}
	// 过期 ⇒ 失联
	now = now.Add(5*time.Minute + time.Millisecond)
	if c.hit("dao", "a") {
		t.Fatal("过期条目必须视为未命中")
	}
	if _, ok := c.m[authKey("dao", "a")]; ok {
		t.Fatal("过期条目应被就地删除（视为未命中）")
	}

	// 容量：max=3，写满 3 条后再写第 4 条 ⇒ 最早写入的被淘汰。
	now = time.Now()
	c.put("dao", "a")
	c.put("dao", "b")
	c.put("dao", "c")
	c.put("dao", "d")
	if c.hit("dao", "a") {
		t.Fatal("容量打满 ⇒ 最早写入的 a 应被淘汰")
	}
	for _, k := range []string{"b", "c", "d"} {
		if !c.hit("dao", k) {
			t.Fatalf("%s 应仍在缓存中", k)
		}
	}
	if got := len(c.m); got > c.max {
		t.Fatalf("容量 = %d, want <= %d", got, c.max)
	}
}
