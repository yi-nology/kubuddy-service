package service

// 备份审计 P2 批回归（#117 / #118 / #119）。

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newBackupP2Services 起一套迁移了全部 10 段表的内存库服务集合。
func newBackupP2Services(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:backupp2_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableSystemConfig{}, &db.TableRole{}, &db.TableGroup{},
		&db.TableGroupRole{}, &db.TableUser{}, &db.TableUserGroup{}, &db.TableCluster{},
		&db.TableClusterSyncTask{}, &db.TableHelmChartRepo{}, &db.TableLicense{},
		&db.TableUserKeySecret{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	store := sysconf.New(d)
	return &Services{DB: d, Conf: store, Keys: auth.NewKeyManager(store)}
}

// backupP2Day 返回某个本地日的零点（与 response.FormatTime 同区，保证导出/比较往返一致）。
func backupP2Day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, response.Location)
}

// TestBackupImportUsersRestoresThemeExpiryAndMfa 钉住 #117：
// users 段 update 必须写 terminal_theme / 两个过期时间 /（快照带 mfaSecret 时）MFA
// 三件套并推进 resource_version；同一份快照再次导入（overwrite 越过版本冲突）应判定一致。
func TestBackupImportUsersRestoresThemeExpiryAndMfa(t *testing.T) {
	s := newBackupP2Services(t)
	uname := "alice"
	oldTheme := "light"
	oldExpiry := backupP2Day(2025, 6, 1)
	local := db.TableUser{
		ID: "u-alice", Username: &uname, Source: "dao", Status: UserStatusEnabled,
		FullName: new("Alice"), Email: new("alice@example.com"),
		TerminalTheme: &oldTheme, UserExpiryDate: &oldExpiry,
	}
	if err := s.DB.Create(&local).Error; err != nil {
		t.Fatalf("写入本地用户失败: %v", err)
	}

	theme := "dark"
	userExpiry := response.FormatTime(backupP2Day(2030, 1, 2))
	pwdExpiry := response.FormatTime(backupP2Day(2031, 3, 4))
	mfaSecret := "MFA-SECRET"
	recovery := `["r1","r2"]`
	emergency := `["e1"]`
	snapshot := &snapshotOut{
		Metadata: &snapshotMetadataOut{Sections: []string{backupSectionUsers}},
		Spec: &snapshotSpecOut{Users: []*snapshotUserOut{{
			Source: "dao", Username: &uname,
			FullName: new("Alice"), Email: new("alice@example.com"), Status: new(UserStatusEnabled),
			TerminalTheme: &theme, UserExpiryDate: &userExpiry, PasswordExpiryDate: &pwdExpiry,
			MfaSecret: &mfaSecret, MfaRecoveryCodes: &recovery, MfaEmergencyCodes: &emergency,
		}}},
	}

	res, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("第一次导入失败: %v", err)
	}
	if it := findImportItem(res, backupSectionUsers, uname); it == nil || it.Action != backupActionUpdate {
		t.Fatalf("第一次导入应报 update，实际: %+v", it)
	}

	var row db.TableUser
	if err := s.DB.Where("id = ?", "u-alice").First(&row).Error; err != nil {
		t.Fatalf("读取恢复后的用户失败: %v", err)
	}
	if row.TerminalTheme == nil || *row.TerminalTheme != "dark" {
		t.Errorf("terminal_theme = %v, want dark", row.TerminalTheme)
	}
	wantUserExpiry := backupP2Day(2030, 1, 2)
	if row.UserExpiryDate == nil || row.UserExpiryDate.UnixMilli() != wantUserExpiry.UnixMilli() {
		t.Errorf("user_expiry_date = %v, want %v", row.UserExpiryDate, wantUserExpiry)
	}
	wantPwdExpiry := backupP2Day(2031, 3, 4)
	if row.PasswordExpiryDate == nil || row.PasswordExpiryDate.UnixMilli() != wantPwdExpiry.UnixMilli() {
		t.Errorf("password_expiry_date = %v, want %v", row.PasswordExpiryDate, wantPwdExpiry)
	}
	if row.MFASecret == nil || *row.MFASecret != mfaSecret {
		t.Errorf("mfa_secret = %v, want %q", row.MFASecret, mfaSecret)
	}
	if row.MFARecoveryCodes == nil || *row.MFARecoveryCodes != recovery {
		t.Errorf("mfa_recovery_codes = %v, want %q", row.MFARecoveryCodes, recovery)
	}
	if row.MFAEmergencyCodes == nil || *row.MFAEmergencyCodes != emergency {
		t.Errorf("mfa_emergency_codes = %v, want %q", row.MFAEmergencyCodes, emergency)
	}
	if row.ResourceVer != 1 {
		t.Errorf("resource_version = %d, want 1（update 应推进版本号）", row.ResourceVer)
	}

	// 同一份快照再次导入（overwrite 越过「本地版本更高」的冲突判定）应收敛为 unchanged。
	res2, err := s.applySnapshot(snapshot, "merge", false, true)
	if err != nil {
		t.Fatalf("第二次导入失败: %v", err)
	}
	if it := findImportItem(res2, backupSectionUsers, uname); it == nil || it.Action != backupActionUnchanged {
		t.Fatalf("第二次导入应收敛为 unchanged，实际: %+v", it)
	}
}

