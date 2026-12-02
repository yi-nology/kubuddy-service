package service

// 认证域（auth）里的「授权规则」与「可授权权限」相关路由。
//
// 包含：
//   - UserController.reviewUserAccessRule  （授权规则）
//   - GroupController.reviewGroupAccessRule（授权规则）
//   - AuthorityOptionController.getAuthorityOptions（可授权的权限）
//   - AuthorityOptionController.getAuthorityCatalog（按菜单授权的业务目录）

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册授权规则与可授权权限相关路由。
func init() {
	Register("AuthorityOptionController.getAuthorityOptions", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getAuthorityOptions(ctx, c, req)
	})
	Register("AuthorityOptionController.getAuthorityCatalog", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getAuthorityCatalog(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 授权规则（access rules）
// ---------------------------------------------------------------------------

// authAuthEntity 是 AuthMapper 的联表结果（用户组 → 角色 → 作用域）。
type authAuthEntity struct {
	GroupID          string
	GroupName        string
	ScopeCluster     string
	ScopeClusterName *string
	ScopeNamespace   string
	RoleID           string
	RoleName         string
	ScopeType        string
	RoleRules        string
}

// authRoleRule 是 KuboardRoleSpecRule。
type authRoleRule struct {
	APIGroup string
	Resource string
	Verbs    []string
}

// authAccessRule 是 KuboardAuthAccessRules 的内部形态。
type authAccessRule struct {
	ScopeType        string
	ScopeCluster     string
	ScopeClusterName *string
	ScopeNamespace   string
	DerivedFromGroup []string
	DerivedFromRole  []string
	Rules            []*authRoleRule
}

// authAccessRuleOut 构造 KuboardAuthAccessRules 的 JSON。
//
// 字段顺序 = KuboardAuthAccessRules 的声明顺序。
func authAccessRuleOut(rule *authAccessRule) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("scopeType", rule.ScopeType)
	out.Put("scopeCluster", rule.ScopeCluster)
	authPutStr(out, "scopeClusterName", rule.ScopeClusterName)
	out.Put("scopeNamespace", rule.ScopeNamespace)
	out.Put("derivedFromGroup", rule.DerivedFromGroup)
	out.Put("derivedFromRole", rule.DerivedFromRole)

	rules := make([]any, 0, len(rule.Rules))
	for _, r := range rule.Rules {
		rules = append(rules, orderedmap.New().
			Put("apiGroup", r.APIGroup).
			Put("resource", r.Resource).
			Put("verbs", r.Verbs))
	}
	out.Put("rules", rules)
	return out
}

// reviewUserAccessRule 实现 GET /api/auth.kuboard.cn/v4/users/{uid}/review-access-rule。
func (s *Services) reviewUserAccessRule(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.UserControllerReviewUserAccessRuleReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	userSource, ok := authParseEnumParam(c, "userSource",
		[]string{authSourceDAO, authSourceWebhook, authSourceOIDC})
	if !ok {
		return
	}
	if userSource == "" {
		userSource = authSourceDAO
	}

	entities, err := s.authSelectUserGroupRole(r.UID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	// 原版：dao 来源查不到绑定时，回退到 webhook 用户（递归进入 webhook 分支
	// ⇒ 影子行绑定 + webhook 分组两条来源）。
	if userSource == authSourceDAO && len(entities) == 0 {
		var webhookUser db.TableUser
		if s.DB.Where("username = ? AND source = ?", r.UID, authSourceWebhook).
			First(&webhookUser).Error == nil {
			entities, err = s.authSelectUserGroupRole(webhookUser.ID)
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, err.Error())
				return
			}
			entities = s.authAppendWebhookGroupEntities(entities, webhookUser.ID)
		}
	}

	// 原版 evaluateUserAccessRule 分支 B：webhook 来源 ⇒ 解析 username、
	// 拉取 webhook 分组并按组名加载角色（整段 try/catch ⇒ 失败时继续用 DB-only 分组）。
	if userSource == authSourceWebhook {
		entities = s.authAppendWebhookGroupEntities(entities, r.UID)
	}

	rules := authEvaluateAccessRule(entities)
	out := make([]any, 0, len(rules))
	for _, r := range rules {
		out = append(out, authAccessRuleOut(r))
	}
	response.OK(c, out)
}

