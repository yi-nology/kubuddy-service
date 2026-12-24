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

import (
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// backupApplyUsers 对齐 applyUsers：按 (username, source) 自然键 upsert。
// 已存在的用户只改 profile/status/密码（password 为 nil 时保留原值——与 Java
// "snapshot password null 则不动"一致）。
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
		err := s.DB.Where("username = ? AND source = ?", uname, src).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionUsers, Key: uname, Action: "update"})
			result.Summary.Updated++
			if !dryRun {
				upd := map[string]any{
					"full_name":   derefStr(item.FullName),
					"email":       derefStr(item.Email),
					"status":      derefStr(item.Status),
					"update_time": time.Now(),
				}
				if item.Password != nil && *item.Password != "" {
					upd["password"] = *item.Password
				}
				_ = s.DB.Model(&db.TableUser{}).Where("id = ?", row.ID).Updates(upd).Error
			}
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionUsers, Key: uname, Action: "create"})
			result.Summary.Created++
			if !dryRun {
				now := time.Now()
				_ = s.DB.Create(&db.TableUser{
					ID:         newShortUID(),
					Username:   &uname,
					Source:     src,
					FullName:   item.FullName,
					Email:      item.Email,
					Password:   item.Password,
					Status:     derefStr(item.Status),
					CreateTime: now,
					UpdateTime: now,
				}).Error
			}
		}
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
		err := s.DB.Where("kb_user_id = ? AND kb_user_source = ? AND kb_group_id = ?",
			user.ID, user.Source, group.ID).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionUserGroups, Key: key, Action: "update"})
			result.Summary.Updated++
			if !dryRun {
				_ = s.DB.Model(&db.TableUserGroup{}).Where("id = ?", row.ID).Updates(map[string]any{
					"status":      derefStr(item.Status),
					"update_time": time.Now(),
				}).Error
			}
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionUserGroups, Key: key, Action: "create"})
			result.Summary.Created++
			if !dryRun {
				_ = s.DB.Create(&db.TableUserGroup{
					ID:           newShortUID(),
					KBUserID:     user.ID,
					KBUserSource: user.Source,
					KBGroupID:    group.ID,
					Status:       derefStr(item.Status),
				}).Error
			}
		}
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
		err := s.DB.Where("kb_group_id = ? AND kb_role_id = ? AND scope_cluster = ? AND scope_namespace = ?",
			group.ID, role.ID, scopeCluster, scopeNamespace).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionGroupRoles, Key: key, Action: "update"})
			result.Summary.Updated++
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionGroupRoles, Key: key, Action: "create"})
			result.Summary.Created++
			if !dryRun {
				_ = s.DB.Create(&db.TableGroupRole{
					ID:             newShortUID(),
					KBGroupID:      group.ID,
					KBRoleID:       role.ID,
					ScopeCluster:   scopeCluster,
					ScopeNamespace: scopeNamespace,
				}).Error
			}
		}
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
		err := s.DB.Where("id = ?", item.ID).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionKeySecrets, Key: item.ID, Action: "update"})
			result.Summary.Updated++
			if !dryRun {
				_ = s.DB.Model(&db.TableUserKeySecret{}).Where("id = ?", item.ID).Updates(map[string]any{
					"kb_user_id":  user.ID,
					"user_source": user.Source,
					"secret":      item.Secret,
					"description": derefStr(item.Description),
					"status":      derefStr(item.Status),
					"expiry_date": parseBackupTimePtr(item.ExpiryDate),
					"update_time": time.Now(),
				}).Error
			}
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionKeySecrets, Key: item.ID, Action: "create"})
			result.Summary.Created++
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
					logx.Warn("keySecrets 建行失败", "id", item.ID, "err", err)
				}
			}
		}
	}
}

// backupApplyClusters 对齐 applyClusters：按 name 自然键 upsert；并写一条 ApiSyncTaskManger 任务行
// （Java createApiSyncTaskManagerRow 的复刻：集群导入后留一条 manager 行，供调度器发现）。
func (s *Services) backupApplyClusters(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.Clusters {
		var row db.TableCluster
		err := s.DB.Where("name = ?", item.Name).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionClusters, Key: item.Name, Action: "update"})
			result.Summary.Updated++
			if !dryRun {
				_ = s.DB.Model(&db.TableCluster{}).Where("id = ?", row.ID).Updates(map[string]any{
					"description":                     derefStr(item.Description),
					"api_server_url":                  derefStr(item.ApiServerUrl),
					"api_server_skip_verify_hostname": item.ApiServerSkipVerifyHostname,
					"time_zone":                       item.TimeZone,
					"import_secret_info":              derefStr(item.ImportSecretInfo),
					"update_time":                     time.Now(),
				}).Error
			}
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionClusters, Key: item.Name, Action: "create"})
			result.Summary.Created++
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
				if err := s.DB.Create(&row).Error; err == nil {
					// ApiSyncTaskManger 管理行（对齐 createApiSyncTaskManagerRow）
					s.DB.Create(&db.TableClusterSyncTask{
						ID:                id + "_ApiSyncTaskManger",
						ClusterID:         id,
						FullSyncStatus:    "created",
						FullSyncStartTime: &now,
						FullSyncEndTime:   &now,
					})
				}
			}
		}
	}
}

// backupApplyHelmRepos 对齐 applyHelmRepos：按 name 自然键 upsert。
func (s *Services) backupApplyHelmRepos(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.HelmRepos {
		var row db.TableHelmChartRepo
		err := s.DB.Where("name = ?", item.Name).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionHelmRepos, Key: item.Name, Action: "update"})
			result.Summary.Updated++
			if !dryRun {
				_ = s.DB.Model(&db.TableHelmChartRepo{}).Where("id = ?", row.ID).Updates(map[string]any{
					"url":                      item.URL,
					"username":                 derefStr(item.Username),
					"password":                 derefStr(item.Password),
					"insecure_skip_tls_verify": item.InsecureSkipTlsVerify,
					"pass_credentials_all":     item.PassCredentialsAll,
					"update_time":              time.Now(),
				}).Error
			}
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionHelmRepos, Key: item.Name, Action: "create"})
			result.Summary.Created++
			if !dryRun {
				_ = s.DB.Create(&db.TableHelmChartRepo{
					ID:                    newShortUID(),
					Name:                  item.Name,
					URL:                   item.URL,
					Username:              item.Username,
					Password:              item.Password,
					InsecureSkipTLSVerify: item.InsecureSkipTlsVerify,
					PassCredentialsAll:    item.PassCredentialsAll,
				}).Error
			}
		}
	}
}

// backupApplyLicenses 对齐 applyLicenses：按 name 自然键 upsert。
func (s *Services) backupApplyLicenses(spec *snapshotSpecOut, dryRun bool, result *importResultOut) {
	for _, item := range spec.Licenses {
		var row db.TableLicense
		err := s.DB.Where("name = ?", item.Name).First(&row).Error
		switch err {
		case nil:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionLicenses, Key: item.Name, Action: "update"})
			result.Summary.Updated++
			if !dryRun {
				_ = s.DB.Model(&db.TableLicense{}).Where("id = ?", row.ID).Updates(map[string]any{
					"content":     item.Content,
					"sign_data":   derefStr(item.SignData),
					"valid_until": parseBackupTimePtr(item.ValidUntil),
					"update_time": time.Now(),
				}).Error
			}
		default:
			result.Items = append(result.Items, &importDiffItemOut{Section: backupSectionLicenses, Key: item.Name, Action: "create"})
			result.Summary.Created++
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
					logx.Warn("licenses 建行失败", "name", item.Name, "err", err)
				}
			}
		}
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
