// 本文件对应原实现的 cn.kuboard.systemconfig.loader.SystemConfigLoader：
// 首次启动时按「不存在则插入、存在则保留用户改过的值」的策略写入 12 条系统配置，
// 并使用固定的 uid（00000000100 ~ 00000001200）。
//
// ⚠️ 默认值用**原样 JSON 文本**保存，而不是 Go 结构体：
//
//  1. 原实现里 ConfigAudit.verbs / ConfigMenu.disabledResources 是 Java 的
//     HashSet，序列化后的数组顺序由 HashMap 的桶序决定，与「声明顺序」无关；
//     用 Go 结构体重新序列化会得到不一样的顺序。
//  2. 原实现的 ConfigBranding.favicon 是一段 45KB 的 base64 PNG，
//     直接搬运最稳妥。
package sysconf

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/oekit/logx"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// SystemConfigMeta 描述一条系统配置的「身份」（uid / 名称 / 生效目标）。
type SystemConfigMeta struct {
	UID           string
	Name          string
	TargetType    string
	TargetService string
	IsInject      bool
}

// 系统配置的固定 uid（原实现硬编码）。
const (
	UIDConfigAuthToken   = "00000000100"
	UIDConfigClusterSync = "00000000200"
	UIDConfigLogLevel    = "00000000300"
	UIDConfigCache       = "00000000400"
	UIDConfigLogin       = "00000000500"
	UIDConfigAudit       = "00000000600"
	UIDConfigBranding    = "00000000700"
	UIDConfigNodeShell   = "00000000800"
	UIDConfigMenu        = "00000000900"
	UIDConfigMcp         = "00000001000"
	UIDConfigOidc        = "00000001100"
	UIDConfigBackup      = "00000001200"
	// UIDConfigNodePools 对齐上游 SystemConfigLoader.java:458（newEntity("00000001400", …)）。
	UIDConfigNodePools = "00000001400"
)

// CanonicalSystemConfigs 返回全部系统配置的身份信息（按 uid 升序）。
//
// 对应原实现 SystemConfigLoader.initConfigRepositoryAtFirstStartup 里逐条
// newEntity(...) 的调用顺序。
func CanonicalSystemConfigs() []SystemConfigMeta {
	return []SystemConfigMeta{
		{UIDConfigAuthToken, "ConfigAuthToken", "cn.kuboard.systemconfig.config.ConfigAuthToken", "kuboard-server", true},
		{UIDConfigClusterSync, "ConfigClusterSync", "cn.kuboard.systemconfig.config.ConfigClusterSync", "kuboard-server", true},
		{UIDConfigLogLevel, "ConfigLogLevel", "cn.kuboard.systemconfig.config.ConfigLogLevel", "kuboard-server", true},
		{UIDConfigCache, "ConfigCache", "cn.kuboard.systemconfig.config.ConfigCache", "kuboard-server", false},
		{UIDConfigLogin, "ConfigLogin", "cn.kuboard.systemconfig.config.ConfigLogin", "kuboard-server", false},
		{UIDConfigAudit, "ConfigAudit", "cn.kuboard.systemconfig.config.ConfigAudit", "kuboard-server", false},
		{UIDConfigBranding, "ConfigBranding", "cn.kuboard.systemconfig.config.ConfigBranding", "kuboard-server", false},
		{UIDConfigNodeShell, "ConfigNodeShell", "cn.kuboard.config.ConfigNodeShell", "kuboard-server", false},
		{UIDConfigMenu, "ConfigMenu", "cn.kuboard.systemconfig.config.ConfigMenu", "kuboard-server", true},
		{UIDConfigMcp, "ConfigMcp", "cn.kuboard.systemconfig.config.ConfigMcp", "kuboard-server", false},
		{UIDConfigOidc, "ConfigOidc", "cn.kuboard.systemconfig.config.ConfigOidc", "kuboard-server", true},
		{UIDConfigBackup, "ConfigBackup", "cn.kuboard.systemconfig.config.ConfigBackup", "kuboard-server", true},
		{UIDConfigNodePools, "ConfigNodePools", "cn.kuboard.systemconfig.config.ConfigNodePools", "kuboard-server", false},
	}
}

