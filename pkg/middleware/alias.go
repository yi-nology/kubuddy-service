// 域名别名层 —— 让品牌新域名（*.kubuddy.cn）与原版契约域名（*.kuboard.cn）并存。
//
// 背景：路由路径来自 Java 源码的 @RequestMapping，经 gen_thrift_idl.py 派生为
// hertz_path（idl/routes.meta.json），**属于与原版对打的接口契约** —— 差分测试台
// tools/diff_probe.py 直接用 hertz_path 同时打原版(19080)与复刻版(19090)，
// 两边打同一个 URL 才有意义 ⇒ 不能改生成源里的域名段。
//
// 做法：不新增第二棵路由树（会重复 168 条），而是在请求进入时把新域名段
// **改写**为契约域名段，之后单棵路由树同时服务两套域名；所有下游判定
// （认证 / RBAC / 限流 / 审计）拿到的都是同一份契约路径 ⇒ 两套域名行为完全一致。
//
// 归一化点：Contract 中间件最前（框架契约闸之前置），此时尚未做认证与授权判定。
package middleware

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
)

const (
	// DomainLegacy 是原版契约域名段（Java @RequestMapping 派生，不可改）。
	DomainLegacy = "kuboard.cn"
	// DomainBrand 是品牌新域名段。
	DomainBrand = "kubuddy.cn"
)

// normalizeDomain 把请求路径里的品牌域名段改写为契约域名段。
//
// 只改写 /api/<svc>.<brand>/ 形态的路径段（13 个资源域名段都在 /api 下），
// 其余路径原样返回。改写是**幂等**的：已是契约域名段的路径不会被再次处理。
func normalizeDomain(path string) string {
	if !strings.Contains(path, "."+DomainBrand+"/") {
		return path
	}
	return strings.ReplaceAll(path, "."+DomainBrand+"/", "."+DomainLegacy+"/")
}

// DomainAlias 把品牌域名改写为契约域名。
//
// 注册在 Contract **之前**：Contract 内部所有路径判定（login/logout 精确匹配、
// 认证前缀、OIDC 前缀、auth-time 白名单、required_query 表）都以契约域名段为准，
// 改写后它们对新旧两套域名一视同仁 ⇒ 行为完全一致，不会出现「同一端点两套
// 域名认证结果不同」的分裂。
//
// ⚠️ 必须同时改写 **两处**：
//
//	· c.Request.URI().SetPath(n) —— 框架层读路径（Contract 的路径判定、
//	  problem.Instance、审计落库的 path 都取这里）；
//	· c.Request.SetRequestURI(n) —— **Hertz 路由树按原始请求行匹配**
//	  （pkg/route/engine.go 走 req.RequestURI()），只改 URI().Path() 会让
//	  路由树按未改写的 URL 匹配 ⇒ 落到 SPA 兜底 ⇒ 404。
func DomainAlias() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		p := string(c.Request.URI().Path())
		n := normalizeDomain(p)
		if n == p {
			c.Next(ctx)
			return
		}
		// SetPath 只改 path 段；query string 原样保留。
		c.Request.URI().SetPath(n)
		// SetRequestURI 改写原始请求行（路由树匹配依据），同样保留 query string。
		if qs := string(c.Request.URI().QueryString()); qs != "" {
			c.Request.SetRequestURI(n + "?" + qs)
		} else {
			c.Request.SetRequestURI(n)
		}
		c.Next(ctx)
	}
}
