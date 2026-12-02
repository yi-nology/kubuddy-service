package service

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------------------------------------------------------------------------
// cache_k8s_version 的 Jackson 语义解析（KuboardClusterCacheK8sVersion）
// ---------------------------------------------------------------------------
//
// 上游真相源：
//
//   - cn/kuboard/cluster/model/KuboardClusterCacheK8sVersion.java:6-14
//     （9 个 String 字段；声明序 = Jackson 序列化序）
//   - cn/kuboard/utils/KbObjectMapper.java:27-38
//     （readObject：FAIL_ON_UNKNOWN_PROPERTIES=false ⇒ 未知键丢弃；
//     解析/类型失败 ⇒ throw KuboardException(500, Jackson 文案)；
//     读 "null" ⇒ 返回 null 引用）
//   - cn/kuboard/cluster/ClusterService.java:472-474（populateKuboardCluster）
//     **不吞异常** ⇒ 坏值 ⇒ 整个请求 500（列表路径同理，逐行 populate）。
//   - cn/kuboard/cluster/cache/SelectorService.java:130-137,186-198
//     （select-cluster 的 parseGitVersion：**catch (Exception) ⇒ 吞掉全部异常**
//     ⇒ 坏值只是 version 键缺席，HTTP 仍 200）
//   - cn/kuboard/diagnostics/DiagnosticsService.java:791-803
//     （gitVersionOf：同样吞异常 ⇒ null）
//
// ⚠️ 三条路径的**错误语义不同**（这是本文件存在的唯一理由）：
//
//	select-cluster / diagnostics : 吞异常 ⇒ 降级为「无版本」，端点仍 200
//	cluster 列表 / 详情          : 不吞异常 ⇒ 500（Jackson 文案进 message）
//
// 上游实测矩阵（原版实例 + 两侧同构假集群行，2026-12-02）：
//
//	输入                | select-cluster            | cluster 详情/列表
//	--------------------+---------------------------+---------------------------
//	NULL                | 200, version 键缺席      | 200, k8sVersion = {}
//	"" (空串)           | 200, version 键缺席      | 500 No content to map…
//	"null" (字面量)     | 200, version 键缺席      | 200, k8sVersion 键缺席
//	not-json            | 200, version 键缺席      | 500 Unrecognized token…
//	123 / "abc" / true  | 200, version 键缺席      | 500 Cannot construct instance…
//	{"gitVersion":123}  | 200, version = "123"     | 200, k8sVersion.gitVersion="123"
//	{"gitVersion":true} | 200, version = "true"    | 200, k8sVersion.gitVersion="true"
//	{"gitVersion":""}   | 200, version = ""        | 200, k8sVersion.gitVersion=""
//	{"gitVersion":null} | 200, version 键缺席      | 200, k8sVersion = {}
//	{"unknownKey":1}    | 200, version 键缺席      | 200, k8sVersion = {}
//	{"major":1,"minor":2.5} | 200, version 键缺席  | 200, k8sVersion={"major":"1","minor":"2.5"}
//
// k8sVersionFieldOrder 见 cluster_extra.go（POJO 声明序）。

// jacksonErr 是 Jackson 反序列化失败（对应上游 KuboardException(500) 的 message）。
type jacksonErr struct {
	msg string
}

func (e *jacksonErr) Error() string { return e.msg }

// jacksonValueKind 区分 JSON 值的类型（Jackson 的 token 语义）。
type jacksonValueKind int

const (
	jvNull jacksonValueKind = iota
	jvString
	jvNumber
	jvBool
	jvObject
	jvArray
)

// jacksonValue 是解析出来的 JSON 值。
type jacksonValue struct {
	kind jacksonValueKind
	// start 是该值的起始字节偏移（Jackson 错误文案里的 column 由它推出）。
	start int
	// str 是字符串字面量（jvString）。
	str string
	// raw 是数字字面量原文（jvNumber）——Jackson 对 String 字段的数值强转
	// 用的是 token 原文（getText），不是重新格式化的值。
	raw string
	// boolVal 是布尔字面量（jvBool）。
	boolVal bool
	// fields 是对象的字段（jvObject）。
	fields map[string]jacksonValue
}

