package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/oekit/authx/uidgen"
	"github.com/oekit/pkg/stringx"

	"github.com/cloudwego/hertz/pkg/app"
	"gopkg.in/yaml.v3"

	"github.com/yi-nology/kubuddy-service/model/systemconfig"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/resources"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// init 注册系统配置与 K8s 资源禁用相关路由。
func init() {
	Register("SystemConfigController.listSystemConfigs", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listSystemConfigs(ctx, c)
	})
	Register("SystemConfigController.getSystemConfigsById", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getSystemConfigsById(ctx, c, req)
	})
	Register("SystemConfigController.updateSystemConfigById", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateSystemConfigById(ctx, c, req)
	})
	Register("K8sResourceController.getDisableable", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getDisableable(ctx, c)
	})
	Register("K8sResourceController.getMenuTree", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getMenuTree(ctx, c)
	})
	Register("K8sResourceController.updateDisabled", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateDisabled(ctx, c)
	})
}

// systemConfigInitOnce 保证系统配置只在首次访问时初始化一次。
var systemConfigInitOnce sync.Once

// ensureSystemConfigs 初始化 12 条系统配置。
//
// 对应原实现 SystemConfigLoader.initConfigRepositoryAtFirstStartup：
// 「已存在则跳过插入，以保留用户改过的值」。
func (s *Services) ensureSystemConfigs() {
	systemConfigInitOnce.Do(func() {
		// 先让 KeyManager 自举 JWT 密钥对（保证 ConfigAuthToken 行存在），
		// 再由 EnsureSystemConfigs 统一修正身份字段（uid / targetType / …）。
		_, err := s.Keys.Keys()
		if err != nil {
			logx.Warn("初始化 ConfigAuthToken 失败", "err", err)
		}
		if err := s.Conf.EnsureSystemConfigs(func(name string) (string, bool) {
			switch name {
			case "ConfigOidc":
				v, err := sysconf.GenerateConfigOidc()
				if err != nil {
					return "", false
				}
				return v, true
			}
			return "", false
		}); err != nil {
			logx.Error("初始化系统配置失败", "err", err)
		}
	})
}

// HealSecurityConfig 启动期弱密钥自愈（ISSUE-012，对齐原 DelegateJwtEncoder /
// DelegateJwtDecoder 的 @PostConstruct validateAndHealSecurityConfig）。
//
// 顺序与原版生命周期一致：SystemConfigLoader 初始化（ensureSystemConfigs）
// 之后、对外服务之前执行：
//
//  1. ensureSystemConfigs() —— 保证行存在（等价原 SystemConfigLoader 先行）
//  2. Keys() —— 等价 encoder 的 priv/key 就绪判定；失败 ⇒ log.error
//     "SECURITY: JWT key pair is not configured..."（原版不终止启动，跳过自愈）
//  3. EnsureStrongKeys() —— 弱则轮换；行缺失 ⇒ 返回 IllegalStateException
//     等价错误（调用方应终止启动——原版 @PostConstruct 抛异常即启动失败）
func (s *Services) HealSecurityConfig() error {
	s.ensureSystemConfigs()
	// ConfigCache → 运行期缓存实例（对齐上游 CaffeineConfig 的启动注册）。
	// 必须排在 EnsureSystemConfigs 之后：首次启动由它写入 ConfigCache 行。
	s.applyRuntimeCacheConfig()

	if _, err := s.Keys.Keys(); err != nil {
		logx.Error("SECURITY: JWT key pair is not configured; authentication will fail. " +
			"Verify kb_system_config row id=00000000100 has JwtTokenPublicKey / JwtTokenPrivateKey.")
		return nil // 原版此分支不抛异常：继续启动（认证将在运行期失败）
	}

	rotated, err := s.Keys.EnsureStrongKeys()
	if err != nil {
		return err
	}
	// 原版 DelegateJwtEncoder 每次启动都输出密钥强度（PostConstruct 无条件段）。
	priv, err := s.Keys.Keys()
	if err == nil {
		logx.Info(fmt.Sprintf("JWT RSA key strength: %d bits (>= %d required)",
			priv.Private.N.BitLen(), auth.MinRSAKeyBits))
	}
	_ = rotated
	return nil
}

