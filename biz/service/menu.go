package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/cache"
	"github.com/oekit/pkg/ptrx"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/middleware"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/resources"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// init 注册菜单与个人资料相关路由。
func init() {
	Register("LoginController.getAuthorizedMenuList", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getAuthorizedMenuList(ctx, c)
	})
	Register("LoginController.getPasswordPolicy", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getPasswordPolicy(ctx, c)
	})
	Register("LoginController.getLoginUserProfile", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getLoginUserProfile(ctx, c)
	})
}

// menuMetaOut 是菜单节点的 meta 输出结构。
//
// 字段顺序与原版的 LinkedHashMap 插入顺序一致。
// K8s 资源节点独有 hasDetailsPage / hasEditPage / canCreateFromForm /
// canCreateFromYaml —— 用指针 + omitempty 表达「非 K8s 节点不出现」。
type menuMetaOut struct {
	Icon              string `json:"icon,omitempty"`
	Svgicon           string `json:"svgicon,omitempty"`
	Title             string `json:"title"`
	TitleEn           string `json:"titleEn"`
	ActiveMenu        string `json:"activeMenu,omitempty"`
	IsLink            string `json:"isLink"`
	IsHide            bool   `json:"isHide"`
	IsFull            bool   `json:"isFull"`
	IsAffix           bool   `json:"isAffix"`
	IsKeepAlive       bool   `json:"isKeepAlive"`
	HasDetailsPage    *bool  `json:"hasDetailsPage,omitempty"`
	HasEditPage       *bool  `json:"hasEditPage,omitempty"`
	CanCreateFromForm *bool  `json:"canCreateFromForm,omitempty"`
	CanCreateFromYaml *bool  `json:"canCreateFromYaml,omitempty"`
	Disableable       bool   `json:"disableable"`
	Level             int    `json:"level"`
	Scope             string `json:"scope,omitempty"`
}

// menuAuthOut 是菜单节点上的授权声明。
type menuAuthOut struct {
	ScopeType string `json:"scopeType"`
	APIGroup  string `json:"apiGroup"`
	Resource  string `json:"resource"`
	Verb      string `json:"verb,omitempty"`
}

// menuChildren 是子节点列表。指针语义对齐 Java children 的 null/empty 区分：
// nil = 从未有过子节点（序列化时省略字段）；非 nil 空列表 = 子节点全被移除（序列化 []）。
type menuChildren []*menuNodeOut

// childrenPtr 把切片包成指针（非 nil ⇒ 序列化时字段保留，空列表输出 []）。
func childrenPtr(s []*menuNodeOut) *menuChildren {
	return (*menuChildren)(&s)
}

// menuNodeOut 是菜单树节点。
type menuNodeOut struct {
	Path      string        `json:"path"`
	Name      *string       `json:"name,omitempty"`
	Component string        `json:"component,omitempty"`
	Auth      *menuAuthOut  `json:"auth,omitempty"`
	Meta      *menuMetaOut  `json:"meta"`
	Children  *menuChildren `json:"children,omitempty"`
}

// getAuthorizedMenuList 实现 GET /api/login.kuboard.cn/v4/login-menu。
//
// 对应原 LoginService.getAuthorizedMenuList：
//
//	menus          —— menu.yaml 解析出的菜单树，并用 menu-k8s.yaml 展开 K8s 资源节点
//	accessRules    —— 当前用户的权限规则（由 用户组→角色 推导）
//	authTimeAndSign —— "时间戳#md5(时间戳+盐)#md5(权限快照)"，前端回带在 Kb-Auth-Time 头
//	globalSettings —— 全局开关
//	extraData      —— 加密的附加数据
func (s *Services) getAuthorizedMenuList(ctx context.Context, c *app.RequestContext) {
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	// 对齐原 LoginServiceMenu.getAuthorizedMenuList：先 evict 再 getKuboardUserAuthority，
	// 重建时的 [StaleLogin]/[AccountExpired] 由 KuboardExceptionHandler 接住 ⇒ 500 形态
	// （application/json + vary: accept-encoding + chunked，code=500）。
	auth.EvictAuthority(u.Source, u.ID)
	evictAuthTimeEntry(u.ID) // 权威缓存条目同步驱逐（原 @CacheEvict 同点；菜单随后重建）
	if err := auth.CheckAuthority(s.DB, u); err != nil {
		// 分族对齐原版：[StaleLogin]/[AccountExpired]（AccessDeniedException）由
		// KuboardExceptionHandler 按异常兜底 ⇒ 500 形态（既有实测）；missing-row 是
		// KbAssert 的 KuboardException ⇒ handleKuboardException ⇒ HTTP 401 + code 401。
		if _, ok := errors.AsType[*auth.UserRowMissingError](err); ok {
			response.Fail(c, http.StatusUnauthorized, err.Error())
		} else {
			response.Fail(c, http.StatusInternalServerError, err.Error())
		}
		return
	}

	menus, err := s.cachedMenuTree()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "解析菜单失败: "+err.Error())
		return
	}
	// 对齐原 LoginServiceMenuLoader.loadFullMenu（@Cacheable 缓存装载时刻）
	stampMenuLoaded()

	// 被禁用的 K8s 资源 ⇒ 菜单项隐藏（对齐原 applyDisabledResources）
	menuCfg := s.Conf.LoadConfigMenu()
	applyDisabledResources(menus, menuCfg)

	// 权限过滤：有 auth 的节点按权限判定（不通过 ⇒ 整项移除），无 auth 但有子节点
	// 的节点，子节点全隐藏 ⇒ 自己隐藏（对齐原 LoginServiceMenu.authorizeMenuItems；
	// Java 原版在 evaluateUserAccessRule 之后才做 authorizeMenuItems）
	rules, err := s.buildAccessRules(u.ID, u.Source)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "计算权限失败: "+err.Error())
		return
	}
	menus = authorizeMenuItems(menus, newMenuAuthority(rules))

	// 对齐原 getAuthorizedMenuList 的 evict+getKuboardUserAuthority：
	// 每次菜单请求都重建权限缓存 ⇒ createdTime = 本次构建时刻

	login := s.Conf.LoadConfigLogin()

	out := newOrderedMap()
	out.Put("menus", menus)
	out.Put("accessRules", rules)
	out.Put("authTimeAndSign", s.stampAuthTimeEntry(u.ID, rules)) // 构建权威缓存条目（created/hash/signed 同源）
	out.Put("globalSettings", orderedmap.New().
		Put("enableUserRepositoryWebhook", login.EnableUserRepositoryWebhook).
		Put("enableMfa", login.EnableMfa).
		Put("mfaBindRequired", login.MfaBindRequired).
		Put("enableOidc", login.EnableOidc))
	out.Put("extraData", s.buildExtraData(requestID(ctx)))

	response.OK(c, out)
}

