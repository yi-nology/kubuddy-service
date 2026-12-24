package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// clusterIDOf 从各方法的请求结构体里取 clusterId。
func clusterIDOf(req any) string {
	switch r := req.(type) {
	case *k8s.KubeApiControllerGetReq:
		return r.ClusterId
	case *k8s.KubeApiControllerPostReq:
		return r.ClusterId
	case *k8s.KubeApiControllerPutReq:
		return r.ClusterId
	case *k8s.KubeApiControllerPatchReq:
		return r.ClusterId
	case *k8s.KubeApiControllerDeleteReq:
		return r.ClusterId
	}
	return ""
}

// init 注册 K8s 代理路由。
//
// 对应原实现的 cn.kuboard.k8s.api.KubeApiController（/k8s-api/{clusterId}/**）。
func init() {
	Register("KubeApiController.get", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().k8sProxy(ctx, c, req, http.MethodGet)
	})
	Register("KubeApiController.post", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().k8sProxy(ctx, c, req, http.MethodPost)
	})
	Register("KubeApiController.put", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().k8sProxy(ctx, c, req, http.MethodPut)
	})
	Register("KubeApiController.patch", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().k8sProxy(ctx, c, req, http.MethodPatch)
	})
	Register("KubeApiController.delete", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().k8sProxy(ctx, c, req, http.MethodDelete)
	})
}

