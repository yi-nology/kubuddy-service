package service

// OIDC IdP 专属适配层（对齐原版 cn.kuboard.auth.oidc.adapter 包）。
//
// 原版 IdpFlavor 共 11 值（GENERIC + 10 个专属），adapter 类共 10 个：
// 除 Generic 外有 9 个专属 adapter，其中只有两个注入了真实差异行为——
//
//	AzureAdAdapter 覆写 buildEndSessionUrl（Azure AD 登出 URL 只带 id_token_hint）；
//	AuthingAdapter  覆写 normalizeUsername（用户名归一按 usernameClaim 分支）；
//
// 其余 7 个专属 adapter 只声明 flavor（纯标记，供注册表选择与后续扩展）。
// AUTH0 在枚举里但**没有** adapter 类 ⇒ registry 查表 miss ⇒ 回退 Generic
//（对齐 IdpAdapterRegistry#get 的 getOrDefault(genericAdapter)）。
//
// 设计原则：adapter 只注入差异（登出 URL 拼法 / claims 归一规则），
// discovery、PKCE、token 交换、JWKS 验签等公共流程全部复用 oidc_impl.go 的
// Generic 实现，不复制十份流程。
//
// 验证边界：无真实 IdP 可对拍，本轮为源码级移植 + 单测取证。

