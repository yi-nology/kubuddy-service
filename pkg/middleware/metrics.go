package middleware

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/obs"
)

// Metrics 入站请求观测中间件（issue #17 判据 1：请求延迟分位）。
//
// ⚠ **只观测、不改语义**：不写响应、不改状态码、不改响应头、不 abort ⇒ 对拍
// 契约零影响（与 AccessLog 同款纪律：只读中间件）。
//
// ⚠ route 用 **FullPath()（注册路由模板）**而不是原始路径 ⇒ 集群 ID /
// pod 名这类高基数字段不会把时间序列打散（未命中路由时为空 ⇒ 归到 other）。
func Metrics() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		c.Next(ctx)
		obs.ObserveRequest(
			string(c.Request.Method()),
			c.FullPath(),
			c.Response.StatusCode(),
			time.Since(start),
		)
	}
}
