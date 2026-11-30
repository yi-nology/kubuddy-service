package service

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/problem"
)

// ---------------------------------------------------------------------------
// query 参数的 Spring 绑定语义
// ---------------------------------------------------------------------------
//
// 2026-11-29 第十一轮盘点的实测结论（原版 Spring 的行为是唯一真相）：
//
//  ① 空值语义
//     · 空串对 **String** 目标 ⇒ 保留空串（不判 missing）
//       （实测 GET /cluster-cache/cache-status?apiGroup= ⇒ 原版 200）
//     · 空串对**非 String 的标量目标**（枚举/日期/数字/布尔）⇒ 判 **missing**
//       ⇒ 400 "Required parameter 'x' is not present."
//       （实测 GET /audit-event?startTime= ⇒ 原版 400 missing；
//         GET /authority-option?type= ⇒ 原版 400 missing）
//     · 空串对 **List** 目标 ⇒ 绑成**空列表**（不是 missing）
//       （实测 DELETE /group-role?uid= ⇒ 原版 200、删 0 行）
//
//  ② 类型转换失败 ⇒ MethodArgumentTypeMismatchException
//     ⇒ 400 ProblemDetail detail="Failed to convert 'x' with value: 'y'"
//
//  ③ 类型转换发生在**参数解析期**，早于方法级约束校验（@Min/@Max）
//     ⇒ 同一请求既有坏类型又有越界时，原版先报类型错。
//
//  ④ 单值 vs 多值：Spring 对多值参数绑到标量时**取第一个**
//     （实测 ?namespaced=false&namespaced=maybe ⇒ 原版 200）
//     ⇒ 类型校验只对单值生效。
//
// 参数规格（类型/required/枚举取值/日期格式/@Min/@Max）来自
// biz/service/query_spec_gen.go（tools/gen_query_spec.py 从 Java 源码生成）。

// QueryParamMissing 判定「必填 query 参数缺失」。
//
// routeKey 是「控制器.方法」（与 service.Invoke 的 key 同形）。
func QueryParamMissing(c *app.RequestContext, routeKey, name string) bool {
	args := c.Request.URI().QueryArgs()
	if !args.Has(name) {
		return true
	}
	ps, ok := queryParamSpecOf(routeKey, name)
	if !ok {
		// 无规格 ⇒ 保守按「存在即不缺失」处理。
		return false
	}
	vals := args.PeekAll(name)
	if len(vals) != 1 || len(vals[0]) != 0 {
		return false
	}
	switch ps.Kind {
	case queryKindString, queryKindList:
		// String 目标保留空串；List 目标绑成空列表 ⇒ 都不算 missing。
		return false
	}
	return true
}

// queryParamSpecOf 取某路由某参数的规格。
func queryParamSpecOf(routeKey, name string) (queryParamSpec, bool) {
	m, ok := queryParamSpecs[routeKey]
	if !ok {
		return queryParamSpec{}, false
	}
	ps, ok := m[name]
	return ps, ok
}

// springQueryValidateRange 按 @Min/@Max 做**方法级约束校验**。
//
// 原版控制器类带 @Validated ⇒ 参数上的 @Min/@Max 由
// MethodValidationInterceptor 在**方法调用前**校验 ⇒ ConstraintViolationException
// ⇒ 400，Spring 默认消息形如：
//
//	listPlans.pageSize: must be less than or equal to 100
//	listPlans.pageNum:  must be greater than or equal to 1
//
// 顺序：参数绑定（含类型转换）早于约束校验（ISSUE-082 已确立）⇒ 本函数
// 落在 Invoke（绑定之后、业务实现之前）。
//
// 多参数同时越界时，原版把违规装进 HashSet ⇒ 报文顺序是**哈希序**、
// 不可复刻（实测 listAuditEvent 为 pageNum,pageSize；listPlans 为
// pageSize,pageNum）。复刻按**声明顺序**输出，探针按集合比对。
func springQueryValidateRange(c *app.RequestContext, routeKey string) error {
	spec, ok := queryParamSpecs[routeKey]
	if !ok {
		return nil
	}
	order, ok := queryParamOrder[routeKey]
	if !ok {
		return nil
	}
	method := queryMethodName(routeKey)
	args := c.Request.URI().QueryArgs()
	var violations []string
	for _, name := range order {
		ps, ok := spec[name]
		if !ok || (!ps.HasMin && !ps.HasMax) {
			continue
		}
		vals := args.PeekAll(name)
		if len(vals) == 0 {
			// 未传 ⇒ 用默认值；原版的默认值都在约束范围内。
			continue
		}
		v, err := strconv.ParseInt(string(vals[0]), 10, 64)
		if err != nil {
			// 类型转换失败已在绑定期报（ISSUE-082）⇒ 这里不重复。
			continue
		}
		if ps.HasMin && v < ps.Min {
			violations = append(violations, method+"."+name+": must be greater than or equal to "+strconv.FormatInt(ps.Min, 10))
		}
		if ps.HasMax && v > ps.Max {
			violations = append(violations, method+"."+name+": must be less than or equal to "+strconv.FormatInt(ps.Max, 10))
		}
	}
	if len(violations) == 0 {
		return nil
	}
	return errors.New(strings.Join(violations, ", "))
}