// reviewGroupAccessRule 实现 GET /api/auth.kuboard.cn/v4/group/{uid}/review-access-rule。
func (s *Services) reviewGroupAccessRule(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.GroupControllerReviewGroupAccessRuleReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	entities, err := s.authSelectGroupRole(r.UID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	rules := authEvaluateAccessRule(entities)
	out := make([]any, 0, len(rules))
	for _, rule := range rules {
		out = append(out, authAccessRuleOut(rule))
	}
	response.OK(c, out)
}

// authSelectUserGroupRole 对齐原版 AuthMapper.selectUserGroupRole。
func (s *Services) authSelectUserGroupRole(userID string) ([]authAuthEntity, error) {
	sql := `
SELECT g.id AS group_id, g.name AS group_name, gr.scope_cluster AS scope_cluster,
       c.name AS scope_cluster_name, gr.scope_namespace AS scope_namespace,
       r.id AS role_id, r.name AS role_name, r.scope_type AS scope_type,
       r.role_rules AS role_rules
FROM kb_u_user_group AS ug
LEFT JOIN kb_u_group AS g ON g.id = ug.kb_group_id
LEFT JOIN kb_u_group_role AS gr ON ug.kb_group_id = gr.kb_group_id
LEFT JOIN kb_u_role AS r ON r.id = gr.kb_role_id
LEFT JOIN kb_cluster AS c ON c.id = gr.scope_cluster
WHERE ug.kb_user_id = ?
  AND ug.deleted = 0 AND g.deleted = 0 AND gr.deleted = 0 AND r.deleted = 0
  AND ug.status = 'enabled' AND ug.expiry_date > now() AND g.status = 'enabled'`

	var rows []authAuthEntity
	if err := s.DB.Raw(sql, userID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// authSelectGroupRole 对齐原版 AuthMapper.selectGroupRole。
func (s *Services) authSelectGroupRole(groupID string) ([]authAuthEntity, error) {
	sql := `
SELECT g.id AS group_id, g.name AS group_name, gr.scope_cluster AS scope_cluster,
       c.name AS scope_cluster_name, gr.scope_namespace AS scope_namespace,
       r.id AS role_id, r.name AS role_name, r.scope_type AS scope_type,
       r.role_rules AS role_rules
FROM kb_u_group AS g
LEFT JOIN kb_u_group_role AS gr ON g.id = gr.kb_group_id
LEFT JOIN kb_u_role AS r ON r.id = gr.kb_role_id
LEFT JOIN kb_cluster AS c ON c.id = gr.scope_cluster
WHERE g.id = ?
  AND g.deleted = 0 AND gr.deleted = 0 AND r.deleted = 0 AND g.status = 'enabled'`

	var rows []authAuthEntity
	if err := s.DB.Raw(sql, groupID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// authSelectGroupRoleByGroupNames 对齐原版 AuthMapper.selectGroupRoleByGroupNames
// （webhook 分组按**组名**加载角色；g.status='enabled'，无 ug 绑定条件）。
func (s *Services) authSelectGroupRoleByGroupNames(groupNames []string) ([]authAuthEntity, error) {
	sql := `
SELECT g.id AS group_id, g.name AS group_name, gr.scope_cluster AS scope_cluster,
       c.name AS scope_cluster_name, gr.scope_namespace AS scope_namespace,
       r.id AS role_id, r.name AS role_name, r.scope_type AS scope_type,
       r.role_rules AS role_rules
FROM kb_u_group AS g
LEFT JOIN kb_u_group_role AS gr ON g.id = gr.kb_group_id
LEFT JOIN kb_u_role AS r ON r.id = gr.kb_role_id
LEFT JOIN kb_cluster AS c ON c.id = gr.scope_cluster
WHERE g.name IN ?
  AND g.deleted = 0 AND gr.deleted = 0 AND r.deleted = 0 AND g.status = 'enabled'`

	var rows []authAuthEntity
	if err := s.DB.Raw(sql, groupNames).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// authAppendWebhookGroupEntities 对齐原版 evaluateUserAccessRule 的 webhook 分支：
//
//	username = resolveWebhookUsername(userId)（按 id 查行；查不到/username 空 ⇒ warn + 原始 id）
//	webhook.findByUsername(username) → groups → selectGroupRoleByGroupNames(groups) → append
//
// 整段对齐 Java 的 try/catch：**任何失败 ⇒ log.warn + 继续用 DB-only 分组**。
func (s *Services) authAppendWebhookGroupEntities(entities []authAuthEntity, userID string) []authAuthEntity {
	username := s.webhookResolveUsername(userID)

	wu, st, msg := s.webhookFindByUsername(username)
	if st != 0 || wu == nil {
		logx.Warn("webhook.findByUsername failed for username=" + username +
			", continuing with DB-only groups: " + msg)
		return entities
	}
	if len(wu.Groups) == 0 {
		return entities
	}

	extra, err := s.authSelectGroupRoleByGroupNames(wu.Groups)
	if err != nil {
		logx.Warn("webhook.findByUsername failed for username=" + username +
			", continuing with DB-only groups: " + err.Error())
		return entities
	}
	return append(entities, extra...)
}

// authEvaluateAccessRule 对齐原版 UserAccessRuleService.evaluateAccessRule。
//
// 语义：
//   - 按 scopeType/scopeCluster/scopeNamespace 归并
//   - 归并时合并 derivedFromGroup / derivedFromRole 与同名规则的 verbs
//   - ⚠️ 原版在遇到「同 key 下新的 apiGroup/resource 规则」时把 null 加进列表、
//     随后又被清理循环删掉 ⇒ **新规则实际被丢弃**，本实现保持一致
//   - 排序：scopeType 按**枚举声明顺序**，再按 scopeClusterName、scopeNamespace
func authEvaluateAccessRule(entities []authAuthEntity) []*authAccessRule {
	order := []string{}
	merged := map[string]*authAccessRule{}

	for _, e := range entities {
		scopeClusterName := e.ScopeClusterName
		if e.ScopeCluster == "*" {
			star := "*"
			scopeClusterName = &star
		}

		rule := &authAccessRule{
			ScopeType:        e.ScopeType,
			ScopeCluster:     e.ScopeCluster,
			ScopeClusterName: scopeClusterName,
			ScopeNamespace:   e.ScopeNamespace,
			DerivedFromGroup: []string{e.GroupID + "/" + e.GroupName},
			DerivedFromRole:  []string{e.RoleID + "/" + e.RoleName},
			Rules:            authParseRoleRuleList(e.RoleRules),
		}

		key := e.ScopeType + "/" + e.ScopeCluster + "/" + e.ScopeNamespace
		existing, ok := merged[key]
		if !ok {
			merged[key] = rule
			order = append(order, key)
			continue
		}

		existing.DerivedFromGroup = authAppendAll(existing.DerivedFromGroup, rule.DerivedFromGroup)
		existing.DerivedFromRole = authAppendAll(existing.DerivedFromRole, rule.DerivedFromRole)

		existingByKey := map[string]*authRoleRule{}
		for _, r := range existing.Rules {
			existingByKey[r.APIGroup+"/"+r.Resource] = r
		}
		for _, r := range rule.Rules {
			er, ok := existingByKey[r.APIGroup+"/"+r.Resource]
			if !ok {
				// 原版行为：新增的规则被丢弃（详见函数注释）。
				continue
			}
			for _, v := range r.Verbs {
				if !authContains(er.Verbs, v) {
					er.Verbs = append(er.Verbs, v)
				}
			}
		}
	}

	out := make([]*authAccessRule, 0, len(order))
	for _, k := range order {
		out = append(out, merged[k])
	}

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if authScopeTypeOrder(a.ScopeType) != authScopeTypeOrder(b.ScopeType) {
			return authScopeTypeOrder(a.ScopeType) < authScopeTypeOrder(b.ScopeType)
		}
		c1, c2 := authNullToZero(a.ScopeClusterName), authNullToZero(b.ScopeClusterName)
		if c1 != c2 {
			return c1 < c2
		}
		n1, n2 := authNullToZero(&a.ScopeNamespace), authNullToZero(&b.ScopeNamespace)
		return n1 < n2
	})

	for _, rule := range out {
		sort.SliceStable(rule.Rules, func(i, j int) bool {
			a, b := rule.Rules[i], rule.Rules[j]
			if a.APIGroup != b.APIGroup {
				return a.APIGroup < b.APIGroup
			}
			return authSortResourceKey(a.Resource) < authSortResourceKey(b.Resource)
		})
	}
	return out
}

// authNullToZero 把 nil 视为 "0"（对齐原版排序里的 null 处理）。
func authNullToZero(v *string) string {
	if v == nil {
		return "0"
	}
	return *v
}

// authSortResourceKey 对齐原版的资源名排序键（"/"→"0"，"-"→"1"）。
func authSortResourceKey(resource string) string {
	r := strings.ReplaceAll(resource, "/", "0")
	return strings.ReplaceAll(r, "-", "1")
}

// authContains 判断字符串是否在列表里。
func authContains(list []string, v string) bool {
	return slices.Contains(list, v)
}

// authAppendAll 合并两个列表（去重，保留原有顺序）。
func authAppendAll(dst, src []string) []string {
	for _, v := range src {
		if !authContains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}

// authParseRoleRuleList 解析角色 rules 文本里的 rules 数组。
func authParseRoleRuleList(raw string) []*authRoleRule {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var wrapper struct {
		Rules []struct {
			APIGroup string   `json:"apiGroup"`
			Resource string   `json:"resource"`
			Verbs    []string `json:"verbs"`
		} `json:"rules"`
	}
	if err := jsonUnmarshal([]byte(raw), &wrapper); err != nil {
		return nil
	}
	out := make([]*authRoleRule, 0, len(wrapper.Rules))
	for _, r := range wrapper.Rules {
		out = append(out, &authRoleRule{
			APIGroup: r.APIGroup,
			Resource: r.Resource,
			Verbs:    r.Verbs,
		})
	}
	return out
}

// ---------------------------------------------------------------------------
// 可授权的权限（AuthorityOptionController）
// ---------------------------------------------------------------------------

// authAuthorityOption 对应 KuboardAuthorityOption。
type authAuthorityOption struct {
	Group        string                   `json:"group"`
	GroupVersion string                   `json:"groupVersion,omitempty"`
	Resources    []*authAuthorityResource `json:"resources"`
}

// authAuthorityResource 对应 KuboardAuthorityOptionResource。
type authAuthorityResource struct {
	GroupName          string   `json:"groupName"`
	Name               string   `json:"name"`
	SingularName       *string  `json:"singularName,omitempty"`
	Namespaced         bool     `json:"namespaced"`
	Kind               *string  `json:"kind,omitempty"`
	Verbs              []string `json:"verbs"`
	StorageVersionHash *string  `json:"storageVersionHash,omitempty"`
	ShortNames         []string `json:"shortNames,omitempty"`
	Categories         []string `json:"categories,omitempty"`
}

// authAuthorityKubuddyNamespaced 是原版 AuthorityOptionService 的
// KUBOARD_NAMESPACED_RESOURCES（namespace 作用域下追加的 helm 资源）。
func authAuthorityKubuddyNamespaced() []*authAuthorityOption {
	helm := &authAuthorityOption{
		Group:        "helm.kuboard.cn",
		GroupVersion: "helm.kuboard.cn/v4",
		Resources: []*authAuthorityResource{
			{GroupName: "helm.kuboard.cn", Name: "releases",
				Verbs: []string{"get", "list", "create", "delete"}},
			{GroupName: "helm.kuboard.cn", Name: "releases/upgrade",
				Verbs: []string{"create"}},
			{GroupName: "helm.kuboard.cn", Name: "releases/rollback",
				Verbs: []string{"create"}},
			{GroupName: "helm.kuboard.cn", Name: "releases/cancel",
				Verbs: []string{"create"}},
		},
	}
	return []*authAuthorityOption{helm}
}

// getAuthorityOptions 实现 GET /api/auth.kuboard.cn/v4/authority-option。
func (s *Services) getAuthorityOptions(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.AuthorityOptionControllerGetAuthorityOptionsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	scopeType, ok := authCheckScopeType(c, r.Type)
	if !ok {
		return
	}
	hide, ok := authParseEnumParam(c, "hideItemsForAllUser", []string{"true", "false"})
	if !ok {
		return
	}
	hideItems := hide != "false"

	options, err := s.authAuthorityOptions(scopeType, hideItems)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 上游 AuthorityOptionController.java:63：response.setWarnings(result.getWarnings())
	// ⇒ 顶层**必须**有 warnings 键；warnings 取自 KuboardAuthorityOptionResult
	// （cn/kuboard/auth/model/KuboardAuthorityOptionResult.java:9，默认空 ArrayList）
	// ⇒ 本端点恒为 "warnings":[]（复刻没有「模板集群不可达」那条 warning 来源：
	// 上游 AuthorityOptionService.java:183-198 的告警只在集群发现失败时产生）。
	response.OKWithWarnings(c, options, nil)
}

// getAuthorityCatalog 实现 GET /api/auth.kuboard.cn/v4/authority-option/catalog。
func (s *Services) getAuthorityCatalog(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*auth.AuthorityOptionControllerGetAuthorityCatalogReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	scopeType, ok := authCheckScopeType(c, r.Type)
	if !ok {
		return
	}
	hide, ok := authParseEnumParam(c, "hideItemsForAllUser", []string{"true", "false"})
	if !ok {
		return
	}
	hideItems := hide != "false"

	options, err := s.authAuthorityOptions(scopeType, hideItems)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	menus, err := s.buildMenuTree()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "解析菜单失败: "+err.Error())
		return
	}

	verbsMap := authVerbsMap(options)
	result := []*authCatalogNode{}
	for _, item := range menus {
		authWalkCatalogNode(item, scopeType, verbsMap, &result, nil)
	}

	out := make([]any, 0, len(result))
	for _, node := range result {
		out = append(out, authCatalogNodeOut(node))
	}
	response.OK(c, out)
}

// authCheckScopeType 校验作用域类型参数。
//
// 原版：type 是必填的枚举；非法值 ⇒ ProblemDetail "Failed to convert 'type' with value: 'x'"。
func authCheckScopeType(c *app.RequestContext, value string) (string, bool) {
	switch value {
	case "kuboard", "cluster", "namespace":
		return value, true
	case "":
		return "kuboard", true
	}
	problem.Write(c, http.StatusBadRequest, "Bad Request",
		"Failed to convert 'type' with value: '"+value+"'")
	return "", false
}

// authAuthorityOptions 按作用域类型产出可授权权限列表。
//
// 对齐原版 AuthorityOptionService.getAuthorityOptions：
//   - kuboard 作用域来自「Kuboard 自身 API」的权限表
//   - cluster / namespace 作用域在没有 ready 集群时来自内置 JSON
func (s *Services) authAuthorityOptions(scopeType string, hide bool) ([]*authAuthorityOption, error) {
	switch scopeType {
	case "kuboard":
		raw := authAuthorityKubuddyJSON
		if !hide {
			raw = authAuthorityKubuddyAllJSON
		}
		var out []*authAuthorityOption
		if err := jsonUnmarshal([]byte(raw), &out); err != nil {
			return nil, err
		}
		return out, nil
	case "cluster":
		var out []*authAuthorityOption
		if err := jsonUnmarshal([]byte(authAuthorityClusterJSON), &out); err != nil {
			return nil, err
		}
		return out, nil
	case "namespace":
		var out []*authAuthorityOption
		if err := jsonUnmarshal([]byte(authAuthorityNamespaceJSON), &out); err != nil {
			return nil, err
		}
		out = append(out, authAuthorityKubuddyNamespaced()...)
		return out, nil
	}
	return nil, nil
}

// authVerbsMap 把权限列表转成「apiGroup → resource → verbs」。
func authVerbsMap(options []*authAuthorityOption) map[string]map[string]map[string]bool {
	out := map[string]map[string]map[string]bool{}
	for _, opt := range options {
		group := authNormAPIGroup(opt.Group)
		if _, ok := out[group]; !ok {
			out[group] = map[string]map[string]bool{}
		}
		for _, res := range opt.Resources {
			if _, ok := out[group][res.Name]; !ok {
				out[group][res.Name] = map[string]bool{}
			}
			for _, v := range res.Verbs {
				out[group][res.Name][v] = true
			}
		}
	}
	return out
}

// authNormAPIGroup 对齐原版 normApiGroup（空 ⇒ "api"）。
func authNormAPIGroup(group string) string {
	if group == "" {
		return "api"
	}
	return group
}

// authCatalogNode 是 KuboardAuthorityCatalogNode 的内部形态。
type authCatalogNode struct {
	key       string
	title     string
	titleEn   string
	icon      string
	svgicon   string
	scopeType string
	apiGroup  string
	resource  string
	verbs     []string
	children  []*authCatalogNode
}

// authCatalogNodeOut 构造 KuboardAuthorityCatalogNode 的 JSON。
func authCatalogNodeOut(node *authCatalogNode) *orderedmap.Map {
	out := orderedmap.New()
	out.Put("key", node.key)
	authPutNonEmpty(out, "title", node.title)
	authPutNonEmpty(out, "titleEn", node.titleEn)
	authPutNonEmpty(out, "icon", node.icon)
	authPutNonEmpty(out, "svgicon", node.svgicon)
	authPutNonEmpty(out, "scopeType", node.scopeType)
	authPutNonEmpty(out, "apiGroup", node.apiGroup)
	authPutNonEmpty(out, "resource", node.resource)
	out.Put("verbs", node.verbs)
	children := make([]any, 0, len(node.children))
	for _, child := range node.children {
		children = append(children, authCatalogNodeOut(child))
	}
	out.Put("children", children)
	return out
}

// authPutNonEmpty 写入非空字符串（空 ⇒ 不出现）。
func authPutNonEmpty(m *orderedmap.Map, key, value string) {
	if value == "" {
		return
	}
	m.Put(key, value)
}

// authSavableVerbOrder 是原版的 SAVABLE_VERB_ORDER。
var authSavableVerbOrder = []string{"list", "get", "create", "update", "delete"}

// authApplySavableVerbs 按固定顺序挑出可保存的 verb。
func authApplySavableVerbs(node *authCatalogNode, avail map[string]bool) {
	verbs := []string{}
	for _, v := range authSavableVerbOrder {
		if avail[v] {
			verbs = append(verbs, v)
		}
	}
	node.verbs = verbs
}

// authWalkCatalogNode 对齐原版 AuthorityOptionService.walkCatalogNode。
func authWalkCatalogNode(item *menuNodeOut, scopeType string,
	verbsMap map[string]map[string]map[string]bool,
	siblings *[]*authCatalogNode, resourceAcc *authCatalogNode) {

	if item == nil {
		return
	}
	if item.Path == "/profile" {
		return
	}

	// 原版判定的是 auth.apiGroup / auth.resource 是否为 **null**（不是空串）：
	// 核心 api 组的 apiGroup 是空串，仍然算「资源节点」。
	isResourceOp := item.Auth != nil && item.Auth.Resource != "" &&
		item.Auth.ScopeType == scopeType
	if !isResourceOp {
		if resourceAcc != nil {
			return
		}
		groupNode := &authCatalogNode{key: item.Path}
		if groupNode.key == "" && item.Name != nil {
			groupNode.key = *item.Name
		}
		if item.Meta != nil {
			groupNode.title = item.Meta.Title
			groupNode.titleEn = item.Meta.TitleEn
			groupNode.icon = item.Meta.Icon
			groupNode.svgicon = item.Meta.Svgicon
		}
		if item.Children != nil {
			for _, child := range *item.Children {
				authWalkCatalogNode(child, scopeType, verbsMap, &groupNode.children, nil)
			}
		}
		if len(groupNode.children) > 0 {
			*siblings = append(*siblings, groupNode)
		}
		return
	}

	apiGroup := authNormAPIGroup(item.Auth.APIGroup)
	resource := item.Auth.Resource
	avail := map[string]bool{}
	if res, ok := verbsMap[apiGroup]; ok {
		if vs, ok := res[resource]; ok {
			avail = vs
		}
	}
	if len(avail) == 0 {
		return
	}

	if resourceAcc != nil {
		authApplySavableVerbs(resourceAcc, avail)
		if item.Children != nil {
			for _, child := range *item.Children {
				authWalkCatalogNode(child, scopeType, verbsMap, siblings, resourceAcc)
			}
		}
		return
	}

	key := scopeType + "->" + apiGroup + "->" + resource
	var resNode *authCatalogNode
	for _, n := range *siblings {
		if n.key == key {
			resNode = n
			break
		}
	}
	if resNode == nil {
		resNode = &authCatalogNode{
			key:       key,
			scopeType: scopeType,
			apiGroup:  apiGroup,
			resource:  resource,
		}
		if item.Meta != nil {
			resNode.title = item.Meta.Title
			resNode.titleEn = item.Meta.TitleEn
			resNode.icon = item.Meta.Icon
			resNode.svgicon = item.Meta.Svgicon
		}
		*siblings = append(*siblings, resNode)
	} else if item.Auth.Verb == "list" && item.Meta != nil {
		resNode.title = item.Meta.Title
		resNode.titleEn = item.Meta.TitleEn
	}

	authApplySavableVerbs(resNode, avail)
	if item.Children != nil {
		for _, child := range *item.Children {
			authWalkCatalogNode(child, scopeType, verbsMap, siblings, resNode)
		}
	}
}
