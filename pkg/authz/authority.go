package authz

import (
	"encoding/json"
	"sort"
	"strings"

	"gorm.io/gorm"
)

// Rule 是一条权限规则（对应原 KuboardRoleSpecRule）。
type Rule struct {
	APIGroup string   `json:"apiGroup"`
	Resource string   `json:"resource"`
	Verbs    []string `json:"verbs"`
}

// Authority 是某个用户的授权集合。
//
// 三张表对应原实现的三个 map：
//
//	kuboardAuthorities    map["group->resource"] → verbs
//	clusterAuthorities    map["group->resource"] → map[cluster] → verbs
//	namespaceAuthorities  map["group->resource"] → map["cluster->namespace"] → verbs
type Authority struct {
	// Kubuddy 作用域：key → verbs
	Kubuddy map[string]map[string]bool
	// 集群作用域：key → cluster → verbs
	Cluster map[string]map[string]map[string]bool
	// 命名空间作用域：key → "cluster->namespace" → verbs
	Namespace map[string]map[string]map[string]bool
}

// LoadAuthority 由「用户 → 用户组 → 角色」推导授权集合。
//
// 对应原 UserAccessRuleService + KuboardUserAuthorityCacheSupport 的规则装配。
func LoadAuthority(d *gorm.DB, userID string) (*Authority, error) {
	a := &Authority{
		Kubuddy:   map[string]map[string]bool{},
		Cluster:   map[string]map[string]map[string]bool{},
		Namespace: map[string]map[string]map[string]bool{},
	}

	// 单条 JOIN 取代原「成员→组角色→角色」三连查（/k8s-api 每请求 3 RTT → 1）。
	// 等价性经全用户 + 对抗数据（disabled/deleted 成员、deleted 组角色、已删与
	// 悬空角色、空/坏规则、双组同角色异 scope、零成员用户）的逐用户 DeepEqual
	// 探针实证。语义逐条对齐：
	//   - 三表 deleted=0 是原 gorm softDelete 自动注入的条件（实测 SLOW SQL 原文），
	//     此处逐表手写在 JOIN/Where 上；
	//   - ⚠️ 2026-11-21 订正：原版 AuthMapper.selectUserGroupRole 还有三条过滤
	//     本实现**原先缺失**（⇒ 组被禁用/软删、成员关系过期后权限仍生效 ⇒ 越权）：
	//       and g.deleted = 0 / and g.status = 'enabled' / and ug.expiry_date > now()
	//     现已补齐（见上方 JOIN kb_u_group 与 expiry_date 条件）。
	//     ⚠️ 用 CURRENT_TIMESTAMP 而不是 now()：两者在 MySQL/Postgres 上**完全等价**
	//     （MySQL 的 CURRENT_TIMESTAMP ≡ NOW()，Postgres 的 ≡ now()），
	//     但 SQLite 只有 CURRENT_TIMESTAMP ⇒ 离线测试库（AutoMigrate 出来的
	//     sqlite）跑这条 JOIN 时 now() 会报 "no such function: now"。
	//     同仓 biz/service/menu.go 与 biz/service/auth_authority.go 两条路径
	//     本来就带 expiry/组状态过滤 ⇒ 三套语义已收敛为同一口径；
	//   - 悬空/已删角色的 group_role 行：原实现装配时 roleByID 查不到 ⇒ continue，
	//     此处被 INNER JOIN 直接丢弃——对装配结果等价；
	//   - 成员无组角色 / 用户无成员的早退路径 ⇒ JOIN 无行 ⇒ 装配零次 ⇒ 同返回空集；
	//   - 装配是集合语义（setVerbs 幂等、写 map），行序无关。
	// 注意：d 若自带预设条件会摊到 JOIN 各表上——现有调用点均传裸 s.DB。
	var rows []groupRoleRuleRow
	if err := d.Table("kb_u_group_role").
		Select("kb_u_group_role.scope_cluster, kb_u_group_role.scope_namespace, "+
			"kb_u_role.scope_type AS role_scope_type, kb_u_role.role_rules AS role_rules").
		Joins("JOIN kb_u_user_group ON kb_u_user_group.kb_group_id = kb_u_group_role.kb_group_id AND kb_u_user_group.deleted = 0").
		Joins("JOIN kb_u_group AS g ON g.id = kb_u_user_group.kb_group_id AND g.deleted = 0 AND g.status = 'enabled'").
		Joins("JOIN kb_u_role ON kb_u_role.id = kb_u_group_role.kb_role_id AND kb_u_role.deleted = 0").
		Where("kb_u_user_group.kb_user_id = ? AND kb_u_user_group.status = ?", userID, "enabled").
		Where("kb_u_user_group.expiry_date > CURRENT_TIMESTAMP").
		Where("kb_u_group_role.deleted = 0").
		Find(&rows).Error; err != nil {
		return nil, err
	}

	for i := range rows {
		gr := &rows[i]
		rules := ParseRules(gr.RoleRules)
		for _, rule := range rules {
			// 空 apiGroup（core 组）必须按 "api" 归一 —— 与 Evaluate 的 Key() 同口径。
			// 此前这里保留原样（"->pods"）而查找用 "api->pods" ⇒ core 组授权永不匹配。
			key := GroupKey(rule.APIGroup, rule.Resource)
			switch ScopeType(gr.RoleScopeType) {
			case ScopeKubuddy:
				setVerbs(a.Kubuddy, key, rule.Verbs)
			case ScopeCluster:
				cluster := gr.ScopeCluster
				if cluster == "" {
					cluster = "*"
				}
				if a.Cluster[key] == nil {
					a.Cluster[key] = map[string]map[string]bool{}
				}
				setVerbs(a.Cluster[key], cluster, rule.Verbs)
			case ScopeNamespace:
				cluster := gr.ScopeCluster
				if cluster == "" {
					cluster = "*"
				}
				ns := gr.ScopeNamespace
				if ns == "" {
					ns = "*"
				}
				if a.Namespace[key] == nil {
					a.Namespace[key] = map[string]map[string]bool{}
				}
				setVerbs(a.Namespace[key], cluster+"->"+ns, rule.Verbs)
			}
		}
	}
	return a, nil
}

