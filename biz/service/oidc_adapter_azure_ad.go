package service

import "strings"

// AzureAdAdapter：对齐原版 adapter/AzureAdAdapter.java——**覆写 buildEndSessionUrl**：
// Azure AD 的 end_session_endpoint 只接受 id_token_hint，原版只拼这一个参数，
// 不带 post_logout_redirect_uri / state（与 Generic 的全参数拼法形成差异）。

type oidcAzureAdAdapter struct{ oidcBaseAdapter }

func (oidcAzureAdAdapter) flavor() oidcIdpFlavor { return oidcFlavorAzureAd }

// buildEndSessionURL 逐行对齐原版覆写：
// endPoint 已含 "?" ⇒ "&" 追加（否则 "?"），只接 id_token_hint，忽略其余两参。
func (oidcAzureAdAdapter) buildEndSessionURL(endPoint, idTokenHint, _, _ string) string {
	var sb strings.Builder
	sb.WriteString(endPoint)
	if strings.Contains(endPoint, "?") {
		sb.WriteString("&")
	} else {
		sb.WriteString("?")
	}
	sb.WriteString("id_token_hint=")
	sb.WriteString(oidcEncodeQuery(idTokenHint))
	return sb.String()
}
