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

// trieNode 是按段切分的路由前缀树（Match 热路径用）。
//
// 为什么：非字面路径（带 {uid}/{clusterId} 等参数）占真实请求大多数，
// 原实现每次 Match 都切分路径并线性扫全部 141 条 pattern；一次请求在
// 中间件里还会调 Match 多次。前缀树把匹配降到 O(段数)，并保持与线性
// 扫描完全相同的特异度顺序（字面段 > {param} 段 > **，param 段按名字
// 字典序，前缀相同时更长者优先）。
type trieNode struct {
	literals map[string]*trieNode
	params   []paramChild
	route    *Route // 以本节点为完整长度的 pattern
	wildcard *Route // 以本节点 + 末尾 ** 的 pattern
}

type paramChild struct {
	seg  string
	node *trieNode
}

var routeTrie = &trieNode{}

func isParamSeg(s string) bool {
	return strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")
}

func (n *trieNode) add(segs []string, r *Route) {
	cur := n
	for i, seg := range segs {
		if i == len(segs)-1 && seg == "**" {
			cur.wildcard = r
			return
		}
		if isParamSeg(seg) {
			var child *trieNode
			for j := range cur.params {
				if cur.params[j].seg == seg {
					child = cur.params[j].node
					break
				}
			}
			if child == nil {
				child = &trieNode{}
				cur.params = append(cur.params, paramChild{seg: seg, node: child})
			}
			cur = child
			continue
		}
		if cur.literals == nil {
			cur.literals = map[string]*trieNode{}
		}
		child := cur.literals[seg]
		if child == nil {
			child = &trieNode{}
			cur.literals[seg] = child
		}
		cur = child
	}
	cur.route = r
}

// sortParams 按段名升序整理 param 分支（对齐 moreSpecific 的同秩字典序）。
func (n *trieNode) sortParams() {
	sort.SliceStable(n.params, func(i, j int) bool { return n.params[i].seg < n.params[j].seg })
	for i := range n.params {
		n.params[i].node.sortParams()
	}
	for _, child := range n.literals {
		child.sortParams()
	}
}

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
	for p, e := range byPattern {
		routeTrie.add(split(p), e)
	}
	routeTrie.sortParams()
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
	return matchTrie(routeTrie, strings.Trim(path, "/"))
}

// matchTrie 按段在路由前缀树上匹配（不切分 path，零分配）。
//
// 顺序即特异度顺序：字面分支 → param 分支（段名升序）→ 末尾 **。
// 同一节点 path 恰好耗尽时：**（比本节点多一段，按「前缀相同更长者优先」）
// 先于本节点的精确路由（与旧 moreSpecific 的 len 比较结果一致）。
func matchTrie(n *trieNode, rest string) (*Route, bool) {
	if n == nil {
		return nil, false
	}
	if rest == "" {
		if n.wildcard != nil {
			return n.wildcard, true
		}
		if n.route != nil {
			return n.route, true
		}
		return nil, false
	}
	seg, next, _ := strings.Cut(rest, "/")
	if child := n.literals[seg]; child != nil {
		if r, ok := matchTrie(child, next); ok {
			return r, true
		}
	}
	for i := range n.params {
		if r, ok := matchTrie(n.params[i].node, next); ok {
			return r, true
		}
	}
	if n.wildcard != nil {
		return n.wildcard, true
	}
	return nil, false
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
