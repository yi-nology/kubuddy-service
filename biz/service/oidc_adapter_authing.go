package service

// AuthingAdapter：对齐原版 adapter/AuthingAdapter.java——**覆写 normalizeUsername**：
// usernameClaim 不是 "preferred_username" 且 username 非空 ⇒ 直接用 username；
// 否则走 default（username 空则回退 sub）。
//
// 忠实性说明：该覆写在**所有输入组合下与 default 结果等价**
//（username 非空时两分支都返回 username；为空时两分支都落到 sub 兜底），
// 属原版的防御性分支。这里保留覆写以忠实原版结构，并用
// TestOidcAuthingNormalizeUsernameMatchesGeneric 对拍钉住等价性，
// 后续 Authing 若演进特例只需改这一处。

type oidcAuthingAdapter struct{ oidcBaseAdapter }

func (oidcAuthingAdapter) flavor() oidcIdpFlavor { return oidcFlavorAuthing }

// normalizeUsername 对齐原版覆写：claim 是默认的 preferred_username 时
// 不做特判，直接落 default；自定义 claim 且 username 非空时原样保留。
func (a oidcAuthingAdapter) normalizeUsername(usernameClaim, username, sub string) string {
	if username != "" && usernameClaim != "preferred_username" {
		return username
	}
	return a.oidcBaseAdapter.normalizeUsername(usernameClaim, username, sub)
}