// k8sProxy 把请求代理到目标集群的 apiserver。
//
// 流程（对齐原 KubeApiController）：
//  1. clusterId 可能带域名后缀 ⇒ 取第一段
//  2. 解析路径 ⇒ (apiGroup, resource, verb, scope)，做 RBAC 判定
//  3. 用集群登记信息构造客户端，转发请求
//  4. 原样回写状态码与响应体（**不加 KuboardResponse 信封**）
//
// ⚠️ **GET 与写方法的鉴权时机不同**（原版两处代码）：
//
//	GET  （KubeApiController.get）：仅当 resource != null && acceptable 时才 evaluate
//	写   （executeAndCache）：**无条件** evaluate
//
// 因此 group 为 null（原版 `getGroup().equals("")` 抛 NPE）时，
// 写方法 ⇒ 500 NPE，而 GET 路径压根不走 evaluate。
func (s *Services) k8sProxy(ctx context.Context, c *app.RequestContext, req any, method string) {
	// 各方法的请求结构体不同（POST/PUT/PATCH 额外带 body），这里只取 clusterId
	clusterID := clusterIDOf(req)
	if clusterID == "" {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	clusterID = strings.Split(clusterID, ".")[0]
	// ---- 路径拆解：转发面与分析面都基于**原始请求路径** ----
	//
	// ⚠️ 必须用 URI.PathOriginal()（请求行里的原始字节）：
	// Servlet 的 getRequestURI() 是原始未解码、不折叠 "//"、不消 ".."；
	// 而 Hertz 的 URI.Path() 是 normalizePath 的产物（percent-decode + 折叠），
	// 用它会让**转发路径**与 **RBAC 判定对象**同时变形：
	// 例：/k8s-api/c/api/v1/pods%2Ffoo
	//   · 原版：分析面资源 = "pods%2Ffoo" ⇒ 规则表无此资源 ⇒ 拒绝；
	//   · 解码后：资源 = "pods" 的子资源 ⇒ 可能被放行 ⇒ **RBAC 结论相反**。
	rawPath := string(c.Request.URI().PathOriginal())
	query := string(c.Request.URI().QueryString())
	rawSubPath, ok := k8sRawSubPath(rawPath)
	if !ok {
		// 原版 requestPath()：路径长度 < 20，或剥掉集群段后没有 "/"
		// ⇒ KuboardException(BAD_REQUEST, "请求路径不合法")
		response.Fail(c, http.StatusBadRequest, "请求路径不合法")
		return
	}
	// RBAC 分析面：原始路径 + **不含 query**（ISSUE-023：分析器按 "/" 切段，
	// 带 query 会把 "pods?limit=10" 当资源名 ⇒ 受限用户带 query 必被误拒）。
	analyzePath := k8sRBACAnalyzePath(clusterID, rawSubPath)
	// 转发面：原始路径 + query（log follow/tailLines、labelSelector、
	// fieldSelector 全靠它），并按原版口径做 %25→% / %3D→= 两处替换。
	subPath := k8sForwardPath(rawSubPath, query)

	// ---- RBAC 判定 ----
	u := auth.FromContext(ctx)
	resource, err := authz.AnalyzeK8sRuntime(method, analyzePath)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if u == nil {
		// 匿名：原版 ConfigSecurity 对 /k8s-api/*/version 是 permitAll，
		// 匿名可直接进 Controller ⇒ 走集群查找（404），不走 RBAC。
		// 其余形态已在契约闸被 401 拦下，不会到这里。
	} else {
		authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "计算权限失败")
			return
		}
		if method == http.MethodGet {
			// 原版 GET：仅当 resource != null && acceptable 时才 evaluate
			if resource.Resource != "" && resource.Acceptable {
				if !authority.Evaluate(resource) {
					response.Fail(c, http.StatusUnauthorized,
						"当前用户 "+u.Username+" 没有权限执行此操作")
					return
				}
			}
		} else {
			// 原版写方法：无条件 evaluate。
			// group 为 null 时原版 `getGroup().equals("")` 抛 NPE ⇒ 500。
			if resource.GroupUnset {
				response.Fail(c, http.StatusInternalServerError,
					`Cannot invoke "String.equals(Object)" because the return value of "cn.kuboard.security.KuboardUrlApiResourceRuntime.getGroup()" is null`)
				return
			}
			if !authority.Evaluate(resource) {
				response.Fail(c, http.StatusUnauthorized,
					"当前用户 "+u.Username+" 没有权限执行此操作")
				return
			}
		}
	}

	// ---- 找集群 ----
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		// 原版 KbAssert.Exists(KuboardCluster.class, …) 拼装：
		//   apiVersion + "/" + kind + "/" + name + " is not found."
		// ⇒ "cluster.kuboard.cn/v4/Cluster/{id} is not found."
		response.Fail(c, http.StatusNotFound,
			"cluster.kuboard.cn/v4/Cluster/"+clusterID+" is not found.")
		return
	}
	cl, err := cluster.BuildClient(&row)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	// ---- 转发 ----
	var bodyReader io.Reader
	if raw := c.Request.Body(); len(raw) > 0 {
		// bytes.NewReader 零拷贝（原 strings.NewReader(string(raw)) 整块复制，
		// 最多 64MB）；net/http 对两者都设 ContentLength/GetBody，线上字节相同。
		bodyReader = bytes.NewReader(raw)
	}
	// ⚠️ 流式路径必须脱离 handler ctx（P1，2026-12-07 审计）：
	//
	//	middleware.Timeout 用 defer cancel()，而 hertz 的响应写出（body stream
	//	消费 / hijack 回调）**发生在整条链返回之后**（protocol/http1/server.go
	//	跑完链 → writeResponse → HijackConnHandle）。⇒ 链回卷时 ctx 已取消，
	//	hijack 回调里的 body.Read 立刻报错，pod 日志活流变成「打开即断」。
	//
	// 因此日志活流用 context.WithoutCancel：取消由 hijack 回调里的
	// conn 写失败 / body.Close() 驱动（回调已有 defer conn.Close()）。
	// 非流式路径保持原样（handler ctx 有界，正是 Timeout 想要的效果）。
	pathOnly, _, _ := strings.Cut(subPath, "?")
	// #106：无限流判定不止「/log + follow=true」——watch=true 打到任意资源也是
	// apiserver 侧无限流，follow=true 的 GET 同样按流式处理。此前未识别时会落进
	// io.ReadAll 全量缓冲：内存随事件线性增长，客户端全程 0 字节。
	streaming := k8sProxyIsStreaming(method, query)
	reqCtx := ctx
	var streamCancel context.CancelFunc
	// streamOwned 为真 ⇒ 取消权已交给 hijack 回调（回调结束 defer streamCancel()）；
	// 否则由本函数的 defer 兜底释放（错误返回 / 非流式读完）。
	streamOwned := false
	if streaming {
		// 流式路径的 ctx 同样脱离 handler ctx；另加总时长上限（#110，对齐原版
		// ResponseBodyEmitter(600000L) 的 GET 总超时）：到点取消上游请求 ⇒ 泵循环
		// 退出、写终止块并关连接（前端靠重连继续看）。
		reqCtx, streamCancel = context.WithTimeout(context.WithoutCancel(ctx), k8sProxyStreamMaxDuration)
		defer func() {
			if !streamOwned {
				streamCancel()
			}
		}()
	}
	req2, err := http.NewRequestWithContext(reqCtx, method, cl.Host+subPath, bodyReader)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "构造转发请求失败: "+err.Error())
		return
	}
	// 透传原请求头（去掉 Host / Authorization —— 授权由集群证书或 token 决定）
	c.Request.Header.VisitAll(func(k, v []byte) {
		key := string(k)
		switch {
		// 原版 populateRequestHeader / populateHeader 排除的口径：
		// upgrade / connection / kb-log-level / host / accept-encoding / authorization。
		// ⚠️ 漏掉 upgrade / kb-log-level 会把长连接升级头与内部日志级别头
		// 一起转发给 apiserver（apiserver 不认，且 Upgrade 会被当作切协议请求）。
		case strings.EqualFold(key, "Host"),
			strings.EqualFold(key, "Authorization"),
			strings.EqualFold(key, "Content-Length"),
			strings.EqualFold(key, "Connection"),
			strings.EqualFold(key, "Accept-Encoding"),
			strings.EqualFold(key, "Upgrade"),
			strings.EqualFold(key, "Kb-Log-Level"):
			return
		}
		req2.Header.Add(key, string(v))
	})
	if cl.BearerToken != "" {
		req2.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	if req2.Header.Get("Content-Type") == "" && bodyReader != nil {
		req2.Header.Set("Content-Type", "application/json")
	}

	resp, err := cl.HTTP.Do(req2)
	if err != nil {
		// 集群不可达是 Kuboard 最高频的真实故障；此前这条路径服务端零日志，
		// 只有用户侧拿到 502。记结构化一行，便于按 cluster/status 聚合告警。
		logx.Warn("K8s 代理上游请求失败", "cluster", clusterID, "method", method, "path", subPath,
			"err", err)
		// 原版 executeAndCache：scheduleTemporarySyncTask 在 try/catch **之外**，
		// 连接失败（RestClientException）同样会触发 ⇒ 这里保持一致。
		s.scheduleTemporarySync(clusterID, resource.Group, resource.Resource)
		// 原版这条 502 走 WebFlux 的 emitter 分支（KubeApiController.java:240-243）：
		//   "连接[" + clusterId + " - " + apiServer + "]失败" + t.getMessage()
		// 其中 t.getMessage() 是 Spring WebClientRequestException 的**底层异常简单名**
		// （连接被拒 ⇒ "java.net.ConnectException"）⇒ 复刻用 javaExceptionSimpleName 映射，
		// 不再拼 Go 的 err.Error()。
		//
		if method != http.MethodGet {
			// ISSUE-091（2026-11-29 真实集群对拍发现）：原版有**两条**失败渲染，
			// 写方法走的是 RestTemplate 分支（KubeApiController.java:489-493），
			// 不是 GET 的 WebFlux emitter 分支 ⇒ 502 + **k8s Status 体**：
			//
			//	{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure",
			//	 "message":"Kuboard proxy failed to connect to cluster: <Spring 文案>",
			//	 "reason":"ProxyError","code":502}
			//
			// Content-Type 原版是 **application/octet-stream**（byte[] 响应体）。
			// 影响面不是洁癖：集群不可达是 Kuboard 最常见的真实故障，
			// 前端/CLI 读到的错误体形状（k8s Status vs Kuboard 信封）完全不同。
			c.Data(http.StatusBadGateway, "application/octet-stream",
				[]byte(k8sProxyWriteFailureBody(method, clusterID, req2.URL.String(), err)))
			return
		}
		// GET：原版 WebFlux emitter 分支（KubeApiController.java:234-250）。
		// ⚠️ 这条响应**不带 Content-Type**（原版实测；对比全局异常处理器的 404/400
		// 都带 application/json）⇒ 用 FailNoContentType。
		// 影响面不是洁癖：client-go 的 newUnstructuredResponseError 只在
		// isTextResponse（Content-Type 为空或 text/*）时把响应体嵌进错误消息，
		// 否则一律 "unknown" ⇒ helm CLI 读到的错误会从
		//   an error on the server ("{...502 原文...}") has prevented ...
		// 退化成 an error on the server ("unknown") has prevented ...
		response.FailNoContentType(c, http.StatusBadGateway,
			"连接["+clusterID+" - "+cl.Host+"]失败"+javaExceptionSimpleName(err))
		return
	}
	// ---- 写操作后触发临时增量同步 ----
	//
	// 原版 KubeApiController.executeAndCache 末尾：
	//   this.syncTaskScheduler.scheduleTemporarySyncTask(
	//       apiResource.getCluster(), apiResource.getGroup(), apiResource.getResource());
	// ⇒ 写完立刻补一次增量同步，集群缓存不必等下一轮轮询才反映这次写入。
	// GET 不触发（原版 GET 走另一分支，没有这次调用）。
	if method != http.MethodGet {
		s.scheduleTemporarySync(clusterID, resource.Group, resource.Resource)
	}

	// ---- 流式透传（watch=true / follow=true）----
	// 对齐原版活流语义：pod log + follow=true、任意资源的 watch=true 都是无限流，
	// 不能 io.ReadAll（会一直阻塞到流关闭），改为 chunked 边读边写。
	// 取消不在 handler ctx 上（见上面 reqCtx 注释）⇒ 客户端断开由 hijack
	// 回调里的 conn 写失败感知，随即 body.Close() 中止上游读；总时长到点由
	// streamCancel 取消上游请求（#110）。
	if streaming && resp.StatusCode == http.StatusOK {
		logx.Debug("K8s 流式透传开始", "cluster", clusterID, "path", pathOnly, "status", resp.StatusCode)
		// netpoll 下 SetBodyStream 不写出 ⇒ 用 hijack 手写 chunked（完全可控）
		ct := resp.Header.Get("Content-Type")
		body := resp.Body
		// 原版 setClusterNameHeader：/k8s-api 的 5 个方法都要带集群名头
		clusterName := proxyClusterName(s, clusterID)
		streamOwned = true // 取消权交给 hijack 回调（回调内 defer streamCancel()）
		c.Hijack(func(conn network.Conn) {
			defer func() { _ = conn.Close() }()
			// 到点或收尾后释放流式 ctx 的定时器（#110）。
			defer streamCancel()
			head := "HTTP/1.1 200 OK\r\n"
			if ct != "" {
				head += "Content-Type: " + ct + "\r\n"
			}
			head += "Kb-Cluster-Name: " + clusterName + "\r\n"
			head += "Transfer-Encoding: chunked\r\nConnection: close\r\n\r\n"
			// 写超时：慢客户端（标签页挂后台 / 中间代理缓冲 / TCP 窗口打满）
			// 不读也不关 ⇒ conn.Write 永久阻塞，钉住 goroutine 与上游 follow 会话。
			// 与 sse_server.go 既有做法同口径（原版无超时，这里加界）。
			_ = conn.SetWriteTimeout(10 * time.Second)
			if _, err := conn.Write([]byte(head)); err != nil {
				logx.Debug("K8s 日志活流写响应头失败", "cluster", clusterID, "err", err)
				body.Close()
				return
			}
			buf := make([]byte, 32*1024)
			for {
				n, err := body.Read(buf)
				if n > 0 {
					chunkHead := fmt.Sprintf("%x\r\n", n)
					if _, werr := conn.Write([]byte(chunkHead)); werr != nil {
						logx.Debug("K8s 日志活流写客户端失败", "cluster", clusterID, "err", werr)
						break
					}
					if _, werr := conn.Write(buf[:n]); werr != nil {
						logx.Debug("K8s 日志活流写客户端失败", "cluster", clusterID, "err", werr)
						break
					}
					if _, werr := conn.Write([]byte("\r\n")); werr != nil {
						break
					}
				}
				if err != nil {
					break
				}
			}
			body.Close()
			conn.Write([]byte("0\r\n\r\n"))
		})
		return
	}

	// 非流式路径必须关闭上游响应体：否则每次集群代理请求都泄漏一个连接
	// （keep-alive 无法复用，跑久了 FD 耗尽）。
	// ⚠️ 不能在 Do 之后直接 defer：流式路径由 hijack 回调自己关闭，
	// 而 handler 会先返回、回调才继续读 ⇒ 提前关闭会把日志流截断。
	// 到了这里说明没走 hijack（非流式，或流式但上游非 200）：函数 defer 会在
	// ReadAll 之后释放流式 ctx（streamOwned 仍为 false）。
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		logx.Warn("K8s 代理读上游响应失败", "cluster", clusterID, "method", method, "path", subPath,
			"status", resp.StatusCode, "err", err)
		response.Fail(c, http.StatusBadGateway, "读取集群响应失败: "+err.Error())
		return
	}

	// 回写状态码与响应体（原版是字节流原样透传，不套信封）
	for key, values := range resp.Header {
		switch {
		case strings.EqualFold(key, "Content-Length"),
			strings.EqualFold(key, "Connection"),
			strings.EqualFold(key, "Transfer-Encoding"),
			strings.EqualFold(key, "Date"),
			strings.EqualFold(key, "Server"):
			continue
		}
		for _, v := range values {
			c.Response.Header.Add(key, v)
		}
	}
	// 原版 setClusterNameHeader(clusterIdFinal)：响应头带集群名
	// （/k8s-proxy 路径已有同名头，见 k8s_proxy_controller.go）。
	c.Response.Header.Set("Kb-Cluster-Name", proxyClusterName(s, clusterID))
	// 审计旁路捕获：原版对 cluster/namespace 作用域**只在写方法**包
	// ContentCachingResponseWrapper（AuditFilter.java:150-160），GET 直接用原始
	// response ⇒ 写方法才有 status.response 与从响应提取的 metadata.uid/name。
	// ⚠️ 复刻端此前所有 /k8s-api 响应都不写 AuditRespBodyKey（Emit 才写）⇒
	// 写操作的审计行缺 status.response，spec.uid 恒空（详情对话框「响应」为空、
	// 修订历史「metadata.uid」列恒为 --）。GET 不设：list 响应可能是几十 MB，
	// 且上游 GET 本来就不采集。
	if method != http.MethodGet {
		c.Set(response.AuditRespBodyKey, data)
	}
	c.Data(resp.StatusCode, resp.Header.Get("Content-Type"), data)
}

