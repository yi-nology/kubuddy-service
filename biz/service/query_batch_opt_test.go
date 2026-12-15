package service

// 批量查询优化钉测（N+1 → 1）：
//
//   - RBAC 缓存驱逐的受影响用户收集：IN 查询，组/角色 N 个只查 1 次；
//   - auth 五个删除路径：批量校验 + IN 删除，语句数不随 UID 条数增长；
//     缺失 UID 仍按入参顺序判哨兵错误且事务回滚（一行不删）；
//   - createUserGroup / createGroupRole：user/role/group 预取 IN 查询，
//     首个失败项的 400 文案与「前面已写入的绑定保留」语义不变；
//   - deleteUserKeySecretByUid：预检批量取，缺失/越权顺序仍按入参；
//   - planRecoverOne：残留 PENDING/DRY_RUN_OK 步骤合并为一条 UPDATE。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	modelauth "github.com/yi-nology/kubuddy-service/model/auth"
	modellogin "github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// countDBStatements 用 GORM 回调统计 fn 期间执行的 SQL 语句数
// （Query/Update/Delete/Create/Row；tx 共享同一 Config.callbacks ⇒ 事务内也算）。
func countDBStatements(t *testing.T, d *gorm.DB, fn func()) int {
	t.Helper()
	var n int
	var mu sync.Mutex
	inc := func(*gorm.DB) {
		mu.Lock()
		n++
		mu.Unlock()
	}
	cb := d.Callback()
	must := func(err error) {
		if err != nil {
			t.Fatalf("注册回调失败: %v", err)
		}
	}
	must(cb.Query().After("gorm:query").Register("test:batch:q", inc))
	must(cb.Update().After("gorm:update").Register("test:batch:u", inc))
	must(cb.Delete().After("gorm:delete").Register("test:batch:d", inc))
	must(cb.Create().After("gorm:create").Register("test:batch:c", inc))
	must(cb.Row().After("gorm:row").Register("test:batch:r", inc))
	defer func() {
		_ = cb.Query().Remove("test:batch:q")
		_ = cb.Update().Remove("test:batch:u")
		_ = cb.Delete().Remove("test:batch:d")
		_ = cb.Create().Remove("test:batch:c")
		_ = cb.Row().Remove("test:batch:r")
	}()
	fn()
	return n
}

func newAuthBatchServices(t *testing.T) *Services {
	t.Helper()
	d := newFixTestDB(t)
	fixMigrate(t, d,
		&db.TableSystemConfig{}, &db.TableUser{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableUserGroup{}, &db.TableGroupRole{}, &db.TableUserKeySecret{})
	store := sysconf.New(d)
	return &Services{DB: d, Cfg: &config.Config{}, Conf: store, Keys: auth.NewKeyManager(store)}
}

func envelopeDataAny(t *testing.T, c *app.RequestContext) any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("响应体不是信封 JSON: %v (body=%s)", err, c.Response.Body())
	}
	return env["data"]
}

func seedBatchUser(t *testing.T, s *Services, id, username, source, email string) {
	t.Helper()
	u := db.TableUser{ID: id, Source: source, Status: UserStatusEnabled}
	if username != "" {
		name := username
		u.Username = &name
	}
	if email != "" {
		em := email
		u.Email = &em
	}
	if err := s.DB.Create(&u).Error; err != nil {
		t.Fatalf("造用户 %s 失败: %v", id, err)
	}
}

func seedBatchGroup(t *testing.T, s *Services, id string) {
	t.Helper()
	g := db.TableGroup{ID: id, Name: "g-" + id, Description: "d", Status: UserStatusEnabled}
	if err := s.DB.Create(&g).Error; err != nil {
		t.Fatalf("造用户组 %s 失败: %v", id, err)
	}
}

func seedBatchRole(t *testing.T, s *Services, id, scope string) {
	t.Helper()
	r := db.TableRole{ID: id, Name: "r-" + id, Description: "d", ScopeType: scope, Rules: "[]"}
	if err := s.DB.Create(&r).Error; err != nil {
		t.Fatalf("造角色 %s 失败: %v", id, err)
	}
}

func seedBatchUserGroup(t *testing.T, s *Services, id, userID, source, groupID string) {
	t.Helper()
	exp := time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC) // LoadAuthority 要求 expiry_date > now
	row := db.TableUserGroup{ID: id, KBUserID: userID, KBUserSource: source,
		KBGroupID: groupID, Status: UserStatusEnabled, ExpiryDate: &exp}
	if err := s.DB.Create(&row).Error; err != nil {
		t.Fatalf("造用户-组绑定 %s 失败: %v", id, err)
	}
}

