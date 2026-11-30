package service

// KeycloakAdapter：对齐原版 adapter/KeycloakAdapter.java——只声明 flavor，
// 无差异注入（Keycloak 走标准 OIDC 流程与 default claims 归一）。

type oidcKeycloakAdapter struct{ oidcBaseAdapter }

func (oidcKeycloakAdapter) flavor() oidcIdpFlavor { return oidcFlavorKeycloak }
