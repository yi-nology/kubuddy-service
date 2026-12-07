package middleware

// 403「权限不足」渲染 —— 对齐 43 上活着的原版（kb-orig，登录页版本号 v4.3.7.1）。
//
// ⚠️ 参照物在 2026-12-05 被重新部署过（SPA 构建指纹
// index-BKoGh5c-.js → index-C3dCD8fH.js、last-modified 11-29 → 12-05），
// 该次重建把 /api/ 域写方法的 403 响应体**换了形态**：
//
//	旧：{"message":"用户[X]没有权限对接口分组[G]中的资源[R]执行[V]操作","code":403,"timestamp":…}
//	新：{"message":"你的账号没有执行此操作的权限。需要「Kuboard 作用域」的 G / R / V 权限，
//	    请联系管理员在「认证管理 → 角色」中为你的角色添加。","code":403,
//	    "data":{"required":{"scopeType":"kuboard","apiGroup":G,"resource":R,"verb":V}},"timestamp":…}
//
// 三处实质变化：
//  1. 文案不再带用户名（对匿名与登录用户**同一形态**）；
//  2. 文案从「用户[X]没有权限…」改成「你的账号没有执行此操作的权限。需要「<作用域>」的 G / R / V 权限…」；
//  3. 新增 data.required{scopeType,apiGroup,resource,verb}（原版前端据此渲染权限提示）。
//
// 品牌口径：原版的作用域名是「Kuboard 作用域」，复刻端用本产品名「KuBuddy 作用域」
// （仓内口径：品牌名差异不算缺陷，见 docs/ISSUES.md 的「品牌名差异（产品改名，预期不同）| 不改」）。
//
// ⚠️ **只覆盖 kuboard 作用域**：cluster / namespace 两种作用域的原版新文案**无法活体观测**
// （匿名请求到 /k8s/** 一律是「不支持此类请求URL」，要拿到原版 admin token 才能触发），
// 故那两条分支**保持旧文案不动**（pkg/middleware/contract.go 的 k8s 前缀分支）。

import (
	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// permissionScopeKuboardLabel 是 kuboard 作用域的展示名（品牌口径：原版 Kuboard，复刻 KuBuddy）。
const permissionScopeKuboardLabel = "KuBuddy 作用域"

// permissionRequired 是原版 403 响应体 data.required 的字段集（键序 = 声明序）。
//
// 原版活体实测（2026-12-07 43 上原版）：
//
//	{"required":{"scopeType":"kuboard","apiGroup":"cluster.kuboard.cn","resource":"cluster","verb":"create"}}
//
// ⚠️ scopeType 取值恒为 "kuboard"（**小写**，与展示名「KuBuddy 作用域」不同层）。
type permissionRequired struct {
	ScopeType string `json:"scopeType"`
	APIGroup  string `json:"apiGroup"`
	Resource  string `json:"resource"`
	Verb      string `json:"verb"`
}

// permissionDeniedData 是 403 响应体的 data 部分。
type permissionDeniedData struct {
	Required permissionRequired `json:"required"`
}

// permissionDeniedMessage 拼原版新形态的权限提示文案。
//
// 原版活体实测（2026-12-07，43 上原版 30895，POST /api/cluster.kuboard.cn/v4/cluster）：
//
//	你的账号没有执行此操作的权限。需要「Kuboard 作用域」的 cluster.kuboard.cn / cluster / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。
func permissionDeniedMessage(group, resource, verb string) string {
	return "你的账号没有执行此操作的权限。需要「" + permissionScopeKuboardLabel + "」的 " +
		group + " / " + resource + " / " + verb +
		" 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。"
}

// renderPermissionDenied 渲染 /api/ 域写方法的 403 权限不足响应。
//
// 交付形态与原版一致：
//   - HTTP 403、Content-Type: application/json;charset=utf-8；
//   - 业务信封 {message, code, data, timestamp}（键序同 KuboardResponse 声明序）；
//   - /api/ 写方法 ⇒ Content-Length 交付、**不带 vary**（见 pkg/response 的 envelopeMode）。
func renderPermissionDenied(c *app.RequestContext, group, resource, verb string) {
	data := permissionDeniedData{
		Required: permissionRequired{
			ScopeType: "kuboard",
			APIGroup:  group,
			Resource:  resource,
			Verb:      verb,
		},
	}
	response.KubuddyJSONData(c, 403,
		permissionDeniedMessage(group, resource, verb),
		data, response.ModeClose, false, true)
}
