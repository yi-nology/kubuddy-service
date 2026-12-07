package service

// login-config 契约钉测（43 集群对拍差异 D-1）：
//
//	原版（Java + Jackson NON_NULL）未配置 webhook 时，响应里**没有**
//	userRespositoryWebhookUrl 这个键；复刻此前直接 Put Go string（零值 ""）
//	⇒ 输出 "userRespositoryWebhookUrl":"" ⇒ 与原版逐字节不一致。
//
//	断言：未配置 ⇒ 键不出现；配置了 ⇒ 键出现且值一致。
//	（变异验证：把 service 里的 if 去掉，本用例必红。）

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// TestGetLoginConfigOmitsUnsetWebhookURL 未配置时该键必须不出现。
func TestGetLoginConfigOmitsUnsetWebhookURL(t *testing.T) {
	s := newLoginTestServices(t)
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.UserRepositoryWebhookURL = ""
	})

	c := newFixCtx(http.MethodGet, "/api/anonymous.kuboard.cn/v4/login-config")
	s.getLoginConfig(context.Background(), c)

	body := string(c.Response.Body())
	if strings.Contains(body, "userRespositoryWebhookUrl") {
		t.Fatalf("未配置 webhook 时该键不应出现（原版 NON_NULL 省略 null 字段）：%s", body)
	}
}

// TestGetLoginConfigIncludesConfiguredWebhookURL 配置了 URL 时该键必须出现且值一致。
func TestGetLoginConfigIncludesConfiguredWebhookURL(t *testing.T) {
	const hook = "https://hook.example.cn/spi"
	s := newLoginTestServices(t)
	setLoginTestConfig(t, s, func(cfg *sysconf.ConfigLogin) {
		cfg.UserRepositoryWebhookURL = hook
	})

	c := newFixCtx(http.MethodGet, "/api/anonymous.kuboard.cn/v4/login-config")
	s.getLoginConfig(context.Background(), c)

	body := string(c.Response.Body())
	if !strings.Contains(body, hook) {
		t.Fatalf("已配置 webhook 时响应里应含 %q：%s", hook, body)
	}
}
