// Package response 实现 Kuboard 的统一响应信封。
//
// 原实现（Java）：cn.kuboard.model.KuboardResponse
//
//	{ code: int, message: string?, exception: string?, data: T?, timestamp: Date }
//
// 两个必须对齐的细节：
//  1. Jackson 全局配置 default-property-inclusion = NON_NULL
//     ⇒ null 字段**不出现**在 JSON 里；空字符串/0 仍然出现。
//     ⇒ Go 侧不能用普通 string + omitempty（那会把 "" 也吞掉），
//     要改用指针表示「可为 null」，并让 data 用 any（接口非 nil 即输出）。
//  2. 时间格式 yyyy-MM-dd'T'HH:mm:ss.SSSXXX，时区 Asia/Shanghai。
//     Go 的 "2006-01-02T15:04:05.000Z07:00" 与之逐字一致。
package response

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/oekit/logx"
)

// TimeLayout 与 Java 的 SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss.SSSXXX") 一致。
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// Location 固定为 Asia/Shanghai，与原 application.yaml 的
// spring.jackson.time-zone: ${TZ:Asia/Shanghai} 对齐；启动时由 main 按配置
// server.timezone（env TZ 经 pkg/config 统一解析）调用 SetTimezone 覆盖。
var Location = loadLocation()

func loadLocation() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// SetTimezone 设置响应时间戳时区（来自 etc/config.yaml server.timezone / TZ）。
// 非法时区名只告警并保留原值（不阻断启动）。
func SetTimezone(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		logx.Warn("非法时区配置，保留默认时区 Asia/Shanghai", "timezone", name, "err", err)
		return
	}
	Location = loc
}

// AuditRespBodyKey 是审计响应体旁路捕获的上下文键（Emit 写出时存储）。
const AuditRespBodyKey = "kb-audit-resp-body"

// Response 是 KuboardResponse<T> 的 Go 形态。
//
// ⚠️ 字段序对齐原版 KuboardResponse 声明序（Jackson 按声明序序列化）：
// message, exception, code, data, timestamp。
// 错误体 ⇒ {"message":…,"code":…,"timestamp":…}；
// 成功体 message/exception 为 null 被省略 ⇒ {"code":200,"data":…,"timestamp":…}
// （429 全量样本 {"message","exception","code","data","timestamp"} 与
//
//	kick/NotEmpty 错误样本均 message 在前，成功样本 code 在前 ⇒ 此序唯一自洽）。
type Response struct {
	Message   *string `json:"message,omitempty"`
	Exception *string `json:"exception,omitempty"`
	Code      int     `json:"code"`
	Data      any     `json:"data,omitempty"`
	Timestamp string  `json:"timestamp"`
	// Warnings 对齐原版 KuboardResponse.warnings
	// （cn/kuboard/model/KuboardResponse.java:19，声明在 timestamp **之后**
	//  ⇒ Jackson 序列化序里 warnings 是最后一个键）。
	//
	// ⚠️ 必须是**指针**：原版 Jackson 全局 NON_NULL ⇒ 只有显式 setWarnings 的
	// 端点才有这个键；而 AuthorityOptionController.java:63 传的是
	// KuboardAuthorityOptionResult.getWarnings()（默认空 ArrayList，
	// cn/kuboard/auth/model/KuboardAuthorityOptionResult.java:9）
	// ⇒ 该端点必须出现 "warnings":[]。
	//
	// Go 的 omitempty 对**空切片**会整个省略 ⇒ 用指针 + omitempty 才是
	// 「nil ⇒ 键缺席；非 nil（哪怕指向空切片）⇒ 键出现且值为 []」的等价实现。
	Warnings *[]string `json:"warnings,omitempty"`
}

// Page 是 KuboardPage<T> 的 Go 形态（分页信封）。
type Page struct {
	List     any   `json:"list"`
	PageNum  int64 `json:"pageNum"`
	PageSize int64 `json:"pageSize"`
	Total    int64 `json:"total"`
}

// Now 返回按 Kuboard 格式渲染的当前时间戳。
func Now() string {
	return time.Now().In(Location).Format(TimeLayout)
}

