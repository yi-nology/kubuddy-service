package service

import (
	"context"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/model"
	"github.com/yi-nology/kubuddy-service/pkg/static"
)

// init 注册 SPA / Vue 兜底路由。
//
// 对应原实现的 5 个 Spring 控制器方法：
//
//	SpaController.redirect           GET /{path:[^\.]*}   → forward:/index.html
//	SpaController.redirectAuditEvent GET /audit/event     → forward:/index.html
//	SpaController.redirectHelm       ANY /helm/**         → forward:/index.html
//	VueController.forwardK8sVue      GET /k8s/**          → forward:/index.html
//	VueController.forwardAuthVue     GET /auth/**         → forward:/index.html
//
// Hertz 侧路由是通配 /*path，真正的 SPA 判定在 spaRedirect 里按原版
// controller 归属做（见 spaIndex）。
func init() {
	Register("SpaController.redirect", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().spaRedirect(ctx, c, req)
	})
	Register("SpaController.redirectAuditEvent", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().spaRedirect(ctx, c, req)
	})
	Register("SpaController.redirectHelm", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().spaRedirect(ctx, c, req)
	})
	Register("VueController.forwardK8sVue", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().spaRedirect(ctx, c, req)
	})
	Register("VueController.forwardAuthVue", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().spaRedirect(ctx, c, req)
	})
}

// spaRedirect 复刻 Spring 的 forward:/index.html。
//
// SPA 覆盖面（黄金矩阵实测）：
//
//	/                      → index.html
//	/{单段无点}             → index.html（/nonexistent ✓、/a.b ✗、/favicon.ico ✗）
//	/helm/** /audit/event  → index.html（SpaController）
//	/cluster/** /profile/** /k8s/** /auth/** → index.html（VueController）
//
// 其余（含点、尾斜杠、任意未列多段路径）落到静态资源处理器 ⇒
// 404 "No static resource …"。
func (s *Services) spaRedirect(ctx context.Context, c *app.RequestContext, req any) {
	path := string(c.Request.URI().Path())
	if s.spaIndex(path) {
		srv := static.New(s.Cfg.StaticDir)
		if srv.ServeIndex(c) {
			return
		}
	}
	static.NotFound(c)
}

// spaIndex 判定路径是否应返回 index.html。
//
// 实测原版（19080）逐条对齐：
//
//	/                      → index.html
//	/{单段无点无尾斜杠}    → index.html（/nonexistent ✓、/a.b ✗、/nonexistent/ ✗）
//	/helm/** /audit/event  → index.html（SpaController；/audit/event/ ✗）
//	/cluster/** /profile/** /k8s/** /auth/** → index.html（VueController）
//	**菜单里存在的路径**   → index.html（/config/**、/home/index …）
//
// ⚠️ 前缀族（helm/cluster/profile/k8s/auth）下**任意**路径都进 SPA ——
// 含尾斜杠（/auth/）与含点（/auth/x.y）都是 200（实测）；
// 而根级单段路径的尾斜杠/含点都落 404。
//
// ⚠️ /config/**、/home/index 这类**菜单路由**原版也回 index.html（实测 200），
// 但它们不在 SpaController/VueController 的路径模式里 ⇒ 原版是按菜单项注册的 forward。
// 复刻照做：从菜单树收集全部路径（含 K8s 资源展开后的路径）。
func (s *Services) spaIndex(path string) bool {
	if path == "/" {
		return true
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) == 0 || segs[0] == "" {
		return false
	}
	switch segs[0] {
	case "helm", "cluster", "profile", "k8s", "auth", "login", "home", "config":
		// 前缀族：任意深度、尾斜杠、含点都进 SPA
		//
		// "login"/"home"/"config" 三族来自上游 VueController.forwardAuthVue 的
		// `@GetMapping({"/auth/**", "/home/**", "/cluster/**", "/config/**",
		// "/login/**", "/profile", "/profile/**"})`。
		// ⚠️ 漏掉 "login" 会让 **OIDC 落地页 /login/oidc-callback 直接 404**
		// （实测：上游 200 index.html，复刻端 404 "No static resource …"）
		// ⇒ IdP 回调后浏览器根本进不了落地页，整条 OIDC 链断在最后一步。
		return true
	case "audit":
		return path == "/audit/event"
	}
	// 根级单段：不含点、不带尾斜杠
	if strings.HasSuffix(path, "/") {
		return false
	}
	if strings.Contains(path, ".") {
		return false
	}
	if len(segs) == 1 {
		return true
	}
	// 菜单里存在的路径（/config/**、/home/index …）
	return s.spaMenuPaths()[path]
}

// spaMenuPaths 收集菜单树里的全部路径（含 K8s 资源展开后的详情/编辑页）。
var spaMenuPathCache struct {
	once  sync.Once
	paths map[string]bool
}

func (s *Services) spaMenuPaths() map[string]bool {
	spaMenuPathCache.once.Do(func() {
		set := map[string]bool{}
		if tree, err := s.buildMenuTree(); err == nil {
			var walk func(items []*menuNodeOut)
			walk = func(items []*menuNodeOut) {
				for _, it := range items {
					if it != nil && it.Path != "" {
						set[it.Path] = true
					}
					if it.Children != nil {
						walk(*it.Children)
					}
				}
			}
			walk(tree)
		}
		spaMenuPathCache.paths = set
	})
	return spaMenuPathCache.paths
}

// 编译期确保生成的模型被引用（避免 model 包被裁剪）
var _ = model.KubuddyMetadata{}
