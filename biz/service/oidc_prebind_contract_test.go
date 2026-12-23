package service

// OIDC 预绑定 + 首次登录合并的**契约钉测**。
//
// 上游真相源：
//   - cn/kuboard/auth/oidc/OidcUserPrebindService.java（prebind / normalizeEmail /
//     backfillFullName；email 冲突抛 409 USER_EMAIL_EXISTS）；
//   - cn/kuboard/auth/oidc/OidcUserProvisioningService.java（ensureUser /
//     pickEmailMergeTarget / backfill / isProtectedAccount）。
//
// 本组用例钉住的是**复刻端曾经缺失、上游有的**行为：
//   1. 服务层 email 正则（域名必须含点）先于 OIDC 策略判断；
//   2. 预绑定占位行 username = NULL（不是拿 email 当 username）；
//   3. 同 email 被非 oidc 来源占用 ⇒ 409 USER_EMAIL_EXISTS；
//   4. 幂等命中 oidc 占位行 ⇒ 回填 fullName；
//   5. 首次 OIDC 登录按 email 合并到占位行 ⇒ uid 不变（用户组绑定无缝生效）。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// prebindBody 造 prebind 的 JSON 请求体（用 json.Marshal 避开转义地狱）。
func prebindBody(email, fullName string) string {
	b, _ := json.Marshal(map[string]any{"email": email, "fullName": fullName})
	return string(b)
}

// prebindInvoke 直接调 prebind 处理器（body 走 Hertz 请求体）。
func prebindInvoke(s *Services, c *app.RequestContext, email, fullName string) {
	s.prebindOidcUser(context.Background(), c, &auth.UserControllerPrebindOidcUserReq{
		Email: email, FullName: fullName,
	})
}

// TestPrebindEmailDomainWithoutDotIsInvalid 钉住上游 normalizeEmail 的服务层正则：
// "a@b" 过了 Spring/HV 的 @Email（实测原版 400 是 "EMAIL_INVALID: email 格式不正确"
// 而不是 OIDC_NOT_ENABLED）⇒ 复刻端不得落到 OIDC 策略判断。
func TestPrebindEmailDomainWithoutDotIsInvalid(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, prebindBody("a@b", ""))
	prebindInvoke(s, c, "a@b", "")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusBadRequest {
		t.Fatalf("应 400，实际 %d（msg=%s）", code, msg)
	}
	if !strings.Contains(msg, "EMAIL_INVALID") {
		t.Errorf("应报 EMAIL_INVALID，实际：%s", msg)
	}
}

// TestPrebindPlaceholderUsernameIsNull 钉住占位行 username = NULL。
//
// 上游语义（KuboardOidcPrebindRequest 的 Schema 描述）：「提前创建占位行
// （source='oidc', username=NULL, status='enabled'）」⇒ 拿 email 当 username 会让
// OidcUserProvisioningService.pickEmailMergeTarget 匹配不上（它只认 username 为空的
// 占位行）⇒ 预绑定承诺的「用户组绑定无缝生效」落空。
func TestPrebindPlaceholderUsernameIsNull(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	email := "placeholder@example.com"
	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, prebindBody(email, ""))
	prebindInvoke(s, c, email, "")

	if code, msg, _ := loginTestEnvelope(t, c); code != http.StatusOK {
		t.Fatalf("prebind 失败 code=%d msg=%s", code, msg)
	}
	var row db.TableUser
	if err := s.DB.Where("email = ? AND source = ?", email, authSourceOIDC).First(&row).Error; err != nil {
		t.Fatalf("查占位行失败: %v", err)
	}
	if row.Username != nil {
		t.Errorf("占位行 username 应为 NULL，实际 %q", *row.Username)
	}
	if row.Status != authStatusEnabled {
		t.Errorf("占位行 status 应为 enabled，实际 %q", row.Status)
	}
}

