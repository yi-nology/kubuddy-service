package service

// backup import 的剩余 7 段（clusters/users/helmRepos/licenses/groupRoles/userGroups/keySecrets）。
// 对齐 Java BackupService.applyUsers/applyUserGroups/applyGroupRoles/applyKeySecrets/applyClusters/
// applyHelmRepos/applyLicenses 的自然键 upsert 语义：
//   · 自然键：users 按 (username,source) / userGroups 按 (userID,userSource,groupID) /
//     groupRoles 按 (groupID,roleID,scopeCluster,scopeNamespace) /
//     clusters 按 name / helmRepos 按 name / licenses 按 name / keySecrets 按 id。
//   · 已存在 ⇒ "update" 写可改字段；不存在 ⇒ "create" 建行。
//   · dryRun 只计数不写。
//   · 依赖顺序：users→groups / userGroups→(user,group) / groupRoles→(group,role)。
//
// ⚠️ 记账纪律（#118）：先写库、再按结果记账 —— 写失败 ⇒ skipped + 日志，绝不谎报
// created/updated（与 roles/groups 段同款；此前这 7 段都是「先记账后写库 + 吞写错误」）。

import (
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// backupNullableStr 把可空快照字符串转成 Updates map 的值：nil ⇒ SQL NULL
// （对齐原 MyBatis-Plus 按实体字段写库的语义：快照的 null 过期时间/主题要清空本地列，
// 否则 compare 永远不相等、重复导入永不收敛）。
func backupNullableStr(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

// backupApplyUsers 对齐 applyUsers：按 (username, source) 自然键 upsert。
// 已存在的用户改 profile/status/密码 + terminal_theme + 两个过期时间 +（快照带
// mfaSecret 时）MFA 三件套，并推进 resource_version；password 为 nil / 空时保留原值
// （与 Java「snapshot password null 则不动」一致）。
func (s *Services) backupApplyUsers(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.Users {
		if item.Username == nil || strings.TrimSpace(*item.Username) == "" {
			result.Summary.Skipped++
			continue
		}
		uname := strings.TrimSpace(*item.Username)
		src := item.Source
		if src == "" {
			src = "dao"
		}
		var row db.TableUser
		if err := s.DB.Where("username = ? AND source = ?", uname, src).First(&row).Error; err == nil {
			if !dryRun {
				upd := map[string]any{
					"full_name": derefStr(item.FullName),
					"email":     derefStr(item.Email),
					"status":    derefStr(item.Status),
					// #117：terminal_theme / 两个过期时间此前不写 ⇒ 快照与本地永远判
					// 「不一致」、重复导入永不稳定；终端主题与过期时间要能真正恢复。
					"terminal_theme":       backupNullableStr(item.TerminalTheme),
					"user_expiry_date":     parseBackupTimePtr(item.UserExpiryDate),
					"password_expiry_date": parseBackupTimePtr(item.PasswordExpiryDate),
					// 上游经 MyBatis-Plus @Version 自动 +1；这里同口径推进，否则后续
					// 冲突判定一直用旧版本号。
					"resource_version": row.ResourceVer + 1,
					"update_time":      time.Now(),
				}
				if item.Password != nil && *item.Password != "" {
					upd["password"] = *item.Password
				}
				// MFA 三件套：快照带 mfaSecret 时才写（对齐上游）。
				if item.MfaSecret != nil {
					upd["mfa_secret"] = *item.MfaSecret
					upd["mfa_recovery_codes"] = backupNullableStr(item.MfaRecoveryCodes)
					upd["mfa_emergency_codes"] = backupNullableStr(item.MfaEmergencyCodes)
				}
				if err := s.DB.Model(&db.TableUser{}).Where("id = ?", row.ID).Updates(upd).Error; err != nil {
					logx.Error("备份导入写用户失败", "section", backupSectionUsers, "username", uname,
						"action", backupActionUpdate, "err", err)
					backupAppendItem(result, backupSectionUsers, uname, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionUsers, uname, backupActionUpdate, "将用快照内容覆盖本地用户")
			continue
		}
		if !dryRun {
			now := time.Now()
			if err := s.DB.Create(&db.TableUser{
				ID:                 newShortUID(),
				Username:           &uname,
				Source:             src,
				FullName:           item.FullName,
				Email:              item.Email,
				Password:           item.Password,
				Status:             derefStr(item.Status),
				TerminalTheme:      item.TerminalTheme,
				UserExpiryDate:     parseBackupTimePtr(item.UserExpiryDate),
				PasswordExpiryDate: parseBackupTimePtr(item.PasswordExpiryDate),
				MFASecret:          item.MfaSecret,
				MFARecoveryCodes:   item.MfaRecoveryCodes,
				MFAEmergencyCodes:  item.MfaEmergencyCodes,
				CreateTime:         now,
				UpdateTime:         now,
			}).Error; err != nil {
				logx.Error("备份导入建用户失败", "section", backupSectionUsers, "username", uname,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionUsers, uname, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
		}
		backupAppendItem(result, backupSectionUsers, uname, backupActionCreate, "本地不存在，将新建")
	}
}

// backupApplyUserGroups 对齐 applyUserGroups：按 (userID,userSource,groupID) upsert。
// 前置解析：按 username+source 查用户、按 groupName 查组；任一不存在则跳过。
func (s *Services) backupApplyUserGroups(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.UserGroups {
		if item.Username == nil {
			result.Summary.Skipped++
			continue
		}
		uname := *item.Username
		src := item.Source
		if src == "" {
			src = "dao"
		}
		var user db.TableUser
		if err := s.DB.Where("username = ? AND source = ?", uname, src).First(&user).Error; err != nil {
			result.Summary.Skipped++
			continue
		}
		var group db.TableGroup
		if err := s.DB.Where("name = ?", item.GroupName).First(&group).Error; err != nil {
			result.Summary.Skipped++
			continue
		}
		key := uname + "@" + item.GroupName
		var row db.TableUserGroup
		if err := s.DB.Where("kb_user_id = ? AND kb_user_source = ? AND kb_group_id = ?",
			user.ID, user.Source, group.ID).First(&row).Error; err == nil {
			if !dryRun {
				if err := s.DB.Model(&db.TableUserGroup{}).Where("id = ?", row.ID).Updates(map[string]any{
					"status":      derefStr(item.Status),
					"update_time": time.Now(),
				}).Error; err != nil {
					logx.Error("备份导入写用户组关系失败", "section", backupSectionUserGroups, "key", key,
						"action", backupActionUpdate, "err", err)
					backupAppendItem(result, backupSectionUserGroups, key, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionUserGroups, key, backupActionUpdate, "将用快照内容覆盖本地用户组关系")
			continue
		}
		if !dryRun {
			if err := s.DB.Create(&db.TableUserGroup{
				ID:           newShortUID(),
				KBUserID:     user.ID,
				KBUserSource: user.Source,
				KBGroupID:    group.ID,
				Status:       derefStr(item.Status),
			}).Error; err != nil {
				logx.Error("备份导入建用户组关系失败", "section", backupSectionUserGroups, "key", key,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionUserGroups, key, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
		}
		backupAppendItem(result, backupSectionUserGroups, key, backupActionCreate, "本地不存在，将新建")
	}
}

// backupApplyGroupRoles 对齐 applyGroupRoles：按 (groupID,roleID,scopeCluster,scopeNamespace) upsert。
func (s *Services) backupApplyGroupRoles(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.GroupRoles {
		var group db.TableGroup
		if err := s.DB.Where("name = ?", item.GroupName).First(&group).Error; err != nil {
			result.Summary.Skipped++
			continue
		}
		var role db.TableRole
		if err := s.DB.Where("name = ?", item.RoleName).First(&role).Error; err != nil {
			result.Summary.Skipped++
			continue
		}
		scopeCluster := derefStr(item.ScopeCluster)
		scopeNamespace := derefStr(item.ScopeNamespace)
		key := item.GroupName + "/" + item.RoleName + "/" + scopeCluster + "/" + scopeNamespace
		var row db.TableGroupRole
		if err := s.DB.Where("kb_group_id = ? AND kb_role_id = ? AND scope_cluster = ? AND scope_namespace = ?",
			group.ID, role.ID, scopeCluster, scopeNamespace).First(&row).Error; err == nil {
			// 既有行无可改字段（自然键即全部内容）。
			backupAppendItem(result, backupSectionGroupRoles, key, backupActionUpdate, "本地已存在该组角色关系")
			continue
		}
		if !dryRun {
			if err := s.DB.Create(&db.TableGroupRole{
				ID:             newShortUID(),
				KBGroupID:      group.ID,
				KBRoleID:       role.ID,
				ScopeCluster:   scopeCluster,
				ScopeNamespace: scopeNamespace,
			}).Error; err != nil {
				logx.Error("备份导入建组角色关系失败", "section", backupSectionGroupRoles, "key", key,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionGroupRoles, key, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
		}
		backupAppendItem(result, backupSectionGroupRoles, key, backupActionCreate, "本地不存在，将新建")
	}
}

// backupApplyKeySecrets 对齐 applyKeySecrets：按 id 自然键 upsert。
// 用户归属按 (username, source) 回查 users 段已建好的行；查不到 ⇒ skipped
// （对齐上游「用户 … 不存在，已跳过」）。create/update 都写 kb_user_id /
// user_source / expiry_date，否则恢复出的 API Key 认证链找不到 owner。
func (s *Services) backupApplyKeySecrets(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.KeySecrets {
		if item.Username == nil || strings.TrimSpace(*item.Username) == "" {
			result.Summary.Skipped++
			continue
		}
		uname := strings.TrimSpace(*item.Username)
		src := derefStr(item.Source)
		if src == "" {
			src = "dao"
		}
		var user db.TableUser
		if err := s.DB.Where("username = ? AND source = ?", uname, src).First(&user).Error; err != nil {
			result.Summary.Skipped++
			continue
		}
		var row db.TableUserKeySecret
		if err := s.DB.Where("id = ?", item.ID).First(&row).Error; err == nil {
			if !dryRun {
				if err := s.DB.Model(&db.TableUserKeySecret{}).Where("id = ?", item.ID).Updates(map[string]any{
					"kb_user_id":  user.ID,
					"user_source": user.Source,
					"secret":      item.Secret,
					"description": derefStr(item.Description),
					"status":      derefStr(item.Status),
					"expiry_date": parseBackupTimePtr(item.ExpiryDate),
					"update_time": time.Now(),
				}).Error; err != nil {
					logx.Error("备份导入写 API Key 失败", "section", backupSectionKeySecrets, "id", item.ID,
						"action", backupActionUpdate, "err", err)
					backupAppendItem(result, backupSectionKeySecrets, item.ID, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionKeySecrets, item.ID, backupActionUpdate, "将用快照内容覆盖本地 API Key")
			continue
		}
		if !dryRun {
			desc := item.Description
			if desc == nil {
				empty := ""
				desc = &empty
			}
			if err := s.DB.Create(&db.TableUserKeySecret{
				ID:          item.ID,
				KBUserID:    user.ID,
				UserSource:  user.Source,
				Secret:      item.Secret,
				Description: desc,
				Status:      derefStr(item.Status),
				ExpiryDate:  parseBackupTimePtr(item.ExpiryDate),
			}).Error; err != nil {
				logx.Error("备份导入建 API Key 失败", "section", backupSectionKeySecrets, "id", item.ID,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionKeySecrets, item.ID, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
		}
		backupAppendItem(result, backupSectionKeySecrets, item.ID, backupActionCreate, "本地不存在，将新建")
	}
}

// backupApplyClusters 对齐 applyClusters：按 name 自然键 upsert；并写一条 ApiSyncTaskManger 任务行
// （Java createApiSyncTaskManagerRow 的复刻：集群导入后留一条 manager 行，供调度器发现）。
func (s *Services) backupApplyClusters(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.Clusters {
		var row db.TableCluster
		if err := s.DB.Where("name = ?", item.Name).First(&row).Error; err == nil {
			if !dryRun {
				if err := s.DB.Model(&db.TableCluster{}).Where("id = ?", row.ID).Updates(map[string]any{
					"description":                     derefStr(item.Description),
					"api_server_url":                  derefStr(item.ApiServerUrl),
					"api_server_skip_verify_hostname": item.ApiServerSkipVerifyHostname,
					"time_zone":                       item.TimeZone,
					"import_secret_info":              derefStr(item.ImportSecretInfo),
					"update_time":                     time.Now(),
				}).Error; err != nil {
					logx.Error("备份导入写集群失败", "section", backupSectionClusters, "name", item.Name,
						"action", backupActionUpdate, "err", err)
					backupAppendItem(result, backupSectionClusters, item.Name, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionClusters, item.Name, backupActionUpdate, "将用快照内容覆盖本地集群")
			continue
		}
		if !dryRun {
			now := time.Now()
			id := newShortUID()
			row := db.TableCluster{
				ID:                          id,
				Name:                        item.Name,
				Description:                 item.Description,
				ImportType:                  derefStr(item.ImportType),
				ImportSecretInfo:            derefStr(item.ImportSecretInfo),
				APIServerURL:                derefStr(item.ApiServerUrl),
				APIServerSkipVerifyHostname: item.ApiServerSkipVerifyHostname,
				TimeZone:                    item.TimeZone,
				CreateTime:                  now,
				UpdateTime:                  now,
			}
			if (item.ImportType == nil || *item.ImportType == "") || item.ApiServerUrl == nil {
				row.ImportStatus = new("importing")
			}
			if err := s.DB.Create(&row).Error; err != nil {
				logx.Error("备份导入建集群失败", "section", backupSectionClusters, "name", item.Name,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionClusters, item.Name, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
			// ApiSyncTaskManger 管理行（对齐 createApiSyncTaskManagerRow）
			s.DB.Create(&db.TableClusterSyncTask{
				ID:                id + "_ApiSyncTaskManger",
				ClusterID:         id,
				FullSyncStatus:    "created",
				FullSyncStartTime: &now,
				FullSyncEndTime:   &now,
			})
		}
		backupAppendItem(result, backupSectionClusters, item.Name, backupActionCreate, "本地不存在，将新建")
	}
}

// backupApplyHelmRepos 对齐 applyHelmRepos：按 name 自然键 upsert。
func (s *Services) backupApplyHelmRepos(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.HelmRepos {
		var row db.TableHelmChartRepo
		if err := s.DB.Where("name = ?", item.Name).First(&row).Error; err == nil {
			if !dryRun {
				if err := s.DB.Model(&db.TableHelmChartRepo{}).Where("id = ?", row.ID).Updates(map[string]any{
					"url":                      item.URL,
					"username":                 derefStr(item.Username),
					"password":                 derefStr(item.Password),
					"insecure_skip_tls_verify": item.InsecureSkipTlsVerify,
					"pass_credentials_all":     item.PassCredentialsAll,
					"update_time":              time.Now(),
				}).Error; err != nil {
					logx.Error("备份导入写 Helm 仓库失败", "section", backupSectionHelmRepos, "name", item.Name,
						"action", backupActionUpdate, "err", err)
					backupAppendItem(result, backupSectionHelmRepos, item.Name, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionHelmRepos, item.Name, backupActionUpdate, "将用快照内容覆盖本地 Helm 仓库")
			continue
		}
		if !dryRun {
			if err := s.DB.Create(&db.TableHelmChartRepo{
				ID:                    newShortUID(),
				Name:                  item.Name,
				URL:                   item.URL,
				Username:              item.Username,
				Password:              item.Password,
				InsecureSkipTLSVerify: item.InsecureSkipTlsVerify,
				PassCredentialsAll:    item.PassCredentialsAll,
			}).Error; err != nil {
				logx.Error("备份导入建 Helm 仓库失败", "section", backupSectionHelmRepos, "name", item.Name,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionHelmRepos, item.Name, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
		}
		backupAppendItem(result, backupSectionHelmRepos, item.Name, backupActionCreate, "本地不存在，将新建")
	}
}

// backupApplyLicenses 对齐 applyLicenses：按 name 自然键 upsert。
func (s *Services) backupApplyLicenses(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.Licenses {
		var row db.TableLicense
		if err := s.DB.Where("name = ?", item.Name).First(&row).Error; err == nil {
			if !dryRun {
				if err := s.DB.Model(&db.TableLicense{}).Where("id = ?", row.ID).Updates(map[string]any{
					"content":     item.Content,
					"sign_data":   derefStr(item.SignData),
					"valid_until": parseBackupTimePtr(item.ValidUntil),
					"update_time": time.Now(),
				}).Error; err != nil {
					logx.Error("备份导入写授权文件失败", "section", backupSectionLicenses, "name", item.Name,
						"action", backupActionUpdate, "err", err)
					backupAppendItem(result, backupSectionLicenses, item.Name, backupActionSkipped,
						"写入失败，本次未落库："+err.Error())
					continue
				}
			}
			backupAppendItem(result, backupSectionLicenses, item.Name, backupActionUpdate, "将用快照内容覆盖本地授权文件")
			continue
		}
		if !dryRun {
			sign := item.SignData
			if sign == nil {
				empty := ""
				sign = &empty
			}
			validUntil := parseBackupTimePtr(item.ValidUntil)
			if validUntil == nil {
				far := time.Date(2038, 1, 1, 0, 0, 0, 0, time.UTC)
				validUntil = &far
			}
			if err := s.DB.Create(&db.TableLicense{
				ID:         newShortUID(),
				Name:       item.Name,
				Content:    item.Content,
				SignData:   sign,
				ValidUntil: validUntil,
			}).Error; err != nil {
				logx.Error("备份导入建授权文件失败", "section", backupSectionLicenses, "name", item.Name,
					"action", backupActionCreate, "err", err)
				backupAppendItem(result, backupSectionLicenses, item.Name, backupActionSkipped,
					"写入失败，本次未落库："+err.Error())
				continue
			}
		}
		backupAppendItem(result, backupSectionLicenses, item.Name, backupActionCreate, "本地不存在，将新建")
	}
}

// parseBackupTimePtr 解析 "yyyy-MM-dd" / RFC3339 字符串为 *time.Time（nil 保留 nil）。
func parseBackupTimePtr(s *string) *time.Time {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSpace(*s)); err == nil {
			return &t
		}
	}
	return nil
}
