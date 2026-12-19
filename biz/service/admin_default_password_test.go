package service

// 原版 AdminDefaultPasswordInitializer 的行为钉测。
// 真相源：v4.3.7.3 jar 里 cn/kuboard/auth/AdminDefaultPasswordInitializer.class 的字节码。

import (
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

func seedAdminUser(t *testing.T, s *Services, password string) db.TableUser {
	t.Helper()
	uname := "admin"
	var hash *string
	if password != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			t.Fatalf("bcrypt 失败: %v", err)
		}
		hs := string(h)
		hash = &hs
	}
	u := db.TableUser{ID: "00000000001", Username: &uname, Source: "dao", Status: UserStatusEnabled, Password: hash}
	if err := s.DB.Create(&u).Error; err != nil {
		t.Fatalf("插入 admin 失败: %v", err)
	}
	return u
}

func adminRow(t *testing.T, s *Services) db.TableUser {
	t.Helper()
	var u db.TableUser
	if err := s.DB.Where("id = ?", "00000000001").First(&u).Error; err != nil {
		t.Fatalf("读 admin 失败: %v", err)
	}
	return u
}

// 只有「现有密码 == 内置默认密码 Kuboard123」时才会被环境变量覆盖。
func TestAdminDefaultPasswordAppliedOnlyWhenStillBuiltInDefault(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	// 同时给一个改过密码的库做对照。
	s2 := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s2, "MyChangedPwd1!")

	s.applyAdminDefaultPassword("FromEnv123!")
	s2.applyAdminDefaultPassword("FromEnv123!")

	u := adminRow(t, s)
	if u.Password == nil || bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("FromEnv123!")) != nil {
		t.Fatalf("内置默认密码应被环境变量覆盖为新密码")
	}
	u2 := adminRow(t, s2)
	if bcrypt.CompareHashAndPassword([]byte(*u2.Password), []byte("MyChangedPwd1!")) != nil {
		t.Fatalf("管理员自己改过的密码不能被环境变量覆盖")
	}
}

// 应用后 password_expiry_date = now + InitPasswordValidDays 天，且四个失败计数列被清空。
func TestAdminDefaultPasswordSetsExpiryAndClearsLockColumns(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	// 先把锁列弄脏。
	lockCount := 5
	tryTime := time.Now().Add(-time.Hour)
	lockTime := time.Now().Add(-time.Minute)
	if err := s.DB.Model(&db.TableUser{}).Where("id = ?", "00000000001").Updates(map[string]any{
		"password_try_count":  3,
		"password_try_time":   tryTime,
		"password_lock_count": lockCount,
		"password_lock_time":  lockTime,
	}).Error; err != nil {
		t.Fatalf("弄脏锁列失败: %v", err)
	}
	cfg := sysconf.DefaultConfigLogin()
	cfg.InitPasswordValidDays = 7
	setLoginTestConfig(t, s, func(c *sysconf.ConfigLogin) { c.InitPasswordValidDays = cfg.InitPasswordValidDays })

	s.applyAdminDefaultPassword("FromEnv123!")
	u := adminRow(t, s)
	if u.PasswordExpiryDate == nil {
		t.Fatalf("password_expiry_date 未设置")
	}
	want := time.Now().AddDate(0, 0, 7)
	if d := u.PasswordExpiryDate.Sub(want); d < -2*time.Hour || d > 2*time.Hour {
		t.Fatalf("password_expiry_date = %v，期望约 %v", u.PasswordExpiryDate, want)
	}
	if u.PasswordTryCount != 0 || u.PasswordTryTime != nil || u.PasswordLockCount != nil || u.PasswordLockTime != nil {
		t.Fatalf("锁列未清空: tryCount=%d tryTime=%v lockCount=%v lockTime=%v",
			u.PasswordTryCount, u.PasswordTryTime, u.PasswordLockCount, u.PasswordLockTime)
	}
}

// 环境变量值 == Kuboard123（与内置默认密码相同）⇒ 忽略。
func TestAdminDefaultPasswordEnvEqualsBuiltInDefaultIgnored(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	s.applyAdminDefaultPassword("Kuboard123")
	u := adminRow(t, s)
	if u.Password == nil || bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("Kuboard123")) != nil {
		t.Fatalf("环境变量与内置默认密码相同时不应改动密码")
	}
	if u.PasswordExpiryDate != nil {
		t.Fatalf("不应写入 password_expiry_date，实际 %v", u.PasswordExpiryDate)
	}
}

// 环境变量为空白 ⇒ 跳过（不报错、不改密码）。
func TestAdminDefaultPasswordBlankEnvIgnored(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	s.applyAdminDefaultPassword("   ")
	u := adminRow(t, s)
	if bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("Kuboard123")) != nil {
		t.Fatalf("空白环境变量不应改动密码")
	}
}

