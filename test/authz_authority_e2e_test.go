package test

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/kuboard/kubuddy/pkg/authz"
	"github.com/kuboard/kubuddy/pkg/config"
	"github.com/kuboard/kubuddy/pkg/db"
)

// TestLoadAuthorityFilters 钉住规则装配的过滤口径。
//
// 原版 AuthMapper.selectUserGroupRole（cn/kuboard/auth/mapper/AuthMapper.java:10）的
// 过滤条件共 8 条：
//
//	and ug.deleted =0 / and g.deleted = 0 / and gr.deleted = 0 / and r.deleted = 0
//	and ug.status = 'enabled' / and ug.expiry_date > now() / and g.status = 'enabled'
//
// ⚠️ 2026-11-21 订正：Go 的 LoadAuthority 原先**缺** ug.expiry_date > now()、
// g.deleted = 0、g.status = 'enabled' 三条 ⇒ 组被禁用/软删、成员关系过期后
// 权限仍然生效（越权）。本测试逐条钉住。
func TestLoadAuthorityFilters(t *testing.T) {
	cases := []struct {
		name   string
		driver string
		url    string
		mode   config.SQLMode
	}{
		{"mysql", "mysql", "mysql://kuboard:Kuboard123@127.0.0.1:13306/kuboard", config.SQLModeMySQL},
		{"postgres", "postgres", "host=127.0.0.1 port=15432 user=kuboard password=Kuboard123 dbname=kuboard sslmode=disable", config.SQLModePostgre},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				SQLMode:    tc.mode,
				DBDriver:   tc.driver,
				DBURL:      "jdbc:" + tc.url,
				DBUser:     "kuboard",
				DBPassword: "Kuboard123",
			}
			d, err := db.New(cfg)
			if err != nil {
				t.Fatalf("连接失败: %v", err)
			}
			const (
				roleID  = "e2e-authz-role"
				groupID = "e2e-authz-group"
				grID    = "e2e-authz-gr"
				ugID    = "e2e-authz-ug"
				userID  = "e2e-authz-user"
			)
			cleanupAuthzFixtures(t, d, roleID, groupID, grID, ugID)
			defer cleanupAuthzFixtures(t, d, roleID, groupID, grID, ugID)

			seedAuthzFixtures(t, d, roleID, groupID, grID, ugID, userID)

			// 判定对象：kuboard 作用域，auth.kuboard.cn/users 的 list 动词
			res := &authz.ApiResource{
				ScopeType:  authz.ScopeKuboard,
				Group:      "auth.kuboard.cn",
				Resource:   "users",
				Verb:       authz.VerbList,
				Acceptable: true,
			}

			// ① 正常成员 ⇒ 拿到规则 ⇒ 放行
			auth, err := authz.LoadAuthority(d, userID)
			if err != nil {
				t.Fatalf("LoadAuthority 失败: %v", err)
			}
			if !auth.Evaluate(res) {
				t.Fatal("正常成员应拿到 auth.kuboard.cn->users 的 list 权限")
			}

			// ② 组被禁用 ⇒ 权限立即收回
			if err := d.Model(&db.TableGroup{}).Where("id = ?", groupID).
				Update("status", "disabled").Error; err != nil {
				t.Fatalf("禁用组失败: %v", err)
			}
			assertNoAuthority(t, d, userID, res, "组被禁用后仍保有权限")
			restoreGroupStatus(t, d, groupID)

			// ③ 组被软删 ⇒ 权限立即收回
			if err := d.Delete(&db.TableGroup{ID: groupID}).Error; err != nil {
				t.Fatalf("软删组失败: %v", err)
			}
			assertNoAuthority(t, d, userID, res, "组被软删后仍保有权限")
			restoreGroup(t, d, groupID)

			// ④ 成员关系过期 ⇒ 权限立即收回
			past := time.Now().AddDate(0, 0, -1)
			if err := d.Model(&db.TableUserGroup{}).Where("id = ?", ugID).
				Update("expiry_date", past).Error; err != nil {
				t.Fatalf("改过期时间失败: %v", err)
			}
			assertNoAuthority(t, d, userID, res, "成员关系过期后仍保有权限")
			future := time.Now().AddDate(1, 0, 0)
			if err := d.Model(&db.TableUserGroup{}).Where("id = ?", ugID).
				Update("expiry_date", future).Error; err != nil {
				t.Fatalf("恢复过期时间失败: %v", err)
			}

			// ⑤ 成员关系被禁用 ⇒ 权限收回
			if err := d.Model(&db.TableUserGroup{}).Where("id = ?", ugID).
				Update("status", "disabled").Error; err != nil {
				t.Fatalf("禁用成员关系失败: %v", err)
			}
			assertNoAuthority(t, d, userID, res, "成员关系被禁用后仍保有权限")
			if err := d.Model(&db.TableUserGroup{}).Where("id = ?", ugID).
				Update("status", "enabled").Error; err != nil {
				t.Fatalf("恢复成员关系失败: %v", err)
			}

			// ⑥ 组角色被软删 ⇒ 权限收回
			if err := d.Delete(&db.TableGroupRole{ID: grID}).Error; err != nil {
				t.Fatalf("软删组角色失败: %v", err)
			}
			assertNoAuthority(t, d, userID, res, "组角色被软删后仍保有权限")
		})
	}
}

