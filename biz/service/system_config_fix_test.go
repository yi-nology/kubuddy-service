package service

// 系统配置读写面的行为固化：
//
//   · 读路径按目标类型补齐默认值（对齐原 SystemConfigService.populate）
//   · ConfigLogin 的密码有效天数必须落在 1 ~ 36500（对齐原 KbAssert.True）

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/systemconfig"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newSystemConfigServices 起一套内存库上的服务集合。
func newSystemConfigServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:systemconfig_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableSystemConfig{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	store := sysconf.New(d)
	return &Services{DB: d, Conf: store, Keys: auth.NewKeyManager(store)}
}

// putSystemConfig 写入一条系统配置。
func putSystemConfig(t *testing.T, s *Services, id, name, value string) {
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

// sysRespBody 取出响应体（response.Emit 把写出内容挂在上下文里）。
func sysRespBody(t *testing.T, c *app.RequestContext) string {
	t.Helper()
	v, ok := c.Get(response.AuditRespBodyKey)
	if !ok {
		t.Fatal("响应体取不到（上下文里没有 AuditRespBodyKey）")
	}
	raw, ok := v.([]byte)
	if !ok {
		t.Fatalf("响应体类型不对: %T", v)
	}
	return string(raw)
}

// TestUpdateSystemConfigRejectsOutOfRangePasswordDays 钉住 ConfigLogin 的
// 密码有效天数区间校验：越界 ⇒ 400 + 原版逐字一致的中文文案，且不落库
// （对齐原 SystemConfigService.updateSystemConfigById 的两条 KbAssert.True）。
func TestUpdateSystemConfigRejectsOutOfRangePasswordDays(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{
			name: "初始密码有效天数下界",
			data: "{\"initPasswordValidDays\":0,\"modifyPasswordValidDays\":90}",
			want: "初始密码有效天数必须在 1 ~ 36500 之间",
		},
		{
			name: "初始密码有效天数上界",
			data: "{\"initPasswordValidDays\":36501,\"modifyPasswordValidDays\":90}",
			want: "初始密码有效天数必须在 1 ~ 36500 之间",
		},
		{
			name: "修改密码后有效天数下界",
			data: "{\"initPasswordValidDays\":3,\"modifyPasswordValidDays\":0}",
			want: "修改密码后有效天数必须在 1 ~ 36500 之间",
		},
		{
			name: "修改密码后有效天数上界",
			data: "{\"initPasswordValidDays\":3,\"modifyPasswordValidDays\":36501}",
			want: "修改密码后有效天数必须在 1 ~ 36500 之间",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSystemConfigServices(t)
			const original = "{\"enableOidc\":false,\"initPasswordValidDays\":3,\"modifyPasswordValidDays\":90}"
			putSystemConfig(t, s, "00000000500", "ConfigLogin", original)

			body := "{\"metadata\":{\"uid\":\"00000000500\"},\"spec\":{\"data\":" + tc.data + "}}"
			c := app.NewContext(0)
			c.Request.SetRequestURI("/api/config.kuboard.cn/v4/system-config/00000000500")
			fixJSONBody(c, body)

			s.updateSystemConfigById(context.TODO(), c, &systemconfig.SystemConfigControllerUpdateSystemConfigByIdReq{UID: "00000000500"})

			if c.Response.StatusCode() != http.StatusBadRequest {
				t.Fatalf("状态码 = %d, want 400（响应体 %s）", c.Response.StatusCode(), sysRespBody(t, c))
			}
			if got := sysRespBody(t, c); !strings.Contains(got, tc.want) {
				t.Errorf("响应体 = %s, want 含 %q", got, tc.want)
			}
			// 不落库：原值保持不变。
			var row db.TableSystemConfig
			if err := s.DB.Where("id = ?", "00000000500").First(&row).Error; err != nil {
				t.Fatalf("读取系统配置失败: %v", err)
			}
			if row.Value != original {
				t.Errorf("越界值仍落了库: %s", row.Value)
			}
			// 也不能留历史行。
			var history int64
			if err := s.DB.Model(&db.TableSystemConfig{}).
				Where("id = ? AND is_current = ?", "00000000500", false).Count(&history).Error; err != nil {
				t.Fatalf("统计历史行失败: %v", err)
			}
			if history != 0 {
				t.Errorf("越界请求仍写了历史行: %d", history)
			}
		})
	}
}

// TestUpdateSystemConfigAcceptsPasswordDaysBoundary 钉住区间端点是合法值
// （1 与 36500 都应通过；缺省字段走默认值 3 / 90）。
func TestUpdateSystemConfigAcceptsPasswordDaysBoundary(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"下界", "{\"initPasswordValidDays\":1,\"modifyPasswordValidDays\":1}"},
		{"上界", "{\"initPasswordValidDays\":36500,\"modifyPasswordValidDays\":36500}"},
		{"缺省走默认值", "{\"enableOidc\":false}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSystemConfigServices(t)
			putSystemConfig(t, s, "00000000500", "ConfigLogin",
				"{\"enableOidc\":false,\"initPasswordValidDays\":3,\"modifyPasswordValidDays\":90}")

			body := "{\"metadata\":{\"uid\":\"00000000500\"},\"spec\":{\"data\":" + tc.data + "}}"
			c := app.NewContext(0)
			c.Request.SetRequestURI("/api/config.kuboard.cn/v4/system-config/00000000500")
			fixJSONBody(c, body)

			s.updateSystemConfigById(context.TODO(), c, &systemconfig.SystemConfigControllerUpdateSystemConfigByIdReq{UID: "00000000500"})

			if c.Response.StatusCode() != http.StatusOK {
				t.Fatalf("状态码 = %d, want 200（响应体 %s）", c.Response.StatusCode(), sysRespBody(t, c))
			}
			var row db.TableSystemConfig
			if err := s.DB.Where("id = ? AND is_current = ?", "00000000500", true).First(&row).Error; err != nil {
				t.Fatalf("读取系统配置失败: %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(row.Value), &got); err != nil {
				t.Fatalf("落库内容不是合法 JSON: %v (%s)", err, row.Value)
			}
			// 落盘内容就是客户端给的那几个键（对齐原 REST 路径：data 是 Map）。
			var want map[string]any
			if err := json.Unmarshal([]byte(tc.data), &want); err != nil {
				t.Fatalf("用例数据不是合法 JSON: %v", err)
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("%s = %v, want %v", k, got[k], v)
				}
			}
			if len(got) != len(want) {
				t.Errorf("落库内容与请求不一致: got=%v want=%v", got, want)
			}
		})
	}
}

