package service

// WeComAdapter：对齐原版 adapter/WeComAdapter.java——只声明 flavor，无差异注入。

type oidcWeComAdapter struct{ oidcBaseAdapter }

func (oidcWeComAdapter) flavor() oidcIdpFlavor { return oidcFlavorWecom }
