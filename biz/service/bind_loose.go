package service

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
)

// ---------------------------------------------------------------------------
// 宽松绑定：按原版 Jackson 的语义绑请求体
// ---------------------------------------------------------------------------
//
// 为什么需要（ISSUE-077，2026-11-29 双侧实测）：
//
//  ① Content-Type 是 application/*+json（非 application/json）时，hz 的绑定
//     **不读 body**（hertz binding/default.go:264-280 只认 MIMEApplicationJSON）
//     ⇒ 复刻侧拿不到任何字段 ⇒ 400 "Invalid request content."；
//     原版 Jackson 支持任意 *+json ⇒ 200。
//     ⇒ 绑定前把 CT 临时改成 application/json，绑完还原。
//  ② Jackson 的 StringDeserializer **允许标量强转**（number/boolean ⇒ 字符串），
//     hz 的 JSON 解码是严格的 ⇒ 400 "Failed to read request"；原版 200。
//     ⇒ 绑定前按目标结构体的字段类型，把 body 里的标量改写成字符串。
//
// ⚠️ 绑完**还原原始 body**：service 层还有直接读原始 body 的路径
// （authRawBody / authCheck*Body），它们必须看到客户端发来的原文。

// BindLoose 绑定请求体，语义对齐原版 Jackson。
func BindLoose(c *app.RequestContext, req any) error {
	// ① query 参数类型转换失败先报（ISSUE-082）：
	// 原版在参数解析期报 MethodArgumentTypeMismatchException
	// → 400 ProblemDetail detail="Failed to convert 'x' with value: 'y'"
	// → 早于 body 绑定（hz 绑定失败可能先报）。
	if err := springQueryConvertTypes(c, req); err != nil {
		return err
	}
	raw := c.Request.Body()
	origCT := string(c.Request.Header.ContentType())
	mime := strings.ToLower(strings.TrimSpace(strings.SplitN(origCT, ";", 2)[0]))
	if mime != "application/json" && !strings.HasSuffix(mime, "+json") {
		// 非 JSON CT：hz 的绑定行为（form/text）与原版差异不在本函数职责内。
		return c.BindAndValidate(req)
	}

	// ① CT 临时改成 application/json（hz 只认它）
	c.Request.Header.SetContentTypeBytes([]byte("application/json"))
	// ② body 按 Jackson 语义改写（标量强转）
	if coerced, ok := jacksonCoerceBody(raw, reflect.TypeOf(req)); ok {
		c.Request.SetBody(coerced)
		c.Request.Header.SetContentLength(len(coerced))
	}
	err := c.BindAndValidate(req)
	// ③ 还原 CT 与 body（service 层要看到原文）
	c.Request.Header.SetContentTypeBytes([]byte(origCT))
	c.Request.SetBody(raw)
	c.Request.Header.SetContentLength(len(raw))
	return err
}

// jacksonCoerceBody 按目标类型改写请求体里「落在 string 字段上的 number/boolean」。
//
// 返回 (新 body, 是否改写)：没改写时返回 ok=false（调用方保留原 body）。
func jacksonCoerceBody(raw []byte, t reflect.Type) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || t == nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	out, changed := jacksonCoerceValue(v, t)
	if !changed {
		return nil, false
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, false
	}
	return b, true
}

// jacksonCoerceValue 按类型递归改写标量（Jackson 的 StringDeserializer 语义）。
func jacksonCoerceValue(v any, t reflect.Type) (any, bool) {
	switch t.Kind() {
	case reflect.Pointer:
		if v == nil {
			return v, false
		}
		return jacksonCoerceValue(v, t.Elem())
	case reflect.Struct:
		m, ok := v.(map[string]any)
		if !ok {
			return v, false
		}
		out := make(map[string]any, len(m))
		changed := false
		for k, val := range m {
			ft, found := jacksonFieldType(t, k)
			if !found {
				out[k] = val
				continue
			}
			nv, ch := jacksonCoerceValue(val, ft)
			out[k] = nv
			changed = changed || ch
		}
		return out, changed
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return v, false
		}
		m, ok := v.(map[string]any)
		if !ok {
			return v, false
		}
		out := make(map[string]any, len(m))
		changed := false
		for k, val := range m {
			nv, ch := jacksonCoerceValue(val, t.Elem())
			out[k] = nv
			changed = changed || ch
		}
		return out, changed
	case reflect.Slice, reflect.Array:
		arr, ok := v.([]any)
		if !ok {
			return v, false
		}
		out := make([]any, 0, len(arr))
		changed := false
		for _, item := range arr {
			nv, ch := jacksonCoerceValue(item, t.Elem())
			out = append(out, nv)
			changed = changed || ch
		}
		return out, changed
	case reflect.String:
		switch tv := v.(type) {
		case json.Number:
			return tv.String(), true
		case bool:
			return strconv.FormatBool(tv), true
		}
		return v, false
	default:
		return v, false
	}
}

// jacksonFieldType 按 json 标签找字段类型（找不到则不 coercion）。
func jacksonFieldType(t reflect.Type, key string) (reflect.Type, bool) {
	for f := range t.Fields() {
		if f.PkgPath != "" {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if name == key || strings.EqualFold(name, key) {
			return f.Type, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// Content-Type 的可解析性判定（对齐 Spring 的 MediaType.parseMediaType）
// ---------------------------------------------------------------------------

// ctMediaTypeParseable 判断 Content-Type 能否被原版解析成 MediaType。
//
// 原版实测（2026-11-29）：
//
//	CT="empty"             ⇒ 415 "Could not parse Content-Type."
//	CT="text"              ⇒ 415 "Could not parse Content-Type."
//	CT="foo/bar"           ⇒ 415 "Content-Type 'foo/bar;charset=UTF-8' is not supported."
//	CT="application/json;;" ⇒ 200（空参数被跳过）
//
// ⇒ 规则：type/subtype 两段都必须非空且是合法 token；参数段不参与判定。
func ctMediaTypeParseable(raw string) bool {
	full := strings.TrimSpace(strings.SplitN(raw, ";", 2)[0])
	i := strings.Index(full, "/")
	if i <= 0 || i == len(full)-1 {
		return false
	}
	return ctToken(full[:i]) && ctToken(full[i+1:])
}

// ctToken 判断是否是 RFC 7230 的 token 字符集。
func ctToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}