// 环境变量超过 BCrypt 72 字节上限 ⇒ 忽略（保持原密码）。
func TestAdminDefaultPasswordTooLongIgnored(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	long := ""
	for i := 0; i < 73; i++ {
		long += "a"
	}
	s.applyAdminDefaultPassword(long)
	u := adminRow(t, s)
	if bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("Kuboard123")) != nil {
		t.Fatalf("超过 72 字节的环境变量应被忽略")
	}
}

// 找不到内置 admin（source=dao + username=admin）⇒ 跳过。
func TestAdminDefaultPasswordMissingAdminIgnored(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	// 造一个 source=webhook 的同名用户：不应被当成内置 admin。
	uname := "admin"
	hash, _ := bcrypt.GenerateFromPassword([]byte("Kuboard123"), bcrypt.DefaultCost)
	hs := string(hash)
	if err := s.DB.Create(&db.TableUser{ID: "u-webhook", Username: &uname, Source: "webhook", Status: UserStatusEnabled, Password: &hs}).Error; err != nil {
		t.Fatalf("插入 webhook 用户失败: %v", err)
	}
	s.applyAdminDefaultPassword("FromEnv123!")
	var u db.TableUser
	if err := s.DB.Where("id = ?", "u-webhook").First(&u).Error; err != nil {
		t.Fatalf("读 webhook 用户失败: %v", err)
	}
	if u.Password == nil || bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("Kuboard123")) != nil {
		t.Fatalf("不应修改 webhook 来源用户")
	}
}

// setUpAutoLoginEnv 验证真入口（StartAdminDefaultPasswordHook 读 os.Getenv）。
func TestAdminDefaultPasswordHookReadsEnv(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	t.Setenv("KUBOARD_ADMIN_DEFAULT_PASSWORD", "HookEnv123!")
	s.StartAdminDefaultPasswordHook()
	u := adminRow(t, s)
	if u.Password == nil || bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("HookEnv123!")) != nil {
		t.Fatalf("StartAdminDefaultPasswordHook 应按环境变量设置 admin 密码")
	}
}

// 环境变量未设置 ⇒ hook 不报错、不改密码。
func TestAdminDefaultPasswordHookNoEnvNoop(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	t.Setenv("KUBOARD_ADMIN_DEFAULT_PASSWORD", "")
	s.StartAdminDefaultPasswordHook()
	u := adminRow(t, s)
	if bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("Kuboard123")) != nil {
		t.Fatalf("未设环境变量不应改动密码")
	}
}

// 已经应用于该环境变量 ⇒ 再跑一次是幂等（密码仍是它，不再写 expiry）。
func TestAdminDefaultPasswordIdempotent(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	s.applyAdminDefaultPassword("FromEnv123!")
	first := adminRow(t, s)
	if first.PasswordExpiryDate == nil {
		t.Fatalf("首次应用应写入到期日")
	}
	expiry := *first.PasswordExpiryDate
	hash := *first.Password
	// 第二次：密码已不是 Kuboard123，但已等于环境变量值 ⇒ 走「已一致，跳过」。
	s.applyAdminDefaultPassword("FromEnv123!")
	second := adminRow(t, s)
	if *second.Password != hash {
		t.Fatalf("二次启动不应重写密码哈希")
	}
	if second.PasswordExpiryDate == nil || !second.PasswordExpiryDate.Equal(expiry) {
		t.Fatalf("二次启动不应改写到期日: first=%v second=%v", expiry, second.PasswordExpiryDate)
	}
}

// 现有 password 为空 ⇒ 跳过。
func TestAdminDefaultPasswordEmptyPasswordIgnored(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "")
	s.applyAdminDefaultPassword("FromEnv123!")
	u := adminRow(t, s)
	if u.Password != nil {
		t.Fatalf("password 为空的 admin 不应被写入新密码")
	}
}

// 密码策略不满足时只 warn 仍然应用（原版「已按原值应用」）。
func TestAdminDefaultPasswordWeakPolicyStillApplied(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	seedAdminUser(t, s, "Kuboard123")
	setLoginTestConfig(t, s, func(c *sysconf.ConfigLogin) {
		c.PasswordPolicy = &sysconf.ConfigLoginPasswordPolicy{
			MinLength: 6, MaxLength: 24,
			RequireUpperCase: true, RequireLowerCase: true, RequireNumber: true,
		}
	})
	s.applyAdminDefaultPassword("lowercase")
	u := adminRow(t, s)
	if u.Password == nil || bcrypt.CompareHashAndPassword([]byte(*u.Password), []byte("lowercase")) != nil {
		t.Fatalf("不满足密码策略的环境变量仍应被应用")
	}
}
