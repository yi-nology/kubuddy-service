// 审计事件写入 —— 对齐原 cn.kuboard.audit.filter.AuditFilter + AuditLogDbAppender。
//
// 原链路：AuditFilter(order=100, /api/* + /k8s-api/*，在 Security 之后) 收集
// AuditEventEntry → auditLogger → AuditLogDbAppender.append（同步）→ 按月分表
// kb_audit_event_<yyyyMM>。Go 侧等价：挂在 NewAuth 之后的 Hertz 中间件，
// 同步写库；写失败仅记日志（对齐原版 catch Throwable）。
//
// isPassed 门（原 AuditFilter.isPassed）：scopeType 解析不出 ⇒ 不审计；
// 规则命中且 action=block ⇒ **排除**；不命中任何规则 ⇒ 审计。
//
// ⚠️ 已知近似：原版 AuditFilter 在 DispatcherServlet 之前 ⇒ 404/405 也被审计
// （orig 库 404 行实证）；Go 挂在 NewAuth 之后 ⇒ contract 闸拦下的 401/405
// 不经过本中间件；404（NoRoute 走全链）仍会审计。
package service

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/oekit/authx/uidgen"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/timertask/local"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// auditAppName 对齐 spring.application.name（orig 库实测 app_name）。
const auditAppName = "KuboardServer"

// auditHostName 进程启动时取一次（对齐 AuditFilter 构造器；失败值对齐原版 typo）。
var auditHostName = func() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "Unkown" //nolint:misspell // 对齐原版 typo
	}
	return h
}()

// NewAudit 审计写入中间件（挂 NewAuth 之后、static 之前）。
func (s *Services) NewAudit() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/k8s-api/") {
			c.Next(ctx)
			return
		}
		reqTime := time.Now()
		c.Next(ctx)
		// 原为 shouldLog/write 各解析一遍（正则 3 次 + 路径切分 2 次）；
		// 解析是 (path,method) 纯函数 ⇒ cfg 门后求一次、两处共用。
		cfg := s.Conf.LoadConfigAudit()
		if !cfg.EnableDatabaseLogger {
			return
		}
		p := parseAudit(path, string(c.Request.Header.Method()))
		if p.scope == "" {
			// 对齐 isPassed 第一步：scopeType 解析不出 ⇒ 不审计
			return
		}
		if !auditIsPassed(cfg, p.scope, p.group, p.resource, p.clusterID, p.namespace, p.verb) {
			return
		}
		s.auditWrite(ctx, c, reqTime, p)
	}
}

// auditParsed 是一次请求的路径/方法解析结果。
type auditParsed struct {
	path, method                                 string
	scope, group, resource, clusterID, namespace string
	verb                                         string
	instance                                     *string // 原版 apiResource.getUid()
}

// auditSplitPath 对齐 Java String.split("/") 的边界语义：保留首段空串、
// **丢掉尾随空段**（Java 里 "a/b/".split("/") 得到 ["a","b"]，Go 会多一个 ""）。
//
// 下标口径必须与 Java 完全一致：原版解析全是**定长下标**取值，
// 多一个尾随空段就会让 containsUid 这类「长度相等」判断翻转。
func auditSplitPath(path string) []string {
	segs := strings.Split(path, "/")
	for len(segs) > 0 && segs[len(segs)-1] == "" {
		segs = segs[:len(segs)-1]
	}
	return segs
}

// parseAudit 逐字复刻 KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime
// （cn/kuboard/security/KuboardUrlAnalyzeUtil.java:126-215）。
//
// ★ 为什么必须按下标切分：原版全程用 splitted[i] 定长取值，仅 /k8s-api 的
// 两个 "namespaces" 分支就有 6 个不同下标（namespace=[6]/[7]、
// resource=[7]/[8]、uid=[8]/[9]、子资源=[9]/[10]）。此前的复刻用
// 「前缀 + 偏移量」猜（rest[3]），实测把 deployments 记成 namespaces
// （/k8s-api/{cid}/apis/apps/v1/namespaces/{ns}/deployments 落成
//
//	resource=namespaces、namespace=""）⇒ 修订历史查不到命名空间级工作负载。
//
// 只有 AuditFilter 注册了 /api/* 与 /k8s-api/*
// （cn/kuboard/audit/filter/AuditFilterConfig.java:24），/k8s-proxy 与
// /k8s-ws 不在审计面内 ⇒ 这里不解析它们。
//
// 返回值 scope 为空串 ⇒ 原版 scopeType 未赋值 ⇒ 不落审计行。
func parseAudit(path, method string) auditParsed {
	p := auditParsed{path: path, method: method}
	switch {
	case strings.HasPrefix(path, "/api/"):
		return parseAuditKuboard(p)
	case strings.HasPrefix(path, "/k8s-api/"):
		return parseAuditK8s(p)
	}
	return p
}

// parseAuditKuboard 复刻 /api/ 分支（KuboardUrlAnalyzeUtil.java:131-176）：
// /api/{group}/v4/{resource}[/{uid}][/{sub}]，下标 2/4/5/6。
func parseAuditKuboard(p auditParsed) auditParsed {
	// 原版先把 scopeType 置 kuboard 再校验长度（:132-136）⇒ 段数 <5 的短路径
	// group/resource/verb 全为 null，但**仍然落审计行**（isPassed 只认 scopeType）。
	p.scope = "kuboard"
	segs := auditSplitPath(p.path)
	if len(segs) < 5 {
		p.verb = "" // 原版 verb 未赋值（null），规则匹配按空串走
		return p
	}
	group, resource := segs[2], segs[4]
	if group == "mcp.kuboard.cn" && resource == "change-plans" {
		// 特例（:140-165）：resource 恒 "plans"；且 POST 带 uid ⇒ update
		//（通用口径会给 create），这是唯一 POST 不落 create 的分支。
		containsUID := len(segs) >= 6 && segs[5] != ""
		p.group, p.resource = "mcp.kuboard.cn", "plans"
		if containsUID {
			p.instance = strPtr(segs[5])
		}
		switch p.method {
		case "POST":
			if containsUID {
				p.verb = "update"
			} else {
				p.verb = "create"
			}
		case "DELETE":
			p.verb = "delete"
		case "GET":
			if containsUID {
				p.verb = "get"
			} else {
				p.verb = "list"
			}
		case "PUT", "PATCH":
			p.verb = "update"
		default:
			// 原版此处 KbAssert/throw（KuboardException 500）。复刻端只做审计，
			// 不因审计解析失败把请求打 500 ⇒ 记原方法名（已在偏差清单记账）。
			p.verb = p.method
		}
		return p
	}
	if resource == "cluster-cache" {
		// 特例（:167-172）**提前 return**：group 改写、verb 恒 list、
		// 不置 containsUid/uid（⇒ instance 为 null 而不是 ""）。
		p.group, p.resource, p.verb = "cluster.kuboard.cn", "cluster-cache", "list"
		return p
	}
	// 通用分支（:174-185）：containsUid = 段数 >5；resource 在段数 >6 时拼子资源。
	containsUID := len(segs) > 5
	p.group, p.resource = group, resource
	if containsUID {
		p.instance = strPtr(segs[5])
	}
	if len(segs) > 6 {
		p.resource = resource + "/" + segs[6]
	}
	p.verb = auditVerbByMethod(p.method, containsUID)
	return p
}