// queryMethodName 取路由 key 里的原 Java 方法名（"ChangePlanController.listPlans"
// ⇒ "listPlans"）—— Spring 的约束文案用的是方法名，不是控制器名。
func queryMethodName(routeKey string) string {
	if _, after, ok := strings.CutLast(routeKey, "."); ok {
		return after
	}
	return routeKey
}

// springQueryConvertSpec 按规格做类型转换校验（枚举/日期）。
//
// 按**声明顺序**遍历（queryParamOrder）：原版 Spring 按参数声明顺序解析，
// 多个参数同时非法时只报第一个 ⇒ 复刻必须报同一个，否则两侧文案不同。
func springQueryConvertSpec(c *app.RequestContext, routeKey string) error {
	spec, ok := queryParamSpecs[routeKey]
	if !ok {
		return nil
	}
	order, ok := queryParamOrder[routeKey]
	if !ok {
		return nil
	}
	args := c.Request.URI().QueryArgs()
	for _, name := range order {
		ps, ok := spec[name]
		if !ok {
			continue
		}
		vals := args.PeekAll(name)
		if len(vals) != 1 {
			// 0 个 ⇒ 未传（交给必填校验）；多个 ⇒ Spring 取第一个，不校验。
			continue
		}
		raw := string(vals[0])
		switch ps.Kind {
		case queryKindEnum:
			if !queryEnumContains(ps.Enum, raw) {
				return &problem.QueryConvertError{
					Detail: "Failed to convert '" + name + "' with value: '" + raw + "'",
				}
			}
		case queryKindDate:
			if ps.DateLayout == "" {
				continue
			}
			if _, err := time.Parse(ps.DateLayout, raw); err != nil {
				return &problem.QueryConvertError{
					Detail: "Failed to convert '" + name + "' with value: '" + raw + "'",
				}
			}
		}
	}
	return nil
}

// queryEnumContains 判断取值是否在枚举的合法取值里。
func queryEnumContains(values []string, v string) bool {
	if len(values) == 0 {
		return true
	}
	return slices.Contains(values, v)
}

// springQueryConvertTypes 按 Go 目标类型做转换校验（数字/布尔）。
//
// 枚举与日期的校验走 springQueryConvertSpec（需要 Java 侧的类型规格），
// 数字与布尔的目标类型在 Go 结构体里就是数字/布尔 ⇒ 这里按结构体判定。
//
// 只校验**单值**：Spring 对多值参数绑到标量时取第一个（实测原版 200）。
func springQueryConvertTypes(c *app.RequestContext, req any) error {
	v := reflect.ValueOf(req)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return nil
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		return nil
	}
	t := v.Type()
	args := c.Request.URI().QueryArgs()
	for f := range t.Fields() {
		name := springQueryFieldName(f)
		if name == "" {
			continue
		}
		vals := args.PeekAll(name)
		if len(vals) != 1 {
			continue
		}
		switch f.Type.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if !springParsableInt(string(vals[0])) {
				return &problem.QueryConvertError{
					Detail: "Failed to convert '" + name + "' with value: '" + string(vals[0]) + "'",
				}
			}
		case reflect.Bool:
			if s := string(vals[0]); s != "true" && s != "false" {
				return &problem.QueryConvertError{
					Detail: "Failed to convert '" + name + "' with value: '" + s + "'",
				}
			}
		}
	}
	return nil
}

// springParsableInt 判断字符串能否按 Spring 的方式转成整数。
//
// Spring 用 StringToNumberConverterFactory ⇒ 走 Long.parseLong /
// Integer.parseInt 的严格语义（不接受 "1.5"、""、" 1"）。
func springParsableInt(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// springListQueryFix 把 hertz 的 query 绑定结果修正为 Spring 的列表语义。
//
//   - 单个空串 ⇒ **空列表**（Spring：空串 ⇒ commaDelimitedListToStringArray("") ⇒ 空）
//   - 单个非空值 ⇒ **按逗号切分**（Spring 的 StringToCollectionConverter）
//   - 多个值 ⇒ 原样保留（元素不再切分）
//
// 落点在 Invoke（统一派发点）：所有路由的请求结构体都经过它。
func springListQueryFix(c *app.RequestContext, req any) {
	v := reflect.ValueOf(req)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		return
	}
	t := v.Type()
	args := c.Request.URI().QueryArgs()
	for f := range t.Fields() {
		if f.Type.Kind() != reflect.Slice || f.Type.Elem().Kind() != reflect.String {
			continue
		}
		name := springQueryFieldName(f)
		if name == "" {
			continue
		}
		vals := args.PeekAll(name)
		if len(vals) != 1 {
			continue
		}
		fv := v.FieldByName(f.Name)
		if !fv.CanSet() {
			continue
		}
		raw := string(vals[0])
		if raw == "" {
			fv.Set(reflect.MakeSlice(f.Type, 0, 0))
			continue
		}
		parts := strings.Split(raw, ",")
		out := reflect.MakeSlice(f.Type, 0, len(parts))
		for _, p := range parts {
			out = reflect.Append(out, reflect.ValueOf(p))
		}
		fv.Set(out)
	}
}

// springQueryFieldName 取字段的 query 参数名：优先 query tag，其次字段名。
func springQueryFieldName(f reflect.StructField) string {
	if tag, ok := f.Tag.Lookup("query"); ok {
		name := strings.TrimSpace(strings.Split(tag, ",")[0])
		if name != "" {
			return name
		}
	}
	return f.Name
}