// buildMenuTree 解析 menu.yaml，展开 K8s 资源节点并补齐 meta。
// ---- 菜单缓存（对齐原 LoginServiceMenuLoader @Cacheable("KuboardMenu")）----
// 原版语义：菜单整树缓存，仅在 CRDs 全量同步成功（SyncTaskFullSyncResource:224-231
// evict("0000001")）或菜单配置变更时失效；另有 Caffeine expireAfterWrite 兜底
// （ConfigCache.kuboardMenu，默认 30 分钟）。集群健康相位翻转**不**失效 ⇒
// 菜单 CRD 分组可能滞后于实际 CRD 缓存（原版行为，复刻对齐）。
const (
	// menuCacheKey 是上游 @Cacheable("KuboardMenu") 的 cache key（菜单 id）。
	menuCacheKey = "0000001"
	// 默认参数 = ConfigCache.kuboardMenu（30 分钟 / 10 条）；启动时由
	// applyRuntimeCacheConfig 按库里的 ConfigCache 覆盖（上游同款 registerCustomCache）。
	menuCacheDefaultTTL = 30 * time.Minute
	menuCacheDefaultMax = 10
)

// menuCacheValue 是缓存值：oekit LocalCache 以 *T 存取，菜单树打包一层。
type menuCacheValue struct{ Trees []*menuNodeOut }

func newMenuTreeCache(ttl time.Duration, max int) *cache.LocalCache[menuCacheValue] {
	return cache.NewLocalCache(cache.LocalConfig[menuCacheValue]{
		TTL:               ttl,
		MaxSize:           max,
		NoBackgroundSweep: true,
		EvictPolicy:       cache.EvictFIFO,
	})
}

// menuCachePtr 指向当前生效的菜单缓存；ConfigureMenuCache 换新实例
// （对齐上游 CaffeineConfig 在启动/上下文刷新时 registerCustomCache）。
var menuCachePtr = func() *atomic.Pointer[cache.LocalCache[menuCacheValue]] {
	p := new(atomic.Pointer[cache.LocalCache[menuCacheValue]])
	p.Store(newMenuTreeCache(menuCacheDefaultTTL, menuCacheDefaultMax))
	return p
}()

func currentMenuCache() *cache.LocalCache[menuCacheValue] { return menuCachePtr.Load() }

// ConfigureMenuCache 按 ConfigCache.kuboardMenu 重建菜单缓存；非正参数回退默认
// （oekit LocalCache 的 TTL=0/MaxSize=0 表示不限制，与 Caffeine 的 0 语义相反）。
func ConfigureMenuCache(ttl time.Duration, max int) {
	if ttl <= 0 {
		ttl = menuCacheDefaultTTL
	}
	if max <= 0 {
		max = menuCacheDefaultMax
	}
	menuCachePtr.Store(newMenuTreeCache(ttl, max))
}

// evictKubuddyMenuCache 清空菜单缓存（对齐原 cache.evict("0000001")）。
func evictKubuddyMenuCache() {
	_ = currentMenuCache().Del(context.Background(), menuCacheKey)
}

// cachedMenuTree 返回缓存菜单树；无缓存/已过期则现算并写入。
func (s *Services) cachedMenuTree() ([]*menuNodeOut, error) {
	if v, err := currentMenuCache().Get(context.Background(), menuCacheKey); err == nil && v != nil {
		return v.Trees, nil
	}
	menus, err := s.buildMenuTree()
	if err != nil {
		return nil, err
	}
	_ = currentMenuCache().Set(context.Background(), menuCacheKey, &menuCacheValue{Trees: menus})
	return menus, nil
}

func (s *Services) buildMenuTree() ([]*menuNodeOut, error) {
	nodes, err := resources.LoadMenu()
	if err != nil {
		return nil, err
	}
	k8sResources, err := resources.LoadMenuK8s()
	if err != nil {
		return nil, err
	}
	out := make([]*menuNodeOut, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, convertMenu(n, 0, k8sResources))
	}
	// CRD 驱动的动态菜单（对齐原 loadMenuWrapper 里的 populateCustomResourceMenu）：
	// 在 K8s 资源展开之后、level 回填之前注入
	for _, item := range out {
		if item.Path == "/k8s/apiextensions.k8s.io" {
			s.populateCustomResourceMenu(item)
			break
		}
	}
	// level 在 K8s 展开**之后**按最终树深度统一赋值
	// （对齐原 LoginServiceMenuLoader.populateLevel）
	for _, item := range out {
		populateLevel(item, 0)
	}
	return out, nil
}