// parseAuditK8s 复刻 /k8s-api/ 分支（KuboardUrlAnalyzeUtil.java:186-215）。
//
//	/k8s-api/{cid}/api/v1/...            下标 2/3/4(v1)  5/6/7/8/9
//	/k8s-api/{cid}/apis/{group}/v1/...   下标 2/3/4/6      7/8/9/10/11
//
// 与原版一致的几处「怪」语义（照抄）：
//   - 段数不够（/api 分支 len==4/5、apis 分支 len==4/6）⇒ 提前 return，
//     scopeType 未赋值 ⇒ **不审计**（原版还额外 5xx/500，见偏差清单）；
//   - 第 3 段既不是 api 也不是 apis ⇒ scopeType 未赋值 ⇒ 不审计；
//   - "watch" 段 ⇒ acceptable=false，scopeType 不赋值 ⇒ 不审计；
//   - core 组集群级子资源（/api/v1/nodes/{n}/status）走 else 分支时
//     containsUid 判的是「段数 ==7」⇒ 子资源请求的 verb 会退化成 list。
func parseAuditK8s(p auditParsed) auditParsed {
	segs := auditSplitPath(p.path)
	if len(segs) < 4 {
		// 原版此处 splitted[3] 越界 ⇒ 被 catch 成 KuboardException(500)。
		// 复刻端不审计即可（/k8s-api/{cid} 这类路径本来也没有内容）。
		return p
	}
	// 原版 cluster = splitted[2].split("\.")[0]：兼容 {cid}.{domain} 形式。
	p.clusterID = strings.Split(segs[2], ".")[0]
	switch segs[3] {
	case "api":
		return parseAuditK8sCore(p, segs)
	case "apis":
		return parseAuditK8sGroups(p, segs)
	}
	// 原版也是先 setCluster 再判 [3] ⇒ cluster 已填但 scopeType 未赋值；
	// scope 为空串时调用方整条丢弃，这些残留字段不会落库。
	return p
}

// parseAuditK8sCore 复刻 core 组（/k8s-api/{cid}/api/v1/...，:189-231）。
func parseAuditK8sCore(p auditParsed, segs []string) auditParsed {
	// group 恒 ""（core 组）。
	if len(segs) == 4 || len(segs) == 5 {
		// /k8s-api/{cid}/api 与 /k8s-api/{cid}/api/v1：原版置 verb=list 后
		// 提前 return，scopeType 未赋值 ⇒ 不审计。
		return p
	}
	switch segs[5] {
	case "namespaces":
		if len(segs) <= 7 {
			// /api/v1/namespaces[/{ns}]：集群级资源，instance 取 ns 段
			p.scope = "cluster"
			p.resource = "namespaces"
			if len(segs) == 7 {
				p.instance = strPtr(segs[6])
			}
			p.verb = auditVerbByMethod(p.method, len(segs) == 7)
			return p
		}
		// /api/v1/namespaces/{ns}/{res}[/{uid}][/{sub}]：命名空间级
		p.scope = "namespace"
		p.namespace = segs[6]
		p.resource = segs[7]
		if len(segs) >= 9 {
			p.instance = strPtr(segs[8])
		}
		if len(segs) >= 10 {
			p.resource = segs[7] + "/" + segs[9]
		}
		p.verb = auditVerbByMethod(p.method, len(segs) >= 9)
		return p
	case "watch":
		// acceptable=false ⇒ 不审计（watch 是长连接，不计入审计）。
		return p
	}
	// 集群级资源：/api/v1/{res}[/{uid}]（子资源不参与 containsUid 判定，照抄）
	p.scope = "cluster"
	p.resource = segs[5]
	if len(segs) == 7 {
		p.instance = strPtr(segs[6])
	}
	p.verb = auditVerbByMethod(p.method, len(segs) == 7)
	return p
}

// parseAuditK8sGroups 复刻分组组（/k8s-api/{cid}/apis/{g}/{v}/...，:232-270）。
func parseAuditK8sGroups(p auditParsed, segs []string) auditParsed {
	if len(segs) == 4 || len(segs) == 6 {
		// /apis 与 /apis/{g}/{v}：原版提前 return，scopeType 未赋值 ⇒ 不审计
		return p
	}
	if len(segs) < 6 {
		return p // 原版此处抛 BadGateway(502)；复刻端不审计
	}
	p.group = segs[4]
	switch segs[6] {
	case "namespaces":
		// /apis/{g}/{v}/namespaces/{ns}/{res}[/{uid}][/{sub}]：命名空间级
		p.scope = "namespace"
		p.namespace = segs[7]
		p.resource = segs[8]
		if len(segs) >= 10 {
			p.instance = strPtr(segs[9])
		}
		if len(segs) >= 11 {
			p.resource = segs[8] + "/" + segs[10]
		}
		p.verb = auditVerbByMethod(p.method, len(segs) >= 10)
		return p
	case "watch":
		return p
	}
	// 集群级资源：/apis/{g}/{v}/{res}[/{uid}]，containsUid = 段数 >7
	p.scope = "cluster"
	p.resource = segs[6]
	if len(segs) > 7 {
		p.instance = strPtr(segs[7])
	}
	p.verb = auditVerbByMethod(p.method, len(segs) > 7)
	return p
}

// auditVerbByMethod 对齐 mapKuboardMethodToVerb（KuboardUrlAnalyzeUtil.java:32-40）：
// GET 按 containsUid 分 get/list，POST=create、PUT/PATCH=update、DELETE=delete。
//
// ⚠️ 与上游的唯一偏差：上游对未知方法（HEAD/OPTIONS）抛 KuboardException(500)
// ⇒ 请求直接失败、且**不落审计行**；复刻端只做审计，记原方法名。
func auditVerbByMethod(method string, containsUID bool) string {
	switch method {
	case "GET":
		if containsUID {
			return "get"
		}
		return "list"
	case "POST":
		return "create"
	case "PUT", "PATCH":
		return "update"
	case "DELETE":
		return "delete"
	}
	return method
}

