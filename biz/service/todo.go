package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册待办与备份提醒相关路由。
func init() {
	Register("LoginController.listTodo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listTodo(ctx, c)
	})
	Register("LoginController.getBackupReminderStatus", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getBackupReminderStatus(ctx, c)
	})
}

// todoOut 是 login-todo-list 的响应元素（对齐原 KuboardTodo 序列化形态：
// actionable 为可空 Boolean ⇒ bindMfa 不输出该字段，configBackup 输出 true）。
type todoOut struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Actionable  *bool  `json:"actionable,omitempty"`
	ActionPath  string `json:"actionPath,omitempty"`
}

// todoI18n 按 Accept-Language 选文案（对齐原 KbMessageUtils：
// LocaleContextHolder 按 Accept-Language，无头 ⇒ JVM 默认 en）。
func todoI18n(c *app.RequestContext, key string) string {
	lang := string(c.Request.Header.Peek("Accept-Language"))
	zh := strings.Contains(lang, "zh")
	switch key {
	case "password_expire_on":
		if zh {
			return "您的密码将在 %s 过期。"
		}
		return "Your password is going to expire on %s."
	case "mfa_bind_required":
		if zh {
			return "请绑定 MFA"
		}
		return "Please bind MFA"
	case "backup_reminder_never":
		if zh {
			return "从未执行过配置备份，建议立即导出一次配置快照。"
		}
		return "You have never exported a configuration backup. Please export a configuration snapshot now."
	case "backup_reminder_days":
		if zh {
			return "距离上次配置备份已 %s 天，建议尽快导出一次配置快照。"
		}
		return "It has been %s days since the last configuration backup. Please export a configuration snapshot soon."
	case "backup_reminder_menu_disabled":
		if zh {
			return "配置备份菜单项已被禁用，可在「系统管理 → 设置 → 菜单项设置」中恢复。"
		}
		return "The Configuration Backup menu item is disabled. You can restore it in System Management > Settings > Menu Settings."
	}
	return key
}

// listTodo 实现 GET /api/login.kuboard.cn/v4/login-todo-list。
//
// 对应原 LoginServiceTodo + BackupReminderService.buildTodo：
//
//	· dao 用户：密码在 8 天内过期（含已过期）⇒ modifyPassword
//	· enableMfa && mfaSecret 为空 ⇒ bindMfa（不看 mfaBindRequired）
//	· 备份提醒：configBackup.enabled + backup list 权限 + 未静音 + 距上次导出 ≥ intervalDays
func (s *Services) listTodo(ctx context.Context, c *app.RequestContext) {
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未认证")
		return
	}
	var user db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&user).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}

	todos := make([]*todoOut, 0)

	if user.Source == "" || user.Source == "dao" {
		// 密码 8 天内过期（对齐 Java passwordExpiryDate.before(now+8d)，含已过期）
		if user.PasswordExpiryDate != nil {
			futer := time.Now().Add(8 * 24 * time.Hour)
			if user.PasswordExpiryDate.Before(futer) {
				todos = append(todos, &todoOut{
					Type:        "modifyPassword",
					Description: fmt.Sprintf(todoI18n(c, "password_expire_on"), user.PasswordExpiryDate.Format("2006-01-02")),
				})
			}
		}

		// 强制绑定 MFA（对齐 Java：enableMfa && mfaSecret==null，不查 mfaBindRequired）
		login := s.Conf.LoadConfigLogin()
		if login.EnableMfa && (user.MFASecret == nil || *user.MFASecret == "") {
			todos = append(todos, &todoOut{Type: "bindMfa", Description: todoI18n(c, "mfa_bind_required")})
		}
	}

	// 备份提醒（对齐原 BackupReminderService.buildTodo）
	if todo := s.backupReminderTodo(c, &user); todo != nil {
		todos = append(todos, todo)
	}

	response.OK(c, todos)
}