// FormatTime 把时间按 Kuboard 格式渲染。
func FormatTime(t time.Time) string {
	return t.In(Location).Format(TimeLayout)
}

// Success 构造成功响应（message 为 null ⇒ 不出现在 JSON 中）。
func Success(data any) Response {
	return Response{Code: consts.StatusOK, Data: data, Timestamp: Now()}
}

// SuccessMessage 构造带 message 的成功响应。
func SuccessMessage(data any, message string) Response {
	msg := message
	return Response{Code: consts.StatusOK, Message: &msg, Data: data, Timestamp: Now()}
}

// Error 构造错误响应（对齐 KuboardResponse.error(code, message)）。
func Error(code int, message string) Response {
	msg := message
	return Response{Code: code, Message: &msg, Timestamp: Now()}
}

// ErrorWithException 构造带 exception 字段的错误响应。
func ErrorWithException(code int, message, exception string) Response {
	msg, ex := message, exception
	return Response{Code: code, Message: &msg, Exception: &ex, Timestamp: Now()}
}

// OK 把成功响应写回 Hertz 上下文。
//
// 头形态对齐原版 KuboardResponse（Jackson 序列化 + 全局过滤器）：
// 安全 6 头 + vary: accept-encoding + content-type: application/json;charset=UTF-8
// + Transfer-Encoding: chunked（黄金 GET /api/cluster.kuboard.cn/v4/cluster [token] 逐字段钉死）。
func OK(c *app.RequestContext, data any) {
	writeEnvelope(c, consts.StatusOK, Success(data), "application/json;charset=UTF-8")
}

// SuccessWithWarnings 构造带 warnings 的成功响应。
//
// 对齐原版 AuthorityOptionController.java:63：
//
//	response.setWarnings(result.getWarnings());
//
// warnings 为 nil 时按**空数组**落键（上游 KuboardAuthorityOptionResult.warnings
// 的默认值就是空 ArrayList，cn/kuboard/auth/model/KuboardAuthorityOptionResult.java:9），
// 即 "warnings":[] 必须出现，不能整个键缺席。
func SuccessWithWarnings(data any, warnings []string) Response {
	w := warnings
	if w == nil {
		w = []string{}
	}
	return Response{Code: consts.StatusOK, Data: data, Timestamp: Now(), Warnings: &w}
}

// OKWithWarnings 把带 warnings 的成功响应写回 Hertz 上下文（头形态与 OK 同）。
//
// 只有**显式**走这个封装的端点才会多出 warnings 键；其它端点仍走 OK ⇒ 键缺席
// （对齐原版 Jackson NON_NULL：只有 setWarnings 的响应才带这个键）。
func OKWithWarnings(c *app.RequestContext, data any, warnings []string) {
	writeEnvelope(c, consts.StatusOK, SuccessWithWarnings(data, warnings), "application/json;charset=UTF-8")
}

// Fail 把错误响应写回 Hertz 上下文。
//
// 原实现：KuboardExceptionHandler 返回 ResponseEntity，HTTP 状态码与 body.code 一致。
// 前端拦截器读的是 body.code，但 HTTP 状态同样要正确。
//
// ⚠️ **头形态与成功响应不同族**（黄金矩阵实测）：
// 原版 KuboardExceptionHandler 用 `ResponseEntity.status(..).contentType(MediaType.APPLICATION_JSON)`
// ⇒ Content-Type 是 **application/json（无 charset）** + `vary: accept-encoding` + chunked；
// 而成功响应（OK）走 Jackson ⇒ `application/json;charset=UTF-8`。
func Fail(c *app.RequestContext, code int, message string) {
	writeEnvelope(c, code, Error(code, message), "application/json")
}