func seedBatchGroupRole(t *testing.T, s *Services, id, groupID, roleID, scopeCluster, scopeNamespace string) {
	t.Helper()
	row := db.TableGroupRole{ID: id, KBGroupID: groupID, KBRoleID: roleID,
		ScopeCluster: scopeCluster, ScopeNamespace: scopeNamespace}
	if err := s.DB.Create(&row).Error; err != nil {
		t.Fatalf("造组-角色绑定 %s 失败: %v", id, err)
	}
}

func refKey(u auth.AuthorityUserRef) string { return u.Source + "/" + u.UserID }

func refKeysSorted(refs []auth.AuthorityUserRef) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, refKey(r))
	}
	sort.Strings(out)
	return out
}

// TestAuthAffectedHelpersBatchQueries 钉住四个收集函数的查询数与结果集合。
func TestAuthAffectedHelpersBatchQueries(t *testing.T) {
	s := newAuthBatchServices(t)
	seedBatchUser(t, s, "u1", "n1", "dao", "")
	seedBatchUser(t, s, "u2", "n2", "webhook", "")
	seedBatchUser(t, s, "u3", "n3", "oidc", "o3@example.com")
	seedBatchGroup(t, s, "g1")
	seedBatchGroup(t, s, "g2")
	seedBatchRole(t, s, "r1", "kuboard")
	seedBatchUserGroup(t, s, "ug1", "u1", "dao", "g1")
	seedBatchUserGroup(t, s, "ug2", "u2", "webhook", "g1")
	seedBatchUserGroup(t, s, "ug3", "u1", "dao", "g2")
	seedBatchGroupRole(t, s, "gr1", "g1", "r1", "", "")
	seedBatchGroupRole(t, s, "gr2", "g2", "r1", "", "")

	t.Run("组下成员批量收集=1次查询", func(t *testing.T) {
		var refs []auth.AuthorityUserRef
		q := countDBStatements(t, s.DB, func() {
			refs = s.authAffectedGroupUsers("g1", "g2")
		})
		if q != 1 {
			t.Errorf("收集 2 个组的受影响用户发出 %d 次查询, want 1", q)
		}
		want := []string{"dao/u1", "webhook/u2"}
		if got := refKeysSorted(refs); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("受影响用户集合 = %v, want %v", got, want)
		}
	})

	t.Run("角色下成员批量收集=1次查询", func(t *testing.T) {
		var refs []auth.AuthorityUserRef
		q := countDBStatements(t, s.DB, func() {
			refs = s.authAffectedRoleUsers("r1")
		})
		if q != 1 {
			t.Errorf("收集角色受影响用户发出 %d 次查询, want 1", q)
		}
		want := []string{"dao/u1", "webhook/u2"}
		if got := refKeysSorted(refs); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("受影响用户集合 = %v, want %v", got, want)
		}
	})

	t.Run("用户-组绑定引用=1次查询且按入参序", func(t *testing.T) {
		var refs []auth.AuthorityUserRef
		q := countDBStatements(t, s.DB, func() {
			refs = s.authAffectedUserGroupUsers("ug3", "ug1", "ug2")
		})
		if q != 1 {
			t.Errorf("收集 3 条绑定引用发出 %d 次查询, want 1", q)
		}
		got := make([]string, 0, len(refs))
		for _, r := range refs {
			got = append(got, refKey(r))
		}
		want := []string{"dao/u1", "dao/u1", "webhook/u2"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("引用序列 = %v, want %v（按入参 id 顺序）", got, want)
		}
	})

	t.Run("组-角色绑定引用=2次查询（绑定+成员）", func(t *testing.T) {
		var refs []auth.AuthorityUserRef
		q := countDBStatements(t, s.DB, func() {
			refs = s.authAffectedGroupRoleUsers("gr1", "gr2")
		})
		if q != 2 {
			t.Errorf("收集 2 条组-角色绑定的受影响用户发出 %d 次查询, want 2（1 取绑定 + 1 取成员）", q)
		}
		want := []string{"dao/u1", "webhook/u2"}
		if got := refKeysSorted(refs); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("受影响用户集合 = %v, want %v", got, want)
		}
	})
}