// backupReminderTodo 对齐原 BackupReminderService.buildTodo：
//
//	· ConfigBackup.enabled=false ⇒ 无待办
//	· 无 backup list 权限 ⇒ 无待办
//	· mutedUntil 在未来 ⇒ 静音
//	· lastExportTime != null 且距今天数 < intervalDays ⇒ 无待办
//	· 菜单被禁用 ⇒ 描述+actionPath 指向系统设置；否则指向 /config/backup
func (s *Services) backupReminderTodo(c *app.RequestContext, user *db.TableUser) *todoOut {
	backup := s.Conf.LoadBackup()
	if !backup.Enabled {
		return nil
	}
	// 先做便宜的短路判定（静音 / 最近已备份）再查权限规则：
	// 原顺序先 buildAccessRules（5 条 DB 查询）再查最近备份时间；对按时备份的
	// 部署，绝大多数页面加载都会在「最近已备份」处返回 nil ⇒ 省掉 5 条权限查询。
	// 判定均为无副作用的布尔短路，返回结果与原顺序逐步等价。
	if user.BackupReminderMutedUntil != nil && user.BackupReminderMutedUntil.After(time.Now()) {
		return nil
	}
	var last db.TableBackupRecord
	err := s.DB.Select("export_time").Order("export_time DESC").First(&last).Error
	hasRecord := err == nil
	intervalDays := max(backup.ReminderIntervalDays, 1)
	daysSince := -1
	if hasRecord {
		daysSince = int(time.Since(last.ExportTime).Hours() / 24)
		if daysSince < intervalDays {
			return nil
		}
	}
	// hasBackupAuthority：config.kuboard.cn/backup + list（对齐原 hasBackupAuthority）
	rules, err := s.buildAccessRules(user.ID, user.Source)
	if err != nil {
		return nil
	}
	ev := newMenuAuthority(rules)
	if !ev.evaluate("config.kuboard.cn", "backup", "list") {
		return nil
	}

	actionable := true
	todo := &todoOut{
		Type:       "configBackup",
		Actionable: &actionable,
	}
	if s.Conf.LoadConfigMenu().IsResourceDisabled("/config/backup") {
		todo.Description = todoI18n(c, "backup_reminder_menu_disabled")
		todo.ActionPath = "/config/systemconfigs?tab=resourceDisable"
		return todo
	}
	if !hasRecord {
		todo.Description = todoI18n(c, "backup_reminder_never")
	} else {
		todo.Description = fmt.Sprintf(todoI18n(c, "backup_reminder_days"), strconv.Itoa(daysSince))
	}
	todo.ActionPath = "/config/backup"
	return todo
}

// getBackupReminderStatus 实现 GET .../login-backup-reminder/status。
//
// 对应原版：基于 kb_backup_record 的最近导出时间 + ConfigBackup 的提醒阈值。
func (s *Services) getBackupReminderStatus(ctx context.Context, c *app.RequestContext) {
	backup := s.Conf.LoadBackup()

	var last db.TableBackupRecord
	err := s.DB.Order("export_time DESC").First(&last).Error
	hasRecord := err == nil

	lastExport := ""
	daysSince := -1
	if hasRecord {
		lastExport = response.FormatTime(last.ExportTime)
		daysSince = int(time.Since(last.ExportTime).Hours() / 24)
	}

	// 对齐原版 BackupReminderService.isBackupMenuDisabled（:132-140）：
	// menuDisabled = 「配置备份」菜单项是否被管理员禁用
	//（disabledResources.contains("/config/backup")），与备份阈值无关。
	// ⚠️ 此前算的是"备份超严重阈值" ⇒ 两个概念完全不同（该字段被 UI 当菜单开关用）。
	menuDisabled := s.Conf.LoadConfigMenu().IsResourceDisabled("/config/backup")

	out := map[string]any{
		"enabled":               backup.Enabled,
		"reminderIntervalDays":  backup.ReminderIntervalDays,
		"criticalThresholdDays": backup.CriticalThresholdDays,
		"lastExportTime":        lastExport,
		"daysSinceLastExport":   daysSince,
		"menuDisabled":          menuDisabled,
	}

	// 对齐原版 BackupReminderService.status：从 kb_u_user 读当前用户的静音截止时间；
	// 读取失败或用户不存在时静默跳过（mutedUntil 为 null ⇒ Jackson NON_NULL 不输出该 key）。
	if u := auth.FromContext(ctx); u != nil {
		var current db.TableUser
		if err := s.DB.Where("id = ?", u.ID).First(&current).Error; err == nil &&
			current.BackupReminderMutedUntil != nil {
			out["mutedUntil"] = response.FormatTime(*current.BackupReminderMutedUntil)
		}
	}

	response.OK(c, out)
}
