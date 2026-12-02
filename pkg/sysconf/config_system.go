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

// ConfigBranding：产品名 / 站点地址 / favicon。
// favicon 是一段 45KB 的 base64 PNG，单独拆出来避免超长行。
const (
	defaultConfigBrandingHead = `{"title":"KuBuddy","paletteId":"kubuddy","productName":"Kubernetes 多集群管理","foot":"https://kuboard.cn","favicon":"` +
		`data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAWgAAAFoCAYAAAB65WHVAAAAAXNSR0IArs4c6QAAAAlwSFlzAAALEwAACxMBAJqcGAAAAVlpVF` +
		`h0WE1MOmNvbS5hZG9iZS54bXAAAAAAADx4OnhtcG1ldGEgeG1sbnM6eD0iYWRvYmU6bnM6bWV0YS8iIHg6eG1wdGs9IlhNUCBDb3JlIDUuNC4wIj4KICAgPH` +
		`JkZjpSREYgeG1sbnM6cmRmPSJodHRwOi8vd3d3LnczLm9yZy8xOTk5LzAyLzIyLXJkZi1zeW50YXgtbnMjIj4KICAgICAgPHJkZjpEZXNjcmlwdGlvbiByZG` +
		`Y6YWJvdXQ9IiIKICAgICAgICAgICAgeG1sbnM6dGlmZj0iaHR0cDovL25zLmFkb2JlLmNvbS90aWZmLzEuMC8iPgogICAgICAgICA8dGlmZjpPcmllbnRhdG` +
		`lvbj4xPC90aWZmOk9yaWVudGF0aW9uPgogICAgICA8L3JkZjpEZXNjcmlwdGlvbj4KICAgPC9yZGY6UkRGPgo8L3g6eG1wbWV0YT4KTMInWQAAQABJREFUeA` +
		`HsfQdgHdWV9pFk1SdZcgcXsA0GU4yxqTZgQwKhhZAQeq/pm7Yt2X83u9nN7ia7yaaQBgkhgUBoIRC66W7YBmzA2Bh3G/duq/f/++bNeX6SLWlm3szoSTrHvp` +
		`ryZm75ZuabM+eee66IiSFgCBgChoAhYAgYAoaAIWAIeEcgx/uhdqQhkD0ItLa2dnnv5uTktGZPja0mhoB/BLq8yf1naWcYAuEj4BJyLnLmPdsC8m3pqhSck+` +
		`fn+K7ys98NgbgRMIKOG3ErzxcCIFmSci4IuSn9RHd/EfYVIuUj8V6mxtyMVIdUk65Bp5F1c/p+HGdiCGQtAkbQWXtp+m7FXPKVdC3ZJdgJQOVYpOPcNBrLEU` +
		`jlSCRpatX7kDYgLUd6B+ldpCXIaxWWKdEysKPVCDsFi61kGQJG0Fl2Qfp6dUCc/UCYKW0Z26cAkyuQzkAajzQQya+sxwlLkF5E+jPy57YjLlFTSzfN2sXEFo` +
		`aAIWAIpBAASea4ROnsw3oF0k1Ic5EakdKF20xNSM1ILUjpwm3u5+8N7joWKanG2gtItyEdlaoEVrCdy5S+z9YNAUPAEOiTCIAMScz9tPFcR/oK0hKkdFHC5d` +
		`KvKGGT1NuT+S7sexTpdqRhafVgvdjBaGIIGAKGQN9CAOTXhgCxnUC6HukdJBUSanNLS3tO1Z8DL9MJOz2TLdi4C+kYvRpYz0MyjVoBsaUhYAj0XgRIdiQ9bS` +
		`HWS5G+gLQISUW1Zd2ObAnyJ1k3ukstpx4rv0E6VevJJbZJ1tZnkw6KrRsChkDPR4DEhpRuyijH9teQliKpdGRT1t+jXJKoVbPWcmqw8jASOykdwXobzV/329` +
		`IQMAQMgR6HAAitTacbtg9B+ibSGiQVEjNTtoijVberzCPYPlsvANZJ1GybadQKii0jQcBusEhg7duZkryAALzZcjhohOYBdsB9EelGpDFIFGckII/Fcck9Wf` +
		`QX9XL8o9Pqx0EwzyDdifrO0Kri9zZugbrfloZAGAhk35MRRqssj25BgJyGgkm4SsyjsX0r0ueRhiJR6OOsQ7CdHT3gD+ucMtFg/WWk/0N6Ia2tfCnZoBeAYB` +
		`IeAkbQ4WHZZ3MCMZNwGR/DCU6E7XHYJilTYx6CRKHGzN9TnYTc2YNEh5GnE/UrqP9dSI+h7fpFwN9t0EsPurDZXFUj6Gy+OlleNxBxe1PG0ajy15CuRhrgVp` +
		`/atHOcu90bFg4Zu+1iexYg/RjpCRA144DQrGOmDwJhkhECRtAZwdf3TgbxOGYMtDxdYz4J23cg3YTEAEYUmgVIzEy9VdqbPt5GQ3+J9DCIupqNdl9ibeKKcL` +
		`+JIeAFASNoLyjZMQ4CIJv2pgwS898iXYpU4hyUNGXwvuor9xZNH0wUfRktxvrdSPemETWDOTVhW4/Fpokh0DkCfeUh6hwF+7VDBFyNmfdJqgMM+87C9leQPo` +
		`ukNuVIO/9a29GaH8cPPdfPOWhXEHE6R3GiYrIK6z9DegjEvI0ZmkZNFEy8ImAE7RWpPngcyKSNHRXb5wGGLyN9CknvHY78o+eGboeKVNjk2gLrca7quaHWNJ` +
		`UZXyW0URMPLYlE/XukXwOmHVg6NmosPE08wONN+iYCkTxUfRPK3tFqkC3vCaaUHzDWz0X6OyQStAq1RdUUdV9oSxIz6gIyTd6ie2tapL6uRTbuaJI1W5pk6+` +
		`4Wqaxtkdr6VmlqaqdeoxYF+TlSVpIrhwzMk+MOz5fhg/tJef886efe8cw/mldKGwhYMeKknh+bsf5rpN+BqDdgyTa2MRtxn4khoAi4t6tu2rKvIuASc8qHmT` +
		`hg3+VY0F2OBK0SqSmjvYa7bU+zzH23Vh6dVysPrkLRIGnJw20L3ZTcTeajmtr+RmYlG0mPTFgZP7SffOG0AjlrYrFMHFckea5u20Ki5vntM8C+EIUkTdEX2l` +
		`as34v0GxD1av4ArJ1mYFuP5W6TPo5AtLdlHwe3pzQf5JAyZWC9EPWmCYOdf6e5beAnO8XhsuRquH8djRlZugqzbAcxz1hQLY/MqZW/rmiSo/vnyMCiHIdISa` +
		`rkXYouk1tt/2plmWcTaG/BLjSjOFf+YXKBfPbshJw4rlAKXJW6/YuhbU6hbbG6xFKJmuaOB5F+BmJehaVq1Px6Ucy526SPImAE3UcvvKuxpdy/sE0vjCuQaG` +
		`M+JQ0WKqP6iZ62O5zV9qaGjdub5PVFNfKTF2vkze0tMq5Y5NDiHEdxbsqAsqghF4MWScRzK5MM/+UTC+T6jyXkBGjUJYXJR4H1oUSsUbMlTIorXfJ+h3QPiJ` +
		`lTdJGoWSFq1Sl3Ru436VsIGEH3reutD34eiIDEy20S801In0M6EYlC8qDw/ojkHmmvsX60rUlmzK+W38yqk/kbmuSkQblSAELl934mxMxGpAuJF+ZpRzbVtM` +
		`r6GpGvnlognzqjRKZOKJbiguSPrB+PjYGoWRfX4CKVWH8c6Se4PpxPUa9XG9MT95v0DQTcW7VvNLYvt1I1Mjz4jo0T24OBx1VIHPk3zsWGv/GeUMJwd4e3aK` +
		`+hrt/SKE+9USO/m1UrC6ExTyoXKQVJVjuvj/DKbZ8TFeV8tLIIafbeVqHZ5Pqj8uWW8xJy0vgiKU8kIWhf3/b5hLGNa8EvmfQvlUbk+wjSL7D/DZaBY/SapN` +
		`wdud+kdyNgBN27r68+2HjOU8Q8CE2mtnwLkkPMePgdmycW1KwjQaS9xvzhRw3yyps18qWXakXgoTGpLFdK8MHfAM212TUzRFKRg2RaCE2dRLwLHiHL97XK9R` +
		`MK5Jpp0KjRoViRRtSsltrID5JNGLv45cJi1EbNF+ZfkH6J6/Iqlo7gOqX6DHSfLXsnAtE8jb0Tqx7VKnIuKpxuyhiO7duQSM4jkSjU2kgGkd0HJD7lfBLvmo` +
		`2N8thrVfKHBXWyDJ12U2DKoG7YCCoiM3WnkHxpp95Y3SqrYfq4/Kh+cs30EjlnUrEMKEtypmP6QH0jA2w/ACTnZKFJSw9DnP4IRP0yD3GvLzatM5F49FaJ4T` +
		`7rrdBlZ7uoBaNmKS8AbI/B9q1IdyAxLjOFDz9FCSC5FdJfknIr/sFw6uRI4n1/Vb08N79G/vGVWuFg50klOZLIh/JMYu5uZm7Xbpo+aKfeUtcqK0HUZ4/Mk6` +
		`+eVyJTTihx/Kr1cJpFItaoiQyvlXYmsujnkTjg5UluUNxrbp2JSTh61V8j6F5yOfGQglZoykyZMkjMX0W6FmkoEoUPuzMTCI5zdoT9J92U0YwP9vdX18sTr1` +
		`fLvy2oF8HAkqkDc51KUJsmwWWz0N26H1Ctgx/1op2tcuER0KjPLJYLTk/IkIrku01fLhHBqfAQKUWL15kyG+nHSE+mXXMzfRCZXiTRPKW9CKBsbgpImdePKd` +
		`VxhH0TsH2bm0qxpNCUwQdbH27uC03ak1Q9Sluyqk4efq1a/udNEDOIekpZjuSC02pZkx4m1JJpH98Gr49lMJlPhlnm69Coz5lcIiMxAIaiGPBq8IJEKO3NUv` +
		`NR1k+R/gKi1lCnznXGNm3aJj0YgYjvpR6MTJZXvf1nLbZPQJW/jsQARv3d6usDGhkxo9zUcOwGDLlesLROnp5bIz+YWy9DCkTGloKYURmO6st2jdnFrMMFtW` +
		`nqzQ34Dnkb9vOJh+TJV6YVy3mnl8jhw2CvcSX9K0L3hbx0NGpgDw5O6e5voQxG0LsPu/BWdEwffHvY5AEEo4eKEXQPunB8IFFd55rhIXTIF/tOxb6vINFlDp` +
		`ToCCdh5eeuuxnuwvnWxh/Nvhq22neW18l9L1XL3UsbHEPKWQNypB41DNOHOdxWZJYbNepaOMO9jZggk4bkyc1nFDu+1Icfmp/8pHFA2o9RZqV1ejbvA5aWtL` +
		`mIfIj1HyFxlpfdWJqNmiD0UInmCe6hYGRrtV1iTnlksJ7YNx0LTsTKeBn6cNLGzGsamcaMvFPEXAVinv9+jTw8s1Z+s6hBRmPIyyEY9UeTQB1r0suFNmq66F` +
		`WBqN+pAkdiKPqdHy+Wj59SIsccru9KfDmAQnNwRSJ+2Jz+BUCuxXyA9XuYQNR7eClwz/A+SXUgc59JdiOgFzO7a9mHa+c+VKkeemyfDTgYWe4CpHRi1nXsDl` +
		`eonrXCPqGR5arQ2TcLAYwefr1G/vB+o4zEcOzRMGXUgyLi9mEOt6XBcuNDRM8PvhXnYrDNWHSE3nZqkVw2LSHjRhW0CcwUsdcHG8DLRbJOGsdF1mH9V0i/B1` +
		`FvxZJEbaYPAtEDxAg6Cy8SHiBelzbDe7HvEuz7AtJFaVVu32GU9lPmq+z4cm4Q9y7Zua9F3lxSK7+cUS1PrWmSUQirNBruchz2RrtsXxfCRNNHDU0f6FAkeN` +
		`+bViSfnJqQ48YWOh4hxEg7FNVEFBFuvCKskn5NbcT6b5DuBVGvx5JEzd+waRH0iEc2ivvoZWPV+madqN3ggXF8HdwH6FIg8TWk6S4iju0Z67x2kVw/Egj+p3` +
		`x8d1e2yEtvVsujiCz36NJGmQD7cimCC9GNjhozjzXZjwC1ZDciqryxByBBvf4XhDr91FmlTgQ9djZSYuhMdIrBH14i/cLahPUHkDiMfB2WZvogCFkqkTzgWd` +
		`rWrK2WS8RUZRzyxTZDfpKYv4F0elrFSdz66Zq2O5zV9prd1l3NMGXUyM9n1Mjrm5tlLKaDHZVIxsno6R4Z4SDWeS5kRY5MJD3OxRByUuTXTiyU6xBB7/gjCl` +
		`OBmdrj3nmugX/lvcWk9w/t0vcw4b6jvVo1amcV+1h9k25GwAi6Gy8AiJj4pzr/sE1frRuRPodE7wwKHxQ+WM7nKHeELSTbdNvo5p3NiJMBj4zXa2Xm+iaZOA` +
		`BxMlAzHtfImpj4QoCmjAJcPWrMG2tbZQO8lb9JjRoR9E4/vlgK02JS89iITR96BV09XkjUDyP9HKT8Phvm3pdtTGzcbxI/AkbQ8WN+wAOAB6IC1aD/8t8iHe` +
		`NWqb0N0d0d3qK95rYJsZifnVcj982qkVmbmmViOaaNgimDg0tMnQoHd5o3CpFm7Ukietux+XLDxxNy8jHFkoAXCKX9CzOckg/IhRXgPaYaNQa1OxH0fgqifo` +
		`dH47509f/9A6G43yQ+BIyg48NaPyFx/6eGY5OYb0G6HelYtyp8cFr4cOA4d1e4ixYwgHpkMOdVmxrltbdr5Lsv1spHe1tkAkb9VcBLjLNL0c5sEj4CRaA+vi` +
		`A3QaNeB2q88YR8ufHsEjnluBLpj45XSvsXaPi1cHLkFeY9RzKm0Iz2J6S7cP/N4Q4K7kcSuQ16cdCI7080DBBf/XtESbi5iXO6KWMItm/B/i/gIRjjNoLaDD` +
		`87I7sm6ZoZn8g1IOYnZ1XL/fPrZBFszKcPRfH4z8ElPNYkWgR4oWlaovljC7w+VsGX+sbjC+QKhDqdjgh6nPSW4vhR47iI3tdOGfjDK06yVqLGiCMnMNMPcI` +
		`/OxTpJmlXGpg0hJx5xCAE3iQgB3NDOJ6Le0NgehaJuRKK73Ei3WBIzRR+M5FZIf9trYXwKl61rcEwZ33mtVmoQA5mR5crQLVkN9zDj5ZCA95kN/ahp+liNUK` +
		`cbMFD7gsP6yd9cUCKnHlcsg8vdWwMXh9cnBqJON32wJYycxwh6jKTniHtvp/zzdb8tw0XACDpcPJ3ccPNS9aGm4ZAvtknGHI59PdIIJAq1FUpSTUquh/o33Z` +
		`TBB3sxQn4+O7davj0HDIDBJqdV5DoPO13l+uIAk1DBDikz2qh5Q9QieMm7O1rlMtior0QEvXNPScig/slbBfcTjkhOoBtSsQfLhoWgqDbxPl7CPk7H9YyegN` +
		`9TbqG6z5bhIWAEHRKWvJGRlYMnbmCHfLHvaOy7FYleGbQ3U5qQqBJFgn17jbkBpX24tl7+9GqV/PLtBtmL4dlT0PnHocd9YTg2Ae+JQi25FFZfTh6wslZkGg` +
		`IzfRER9Gj6OHRQsl+v/bWOsJ28Z5OFJguZicVPkJ7GvY7vLofJ+fYgm5PYTUJCIBKSCKluPSYbahGobKoDBdvs8OPs2NcgDUCiRKox82FlyuVjAmHn3lsfIL` +
		`LcG9XyvdmILAc3OY7646c0p5UyG3MSp2z/y+vFQS+M9/EeBr2cPqKffPHsIjnn5ISMGrKfM2MY9ELi5T3MO0x5g52IdyE9lEbUbZ4F/GaSAQIKdAZZ9N1TQc` +
		`TOzYqbU00ZDPnJUX9XIqViMZPAcUxkQKV3/tU14NN4Rb088HKV3LkY/Tx4sJ3Icni8emtkuciAzaKMefcUgfpqcH0X7W6VM4bnyfWIoHfx1BIZNRRvX0iMGj` +
		`WJmoSt/SbvYv3HSI/jPq/EkrYR/mY2aoKRgUTHGhlUKptPxY1HzFIeGawr9k3FgmaMa5GSTwuUWKzzWJJ46JJ8GJ3ZoJ28+eAuXForf0IAo18ubJAh6PQ7Eh` +
		`ozvQRqnddH6FWwDLsBAWrTdNHbg3fvYpg/Di3Nle8wgt7JJTJupN56YEa8tXNw8XkDRijtzXXvoay7ke4HUe9juS5RWwQ9ghFAIr5+AWqUxae01wqwPQXV/X` +
		`skBjACJTpCOkz/DHR3h7dI/5ylF8bc92rlz3CX+/XCRhnhRpbjiD+LkxEe5tmWE1+8zgBE6LHzdrTIUYPz5I7TC+VTZyYj6OmDnX6vRNEGPAPMVglYNerl2E` +
		`fTx70g6t3OAe3MgNxn0jUCeh27PrKPHoEbkBi1GfaKfedh35eQPp0GS3ttIu2nzFfbf77urmqRRZh/6dcvIIjRyiapwOfvCRhgwiD5tDHbhc0c856SQwLXnp` +
		`MHvAU/6nKMRvzHM4rk0yDqoxGTmkROaX//JPeG/le/1ZSo16OEXyD9EUS9iaXh2XG+KLFNM4lJFwjYc9wJQLiZ2rgQYZuaMidiPd89jeoDE3GMBMv2poy91S` +
		`3y+sIaeWx2rdz/ToMcNwg+zAXJoknMJn0TARIxZyLnV9MCJzBTjvzntEK5aEpCJo4rTN2ccWjUaeSr5j0S9f1IjPexhVeIzxYWtFHbXUtAOpBISKWDsnrEbt` +
		`w4xAT3TcpVjoa9C5EYJ2MaEm8uHkBtQTUF7g5V2ms8O/Y2y2wEyf8tppV6Zl2zjIRB5QhozNXQ280jI1Toe3xmBbgr80DUc9CZyPgeX5pUINefWypHjy5IBW` +
		`Zy7i/c6RETAJUXPickY8pOJJo+fofnZxV34FniM6QmEu4ySUMg4uuTVlKWr7rEnOr8c2+ca1DtO5AcYnabwBuOmkEk2KV7ZLC8zbtBzNCYf/Nqrby4tlGOLc` +
		`914mTwONOYiZDJwRDgzcnORN4jHyHexxZE0PunMwvlEnh9nHxscWryAKczER5GEToZsXqqJatGTaL+I9KvQNQf8gA8b84z5So+3GUCBCIhmZ6ErEvMKRszth` +
		`Oo/2eQqDGf6LaFpEys9AZzd4e3oEZDdUNthlt2NcnziCz3IEwZL65rkhMYWQ7aEAeXqHYdXumWU29FwLlp8YdkPQsT3PIG+8oJBXINYlJPOrooFZO6vWIQER` +
		`7tNWp6evwJ6Wcg5qUs01WMTKMmGJA+S9Dt39jYpt/y9UiMkzERidL+hkruDfFv+wdj7ZZG2Jhr5X9eqpGlCJh/bCJXBiNQPomZfsyq6bBiJoaAFwT4kPN+IU` +
		`lz5UO45+2E988dmDzgekTQm3xMkZQWJXUPffnrfeYl/wDHUKNmUtNHPdbvR7obRP0mlo64ZN2nfan7HEHjorPN6aaMcmzfjERiHo9EUY2Zx0aC0cGImXEy7p` +
		`lTJwsRWe7UwbnOqECEZDCN2bkk9icsBHR04iYQ9dpqOPBPzpfLziyRMyaWgKiTtzs7E2OYiZzvDSb9MsWgdvkr0o+UqN3nNfWFi9/6lERCPtmIIC60cxPgwv` +
		`PNzU+pQ7HgwBIGMRqNRCExU6hrhC6qnTBj1VBWbWjAcOwauXNmraxC7/skdPyVFmDEGDr/eOc6rwdnhRsmhkDmCPDeo4JAoqbivLiyVXbjfvvs2H5yxycScg` +
		`ps1APLkpyp96zer5mXftAceIejBqlBXjzoUSTaqF/lhkvU5CuaP/rME9HrCdolZlzT1HDsYbjIX8L+G7FvNNYpStp8Uyf3hPy3vXvT0rUNMmN+jXwDnX+MjH` +
		`8yIpWx910HmKSKd27J1JatGAIZI8BbXImXmTEeNaUSo1GXwPPjquPz5Spo1NMnl7QharKi9pE4J4T/p/1zyCIZOY/ueS9ocXh227i/6v7euIyGjbIAKfeNm/` +
		`o0wvZoVOs2JA7JHopE4Vub2nJkOPBBUM6nDXnlRw3yECLL3ftmvazf1yJTB+YKdft61d1Zq3Qxgk5Hw9ZDQKA9QWuW3J/A08AIequgN1x8eJ7ceE5CzplcLE` +
		`Mq+JgkNW/eknpPOzuj+cMnIlloMv9XsPgR0gtUttzn23k6sN1rNWo2sFcJLhwvaqpjAdtHYZukfBPSYCSK86bG0tUdnH2h/SEpM2lkOX5OvrO8Tp6DV8Y/v1` +
		`YnjL8+DnEyGPyGcTLStZkDKuHcggfstR2GQGAEOiJozZCmDw4j342OxKUYnTh1eD/5KuJ9nDmpREYM1n49PER4ivQe13NDXuLJcZ7VdKJ+Ffs4HRcnunUEzz` +
		`grlYom6e7uFYteQ9C4SCRbXLeUKeNobH8d6SokDfnJt7JzHJaRSHrnH2MxM0j+o9CYf4AARhyHfSY0ZnxJOuFAefd1KUbQXUJkB/hDoCuC1txozqD5ow491Q` +
		`t3tco5h/eTa6cWIYJeojtiUrdXqujtwQh6f8EzDy9vKjq9z/TRowkaF4T1T5kx3It0Mpa3I92EBAc1R2jKIDEzhS6qAetnXy0Y+L0VdfIwIsv9GKaMPLz/T0` +
		`0gshyWnCHblxhB+4LLDu4aAa8ErTmRqEtw7+7EZA9LYPoYi/6S/4fJAz52UrGMPnR/BD0+B/oM6LkRLNubJReiDMb7eBhEDZ8Uh6hVCUt9SXN/T5QeS9AgZ7` +
		`rKpSy32D4JF4CDSy5FKnEvBt+6bGMk7aQG3AqVWWfIZizmeUvq5MnZ1fKTNxtkGLwxxsIrg1p1E5ISuVs3bwvWnAWZGAIhIeCXoLVYhjplomljwc4WOWZonn` +
		`wZgZkugkY9Zvh+ok7/itRzQ146j56bpypdi7HNUKe/By9U8TdwgkPU6TzB/T1JIiGuKAFwQactw/nkwfa5KO/zSJch6cVqwv7IguQr0aq2sK+mRRZ+WCf3vl` +
		`gt9y1DWDGgOg0j/0KJLMcrZAQNEEzCQiAoQaeXXwKrbx0j6O1tlSP658gXzyqWS88okSNGFqS0Iec5wf0bMcmQB/iEqJ16Ldb/gPQUOOJtLJWoU5zBfT1FIs` +
		`YuXBhc0nWMBFifhty/hcRARirUqNkmJWrdH8oyScz7g+STmOcggNGjs2vk3kUNchRIeWBhMq5Bh14ZfmvC1hhB+0XNju8EgTAImtlTm6aNmvf6W/ClZji9H5` +
		`1TJJ84PSHHj8HnoyvOoBccqwqN7g9xySeERO1ozG6+HJ34BBJd9GZzHzijzVc392W78PHPegGwrCdwzmnB+iFY/x6Wt3IH1vXi6Bs09PaQmFFeypSxB7GYZ7` +
		`5TIw+8WiOPrGiSkbB0jynNcTwy+HkXqmgLQ83UMuvLCIRF0OkYpiLowfQxHINcbju5UK6Ci95RhxVKvvtk8jmKkKS1OnwCqahBx3eECt0fkb4LuljrcgnJJO` +
		`wnNVlayH+znqABaOqth/Ur0H723I5wcWjfYRAqPO1tadv2NMsbmL3kl4iTMWNtk4xDWKVhGBpL+3JkkeWMoEO9ppZZkiSTX4PhosFbtZimDzyVK2paZS+W/z` +
		`q9SD45pUQmHlXkjFxkiXyueGzEZN2eqLehyG+DmH/HOqTzCrezVbKaoBVELgEgiflvXCAjJeakxozvJddQshOxmJ+fXy2PzKmVvy5vkokDcySBIPkHjPqL4i` +
		`obQUeBap/OMwoNOh1Q3rJ5eHY4gcAcRtCDU/Xfn1Qon52ekBOPKkzFpI7Bj5rVak/U1Ka/DKLep/zCg7JVspagFTwsOeqPIQk/hkSwaWsK3ZzBjJl7+lt94/` +
		`YmmbmoRn44o0YW4tNtHEwZw4tzpAYfUJy5IhYxgo4F5r5USNQEnY6lRtCbjwEvzXhyv4QIetedk9SoE+ivoag2n/7specR0jp5g0K1i7OQXwGSXgF+yeph41` +
		`lJ0GnkzFGAjyMdhxSZ1uyYMlCAdjdvADG/MK9afjurVuZtaJaTBuU6djReYQ7XjlWMoGOFuy8UFidBE0+WR22asgmmj/Xwpf7yyQXyaXh9nHFC8f6Y1HgQQZ` +
		`ptlKTkWaH9pVql9uktWL8E5b2lfBNaKSFmlHUErWBhSVJmoJTDkeDQ0ybSFTYzl/Zv7vWIxfwMhmPf/XqtvIOZkk/sL1KGtzynleo2MYLuNuh7a8FxE3Q6jv` +
		`2gvzKC3gK452Hci1wzrp/cdl6pnIKY1P0R+5zS/rlMPz+kdT7R7ETcjfRJkPRc5Z2Q8g8tm6wiaAUJy7Fo4ctIo5EUTKxmLnyFtkILVvsyc1yOAEYvv1kjf/` +
		`9yrVTDQ2MSRkrRz5Mdf7GZMjpqmhF0R8jY/oAIdCdBa5ULaaTEw8iJA5ZjXpVrEEHv+unFTkzq8niIWnmFJP0xkPQ74J2sM3dkDUEDHA7ZphvdQAD2CtJEJA` +
		`URq5kL38y8OSkkXsZifnxmtdw/v06WwsY8BUHyaaFqwEcQiTwrxAg6Ky5Db6pENhC04slh5MUg682IoLcSA7WvOKqfXINZXs5BqNOK0qRG7Xh94Dj30dVTw1` +
		`jS3MFXxTqkaeCf9eCflNdYGAVkmkcEbfZfJYACbJJ+iVh/GjlcjBSKWYOk3Ip/YH+nYiTmpavr5VmYMr71Goxh0JInI7JcAiNV2fmnn1f+WxHRGax21rwtIm` +
		`qjZRsrAtlE0NpwRtDjoJdNmOB2FezUZ4/oJ187v0SmnFAiwwa4PgF4DvC4hh2TWpXAmcj6E+ChenCQoyxq3bpzmS0E7by1AMx/AYxvI+mbLSNsnM4/t4Xs3G` +
		`NkuSdnVct352OQEYLkTx2Q6xRE0uaxWSlG0Fl5WXpypbKRoBVPjk6knbqeEfR2tMrFsFFfhc7E808vkaFuTGpVolydS0/NZKkk/RMQ9DeMoNOgBBhKzhyy/a` +
		`z7E+ky8Msj/QLWA/olq+rkwVer5Udvg5hB/VMQwChQZLm0ese2agQdG9R9paBsJmi9BjR9JNAPtAXa9If40J0ET6pvIILe2TB9jBrK/r39X7shELWqZ3zaPg` +
		`WSfkp5ySmoG/8EJsEw6qxvKiwrkN98JLrVZaQ9p2vNi2HKeOBFxGKeWy+HIjTAYQz5iQI4EWvWasyoXxsxgm4Dh21kjkBPIGhtJbVpGjjYL/T2LnTgH5rnBG` +
		`ZivI/DhyWJOqQBL471BEWtQDoNJL0bvIRF9w4JzxaC5lQ230TSTw2s+hdqzrz5GMTovuf3yd+8gFcv2PgsRpbDb7H7MPtvwoFnGEEfiIntyQiBnkTQ6Q2lZ1` +
		`UN5r1YuLdFJg7Ok29dnJBPnpnATOSYNo46MJ6VDAlNlcPvg5i/nQ1adIbtSYfP33qa9jwJZ76BVIjkwuwvLx6t5LxsfYP8xx/3yIMfNMoUfBbxZqwj7D1VeI` +
		`WIiokhEBICPZWg2XzaqOmiVwsXgrcxjPymEwrkby/vLxPGkj7284Cz4f+PatGVOPVUkPQy5Sn/WYVzRjYQ9GNoymeR9O0VuGVzFtfKzb/dKzW1LTIW0eVqqI` +
		`/3dDGC7ulXMOvq35MJWsHkY8HATOsxhHw9DNZ/vrpULplW5gRkSjdz6vE+lspDvwZBf7G7zRzdQtD66YDlWQDuVSSamQJpz6o5v/ZOrZzzqz1yYr9WKcHoP0` +
		`4t1S2N83EneDrUCNoTTHaQdwR6A0GztSQMxvqgDXo+Rv7+90Ul8sXPlEt5Sa7Tx8SOxgCiPEQt+gSQ9NruJGn2mcUuaLQaHW5H4SRn6rq+4VRyXvBBnUPOGN` +
		`4vBRj032vIOfYrYwUaAj0HARIGJwsgmZw1LFe+/XyNfOfe3bKrssXxlQ7oCMBsaeooQyI/UchR3SK+STHTWurbCMuxyGsJkk7s6itr/YxZv7VJrvzhDqmpbp` +
		`ESNwSor4yy/WBeIb7TTQyBkBDoLRp0Ohx8REph8pgFT48vI7Tp924dKBUYMq5KXPqxHtbJ+SRlTpk1HQpltfKWh3NDPaQ7NGgt8wa0hOTMt5Uv4cXg50s9Iu` +
		`X/9LG9Mh/DtMsROD+yoPm+amcHGwKGQNwIUI9hULOzBubKL96sl589ugf8gM9y/ECS9inkKJ51EtLp7rndokUrWbp1iHbBtxBKUEL+lFuaf/jcM15cUCP/90` +
		`a9nFWRjDjHzE0MAUOg7yJAkp6GmDr/OqNWnniNZuQkSftEhFRCLZoyNblI8Za7Gc8iVoJGkzjGHTzdeibWj3ab6KsO+slCO9NvZ1TLMQgJWgsojZzjuWGsFE` +
		`Mg2xGoBh9MHZorVz9cJUvWwHEaElCL5qnTwFf54C0GcoudZnyRI2uboWh5/GzAjH7+OwcV6HmYG/DJlU0yGKaNgJ0BGTbFTjcEDIFsRIAcQfV3CKwUv3l6nz` +
		`MKkaYOn6JnTMZ55KpuESXMyAvn2wfCCHWUk5MLf38JPOM41zS0ypyldU4I/26P1+yvCXa0IWAIxIAARw0fhbEQP13YIPMxPoJCdzwfogTN8MfjfJwX6qGxEb` +
		`TWGkQ9GOscPUgJVP6uPU1y5+JGOb0/hnD7Az1Zqv01BAyBXo1AqmMLKzMwGUcdQj5QudMvcI+N12zUDq2k7fH0zA8LRJABi9XGHYLzGRQJXN0aqPwqzHpSub` +
		`VZCtCv6hPwgFW30wwBQ6CnIcC+qTMH5Mj35jXIpm3Jj3dlXI9t0cOnuMcrh3k8PfPDAhFkhsXSpkOhzSO55vGvHv7uWhj+MfSeUelMDAFDwBDoCAHnAxuf2e` +
		`+tSnYW+hxdqAxzLJVJ8FUzlv5Iq6OKedzfHQStbyOPVWx7GDsE31rRKIeic7BHRqdr2xzbMgQMgQgRaARDj8SMSTOXNgRxJlAy5lf/8W41dV+Etd6fdZwErW` +
		`8jenAElgaozcs+apTyfjk2wC4winaiIdA3ECDplIIrVm5olHo4F/gUkjGV8CFIx7rnxsmZwTrp3Ip6XvCzAIJF6yicdJh7oq83kdqaV21qlJV7MKwbwzp1n+` +
		`eK2IGGgCHQpxAgR3BmluXgDHIHxQdvkKPosUdRDTq5FdPfuN4GWg7d68qDtE3ffSs+apBlmAanEDnqviD52TmGgCHQ+xEgR3Ay2g/BGeQOik/eUO6aCAWzHx` +
		`TNJiqcTkYx/NHCoy5Ky6F7Hce0Y0BmsMF/WxAcidOj5GmOUdfc8jcEDIEejYDDFeCMLVt1GIav5igZn4iz6CJM0X3JrQj/Rk5z7ttGPxOOC9IWfpKw93Ufpm` +
		`RfCltSaTE6CH2+BoOUa+cYAoZAz0eAzgQDwBnvb2iSvdCkySU+zBzkSNqhR7opVkAiJ2i0hvZnjmNnT6jG3/D1BlIu3rarSZ5d1yzHkKAJmYkhYAgYAl0gQG` +
		`VuHDw5ngJ3kEMoyildnNr+59Pa74h6OxaCdhsxEiQdrCfURbOysklWbWxG3Ge80gIiHDWglr8hYAhkFwLkiuJ8kY/AHfv2JQk6IEOfEXfL4iBobdN4qtLYIE` +
		`K+NGgO0aTQvU7QI9u34m/4gioJlP01BAyBNgg4JlEodkvXJ+3QyiltDup6g/GhaRKI7fs9DoLWxqj/cyDG4Vj6ucsbZTQCoHQcmD9Q1l1flu48woexrDuraW` +
		`X3HAT64i1FzuBE0nM+bJS6YP7QvMDDYAUYzxUs4+DO6P2g8bZRY4QzgtBvw/RmagSo81Y3ykBMCNuslE+k2ogW1WanbRgChkAfQKAz9YyR7CowJd68tY3S4G` +
		`p4yi0+oKGLsKNFY9nzCRpk7GCG5TA0yOkgTFo5fEDiHrp+W5Ms2dci/QCL0bB//OwMQ6AvI0DOIHcsxUQfqze7dmjvgJDH9CSNxNnZ+8B7zl0cGfVbQBtxCu` +
		`qhQa91XxdVa/vzu6vrpRZvQZ/BTtpmYluGgCHQexHoglnIHQyw9p47y0pAII7heVA0G1UBDZiPp9OiJmjNX91TOjROdFXb9fB/pjdiF9egq2zsd0PAEOitCH` +
		`Txae1wBzjE4RL/GCiXjQcxH+aeHjkdaaH+q+vtDIVMPwt8ETRtRPT74ACVlfgsGQpXGV8ZeKujHWUIGAK9AYEu6JKj5UaAQ1ZsaZLdiClPbvFhh2bupJ+xSI` +
		`wpROmixORBmfyNjKDxltH4qRweOcatpK8GKbuv39Ior29pkcPYQag7M2m1nWsIGAJ9DgH6Q49AmOLnN7fIenfYtw86UYImbho4ycfpweCOjKBRHSVjzp6iBO` +
		`2vPLf5u3Y3ycqtLZKgBh05JMGAtLMMAUMguxHQASvbMBvTbnCKI/74RPnLcRmOwx9aC4wCWSVo+g0WI/kfoOLmsG4z7M/4FokvhlQUcFiehoAh0N0IOAoeBr` +
		`utQJ8WudnngBXltCmwEDDoW+QSJUFrgCRGgfItjm0IcND+PHtlk4zhBLGao+/c7ARDwBAwBBAIE1bko8Als8Ap+6qTPVo+7NAK4WisOHboqD05IiFoVhqCRW` +
		`sRGsIY0JRAZdXXNcsTqxplKKe48vc5kizV/hoChoAh4CLAQW4c7HY/OKWebO1PVIPGjKiS0chor8UGIk2vmeO4AUiOBwfIOlBZW3cxAlWz9LMZvH3AbocaAo` +
		`bAwRBImTXgxbGeseX9i7K6ug4H4jWvxUaVub5pTkBFqEUHnsH7zRWYBQFDNE179npJ7ThDoI8i4PEL2/EEA6c43AKo6G7nQ5SgyW0UhlL2l0PyPE9/oyJoLX` +
		`yqu+IROj1t//KDtQ3S37Tn/YDYmiFgCGSEAG3OA8B8y9clp8DymZly5mgQ82GuJ0ePI2itsNppfGKQPLwSY7vXYIDKYE4QGygHO8kQMAT6DALKOl00mCrwEL` +
		`jsrtrSLDsRm4Pio6NQSxmN08bxXIiSdnIrxL+hZ0x1H9KMZRnqeWSQuipYdIVZuKtFBubnmP9zECDtHEPAEDgAAfJLRb8cmb27RZb7n0iWBM2g0uROJ/ToAQ` +
		`WEuAO6aejCitMhbiLSUDd3feu4m50vCCDtQpsw2mf1nlYZPjhHaszFrnPQOvn1gklFcvN5pZ0cEfynFRsb5eFZNfK+Gwg9eE49+8zjD8uXK88qkaM4ljgmqU` +
		`fHzOz36+XB16ulGpOimnhDgEgVgvl272iRbdvJtegm407vLKVHTmaJUEgD9Tby3K4kSoLmcEiyArXpPDSiq7qkftdDN28DeLgJ/ZybysRWUghUlObKuJHREA` +
		`cnUkjAbakvywSQ8+cuLJWpx7E/PB6pB+4vLayVv86vMXIOALnzOsNtuxYmVK77HLCilodTwG0J8FO1azlwsg1QnQ5P0YI6PCDAD9rLOcE9t8UPwar2vAu2of` +
		`lrmuWwss5mUAlQOzvFEAgRgeNG5cvtF8RLzpwRZMZbtXLnU5Wyda8+biE2qg9kxZj9R4Nb5qxuku17k5/nalr10HzlzeNw7BAPxwc+RAsKnEH6ie5bhBozYz` +
		`9rQBFfZegrqLK6We4BeCMwg7cFSEpH2dazBYFj8VVy+/mlcubx8WnOtTBlPE9yfrpStmMCC5NgCJBTBmPw26NrmqS6yiVof1k5ijdO0RlWIvmM9EWeHuqvla` +
		`TtmTZoiq8yNINdewDa9mbJhxHGAiQlgbS/2YPAMSP6yW0g52knxEfONSDn596skZ+DnNX7IHsQyYKaqHbnoSrUlh2zBr5ANu9ImpCVezyczkO0NHUl9niav8` +
		`N8kaePrI/AsZy/i68mX+2m/Zktf2slfBRL0F1qSgLQMMkmBMa75Hz2xPjIubquVZ6BvfkXT1c5sYyzCY+eWhdnakJMJDt/RaOjBGrfl8/2nOoe74vnvJYRFU` +
		`Gr/3OgSnOCx7dB0GMYf8MI2uu1tONiQOCo4f3k1k+UyjknMkBjPFKF8QBPz6uRXz5TKXtq7IEIC3WaOcYhqsbCVQ3SEvwz/XCYdIehn42m3UB811l7wiZoVf` +
		`vP6KzQrn6rxg25dEOTlMJXMThuXZVivxsC/hAYd2iSnD8+KT5yrgQh//WNGvnVs5VOZEd/NbajO0OAZo4ScMxyeHLsDj5gheZcHfYdNp/6sw931lj+hrcIXi` +
		`KtjPSk9mdfbxTtRf0QzuMrEQqwiEO8uyrUfjcEYkDgyENAzvAlP29yfOS8D+T8xNwa+fVzVVIJE4dJuAgQ0UJQ6mKENF7if9g3uY3Ga/KdeqxlL0GDmLVyjF` +
		`5XgeRb9BZc8VGjbK4TwQBCE0Og2xE4Ylg/uYXkfFJ85LwXCspfZtfI3c9XmZ9zhHdAP7BWLbhmLSelhqiS6LFIpSz1WAvdzKGk6rE+nR6meTH+M+9katO+KF` +
		`YP3sz5wpwBKp2WZz8aApEjMBbkfPN5CTn/5GJndGvkBaIATmj62KxqufuFKqmBz7OJRwSUQDwenn7YBsx7SqQDDliZAK6rgAUh9A4CJdX0uma6rjOoNAcZoL` +
		`IDvp3vbWiWUfB/thCjmV4KOz8TBMYMBTmfm5ALTymJjZw5QOuxmdVyz4vVwlGaJj4QCAAXOeYYeIst+KhZNrrudj60aOVPmnSHuTXN4DVxYFu1gAN/8bGHmj` +
		`KkCUv6HR3tnuqrogrKtl1Nct/6Zhug4gN/OzR8BA4fkic3fTwhF50aHznv3NcsjyCuxu9eqhYO5TbxiYAvxknmTU+OQQhV8BQ4xxl7gd3KRR5KZ4l0JWYchW` +
		`M8HO/7kFAIGqVqPqOxzlm8KQHgEtm7B3b3bc1SZANUkija39gROGwwyblULj49PnLmcOOHXquW379cJQ326RjbNScZ58EZQTBgZceupB3apz+08twUt9Khvl` +
		`mVWDMFRCs5BhnR7YTGcl950/ZDA8576wASLNimQGR6Sez8IAiMGpQnN0JzvgTknKt3dZCMfJyzbXez/OnVarkPqTE56tjH2XZoCoGA1OgMWOkPM8fKRmkA/j` +
		`4JWouPZEShLxLVmhxkqcZxtT/7muJKPylq4Uo0e3mjHJ2wAEkHwdh2RYzASJecPzUl4bezKHDNtmC+zQdeqZI/QntuMnIOjKNzYsAXKkcrTyjBTN8YUdjgsL` +
		`VvMweLP9rtKMTCn3NEZ40OhaDTei91BGGgfDnL7sy1jdIfNiHOvmtiCMSFwIiBeXLDOQm5dGpC8gLdvf5runlns/wR5Pwg4mnb/e4fv7DO4GA4Dlh5YWOTME` +
		`hbQGFoi9ADJ2V8K+rbAku61mU0Ln3lpkZZD6fxuD4tA14IO62XITB8QJKcP3NmfORMj4H7XqpyJjtgaAOTbkYA2nczuHnxmqQd2mttXP7jFSxAUoLOmFe1/N` +
		`AyQob03sjI1eRdjIkP1rWozbGlIeAPgUNBztdDc74sRnL+aHuT/OHFKnkUowQtlIG/6xXV0Y51BJr0UkxS7UdcV2J9xaqJ108WnR4bBkFrHuzFZDsDmupF1m` +
		`H6JJ4d0JTUaUPtR0OgPQKHVOTJdWeXyGcxVZXTk9/+gAi2121tkt/PqJLH36j1484VQU16YZaBmcclLTDZenzFk219dhQqZY2DRl3uuhzrvoyAVnLNJBOtyG` +
		`luJvo28ZQnOwgJBoOPL9/SJGPxoWBahSfo7KAMEBhWnuuQ8+VnJaRfnt7CGWTo4dS1uL9/h9GBT8wHOXs43g7xiUAGl5Gccxyiaize0iLr8RKlqPNCV7UAKS` +
		`uP0opwuHu87uvq9E5/zygT2l/4tnBLOLbTkjr4UUFYt7lRntjaIkPYQdjBsbbbEAgDgaEg52vPTsgV0xKYECKDp9pHZVbj/v7t85XyNGZDMYkIgQzeeiToCg` +
		`T/eQljMDZyLlQI+M1TRUmCOJA8WIZ0pKeTPB6UEUGjDOfuRkNIziPdMn3e8UkQdsFJvBGz7HKAikdcPDbRDjME9iMwpD/IeXpCrkSKi5xXwnT3G0Ske24hov` +
		`KYRIeAT+ZJrwhZqJ8zYKVVdu7011Ho5qOla0ehL0tCel3S1zMlaD2fqv2hSI75Jr2AztYJSi5cNnjSCri4cMCkzT/YGWL2WyYIDC7LlWugNV8Fci6ISXNeji` +
		`hpdz9XKTPeMXLO5NrFca4ze1OpyCLMU1gHjiY3+VAWlaBPo8kDSrU39buLhinBdnFYhz9rJTi7LYXWCa2os6PTP+7ZexAgZiZG8Yy3Gbw7hct+DI7AIJDz1d` +
		`NK5Gp4bBTEFMd2GcLm3oVZUF5+rz54xe3M2BAgQU/CFFgvrQzkD628Rw0aNO+YSHRf4DYEJmjX/qxDuie7NQiUX31dizyyqkkGYoorc9gPfC3txA4QGFgKco` +
		`anxrUfK5XCmMh5KQLA/wqTu762xMi5g8uSdbv59Z7A/TF7PWb69j9gRcmYsfB1hhXdF7itgQi1XWmskEPQVO3b/eZpcz2N8pg9Igdnq0ru6UQ7yBDoAgGS81` +
		`Uxk/P7axrklyDn2R8YOXdxebLuZ8dBAdaJ9xkTyL8ofWlcjm4laC2cnYOHIzkuHX7apL6G85c3SK5NEOsHOjvWAwIDErly5Zklch0i0xUV6O3q4cQMDnlvdQ` +
		`Nm3q6UNz70N+AhgyLtVEVA6VG3AyypRZfDk4yTVlOUozxmpR2DGY2oTi8LPhMZi/o/E55AT8EyxN/AxBXm/5zxpcjSDALdFZm1paIkV65wybk4BnLmzc+RsD` +
		`RrvMURsSbxI8D7LEOSZqcgxi/JivWNCF7VGtRH/khYE4rRUVjrmoID1yqQSaId8qrOt9vd+ab2jjIO7io48FegVz1wKzovyn7tbgR4YWNM5cW5cvnUYrnh3F` +
		`IpgTYUtfBeXrSiXu786z4j56jB7iz/EAjE8YcGF61AIKu1PgesoGp6s43Cugbwz4hjMzlZ4VC/v86gO+A3PXk5errn72uVMvN/PgAj2+Efgf6YKo3kfON5Zb` +
		`GR89vLSc6V8o7PQDv+W2dndIqA0mOnB3X+I3mpBFy0AJy0yv9EsqwBzdgDkeh6TMmoVoEImp2B9PODjEMFDnGq4fePq0Jv2togewFGAWqipO03KzveECACJO` +
		`fPTi0BOZdKAn0aUQu1rQUf1svPQM7ORBNRF2j5d45ASATCmb6lplW2uiMKfTATbzq1Q09wK5tRrQIRNArW8zhZ4hC3Ip6fCNbYcQLH8iOYN4Q+3Z7PdkuzhS` +
		`GQhkAZCPmyKSVy8ydKpRQmjqiFIULnw0vjZ09WyhJ8BZpkAQIhcYgz4xjupw+gQXNWdZ8DVvTmmwwFtgCKLF2RA9dMM/OLrhZIgqaAZX1QrPtO2YqpfuZg1M` +
		`54OIe7Exk4mdkfQ8APAqV4mD4TIznTV3/u0jr56ZP7ZBkjMJpkBwIZ6ar7m9CE63tSQmTG6mbZAY6i+MhaOZWmXwbxz0g0M8+Z8G0A0btSRxB6Pp8HIg/n+K` +
		`qqZnl8bbMMwgNmQ7x9QWgHuwgk0An4GcwfeMv5pVIGz42oheQ8Z0mdozmv2Ey9xKS3IUAuKoXnz0IMWKmqcq+xejV03VjH9ovDBiMd4R6uCm3XZ7c7Isgd7R` +
		`QGkmXsDSVoX/mob+HWnWg8ZtNlLF7v7W/XAtvsswiQnD99erFDzv1jIGe6Xc1anCTnVW4Pf58FPxsbHpgGD2yMQ8tgNQ7Xp6DT7cCDOtjD/jn3pykdHOJ5ty` +
		`9idXPVmg7H9lFIrIzucw/pfIEGOBrz/BXwF8WodTNvdI6X/XogAnSfu/S0Yrn1/DIpx4CUqKUR5DzzPZLzPlmzzTTnqPHu7vwZl2METK/zMIm1M9O6L4ZL1T` +
		`6QC3LqbKwEubP17aD2ZzTFH0GzAi244d9EgKSjYd6gzcfEEPCKAAeefOpUkPMFZVKBodxRSyN6jV5DNLqfwltj3Y6kTTLqMi3/7kWApqyBNHPAdbIpOEGd4J` +
		`qEAzNckLtbCVrVd1/vFjVl7KlqkSWbmqQEwUnormRiCHhBQMn5dpDzgBjIuQHk/ArIma50GzB4waRvIEBKKgQ7rtzTLB+5X0zKXR4QUE6kh5sTOAlEHYRr/W` +
		`vQafaV092KamU81Hv/IUswOePy+laJKbjY/oJtrcciUISb5ZOnFMttF5TKAIQPjVrqG1vlpYW1IOd9ssntzY+6TMs/AwRCVvToD42ghPJesAFIrM0AJLU0BL` +
		`phfZ1EdZ3wYTkKi9Fc9yuK4SoY3+vR+Jimg/NbTTs+yxBIknOR3A5yHtSfU19EK3Xwf33x7Vq586lK2bIn8BdqtJW03NsiEEhVbJtF+hbi9Yugj3DjJhAVRL` +
		`nL2ej8D8/UjgoNPdr5GR386ougkYcez2hN8BT0L5rBhi3JRvu3Xvsv087o2QgUIjbCRSeBnC8sk8Hl0ZNzLcj5BcwdSHLeBi8jk76JAE2vxZjEeiVMsVX42i` +
		`dhBzBzHA+FNh+WhyZVcP2gqXzp9Rw9/hScwLcEjXJcehKncTh6AzpaFm1skaOLbYorT8D14YM4NRXJ+Y6LymRIDORcgwfx+QU18nNEpduBmX5M+i4CHFF4HD` +
		`jq1Y3NskEnkvUOh3IlXZHpkkzxzJXJw/drxLrd4dJlf+0lCTTOXN8+OzBB7JMbmmUwXKXoFG5iCBwMAZLzhZOT5DyUMSAjluq6Vnl2Psm5SnahE9ukbyNADZ` +
		`ozrCwBQe/d41osvPMVCZp8ORKJJmFKdATNzCEtIOrhWB/L0iC+C+RJu3ajsbtbJN8GqBAOk4MgkI/OiQsmFcnnoDkPGxA9OVfVtsjT82rkF5hDcA9m9zExBI` +
		`hACxkOpLzGHTXq2KX9Q6NTAnqnd7cMVcO9FKlkPAYHM4odxfP5rFkujqbT99urYXm3ASoOgPbnQARIzueTnC8uk0MGRk/OlSDnp96okV89Wyn7an0/Qwc2wP` +
		`b0GgQawFeHlefInBWNUg3zF1VStQR4aKRy5lT3WN83l2eCTasM45zyqeEYSK1A2s8drLpVq63HDN4rmmRCIkecac47ONx2900E+FX1iRML5fMXl8qhMZDzPm` +
		`jLT84FOT9XJZUwcZj0YAQiuHwcozIMg+lexKC6BnCXT1F+PI0mYojvGvohaK3dyW4l/Zybald1TbM8DRe7BEbpmP05BYutAIF+IOfzJhaBnMtk+KAwZmPrHN` +
		`a91S3ylzk1chfI2dGOOj/cfs12BJQOQ6wnGZX+0B/CD34zYwcFk2E4bTxP9evJ4Ylklf2xhNOJ6ByEgeBYirm+Uh6CrLGJIQAE+BCce0LSrDFicPTkzJGsj8` +
		`+ult+8UOXE/LWLYAh0hICjmcLsphPJdnRc+/1pZFyC3+j5RvHEuclDfR6MkxhC73iejMJ9FcRzKO/R/owzfev6ydPtby9EIA/3w8dAztScRw2Jnpx3wX3usV` +
		`kg5xnVQp9nk16CQMSXcgWHFfoQmDR4ND05KIEsD15JVrVlBqEuADnTpcMp1esfPXzdhgaBdcPEEHAQcMh5QpF8AeR82NDoyXnnvmZ59PVquefFauFQbpNehE` +
		`BEvMJOwZG4NenJUYVOZHKZj45Cvck0NLOvASt+CdrpjQQ5qz3a09XVxny0vVmWbWuRI2AosQBJnqDr1QeRnM85PknOhw+Lnpx3YAb5h0HO975cLQyCZGIIeE` +
		`GAZHcItMp5O1oxqjCpRfu4e5Rjx0CxHQPu5KmeXyV6spd68hi1o/io3/63zToM735hR4tUoLFG0F4h753H0Z/07OMKHc159CHRk/M2RCX706vV8odXquHq6e` +
		`v27Z0XoDe2KqLL6gz5zseQb3DXtu2+B6yQjFmzMW4i8p55t8sDaWsG63PiQ9qfRzN3CAv1IUnkdrEXFANUCtBbHxGWPupkh3YXAiTn6SBn2pzHHBo9OW9BD/` +
		`yDIOb7X6uWJrUIdlfjrdyeiwBe7Bu20rsYBOidAXmkun+omcMz/XVJ0KwLKwRh5+BwZ23/Pnez4wVrwllx6fC9lNPHYGy7fV12jFdv/4XkPO3YpOZ8xHCoJR` +
		`HL5rjV5jMAAEAASURBVF3N8sDLVfLAzGphEHaTXoyAMlUETeSsT6P758jcVU2yG+6ZPu3QyrNORyEVXq9V1BM7O16POQYHgV6DzeC9p7JZXlnZJCfYDN6dYd` +
		`2rf+NNfeYxSc35yBHRk/OmHU1y/0tV8tCsGmkxcu7V95bTOM96qX8oqFQeUpwj94Cga/2HAlAOPR2WCHKoZ39oPbGzGivbZxTXtBYDVF5c2yT9GSDJHpbO8O` +
		`6VvznkPD6pOR81Mnpy3gBb4R9Azo9gIIr1d/TKW+rARkWoQdPRgaNcBbPqbGMsIX+iNRuH09QK4SmHTgkabA9t3AmQVIbcTnRz7PScjkpduZEDVFolGfK/o6` +
		`Nsf29EgOQ89eik5nz0qOjJeT2mKPr9jCr58xu1ftyheiP0fatNEWrQBNIJTQEt+k1Odg3hfe1DWDue4Wsmqq7IVqswCBkrQes+T3VjI1iz+Qg2Uo7GWfwNT7` +
		`D1moOUnOnnfMxh0ZPz2q1Nci9GBz6xoNbBkOVHlnrNVeolDfHFTP7bTOefkXARfndVQxAnB319+JrL1WsXOu3PRUg0TnRF6ge0nPa/pZiDkOEV7HPzAHh69Y` +
		`7TxhUgZGipHHt49OS8GgMJ7p1RKc++XderMbXGdQ8CNHOUIUb5Csywsg8dheWJXOcLjQqAB1GCVkVXtzs91SvZTu00lw5+1AEqm+BetwqDVErRON3XwSm2ux` +
		`chQHKm5nz8aIZwiVZWbmqU3z5n5Bwtyn07dzJqKezQS/e1yof0SPMnSuOjYDo+zDUdd8m/XR7g1iEYQbsnL8MY9nnVIiXm/+zvkvbgo085skA+j2D7E8ZET8` +
		`4Mtj/n/XqZ8a5pzj34lsn6qpOgOYZjQ3WrrNMRhd41TiXoEcjmWLexXfJvhwekdRAitL4wBrR/cSu/mc7d+CRgOEmT3o/AyRjL/wWQ80SO6Y9BSotzZTrClH` +
		`7yZMeDKYYSrYisRMCT0SCzmjvmDDg7bNqS1KA9mjdYKAmaJ5EFdcCKkjZ2HVw6JGgcrr9xupYB7uldZqjFECsdoELboJj9WaHp1cuTQMqfh835RGjQccpoxP` +
		`K4enrCGaEYZ7lWVhYh4JmdgteZTg5jMJbjrfXNsh0zvsNU4cdsqzVUl+UuAycpCR+sxpoZjdqMZ+rPe9l9m23d1SSz1mGACmdQieENd7CG2L54EJg8Nl8+f2` +
		`GpTB5XGE+B7UoZDy+RGz6Ol8OY6Dsk2xVtm30EAQ5YORQzrPwRnLZ7b9If2ruVI6X0ToKFogLk3iUjdkbQCrmyPQesKGnrbx0utdKVHEG4tlnKMUDFRnN1CF` +
		`eP/2ESSPFzF5bJSUd1DzkrgDSr3PqJUjkyhgBMWqYt+w4C5LV8+r4hKucunenbIyuClJVvJyCHIS5qnZ6tJ7RB2LU/U/3mABW62FEOemzypwP/qm3mI9qfMd` +
		`liDs7u8nVxYDa2pwcgcBxc6O64oExOwWCU7hbG+jgNIxZvPx9zGlZYp0d3X49Yy4+JYBiXg5Nev72q0Zm2j/ecF6E5BKKWCHW36/TUjkhXixyBsx2Ddhr7d5` +
		`ohfyROrAsDJL2BASoVZTlSrwPGuzzbDuhJCND2exVsv6chxka2SD9MT3QWJgEgSVeUdHSLZ0ttrR6hIaCsFVqGB8+IdujxJQictLxBGl27rVoMDn7GQfd68o` +
		`zr6O7Vpo5F1uVITWB/3XfQ0trsdN9kLZgSdz5mwx2FIS603Zj0PgTKQICDy7NPUy1CzPGPTyqSW85NSLFN4dP7brxubBEH2yXyc2ThhiapgYtnQNERhZ2e3h` +
		`FBa6kaoN87OacVt31PiyxGXIRCG6CShoqtxoUAXx4Xnlos100vEc7eYmIIhIUAPtJkdV2rLF2fjMvhNV+aj91jR2N9KPTelrR9B2Rz0NsWJ6m+q2q4ZnpABp` +
		`3teG9Ng2xERycbY2IIdAcCg/rnyaVTE3L51BLvPdzdUVErM3MElLUyz6nLHGh3pgn3g7VJf+guT3APSDNE0HWZc7xSDsrDnf4AVqdr3SQeBPFFsYrTqo/wdk` +
		`EjOiw9mbf9NQQiRWD4oDy5/KwSuWAyw8mY9FoEfLFUZig4RYHoNm72R9AolaeyR44DBZRfO6TIA34AMes+utc5A1Q6U8FxzAHCtwvMz7Kelce6EvYBB9oOQy` +
		`AmBMYemi/XnJ1A2NN4B9DE1DwrJmYEyLB091+MQXictYc9dD46CtWEzFmqKJxSkMR9gCgZp/+gB56GnfT4Y1Do9N87XddKrod73dubW+QEjL61OTo7hcx+jA` +
		`mBYxG06abzSuX4GMKextQkK6abECCnDcHYjsc3tcjm7UktWrnPQ5WUd8eDmAfRDo1zDkqyemB6nnqgdhDyZeFZtJLbMYLwtU0YoGIzeHvGzg6MFgHe2JOOLJ` +
		`TbMJBl9JDs8zyJtvWWe5gIkOcKqL5ipu9d/mdYUd6lC/MIt17Ku22qqQc6O6lmQzhAhU6t4zo7sU0uaRuqbG/DfHCCqE+5KMFMHGkA2Wq3IkBvjimYtJY+0k` +
		`P6t7n9u7VeVngICMRMNI4LdELkvXWNzkQkDtd5qwPJmOPEaW87qrOWt79DdZsnjXFPPCizHyxTvlVI0LUNrbIAo2yK+qOnU60tBzvB9hkCQIBzVDbFaAfLh9` +
		`vn9InFcjs06TLM8mNiCARBgF4cExA46bXlTVLtfyJZvfFoSqYclCmVkJOH7LeDHIkdHCtO43X7Y/TYDpd19S3yEkYQHovRNjbFVYcw2Q9AoB5qyIy3auR7D+` +
		`6VxXDLjEtKYD8876RiuRnBlQox6MCkFyAQ82WkTlEKE+5TcLWrrfNlCSbYWlvHlRmWi4Pq3u3JVw9iMA9KC05Mrvn4uxcBkubB/lyEG9+muPIBXB87lOT80s` +
		`Ja+dlTlfLMW7Xyx5erhRO+xiWcsuhiDGS5Bi54/Dw1MQR8I0B6xDDpZesDuduxuOOgBHfoLZe6LV37MzVm9p6czDMhqd+Tm97+vrcGlcWZRs7e8OqLR9XBDD` +
		`YDpHwnyHkb4uryXpm5tF7uf6lKdu076NdeJDANQUClT59RIp8GUZsYAn4RcDgOiugimHQpAfRZBqTTASsHaMMHI2DOoKIeHAf7nfU4qGjl3lvdIPmg+fges4` +
		`NWx3ZmKQK1iG74PMn56UrZnkbGDdBEZrxTJw++WiU1OCYuGTWkn1yJgE/nYlYWE0PADwLsdxsAlnQG5fk5MWniIEWSY091Tz2Abw/YgQOPQDoEmjTPOYDRub` +
		`MzaYIpZs2GRsHgLT+O251lab/1IgRIvM+9WSM/BznvrDzwFV6F+AbPvFkrf5ldLc2+zXrBgRo3Il+uOychp8Y8E0zwGtuZByAQ3zs9VTTv4EOhQa/Y1iwbdi` +
		`Rv2CR1pg7pbEUfANWgDzg2naCVjDs1Wh+Qg7tDK7UGc3V9sLNFhqHS3YBXR9Wz/VmAQDXI99n5NfKLp6tkd5XemwdWbBu06r+8UQstu+bAHyPcwwlub8ZAlv` +
		`Ej6OBq0uMQUAaLseLkvXLcLi/uapXVG5Od3D54T2t8BBTictfFWfc5reiQoPGrj3L2a8sc3v3GrhYpRaWVtGPEy4rKUgQ48/bT80DOz1TKHg8uSWvQWfjorB` +
		`qZuyS+mbppojsZM8LcBh/pkfwENDEEukCAJElzrqAfZccOt6PQO/EpGY9BDjruJJ2Tk52A7CDEAarS6Phw7PIjST7fzkpWtUoeTRx+Trdjey0ClSDnp0DOv3` +
		`quUvbVer8rFqNn/E+vVcsH/nvIA2PJ+/aM44rkDpD0oNI2z0rgPO3EmBDwfmuFWiHHsIGhfcsQH5q+0Zws2yNH8waj2xJGjKQIWknbqaPegdCuc8DTrRx6eI` +
		`jzi48/rAwrVQ374ruYTJHTwZj/sw8Ae/Gh+6At/3UuyPnZKqn0Qc4KyTzMWnH/y1WykSNTYxL6RZ9zYpHcCnNHAv7SJoZAZwhwMN4JGLDy6qom2bU3cMeJRr` +
		`ZTRdkpUglal9SeOUCF7yLPd6a+uOj/PAOVPAkDVBjNzqRvI7C3ukWemFMjv36+ynl5B0GDbkyvvV/v+Ejv6cRuHSTvzs5JFOXK+acUy40fS+AT1vOj0FmW9l` +
		`vUCHTTZeJIWE6K/dJazLBS47ujULn3FCjIBVCU2wTw1x8VOjVvUF3x3dyqqmZnGpgERtfEOHJX627LLEKAZPo4PDHufiFzlzkOaHlhUZ08/Hq1M/IwrmYOgI` +
		`njk6eXyFVnFgfxb42rmlZOFiDgGInhJrpyk29/aOXZyWgGTR1tJJf2ZwgDJNHUzRjQFD0pudXFX8Z/piylrRCUb/MPJvHoq393w33uz7Oq5bczqp24LGHgsJ` +
		`emkvm1jkbeEuPX2SED8uSyMxNyyck2kCWM69hb86CZYwAsB/NhkuNXn44J8dBesieNECTnY93jU/xLDVo3aNqY6B7QXrN2d3e8oJo/f0WDHILgM0bQHePU23` +
		`/hKMBHQc73vFQtdU64r/BavGVPszwOezaHh8cph7szl08/LntmLo+z/T2mLLW1dkOFScpDEJvuvdWN8N/3VxEox1pjx8VZN7hMJ+IR2D4cifpJ+n5sdi2MRr` +
		`YEQUMq0MHis35dZ25H9AgEdu5rlkdmVsu9IGeaJaKQlVua5GG8ABYsq48i+w7zHI8g/zcgsNKkMfkdHmM/dDMCqmp2QzXIsSXoq1iFwSqbd/qzQ9NBw62yzv` +
		`Sdakk6EWv8DT3YUzOV/NdtbZJVu1ukhD7+vnLwVIwdlOUIbEfv9UNwifs9PC44ZDtKeQexXh58tVpWYMRqnDLxiAK5BSFKjzzEBrLEibvnsqK97TqtBotGv7` +
		`IsgqfSknXJASudnnDwH4+GNl0Ewk5NgUWC1mapep1i74Pn0XavnrwMlVqKyhUgR93X9kjb6q0IbIPp4SEQ5n1IjYG9jPyhM/dDBFZ6pUq2YD64uIR9LaeNTw` +
		`b7PxS2aZMsQ8AXc4Vfd04GIeDATZvdEYWqvXZRFPsB3UOGYamRRJlbG1OGBuxwj/W4cNl4M4Z4C/ygEQvdpA8h4JAzNOf7kRiHJS5hn8cr79XLAyBp+lrHJf` +
		`3wGXvWhCIn2H9FifMMxVW0lZPlCDh3IUy8qzdhwAr84LwOWIHGzJbx9AokjkWhJAma9g8Iew9pg6Z4pli+IBhHlwNUlqNSQve6ZB72t48gsHV3syz7CB0j8X` +
		`FkClnO3PPc23XyKNzvGiKyeacKS1spwn3+8clFcst5CSnGuokhQAQ49uPEEoTN/ag5NbDKozWBN5FS5xkums62qgDTsZNxSUnWnu841eC37GySl9c3Y4BKsp` +
		`JuAbYwBCJHYDcGwzwJ9zsOJdf7MfJCUUBZca5ciIEs159dIs6nbRyFWhmdI+CRDTvPJPiv9OTojwErs8GFlfvcka8eb0rwrnZsXIL1kVCcOWAlNY8EnaQpTa` +
		`66ndzq8m8Skb17m+TdDc3O9C/mwdElaHZAyAhshB36zxix+Oo78brfDeqfJ5+akpDLp5Z4/+wMue2WXRoCnlXLtHNCXHXYkHXAl906mnwhXvkUx6kWTTu0uj` +
		`sLB6rQb2gsM4P4aqIWvmE73hZgZu+6d7Iw+2sIhIXAhzCxPTyzRhatjNf9bjii3l2OKbMugMnDxBBgsKTyshx5a03SDu1jwArBU/4920XSmRCWjD3K3aEmD3` +
		`ez8wULp8a8djuMLxhoZQGSOsfLfo0Wgbcxk88Dr1TLms3u52W0xaVyH3tovlxzdkLOGI+RCiZ9GgF2xQyGsWIzPJt0wErSzuALFp3Ryukp5ISFQ3k6tGllcM` +
		`+5sRLb4AM7AL2XtMGYGALdhQDNfbM/gPsdfLG34wGJU44dXSA3nlsqEzCgxaSbEMgC/iEHFsEDc3tlq7QoIXqsVxr/jqH9GRYKR4PmGPByJAbl8Iyslsm4CH` +
		`vh+1cG3Vv3ec7EDjQEQkaAftgvvct5Dauluo76TDzCJ2fykYVyK+JIjx5iPtLxoN6uFO/01e7EcDcZ/LAWXkV++TCNf+FuIbRsOBq0RoGhyuG7iawEXax82U` +
		`ZYsokhEBECdPt8BpPSPgqbdGPEoxrTm8Au9ynHYCDLBaUytNyeiHRs+tI6FefCzAaE8DOMPtEOr+o3mV/CdzAno/fDvRifruIUa38MgU4R4IS0T8L17tkFtb` +
		`G63+XjwZx+QrHchiHh/RE4zKRvIcArzr64sqIcgY0i2Xj/twHf7g4vZ/yaz8H41zLciIyl7r8efeviWWvjRWA9Atc8NrtGZi2Ob15DtrAEvrCfmFwsNyO4Em` +
		`dnMek7CDAcAOYtkWH9cyXXtXQFvAMchZkEHVhzJux00h8MA/QufEpqXOi+czmspdmOwFIEVHoIIw0XrwkcwCZQE/sncuWi04rl2mklzmjbQJnYST0OAXLgJt` +
		`ifRw7ME4YFCCg0Nzv+oiRoVS/y0HPoKz8eTvPGUYfCr6QaOjlzMzEEsgyBN1c2OFNmrcdM4XHKkPI8uRSDWD4DojbpGwg4HAguPHYECBp86JNSFSSOctnBDV` +
		`JqDRIZ23HrwNKzKKEfircF9XDjZ8/Q2YExIsBOm5lLOa9hlXBCgThl1JB+csW0hJw30QayRI67P/0ykuo4kZ3RDzFsUHLktnKkl8L0WCyr4dGxi+eQU/ciOW` +
		`yNpc8mJlX4ktI8GTg8D64lZHnkYmIIZBkCjFE9A/Ma/um1KqmFl0ecMm5Evlx3TkJOHWcDWSLFvZu5hxaNfRjmfephedIfYQAc0Y5CDw2n3zMPw3IllyDqHB` +
		`I0mXord0B83bla9sih+XL9EXmysLrVzBxJHO1vFiJQWdcqT8Org5PZNvObMUY5fkyB3IyBLMeM0Jg4MRZuRcWCAM0bi6pELjiinxw2LOkcF/Cd8Z5WmGaN7d` +
		`jY4O7wTdAcqFIKl5ITjyiEz6mZORRYW2YnAttg4vjLG7Xy/Fu07MUnVGZOPrpQbsNAllGI32HSexEYj2nRHNdjerb5Y2jl37kuOo4GzfVVQeHSCkydWCyHJ3` +
		`KkPmbNJGi97by+i8AadBY+OqtG5i7R/vF4sKDH09TjEOwfJD2IQ29NwkVA6S3cXD3nVgcFdUL/HJl6AgcCBiJnvrnpbrRfg2ZGkHeSC+EBvpqpBH30qHy5dn` +
		`KhrKkxM4eLpS2yGIHF6xthj66WD7CMU+gXfc6JxXLreaWSgL+0Se9AgBrzJpjQLp5QCPNG0oyl3Oixhdp7PRvHf+Se48Ti4PocpEqkQHeMupJcD8f8nSiG1Q` +
		`uUEc4zMQTiQmD+CrrfVaVmv4ir3ARMghecXCw3fiwh+cF9ZeOqbs8ppxtJhxPGbsEH2VXTk7HBlRN9gKcEPRNm5zp0EPZjpyHjQWOZ8yEyWu1m5kuDds5xgT` +
		`kGHSE/vrBE5oClE2Bp/xn5aE6fOzT43Rf8TI8gR16Ax3r4PIwxZF57n/MaVsseDoWNUSpKc+WS00vkKsSS9qlpRVrLbKqL74Z2E+GUgOtm7mqR75xTJMcd4d` +
		`+dEhzMmrNXkUryc267ndbQEKaP11PuD74XzIBFcHnD+f3lM0fmy0fw6LAZvn1D2eEJmTw4kd+3kRfQISwZ/1CHUV/PL6yThzHasD7GeQ1Z8WGYGfyyM0rkEk` +
		`ydlS0SQPPLlqrvZ7IYa0S3YroXj6/Ik5suLMMXEeISkQuVVT3UhZqye9hCrC8AX9N5w+nNS++pCEzQzJwVYsUGYQz6v99YLnVw1qYrk33BebhCdki3IrAXs4` +
		`L/FfMaPoFps+iVFKccDnvlVdMTcvZxhXEWa2WFhABNG2/va5UfX1MmnLiBL7gMxoL8un21SNDK3u9jnbZo7gvki8GKsYLHjymU397QX95CxYvZ7WhiCGQ5Al` +
		`sQ4P/xuTXy0sLa2Gs6Hh3s7L+ZBPcsk56DQCku12zMJnXXZQm54LSEU3E/mrPbUqoE5NylSH919yknJ4d3Q6WmQZqOoU+0P8Dd9r246PSEU/FZ21x7dKpI31` +
		`nZCYZALAis3IJ5DWdVy4Jl8c5ryMZNPKJAbkWI0iMPYRe7SSAEYuIYFsNZU2h3/sczi+SmizjnSVI5dVb8/dFvtp+Sg8HFeVimWkLmpuhBj2Cdowp5l+g+rH` +
		`oXvkHUjnXTxf3lW2cVyazdrVKCt02qVO/Z2ZGGQKwIvLOmUR6E+92KjfG63/Hr89TxhXIHgv0Ph23aJAACwDBqIYexb20nXOouOTxfvn5lhRNS1q/d2a0nLR` +
		`XkWro5P+jua0OTDkGDsVtc5l6Pgx5zDwy8UHs0ZxX4Ghpw0WH9ZDv8o9kwE0Mg2xGYCw2a8xpu2RXI0he4eQxPeebxyYEsFQhXapJ9CIDSnH6KD+ES8V/oaz` +
		`sEgeJIzgHtzvpK+W9wcJXLwW0U4/S7QH/4GWChIY4ueIERYoVZ8UOgDXz/pnJZjh2tKCFgQwLXw040BPwiQPe7V96j+12V7EMHYpxSVJAjH5tUJLeem5BirJ` +
		`tkFwJUMt/c0yov3tpfjh9bmEmnIGPfkn+fADk/Aq7FIum5kd7iFEHjRxzjuHcsxwF38SDsy+g7L0nSrTIBDXnplv6yAA0rRIl226VfAlvPRgRqEZXsubfr5F` +
		`G43zXE7H5XVpwrF5xSItefnXAmxMhGfLKyTsH1yS6bw6zp7zxnR4v89sqEnHsKOgW5MxiZ8a1P08ZOpH9Aohw0pxRBJ49JHUQtehsSu5UzUiHg0Odk/XE06J` +
		`4rS50GsqEmhkC2I7C7GvMawv3uKcxtmMHHZKBm0l31U1NK5AoE/D/okxsoVzspKAIceDcbfWl/fyZmyfmE2ymIzAJcm/TXyD9ACV4BxZgdgwfl2TYEjYOacT` +
		`A9Otag7B+5jUnPMFD79Oa+5hNl8nfo9Zy1N+l+p/sDZWonGQIxILARdug/wz/61Xfid78bjqh3nz0rIRdO9j86LQZo+kQRJD+aNbagD+1i9KX9/VXljukpYK` +
		`cgMWPHBnn3HvDs71yrRYedHW0ImmfjJNpGKP+HNA+JXcodZoDfuhT17KBN7R+urpCLR/WTDWhwId5KGbN/l6X33ANoIqoF8sPKc52Jed2PkZ7boB5a8w83wf` +
		`1uZo0sWhm/+91YTCd3DYL9nwEPD5OOEQigyXacWdov7BSsByM2YOWHt5bLEIwY5GCmgH1p5FHaD95A+ppbTKcUeABB8yRX5SZRfx2JdmiS9EFVcOz3JI5nB3` +
		`LgPG0/vKUCxpMcJ340AQhTmF1vSbxy/XE5Z8HuRZLuF/CuCBPfvprX26sbnJgdazar/hIfEsccXiA3odNwAty64pKe9gzxWemU6QIARwzYZ7YIYSvuublcxh` +
		`9emPTYOChrdlkAyZk8+hHStVCEq12e7bTaBy0KJ9PUQbvIfGRGknYE+3Q10DIXpTGL8bjhfosGv10F1zugkFmubavCvHpNQkNagc9wtIif2sbPba91nFu8b2` +
		`d/kHS/245Rh3EKiWLSkQj2j4EsY4ZSAYteetozFDYibD/7ymZDObr7slI59+RAMZ61WlRuSc6M9UxyXgsupSm5yxvpoATNXF2SxiLnl9j8BRIDeGSsPuhnOh` +
		`v8m88mnMh3ZQCCgJgciEATvzqKc2Qj3uJNNHyZdBsCjXicXnq3Th58tVqq6zL6oPTdBio3px9T6AT7H4qvKZPoEOBTxk7BWRgp+E/TiuTmtJGCfFn6FGanp3` +
		`0RHDrbJWdPXOr1Sn8VhbyIxNe3p4xxXIeiivhNF5YDgGIMmWy18KQdooVp14H4EHxqkKxNuheBakw4+8xbtfIYbNJNzfG+MPNhD5x+AgayQJPuj5e2STQIFE` +
		`LXpUJ0JaJyfuOqikAR6tJqxqeWF+tHIGenUxDrXWrOen6nBI0MQfYpF5CbcNJKJJK05wK0oPSlY4/Gvc3QfN9Ar+jlmGSRgLC3NN5bPr1W2bvOq4tJqVOv4e` +
		`ytad+o2c7KFnkCrnfPwAVPlY24Wl6MWVjOm1wsNyO4EmdnMQkXAZoRm6EQ1UEh+tcbKmQwZufOYKQglVmaNp4Dl/6dW1OOSPFMc50SNDNEZmqP3ozNG5AYVI` +
		`mFZqTPEQj2hhKA795YIc2wxjM8adidhqiniSEQOgLrdzTLY7NrZNbieOc1ZEP6Yxj4RafBH3daidD0YRIOAnzdMXzom4jC+Uf0kR2LvjK+gAP2/ZCcqcwuQ7` +
		`oRCXm1DYTEfV2Jp8vrkjSN2nS7+yIzRWE81/ObgOe0l2SnYasDxO9vRnhS+EfbSMP2KCW3MVD+4D/Y3m5DYOmGRnkIIw0Xr2HfT7xCb6hPYxDLZ0DUJuEgUA` +
		`w6nY3om3+4ulQ+dhI6BYM/clReSc6cIeU68OYOl5x9Wx48ETSbj0Ka3ELuwyaDe3B3Rlo0M0DGzuKcySVy3zWlTnxV9p4Gx8bJrhf+SeLUCxvWo5v05krMa4` +
		`gps9ZjpvC4ZeSQfnLltIScN9EGsmSCPbmGces5UvBfPl4sV52XNlLQ/2MHmkzN9fo58OTCoOTMNnkmaBcAh5BR6D9h+wkkmjp8vxXcvJwF2692vCsBzL+cU5` +
		`wMT2oknQ6TrWcpArRPzlxS70w+uwu26bjlyBH5ch0mnz1tXEHcRfeK8kjO/GrfhIFznx7bT/7ms+XJAXT4QT3OfDa0xVVe/x3LhzIhZ5bri6BRYPrb4Vacz1` +
		`lYSNIZqQ8EgiTNkYV/c3m5AxQ7DRkU28QQyHYEGtCDO2NRnfzp1SqphZdH3HL86AK5+bxSOWYkv6pN/CCQDwash4pZiw7X/7m5whlIx76xgOSsnYKPgCv/1a` +
		`1HRm9tXwTNAlEwY0fTHr0bm9ci7UXinZFRRQgIgaFtjUC1wKWDQywDGuhRHRNDID4EKhHA/ekFtfL47Gqnszu+kpNkctJRyYEsoxC/w8Q7AiQujhR8+PYKGT` +
		`eqABzUGrTjlZYEZrcQ6Q4kp5+OSi3Xg4pvgmZBKJT2aJL0YmzezH0Q5pVZZZADSZpA3X9buSzESEN6dQR8mzmVsj+GQFwIbNvXIn95o1aef4uOTvFKHp6dM4` +
		`4rcmZkGVQW6LGOt8LdXBqJioNR5u5skd9fUSrTTkx2tuYG0whJznwz7kC6Hry4zzVtZKS0Ii9/Jg6eoOKSNIeD0xb9/9z9rFBGJJ3j0jwB+z3Ck87DaJ4Emp` +
		`5RplrpHr00BHrC5VuDzsJHZ9XI3CXxu98V4DP97InFchvMHQn4S5scHAE+SaUg51kYIPfPZ6eFDw32iPEs/Wy5GXz4gau8ZtQ3pzXP9FXrvCFQqf9Chg+4Fc` +
		`2oYrytFCfGXf3n6cmRho5nh/6gte9TS3vgesrlXry+Uf6EeQ0/wDJuSRTlyPknF8tN6DjMxxRaJm0RIIWwU3AVvs6vPqqffDOzkYLMTlnp78CDz7iac0Z9cu` +
		`k1zoigUSHUZ79LCTJegEQ7TEYVdOzRaDZHGhLAa8b1k9UAlH6KikZ6I/rGet9teU+8vvNXwP0O8xpu3JHRoxCo6RWlufLJ00vk6rMwkMU4ug2GTqcgOnUHYb` +
		`DPv2OA3ABgRbNqQJyojJJDGdv5R+BCop2xWSO9whkRNDNCxXTCWRrerkPiiEOSdEaaNAGjwZ4AfvemATIYgNZh6qG+O9LQnjTcUz1GOK/ha+9zXsNq2VMV6j` +
		`PrCYNhmAv0M2eUyCWn2EAWBYxPEKNnLqoW+emN/WXcSHekYDAW5JuXPDcX6StIFNBhZp2CyWz2/w1Wtf3nO2uolA4HX4kdtyCRnGmXyUjto8Ge7nfjRubLzz` +
		`Dx7EIAS4BNDIGegAAViucX1snDGG1YH/O8hsTn8GH95KrpCTn7eAv2TyJywodipOD9GCl4zqSMwoeS30jOG5GuAf/VuaaN0N/EoRA0KslXh5L0C9j8JvdBiE` +
		`tGJO14cCCHs9Fp+Mery2TO9lbHwO/kbn8MgSxHYC9mBf8rgio9gWmz+Ckdtxw9Kl9u+FipTB4bX7D/uNvYVXkkICd8KDw2/vP8YrlGRwoGYyZeRSqfHN9Pj4` +
		`31IGdPsZ1xvG8JVR91bTCos2P2YBxpxu1Qbdp35fQEatEkaobb/P79u+VfXqmRMwblOmE4Q22AFpiFS2BKv8osrJlVyRDIbgQKQKeb4Ot8xph8+flXBslAuC` +
		`Eqp/itOZ5BRqMj7TC286+xSU+2jMy5ndUhNA2ahaCi6QzCmVheReLbJqOeEsJBQPuhtl+6rFyuOabAAZy9sekFohwTQ8AQMARSCNCRpQHsk1OMviyEDyU5c3` +
		`i+Q7GpozyvNIHjSM53YkFy5iQmkZEzaxUqQTNDVJidhqw4PwFuRFqLlHGnIWEhsASYQLcgLiBHGrJX1sQQMAQMgfYI0NGABM0Bbw9g4Bv7ssghAT02qGSSx2` +
		`jC1Qlf2xcZ+nYk9OaSNO0yG1Dj65FI1tSkM7LCOZ4dAHgcAsQ8CMAXcaQhMuUrzcQQMAQMgXQEGKFuHuzOf7quTM44odj5Cg9IztopuAL53wxegw7qKKEZ8V` +
		`l6XTtaj4SgWRgaocPB52Dz824FyKWg2OBCgGnumArAH7q+zBmq2bf9o4NjaWcaAr0RARIMPTZmIXzov51bIpedU5ZJM0nCVC7hQ+Z0Cm4BOdPuHDk5s9KRET` +
		`Qzd0ma5o7fY/N/uQsptIYR+O/iAszemfTsyIj5UTETQ8AQ6NkIkAOoOS+rbJVrjsqXryE6JjsJA3YKMjv9QP8CeGwByDkyj42DIR8pQacXiMb9A7afQeLbiP` +
		`acwKL2aI40/Crit147Pl9WwNzB8KRG0oFhtRMNgR6PAPukqhtaZXT/XPlPRMWswAA3ujcG7BSkMkmC/h7464+u5pwRd/kFWN8Ofs/zdbzbMPpJD8KJs5HGI2` +
		`XsfqcG/zWbG+WKH+6UhroWKcJQw5gnW/aFRdCDcYNAC7DXT1D87Ly+gQDnFJwL7Xn21wfIGROSdueA5Kz89Gc8e5cTPTx/WG3jqRY5qLFo0GiUDmLZiRZpDG` +
		`lq0hmZO5xOQ+Qw5tB8+SkmeVxcD68OvHICdgREDrYVYAgYAtEhwAh1c3fAYwMD2kjO/JwOSM7UkslP7yHdwRqDnGmqjV1DioWg2UCXpGm/WYTNz3EfhOVn1G` +
		`id1ZgX5IGr0GmIC1Ripg4HXPtjCPQFBEgg7BScuaNF/vuCYrn63GSnYEBiodKI3MSZkAR8tRvkHFunYPvrFRtBs2A0lp4dfBM90tLS8l23Mhlp0cxDv/x5Yf` +
		`4LQzl5oTi0M+AFcqtlC0PAEMh2BPiMF0IhWwmzxm0nFMgXMZBNPb0CaM/kIuXEm8FTS8BXsXYKtsdbK9N+f5TbaHNrTl5e3r+hkIeQ+CmRkeGdF4IkzQvzJX` +
		`Qa3o4LtQIXjL25JoaAIdB7EWCnIINSDUWn4LevrZDykoxGCqpO922Q81/BU9ScM+KmTJGPnaDRYIIAKnWEpo63kfhJkdGQSZI0Ow15gb6FC8ULVosLZzHLHZ` +
		`ztjyHQ6xAgiZA43oGH8q9vqZAjhuenFLUAjVW78/3gqO+752f8dR+gHm1OiZ2gWToA0BjSldi8HmkbEvXdjABxOg1B0rxQd92CkYaIUM1OQ30bIH8TQ8AQ6A` +
		`UIUMvjALW5GAPx2E1lMuX4IoecA5g1iAbJmVw/D8npH4P23C2dgii/jXQLQbMGIGl6dtC+swybt7i1Yn0yJmmaO6YcXyx/vpGdhi1m6nDBtYUh0FsQYB/TbA` +
		`zj/j46BS+d5o4UDKaJ6TDuzcDmOvBRZLGdg2DfbQTNygIMHQ7+LDY1hjR/4gsyY7l0epn84CKMNMTEs86chhnnaBkYAoZAdyJAYuCANPYx3XBcgXz+0+VOlE` +
		`sqZQH4mdlpH9hN4KPVrt05I3NrmPh0K0G7DaEmDWxyfozt3yJlrEVrpyHtz5+7tNy5kMtxQW2kYZi3juVlCMSLANmUIYf3YaTgyPJc+d5NGY0UZHZMlG+Af1` +
		`7MNnJmxQK8dHhauOISNBathcj5RaSzkNQuFLgwHWm4fmuTfOZ/d0g9ZrcoxZxZjRkZUQJXJ6MTcQPBxqb3U0ZZ2cmGQI9EgH1MVHfn17TKgm8OlFOOKUpO+B` +
		`pMzVR++QWera+QgwgK1rPqIQvWtJAvL0GB0KUFYwGdTsMNWNJon9GnhtNpCDI+DHOz3XVbhSxpzJFcwJ8Vb6WQMbTsDIHejABZkwPQ5iNC3cPXljnk7LjWBm` +
		`MwtTu/hGy/obhlGzmzXsGapy0KcQlwdDj4emTL2cEbkfLI3JkUw5GGzOFkvG0fubZU3qA9Ghc6o0wzqVDgc3tejQM31U40BNIQ4J3PTkEOQGOn4OVnu52Cac` +
		`f4WCU5UxFfjXQzeKcRFJMVHhsHa0PWEDQr55I0PTtmYlOnMudPobDTZ3Fhv39hicyCa04Z5tAMJVPWLhYxvT8WmK2QrEKAzyg7+Bfta5XPn1goX76swhmQRv` +
		`NlAJc6GjdJznVInPB1I8iZfJO1Rs+sImiARtFOw7ux/lOAR2bKyNTBHNQe/eXPVMjnTiyQhXut05BgmxgC2YwAglPKvvpWORGTRH/7ugopLcqB3bk1SEA0cr` +
		`3y3edBK2+45ExbdNaKVjhrKgjg0hVb2oeeR6I9OiMgdRBLaXGO/BMu9KTBeVKFC99z5jRMhyVrLpdVxBCIDAFqZiToxfU58iN4bByOvqSk3Zm/+BbVkn8Ajr` +
		`nPNWtkxCm+axDghKwjaLaBJO0CSFa6CelDpNA6DXmh//dGhCdtyHG+d0jeJoaAIZBdCNC08QaiU/7lhjI57diMRwrStPEUuOVb2dXKzmuTlQTNKgNIHQ7OYe` +
		`A3IFUhEWR9E2LVv+SgxXwL84LzwvMGYFCl7NdP7S3i/2rbGT0RAT6LJOdZ6BT8yadK5NLppZk0Qz02liKTm5mRq/xlxCPMJw7JWoJm40HSOhz8TWyGMvFsOs` +
		`3xwvMG4I1g4UnjuN2sDEOgcwRIzjpS8I5JhXLLJ8sdt1gqVQE6BdVjYw+yvQZ8sgvknNWdgu3RyWqCZmUBKoeD00f6QWz+B3ch8e0XWOnlhXYuODLhDcAb4X` +
		`30Elt4UgBiYgh0IwIFYKS96Bs6bECe/DP6ivqXoFMwGDmTH/jFTbkD/PGeyyNZb3dOVjn5N+sJ2q2s8zkCkL+D7ceQCHwonh28Af4Z4UmPHJgnlRhCyqGkgZ` +
		`nfrawtDAFDwD8CVJzoIrAUA8ruuq1cDhvaLzlSMP2z13u2asL4DnjjMZecM+IM70WHd2SPIGgADHxbta63o/nvIoXWaciRhnffnuw0pG5uMaTDu8EsJ0PACw` +
		`JUijjh67zdLfIkolBOOjrZKahT2nnJI+0YaslU4h4Ed/wHuEO/utMO6RmrSnpZX1sArZ2Ge1FZTjy7CyljTVpHGk46qkieRFzZBXvgH91jUMn6y2YVNAQ8IV` +
		`AGdWsOwof+8OKEXHym2ykYTHPWTsE2/VZU8jxVJMsO6lFUBJC105A9sje5WJKkQwH/4jNK5X8vZnjS1mSnYSi5ZtkVt+oYAlmEAB8xdgrOw8CxL0wulC8gfC` +
		`i/YLWPyGdVadYgH2xF4kjBKte0oeYOn9l1/+E9iqAJF0DXTsOnsfmPLoQZUal2GvLG+CJukC9MKpBZuGE4Y0NGGbuVs4UhYAgciACfLQ4U21XXKmcNQ6fg9R` +
		`WSKORIQT7nBx7fxR6SMPmM2d4MnlgOcqbHRo+zO6e3s8cRtFt5mjuAfc7/YPsPSGxHRr2zvCF4Y/AG+RfcKOfihtmN3mT2KpsYAoZA+AhQIWJ0yWUwEf8AIw` +
		`VHDHY7BX0+c+CC9MoxtvPzLjlnxAnpmXbXuk8ouquabcvFBeAV0XfsF7D+BhI7DTO6ILRH06VnOG6U7+OG+aA5x+lVRr4mhoAhECICfIDp1joP5sQnriuTk4` +
		`4udMwaQToFwQfUkslld2H9p67ylhEXhNjUjLLqkQTNFuNCaKchI1MxPOlGpFA8O/hC5g3zl+v7OzcQB7GYGAKGQDgIkJxL8UzN2t4id16KkYJnZTRSkERMu/` +
		`PrSF9FoqjyltzqwX97LEE7V2F/p+EabN+E5MSQxjKUToFPn5WQOz+NkYbbkiMNWaaJIWAIZIYANecF6OP52qkYKXhJuZOZ0ynon1bVY+MjZMJOwQZozxzUFs` +
		`rzn1krwzm7RxM0IcDF0E7Dl7H5dYXl/7d3JjByFFcYrvXu+lp7d23AXMJAELcQCeEyEDAhGAwYRALBXD4AERIUkIydEA6RgB0kKxzhhgQIRCQQEElwMCIICG` +
		`DuU5xB5hTGHL7AZ9bX5vtrusbtYXc90z27OzP9Svu2j+murv7rvb9f16uqLmiXCruLWoagoQ7WSMNz9+nnXkWh+qFYevpbMgQMgWQI+G8KEtvZe1i9O29sLi` +
		`iYkJxFwvKc9RWmk+CBOVG7c1UHBQtRrXqC1g1ROep+p68i3MDmdYjWU1VUIGkFDaVIexA0XBIFDY2khbolQ6A0BDRrpKJHbxLbuea0VrfVJgQF2U7QYwNzz3` +
		`1DkBKcja3Pisi5Jtqd46jWBEFHNxR4U170I4ierqkqzPfsIFcp0u8ntro3V+vDrWRc+qtYVERbGALZREAm0w+2eZ6g4MwJze7b20dBwWS2tBZS1plXsbg1Iu` +
		`tUDlml1krNEDQVpaeq2p9UUROQ95GyBQ2lUDMnNrsX+GilRhqGpwHXsGQIGAJdICBb0fShGil47bFN7vARTV0cvcGfQlBwJrY+KRwt+w/rtbSsGYJWpYicI5` +
		`Key+YpyApEnnSqoEF4BZNiKWg4C0Wz6UlB1ZIhsAEExJoKCmrg19l7ERQ8sjnt9KFyuv6LjNelI3uvSXLW/dUUQeuGIpLWCKLn2AxzSOs+U1WiD2SQycQjWr` +
		`yizULh5BWkypT8ik89d6Xiy2RHGgJdI6DA+jxGCv5gM00fOiTtSEE5W4sR9diYH3tj7roQVfxrzRG06oLKU88OBQr/zOblUf2k9qL9SEM+WnnxKUPcoSjcvB` +
		`W5kYZGnRHCtjAEYgj4GA4Njgvxma8kKLgZU/r6D76WzjqYc342S33w9WW2q34YdwyqTldLh6rTrCruB8+bVOYFlOyfiJ6+qYKGfqQhNL8pk4lfgcItQAPXoI` +
		`D6sGX3px65SPffhl0hMwgMgF00O+Qd45rdbtuFkYIl67HsWEFByH3tb1jeDTkr1pTKlqulEmqWoKlAPXVFykoTkTcRtV+lqtjc9KTtXuH+xEjDl/gSi2bjsm` +
		`QIGAI5BMSogxqdm8Wn5K4nKHhkuqCggv6ysHvq6+t/zVIp1dtwLovq+F+zBC34IekQNFzEpuaQ1rfJRNIpKzjnBRy1X5O77pim/EhDa+oAWUuZRkA2oKDgk3` +
		`SnO29Ef3faUc0ej4SDUUTOstdXkTOVEU6Xmi4zY2o1TdCq0Iik1V71Bpunax9J9524ktW2JoVTOn1Ms5u8f3/3FK9yPRs0zF3f/hsClYKATEKzPy4gKHjU8A` +
		`Y/wKt/Y+JvCgbPeQHZnoz9LoacZccpnatKQau4ctQ8QQsGKjUMB7+fzYsiaFJVtA+AoJFSwEkntLrRW9a7+VHQMMrfFoZAphDQAK52rOpdgoJTx7W4zRUUxE` +
		`Y0grDEJK4PDYfjsN93InJO1TxZYhkq4vBMEHSEtCdkKnsa23chUoBUFS7FkwJKES+f0OoVU40nIm9LhkDWENAALgUFH2ak4O4hKFi6LYicJUqTsdeZiiXJyc` +
		`rtytb/zBA0FUw957vqqD1L/aTTBw1RQDV3SCEfZqTh84w0VPS6dL3MluLZ3dYOAmJTNe9pANctxzW5UfvkRgomdFTUtCFeuh2bvYKlTCnV2y7nV23KDEGrhq` +
		`jwMIf0cjbHIZ8j6YOGERuP2rvJ3XJ8k49e63NZlgyBLCDgyRnPeRJBwZMPXxcUTHDv8pJlOU8jP9X5OFWYbXaCgrrneMoUQevGqWz17FCwYTabExA9nYVDeK` +
		`1itbQkfg5Bw5MPa3aT9uvvXmSkobrfJc60tCLY0YZAjyMg3dY3BRV7GbVlg/sFsz4O7JsqKChynoMoKNiGndbU3M5JKihzBC2QqHwFDUXSD7OZn0Oa9cR8Gn` +
		`p2DGR6UinqQVs0uC9QXA11tWQI1CICGqC1igaJeSj/1ae3+gFcGm1balAQW5TdyVJWIgoKfhzZp5o7Mp0ySdBRjcuTVp/Ka9m+CZEjnEohRNJSUI00vAqFXY` +
		`SmriZHm540QtwWNYOAjEXTh76ypN3dPbHF7bxN31yPjdIZRW0YwTE6l/XHscvMBgULFaR0OAtzqNLtSCmCYuhbZv9B9IqViqRzIw2d2wWFvXtCix9pqL6h4U` +
		`LknzClzyHhhe00Q2A9BNQmmAsKtrsbfzjIHbrXQP97wqBgaGK8Bpu8KXKaUtngeoWt8g09CDOdoqe1vOktAULBia0RKUhZGidufuBrd9a9y9yBm9S5JYRA0g` +
		`Ce5lzux5IhUBQCXbkC+k1T7c5ipOCUffu5qWds5PqyrUaKBAQdgoJqajwCglYQn0Xeoy6qvLV8kNk8tYtSqD1a7dL7sfkY0g8JT3ZWS09BYVeubncX/3Ghm/` +
		`58mztgSJ1blpKkSy+JnWEIlA+BvrgtmsVx980b3E3nbuQ2aU08GCU4QQrWH4j9fY79qclRdmcpQiCzTRxxDYjIWe1ez7Dfd+9hqYdXV85EPItvrPv2aM7uSy` +
		`Rlyomt7thtGtyny2x60m8AZTuqBgHptGZvXI5OXzq+NQ05i4T1hqrurprbWeSc+R4bHSmCEXSECkoSgoa3s+t3iAg6VVuYH2mIKm7cUu8uG9fqVqsLEts9Mz` +
		`1pdGO2MATKgICMQQOw1H30jvEtbldiLHpLLLXHBtnI6VF2Smdidy9Eb7CpbC2XXe39N4LuoE5RminsfhBR0FDtZIlTCBruum1fdyvzE7xIh35Fvy0ZAtWEgA` +
		`8KfrnW3fbjdUHBPM2WdiOBoKdhZ3dFzRqpbKy0y1fX0UYVsfpCYRSkCJiM56e3kdQ9O0LwRNHu205gpOE8+6ZhDHZbrWAExKYacPUUUxhcdHB/dxIDsZR8jM` +
		`WvlfRPRCz7uh9buyg6U5ew1AkCgYw6+Tl7uyOSVnuYpjk8BfkaUXtZquCFFFrppMNa3IUjmZ500VrfVSm31/4bApWJgAZafUlQcMy2De7nx7W6ful7bOSn/Y` +
		`3anY2gu6h6I+gOwIGcw3Dw/EThHKZ2s8TKJC9aJC0FPwdFH7NNo/tieS5o2EERbJch0OsIaIDVKnzeT1mZTlBwmHps4KaEN8ISCijnRm+iC5ETsa+vInK2du` +
		`cNgGgE3QlAKFGYQ/pvHHIJIoJO5UVLsTU9qRR9OtOTfkW0UENlEwRaOim17TYEyocAU527l5e2u4fOaHE7bZ1spCBELKcm8Mzp2NVb7FK3ViPnIqoqAFfEoZ` +
		`k8xBMyynQpd383oqYOtaMlTr5nByorhb/3tBb3MkNlZQgJvJLEZbATDYENIaDBKM8wfehtxw9yB30nN1IwiSOB7QSn5gLW/wE5q69zKhvaUNlr6Xcj6C5qE0` +
		`WSAxAw+gmHvozoVS3V09+TMSQ9cg+ChkTFn2VU1kCoX66GJUOgNxGQDoqcFRQ8/8AB7qRR64KCCcolIpZTcye2dDm2pLdQU/MSgAzkU8Ip2ToUxQpzSC/mzk` +
		`9G5iNSuuAZsFpaimupDOD87yloaCRdGop2dLkREHOqC+iHNGv86FsNbgqzMipmoma5BG94Imc5M88iZyFKmJMN485BUdx/I+gicEKpQtDwXQ4fF50i7JKTNC` +
		`wtxZcBTBnb4g3iI0Ya6ovIlgyB3kBAczu3MTVBy8A+7rfESIYO7uODggmaNmQXIue5yKnYzwq8ZxspmKBSjaCLBA0lC0HDhzjlvCJP6/Iw3x4NSw8dXO8Noo` +
		`WhWivxO2x60i5hsx+7CQEGurpXlzl3zanNboetopGCpTOEyFlnqRlwAnbzPuRsQcGEdVY6/AkvVAunRZ40i7oruZ9bkaCIiW+vDyytOLcM4jqG0L7EUFoZSg` +
		`KvJXEZ7MRsI6CmDT9D3bx2dztBwe9/N/H0ocpKLXhKmtv5kYicLSiYw6Tk/0bQJUOWV8CfceosRI0S6RQwUumD9xjAHNKD3dML2v37oQYJSOMtGQLdhYD0a1` +
		`AjQUF6bFzy/f7ulHTfFJT3LG2+HnK+HnJO7cB0131XS77haVct5a2IckbtaWqX3ooCaQ5pLfVKl7gFWV50CMTMeHqZO/qOxW77Pu1u2MA6txz6t4oCXUtlRU` +
		`DkrDk2PqCr575bMX3oORvlBqPwQ4I3uKD/j5Lt4RC0mgRZWFAwTaWZB50APZRO5KygxyecfirShoicUwUNfZd+Mhmzf5N7ZfJQt8Oweu9NqwuefdsQYCyVFY` +
		`FBkPN7i9vdjujZ9DOGeHKWDqYg548ooL4pGOI1egZYSoGAOWYpwIt50meSzc1IeMVLjKvXaP7Jm5739Rr3hxmL3YWPrnCbYkw7DWbCf/wU9f6wZAgkQUCq04` +
		`BbpqlDn2R2urG7NLqpE4e47TZvzE2AVLrmhqDg/8j6YMj5OezCfwAjSfnsnPURKL061j8/01t6hQMAdNL3lb6KdX0hXO3R0Gm65L+OjBHJoJ57c4W76cGl7s` +
		`7XV7pdW+rcIKKIevVZw48SHWPJEOgMASmpvGI/DznL+Ux+NJveGtNHD3ATj2p2GzfXJyXnoHq6hHps3GHk3FktJNsvYC2lQEAkTWLhyVpzSI9GykLS8XbpJR` +
		`jV82+scDf+e6m7/0Oyx2/ZqT/zegygCvlbybYn62AyKe7JTq1uBPT2pQd4Pf80jYAe9gva2t3b8nFJ43ZqdGeOHuRG7DbAH6c3sgTNGsoq6Pl0bOCX2IAuG/` +
		`9Kt46xlAIBqs9SWgSkmCioRhxuSl5PIDsiIWiSNnsMrN2pO57SCgzt1dlt7vGXlrvnPljl/vUBl1lJX+rmOsdbqm+rpiypr2kZVCECPNH1kF4FIS+COueiF2` +
		`4p99FU50YPr3cjGB04cs+Bbk+e7APUl5MUdwL8juL/BXKegb4dncvLgoLFw1fckWbJxeG0waMg5/Dh2b04+HGkCcFUvJPCIl2SISnFuXfO/NXuk7mr3MefrX` +
		`KvfbzazZ63xs1duta1wdn+OJ2jGo7OzXcFCfuVYWEq/K1wu/D4+Hb8OvH1jo7RvqB98WuE9c7Oj+el9XB82F+4HfbHl/G8O1svPD7gGMrc2e9hf0fHhd9CGc` +
		`My7C9cxn8P5YwfEyuT9ENNGGr+aulf54YP6eOGD+3jduTjrhsPbXBbbNrohg9b1/KGvnol6aqY8UsVrAdyfov9+uDrwuCkFBxnmykRSFg/Ka9ao6fHSPpEbv` +
		`Ev0W3GzSz1nXs79f8iEo5yXI63tBJZo/fV6PfUF7MMqg4B37zB21YjbN0Xstbw7ZDCQ14PxhSGH5yOr8j3YMj5NfRePZr0xmipzAikqKcyl6RGsgvKyvJSbu` +
		`liRIorMyk71jK4yBFaz7PmWpYMAY+AmsekeiLu+NtXQnhQa9+ModOPh5TvY9t6bCQEs5jTyk4axVy0lo+JFNj7sKxrDukTEJF04kEsxeCV946KOdiOyQYCIu` +
		`Xy3al0Wt6z9PgiyHka+m2ec/nw7TCnMtZfh/lncieKG4KGAwBgBnIIEga3ZBITu+mqRyC0O98OOZ8mR0R3xLp3Rqr+7ir0Boygu6lignfBUjOeP4AchGiElV` +
		`4Ju+mqlq0h0C0IBHLWTI7Hor9t6LF3QrrlapZpHgFjijwU5V+JkfRgcv87Ik9ar4nC3bAHBEsVj0Ag5yco6dGQ82Ij556rs1iMt+cumpUrocyhWWMJ93wkoj` +
		`bpgLmI2pIhUKkIqOlCsRP1zXsEkecscraJ9wGjp1Igi566XuauEyPpNtbV/W4aIu9Z2Ms7sWQIVBoCGnQlHVVA8K/IMejuovBGWGmFreXy2Gt2D9Vu/LWQdR` +
		`H1DUgrIi8lEDarlgyBXkMg3lNDhZgKMV+sFSNnodDzyQi6BzFHyYU3Ou+Hhe/M+rWI2qWVQltfbsv+GwI9i0DcUfiMS5+NnipuInK2gGDP1kX+atbEkYei+1` +
		`dQePXy1+ujenK8wxUPRSYjixDdsnSuAAACHElEQVS19QUPRktLhkC3IoAeKn/FQkTOas4QH9yD7CNyFjEjrNZZvARQeiOZB90bqHNNFD/fyZ/1Hdh1ATI+Vh` +
		`x51DIYe4jGQLHVsiAgZg6kHDjgdfZdBhnfpyvE9VPblnoHgVA5vXN1u6oMIT9UlvX9gORXyGEIc9P5FIjaN49E+2xhCJSEALoVBpXIG9ZDP9j+e6xfjWgAyn` +
		`KO029ym+0tDiB6O4VK6u1yZPr6GIVeL9cGo2D7ALYnIGOQYUg8yfOR8QTPWpNRc6pVZRykDK+jDnkylp5IpF+FCvIY+9SccRe6w/T93mvOOwvattT7CBRWWu` +
		`+XKKMlEMly674+MBjf5se+7dg3EhmLjEA0hel6KTJGednm8ayHTCY39NCWdGTXq9g/G7kfmYm8gJ7pYe+DgFqwbTokQCoodVSRFVS8bBYF0pXHo1dSb0BaZ9` +
		`8WLA5B1AyiHiCbI/pAQAtiyRCII6CBUV8iXyAfIC8ijyNvhYc/6755jcUaI2ahUZnJCLoy68WXClL2zRhxowrFjQhbJD0UEUn3Q/zxLC1lDwG9demjViJn9Q` +
		`oSOc8p1B30RjYvPck3qbFuqUIRMIKu0IopLFbMsFRn5vUUAmTbHSKA3uS7b5qn3CFEFb3TCLqiq6fjwkVkrboLogOtLjuGK0t7Qxuyll6MlLNU/XavhoAhYA` +
		`gYAoaAIWAIGAKGgCFgCBgChoAhYAhUJAL/B5gF9UJXuHoiAAAAAElFTkSuQmCC`
	defaultConfigBrandingTail = `","terminalTheme":{"fontSize":14,"fontColor":"#eee","lineHeight":1.2,"themeType":"dark","themeName":"AtelierSulphurpool","terminalTailLines":500},"gaEnabled":true}`
)

// defaultConfigBranding 拼出完整的 ConfigBranding 值。
func defaultConfigBrandingValue() string {
	return defaultConfigBrandingHead + defaultConfigBrandingTail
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
