package service

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/oekit/logx"
	"golang.org/x/crypto/bcrypt"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// 原版启动时按环境变量设置内置 admin 初始密码：
// cn.kuboard.auth.AdminDefaultPasswordInitializer（@EventListener(ApplicationReadyEvent)）。
//
// 真相源：v4.3.7.3 镜像 /app/kuboard-server.jar 里的
// BOOT-INF/classes/cn/kuboard/auth/AdminDefaultPasswordInitializer.class（常量池 + 字节码逐条反读）。
//
// 常量：
//
//	ADMIN_USERNAME = "admin"，ADMIN_SOURCE_DAO = "dao"
//	BUILT_IN_DEFAULT_PASSWORD = "Kuboard123"
//	BCRYPT_MAX_PASSWORD_BYTES = 72
//	FALLBACK_INIT_PASSWORD_VALID_DAYS = 3
//
// 行为（applyOnStartup 的字节码逐条对应）：
//  1. 读环境变量 KUBOARD_ADMIN_DEFAULT_PASSWORD；空/纯空白 ⇒ 打日志并跳过（不报错）。
//  2. UTF-8 字节数 > 72 ⇒ 打日志并忽略（BCrypt 上限）。
//  3. 找内置 admin（source=dao 且 username=admin，未软删）：
//     找不到 / password 为空 ⇒ 打日志并跳过。
//  4. 现有密码已经和该环境变量值匹配 ⇒ 已应用过，打日志跳过。
//  5. 现有密码不等于内置默认密码 Kuboard123 ⇒ 说明管理员已经自己改过密码
//     ⇒ 忽略环境变量（绝不覆盖用户修改过的密码）。
//  6. 环境变量值本身 == Kuboard123 ⇒ 与默认值相同，忽略。
//  7. 否则：更新 password（BCrypt）、password_expiry_date = now + initPasswordValidDays 天
//     （配置读失败按 3 天），清 password_try_count / password_try_time /
//     password_lock_count / password_lock_time，update_time = now；
//     且只在并发安全条件下写入（条件里带「原始 password 仍是内置默认密码」），
//     影响 0 行 ⇒ 说明另一个实例或别人刚改过 ⇒ 打日志跳过。
//  8. 若新密码不满足当前密码策略（长度区间 / 大写 / 小写 / 数字 / 特殊字符），只 warn，照旧应用。
func (s *Services) applyAdminDefaultPasswordFromEnv() {
	s.applyAdminDefaultPassword(osAdminDefaultPasswordEnv())
}

// osAdminDefaultPasswordEnv 读环境变量（单独抽出来便于测试替换）。
func osAdminDefaultPasswordEnv() string {
	return os.Getenv(kuboardAdminDefaultPasswordEnv)
}

const (
	// kuboardAdminDefaultPasswordEnv 原版环境变量名（见真值源常量池）。
	kuboardAdminDefaultPasswordEnv = "KUBOARD_ADMIN_DEFAULT_PASSWORD"
	// kuboardAdminUsername / kuboardAdminSource 内置管理员。
	kuboardAdminUsername = "admin"
	kuboardAdminSource   = "dao"
	// kuboardBuiltInDefaultPassword 内置默认密码（原版 2-init-data.sql 的 bcrypt 对应明文）。
	kuboardBuiltInDefaultPassword = "Kuboard123"
	// kuboardBcryptMaxPasswordBytes BCrypt 的输入上限（原版常量）。
	kuboardBcryptMaxPasswordBytes = 72
	// kuboardFallbackInitPasswordValidDays 配置读不到时的初始密码有效期（原版常量）。
	kuboardFallbackInitPasswordValidDays = 3
)

