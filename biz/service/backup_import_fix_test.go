package service

// 备份导入面的行为固化（对齐原 cn.kuboard.backup.BackupService）：
//
//   · 掩码占位符 "<excluded>" 必须还原成本地真值（不能当密钥落库）
//   · 系统配置有白名单 / 排除集，本地不存在的 uid 一律 skipped（不建行）
//   · 资源版本冲突 ⇒ conflict（跳过写入）；内容一致 ⇒ unchanged
//   · metadata.sections 决定导入哪些段

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newBackupImportServices 起一套内存库上的服务集合。
func newBackupImportServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:backupimport_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableSystemConfig{}, &db.TableRole{}, &db.TableGroup{},
		&db.TableUser{}, &db.TableCluster{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	store := sysconf.New(d)
	return &Services{DB: d, Conf: store, Keys: auth.NewKeyManager(store)}
}

// insertSystemConfig 写入一条系统配置（is_current=true）。
func insertSystemConfig(t *testing.T, s *Services, id, name, value string) {
	t.Helper()
	now := time.Now()
	if err := s.DB.Create(&db.TableSystemConfig{
		ID:            id,
		Name:          name,
		Value:         value,
		IsCurrent:     true,
		TargetType:    "cn.kuboard.systemconfig.config." + name,
		TargetService: "kuboard-server",
		CreateTime:    now,
		UpdateTime:    now,
	}).Error; err != nil {
		t.Fatalf("写入系统配置 %s 失败: %v", id, err)
	}
}

// systemConfigValue 读回一条系统配置的 value。
func systemConfigValue(t *testing.T, s *Services, id string) string {
	t.Helper()
	var row db.TableSystemConfig
	if err := s.DB.Where("id = ?", id).First(&row).Error; err != nil {
		t.Fatalf("读取系统配置 %s 失败: %v", id, err)
	}
	return row.Value
}

// findImportItem 在差异清单里找某个 section+key 的条目。
func findImportItem(result *importResultOut, section, key string) *importDiffItemOut {
	for _, it := range result.Items {
		if it.Section == section && it.Key == key {
			return it
		}
	}
	return nil
}

// backupStrPtr 取字符串指针（快照里可选字段用）。
// TestBackupImportRestoresMaskedFields 钉住掩码占位符还原：
// 快照里的 "<excluded>" 不是密钥，导入时必须换成本地行的真值再落库
// （对齐原 BackupService.restoreMaskedFields）。
func TestBackupImportRestoresMaskedFields(t *testing.T) {
	s := newBackupImportServices(t)
	const localValue = `{"enableOidc":true,"oidcClientSecret":"ENC:local-cipher-text","webhookSharedSecret":"local-webhook-secret","initPasswordValidDays":3,"sessionTimeoutInMinutes":30}`
	insertSystemConfig(t, s, "00000000500", "ConfigLogin", localValue)

	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"systemConfigs"}},
		Spec: &snapshotSpecOut{SystemConfigs: []*snapshotSystemConfigOut{{
			UID:        "00000000500",
			Name:       "ConfigLogin",
			TargetType: "cn.kuboard.systemconfig.config.ConfigLogin",
			Data:       json.RawMessage(`{"enableOidc":true,"oidcClientSecret":"<excluded>","webhookSharedSecret":"<excluded>","initPasswordValidDays":9,"sessionTimeoutInMinutes":30}`),
		}}},
	}

	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	item := findImportItem(result, backupSectionSystemCfg, "00000000500")
	if item == nil {
		t.Fatalf("没有 00000000500 的差异条目: %+v", result.Items)
	}
	if item.Action != backupActionUpdate {
		t.Fatalf("action = %q, want %q", item.Action, backupActionUpdate)
	}
	if result.Summary.Updated != 1 {
		t.Fatalf("summary.Updated = %d, want 1", result.Summary.Updated)
	}

	stored := systemConfigValue(t, s, "00000000500")
	if strings.Contains(stored, "<excluded>") {
		t.Fatalf("掩码占位符被当成真值落库了: %s", stored)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stored), &got); err != nil {
		t.Fatalf("落库内容不是合法 JSON: %v (%s)", err, stored)
	}
	// 本地已加密的 client_secret 必须原样保留（不二次加密、也不用明文覆盖）。
	if got["oidcClientSecret"] != "ENC:local-cipher-text" {
		t.Errorf("oidcClientSecret = %v, want ENC:local-cipher-text", got["oidcClientSecret"])
	}
	if got["webhookSharedSecret"] != "local-webhook-secret" {
		t.Errorf("webhookSharedSecret = %v, want local-webhook-secret", got["webhookSharedSecret"])
	}
	// 非掩码字段按快照覆盖。
	if got["initPasswordValidDays"] != float64(9) {
		t.Errorf("initPasswordValidDays = %v, want 9", got["initPasswordValidDays"])
	}
}