// systemConfigMetadataOut 是 KuboardMetadata 的输出形态。
type systemConfigMetadataOut struct {
	Name       string `json:"name"`
	UID        string `json:"uid"`
	CreateTime string `json:"createTime"`
	UpdateTime string `json:"updateTime"`
}

// systemConfigSpecOut 是 KuboardSystemConfigSpec 的输出形态。
type systemConfigSpecOut struct {
	Data          json.RawMessage `json:"data,omitempty"`
	TargetService string          `json:"targetService"`
	TargetType    string          `json:"targetType"`
	Inject        bool            `json:"inject"`
}

// systemConfigStatusOut 是 KuboardSystemConfigStatus 的输出形态。
type systemConfigStatusOut struct {
	Status string `json:"status"`
}

// systemConfigOut 是 KuboardSystemConfig 的输出形态。
type systemConfigOut struct {
	Metadata   systemConfigMetadataOut `json:"metadata"`
	Spec       systemConfigSpecOut     `json:"spec"`
	Status     systemConfigStatusOut   `json:"status"`
	Kind       string                  `json:"kind"`
	ApiVersion string                  `json:"apiVersion"`
}

// listSystemConfigs 实现 GET /api/config.kuboard.cn/v4/system-config。
//
// 对应原 SystemConfigController.listSystemConfigs：
// 原 mapper 的 selectConfigList **不取 value 列** ⇒ 响应里没有 spec.data。
func (s *Services) listSystemConfigs(ctx context.Context, c *app.RequestContext) {
	s.ensureSystemConfigs()

	var rows []db.TableSystemConfig
	err := s.DB.Model(&db.TableSystemConfig{}).
		Select("id, name, is_current, is_inject, target_type, target_service, create_time, update_time").
		Where("is_current = ?", true).
		Order("id asc").
		Find(&rows).Error
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取系统配置失败: "+err.Error())
		return
	}

	out := make([]*systemConfigOut, 0, len(rows))
	for _, row := range rows {
		out = append(out, &systemConfigOut{
			Metadata: systemConfigMetadataOut{
				Name:       row.Name,
				UID:        row.ID,
				CreateTime: response.FormatTime(row.CreateTime),
				UpdateTime: response.FormatTime(row.UpdateTime),
			},
			Spec: systemConfigSpecOut{
				TargetService: row.TargetService,
				TargetType:    row.TargetType,
				Inject:        row.IsInject,
			},
			Status:     systemConfigStatusOut{Status: statusOfCurrent(row.IsCurrent)},
			Kind:       "SystemConfig",
			ApiVersion: "config.kuboard.cn/v4",
		})
	}
	response.OK(c, out)
}

// statusOfCurrent 把 is_current 映射成 status。
func statusOfCurrent(current bool) string {
	if current {
		return "active"
	}
	return "history"
}

// getSystemConfigsById 实现 GET /api/config.kuboard.cn/v4/system-config/{uid}。
//
// 对应原 SystemConfigController.getSystemConfigsById：
// 这里**会**返回 spec.data（按 targetType 反序列化成对象），
// 且 uid=00000000100 的 ConfigAuthToken 会被脱敏。
func (s *Services) getSystemConfigsById(ctx context.Context, c *app.RequestContext, req any) {
	s.ensureSystemConfigs()

	r, ok := req.(*systemconfig.SystemConfigControllerGetSystemConfigsByIdReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	var row db.TableSystemConfig
	if err := s.DB.Where("id = ?", r.UID).First(&row).Error; err != nil {
		response.Fail(c, http.StatusNotFound, "config.kuboard.cn/v4/SystemConfig/"+r.UID+" is not found.")
		return
	}

	out := &systemConfigOut{
		Metadata: systemConfigMetadataOut{
			Name:       row.Name,
			UID:        row.ID,
			CreateTime: response.FormatTime(row.CreateTime),
			UpdateTime: response.FormatTime(row.UpdateTime),
		},
		Spec: systemConfigSpecOut{
			TargetService: row.TargetService,
			TargetType:    row.TargetType,
			Inject:        row.IsInject,
		},
		Status:     systemConfigStatusOut{Status: statusOfCurrent(row.IsCurrent)},
		Kind:       "SystemConfig",
		ApiVersion: "config.kuboard.cn/v4",
	}
	if row.Value != "" {
		// 先按目标类型补齐默认值（对齐原 SystemConfigService.populate：
		// 存储 JSON 里缺失的字段由字段初始值补齐），再做脱敏 ——
		// 原版的顺序同样是 populate → maskSensitiveConfig。
		populated, err := sysconf.PopulateSystemConfigData(row.ID, row.Value)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "解析系统配置失败: "+err.Error())
			return
		}
		data, err := maskSensitiveSystemConfig(row.ID, string(populated))
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "解析系统配置失败: "+err.Error())
			return
		}
		out.Spec.Data = data
	}
	response.OK(c, out)
}