// populateCustomResourceMenu 对齐原
// LoginServiceMenuLoader.populateCustomResourceMenu。
//
// 规则：
//
//	· 从 kb_cluster_sync_data 取 CRD 定义（k8s_api_group=apiextensions.k8s.io
//	  且 k8s_resource_name=customresourcedefinitions），只取 cache_health_status='ready'
//	  的集群；distinct (k8s_name, column_1)
//	· k8s_name 形如 "<crName>.<group>"，按首个 "." 拆成 CR 名与 group
//	· group 升序 ⇒ 每个 group 一个 "cr-<group>" 节点（path /k8s/cr/<group>）
//	· 每个 group 内 CR 名升序 ⇒ "<crName>.<group>" 节点
//	  （path /k8s/cr/<group>/<crName>，component /k8s/apiextensions_k8s_io/crs/index）
//	· scope 来自 CRD 的 column_1（Cluster / Namespaced）；
//	  scopeType = Namespaced ⇒ namespace，否则 cluster
func (s *Services) populateCustomResourceMenu(parent *menuNodeOut) {
	type crdRow struct {
		Name      string  `gorm:"column:k8s_name"`
		ColumnOne *string `gorm:"column:column_1"`
	}
	var rows []crdRow
	err := s.DB.Model(&db.TableClusterSyncData{}).
		Select("DISTINCT k8s_name, column_1").
		Where("k8s_api_group = ? AND k8s_resource_name = ?",
			"apiextensions.k8s.io", "customresourcedefinitions").
		Where("cluster_id IN (?)", s.DB.Model(&db.TableCluster{}).
			Select("id").Where("cache_health_status = ?", "ready")).
		Find(&rows).Error
	if err != nil {
		logx.Warn("读取 CRD 缓存失败", "err", err)
		return
	}
	if len(rows) == 0 {
		return
	}

	// group → CR 名列表
	groupNames := map[string][]string{}
	var groups []string
	for _, r := range rows {
		idx := strings.Index(r.Name, ".")
		if idx < 0 {
			continue
		}
		crName := r.Name[:idx]
		group := r.Name[idx+1:]
		if _, ok := groupNames[group]; !ok {
			groups = append(groups, group)
		}
		groupNames[group] = append(groupNames[group], crName)
	}
	sort.Strings(groups)

	for _, group := range groups {
		groupItem := &menuNodeOut{
			Path: "/k8s/cr/" + group,
			Name: strPtr("cr-" + group),
			Meta: &menuMetaOut{
				Title:   group,
				TitleEn: group,
			},
		}
		crNames := groupNames[group]
		sort.Strings(crNames)
		var crChildren []*menuNodeOut
		for _, crName := range crNames {
			scopeType := "cluster"
			scope := ""
			for _, r := range rows {
				if r.Name == crName+"."+group {
					if r.ColumnOne != nil {
						scope = *r.ColumnOne
					}
					if scope == "Namespaced" {
						scopeType = "namespace"
					}
					break
				}
			}
			crChildren = append(crChildren, &menuNodeOut{
				Path:      "/k8s/cr/" + group + "/" + crName,
				Name:      strPtr(crName + "." + group),
				Component: "/k8s/apiextensions_k8s_io/crs/index",
				Auth: &menuAuthOut{
					ScopeType: scopeType,
					APIGroup:  group,
					Resource:  crName,
					Verb:      "list",
				},
				Meta: &menuMetaOut{
					Title:             crName,
					TitleEn:           crName,
					CanCreateFromYaml: boolPtr(true),
					Scope:             scope,
				},
			})
		}
		groupItem.Children = childrenPtr(crChildren)
		if parent.Children == nil {
			parent.Children = childrenPtr(nil)
		}
		*parent.Children = append(*parent.Children, groupItem)
	}
}

// populateLevel 按最终树深度回填 meta.level。
func populateLevel(item *menuNodeOut, level int) {
	if item.Meta == nil {
		item.Meta = &menuMetaOut{}
	}
	item.Meta.Level = level
	if item.Children != nil {
		for _, child := range *item.Children {
			populateLevel(child, level+1)
		}
	}
}

// convertMenu 把 menu.yaml 节点转成输出结构，并递归展开 K8s 资源。
//
// 对应原 LoginServiceMenuLoader.populateK8sMenu：
//
//	· 用 menu-k8s.yaml 里「菜单路径 → 资源列表」展开子节点
//	· 资源数 ≤ 1 且路径不是 /k8s/apiextensions.k8s.io 时，节点本身被资源项覆盖
//	· 有详情页/编辑页时再挂 detail / edit 子节点
func convertMenu(n resources.MenuNode, level int, k8s map[string][]resources.K8sResourceEntry) *menuNodeOut {
	item := &menuNodeOut{
		Path:      n.Path,
		Component: n.Component,
	}
	if n.Name != "" {
		nm := n.Name
		item.Name = &nm
	}
	if n.Auth != nil {
		item.Auth = &menuAuthOut{
			ScopeType: n.Auth.ScopeType,
			APIGroup:  n.Auth.APIGroup,
			Resource:  n.Auth.Resource,
			Verb:      n.Auth.Verb,
		}
	}
	meta := &menuMetaOut{}
	if n.Meta != nil {
		meta.Icon = n.Meta.Icon
		meta.Svgicon = n.Meta.Svgicon
		meta.Title = n.Meta.Title
		meta.TitleEn = n.Meta.TitleEn
		meta.ActiveMenu = n.Meta.ActiveMenu
		meta.IsHide = n.Meta.IsHide
		meta.IsFull = n.Meta.IsFull
		meta.IsAffix = n.Meta.IsAffix
		meta.IsKeepAlive = n.Meta.IsKeepAlive
		meta.Disableable = n.Meta.Disableable
	}
	item.Meta = meta

	var children []*menuNodeOut
	for _, child := range n.Children {
		children = append(children, convertMenu(child, level+1, k8s))
	}

	// K8s 资源展开
	if entries, ok := k8s[n.Path]; ok && len(entries) > 0 {
		merge := len(entries) <= 1 && n.Path != "/k8s/apiextensions.k8s.io"
		for _, e := range entries {
			resItem := buildK8sResourceItem(e)
			if merge {
				// 节点本身被资源项覆盖（保留原有 title/svgicon）
				merged := *resItem.Meta
				if meta.Title != "" {
					merged.Title = meta.Title
				}
				if meta.TitleEn != "" {
					merged.TitleEn = meta.TitleEn
				}
				if meta.Svgicon != "" {
					merged.Svgicon = meta.Svgicon
				}
				// 原版用 BeanUtils.copyProperties(listItem, menuItem)：
				// 连 **path** 一起覆盖成资源路径
				item.Path = resItem.Path
				item.Auth = resItem.Auth
				item.Name = resItem.Name
				item.Component = resItem.Component
				item.Meta = &merged
				if resItem.Children != nil {
					children = append(children, *resItem.Children...)
				}
			} else {
				children = append(children, resItem)
			}
		}
	}
	// 无 component 且无子节点的节点 ⇒ component 由路径推导（原版行为：
	// /cluster/import → /cluster/import/index）
	if item.Component == "" && len(children) == 0 {
		item.Component = item.Path + "/index"
	}
	if len(children) > 0 {
		item.Children = childrenPtr(children)
	}
	return item
}

