package service

import (
	"context"
	"net/http"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/middleware"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// global 保存进程内的服务集合。
//
// 单实例部署（Kuboard 本身是单实例形态，kb_instance_runtime 表做多实例检测），
// 因此用进程级单例最简单；handler 通过 Current() 取用。
var (
	globalMu sync.RWMutex
	global   *Services
)

// SetGlobal 设置进程级服务集合。
func SetGlobal(s *Services) {
	globalMu.Lock()
	global = s
	globalMu.Unlock()
	// 注册 Kb-Auth-Time 入站校验与响应签名（pkg/middleware 不能反向依赖
	// biz/service ⇒ 经回调注入；main.go 启动时已有本调用点，不新增装配）。
	middleware.SetAuthTimeHooks(s.ValidateAuthTime, s.SignAuthTime)
}

// Current 返回进程级服务集合。
func Current() *Services {
	globalMu.RLock()
	defer globalMu.RUnlock()
	return global
}

// init 注册全部已实现的路由。
//
// key 必须是 "<Controller>.<原 Java 方法名>"，与 tools/patch_handlers.py
// 从 idl/routes.meta.json 生成的 key 完全一致。
func init() {
	Register("LoginController.login", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().login(ctx, c, req)
	})
	Register("LoginController.loginRefreshToken", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().loginRefreshToken(ctx, c)
	})
	Register("LoginController.logout", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().logout(ctx, c)
	})
	Register("ClusterController.listClusters", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listClusters(ctx, c, req)
	})
	Register("ClusterController.importCluster", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().importCluster(ctx, c)
	})
}

// loginRefreshToken 实现 POST /api/login.kuboard.cn/v4/login-refresh-token。
//
// 对齐 LoginService.loginRefreshToken:257-304：
//   - 未认证 ⇒ 403 "Not Authorized"（Controller 层护栏；实际被中间件先拦）
//   - 用户不存在 ⇒ 401 "UserNotFound"；JWT source ≠ DB source ⇒ 401 "SourceMismatch"
//   - **复用当前 jti**（id(tokenId)）且 claims **不带 mfaVerified**（刷新即降级）
//   - 响应只有 accessToken/tokenId/mfaRecoveryCodesRemaining(0)（int 原语恒序列化）
func (s *Services) loginRefreshToken(ctx context.Context, c *app.RequestContext) {
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusForbidden, "Not Authorized")
		return
	}
	var user db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&user).Error; err != nil {
		response.Fail(c, http.StatusUnauthorized, "UserNotFound")
		return
	}
	jwtSource := u.Source
	if jwtSource == "" {
		jwtSource = "dao"
	}
	dbSource := "dao"
	if user.Source != "" {
		dbSource = user.Source
	}
	if jwtSource != dbSource {
		response.Fail(c, http.StatusUnauthorized, "SourceMismatch")
		return
	}
	policy := s.Conf.LoadConfigLogin()
	// mfaVerified=false：原版刷新签发的 claims 不含 mfaVerified ⇒ 新令牌降级
	token, err := s.issueToken(u.ID, u.Username, dbSource, u.TokenID, false, policy)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "签发令牌失败")
		return
	}
	response.OK(c, orderedmap.New().
		Put("accessToken", token).
		Put("tokenId", u.TokenID).
		Put("mfaRecoveryCodesRemaining", int32(0)))
}

// logout 实现 POST /api/login.kuboard.cn/v4/logout。
//
// ⚠️ ISSUE-055 实测订正（2026-11-23）：原版**不吊销当前令牌**。
//
//	受控验证（原版 kb-orig@19080）：logout → 200、`kb_jwt_blacklist` 计数
//	**始终 0**、同一 token 后续请求仍 **200**；容器日志里 KuboardLogoutHandler
//	自己的成功日志 "JWT 撤销成功" 命中数也是 **0**。
//
//	源码层面 handler 确实会调 `blacklistService.revoke(...)`，但它**从未被执行到**：
//	LogoutFilter 排在 BearerTokenAuthenticationFilter **之前**（过滤器堆栈可证），
//	走到 handler 时 authentication 尚未解析 ⇒ 落进源码的 else 分支
//	「非 JwtAuthenticationToken，跳过 jti 撤销」。
//
// ⇒ 这里**不再写黑名单**，与原版实际行为一致（令牌仍按自身 exp 自然过期）。
// （ISSUE-041 当年把「复刻 0 行」当缺陷修，前提判反，已随本条订正。）
//
// ⚠️ 原版该端点由 Spring Security 的 logout 过滤器接管 ⇒ **HTTP 200 且响应体为空**
// （Controller 里的 NOT_IMPLEMENTED 异常根本走不到）。这里保持一致：200 + 空体。
func (s *Services) logout(ctx context.Context, c *app.RequestContext) {
	// 幂等退出：无论有无令牌一律 200 空体 chunked（黄金形态）；
	// **不写 kb_jwt_blacklist** —— 见上方 ISSUE-055 的原版实测。
	_ = ctx
	response.EmptyOK(c, "", false, response.ModeChunked)
}