// validateConfigLoginPasswordValidDays 校验 ConfigLogin 的两个「密码有效天数」。
//
// 对齐原 SystemConfigService.updateSystemConfigById：
//
//	KbAssert.True(1 <= initPasswordValidDays <= 36500, BAD_REQUEST, "初始密码有效天数必须在 1 ~ 36500 之间")
//	KbAssert.True(1 <= modifyPasswordValidDays <= 36500, BAD_REQUEST, "修改密码后有效天数必须在 1 ~ 36500 之间")
//
// 反序列化到**带默认值**的目标类型（对齐原 Jackson 的字段初始值兜底）：
// 请求里没带该字段 ⇒ 取默认值 3 / 90 ⇒ 通过；显式传 0 ⇒ 越界 ⇒ 400。
//
// 返回空串表示通过；data 不是对象时不校验（对齐原版：data 不是 ConfigLogin 实例）。
func validateConfigLoginPasswordValidDays(data []byte) string {
	cfg := sysconf.DefaultConfigLogin()
	if err := json.Unmarshal(data, cfg); err != nil {
		return ""
	}
	if cfg.InitPasswordValidDays < 1 || cfg.InitPasswordValidDays > 36500 {
		return "初始密码有效天数必须在 1 ~ 36500 之间"
	}
	if cfg.ModifyPasswordValidDays < 1 || cfg.ModifyPasswordValidDays > 36500 {
		return "修改密码后有效天数必须在 1 ~ 36500 之间"
	}
	return ""
}