// TestPrebindConflictWithNonOidcUser 钉住 409 USER_EMAIL_EXISTS。
//
// 上游：同 email 已有**非 oidc 来源**的行 ⇒ 409 CONFLICT + 消息里带 source 与 uid
// （原版前端 PrebindOidcUserDialog 正是从这条消息里正则解析 uid= / source=）。
func TestPrebindConflictWithNonOidcUser(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	email := "taken@example.com"
	name := "dao-user"
	if err := s.DB.Create(&db.TableUser{
		ID: "u-dao-001", Username: &name, Email: &email,
		Source: UserSourceDAO, Status: UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("造 dao 行失败: %v", err)
	}

	c := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c, prebindBody(email, ""))
	prebindInvoke(s, c, email, "")

	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusConflict {
		t.Fatalf("应 409，实际 %d（msg=%s）", code, msg)
	}
	if !strings.Contains(msg, "USER_EMAIL_EXISTS") {
		t.Errorf("应含 USER_EMAIL_EXISTS，实际：%s", msg)
	}
	// 原版前端正则要能从消息里解析出 uid= 与 source=。
	if !strings.Contains(msg, "uid=u-dao-001") {
		t.Errorf("消息应带被占用行的 uid，实际：%s", msg)
	}
	if !strings.Contains(msg, "source=dao") {
		t.Errorf("消息应带占用者的 source，实际：%s", msg)
	}
}

// TestPrebindIdempotentBackfillsFullName 钉住幂等命中时的 fullName 回填。
//
// 上游 prebind：同 email 的 oidc 行已存在 ⇒ backfillFullName（fullName 非空且
// 与现值不同才写）⇒ 复用同一行，不新建。
func TestPrebindIdempotentBackfillsFullName(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	email := "reuse@example.com"

	c1 := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c1, prebindBody(email, "原名"))
	prebindInvoke(s, c1, email, "原名")
	if code, msg, _ := loginTestEnvelope(t, c1); code != http.StatusOK {
		t.Fatalf("首次 prebind 失败 code=%d msg=%s", code, msg)
	}

	c2 := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	fixJSONBody(c2, prebindBody(email, "新名"))
	prebindInvoke(s, c2, email, "新名")
	if code, msg, _ := loginTestEnvelope(t, c2); code != http.StatusOK {
		t.Fatalf("二次 prebind 失败 code=%d msg=%s", code, msg)
	}

	var rows []db.TableUser
	if err := s.DB.Where("email = ? AND source = ?", email, authSourceOIDC).Find(&rows).Error; err != nil {
		t.Fatalf("查行失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("幂等命中应只有 1 行，实际 %d 行", len(rows))
	}
	if rows[0].FullName == nil || *rows[0].FullName != "新名" {
		t.Errorf("fullName 应回填为「新名」，实际 %v", rows[0].FullName)
	}
}

