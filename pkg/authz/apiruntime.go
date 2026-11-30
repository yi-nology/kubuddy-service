package authz

import (
	"fmt"
	"strings"
)

// AnalyzeK8sApi 忠实移植原版
// KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime 中
// pathPattern.startsWith("/api/") 分支。
//
// 与原版的逐步对应：
//
//	setScopeType(kuboard)
//	splicedPath = pathPattern.split("/")            ⇒ JavaSplit
//	if (splicedPath.length < 5) { setAcceptable(false); return; }
//	if ("mcp.kuboard.cn".equals(splicedPath[2]) && "change-plans".equals(splicedPath[4])) {
//	    group="mcp.kuboard.cn"; resource="plans"; containsUid=length>=6 && !splicedPath[5].isEmpty();
//	    verb = POST ? (containsUid?update:create) : DELETE?delete : GET?(containsUid?get:list) : (PUT|PATCH)?update : throw
//	    return;
//	}
//	if ("cluster-cache".equals(splicedPath[4])) {
//	    group="cluster.kuboard.cn"; resource="cluster-cache"; verb=list; return;
//	}
//	containsUid = splicedPath.length > 5
//	group = splicedPath[2]; resource = splicedPath[4]
//	if (splicedPath.length > 6) resource = splicedPath[4] + "/" + splicedPath[6]
//	verb = mapKuboardMethodToVerb(method, containsUid)
//
// ⚠️ 原版整段被 catch (Throwable) 包住 ⇒ 任何异常（含数组越界、
//
//	不支持的 Method）统一变成 KuboardException(500,
//	"analyzePathPatternAtRuntime ERROR, {method} - {path}")，
//	由框架层渲染成 500 白标。本函数以 err 表达同一含义。
//
// ⚠️ containsUid 在 mcp 特例里用的是「length>=6 且第 6 段非空」，
//
//	与通用分支的「length>5」**不同**（中间出现 "/​/" 时通用分支仍算 true）。
//	原版两处口径本就不同，此处逐条照搬。
func AnalyzeK8sApi(method, pathPattern string) (*ApiResource, error) {
	r := &ApiResource{Path: pathPattern, Acceptable: true, ScopeType: ScopeKuboard}

	parts := JavaSplit(pathPattern)
	// parts[0]="" parts[1]="api" parts[2]=group parts[3]=v4 parts[4]=resource
	if len(parts) < 5 {
		r.Acceptable = false
		return r, nil
	}

	group := parts[2]
	resource := parts[4]

	// mcp.kuboard.cn/change-plans 特例
	if group == "mcp.kuboard.cn" && resource == "change-plans" {
		r.Group = "mcp.kuboard.cn"
		r.Resource = "plans"
		containsUID := len(parts) >= 6 && parts[5] != ""
		r.ContainsUID = containsUID
		if containsUID {
			r.UID = parts[5]
		}
		verb, err := mcpChangePlanVerb(method, containsUID)
		if err != nil {
			return nil, analyzeError(method, pathPattern)
		}
		r.Verb = verb
		return r, nil
	}

	// cluster-cache 特例
	if resource == "cluster-cache" {
		r.Group = "cluster.kuboard.cn"
		r.Resource = "cluster-cache"
		r.Verb = VerbList
		return r, nil
	}

	containsUID := len(parts) > 5
	r.ContainsUID = containsUID
	if containsUID {
		r.UID = parts[5]
	}
	r.Group = group
	r.Resource = resource
	if len(parts) > 6 {
		r.Resource = resource + "/" + parts[6]
	}
	verb, err := MapMethodToVerb(method, containsUID)
	if err != nil {
		return nil, analyzeError(method, pathPattern)
	}
	r.Verb = verb
	return r, nil
}

// mcpChangePlanVerb 对齐原版 mcp.kuboard.cn/change-plans 分支的动词口径。
//
// 与通用 mapKuboardMethodToVerb 的唯一差异：**POST** 在带 uid 时是 update、
// 不带 uid 时才是 create（通用分支 POST 恒为 create）。
func mcpChangePlanVerb(method string, containsUID bool) (Verb, error) {
	switch strings.ToUpper(method) {
	case "POST":
		if containsUID {
			return VerbUpdate, nil
		}
		return VerbCreate, nil
	case "DELETE":
		return VerbDelete, nil
	case "GET":
		if containsUID {
			return VerbGet, nil
		}
		return VerbList, nil
	case "PUT", "PATCH":
		return VerbUpdate, nil
	default:
		return "", fmt.Errorf("不支持的 HTTP Method: %s", method)
	}
}

// analyzeError 对齐原版 catch (Throwable) 的统一错误文案。
func analyzeError(method, pathPattern string) error {
	return fmt.Errorf("analyzePathPatternAtRuntime ERROR, %s - %s", method, pathPattern)
}