// maskSensitiveSystemConfig 脱敏 ConfigAuthToken 的私钥与盐。
//
// 对应原 SystemConfigController.maskSensitiveConfig。
// 掩码实现已上移至 oekit/pkg/stringx 的 MaskJSONFields（pkg v0.35.0 起），
// 语义逐字一致（字段缺省补上、解析错误透传原始文案、map 字典序重序列化）。
func maskSensitiveSystemConfig(uid, value string) (json.RawMessage, error) {
	if uid != "00000000100" {
		return json.RawMessage(value), nil
	}
	out, err := stringx.MaskJSONFields([]byte(value), map[string]string{
		"jwtTokenPrivateKey": "<sensitive>",
		"authTimeSalt":       "<sensitive>",
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

// systemConfigUpdateBody 是 updateSystemConfigById 的请求体。
type systemConfigUpdateBody struct {
	Metadata struct {
		UID string `json:"uid"`
	} `json:"metadata"`
	Spec struct {
		Data          json.RawMessage `json:"data"`
		TargetService string          `json:"targetService"`
		TargetType    string          `json:"targetType"`
		Inject        bool            `json:"inject"`
	} `json:"spec"`
}

// updateSystemConfigById 实现 PUT /api/config.kuboard.cn/v4/system-config/{uid}。
//
// 对应原 SystemConfigController.updateSystemConfigById：
//
//  1. 路径 uid 与 body.metadata.uid 必须一致（KbAssert.MetadataUid）；
//  2. uid=00000000100 ⇒ 重新生成 JWT 密钥对；
//  3. uid=00000000600 ⇒ 校验审计策略；
//  4. 旧值留档（is_current=false），新值覆盖当前行。
func (s *Services) updateSystemConfigById(ctx context.Context, c *app.RequestContext, req any) {
	s.ensureSystemConfigs()

	r, ok := req.(*systemconfig.SystemConfigControllerUpdateSystemConfigByIdReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	var body systemConfigUpdateBody
	if raw := c.Request.Body(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}

	if body.Metadata.UID != r.UID {
		response.Fail(c, http.StatusBadRequest, "请求路径中的 uid 与请求报文体中的 .metadata.uid 字段不匹配")
		return
	}

	var row db.TableSystemConfig
	if err := s.DB.Where("id = ?", r.UID).First(&row).Error; err != nil {
		response.Fail(c, http.StatusNotFound, "config.kuboard.cn/v4/SystemConfig/"+r.UID+" is not found.")
		return
	}

	data := []byte(body.Spec.Data)
	if r.UID == "00000000100" {
		// 原实现：重新生成一份 JWT 密钥配置（并覆盖用户提交的内容）。
		gen, err := s.generateAuthTokenConfig()
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成令牌配置失败: "+err.Error())
			return
		}
		data = gen
	}

	if r.UID == "00000000600" {
		var parsed any
		if len(data) > 0 {
			if err := json.Unmarshal(data, &parsed); err != nil {
				response.Fail(c, http.StatusBadRequest, "审计策略 data 不能为空")
				return
			}
		}
		if err := sysconf.ValidateConfigAudit(parsed); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}

	if len(data) == 0 {
		response.Fail(c, http.StatusBadRequest, "缺少参数：spec.data")
		return
	}

	// ConfigLogin 的密码有效天数区间校验（对齐原
	// SystemConfigService.updateSystemConfigById 的两条 KbAssert.True）：
	// 越界 ⇒ 400，且**不落库**（校验在写历史行 / 写当前行之前）。
	if row.Name == "ConfigLogin" {
		if msg := validateConfigLoginPasswordValidDays(data); msg != "" {
			response.Fail(c, http.StatusBadRequest, msg)
			return
		}
	}

	// ConfigLogin 的 client_secret 落盘前加密（对齐原实现
	// SystemConfigService.updateSystemConfigById 里的
	// oidcProviderConfigCipher.encrypt(loginCfg.getOidcClientSecret())）。
	// 加密是幂等的（已带 ENC: 前缀的值原样保存）⇒ 前端「读出来再存回去」安全。
	if row.Name == "ConfigLogin" {
		enc, err := s.Conf.OidcProviderCipher().EncryptOidcClientSecretInJSON(data)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "加密 OIDC client_secret 失败: "+err.Error())
			return
		}
		data = enc
	}

	now := time.Now()
	// 旧值留档
	history := row
	history.ID = newShortUID()
	history.IsCurrent = false
	if err := s.DB.Create(&history).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "保存系统配置历史失败: "+err.Error())
		return
	}

	upd := map[string]any{
		"value":       string(data),
		"is_current":  true,
		"is_inject":   body.Spec.Inject,
		"update_time": now,
	}
	if body.Spec.TargetService != "" {
		upd["target_service"] = body.Spec.TargetService
	}
	if body.Spec.TargetType != "" {
		upd["target_type"] = body.Spec.TargetType
	}
	if err := s.DB.Model(&db.TableSystemConfig{}).Where("id = ?", r.UID).Updates(upd).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "更新系统配置失败: "+err.Error())
		return
	}

	// 历史行裁剪（对齐原 SystemConfigService.java:159-162）：
	// selectConfigWithHistory = select * where name=? order by update_time desc
	// ⇒ 超过 10 条时删掉最旧的一条（每次保存只删一条，11→10）。
	var histIDs []string
	if err := s.DB.Model(&db.TableSystemConfig{}).
		Where("name = ?", row.Name).
		Order("update_time desc").
		Pluck("id", &histIDs).Error; err == nil && len(histIDs) > 10 {
		// TableSystemConfig 无软删列 ⇒ 物理删（与原 deleteById 同）。
		_ = s.DB.Where("id = ?", histIDs[len(histIDs)-1]).
			Delete(&db.TableSystemConfig{}).Error
	}

	s.Conf.Invalidate(row.Name) // 读缓存失效（row 为按 UID 查到的现行配置）
	// 菜单配置变更 ⇒ 驱逐菜单树缓存（对齐原版 MenuConfigChangeListener:27-31：
	// 事件键含 ConfigMenu/disabledResources ⇒ cache.clear()）。
	// ⚠️ 此前只在 CRD 全量同步时驱逐，而 applyDisabledResources 是**就地 OR
	// 置 hide**（只增不减）⇒ 管理员重新启用菜单项后永远恢复不了。
	if row.Name == "ConfigMenu" {
		evictKubuddyMenuCache()
	}
	// 对齐原实现 OidcFieldCipherCacheEvictListener：密钥来源配置（ConfigOidc /
	// ConfigAuthToken）变更 ⇒ 失效 OIDC 字段加密器的密钥缓存。
	if row.Name == "ConfigOidc" || row.Name == "ConfigAuthToken" {
		s.Conf.InvalidateOidcCipherKeys()
	}
	s.Keys.Reload()
	response.OK(c, "success")
}

