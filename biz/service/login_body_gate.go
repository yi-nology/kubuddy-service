package service

// 登录端点的 body 绑定（对齐原版 v4.3.7.1 的实测口径）。
//
// 为什么登录端点与其他 @RequestBody 端点不同：
//	43 集群对拍（对照原版 kb-orig v4.3.7.1）实测 ——
//	  · body 是 **非 JSON 对象**（null / 数字 / 字符串 / 数组）⇒ **白标 500**；
//	  · body 里字段类型与 DTO 不符（number 落在 string 字段上）⇒ **白标 500**；
//	  · body 是合法 JSON 对象但字段值非法（缺 password / username 为空）⇒ **400**（KuboardResponse）；
//	  · body 合法且字段齐全但口令错 ⇒ **401**。
//	即「**解析/类型绑定失败 ⇒ 500，只有 @Valid 语义失败才是 400**」。
//
//	⚠️ 判定顺序在 Content-Type 门**之前**（原版实测）：
//	  ct=text/plain + 非法 JSON ⇒ 500；ct=text/plain + 合法 JSON ⇒ 415。
//	所以 body 判定在前，CT 门仍由 service 层 login() 的既有分支负责。
//
// 为什么不直接在 handler 里判 415：原版对「非 JSON 的 CT」返回的是
// ProblemDetail 415（实测逐字一致），与 body 判定是两条独立分支。

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
)

// loginPath 是登录端点的路径（原版白标 500 的 path 字段取它）。
const loginPath = "/api/login.kuboard.cn/v4/login"

// ErrLoginBodyNotBindable 表示登录 body 无法按原版口径绑定（⇒ 白标 500）。
var ErrLoginBodyNotBindable = errors.New("login body is not bindable")

// CheckLoginBody 判定登录 body 是否能按原版口径绑定。
//
// 空体返回 nil（由 service 层既有分支出白标 500）。
func CheckLoginBody(c *app.RequestContext) error {
	trimmed := bytes.TrimSpace(c.Request.Body())
	if len(trimmed) == 0 {
		return nil
	}
	// 原版把 body 当**对象**读：null / 数字 / 字符串 / 数组都不是对象 ⇒ 绑定失败。
	if trimmed[0] != '{' {
		return ErrLoginBodyNotBindable
	}
	// 字段类型必须与 DTO 一致：number 落在 string 字段上，原版登录端点报 500
	// （不做 Jackson 的标量强转 —— 其它端点的强转口径不变，仍走 jacksonCoerceBody）。
	var probe login.LoginControllerLoginReq
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return err
	}
	return nil
}

// BindLoginBody 绑定登录 body。失败时**按原版口径直接写响应**并返回 false。
//
// 返回 false 表示响应已经写完，调用方不要再写。
func BindLoginBody(c *app.RequestContext, req *login.LoginControllerLoginReq) bool {
	// body 解析/类型不符 ⇒ 白标 500（原版实测，见本文件头）。
	if err := CheckLoginBody(c); err != nil {
		white500(c, loginPath)
		return false
	}
	if err := BindLoose(c, req); err != nil {
		// query 参数类型转换失败 ⇒ 原版 MethodArgumentTypeMismatchException
		// ⇒ 400 ProblemDetail detail=Failed to convert 'x' with value: 'y'
		//（ISSUE-082 实测）
		if qe, ok := problem.AsQueryConvertError(err); ok {
			problem.BadRequest(c, qe.Detail)
			return false
		}
		// body 形态/类型不可绑定 ⇒ 原版登录端点 ⇒ 白标 500（同上实测口径）
		white500(c, loginPath)
		return false
	}
	return true
}