// DefaultSystemConfigValue 返回配置项的默认 JSON 文本。
//
// ok=false 表示该配置的默认值是**随机生成**的（ConfigAuthToken 的密钥对、
// ConfigOidc 的字段加密密钥），必须由调用方生成。
func DefaultSystemConfigValue(name string) (string, bool) {
	switch name {
	case "ConfigClusterSync":
		return defaultConfigClusterSync, true
	case "ConfigLogLevel":
		return defaultConfigLogLevel, true
	case "ConfigCache":
		return defaultConfigCache, true
	case "ConfigLogin":
		return defaultConfigLogin, true
	case "ConfigAudit":
		return defaultConfigAudit, true
	case "ConfigBranding":
		return defaultConfigBrandingValue(), true
	case "ConfigNodeShell":
		return defaultConfigNodeShell, true
	case "ConfigMenu":
		return defaultConfigMenu, true
	case "ConfigMcp":
		return defaultConfigMcp, true
	case "ConfigBackup":
		return defaultConfigBackup, true
	case "ConfigNodePools":
		return defaultConfigNodePools, true
	}
	return "", false
}

// EnsureSystemConfigs 保证 13 条系统配置存在且「身份」与原实现一致。
//
// 语义对齐原实现：
//
//   - 已存在 ⇒ **保留用户改过的 value**，只修正身份字段（uid / targetType /
//     targetService / isInject / isCurrent）；
//   - 不存在 ⇒ 写入默认值（随机类配置由调用方通过 gen 生成）。
//
// gen 是随机配置的默认值生成器（形如 name → JSON 文本）；返回 ok=false 时跳过该配置。
func (s *Store) EnsureSystemConfigs(gen func(name string) (string, bool)) error {
	for _, meta := range CanonicalSystemConfigs() {
		var row db.TableSystemConfig
		err := s.db.Where("name = ? AND is_current = ?", meta.Name, true).First(&row).Error
		switch {
		case err == nil:
			// 已存在：保留 value，只修正身份字段
			upd := map[string]any{
				"target_type":    meta.TargetType,
				"target_service": meta.TargetService,
				"is_inject":      meta.IsInject,
				"is_current":     true,
			}
			if row.ID != meta.UID {
				upd["id"] = meta.UID
			}
			if err := s.db.Model(&db.TableSystemConfig{}).Where("id = ?", row.ID).Updates(upd).Error; err != nil {
				return fmt.Errorf("修正系统配置 %s: %w", meta.Name, err)
			}
			s.Invalidate(meta.Name)
		case errors.Is(err, gorm.ErrRecordNotFound):
			value, ok := "", false
			if gen != nil {
				value, ok = gen(meta.Name)
			}
			if !ok {
				if v, has := DefaultSystemConfigValue(meta.Name); has {
					value, ok = v, true
				}
			}
			if !ok {
				// 随机类配置（密钥对 / 加密密钥）由调用方负责生成，这里跳过。
				continue
			}
			now := time.Now()
			row = db.TableSystemConfig{
				ID:            meta.UID,
				Name:          meta.Name,
				Value:         value,
				IsCurrent:     true,
				IsInject:      meta.IsInject,
				TargetType:    meta.TargetType,
				TargetService: meta.TargetService,
				CreateTime:    now,
				UpdateTime:    now,
			}
			if err := s.db.Create(&row).Error; err != nil {
				return fmt.Errorf("初始化系统配置 %s: %w", meta.Name, err)
			}
			s.Invalidate(meta.Name)
			logx.Info("初始化系统配置", "name", meta.Name, "uid", meta.UID)
		default:
			return fmt.Errorf("读取系统配置 %s: %w", meta.Name, err)
		}
	}
	return nil
}