// TestBackupImportSkipsNonImportableSystemConfigs 钉住系统配置的白名单 / 排除集：
// 被排除的密钥类配置、未知 uid、本地不存在的 uid 一律 skipped 且不建行
// （对齐原 applySystemConfigs 的三个 skipped 分支）。
func TestBackupImportSkipsNonImportableSystemConfigs(t *testing.T) {
	s := newBackupImportServices(t)
	insertSystemConfig(t, s, "00000000100", "ConfigAuthToken",
		`{"jwtTokenPrivateKey":"local-priv","jwtTokenPublicKey":"local-pub","authTimeSalt":"local-salt"}`)
	insertSystemConfig(t, s, "00000001100", "ConfigOidc", `{"cipherKey":"local-cipher-key"}`)

	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"systemConfigs"}},
		Spec: &snapshotSpecOut{SystemConfigs: []*snapshotSystemConfigOut{
			{UID: "00000000100", Name: "ConfigAuthToken", Data: json.RawMessage(`{"jwtTokenPrivateKey":"evil"}`)},
			{UID: "00000001100", Name: "ConfigOidc", Data: json.RawMessage(`{"cipherKey":"evil"}`)},
			{UID: "00000009999", Name: "Whatever", Data: json.RawMessage(`{"a":1}`)},
			{UID: "00000001200", Name: "ConfigBackup", Data: json.RawMessage(`{"enabled":true}`)},
		}},
	}

	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	for _, uid := range []string{"00000000100", "00000001100", "00000009999", "00000001200"} {
		item := findImportItem(result, backupSectionSystemCfg, uid)
		if item == nil {
			t.Fatalf("uid %s 没有差异条目", uid)
		}
		if item.Action != backupActionSkipped {
			t.Errorf("uid %s 的 action = %q, want %q", uid, item.Action, backupActionSkipped)
		}
	}
	if result.Summary.Skipped != 4 {
		t.Errorf("summary.Skipped = %d, want 4", result.Summary.Skipped)
	}
	if result.Summary.Created != 0 || result.Summary.Updated != 0 {
		t.Errorf("summary.created/updated = %d/%d, want 0/0", result.Summary.Created, result.Summary.Updated)
	}
	// 密钥类配置不能被快照改写。
	if !strings.Contains(systemConfigValue(t, s, "00000000100"), "local-priv") {
		t.Error("ConfigAuthToken 被快照改写了")
	}
	if !strings.Contains(systemConfigValue(t, s, "00000001100"), "local-cipher-key") {
		t.Error("ConfigOidc 被快照改写了")
	}
	// 本地不存在的白名单 uid 不能被建行（系统配置由平台初始化创建）。
	var count int64
	if err := s.DB.Model(&db.TableSystemConfig{}).Where("id = ?", "00000001200").Count(&count).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if count != 0 {
		t.Errorf("本地不存在的系统配置被建行了（count=%d）", count)
	}
}

