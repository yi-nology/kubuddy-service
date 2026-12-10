package service

import (
	"bufio"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Thrift IDL → JSON Schema（OpenAPI 的 components.schemas）。
//
// 为什么需要这层：路由元数据只给了「参数类型名」（如 KuboardUserSpec），
// 文档里若不展开成员，Swagger UI 的请求体模型与响应示例都是空的（原版 springdoc
// 会把 DTO 的每个字段都反射出来）。
//
// 解析范围**只覆盖本仓 IDL 实际用到的写法**（tools/gen_thrift_idl.py 产出，形态固定）：
//
//	struct Name {
//	  1: string controllerName,
//	  2: model.AvailableCheck availableCheck,     // 跨文件引用
//	  3: list<string> resources (api.query = "resources");   // 尾随注解
//	}
//
// 没有 enum 声明、没有 union/exception/service 块（已在 IDL 里核对过）。
// 解析不了的行直接跳过并计数，由测试盯住「跳过数」，避免静默丢字段。

// thriftField 是结构体字段。
type thriftField struct {
	Name     string
	Type     string
	Required bool
	// AnyOf 是 `(api.anyof = "A|B")` 注解里的候选类型名。
	//
	// Java 侧 `@Schema(anyOf = {ConfigAudit.class, …})` 描述的是多态字段
	// （同一个 data 可能是 10 种配置之一）；thrift 类型系统没有多态，只能靠注解
	// 把这层信息带到 OpenAPI，否则字段会退化成 string，调用方看不出实际结构。
	AnyOf []string
	// Format 是 `(api.format = "date-time")`：thrift 侧日期统一是 string，
	// 原始语义（Java Date/LocalDateTime）只能靠注解保留。
	Format string
	// Any 表示 Java 侧是 Object（OpenAPI 里是空 schema）。
	Any bool
	// AnyValue 表示 Map 的值是 Object（additionalProperties 为空 schema）。
	AnyValue bool
	// Desc 是 `(api.desc = "…")`：@Schema(description=…) 的文案。
	Desc string
	// Enum 是 `(api.enum = "a|b")`：Java 枚举的取值列表（Jackson 按 name() 序列化）。
	Enum []string
	// Cons 是 `(api.constraint_<key> = "<val>")` 收集到的校验约束
	// （minLength/maxLength/minimum/maximum/example）。
	Cons map[string]string
}

// thriftStruct 是解析出的结构体。
type thriftStruct struct {
	Fields []thriftField
	Name   string
	// Desc 是结构体级 `(api.desc = "…")`（类级 @Schema(description)）
	Desc string
}

var (
	thriftStructStart = regexp.MustCompile(`^struct\s+(\w+)\s*\{\s*$`)
	thriftFieldLine   = regexp.MustCompile(`^(\d+):\s+(.*)$`)
	// 注解必须**贪婪**匹配到行尾的最后一个 ')'：`[^)]*` 会在注解值含括号时
	// 提前截断（实测 api.desc = "…SHA1(userId|clientName)…" 把后半段留进了字段名）。
	thriftAnnotation = regexp.MustCompile(`\s*\(.*\)\s*[,;]?\s*$`)
	// 注解本体（用于取 api.anyof 等元信息）
	thriftAnnotationBody = regexp.MustCompile(`\((.*)\)\s*[,;]?\s*$`)
	thriftAnyOf          = regexp.MustCompile(`api\.anyof\s*=\s*"([^"]*)"`)
	thriftFormat         = regexp.MustCompile(`api\.format\s*=\s*"([^"]*)"`)
	thriftAnyFlag        = regexp.MustCompile(`api\.any\s*=\s*"1"`)
	thriftAnyValueFlag   = regexp.MustCompile(`api\.anyvalue\s*=\s*"1"`)
	// 描述里可能有转义的双引号（原版文案里就有 "api" 这种），正则要容忍 \"
	thriftDesc           = regexp.MustCompile(`api\.desc\s*=\s*"((?:[^"\\]|\\.)*)"`)
	thriftEnum           = regexp.MustCompile(`api\.enum\s*=\s*"([^"]*)"`)
	thriftConstraint     = regexp.MustCompile(`api\.constraint_(\w+)\s*=\s*"([^"]*)"`)
	// 生成器会给每个路由造一个 <Controller>_<method>_req 结构体，内容是**方法参数集合**
	// （query/path/header/json 混在一起，部分为空）。它不是 DTO：OpenAPI 里同一批字段
	// 已经在 parameters / requestBody 里表达过，放进 components.schemas 只会得到
	// 「永远不被引用」的空壳（实测 185 个、$ref 命中 0）⇒ 排除。
	thriftGeneratedReq = regexp.MustCompile(`^\w+_req$`)
	// 分页具体化副本：生成器把 KuboardPage<T> 实例化成 KuboardPage_KuboardCluster。
	// swagger 层已按原版命名另生成一份（KubuddyPageKubuddyCluster / 信封
	// KubuddyResponseKubuddyPageKubuddyCluster），IDL 里的副本无人引用 ⇒ 排除，
	// 否则 components.schemas 会比原版多 10 个重复模型。
	thriftPageCopy = regexp.MustCompile(`^\w+Page_\w+$`)
)

// isGeneratedPageCopy 报告结构体是否是分页包装的具体化副本。
func isGeneratedPageCopy(name string) bool {
	return thriftPageCopy.MatchString(name)
}

// IsGeneratedReqStruct 报告结构体名是否是生成器造出来的「方法参数集合」。
func IsGeneratedReqStruct(name string) bool {
	return thriftGeneratedReq.MatchString(name)
}

// thriftKnownSet 返回可被 $ref 引用的结构体名集合。
//
// 必须与 buildComponentSchemas 的口径一致：引用到未输出的 schema 会让 Swagger UI
// 报 "Could not resolve reference"。
func thriftKnownSet(structs map[string]thriftStruct) map[string]bool {
	known := make(map[string]bool, len(structs))
	for name := range structs {
		if IsGeneratedReqStruct(name) || isGeneratedPageCopy(name) {
			continue
		}
		known[name] = true
	}
	return known
}

// ParseThriftStructs 解析 embed 进来的全部 .thrift，返回「结构体名 → 定义」。
//
// 结构体名在 14 个文件里**没有重名**（353 个，已核对），因此可以直接用裸名做 key，
// 也就能让 components.schemas 用稳定名字引用。
func ParseThriftStructs(fsys fs.FS) (map[string]thriftStruct, int, error) {
	entries, err := fs.Glob(fsys, "*.thrift")
	if err != nil {
		return nil, 0, fmt.Errorf("枚举 IDL 文件失败: %w", err)
	}
	sort.Strings(entries)

	out := map[string]thriftStruct{}
	skipped := 0

	for _, name := range entries {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, 0, fmt.Errorf("读取 %s 失败: %w", name, err)
		}
		var cur *thriftStruct
		sc := bufio.NewScanner(strings.NewReader(string(data)))
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
				continue
			}
			if m := thriftStructStart.FindStringSubmatch(line); m != nil {
				// 不能用 &out[name]（map 元素不可取址）⇒ 先建局部变量，遇到 `}` 再回写
				cur = &thriftStruct{Name: m[1]}
				continue
			}
			if cur == nil {
				continue
			}
			if strings.HasPrefix(line, "}") {
				// 结构体注解写在右花括号后：`} (api.desc = "…")`
				if am := thriftAnnotationBody.FindStringSubmatch(line[1:]); am != nil {
					cur.Desc = unescapeAnnot(firstGroup(thriftDesc, am[1]))
				}
				out[cur.Name] = *cur
				cur = nil
				continue
			}
			if strings.HasPrefix(line, "include ") || strings.HasPrefix(line, "namespace ") {
				continue
			}
			m := thriftFieldLine.FindStringSubmatch(line)
			if m == nil {
				skipped++
				continue
			}
			rawField := m[2]
			var annBody string
			if am := thriftAnnotationBody.FindStringSubmatch(rawField); am != nil {
				annBody = am[1]
			}
			body := thriftAnnotation.ReplaceAllString(rawField, "")
			body = strings.TrimSuffix(strings.TrimSuffix(body, ","), ";")
			body = strings.TrimSpace(body)

			required := false
			if strings.HasPrefix(body, "required ") {
				required = true
				body = strings.TrimSpace(strings.TrimPrefix(body, "required "))
			} else if strings.HasPrefix(body, "optional ") {
				body = strings.TrimSpace(strings.TrimPrefix(body, "optional "))
			}
			// 字段名是最后一个空白分隔的 token；其余整体是类型（类型里可能含空格，
			// 例如 map<string, model.X>）
			idx := strings.LastIndexAny(body, " \t")
			if idx <= 0 {
				skipped++
				continue
			}
			typ := strings.TrimSpace(body[:idx])
			fname := strings.TrimSpace(body[idx+1:])
			if typ == "" || fname == "" {
				skipped++
				continue
			}
			cur.Fields = append(cur.Fields, thriftField{
				Name:     fname,
				Type:     typ,
				Required: required,
				AnyOf:    parseThriftAnyOf(annBody),
				Format:   firstGroup(thriftFormat, annBody),
				Any:      thriftAnyFlag.MatchString(annBody),
				AnyValue: thriftAnyValueFlag.MatchString(annBody),
				Desc:     unescapeAnnot(firstGroup(thriftDesc, annBody)),
				Enum:     splitPipe(firstGroup(thriftEnum, annBody)),
				Cons:     parseConstraints(annBody),
			})
		}
		if err := sc.Err(); err != nil {
			return nil, 0, fmt.Errorf("扫描 %s 失败: %w", name, err)
		}
		if cur != nil { // 文件末尾未闭合（不应发生）：仍然收下，别静默丢
			out[cur.Name] = *cur
		}
	}
	return out, skipped, nil
}

