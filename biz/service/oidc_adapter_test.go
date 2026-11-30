package service

// OIDC IdP 专属适配层单测（对应原版 adapter/ 包 + IdpAdapterRegistry 选择语义）。
//
// 覆盖：
//
//	① registry 选择表：11 个 flavor → 各 adapter；AUTH0 / 未知 / 空 → Generic 回退；
//	② detectFlavor 子串推断表（顺序敏感）；
//	③ 差异行为钉测：AzureAd 覆写 buildEndSessionUrl、Authing 覆写 normalizeUsername；
//	④ default 归一：buildEndSessionUrl / normalizeAmr / normalizeUsername / postProcessClaims；
//	⑤ 登录路径接线取证（复用 oidc_gate_test.go 的假 IdP 脚手架）：
//	   oidcVerifyIDToken 产出的 claims 已过 registry 归一。
//
// 验证边界：无真实 IdP 可对拍，以上为源码级 + 单测取证，无 E2E。

import (
	"slices"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// allOidcFlavors 覆盖 IdpFlavor 枚举全部 11 值。
var allOidcFlavors = []oidcIdpFlavor{
	oidcFlavorGeneric, oidcFlavorKeycloak, oidcFlavorAuthing, oidcFlavorAliyunIdaas,
	oidcFlavorTencentCiam, oidcFlavorAzureAd, oidcFlavorOkta, oidcFlavorAuth0,
	oidcFlavorGitlab, oidcFlavorWecom, oidcFlavorFeishu,
}

// TestOidcIdpAdapterRegistrySelectsByFlavor 固化 IdpAdapterRegistry#get 选择表：
// 已注册 flavor ⇒ 对应 adapter；AUTH0（原版无 Auth0Adapter）/ 未知 / 空 ⇒ 回退 Generic。
func TestOidcIdpAdapterRegistrySelectsByFlavor(t *testing.T) {
	r := newOidcIdpAdapterRegistry()
	cases := []struct {
		flavor oidcIdpFlavor
		want   oidcIdpFlavor
	}{
		{oidcFlavorGeneric, oidcFlavorGeneric},
		{oidcFlavorKeycloak, oidcFlavorKeycloak},
		{oidcFlavorAuthing, oidcFlavorAuthing},
		{oidcFlavorAzureAd, oidcFlavorAzureAd},
		{oidcFlavorOkta, oidcFlavorOkta},
		{oidcFlavorAliyunIdaas, oidcFlavorAliyunIdaas},
		{oidcFlavorTencentCiam, oidcFlavorTencentCiam},
		{oidcFlavorGitlab, oidcFlavorGitlab},
		{oidcFlavorWecom, oidcFlavorWecom},
		{oidcFlavorFeishu, oidcFlavorFeishu},
		// AUTH0 在枚举里但原版没有 Auth0Adapter ⇒ getOrDefault 回退 Generic。
		{oidcFlavorAuth0, oidcFlavorGeneric},
		{oidcIdpFlavor("UNKNOWN_FLAVOR"), oidcFlavorGeneric},
		{"", oidcFlavorGeneric},
	}
	for _, tc := range cases {
		got := r.get(tc.flavor)
		if got == nil {
			t.Fatalf("get(%q) = nil，期望非空 adapter", tc.flavor)
		}
		if got.flavor() != tc.want {
			t.Errorf("get(%q).flavor() = %q, want %q", tc.flavor, got.flavor(), tc.want)
		}
	}
	// 覆写方必须落到具体类型（否则差异行为静默丢失）。
	if _, ok := r.get(oidcFlavorAzureAd).(oidcAzureAdAdapter); !ok {
		t.Errorf("AZURE_AD 未落到 oidcAzureAdAdapter（差异行为会丢失）")
	}
	if _, ok := r.get(oidcFlavorAuthing).(oidcAuthingAdapter); !ok {
		t.Errorf("AUTHING 未落到 oidcAuthingAdapter（差异行为会丢失）")
	}
	// 回退方必须是 Generic。
	for _, fl := range []oidcIdpFlavor{oidcFlavorAuth0, oidcIdpFlavor("UNKNOWN_FLAVOR"), ""} {
		if _, ok := r.get(fl).(oidcGenericAdapter); !ok {
			t.Errorf("flavor %q 未回退到 oidcGenericAdapter", fl)
		}
	}
}

// TestOidcDetectFlavor 固化 OidcProviderRegistry#detectFlavor 的子串推断表（顺序敏感）。
func TestOidcDetectFlavor(t *testing.T) {
	cases := []struct {
		issuer string
		want   oidcIdpFlavor
	}{
		// 未命中任何关键字 / 空 issuer ⇒ GENERIC。
		{"", oidcFlavorGeneric},
		{"https://sso.example.com/realms/prod", oidcFlavorGeneric},
		// KEYCLOAK：keycloak / redhat-sso。
		{"http://keycloak:8080/realms/demo", oidcFlavorKeycloak},
		{"https://sso.redhat-sso.example.com/auth", oidcFlavorKeycloak},
		// AUTHING。
		{"https://cn.authing.co/oidc", oidcFlavorAuthing},
		// ALIYUN_IDAAS：aliyun / idaas。
		{"https://idp.aliyun.com/oidc", oidcFlavorAliyunIdaas},
		{"https://idaas.example.com/oidc", oidcFlavorAliyunIdaas},
		// TENCENT_CIAM：tencent / ciam.tencent。
		{"https://ciam.tencent.com/oidc", oidcFlavorTencentCiam},
		// AZURE_AD：microsoftonline / azure / windows.net / entra。
		{"https://login.microsoftonline.com/tenant/v2.0", oidcFlavorAzureAd},
		{"https://entra.example.com/oidc", oidcFlavorAzureAd},
		{"https://sts.windows.net/tenant/", oidcFlavorAzureAd},
		{"https://login.azure.com/oidc", oidcFlavorAzureAd},
		// OKTA：okta / oktapreview。
		{"https://dev-123.okta.com/oauth2/default", oidcFlavorOkta},
		{"https://example.oktapreview.com/oauth2/default", oidcFlavorOkta},
		// GITLAB。
		{"https://gitlab.example.com/oauth/oidc", oidcFlavorGitlab},
		// WECOM：work.weixin / weixin / wecom。
		{"https://work.weixin.qq.com/cia/oidc", oidcFlavorWecom},
		{"https://sso.example.com/wecom", oidcFlavorWecom},
		// FEISHU：feishu / larksuite。
		{"https://open.feishu.cn/open-apis/authen/v1", oidcFlavorFeishu},
		{"https://example.larksuite.com/oidc", oidcFlavorFeishu},
		// 顺序敏感：keycloak 排在 azure 之前 ⇒ 先命中先返回。
		{"https://keycloak.microsoftonline.com/realms/x", oidcFlavorKeycloak},
	}
	for _, tc := range cases {
		if got := oidcDetectFlavor(tc.issuer); got != tc.want {
			t.Errorf("oidcDetectFlavor(%q) = %q, want %q", tc.issuer, got, tc.want)
		}
	}
}

// TestOidcGenericBuildEndSessionURL 钉住 default 拼法（对齐 IdpAdapter#buildEndSessionUrl）：
// 全参数、endPoint 已带 "?"、post_logout/state 为空省略、query 编码口径。
func TestOidcGenericBuildEndSessionURL(t *testing.T) {
	generic := oidcGenericAdapter{}
	cases := []struct {
		name     string
		endPoint string
		hint     string
		post     string
		state    string
		want     string
	}{
		{
			name:     "全参数",
			endPoint: "https://idp.example.com/logout",
			hint:     "hint-1",
			post:     "https://kp.example.com/login",
			state:    "st-1",
			want: "https://idp.example.com/logout?id_token_hint=hint-1" +
				"&post_logout_redirect_uri=https%3A%2F%2Fkp.example.com%2Flogin&state=st-1",
		},
		{
			name:     "endPoint 已带 ? 则用 & 追加",
			endPoint: "https://idp.example.com/logout?foo=1",
			hint:     "hint-1",
			post:     "https://kp.example.com/login",
			state:    "st-1",
			want: "https://idp.example.com/logout?foo=1&id_token_hint=hint-1" +
				"&post_logout_redirect_uri=https%3A%2F%2Fkp.example.com%2Flogin&state=st-1",
		},
		{
			name:     "post_logout 为空则省略",
			endPoint: "https://idp.example.com/logout",
			hint:     "hint-1",
			want:     "https://idp.example.com/logout?id_token_hint=hint-1",
		},
		{
			name:     "state 为空则省略",
			endPoint: "https://idp.example.com/logout",
			hint:     "hint-1",
			post:     "https://kp.example.com/login",
			want: "https://idp.example.com/logout?id_token_hint=hint-1" +
				"&post_logout_redirect_uri=https%3A%2F%2Fkp.example.com%2Flogin",
		},
		{
			name:     "query 编码对齐 URLEncoder（空格→+、/→%2F）",
			endPoint: "https://idp.example.com/logout",
			hint:     "a+b c/d",
			want:     "https://idp.example.com/logout?id_token_hint=a%2Bb+c%2Fd",
		},
	}
	for _, tc := range cases {
		got := generic.buildEndSessionURL(tc.endPoint, tc.hint, tc.post, tc.state)
		if got != tc.want {
			t.Errorf("%s: buildEndSessionURL() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestOidcAzureAdBuildEndSessionURL 钉住 Azure AD 覆写差异（对齐 AzureAdAdapter.java）：
// 只拼 id_token_hint，忽略 post_logout_redirect_uri / state——与 Generic 形成可断言的差异。
func TestOidcAzureAdBuildEndSessionURL(t *testing.T) {
	azure := oidcAzureAdAdapter{}
	generic := oidcGenericAdapter{}
	const (
		endPoint = "https://login.microsoftonline.com/common/oauth2/v2.0/logout"
		hint     = "hint-1"
		post     = "https://kp.example.com/login"
		state    = "st-1"
	)
	got := azure.buildEndSessionURL(endPoint, hint, post, state)
	want := endPoint + "?id_token_hint=" + hint
	if got != want {
		t.Fatalf("AzureAd buildEndSessionURL() = %q, want %q", got, want)
	}
	if strings.Contains(got, "post_logout") || strings.Contains(got, "state=") {
		t.Fatalf("Azure AD 登出 URL 不应带 post_logout/state: %q", got)
	}
	// 与 Generic 对拍：同一输入下两者必须不同（差异行为存在性证明）。
	if genericURL := generic.buildEndSessionURL(endPoint, hint, post, state); genericURL == got {
		t.Fatalf("AzureAd 与 Generic 拼法相同，覆写丢失: %q", got)
	}
	// endPoint 已带 "?" ⇒ "&" 追加。
	if got2 := azure.buildEndSessionURL(endPoint+"?foo=1", hint, "", ""); got2 != endPoint+"?foo=1&id_token_hint="+hint {
		t.Fatalf("AzureAd 带 ? 的 endPoint 拼接 = %q 不符合预期", got2)
	}
}

// TestOidcAdapterNormalizeAmr 钉住 default 归一（对齐 IdpAdapter#normalizeAmr）：
// nil ⇒ nil；小写化；空串过滤。
func TestOidcAdapterNormalizeAmr(t *testing.T) {
	base := oidcBaseAdapter{}
	if got := base.normalizeAmr(nil); got != nil {
		t.Errorf("normalizeAmr(nil) = %v, want nil", got)
	}
	got := base.normalizeAmr([]string{"MFA", "Otp", "", "PWD"})
	want := []string{"mfa", "otp", "pwd"}
	if !slices.Equal(got, want) {
		t.Errorf("normalizeAmr = %v, want %v", got, want)
	}
	if got := base.normalizeAmr([]string{"", ""}); len(got) != 0 {
		t.Errorf("全空输入应得空表, got %v", got)
	}
	// registry 透传：flavor 不影响 default 结果（无 adapter 覆写 normalizeAmr）。
	cfg := &sysconf.ConfigLogin{OidcIssuerURI: "https://dev-1.okta.com"}
	if got := oidcAdapters.normalizeAmr(cfg, []string{"MFA"}); !slices.Equal(got, []string{"mfa"}) {
		t.Errorf("registry.normalizeAmr = %v, want [mfa]", got)
	}
	// cfg 为 nil（原版 provider == null ⇒ GENERIC）不 panic。
	if got := oidcAdapters.normalizeAmr(nil, []string{"MFA"}); !slices.Equal(got, []string{"mfa"}) {
		t.Errorf("registry.normalizeAmr(nil cfg) = %v, want [mfa]", got)
	}
}

// TestOidcAdapterNormalizeUsername 钉住 default 归一（对齐 IdpAdapter#normalizeUsername）。
func TestOidcAdapterNormalizeUsername(t *testing.T) {
	base := oidcBaseAdapter{}
	cases := []struct {
		name     string
		username string
		sub      string
		want     string
	}{
		{"username 非空则保留", "alice", "sub-1", "alice"},
		{"username 为空回退 sub", "", "sub-1", "sub-1"},
		{"全空原样返回", "", "", ""},
		{"sub 为空时不用 sub 兜底", "alice", "", "alice"},
	}
	for _, tc := range cases {
		if got := base.normalizeUsername("preferred_username", tc.username, tc.sub); got != tc.want {
			t.Errorf("%s: normalizeUsername = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestOidcAuthingNormalizeUsernameMatchesGeneric 对拍 Authing 覆写与 default 的等价性
// （原版覆写是防御性分支，所有输入组合结果相同——如实钉住，防止后续误改引入行为漂移）。
func TestOidcAuthingNormalizeUsernameMatchesGeneric(t *testing.T) {
	generic := oidcGenericAdapter{}
	authing := oidcAuthingAdapter{}
	claims := []string{"preferred_username", "nickname", "", "UPN"}
	users := []string{"", "alice"}
	subs := []string{"", "sub-1"}
	for _, claim := range claims {
		for _, user := range users {
			for _, sub := range subs {
				got := authing.normalizeUsername(claim, user, sub)
				want := generic.normalizeUsername(claim, user, sub)
				if got != want {
					t.Errorf("Authing(claim=%q,user=%q,sub=%q) = %q, 与 default %q 不等价",
						claim, user, sub, got, want)
				}
			}
		}
	}
	// 覆写分支的直接行为：自定义 claim + username 非空 ⇒ 原样保留。
	if got := authing.normalizeUsername("nickname", "alice", "sub-1"); got != "alice" {
		t.Errorf("自定义 claim 分支 = %q, want alice", got)
	}
	// 默认 claim 落 default ⇒ 空 username 回退 sub。
	if got := authing.normalizeUsername("preferred_username", "", "sub-1"); got != "sub-1" {
		t.Errorf("preferred_username 分支 = %q, want sub-1", got)
	}
}

// TestOidcAdapterPostProcessClaimsNoop 固化扩展点语义：原版所有 adapter 均未覆写
// postProcessClaims（恒 no-op），registry 对每个 flavor 调用都不得改变 claims。
func TestOidcAdapterPostProcessClaimsNoop(t *testing.T) {
	r := newOidcIdpAdapterRegistry()
	for _, fl := range allOidcFlavors {
		c := &oidcClaims{Subject: "sub-1", Username: "alice", Amr: []string{"mfa"}}
		r.get(fl).postProcessClaims(c)
		if c.Subject != "sub-1" || c.Username != "alice" || !slices.Equal(c.Amr, []string{"mfa"}) {
			t.Errorf("flavor %q 的 postProcessClaims 改变了 claims: %+v", fl, c)
		}
	}
	// registry 透传含 nil cfg（原版 provider == null ⇒ GENERIC）不 panic。
	oidcAdapters.postProcessClaims(nil, &oidcClaims{Username: "alice"})
}

// TestOidcAdapterRegistryNormalizeUsername 透传测试：claim 取自配置，
// nil cfg 不 panic 且空 username 仍回退 sub。
func TestOidcAdapterRegistryNormalizeUsername(t *testing.T) {
	cfg := &sysconf.ConfigLogin{
		OidcIssuerURI:     "https://cn.authing.co/oidc",
		OidcUsernameClaim: "preferred_username",
	}
	if got := oidcAdapters.normalizeUsername(cfg, "alice", "sub-1"); got != "alice" {
		t.Errorf("normalizeUsername(alice) = %q, want alice", got)
	}
	if got := oidcAdapters.normalizeUsername(cfg, "", "sub-1"); got != "sub-1" {
		t.Errorf("normalizeUsername(空 username) = %q, want sub-1", got)
	}
	if got := oidcAdapters.normalizeUsername(nil, "", "sub-1"); got != "sub-1" {
		t.Errorf("normalizeUsername(nil cfg) = %q, want sub-1", got)
	}
}

// TestOidcVerifyIDTokenNormalizesAmrThroughAdapter 接线取证：
// 登录路径 oidcVerifyIDToken 产出的 amr 必须已过 registry 归一（大写 → 小写、空串过滤），
// 否则 MFA 门禁的 oidcMfaAmrValues（小写键）会把 ["MFA"] 误判成「不含 MFA factor」。
func TestOidcVerifyIDTokenNormalizesAmrThroughAdapter(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-amr"
	idp.extraClaims["amr"] = []string{"MFA", "OTP", "", "PWD"}
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	discovery, err := svc.oidcDiscover()
	if err != nil {
		t.Fatalf("discovery 失败: %v", err)
	}
	claims, err := svc.oidcVerifyIDToken(idp.signIDToken(t), idp.nonce, true, discovery)
	if err != nil {
		t.Fatalf("oidcVerifyIDToken 失败: %v", err)
	}
	want := []string{"mfa", "otp", "pwd"}
	if !slices.Equal(claims.Amr, want) {
		t.Fatalf("claims.Amr = %v, want %v（registry 归一未生效）", claims.Amr, want)
	}
}

// TestOidcVerifyIDTokenUsernameFallbackThroughAdapter 接线取证：
// preferred_username 缺失/为空时 normalizeUsername 的 sub 兜底经 adapter 生效。
func TestOidcVerifyIDTokenUsernameFallbackThroughAdapter(t *testing.T) {
	idp := newOidcFakeIdP(t)
	idp.nonce = "nonce-uname"
	idp.extraClaims["preferred_username"] = ""
	svc := newOidcTestServices(t, oidcTestConfig(idp.server.URL, []string{oidcTestOrigin}))
	discovery, err := svc.oidcDiscover()
	if err != nil {
		t.Fatalf("discovery 失败: %v", err)
	}
	claims, err := svc.oidcVerifyIDToken(idp.signIDToken(t), idp.nonce, true, discovery)
	if err != nil {
		t.Fatalf("oidcVerifyIDToken 失败: %v", err)
	}
	if claims.Username != "oidc-sub-1" {
		t.Fatalf("claims.Username = %q, want oidc-sub-1（sub 兜底未生效）", claims.Username)
	}
}
