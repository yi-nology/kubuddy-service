package service

// SPA 兜底覆盖面（spaIndex）的钉测。
//
// 上游真相源：
//   - cn/kuboard/config/SpaController.java
//     （@RequestMapping("/{path:[^\\.]*}") / /audit/event / /helm/**）；
//   - cn/kuboard/k8s/vue/VueController.java
//     （@GetMapping({"/auth/**", "/home/**", "/cluster/**", "/config/**",
//     "/login/**", "/profile", "/profile/**"})）。
//
// 事实依据：原版实例（19080）实测逐条 —— /login/oidc-callback、/login/、
// /login/a.b、/home/anything、/config/anything 全部 200 index.html；
// 复刻端（19090）这几条原本是 404 ⇒ OIDC 落地页进不去。

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestSpaIndexPrefixFamilies 钉住上游 VueController 的五个前缀族 ＋ 根级单段规则。
func TestSpaIndexPrefixFamilies(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})

	// 上游 VueController.forwardAuthVue 的前缀族：任意深度、尾斜杠、含点都进 SPA。
	families := []string{"auth", "home", "cluster", "config", "login", "profile"}
	for _, fam := range families {
		for _, p := range []string{
			"/" + fam,            // 族根
			"/" + fam + "/",      // 尾斜杠
			"/" + fam + "/x",     // 单段
			"/" + fam + "/x.y",   // 含点
			"/" + fam + "/x/y",   // 多段
			"/" + fam + "/a/b/c", // 深层
		} {
			if !s.spaIndex(p) {
				t.Errorf("%s 应进 SPA（上游 VueController 前缀族）", p)
			}
		}
	}

	// 上游 SpaController.redirectHelm：/helm/** 任意形态。
	for _, p := range []string{"/helm", "/helm/", "/helm/x", "/helm/x.y", "/helm/x/y"} {
		if !s.spaIndex(p) {
			t.Errorf("%s 应进 SPA（上游 SpaController /helm/**）", p)
		}
	}

	// 上游 SpaController.redirectAuditEvent：只有 /audit/event 本身。
	if !s.spaIndex("/audit/event") {
		t.Error("/audit/event 应进 SPA")
	}
	if s.spaIndex("/audit/event/") {
		t.Error("/audit/event/ 不应进 SPA（上游只映射精确路径）")
	}
	if s.spaIndex("/audit/events") {
		t.Error("/audit/events 不应进 SPA")
	}

	// 上游 SpaController.redirect 的根级单段规则：单段、无点、无尾斜杠。
	for _, p := range []string{"/nonexistent", "/login"} {
		if !s.spaIndex(p) {
			t.Errorf("%s 应进 SPA（上游根级单段规则）", p)
		}
	}
	for _, p := range []string{"/a.b", "/favicon.ico", "/nonexistent/", "/x/y/z-not-in-menu"} {
		if s.spaIndex(p) {
			t.Errorf("%s 不应进 SPA（含点 / 尾斜杠 / 未登记多段）", p)
		}
	}
}

// TestSpaIndexOidcCallbackPath 单独钉住 OIDC 落地页：这条路径不通 ⇒
// 整条 OIDC 链（IdP 回调 ⇒ 302 ⇒ /login/oidc-callback#token=）断在最后一步。
func TestSpaIndexOidcCallbackPath(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	if !s.spaIndex("/login/oidc-callback") {
		t.Error("/login/oidc-callback 应进 SPA（上游 VueController 的 /login/**）")
	}
}