// groupRoleRuleRow 是 LoadAuthority 单条 JOIN 的扫描行。
type groupRoleRuleRow struct {
	ScopeCluster   string `gorm:"column:scope_cluster"`
	ScopeNamespace string `gorm:"column:scope_namespace"`
	RoleScopeType  string `gorm:"column:role_scope_type"`
	RoleRules      string `gorm:"column:role_rules"`
}

func setVerbs(m map[string]map[string]bool, key string, verbs []string) {
	if m[key] == nil {
		m[key] = map[string]bool{}
	}
	for _, v := range verbs {
		m[key][normalizeRuleVerb(v)] = true
	}
}

// normalizeRuleVerb 对齐 KuboardRoleSpecRuleVerbEnum.fromString（@JsonCreator）。
//
// 角色规则 JSON 里的 verbs 经 Jackson 绑定到枚举时会做别名折叠：
// apply/patch ⇒ update、deletecollection ⇒ delete，其余按枚举名取值。
// 请求侧的 verb（URL 分析 / @RequestParam 绑定）已是规范名，故只在**规则入库解析**时归一。
func normalizeRuleVerb(v string) string {
	switch v {
	case "apply", "patch":
		return "update"
	case "deletecollection":
		return "delete"
	}
	return v
}

// ParseRules 解析 kb_u_role.role_rules（JSON 文本）——roles 规则 JSON 的唯一
// 解析单源（biz/service 的菜单视图也经本函数收编，消除双写点）。
func ParseRules(raw string) []Rule {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var wrapper struct {
		Rules []Rule `json:"rules"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapper); err != nil {
		return nil
	}
	return wrapper.Rules
}

// Evaluate 判定资源访问是否被允许。
//
// 对齐原 KuboardUserAuthority.evaluate：
//
//	group 为空 ⇒ 置为 "api"
//	kuboard 作用域：依次查 "{group}->{resource}" / "{group}->*" / "*->*"
//	cluster 作用域：同上，但还要匹配 cluster（或 "*"）
//	namespace 作用域：同上，但还要匹配 "cluster->namespace"（或 "*"）
//
// ⚠️ 原版第一行是 `apiResource.getGroup().equals("")` —— group 为 null 时抛 NPE。
// Go 侧不模拟 NPE，由调用方在 evaluate 前判定（见 biz/service/k8s_proxy.go）。
func (a *Authority) Evaluate(r *ApiResource) bool {
	if !r.Acceptable {
		return true
	}
	// ⚠ 原版 propNotFound 只判 **null**（KuboardUserAuthority.evaluate 的
	//  `propNotFound(resourceRuntime, "resource", resourceRuntime.getResource())`
	//  —— 空串**不算缺**）⇒ resource="" 仍继续走三键匹配。
	// 复刻端此前把空串当缺 ⇒ 少一次放行：
	// GET /api/k8s.kuboard.cn/v4/list-nodes?clusterId=&resource= 原版 502（鉴权过、
	// 建客户端失败）/ 复刻 403（鉴权没过）。
	//
	// 「resource 为 null ⇒ 已认证即放行」这条在上游位于 **checkAuthority**
	// （KuboardAuthorizationManagerUrl.java:63-64，判 null 后直接 grant），
	// 本仓对应 pkg/middleware/apiauthz.go 的 `res.Resource == ""` 分支
	// ⇒ 真正的 null 语义在那一层，本函数不必再兜。
	switch r.ScopeType {
	case ScopeKubuddy:
		keys := []string{r.Key(), groupOf(r) + "->*", "*->*"}
		for _, k := range keys {
			if verbs, ok := a.Kubuddy[k]; ok && verbs[string(r.Verb)] {
				return true
			}
		}
		// 特例放行（原 evaluate 硬编码）：audit.kuboard.cn 的 audit-event get 恒放行
		if groupOf(r) == "audit.kuboard.cn" && r.Verb == VerbGet && r.Resource == "audit-event" {
			return true
		}
		return false

	case ScopeCluster:
		// ⚠ 原版 propNotFound 只判 **null**
		// （KuboardUserAuthority.evaluate 的
		//  `propNotFound(resourceRuntime, "cluster", resourceRuntime.getCluster())`
		//  —— 空串**不算缺**）⇒ cluster="" 仍继续走三键匹配，最终落到 "*" 兜底。
		//
		// 复刻端此前把空串当缺 ⇒ 少一次放行 ⇒ 与原版差一个状态码：
		// GET /api/k8s.kuboard.cn/v4/list-nodes?clusterId= 原版 502（鉴权过、
		// 建客户端失败）/ 复刻 403（鉴权没过）。
		//
		// 本仓所有 ApiResource 构造点都传**真实值**（URL 段 / 查询参数），
		// 空串即「有值但为空」⇒ 这里不再提前拒绝。
		keys := []string{r.Key(), groupOf(r) + "->*", "*->*"}
		for _, k := range keys {
			m, ok := a.Cluster[k]
			if !ok {
				continue
			}
			for _, c := range []string{r.Cluster, "*"} {
				if verbs, ok := m[c]; ok && verbs[string(r.Verb)] {
					return true
				}
			}
		}
		// 特例放行（原 evaluate 硬编码）：
		// api/list/kuboardaddons 与 apiregistration.k8s.io/list/apiservices 恒放行
		if groupOf(r) == "api" && r.Verb == VerbList && r.Resource == "kuboardaddons" {
			return true
		}
		if groupOf(r) == "apiregistration.k8s.io" && r.Verb == VerbList && r.Resource == "apiservices" {
			return true
		}
		return false

	case ScopeNamespace:
		if r.Cluster == "" || r.Namespace == "" {
			return false
		}
		keys := []string{r.Key(), groupOf(r) + "->*", "*->*"}
		// 原版 namespaceKeys 只有 k0/k1/key2 三项（KuboardUserAuthority.evaluate），
		// **不含** "*->{ns}" —— 只授 "*" 集群 + 具名 ns 的规则在 evaluate 下不放行
		// （它只经 getAuthorizedClusterIdNamespace 折叠路径生效，见 selectCluster）。
		candidates := []string{
			r.Cluster + "->" + r.Namespace,
			r.Cluster + "->*",
			"*->*",
		}
		for _, k := range keys {
			m, ok := a.Namespace[k]
			if !ok {
				continue
			}
			for _, c := range candidates {
				if verbs, ok := m[c]; ok && verbs[string(r.Verb)] {
					return true
				}
			}
		}
		// 特例放行（原 evaluate 末尾硬编码）：
		// apiGroup=api、verb=get|list、namespace=kuboard、resource=services/proxy
		if groupOf(r) == "api" && (r.Verb == VerbGet || r.Verb == VerbList) &&
			r.Namespace == "kuboard" && r.Resource == "services/proxy" {
			return true
		}
		return false
	}
	return false
}

// GroupKey 返回规则的存储/查找键 "{group}->{resource}"。
//
// 空 apiGroup 表示 core 组，统一归一到 "api"（对齐原版 groupOf 与
// GetAuthorizedClusterIdNamespace 的口径）。存储与查找必须共用它：此前
// 存侧保留空串（"->pods"）、查侧归一（"api->pods"）⇒ core 组规则永不命中。
func GroupKey(apiGroup, resource string) string {
	g := apiGroup
	if g == "" {
		g = "api"
	}
	return g + "->" + resource
}

// groupOf 返回规则的 apiGroup（空组按 "api" 处理，与原版一致）。
func groupOf(r *ApiResource) string {
	g := r.Group
	if g == "" {
		g = "api"
	}
	return g
}

// GetAuthorizedClusterIdNamespace 对齐 KuboardUserAuthority.getAuthorizedClusterIdNamespace。
//
// namespaced=true  ⇒ 返回 "clusterId/namespace" 集合（TreeSet ⇒ 有序去重）；
// namespaced=false ⇒ 返回 clusterId 集合。
//
// 细节逐行对齐原版（含其 quirk）：
//   - apiGroup 空串 ⇒ 置 "api"；
//   - 三 key 收集：{g}->{r} / {g}->* / *->*；
//   - 命名空间作用域：收集到 "*->*" ⇒ 整体塌缩为单元素 ["*/*"]；
//     否则对每个 "X->*" 项折叠：删掉所有 "X->" 前缀项（含自身）再保留该 "X->*"；
//     最后把 "->" 全量替换为 "/"；
//   - 集群作用域：收集到 "*" ⇒ 塌缩为 ["*"]。
//
// ⚠️ 与 Evaluate 的 namespace 候选键**语义不同**（原版两处就不一致）：
// 这里的 "*->{ns}" 项**会被收集**并在 selectCluster 匹配时按 grantedClusterId=="*" 放行。
func (a *Authority) GetAuthorizedClusterIdNamespace(apiGroup, resource string, namespaced bool, verb Verb) []string {
	if apiGroup == "" {
		apiGroup = "api"
	}
	keys := []string{apiGroup + "->" + resource, apiGroup + "->*", "*->*"}

	collect := func(m map[string]map[string]map[string]bool) map[string]bool {
		result := map[string]bool{}
		for _, key := range keys {
			rule := m[key]
			for _, scope := range sortedMapKeys(rule) {
				if rule[scope][string(verb)] {
					result[scope] = true
				}
			}
		}
		return result
	}

	if namespaced {
		result := collect(a.Namespace)
		if result["*->*"] {
			result = map[string]bool{"*->*": true}
		} else {
			// 折叠快照：取原集合中所有 "X->*" 项（TreeSet 序），逐项删除 "X->" 前缀项后保留
			starScopes := make([]string, 0, len(result))
			for k := range result {
				if strings.HasSuffix(k, "->*") {
					starScopes = append(starScopes, k)
				}
			}
			sort.Strings(starScopes)
			for _, clusterScope := range starScopes {
				prefix := strings.Split(clusterScope, "->")[0] + "->"
				for k := range result {
					if strings.HasPrefix(k, prefix) {
						delete(result, k)
					}
				}
				result[clusterScope] = true
			}
		}
		out := make([]string, 0, len(result))
		for k := range result {
			out = append(out, strings.ReplaceAll(k, "->", "/"))
		}
		sort.Strings(out)
		return out
	}

	result := collect(a.Cluster)
	if result["*"] {
		return []string{"*"}
	}
	out := make([]string, 0, len(result))
	for k := range result {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sortedMapKeys 返回 map 的有序键（对齐 TreeMap.keySet() 的遍历序）。
func sortedMapKeys(m map[string]map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
