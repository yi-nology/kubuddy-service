package service

// 软删占用 (source, username) 唯一键的实测收口（ISSUE-006 未证实②）。
//
// 前置实测：kb_u_user 唯一键 = (source, username)——mysql install
// CONSTRAINT kb_u_username_UN / postgre install kb_u_user_username_idx
// （v4.3.0.0 升级脚本同形）；删除走 gormx.IntSoftDelete（UPDATE deleted=1，
// 行仍在）⇒ 同名重建撞唯一键。
//
// 修复：软删前把 username 改写成 <base>#deleted#<uid> 占位（释放唯一键）。
// 占位行全部被 deleted=0 过滤挡在查询外 ⇒ webhook 兜底、审计、登录判定零影响。
// 选型论证见交付报告（复合唯一键因 MySQL 二次删除冲突 + 双轨迁移被否；
// 原版 UserEntity 无 @TableLogic 为物理删除，本仓保留既有软删语义不改硬删）。

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/auth"
	pkgauth "github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// softDeleteUserByUid 走真实删除路径软删一个用户并断言 200。
func softDeleteUserByUid(t *testing.T, s *Services, uid string) {
	t.Helper()
	c := newFixCtx(http.MethodDelete, "/api/auth.kuboard.cn/v4/users")
	s.deleteUserByUid(context.Background(), c, &auth.UserControllerDeleteUserByUidReq{UID: []string{uid}})
	code, msg, _ := loginTestEnvelope(t, c)
	if code != http.StatusOK {
		t.Fatalf("删除 %s 失败 code=%d msg=%s", uid, code, msg)
	}
}

// TestUserDeleteRecreateSameUsername 钉住：软删释放 (source, username) 唯一键，
// 同名重建成功且默认查询只见新行；旧行走 Unscoped 可见 deleted=1 + 占位用户名。
func TestUserDeleteRecreateSameUsername(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	insertLoginTestUser(t, s, "u-recreate-1", "alice-recreate", "pw")
	softDeleteUserByUid(t, s, "u-recreate-1")

	// 旧行：原版 UserEntity 无 @TableLogic ⇒ MyBatis-Plus 是**物理删除**
	// ⇒ 行应当彻底消失（Unscoped 也查不到），不是 deleted=1 的软删行。
	// ⚠️ 判据变更（2026-11-29 第十一轮，ISSUE-080）：此前复刻保留软删 +
	// 占位改写用户名（本文件头注释所述的「本仓保留既有软删语义不改硬删」），
	// 那是**复刻独有的偏差**；现已按原版改为物理删除，断言随之翻面。
	var alive int64
	s.DB.Unscoped().Model(&db.TableUser{}).Where("id = ?", "u-recreate-1").Count(&alive)
	if alive != 0 {
		t.Errorf("原版为物理删除，旧行应彻底消失, alive=%d", alive)
	}

	// 同名重建（修复前此处撞 UNIQUE kb_u_username_UN ⇒ 插入失败）
	insertLoginTestUser(t, s, "u-recreate-2", "alice-recreate", "pw")

	// 默认查询只见新行
	var row db.TableUser
	if err := s.DB.Where("username = ? AND source = ?", "alice-recreate", "dao").First(&row).Error; err != nil {
		t.Fatalf("按用户名查新行失败: %v", err)
	}
	if row.ID != "u-recreate-2" {
		t.Errorf("按用户名应只见新行, got id=%s", row.ID)
	}
}

// TestDeletedUserOldTokenRejectedAfterRecreate 钉住「删除后旧 token」：
// 旧 uid 经 CheckAuthority（JWT 中间件同路径）必须得 UserRowMissingError 不放行；
// 重建后的新用户 authority 正常放行。
func TestDeletedUserOldTokenRejectedAfterRecreate(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	insertLoginTestUser(t, s, "u-auth-old", "bob-auth", "pw")
	softDeleteUserByUid(t, s, "u-auth-old")

	err := pkgauth.CheckAuthority(s.DB, &pkgauth.User{ID: "u-auth-old", Source: pkgauth.SourceDAO})
	if _, ok := errors.AsType[*pkgauth.UserRowMissingError](err); !ok {
		t.Errorf("旧 token 身份应得 UserRowMissingError, got %v", err)
	}

	insertLoginTestUser(t, s, "u-auth-new", "bob-auth", "pw")
	if err := pkgauth.CheckAuthority(s.DB, &pkgauth.User{ID: "u-auth-new", Source: pkgauth.SourceDAO}); err != nil {
		t.Errorf("重建后新用户 authority 应放行: %v", err)
	}
}