// jacksonScanner 逐字符扫描 JSON，产出与 Jackson 一致的错误文案。
type jacksonScanner struct {
	src string
	pos int
	// inContainer 表示当前位于数组/对象内部（Jackson 的 _parsingContext 口径：
	// 根层级不接受 ',' ']' '}'）。
	inContainer bool
}

// jacksonSourceSuffix 是 Jackson 的源码位置后缀（上游实测原文）。
const jacksonSourceSuffix = "[Source: REDACTED (`StreamReadFeature.INCLUDE_SOURCE_IN_LOCATION` disabled); line: %d, column: %d]"

// jacksonSourceSuffixNoCol 是「无内容可映射」场景的后缀（无 column）。
const jacksonSourceSuffixNoCol = "[Source: REDACTED (`StreamReadFeature.INCLUDE_SOURCE_IN_LOCATION` disabled); line: %d]"

// jacksonPOJOType 是上游 POJO 的全限定名（错误文案里逐字出现）。
const jacksonPOJOType = "cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion"

// lineCol 把字节偏移换算成 (行, 列)，列从 1 开始（Jackson 口径）。
func (s *jacksonScanner) lineCol(pos int) (int, int) {
	if pos > len(s.src) {
		pos = len(s.src)
	}
	line, col := 1, 1
	for i := range pos {
		if s.src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// srcAt 返回「偏移处的源码位置后缀」。
func (s *jacksonScanner) srcAt(pos int) string {
	line, col := s.lineCol(pos)
	return fmt.Sprintf(jacksonSourceSuffix, line, col)
}

// srcNoCol 返回「只有行号」的源码位置后缀。
func (s *jacksonScanner) srcNoCol(pos int) string {
	line, _ := s.lineCol(pos)
	return fmt.Sprintf(jacksonSourceSuffixNoCol, line)
}

// skipWS 跳过 JSON 空白（Jackson 只认 space / tab / LF / CR）。
func (s *jacksonScanner) skipWS() {
	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case ' ', '\t', '\n', '\r':
			s.pos++
		default:
			return
		}
	}
}

// isIdentPart 判定 Jackson 的 token 字符（identifier part）。
func isIdentPart(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z')
}

// unexpectedChar 产出 Jackson 的「Unexpected character」错误。
func (s *jacksonScanner) unexpectedChar(pos int, reason string) *jacksonErr {
	if pos >= len(s.src) {
		pos = len(s.src) - 1
	}
	return &jacksonErr{msg: fmt.Sprintf("Unexpected character ('%c' (code %d)): %s\n at %s",
		s.src[pos], s.src[pos], reason, s.srcAt(pos))}
}

// unrecognizedToken 产出 Jackson 的「Unrecognized token」错误。
//
// Jackson 读到非 JSON 起始字符时，会把连续的 identifier 字符当作一个 token
// 报出来（实测 "not-json" ⇒ 'not'、"truex" ⇒ 'truex'、"nul" ⇒ 'nul'）。
func (s *jacksonScanner) unrecognizedToken(start int) *jacksonErr {
	end := start
	for end < len(s.src) && isIdentPart(s.src[end]) {
		end++
	}
	token := s.src[start:end]
	return &jacksonErr{msg: fmt.Sprintf("Unrecognized token '%s': was expecting (JSON String, Number, Array, Object or token 'null', 'true' or 'false')\n at %s",
		token, s.srcAt(start))}
}