// applyAdminDefaultPassword 可单测的内核：把 env 值应用到 admin 上。
func (s *Services) applyAdminDefaultPassword(defaultPassword string) {
	if strings.TrimSpace(defaultPassword) == "" {
		logx.Info("【初始密码】未配置环境变量 KUBOARD_ADMIN_DEFAULT_PASSWORD，跳过")
		return
	}
	if len([]byte(defaultPassword)) > kuboardBcryptMaxPasswordBytes {
		logx.Warn("【初始密码】KUBOARD_ADMIN_DEFAULT_PASSWORD 超过 BCrypt 上限，已忽略；admin 密码保持当前值",
			"limit", kuboardBcryptMaxPasswordBytes)
		return
	}
	var user db.TableUser
	if err := s.DB.Where("source = ? AND username = ?", kuboardAdminSource, kuboardAdminUsername).
		First(&user).Error; err != nil {
		logx.Warn("【初始密码】未找到内置 admin 账号（source=dao, username=admin），忽略 KUBOARD_ADMIN_DEFAULT_PASSWORD")
		return
	}
	if user.Password == nil || *user.Password == "" {
		logx.Warn("【初始密码】内置 admin 账号当前没有密码，忽略 KUBOARD_ADMIN_DEFAULT_PASSWORD")
		return
	}
	oldHash := *user.Password
	if bcrypt.CompareHashAndPassword([]byte(oldHash), []byte(defaultPassword)) == nil {
		logx.Info("【初始密码】admin 密码已与环境变量一致，本次跳过")
		return
	}
	// 现有密码不是内置默认密码 ⇒ 管理员已经改过 ⇒ 不覆盖。
	if bcrypt.CompareHashAndPassword([]byte(oldHash), []byte(kuboardBuiltInDefaultPassword)) != nil {
		logx.Warn("【初始密码】admin 密码已不是内置默认密码，忽略 KUBOARD_ADMIN_DEFAULT_PASSWORD（不修改现有密码）")
		return
	}
	if defaultPassword == kuboardBuiltInDefaultPassword {
		logx.Info("【初始密码】KUBOARD_ADMIN_DEFAULT_PASSWORD 与内置默认密码相同，忽略")
		return
	}
	days := kuboardFallbackInitPasswordValidDays
	if cfg := s.Conf.LoadConfigLogin(); cfg != nil && cfg.InitPasswordValidDays > 0 {
		days = cfg.InitPasswordValidDays
	}
	s.warnIfPasswordPolicyViolated(defaultPassword)

	hashed, err := bcrypt.GenerateFromPassword([]byte(defaultPassword), bcrypt.DefaultCost)
	if err != nil {
		logx.Error("【初始密码】设置 admin 初始密码失败，密码保持现状", "err", err)
		return
	}
	now := time.Now()
	expiry := now.AddDate(0, 0, days)
	res := s.DB.Model(&db.TableUser{}).
		Where("id = ? AND password = ?", user.ID, oldHash).
		Updates(map[string]any{
			"password":             string(hashed),
			"password_expiry_date": expiry,
			"password_try_count":   0,
			"password_try_time":    nil,
			"password_lock_count":  nil,
			"password_lock_time":   nil,
			"update_time":          now,
		})
	if res.Error != nil {
		logx.Error("【初始密码】设置 admin 初始密码失败，密码保持现状", "err", res.Error)
		return
	}
	if res.RowsAffected == 0 {
		logx.Warn("【初始密码】admin 密码已被其它实例或操作修改，本次跳过（不会覆盖并发写入）")
		return
	}
	logx.Info("【初始密码】已按环境变量 KUBOARD_ADMIN_DEFAULT_PASSWORD 设置 admin 初始密码（登录后请立即修改）",
		"initPasswordValidDays", days)
}

// warnIfPasswordPolicyViolated 复刻原版 warnIfPasswordPolicyViolated：
// 只提示不拒绝（原版明确「已按原值应用」）。
func (s *Services) warnIfPasswordPolicyViolated(password string) {
	cfg := s.Conf.LoadConfigLogin()
	if cfg == nil || cfg.PasswordPolicy == nil {
		return
	}
	p := cfg.PasswordPolicy
	var missing []string
	if len(password) < p.MinLength || len(password) > p.MaxLength {
		missing = append(missing, fmt.Sprintf("长度需在 %d ~ %d 之间", p.MinLength, p.MaxLength))
	}
	if p.RequireUpperCase && !strings.ContainsAny(password, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		missing = append(missing, "需包含大写字母")
	}
	if p.RequireLowerCase && !strings.ContainsAny(password, "abcdefghijklmnopqrstuvwxyz") {
		missing = append(missing, "需包含小写字母")
	}
	if p.RequireNumber && !strings.ContainsAny(password, "0123456789") {
		missing = append(missing, "需包含数字")
	}
	if p.RequireSpecialChar && !regexp.MustCompile(`[^A-Za-z0-9_]`).MatchString(password) {
		missing = append(missing, "需包含特殊字符")
	}
	if len(missing) == 0 {
		return
	}
	logx.Warn("【初始密码】KUBOARD_ADMIN_DEFAULT_PASSWORD 不满足当前密码策略，已按原值应用",
		"reason", strings.Join(missing, "；"))
}

// StartAdminDefaultPasswordHook 启动时运行（对应原版 @EventListener(ApplicationReadyEvent)）。
//
// 原版 onApplicationReady 有 try/catch：任何异常只打一条
// 「【初始密码】启动检查失败，admin 密码保持现状（不影响 Kuboard 启动）」，
// **不影响 Kuboard 启动**。这里等价：recover 全部 panic 并打同一条。
func (s *Services) StartAdminDefaultPasswordHook() {
	defer func() {
		if r := recover(); r != nil {
			logx.Warn("【初始密码】启动检查失败，admin 密码保持现状（不影响 Kuboard 启动）", "err", r)
		}
	}()
	s.applyAdminDefaultPasswordFromEnv()
}