// generateAuthTokenConfig 生成一份新的 ConfigAuthToken 值。
func (s *Services) generateAuthTokenConfig() ([]byte, error) {
	priv, pub, err := auth.GenerateKeyPair(2048)
	if err != nil {
		return nil, err
	}
	salt, err := randomHexSalt()
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{
		"authTimeSalt":       salt,
		"jwtTokenPrivateKey": priv,
		"jwtTokenPublicKey":  pub,
	})
}

// ---- K8s 资源（可禁用清单 / 菜单树） ----

// k8sResourceEntry 是 menu-k8s.yaml 里的一条资源定义。
type k8sResourceEntry struct {
	APIGroup     string `yaml:"apiGroup"`
	Resource     string `yaml:"resource"`
	Namespaced   bool   `yaml:"namespaced"`
	CoreResource bool   `yaml:"coreResource"`
	Title        string `yaml:"title"`
	TitleEn      string `yaml:"titleEn"`
}

// orderedK8sResourceGroup 是「菜单路径 → 资源列表」的一组（保持 YAML 里的顺序）。
type orderedK8sResourceGroup struct {
	ParentPath string
	Resources  []k8sResourceEntry
}

// loadOrderedK8sResources 解析 menu-k8s.yaml，**保持 YAML 里的顺序**。
//
// 原实现用 Jackson 反序列化成 LinkedHashMap ⇒ 顺序 = YAML 文档顺序；
// Go 的 map 是无序的 ⇒ 这里必须自己按 yaml.Node 的顺序遍历。
func loadOrderedK8sResources() ([]orderedK8sResourceGroup, error) {
	buf, err := resources.MenuK8s()
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(buf, &doc); err != nil {
		return nil, fmt.Errorf("解析 menu-k8s.yaml: %w", err)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("menu-k8s.yaml 顶层不是映射")
	}
	var groups []orderedK8sResourceGroup
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "k8sResources" {
			continue
		}
		seq := root.Content[i+1]
		if seq.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(seq.Content); j += 2 {
			var list []k8sResourceEntry
			if err := seq.Content[j+1].Decode(&list); err != nil {
				return nil, fmt.Errorf("解析 menu-k8s.yaml 资源列表: %w", err)
			}
			groups = append(groups, orderedK8sResourceGroup{
				ParentPath: seq.Content[j].Value,
				Resources:  list,
			})
		}
	}
	return groups, nil
}

