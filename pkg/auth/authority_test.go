package auth

// 权威缓存（TTL/容量）与「已删除用户」踢出闸的钉测。
//
// 断言口径：具体行为（缓存命中/过期/淘汰、CheckAuthority 的返回值与文案），
// 不是"没报错"。

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	sqlitedrv "github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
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

// newAuthorityRBACTestDB 造一份带 RBAC 四表（用户组 / 组 / 角色 / 组角色）的内存库。
func newAuthorityRBACTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := "file:authorityrbac_" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) +
		"_" + strconv.FormatUint(authorityTestDBSeq.Add(1), 10) +
		"?mode=memory&cache=shared"
	d, err := sqlitedrv.Open(name)
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableUserGroup{}, &db.TableGroup{},
		&db.TableRole{}, &db.TableGroupRole{}); err != nil {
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

// TestCheckAuthorityWebhookDisabled 钉住原版独立于 dao 分支的 webhook 禁用判定
// （KuboardUserAuthorityCacheSupport.java:96-101）：webhook 行 status=disabled
// ⇒ [AccountDisabled]；status=enabled ⇒ 放行；oidc 不判。
func TestCheckAuthorityWebhookDisabled(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	if err := d.Create(&db.TableUser{
		ID: "w-disabled", Username: new("wd"), Source: SourceWebhook, Status: "disabled",
	}).Error; err != nil {
		t.Fatalf("插入禁用 webhook 行失败: %v", err)
	}
	err := CheckAuthority(d, &User{ID: "w-disabled", Source: SourceWebhook})
	if !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("webhook + disabled 应报 ErrAccountDisabled, got %v", err)
	}
	if want := "[AccountDisabled] 您的账号已被禁用"; err.Error() != want {
		t.Fatalf("错误文案 = %q, want %q", err.Error(), want)
	}
	// 错误路径不得写缓存：再跑一次仍是同样的错（不被缓存盾洗白）。
	if err2 := CheckAuthority(d, &User{ID: "w-disabled", Source: SourceWebhook}); !errors.Is(err2, ErrAccountDisabled) {
		t.Fatalf("第二次 CheckAuthority = %v, want ErrAccountDisabled", err2)
	}
}

// TestCheckAuthorityWebhookEnabled 钉住 webhook + enabled ⇒ 放行（正常账号行为不变）。
func TestCheckAuthorityWebhookEnabled(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	if err := d.Create(&db.TableUser{
		ID: "w-enabled", Username: new("we"), Source: SourceWebhook, Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("插入 webhook 行失败: %v", err)
	}
	if err := CheckAuthority(d, &User{ID: "w-enabled", Source: SourceWebhook}); err != nil {
		t.Fatalf("webhook + enabled 应放行, got %v", err)
	}
}

// TestCheckAuthorityOIDCNotChecked 钉住 oidc 来源**不判**账号状态（原版同）。
func TestCheckAuthorityOIDCNotChecked(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	if err := d.Create(&db.TableUser{
		ID: "o-1", Username: new("o1"), Source: SourceOIDC, Status: "disabled",
	}).Error; err != nil {
		t.Fatalf("插入 oidc 行失败: %v", err)
	}
	if err := CheckAuthority(d, &User{ID: "o-1", Source: SourceOIDC}); err != nil {
		t.Fatalf("oidc 不判账号状态（原版同）⇒ 应放行, got %v", err)
	}
}

// TestCheckAuthorityFallbackWebhookDisabled 钉住 dao→webhook 兜底命中的行同样受
// 禁用判定（原版把 userSource/userId 切到 webhook 行后跑同一段判定）。
func TestCheckAuthorityFallbackWebhookDisabled(t *testing.T) {
	d := newAuthorityTestDB(t)
	t.Cleanup(EvictAllAuthority)

	uname := "u-fallback-disabled"
	if err := d.Create(&db.TableUser{
		ID: "w-fb", Username: &uname, Source: SourceWebhook, Status: "disabled",
	}).Error; err != nil {
		t.Fatalf("插入 webhook 行失败: %v", err)
	}
	err := CheckAuthority(d, &User{ID: uname, Source: SourceDAO})
	if !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("dao→webhook 兜底 + disabled 应报 ErrAccountDisabled, got %v", err)
	}
}