// buildK8sResourceItem 生成一个 K8s 资源菜单项（含详情/编辑子节点）。
func buildK8sResourceItem(e resources.K8sResourceEntry) *menuNodeOut {
	apiGroup := e.APIGroup
	if apiGroup == "" {
		apiGroup = "api"
	}
	listPath := "/k8s/" + apiGroup + "/" + e.Resource
	listComponent := strings.ReplaceAll(listPath, ".", "_")

	scopeType := "cluster"
	if e.Namespaced {
		scopeType = "namespace"
	}

	canCreateFromForm := e.HasCreatePage || e.CanCreateFromEditPage

	item := &menuNodeOut{
		Path:      listPath,
		Name:      strPtr(apiGroup + "-" + e.Resource),
		Component: listComponent + "/index",
		Auth: &menuAuthOut{
			ScopeType: scopeType,
			APIGroup:  e.APIGroup,
			Resource:  e.Resource,
			Verb:      "list",
		},
		Meta: &menuMetaOut{
			Svgicon:           e.Svgicon,
			Title:             e.Title,
			TitleEn:           e.TitleEn,
			IsKeepAlive:       false,
			HasDetailsPage:    boolPtr(e.HasDetailsPage),
			HasEditPage:       boolPtr(e.HasEditPage),
			CanCreateFromForm: boolPtr(canCreateFromForm),
			CanCreateFromYaml: boolPtr(e.CanCreateFromYamlEnabled()),
		},
	}

	// 详情/编辑/新增子节点累积（有子节点时才设指针，无 ⇒ 保持 nil）
	var children []*menuNodeOut

	// 详情页
	if e.HasDetailsPage {
		detailsPath := "/k8s/:clusterId/" + e.APIGroup + "/:version"
		if e.APIGroup == "" {
			detailsPath = "/k8s/:clusterId/api/:version"
		}
		if e.Namespaced {
			detailsPath += "/namespaces/:namespace"
		}
		detailsPath += "/" + e.Resource + "/:name"

		children = append(children, &menuNodeOut{
			Path:      detailsPath,
			Name:      strPtr(e.APIGroup + "-" + e.Resource + "-view"),
			Component: listComponent + "/view/index",
			Auth: &menuAuthOut{
				ScopeType: scopeType,
				APIGroup:  e.APIGroup,
				Resource:  e.Resource,
				Verb:      "get",
			},
			Meta: &menuMetaOut{
				Svgicon:           e.Svgicon,
				Title:             e.Title + "详情",
				TitleEn:           e.TitleEn + " Details",
				ActiveMenu:        listPath,
				IsHide:            true,
				HasDetailsPage:    boolPtr(e.HasDetailsPage),
				HasEditPage:       boolPtr(e.HasEditPage),
				CanCreateFromForm: boolPtr(canCreateFromForm),
				CanCreateFromYaml: boolPtr(e.CanCreateFromYamlEnabled()),
			},
		})
	}

	// 编辑页
	if e.HasEditPage {
		editPath := "/k8s/:clusterId/" + e.APIGroup + "/:version"
		if e.APIGroup == "" {
			editPath = "/k8s/:clusterId/api/:version"
		}
		if e.Namespaced {
			editPath += "/namespaces/:namespace"
		}
		editPath += "/" + e.Resource + "/:name/edit"

		children = append(children, &menuNodeOut{
			Path:      editPath,
			Name:      strPtr(apiGroup + "-" + e.Resource + "-edit"),
			Component: listComponent + "/edit/index",
			Auth: &menuAuthOut{
				ScopeType: scopeType,
				APIGroup:  e.APIGroup,
				Resource:  e.Resource,
				Verb:      "update",
			},
			Meta: &menuMetaOut{
				Svgicon:           e.Svgicon,
				Title:             "编辑" + e.Title,
				TitleEn:           "Edit " + e.TitleEn,
				ActiveMenu:        listPath,
				IsHide:            true,
				HasDetailsPage:    boolPtr(e.HasDetailsPage),
				HasEditPage:       boolPtr(e.HasEditPage),
				CanCreateFromForm: boolPtr(canCreateFromForm),
				CanCreateFromYaml: boolPtr(e.CanCreateFromYamlEnabled()),
			},
		})
	}

	// 新增页（有创建页或可从编辑页创建时）
	if e.HasCreatePage || e.CanCreateFromEditPage {
		addPath := "/k8s/:clusterId/" + e.APIGroup + "/:version"
		if e.APIGroup == "" {
			addPath = "/k8s/:clusterId/api/:version"
		}
		if e.Namespaced {
			addPath += "/namespaces/:namespace"
		}
		addPath += "/" + e.Resource

		addComponent := listComponent + "/edit/index"
		if e.HasCreatePage {
			addComponent = listComponent + "/create/index"
		}

		children = append(children, &menuNodeOut{
			Path:      addPath,
			Name:      strPtr(apiGroup + "-" + e.Resource + "-add"),
			Component: addComponent,
			Auth: &menuAuthOut{
				ScopeType: scopeType,
				APIGroup:  e.APIGroup,
				Resource:  e.Resource,
				Verb:      "create",
			},
			Meta: &menuMetaOut{
				Svgicon:           e.Svgicon,
				Title:             "新增" + e.Title,
				TitleEn:           "Add " + e.TitleEn,
				ActiveMenu:        listPath,
				IsHide:            true,
				HasDetailsPage:    boolPtr(e.HasDetailsPage),
				HasEditPage:       boolPtr(e.HasEditPage),
				CanCreateFromForm: boolPtr(true),
				CanCreateFromYaml: boolPtr(e.CanCreateFromYamlEnabled()),
			},
		})
	}
	if len(children) > 0 {
		item.Children = childrenPtr(children)
	}
	return item
}

// applyDisabledResources 对齐原 LoginServiceMenuLoader.applyDisabledResources：
//
//	· 资源键由路径推导：/k8s/{apiGroup}/{resource} ⇒ "{apiGroup}/{resource}"（api ⇒ 空组）
//	· 键在 ConfigMenu.disabledResources 里 ⇒ 隐藏
//	· 清单为空（resetAll）⇒ 不隐藏任何资源
func applyDisabledResources(items []*menuNodeOut, cfg *sysconf.ConfigMenu) {
	for _, item := range items {
		if !strings.HasPrefix(item.Path, "/k8s/cr/") {
			key := resolveResourceKey(item.Path)
			if key == "" && item.Meta != nil && item.Meta.Disableable {
				key = item.Path
			}
			if key != "" && item.Meta != nil {
				disabledHide := !cfg.ResetAll() && cfg.IsResourceDisabled(key)
				item.Meta.IsHide = item.Meta.IsHide || disabledHide
			}
			if item.Children != nil {
				applyDisabledResources(*item.Children, cfg)
			}
		}
	}
}