// parseString 解析 JSON 字符串字面量（起点必须是 '"'）。
func (s *jacksonScanner) parseString() (string, *jacksonErr) {
	s.pos++ // 吃掉起始引号
	var b strings.Builder
	for s.pos < len(s.src) {
		c := s.src[s.pos]
		switch c {
		case '"':
			s.pos++
			return b.String(), nil
		case '\\':
			s.pos++
			if s.pos >= len(s.src) {
				return "", &jacksonErr{msg: "Unexpected end-of-input in VALUE_STRING\n at " + s.srcAt(len(s.src))}
			}
			esc := s.src[s.pos]
			switch esc {
			case '"', '\\', '/':
				b.WriteByte(esc)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				if s.pos+4 >= len(s.src) {
					return "", &jacksonErr{msg: "Unexpected end-of-input in VALUE_STRING\n at " + s.srcAt(len(s.src))}
				}
				code, err := strconv.ParseUint(s.src[s.pos+1:s.pos+5], 16, 32)
				if err != nil {
					return "", s.unexpectedChar(s.pos+1, "expected a hex-digit for character escape sequence")
				}
				b.WriteRune(rune(code))
				s.pos += 4
			default:
				return "", s.unexpectedChar(s.pos, "unrecognized character escape")
			}
			s.pos++
		default:
			b.WriteByte(c)
			s.pos++
		}
	}
	return "", &jacksonErr{msg: "Unexpected end-of-input in VALUE_STRING\n at " + s.srcAt(len(s.src))}
}

// verifyRootSpace 复刻 Jackson 的 _verifyRootSpace：数字之后必须
// 有空白或容器分隔符，否则报 "Expected space separating root-level values"。
//
// 实测："12x" ⇒ HTTP 500 "Unexpected character ('x' (code 120)): Expected
// space separating root-level values"（column 3）。
func (s *jacksonScanner) verifyRootSpace() *jacksonErr {
	if s.pos >= len(s.src) {
		return nil
	}
	switch c := s.src[s.pos]; c {
	case ' ', '\t', '\n', '\r':
		return nil
	case ',', ']', '}':
		if s.inContainer {
			return nil
		}
	}
	return s.unexpectedChar(s.pos, "Expected space separating root-level values")
}

// parseNumber 解析 JSON 数字字面量（起点是 '-' 或数字）。
func (s *jacksonScanner) parseNumber() (jacksonValue, *jacksonErr) {
	start := s.pos
	if s.src[s.pos] == '-' {
		s.pos++
	}
	digitsStart := s.pos
	for s.pos < len(s.src) && s.src[s.pos] >= '0' && s.src[s.pos] <= '9' {
		s.pos++
	}
	if s.pos == digitsStart {
		return jacksonValue{}, s.unexpectedChar(s.pos, "expected digit (0-9) to follow minus sign, for valid numeric value")
	}
	if s.pos < len(s.src) && s.src[s.pos] == '.' {
		s.pos++
		fracStart := s.pos
		for s.pos < len(s.src) && s.src[s.pos] >= '0' && s.src[s.pos] <= '9' {
			s.pos++
		}
		if s.pos == fracStart {
			return jacksonValue{}, s.unexpectedChar(s.pos, "expected digit (0-9) to follow '.', for valid numeric value")
		}
	}
	if s.pos < len(s.src) && (s.src[s.pos] == 'e' || s.src[s.pos] == 'E') {
		s.pos++
		if s.pos < len(s.src) && (s.src[s.pos] == '+' || s.src[s.pos] == '-') {
			s.pos++
		}
		expStart := s.pos
		for s.pos < len(s.src) && s.src[s.pos] >= '0' && s.src[s.pos] <= '9' {
			s.pos++
		}
		if s.pos == expStart {
			return jacksonValue{}, s.unexpectedChar(s.pos, "expected digit (0-9) to follow exponent marker, for valid numeric value")
		}
	}
	if err := s.verifyRootSpace(); err != nil {
		return jacksonValue{}, err
	}
	return jacksonValue{kind: jvNumber, raw: s.src[start:s.pos], start: start}, nil
}

// parseLiteral 解析 true / false / null 字面量。
func (s *jacksonScanner) parseLiteral() (jacksonValue, *jacksonErr) {
	start := s.pos
	for s.pos < len(s.src) && isIdentPart(s.src[s.pos]) {
		s.pos++
	}
	switch s.src[start:s.pos] {
	case "true":
		return jacksonValue{kind: jvBool, boolVal: true, start: start}, nil
	case "false":
		return jacksonValue{kind: jvBool, boolVal: false, start: start}, nil
	case "null":
		return jacksonValue{kind: jvNull, start: start}, nil
	default:
		s.pos = start
		return jacksonValue{}, s.unrecognizedToken(start)
	}
}

