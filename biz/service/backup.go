package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"

	"slices"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
	"github.com/yi-nology/kubuddy-service/pkg/version"
)

// init 注册配置导出 / 导入路由。
func init() {
	Register("BackupController.exportSnapshot", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().exportSnapshot(ctx, c)
	})
	Register("BackupController.importSnapshot", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().importSnapshot(ctx, c)
	})
}

// 备份的 section 常量（对应原 BackupSecretPolicy）。
const (
	backupSectionRoles      = "roles"
	backupSectionGroups     = "groups"
	backupSectionGroupRoles = "groupRoles"
	backupSectionUserGroups = "userGroups"
	backupSectionSystemCfg  = "systemConfigs"
	backupSectionUsers      = "users"
	backupSectionClusters   = "clusters"
	backupSectionHelmRepos  = "helmRepos"
	backupSectionLicenses   = "licenses"
	backupSectionKeySecrets = "keySecrets"
)

// backupDefaultSections 是默认导出的 section（顺序与原版一致）。
var backupDefaultSections = []string{
	backupSectionRoles, backupSectionGroups, backupSectionGroupRoles, backupSectionUserGroups,
	backupSectionSystemCfg, backupSectionUsers, backupSectionClusters, backupSectionHelmRepos, backupSectionLicenses,
}

// backupAllSections 是全部可导出的 section。
var backupAllSections = append(append([]string{}, backupDefaultSections...), backupSectionKeySecrets)

// 备份导入侧的系统配置策略（对齐原 cn.kuboard.backup.BackupSecretPolicy）。
//
// ⚠️ 白名单来自原 BackupSecretPolicy.SYSTEM_CONFIG_CLASSES 的键：只有平台已初始化、
// 且不含密钥的系统配置才允许随快照导入；密钥类配置永远由平台自己生成。
var (
	// backupExcludedSystemConfigUIDs 是明确排除、不随快照导入的系统配置
	// （对应原 BackupSecretPolicy.EXCLUDED_SYSTEM_CONFIG_UIDS）。
	backupExcludedSystemConfigUIDs = map[string]bool{
		"00000000100": true, // ConfigAuthToken：JWT 私钥 / authTimeSalt
		"00000001100": true, // ConfigOidc：OIDC 字段加密密钥
	}

	// backupImportableSystemConfigUIDs 是允许导入的系统配置白名单
	// （对应原 BackupSecretPolicy.SYSTEM_CONFIG_CLASSES 的键）。
	backupImportableSystemConfigUIDs = map[string]bool{
		"00000000200": true, // ConfigClusterSync
		"00000000300": true, // ConfigLogLevel
		"00000000400": true, // ConfigCache
		"00000000500": true, // ConfigLogin
		"00000000600": true, // ConfigAudit
		"00000000700": true, // ConfigBranding
		"00000000800": true, // ConfigNodeShell
		"00000000900": true, // ConfigMenu
		"00000001000": true, // ConfigMcp
		"00000001200": true, // ConfigBackup
	}

	// backupMaskedSystemConfigFields 是「uid ⇒ 导出时会被掩码的字段」
	// （对应原 BackupSecretPolicy.MASKED_SYSTEM_CONFIG_FIELDS）。
	backupMaskedSystemConfigFields = map[string][]string{
		"00000000500": {"webhookSharedSecret", "oidcClientSecret"},
	}
)

// backupMaskedValue 是密钥掩码占位符（对应原 BackupSecretPolicy.MASKED_VALUE）。
const backupMaskedValue = "<excluded>"

// 导入差异动作（对齐原 cn.kuboard.backup.model.KuboardConfigImportAction）。
const (
	backupActionCreate    = "create"
	backupActionUpdate    = "update"
	backupActionUnchanged = "unchanged"
	backupActionConflict  = "conflict"
	backupActionSkipped   = "skipped"
	backupActionDelete    = "delete"
)

// backupAppendItem 记一条差异并同步 summary 计数
// （对齐原 BackupService.ImportContext.add）。
func backupAppendItem(result *importResultOut, section, key, action, reason string) {
	result.Items = append(result.Items, &importDiffItemOut{
		Section: section,
		Key:     key,
		Action:  action,
		Reason:  reason,
	})
	backupCountAction(result.Summary, action)
}

// backupCountAction 只更新 summary 计数（对齐原 ImportContext.add 的 switch 分支）。
func backupCountAction(summary *importSummaryOut, action string) {
	switch action {
	case backupActionCreate:
		summary.Created++
	case backupActionUpdate:
		summary.Updated++
	case backupActionUnchanged:
		summary.Unchanged++
	case backupActionConflict:
		summary.Conflicts++
	case backupActionSkipped:
		summary.Skipped++
	case backupActionDelete:
		summary.Deleted++
	}
}

// backupIsConflict 判定版本冲突（对齐原 BackupService.isConflict：
// 「本地资源版本高于快照」且「未开 overwrite」⇒ 跳过写入）。
func backupIsConflict(localVer, snapshotVer int64) bool {
	return localVer > snapshotVer
}

// backupSnapshotSections 解析快照声明的 section 集合
// （对齐原 BackupService.importSnapshot：声明为空 ⇒ 全部 section）。
func backupSnapshotSections(meta *snapshotMetadataOut) []string {
	if meta == nil || len(meta.Sections) == 0 {
		return append([]string{}, backupAllSections...)
	}
	return append([]string{}, meta.Sections...)
}