// auditIsPassed 对齐 isPassed 规则遍历：命中 block ⇒ 排除；命中非 block ⇒ 审计；
// 不命中 ⇒ 审计。
func auditIsPassed(cfg *sysconf.ConfigAudit, scope, group, resource, clusterID, namespace, verb string) bool {
	contains := func(list []string, v string) bool {
		for _, x := range list {
			if x == "*" || x == v {
				return true
			}
		}
		return false
	}
	switch scope {
	case "kuboard":
		for _, r := range cfg.KubuddyRules {
			if auditResourceMatched(r.APIGroup, r.Resources, group, resource) && contains(r.Verbs, verb) {
				return r.Action != sysconf.ConfigAuditActionBlock
			}
		}
	case "cluster":
		for _, r := range cfg.ClusterRules {
			if r.Clusters == nil {
				continue
			}
			if !contains(r.Clusters, clusterID) {
				continue
			}
			if auditResourceMatched(r.APIGroup, nil, group, resource) && contains(r.Verbs, verb) {
				return r.Action != sysconf.ConfigAuditActionBlock
			}
		}
	case "namespace":
		for _, r := range cfg.NamespaceRules {
			if r.Cluster == "" || (r.Cluster != "*" && r.Cluster != clusterID) {
				continue
			}
			if r.Namespaces == nil {
				if r.Cluster != "*" {
					continue
				}
			} else if !contains(r.Namespaces, namespace) {
				continue
			}
			if auditResourceMatched(r.APIGroup, r.Resources, group, resource) && contains(r.Verbs, verb) {
				return r.Action != sysconf.ConfigAuditActionBlock
			}
		}
	}
	return true
}

// auditResourceMatched 对齐 resourceMatched：group 通配/相等；core 组 "" 与 "api" 等价。
func auditResourceMatched(ruleGroup string, ruleResources []string, group, resource string) bool {
	groupMatched := ruleGroup == "*" || ruleGroup == group || (group == "" && ruleGroup == "api")
	if !groupMatched {
		return false
	}
	if ruleResources == nil {
		return ruleGroup == "*"
	}
	for _, r := range ruleResources {
		if r == "*" || r == resource {
			return true
		}
	}
	return false
}

// auditWrite 收集字段并同步写库（失败仅记日志，对齐原版 catch Throwable）。
func (s *Services) auditWrite(ctx context.Context, c *app.RequestContext, reqTime time.Time, p auditParsed) {
	path, method := p.path, p.method
	scope, group, resource, clusterID, namespace := p.scope, p.group, p.resource, p.clusterID, p.namespace
	verb := p.verb

	entry := &db.TableAuditEvent{
		ID:        authNextUid(),
		RequestID: string(c.Response.Header.Peek("Kb-Request-Id")),
		AppName:   auditAppName,
		HostName:  strPtr(auditHostName),
		Method:    strPtr(method),
		Verb:      strPtr(verb),
		ScopeType: strPtr(scope),
		APIGroup:  strPtr(group),
		Resource:  strPtr(resource),
		ClusterID: strPtr(clusterID),
		Namespace: strPtr(namespace),
	}
	// 匿名（如 login）：对齐 Java——AnonymousAuthenticationToken 也构建 reader ⇒
	// user_id="anonymousUser"、user_name="unkownUser"（typo 对齐）、source 默认 "dao"；
	// login 请求随后在 reqBody 分支被查库结果覆盖（见 auditLoginFill）。
	userID, userName, userSource := "anonymousUser", "unkownUser", "dao" //nolint:misspell
	if u := auth.FromContext(ctx); u != nil {
		userID, userName = u.ID, u.Username
		if u.Source != "" {
			userSource = u.Source
		}
	}
	entry.UserID = strPtr(userID)
	entry.UserName = strPtr(userName)
	entry.UserSource = strPtr(userSource)
	// access_key_id：对齐原版 AuditFilter:96-103 + AuditAccessKeyResolver:14-31——
	// 每请求解析 Authorization（Bearer <AK>.<SK> 取点号前段）或 Kb-Access-Key 头并落库。
	// ⚠️ 普通 JWT 也会按同规则取到 header 段（原版就这样，哪怕像 bug，照抄）。
	if ak := auditResolveAccessKey(
		string(c.Request.Header.Peek("Authorization")),
		string(c.Request.Header.Peek("Kb-Access-Key"))); ak != "" {
		entry.AccessKeyID = strPtr(ak)
	}
	entry.UserAgent = strPtr(string(c.Request.Header.UserAgent()))
	entry.RemoteIP = strPtr(auditRemoteIP(c))
	entry.Instance = p.instance
	entry.RequestURI = strPtr(auditFullURL(c, path))
	entry.ReqTime = &reqTime

	reqBody, respBody := s.auditBodies(c, path, scope, group, resource, verb)
	if path == "/api/login.kuboard.cn/v4/login" {
		s.auditLoginFill(entry, reqBody)
	}
	// cd 域（变更下发）用**请求体**覆盖作用域字段（对齐 AuditFilter:134-141）：
	// /api/cd.kuboard.cn/v4/{update-image-tag,restart-workload} 的 URL 里没有
	// 任何作用域信息，不覆盖则审计行的 cluster_id/namespace/instance 全空 ⇒
	// revision-history 按 {cluster,namespace,resource,name} 查不到这些变更。
	if scope == "kuboard" && group == "cd.kuboard.cn" {
		auditCDFill(entry, reqBody)
	}
	entry.ReqBody = zlibCompress(reqBody)
	entry.RespBody = zlibCompress(respBody)

	respTime := time.Now()
	entry.RespTime = &respTime
	dur := respTime.Sub(reqTime).Milliseconds()
	entry.Duration = &dur
	st := c.Response.Header.StatusCode()
	entry.Status = &st

	s.auditExtractUID(c, entry, scope, method, path)

	if err := s.auditInsert(entry); err != nil {
		logx.Warn("审计事件写入失败", "path", path, "err", err)
	}
}

// auditWriteWsDeniedEvent 写一条「WebSocket 拒绝访问」的审计事件。
//
// 对齐原版：
//   - cn/kuboard/k8s/websocket/K8sLogWebSocket.java:452-468 logAuditEvent()
//   - cn/kuboard/k8s/websocket/K8sExecWebSocket.java:327-349 logAuditEvent(...)
//
// 两处都在**拒绝连接**时落审计（不只是放行时）：
// resource=pods/log|pods/exec、clusterId、namespace、instance=podName、
// method="GET"、verb=get、status=403、reqTime/respTime/duration。
//
// ⚠️ 这两个服务跑在 :19095 的**标准库 http.Server** 上，与 Hertz 的
// NewAudit() 中间件（依赖 app.RequestContext）不通 ⇒ 需要一个
// 不依赖 RequestContext 的入口。
//
// ⚠️ 审计的 verb 与**授权**动词不同：原版 exec 的授权动词是 create，
// 但审计条目里写的是 get（K8sExecWebSocket.java:337）——照抄。
func (s *Services) auditWriteWsDeniedEvent(userID, userName, userSource, resource, clusterID, namespace, instance string, status int, reqTime time.Time, respMsg string) {
	// 审计是**尽力而为**的旁路：写失败绝不能把请求带崩（原版 AuditFilter 也是
	// catch 住异常继续）。这里显式 recover，覆盖 DDL/驱动层的 panic。
	defer func() {
		if rec := recover(); rec != nil {
			logx.Warn("审计事件写入 panic", "resource", resource, "panic", rec)
		}
	}()
	entry := &db.TableAuditEvent{
		ID:         authNextUid(),
		RequestID:  response.NewRequestID(),
		AppName:    auditAppName,
		HostName:   strPtr(auditHostName),
		Method:     strPtr("GET"),
		Verb:       strPtr("get"),
		ScopeType:  strPtr("namespace"),
		APIGroup:   strPtr(""),
		Resource:   strPtr(resource),
		ClusterID:  strPtr(clusterID),
		Namespace:  strPtr(namespace),
		UserID:     strPtr(userID),
		UserName:   strPtr(userName),
		UserSource: strPtr(userSource),
		Instance:   strPtr(instance),
		ReqTime:    &reqTime,
	}
	if respMsg != "" {
		entry.RespBody = zlibCompress([]byte(respMsg))
	}
	respTime := time.Now()
	entry.RespTime = &respTime
	dur := respTime.Sub(reqTime).Milliseconds()
	entry.Duration = &dur
	entry.Status = &status
	if err := s.auditInsert(entry); err != nil {
		logx.Warn("审计事件写入失败", "resource", resource, "err", err)
	}
}