// TestBackupImportDetectsRoleVersionConflict 钉住版本冲突：
// 本地资源版本高于快照且未开 overwrite ⇒ conflict（跳过写入）。
func TestBackupImportDetectsRoleVersionConflict(t *testing.T) {
	s := newBackupImportServices(t)
	now := time.Now()
	if err := s.DB.Create(&db.TableRole{
		ID: "role-local", Name: "viewer", Description: "本地描述", ScopeType: "kuboard",
		Rules:      `{"rules":[{"apiGroup":"","resource":"pods","verbs":["get"]}]}`,
		CreateTime: now, UpdateTime: now, ResourceVer: 9,
	}).Error; err != nil {
		t.Fatalf("写入本地角色失败: %v", err)
	}

	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"roles"}},
		Spec: &snapshotSpecOut{Roles: []*snapshotRoleOut{{
			Name:            "viewer",
			Description:     new("快照描述"),
			ScopeType:       new("kuboard"),
			Rules:           []snapshotRuleOut{{APIGroup: "", Resource: "pods", Verbs: []string{"list"}}},
			ResourceVersion: 3,
		}}},
	}

	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	item := findImportItem(result, backupSectionRoles, "viewer")
	if item == nil {
		t.Fatalf("没有 roles/viewer 的差异条目: %+v", result.Items)
	}
	if item.Action != backupActionConflict {
		t.Fatalf("action = %q, want %q", item.Action, backupActionConflict)
	}
	if result.Summary.Conflicts != 1 {
		t.Errorf("summary.Conflicts = %d, want 1", result.Summary.Conflicts)
	}
	// 冲突时不写库。
	var row db.TableRole
	if err := s.DB.Where("name = ?", "viewer").First(&row).Error; err != nil {
		t.Fatalf("读取角色失败: %v", err)
	}
	if row.Description != "本地描述" {
		t.Errorf("冲突时仍写了库: description = %q", row.Description)
	}
	if !strings.Contains(row.Rules, `"get"`) {
		t.Errorf("冲突时仍写了库: rules = %s", row.Rules)
	}
}

