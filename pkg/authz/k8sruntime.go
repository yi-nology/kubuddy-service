package authz

import (
	"fmt"
	"strings"
)

// JavaSplit 模拟 Java 的 String.split("/")。
//
// ⚠️ **Java 的 split 会丢弃尾部空串**，而 Go 的 strings.Split 会保留。
//
//	"/k8s-api/c/".split("/")   ⇒ ["", "k8s-api", "c"]        （长度 3）
//	strings.Split("/k8s-api/c/", "/") ⇒ ["", "k8s-api", "c", ""]（长度 4）
//
// 这个差异是 k8s-api 边界判定的根因：原版
// KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime 用 Java split，
// 于是 "/k8s-api/c/" 的数组长度是 3（不是 4），落到「段数不足 ⇒ 抛异常 ⇒ 500 白标」；
// 而 Go 侧若保留空串会误判成长度 4，进入下一分支 ⇒ 403/404/500 全错。
func JavaSplit(path string) []string {
	parts := strings.Split(path, "/")
	// 丢弃尾部空串（Java 语义），但保留前导空串（Java 也保留）。
	end := len(parts)
	for end > 0 && parts[end-1] == "" {
		end--
	}
	return parts[:end]
}

// AnalyzeK8sRuntime 忠实移植原版
// KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime 中
// pathPattern.startsWith("/k8s-api/") / "/k8s-ws/" / "/k8s-proxy/" 分支。
//
// 与原版的逐步对应：
//
//	splicedPathx = pathPattern.split("/")              ⇒ JavaSplit
//	apiResource.setCluster(splicedPathx[2].split("\\.")[0])
//	if splicedPathx[3].equals("api")    { ... }
//	else if splicedPathx[3].equals("apis") { ... }
//	// 其余（version/healthz/openapi/**/** 等）：resource 保持 null
//	if (apiResource.getResource() == null) setAcceptable(false)
//
// 最后一条是关键：**尾段不是 api/apis 时，原版把 acceptable 置为 false**，
// 于是 KuboardAuthorizationManagerUrl.checkAuthority 走
// 「Deny → CustomAccessDeniedHandler → 403 不支持此类请求URL」。
//
// 段数不足（< 4）时原版会抛 ArrayIndexOutOfBounds（被 catch 成
// KuboardException 500），这里用 err 表达，由调用方渲染 500 白标。
func AnalyzeK8sRuntime(method, pathPattern string) (*ApiResource, error) {
	r := &ApiResource{Path: pathPattern, Acceptable: true}

	parts := JavaSplit(pathPattern)
	// parts[0]="" parts[1]="k8s-api"/"k8s-ws"/"k8s-proxy" parts[2]=cluster
	if len(parts) < 4 {
		return nil, fmt.Errorf("analyzePathPatternAtRuntime ERROR, %s - %s", method, pathPattern)
	}
	r.Cluster = strings.Split(parts[2], ".")[0]
	// 原版默认 group=null；只有显式 setGroup 才非 null。
	r.GroupUnset = true

	switch parts[3] {
	case "api":
		r.Group = ""
		r.GroupUnset = false
		if len(parts) == 4 || len(parts) == 5 {
			r.Verb = VerbList
			return r, nil
		}
		switch parts[5] {
		case "namespaces":
			if len(parts) <= 7 {
				r.ScopeType = ScopeCluster
				r.Resource = "namespaces"
				r.ContainsUID = len(parts) == 7
				if r.ContainsUID {
					r.UID = parts[6]
				}
			} else {
				r.ScopeType = ScopeNamespace
				r.Resource = parts[7]
				r.Namespace = parts[6]
				r.ContainsUID = len(parts) >= 9
				if r.ContainsUID {
					r.UID = parts[8]
				}
				if len(parts) >= 10 {
					r.Resource = parts[7] + "/" + parts[9]
				}
			}
		case "watch":
			r.Acceptable = false
		default:
			r.ScopeType = ScopeCluster
			r.Resource = parts[5]
			r.ContainsUID = len(parts) == 7
			if r.ContainsUID {
				r.UID = parts[6]
			}
		}
		verb, err := MapMethodToVerb(method, r.ContainsUID)
		if err != nil {
			return nil, err
		}
		r.Verb = verb

	case "apis":
		if len(parts) == 4 {
			// 原版此时尚未 setGroup ⇒ group 仍为 null
			return r, nil
		}
		r.Group = parts[4]
		r.GroupUnset = false
		if len(parts) < 6 {
			return nil, fmt.Errorf("Kuboard doesnot proxy this url %s", pathPattern)
		}
		if len(parts) == 6 {
			r.Verb = VerbList
			return r, nil
		}
		switch parts[6] {
		case "namespaces":
			// 原版此处直接取 splicedPathx[8]/[7] ⇒ 段数不足时抛
			// ArrayIndexOutOfBounds ⇒ 被 catch (Throwable) 包成
			// KuboardException(500, "analyzePathPatternAtRuntime ERROR, ...")。
			// Go 侧原先无守卫 ⇒ 直接 panic（落到 Hertz recovery ⇒ 500 但**空响应体**，
			// 与原版的 KuboardResponse 信封形态不一致）。2026-11-21 补守卫。
			if len(parts) < 9 {
				return nil, analyzeError(method, pathPattern)
			}
			r.ScopeType = ScopeNamespace
			r.Resource = parts[8]
			r.Namespace = parts[7]
			r.ContainsUID = len(parts) >= 10
			if r.ContainsUID {
				r.UID = parts[9]
			}
			if len(parts) >= 11 {
				r.Resource = parts[8] + "/" + parts[10]
			}
		case "watch":
			r.Acceptable = false
		default:
			r.ScopeType = ScopeCluster
			r.Resource = parts[6]
			// 原版：containsUidxxx = splicedPathx.length > 7（≥8 段即算带 uid），
			// 不是「恰好 8 段」⇒ 9 段以上（deployments/nginx/scale 等子资源）
			// 原版判 containsUid=true（GET⇒get），Go 原先判 false（GET⇒list），
			// 动词在 get/list 间互换 ⇒ 双向误判。2026-11-21 订正。
			r.ContainsUID = len(parts) >= 8
			if r.ContainsUID {
				r.UID = parts[7]
			}
		}
		verb, err := MapMethodToVerb(method, r.ContainsUID)
		if err != nil {
			return nil, err
		}
		r.Verb = verb

	default:
		// 尾段既非 api 也非 apis（version/healthz/openapi/**/** 等）：
		// 原版 resource 保持 null ⇒ 最后 setAcceptable(false)
		// ⇒ 403 不支持此类请求URL。
		r.Acceptable = false
		return r, nil
	}

	// 原版末尾：resource 为 null ⇒ acceptable=false
	if r.Resource == "" {
		r.Acceptable = false
	}
	return r, nil
}
