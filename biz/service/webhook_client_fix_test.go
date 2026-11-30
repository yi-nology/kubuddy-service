package service

// webhook 客户端修复钉测（审计项 8 / 9）：
//
//   - 影子行「取到字段即覆盖（含空串）」、插入空值存 "" 而非 NULL
//   - GET query 走 net/url 编码（原版 UriComponentsBuilder.queryParam 同款语义）
//
// 断言口径：落库列值（NULL vs 空串）/ 实际发出的请求行。

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// TestWebhookEnsureUserRowOverwritesWithEmpty 钉住空值语义：
//  1. 远端把 fullName/email 清空 ⇒ 影子行被覆盖成 ""（修复前留着旧值）
//  2. 新插入的影子行空值列存 "" 而不是 NULL（原版 setFullName("") 同款）
func TestWebhookEnsureUserRowOverwritesWithEmpty(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})

	// ---- 更新路径 ----
	bob := "bob"
	full := "Bob Full"
	email := "bob@example.com"
	if err := s.DB.Create(&db.TableUser{
		ID: "w-bob", Username: &bob, Source: UserSourceWebhook,
		Status: UserStatusEnabled, FullName: &full, Email: &email,
	}).Error; err != nil {
		t.Fatalf("插入影子行失败: %v", err)
	}
	if _, st, msg := s.webhookEnsureUserRow("bob", "", ""); st != 0 {
		t.Fatalf("webhookEnsureUserRow 失败 st=%d msg=%s", st, msg)
	}
	var row db.TableUser
	if err := s.DB.Where("id = ?", "w-bob").First(&row).Error; err != nil {
		t.Fatalf("查影子行失败: %v", err)
	}
	if row.FullName == nil || *row.FullName != "" {
		got := "<nil>"
		if row.FullName != nil {
			got = *row.FullName
		}
		t.Fatalf("full_name = %q, want 空串覆盖（取到字段即覆盖）", got)
	}
	if row.Email == nil || *row.Email != "" {
		got := "<nil>"
		if row.Email != nil {
			got = *row.Email
		}
		t.Fatalf("email = %q, want 空串覆盖", got)
	}

	// ---- 插入路径：空值列必须是 ""（NULL扫出来 Valid=false）----
	if _, st, msg := s.webhookEnsureUserRow("carol", "", ""); st != 0 {
		t.Fatalf("webhookEnsureUserRow(carol) 失败 st=%d msg=%s", st, msg)
	}
	var ns sql.NullString
	if err := s.DB.Table("kb_u_user").
		Where("username = ? AND source = ?", "carol", UserSourceWebhook).
		Select("full_name").Row().Scan(&ns); err != nil {
		t.Fatalf("扫描 full_name 失败: %v", err)
	}
	if !ns.Valid {
		t.Fatal("插入时空值应存 \"\"（原版 setFullName(fullName)），不是 NULL")
	}
	if ns.String != "" {
		t.Fatalf("full_name = %q, want 空串", ns.String)
	}
}

// TestWebhookFindByUsernameEncodesQuery GET 按 username 查询必须编码
// （username 含空格与 & 时，裸拼会截断参数）。
func TestWebhookFindByUsernameEncodesQuery(t *testing.T) {
	var gotURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"","details":"",` +
			`"data":{"list":[{"username":"a b&c"}],"pageNum":1,"pageSize":10,"total":1}}`))
	}))
	t.Cleanup(srv.Close)

	s := newLoginTestServices(t)
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.UserRepositoryWebhookURL = srv.URL + "/spi"
	})

	wu, st, msg := s.webhookFindByUsername("a b&c")
	if st != 0 {
		t.Fatalf("webhookFindByUsername 失败 st=%d msg=%s", st, msg)
	}
	if wu == nil || wu.Username != "a b&c" {
		t.Fatalf("返回用户 = %+v, want username=a b&c", wu)
	}
	if want := "/spi?username=a+b%26c"; gotURI != want {
		t.Fatalf("请求行 = %q, want %q（net/url 编码）", gotURI, want)
	}
}

// TestWebhookListEncodesQuery 列表查询三参数按 net/url 编码且保持
// pageNum,pageSize,username 顺序（原版 UriComponentsBuilder 书写序）。
func TestWebhookListEncodesQuery(t *testing.T) {
	var gotURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"","details":"",` +
			`"data":{"list":[],"pageNum":1,"pageSize":10,"total":0}}`))
	}))
	t.Cleanup(srv.Close)

	s := newLoginTestServices(t)
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.UserRepositoryWebhookURL = srv.URL + "/spi"
		cfg.EnableUserRepositoryWebhook = true // 未启用时原版直接回空页，不发请求
	})

	page, st, msg := s.webhookList(1, 10, "x y")
	if st != 0 {
		t.Fatalf("webhookList 失败 st=%d msg=%s", st, msg)
	}
	if page == nil {
		t.Fatal("应返回空页而非 nil")
	}
	if want := "/spi?pageNum=1&pageSize=10&username=x+y"; gotURI != want {
		t.Fatalf("请求行 = %q, want %q（net/url 编码 + 参数序）", gotURI, want)
	}
}
