package middleware

import (
	"sync/atomic"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// Kb-Auth-Time 的入站校验与响应签名。
//
// 原版两处协作（kuboard-v4-source）：
//
//   - KuboardUserAuthHeaderFilter：/api/ 与 /k8s-api/（除精确 login-menu）响应
//     附带 Kb-Auth-Time = 权威缓存的 signedCreatedTime（ts#md5(ts+盐)#md5(权限快照)）；
//   - KuboardUserAuthorityFactory.getKuboardUserAuthority：同一头的入站校验
//     （格式 → 签名 → 快照 hash → 新旧比较），失败抛 AccessDeniedException
//     "BAD_REQUEST …" ⇒ CustomAccessDeniedHandler 渲染 HTTP 400 + body code=403。
//
// 校验时机对齐原版调用链（filter 在 Spring Security 链之后 ⇒ 授权先于校验，
// 而 decide() 的 else 分支又在 evaluate 之前回调 factory ⇒ 真资源 RBAC 路径
// 校验先于判定）：
//
//	/api/ 真资源：apiRBACGate 内（踢出闸之后、LoadAuthority 之前）+ step6（filter 位）
//	login 域 / permitAll HEAD·OPTIONS 白标 / 其余：step4b 与 step6（filter 位）
//
// 两处按原版语义各跑一次（原版 decide+filter 同样双跑），结果幂等：
// 第二次校验命中 entry 后纯内存比对，不再查库。

// authTimeHooks 是 biz/service 注册进来的回调。
//
// 放回调而不是直接 import：biz/service/menu.go 已依赖 pkg/middleware
// （RequestIDKey），pkg/middleware 反向 import 会成环。
type authTimeHooks struct {
	validate func(u *auth.User, header string) (string, bool)
	sign     func(u *auth.User) string
}

var authTimeHookStore atomic.Pointer[authTimeHooks]

// SetAuthTimeHooks 注册 Kb-Auth-Time 校验与签名回调。
// 由 service.SetGlobal 在启动时调用（main.go 已有的调用点，不新增装配）。
func SetAuthTimeHooks(validate func(*auth.User, string) (string, bool), sign func(*auth.User) string) {
	authTimeHookStore.Store(&authTimeHooks{validate: validate, sign: sign})
}

// validateAuthTime 跑一次入站 Kb-Auth-Time 校验。
//
// 头缺席（或空值，见下）⇒ 跳过放行 —— 原版 kbAuthTimeHeader != null 才校验；
// 校验失败 ⇒ 已就地渲染 400 拒绝并返回 false（调用方 Abort）。
//
// ⚠️ 已知偏差：hertz 无法区分「头缺席」与「头存在但值为空」（Peek 对两者都给
// 空切片），两者都按缺席跳过；原版对空值会走格式校验失败 400。台账在案。
func validateAuthTime(c *app.RequestContext, path string, user *auth.User) bool {
	if user == nil || !needAuthTime(path) {
		return true
	}
	raw := c.Request.Header.Peek("Kb-Auth-Time")
	if len(raw) == 0 {
		return true // 缺席 ⇒ 跳过
	}
	h := authTimeHookStore.Load()
	if h == nil || h.validate == nil {
		return true // 未注册（纯中间件单测）⇒ 不校验，保持旧行为
	}
	msg, ok := h.validate(user, string(raw))
	if ok {
		return true
	}
	// CustomAccessDeniedHandler 的 BAD_REQUEST 分支：HTTP 400、体三键
	// code=403（KuboardResponse.error(FORBIDDEN, msg)）、CT 小写 utf-8
	//（黄金矩阵 403 deny 用例实测值）、无 at（filter 在 addHeader 前抛）、无 cookie。
	response.Emit(c, response.Shape{
		Status: 400, CT: ctJSONLower,
		Body: kubuddyMsg(403, msg),
		Mode: response.ModeClose,
	})
	return false
}

// signedAuthTime 取响应头 Kb-Auth-Time 的签名值。
// 未注册回调（单测）⇒ 退化为随机形态 NewAuthTime（保持旧形状，不参与校验语义）。
func signedAuthTime(user *auth.User) string {
	h := authTimeHookStore.Load()
	if h != nil && h.sign != nil && user != nil {
		return h.sign(user)
	}
	return response.NewAuthTime()
}