// authorizeMenuItems 对齐原 LoginServiceMenu.authorizeMenuItems：
//
//	· 先递归处理子节点（Java filter 里 setChildren(authorize(...)) 在 auth 判定之前）
//	· 有 auth 的节点 → kuboard 范围走 evaluate、其余走 evaluateK8sMenu，不通过则**整项移除**
//	· 无 auth 且无子节点 → 保留
//	· 无 auth 且有子节点 → 子节点全隐藏 ⇒ 自己隐藏（被移除的子节点不计入可见判断）
//
// ⚠️ 本函数会**就地修改**节点（重赋 Children / 改 Meta.IsHide）。原版菜单树是
// @Cacheable 的共享对象 ⇒ 过滤必须作用在**深拷贝**上，否则第一个低权限用户的
// 过滤会永久污染缓存树（后续所有用户菜单缺节点——ISSUE-005 e2e 多用户序列实测
// 复现：webhook 用户请求后 admin 菜单从 297 节点掉到 41）。
func authorizeMenuItems(items []*menuNodeOut, ev *menuAuthority) []*menuNodeOut {
	return authorizeMenuItemsOn(deepCopyMenuTree(items), ev)
}

// deepCopyMenuTree 深拷贝菜单树（Name/Meta/Auth 指针与 Children 全部重建）。
func deepCopyMenuTree(items []*menuNodeOut) []*menuNodeOut {
	out := make([]*menuNodeOut, 0, len(items))
	for _, n := range items {
		if n == nil {
			continue
		}
		c := *n
		if n.Name != nil {
			nm := *n.Name
			c.Name = &nm
		}
		if n.Meta != nil {
			mc := *n.Meta
			if n.Meta.HasDetailsPage != nil {
				v := *n.Meta.HasDetailsPage
				mc.HasDetailsPage = &v
			}
			if n.Meta.HasEditPage != nil {
				v := *n.Meta.HasEditPage
				mc.HasEditPage = &v
			}
			if n.Meta.CanCreateFromForm != nil {
				v := *n.Meta.CanCreateFromForm
				mc.CanCreateFromForm = &v
			}
			if n.Meta.CanCreateFromYaml != nil {
				v := *n.Meta.CanCreateFromYaml
				mc.CanCreateFromYaml = &v
			}
			c.Meta = &mc
		}
		if n.Auth != nil {
			ac := *n.Auth
			c.Auth = &ac
		}
		if n.Children != nil {
			ch := deepCopyMenuTree(*n.Children)
			c.Children = childrenPtr(ch)
		}
		out = append(out, &c)
	}
	return out
}

// authorizeMenuItemsOn 在可变副本上执行过滤（authorizeMenuItems 原主体）。
func authorizeMenuItemsOn(items []*menuNodeOut, ev *menuAuthority) []*menuNodeOut {
	out := make([]*menuNodeOut, 0, len(items))
	for _, item := range items {
		if item.Children != nil {
			item.Children = childrenPtr(authorizeMenuItems(*item.Children, ev))
		}
		if item.Auth != nil {
			// 对齐原版 LoginServiceMenu.populateApiResource（:103-111）：
			// builder().build() 的 verb 是 null，setVerb(arr.getVerb()) 是空操作，
			// 随后兜底 ⇒ **所有菜单项一律用 list 判定**（不读菜单项自带的
			// get/update/create —— 那会让只有 list 权限的用户丢子菜单）。
			verb := "list"
			granted := false
			if item.Auth.ScopeType == "kuboard" {
				granted = ev.evaluate(item.Auth.APIGroup, item.Auth.Resource, verb)
			} else {
				granted = ev.evaluateK8sMenu(item.Auth.ScopeType, item.Auth.APIGroup, item.Auth.Resource, verb)
			}
			if !granted {
				continue
			}
			out = append(out, item)
			continue
		}
		if item.Children == nil {
			// 对齐 Java getChildren() == null 分支：从未有过子节点 ⇒ 原样保留
			//（子节点全被移除 ⇒ 空列表 ⇒ 走下面 else 分支，isHide=true）
			out = append(out, item)
			continue
		}
		allHidden := true
		for _, child := range *item.Children {
			if child.Meta == nil || !child.Meta.IsHide {
				allHidden = false
				break
			}
		}
		if item.Meta == nil {
			item.Meta = &menuMetaOut{}
		}
		item.Meta.IsHide = allHidden
		out = append(out, item)
	}
	return out
}

// menuAuthority 对齐原 KuboardUserAuthority（菜单授权判定用）。
//
// 三个映射的构建对齐 KuboardUserAuthorityCacheSupport：
//
//	kuboard    范围 → kuboardAuthorities["group->resource"] = verbs（后写覆盖）
//	cluster    范围 → clusterAuthorities["group->resource"][scopeCluster] = verbs
//	namespace  范围 → namespaceAuthorities["group->resource"]["cluster->ns"] = verbs
type menuAuthority struct {
	kubuddyAuth map[string]map[string]bool            // "group->resource" → verbs
	clusterAuth map[string]map[string]map[string]bool // "group->resource" → cluster → verbs
	nsAuth      map[string]map[string]map[string]bool // "group->resource" → "cluster->ns" → verbs
}

func newMenuAuthority(rules []*accessRuleOut) *menuAuthority {
	m := &menuAuthority{
		kubuddyAuth: map[string]map[string]bool{},
		clusterAuth: map[string]map[string]map[string]bool{},
		nsAuth:      map[string]map[string]map[string]bool{},
	}
	for _, r := range rules {
		for _, rule := range r.Rules {
			verbs := map[string]bool{}
			for _, v := range rule.Verbs {
				verbs[v] = true
			}
			key := rule.APIGroup + "->" + rule.Resource
			switch r.ScopeType {
			case "kuboard":
				m.kubuddyAuth[key] = verbs
			case "cluster":
				sub := m.clusterAuth[key]
				if sub == nil {
					sub = map[string]map[string]bool{}
					m.clusterAuth[key] = sub
				}
				sub[r.ScopeCluster] = verbs
			case "namespace":
				sub := m.nsAuth[key]
				if sub == nil {
					sub = map[string]map[string]bool{}
					m.nsAuth[key] = sub
				}
				sub[r.ScopeCluster+"->"+r.ScopeNamespace] = verbs
			}
		}
	}
	return m
}