// TestDeleteEntitiesBatchStatements 钉住五个删除端点的语句数与 UID 条数无关，
// 且返回的删除行数正确、行确实消失。
func TestDeleteEntitiesBatchStatements(t *testing.T) {
	type delCase struct {
		name  string
		seed  func(t *testing.T, s *Services, n int) []string
		call  func(t *testing.T, s *Services, ids []string) (int, string)
		check func(t *testing.T, s *Services, ids []string)
	}
	errMsgCap := func(c *app.RequestContext) (int, string) {
		code, msg, _ := loginTestEnvelope(t, c)
		return code, msg
	}
	cases := []delCase{
		{
			name: "deleteUserByUid",
			seed: func(t *testing.T, s *Services, n int) []string {
				ids := make([]string, 0, n)
				for i := range n {
					id := fmt.Sprintf("du-%d", i)
					ids = append(ids, id)
					seedBatchUser(t, s, id, fmt.Sprintf("dun-%d", i), "dao", "")
					seedBatchUserGroup(t, s, fmt.Sprintf("dug-%d", i), id, "dao", "g-any")
					ks := db.TableUserKeySecret{ID: fmt.Sprintf("dks-%d", i), KBUserID: id,
						UserSource: "dao", Secret: "s", Status: UserStatusEnabled}
					if err := s.DB.Create(&ks).Error; err != nil {
						t.Fatalf("造密钥失败: %v", err)
					}
				}
				return ids
			},
			call: func(t *testing.T, s *Services, ids []string) (int, string) {
				c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/users")
				s.deleteUserByUid(context.Background(), c, &modelauth.UserControllerDeleteUserByUidReq{UID: ids})
				code, msg := errMsgCap(c)
				return code, msg
			},
			check: func(t *testing.T, s *Services, ids []string) {
				var u, ug, ks int64
				s.DB.Unscoped().Model(&db.TableUser{}).Where("id IN ?", ids).Count(&u)
				s.DB.Unscoped().Model(&db.TableUserGroup{}).Where("kb_user_id IN ?", ids).Count(&ug)
				s.DB.Unscoped().Model(&db.TableUserKeySecret{}).Where("kb_user_id IN ?", ids).Count(&ks)
				if u != 0 || ug != 0 || ks != 0 {
					t.Errorf("删除后残留 user=%d user_group=%d key_secret=%d", u, ug, ks)
				}
			},
		},
		{
			name: "deleteGroupByUid",
			seed: func(t *testing.T, s *Services, n int) []string {
				seedBatchUser(t, s, "gu", "gun", "dao", "")
				ids := make([]string, 0, n)
				for i := range n {
					id := fmt.Sprintf("dg-%d", i)
					ids = append(ids, id)
					seedBatchGroup(t, s, id)
					seedBatchUserGroup(t, s, fmt.Sprintf("gug-%d", i), "gu", "dao", id)
					seedBatchGroupRole(t, s, fmt.Sprintf("dgr-%d", i), id, "gr-any", "", "")
				}
				return ids
			},
			call: func(t *testing.T, s *Services, ids []string) (int, string) {
				c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/group")
				s.deleteGroupByUid(context.Background(), c, &modelauth.GroupControllerDeleteGroupByUidReq{UID: ids})
				return errMsgCap(c)
			},
			check: func(t *testing.T, s *Services, ids []string) {
				var g, ug, gr int64
				s.DB.Unscoped().Model(&db.TableGroup{}).Where("id IN ?", ids).Count(&g)
				s.DB.Unscoped().Model(&db.TableUserGroup{}).Where("kb_group_id IN ?", ids).Count(&ug)
				s.DB.Unscoped().Model(&db.TableGroupRole{}).Where("kb_group_id IN ?", ids).Count(&gr)
				if g != 0 || ug != 0 || gr != 0 {
					t.Errorf("删除后残留 group=%d user_group=%d group_role=%d", g, ug, gr)
				}
			},
		},
		{
			name: "deleteRoleByUid",
			seed: func(t *testing.T, s *Services, n int) []string {
				ids := make([]string, 0, n)
				for i := range n {
					id := fmt.Sprintf("dr-%d", i)
					ids = append(ids, id)
					seedBatchRole(t, s, id, "kuboard")
				}
				return ids
			},
			call: func(t *testing.T, s *Services, ids []string) (int, string) {
				c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/role")
				s.deleteRoleByUid(context.Background(), c, &modelauth.RoleControllerDeleteRoleByUidReq{UID: ids})
				return errMsgCap(c)
			},
			check: func(t *testing.T, s *Services, ids []string) {
				var r int64
				s.DB.Unscoped().Model(&db.TableRole{}).Where("id IN ?", ids).Count(&r)
				if r != 0 {
					t.Errorf("删除后残留 role=%d", r)
				}
			},
		},
		{
			name: "deleteUserGroupByUid",
			seed: func(t *testing.T, s *Services, n int) []string {
				seedBatchGroup(t, s, "ug-g")
				ids := make([]string, 0, n)
				for i := range n {
					id := fmt.Sprintf("dug-%d", i)
					ids = append(ids, id)
					seedBatchUserGroup(t, s, id, fmt.Sprintf("ug-u-%d", i), "dao", fmt.Sprintf("ug-g-%d", i))
				}
				return ids
			},
			call: func(t *testing.T, s *Services, ids []string) (int, string) {
				c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/user-group")
				s.deleteUserGroupByUid(context.Background(), c, &modelauth.UserGroupControllerDeleteUserGroupByUidReq{UID: ids})
				return errMsgCap(c)
			},
			check: func(t *testing.T, s *Services, ids []string) {
				var n int64
				s.DB.Unscoped().Model(&db.TableUserGroup{}).Where("id IN ?", ids).Count(&n)
				if n != 0 {
					t.Errorf("删除后残留 user_group=%d", n)
				}
			},
		},
		{
			name: "deleteGroupRoleByUid",
			seed: func(t *testing.T, s *Services, n int) []string {
				ids := make([]string, 0, n)
				for i := range n {
					id := fmt.Sprintf("dgrb-%d", i)
					ids = append(ids, id)
					seedBatchGroupRole(t, s, id, fmt.Sprintf("dgrb-g-%d", i), "dgrb-r", "", "")
				}
				return ids
			},
			call: func(t *testing.T, s *Services, ids []string) (int, string) {
				c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/group-role")
				s.deleteGroupRoleByUid(context.Background(), c, &modelauth.GroupRoleControllerDeleteGroupRoleByUidReq{UID: ids})
				return errMsgCap(c)
			},
			check: func(t *testing.T, s *Services, ids []string) {
				var n int64
				s.DB.Unscoped().Model(&db.TableGroupRole{}).Where("id IN ?", ids).Count(&n)
				if n != 0 {
					t.Errorf("删除后残留 group_role=%d", n)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stmtOf := func(n int) int {
				s := newAuthBatchServices(t)
				ids := tc.seed(t, s, n)
				var code int
				var msg string
				stmts := countDBStatements(t, s.DB, func() {
					code, msg = tc.call(t, s, ids)
				})
				if code != http.StatusOK {
					t.Fatalf("删除 %d 条失败 code=%d msg=%s", n, code, msg)
				}
				tc.check(t, s, ids)
				return stmts
			}
			small := stmtOf(2)
			large := stmtOf(6)
			if small != large {
				t.Errorf("语句数随 UID 条数增长：2 条=%d、6 条=%d（应恒等）", small, large)
			}
			if large > 6 {
				t.Errorf("6 条 UID 的删除发出 %d 条 SQL，疑似仍有逐条往返", large)
			}
		})
	}
}

// TestDeleteBindingMissingRollsBack 钉住批量预检后缺失 UID 的哨兵错误与事务回滚。
func TestDeleteBindingMissingRollsBack(t *testing.T) {
	t.Run("user-group", func(t *testing.T) {
		s := newAuthBatchServices(t)
		seedBatchUserGroup(t, s, "ug-ok", "u1", "dao", "g1")
		seedBatchUserGroup(t, s, "ug-ok2", "u2", "dao", "g1")
		c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/user-group")
		s.deleteUserGroupByUid(context.Background(), c,
			&modelauth.UserGroupControllerDeleteUserGroupByUidReq{UID: []string{"ug-ok", "ug-missing"}})
		code, msg, _ := loginTestEnvelope(t, c)
		want := "Cannot invoke \"cn.kuboard.auth.entity.UserGroupEntity.getKbUserId()\" because \"ug\" is null"
		if code != http.StatusInternalServerError || msg != want {
			t.Errorf("响应 = (%d, %q), want (500, %q)", code, msg, want)
		}
		var alive int64
		s.DB.Unscoped().Model(&db.TableUserGroup{}).Where("id = ?", "ug-ok").Count(&alive)
		if alive != 1 {
			t.Errorf("缺失 UID 时事务应回滚，已存在绑定不得被删（alive=%d）", alive)
		}
	})
	t.Run("group-role", func(t *testing.T) {
		s := newAuthBatchServices(t)
		seedBatchGroupRole(t, s, "gr-ok", "g1", "r1", "", "")
		c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/group-role")
		s.deleteGroupRoleByUid(context.Background(), c,
			&modelauth.GroupRoleControllerDeleteGroupRoleByUidReq{UID: []string{"gr-missing", "gr-ok"}})
		code, msg, _ := loginTestEnvelope(t, c)
		want := "Cannot invoke \"cn.kuboard.auth.entity.GroupRoleEntity.getKbGroupId()\" because \"gr\" is null"
		if code != http.StatusInternalServerError || msg != want {
			t.Errorf("响应 = (%d, %q), want (500, %q)", code, msg, want)
		}
		var alive int64
		s.DB.Unscoped().Model(&db.TableGroupRole{}).Where("id = ?", "gr-ok").Count(&alive)
		if alive != 1 {
			t.Errorf("缺失 UID 时事务应回滚，已存在绑定不得被删（alive=%d）", alive)
		}
	})
}

// TestDeleteUserKeySecretBatchLookup 钉住密钥删除的预检查询数恒定、缺失/越权顺序。
func TestDeleteUserKeySecretBatchLookup(t *testing.T) {
	s := newAuthBatchServices(t)
	for i := range 5 {
		ks := db.TableUserKeySecret{ID: fmt.Sprintf("ks-%d", i), KBUserID: "owner",
			UserSource: "dao", Secret: "s", Status: UserStatusEnabled}
		if err := s.DB.Create(&ks).Error; err != nil {
			t.Fatalf("造密钥失败: %v", err)
		}
	}
	ctx := auth.WithUser(context.Background(), &auth.User{ID: "owner"})
	call := func(ids []string) (*app.RequestContext, int) {
		c := newFixCtx(http.MethodDelete, "/api/login.kuboard.cn/v4/user-key-secret")
		stmts := countDBStatements(t, s.DB, func() {
			s.deleteUserKeySecretByUid(ctx, c, &modellogin.UserKeySecretControllerDeleteUserKeySecretByUidReq{UID: ids})
		})
		return c, stmts
	}
	c, twoStmts := call([]string{"ks-0", "ks-1"})
	if code, _, _ := loginTestEnvelope(t, c); code != http.StatusOK {
		t.Fatalf("删除 2 条密钥失败 code=%d", code)
	}
	c, fiveStmts := call([]string{"ks-2", "ks-3", "ks-4"})
	if code, _, _ := loginTestEnvelope(t, c); code != http.StatusOK {
		t.Fatalf("删除 3 条密钥失败 code=%d", code)
	}
	if twoStmts != fiveStmts {
		t.Errorf("语句数随 UID 条数增长：2 条=%d、3 条=%d", twoStmts, fiveStmts)
	}
	var remain int64
	s.DB.Model(&db.TableUserKeySecret{}).Count(&remain)
	if remain != 0 {
		t.Errorf("删除后残留 %d 条密钥", remain)
	}
}

func authCtxWithUser(id string) context.Context {
	return auth.WithUser(context.Background(), &auth.User{ID: id})
}

// TestCreateUserGroupBatchLookups 钉住 createUserGroup 的预取查询数、解析结果
// 与失败路径语义（首个失败项 400、先前已写入的绑定保留）。
func TestCreateUserGroupBatchLookups(t *testing.T) {
	body := func(n int) string {
		// 每条都覆盖 dao / webhook / oidc 三种来源，使预取查询数恒定。
		items := make([]string, 0, n)
		for i := range n {
			var item string
			switch i % 3 {
			case 0:
				item = fmt.Sprintf(`{"userSource":"dao","userId":"u-dao-%d","groupId":"g-%d","expiryDate":"2030-01-01T00:00:00.000Z"}`, i/3, i/3)
			case 1:
				item = fmt.Sprintf(`{"userSource":"webhook","userId":"wh-name-%d","groupId":"g-%d","expiryDate":"2030-01-01T00:00:00.000Z"}`, i/3, i/3)
			default:
				item = fmt.Sprintf(`{"userSource":"oidc","userId":"o%d@example.com","groupId":"g-%d","expiryDate":"2030-01-01T00:00:00.000Z"}`, i/3, i/3)
			}
			items = append(items, item)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	// 预取 + 插入的语句数 = 4（dao/webhook/oidc/group 各 1）+ n 条 Create
	// （逐项 create 保留「前面已写入的绑定在后续项失败时保留」语义）。
	const wantPrefetch = 4
	run := func(t *testing.T, n int) *Services {
		t.Helper()
		s := newAuthBatchServices(t)
		for i := range n {
			switch i % 3 {
			case 0:
				seedBatchUser(t, s, fmt.Sprintf("u-dao-%d", i/3), fmt.Sprintf("daon-%d", i/3), "dao", "")
			case 1:
				seedBatchUser(t, s, fmt.Sprintf("u-wh-%d", i/3), fmt.Sprintf("wh-name-%d", i/3), "webhook", "")
			default:
				seedBatchUser(t, s, fmt.Sprintf("u-oi-%d", i/3), fmt.Sprintf("oin-%d", i/3), "oidc", fmt.Sprintf("o%d@example.com", i/3))
			}
		}
		for k := range (n + 2) / 3 {
			seedBatchGroup(t, s, fmt.Sprintf("g-%d", k))
		}
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
		fixJSONBody(c, body(n))
		stmts := countDBStatements(t, s.DB, func() {
			s.createUserGroup(authCtxWithUser("admin"), c, &modelauth.UserGroupControllerCreateUserGroupReq{})
		})
		code, msg, _ := loginTestEnvelope(t, c)
		if code != http.StatusOK {
			t.Fatalf("createUserGroup(%d) 失败 code=%d msg=%s", n, code, msg)
		}
		if got := envelopeDataAny(t, c); got != float64(n) {
			t.Errorf("返回写入条数 = %v, want %d", got, n)
		}
		if stmts != wantPrefetch+n {
			t.Errorf("n=%d 语句数 = %d, want %d（4 条预取 + %d 条 INSERT）", n, stmts, wantPrefetch+n, n)
		}
		var cnt int64
		s.DB.Model(&db.TableUserGroup{}).Count(&cnt)
		if cnt != int64(n) {
			t.Errorf("落库绑定数 = %d, want %d", cnt, n)
		}
		return s
	}
	s3 := run(t, 3)
	run(t, 6)
	// 解析结果：webhook 按 username 命中后落的是用户真实 ID；oidc 按 email 命中。
	var whRow db.TableUserGroup
	if err := s3.DB.Where("kb_group_id = ? AND kb_user_source = ?", "g-0", "webhook").First(&whRow).Error; err != nil {
		t.Fatalf("查 webhook 绑定失败: %v", err)
	}
	if whRow.KBUserID != "u-wh-0" {
		t.Errorf("webhook 绑定落库 kb_user_id = %q, want u-wh-0（按 username 解析到真实 ID）", whRow.KBUserID)
	}
	var oiRow db.TableUserGroup
	if err := s3.DB.Where("kb_group_id = ? AND kb_user_source = ?", "g-0", "oidc").First(&oiRow).Error; err != nil {
		t.Fatalf("查 oidc 绑定失败: %v", err)
	}
	if oiRow.KBUserID != "u-oi-0" {
		t.Errorf("oidc 绑定落库 kb_user_id = %q, want u-oi-0（按 email 解析到真实 ID）", oiRow.KBUserID)
	}

	t.Run("后续项失败时先前绑定保留", func(t *testing.T) {
		s := newAuthBatchServices(t)
		seedBatchUser(t, s, "u-ok", "okn", "dao", "")
		seedBatchGroup(t, s, "g-ok")
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
		fixJSONBody(c, `[
			{"userSource":"dao","userId":"u-ok","groupId":"g-ok","expiryDate":"2030-01-01T00:00:00.000Z"},
			{"userSource":"dao","userId":"u-missing","groupId":"g-ok","expiryDate":"2030-01-01T00:00:00.000Z"}
		]`)
		s.createUserGroup(authCtxWithUser("admin"), c, &modelauth.UserGroupControllerCreateUserGroupReq{})
		code, msg, _ := loginTestEnvelope(t, c)
		if code != http.StatusBadRequest || msg != "用户【u-missing】未找到" {
			t.Errorf("响应 = (%d, %q), want (400, 用户【u-missing】未找到)", code, msg)
		}
		var cnt int64
		s.DB.Model(&db.TableUserGroup{}).Count(&cnt)
		if cnt != 1 {
			t.Errorf("先前成功项的绑定应保留，落库数 = %d, want 1", cnt)
		}
	})
	t.Run("缺用户组文案", func(t *testing.T) {
		s := newAuthBatchServices(t)
		seedBatchUser(t, s, "u-ok", "okn", "dao", "")
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
		fixJSONBody(c, `[{"userSource":"dao","userId":"u-ok","groupId":"g-missing","expiryDate":"2030-01-01T00:00:00.000Z"}]`)
		s.createUserGroup(authCtxWithUser("admin"), c, &modelauth.UserGroupControllerCreateUserGroupReq{})
		code, msg, _ := loginTestEnvelope(t, c)
		if code != http.StatusBadRequest || msg != "用户组【g-missing】未找到" {
			t.Errorf("响应 = (%d, %q), want (400, 用户组【g-missing】未找到)", code, msg)
		}
	})
	t.Run("空来源元素仍 500 NPE 文案", func(t *testing.T) {
		s := newAuthBatchServices(t)
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/user-group")
		fixJSONBody(c, "[null]")
		s.createUserGroup(authCtxWithUser("admin"), c, &modelauth.UserGroupControllerCreateUserGroupReq{})
		code, msg, _ := loginTestEnvelope(t, c)
		want := "Cannot invoke \"cn.kuboard.auth.model.KuboardUserGroupCreate.getUserSource()\" because \"create\" is null"
		if code != http.StatusInternalServerError || msg != want {
			t.Errorf("响应 = (%d, %q), want (500, %q)", code, msg, want)
		}
	})
}

// TestCreateGroupRoleBatchLookups 钉住 createGroupRole 的预取 + 批量驱逐语句数、
// 作用域校验与失败路径语义。
func TestCreateGroupRoleBatchLookups(t *testing.T) {
	body := func(n int) string {
		items := make([]string, 0, n)
		for i := range n {
			items = append(items, fmt.Sprintf(
				`{"roleId":"r-%d","groupId":"g-%d","scopeCluster":"","scopeNamespace":""}`, i, i))
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	run := func(t *testing.T, n int) *Services {
		t.Helper()
		s := newAuthBatchServices(t)
		for i := range n {
			seedBatchRole(t, s, fmt.Sprintf("r-%d", i), "kuboard")
			seedBatchGroup(t, s, fmt.Sprintf("g-%d", i))
			seedBatchUserGroup(t, s, fmt.Sprintf("ug-%d", i), fmt.Sprintf("u-%d", i), "dao", fmt.Sprintf("g-%d", i))
		}
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/group-role")
		fixJSONBody(c, body(n))
		stmts := countDBStatements(t, s.DB, func() {
			s.createGroupRole(authCtxWithUser("admin"), c, &modelauth.GroupRoleControllerCreateGroupRoleReq{})
		})
		code, msg, _ := loginTestEnvelope(t, c)
		if code != http.StatusOK {
			t.Fatalf("createGroupRole(%d) 失败 code=%d msg=%s", n, code, msg)
		}
		if got := envelopeDataAny(t, c); got != float64(n) {
			t.Errorf("返回写入条数 = %v, want %d", got, n)
		}
		// 2 条预取（roles / groups）+ n 条 INSERT + 1 条批量受影响组查询（defer）。
		if stmts != n+3 {
			t.Errorf("n=%d 语句数 = %d, want %d（2 预取 + %d INSERT + 1 驱逐收集）", n, stmts, n+3, n)
		}
		var cnt int64
		s.DB.Model(&db.TableGroupRole{}).Count(&cnt)
		if cnt != int64(n) {
			t.Errorf("落库绑定数 = %d, want %d", cnt, n)
		}
		return s
	}
	run(t, 2)
	run(t, 5)

	t.Run("namespace 缺 scopeNamespace 文案", func(t *testing.T) {
		s := newAuthBatchServices(t)
		seedBatchRole(t, s, "r-ns", "namespace")
		seedBatchGroup(t, s, "g-1")
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/group-role")
		fixJSONBody(c, `[{"roleId":"r-ns","groupId":"g-1","scopeCluster":"c1","scopeNamespace":""}]`)
		s.createGroupRole(authCtxWithUser("admin"), c, &modelauth.GroupRoleControllerCreateGroupRoleReq{})
		code, msg, _ := loginTestEnvelope(t, c)
		want := "角色【r-ns】为 namespace 类型，创建角色-用户组绑定时必须指定 scopeNamespace 参数"
		if code != http.StatusBadRequest || msg != want {
			t.Errorf("响应 = (%d, %q), want (400, %q)", code, msg, want)
		}
	})
	t.Run("后续项角色缺失时先前绑定保留", func(t *testing.T) {
		s := newAuthBatchServices(t)
		seedBatchRole(t, s, "r-ok", "kuboard")
		seedBatchGroup(t, s, "g-1")
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/group-role")
		fixJSONBody(c, `[
			{"roleId":"r-ok","groupId":"g-1","scopeCluster":"","scopeNamespace":""},
			{"roleId":"r-missing","groupId":"g-1","scopeCluster":"","scopeNamespace":""}
		]`)
		s.createGroupRole(authCtxWithUser("admin"), c, &modelauth.GroupRoleControllerCreateGroupRoleReq{})
		code, msg, _ := loginTestEnvelope(t, c)
		if code != http.StatusBadRequest || msg != "角色【r-missing】未找到" {
			t.Errorf("响应 = (%d, %q), want (400, 角色【r-missing】未找到)", code, msg)
		}
		var cnt int64
		s.DB.Model(&db.TableGroupRole{}).Count(&cnt)
		if cnt != 1 {
			t.Errorf("先前成功项的绑定应保留，落库数 = %d, want 1", cnt)
		}
	})
	t.Run("失败路径仍驱逐已写入绑定对应的权限缓存", func(t *testing.T) {
		t.Cleanup(auth.EvictAllAuthority)
		s := newAuthBatchServices(t)
		seedBatchGroup(t, s, "g-cache")
		// r-base 不含 delete；r-new 授予 delete ⇒ 新绑定写入后重算应出现 delete。
		base := db.TableRole{ID: "r-base", Name: "r-base", Description: "d", ScopeType: "kuboard",
			Rules: `{"rules":[{"apiGroup":"","resource":"configmaps","verbs":["list"]}]}`}
		fresh := db.TableRole{ID: "r-new", Name: "r-new", Description: "d", ScopeType: "kuboard",
			Rules: `{"rules":[{"apiGroup":"*","resource":"*","verbs":["delete"]}]}`}
		for i := range []db.TableRole{base, fresh} {
			role := []db.TableRole{base, fresh}[i]
			if err := s.DB.Create(&role).Error; err != nil {
				t.Fatalf("造角色失败: %v", err)
			}
		}
		seedBatchUserGroup(t, s, "ug-cache", "u-cache", "dao", "g-cache")
		seedBatchGroupRole(t, s, "gr-base", "g-cache", "r-base", "", "")
		// 先装填 u-cache 的权限缓存（此刻无 delete）。
		a0, err := auth.GetAuthority(s.DB, auth.SourceDAO, "u-cache")
		if err != nil {
			t.Fatalf("装配权限失败: %v", err)
		}
		if a0 != nil && a0.Kubuddy["*->*"]["delete"] {
			t.Fatal("初始不应有 delete 权限")
		}
		// 第一项合法（写入 g-cache×r-new），第二项角色缺失 ⇒ 400 返回；
		// 返回前的 defer 驱逐必须已执行 ⇒ 重算后能看到新授予的 delete。
		c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/group-role")
		fixJSONBody(c, `[
			{"roleId":"r-new","groupId":"g-cache","scopeCluster":"","scopeNamespace":""},
			{"roleId":"r-gone","groupId":"g-cache","scopeCluster":"","scopeNamespace":""}
		]`)
		s.createGroupRole(authCtxWithUser("admin"), c, &modelauth.GroupRoleControllerCreateGroupRoleReq{})
		code, msg, _ := loginTestEnvelope(t, c)
		if code != http.StatusBadRequest || msg != "角色【r-gone】未找到" {
			t.Errorf("响应 = (%d, %q), want (400, 角色【r-gone】未找到)", code, msg)
		}
		a1, err := auth.GetAuthority(s.DB, auth.SourceDAO, "u-cache")
		if err != nil {
			t.Fatalf("重算权限失败: %v", err)
		}
		if a1 == nil || !a1.Kubuddy["*->*"]["delete"] {
			t.Error("失败返回前应已驱逐权限缓存（defer flush）：重算后应看到新绑定授予的 delete 权限")
		}
	})
}

// TestPlanRecoverOneBatchesStepUpdates 钉住恢复时残留步骤只发一条 UPDATE。
func TestPlanRecoverOneBatchesStepUpdates(t *testing.T) {
	s := newPlanCASServices(t)
	future := time.Now().Add(20 * time.Minute)
	stuck := time.Now().Add(-11 * time.Minute)
	p := &db.TableMCPChangePlan{
		ID: "p_batch", UserID: "u1", Description: "stuck", Status: "APPLYING",
		CreateTime: time.Now().Add(-60 * time.Minute), ApplyStartedAt: &stuck, ExpiresAt: &future,
	}
	if err := s.DB.Create(p).Error; err != nil {
		t.Fatalf("造计划失败: %v", err)
	}
	const n = 5
	for i := range n {
		status := "PENDING"
		if i%2 == 1 {
			status = "DRY_RUN_OK"
		}
		seedPlanStep(t, s, fmt.Sprintf("stb_%d", i), "p_batch", "list_clusters", status, i+1)
	}
	seedPlanStep(t, s, "stb_done", "p_batch", "list_clusters", "APPLIED", n+1)

	var stepUpdates int
	var mu sync.Mutex
	cb := s.DB.Callback()
	if err := cb.Update().After("gorm:update").Register("test:batch:planstep", func(d *gorm.DB) {
		if d.Statement != nil && d.Statement.Table == "kb_mcp_change_plan_step" {
			mu.Lock()
			stepUpdates++
			mu.Unlock()
		}
	}); err != nil {
		t.Fatalf("注册回调失败: %v", err)
	}
	defer func() { _ = cb.Update().Remove("test:batch:planstep") }()

	if err := s.planRecoverOne(p); err != nil {
		t.Fatalf("planRecoverOne 返回错误: %v", err)
	}
	if stepUpdates != 1 {
		t.Errorf("残留 %d 个步骤发出 %d 条 UPDATE, want 1", n, stepUpdates)
	}
	got := reloadPlan(t, s, "p_batch")
	if got.Status != "PARTIAL_APPLIED" {
		t.Errorf("终态 = %s, want PARTIAL_APPLIED", got.Status)
	}
	for i := range n {
		if st := reloadStep(t, s, fmt.Sprintf("stb_%d", i)); st.Status != "SKIPPED" {
			t.Errorf("残留步骤 stb_%d = %s, want SKIPPED", i, st.Status)
		}
	}
	if st := reloadStep(t, s, "stb_done"); st.Status != "APPLIED" {
		t.Errorf("终态步骤被改写: stb_done = %s, want APPLIED", st.Status)
	}
}
