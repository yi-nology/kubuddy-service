package test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kuboard/kubuddy/pkg/config"
	"github.com/kuboard/kubuddy/pkg/db"
	"github.com/kuboard/kubuddy/pkg/sysconf"
)

// TestOidcClientSecretCipherE2E 验证 OIDC client_secret 的「加密落盘 → 读回解密」
// 全链路（ISSUE-006），跑在真实数据库 + 真实 ConfigOidc 密钥上。
func TestOidcClientSecretCipherE2E(t *testing.T) {
	cases := []struct {
		name   string
		driver string
		url    string
		mode   config.SQLMode
	}{
		{"mysql", "mysql", "mysql://kuboard:Kuboard123@127.0.0.1:13306/kuboard", config.SQLModeMySQL},
		{"postgres", "postgres", "host=127.0.0.1 port=15432 user=kuboard password=Kuboard123 dbname=kuboard sslmode=disable", config.SQLModePostgre},
	}
	const plain = "e2e-client-secret-值"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				SQLMode:    tc.mode,
				DBDriver:   tc.driver,
				DBURL:      "jdbc:" + tc.url,
				DBUser:     "kuboard",
				DBPassword: "Kuboard123",
			}
			d, err := db.New(cfg)
			if err != nil {
				t.Fatalf("连接失败: %v", err)
			}
			store := sysconf.New(d)
			// 初始化 12 条系统配置（与服务端启动同一动作）：保证两条轨都有
			// ConfigOidc（密钥）与 ConfigLogin（被加密对象）。
			if err := store.EnsureSystemConfigs(func(name string) (string, bool) {
				if name == "ConfigOidc" {
					v, err := sysconf.GenerateConfigOidc()
					if err != nil {
						return "", false
					}
					return v, true
				}
				return "", false
			}); err != nil {
				t.Fatalf("初始化系统配置失败: %v", err)
			}

			// 备份原值（测试后原样恢复）
			var origin db.TableSystemConfig
			if err := d.Where("id = ?", sysconf.UIDConfigLogin).First(&origin).Error; err != nil {
				t.Fatalf("读取 ConfigLogin 失败: %v", err)
			}
			defer func() {
				if err := d.Model(&db.TableSystemConfig{}).
					Where("id = ?", sysconf.UIDConfigLogin).
					Update("value", origin.Value).Error; err != nil {
					t.Errorf("恢复 ConfigLogin 失败: %v", err)
				}
				store.Invalidate("ConfigLogin")
			}()

			// ConfigOidc 的密钥必须存在（否则加密必失败 ⇒ 验证 fail-closed）
			var oidcCfg sysconf.ConfigOidc
			if ok, err := store.Get("ConfigOidc", &oidcCfg); err != nil || !ok || oidcCfg.CipherKey == "" {
				t.Skipf("ConfigOidc.cipherKey 不可用（ok=%v err=%v），跳过", ok, err)
			}

			cipher := store.OidcProviderCipher()
			in := []byte(`{"enableOidc":true,"oidcClientSecret":"` + plain + `","oidcClientId":"kuboard"}`)
			out, err := cipher.EncryptOidcClientSecretInJSON(in)
			if err != nil {
				t.Fatalf("加密失败: %v", err)
			}
			if strings.Contains(string(out), plain) {
				t.Fatalf("密文里仍含明文: %s", out)
			}
			if !strings.Contains(string(out), `"oidcClientSecret":"ENC:`) {
				t.Fatalf("密文缺 ENC: 前缀: %s", out)
			}
			// 其它字段原样保留
			if !strings.Contains(string(out), `"oidcClientId":"kuboard"`) {
				t.Fatalf("其它字段被改写: %s", out)
			}

			// 落盘
			if err := d.Model(&db.TableSystemConfig{}).
				Where("id = ?", sysconf.UIDConfigLogin).
				Update("value", string(out)).Error; err != nil {
				t.Fatalf("落盘失败: %v", err)
			}
			store.Invalidate("ConfigLogin")

			// 读回（走 Store 的真实读路径）⇒ 解密还原
			var login sysconf.ConfigLogin
			if ok, err := store.Get("ConfigLogin", &login); err != nil || !ok {
				t.Fatalf("读回 ConfigLogin 失败: ok=%v err=%v", ok, err)
			}
			if !strings.HasPrefix(login.OidcClientSecret, "ENC:") {
				t.Fatalf("库里的 secret 不是密文: %s", login.OidcClientSecret)
			}
			got, err := cipher.Decrypt(login.OidcClientSecret)
			if err != nil {
				t.Fatalf("解密失败: %v", err)
			}
			if got != plain {
				t.Fatalf("解密结果 = %q，期望 %q", got, plain)
			}

			// 存量明文：解密原样返回（无需迁移）
			legacy, err := cipher.Decrypt("legacy-plaintext")
			if err != nil || legacy != "legacy-plaintext" {
				t.Fatalf("存量明文解密 = %q, %v", legacy, err)
			}

			// 库里的原文确实没有明文残留
			var row db.TableSystemConfig
			if err := d.Where("id = ?", sysconf.UIDConfigLogin).First(&row).Error; err != nil {
				t.Fatalf("回读失败: %v", err)
			}
			if strings.Contains(row.Value, plain) {
				t.Fatalf("库里有明文残留: %s", row.Value)
			}
			var probe map[string]any
			if err := json.Unmarshal([]byte(row.Value), &probe); err != nil {
				t.Fatalf("落盘值不是合法 JSON: %v", err)
			}
		})
	}
}