// evaluate 对齐原 KuboardUserAuthority.evaluate（菜单判定只用到 kuboard 范围分支：
// cluster/namespace 范围的菜单项走 evaluateK8sMenu）。
//
//	· 按 "g->r" / "g->*" / "*->*" 三键查 verbs
//	· audit.kuboard.cn/audit-event + get 特例无条件放行
func (m *menuAuthority) evaluate(apiGroup, resource, verb string) bool {
	if apiGroup == "" {
		apiGroup = "api"
	}
	keys := []string{apiGroup + "->" + resource, apiGroup + "->*", "*->*"}
	for _, key := range keys {
		if verbs, ok := m.kubuddyAuth[key]; ok && verbs[verb] {
			return true
		}
	}
	if apiGroup == "audit.kuboard.cn" && verb == "get" && resource == "audit-event" {
		return true
	}
	return false
}

// evaluateK8sMenu 对齐原 KuboardUserAuthority.evaluateK8sMenu：
//
//	· kuboard 范围：缓存键 **前缀匹配** desiredKeys（key.startsWith(desiredKey)）
//	· cluster/namespace 范围：缓存键精确匹配 + **任意** cluster/namespace 命中即放行
//	  （菜单是全局的，路径里是 :clusterId 占位符，不按具体集群过滤）
func (m *menuAuthority) evaluateK8sMenu(scopeType, apiGroup, resource, verb string) bool {
	if apiGroup == "" {
		apiGroup = "api"
	}
	desired := []string{apiGroup + "->" + resource, apiGroup + "->*", "*->*"}
	if scopeType == "kuboard" {
		for key, verbs := range m.kubuddyAuth {
			for _, dk := range desired {
				if strings.HasPrefix(key, dk) && verbs[verb] {
					return true
				}
			}
		}
		return false
	}
	decisionMap := m.clusterAuth
	if scopeType == "namespace" {
		decisionMap = m.nsAuth
	}
	for key, sub := range decisionMap {
		for _, dk := range desired {
			if key == dk && sub != nil {
				for _, verbs := range sub {
					if verbs[verb] {
						return true
					}
				}
			}
		}
	}
	return false
}

// resolveResourceKey 对齐原 resolveResourceKey：
//
//	/k8s/{apiGroup}/{resource} ⇒ "{apiGroup}/{resource}"（apiGroup 为 "api" 时用空串）
//	其它路径 ⇒ ""
func resolveResourceKey(path string) string {
	if !strings.HasPrefix(path, "/k8s/") {
		return ""
	}
	rest := strings.TrimPrefix(path, "/k8s/")
	if !strings.Contains(rest, "/") || strings.HasPrefix(rest, ":") {
		return ""
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return ""
	}
	apiGroup := parts[0]
	if apiGroup == "api" {
		apiGroup = ""
	}
	return apiGroup + "/" + parts[1]
}

// accessRuleOut 是一条权限规则。
type accessRuleOut struct {
	ScopeType        string           `json:"scopeType"`
	ScopeCluster     string           `json:"scopeCluster"`
	ScopeClusterName string           `json:"scopeClusterName,omitempty"`
	ScopeNamespace   string           `json:"scopeNamespace"`
	DerivedFromGroup []string         `json:"derivedFromGroup"`
	DerivedFromRole  []string         `json:"derivedFromRole"`
	Rules            []accessRuleItem `json:"rules"`
}

// accessRuleItem 是规则里的 apiGroup/resource/verbs。
type accessRuleItem struct {
	APIGroup string   `json:"apiGroup"`
	Resource string   `json:"resource"`
	Verbs    []string `json:"verbs"`
}