// parseValue 解析任意 JSON 值。
func (s *jacksonScanner) parseValue() (jacksonValue, *jacksonErr) {
	s.skipWS()
	if s.pos >= len(s.src) {
		return jacksonValue{}, &jacksonErr{msg: "No content to map due to end-of-input\n at " + s.srcNoCol(len(s.src))}
	}
	start := s.pos
	switch c := s.src[s.pos]; {
	case c == '{':
		return s.parseObject()
	case c == '[':
		return s.parseArray()
	case c == '"':
		str, err := s.parseString()
		if err != nil {
			return jacksonValue{}, err
		}
		return jacksonValue{kind: jvString, str: str, start: start}, nil
	case c == '-' || (c >= '0' && c <= '9'):
		return s.parseNumber()
	case c == 't' || c == 'f' || c == 'n':
		return s.parseLiteral()
	default:
		return jacksonValue{}, s.unrecognizedToken(s.pos)
	}
}

// parseArray 解析 JSON 数组（内容不参与绑定，只用于「已知字段是数组」的判定）。
func (s *jacksonScanner) parseArray() (jacksonValue, *jacksonErr) {
	start := s.pos
	s.pos++ // 吃掉 '['
	s.inContainer = true
	defer func() { s.inContainer = false }()
	for {
		s.skipWS()
		if s.pos >= len(s.src) {
			return jacksonValue{}, s.eofErr(start, "Array")
		}
		if s.src[s.pos] == ']' {
			s.pos++
			return jacksonValue{kind: jvArray, start: start}, nil
		}
		if _, err := s.parseValue(); err != nil {
			return jacksonValue{}, err
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return jacksonValue{}, s.eofErr(start, "Array")
		}
		switch s.src[s.pos] {
		case ',':
			s.pos++
		case ']':
			s.pos++
			return jacksonValue{kind: jvArray, start: start}, nil
		default:
			return jacksonValue{}, s.unexpectedChar(s.pos, "was expecting comma to separate Array entries")
		}
	}
}

// parseObject 解析 JSON 对象。
func (s *jacksonScanner) parseObject() (jacksonValue, *jacksonErr) {
	objStart := s.pos
	s.pos++ // 吃掉 '{'
	s.inContainer = true
	defer func() { s.inContainer = false }()
	fields := map[string]jacksonValue{}
	for {
		s.skipWS()
		if s.pos >= len(s.src) {
			return jacksonValue{}, s.eofErr(objStart, "Object")
		}
		if s.src[s.pos] == '}' {
			s.pos++
			return jacksonValue{kind: jvObject, fields: fields, start: objStart}, nil
		}
		if s.src[s.pos] != '"' {
			return jacksonValue{}, s.unexpectedChar(s.pos, "was expecting double-quote to start field name")
		}
		name, err := s.parseString()
		if err != nil {
			return jacksonValue{}, err
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return jacksonValue{}, s.eofErr(objStart, "Object")
		}
		if s.src[s.pos] != ':' {
			return jacksonValue{}, s.unexpectedChar(s.pos, "was expecting a colon to separate field name and value")
		}
		s.pos++
		val, err := s.parseValue()
		if err != nil {
			return jacksonValue{}, err
		}
		fields[name] = val
		s.skipWS()
		if s.pos >= len(s.src) {
			return jacksonValue{}, s.eofErr(objStart, "Object")
		}
		switch s.src[s.pos] {
		case ',':
			s.pos++
		case '}':
			s.pos++
			return jacksonValue{kind: jvObject, fields: fields, start: objStart}, nil
		default:
			return jacksonValue{}, s.unexpectedChar(s.pos, "was expecting comma to separate Object entries")
		}
	}
}

// eofErr 产出「输入提前结束」的 Jackson 错误。
func (s *jacksonScanner) eofErr(start int, kind string) *jacksonErr {
	return &jacksonErr{msg: fmt.Sprintf("Unexpected end-of-input: expected close marker for %s (start marker at %s)\n at %s",
		kind, s.srcAt(start), s.srcAt(len(s.src)))}
}

