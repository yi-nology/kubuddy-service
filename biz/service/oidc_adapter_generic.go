package service

// GenericAdapter：对齐原版 adapter/GenericAdapter.java——只声明 flavor，
// 行为全部来自 IdpAdapter 的 default 方法（无任何差异注入），
// 是 registry 查表 miss 时的兜底 adapter。

type oidcGenericAdapter struct{ oidcBaseAdapter }

func (oidcGenericAdapter) flavor() oidcIdpFlavor { return oidcFlavorGeneric }
