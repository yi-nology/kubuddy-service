package service

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

// RegisterRoutes 注册**不在 thrift IDL 里**的补充路由。
//
// ⚠️ 2026-11-30（ISSUE-092）：此前这里注册过两个**原版没有**的健康端点
// （GET /healthz 与 GET /api/health.kuboard.cn/v4/health），已删除。取证（台账 ㉒.13）：
//
//	· 原版 v4.3.3.0 **没有任何自有健康端点**：
//	  - /actuator/health → 404 problem（两侧一致 ⇒ 原版未暴露 actuator）；
//	  - /healthz 落进 SpaController 的 /{path:[^\.]*} ⇒ 返回 index.html，
//	    与 GET / **逐字节相同**（sha 一致）。
//	· 复刻的 /healthz 返回自造健康 JSON ⇒ **抢占了 SPA fallback**：
//	  同一 URL 两侧形态全反（原版 200 text/html 2285B vs 复刻 200 application/json 116B）。
//	· /api/health.kuboard.cn/v4/health 未登录时两侧都是 401（认证链先拦，看似一致），
//	  但登录后原版是 404（无此 controller）vs 复刻 200 健康 JSON ⇒ 仍不一致。
//
// ⇒ 依「原版是唯一真相、后端 1:1 对齐」**删除这两个自造端点**：
//
//	· /healthz 随之落回 SPA fallback（与原版同形态）；
//	· 平台自身健康信息仍可从原版就有的 /api/health.kuboard.cn/v4/diagnostics 取得
//	  （platform.version / uptimeSeconds / 数据库连接池）。
func (s *Services) RegisterRoutes(h *server.Hertz) {
	registerHeadForGet(h)
	// 品牌域名别名（*.kubuddy.cn）补注册 —— 必须在 HEAD 补齐之后，
	// 否则 HEAD 路由的别名副本会漏掉。
	registerDomainAlias(h)
}

// registerHeadForGet 为所有已注册的 GET 路由补一份 HEAD。
//
// 原版（Spring MVC）自动为 @GetMapping 路由响应 HEAD 请求（同一 handler，响应无体）；
// hz 生成的路由树只注册了注解里写明的方法 ⇒ 这里补齐。
//
// 实现方式：遍历 Hertz 路由树，把 GET 路由的路径与 handler 复制到 HEAD 树。
// Hertz 的路径用 :param / *path 语法，直接复用即可。
func registerHeadForGet(h *server.Hertz) {
	// 已有**显式 HEAD 路由**的路径要跳过。
	//
	// 上游 v4.3.7.1 起，容器文件下载/上传两条路径除了 GET 还带一条
	// `@RequestMapping(method = {RequestMethod.HEAD})` 的**探针**
	// （K8sFileDownloadController.probe / K8sFileUploadController.probe）——
	// 它返回 200 + X-Kuboard-Streaming: 1 + Content-Length: 0，且**不执行**
	// 下载/上传逻辑。Spring 里显式 HEAD 映射会遮蔽 GET 的自动 HEAD 响应。
	//
	// ⇒ 复刻必须让显式探针优先；若这里再补一条 HEAD，Hertz 路由树会因
	// 「handlers are already registered for path ...」直接 panic。
	explicitHEAD := map[string]bool{}
	for _, r := range h.Routes() {
		if r.Method == consts.MethodHead {
			explicitHEAD[r.Path] = true
		}
	}
	for _, r := range h.Routes() {
		if r.Method != consts.MethodGet {
			continue
		}
		if explicitHEAD[r.Path] {
			continue
		}
		h.HEAD(r.Path, r.HandlerFunc)
	}
}