// TestBackupImportOverwriteBeatsConflict 钉住 overwrite=true 时冲突不阻塞写入
// （对齐原 isConflict(...) && !ctx.overwrite）。
func TestBackupImportOverwriteBeatsConflict(t *testing.T) {
	s := newBackupImportServices(t)
	now := time.Now()
	if err := s.DB.Create(&db.TableRole{
		ID: "role-local", Name: "viewer", Description: "本地描述", ScopeType: "kuboard",
		Rules:      `{"rules":[{"apiGroup":"","resource":"pods","verbs":["get"]}]}`,
		CreateTime: now, UpdateTime: now, ResourceVer: 9,
	}).Error; err != nil {
		t.Fatalf("写入本地角色失败: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"roles"}},
		Spec: &snapshotSpecOut{Roles: []*snapshotRoleOut{{
			Name:            "viewer",
			Description:     new("快照描述"),
			ScopeType:       new("kuboard"),
			Rules:           []snapshotRuleOut{{APIGroup: "", Resource: "pods", Verbs: []string{"list"}}},
			ResourceVersion: 3,
		}}},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, true)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	item := findImportItem(result, backupSectionRoles, "viewer")
	if item == nil || item.Action != backupActionUpdate {
		t.Fatalf("overwrite=true 时 action = %+v, want update", item)
	}
	if result.Summary.Conflicts != 0 {
		t.Errorf("summary.Conflicts = %d, want 0", result.Summary.Conflicts)
	}
	var row db.TableRole
	if err := s.DB.Where("name = ?", "viewer").First(&row).Error; err != nil {
		t.Fatalf("读取角色失败: %v", err)
	}
	if row.Description != "快照描述" {
		t.Errorf("overwrite=true 时未写入: description = %q", row.Description)
	}
}

// TestBackupImportReportsUnchanged 钉住内容一致 ⇒ unchanged（且不写库）。
func TestBackupImportReportsUnchanged(t *testing.T) {
	s := newBackupImportServices(t)
	now := time.Now()
	if err := s.DB.Create(&db.TableRole{
		ID: "role-local", Name: "viewer", Description: "同一份描述", ScopeType: "kuboard",
		Rules:      `{"rules":[{"apiGroup":"","resource":"pods","verbs":["get"]}]}`,
		CreateTime: now, UpdateTime: now, ResourceVer: 3,
	}).Error; err != nil {
		t.Fatalf("写入本地角色失败: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"roles"}},
		Spec: &snapshotSpecOut{Roles: []*snapshotRoleOut{{
			Name:            "viewer",
			Description:     new("同一份描述"),
			ScopeType:       new("kuboard"),
			Rules:           []snapshotRuleOut{{APIGroup: "", Resource: "pods", Verbs: []string{"get"}}},
			ResourceVersion: 3,
		}}},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	item := findImportItem(result, backupSectionRoles, "viewer")
	if item == nil || item.Action != backupActionUnchanged {
		t.Fatalf("action = %+v, want unchanged", item)
	}
	if result.Summary.Unchanged != 1 {
		t.Errorf("summary.Unchanged = %d, want 1", result.Summary.Unchanged)
	}
	if result.Summary.Updated != 0 {
		t.Errorf("summary.Updated = %d, want 0", result.Summary.Updated)
	}
}

// TestBackupImportDetectsUserVersionConflict 钉住 users 段的版本冲突
// （users 走预判段：conflict 记差异、不写库）。
func TestBackupImportDetectsUserVersionConflict(t *testing.T) {
	s := newBackupImportServices(t)
	now := time.Now()
	uname := "alice"
	if err := s.DB.Create(&db.TableUser{
		ID: "user-local", Username: &uname, Source: "dao", Status: "active",
		CreateTime: now, UpdateTime: now, ResourceVer: 7,
	}).Error; err != nil {
		t.Fatalf("写入本地用户失败: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"users"}},
		Spec: &snapshotSpecOut{Users: []*snapshotUserOut{{
			Source:          "dao",
			Username:        new("alice"),
			FullName:        new("快照姓名"),
			Status:          new("active"),
			ResourceVersion: 2,
		}}},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	item := findImportItem(result, backupSectionUsers, "alice")
	if item == nil || item.Action != backupActionConflict {
		t.Fatalf("action = %+v, want conflict", item)
	}
	if result.Summary.Conflicts != 1 {
		t.Errorf("summary.Conflicts = %d, want 1", result.Summary.Conflicts)
	}
	var row db.TableUser
	if err := s.DB.Where("username = ?", "alice").First(&row).Error; err != nil {
		t.Fatalf("读取用户失败: %v", err)
	}
	if row.FullName != nil {
		t.Errorf("冲突时仍写了库: full_name = %q", *row.FullName)
	}
}

// TestBackupImportHonorsMetadataSections 钉住 metadata.sections 门控：
// 快照只声明了 roles 段 ⇒ groups / users 段不导入（对齐原 ctx.sections）。
func TestBackupImportHonorsMetadataSections(t *testing.T) {
	s := newBackupImportServices(t)
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"roles"}},
		Spec: &snapshotSpecOut{
			Roles: []*snapshotRoleOut{{
				Name: "viewer", ScopeType: new("kuboard"),
				Rules: []snapshotRuleOut{{APIGroup: "", Resource: "pods", Verbs: []string{"get"}}},
			}},
			Groups: []*snapshotGroupOut{{Name: "dev"}},
			Users:  []*snapshotUserOut{{Source: "dao", Username: new("alice")}},
		},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if findImportItem(result, backupSectionRoles, "viewer") == nil {
		t.Error("roles 段没有被导入")
	}
	if findImportItem(result, backupSectionGroups, "dev") != nil {
		t.Error("groups 段不该被导入（sections 只声明了 roles）")
	}
	if findImportItem(result, backupSectionUsers, "alice") != nil {
		t.Error("users 段不该被导入（sections 只声明了 roles）")
	}
	var groups, users int64
	if err := s.DB.Model(&db.TableGroup{}).Count(&groups).Error; err != nil {
		t.Fatalf("统计用户组失败: %v", err)
	}
	if err := s.DB.Model(&db.TableUser{}).Count(&users).Error; err != nil {
		t.Fatalf("统计用户失败: %v", err)
	}
	if groups != 0 || users != 0 {
		t.Errorf("未声明的段落了库: groups=%d users=%d", groups, users)
	}
}

// TestBackupImportWithoutSectionsImportsAll 钉住 metadata.sections 为空 ⇒ 全量导入
// （对齐原 ctx.sections 为空时补 ALL_SECTIONS）。
func TestBackupImportWithoutSectionsImportsAll(t *testing.T) {
	s := newBackupImportServices(t)
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{},
		Spec: &snapshotSpecOut{
			Roles: []*snapshotRoleOut{{
				Name: "viewer", ScopeType: new("kuboard"),
				Rules: []snapshotRuleOut{{APIGroup: "", Resource: "pods", Verbs: []string{"get"}}},
			}},
			Groups: []*snapshotGroupOut{{Name: "dev"}},
		},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if findImportItem(result, backupSectionRoles, "viewer") == nil {
		t.Error("sections 为空时 roles 段应被导入")
	}
	if findImportItem(result, backupSectionGroups, "dev") == nil {
		t.Error("sections 为空时 groups 段应被导入")
	}
}

// TestBackupImportRejectsOutOfRangePasswordDays 钉住导入路径上的密码有效天数校验：
// 越界 ⇒ 整批拒绝（对齐原 SystemConfigService 的 KbAssert），且不落库。
func TestBackupImportRejectsOutOfRangePasswordDays(t *testing.T) {
	s := newBackupImportServices(t)
	insertSystemConfig(t, s, "00000000500", "ConfigLogin",
		`{"enableOidc":false,"initPasswordValidDays":3,"modifyPasswordValidDays":90}`)
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"systemConfigs"}},
		Spec: &snapshotSpecOut{
			SystemConfigs: []*snapshotSystemConfigOut{{
				UID: "00000000500", Name: "ConfigLogin",
				Data: json.RawMessage(`{"enableOidc":false,"initPasswordValidDays":0,"modifyPasswordValidDays":90}`),
			}},
			Roles: []*snapshotRoleOut{{
				Name: "viewer", ScopeType: new("kuboard"),
				Rules: []snapshotRuleOut{{APIGroup: "", Resource: "pods", Verbs: []string{"get"}}},
			}},
		},
	}
	if _, err := s.applySnapshot(snapshot, "merge", false, false); err == nil {
		t.Fatal("越界的初始密码有效天数应被拒绝")
	} else if err.Error() != "初始密码有效天数必须在 1 ~ 36500 之间" {
		t.Fatalf("错误文案 = %q, want %q", err.Error(), "初始密码有效天数必须在 1 ~ 36500 之间")
	}
	// 整批拒绝 ⇒ 任何一段都没落库。
	var roles int64
	if err := s.DB.Model(&db.TableRole{}).Count(&roles).Error; err != nil {
		t.Fatalf("统计角色失败: %v", err)
	}
	if roles != 0 {
		t.Errorf("被拒绝的导入仍落了库: roles=%d", roles)
	}
	if !strings.Contains(systemConfigValue(t, s, "00000000500"), `"initPasswordValidDays":3`) {
		t.Error("被拒绝的导入仍改了系统配置")
	}
}

