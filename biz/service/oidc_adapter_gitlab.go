package service

// GitLabAdapter：对齐原版 adapter/GitLabAdapter.java——只声明 flavor，无差异注入。

type oidcGitlabAdapter struct{ oidcBaseAdapter }

func (oidcGitlabAdapter) flavor() oidcIdpFlavor { return oidcFlavorGitlab }