// parseJacksonJSON 解析整个 JSON 文档。
//
// ⚠️ Jackson 默认 **不**开启 FAIL_ON_TRAILING_TOKENS ⇒ 根值之后的残余内容
// 被忽略（实测 "{} x" ⇒ HTTP 200 k8sVersion={}）。
//
// 返回 scanner 是为了让调用方能按**真实源码**算出错误文案的行/列。
func parseJacksonJSON(raw string) (jacksonValue, *jacksonScanner, *jacksonErr) {
	s := &jacksonScanner{src: raw}
	v, err := s.parseValue()
	if err != nil {
		return jacksonValue{}, s, err
	}
	return v, s, nil
}

// ---------------------------------------------------------------------------
// KuboardClusterCacheK8sVersion 的绑定
// ---------------------------------------------------------------------------

// readK8sVersion 按 Jackson 语义把 cache_k8s_version 绑成 KuboardClusterCacheK8sVersion。
//
// 返回：
//   - present=false：Jackson 读到 null（字面量 "null"）⇒ 上游 setK8sVersion(null)
//     ⇒ 序列化后 **键缺席**。
//   - err != nil：解析或类型失败 ⇒ 上游 throw KuboardException(500)。
//   - 否则：fields 只含 **已声明且非 null** 的字段（未知键被
//     FAIL_ON_UNKNOWN_PROPERTIES=false 丢弃；null 字段被 NON_NULL 丢弃），
//     值已按 Jackson 的 String 强转口径转成字符串。
func readK8sVersion(raw string) (fields map[string]string, present bool, err error) {
	v, sc, jerr := parseJacksonJSON(raw)
	if jerr != nil {
		return nil, false, jerr
	}
	switch v.kind {
	case jvNull:
		// readObject 读到 null ⇒ 返回 null 引用。
		return nil, false, nil
	case jvObject:
		// 继续
	case jvArray:
		return nil, false, &jacksonErr{msg: fmt.Sprintf("Cannot deserialize value of type `%s` from Array value (token `JsonToken.START_ARRAY`)\n at %s",
			jacksonPOJOType, sc.srcAt(v.start))}
	case jvString:
		return nil, false, &jacksonErr{msg: fmt.Sprintf("Cannot construct instance of `%s` (although at least one Creator exists): no String-argument constructor/factory method to deserialize from String value ('%s')\n at %s",
			jacksonPOJOType, v.str, sc.srcAt(v.start))}
	case jvBool:
		return nil, false, &jacksonErr{msg: fmt.Sprintf("Cannot construct instance of `%s` (although at least one Creator exists): no boolean/Boolean-argument constructor/factory method to deserialize from boolean value (%t)\n at %s",
			jacksonPOJOType, v.boolVal, sc.srcAt(v.start))}
	case jvNumber:
		return nil, false, &jacksonErr{msg: fmt.Sprintf("Cannot construct instance of `%s` (although at least one Creator exists): no %s-argument constructor/factory method to deserialize from Number value (%s)\n at %s",
			jacksonPOJOType, jacksonNumberType(v.raw), v.raw, sc.srcAt(v.start))}
	}
	out := map[string]string{}
	for _, key := range k8sVersionFieldOrder {
		val, ok := v.fields[key]
		if !ok || val.kind == jvNull {
			continue
		}
		switch val.kind {
		case jvString:
			out[key] = val.str
		case jvNumber:
			// Jackson 对 String 字段的数值强转用 token 原文（getText）。
			out[key] = val.raw
		case jvBool:
			out[key] = strconv.FormatBool(val.boolVal)
		default:
			// 已知字段是数组/对象 ⇒ Jackson 报类型错误（含引用链）。
			return nil, false, &jacksonErr{msg: fmt.Sprintf("Cannot deserialize value of type `java.lang.String` from %s value (token `JsonToken.%s`)\n at %s (through reference chain: %s[\"%s\"])",
				jacksonValueTypeName(val.kind), jacksonTokenName(val.kind),
				sc.srcAt(val.start), jacksonPOJOType, key)}
		}
	}
	return out, true, nil
}

