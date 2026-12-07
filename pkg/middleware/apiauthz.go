package middleware

import (
	"errors"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
)

// authorityErrorFamily 把 CheckAuthority 的错误归成一族名（只用于安全日志，
// 不参与响应渲染）。文案本身不进日志，避免把用户行 ID 之类的细节带出去。
func authorityErrorFamily(err error) string {
	switch {
	case errors.Is(err, auth.ErrStaleLogin):
		return "StaleLogin"
	case errors.Is(err, auth.ErrAccountExpired):
		return "AccountExpired"
	case errors.Is(err, auth.ErrAccountDisabled):
		return "AccountDisabled"
	}
	if _, ok := errors.AsType[*auth.UserRowMissingError](err); ok {
		return "UserRowMissing"
	}
	return "Other"
}

// apiRBACGate 对齐原版 KuboardAuthorizationManagerUrl.checkAuthority 在
// /api/ 前缀下的完整判定链。
//
// 原版（kuboard-v4-source/server/src/main/java/cn/kuboard/security/
// KuboardAuthorizationManagerUrl.java:60-84）逐条为：
//
//	apiResource = resolveApiResource(method, url)                     ⇒ authz.AnalyzeK8sApi
//	if (!apiResource.isAcceptable())                        ⇒ deny（403 不支持此类请求URL）
//	else if (apiResource.getResource() == null)              ⇒ grant（已认证即放行，**不碰权限缓存**）
//	else if (resource=="cluster-cache" && group=="cluster.kuboard.cn") ⇒ grant
//	else if (group=="mcp.kuboard.cn")                       ⇒ grant
//	else {
//	    evaluator = authorityCache.getKuboardUserAuthority()  ← 踢出闸（StaleLogin/AccountExpired）在此
//	    grant = evaluator.evaluate(apiResource)
//	    ⇒ grant ? 放行 : deny（403 权限文案）
//	}
//
// ⚠️ 2026-11-21 新增。此前 Go 侧对 /api/ 域**只做认证不做授权**：
// 任意已登录用户（哪怕零角色）都能调 /api/auth.kuboard.cn/v4/users 等
// 管理端点 ⇒ 越权。真机复现：零权限用户 noperm 登录后
// GET /api/auth.kuboard.cn/v4/users 返回 200 + 全量用户列表（原版应 403）。
//
// ⚠️ 两条「放行特例」原版带 userId != "anonymousUser" 条件；本函数只在
// **已认证**分支被调用（框架层先出 401）⇒ 条件恒真，等价于无条件放行。
//
// ⚠️ 管理员（kuboard 作用域角色规则 apiGroup=* / resource=* / 五个动词）
// 命中 "*->*" ⇒ 不受本闸影响（黄金矩阵 GET /api/cluster.kuboard.cn/v4/cluster
// [token] → 200 即依赖这一点）。
func apiRBACGate(c *app.RequestContext, d *gorm.DB, path, method string, user *auth.User) bool {
	res, err := authz.AnalyzeK8sApi(method, path)
	if err != nil {
		// 原版：分析器抛 ⇒ KuboardException(500) ⇒ 500 白标。
		white500(c, path, false, false)
		return false
	}
	if !res.Acceptable {
		unsup403(c, path)
		return false
	}
	if res.Resource == "" {
		return true // resource==null ⇒ 已认证即放行（原版不碰权限缓存）
	}
	// 管理器层放行特例（对已认证用户）
	if res.Resource == "cluster-cache" && res.Group == "cluster.kuboard.cn" {
		return true
	}
	if res.Group == "mcp.kuboard.cn" {
		return true
	}

	// 踢出闸：原版在 evaluate **之前**跑（KuboardUserAuthorityFactory
	// .getKuboardUserAuthority 内抛 AccessDeniedException("[StaleLogin]…")）
	// ⇒ 拒绝形态是 401 + body code 403（CustomAccessDeniedHandler 的「[」分支）。
	if err := auth.CheckAuthority(d, user); err != nil {
		logx.Warn("授权闸拒绝", "user", user.ID, "path", path, "family", authorityErrorFamily(err))
		renderCheckAuthorityError(c, path, err)
		return false
	}

	// 入站 Kb-Auth-Time 校验（decide 位）：原版 decide() 的 else 分支回调
	// factory —— 踢出闸（getCached 内抛）之后、evaluate 之前校验 ⇒ RBAC 拒绝
	// 与坏头同时发生时，原版先出 400（校验先于判定）。step6 会再跑一次
	//（filter 位，原版同样双跑），命中 entry 后纯内存比对。
	if !validateAuthTime(c, path, user) {
		return false
	}

	// 权限内容取**缓存**（对齐上游 @Cacheable("KuboardUserAuthority")）：
	// 上游授权判定读的是缓存里的规则，不是当前库的规则 ⇒ 不经 RBAC 写路径的
	// 库变更（典型：cluster 删除直接删 kb_u_group_role 行）在缓存过期 / 被驱逐前
	// 不生效 ⇒ 与上游一致（上游同样不驱逐这个缓存）。
	authority, err := auth.GetAuthority(d, user.Source, user.ID)
	if err != nil {
		white500(c, path, false, false)
		return false
	}
	if !authority.Evaluate(res) {
		logx.Warn("RBAC 拒绝", "user", user.ID, "group", res.Group, "resource", res.Resource,
			"verb", string(res.Verb), "path", path)
		deniedRender(c, path, method, user.Username)
		return false
	}
	return true
}
