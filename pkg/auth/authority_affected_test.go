package auth

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// seedAffectedRBAC 造两组两角色两用户：
//
//	g1: u1(dao) + u2(webhook)；g2: u1(dao)
//	r1 绑 g1（管理员规则）；r2 绑 g2（无角色绑定之外的差异）
func seedAffectedRBAC(t *testing.T) *gorm.DB {
	t.Helper()
	d := newAuthorityRBACTestDB(t)
	t.Cleanup(EvictAllAuthority)
	expiry := time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)
	mustCreate := func(v any) {
		if err := d.Create(v).Error; err != nil {
			t.Fatalf("造夹具失败: %v", err)
		}
	}
	mustCreate(&db.TableGroup{ID: "g1", Name: "g1", Description: "d", Status: "enabled"})
	mustCreate(&db.TableGroup{ID: "g2", Name: "g2", Description: "d", Status: "enabled"})
	rules := `{"rules":[{"apiGroup":"*","resource":"*","verbs":["list","get","create","update","delete"]}]}`
	mustCreate(&db.TableRole{ID: "r1", Name: "r1", Description: "d", ScopeType: "kuboard", Rules: rules})
	// r2 只给无关的 configmaps list 权限 ⇒ u1 的 delete 授权只来自 g1/r1，
	// 驱逐重算后必然掉权（否则 g2 也授予同规则会掩盖测试意图）。
	mustCreate(&db.TableRole{ID: "r2", Name: "r2", Description: "d", ScopeType: "kuboard",
		Rules: `{"rules":[{"apiGroup":"","resource":"configmaps","verbs":["list"]}]}`})
	mustCreate(&db.TableUserGroup{ID: "ug1", KBUserID: "u1", KBUserSource: SourceDAO,
		KBGroupID: "g1", Status: "enabled", ExpiryDate: &expiry})
	mustCreate(&db.TableUserGroup{ID: "ug2", KBUserID: "u2", KBUserSource: SourceWebhook,
		KBGroupID: "g1", Status: "enabled", ExpiryDate: &expiry})
	mustCreate(&db.TableUserGroup{ID: "ug3", KBUserID: "u1", KBUserSource: SourceDAO,
		KBGroupID: "g2", Status: "enabled", ExpiryDate: &expiry})
	mustCreate(&db.TableGroupRole{ID: "gr1", KBGroupID: "g1", KBRoleID: "r1"})
	mustCreate(&db.TableGroupRole{ID: "gr2", KBGroupID: "g2", KBRoleID: "r2"})
	return d
}

// TestAffectedUsersQueriesMapColumns 钉住扫描列名映射（kb_user_id/kb_user_source）：
// 修复前 AuthorityUserRef 无 column 标签 ⇒ Raw().Scan 全零值 ⇒ 收集恒空。
func TestAffectedUsersQueriesMapColumns(t *testing.T) {
	d := seedAffectedRBAC(t)
	t.Cleanup(EvictAllAuthority)

	keys := func(refs []AuthorityUserRef) []string {
		out := make([]string, 0, len(refs))
		for _, r := range refs {
			out = append(out, r.Source+"/"+r.UserID)
		}
		return out
	}
	contains := func(have []string, want ...string) {
		t.Helper()
		seen := map[string]bool{}
		for _, h := range have {
			seen[h] = true
		}
		for _, w := range want {
			if !seen[w] {
				t.Errorf("缺少 %q，实际 = %v", w, have)
			}
		}
	}

	contains(keys(AffectedUsersByGroupID(d, "g1")), "dao/u1", "webhook/u2")
	if got := keys(AffectedUsersByGroupID(d, "g1")); len(got) != 2 {
		t.Errorf("g1 受影响用户数 = %d (%v), want 2（DISTINCT）", len(got), got)
	}
	contains(keys(AffectedUsersByGroupIDs(d, "g1", "g2")), "dao/u1", "webhook/u2")
	contains(keys(AffectedUsersByRoleID(d, "r1")), "dao/u1", "webhook/u2")
	contains(keys(AffectedUsersByRoleIDs(d, "r1", "r2")), "dao/u1", "webhook/u2")
	if got := AffectedUsersByGroupIDs(d); len(got) != 0 {
		t.Errorf("空入参应返回空集合, got %v", got)
	}
	if got := AffectedUsersByRoleIDs(d); len(got) != 0 {
		t.Errorf("空入参应返回空集合, got %v", got)
	}
}

// TestEvictAuthoritiesByGroupEvictsRealKey 钉住写路径驱逐真的击中用户缓存：
// 先用 GetAuthority 装填 u1 的缓存 → 直接删绑定（绕过驱逐）→ 仍命中旧规则；
// 再按 AffectedUsersByGroupID 驱逐（组写路径的调用形态）→ 重算 ⇒ 规则消失。
//
// 修复前受影响用户收集出的是全零键（"/"）⇒ 驱逐打空 ⇒ 旧规则一直生效到 TTL。
func TestEvictAuthoritiesByGroupEvictsRealKey(t *testing.T) {
	d := seedAffectedRBAC(t)
	t.Cleanup(EvictAllAuthority)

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
	if err := d.Exec("DELETE FROM kb_u_group_role WHERE id = ?", "gr1").Error; err != nil {
		t.Fatalf("删绑定失败: %v", err)
	}
	a2, err := GetAuthority(d, SourceDAO, "u1")
	if err != nil {
		t.Fatalf("取缓存权限失败: %v", err)
	}
	if !granted(a2) {
		t.Fatal("删除绑定后未驱逐 ⇒ 缓存应仍命中旧规则")
	}

	// 组写路径的驱逐调用形态：收集组下受影响用户 → 逐个驱逐。
	EvictAuthorities(AffectedUsersByGroupID(d, "g1"))
	a3, err := GetAuthority(d, SourceDAO, "u1")
	if err != nil {
		t.Fatalf("驱逐后重装失败: %v", err)
	}
	if granted(a3) {
		t.Fatal("按组驱逐后应重算 ⇒ 已删绑定的规则消失（修复前收集为空键 ⇒ 此处仍为旧规则）")
	}
}