// disableableResourceKeys 返回「可禁用资源」与「核心资源」的 key 集合。
//
// 对应原 ConfigMenuService.load：
//
//	· menu-k8s.yaml 里 coreResource=false 的资源 ⇒ 可禁用 key = "apiGroup/resource"
//	· menu-k8s.yaml 里 coreResource=true  的资源 ⇒ 核心 key
//	· menu.yaml 里 meta.disableable=true 的节点 ⇒ key = 节点 path
func (s *Services) disableableResourceKeys() (disableable map[string]bool, core map[string]bool, err error) {
	groups, err := loadOrderedK8sResources()
	if err != nil {
		return nil, nil, err
	}
	disableable = map[string]bool{}
	core = map[string]bool{}
	for _, g := range groups {
		for _, r := range g.Resources {
			key := r.APIGroup + "/" + r.Resource
			if r.CoreResource {
				core[key] = true
			} else {
				disableable[key] = true
			}
		}
	}
	// menu.yaml 里 meta.disableable=true 的菜单项
	nodes, err := resources.LoadMenu()
	if err != nil {
		return nil, nil, err
	}
	var walk func(items []resources.MenuNode)
	walk = func(items []resources.MenuNode) {
		for _, item := range items {
			if item.Meta != nil && item.Meta.Disableable {
				disableable[item.Path] = true
			}
			walk(item.Children)
		}
	}
	walk(nodes)
	return disableable, core, nil
}

// getDisableable 实现 GET /api/system-config.kuboard.cn/v4/k8s-resources/disableable。
//
// 对应原 K8sResourceController.getDisableable → ConfigMenuService.getDisableableResources。
func (s *Services) getDisableable(ctx context.Context, c *app.RequestContext) {
	s.ensureSystemConfigs()

	groups, err := loadOrderedK8sResources()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取菜单资源失败: "+err.Error())
		return
	}
	menuCfg := s.Conf.LoadConfigMenu()
	disabled := map[string]bool{}
	for _, k := range menuCfg.DisabledResources {
		disabled[k] = true
	}

	resourcesOut := make([]*orderedmap.Map, 0, 64)
	coreOut := make([]*orderedmap.Map, 0, 32)
	total := 0
	for _, g := range groups {
		for _, r := range g.Resources {
			total++
			key := r.APIGroup + "/" + r.Resource
			if r.CoreResource {
				coreOut = append(coreOut, newOrderedMap().
					Put("apiGroup", r.APIGroup).
					Put("resource", r.Resource).
					Put("namespaced", r.Namespaced))
				continue
			}
			resourcesOut = append(resourcesOut, newOrderedMap().
				Put("apiGroup", r.APIGroup).
				Put("resource", r.Resource).
				Put("namespaced", r.Namespaced).
				Put("title", r.Title).
				Put("titleEn", r.TitleEn).
				Put("parentPath", "/k8s/cluster-resources").
				Put("disabled", disabled[key]))
		}
	}

	out := newOrderedMap().
		Put("total", total).
		Put("coreResources", coreOut).
		Put("disableableTotal", len(resourcesOut)).
		Put("resources", resourcesOut)
	response.OK(c, out)
}

// menuTreeNodeOut 是 MenuTreeNode 的输出形态。
type menuTreeNodeOut struct {
	Path         string             `json:"path"`
	Name         *string            `json:"name,omitempty"`
	Category     string             `json:"category"`
	Title        string             `json:"title"`
	TitleEn      string             `json:"titleEn"`
	Icon         string             `json:"icon,omitempty"`
	Svgicon      string             `json:"svgicon,omitempty"`
	Hidden       bool               `json:"hidden"`
	CoreResource bool               `json:"coreResource"`
	Disableable  bool               `json:"disableable"`
	Disabled     bool               `json:"disabled"`
	ResourceKey  string             `json:"resourceKey,omitempty"`
	Level        int                `json:"level"`
	Children     []*menuTreeNodeOut `json:"children,omitempty"`
}