// buildAccessRules 由「用户 → 用户组 → 角色」推导权限规则。
//
// ISSUE-005 webhook 分支（对齐原 evaluateUserAccessRule + getCachedKuboardUserAuthority）：
//   - source=webhook ⇒ 直接绑定之外，再按 webhook 提供的组名加载组角色（分支 B）
//   - source=dao 且无任何直接绑定 ⇒ webhook 影子行回退（username=KbUid 查询语义），
//     影子行绑定 + webhook 分组（分支 A 递归 = 分支 B）
func (s *Services) buildAccessRules(userID, source string) ([]*accessRuleOut, error) {
	var groups []db.TableUserGroup
	// 对齐原 AuthMapper.selectUserGroupRole：
	//	· ug.status = 'enabled' AND ug.expiry_date > now()（NULL 失效 ⇒ 必须有未来日期）
	//	· ug.deleted / g.deleted / gr.deleted / r.deleted 由软删自动过滤
	if err := s.DB.Where("kb_user_id = ? AND status = ? AND expiry_date > now()", userID, "enabled").
		Find(&groups).Error; err != nil {
		return nil, err
	}

	switch {
	case source == authSourceWebhook:
		// 分支 B：webhook 提供的分组按组名并入
		groups = s.buildAccessRulesAppendWebhookGroups(groups, userID)
	case source == authSourceDAO && len(groups) == 0:
		// 分支 A：dao 无绑定 ⇒ webhook 影子行回退（username=KbUid 查询语义保留）
		if ent, err := s.webhookFindEntityByUsername(userID); err == nil && ent != nil {
			var shadowGroups []db.TableUserGroup
			_ = s.DB.Where("kb_user_id = ? AND status = ? AND expiry_date > now()", ent.ID, "enabled").
				Find(&shadowGroups).Error
			groups = s.buildAccessRulesAppendWebhookGroups(shadowGroups, ent.ID)
		}
	}

	if len(groups) == 0 {
		return []*accessRuleOut{}, nil
	}

	groupIDs := make([]string, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.KBGroupID)
	}

	var groupRoles []db.TableGroupRole
	if err := s.DB.Where("kb_group_id IN ?", groupIDs).Find(&groupRoles).Error; err != nil {
		return nil, err
	}
	if len(groupRoles) == 0 {
		return []*accessRuleOut{}, nil
	}

	roleIDs := make([]string, 0, len(groupRoles))
	for _, gr := range groupRoles {
		roleIDs = append(roleIDs, gr.KBRoleID)
	}
	var roles []db.TableRole
	if err := s.DB.Where("id IN ?", roleIDs).Find(&roles).Error; err != nil {
		return nil, err
	}
	roleByID := map[string]db.TableRole{}
	for _, r := range roles {
		roleByID[r.ID] = r
	}

	var groupRows []db.TableGroup
	// 对齐 g.status = 'enabled'
	_ = s.DB.Where("id IN ? AND status = ?", groupIDs, "enabled").Find(&groupRows).Error
	groupName := map[string]string{}
	for _, g := range groupRows {
		groupName[g.ID] = g.Name
	}

	// 集群名（对齐原版 AuthMapper 的 LEFT JOIN kb_cluster c ON c.id = gr.scope_cluster
	// ⇒ scope_cluster_name 取**集群名**；查不到 ⇒ NULL；scope_cluster='*' ⇒ '*'）。
	scopeClusterIDs := make([]string, 0, len(groupRoles))
	for _, gr := range groupRoles {
		if gr.ScopeCluster != "" && gr.ScopeCluster != "*" {
			scopeClusterIDs = append(scopeClusterIDs, gr.ScopeCluster)
		}
	}
	clusterName := map[string]string{}
	if len(scopeClusterIDs) > 0 {
		var clusters []db.TableCluster
		_ = s.DB.Where("id IN ?", scopeClusterIDs).Find(&clusters).Error
		for _, c := range clusters {
			clusterName[c.ID] = c.Name
		}
	}

	// 装配交给 authEvaluateAccessRule（与「权限回显」路径**同一套实现**）：
	// 原版 UserAccessRuleService.evaluateAccessRule 的语义（合并 verbs、
	// scopeClusterName=集群名、排序、规则排序、以及原版"新增规则被丢弃"的 quirk）
	// 都在那一个函数里 ⇒ 菜单路径与权限回显路径不再各写一套。
	entities := make([]authAuthEntity, 0, len(groupRoles))
	for _, gr := range groupRoles {
		role, ok := roleByID[gr.KBRoleID]
		if !ok {
			continue
		}
		if _, enabled := groupName[gr.KBGroupID]; !enabled {
			// 组被禁用/软删 ⇒ 其角色不参与（对齐原版 g.status='enabled' 过滤；
			// 此前菜单路径**没**这条 ⇒ 禁用的组在菜单里仍生效）。
			continue
		}
		var clusterNamePtr *string
		if n, ok := clusterName[gr.ScopeCluster]; ok {
			clusterNamePtr = &n
		}
		entities = append(entities, authAuthEntity{
			GroupID:          gr.KBGroupID,
			GroupName:        groupName[gr.KBGroupID],
			ScopeCluster:     gr.ScopeCluster,
			ScopeClusterName: clusterNamePtr,
			ScopeNamespace:   gr.ScopeNamespace,
			RoleID:           gr.KBRoleID,
			RoleName:         role.Name,
			ScopeType:        role.ScopeType,
			RoleRules:        role.Rules,
		})
	}

	rules := authEvaluateAccessRule(entities)
	out := make([]*accessRuleOut, 0, len(rules))
	for _, r := range rules {
		item := &accessRuleOut{
			ScopeType:        r.ScopeType,
			ScopeCluster:     r.ScopeCluster,
			ScopeNamespace:   r.ScopeNamespace,
			DerivedFromGroup: r.DerivedFromGroup,
			DerivedFromRole:  r.DerivedFromRole,
			Rules:            []accessRuleItem{},
		}
		if r.ScopeClusterName != nil {
			item.ScopeClusterName = *r.ScopeClusterName
		}
		for _, rr := range r.Rules {
			item.Rules = append(item.Rules, accessRuleItem{
				APIGroup: rr.APIGroup,
				Resource: rr.Resource,
				Verbs:    rr.Verbs,
			})
		}
		out = append(out, item)
	}
	return out, nil
}

// buildAccessRulesAppendWebhookGroups 对齐 evaluateUserAccessRule webhook 分支的
// 分组并入：webhook.findByUsername(username) → groups → 按**组名**加载本地组行，
// 拼成与直接绑定同构的 kb_u_user_group 条目追加到 groups 尾部。
// 整段对齐 Java try/catch：失败 ⇒ warn + 保持原 groups（DB-only）。
func (s *Services) buildAccessRulesAppendWebhookGroups(groups []db.TableUserGroup, shadowUserID string) []db.TableUserGroup {
	username := s.webhookResolveUsername(shadowUserID)
	wu, st, msg := s.webhookFindByUsername(username)
	if st != 0 || wu == nil || len(wu.Groups) == 0 {
		if st != 0 || wu == nil {
			logx.Warn("webhook.findByUsername failed for username=" + username +
				", continuing with DB-only groups: " + msg)
		}
		return groups
	}

	var webhookGroups []db.TableGroup
	if err := s.DB.Where("name IN ? AND status = ? AND deleted = 0", wu.Groups, "enabled").
		Find(&webhookGroups).Error; err != nil || len(webhookGroups) == 0 {
		if err != nil {
			logx.Warn("webhook.findByUsername failed for username=" + username +
				", continuing with DB-only groups: " + err.Error())
		}
		return groups
	}

	for _, g := range webhookGroups {
		groups = append(groups, db.TableUserGroup{KBGroupID: g.ID})
	}
	return groups
}

// signAuthTime 计算 authTimeAndSign。
//
// 格式：{时间戳}#{md5(时间戳+盐)}#{md5(权限快照)}
// 与原 KuboardUserAuthorityCacheSupport 完全一致。
// 权限快照 = **KuboardUserAuthority 三映射**的 Jackson 序列化
// （TreeMap 键序 + TreeSet verb ordinal 序 + NON_NULL）——不是 accessRules 原始
// 列表（原版 md5 输入是 evaluateUserAccessRule 结果构建出的 authority 对象）。
func (s *Services) signAuthTime(rules []*accessRuleOut) string {
	dateStr := time.Now().Format("2006-01-02T15:04:05.000Z07:00")

	salt, err := s.Keys.AuthTimeSalt()
	if err != nil {
		salt = ""
	}
	sign := md5HexString(dateStr + salt)

	hash := md5HexString(buildAuthoritySnapshot(rules))

	return dateStr + "#" + sign + "#" + hash
}