// TestBackupImportUsersCreateWritesAllFields 钉住 #117 的 create 分支全量字段落库。
func TestBackupImportUsersCreateWritesAllFields(t *testing.T) {
	s := newBackupP2Services(t)
	uname := "bob"
	theme := "solarized"
	userExpiry := response.FormatTime(backupP2Day(2032, 5, 6))
	pwdExpiry := response.FormatTime(backupP2Day(2033, 7, 8))
	mfaSecret := "BOB-MFA"
	recovery := "[]"
	emergency := "[]"
	snapshot := &snapshotOut{
		Metadata: &snapshotMetadataOut{Sections: []string{backupSectionUsers}},
		Spec: &snapshotSpecOut{Users: []*snapshotUserOut{{
			Source: "dao", Username: &uname, Status: new(UserStatusEnabled),
			TerminalTheme: &theme, UserExpiryDate: &userExpiry, PasswordExpiryDate: &pwdExpiry,
			MfaSecret: &mfaSecret, MfaRecoveryCodes: &recovery, MfaEmergencyCodes: &emergency,
		}}},
	}
	res, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if it := findImportItem(res, backupSectionUsers, uname); it == nil || it.Action != backupActionCreate {
		t.Fatalf("应报 create，实际: %+v", it)
	}
	var row db.TableUser
	if err := s.DB.Where("username = ? AND source = ?", uname, "dao").First(&row).Error; err != nil {
		t.Fatalf("读取新建用户失败: %v", err)
	}
	if row.TerminalTheme == nil || *row.TerminalTheme != theme {
		t.Errorf("terminal_theme = %v, want %q", row.TerminalTheme, theme)
	}
	if row.UserExpiryDate == nil || row.UserExpiryDate.UnixMilli() != backupP2Day(2032, 5, 6).UnixMilli() {
		t.Errorf("user_expiry_date = %v", row.UserExpiryDate)
	}
	if row.PasswordExpiryDate == nil || row.PasswordExpiryDate.UnixMilli() != backupP2Day(2033, 7, 8).UnixMilli() {
		t.Errorf("password_expiry_date = %v", row.PasswordExpiryDate)
	}
	if row.MFASecret == nil || *row.MFASecret != mfaSecret {
		t.Errorf("mfa_secret = %v, want %q", row.MFASecret, mfaSecret)
	}
}

// TestBackupImportUserWriteFailureIsReportedSkipped 钉住 #118：
// users 段写库失败 ⇒ 该条记 skipped（带原因），summary 不计 updated，本地内容不变。
func TestBackupImportUserWriteFailureIsReportedSkipped(t *testing.T) {
	s := newBackupP2Services(t)
	uname := "carol"
	local := db.TableUser{
		ID: "u-carol", Username: &uname, Source: "dao", Status: UserStatusEnabled,
		FullName: new("Carol"), Email: new("carol@old"),
	}
	if err := s.DB.Create(&local).Error; err != nil {
		t.Fatalf("写入本地用户失败: %v", err)
	}
	if err := s.DB.Exec(`CREATE TRIGGER kb_u_user_fail BEFORE UPDATE ON kb_u_user
		BEGIN SELECT RAISE(ABORT, 'boom'); END;`).Error; err != nil {
		t.Fatalf("建失败触发器失败: %v", err)
	}
	snapshot := &snapshotOut{
		Metadata: &snapshotMetadataOut{Sections: []string{backupSectionUsers}},
		Spec: &snapshotSpecOut{Users: []*snapshotUserOut{{
			Source: "dao", Username: &uname, Status: new(UserStatusEnabled),
			FullName: new("Carol"), Email: new("carol@new"),
		}}},
	}
	res, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	it := findImportItem(res, backupSectionUsers, uname)
	if it == nil || it.Action != backupActionSkipped {
		t.Fatalf("写库失败应记 skipped，实际: %+v", it)
	}
	if res.Summary.Updated != 0 {
		t.Errorf("summary.Updated = %d, want 0（写失败不得计成功）", res.Summary.Updated)
	}
	if res.Summary.Skipped != 1 {
		t.Errorf("summary.Skipped = %d, want 1", res.Summary.Skipped)
	}
	var row db.TableUser
	if err := s.DB.Where("id = ?", "u-carol").First(&row).Error; err != nil {
		t.Fatalf("读取用户失败: %v", err)
	}
	if row.Email == nil || *row.Email != "carol@old" {
		t.Errorf("本地 email 应保持 carol@old，实际 %v", row.Email)
	}
}