// TestCheckAuthorityCacheShieldAndExpiry 钉住缓存盾与过期重跑：
// 命中 ⇒ 行被删也不再判定；expireAfterWrite 到期 ⇒ 视为未命中并重跑判定（401）。
func TestCheckAuthorityCacheShieldAndExpiry(t *testing.T) {
	d := newAuthorityTestDB(t)
	// 单测注入假时钟：过期判定走 newAuthorityCache 的 Now 接缝，不真的睡 30 分钟。
	oldCache := defaultAuthorityCache.Load()
	now := time.Now()
	defaultAuthorityCache.Store(newAuthorityCache(authorityCacheTTL, authorityCacheMaxEntries, func() time.Time { return now }))
	t.Cleanup(func() { defaultAuthorityCache.Store(oldCache) })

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

	// 把注入时钟拨过 expireAfterWrite ⇒ 过期条目必须视为未命中并重跑判定。
	now = now.Add(authorityCacheTTL + time.Second)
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
	c := newAuthorityCache(5*time.Minute, 3, func() time.Time { return now })

	c.put("dao", "a", nil)
	if _, ok := c.lookup("dao", "a"); !ok {
		t.Fatal("TTL 内应命中")
	}
	// 过期 ⇒ 失联
	now = now.Add(5*time.Minute + time.Millisecond)
	if _, ok := c.lookup("dao", "a"); ok {
		t.Fatal("过期条目必须视为未命中")
	}
	if got := c.cache.Size(); got != 0 {
		t.Fatalf("过期条目应被链路惰性删除，Size=%d", got)
	}

	// 容量：max=3，写满 3 条后再写第 4 条 ⇒ 最早写入的被淘汰。
	now = time.Now()
	c.put("dao", "a", nil)
	c.put("dao", "b", nil)
	c.put("dao", "c", nil)
	c.put("dao", "d", nil)
	if _, ok := c.lookup("dao", "a"); ok {
		t.Fatal("容量打满 ⇒ 最早写入的 a 应被淘汰")
	}
	for _, k := range []string{"b", "c", "d"} {
		if _, ok := c.lookup("dao", k); !ok {
			t.Fatalf("%s 应仍在缓存中", k)
		}
	}
	if got := c.cache.Size(); got > c.max {
		t.Fatalf("容量 = %d, want <= %d", got, c.max)
	}
}

