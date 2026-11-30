package service

// TencentCiamAdapter：对齐原版 adapter/TencentCiamAdapter.java——只声明 flavor，无差异注入。

type oidcTencentCiamAdapter struct{ oidcBaseAdapter }

func (oidcTencentCiamAdapter) flavor() oidcIdpFlavor { return oidcFlavorTencentCiam }
