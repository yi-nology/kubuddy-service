package service

import (
	"context"
	"net/http"
	"sort"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// HandlerFunc 是单条路由的业务实现。
//
// req 是 hz 生成的请求结构体的指针（已通过参数绑定与校验）。
type HandlerFunc func(ctx context.Context, c *app.RequestContext, req any)

var (
	registryMu sync.RWMutex
	registry   = map[string]HandlerFunc{}
)

// Register 注册某条路由的实现。
//
// key 形如 "ClusterController.listClusters"（控制器.原 Java 方法名），
// 与 idl/routes.meta.json 中的 controller / java_method 一一对应。
func Register(key string, h HandlerFunc) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[key] = h
}

// Invoke 派发到已注册的实现；未注册则返回 501。
//
// 由 tools/patch_handlers.py 把 hz 生成的胶水层统一改写成调用本函数，
// 因此「重新生成 IDL」不会冲掉业务实现。
func Invoke(ctx context.Context, c *app.RequestContext, key string, req any) {
	registryMu.RLock()
	h, ok := registry[key]
	registryMu.RUnlock()
	if !ok {
		response.Fail(c, http.StatusNotImplemented, "该接口尚未实现: "+key)
		return
	}
	// query 参数按 Spring 的语义修正：
	//   · 列表参数：空串 ⇒ 空列表、单值按逗号切分（ISSUE-081）
	//   · 枚举/日期参数：类型转换失败 ⇒ 400 "Failed to convert 'x' with value: 'y'"（ISSUE-082）
	if err := springQueryConvertSpec(c, key); err != nil {
		if qe, ok := problem.AsQueryConvertError(err); ok {
			problem.BadRequest(c, qe.Detail)
			return
		}
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	// 方法级约束校验（@Min/@Max）：原版在方法调用前由 @Validated 触发 ⇒
	// 400 "<方法名>.<参数名>: must be …"（ISSUE-084）。
	//
	// ⚠️ 只在**已认证**时校验：原版的方法级校验发生在安全链**之后** —— 匿名
	// 请求先被安全链拦（401/403）⇒ 轮不到约束校验。复刻的 login 域真路由在
	// 闸内放行给 handler（ISSUE-087），若无条件校验就会抢在 handler 的 401
	// 之前 ⇒ 匿名越界请求从 401 变成 400（实测 login-list-user-group）。
	if auth.FromContext(ctx) != nil {
		if err := springQueryValidateRange(c, key); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	springListQueryFix(c, req)
	h(ctx, c, req)
}

// Implemented 返回已实现路由的 key 列表（按字典序）。
func Implemented() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ImplementedCount 返回已实现路由数量。
func ImplementedCount() int {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return len(registry)
}