import (
	"net/url"
	"strings"

	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// oidcIdpFlavor 对齐原版枚举 IdpFlavor（provider/IdpFlavor.java，11 值）。
// 用字符串底层类型便于在测试里表达「未知 flavor」并断言回退语义。
type oidcIdpFlavor string

const (
	oidcFlavorGeneric     oidcIdpFlavor = "GENERIC"
	oidcFlavorKeycloak    oidcIdpFlavor = "KEYCLOAK"
	oidcFlavorAuthing     oidcIdpFlavor = "AUTHING"
	oidcFlavorAliyunIdaas oidcIdpFlavor = "ALIYUN_IDAAS"
	oidcFlavorTencentCiam oidcIdpFlavor = "TENCENT_CIAM"
	oidcFlavorAzureAd     oidcIdpFlavor = "AZURE_AD"
	oidcFlavorOkta        oidcIdpFlavor = "OKTA"
	oidcFlavorAuth0       oidcIdpFlavor = "AUTH0"
	oidcFlavorGitlab      oidcIdpFlavor = "GITLAB"
	oidcFlavorWecom       oidcIdpFlavor = "WECOM"
	oidcFlavorFeishu      oidcIdpFlavor = "FEISHU"
)

// oidcIdpAdapter 对齐原版 IdpAdapter 接口。
//
// Java 的 default 方法在 Go 里用「接口 + oidcBaseAdapter 内嵌」表达：
// 专属 adapter 内嵌 base 即获得默认实现，只覆写自己关心的那一两个方法。
type oidcIdpAdapter interface {
	// flavor 返回该 adapter 对应的 IdpFlavor（对齐 IdpAdapter#flavor）。
	flavor() oidcIdpFlavor
	// buildEndSessionURL 拼 IdP 登出跳转 URL（对齐 IdpAdapter#buildEndSessionUrl）。
	buildEndSessionURL(endPoint, idTokenHint, postLogoutRedirectURI, state string) string
	// normalizeAmr 归一 amr 声明（对齐 IdpAdapter#normalizeAmr：小写化 + 过滤空串）。
	normalizeAmr(amr []string) []string
	// normalizeUsername 归一用户名（对齐 IdpAdapter#normalizeUsername）。
	// usernameClaim 供覆写方（Authing）判定分支；原版从 provider.getUsernameClaim() 取。
	normalizeUsername(usernameClaim, username, sub string) string
	// postProcessClaims 是 claims 后处理扩展点（对齐 IdpAdapter#postProcessClaims）。
	// 原版所有 adapter 均未覆写（且 OidcClaims 是不可变 record ⇒ 恒为 no-op），
	// 这里保留同名扩展点并传指针，便于后续注入差异。
	postProcessClaims(claims *oidcClaims)
}

// oidcBaseAdapter 实现 IdpAdapter 接口的 default 方法
// （对齐 Java interface 的 default 实现，供专属 adapter 内嵌复用）。
type oidcBaseAdapter struct{}

// buildEndSessionURL 对齐 IdpAdapter#buildEndSessionUrl 的逐行语义：
//
//	endPoint 已含 "?" ⇒ 用 "&" 追加（否则 "?"）；
//	依次拼 id_token_hint、post_logout_redirect_uri（非空才带）、state（非空才带）。
func (oidcBaseAdapter) buildEndSessionURL(endPoint, idTokenHint, postLogoutRedirectURI, state string) string {
	var sb strings.Builder
	sb.WriteString(endPoint)
	if strings.Contains(endPoint, "?") {
		sb.WriteString("&")
	} else {
		sb.WriteString("?")
	}
	sb.WriteString("id_token_hint=")
	sb.WriteString(oidcEncodeQuery(idTokenHint))
	if postLogoutRedirectURI != "" {
		sb.WriteString("&post_logout_redirect_uri=")
		sb.WriteString(oidcEncodeQuery(postLogoutRedirectURI))
	}
	if state != "" {
		sb.WriteString("&state=")
		sb.WriteString(oidcEncodeQuery(state))
	}
	return sb.String()
}

// oidcEncodeQuery 对齐 IdpAdapter#encodeQuery（URLEncoder + UTF-8）。
// Go 用 stdlib url.QueryEscape：空格同样编码为 '+'；唯一差异是 '*'（Java 保留、
// Go 编码为 %2A），而本函数的入参（JWT、URL-safe 随机串、origin）字符集不含 '*'，
// 行为等价。
func oidcEncodeQuery(v string) string {
	return url.QueryEscape(v)
}

// normalizeAmr 对齐 IdpAdapter#normalizeAmr：
// nil ⇒ nil；逐项转小写（对齐 toLowerCase(Locale.ROOT)）；过滤空串。
//
// 为什么必须归一：MFA 门禁的 oidcMfaAmrValues 是小写键，
// IdP 若回 ["MFA"] 不归一就会被误判成「不含 MFA factor」。
func (oidcBaseAdapter) normalizeAmr(amr []string) []string {
	if amr == nil {
		return nil
	}
	out := make([]string, 0, len(amr))
	for _, s := range amr {
		s = strings.ToLower(s)
		if s == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// normalizeUsername 对齐 IdpAdapter#normalizeUsername 的 default 实现：
// username 非空 ⇒ 用 username；否则 sub 非空 ⇒ 用 sub；否则原样返回 username。
// usernameClaim 在 default 实现里不参与判定（仅覆写方使用），故参数名用 _。
func (oidcBaseAdapter) normalizeUsername(_, username, sub string) string {
	if username != "" {
		return username
	}
	if sub != "" {
		return sub
	}
	return username
}

// postProcessClaims 对齐 IdpAdapter#postProcessClaims 的 default 空实现。
func (oidcBaseAdapter) postProcessClaims(*oidcClaims) {}

// oidcIdpAdapterRegistry 对齐原版 IdpAdapterRegistry（Spring @Service +
// @PostConstruct 装配 flavor → adapter 映射）。
type oidcIdpAdapterRegistry struct {
	adapters map[oidcIdpFlavor]oidcIdpAdapter
	generic  oidcIdpAdapter
}

// oidcAdapters 是进程内注册表单例（原版由 Spring 容器装配，映射内容在 init 期固定，
// 并发只读故无需加锁）。
var oidcAdapters = newOidcIdpAdapterRegistry()

// newOidcIdpAdapterRegistry 逐项对齐 IdpAdapterRegistry#init 的注册清单。
// AUTH0 故意不注册：原版同样没有 Auth0Adapter，查表 miss 后回退 Generic。
func newOidcIdpAdapterRegistry() *oidcIdpAdapterRegistry {
	generic := oidcGenericAdapter{}
	r := &oidcIdpAdapterRegistry{
		adapters: map[oidcIdpFlavor]oidcIdpAdapter{},
		generic:  generic,
	}
	r.adapters[oidcFlavorGeneric] = generic
	r.adapters[oidcFlavorKeycloak] = oidcKeycloakAdapter{}
	r.adapters[oidcFlavorAuthing] = oidcAuthingAdapter{}
	r.adapters[oidcFlavorAzureAd] = oidcAzureAdAdapter{}
	r.adapters[oidcFlavorOkta] = oidcOktaAdapter{}
	r.adapters[oidcFlavorAliyunIdaas] = oidcAliyunIdaasAdapter{}
	r.adapters[oidcFlavorTencentCiam] = oidcTencentCiamAdapter{}
	r.adapters[oidcFlavorGitlab] = oidcGitlabAdapter{}
	r.adapters[oidcFlavorWecom] = oidcWeComAdapter{}
	r.adapters[oidcFlavorFeishu] = oidcFeishuAdapter{}
	return r
}

// get 对齐 IdpAdapterRegistry#get 的查表语义：
// flavor 为空（原版 provider.getFlavor() == null）⇒ 视为 GENERIC；
// 查表 miss（AUTH0 / 未来新增 flavor）⇒ 回退 Generic（对齐 getOrDefault）。
func (r *oidcIdpAdapterRegistry) get(flavor oidcIdpFlavor) oidcIdpAdapter {
	if flavor == "" {
		flavor = oidcFlavorGeneric
	}
	if a, ok := r.adapters[flavor]; ok {
		return a
	}
	return r.generic
}

// getForConfig 对齐原版 registry.get(provider) 的调用形态：
// flavor 由 ConfigLogin.oidcIssuerUri 子串推断（对齐 OidcProviderRegistry
// #toTransientProvider 装配 provider 时的 detectFlavor 调用点）。
// cfg 为 nil（原版 provider == null）⇒ GENERIC。
func (r *oidcIdpAdapterRegistry) getForConfig(cfg *sysconf.ConfigLogin) oidcIdpAdapter {
	if cfg == nil {
		return r.get(oidcFlavorGeneric)
	}
	return r.get(oidcDetectFlavor(cfg.OidcIssuerURI))
}

// normalizeAmr 透传（对齐 IdpAdapterRegistry#normalizeAmr）。
func (r *oidcIdpAdapterRegistry) normalizeAmr(cfg *sysconf.ConfigLogin, amr []string) []string {
	return r.getForConfig(cfg).normalizeAmr(amr)
}

// normalizeUsername 透传（对齐 IdpAdapterRegistry#normalizeUsername）。
// usernameClaim 从 cfg 取（原版由 adapter 自己读 provider.getUsernameClaim()）；
// cfg 为 nil 时 claim 视为空串，与原版 getFlavor()==null ⇒ GENERIC 的兜底一致。
func (r *oidcIdpAdapterRegistry) normalizeUsername(cfg *sysconf.ConfigLogin, username, sub string) string {
	claim := ""
	if cfg != nil {
		claim = cfg.OidcUsernameClaim
	}
	return r.getForConfig(cfg).normalizeUsername(claim, username, sub)
}

// postProcessClaims 透传（对齐 IdpAdapterRegistry#postProcessClaims）。
func (r *oidcIdpAdapterRegistry) postProcessClaims(cfg *sysconf.ConfigLogin, claims *oidcClaims) {
	r.getForConfig(cfg).postProcessClaims(claims)
}

// oidcDetectFlavor 对齐 OidcProviderRegistry#detectFlavor：
// 按 issuerUri 小写后的**子串**顺序判定 flavor（顺序敏感，先命中先返回）。
// 未命中任何关键字 ⇒ GENERIC；issuer 为空（原版 issuerUri == null）⇒ GENERIC。
func oidcDetectFlavor(issuerURI string) oidcIdpFlavor {
	lower := strings.ToLower(issuerURI)
	switch {
	case strings.Contains(lower, "keycloak"), strings.Contains(lower, "redhat-sso"):
		return oidcFlavorKeycloak
	case strings.Contains(lower, "authing"):
		return oidcFlavorAuthing
	case strings.Contains(lower, "aliyun"), strings.Contains(lower, "idaas"):
		return oidcFlavorAliyunIdaas
	case strings.Contains(lower, "tencent"), strings.Contains(lower, "ciam.tencent"):
		return oidcFlavorTencentCiam
	case strings.Contains(lower, "microsoftonline"), strings.Contains(lower, "azure"),
		strings.Contains(lower, "windows.net"), strings.Contains(lower, "entra"):
		return oidcFlavorAzureAd
	case strings.Contains(lower, "okta"), strings.Contains(lower, "oktapreview"):
		return oidcFlavorOkta
	case strings.Contains(lower, "gitlab"):
		return oidcFlavorGitlab
	case strings.Contains(lower, "work.weixin"), strings.Contains(lower, "weixin"),
		strings.Contains(lower, "wecom"):
		return oidcFlavorWecom
	case strings.Contains(lower, "feishu"), strings.Contains(lower, "larksuite"):
		return oidcFlavorFeishu
	default:
		return oidcFlavorGeneric
	}
}