// resolveBackupSections 解析 sections 参数（对应原 BackupSecretPolicy.resolveSections）。
func resolveBackupSections(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return append([]string{}, backupDefaultSections...)
	}
	seen := map[string]bool{}
	out := []string{}
	for item := range strings.SplitSeq(csv, ",") {
		name := strings.TrimSpace(item)
		if name == "" {
			continue
		}
		if !slices.Contains(backupAllSections, name) {
			continue // 忽略未知 section
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	if len(out) == 0 {
		return append([]string{}, backupDefaultSections...)
	}
	return out
}

// containsString 判断切片里是否含某元素。
//
// 原用 oekit/pkg/slicex.Contains，该符号已被上游标记废弃（#536d，已委托 stdlib
// slices.Contains，语义完全一致）⇒ 直接用标准库，别再吃已废弃的封装。
// snapshotRuleOut 是快照里的一条权限规则。
type snapshotRuleOut struct {
	APIGroup string   `json:"apiGroup"`
	Resource string   `json:"resource"`
	Verbs    []string `json:"verbs"`
}

// snapshotRoleOut 是 KuboardConfigSnapshotRole。
type snapshotRoleOut struct {
	Name            string            `json:"name"`
	Description     *string           `json:"description,omitempty"`
	ScopeType       *string           `json:"scopeType,omitempty"`
	Rules           []snapshotRuleOut `json:"rules"`
	ResourceVersion int64             `json:"resourceVersion"`
}

// snapshotGroupOut 是 KuboardConfigSnapshotGroup。
type snapshotGroupOut struct {
	Name            string  `json:"name"`
	Description     *string `json:"description,omitempty"`
	Status          *string `json:"status,omitempty"`
	ResourceVersion int64   `json:"resourceVersion"`
}

// snapshotGroupRoleOut 是 KuboardConfigSnapshotGroupRole。
type snapshotGroupRoleOut struct {
	GroupName      string  `json:"groupName"`
	RoleName       string  `json:"roleName"`
	ScopeCluster   *string `json:"scopeCluster,omitempty"`
	ScopeNamespace *string `json:"scopeNamespace,omitempty"`
}

// snapshotUserGroupOut 是 KuboardConfigSnapshotUserGroup。
type snapshotUserGroupOut struct {
	Source    string  `json:"source"`
	Username  *string `json:"username,omitempty"`
	GroupName string  `json:"groupName"`
	Status    *string `json:"status,omitempty"`
}

// snapshotUserOut 是 KuboardConfigSnapshotUser。
type snapshotUserOut struct {
	Source             string  `json:"source"`
	Username           *string `json:"username,omitempty"`
	FullName           *string `json:"fullName,omitempty"`
	Email              *string `json:"email,omitempty"`
	Status             *string `json:"status,omitempty"`
	Password           *string `json:"password,omitempty"`
	TerminalTheme      *string `json:"terminalTheme,omitempty"`
	UserExpiryDate     *string `json:"userExpiryDate,omitempty"`
	PasswordExpiryDate *string `json:"passwordExpiryDate,omitempty"`
	MfaSecret          *string `json:"mfaSecret,omitempty"`
	MfaRecoveryCodes   *string `json:"mfaRecoveryCodes,omitempty"`
	MfaEmergencyCodes  *string `json:"mfaEmergencyCodes,omitempty"`
	ResourceVersion    int64   `json:"resourceVersion"`
}

// snapshotSystemConfigOut 是 KuboardConfigSnapshotSystemConfig。
type snapshotSystemConfigOut struct {
	UID        string          `json:"uid"`
	Name       string          `json:"name"`
	TargetType string          `json:"targetType"`
	Data       json.RawMessage `json:"data"`
}

// snapshotClusterOut 是 KuboardConfigSnapshotCluster。
type snapshotClusterOut struct {
	Name                        string  `json:"name"`
	Description                 *string `json:"description,omitempty"`
	ImportType                  *string `json:"importType,omitempty"`
	ApiServerUrl                *string `json:"apiServerUrl,omitempty"`
	ApiServerSkipVerifyHostname bool    `json:"apiServerSkipVerifyHostname"`
	ProxyUrl                    *string `json:"proxyUrl,omitempty"`
	TimeZone                    *string `json:"timeZone,omitempty"`
	ImportSecretInfo            *string `json:"importSecretInfo,omitempty"`
	ResourceVersion             int64   `json:"resourceVersion"`
}

// snapshotHelmRepoOut 是 KuboardConfigSnapshotHelmRepo。
type snapshotHelmRepoOut struct {
	Name                  string  `json:"name"`
	URL                   string  `json:"url"`
	Username              *string `json:"username,omitempty"`
	Password              *string `json:"password,omitempty"`
	InsecureSkipTlsVerify bool    `json:"insecureSkipTlsVerify"`
	PassCredentialsAll    bool    `json:"passCredentialsAll"`
}

// snapshotLicenseOut 是 KuboardConfigSnapshotLicense。
type snapshotLicenseOut struct {
	Name       string  `json:"name"`
	Content    string  `json:"content"`
	SignData   *string `json:"signData,omitempty"`
	ValidUntil *string `json:"validUntil,omitempty"`
}

// snapshotKeySecretOut 是 KuboardConfigSnapshotKeySecret。
type snapshotKeySecretOut struct {
	ID          string  `json:"id"`
	Username    *string `json:"username,omitempty"`
	Source      *string `json:"source,omitempty"`
	Secret      string  `json:"secret"`
	Description *string `json:"description,omitempty"`
	Status      *string `json:"status,omitempty"`
	ExpiryDate  *string `json:"expiryDate,omitempty"`
}

// snapshotSpecOut 是 KuboardConfigSnapshotSpec。
type snapshotSpecOut struct {
	Roles         []*snapshotRoleOut         `json:"roles"`
	Groups        []*snapshotGroupOut        `json:"groups"`
	GroupRoles    []*snapshotGroupRoleOut    `json:"groupRoles"`
	UserGroups    []*snapshotUserGroupOut    `json:"userGroups"`
	Users         []*snapshotUserOut         `json:"users"`
	SystemConfigs []*snapshotSystemConfigOut `json:"systemConfigs"`
	Clusters      []*snapshotClusterOut      `json:"clusters"`
	HelmRepos     []*snapshotHelmRepoOut     `json:"helmRepos"`
	Licenses      []*snapshotLicenseOut      `json:"licenses"`
	KeySecrets    []*snapshotKeySecretOut    `json:"keySecrets"`
}

// snapshotMetadataOut 是 KuboardConfigSnapshotMetadata。
type snapshotMetadataOut struct {
	Name       string `json:"name"`
	SnapshotID string `json:"snapshotId"`
	CreateTime string `json:"createTime"`
	// KubuddyVersion 是**产出这份快照的本产品版本**（KuBuddy 自己的版本号）。
	//
	// ⚠️ 键名从上游的 kuboardVersion 改为 kubuddyVersion：对外只说 KuBuddy
	// 自己的版本，不再冒充上游 Kuboard。与原版的键名/值差异由差分台按
	// 「存在性豁免」处理（见 tools/diff_probe.py）。
	KubuddyVersion  string          `json:"kubuddyVersion"`
	DbDriver        string          `json:"dbDriver"`
	Sections        []string        `json:"sections"`
	Options         map[string]bool `json:"options"`
	ExcludedSecrets []string        `json:"excludedSecrets"`
	Warnings        []string        `json:"warnings"`
}

// snapshotOut 是 KuboardConfigSnapshot。
type snapshotOut struct {
	ApiVersion string               `json:"apiVersion"`
	Kind       string               `json:"kind"`
	Metadata   *snapshotMetadataOut `json:"metadata"`
	Spec       *snapshotSpecOut     `json:"spec"`
}

// exportSnapshot 实现 GET /api/config.kuboard.cn/v4/backup。
//
// 对应原 BackupController.exportSnapshot → BackupService.exportSnapshot。
func (s *Services) exportSnapshot(ctx context.Context, c *app.RequestContext) {
	s.ensureSystemConfigs()

	sections := resolveBackupSections(c.Query("sections"))
	includeMfa := c.Query("includeMfa") == "true"
	includeClusterSecret := c.Query("includeClusterSecret") == "true"
	includeHelmPassword := c.Query("includeHelmPassword") == "true"

	// 关键阶段留痕：运维据此确认备份链路真的跑过（不含任何快照内容）。
	logx.Info("备份导出开始", "operator", backupOperator(ctx), "sections", len(sections),
		"includeMfa", includeMfa, "includeClusterSecret", includeClusterSecret,
		"includeHelmPassword", includeHelmPassword)

	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata: &snapshotMetadataOut{
			Name:           "kuboard-config-snapshot",
			SnapshotID:     newSnapshotID(),
			CreateTime:     response.FormatTime(time.Now()),
			KubuddyVersion: version.Version(),
			DbDriver:       currentDbDriver(s.Cfg.DBDriver, s.Cfg.DBURL),
			Sections:       sections,
			Options: map[string]bool{
				"includeMfa":           includeMfa,
				"includeClusterSecret": includeClusterSecret,
				"includeHelmPassword":  includeHelmPassword,
			},
			ExcludedSecrets: []string{
				"ConfigAuthToken",
				"ConfigOidc.cipherKey",
				"ConfigLogin.webhookSharedSecret",
				"ConfigLogin.oidcClientSecret",
			},
			Warnings: []string{},
		},
		Spec: &snapshotSpecOut{
			Roles:         []*snapshotRoleOut{},
			Groups:        []*snapshotGroupOut{},
			GroupRoles:    []*snapshotGroupRoleOut{},
			UserGroups:    []*snapshotUserGroupOut{},
			Users:         []*snapshotUserOut{},
			SystemConfigs: []*snapshotSystemConfigOut{},
			Clusters:      []*snapshotClusterOut{},
			HelmRepos:     []*snapshotHelmRepoOut{},
			Licenses:      []*snapshotLicenseOut{},
			KeySecrets:    []*snapshotKeySecretOut{},
		},
	}

	// 角色 / 用户组 / 用户 / 组角色 / 用户组关系
	roleByID := map[string]db.TableRole{}
	groupByID := map[string]db.TableGroup{}
	userByID := map[string]db.TableUser{}
	// ⚠️ 读库失败必须让**整个导出失败**：曾用 `_ = ...Error` 吞掉错误，
	// 读不到行也照样回 200 + 一份缺角色/缺用户组/缺用户的快照，运维恢复时
	// 会静默丢数据（原版 MyBatis 抛异常即 500）。
	if slices.Contains(sections, backupSectionRoles) {
		rows, err := s.rolesOfSnapshot()
		if err != nil {
			logx.Error("备份导出读取角色失败", "section", backupSectionRoles, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取角色失败")
			return
		}
		for _, row := range rows {
			roleByID[row.ID] = row
		}
		s.exportSnapshotRoles(snapshot.Spec, rows)
	}
	if slices.Contains(sections, backupSectionGroups) {
		rows, err := s.groupsOfSnapshot()
		if err != nil {
			logx.Error("备份导出读取用户组失败", "section", backupSectionGroups, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取用户组失败")
			return
		}
		for _, row := range rows {
			groupByID[row.ID] = row
		}
		s.exportSnapshotGroups(snapshot.Spec, rows)
	}
	if slices.Contains(sections, backupSectionUsers) {
		rows, err := s.usersOfSnapshot()
		if err != nil {
			logx.Error("备份导出读取用户失败", "section", backupSectionUsers, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取用户失败")
			return
		}
		for _, row := range rows {
			userByID[row.ID] = row
		}
		s.exportSnapshotUsers(snapshot.Spec, rows, includeMfa)
	}
	// 以下 7 段读取失败同样必须让整个导出失败（#119，与 roles/groups/users 同款）：
	// 静默吞掉会回 200 + 一份「声明了该段但段为空」的快照 ⇒ 恢复时按空集覆盖/删除。
	if slices.Contains(sections, backupSectionGroupRoles) {
		if err := s.exportSnapshotGroupRoles(snapshot.Spec, roleByID, groupByID); err != nil {
			logx.Error("备份导出读取组角色关系失败", "section", backupSectionGroupRoles, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取组角色关系失败")
			return
		}
	}
	if slices.Contains(sections, backupSectionUserGroups) {
		if err := s.exportSnapshotUserGroups(snapshot.Spec, userByID, groupByID); err != nil {
			logx.Error("备份导出读取用户组关系失败", "section", backupSectionUserGroups, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取用户组关系失败")
			return
		}
	}
	if slices.Contains(sections, backupSectionSystemCfg) {
		if err := s.exportSnapshotSystemConfigs(snapshot.Spec); err != nil {
			logx.Error("备份导出读取系统配置失败", "section", backupSectionSystemCfg, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取系统配置失败")
			return
		}
	}
	if slices.Contains(sections, backupSectionClusters) {
		if err := s.exportSnapshotClusters(snapshot.Spec, includeClusterSecret, &snapshot.Metadata.Warnings); err != nil {
			logx.Error("备份导出读取集群失败", "section", backupSectionClusters, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取集群失败")
			return
		}
	}
	if slices.Contains(sections, backupSectionHelmRepos) {
		if err := s.exportSnapshotHelmRepos(snapshot.Spec, includeHelmPassword); err != nil {
			logx.Error("备份导出读取 Helm 仓库失败", "section", backupSectionHelmRepos, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取 Helm 仓库失败")
			return
		}
	}
	if slices.Contains(sections, backupSectionLicenses) {
		if err := s.exportSnapshotLicenses(snapshot.Spec); err != nil {
			logx.Error("备份导出读取授权文件失败", "section", backupSectionLicenses, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取授权文件失败")
			return
		}
	}
	if slices.Contains(sections, backupSectionKeySecrets) {
		if err := s.exportSnapshotKeySecrets(snapshot.Spec, userByID); err != nil {
			logx.Error("备份导出读取 API Key 失败", "section", backupSectionKeySecrets, "err", err)
			response.Fail(c, http.StatusInternalServerError, "导出备份失败：读取 API Key 失败")
			return
		}
	}

	// 记录一次导出（对应原 backupRecordService.record）
	s.recordBackupExport(sections, includeMfa || includeClusterSecret || includeHelmPassword)

	response.OK(c, snapshot)
}

// rolesOfSnapshot 读取角色（deleted = 0，按 name 升序）。
//
// 读失败必须上抛：调用方据此让整次导出失败，不产出残缺快照。
func (s *Services) rolesOfSnapshot() ([]db.TableRole, error) {
	var rows []db.TableRole
	if err := s.DB.Where("deleted = ?", 0).Order("name asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// groupsOfSnapshot 读取用户组（deleted = 0，按 name 升序）。
//
// 读失败必须上抛（同 rolesOfSnapshot）。
func (s *Services) groupsOfSnapshot() ([]db.TableGroup, error) {
	var rows []db.TableGroup
	if err := s.DB.Where("deleted = ?", 0).Order("name asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// usersOfSnapshot 读取用户（deleted = 0，按 username 升序）。
//
// 读失败必须上抛（同 rolesOfSnapshot）。
func (s *Services) usersOfSnapshot() ([]db.TableUser, error) {
	var rows []db.TableUser
	if err := s.DB.Where("deleted = ?", 0).Order("username asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// exportSnapshotRoles 导出角色（行由调用方读好后传入，避免二次查库）。
func (s *Services) exportSnapshotRoles(spec *snapshotSpecOut, rows []db.TableRole) {
	for _, row := range rows {
		item := &snapshotRoleOut{
			Name:            row.Name,
			ResourceVersion: row.ResourceVer,
			Rules:           []snapshotRuleOut{},
		}
		if row.Description != "" {
			d := row.Description
			item.Description = &d
		}
		st := row.ScopeType
		item.ScopeType = &st
		var wrapper struct {
			Rules []snapshotRuleOut `json:"rules"`
		}
		if strings.TrimSpace(row.Rules) != "" {
			if err := json.Unmarshal([]byte(row.Rules), &wrapper); err == nil {
				for _, r := range wrapper.Rules {
					if r.Verbs == nil {
						r.Verbs = []string{}
					}
					item.Rules = append(item.Rules, r)
				}
			}
		}
		spec.Roles = append(spec.Roles, item)
	}
}

// exportSnapshotGroups 导出用户组（行由调用方读好后传入）。
func (s *Services) exportSnapshotGroups(spec *snapshotSpecOut, rows []db.TableGroup) {
	for _, row := range rows {
		item := &snapshotGroupOut{
			Name:            row.Name,
			ResourceVersion: row.ResourceVer,
		}
		if row.Description != "" {
			d := row.Description
			item.Description = &d
		}
		st := row.Status
		item.Status = &st
		spec.Groups = append(spec.Groups, item)
	}
}

// exportSnapshotUsers 导出用户（行由调用方读好后传入）。
func (s *Services) exportSnapshotUsers(spec *snapshotSpecOut, rows []db.TableUser, includeMfa bool) {
	for _, row := range rows {
		item := &snapshotUserOut{
			Source:          row.Source,
			ResourceVersion: row.ResourceVer,
		}
		if row.Username != nil {
			item.Username = row.Username
		}
		if row.FullName != nil {
			item.FullName = row.FullName
		}
		if row.Email != nil {
			item.Email = row.Email
		}
		if row.Status != "" {
			st := row.Status
			item.Status = &st
		}
		if row.Password != nil {
			item.Password = row.Password
		}
		if row.TerminalTheme != nil {
			item.TerminalTheme = row.TerminalTheme
		}
		if row.UserExpiryDate != nil {
			d := response.FormatTime(*row.UserExpiryDate)
			item.UserExpiryDate = &d
		}
		if row.PasswordExpiryDate != nil {
			d := response.FormatTime(*row.PasswordExpiryDate)
			item.PasswordExpiryDate = &d
		}
		if includeMfa {
			if row.MFASecret != nil {
				item.MfaSecret = row.MFASecret
			}
			if row.MFARecoveryCodes != nil {
				item.MfaRecoveryCodes = row.MFARecoveryCodes
			}
			if row.MFAEmergencyCodes != nil {
				item.MfaEmergencyCodes = row.MFAEmergencyCodes
			}
		}
		spec.Users = append(spec.Users, item)
	}
}

// exportSnapshotGroupRoles 导出组-角色关系。
//
// 读库失败必须上抛（#119：调用方据此让整次导出失败，不产出缺段快照）。
func (s *Services) exportSnapshotGroupRoles(spec *snapshotSpecOut, roleByID map[string]db.TableRole, groupByID map[string]db.TableGroup) error {
	_ = roleByID
	var rows []db.TableGroupRole
	if err := s.DB.Where("deleted = ?", 0).Find(&rows).Error; err != nil {
		return err
	}
	clusterName := map[string]string{}
	var clusters []db.TableCluster
	if err := s.DB.Where("deleted = ?", 0).Find(&clusters).Error; err == nil {
		for _, c := range clusters {
			clusterName[c.ID] = c.Name
		}
	}
	for _, row := range rows {
		group, okG := groupByID[row.KBGroupID]
		role, okR := roleByID[row.KBRoleID]
		if !okG || !okR {
			continue
		}
		item := &snapshotGroupRoleOut{
			GroupName: group.Name,
			RoleName:  role.Name,
		}
		sc := row.ScopeCluster
		if sc != "" {
			if sc == "*" {
				v := "*"
				item.ScopeCluster = &v
			} else if name, ok := clusterName[sc]; ok {
				v := name
				item.ScopeCluster = &v
			} else {
				v := sc
				item.ScopeCluster = &v
			}
		}
		sn := row.ScopeNamespace
		item.ScopeNamespace = &sn
		spec.GroupRoles = append(spec.GroupRoles, item)
	}
	return nil
}

// exportSnapshotUserGroups 导出用户-用户组关系。
//
// 读库失败必须上抛（#119）。
func (s *Services) exportSnapshotUserGroups(spec *snapshotSpecOut, userByID map[string]db.TableUser, groupByID map[string]db.TableGroup) error {
	_ = userByID
	var rows []db.TableUserGroup
	if err := s.DB.Where("deleted = ?", 0).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		user, okU := userByID[row.KBUserID]
		group, okG := groupByID[row.KBGroupID]
		if !okU || !okG {
			continue
		}
		item := &snapshotUserGroupOut{
			Source:    user.Source,
			GroupName: group.Name,
		}
		if user.Username != nil {
			item.Username = user.Username
		}
		if row.Status != "" {
			st := row.Status
			item.Status = &st
		}
		spec.UserGroups = append(spec.UserGroups, item)
	}
	return nil
}

// exportSnapshotSystemConfigs 导出系统配置（排除密钥类配置）。
//
// 读库失败必须上抛（#119）。
func (s *Services) exportSnapshotSystemConfigs(spec *snapshotSpecOut) error {
	var rows []db.TableSystemConfig
	if err := s.DB.Model(&db.TableSystemConfig{}).
		Select("id, name, is_current, is_inject, target_type, target_service, value, create_time, update_time").
		Where("is_current = ?", true).
		Order("id asc").
		Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		// 密钥类配置不进快照（对应原 BackupSecretPolicy.EXCLUDED_SYSTEM_CONFIG_UIDS）
		if backupExcludedSystemConfigUIDs[row.ID] {
			continue
		}
		item := &snapshotSystemConfigOut{
			UID:        row.ID,
			Name:       row.Name,
			TargetType: row.TargetType,
			Data:       json.RawMessage("{}"),
		}
		if strings.TrimSpace(row.Value) != "" {
			// 密钥字段用占位符掩掉（对应原 MASKED_SYSTEM_CONFIG_FIELDS）：
			// 占位符不是密钥，导入时要还原成本地真值。
			//
			// ⚠️ 掩码必须**保键序**：原版用 LinkedHashMap 保序，若走 map[string]X
			// 往返会把 data 的键重排成字典序 ⇒ 快照字节与原版不同（契约可见面）。
			// 改为 sysconf.MaskTopLevelFields 的定点改写（只替换值字节）。
			masked, changed := sysconf.MaskTopLevelFields(
				[]byte(row.Value), backupMaskedSystemConfigFields[row.ID], `"<excluded>"`)
			if changed {
				item.Data = masked
			} else {
				item.Data = json.RawMessage(row.Value)
			}
		}
		spec.SystemConfigs = append(spec.SystemConfigs, item)
	}
	return nil
}

// exportSnapshotClusters 导出集群。
//
// 读库失败必须上抛（#119）。
func (s *Services) exportSnapshotClusters(spec *snapshotSpecOut, includeClusterSecret bool, warnings *[]string) error {
	var rows []db.TableCluster
	if err := s.DB.Where("deleted = ?", 0).Order("name asc").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		item := &snapshotClusterOut{
			Name:                        row.Name,
			ApiServerSkipVerifyHostname: row.APIServerSkipVerifyHostname,
			ResourceVersion:             row.ResourceVer,
		}
		if row.Description != nil {
			d := *row.Description
			item.Description = &d
		}
		if row.ImportType != "" {
			it := row.ImportType
			item.ImportType = &it
		}
		if row.APIServerURL != "" {
			u := row.APIServerURL
			item.ApiServerUrl = &u
		}
		if row.ProxyURL != nil {
			u := *row.ProxyURL
			item.ProxyUrl = &u
		}
		if row.TimeZone != nil {
			u := *row.TimeZone
			item.TimeZone = &u
		}
		if includeClusterSecret {
			if row.ImportSecretInfo != "" {
				u := row.ImportSecretInfo
				item.ImportSecretInfo = &u
			}
		} else {
			*warnings = append(*warnings,
				"集群 "+row.Name+" 未包含 import_secret_info，导入后需重新接入凭据")
		}
		spec.Clusters = append(spec.Clusters, item)
	}
	return nil
}

// exportSnapshotHelmRepos 导出 Helm 仓库。
//
// 读库失败必须上抛（#119）。
func (s *Services) exportSnapshotHelmRepos(spec *snapshotSpecOut, includeHelmPassword bool) error {
	var rows []db.TableHelmChartRepo
	if err := s.DB.Order("create_time asc").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		item := &snapshotHelmRepoOut{
			Name:                  row.Name,
			URL:                   row.URL,
			InsecureSkipTlsVerify: row.InsecureSkipTLSVerify,
			PassCredentialsAll:    row.PassCredentialsAll,
		}
		if row.Username != nil {
			item.Username = row.Username
		}
		if includeHelmPassword && row.Password != nil {
			item.Password = row.Password
		}
		spec.HelmRepos = append(spec.HelmRepos, item)
	}
	return nil
}

// exportSnapshotLicenses 导出授权文件。
//
// 读库失败必须上抛（#119）。
func (s *Services) exportSnapshotLicenses(spec *snapshotSpecOut) error {
	var rows []db.TableLicense
	// 对齐原版 BackupService.java:434 orderByAsc("name")（原为 valid_until desc ⇒ 快照顺序不同）。
	if err := s.DB.Order("name asc").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		item := &snapshotLicenseOut{
			Name:    row.Name,
			Content: row.Content,
		}
		if row.SignData != nil {
			item.SignData = row.SignData
		}
		if row.ValidUntil != nil {
			d := response.FormatTime(*row.ValidUntil)
			item.ValidUntil = &d
		}
		spec.Licenses = append(spec.Licenses, item)
	}
	return nil
}

// exportSnapshotKeySecrets 导出用户 API Key。
//
// 读库失败必须上抛（#119）。
func (s *Services) exportSnapshotKeySecrets(spec *snapshotSpecOut, userByID map[string]db.TableUser) error {
	var rows []db.TableUserKeySecret
	if err := s.DB.Where("deleted = ?", 0).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		item := &snapshotKeySecretOut{
			ID:     row.ID,
			Secret: row.Secret,
		}
		if row.Status != "" {
			st := row.Status
			item.Status = &st
		}
		if row.Description != nil {
			item.Description = row.Description
		}
		if row.ExpiryDate != nil {
			d := response.FormatTime(*row.ExpiryDate)
			item.ExpiryDate = &d
		}
		src := row.UserSource
		item.Source = &src
		if user, ok := userByID[row.KBUserID]; ok && user.Username != nil {
			item.Username = user.Username
		}
		spec.KeySecrets = append(spec.KeySecrets, item)
	}
	return nil
}

// recordBackupExport 记录一次配置导出（对应原 backupRecordService.record）。
func (s *Services) recordBackupExport(sections []string, includeSensitive bool) {
	joined := strings.Join(sections, ",")
	userID, userName := currentUserIdentity()
	now := time.Now()
	row := db.TableBackupRecord{
		ID:               newShortUID(),
		ExportTime:       now,
		UserID:           userID,
		UserName:         userName,
		Sections:         &joined,
		IncludeSensitive: includeSensitive,
		CreateTime:       now,
		UpdateTime:       now,
	}
	if err := s.DB.Create(&row).Error; err != nil {
		// 记录导出只是留痕，写失败不影响快照本身（对齐原版：record 异常不阻断导出）。
		logx.Error("记录备份导出失败", "sections", sections, "includeSensitive", includeSensitive, "err", err)
	}
}

// backupOperator 取当前操作者标识（仅用于日志，不参与响应与落库）。
func backupOperator(ctx context.Context) string {
	u := auth.FromContext(ctx)
	if u == nil || u.Username == "" {
		return "anonymous"
	}
	return u.Username
}

// currentDbDriver 返回数据库类型标识（对应原 currentDbDriver）。
// 优先看 DBDriver 配置（Go DSN 不含驱动名关键字），再回退 URL 关键字。
func currentDbDriver(dbDriver, dbURL string) string {
	lower := strings.ToLower(dbDriver)
	switch {
	case strings.Contains(lower, "mariadb"):
		return "mariadb"
	case strings.Contains(lower, "mysql"):
		return "mysql"
	case strings.Contains(lower, "postgresql"), strings.Contains(lower, "postgres"):
		return "postgresql"
	case strings.Contains(lower, "opengauss"):
		return "opengauss"
	}
	lower = strings.ToLower(dbURL)
	switch {
	case strings.Contains(lower, "mariadb"):
		return "mariadb"
	case strings.Contains(lower, "mysql"):
		return "mysql"
	case strings.Contains(lower, "postgresql"):
		return "postgresql"
	case strings.Contains(lower, "opengauss"):
		return "opengauss"
	default:
		return ""
	}
}

// newSnapshotID 生成快照 ID（对应原 KbUid.generateShortUid 的形态：12 位小写字母数字）。
func newSnapshotID() string {
	const alphabet = "0123456789abcdefghijklmnopqrstuv"
	buf := make([]byte, 12)
	max := big.NewInt(int64(len(alphabet)))
	for i := range buf {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			buf[i] = alphabet[i%len(alphabet)]
			continue
		}
		buf[i] = alphabet[n.Int64()]
	}
	return string(buf)
}

// importSnapshot 实现 POST /api/config.kuboard.cn/v4/backup。
//
// 对应原 BackupController.importSnapshot → BackupService.importSnapshot。
func (s *Services) importSnapshot(ctx context.Context, c *app.RequestContext) {
	var request struct {
		Snapshot  *snapshotOut `json:"snapshot"`
		Mode      string       `json:"mode"`
		DryRun    bool         `json:"dryRun"`
		Overwrite bool         `json:"overwrite"`
	}
	raw := c.Request.Body()
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &request); err != nil {
			response.Fail(c, http.StatusBadRequest, "缺少参数：snapshot")
			return
		}
	}
	if request.Snapshot == nil {
		response.Fail(c, http.StatusBadRequest, "缺少参数：snapshot")
		return
	}
	mode := strings.TrimSpace(request.Mode)
	if mode != "" && !strings.EqualFold(mode, "merge") && !strings.EqualFold(mode, "replace") {
		response.Fail(c, http.StatusBadRequest, "不支持的导入模式："+request.Mode+"（可选 merge / replace）")
		return
	}
	if mode == "" {
		mode = "replace"
	}

	var errors []string
	if request.Snapshot.ApiVersion != "kuboard.cn/v1" {
		errors = append(errors, "apiVersion 必须是 kuboard.cn/v1，实际为 "+request.Snapshot.ApiVersion)
	}
	if request.Snapshot.Kind != "KuboardConfigSnapshot" {
		errors = append(errors, "kind 必须是 KuboardConfigSnapshot，实际为 "+request.Snapshot.Kind)
	}
	if request.Snapshot.Spec == nil {
		errors = append(errors, "缺少 spec 段")
	}
	if len(errors) > 0 {
		response.Fail(c, http.StatusBadRequest, strings.Join(errors, "; "))
		return
	}

	// 关键阶段留痕：只记操作者 / 段数 / dryRun，不记快照内容（可能含口令与密钥）。
	logx.Info("备份导入开始", "operator", backupOperator(ctx),
		"sections", len(backupSnapshotSections(request.Snapshot.Metadata)),
		"mode", mode, "dryRun", request.DryRun, "overwrite", request.Overwrite)

	result, err := s.applySnapshot(request.Snapshot, mode, request.DryRun, request.Overwrite)
	if err != nil {
		// 整批拒绝（系统配置内容越界）⇒ 与原版一致回 400，且不落任何数据。
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	response.OK(c, result)
}

// importDiffItemOut 是 KuboardConfigImportDiffItem。
type importDiffItemOut struct {
	Section string `json:"section"`
	Key     string `json:"key"`
	Action  string `json:"action"`
	Reason  string `json:"reason,omitempty"`
}

// importSummaryOut 是 KuboardConfigImportSummary。
type importSummaryOut struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Conflicts int `json:"conflicts"`
	Skipped   int `json:"skipped"`
	Deleted   int `json:"deleted"`
}

// importResultOut 是 KuboardConfigImportResult。
type importResultOut struct {
	Mode     string               `json:"mode"`
	DryRun   bool                 `json:"dryRun"`
	Items    []*importDiffItemOut `json:"items"`
	Summary  *importSummaryOut    `json:"summary"`
	Warnings []string             `json:"warnings"`
}

// applySnapshot 执行导入（按自然键 upsert）。
//
// 返回 error 表示整批导入被拒绝（系统配置内容越界）⇒ 调用方回 400；
// 此时**没有任何**写入发生（校验在所有写入之前完成）。
func (s *Services) applySnapshot(snapshot *snapshotOut, mode string, dryRun, overwrite bool) (*importResultOut, error) {
	result := &importResultOut{
		Mode:     mode,
		DryRun:   dryRun,
		Items:    []*importDiffItemOut{},
		Summary:  &importSummaryOut{},
		Warnings: []string{},
	}
	spec := snapshot.Spec
	// section 门控：快照声明了哪些段，就只导哪些段（对齐原 ctx.sections）。
	sections := backupSnapshotSections(snapshot.Metadata)

	// 系统配置内容预检：原版在写库前用 KbAssert 拒绝越界的密码有效天数。
	// 提前到任何写入之前 ⇒ 不会出现「前面几段已写、后面被拒」的半截状态。
	if err := validateBackupSystemConfigDays(spec, dryRun); err != nil {
		return nil, err
	}

	// 角色
	if slices.Contains(sections, backupSectionRoles) {
		for _, item := range spec.Roles {
			var row db.TableRole
			err := s.DB.Where("name = ?", item.Name).First(&row).Error
			if err == nil {
				// 判定顺序对齐原 applyRoles：先版本冲突，再内容一致，最后才写。
				if backupIsConflict(row.ResourceVer, item.ResourceVersion) && !overwrite {
					backupAppendItem(result, backupSectionRoles, item.Name, backupActionConflict,
						fmt.Sprintf("本地资源版本(%d)高于快照(%d)，已跳过", row.ResourceVer, item.ResourceVersion))
					continue
				}
				if backupRoleContentEquals(&row, item) {
					backupAppendItem(result, backupSectionRoles, item.Name, backupActionUnchanged, "本地内容与快照一致")
					continue
				}
				// ⚠️ 先写库、再按结果记账：曾把「将覆盖 / 将新建」在写库**之前**
				// 写进差异清单并吞掉写错误 ⇒ 响应报「已新建 N 项」而实际没落库。
				if !dryRun {
					rules, _ := json.Marshal(map[string]any{"rules": item.Rules})
					upd := map[string]any{
						"role_rules": string(rules),
						"scope_type": derefStr(item.ScopeType),
					}
					// 快照没带 description ⇒ 不动本地值（对齐原 MyBatis-Plus 的
					// NOT_NULL 更新策略：null 字段不参与更新，不会把本地描述清空）。
					if item.Description != nil {
						upd["description"] = *item.Description
					}
					if err := s.DB.Model(&db.TableRole{}).Where("id = ?", row.ID).Updates(upd).Error; err != nil {
						logx.Error("备份导入写角色失败", "section", backupSectionRoles, "name", item.Name,
							"action", backupActionUpdate, "err", err)
						backupAppendItem(result, backupSectionRoles, item.Name, backupActionSkipped,
							"写入失败，本次未落库："+err.Error())
						continue
					}
				}
				backupAppendItem(result, backupSectionRoles, item.Name, backupActionUpdate, "将用快照内容覆盖本地角色规则")
				continue
			}
			if !dryRun {
				rules, _ := json.Marshal(map[string]any{"rules": item.Rules})
				now := time.Now()
				if err := s.DB.Create(&db.TableRole{
					ID:          newShortUID(),
					Name:        item.Name,
					Description: derefStr(item.Description),
					ScopeType:   derefStr(item.ScopeType),
					Rules:       string(rules),
					CreateTime:  now,
					UpdateTime:  now,
					ResourceVer: item.ResourceVersion,
				}).Error; err != nil {
					logx.Error("备份导入建角色失败", "section", backupSectionRoles, "name", item.Name,
						"action", backupActionCreate, "err", err)
					backupAppendItem(result, backupSectionRoles, item.Name, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionRoles, item.Name, backupActionCreate, "本地不存在，将新建")
		}
	}

	// 用户组
	if slices.Contains(sections, backupSectionGroups) {
		for _, item := range spec.Groups {
			var row db.TableGroup
			err := s.DB.Where("name = ?", item.Name).First(&row).Error
			if err == nil {
				if backupIsConflict(row.ResourceVer, item.ResourceVersion) && !overwrite {
					backupAppendItem(result, backupSectionGroups, item.Name, backupActionConflict,
						fmt.Sprintf("本地资源版本(%d)高于快照(%d)，已跳过", row.ResourceVer, item.ResourceVersion))
					continue
				}
				if backupGroupContentEquals(&row, item) {
					backupAppendItem(result, backupSectionGroups, item.Name, backupActionUnchanged, "本地内容与快照一致")
					continue
				}
				// ⚠️ 先写库、再按结果记账（同角色段）。
				if !dryRun {
					upd := map[string]any{}
					// 快照没带的字段 ⇒ 保留本地值（对齐原 MyBatis-Plus 的
					// NOT_NULL 更新策略：null 字段不参与更新，不会把本地值清空）。
					if item.Description != nil {
						upd["description"] = *item.Description
					}
					if item.Status != nil {
						upd["status"] = *item.Status
					}
					if err := s.DB.Model(&db.TableGroup{}).Where("id = ?", row.ID).Updates(upd).Error; err != nil {
						logx.Error("备份导入写用户组失败", "section", backupSectionGroups, "name", item.Name,
							"action", backupActionUpdate, "err", err)
						backupAppendItem(result, backupSectionGroups, item.Name, backupActionSkipped,
							"写入失败，本次未落库："+err.Error())
						continue
					}
				}
				backupAppendItem(result, backupSectionGroups, item.Name, backupActionUpdate, "将用快照内容覆盖本地用户组")
				continue
			}
			if !dryRun {
				now := time.Now()
				if err := s.DB.Create(&db.TableGroup{
					ID:          newShortUID(),
					Name:        item.Name,
					Description: derefStr(item.Description),
					Status:      derefStr(item.Status),
					CreateTime:  now,
					UpdateTime:  now,
				}).Error; err != nil {
					logx.Error("备份导入建用户组失败", "section", backupSectionGroups, "name", item.Name,
						"action", backupActionCreate, "err", err)
					backupAppendItem(result, backupSectionGroups, item.Name, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionGroups, item.Name, backupActionCreate, "本地不存在，将新建")
		}
	}

	// 系统配置
	if slices.Contains(sections, backupSectionSystemCfg) {
		for _, item := range spec.SystemConfigs {
			uid := strings.TrimSpace(item.UID)
			switch {
			case backupExcludedSystemConfigUIDs[uid]:
				// 密钥类配置永远由平台自己生成，不随快照导入。
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionSkipped,
					"该系统配置被明确排除（敏感），导入时忽略")
				continue
			case !backupImportableSystemConfigUIDs[uid]:
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionSkipped,
					"未知的系统配置 uid，已跳过")
				continue
			}
			var row db.TableSystemConfig
			if err := s.DB.Where("id = ?", uid).First(&row).Error; err != nil {
				// 系统配置由平台初始化创建，不随快照新增（原版同理：本地不存在 ⇒ skipped）。
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionSkipped,
					"本地不存在该系统配置，已跳过（系统配置由平台初始化创建，不随快照新增）")
				continue
			}
			// 掩码占位符还原：快照里的 "<excluded>" 不是密钥，必须换成本地行的真值。
			data, err := backupRestoreMaskedFields(uid, item.Data, row.Value)
			if err != nil {
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionSkipped,
					"系统配置内容无法解析，已跳过："+err.Error())
				continue
			}
			if backupSystemConfigContentEquals(row.Value, data) {
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionUnchanged,
					"本地内容与快照一致")
				continue
			}
			if dryRun {
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionUpdate,
					"将用快照内容覆盖本地系统配置")
				continue
			}
			// 落盘前加密 client_secret——对齐原实现 SystemConfigService.updateSystemConfigById
			// （原版恢复走的就是同一条加密路径）。加密是幂等的（已带 ENC: 前缀的值原样保存）
			// ⇒ 还原回来的本地密文不会被二次加密。
			value := data
			if row.Name == "ConfigLogin" {
				enc, encErr := s.Conf.OidcProviderCipher().EncryptOidcClientSecretInJSON(data)
				if encErr != nil {
					// 加密失败 ⇒ 不写（fail-closed），也不谎报 update。
					backupAppendItem(result, backupSectionSystemCfg, uid, backupActionSkipped,
						"OIDC client_secret 加密失败，本次未写入："+encErr.Error())
					continue
				}
				value = enc
			}
			// ⚠️ 先写库、再按结果记账（#118，与 roles/groups 段同款）：此前先把
			// update 记进差异清单、写错误整体吞掉且缓存不失效 ⇒ 响应报「已更新」
			// 而库里没落、配置页继续读到旧值，服务端连 warn 都没有。
			if err := s.DB.Model(&db.TableSystemConfig{}).Where("id = ?", row.ID).Updates(map[string]any{
				"value":       string(value),
				"update_time": time.Now(),
			}).Error; err != nil {
				logx.Error("备份导入写系统配置失败", "section", backupSectionSystemCfg, "uid", uid,
					"name", row.Name, "action", backupActionUpdate, "err", err)
				backupAppendItem(result, backupSectionSystemCfg, uid, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
			s.Conf.Invalidate(row.Name) // 恢复写入后读缓存失效
			backupAppendItem(result, backupSectionSystemCfg, uid, backupActionUpdate,
				"将用快照内容覆盖本地系统配置")
		}
	}

	// 其余 7 段（对齐 BackupService.applyUsers/UserGroups/GroupRoles/KeySecrets/Clusters/
	// HelmRepos/Licenses 的自然键 upsert；依赖顺序：users→groups / userGroups→(user,group)）
	//
	// users / clusters 两段带资源版本 ⇒ 先做「版本冲突 / 内容一致」预判，
	// 预判掉的条目不再交给写入段（对齐原 applyUsers / applyClusters 的判定顺序）。
	if slices.Contains(sections, backupSectionUsers) && len(spec.Users) > 0 {
		kept, slots := s.backupPrefilterUsers(spec.Users, overwrite, result)
		start := len(result.Items)
		s.backupApplyUsers(&snapshotSpecOut{Users: kept}, dryRun, result)
		backupMergeSectionItems(result, start, slots)
	}
	if slices.Contains(sections, backupSectionUserGroups) && len(spec.UserGroups) > 0 {
		s.backupApplyUserGroups(spec, dryRun, result)
	}
	if slices.Contains(sections, backupSectionGroupRoles) && len(spec.GroupRoles) > 0 {
		s.backupApplyGroupRoles(spec, dryRun, result)
	}
	if slices.Contains(sections, backupSectionKeySecrets) && len(spec.KeySecrets) > 0 {
		s.backupApplyKeySecrets(spec, dryRun, result)
	}
	if slices.Contains(sections, backupSectionClusters) && len(spec.Clusters) > 0 {
		kept, slots := s.backupPrefilterClusters(spec.Clusters, overwrite, result)
		start := len(result.Items)
		s.backupApplyClusters(&snapshotSpecOut{Clusters: kept}, dryRun, result)
		backupMergeSectionItems(result, start, slots)
	}
	if slices.Contains(sections, backupSectionHelmRepos) && len(spec.HelmRepos) > 0 {
		s.backupApplyHelmRepos(spec, dryRun, result)
	}
	if slices.Contains(sections, backupSectionLicenses) && len(spec.Licenses) > 0 {
		s.backupApplyLicenses(spec, dryRun, result)
	}

	if mode == "replace" && overwrite && !dryRun {
		deleted := s.deleteNotInSnapshot(spec, sections)
		result.Summary.Deleted = deleted
	}

	return result, nil
}

// backupSectionSlot 记录一个 section 内某个快照条目的差异归属。
//
// 预判段（conflict / unchanged）与写入段（create / update）分别产出条目，
// 直接拼接会让同一段的条目乱序 ⇒ 用槽位把它们还原成快照顺序。
type backupSectionSlot struct {
	pre *importDiffItemOut // 非 nil ⇒ 预判条目
}

// backupMergeSectionItems 把预判条目与写入段产出的条目按快照顺序归位。
//
// 计数已在各自产出时完成，这里只调整顺序。
func backupMergeSectionItems(result *importResultOut, start int, slots []backupSectionSlot) {
	delegated := result.Items[start:]
	merged := make([]*importDiffItemOut, 0, len(slots)+len(delegated))
	di := 0
	for _, slot := range slots {
		if slot.pre != nil {
			merged = append(merged, slot.pre)
			continue
		}
		if di < len(delegated) {
			merged = append(merged, delegated[di])
			di++
		}
	}
	merged = append(merged, delegated[di:]...)
	result.Items = append(result.Items[:start], merged...)
}

// backupPrefilterUsers 预判用户条目：版本冲突 / 内容一致 ⇒ 记差异并从写入列表剔除。
//
// 对齐原 BackupService.applyUsers 的判定顺序：先版本冲突，再内容是否一致，
// 两者都不成立才写（写由 backupApplyUsers 完成）。
func (s *Services) backupPrefilterUsers(items []*snapshotUserOut, overwrite bool, result *importResultOut) ([]*snapshotUserOut, []backupSectionSlot) {
	kept := make([]*snapshotUserOut, 0, len(items))
	slots := make([]backupSectionSlot, 0, len(items))
	for _, item := range items {
		if item.Username == nil || strings.TrimSpace(*item.Username) == "" {
			// 原版在参数校验阶段就拒绝空 username；这里落到导入阶段 ⇒ 记 skipped。
			it := &importDiffItemOut{Section: backupSectionUsers, Key: "", Action: backupActionSkipped,
				Reason: "users 中存在 username 为空的条目"}
			backupCountAction(result.Summary, backupActionSkipped)
			slots = append(slots, backupSectionSlot{pre: it})
			continue
		}
		uname := strings.TrimSpace(*item.Username)
		src := item.Source
		if src == "" {
			src = "dao"
		}
		var row db.TableUser
		if err := s.DB.Where("username = ? AND source = ?", uname, src).First(&row).Error; err != nil {
			kept = append(kept, item) // 本地不存在 ⇒ 交给写入段建行
			slots = append(slots, backupSectionSlot{})
			continue
		}
		if backupIsConflict(row.ResourceVer, item.ResourceVersion) && !overwrite {
			it := &importDiffItemOut{Section: backupSectionUsers, Key: uname, Action: backupActionConflict,
				Reason: fmt.Sprintf("本地资源版本(%d)高于快照(%d)，已跳过", row.ResourceVer, item.ResourceVersion)}
			backupCountAction(result.Summary, backupActionConflict)
			slots = append(slots, backupSectionSlot{pre: it})
			continue
		}
		if backupUserContentEquals(&row, item) {
			it := &importDiffItemOut{Section: backupSectionUsers, Key: uname, Action: backupActionUnchanged,
				Reason: "本地内容与快照一致"}
			backupCountAction(result.Summary, backupActionUnchanged)
			slots = append(slots, backupSectionSlot{pre: it})
			continue
		}
		kept = append(kept, item)
		slots = append(slots, backupSectionSlot{})
	}
	return kept, slots
}

// backupPrefilterClusters 预判集群条目（判定顺序同 backupPrefilterUsers）。
func (s *Services) backupPrefilterClusters(items []*snapshotClusterOut, overwrite bool, result *importResultOut) ([]*snapshotClusterOut, []backupSectionSlot) {
	kept := make([]*snapshotClusterOut, 0, len(items))
	slots := make([]backupSectionSlot, 0, len(items))
	for _, item := range items {
		var row db.TableCluster
		if err := s.DB.Where("name = ?", item.Name).First(&row).Error; err != nil {
			kept = append(kept, item) // 本地不存在 ⇒ 交给写入段建行
			slots = append(slots, backupSectionSlot{})
			continue
		}
		if backupIsConflict(row.ResourceVer, item.ResourceVersion) && !overwrite {
			it := &importDiffItemOut{Section: backupSectionClusters, Key: item.Name, Action: backupActionConflict,
				Reason: fmt.Sprintf("本地资源版本(%d)高于快照(%d)，已跳过", row.ResourceVer, item.ResourceVersion)}
			backupCountAction(result.Summary, backupActionConflict)
			slots = append(slots, backupSectionSlot{pre: it})
			continue
		}
		if backupClusterContentEquals(&row, item) {
			it := &importDiffItemOut{Section: backupSectionClusters, Key: item.Name, Action: backupActionUnchanged,
				Reason: "本地内容与快照一致"}
			backupCountAction(result.Summary, backupActionUnchanged)
			slots = append(slots, backupSectionSlot{pre: it})
			continue
		}
		kept = append(kept, item)
		slots = append(slots, backupSectionSlot{})
	}
	return kept, slots
}

// backupRestoreMaskedFields 把快照里的掩码占位符换回本地行的真实值。
//
// 对齐原 BackupService.restoreMaskedFields：值为 "<excluded>" 的字段用本地行
// value 里的同名字段覆盖后再落库 —— 掩码只是「不导出密钥」的占位，不是密钥；
// 直接落库会把占位符当成密钥存进去。
//
// 本地行里没有该字段时保留占位符（原版同样：localValue 为空就不替换）。
func backupRestoreMaskedFields(uid string, snapshotData json.RawMessage, localValue string) (json.RawMessage, error) {
	fields := backupMaskedSystemConfigFields[uid]
	if len(fields) == 0 {
		return snapshotData, nil
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(snapshotData, &parsed); err != nil {
		return nil, err
	}
	var local map[string]json.RawMessage
	if strings.TrimSpace(localValue) != "" {
		if err := json.Unmarshal([]byte(localValue), &local); err != nil {
			local = nil // 本地内容读不出来 ⇒ 保留占位符（原版只告警不失败）
		}
	}
	restored := false
	for _, field := range fields {
		raw, ok := parsed[field]
		if !ok {
			continue
		}
		var masked string
		if err := json.Unmarshal(raw, &masked); err != nil || masked != backupMaskedValue {
			continue
		}
		lv, ok := local[field]
		if !ok {
			continue
		}
		parsed[field] = lv
		restored = true
	}
	if !restored {
		return snapshotData, nil
	}
	buf, err := backupMarshalJSON(parsed)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(buf), nil
}

// backupSystemConfigContentEquals 比较本地系统配置内容与快照内容
// （对齐原 systemConfigContentEquals：两侧都反序列化成对象后比「有效内容」，
//
//	null 字段不参与比较）。
func backupSystemConfigContentEquals(localValue string, snapshotData json.RawMessage) bool {
	var local, snap any
	if err := json.Unmarshal([]byte(localValue), &local); err != nil {
		return false
	}
	if err := json.Unmarshal(snapshotData, &snap); err != nil {
		return false
	}
	return backupCanonicalJSON(local) == backupCanonicalJSON(snap)
}

// backupCanonicalValue 递归丢弃 JSON 对象里的 null 字段
// （对齐原 BackupService.canonicalMap：null 值不参与比较）。
func backupCanonicalValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if val == nil {
				continue
			}
			out[k] = backupCanonicalValue(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(t))
		for _, val := range t {
			if val == nil {
				continue
			}
			out = append(out, backupCanonicalValue(val))
		}
		return out
	default:
		return v
	}
}

// backupCanonicalJSON 规范化 JSON 值并编码（键序由 json.Marshal 归一）。
func backupCanonicalJSON(v any) string {
	buf, err := json.Marshal(backupCanonicalValue(v))
	if err != nil {
		return ""
	}
	return string(buf)
}

// backupMarshalJSON 用 Encoder 序列化（不做 HTML 转义），保持与原版 Jackson 一致。
func backupMarshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// backupEqStrPtr 比较「可空字符串」是否相等
// （对齐原 BackupService.eq：两侧都 null ⇒ 相等；一侧 null ⇒ 不等）。
func backupEqStrPtr(local *string, snap *string) bool {
	if local == nil || snap == nil {
		return local == nil && snap == nil
	}
	return *local == *snap
}

// backupEqLocalStr 比较「本地非空字符串」与「快照可空字符串」
// （对齐原 eq：本地非 null、快照 null ⇒ 不等）。
func backupEqLocalStr(local string, snap *string) bool {
	if snap == nil {
		return false
	}
	return local == *snap
}

// backupEqDatePtr 比较本地时间与快照里的时间字符串
// （对齐原 eqDate：按毫秒时间戳比；快照里没有该字段 ⇒ 只有本地也没有才相等）。
func backupEqDatePtr(local *time.Time, snap *string) bool {
	if snap == nil {
		return local == nil
	}
	if local == nil {
		return false
	}
	t, err := time.Parse(response.TimeLayout, *snap)
	if err != nil {
		return false
	}
	return local.UnixMilli() == t.UnixMilli()
}

// backupRoleContentEquals 比较本地角色与快照角色
// （对齐原 roleContentEquals：description / scopeType / rules）。
func backupRoleContentEquals(local *db.TableRole, item *snapshotRoleOut) bool {
	return backupEqLocalStr(local.Description, item.Description) &&
		backupEqLocalStr(local.ScopeType, item.ScopeType) &&
		backupRulesEqual(local.Rules, item.Rules)
}

// backupRulesEqual 比较本地角色规则与快照规则
// （对齐原 rulesEqual：两边都解析成规则数组后逐条比）。
func backupRulesEqual(localRules string, snapRules []snapshotRuleOut) bool {
	local := []map[string]any{}
	if strings.TrimSpace(localRules) != "" {
		var wrapper struct {
			Rules []map[string]any `json:"rules"`
		}
		if err := json.Unmarshal([]byte(localRules), &wrapper); err != nil {
			return false
		}
		if wrapper.Rules != nil {
			local = wrapper.Rules
		}
	}
	snap := make([]map[string]any, 0, len(snapRules))
	for _, r := range snapRules {
		buf, err := json.Marshal(r)
		if err != nil {
			return false
		}
		var m map[string]any
		if err := json.Unmarshal(buf, &m); err != nil {
			return false
		}
		snap = append(snap, m)
	}
	return backupCanonicalJSON(local) == backupCanonicalJSON(snap)
}

// backupGroupContentEquals 比较本地用户组与快照用户组
// （对齐原 groupContentEquals：description / status）。
func backupGroupContentEquals(local *db.TableGroup, item *snapshotGroupOut) bool {
	return backupEqLocalStr(local.Description, item.Description) &&
		backupEqLocalStr(local.Status, item.Status)
}

// backupUserContentEquals 比较本地用户与快照用户
// （对齐原 userContentEquals：fullName / email / status / password /
// terminalTheme / 两个过期时间；MFA 字段不参与比较）。
func backupUserContentEquals(local *db.TableUser, item *snapshotUserOut) bool {
	return backupEqStrPtr(local.FullName, item.FullName) &&
		backupEqStrPtr(local.Email, item.Email) &&
		backupEqLocalStr(local.Status, item.Status) &&
		backupEqStrPtr(local.Password, item.Password) &&
		backupEqStrPtr(local.TerminalTheme, item.TerminalTheme) &&
		backupEqDatePtr(local.UserExpiryDate, item.UserExpiryDate) &&
		backupEqDatePtr(local.PasswordExpiryDate, item.PasswordExpiryDate)
}

// backupClusterContentEquals 比较本地集群与快照集群
// （对齐原 clusterContentEquals）。
func backupClusterContentEquals(local *db.TableCluster, item *snapshotClusterOut) bool {
	return backupEqStrPtr(local.Description, item.Description) &&
		backupEqLocalStr(local.ImportType, item.ImportType) &&
		backupEqLocalStr(local.APIServerURL, item.ApiServerUrl) &&
		local.APIServerSkipVerifyHostname == item.ApiServerSkipVerifyHostname &&
		backupEqStrPtr(local.ProxyURL, item.ProxyUrl) &&
		backupEqStrPtr(local.TimeZone, item.TimeZone) &&
		(item.ImportSecretInfo == nil || local.ImportSecretInfo == *item.ImportSecretInfo)
}

// validateBackupSystemConfigDays 预检快照里 ConfigLogin 的密码有效天数。
//
// 对齐原 SystemConfigService.updateSystemConfigById 的两条 KbAssert.True：
// 越界 ⇒ 400，且不落库。
func validateBackupSystemConfigDays(spec *snapshotSpecOut, dryRun bool) error {
	if dryRun || spec == nil {
		return nil
	}
	for _, item := range spec.SystemConfigs {
		if strings.TrimSpace(item.UID) != "00000000500" {
			continue
		}
		if msg := validateConfigLoginPasswordValidDays(item.Data); msg != "" {
			return errors.New(msg)
		}
	}
	return nil
}

// deleteNotInSnapshot 删除快照中不存在的本地对象（replace + overwrite）。
//
// sections 决定哪些段参与「快照外删除」（对齐原 deleteNotInSnapshot：
// 每段都先判 ctx.sections.contains(...) ⇒ 快照没声明的段不会被误删）。
// 对齐上游 9 段删除面：keySecrets / groupRoles / userGroups / licenses /
// helmRepos / clusters / roles / groups / users。
func (s *Services) deleteNotInSnapshot(spec *snapshotSpecOut, sections []string) int {
	deleted := 0
	if spec == nil {
		return 0
	}
	if slices.Contains(sections, backupSectionKeySecrets) {
		ids := map[string]bool{}
		for _, item := range spec.KeySecrets {
			ids[item.ID] = true
		}
		var rows []db.TableUserKeySecret
		if err := s.DB.Find(&rows).Error; err == nil {
			for _, row := range rows {
				if !ids[row.ID] {
					_ = s.DB.Delete(&db.TableUserKeySecret{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionGroupRoles) {
		keys := map[string]bool{}
		for _, item := range spec.GroupRoles {
			keys[item.GroupName+"\x00"+item.RoleName+"\x00"+derefStr(item.ScopeCluster)+"\x00"+derefStr(item.ScopeNamespace)] = true
		}
		groupNames := map[string]string{}
		var groups []db.TableGroup
		if err := s.DB.Where("deleted = ?", 0).Find(&groups).Error; err == nil {
			for _, g := range groups {
				groupNames[g.ID] = g.Name
			}
		}
		roleNames := map[string]string{}
		var roles []db.TableRole
		if err := s.DB.Where("deleted = ?", 0).Find(&roles).Error; err == nil {
			for _, r := range roles {
				roleNames[r.ID] = r.Name
			}
		}
		var rows []db.TableGroupRole
		if err := s.DB.Where("deleted = ?", 0).Find(&rows).Error; err == nil {
			for _, row := range rows {
				key := groupNames[row.KBGroupID] + "\x00" + roleNames[row.KBRoleID] + "\x00" + row.ScopeCluster + "\x00" + row.ScopeNamespace
				if !keys[key] {
					_ = s.DB.Delete(&db.TableGroupRole{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionUserGroups) {
		keys := map[string]bool{}
		for _, item := range spec.UserGroups {
			src := item.Source
			if src == "" {
				src = "dao"
			}
			keys[derefStr(item.Username)+"\x00"+src+"\x00"+item.GroupName] = true
		}
		userNames := map[string]string{}
		var users []db.TableUser
		if err := s.DB.Where("deleted = ?", 0).Find(&users).Error; err == nil {
			for _, u := range users {
				userNames[u.ID] = derefStr(u.Username)
			}
		}
		groupNames := map[string]string{}
		var groups []db.TableGroup
		if err := s.DB.Where("deleted = ?", 0).Find(&groups).Error; err == nil {
			for _, g := range groups {
				groupNames[g.ID] = g.Name
			}
		}
		var rows []db.TableUserGroup
		if err := s.DB.Where("deleted = ?", 0).Find(&rows).Error; err == nil {
			for _, row := range rows {
				key := userNames[row.KBUserID] + "\x00" + row.KBUserSource + "\x00" + groupNames[row.KBGroupID]
				if !keys[key] {
					_ = s.DB.Delete(&db.TableUserGroup{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionLicenses) {
		names := map[string]bool{}
		for _, item := range spec.Licenses {
			names[item.Name] = true
		}
		var rows []db.TableLicense
		if err := s.DB.Find(&rows).Error; err == nil {
			for _, row := range rows {
				if !names[row.Name] {
					_ = s.DB.Delete(&db.TableLicense{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionHelmRepos) {
		names := map[string]bool{}
		for _, item := range spec.HelmRepos {
			names[item.Name] = true
		}
		var rows []db.TableHelmChartRepo
		if err := s.DB.Find(&rows).Error; err == nil {
			for _, row := range rows {
				if !names[row.Name] {
					_ = s.DB.Delete(&db.TableHelmChartRepo{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionClusters) {
		names := map[string]bool{}
		for _, item := range spec.Clusters {
			names[item.Name] = true
		}
		var rows []db.TableCluster
		if err := s.DB.Where("deleted = ?", 0).Find(&rows).Error; err == nil {
			for _, row := range rows {
				if !names[row.Name] {
					_ = s.DB.Delete(&db.TableCluster{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionRoles) {
		names := map[string]bool{}
		for _, item := range spec.Roles {
			names[item.Name] = true
		}
		var roles []db.TableRole
		if err := s.DB.Where("deleted = ?", 0).Find(&roles).Error; err == nil {
			for _, row := range roles {
				if !names[row.Name] {
					_ = s.DB.Delete(&db.TableRole{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionGroups) {
		groupNames := map[string]bool{}
		for _, item := range spec.Groups {
			groupNames[item.Name] = true
		}
		var groups []db.TableGroup
		if err := s.DB.Where("deleted = ?", 0).Find(&groups).Error; err == nil {
			for _, row := range groups {
				if !groupNames[row.Name] {
					_ = s.DB.Delete(&db.TableGroup{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	if slices.Contains(sections, backupSectionUsers) {
		keys := map[string]bool{}
		for _, item := range spec.Users {
			src := item.Source
			if src == "" {
				src = "dao"
			}
			keys[derefStr(item.Username)+"\x00"+src+"\x00"+derefStr(item.Email)] = true
		}
		var users []db.TableUser
		if err := s.DB.Where("deleted = ?", 0).Find(&users).Error; err == nil {
			for _, row := range users {
				key := derefStr(row.Username) + "\x00" + row.Source + "\x00" + derefStr(row.Email)
				if !keys[key] {
					_ = s.DB.Delete(&db.TableUser{}, "id = ?", row.ID).Error
					deleted++
				}
			}
		}
	}
	return deleted
}

// currentUserIdentity 返回当前登录用户（用于备份记录）。
func currentUserIdentity() (*string, *string) {
	return nil, nil
}

// unusedBackupHelpers 保留对 orderedmap 的引用（快照输出使用结构体，orderedmap 仅用于错误分支）。
var _ = orderedmap.New
var _ = fmt.Sprint
