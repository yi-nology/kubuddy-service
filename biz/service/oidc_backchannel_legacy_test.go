package service

// OIDC 背通道登出的存量会话行回退回归（#113）。

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// oidcUnsignedIDToken 造一枚只用于 claim 解析的假 ID Token（不验签）。
func oidcUnsignedIDToken(t *testing.T, sub, sid string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	claims := map[string]any{"sub": sub}
	if sid != "" {
		claims["sid"] = sid
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("序列化 claim 失败: %v", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	return header + "." + payload + ".sig"
}

// oidcInsertLegacySessionRow 插入一行 idp_sub / idp_sid 为 NULL 的存量会话
// （升级前创建的行形态：idp_id_token 已加密，但 sub/sid 列未回填）。
func oidcInsertLegacySessionRow(t *testing.T, svc *Services, jti, idToken string) {
	t.Helper()
	enc, err := sysconf.NewOidcFieldCipher(svc.Conf).Encrypt(idToken)
	if err != nil {
		t.Fatalf("加密 idp_id_token 失败: %v", err)
	}
	row := db.TableOidcSession{ID: jti, UserID: "user-legacy", IdpIDToken: &enc}
	if err := svc.DB.Create(&row).Error; err != nil {
		t.Fatalf("直插存量会话行失败: %v", err)
	}
}

// TestBackchannelRevokesLegacySessionByIDToken 钉住 #113：
// idp_sub 为空的存量行回退解密 idp_id_token 的 sub claim 匹配并撤销；
// sub 不同的存量行不受影响。
func TestBackchannelRevokesLegacySessionByIDToken(t *testing.T) {
	idp := newOidcFakeIdP(t)
	svc := oidcBackchannelServices(t, idp, true)

	oidcInsertLegacySessionRow(t, svc, "jti-legacy-match", oidcUnsignedIDToken(t, "oidc-sub-1", ""))
	oidcInsertLegacySessionRow(t, svc, "jti-legacy-other", oidcUnsignedIDToken(t, "another-sub", ""))

	token := oidcBackchannelSign(t, idp, oidcBackchannelBaseClaims(idp))
	c := oidcBackchannelCall(svc, token)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	var env map[string]any
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析响应体失败: %v", err)
	}
	data, _ := env["data"].(map[string]any)
	if data["revokedSessions"] != float64(1) {
		t.Fatalf("revokedSessions = %v, want 1（存量行回退未生效）", data["revokedSessions"])
	}

	var left int64
	if err := svc.DB.Model(&db.TableOidcSession{}).Where("id = ?", "jti-legacy-match").Count(&left).Error; err != nil {
		t.Fatalf("查会话行失败: %v", err)
	}
	if left != 0 {
		t.Errorf("匹配的存量会话行仍存在（%d 行），want 0", left)
	}
	var bl db.TableJwtBlacklist
	if err := svc.DB.Where("jti = ?", "jti-legacy-match").First(&bl).Error; err != nil {
		t.Fatalf("匹配的存量会话未写 JWT 黑名单: %v", err)
	}
	if err := svc.DB.Model(&db.TableOidcSession{}).Where("id = ?", "jti-legacy-other").Count(&left).Error; err != nil {
		t.Fatalf("查会话行失败: %v", err)
	}
	if left != 1 {
		t.Errorf("sub 不同的存量会话行应保留（剩 %d 行），want 1", left)
	}
}
