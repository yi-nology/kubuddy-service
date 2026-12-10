package service

import (
	"regexp"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/idl"
)

// IDL → JSON Schema 的契约。
//
// 这层存在的理由：路由元数据只给类型名，Swagger UI 的「请求体模型 / 响应示例」需要
// **字段级定义**（原版由 springdoc 反射 DTO 得到）。解析失败会静默丢字段，
// 所以这里对「结构体数、跳过行数、字段形态、$ref 落点」都做断言。

func TestParseThriftStructs(t *testing.T) {
	structs, skipped, err := ParseThriftStructs(idl.ThriftFS)
	if err != nil {
		t.Fatalf("解析 IDL 失败: %v", err)
	}
	if len(structs) < 300 {
		t.Fatalf("结构体数量异常: %d（IDL 里应有 353 个）", len(structs))
	}
	// 允许少量跳过（注释/注解形态），但不应成规模 —— 成规模说明解析器跟不上生成器。
	if skipped > 20 {
		t.Fatalf("跳过了 %d 行，解析器与 IDL 形态已脱节", skipped)
	}

	// 抽一个已知结构体核对字段
	st, ok := structs["IngressControllerOption"]
	if !ok {
		t.Fatal("找不到 IngressControllerOption")
	}
	if len(st.Fields) != 5 {
		t.Fatalf("IngressControllerOption 字段数 = %d, 期望 5", len(st.Fields))
	}
	want := map[string]string{
		"controllerName": "string",
		"displayName":    "string",
		"installCommand": "string",
		"installDocUrl":  "string",
		"availableCheck": "model.AvailableCheck",
	}
	for _, f := range st.Fields {
		if want[f.Name] != f.Type {
			t.Fatalf("字段 %s 类型 = %q, 期望 %q", f.Name, f.Type, want[f.Name])
		}
	}
}

// 带注解的字段（`list<string> resources (api.query = "resources");`）不能被解析坏。
func TestParseThriftStripsAnnotations(t *testing.T) {
	structs, _, err := ParseThriftStructs(idl.ThriftFS)
	if err != nil {
		t.Fatal(err)
	}
	for name, st := range structs {
		for _, f := range st.Fields {
			// 泛型容器（list<map<string,string>>）自带逗号与尖括号，是合法形态；
			// 要盯的是注解残留与解析截断，所以按 thrift 类型语法递归校验，
			// 而不是简单禁用逗号/空格。
			if !legalThriftType(f.Type) {
				t.Fatalf("%s.%s 的类型形态非法: %q", name, f.Name, f.Type)
			}
			if !legalThriftIdent(f.Name) {
				t.Fatalf("%s 的字段名非法: %q", name, f.Name)
			}
		}
	}
}

// legalThriftType 按 thrift 类型语法校验：裸名 / list<T> / set<T> / map<K,V>。
// 注解括号、分号、引号、等号一律非法（说明清洗没做干净）。
func legalThriftType(typ string) bool {
	t := strings.TrimSpace(typ)
	if t == "" {
		return false
	}
	if strings.ContainsAny(t, "()\"'=;{}[]") {
		return false
	}
	if inner, ok := containerArg(t, "list"); ok {
		return legalThriftType(inner)
	}
	if inner, ok := containerArg(t, "set"); ok {
		return legalThriftType(inner)
	}
	if strings.HasPrefix(t, "map<") && strings.HasSuffix(t, ">") {
		body := t[len("map<") : len(t)-1]
		before, after, ok := strings.Cut(body, ",")
		if !ok {
			return false
		}
		return legalThriftType(before) && legalThriftType(after)
	}
	return legalThriftIdent(t)
}

func legalThriftIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

func TestThriftSchemaMapsPrimitivesAndRefs(t *testing.T) {
	known := map[string]bool{"Foo": true}
	cases := map[string]string{
		"string":           "string",
		"bool":             "boolean",
		"i32":              "integer",
		"i64":              "integer",
		"double":           "number",
		"list<string>":     "array",
		"map<string, i32>": "object",
		"Foo":              "$ref",
		"model.Foo":        "$ref",
	}
	for in, want := range cases {
		sch := thriftSchema(in, known)
		if want == "$ref" {
			if sch["$ref"] != "#/components/schemas/Foo" {
				t.Fatalf("thriftSchema(%q) = %v, 期望 $ref 到 Foo", in, sch)
			}
			continue
		}
		if sch["type"] != want {
			t.Fatalf("thriftSchema(%q).type = %v, 期望 %v", in, sch["type"], want)
		}
	}
	// 未命中的结构体引用不能生成悬空 $ref
	if sch := thriftSchema("NotExist", known); sch["$ref"] != nil {
		t.Fatalf("未知结构体不应生成 $ref: %v", sch)
	}
}