// k8sProxyWriteFailureBody 构造原版**写方法**传输失败时的响应体。
//
// ISSUE-091（2026-11-29）：原版 KubeApiController 有两条失败渲染 ——
//
//	GET（WebClient + emitter，KubeApiController.java:234-250）
//	  ⇒ 502 + Kuboard 信封（"连接[...]失败<异常简单名>"，响应头**不带** Content-Type）
//	写方法（RestTemplate，KubeApiController.java:489-493）
//	  ⇒ 502 + k8s Status 体（reason=ProxyError，Content-Type=application/octet-stream）
//
// 复刻此前对写方法也用了 GET 分支 ⇒ 集群不可达时响应体形状与原版不同。
// message 内层是 Spring 的 ResourceAccessException 文案，原版只把 " 转义成 \"。
func k8sProxyWriteFailureBody(method, clusterID, url string, err error) string {
	msg := apiIOFailureMessageMethod(method, clusterID, url, err)
	escaped := strings.ReplaceAll(msg, `"`, `\"`)
	return `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure",` +
		`"message":"Kuboard proxy failed to connect to cluster: ` + escaped + `",` +
		`"reason":"ProxyError","code":502}`
}

// k8sMinRequestPathLen 对齐原版 requestPath() 的长度门槛：
// path.length() < 20 ⇒ KuboardException(BAD_REQUEST, "请求路径不合法")。
const k8sMinRequestPathLen = 20