// TestGetAuthorityServesCachedRules 钉住 ISSUE-119 的核心语义：
//
// 上游 @Cacheable("KuboardUserAuthority") 缓存的是**整个权限对象**（三张规则表）
// ⇒ 授权判定读的是**写入时刻的规则**，而不是当前库的规则；
// 且 cluster 删除（ClusterService.java:492-494 直接删 kb_u_group_role 行）
// **不驱逐**这个缓存 ⇒ 被删掉的权限在缓存过期 / 被驱逐前**仍然生效**。
//
// 本用例：装配一次 ⇒ 删掉绑定 ⇒ 缓存仍返回旧规则 ⇒ 显式驱逐后才变。
func TestGetAuthorityServesCachedRules(t *testing.T) {
	d := newAuthorityRBACTestDB(t)
	t.Cleanup(EvictAllAuthority)

	expiry := time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)
	if err := d.Create(&db.TableUserGroup{
		ID: "ug1", KBUserID: "u1", KBUserSource: "dao", KBGroupID: "g1",
		Status: "enabled", ExpiryDate: &expiry,
	}).Error; err != nil {
		t.Fatalf("插入用户组绑定失败: %v", err)
	}
	if err := d.Create(&db.TableGroup{
		ID: "g1", Name: "administrators", Description: "d", Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("插入用户组失败: %v", err)
	}
	rules := `{"rules":[{"apiGroup":"*","resource":"*","verbs":["list","get","create","update","delete"]}]}`
	if err := d.Create(&db.TableRole{
		ID: "r1", Name: "admin-kuboard", Description: "d", ScopeType: "kuboard", Rules: rules,
	}).Error; err != nil {
		t.Fatalf("插入角色失败: %v", err)
	}
	if err := d.Create(&db.TableGroupRole{
		ID: "gr1", KBGroupID: "g1", KBRoleID: "r1",
	}).Error; err != nil {
		t.Fatalf("插入组角色绑定失败: %v", err)
	}

	granted := func(a *authz.Authority) bool {
		return a != nil && a.Kubuddy["*->*"]["delete"]
	}

	a1, err := GetAuthority(d, SourceDAO, "u1")
	if err != nil {
		t.Fatalf("装配权限失败: %v", err)
	}
	if !granted(a1) {
		t.Fatalf("首次装配应含 kuboard 域 delete 规则: %+v", a1.Kubuddy)
	}

	// 删掉绑定（等价上游 deleteClusterById 删 scope_cluster='' 的行）：
	// ⚠ 这个删除**不驱逐**权限缓存 ⇒ 缓存命中 ⇒ 旧规则仍然生效。
	if err := d.Exec("DELETE FROM kb_u_group_role WHERE id = ?", "gr1").Error; err != nil {
		t.Fatalf("删除绑定失败: %v", err)
	}
	a2, err := GetAuthority(d, SourceDAO, "u1")
	if err != nil {
		t.Fatalf("取缓存权限失败: %v", err)
	}
	if !granted(a2) {
		t.Fatal("缓存命中 ⇒ 必须仍返回写入时刻的规则（上游语义）")
	}

	// 显式驱逐（对齐上游 evictCachedKuboardUserAuthority）⇒ 重算 ⇒ 规则消失。
	EvictAuthority(SourceDAO, "u1")
	a3, err := GetAuthority(d, SourceDAO, "u1")
	if err != nil {
		t.Fatalf("驱逐后重装失败: %v", err)
	}
	if granted(a3) {
		t.Fatal("驱逐后重算 ⇒ 规则应已消失")
	}
}

// TestAuthorityCacheLoadCoalesces 钉住回源单飞：同键并发装配只查一次库
// （缓存刚过期时的并发请求不再各自打库）。
func TestAuthorityCacheLoadCoalesces(t *testing.T) {
	c := newAuthorityCache(time.Minute, 10, nil)
	var calls atomic.Int32
	release := make(chan struct{})
	fn := func() (*authz.Authority, error) {
		calls.Add(1)
		<-release
		return &authz.Authority{}, nil
	}
	const n = 16
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			if _, err := c.load("dao", "u1", fn); err != nil {
				t.Errorf("load: %v", err)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("并发回源执行了 %d 次, want 1", got)
	}
}

// TestConfigureAuthorityCache 钉住 ConfigCache.kuboardUserAuthority 的接入口：
// 正参数生效、非正值回退默认、换实例即丢旧条目（对齐上游 registerCustomCache）。
func TestConfigureAuthorityCache(t *testing.T) {
	old := defaultAuthorityCache.Load()
	t.Cleanup(func() { defaultAuthorityCache.Store(old) })

	ConfigureAuthorityCache(5*time.Minute, 3)
	c := currentAuthorityCache()
	if c.ttl != 5*time.Minute || c.max != 3 {
		t.Fatalf("ttl=%v max=%d, want 5m/3", c.ttl, c.max)
	}
	c.put("dao", "u1", &authz.Authority{})
	if _, ok := c.lookup("dao", "u1"); !ok {
		t.Fatal("写入后应命中")
	}

	ConfigureAuthorityCache(0, 0)
	if got := currentAuthorityCache(); got.ttl != authorityCacheTTL || got.max != authorityCacheMaxEntries {
		t.Fatalf("非正参数应回退默认: ttl=%v max=%d", got.ttl, got.max)
	}
	if _, ok := currentAuthorityCache().lookup("dao", "u1"); ok {
		t.Fatal("换实例后旧条目应丢失（对齐 Caffeine 重建）")
	}
}