// 文档里必须出现 components.schemas，且命中类型的参数/请求体/响应要落成 $ref。
func TestSwaggerDocsIncludeDTOSchemas(t *testing.T) {
	structs, _, err := ParseThriftStructs(idl.ThriftFS)
	if err != nil {
		t.Fatal(err)
	}
	all, byGroup, _, err := BuildSwaggerDocsWithSchemas(idl.RoutesMeta, structs)
	if err != nil {
		t.Fatal(err)
	}
	comps, _ := all["components"].(map[string]any)
	schemas, _ := comps["schemas"].(map[string]any)
	// 全量 IDL 里混着 185 个生成器造的 <Controller>_<method>_req（方法参数集合，
	// 与 parameters/requestBody 重复且永不被 $ref）⇒ DTO 模型应正好是剩下的那批。
	// components.schemas 是「从 paths 可达」的闭包（原版 springdoc 同样如此）：
	// 泛型基类（KubuddyPage/KubuddyObject）与从未被引用的类会被裁掉，
	// 所以这里只要求关键 DTO 在（见下方字面量锚点），不再要求 IDL 全量出现。
	wantDTOs := 0
	for name := range structs {
		if IsGeneratedReqStruct(name) || isGeneratedPageCopy(name) {
			continue
		}
		wantDTOs++
	}
	if len(schemas) == 0 || len(schemas) > wantDTOs+200 {
		t.Fatalf("components.schemas = %d，与 IDL 的 %d 个 DTO 不成比例", len(schemas), wantDTOs)
	}
	for name := range schemas {
		if IsGeneratedReqStruct(name) {
			t.Fatalf("_req 参数集合 %q 混进了 DTO 模型", name)
		}
	}
	// 上面的循环与 wantDTOs 都走 IsGeneratedReqStruct ⇒ 分类函数整体坏掉时会一起坏。
	// 这里用**字面量**钉住，保证测试不随实现漂移。
	if _, leaked := schemas["AuditEventController_listAuditEvent_req"]; leaked {
		t.Fatal("已知的 _req 参数集合仍留在 DTO 模型里")
	}
	for _, must := range []string{"AuditEvent", "IngressControllerOption", "KubuddyUser"} {
		if _, ok := schemas[must]; !ok {
			t.Fatalf("已知 DTO %q 缺失", must)
		}
	}
	// 168 个 DTO + 82 个具名信封（原版同样 82 个 KuboardResponse*）≈ 250
	if n := len(schemas); n < 200 || n > 320 {
		t.Fatalf("components.schemas = %d，超出预期区间 [200,320]（168 DTO + 约 82 信封）", n)
	}

	// 具名信封：字段必须与 pkg/response 一致，且不能只写 code/message/timestamp。
	envCount := 0
	for name, v := range schemas {
		if !strings.HasPrefix(name, "KubuddyResponse") {
			continue
		}
		envCount++
		sch, _ := v.(map[string]any)
		props, _ := sch["properties"].(map[string]any)
		for _, f := range []string{"message", "exception", "code", "data", "timestamp", "warnings"} {
			if _, ok := props[f]; !ok {
				t.Fatalf("%s 缺少信封字段 %s", name, f)
			}
		}
		req, _ := sch["required"].([]any)
		got := map[string]bool{}
		for _, x := range req {
			if s, ok := x.(string); ok {
				got[s] = true
			}
		}
		for _, f := range []string{"code", "data", "message", "timestamp"} {
			if !got[f] {
				t.Fatalf("%s 的 required 缺 %s", name, f)
			}
		}
	}
	if envCount < 50 {
		t.Fatalf("只有 %d 个具名信封，响应模型没接上", envCount)
	}
	for _, must := range []string{"KubuddyResponse", "KubuddyResponseString", "KubuddyResponseMapStringObject", "KubuddyResponseMapStringString"} {
		if _, ok := schemas[must]; !ok {
			t.Fatalf("缺少具名信封 %q", must)
		}
	}

	// 分页/续页包装也要落成具名 schema（原版 springdoc 同样实例化 KuboardPage<T>）。
	for _, n := range []string{"KubuddyPageKubuddyCluster", "KubuddyPageKubuddyUser", "KubuddyContinuePageClusterCacheItem"} {
		sch, ok := schemas[n].(map[string]any)
		if !ok {
			t.Fatalf("缺少分页 schema %q", n)
		}
		props, _ := sch["properties"].(map[string]any)
		if _, ok := props["list"]; !ok {
			t.Fatalf("%s 缺少 list", n)
		}
	}
	page, _ := schemas["KubuddyPageKubuddyCluster"].(map[string]any)
	pprops, _ := page["properties"].(map[string]any)
	for _, f := range []string{"list", "pageNum", "pageSize", "total"} {
		if _, ok := pprops[f]; !ok {
			t.Fatalf("KubuddyPageKubuddyCluster 缺少字段 %s", f)
		}
	}
	if items, _ := pprops["list"].(map[string]any); items["items"].(map[string]any)["$ref"] != "#/components/schemas/KubuddyCluster" {
		t.Fatalf("分页 list.items 应 $ref 到 KubuddyCluster，实际 %v", items)
	}

	// OpenAPI 要求 components 的 key 匹配 ^[a-zA-Z0-9._-]+$。
	// 扁平名一旦把泛型原样拼进来（KubuddyResponseMap<String,Object>）或留下 '?'，
	// Swagger UI 直接报错，所以这里逐个校验。
	legalKey := regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	for name := range schemas {
		if !legalKey.MatchString(name) {
			t.Fatalf("components.schemas 的 key %q 不是合法组件名", name)
		}
	}
	t.Logf("DTO=%d 信封=%d", wantDTOs, envCount)

	// 统计 $ref 落点：至少要有参数或响应引用到 schema，否则等于没接上
	refs := 0
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if r, ok := x["$ref"].(string); ok && strings.HasPrefix(r, "#/components/schemas/") {
				refs++
			}
			for _, vv := range x {
				walk(vv)
			}
		case []any:
			for _, vv := range x {
				walk(vv)
			}
		}
	}
	// 两套口径：pathRefs 只算 paths（接口真的挂了这个组件）；
	// allRefs 再加上 schema 内部引用（DTO 常作为别的 DTO 的字段出现）。
	pathRefs := map[string]bool{}
	walkRefs(all["paths"], pathRefs)
	refSet := map[string]bool{}
	for k := range pathRefs {
		refSet[k] = true
	}
	walkRefs(schemas, refSet)
	walk(all["paths"])
	if refs == 0 {
		t.Fatal("文档里没有任何 $ref —— DTO 模型没有接到参数/请求体/响应上")
	}

	// 闭包封闭性：保留下来的每个 schema 都必须被引用，否则是白定义回归
	// （原版 284 个全部从 paths 可达，白定义 0）。
	for name := range schemas {
		if !refSet[name] {
			t.Fatalf("%s 未被任何 $ref 引用 —— 闭包裁剪失效", name)
		}
	}

	// 回归护栏：ResponseEntity<...> 剥壳曾经整段缺失，导致 helm 的 HelmChart* 与
	// node-shell 的 StartNodeShellResult 完全进不了 IDL（文档里那些接口响应是空壳）。
	// 这里要求它们既在 components.schemas 里、也真的被 $ref 引用。
	for _, want := range []string{
		"HelmChartInfo", "HelmChartRepo", "HelmChartSummary", "HelmChartVersion",
		"HelmChartDependency", "HelmChartMaintainer",
		"StartNodeShellResult", "NodeShellListItem", "K8sCapabilityResponse", "K8sCapabilityEntry",
		// 反编译源码缺失、由 tools/extra-dtos.json 补充定义的三个
		"UploadResult", "OidcLogoutResult", "BackchannelLogoutResult",
	} {
		if _, ok := schemas[want]; !ok {
			t.Fatalf("%s 不在 components.schemas（RE 剥壳回归？）", want)
		}
		if !refSet[want] {
			t.Fatalf("%s 没有被任何 $ref 引用（模型接了但没挂到接口上）", want)
		}
	}
	// 真正的「挂到接口上」证据：这些 DTO 的具名信封必须被 paths 引用。
	for _, env := range []string{
		"KubuddyResponseHelmChartInfo", "KubuddyResponseHelmChartRepo",
		"KubuddyResponseListHelmChartRepo", "KubuddyResponseListNodeShellListItem",
		"KubuddyResponseStartNodeShellResult", "KubuddyResponseK8sCapabilityResponse",
		"KubuddyResponseUploadResult", "KubuddyResponseOidcLogoutResult",
		"KubuddyResponseBackchannelLogoutResult",
	} {
		if !pathRefs[env] {
			t.Fatalf("信封 %s 没有被任何接口引用（RE 剥壳后响应仍没接上）", env)
		}
	}

	// 响应体必须是 $ref 到具名信封（原版 springdoc 的行为）。
	// 若退回内联信封，下方 refs==0 仍会成立 ⇒ 必须单独钉住。
	envRefs := 0
	for _, item := range all["paths"].(map[string]any) {
		for _, opx := range item.(map[string]any) {
			opm, ok := opx.(map[string]any)
			if !ok {
				continue
			}
			resps, _ := opm["responses"].(map[string]any)
			ok200, _ := resps["200"].(map[string]any)
			// content 的键是媒体类型（application/json;charset=UTF-8 等），不能写死
			content, _ := ok200["content"].(map[string]any)
			for _, mt := range content {
				jm, _ := mt.(map[string]any)
				sch, _ := jm["schema"].(map[string]any)
				if r, ok := sch["$ref"].(string); ok && strings.HasPrefix(r, "#/components/schemas/KubuddyResponse") {
					envRefs++
					break
				}
			}
		}
	}
	if envRefs < 100 {
		t.Fatalf("只有 %d 个响应引用了具名信封 KubuddyResponse<T>，响应模型没接上", envRefs)
	}

	// 悬空 $ref 会让 Swagger UI 报 "Could not resolve reference" ⇒ 逐个解析。
	dangling := []string{}
	var check func(any)
	check = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if r, ok := x["$ref"].(string); ok && strings.HasPrefix(r, "#/components/schemas/") {
				if _, ok := schemas[strings.TrimPrefix(r, "#/components/schemas/")]; !ok {
					dangling = append(dangling, r)
				}
			}
			for _, vv := range x {
				check(vv)
			}
		case []any:
			for _, vv := range x {
				check(vv)
			}
		}
	}
	check(all["paths"])
	// 分组文档同样要能解析
	for _, grp := range byGroup {
		check(grp["paths"])
	}
	if len(dangling) > 0 {
		t.Fatalf("%d 处 $ref 指向不存在的 schema: %v", len(dangling), dangling[:min(5, len(dangling))])
	}
	t.Logf("components.schemas=%d, $ref 引用=%d, 悬空=0", len(schemas), refs)
}

// walkRefs 收集文档里所有 $ref 指向的组件名。
func walkRefs(v any, out map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		if r, ok := x["$ref"].(string); ok && strings.HasPrefix(r, "#/components/schemas/") {
			out[strings.TrimPrefix(r, "#/components/schemas/")] = true
		}
		for _, vv := range x {
			walkRefs(vv, out)
		}
	case []any:
		for _, vv := range x {
			walkRefs(vv, out)
		}
	}
}

func TestResolveStructNameBrandRename(t *testing.T) {
	known := map[string]bool{"KubuddyMetadata": true, "Foo": true}
	if got, ok := resolveStructName("KuboardMetadata", known); !ok || got != "KubuddyMetadata" {
		t.Fatalf("品牌替换未生效: %q %v", got, ok)
	}
	if got, ok := resolveStructName("a.b.Foo", known); !ok || got != "Foo" {
		t.Fatalf("内部类/包前缀未剥离: %q %v", got, ok)
	}
	if _, ok := resolveStructName("Nope", known); ok {
		t.Fatal("不存在的类型不应命中")
	}
}
