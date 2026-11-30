package sysconf

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDefaultConfigLoginMatchesJavaFieldInitializers 钉住 ConfigLogin 的默认值
// 与原版 cn.kuboard.systemconfig.config.ConfigLogin 的**字段初始值**逐字一致。
//
// 为什么重要：读路径按目标类型反序列化（对齐原 SystemConfigService.populate）时，
// 存储 JSON 里缺失的字段就是用这些初始值补齐的 ⇒ 默认值错了，响应体的键值就错了。
func TestDefaultConfigLoginMatchesJavaFieldInitializers(t *testing.T) {
	cfg := DefaultConfigLogin()
	cases := []struct {
		name string
		got  any
		want any
	}{
		{"initPasswordValidDays", cfg.InitPasswordValidDays, 3},
		{"modifyPasswordValidDays", cfg.ModifyPasswordValidDays, 90},
		{"sessionTimeoutInMinutes", cfg.SessionTimeoutInMinutes, 30},
		{"oidcScopes", cfg.OidcScopes, "openid profile email"},
		{"oidcTrustEmail", cfg.OidcTrustEmail, true},
		{"oidcDisplayName", cfg.OidcDisplayName, "OIDC"},
		{"oidcTrustIdpMfa", cfg.OidcTrustIdpMfa, true},
		{"oidcRequireMfa", cfg.OidcRequireMfa, false},
		{"oidcAcrValuesForMfa", cfg.OidcAcrValuesForMfa, "mfa"},
		{"oidcUsernameClaim", cfg.OidcUsernameClaim, "preferred_username"},
		{"oidcEmailClaim", cfg.OidcEmailClaim, "email"},
		{"oidcFullNameClaim", cfg.OidcFullNameClaim, "name"},
		{"enableOidc", cfg.EnableOidc, false},
		{"mfaRecoveryCodesEnabled", cfg.MfaRecoveryCodesEnabled, true},
		{"oidcSilentRefreshEnabled", cfg.OidcSilentRefreshEnabled, true},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	if cfg.OidcAuthTimeMaxAgeSeconds == nil || *cfg.OidcAuthTimeMaxAgeSeconds != 300 {
		t.Errorf("oidcAuthTimeMaxAgeSeconds = %v, want 300", cfg.OidcAuthTimeMaxAgeSeconds)
	}
	if cfg.OidcSilentRefreshThresholdSeconds == nil || *cfg.OidcSilentRefreshThresholdSeconds != 300 {
		t.Errorf("oidcSilentRefreshThresholdSeconds = %v, want 300", cfg.OidcSilentRefreshThresholdSeconds)
	}
	// 原版是 new ArrayList<>() ⇒ 序列化成 [] 而不是 null。
	if cfg.OidcAllowedOrigins == nil {
		t.Error("oidcAllowedOrigins 应为空数组（对齐原 new ArrayList<>()），不能是 null")
	}
}

// TestPopulateSystemConfigDataFillsDefaults 钉住读路径的补默认行为：
// 存储 JSON 里缺的字段要按字段初始值补齐（对齐原 SystemConfigService.populate）。
func TestPopulateSystemConfigDataFillsDefaults(t *testing.T) {
	out, err := PopulateSystemConfigData(UIDConfigLogin, `{"initPasswordValidDays":7}`)
	if err != nil {
		t.Fatalf("PopulateSystemConfigData: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("结果不是合法 JSON: %v (%s)", err, out)
	}
	// 显式给的字段保留
	if got["initPasswordValidDays"] != float64(7) {
		t.Errorf("initPasswordValidDays = %v, want 7", got["initPasswordValidDays"])
	}
	// 缺的字段按字段初始值补齐
	if got["oidcScopes"] != "openid profile email" {
		t.Errorf("oidcScopes = %v, want \"openid profile email\"", got["oidcScopes"])
	}
	if got["oidcDisplayName"] != "OIDC" {
		t.Errorf("oidcDisplayName = %v, want \"OIDC\"", got["oidcDisplayName"])
	}
	if got["oidcTrustEmail"] != true {
		t.Errorf("oidcTrustEmail = %v, want true", got["oidcTrustEmail"])
	}
	if got["oidcTrustIdpMfa"] != true {
		t.Errorf("oidcTrustIdpMfa = %v, want true", got["oidcTrustIdpMfa"])
	}
	if got["oidcAcrValuesForMfa"] != "mfa" {
		t.Errorf("oidcAcrValuesForMfa = %v, want \"mfa\"", got["oidcAcrValuesForMfa"])
	}
	if got["oidcAuthTimeMaxAgeSeconds"] != float64(300) {
		t.Errorf("oidcAuthTimeMaxAgeSeconds = %v, want 300", got["oidcAuthTimeMaxAgeSeconds"])
	}
	if _, ok := got["passwordPolicy"]; !ok {
		t.Error("passwordPolicy 应被补齐（对齐原 new ConfigLoginPasswordPolicy()）")
	}
}

// TestPopulateSystemConfigDataKeepsCiphertext 钉住读路径不解密、不改写密文：
// oidcClientSecret 落盘是 "ENC:" 密文，读路径必须原样透传（对齐原版：
// populate 只做反序列化，加密由写入路径负责）。
func TestPopulateSystemConfigDataKeepsCiphertext(t *testing.T) {
	out, err := PopulateSystemConfigData(UIDConfigLogin, `{"oidcClientSecret":"ENC:abc-123"}`)
	if err != nil {
		t.Fatalf("PopulateSystemConfigData: %v", err)
	}
	if !strings.Contains(string(out), `"oidcClientSecret":"ENC:abc-123"`) {
		t.Fatalf("密文被改写了: %s", out)
	}
}

// TestPopulateSystemConfigDataUnknownUIDKeepsRaw 钉住未登记的目标类型原样返回
// （不猜语义，避免把「运行期默认值」当成「字段初始值」写回响应）。
func TestPopulateSystemConfigDataUnknownUIDKeepsRaw(t *testing.T) {
	const raw = `{"disabledResources":["a/b"]}`
	out, err := PopulateSystemConfigData(UIDConfigMenu, raw)
	if err != nil {
		t.Fatalf("PopulateSystemConfigData: %v", err)
	}
	if string(out) != raw {
		t.Fatalf("未登记 uid 应原样返回, got %s", out)
	}
}