// TestAuthorityEvaluateGranularity 钉住 kuboard 作用域权限判定的**粒度**：
// 同一用户对不同 (分组,资源,动词) 组合的放行/拒绝必须逐条不同，
// 否则 /api/ 域的 RBAC 闸会变成"一刀切"。
func TestAuthorityEvaluateGranularity(t *testing.T) {
	cfg := &config.Config{
		SQLMode:    config.SQLModeMySQL,
		DBDriver:   "mysql",
		DBURL:      "jdbc:mysql://kuboard:Kuboard123@127.0.0.1:13306/kuboard",
		DBUser:     "kuboard",
		DBPassword: "Kuboard123",
	}
	d, err := db.New(cfg)
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	const (
		roleID  = "e2e-gran-role"
		groupID = "e2e-gran-group"
		grID    = "e2e-gran-gr"
		ugID    = "e2e-gran-ug"
		userID  = "e2e-gran-user"
	)
	cleanupAuthzFixtures(t, d, roleID, groupID, grID, ugID)
	defer cleanupAuthzFixtures(t, d, roleID, groupID, grID, ugID)

	// 只授 auth.kuboard.cn/users 的 list（不给 get、不给别的资源）
	rules := `{"rules":[{"apiGroup":"auth.kuboard.cn","resource":"users","verbs":["list"]}]}`
	if err := d.Create(&db.TableRole{
		ID: roleID, Name: "e2e-gran-role", Description: "e2e", ScopeType: "kuboard", Rules: rules,
	}).Error; err != nil {
		t.Fatalf("建角色失败: %v", err)
	}
	if err := d.Create(&db.TableGroup{
		ID: groupID, Name: "e2e-gran-group", Description: "e2e", Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("建组失败: %v", err)
	}
	if err := d.Create(&db.TableGroupRole{
		ID: grID, KBGroupID: groupID, KBRoleID: roleID, ScopeCluster: "", ScopeNamespace: "",
	}).Error; err != nil {
		t.Fatalf("建组角色失败: %v", err)
	}
	future := time.Now().AddDate(1, 0, 0)
	if err := d.Create(&db.TableUserGroup{
		ID: ugID, KBUserID: userID, KBUserSource: "dao", KBGroupID: groupID,
		Status: "enabled", ExpiryDate: &future,
	}).Error; err != nil {
		t.Fatalf("建成员关系失败: %v", err)
	}

	auth, err := authz.LoadAuthority(d, userID)
	if err != nil {
		t.Fatalf("LoadAuthority 失败: %v", err)
	}
	cases := []struct {
		name     string
		res      *authz.ApiResource
		wantPass bool
	}{
		{"授到的资源+授到的动词-放行", &authz.ApiResource{
			ScopeType: authz.ScopeKuboard, Group: "auth.kuboard.cn", Resource: "users",
			Verb: authz.VerbList, Acceptable: true}, true},
		{"同一资源未授的动词-拒绝", &authz.ApiResource{
			ScopeType: authz.ScopeKuboard, Group: "auth.kuboard.cn", Resource: "users",
			Verb: authz.VerbGet, Acceptable: true}, false},
		{"未授的分组-拒绝", &authz.ApiResource{
			ScopeType: authz.ScopeKuboard, Group: "role.kuboard.cn", Resource: "roles",
			Verb: authz.VerbList, Acceptable: true}, false},
		{"未授的资源-拒绝", &authz.ApiResource{
			ScopeType: authz.ScopeKuboard, Group: "auth.kuboard.cn", Resource: "groups",
			Verb: authz.VerbList, Acceptable: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := auth.Evaluate(tc.res); got != tc.wantPass {
				t.Errorf("Evaluate = %v, 期望 %v", got, tc.wantPass)
			}
		})
	}
}

func assertNoAuthority(t *testing.T, d *gorm.DB, userID string, res *authz.ApiResource, msg string) {
	t.Helper()
	auth, err := authz.LoadAuthority(d, userID)
	if err != nil {
		t.Fatalf("LoadAuthority 失败: %v", err)
	}
	if auth.Evaluate(res) {
		t.Fatal(msg)
	}
}

func seedAuthzFixtures(t *testing.T, d *gorm.DB, roleID, groupID, grID, ugID, userID string) {
	t.Helper()
	rules := `{"rules":[{"apiGroup":"auth.kuboard.cn","resource":"users","verbs":["list","get"]}]}`
	if err := d.Create(&db.TableRole{
		ID: roleID, Name: "e2e-authz-role", Description: "e2e", ScopeType: "kuboard", Rules: rules,
	}).Error; err != nil {
		t.Fatalf("建角色失败: %v", err)
	}
	if err := d.Create(&db.TableGroup{
		ID: groupID, Name: "e2e-authz-group", Description: "e2e", Status: "enabled",
	}).Error; err != nil {
		t.Fatalf("建组失败: %v", err)
	}
	if err := d.Create(&db.TableGroupRole{
		ID: grID, KBGroupID: groupID, KBRoleID: roleID, ScopeCluster: "", ScopeNamespace: "",
	}).Error; err != nil {
		t.Fatalf("建组角色失败: %v", err)
	}
	future := time.Now().AddDate(1, 0, 0)
	if err := d.Create(&db.TableUserGroup{
		ID: ugID, KBUserID: userID, KBUserSource: "dao", KBGroupID: groupID,
		Status: "enabled", ExpiryDate: &future,
	}).Error; err != nil {
		t.Fatalf("建成员关系失败: %v", err)
	}
}

func restoreGroupStatus(t *testing.T, d *gorm.DB, groupID string) {
	t.Helper()
	if err := d.Model(&db.TableGroup{}).Where("id = ?", groupID).
		Update("status", "enabled").Error; err != nil {
		t.Fatalf("恢复组状态失败: %v", err)
	}
}

func restoreGroup(t *testing.T, d *gorm.DB, groupID string) {
	t.Helper()
	if err := d.Unscoped().Model(&db.TableGroup{}).Where("id = ?", groupID).
		Update("deleted", 0).Error; err != nil {
		t.Fatalf("恢复组删除标记失败: %v", err)
	}
}

func cleanupAuthzFixtures(t *testing.T, d *gorm.DB, roleID, groupID, grID, ugID string) {
	t.Helper()
	d.Unscoped().Delete(&db.TableUserGroup{}, "id = ?", ugID)
	d.Unscoped().Delete(&db.TableGroupRole{}, "id = ?", grID)
	d.Unscoped().Delete(&db.TableGroup{}, "id = ?", groupID)
	d.Unscoped().Delete(&db.TableRole{}, "id = ?", roleID)
}