// k8sRawSubPath 从**原始**请求路径里剥掉 "/k8s-api/{clusterId}"，返回 apiserver 侧路径。
//
// 对齐原版 KubeApiController.requestPath() 的前两段：
//
//	path = request.getRequestURI();   // 原始未解码（Servlet 语义）
//	if (path.length() < 20) → 400
//	path = path.substring(9);         // 去掉 "/k8s-api/"
//	int index = path.indexOf("/");
//	if (index < 0) → 400
//	path = path.substring(index);
//
// 两个 400 分支合流成 ok=false（渲染要 Hertz 上下文，由调用方做）。
func k8sRawSubPath(rawPath string) (string, bool) {
	if len(rawPath) < k8sMinRequestPathLen || !strings.HasPrefix(rawPath, "/k8s-api/") {
		return "", false
	}
	rest := rawPath[len("/k8s-api/"):]
	idx := strings.Index(rest, "/")
	if idx < 0 {
		return "", false
	}
	return rest[idx:], true
}

// k8sForwardPath 拼出转发给 apiserver 的路径：原始子路径 + query，
// 再按原版口径做两处替换。
//
// 原版 requestPath() 末尾：
//
//	path = path.replaceAll("%25", "%");
//	return path.replaceAll("%3D", "=");
//
// ⚠️ "%25"→"%" 是**原版缺陷**：裸 % 不是合法 URL 转义，apiserver 解析会失败。
// Go 侧保留 "%25" 才是合理的，但改了就是与原版可观测不一致（转发路径不同），
// 故本次为**行为保真照抄原版**，并在此标注该缺陷。
// 另一处 "%3D"→"=" 同原版照抄（把 %3D 还原成 "=" 本身是合理的）。
func k8sForwardPath(rawSubPath, query string) string {
	path := rawSubPath
	if query != "" {
		path += "?" + query
	}
	path = strings.ReplaceAll(path, "%25", "%")
	return strings.ReplaceAll(path, "%3D", "=")
}