// TestBackupImportSystemConfigWriteFailureIsReportedSkipped 钉住 #118 的 systemConfigs 段：
// 此前先记 update、写错误整体吞掉且缓存不失效 ⇒ 假成功且无日志。
func TestBackupImportSystemConfigWriteFailureIsReportedSkipped(t *testing.T) {
	s := newBackupP2Services(t)
	insertSystemConfig(t, s, "00000000500", "ConfigLogin",
		`{"enableOidc":false,"oidcClientSecret":"ENC:cipher","webhookSharedSecret":"hook","initPasswordValidDays":3}`)
	if err := s.DB.Exec(`CREATE TRIGGER kb_system_config_fail BEFORE UPDATE ON kb_system_config
		BEGIN SELECT RAISE(ABORT, 'boom'); END;`).Error; err != nil {
		t.Fatalf("建失败触发器失败: %v", err)
	}
	snapshot := &snapshotOut{
		Metadata: &snapshotMetadataOut{Sections: []string{backupSectionSystemCfg}},
		Spec: &snapshotSpecOut{SystemConfigs: []*snapshotSystemConfigOut{{
			UID: "00000000500", Name: "ConfigLogin",
			Data: json.RawMessage(`{"enableOidc":false,"oidcClientSecret":"<excluded>","webhookSharedSecret":"<excluded>","initPasswordValidDays":4}`),
		}}},
	}
	res, err := s.applySnapshot(snapshot, "merge", false, false)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	it := findImportItem(res, backupSectionSystemCfg, "00000000500")
	if it == nil || it.Action != backupActionSkipped {
		t.Fatalf("写库失败应记 skipped，实际: %+v", it)
	}
	if res.Summary.Updated != 0 {
		t.Errorf("summary.Updated = %d, want 0（写失败不得计成功）", res.Summary.Updated)
	}
	val := systemConfigValue(t, s, "00000000500")
	if !strings.Contains(val, `"initPasswordValidDays":3`) {
		t.Errorf("本地系统配置应保持旧值，实际 %s", val)
	}
}

// TestBackupExportSectionReadFailureReturnsError 钉住 #119：
// 7 个 section 的读库失败必须上抛（调用方据此让整个导出 500），不再静默产出缺段快照。
func TestBackupExportSectionReadFailureReturnsError(t *testing.T) {
	dsn := fmt.Sprintf("file:backupempty_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开空内存库失败: %v", err)
	}
	s := &Services{DB: d}
	spec := &snapshotSpecOut{}
	cases := []struct {
		name string
		fn   func() error
	}{
		{"groupRoles", func() error { return s.exportSnapshotGroupRoles(spec, nil, nil) }},
		{"userGroups", func() error { return s.exportSnapshotUserGroups(spec, nil, nil) }},
		{"systemConfigs", func() error { return s.exportSnapshotSystemConfigs(spec) }},
		{"clusters", func() error {
			var warnings []string
			return s.exportSnapshotClusters(spec, false, &warnings)
		}},
		{"helmRepos", func() error { return s.exportSnapshotHelmRepos(spec, false) }},
		{"licenses", func() error { return s.exportSnapshotLicenses(spec) }},
		{"keySecrets", func() error { return s.exportSnapshotKeySecrets(spec, nil) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.fn(); err == nil {
				t.Fatalf("%s 表缺失时读取失败应上抛错误（此前静默吞掉）", tc.name)
			}
		})
	}
}