// authVerbOrdinalOrder 对齐 KuboardRoleSpecRuleVerbEnum 声明序
// （TreeSet<KuboardRoleSpecRuleVerbEnum> 迭代序 = ordinal）。
func authVerbOrdinalOrder() []string {
	return []string{"get", "list", "create", "update", "delete"}
}

// buildAuthoritySnapshot 构造原版 KuboardUserAuthority 的 Jackson 序列化形态：
//
//	{"kuboardAuthorities":{...},"clusterAuthorities":{...},"namespaceAuthorities":{}}
//
// 键序 = TreeMap 字典序；verb 数组 = TreeSet ordinal 序去重；
// kuboard 映射 put 语义（后写覆盖）；空映射输出 {}。
func buildAuthoritySnapshot(rules []*accessRuleOut) string {
	verbSet := func(vs []string) []string {
		seen := map[string]bool{}
		out := make([]string, 0, len(vs))
		for _, v := range authVerbOrdinalOrder() {
			for _, x := range vs {
				if x == v && !seen[x] {
					seen[x] = true
					out = append(out, x)
				}
			}
		}
		// 枚举外 verb（原版枚举只有 5 个 ⇒ 正常不触发）按字典序补尾
		var unknown []string
		for _, x := range vs {
			if !authVerbOrdinalLookup(x) {
				unknown = append(unknown, x)
			}
		}
		sort.Strings(unknown)
		return append(out, unknown...)
	}

	kub := map[string][]string{}
	clu := map[string]map[string][]string{}
	nsa := map[string]map[string][]string{}
	for _, r := range rules {
		for _, rule := range r.Rules {
			key := rule.APIGroup + "->" + rule.Resource
			switch r.ScopeType {
			case "kuboard":
				kub[key] = verbSet(rule.Verbs) // put 语义：后写覆盖
			case "cluster":
				if clu[key] == nil {
					clu[key] = map[string][]string{}
				}
				clu[key][r.ScopeCluster] = verbSet(rule.Verbs)
			case "namespace":
				if nsa[key] == nil {
					nsa[key] = map[string][]string{}
				}
				nsa[key][r.ScopeCluster+"->"+r.ScopeNamespace] = verbSet(rule.Verbs)
			}
		}
	}

	out := orderedmap.New()
	kubM := orderedmap.New()
	for _, k := range sortedStrKeys(kub) {
		kubM.Put(k, verbSet(kub[k]))
	}
	out.Put("kuboardAuthorities", kubM)
	cluM := orderedmap.New()
	for _, k := range sortedStrKeys(clu) {
		inner := orderedmap.New()
		for _, ik := range sortedStrKeys(clu[k]) {
			inner.Put(ik, verbSet(clu[k][ik]))
		}
		cluM.Put(k, inner)
	}
	out.Put("clusterAuthorities", cluM)
	nsaM := orderedmap.New()
	for _, k := range sortedStrKeys(nsa) {
		inner := orderedmap.New()
		for _, ik := range sortedStrKeys(nsa[k]) {
			inner.Put(ik, verbSet(nsa[k][ik]))
		}
		nsaM.Put(k, inner)
	}
	out.Put("namespaceAuthorities", nsaM)
	return orderedMapJSON(out)
}

// authVerbOrdinalLookup 判断 verb 是否在原版枚举内。
func authVerbOrdinalLookup(v string) bool {
	switch v {
	case "get", "list", "create", "update", "delete":
		return true
	}
	return false
}

// sortedStrKeys 返回 map 键的字典序列表（TreeMap 语义）。
func sortedStrKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// orderedMapJSON 序列化（no-escape，对齐 Jackson 无 HTML 转义）。
func orderedMapJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// buildExtraData 构造 extraData。
//
// 对应原 LoginServiceMenu.getAuthorizedMenuList：
//
//	extraData = licenseService.licenseCount()
//	          = base64(payload) + "::" + md5(payload + KbRequestId)
//
// payload = {"licenseCountPerSite":{site:count},"clusters":[{id,name}...]}
// （含 limit "maxCount3" 拼接 quirk，见 licenseCount）。
//
// ⚠️ 签名里含 **请求 ID** ⇒ 每次请求都不同，差分比对时要忽略签名段。
func (s *Services) buildExtraData(requestID string) string {
	return s.licenseCount(requestID)
}

// getPasswordPolicy 实现 GET /api/login.kuboard.cn/v4/login-password-policy。
func (s *Services) getPasswordPolicy(ctx context.Context, c *app.RequestContext) {
	response.OK(c, s.Conf.LoadConfigLogin().PasswordPolicy)
}

// getLoginUserProfile 实现 GET /api/login.kuboard.cn/v4/login-get-profile。
func (s *Services) getLoginUserProfile(ctx context.Context, c *app.RequestContext) {
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	var user db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}
	// 对齐原版 LoginController.java:149 → UserService.populateUser：
	// accountLocked 走 lockCount/lockTime 语义、MFA 剩余码按逗号计数、
	// 带 mfaBoundAt/terminalTheme、source 归一 —— 与用户管理列表同源。
	// ⚠️ 此前用的是独立的 toKuboardUser（accountLocked=status!=enabled、
	// 恒 0 剩余码）⇒ 个人资料页把"被禁用"显示成"已锁定"、恢复码显示成 0。
	response.OK(c, s.authUserOut(&user))
}

// boolPtr/strPtr 走 oekit pkg/ptrx（值拷贝取址，与原手写实现逐字节同义）。
func boolPtr(v bool) *bool { return new(v) }

func strPtr(v string) *string { return ptrx.Of(v) }

// requestID 取当前请求的 Kb-Request-Id（由 middleware 生成）。
func requestID(ctx context.Context) string {
	if v, ok := ctx.Value(middleware.RequestIDKey).(string); ok {
		return v
	}
	return ""
}

var _ = md5.Sum
