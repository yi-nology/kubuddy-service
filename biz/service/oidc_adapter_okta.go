package service

// OktaAdapter：对齐原版 adapter/OktaAdapter.java——只声明 flavor，无差异注入。

type oidcOktaAdapter struct{ oidcBaseAdapter }

func (oidcOktaAdapter) flavor() oidcIdpFlavor { return oidcFlavorOkta }
