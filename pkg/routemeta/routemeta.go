// Package routemeta 提供 405 预检与参数校验所需的路由元数据。
//
// 数据源是 hz 生成链的 idl/routes.meta.json（由 tools/gen.sh 每次生成时拷入），
// 不手工维护；`spring_path` 的 {name} 段按单段通配匹配（与 Hertz 一致）。
package routemeta

import (
	_ "embed"
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

//go:embed routes.meta.json
var raw []byte

type metaRoute struct {
	HTTPMethod    string   `json:"http_method"`
	SpringPath    string   `json:"spring_path"`
	RequiredQuery []string `json:"required_query"`
	// NotEmptyQuery：@NotEmpty 的 query 参数（存在但为空串 ⇒ 400）
	NotEmptyQuery []string `json:"not_empty_query"`
	// JavaMethod：控制器方法名（Spring 校验消息前缀 "<方法名>.<参数名>"）
	JavaMethod string `json:"java_method"`
}

type metaFile struct {
	Routes []metaRoute `json:"routes"`
}

// Route 是一条真路由的可比对形态。
type Route struct {
	Methods   []string            // 按黄金权重序（methodWeight）
	RequiredQ map[string][]string // 按方法分组的必填 query（DELETE /cluster=uid、GET/POST=无）
	// NotEmptyQ：@NotEmpty 的 query 参数（按方法分组，**声明逆序** ⇒ 与 Spring 消息顺序一致）
	NotEmptyQ map[string][]string
	// MethodNames：HTTP 方法 → 控制器方法名（校验消息前缀）
	MethodNames map[string]string
	MatchedPath string
	// patSegs = split(MatchedPath) 的启动期预计算（Match 热路径免每次重切；
	// split 是静态串上的纯函数，预计算与逐次计算逐段相同）。
	patSegs []string
}

var byPattern = map[string]*Route{}

// methodWeight 是 405 Allow 头的黄金排序权重。
// 黄金唯一多方法例：cluster = "GET, DELETE, POST"（非元数据序、非枚举序）。
var methodWeight = map[string]int{
	"GET": 0, "DELETE": 1, "POST": 2, "PUT": 3, "PATCH": 4, "OPTIONS": 5, "HEAD": 6,
}

func init() {
	var f metaFile
	if err := json.Unmarshal(raw, &f); err != nil {
		panic(err)
	}
	for _, r := range f.Routes {
		// ANY 是 SpaController 的 SPA 兜底（catch-all），不是真路由：
		// 当真路由会把 GET /a.b、页面域写方法误判成 405 allow="ANY"。
		if r.HTTPMethod == "ANY" {
			continue
		}
		e := byPattern[r.SpringPath]
		if e == nil {
			e = &Route{MatchedPath: r.SpringPath, RequiredQ: map[string][]string{},
				NotEmptyQ: map[string][]string{}, MethodNames: map[string]string{}}
			byPattern[r.SpringPath] = e
		}
		e.Methods = append(e.Methods, r.HTTPMethod)
		if len(r.RequiredQuery) > 0 {
			e.RequiredQ[r.HTTPMethod] = append(e.RequiredQ[r.HTTPMethod], r.RequiredQuery...)
		}
		if len(r.NotEmptyQuery) > 0 {
			// Spring 的方法级校验把违规按**参数声明逆序**汇总
			// （实测：声明 (clusterId, apiGroup, resource) ⇒ 消息 "resource: ..., clusterId: ..."）
			list := make([]string, 0, len(r.NotEmptyQuery))
			for _, v := range slices.Backward(r.NotEmptyQuery) {
				list = append(list, v)
			}
			e.NotEmptyQ[r.HTTPMethod] = list
		}
		if r.JavaMethod != "" {
			e.MethodNames[r.HTTPMethod] = r.JavaMethod
		}
	}
	for _, e := range byPattern {
		sort.SliceStable(e.Methods, func(i, j int) bool {
			return methodWeight[e.Methods[i]] < methodWeight[e.Methods[j]]
		})
		e.patSegs = split(e.MatchedPath)
	}
}

// Match 查找路径命中的真路由（单段 {param} 通配）。
// 返回值仅在同一 pattern 的全部方法聚合后给出。
//
// ⚠️ 多条 pattern 同时命中时按 **Spring PathPattern 特异度**取最具体的那条
//
//	（字面段 > {param} 段 > ** 段，从左往右逐段比较）。
//	否则 /releases/chart-upload 会被 /releases/{name} 抢先命中 —— map 遍历
//	顺序随机 ⇒ 同一请求的 405/415 判定抖动（差分台实测 uploadChart 405/415）。
func Match(path string) (*Route, bool) {
	if r, ok := byPattern[path]; ok {
		return r, true
	}
	segs := split(path)
	var best *Route
	var bestSegs []string
	for _, r := range byPattern {
		pat := r.patSegs // 启动期预切（init 已算好），热路径不再 strings.Split
		if !matchSegs(pat, segs) {
			continue
		}
		if best == nil || moreSpecific(pat, bestSegs) {
			best, bestSegs = r, pat
		}
	}
	if best == nil {
		return nil, false
	}
	return best, true
}

// moreSpecific 比较两条命中的 pattern 的特异度（Spring PathPattern 语义）。
func moreSpecific(a, b []string) bool {
	n := min(len(b), len(a))
	for i := range n {
		if a[i] == b[i] {
			continue
		}
		ra, rb := segRank(a[i]), segRank(b[i])
		if ra != rb {
			return ra > rb
		}
		// 同秩（都是字面段不可能走到这；都是 {param}）⇒ 字典序定序，保证确定性
		return a[i] < b[i]
	}
	return len(a) > len(b)
}

// segRank 段特异度：字面段 2 > {param} 段 1 > ** 段 0。
func segRank(s string) int {
	if s == "**" {
		return 0
	}
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return 1
	}
	return 2
}

// Has 返回该路径在真路由里允许的方法集合（Allow 头用）。
func Has(path, method string) bool {
	r, ok := Match(path)
	if !ok {
		return false
	}
	return slices.Contains(r.Methods, method)
}

func split(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func matchSegs(pattern, path []string) bool {
	// 末段 "**" 匹配任意多段（Spring 的 AntPathMatcher /** 语义）：
	//   /k8s-api/{clusterId}/** ⇒ /k8s-api/x/api/v1/pods 也命中。
	if len(pattern) > 0 && pattern[len(pattern)-1] == "**" {
		if len(path) < len(pattern)-1 {
			return false
		}
		return matchSegs(pattern[:len(pattern)-1], path[:len(pattern)-1])
	}
	if len(pattern) != len(path) {
		return false
	}
	for i := range pattern {
		if strings.HasPrefix(pattern[i], "{") && strings.HasSuffix(pattern[i], "}") {
			continue
		}
		if pattern[i] != path[i] {
			return false
		}
	}
	return true
}
