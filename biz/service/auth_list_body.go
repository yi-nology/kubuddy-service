package service

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// ---------------------------------------------------------------------------
// 列表体（@RequestBody List<T>）的请求体解析与校验
//
// 原版只有两个端点用列表体（2026-11-29 实测钉死）：
//
//	POST /api/auth.kuboard.cn/v4/user-group  （List<KuboardUserGroupCreate>）
//	POST /api/auth.kuboard.cn/v4/group-role  （List<KuboardGroupRoleCreate>）
//
// 列表体与「对象体」有**三条不同**的语义（全部实测，勿与对象体混用）：
//
//  1. body 必须是**顶层 JSON 数组**。{"body":[...]} 包裹形态原版 400
//     "Failed to read request"（Jackson 只能把数组读进 List<T>）。
//  2. 元素级 @NotNull 违规 ⇒ **400 + KuboardResponse 信封**（不是 ProblemDetail
//     "Invalid request content."）。⇒ 数组体走的是**方法级校验**
//     （jakarta ConstraintViolationException），对象体走 MVC 级校验
//     （MethodArgumentNotValidException）——**两条不同的失败路径**。
//     消息形如 "createUserGroup.userGroups[0].expiryDate: must not be null"，
//     多字段用 ", " 连接。
//     ⚠️ 原版多字段的**顺序**是 JVM 哈希序、**逐请求漂移**（同一请求连发两次
//     顺序不同）⇒ 本实现按 DTO 声明序输出（语义等价），判据侧必须按**集合**比对。
//  3. Jackson 标量强转：string 目标字段收到 number/boolean ⇒ 转成字符串
//     （{"roleId":1} ⇒ "1" ⇒ 落到业务错误「角色【1】未找到」）；
//     收到 object/array ⇒ 不可读（400 "Failed to read request"）。
// ---------------------------------------------------------------------------

// authListBody 解析列表体请求体，返回**顶层数组的元素**（元素保持原样）。
//
// 返回 (元素列表, 可读)：可读=false ⇒ 原版 HttpMessageNotReadableException
// ⇒ 400 ProblemDetail "Failed to read request"。
func authListBody(c *app.RequestContext) ([]any, bool) {
	raw := bytes.TrimSpace(c.Request.Body())
	if len(raw) == 0 {
		return nil, false
	}
	var arr []any
	if err := jsonUnmarshal(raw, &arr); err != nil {
		return nil, false
	}
	// 顶层 `null`：Go 解成 nil slice 不报错，但原版 Jackson @RequestBody List
	// 把 body null 当不可读 ⇒ 400 ProblemDetail "Failed to read request"。
	if arr == nil {
		return nil, false
	}
	return arr, true
}

// authListString 取列表元素的字符串字段（Jackson 标量强转）。
//
// 返回 (值, 是否为 null, 是否可读)：
//   - 字段缺失 / 值为 null ⇒ ("", true, true) ⇒ 触发 @NotNull 违规
//   - string ⇒ 原值
//   - number / boolean ⇒ 强转成字符串（Jackson 默认行为）
//   - object / array ⇒ ("", false, false) 不可读 ⇒ 400 "Failed to read request"
func authListString(item map[string]any, name string) (string, bool, bool) {
	v, ok := item[name]
	if !ok {
		return "", true, true
	}
	switch t := v.(type) {
	case nil:
		return "", true, true
	case string:
		return t, false, true
	case bool:
		return strconv.FormatBool(t), false, true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), false, true
	case json.Number:
		return t.String(), false, true
	default:
		return "", false, false
	}
}

// authListDate 取列表元素的日期字段（Java java.util.Date + Jackson）。
//
// Jackson 的 Date 反序列化接受 ISO-8601 字符串与 epoch 毫秒数字；
// 其它形态（"2030-01-01"、坏日期串）⇒ HttpMessageNotReadableException
// ⇒ 400 "Failed to read request"。
func authListDate(item map[string]any, name string) (string, bool, bool) {
	v, ok := item[name]
	if !ok {
		return "", true, true
	}
	switch t := v.(type) {
	case nil:
		return "", true, true
	case string:
		parsed, ok := authListParseDate(t)
		if !ok {
			return "", false, false
		}
		return parsed, false, true
	case float64:
		return authListEpochMillis(int64(t)), false, true
	case json.Number:
		ms, err := t.Int64()
		if err != nil {
			return "", false, false
		}
		return authListEpochMillis(ms), false, true
	default:
		return "", false, false
	}
}

// authListDateLayouts 是原版 **确实接受**的日期串形态（实测钉死）。
//
// 原版实测（2026-11-29，多轮复跑）：
//
//	"2030-01-01T00:00:00.000Z"      ⇒ 接受
//	"2030-01-01T00:00:00.000+08:00" ⇒ 接受
//	"2030-01-01T00:00:00Z"（无毫秒） ⇒ **拒绝**（400 Failed to read request）
//	"2030-01-01T00:00:00.000"（无时区）⇒ **拒绝**
//	"2030-01-01"（仅日期）            ⇒ **拒绝**
//
// ⇒ 只认「带毫秒 + 带时区」这一种 ISO 形态（= authDateLayout）。
//
// ⚠️ epoch 毫秒（1893456000000）：原版**时通时不通**（同一请求连发三次接受、
// 放进批量里又拒绝）⇒ 原版 Jackson 侧的 DateFormat 非线程安全（共享可变状态）
// ⇒ 该形态**不进差分门**（会假红），但实现侧按 Jackson 文档语义接受。
var authListDateLayouts = []string{
	authDateLayout,
}

// authListParseDate 解析 ISO-8601 日期串，**归一化**成 Kuboard 的日期格式。
//
// 归一化是必需的：下游 authParseDateOrZero 只认 authDateLayout（带毫秒），
// 而 Jackson 接受不带毫秒的形态（"2030-01-01T00:00:00Z"）⇒ 不归一化会退化成零值时间。
func authListParseDate(v string) (string, bool) {
	for _, layout := range authListDateLayouts {
		if t, err := time.Parse(layout, v); err == nil {
			return t.In(response.Location).Format(authDateLayout), true
		}
	}
	return "", false
}

// authListEpochMillis 把 epoch 毫秒渲染成 Kuboard 的日期格式。
func authListEpochMillis(ms int64) string {
	return time.UnixMilli(ms).In(response.Location).Format(authDateLayout)
}

// authListNotNullFail 输出列表体的 @NotNull 校验失败（400 + KuboardResponse 信封）。
//
// 原版：数组体走方法级校验 ⇒ KuboardExceptionHandler.handleConstraintViolationException
// ⇒ 400 + 信封，message = "<方法名>.<参数名>[i].<字段>: must not be null"。
func authListNotNullFail(c *app.RequestContext, method, param string, violations []string) {
	response.Fail(c, 400, strings.Join(violations, ", "))
}

// authListViolation 拼一条 Spring 风格的校验违规文案。
func authListViolation(method, param string, index int, field string) string {
	return method + "." + param + "[" + strconv.Itoa(index) + "]." + field + ": must not be null"
}

// authListNullElementMsg 复刻原版「元素为 null ⇒ 服务层解引用 NPE ⇒ 500」。
//
// 原版数组体里出现 null 元素时：校验阶段跳过（HV 忽略 null 元素）⇒ 进入服务层
// ⇒ 首次解引用即 NPE ⇒ 500 + KuboardResponse 信封（message 为 JVM 的 NPE 文案）。
func authListNullElementMsg(dto, getter string) string {
	return "Cannot invoke \"cn.kuboard.auth.model." + dto + "." + getter +
		"()\" because \"create\" is null"
}