// getMenuTree 实现 GET /api/system-config.kuboard.cn/v4/k8s-resources/menu-tree。
//
// 对应原 K8sResourceController.getMenuTree →
// LoginServiceMenuLoader.buildMenuTreeWithDisableInfo。
//
// ⚠️ 原实现用的是 **loadMenuWrapper()**（未经 applyDisabledResources），
// 所以 hidden 只反映 menu.yaml 里的 isHide，不含「被禁用资源」的隐藏效果；
// 「被禁用」体现在 disabled 字段上。
func (s *Services) getMenuTree(ctx context.Context, c *app.RequestContext) {
	s.ensureSystemConfigs()

	items, err := s.buildMenuTree()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "解析菜单失败: "+err.Error())
		return
	}
	_, coreKeys, err := s.disableableResourceKeys()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取菜单资源失败: "+err.Error())
		return
	}
	menuCfg := s.Conf.LoadConfigMenu()
	disabled := map[string]bool{}
	for _, k := range menuCfg.DisabledResources {
		disabled[k] = true
	}

	out := make([]*menuTreeNodeOut, 0, len(items))
	for _, item := range items {
		if item.Path == "/profile" {
			continue
		}
		if item.Meta != nil && item.Meta.IsHide {
			continue
		}
		out = append(out, toMenuTreeNode(item, disabled, coreKeys))
	}
	response.OK(c, out)
}

// toMenuTreeNode 把菜单节点转成 MenuTreeNode。
//
// 对应原 LoginServiceMenuLoader.toMenuTreeNode。
func toMenuTreeNode(item *menuNodeOut, disabled, coreKeys map[string]bool) *menuTreeNodeOut {
	node := &menuTreeNodeOut{Path: item.Path}
	if item.Name != nil {
		node.Name = item.Name
	}
	if item.Meta != nil {
		node.Title = item.Meta.Title
		node.TitleEn = item.Meta.TitleEn
		node.Icon = item.Meta.Icon
		node.Svgicon = item.Meta.Svgicon
		node.Hidden = item.Meta.IsHide
		node.Level = item.Meta.Level
	}

	key := resolveResourceKey(item.Path)
	isK8sResourceKey := key != ""
	if key == "" && item.Meta != nil && item.Meta.Disableable {
		key = item.Path
	}
	isK8sPath := strings.HasPrefix(item.Path, "/k8s/")
	isK8sDetailEditCreate := isK8sPath && strings.Contains(item.Path, ":clusterId")

	switch {
	case key != "":
		node.ResourceKey = key
		node.CoreResource = coreKeys[key]
		node.Disableable = !node.CoreResource
		node.Disabled = disabled[key]
		switch {
		case isK8sResourceKey, isK8sDetailEditCreate:
			node.Category = "K8S_RESOURCE"
		case isK8sPath:
			node.Category = "K8S_PARENT"
		default:
			node.Category = "NON_K8S"
		}
	case isK8sDetailEditCreate:
		node.Disableable = false
		node.Category = "K8S_RESOURCE"
	case isK8sPath:
		node.Category = "K8S_PARENT"
	default:
		node.Category = "NON_K8S"
	}

	var children []*menuTreeNodeOut
	if item.Children != nil {
		for _, child := range *item.Children {
			// 详情页 / 编辑页 / 新增页（路径里带 :clusterId）在菜单树里不展示
			if strings.Contains(child.Path, ":clusterId") {
				continue
			}
			if child.Meta != nil && child.Meta.IsHide {
				continue
			}
			children = append(children, toMenuTreeNode(child, disabled, coreKeys))
		}
	}
	if len(children) > 0 {
		node.Children = children
	}
	return node
}