// jacksonNumberType 判定 Jackson 对数字字面量选中的构造器类型。
func jacksonNumberType(raw string) string {
	if strings.ContainsAny(raw, ".eE") {
		return "double/Double"
	}
	if _, err := strconv.ParseInt(raw, 10, 32); err == nil {
		return "int/Int"
	}
	if _, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return "long/Long"
	}
	return "BigInteger"
}

// jacksonValueTypeName 返回 Jackson 错误文案里的类型名。
func jacksonValueTypeName(kind jacksonValueKind) string {
	if kind == jvArray {
		return "Array"
	}
	return "Object"
}

// jacksonTokenName 返回 Jackson 错误文案里的 token 名。
func jacksonTokenName(kind jacksonValueKind) string {
	if kind == jvArray {
		return "START_ARRAY"
	}
	return "START_OBJECT"
}

// ---------------------------------------------------------------------------
// 三条路径的错误语义
// ---------------------------------------------------------------------------

// selectClusterVersion 复刻 SelectorService.parseGitVersion（SelectorService.java:186-198）。
//
// ⚠️ 上游 **catch (Exception)** ⇒ 任何解析/类型失败都降级为「无版本」，
// **不会**让 select-cluster 端点 500。
//
// 返回值 ok=false ⇒ version 键不出现（Jackson NON_NULL）。
func selectClusterVersion(raw *string) (version string, ok bool) {
	if raw == nil {
		return "", false
	}
	if strings.TrimSpace(*raw) == "" {
		return "", false
	}
	fields, present, err := readK8sVersion(*raw)
	if err != nil || !present {
		return "", false
	}
	v, has := fields["gitVersion"]
	if !has {
		return "", false
	}
	return v, true
}

// diagnosticsGitVersion 复刻 DiagnosticsService.gitVersionOf（DiagnosticsService.java:791-803）。
//
// 上游同样 catch (Exception) ⇒ 坏值 ⇒ null（字段不出现）。
func diagnosticsGitVersion(raw *string) *string {
	version, ok := selectClusterVersion(raw)
	if !ok {
		return nil
	}
	return &version
}

// clusterK8sVersionPayload 构造 status.k8sVersion（cluster 列表/详情路径）。
//
// ⚠️ 上游 populateKuboardCluster（ClusterService.java:472-474）：
//
//	if (entity.getCacheK8sVersion() != null) {
//	   KuboardClusterCacheK8sVersion version = KbObjectMapper.readObject(...);
//	   cluster.getStatus().setK8sVersion(version);
//	}
//
// 三种结局：
//
//   - 列是 NULL ⇒ **不调用** readObject ⇒ status 保留 newStatus() 里预置的
//     空 POJO（KuboardCluster.java:17-21）⇒ 序列化成 {}（字段全 null 被 NON_NULL 丢弃）。
//   - 列是字面量 "null" ⇒ readObject 返回 null ⇒ setK8sVersion(null) ⇒ **键缺席**。
//   - 列是坏数据 ⇒ readObject 抛 KuboardException(500) ⇒ 整个请求 500。
//
// 返回 (nil, nil) ⇒ 键不出现；返回 (payload, nil) ⇒ 键出现；返回 (nil, err) ⇒ 500。
func clusterK8sVersionPayload(raw *string) (any, error) {
	if raw == nil {
		// 上游不调用 readObject，status 保留预置的空 POJO ⇒ {}。
		return orderedmap.New(), nil
	}
	fields, present, err := readK8sVersion(*raw)
	if err != nil {
		return nil, err
	}
	if !present {
		// readObject 返回 null ⇒ setK8sVersion(null) ⇒ 键不出现。
		return nil, nil
	}
	out := orderedmap.New()
	for _, key := range k8sVersionFieldOrder {
		v, ok := fields[key]
		if !ok {
			continue
		}
		out.Put(key, v)
	}
	return out, nil
}
