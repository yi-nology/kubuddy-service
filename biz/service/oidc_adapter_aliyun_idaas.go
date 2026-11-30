package service

// AliyunIdaasAdapter：对齐原版 adapter/AliyunIdaasAdapter.java——只声明 flavor，无差异注入。

type oidcAliyunIdaasAdapter struct{ oidcBaseAdapter }

func (oidcAliyunIdaasAdapter) flavor() oidcIdpFlavor { return oidcFlavorAliyunIdaas }
