package middleware

import (
	"fmt"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---- 显式开关 ----

// TestAccessKeyRESTEnabled 钉住开关取值口径：只有显式真值才开，其余（含未设置）
// 一律关闭 ⇒ 默认配置下对拍契约逐字节不变。
func TestAccessKeyRESTEnabled(t *testing.T) {
	cases := []struct {
		name string
		env  string
		want bool
	}{
		{"未设置", "", false},
		{"零", "0", false},
		{"关闭", "off", false},
		{"任意其它值", "yes-please", false},
		{"一", "1", true},
		{"真", "true", true},
		{"是", "yes", true},
		{"开", "on", true},
		{"大小写混写", "TrUe", true},
		{"带空格", "  1  ", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(accessKeyRESTEnv, tc.env)
			if got := accessKeyRESTEnabled(); got != tc.want {
				t.Fatalf("accessKeyRESTEnabled()=%v, want %v (env=%q)", got, tc.want, tc.env)
			}
		})
	}
}

// ---- 方法与路径闸 ----

// TestAccessKeyRESTAllowedMethod 机器凭据只放行读方法（写路径仍必须人类 JWT）。
func TestAccessKeyRESTAllowedMethod(t *testing.T) {
	allowed := []string{"GET", "HEAD"}
	for _, m := range allowed {
		if !accessKeyRESTAllowedMethod(m) {
			t.Fatalf("%s 应放行", m)
		}
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS", "get", ""} {
		if accessKeyRESTAllowedMethod(m) {
			t.Fatalf("%s 不应放行", m)
		}
	}
}

// TestAccessKeyRESTAllowedPath 机器凭据只放行资源面，不进登录域与流式面。
func TestAccessKeyRESTAllowedPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/api/cluster.kuboard.cn/v4/cluster", true},
		{"/api/cluster.kuboard.cn/v4/cluster/abc", true},
		{"/k8s-api/prod/api/v1/namespaces", true},
		{"/api/login.kuboard.cn/v4/login", false},
		{"/api/login.kuboard.cn/v4/login/todo-list", false},
		{"/k8s-ws/logstream", false},
		{"/", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := accessKeyRESTAllowedPath(tc.path); got != tc.want {
			t.Fatalf("accessKeyRESTAllowedPath(%q)=%v, want %v", tc.path, got, tc.want)
		}
	}
}

// ---- 凭据解析（复用现成 ResolveAccessKey）----

var akTestDBSeq int

func newAKTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	akTestDBSeq++
	name := fmt.Sprintf("file:kubuddy_ak_%d?mode=memory&cache=shared", akTestDBSeq)
	d, err := sqlitedrv.Open(name)
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableUserKeySecret{}, &db.TableUser{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return d
}

// TestResolveAccessKeyUser 钉住机器凭据解析的四种结局：
// 有效命中 / 秘钥不符 / 已过期 / 已吊销（status 非 active）——
// 后三者一律不得通过（复用 ResolveAccessKey 既有语义）。
func TestResolveAccessKeyUser(t *testing.T) {
	d := newAKTestDB(t)
	uname := "robot"
	if err := d.Create(&db.TableUser{
		ID:       "user-1",
		Username: &uname,
		Source:   "dao",
		Status:   "active",
	}).Error; err != nil {
		t.Fatalf("造用户失败: %v", err)
	}
	past := time.Now().Add(-24 * time.Hour)
	for _, k := range []db.TableUserKeySecret{
		{ID: "ak-active", KBUserID: "user-1", UserSource: "dao", Secret: "sec-active", Status: "active"},
		{ID: "ak-expired", KBUserID: "user-1", UserSource: "dao", Secret: "sec-expired", Status: "active", ExpiryDate: &past},
		{ID: "ak-disabled", KBUserID: "user-1", UserSource: "dao", Secret: "sec-disabled", Status: "disabled"},
	} {
		row := k
		if err := d.Create(&row).Error; err != nil {
			t.Fatalf("造 access key 失败: %v", err)
		}
	}

	cases := []struct {
		name   string
		token  string
		wantOK bool
	}{
		{"有效", "ak-active.sec-active", true},
		{"秘钥不符", "ak-active.sec-wrong", false},
		{"已过期", "ak-expired.sec-expired", false},
		{"已吊销", "ak-disabled.sec-disabled", false},
		{"查无此 AK", "ak-none.sec-none", false},
		{"不是两段格式", "ak-active", false},
		{"空令牌", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, akID, ok := resolveAccessKeyUser(d, tc.token)
			if ok != tc.wantOK {
				t.Fatalf("resolveAccessKeyUser(%q) ok=%v, want %v", tc.token, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if u == nil || u.ID != "user-1" {
				t.Fatalf("命中用户不对: %+v", u)
			}
			if akID != "ak-active" {
				t.Fatalf("access key id=%q, want ak-active", akID)
			}
		})
	}

	t.Run("无 DB 句柄", func(t *testing.T) {
		if _, _, ok := resolveAccessKeyUser(nil, "ak-active.sec-active"); ok {
			t.Fatal("无 DB 句柄时不得命中")
		}
	})
}