// FailNoContentType 与 Fail 同形，但**不设 Content-Type**。
//
// 原版 WebFlux 的代理 502 路径（KubeApiController.executeAndCache 的
// emitter.send(...) 分支）实测**不带 Content-Type**（对比：全局异常处理器的
// 404/400 都带 application/json）。
//
// 影响面不是洁癖：client-go 的 newUnstructuredResponseError 只在
// isTextResponse（Content-Type 为空或 text/*）时把响应体嵌进错误消息，否则
// 一律 "unknown" ⇒ helm CLI 读到的错误文案会缺掉原版正文。
func FailNoContentType(c *app.RequestContext, code int, message string) {
	writeEnvelope(c, code, Error(code, message), "")
}

// FailData 把带 data 的错误响应写回上下文。
//
// 对齐 LoginService.java:143 的 MfaRequiredException.setData({mfaRequired:true})：
// KuboardExceptionHandler 渲染 KuboardResponse.error(..) 后再 setData ⇒
// 错误体 {"message":…,"code":…,"data":{…},"timestamp":…}。
func FailData(c *app.RequestContext, code int, message string, data any) {
	r := Error(code, message)
	r.Data = data
	writeEnvelope(c, code, r, "application/json")
}

// writeEnvelope 以原版 KuboardResponse 线上形态交付业务 JSON。
//
// ⚠️ 必须用 json.Encoder + SetEscapeHTML(false) 而非 json.Marshal：
// json.Marshal 的 compact 步骤会对自定义 MarshalJSON 的输出**重新**做 HTML 转义
// （& ⇒ \u0026）——orderedmap 的 no-escape 链会被这里毁掉；Jackson 不做 HTML
// 转义 ⇒ 菜单 titleEn "Nodes & Runtime" 之类文案必须原样输出。
func writeEnvelope(c *app.RequestContext, status int, payload Response, ct string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(payload)
	var body []byte
	if err != nil {
		// 序列化失败此前是**完全静默**的：仍按调用方给的成功状态码回一个
		// marshal error 信封（前端按成功处理但 data 缺失），且一行日志都没有
		// ⇒ 线上无法定位是哪个端点、哪个字段不可编码。
		// 这里**只补日志，不改 body**：body 形态属对拍面，是否把 code 改成 500
		// 需要先与原版活体对拍。
		logx.Error("响应体序列化失败",
			"method", string(c.Request.Method()),
			"path", string(c.Request.URI().Path()),
			"status", status,
			"err", err)
		body = []byte(`{"message":"marshal error","code":` + itoa(status) + `,"timestamp":"` + Now() + `"}`)
	} else {
		body = bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	}
	mode, vary := envelopeMode(c)
	Emit(c, Shape{
		Status: status,
		CT:     ct,
		Vary:   vary,
		Body:   body,
		Mode:   mode,
	})
}

// envelopeMode 复刻 KuboardResponse（业务信封）的交付形态与 Vary 口径。
//
// 与 ProblemDetail 同一条规则（见 pkg/problem.emitMode），但**多一条 Vary 口径**：
//
//	GET/OPTIONS   ⇒ chunked + vary: accept-encoding
//	/api/ 写方法  ⇒ Content-Length 交付、**不带 vary**
//	HEAD          ⇒ Content-Length 交付 + vary
//
// 依据（43 集群对照原版 kb-orig v4.3.7.1 实测，2026-12-07）：
//
//	· POST /api/login.kuboard.cn/v4/login 的业务错误（口令错 / 口令非 base64 /
//	  userSource 非法）⇒ 原版「Content-Length + 无 vary」；
//	· 同一个端点的 GET 侧（login-config 200、oidc 503）⇒ 原版「chunked + vary」。
//	⇒ 差异是**方法/路径族**决定的，不是状态码决定的（GET 的 503 也带 vary）。
//	⇒ 修复前本族一律 chunked + vary ⇒ 每个 4xx 业务错误的响应头都与原版不符。
func envelopeMode(c *app.RequestContext) (mode int, vary string) {
	method := string(c.Request.Method())
	if method == "HEAD" {
		return ModeClose, "accept-encoding"
	}
	if method != "GET" && method != "OPTIONS" &&
		strings.HasPrefix(string(c.Request.URI().Path()), "/api/") {
		return ModeClose, ""
	}
	return ModeChunked, "accept-encoding"
}