// thriftSchema 把 thrift 类型映射成 JSON Schema；struct 引用落成 $ref。
//
// known 是结构体名集合：命中才生成 $ref，避免引用到不存在的 schema（那会让
// Swagger UI 报「Could not resolve reference」）。
func thriftSchema(typ string, known map[string]bool) map[string]any {
	return thriftSchemaAny(typ, known, false)
}

// thriftSchemaAny 在 thriftSchema 之上支持「Map 的值是任意类型」（Java 的 Map<*, Object>）。
//
// thrift 表达不了 any，生成器只能落成 map<string,string> 并在字段上标 (api.anyvalue)；
// 这里按标记把（可能嵌在 list 里的）map 的 additionalProperties 换成空 schema。
func thriftSchemaAny(typ string, known map[string]bool, anyValue bool) map[string]any {
	t := strings.TrimSpace(typ)
	switch t {
	case "string", "binary", "uuid":
		if t == "binary" {
			return map[string]any{"type": "string", "format": "byte"}
		}
		return map[string]any{"type": "string"}
	case "bool":
		return map[string]any{"type": "boolean"}
	case "byte", "i8", "i16", "i32":
		return map[string]any{"type": "integer", "format": "int32"}
	case "i64":
		return map[string]any{"type": "integer", "format": "int64"}
	case "double":
		// 原版 springdoc 对 Java 的 double/Double 给 {"type":"number","format":"double"}
		return map[string]any{"type": "number", "format": "double"}
	}
	if inner, ok := containerArg(t, "list"); ok {
		return map[string]any{"type": "array", "items": thriftSchemaAny(inner, known, anyValue)}
	}
	if inner, ok := containerArg(t, "set"); ok {
		return map[string]any{"type": "array", "items": thriftSchemaAny(inner, known, anyValue), "uniqueItems": true}
	}
	if _, v, ok := thriftMapArgs(t); ok {
		if anyValue {
			return map[string]any{"type": "object", "additionalProperties": map[string]any{}}
		}
		// 值类型必须解析：map<string,K8sCapabilityEntry> 漏了这层，
		// K8sCapabilityEntry 就成了「有定义但零引用」的白模型。
		return map[string]any{"type": "object", "additionalProperties": thriftSchemaAny(v, known, anyValue)}
	}
	if t == "map" || strings.HasPrefix(t, "map<") {
		return map[string]any{"type": "object", "additionalProperties": true}
	}
	// struct 引用：去掉 model. 这类包前缀
	base := t
	if i := strings.LastIndex(base, "."); i >= 0 {
		base = base[i+1:]
	}
	if known[base] {
		return map[string]any{"$ref": "#/components/schemas/" + base}
	}
	return map[string]any{"type": "object", "description": t}
}