// TestGetSystemConfigsByIdFillsDefaultValues 钉住读路径的补默认：
// 存储 JSON 里缺的字段要按字段初始值出现在响应里（对齐原 populate）。
func TestGetSystemConfigsByIdFillsDefaultValues(t *testing.T) {
	s := newSystemConfigServices(t)
	putSystemConfig(t, s, "00000000500", "ConfigLogin", "{\"initPasswordValidDays\":7}")

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/config.kuboard.cn/v4/system-config/00000000500")

	s.getSystemConfigsById(context.TODO(), c, &systemconfig.SystemConfigControllerGetSystemConfigsByIdReq{UID: "00000000500"})

	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Spec struct {
				Data map[string]any `json:"data"`
			} `json:"spec"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(sysRespBody(t, c)), &envelope); err != nil {
		t.Fatalf("响应体不是合法 JSON: %v (%s)", err, sysRespBody(t, c))
	}
	if envelope.Code != 200 {
		t.Fatalf("code = %d, want 200", envelope.Code)
	}
	got := envelope.Data.Spec.Data
	if got["initPasswordValidDays"] != float64(7) {
		t.Errorf("initPasswordValidDays = %v, want 7", got["initPasswordValidDays"])
	}
	if got["oidcScopes"] != "openid profile email" {
		t.Errorf("oidcScopes = %v, want openid profile email", got["oidcScopes"])
	}
	if got["oidcDisplayName"] != "OIDC" {
		t.Errorf("oidcDisplayName = %v, want OIDC", got["oidcDisplayName"])
	}
	if got["oidcTrustEmail"] != true {
		t.Errorf("oidcTrustEmail = %v, want true", got["oidcTrustEmail"])
	}
	if got["oidcTrustIdpMfa"] != true {
		t.Errorf("oidcTrustIdpMfa = %v, want true", got["oidcTrustIdpMfa"])
	}
	if got["oidcAcrValuesForMfa"] != "mfa" {
		t.Errorf("oidcAcrValuesForMfa = %v, want mfa", got["oidcAcrValuesForMfa"])
	}
	if got["oidcAuthTimeMaxAgeSeconds"] != float64(300) {
		t.Errorf("oidcAuthTimeMaxAgeSeconds = %v, want 300", got["oidcAuthTimeMaxAgeSeconds"])
	}
}

// TestGetSystemConfigsByIdKeepsClientSecretCiphertext 钉住读路径不解密密钥：
// oidcClientSecret 落盘是密文，读出来必须仍是密文。
func TestGetSystemConfigsByIdKeepsClientSecretCiphertext(t *testing.T) {
	s := newSystemConfigServices(t)
	putSystemConfig(t, s, "00000000500", "ConfigLogin",
		"{\"oidcClientSecret\":\"ENC:cipher-text\",\"initPasswordValidDays\":3}")

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/config.kuboard.cn/v4/system-config/00000000500")

	s.getSystemConfigsById(context.TODO(), c, &systemconfig.SystemConfigControllerGetSystemConfigsByIdReq{UID: "00000000500"})

	body := sysRespBody(t, c)
	if !strings.Contains(body, "ENC:cipher-text") {
		t.Fatalf("密文被解密或改写了: %s", body)
	}
}

// TestGetSystemConfigsByIdMasksAuthToken 钉住 ConfigAuthToken 的脱敏没被补默认逻辑破坏
// （对齐原 SystemConfigController.maskSensitiveConfig）。
func TestGetSystemConfigsByIdMasksAuthToken(t *testing.T) {
	s := newSystemConfigServices(t)
	putSystemConfig(t, s, "00000000100", "ConfigAuthToken",
		"{\"jwtTokenPrivateKey\":\"priv\",\"jwtTokenPublicKey\":\"pub\",\"authTimeSalt\":\"salt\"}")

	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/config.kuboard.cn/v4/system-config/00000000100")

	s.getSystemConfigsById(context.TODO(), c, &systemconfig.SystemConfigControllerGetSystemConfigsByIdReq{UID: "00000000100"})

	body := sysRespBody(t, c)
	if strings.Contains(body, "\"priv\"") || strings.Contains(body, "\"salt\"") {
		t.Fatalf("敏感字段没有被脱敏: %s", body)
	}
	// 脱敏占位符按既有形态输出（stringx.MaskJSONFields 会做 HTML 转义）。
	if !strings.Contains(body, "\\u003csensitive\\u003e") {
		t.Fatalf("脱敏占位符缺失: %s", body)
	}
}
