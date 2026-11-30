package service

import "github.com/cloudwego/hertz/pkg/app"

// fixJSONBody 设置 JSON 请求体并**补上 Content-Type: application/json**。
//
// ⚠️ 为什么必须补 CT（2026-11-29 记档）：auth / login 域的写端点带
// **Content-Type 门**（原版实测：无 CT + 有体 ⇒ 415
// "Content-Type 'application/octet-stream' is not supported."），
// 而这些夹具原先只 SetBody 不设 CT ⇒ 请求被 415 门拦下 ⇒ 测不到校验分支。
// ⇒ 这是**夹具过期**（判据侧），不是实现错：门的行为已对原版实测钉死。
func fixJSONBody(c *app.RequestContext, body string) {
	c.Request.SetBody([]byte(body))
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))
}