// auditWriteMfaEvent 对齐原版 MfaEnrollmentService.writeAuditEvent
// （auth/mfa/MfaEnrollmentService.java:258-285；四个调用点 :105 绑定 / :132 解绑 /
// :177 重生成恢复码 / :227 管理员重置）：MFA 的**请求内副作用**不在 AuditFilter
// 的请求级审计覆盖面里，必须由业务侧自写一条 kb_audit_event 行。
//
// 字段口径与原版逐项一致：scope_type=kuboard、method=verb 名、status=200、
// instance=明细文案、req/resp 同刻、duration=0；user 三元组取当前认证上下文
// （原版从 SecurityContextHolder 取，读不到就不写这些列）。
func (s *Services) auditWriteMfaEvent(ctx context.Context, apiGroup, resource, verb, instance string) {
	// 尽力而为：写失败/DDL panic 绝不能把业务请求带崩（原版 catch Throwable 后 warn）。
	defer func() {
		if rec := recover(); rec != nil {
			logx.Warn("MFA 审计事件写入 panic", "instance", instance, "panic", rec)
		}
	}()
	status := http.StatusOK
	reqTime := time.Now()
	entry := &db.TableAuditEvent{
		ID:        authNextUid(),
		RequestID: response.NewRequestID(),
		AppName:   auditAppName,
		HostName:  strPtr(auditHostName),
		Method:    strPtr(verb),
		Verb:      strPtr(verb),
		ScopeType: strPtr("kuboard"),
		APIGroup:  strPtr(apiGroup),
		Resource:  strPtr(resource),
		Instance:  strPtr(instance),
		Status:    &status,
		ReqTime:   &reqTime,
	}
	respTime := time.Now()
	entry.RespTime = &respTime
	var dur int64
	entry.Duration = &dur
	if u := auth.FromContext(ctx); u != nil {
		entry.UserID = strPtr(u.ID)
		entry.UserName = strPtr(u.Username)
		src := u.Source
		if src == "" {
			src = "dao"
		}
		entry.UserSource = strPtr(src)
	}
	if err := s.auditInsert(entry); err != nil {
		logx.Warn("MFA 审计事件写入失败", "instance", instance, "err", err)
	}
}

// auditBodies 抓取请求/响应体（仅 text/json CT；含脱敏，对齐 AuditFilter 两段逻辑）。
func (s *Services) auditBodies(c *app.RequestContext, path, scope, group, resource, verb string) (reqBody, respBody []byte) {
	reqCT := string(c.Request.Header.ContentType())
	respCT := string(c.Response.Header.ContentType())
	reqText := strings.Contains(reqCT, "text") || strings.Contains(reqCT, "json")
	respText := strings.Contains(respCT, "text") || strings.Contains(respCT, "json")

	if reqText {
		reqBody = append([]byte(nil), c.Request.Body()...)
		switch {
		case path == "/api/login.kuboard.cn/v4/login":
			var obj map[string]any
			// ⚠️ body 是 JSON **null** 时 json.Unmarshal **不报错**，但 obj 仍是 nil
			// ⇒ 直接写 obj["password"] 会 panic（assignment to entry in nil map）。
			// 审计中间件跑在 handler **之前** ⇒ 整个请求变 500（恢复中间件的 KuboardResponse），
			// 与原版的登录端点白标 500 逐字节不符 ⇒ 这里必须同时判 nil。
			if json.Unmarshal(reqBody, &obj) == nil && obj != nil {
				obj["password"] = "<encrpyted>" //nolint:misspell // 对齐原版 typo
				reqBody = jsonMarshalNoEscape(obj)
			}
		case path == "/api/config.kuboard.cn/v4/backup":
			reqBody = []byte("<config-snapshot>")
		// 对齐 AuditFilter:120-131：cluster.kuboard.cn 的 create 请求中，resource 为
		// "cluster" 或 "cluster/ping-apiserver" 才脱敏 spec.importSecretInfo。
		// ⚠️ 段数 >6 时原版把 resource 拼成 "cluster/{子段}"（KuboardUrlAnalyzeUtil:180-182）
		// ⇒ 旧解析器产出的裸 "ping-apiserver" 永远不会命中，脱敏形同失效。
		case scope == "kuboard" && group == "cluster.kuboard.cn" && verb == "create" &&
			(resource == "cluster" || resource == "cluster/ping-apiserver"):
			var obj map[string]any
			if json.Unmarshal(reqBody, &obj) == nil {
				if spec, ok := obj["spec"].(map[string]any); ok {
					spec["importSecretInfo"] = "<encrypted>"
				}
				reqBody = jsonMarshalNoEscape(obj)
			}
		}
	}

	grabResp := scope == "kuboard" || verb != "get" && verb != "list"
	if respText && grabResp {
		if v, ok := c.Get(response.AuditRespBodyKey); ok {
			if b, ok2 := v.([]byte); ok2 {
				respBody = append([]byte(nil), b...)
			}
		}
		switch {
		case path == "/api/login.kuboard.cn/v4/login":
			var obj map[string]any
			if json.Unmarshal(respBody, &obj) == nil {
				if data, ok := obj["data"].(map[string]any); ok {
					data["accessToken"] = "<encrypted>"
				}
				respBody = jsonMarshalNoEscape(obj)
			}
		case path == "/api/config.kuboard.cn/v4/backup":
			respBody = []byte("<config-snapshot>")
		case strings.HasPrefix(path, "/api/login.kuboard.cn/v4/user-key-secret") && verb == "get":
			// 对齐原版 AuditFilter:183-192：GET user-key-secret/{uid} 的
			// data.spec.secret 掩成原版占位串（原版拼写 typo，照抄，见下行）//nolint:misspell
			// 否则密钥明文进审计表。
			// 与原版的唯一差别：原版 spec 为 null 会 NPE 冲掉审计，这里判空兜底。
			var obj map[string]any
			if json.Unmarshal(respBody, &obj) == nil {
				if data, ok := obj["data"].(map[string]any); ok {
					if spec, ok := data["spec"].(map[string]any); ok {
						spec["secret"] = "<encrpyted>" //nolint:misspell // 对齐原版 typo
					}
				}
				respBody = jsonMarshalNoEscape(obj)
			}
		}
	}
	return reqBody, respBody
}