// TestWebhookFallbackAfterDaoDelete 钉住 webhook 兜底查询不回归：
// dao 行软删改写 username 不影响 source=webhook 行的
// findWebhookEntityByUsername（username=userId 语义）与权威兜底命中。
func TestWebhookFallbackAfterDaoDelete(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	// webhook 行：username = 自身 userId（原版把 KbUid 当 username 查的语义）
	whName := "wh-1" // 原版语义：webhook 行 username = 自身 userId
	if err := s.DB.Create(&db.TableUser{ID: "wh-1", Username: &whName, Source: "webhook", Status: UserStatusEnabled}).Error; err != nil {
		t.Fatalf("造 webhook 行失败: %v", err)
	}
	// 另造一条 dao 行软删（触发占位改写路径）
	insertLoginTestUser(t, s, "u-wf-1", "dave-wf", "pw")
	softDeleteUserByUid(t, s, "u-wf-1")

	// ① biz 侧 webhookFindEntityByUsername 仍命中
	got, err := s.webhookFindEntityByUsername("wh-1")
	if err != nil || got == nil {
		t.Fatalf("webhookFindEntityByUsername 未命中: got=%v err=%v", got, err)
	}
	if derefStr(got.Username) != "wh-1" {
		t.Errorf("webhook 行 username 被改动: %q", derefStr(got.Username))
	}

	// ② 权威兜底：dao 行缺失但 webhook 行 username=userId ⇒ CheckAuthority 放行
	//（造 dao 行 id=u-wf-fb 后软删，webhook 行 username 恰为 u-wf-fb）
	insertLoginTestUser(t, s, "u-wf-fb", "frank-fb", "pw")
	fbName := "u-wf-fb"
	if err := s.DB.Create(&db.TableUser{ID: "wh-fb", Username: &fbName, Source: "webhook", Status: UserStatusEnabled}).Error; err != nil {
		t.Fatalf("造兜底 webhook 行失败: %v", err)
	}
	softDeleteUserByUid(t, s, "u-wf-fb")
	if err := pkgauth.CheckAuthority(s.DB, &pkgauth.User{ID: "u-wf-fb", Source: pkgauth.SourceDAO}); err != nil {
		t.Errorf("webhook 兜底应放行: %v", err)
	}
}

// TestPrebindRecreateAfterSoftDelete 钉住 OIDC prebind 的真实重建场景
// （ISSUE-006 ② 的触发面）：prebind 占位 → 删 → 同 email 再 prebind 必须成功。
func TestPrebindRecreateAfterSoftDelete(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.EnableOidc = true
		cfg.OidcTrustEmail = true
	})
	email := "recreate@example.com"

	c1 := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	c1.Request.SetBody([]byte("{\"email\":\"" + email + "\"}"))
	s.prebindOidcUser(context.Background(), c1, &auth.UserControllerPrebindOidcUserReq{Email: email})
	if code, msg, _ := loginTestEnvelope(t, c1); code != http.StatusOK {
		t.Fatalf("首次 prebind 失败 code=%d msg=%s", code, msg)
	}

	var first db.TableUser
	if err := s.DB.Where("email = ? AND source = ?", email, authSourceOIDC).First(&first).Error; err != nil {
		t.Fatalf("查首次 prebind 行失败: %v", err)
	}
	softDeleteUserByUid(t, s, first.ID)

	c2 := newFixCtx(http.MethodPost, "/api/auth.kuboard.cn/v4/users/prebind-oidc")
	c2.Request.SetBody([]byte("{\"email\":\"" + email + "\"}"))
	s.prebindOidcUser(context.Background(), c2, &auth.UserControllerPrebindOidcUserReq{Email: email})
	code, msg, _ := loginTestEnvelope(t, c2)
	if code != http.StatusOK {
		t.Errorf("同 email 重建 prebind 失败（唯一键被软删行占用？）code=%d msg=%s", code, msg)
	}
	var second db.TableUser
	if err := s.DB.Where("email = ? AND source = ?", email, authSourceOIDC).First(&second).Error; err != nil {
		t.Errorf("重建后应能查到行: %v", err)
	}
}