// GenerateOidcCipherKey 生成 ConfigOidc 的字段加密密钥（32 字节 Base64）。
//
// 对应原实现 loader.Utils.generateOidcCipherConfig。
func GenerateOidcCipherKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 OIDC 加密密钥: %w", err)
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

// GenerateAuthTokenConfig 生成 ConfigAuthToken 的默认 JSON。
//
// 对应原实现 loader.Utils.generateTokenConfig。
func GenerateAuthTokenConfig(privateKey, publicKey, authTimeSalt string) (string, error) {
	buf, err := json.Marshal(map[string]string{
		"authTimeSalt":       authTimeSalt,
		"jwtTokenPrivateKey": privateKey,
		"jwtTokenPublicKey":  publicKey,
	})
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

// 默认值（原样 JSON 文本，见包注释）。
const (
	// ConfigClusterSync：集群同步与缓存资源清单。
	defaultConfigClusterSync = `{"threadCorePoolSize":10,"threadMaxPoolSize":200,"fsyncRestartProcessingTaskNotFinishedInMinutes":5,"` +
		`fsyncDelayFailedTaskInMinutes":1,"fsyncMaxDelayFailedTaskInMinutes":30,"isyncWatchTimeoutInSeconds":300,"` +
		`fsyncMaxPages":0,"fsyncNoProgressPageThreshold":3,"fsyncRestartOnNoProgressInMinutes":10,"` +
		`isyncWatchClientTimeoutInSeconds":0,"fsyncWatchResyncTimeoutSeconds":5400,"fsyncWatchResyncGraceSeconds":60,"` +
		`fsyncWatchResyncPhaseMaxSeconds":5400,"fsyncWatchResyncIdleSeconds":60,"isyncResyncWatchTimeoutSeconds":5400,"` +
		`isyncReplayInitialPhaseMaxSeconds":5400,"isyncReconcileEtaThresholdSeconds":300,"fsyncPeriodicHealHours":6,"` +
		`isyncReconcileEnabled":true,"fsyncSnapshotEtaThresholdSeconds":300,"fsyncStripManagedFields":true,"` +
		`isyncBookkeepMinIntervalMillis":1000,"isyncBufferFlushIntervalMillis":2000,"fsyncStaleCleanupMaxRowsPerRound"` +
		`:100000,"isyncWatchReconnectJitterSeconds":5,"isyncResumeBeforeFullSyncEnabled":true,"` +
		`isyncResumeAttemptsBeforeFullSync":1,"isyncWathIntervalInSeconds":1,"` +
		`isyncRestartFullSyncForNotfinishedIncrementalSyncTaskInMinutes":10,"` +
		`isyncRestartFullSyncForFailedIncrementalSyncTaskInMinutes":2,"` +
		`isyncRestartFullSyncForSuccessIncrementalSyncTaskInMinutes":2,"cacheResources":[{"apiGroup":"","resource":"` +
		`pods","syncType":"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","` +
		`resource":"namespaces","syncType":"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"` +
		`apiGroup":"","resource":"nodes","syncType":"polling","poolingIntervalInMinutes":5,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","resource":"events","syncType":"watch","` +
		`poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":168},{"apiGroup":"apps","resource":"deployments","` +
		`syncType":"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"apps","` +
		`resource":"daemonsets","syncType":"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0},{"` +
		`apiGroup":"apps","resource":"statefulsets","syncType":"watch","poolingIntervalInMinutes":0,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"apiextensions.k8s.io","resource":"customresourcedefinitions","` +
		`syncType":"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","resource"` +
		`:"services","syncType":"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":""` +
		`,"resource":"endpoints","syncType":"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0},{"` +
		`apiGroup":"discovery.k8s.io","resource":"endpointslices","syncType":"watch","poolingIntervalInMinutes":0,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","resource":"configmaps","syncType":"polling","` +
		`poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","resource":"secrets","syncType"` +
		`:"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","resource":"` +
		`persistentvolumeclaims","syncType":"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s"` +
		`:0},{"apiGroup":"networking.k8s.io","resource":"ingresses","syncType":"polling","poolingIntervalInMinutes":5,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"networking.k8s.io","resource":"networkpolicies","syncType":"` +
		`polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"autoscaling","resource"` +
		`:"horizontalpodautoscalers","syncType":"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s"` +
		`:0},{"apiGroup":"batch","resource":"jobs","syncType":"polling","poolingIntervalInMinutes":5,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"batch","resource":"cronjobs","syncType":"polling","` +
		`poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"rbac.authorization.k8s.io","` +
		`resource":"roles","syncType":"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"` +
		`apiGroup":"rbac.authorization.k8s.io","resource":"rolebindings","syncType":"polling","` +
		`poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"","resource":"serviceaccounts","` +
		`syncType":"polling","poolingIntervalInMinutes":5,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"` +
		`admissionregistration.k8s.io","resource":"mutatingwebhookconfigurations","syncType":"polling","` +
		`poolingIntervalInMinutes":300,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"admissionregistration.k8s.io","` +
		`resource":"validatingwebhookconfigurations","syncType":"polling","poolingIntervalInMinutes":300,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"admissionregistration.k8s.io","resource":"` +
		`validatingadmissionpolicies","syncType":"polling","poolingIntervalInMinutes":300,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"admissionregistration.k8s.io","resource":"` +
		`validatingadmissionpolicybindings","syncType":"polling","poolingIntervalInMinutes":300,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"flowcontrol.apiserver.k8s.io","resource":"flowschemas","` +
		`syncType":"polling","poolingIntervalInMinutes":300,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"` +
		`flowcontrol.apiserver.k8s.io","resource":"prioritylevelconfigurations","syncType":"polling","` +
		`poolingIntervalInMinutes":300,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"node.k8s.io","resource":"` +
		`runtimeclasses","syncType":"polling","poolingIntervalInMinutes":300,"keepForHoursAfterDeletedInK8s":0},{"` +
		`apiGroup":"resource.k8s.io","resource":"resourceclaims","syncType":"watch","poolingIntervalInMinutes":0,"` +
		`keepForHoursAfterDeletedInK8s":0},{"apiGroup":"resource.k8s.io","resource":"resourceclaimtemplates","syncType"` +
		`:"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0},{"apiGroup":"resource.k8s.io","` +
		`resource":"resourceslices","syncType":"watch","poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s"` +
		`:0},{"apiGroup":"resource.k8s.io","resource":"podschedulingreadiness","syncType":"watch","` +
		`poolingIntervalInMinutes":0,"keepForHoursAfterDeletedInK8s":0}],"degradeEnabled":true,"degradeWindowMinutes"` +
		`:30,"degradeStableMinutes":5,"fsyncWatchCacheWindowSeconds":0,"degradeEtaRatio":10,"` +
		`degradeRetryBackoffSeconds":300,"degradeTodoEnabled":true,"degradeTodoMuteDays":7,"syncFailedTodoMuteDays":1,"` +
		`degradeCooldownMinutes":60,"staleThresholdMinutes":60}`

	// ConfigLogLevel：日志级别。
	defaultConfigLogLevel = `{"normalLevel":"INFO","allowedLowestLevel":"INFO","syncTaskLogLevel":"INFO","logExceptionInStdout":true,"logExceptionInR` +
		`esponse":false}`

	// ConfigCache：各本地缓存的容量与过期时间。
	defaultConfigCache = `{"systemConfig":{"initialCapacity":1,"maximumSize":50,"expireAfterWrite":5},"kuboardUserAuthority":{"initialCapacity":50` +
		`,"maximumSize":500,"expireAfterWrite":30},"clusterNameCache":{"initialCapacity":2,"maximumSize":200,"expireAfterWrite":5` +
		`},"kuboardMenu":{"initialCapacity":1,"maximumSize":10,"expireAfterWrite":30},"clusterClientBuilder":{"initialCapacity":2` +
		`,"maximumSize":200,"expireAfterWrite":5},"groupsForUser":{"initialCapacity":10,"maximumSize":200,"expireAfterWrite":5},"` +
		`clusterIdCache":{"initialCapacity":10,"maximumSize":200,"expireAfterWrite":5},"clusterClientBuilderPerUser":{"initialCap` +
		`acity":10,"maximumSize":200,"expireAfterWrite":5}}`

	// ConfigLogin：登录 / OIDC / 密码策略。
	defaultConfigLogin = `{"enableUserRepositoryWebhook":false,"hideUserNotFoundExceptions":true,"initPasswordValidDays":3,"` +
		`modifyPasswordValidDays":90,"sessionTimeoutInMinutes":30,"allowMultipleLogins":false,"enableMfa":false,"` +
		`mfaBindRequired":false,"mfaRecoveryCodesEnabled":true,"detailedLoginFailureMessages":false,"enableOidc"` +
		`:false,"oidcScopes":"openid profile email","oidcUsernameClaim":"preferred_username","oidcEmailClaim":"email","` +
		`oidcFullNameClaim":"name","oidcTrustEmail":true,"oidcDisplayName":"OIDC","oidcTrustIdpMfa":true,"` +
		`oidcRequireMfa":false,"oidcAcrValuesForMfa":"mfa","oidcAuthTimeMaxAgeSeconds":300,"oidcAllowedOrigins":[],"` +
		`oidcBackchannelLogoutEnabled":false,"oidcSilentRefreshEnabled":true,"oidcSilentRefreshThresholdSeconds":300,"` +
		`passwordPolicy":{"minLength":6,"maxLength":24,"requireUpperCase":true,"requireLowerCase":true,"requireNumber"` +
		`:true,"requireSpecialChar":false,"maxPasswordRetryCount":5,"lockIntervalAfterPasswordTryCountHit":60,"` +
		`passwordHistoryCount":3}}`

	// ConfigNodeShell：节点 Shell 容器的镜像与资源。
	defaultConfigNodeShell = `{"image":"nicolaka/netshoot","command":["sleep","infinity"],"resources":{"requests":{"memory":"128Mi","cpu":"100m"},"lim` +
		`its":{"memory":"512Mi","cpu":"500m"}},"namespace":"kube-system","ttlSeconds":3600}`

	// ConfigMenu：默认禁用的 K8s 资源清单。
	defaultConfigMenu = `{"disabledResources":["storage.k8s.io/csinodes","flowcontrol.apiserver.k8s.io/flowschemas","storage.k8s.io/csidrivers","admissionregistration.k8s.io/validatingwebhookconfigurations","admissionregistration.k8s.io/validatingadmissionpolicies","node.k8s.io/runtimeclasses","coordination.k8s.io/leases","resource.k8s.io/resourceclaimtemplates","resource.k8s.io/resourceclaims","storage.k8s.io/csistoragecapacities","snapshot.storage.k8s.io/volumesnapshotclasses","policy/poddisruptionbudgets","discovery.k8s.io/endpointslices","admissionregistration.k8s.io/mutatingwebhookconfigurations","storage.k8s.io/volumeattachments","admissionregistration.k8s.io/validatingadmissionpolicybindings","resource.k8s.io/resourceslices","scheduling.k8s.io/priorityclasses","resource.k8s.io/podschedulingreadiness","flowcontrol.apiserver.k8s.io/prioritylevelconfigurations","snapshot.storage.k8s.io/volumesnapshots"]}`

	// ConfigNodePools：节点池（分组）配置。
	//
	// 上游默认值 = `new ConfigNodePools()`（groups 为空数组）⇒
	// 「未配置自定义池，前端回落内置角色分类」（上游 ConfigNodePools.java 的 Schema 描述）。
	defaultConfigNodePools = `{"groups":[]}`

	// ConfigMcp：MCP 服务端默认开关。
	defaultConfigMcp = `{"enabled":false,"toolsWhiteList":[],"corsAllowedOrigins":[],"maxRequestBodyBytes":10485760,"rateLimitPerUser":50,"rateL` +
		`imitWindowSeconds":60,"maxSubscriptionsPerUser":100,"requireApprovalForAgentWrites":true,"prometheus":{"enabled":true,"m` +
		`axSeriesPerQuery":10000,"maxPointsPerRangeQuery":100000,"queryTimeoutSeconds":30,"rbacPerQuery":true,"complexQueryPolicy` +
		`":"ALLOW_WITH_SCOPE_CHECK","complexQueryMaxScopeExpansion":100,"complexQueryRateMultiplier":5,"discovery":{"perCluster":` +
		`{}}}}`
)

// ConfigBranding：产品名 / 页脚链接 / favicon。
//
// 品牌口径（本轮改动）：
//  1. favicon **不再预置上游 Kuboard 的图标**。原版安装器把一枚 45KB 的 base64 PNG
//     （上游 Kuboard 蓝色六边形 K 标，sha256 f3f48912…）写进 DB，复刻端此前把
//     **同一份上游二进制**照抄进种子 JSON ⇒ 浏览器页签图标与侧栏品牌位显示的是上游商标。
//     现在留空，前端按既有口径回落本地 KuBuddy 静态图标
//     （apps/web-ele/src/store/branding.ts：favicon 为空 ⇒ 用 /logo.svg）。
//  2. foot（页脚链接）指向 kubuddy 官网，而不是上游 kuboard.cn。
//  3. title / productName 保持 KuBuddy 口径；paletteId 是调色板标识（协议字段，不动）。
const defaultConfigBrandingJSON = `{"title":"KuBuddy","paletteId":"kubuddy","productName":"Kubernetes 多集群管理","foot":"https://yi-nology.github.io/kubuddy/","favicon":"","terminalTheme":{"fontSize":14,"fontColor":"#eee","lineHeight":1.2,"themeType":"dark","themeName":"AtelierSulphurpool","terminalTailLines":500},"gaEnabled":true}`

// defaultConfigBranding 拼出完整的 ConfigBranding 值。
func defaultConfigBrandingValue() string {
	return defaultConfigBrandingJSON
}

// systemConfigDataFactories 是「uid ⇒ 目标类型实例工厂」。
//
// 只登记「Go 侧已有等价结构体、且字段与原版逐字对齐」的配置项：
// 用**原版字段初始值**兜底，而不是用本仓的运行期默认值
// （后者是「首次启动写库用的默认值」，与字段初始值不是一回事，
// 例如 ConfigMenu.disabledResources：字段初始值是 null，默认值是 21 条清单）。
var systemConfigDataFactories = map[string]func() any{
	UIDConfigLogin: func() any { return DefaultConfigLogin() },
}

// PopulateSystemConfigData 把存储 JSON 补齐成「目标类型的完整对象」。
//
// 对齐原 SystemConfigService.populate：把 value 反序列化成目标类型对象 ⇒
// 存储 JSON 里缺失的字段由**字段初始值**补齐 ⇒ 响应体的键集合与原版一致。
//
// 未登记的配置项原样返回（不猜语义）——调用方据此判断「该配置不做补齐」。
//
// ⚠️ 本函数**不解密**任何字段：oidcClientSecret 等落盘密文按原样透传
// （对齐原版：populate 只做反序列化，加密由写入路径负责）。
func PopulateSystemConfigData(uid, value string) (json.RawMessage, error) {
	factory, ok := systemConfigDataFactories[uid]
	if !ok {
		return json.RawMessage(value), nil
	}
	obj := factory()
	if err := json.Unmarshal([]byte(value), obj); err != nil {
		return nil, fmt.Errorf("解析系统配置 %s: %w", uid, err)
	}
	// 用 Encoder(不转义 HTML) 而不是 json.Marshal：Jackson 不做 HTML 转义，
	// 响应里的 "&" / "<" 必须原样输出（前端把 spec.data 当 JSON 文本回传）。
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return nil, fmt.Errorf("序列化系统配置 %s: %w", uid, err)
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}
