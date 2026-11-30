package service

// FeishuAdapter：对齐原版 adapter/FeishuAdapter.java——只声明 flavor，无差异注入。

type oidcFeishuAdapter struct{ oidcBaseAdapter }

func (oidcFeishuAdapter) flavor() oidcIdpFlavor { return oidcFlavorFeishu }