// auditFullURL 对齐 getFullUrl：login-update-password 的 query 脱敏。
func auditFullURL(c *app.RequestContext, path string) string {
	if path == "/api/login.kuboard.cn/v4/login-update-password" {
		return path + "?password=<encrypted>"
	}
	if qs := string(c.Request.QueryString()); qs != "" {
		return path + "?" + qs
	}
	return path
}

// auditRemoteIP 对齐 getRemoteIp：XFF 首段 → 代理头 → ClientIP。
func auditRemoteIP(c *app.RequestContext) string {
	for _, h := range []string{"X-Forwarded-For", "Proxy-Client-IP", "WL-Proxy-Client-IP"} {
		v := string(c.Request.Header.Peek(h))
		if v != "" && v != "unknown" {
			return strings.TrimSpace(strings.Split(v, ",")[0])
		}
	}
	return c.ClientIP()
}

// auditCDFill 对齐 AuditFilter:134-141：cd 域名下用请求体覆盖作用域字段
// （cluster / namespace / instance = kind + "/" + name）。
//
// ⚠️ 与上游的偏差：原版对缺字段直接 `.toString()` on null ⇒ NPE ⇒ 该请求
// **不落审计行**（orig 库 202612 里能查到 cluster_id 为 NULL 的 update-image-tag
// 行，说明另有一条内容体不合规的路径）；复刻端逐字段判空、缺哪个不覆盖哪个，
// 宁可留一条字段不全的审计行，也不因审计解析失败丢事件。
func auditCDFill(e *db.TableAuditEvent, reqBody []byte) {
	var obj map[string]any
	if json.Unmarshal(reqBody, &obj) != nil {
		return
	}
	field := func(k string) string {
		v, ok := obj[k]
		if !ok || v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	if v := field("cluster"); v != "" {
		e.ClusterID = strPtr(v)
	}
	if v := field("namespace"); v != "" {
		e.Namespace = strPtr(v)
	}
	if kind, name := field("kind"), field("name"); kind != "" && name != "" {
		e.Instance = strPtr(kind + "/" + name)
	}
}

// auditExtractUID cluster/namespace scope 写方法 + cd 域：从响应提取 uid/instance。
func (s *Services) auditExtractUID(c *app.RequestContext, e *db.TableAuditEvent, scope, method, path string) {
	isCD := strings.HasPrefix(path, "/api/cd.kuboard.cn/")
	if scope == "kuboard" && !isCD {
		return
	}
	if scope != "kuboard" && (method == "GET") {
		return
	}
	var obj map[string]any
	// ⚠️ 不得用 c.Response.Body()——chunked 响应体是 SetBodyStream 流，
	// 中间件后置读取会消费并关闭流 ⇒ 网络层丢 Transfer-Encoding。
	// 用 Emit 写出时存入的 AuditRespBodyKey 旁路捕获。
	var respRaw []byte
	if v, ok := c.Get(response.AuditRespBodyKey); ok {
		if b, ok2 := v.([]byte); ok2 {
			respRaw = b
		}
	}
	if len(respRaw) == 0 || json.Unmarshal(respRaw, &obj) != nil {
		return
	}
	var meta map[string]any
	if isCD {
		// 对齐 AuditFilter:200-207：cd 域只从响应取 data.metadata.uid，
		// **不动 instance**（instance 已由 auditCDFill 按请求体 kind/name 写好）。
		if data, ok := obj["data"].(map[string]any); ok {
			if m, ok2 := data["metadata"].(map[string]any); ok2 {
				if uid, _ := m["uid"].(string); uid != "" {
					e.UID = strPtr(uid)
				}
			}
		}
		return
	}
	meta, _ = obj["metadata"].(map[string]any)
	if meta == nil {
		return
	}
	if uid, _ := meta["uid"].(string); uid != "" {
		e.UID = strPtr(uid)
	}
	if name, _ := meta["name"].(string); name != "" {
		e.Instance = strPtr(name)
	}
}

// jsonMarshalNoEscape 序列化且不做 HTML 转义（Java ObjectMapper 默认不转义 <>&；
// Go json.Marshal 默认转义成 \u003c ⇒ 落库形态不同）。
func jsonMarshalNoEscape(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// zlibCompress zlib 压缩（空输入返回 nil，落库 NULL；对齐 AuditLogUtils.compress 空语义）。
func zlibCompress(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	_, _ = w.Write(src)
	_ = w.Close()
	return buf.Bytes()
}

// auditInsert 按月分表写入（reqTime 决定表名，对齐 AuditLogUtils.getTableName）。
func (s *Services) auditInsert(e *db.TableAuditEvent) error {
	if e.ReqTime == nil {
		return nil
	}
	table := db.AuditEventTableName(*e.ReqTime)
	if err := s.ensureAuditTable(table); err != nil {
		return err
	}
	// ISSUE-27：事件带**跨月唯一**的标识（RFC 4122 v4 UUID），平台拿它做幂等入库的键。
	// 现场生成 ⇒ 不依赖任何跨表状态 ⇒ 天然跨月、跨实例唯一（主键 id 是雪花口径，
	// 多实例下同毫秒同序号会撞，不能当对外标识用）。
	if e.EventID == nil || *e.EventID == "" {
		e.EventID = strPtr(uidgen.UUIDWithHyphen())
	}
	return s.auditInsertRows(table, e)
}

// auditInsertRows 写审计行；遇到「列不存在」时省略该列重试。
//
// 为什么需要兜底：月表是**历史累积**的 —— 本仓历次给审计月表新增的列
// （uid / client_kind / client_name / client_version / session_id / access_key_id /
// session_id_origin / plan_id / plan_step_id / event_id）只进 CREATE TABLE，
// **不会**回填已存在的月表：
//
//	· 回填要么 ALTER 历史表（openGauss / MySQL 5.7 上 ADD COLUMN 会重写整表，
//	  期间阻塞审计写入），要么走逐月手工运维；
//	· 本仓口径是「DDL 只管新建表，存量表靠写入侧兜底」。
//
// 于是老月表缺列时 INSERT 直接报 Unknown column ⇒ 审计事件整条丢失（只留一条 warn）。
// 这里把「缺列」降级成「该列不写」：**事件本身必须落库**，缺的列只是空值。
//
// 性能/日志（ISSUE-154）：存量月表缺列时，旧实现**每条**审计事件都要先撞一次
// Unknown column、记一条 WARN、再省略列重试 ⇒ 一次写入两次 DB 往返 + 每次一条告警。
// 现场（43 环境 kb_audit_event_202612 缺 event_id）实测每条写入都触发。
// 现在把「该表缺哪些列」按表缓存在 Services 上（TTL 见 auditOmitTTL）：
//   - 命中新鲜缓存 ⇒ 直接带 Omit 写入，零失败往返、零告警；
//   - 首次发现缺列才记 WARN；后续同一列降为 Debug；
//   - 缓存过期后重新完整探测一次（运维给老表补列后最多一个 TTL 自愈）。
func (s *Services) auditInsertRows(table string, e *db.TableAuditEvent) error {
	now := time.Now()
	omit, remembered := s.auditCachedOmitColumns(table, now)
	// 最多按「缺列数」重试：每轮至少消掉一列，轮数上限 = 可缺列总数 + 1。
	for range len(auditAdditiveColumns) + 1 {
		q := s.DB.Table(table)
		if len(omit) > 0 {
			q = q.Omit(omit...)
		}
		err := q.Create(e).Error
		if err == nil {
			// 缓存过期后的重新探测成功且无需省略任何列 ⇒ 表已不缺列（或本来就不缺），
			// 清掉旧条目，后续写入走完整列。
			if len(omit) == 0 && len(remembered) > 0 {
				s.dropAuditOmitCache(table)
			}
			return nil
		}
		col, ok := auditMissingColumn(err)
		if !ok || slices.Contains(omit, col) {
			return err
		}
		omit = append(omit, col)
		if !slices.Contains(remembered, col) {
			logx.Warn("审计月表缺列，已省略该列重试", "table", table, "column", col)
		} else {
			logx.Debug("审计月表缺列（缓存复核），已省略该列重试", "table", table, "column", col)
		}
		// 每发现一列就更新缓存：即使后续某列重试失败，已确认缺失的列也不用再撞。
		s.storeAuditOmitColumns(table, omit, now)
	}
	return fmt.Errorf("审计事件写入失败（缺列重试耗尽）: %s", table)
}

// auditOmitTTL 是「某张月表缺哪些列」缓存的有效期。过期后重新完整探测一次，
// 让运维给存量表补列后无需重启即可恢复写满列（最多延迟一个 TTL）。
var auditOmitTTL = 10 * time.Minute

// auditOmitEntry 是单张月表的缺列缓存条目。
type auditOmitEntry struct {
	cols []string
	at   time.Time
}

// auditCachedOmitColumns 读某张表的缺列缓存。
//
// 返回值：omit = 可直接省略的列（仅当缓存新鲜时非空）；remembered = 已确认缺过的列
// （缓存过期时仍返回，用于区分「首次发现」与「复核」的日志级别）。
func (s *Services) auditCachedOmitColumns(table string, now time.Time) (omit, remembered []string) {
	s.auditOmitMu.Lock()
	defer s.auditOmitMu.Unlock()
	ent, ok := s.auditOmitCache[table]
	if !ok {
		return nil, nil
	}
	cp := append([]string(nil), ent.cols...)
	if now.Sub(ent.at) > auditOmitTTL {
		return nil, cp
	}
	return cp, nil
}

// storeAuditOmitColumns 写/刷新某张表的缺列缓存（拷贝入参，避免调用方后续 append 改到缓存）。
func (s *Services) storeAuditOmitColumns(table string, cols []string, now time.Time) {
	s.auditOmitMu.Lock()
	defer s.auditOmitMu.Unlock()
	if s.auditOmitCache == nil {
		s.auditOmitCache = map[string]auditOmitEntry{}
	}
	s.auditOmitCache[table] = auditOmitEntry{cols: append([]string(nil), cols...), at: now}
}

// dropAuditOmitCache 删除某张表的缺列缓存。
func (s *Services) dropAuditOmitCache(table string) {
	s.auditOmitMu.Lock()
	defer s.auditOmitMu.Unlock()
	delete(s.auditOmitCache, table)
}

// auditAdditiveColumns 是本仓历次给审计月表**新增**过的列（存量月表可能缺）。
//
// 用途：缺列兜底时只允许省略这张表里的列 —— 解析出来的列名必须命中它，
// 否则说明错误不是「缺列」（语法错 / 权限错 / 类型错）⇒ 不该盲目重试。
var auditAdditiveColumns = map[string]bool{
	"uid": true, "client_kind": true, "client_name": true, "client_version": true,
	"session_id": true, "access_key_id": true, "session_id_origin": true,
	"plan_id": true, "plan_step_id": true, "event_id": true,
}

// auditMissingColumnPatterns 是各方言「列不存在」错误的文案形态。
//
//	MySQL  : Error 1054 (42S22): Unknown column 'event_id' in 'field list'
//	PG     : ERROR: column "event_id" does not exist (SQLSTATE 42703)
//	sqlite : table kb_audit_event_202612 has no column named event_id
var auditMissingColumnPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)unknown column '([a-z0-9_]+)'`),
	regexp.MustCompile(`(?i)column "([a-z0-9_]+)" does not exist`),
	regexp.MustCompile(`(?i)has no column named ([a-z0-9_]+)`),
}

// auditMissingColumn 从 INSERT 错误里解析出「不存在的列名」。
//
// 只认 auditAdditiveColumns 里的列：其余列名说明不是「缺列」问题（可能是
// 语法错 / 权限错），盲目重试只会把同一个错误重试到耗尽。
func auditMissingColumn(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	msg := err.Error()
	for _, re := range auditMissingColumnPatterns {
		m := re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		if !auditAdditiveColumns[m[1]] {
			return "", false
		}
		return m[1], true
	}
	return "", false
}

// auditEnsureTablesMu 防并发 DDL：锁必须覆盖「读缓存 → DDL → 写缓存」**整段**。
// 旧实现只在读缓存时持锁、Exec 在锁外 ⇒ 两个请求同时 miss 会并发跑 CREATE TABLE，
// PG 下竞态错误（42P07）会被当作真失败返回 ⇒ 该请求的审计事件只记 warn 不落库。
var auditEnsureTablesMu sync.Mutex

// auditEnsureTablesDone 已确认存在的月表集合（进程内缓存，避免每请求 DDL）。
var auditEnsureTablesDone = map[string]bool{}

// auditPGIndexCols 是 PG 分支建表后要补的 12 个二级索引列：
// createTable 的 createIndex×11（仅 postgre 分支，逐字对齐）+ session_id
// （原版单独走 addSessionIdIndex，AuditEventTableOperator:373-404，
// **mysql/postgre 两个分支都建** —— Go 的 MySQL 内联 DDL 本来就有，
// PG 清单此前漏了它）。
// 与 MySQL 分支的差别：原版 PG 的 CREATE TABLE 只有主键，索引要单独建。
var auditPGIndexCols = []string{
	"user_id", "user_name", "verb", "scope_type", "api_group", "resource",
	"cluster_id", "namespace", "instance", "status", "req_time", "session_id",
}

// auditMonthTableExists 判断月表是否已存在（ISSUE-25：只给新建月表加复合索引）。
//
// 与 audit.go 的 auditTableExists **同源**（kubuddy#44）：两边都走
// auditTableExistsSQL + auditUsesPG ⇒ 建表侧与查询侧对「表是否存在」的判断
// 不会分叉（旧实现这一边认方言、另一边不认，PG 上恒为 false）。
//
// 探测失败（方言不支持 information_schema 等）时按「不存在」处理 —— 后果只是
// 多建一条复合索引（幂等），不会造成数据或启动问题。
func (s *Services) auditMonthTableExists(table string) bool {
	var count int64
	err := s.DB.Raw(auditTableExistsSQL(s.auditUsesPG()), table).Scan(&count).Error
	if err != nil {
		return false
	}
	return count > 0
}

// ensureAuditTable 幂等建月表（DDL 与 AuditEventTableOperator 同款）。
//
// 两处对齐原版的关键语义：
//  1. PG 分支把「已存在类错误」当成功（isTableAlreadyExists），并发建表不丢事件；
//  2. PG 建表后补 11 个二级索引（CREATE INDEX IF NOT EXISTS 幂等）。
func (s *Services) ensureAuditTable(table string) error {
	auditEnsureTablesMu.Lock()
	defer auditEnsureTablesMu.Unlock()
	if auditEnsureTablesDone[table] {
		return nil
	}
	pg := s.auditUsesPG()
	var stmt string
	if pg {
		stmt = "CREATE TABLE IF NOT EXISTS " + table + " (" +
			// ISSUE-27：event_id 是跨月唯一的事件标识（平台幂等入库的键）。
			// 只进**新建**表的 DDL；存量月表没有这一列 ⇒ 写入侧缺列兜底
			//（auditInsertWithColumnFallback），不回填历史表（openGauss / MySQL 5.7
			// 上 ADD COLUMN 会重写整表）。
			"id varchar(36) NOT NULL, event_id varchar(36) NULL, request_id varchar(36) NOT NULL, app_name varchar(42) NOT NULL, host_name varchar(128), " +
			"user_id varchar(36), user_name varchar(120), user_agent varchar(512), user_source varchar(10), remote_ip varchar(40), " +
			"verb varchar(64), method varchar(64), scope_type varchar(10), api_group varchar(128), resource varchar(64), " +
			"cluster_id varchar(36), namespace varchar(64), instance TEXT, req_body bytea, resp_body bytea, request_uri TEXT, " +
			"status INT, req_time TIMESTAMP(3) NULL, resp_time TIMESTAMP(3) NULL, duration BIGINT, " +
			"uid varchar(36) NULL, client_kind varchar(32) NULL, client_name varchar(64) NULL, client_version varchar(64) NULL, " +
			"session_id varchar(64) NULL, access_key_id varchar(64) NULL, session_id_origin varchar(128) NULL, " +
			"plan_id varchar(64) NULL, plan_step_id varchar(64) NULL, " +
			"CONSTRAINT " + table + "_PK PRIMARY KEY (id))"
	} else {
		stmt = "CREATE TABLE IF NOT EXISTS `" + table + "` (" +
			// ISSUE-27：event_id 是跨月唯一的事件标识（平台幂等入库的键）。
			// 只进**新建**表的 DDL；存量月表没有这一列 ⇒ 写入侧缺列兜底
			//（auditInsertWithColumnFallback），不回填历史表（openGauss / MySQL 5.7
			// 上 ADD COLUMN 会重写整表）。
			"id varchar(36) NOT NULL, event_id varchar(36) NULL, request_id varchar(36) NOT NULL, app_name varchar(42) NOT NULL, host_name varchar(128), " +
			"user_id varchar(36), user_name varchar(120), user_agent varchar(512), user_source varchar(10), remote_ip varchar(40), " +
			"verb varchar(64), method varchar(64), scope_type varchar(10), api_group varchar(128), resource varchar(64), " +
			"cluster_id varchar(36), namespace varchar(64), instance TEXT, req_body MEDIUMBLOB, resp_body MEDIUMBLOB, request_uri TEXT, " +
			"status INT, req_time TIMESTAMP(3) NULL, resp_time TIMESTAMP(3) NULL, duration BIGINT, " +
			"uid varchar(36) NULL, client_kind varchar(32) NULL, client_name varchar(64) NULL, client_version varchar(64) NULL, " +
			"session_id varchar(64) NULL, access_key_id varchar(64) NULL, session_id_origin varchar(128) NULL, " +
			"plan_id varchar(64) NULL, plan_step_id varchar(64) NULL, " +
			"CONSTRAINT kb_audit_event_PK PRIMARY KEY (id), " +
			"INDEX kb_audit_event_req_id_IDX (request_id), INDEX kb_audit_event_user_id_IDX (user_id), " +
			"INDEX kb_audit_event_user_name_IDX (user_name), INDEX kb_audit_event_verb_IDX (verb), " +
			"INDEX kb_audit_event_scope_type_IDX (scope_type), INDEX kb_audit_event_api_group_IDX (api_group), " +
			"INDEX kb_audit_event_resource_IDX (resource), INDEX kb_audit_event_cluster_id_IDX (cluster_id), " +
			"INDEX kb_audit_event_namespace_IDX (namespace), INDEX kb_audit_event_instance_IDX (instance(191)), " +
			"INDEX kb_audit_event_status_IDX (status), INDEX kb_audit_event_req_time_IDX (req_time), " +
			// ISSUE-25：排序键 + 唯一 tiebreaker 同进索引（MySQL 内联 INDEX 只给新建表）
			"INDEX kb_audit_event_req_time_id_IDX (req_time, id), " +
			"INDEX kb_audit_event_access_key_id_IDX (access_key_id), INDEX kb_audit_event_session_id_IDX (session_id))"
	}
	// ISSUE-25：(req_time, id) 复合索引只给**新建**的月表加 ——
	// 存量月表数据量大，PG 的 CREATE INDEX 会持 SHARE 锁挡住审计写入，
	// 不值得为排序性能冒这个风险（正确性不依赖索引：全序由 ORDER BY 保证，
	// 存量月表靠 req_time 单列索引 + 主键 tie-breaker 兜底）。
	fresh := !s.auditMonthTableExists(table)
	if err := s.DB.Exec(stmt).Error; err != nil && (!pg || !auditTableAlreadyExists(err)) {
		// 非「已存在」错误（或 MySQL 分支）⇒ 原样上抛，且**不写缓存**（下次重试）
		return err
	}
	if pg {
		// PG 补 11 个二级索引（原版 createIndex×11；IF NOT EXISTS 吃掉重复建，
		// 其余错误仍按 isTableAlreadyExists 口径吞掉已存在类竞态）
		for _, col := range auditPGIndexCols {
			idxSQL := "CREATE INDEX IF NOT EXISTS " + table + "_" + col + "_IDX ON " +
				table + " (" + col + ")"
			if err := s.DB.Exec(idxSQL).Error; err != nil && !auditTableAlreadyExists(err) {
				return err
			}
		}
		if fresh {
			// ISSUE-25：审计列表按 req_time DESC, id ASC 排序 ⇒ 排序键与唯一
			// tiebreaker 同进一个复合索引，避免同 req_time 的行再走文件排序。
			idxSQL := "CREATE INDEX IF NOT EXISTS " + table + "_req_time_id_IDX ON " +
				table + " (req_time, id)"
			if err := s.DB.Exec(idxSQL).Error; err != nil && !auditTableAlreadyExists(err) {
				return err
			}
		}
	}
	auditEnsureTablesDone[table] = true
	return nil
}

// auditTableAlreadyExists 复刻原版 AuditEventTableOperator.isTableAlreadyExists：
// 沿错误链逐层判断，命中任一即视为「对象已存在」——
//   - SQLState 42P07（PG duplicate_table）/ 23505（unique_violation，建表竞态撞主键）；
//   - 错误消息（小写）含 already exists / same table in parallel / pg_type_typname_nsp_index。
//
// 并发建表时这类错误说明表已经建好，当成功处理，避免 PG 42P07 把审计事件丢掉。
func auditTableAlreadyExists(err error) bool {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if st, ok := e.(interface{ SQLState() string }); ok {
			switch st.SQLState() {
			case "42P07", "23505":
				return true
			}
		}
		msg := strings.ToLower(e.Error())
		if strings.Contains(msg, "already exists") ||
			strings.Contains(msg, "same table in parallel") ||
			strings.Contains(msg, "pg_type_typname_nsp_index") {
			return true
		}
	}
	return false
}

// StartAuditTableWorker 每小时预建当月+下月表（对齐 AuditEventTableOperator cron）。
func (s *Services) StartAuditTableWorker() {
	build := func() {
		// 调度 leader 才预建/清理审计月表（对齐原版 AuditEventTableOperator 的
		// SchedulerLeaderGate.isLeader() 前置判断）
		if !s.isLeader() {
			return
		}
		now := time.Now()
		for _, t := range []time.Time{now, now.AddDate(0, 1, 0)} {
			table := db.AuditEventTableName(t)
			if err := s.ensureAuditTable(table); err != nil {
				logx.Warn("预建审计月表失败", "table", table, "err", err)
			}
		}
		// 滚动删除（对齐 AuditEventTableOperator：monthsToReserve+1..+12 个月前）
		s.auditDropOldTables()
		// 顺带清理过期 JWT 黑名单（对齐 JwtBlacklistCleanupTask：同为整点 cron +
		// leader 门控；挂在本 worker 可复用同一把 leader 判定与调度器，无需 main.go 改动）
		s.cleanupExpiredJwtBlacklist()
	}
	build()
	// oekit timertask/local：@hourly 整点触发（对齐 Java @Scheduled(cron="0 0 * * * *")
	// 的整点语义；ticker 从启动时刻起算，会漂移）；单轮 RunSafe 隔离 panic。
	sched, err := local.New(local.Config{Concurrency: 1})
	if err != nil {
		logx.Warn("审计月表调度器创建失败，退化为 ticker", "err", err)
		s.goWorker(func(ctx context.Context) {
			tk := time.NewTicker(time.Hour)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
					async.RunSafe(build)
				}
			}
		})
		return
	}
	_ = sched.Schedule("@hourly", func(context.Context, time.Time) error {
		async.RunSafe(build)
		return nil
	})
	// 关停时 workerCtx 被取消 ⇒ 调度器随之收束（ISSUE-046）。
	s.goWorker(func(ctx context.Context) {
		_ = sched.Start(ctx)
	})
}

// auditResolveAccessKey 复刻原版 AuditAccessKeyResolver.resolveAccessKeyId：
//
//	Authorization 以 "Bearer " 开头（忽略大小写）⇒ 取令牌点号前段；
//	    令牌无点号/点号在首位 ⇒ 返回空（原版 null）⇒ 继续看下一个头；
//	否则看 Kb-Access-Key：trim 后有 "."（且不在首位）⇒ 取点号前段，
//	    **无点号则返回整段**（原版此处与 Bearer 分支不对称，照抄）；
//	两头都取不到 ⇒ 空串（原版 null ⇒ 不写 access_key_id）。
//
// 注意：普通 JWT（header.payload.signature）会取到 header 段并落进
// access_key_id——原版 AuditFilter 就是这么落库的，保持一致。
func auditResolveAccessKey(authorization, kbAccessKey string) string {
	const bearer = "Bearer "
	if len(authorization) >= len(bearer) && strings.EqualFold(authorization[:len(bearer)], bearer) {
		token := strings.TrimSpace(authorization[len(bearer):])
		if dot := strings.IndexByte(token, '.'); dot > 0 {
			return token[:dot]
		}
		// 无点号 ⇒ 原版 extractFromAuthHeader 返回 null ⇒ 落到 Kb-Access-Key 分支
	}
	trimmed := strings.TrimSpace(kbAccessKey)
	if trimmed == "" {
		return ""
	}
	if dot := strings.IndexByte(trimmed, '.'); dot > 0 {
		return trimmed[:dot]
	}
	return trimmed
}

// cleanupExpiredJwtBlacklist 对齐原版 JwtBlacklistCleanupTask.cleanup：
// 删除 expires_at 已过期的黑名单行（原 SQL：
// DELETE FROM kb_jwt_blacklist WHERE expires_at IS NOT NULL AND expires_at < now）。
// 黑名单表只增不减会无限堆积；过期行也已无判别意义（查询侧只认 expires_at > now）。
func (s *Services) cleanupExpiredJwtBlacklist() {
	res := s.DB.Where("expires_at IS NOT NULL AND expires_at < ?", time.Now()).
		Delete(&db.TableJwtBlacklist{})
	if res.Error != nil {
		logx.Warn("JWT 黑名单清理失败", "err", res.Error)
		return
	}
	if res.RowsAffected > 0 {
		logx.Info(fmt.Sprintf("JwtBlacklistCleanupTask: deleted %d expired blacklist entries", res.RowsAffected))
	}
}

// auditLoginFill 对齐 AuditFilter login 分支：用请求 username 查库回填
// userId（登录成功/失败都回填，与原版一致——收集发生在认证之前）。
func (s *Services) auditLoginFill(e *db.TableAuditEvent, reqBody []byte) {
	var obj map[string]any
	if json.Unmarshal(reqBody, &obj) != nil {
		return
	}
	un, _ := obj["username"].(string)
	if un != "" {
		e.UserName = strPtr(un)
		var u db.TableUser
		if err := s.DB.Where("username = ?", un).First(&u).Error; err == nil {
			e.UserID = strPtr(u.ID)
		}
	}
}

// auditDropOldTables 对齐 AuditEventTableOperator.createTables 尾部：
// monthsToReserve(默认6) > 0 时，删第 monthsToReserve+1 .. monthsToReserve+12 个月前的月表
// （i > reserve && i <= reserve+12 ⇒ 删近一年内的过期月表）。
func (s *Services) auditDropOldTables() {
	cfg := s.Conf.LoadConfigAudit()
	if cfg.MonthsToReserve <= 0 {
		return
	}
	// 对齐原版 AuditEventTableOperator.dropTable：LocalDate.now() 用**系统默认时区**。
	// 旧实现硬编码 +8（CST），在非东八区机器上会按错误月份删表。
	now := time.Now()
	for i := cfg.MonthsToReserve + 1; i <= cfg.MonthsToReserve+12; i++ {
		month := now.AddDate(0, -i, 0).Format("200601")
		if err := s.DB.Exec("DROP TABLE IF EXISTS kb_audit_event_" + month).Error; err != nil {
			logx.Warn("删除过期审计月表失败", "table", "kb_audit_event_"+month, "err", err)
		}
	}
}