// TestExportSnapshotMasksSecretFields 钉住导出侧的掩码产出：
// ConfigLogin 的两个密钥字段用 "<excluded>" 占位，密钥类配置整条不进快照
// （对齐原 BackupSecretPolicy 的 MASKED_SYSTEM_CONFIG_FIELDS / EXCLUDED_SYSTEM_CONFIG_UIDS）。
func TestExportSnapshotMasksSecretFields(t *testing.T) {
	s := newBackupImportServices(t)
	insertSystemConfig(t, s, "00000000500", "ConfigLogin",
		"{\"oidcClientSecret\":\"ENC:cipher\",\"webhookSharedSecret\":\"hook\",\"initPasswordValidDays\":3}")
	insertSystemConfig(t, s, "00000000100", "ConfigAuthToken",
		"{\"jwtTokenPrivateKey\":\"priv\",\"authTimeSalt\":\"salt\"}")

	spec := &snapshotSpecOut{}
	_ = s.exportSnapshotSystemConfigs(spec)

	if len(spec.SystemConfigs) != 1 {
		t.Fatalf("导出的系统配置条数 = %d, want 1（密钥类配置应被排除）", len(spec.SystemConfigs))
	}
	item := spec.SystemConfigs[0]
	if item.UID != "00000000500" {
		t.Fatalf("导出的 uid = %s, want 00000000500", item.UID)
	}
	var exported map[string]any
	if err := json.Unmarshal(item.Data, &exported); err != nil {
		t.Fatalf("导出的 data 不是合法 JSON: %v (%s)", err, item.Data)
	}
	if exported["oidcClientSecret"] != "<excluded>" {
		t.Errorf("oidcClientSecret = %v, want <excluded>", exported["oidcClientSecret"])
	}
	if exported["webhookSharedSecret"] != "<excluded>" {
		t.Errorf("webhookSharedSecret = %v, want <excluded>", exported["webhookSharedSecret"])
	}
	if exported["initPasswordValidDays"] != float64(3) {
		t.Errorf("非密钥字段被改动了: %v", exported["initPasswordValidDays"])
	}
	// 原文里不能再出现密钥值（字段名里含 hook 是正常的，只看值）。
	if strings.Contains(string(item.Data), "ENC:cipher") || strings.Contains(string(item.Data), `":hook"`) {
		t.Fatalf("掩码后仍泄露密钥: %s", item.Data)
	}
}