// firstGroup 返回正则第一个捕获组，未命中返回空串。
func firstGroup(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

// anyOfSchema 把候选类型落成 OpenAPI 的 anyOf（与原版 springdoc 对
// @Schema(anyOf=…) 的输出同形）。未在 components 里登记的类型退化成正文字描述，
// 不生成悬空 $ref。
func anyOfSchema(names []string, known map[string]bool) map[string]any {
	refs := make([]any, 0, len(names))
	for _, n := range names {
		if name, ok := resolveStructName(n, known); ok {
			refs = append(refs, map[string]any{"$ref": "#/components/schemas/" + name})
		} else {
			refs = append(refs, map[string]any{"type": "object", "description": n})
		}
	}
	if len(refs) == 0 {
		return map[string]any{}
	}
	return map[string]any{"anyOf": refs}
}

// parseConstraints 收集 `(api.constraint_<key> = "<value>")`。
func parseConstraints(ann string) map[string]string {
	out := map[string]string{}
	for _, m := range thriftConstraint.FindAllStringSubmatch(ann, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// applyConstraint 把约束值按 schema 的类型落到字段上（integer/number/boolean 要转成数字/布尔）。
func applyConstraint(sch map[string]any, key, val string) {
	if sch == nil {
		return
	}
	switch key {
	case "minLength", "maxLength", "minimum", "maximum":
		if n, err := strconv.Atoi(val); err == nil {
			sch[key] = n
		} else if fv, err := strconv.ParseFloat(val, 64); err == nil {
			sch[key] = fv
		}
	case "default":
		switch sch["type"] {
		case "integer":
			if n, err := strconv.Atoi(val); err == nil {
				sch[key] = n
				return
			}
		case "number":
			if fv, err := strconv.ParseFloat(val, 64); err == nil {
				sch[key] = fv
				return
			}
		case "boolean":
			sch[key] = val == "true"
			return
		}
		sch[key] = val
	case "example":
		switch sch["type"] {
		case "integer":
			if n, err := strconv.Atoi(val); err == nil {
				sch[key] = n
				return
			}
		case "number":
			if fv, err := strconv.ParseFloat(val, 64); err == nil {
				sch[key] = fv
				return
			}
		case "boolean":
			sch[key] = val == "true"
			return
		}
		sch[key] = val
	}
}

// unescapeAnnot 还原 thrift 注解字面量里的转义（\\" 与 \\\\）。
func unescapeAnnot(s string) string {
	// 顺序：先还原反斜杠对，再还原转义引号 —— 否则两段式转义还原不干净
	s = strings.ReplaceAll(s, `\\`, `\`)
	s = strings.ReplaceAll(s, `\"`, `"`)
	return s
}

// splitPipe 拆 "a|b|c"（空串返回 nil）。
func splitPipe(s string) []string {
	if s == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(s, "|") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseThriftAnyOf 取出 `(api.anyof = "A|B")` 里的候选类型名。
func parseThriftAnyOf(ann string) []string {
	if ann == "" {
		return nil
	}
	m := thriftAnyOf.FindStringSubmatch(ann)
	if m == nil {
		return nil
	}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(m[1], "|") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// thriftMapArgs 拆出 thrift 的 map<K,V>（小写 map，与 Java 的 Map 区分）。
func thriftMapArgs(t string) (string, string, bool) {
	inner, ok := genericBody(t, "map")
	if !ok {
		return "", "", false
	}
	parts := splitTypeArgs(inner)
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func containerArg(t, outer string) (string, bool) {
	prefix := outer + "<"
	if !strings.HasPrefix(t, prefix) || !strings.HasSuffix(t, ">") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(t, prefix), ">")), true
}

// buildComponentSchemas 把全部结构体转成 components.schemas。
func buildComponentSchemas(structs map[string]thriftStruct) map[string]any {
	known := thriftKnownSet(structs)
	names := make([]string, 0, len(known))
	for name := range known {
		names = append(names, name)
	}
	sort.Strings(names)

	schemas := make(map[string]any, len(names))
	for _, name := range names {
		st := structs[name]
		if len(st.Fields) == 0 {
			// 空结构体：原版 springdoc 对 StreamingResponseBody 输出空 schema（{}）
			schemas[name] = map[string]any{}
			continue
		}
		props := make(map[string]any, len(st.Fields))
		required := make([]string, 0)
		for _, f := range st.Fields {
			switch {
			case len(f.AnyOf) > 0:
				props[f.Name] = anyOfSchema(f.AnyOf, known)
			case f.Any:
				// Java 的 Object：原版 springdoc 输出空 schema（任意 JSON）
				props[f.Name] = map[string]any{}
			case f.AnyValue:
				props[f.Name] = thriftSchemaAny(f.Type, known, true)
			default:
				sch := thriftSchema(f.Type, known)
				if f.Format != "" {
					sch["format"] = f.Format
				}
				props[f.Name] = sch
			}
			// 校验约束（来自 @Size/@Min/@Max/@Schema(example)）
			if s, ok := props[f.Name].(map[string]any); ok {
				for ck, cv := range f.Cons {
					applyConstraint(s, ck, cv)
				}
			}
			// 文案挂在字段 schema 上：$ref 也允许带兄弟键（原版 springdoc 对
			// `@Schema(description) private X podExec` 就是 {$ref, description}）。
			if s, ok := props[f.Name].(map[string]any); ok {
				if f.Desc != "" {
					s["description"] = f.Desc
				}
				// enum 只能跟着具体取值走，$ref 上不挂
				if len(f.Enum) > 0 && s["$ref"] == nil {
					s["enum"] = f.Enum
				}
			}
			if f.Required {
				required = append(required, f.Name)
			}
		}
		sch := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			sort.Strings(required)
			sch["required"] = required
		}
		if st.Desc != "" {
			sch["description"] = st.Desc
		}
		schemas[name] = sch
	}
	return schemas
}

// resolveStructName 把元数据里的 Java 类型名解析成 IDL 结构体名。
//
// 元数据来自反编译的 Java（Kuboard* 命名），IDL 生成器把品牌名换成了 Kubuddy*，
// 另外还有内部类写法 `Outer.Inner`。三条候选按顺序试：
//  1. 原名；2. 去掉包/内部类前缀后的末段；3. Kuboard→Kubuddy 的品牌替换。
func resolveStructName(typ string, known map[string]bool) (string, bool) {
	t := strings.TrimSpace(typ)
	if t == "" {
		return "", false
	}
	cands := []string{t}
	if i := strings.LastIndex(t, "."); i >= 0 {
		cands = append(cands, t[i+1:])
	}
	if strings.HasPrefix(t, "Kuboard") {
		cands = append(cands, "Kubuddy"+strings.TrimPrefix(t, "Kuboard"))
	}
	if i := strings.LastIndex(t, "."); i >= 0 && strings.HasPrefix(t[i+1:], "Kuboard") {
		cands = append(cands, "Kubuddy"+strings.TrimPrefix(t[i+1:], "Kuboard"))
	}
	for _, c := range cands {
		if known[c] {
			return c, true
		}
	}
	return "", false
}