// k8sProxyStreamMaxDuration 是 /k8s-api 流式透传的总时长上限（#110）。
//
// 对齐原版 KubeApiController 的 ResponseBodyEmitter(600000L)：GET 分支统一 10 分钟
// 总超时（asyncContext.setTimeout 是总时长语义，活跃写入不重置），到点收流。
// 变量而非常量：回归测试可临时缩短（与 helmHeartbeatInterval 既有做法一致）。
var k8sProxyStreamMaxDuration = 10 * time.Minute

// k8sProxyIsStreaming 判定一次 /k8s-api 请求是否为 apiserver 侧的无限流（#106）。
//
//   - watch=true（含 watch=1）：任意集合 / 资源对象的 watch 流；
//   - follow=true：pod 日志活流（以及其它带 follow 的 GET 流）。
//
// 此前只识别「路径以 /log 结尾 + follow=true」⇒ watch 与其它 follow 落进
// io.ReadAll 全量缓冲（内存随事件流入线性增长、客户端全程 0 字节）。
func k8sProxyIsStreaming(method, rawQuery string) bool {
	if method != http.MethodGet {
		return false
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return false
	}
	isTrue := func(v string) bool { return v == "true" || v == "1" }
	return isTrue(q.Get("watch")) || isTrue(q.Get("follow"))
}

// k8sRBACAnalyzePath 构造 RBAC 分析面路径：**必须不含 query**。
//
// 原版 KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime 收的是
// request.getRequestURI()（Servlet 语义：只到 query 之前，不含 query string），
// 而 Go 侧 JavaSplit 只按 "/" 切、不剥 query ⇒
// "/k8s-api/c/api/v1/pods?limit=10" 的 parts[5] 会变成 "pods?limit=10"
// ⇒ 权限规则表按 api→pods 查找必然不中 ⇒ **受限用户带任何 query 必被误拒 403**
// （管理台差分台用通配管理员跑，结构性测不到；见 docs/ISSUES.md ISSUE-023）。
//
// ⚠️ 转发给 apiserver 的 subPath **仍要带 query**（labelSelector / fieldSelector /
// follow / tailLines 全靠它）⇒ 只在分析面剥，两条路径不能混。
func k8sRBACAnalyzePath(clusterID, subPath string) string {
	return "/k8s-api/" + clusterID + strings.SplitN(subPath, "?", 2)[0]
}