// TestBackupImportSameSnapshotTwiceIsUnchanged 钉住「内容一致 ⇒ unchanged」：
// 同一份快照导入两次，第二次必须是 unchanged（不重复写库）。
func TestBackupImportSameSnapshotTwiceIsUnchanged(t *testing.T) {
	s := newBackupImportServices(t)
	insertSystemConfig(t, s, "00000000500", "ConfigLogin",
		"{\"enableOidc\":false,\"oidcClientSecret\":\"ENC:cipher\",\"webhookSharedSecret\":\"hook\",\"initPasswordValidDays\":3}")

	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"systemConfigs"}},
		Spec: &snapshotSpecOut{SystemConfigs: []*snapshotSystemConfigOut{{
			UID: "00000000500", Name: "ConfigLogin",
			Data: json.RawMessage("{\"enableOidc\":false,\"oidcClientSecret\":\"<excluded>\",\"webhookSharedSecret\":\"<excluded>\",\"initPasswordValidDays\":3}"),
		}}},
	}

	first, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("第一次导入: %v", err)
	}
	if it := findImportItem(first, backupSectionSystemCfg, "00000000500"); it == nil || it.Action != backupActionUnchanged {
		t.Fatalf("第一次导入 action = %+v, want unchanged（快照内容与本地一致）", it)
	}
	second, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("第二次导入: %v", err)
	}
	if it := findImportItem(second, backupSectionSystemCfg, "00000000500"); it == nil || it.Action != backupActionUnchanged {
		t.Fatalf("第二次导入 action = %+v, want unchanged", it)
	}
	if second.Summary.Unchanged != 1 {
		t.Errorf("summary.Unchanged = %d, want 1", second.Summary.Unchanged)
	}
	if second.Summary.Updated != 0 {
		t.Errorf("summary.Updated = %d, want 0", second.Summary.Updated)
	}
}