// TestOidcPickEmailMergeTargetPriority 钉住 pickEmailMergeTarget 的优先级（安全收紧版）。
//
//  1. oidc + username 为空（占位行）优先
//  2. oidc + username == preferred_username
//  3. 任意 oidc 行
//  4. 非 oidc 本地账号（source=dao）不参与 email 合并（防账号接管）
//  5. 全是受保护系统账号 ⇒ nil
func TestOidcPickEmailMergeTargetPriority(t *testing.T) {
	strPtr := func(v string) *string { return &v }
	protected := db.TableUser{ID: "000000abc", Username: strPtr("root"), Source: "oidc"}
	other := db.TableUser{ID: "u-x", Username: strPtr("x"), Source: "oidc"}
	same := db.TableUser{ID: "u-same", Username: strPtr("bob"), Source: "oidc"}
	placeholder := db.TableUser{ID: "u-ph", Username: nil, Source: "oidc"}

	// ① 占位行优先于同名行（即使同名行排在前面）。
	got := oidcPickEmailMergeTarget([]db.TableUser{same, placeholder, other}, "bob")
	if got == nil || got.ID != "u-ph" {
		t.Errorf("应优先选占位行 u-ph，实际 %v", got)
	}
	// ② 没有占位行时选同名行。
	got = oidcPickEmailMergeTarget([]db.TableUser{other, same}, "bob")
	if got == nil || got.ID != "u-same" {
		t.Errorf("应选同名行 u-same，实际 %v", got)
	}
	// ③ 都不是 ⇒ 选任意 oidc 行。
	got = oidcPickEmailMergeTarget([]db.TableUser{other, protected}, "bob")
	if got == nil || got.ID != "u-x" {
		t.Errorf("应选 oidc 行 u-x，实际 %v", got)
	}
	// ④ 非 oidc 的本地账号（source=dao）不得被 email 合并（防 IdP 身份接管本地账号）。
	dao := db.TableUser{ID: "u-dao", Username: strPtr("d"), Source: "dao"}
	got = oidcPickEmailMergeTarget([]db.TableUser{dao}, "bob")
	if got != nil {
		t.Errorf("非 oidc 本地账号不应被合并，实际选了 %s", got.ID)
	}
	// ⑤ 全是受保护账号 ⇒ nil。
	got = oidcPickEmailMergeTarget([]db.TableUser{protected}, "bob")
	if got != nil {
		t.Errorf("受保护账号不应被合并，实际 %v", got.ID)
	}
}

// TestOidcEnsureUserMergesPlaceholderByEmail 钉住「首次 OIDC 登录合并到预绑定占位行」。
//
// 这是预绑定功能的**全部价值所在**：uid 不变 ⇒ 已绑定的 kb_u_user_group 关系无缝生效。
// 缺合并分支 ⇒ 首次登录新建另一行，用户组绑定落空。
func TestOidcEnsureUserMergesPlaceholderByEmail(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	email := "merged@example.com"

	// admin 预建占位行（username 为空）。
	ph := db.TableUser{ID: "u-ph-001", Email: &email, Source: authSourceOIDC, Status: authStatusEnabled}
	if err := s.DB.Create(&ph).Error; err != nil {
		t.Fatalf("造占位行失败: %v", err)
	}

	user, err := s.oidcEnsureUser(&oidcClaims{
		Subject:  "sub-1",
		Username: "alice",
		Email:    email,
		FullName: "Alice",
	})
	if err != nil {
		t.Fatalf("oidcEnsureUser 失败: %v", err)
	}
	if user.ID != "u-ph-001" {
		t.Errorf("应合并到占位行 u-ph-001，实际 %s", user.ID)
	}
	if user.Username == nil || *user.Username != "alice" {
		t.Errorf("合并后应回填 username=alice，实际 %v", user.Username)
	}
	if user.FullName == nil || *user.FullName != "Alice" {
		t.Errorf("合并后应回填 full_name=Alice，实际 %v", user.FullName)
	}

	var count int64
	if err := s.DB.Model(&db.TableUser{}).Where("source = ?", authSourceOIDC).Count(&count).Error; err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	if count != 1 {
		t.Errorf("合并后应只有 1 行 oidc 用户，实际 %d 行", count)
	}
}

// TestOidcEnsureUserCreatesWhenNoPlaceholder 钉住没有占位行时按 username 建行
// （上游 ensureUser 的第 2/3 分支），且 email 落库为**归一化后**的小写形态。
func TestOidcEnsureUserCreatesWhenNoPlaceholder(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	user, err := s.oidcEnsureUser(&oidcClaims{
		Subject:  "sub-2",
		Username: "bob",
		Email:    "  Bob@Example.COM ",
		FullName: "Bob",
	})
	if err != nil {
		t.Fatalf("oidcEnsureUser 失败: %v", err)
	}
	if user.Email == nil || *user.Email != "bob@example.com" {
		t.Errorf("email 应归一化为小写，实际 %v", user.Email)
	}
	if user.Username == nil || *user.Username != "bob" {
		t.Errorf("username 应为 bob，实际 %v", user.Username)
	}
}
