// 域名别名注册 —— 把品牌域名（*.kubuddy.cn）的路由补注册到契约域名（*.kuboard.cn）旁。
//
// 背景（见 pkg/middleware/alias.go 的完整说明）：
//
//	· 路由路径来自 Java @RequestMapping ⇒ hertz_path 属于**与原版对打的接口契约**，
//	  差分测试台直接用它同时打原版与复刻版 ⇒ 生成源里的域名段不能改；
//	· Hertz 引擎在 ServeHTTP 入口（pkg/route/engine.go）就用**原始路径**查路由树，
//	  之后才执行中间件 ⇒ 只在中间件里改写路径**对路由匹配无效**（实测：
//	  /api/anonymous.kubuddy.cn/v4/branding 落进 SPA 兜底 ⇒ 404）。
//
// 做法：路由层补注册一份品牌域名路径（复用同一 handler 与同一组中间件），
// 判定层由 pkg/middleware/alias.go 把品牌域名改写为契约域名 ⇒
// 两套域名命中同一个 handler，且框架层判定（认证/RBAC/限流/审计）完全一致。
package service

import (
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app/server"
)

// registerDomainAlias 为所有含契约域名段的路由补注册一份品牌域名副本。
//
// 只处理 /api/<svc>.<domain>/ 形态（13 个资源域名段都在 /api 下）；
// SPA 兜底与 k8s-api 域不带域名段，不需要别名。
//
// ⚠️ 必须在 registerHeadForGet **之后**调用：HEAD 路由是 GET 复制出来的，
// 先补别名再补 HEAD 会漏掉 HEAD 的别名副本。
func registerDomainAlias(h *server.Hertz) {
	for _, r := range h.Routes() {
		alias, ok := brandAliasPath(r.Path)
		if !ok {
			continue
		}
		switch r.Method {
		case http.MethodGet:
			h.GET(alias, r.HandlerFunc)
		case http.MethodHead:
			h.HEAD(alias, r.HandlerFunc)
		case http.MethodPost:
			h.POST(alias, r.HandlerFunc)
		case http.MethodPut:
			h.PUT(alias, r.HandlerFunc)
		case http.MethodDelete:
			h.DELETE(alias, r.HandlerFunc)
		case http.MethodPatch:
			h.PATCH(alias, r.HandlerFunc)
		case http.MethodOptions:
			h.OPTIONS(alias, r.HandlerFunc)
		}
	}
}

// brandAliasPath 把契约域名段的路由路径改写为品牌域名段。
//
// 命中条件：路径含 ".kuboard.cn/" 且位于 /api/ 下 ⇒ 返回品牌域名路径；
// 否则返回 false（无需别名）。
func brandAliasPath(path string) (string, bool) {
	if !strings.HasPrefix(path, "/api/") {
		return "", false
	}
	if !strings.Contains(path, ".kuboard.cn/") {
		return "", false
	}
	return strings.Replace(path, ".kuboard.cn/", ".kubuddy.cn/", 1), true
}