// TestBackupImportKeepsSectionItemOrder 钉住差异清单的条目顺序：
// 同一段内按快照顺序排列（预判条目与写入段条目混排也不能乱序）。
func TestBackupImportKeepsSectionItemOrder(t *testing.T) {
	s := newBackupImportServices(t)
	now := time.Now()
	alice := "alice"
	bob := "bob"
	if err := s.DB.Create(&db.TableUser{
		ID: "user-alice", Username: &alice, Source: "dao", Status: "active",
		CreateTime: now, UpdateTime: now, ResourceVer: 1,
	}).Error; err != nil {
		t.Fatalf("写入用户 alice 失败: %v", err)
	}
	if err := s.DB.Create(&db.TableUser{
		ID: "user-bob", Username: &bob, Source: "dao", Status: "active",
		CreateTime: now, UpdateTime: now, ResourceVer: 1,
	}).Error; err != nil {
		t.Fatalf("写入用户 bob 失败: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"users"}},
		Spec: &snapshotSpecOut{Users: []*snapshotUserOut{
			// bob 内容一致 ⇒ unchanged（预判条目）
			{Source: "dao", Username: new("bob"), Status: new("active"), ResourceVersion: 1},
			// alice 内容不同 ⇒ update（写入段条目）
			{Source: "dao", Username: new("alice"), FullName: new("新姓名"), Status: new("active"), ResourceVersion: 1},
		}},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	var users []string
	for _, it := range result.Items {
		if it.Section == backupSectionUsers {
			users = append(users, it.Key+":"+it.Action)
		}
	}
	if len(users) != 2 {
		t.Fatalf("users 段的条目数 = %d, want 2 (%v)", len(users), users)
	}
	if users[0] != "bob:unchanged" || users[1] != "alice:update" {
		t.Fatalf("条目顺序/动作不对: %v", users)
	}
}

// TestBackupImportReplaceDeleteIsSectionGated 钉住 replace+overwrite 的「快照外删除」
// 也受 section 门控：快照没声明 roles 段时，本地多出来的角色不能被删
// （对齐原 deleteNotInSnapshot 的 ctx.sections.contains(...) 判定）。
func TestBackupImportReplaceDeleteIsSectionGated(t *testing.T) {
	s := newBackupImportServices(t)
	now := time.Now()
	if err := s.DB.Create(&db.TableRole{
		ID: "role-local", Name: "local-only", Description: "", ScopeType: "kuboard",
		Rules: "{}", CreateTime: now, UpdateTime: now,
	}).Error; err != nil {
		t.Fatalf("写入本地角色失败: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"groups"}},
		Spec:       &snapshotSpecOut{},
	}
	result, err := s.applySnapshot(snapshot, "replace", false, true)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if result.Summary.Deleted != 0 {
		t.Errorf("summary.Deleted = %d, want 0（roles 段未声明 ⇒ 不该删角色）", result.Summary.Deleted)
	}
	var roles int64
	if err := s.DB.Model(&db.TableRole{}).Count(&roles).Error; err != nil {
		t.Fatalf("统计角色失败: %v", err)
	}
	if roles != 1 {
		t.Errorf("未声明段的本地角色被删了: roles=%d", roles)
	}
}

// TestBackupApplyKeySecretsResolvesOwnerAndExpiry 钉住 #116：keySecrets 导入必须
// 按 (username, source) 解析用户归属并写入 kb_user_id/user_source/expiry_date；
// 用户不存在 ⇒ skipped 不建死行；update 分支同样补齐归属与到期日。
func TestBackupApplyKeySecretsResolvesOwnerAndExpiry(t *testing.T) {
	s := newBackupImportServices(t)
	if err := s.DB.AutoMigrate(&db.TableUserKeySecret{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	now := time.Now()
	alice := "alice"
	if err := s.DB.Create(&db.TableUser{
		ID: "user-alice", Username: &alice, Source: "dao", Status: "active",
		CreateTime: now, UpdateTime: now,
	}).Error; err != nil {
		t.Fatalf("写入用户失败: %v", err)
	}
	// 已存在的孤儿行（kb_user_id 为空），update 分支应补齐归属
	if err := s.DB.Create(&db.TableUserKeySecret{
		ID: "key-existing", KBUserID: "", UserSource: "", Secret: "old", Status: "active",
	}).Error; err != nil {
		t.Fatalf("写入已有 key 失败: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: []string{"keySecrets"}},
		Spec: &snapshotSpecOut{KeySecrets: []*snapshotKeySecretOut{
			{ID: "key-new", Username: new("alice"), Source: new("dao"), Secret: "s1",
				Status: new("active"), ExpiryDate: new("2030-01-01")},
			{ID: "key-existing", Username: new("alice"), Source: new("dao"), Secret: "s2",
				Status: new("active"), ExpiryDate: new("2030-01-01")},
			{ID: "key-ghost", Username: new("nobody"), Source: new("dao"), Secret: "s3",
				Status: new("active")},
		}},
	}
	result, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if result.Summary.Skipped != 1 {
		t.Errorf("summary.Skipped = %d, want 1", result.Summary.Skipped)
	}
	for _, id := range []string{"key-new", "key-existing"} {
		var row db.TableUserKeySecret
		if err := s.DB.Where("id = ?", id).First(&row).Error; err != nil {
			t.Fatalf("读取 %s 失败: %v", id, err)
		}
		if row.KBUserID != "user-alice" || row.UserSource != "dao" {
			t.Errorf("%s 归属未写入: kb_user_id=%q user_source=%q", id, row.KBUserID, row.UserSource)
		}
		if row.ExpiryDate == nil || row.ExpiryDate.Format("2006-01-02") != "2030-01-01" {
			t.Errorf("%s expiry_date = %v, want 2030-01-01", id, row.ExpiryDate)
		}
	}
	var ghost int64
	if err := s.DB.Model(&db.TableUserKeySecret{}).Where("id = ?", "key-ghost").Count(&ghost).Error; err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if ghost != 0 {
		t.Errorf("用户不存在的 key 不应建行")
	}
}

// TestBackupImportReplaceDeletesAllNineSections 钉住 #115：replace+overwrite 的
// 快照外删除覆盖 9 段（keySecrets/groupRoles/userGroups/licenses/helmRepos/
// clusters/roles/groups/users），逐段断言行被清空。
func TestBackupImportReplaceDeletesAllNineSections(t *testing.T) {
	s := newBackupImportServices(t)
	if err := s.DB.AutoMigrate(&db.TableUserKeySecret{}, &db.TableGroupRole{},
		&db.TableUserGroup{}, &db.TableLicense{}, &db.TableHelmChartRepo{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	now := time.Now()
	alice := "alice"
	sections := []string{"keySecrets", "groupRoles", "userGroups", "licenses",
		"helmRepos", "clusters", "roles", "groups", "users"}
	if err := s.DB.Create(&db.TableUser{ID: "u1", Username: &alice, Source: "dao", Status: "active",
		CreateTime: now, UpdateTime: now}).Error; err != nil {
		t.Fatalf("user: %v", err)
	}
	if err := s.DB.Create(&db.TableRole{ID: "r1", Name: "role1", Description: "", ScopeType: "kuboard",
		Rules: "{}", CreateTime: now, UpdateTime: now}).Error; err != nil {
		t.Fatalf("role: %v", err)
	}
	if err := s.DB.Create(&db.TableGroup{ID: "g1", Name: "group1", Status: "active",
		CreateTime: now, UpdateTime: now}).Error; err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := s.DB.Create(&db.TableGroupRole{ID: "gr1", KBGroupID: "g1", KBRoleID: "r1"}).Error; err != nil {
		t.Fatalf("groupRole: %v", err)
	}
	if err := s.DB.Create(&db.TableUserGroup{ID: "ug1", KBUserID: "u1", KBUserSource: "dao",
		KBGroupID: "g1", Status: "active"}).Error; err != nil {
		t.Fatalf("userGroup: %v", err)
	}
	if err := s.DB.Create(&db.TableUserKeySecret{ID: "ks1", KBUserID: "u1", UserSource: "dao",
		Secret: "s", Status: "active"}).Error; err != nil {
		t.Fatalf("keySecret: %v", err)
	}
	if err := s.DB.Create(&db.TableLicense{ID: "l1", Name: "lic1", Content: "c"}).Error; err != nil {
		t.Fatalf("license: %v", err)
	}
	if err := s.DB.Create(&db.TableHelmChartRepo{ID: "h1", Name: "helm1", URL: "https://example.invalid",
		Status: "ready"}).Error; err != nil {
		t.Fatalf("helmRepo: %v", err)
	}
	if err := s.DB.Create(&db.TableCluster{ID: "c1", Name: "cluster1", ImportType: "kubeconfig",
		ImportSecretInfo: "x", APIServerURL: "https://example.invalid", CreateTime: now,
		UpdateTime: now}).Error; err != nil {
		t.Fatalf("cluster: %v", err)
	}
	snapshot := &snapshotOut{
		ApiVersion: "kuboard.cn/v1",
		Kind:       "KuboardConfigSnapshot",
		Metadata:   &snapshotMetadataOut{Sections: sections},
		Spec:       &snapshotSpecOut{},
	}
	result, err := s.applySnapshot(snapshot, "replace", false, true)
	if err != nil {
		t.Fatalf("applySnapshot: %v", err)
	}
	if result.Summary.Deleted != 9 {
		t.Errorf("summary.Deleted = %d, want 9", result.Summary.Deleted)
	}
	checks := []struct {
		name  string
		model any
	}{
		{"users", &db.TableUser{}}, {"roles", &db.TableRole{}}, {"groups", &db.TableGroup{}},
		{"groupRoles", &db.TableGroupRole{}}, {"userGroups", &db.TableUserGroup{}},
		{"keySecrets", &db.TableUserKeySecret{}}, {"licenses", &db.TableLicense{}},
		{"helmRepos", &db.TableHelmChartRepo{}}, {"clusters", &db.TableCluster{}},
	}
	for _, c := range checks {
		var n int64
		if err := s.DB.Model(c.model).Count(&n).Error; err != nil {
			t.Fatalf("统计 %s 失败: %v", c.name, err)
		}
		if n != 0 {
			t.Errorf("%s 仍有 %d 行残留", c.name, n)
		}
	}
}