// updateDisabled 实现 PUT /api/system-config.kuboard.cn/v4/k8s-resources/disabled。
//
// 对应原 K8sResourceController.updateDisabled → ConfigMenuService.updateDisabledResources。
func (s *Services) updateDisabled(ctx context.Context, c *app.RequestContext) {
	s.ensureSystemConfigs()

	// 原实现的入参是 Map<String, List<String>>；
	// 请求体无法按该形状解析时，Spring 返回 ProblemDetail「Failed to read request」。
	var body map[string][]string
	if raw := c.Request.Body(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			problem.BadRequest(c, "Failed to read request")
			return
		}
	}
	disabledKeys := body["disabled"]
	if disabledKeys == nil {
		disabledKeys = []string{}
	}

	disableable, core, err := s.disableableResourceKeys()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取菜单资源失败: "+err.Error())
		return
	}

	var invalidCore []string
	for _, k := range disabledKeys {
		if core[k] {
			invalidCore = append(invalidCore, k)
		}
	}
	if len(invalidCore) > 0 {
		response.Fail(c, http.StatusUnprocessableEntity, "包含核心资源（不可禁用）: "+strings.Join(invalidCore, ", "))
		return
	}

	groups, err := loadOrderedK8sResources()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取菜单资源失败: "+err.Error())
		return
	}
	allKeys := map[string]bool{}
	for k := range disableable {
		allKeys[k] = true
	}
	for k := range core {
		allKeys[k] = true
	}
	for _, g := range groups {
		for _, r := range g.Resources {
			allKeys[r.APIGroup+"/"+r.Resource] = true
		}
	}
	var unknown []string
	for _, k := range disabledKeys {
		if !allKeys[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		response.Fail(c, http.StatusUnprocessableEntity, "包含未知资源: "+strings.Join(unknown, ", "))
		return
	}

	// 原实现写回的是 `new HashSet<>(disabledKeys)` ⇒ JSON 数组顺序 = HashMap 桶序
	value, err := json.Marshal(map[string]any{
		"disabledResources": javaHashSetOrder(disabledKeys),
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "序列化菜单配置失败: "+err.Error())
		return
	}
	if err := s.Conf.Set("ConfigMenu", "cn.kuboard.systemconfig.config.ConfigMenu", "kuboard-server", json.RawMessage(value)); err != nil {
		response.Fail(c, http.StatusInternalServerError, "更新菜单配置失败: "+err.Error())
		return
	}

	out := newOrderedMap().
		Put("updated", len(disabledKeys)).
		Put("timestamp", javaInstantString(time.Now()))
	response.OK(c, out)
}

// javaHashSetOrder 复刻 Java HashSet<String> 的迭代顺序。
//
// 原实现把 disabledResources 存成 HashSet，序列化后的数组顺序由
// HashMap 的桶序决定（hash(key) & (n-1)，桶内按插入顺序），
// 与「声明顺序」无关 ⇒ 这里按同样规则重排，保证落库内容逐字一致。
func javaHashSetOrder(keys []string) []string {
	if len(keys) == 0 {
		return []string{}
	}
	capacity := 16
	threshold := 12
	table := make([][]string, capacity)
	size := 0
	for _, k := range keys {
		h := javaStringHash(k)
		h = h ^ (h >> 16)
		idx := int(h) & (capacity - 1)
		table[idx] = append(table[idx], k)
		size++
		if size > threshold {
			newCap := capacity * 2
			newTable := make([][]string, newCap)
			for _, bucket := range table {
				for _, kk := range bucket {
					hh := javaStringHash(kk)
					hh = hh ^ (hh >> 16)
					newTable[int(hh)&(newCap-1)] = append(newTable[int(hh)&(newCap-1)], kk)
				}
			}
			table = newTable
			capacity = newCap
			threshold = threshold * 2
		}
	}
	out := make([]string, 0, len(keys))
	for _, bucket := range table {
		out = append(out, bucket...)
	}
	return out
}

// javaStringHash 复刻 java.lang.String.hashCode。
func javaStringHash(s string) uint32 {
	var h uint32
	for _, ch := range s {
		h = h*31 + uint32(ch)
	}
	return h
}

// newShortUID 生成一个短的唯一 id（用于系统配置历史行）。
func newShortUID() string {
	return strconv.FormatInt(time.Now().UnixNano(), 10)
}

// javaInstantString 复刻 java.time.Instant.toString()。
//
// java.util.Date 只有毫秒精度 ⇒ 小数秒按 3 位一组输出并**去掉末尾的 0**
// （120ms → ".12"，100ms → ".1"，0ms → 无小数）。
func javaInstantString(t time.Time) string {
	t = t.UTC()
	base := t.Format("2006-01-02T15:04:05")
	milli := t.Nanosecond() / 1000000
	if milli == 0 {
		return base + "Z"
	}
	frac := strings.TrimRight(fmt.Sprintf("%03d", milli), "0")
	return base + "." + frac + "Z"
}

// randomHexSalt 生成 16 字节的十六进制随机盐（对应原 newSalt；oekit kitx/uidgen）。
func randomHexSalt() (string, error) {
	return uidgen.RandomHex(16), nil
}
