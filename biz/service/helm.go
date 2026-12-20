package service

// Helm 域后端：Helm Release 管理（对应原版 cn.kuboard.helm.controller.HelmController）。
//
// 原版的实现方式是**调用 helm CLI**：把当前用户的 JWT 写进临时 kubeconfig，
// kubeconfig 的 server 指向 Kuboard 自己的 /k8s-api/{clusterId} 代理，
// 于是 helm 以「当前用户」的身份访问集群（保留用户维度的 RBAC）。
//
// 这里改用 Helm SDK（helm.sh/helm/v3/pkg/action + k8s.io/client-go），
// 但保持同一条链路：
//
//   · rest.Config.Host = http://localhost:{port}/k8s-api/{clusterId}
//   · rest.Config.BearerToken = 当前请求的 JWT
//
// ⚠️ 关于「集群不可达」时的错误文案：
// 原版 helm CLI 连到 Kuboard 的 /k8s-api 代理，集群不存在时代理返回 404，
// helm 于是报 "Kubernetes cluster unreachable: the server could not find the requested resource"。
// 本实现在拿不到集群登记信息时直接返回同样的错误，保证对外契约一致；
// 例外是三读接口（values/manifest/notes）：原版实测对不存在集群返回**空串**
// （成因与修复见 helmReleaseReadError / ISSUE-056）。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"

	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/sse"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	chartutil "helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/release"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/yaml"

	"github.com/yi-nology/kubuddy-service/model/helm"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册 Helm Release 管理相关路由。
func init() {
	Register("HelmController.listReleases", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmListReleases(ctx, c, req)
	})
	Register("HelmController.getRelease", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmGetRelease(ctx, c, req)
	})
	Register("HelmController.getReleaseResources", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmGetReleaseResources(ctx, c, req)
	})
	Register("HelmController.getManagedResources", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmGetManagedResources(ctx, c, req)
	})
	Register("HelmController.listRevisions", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmListRevisions(ctx, c, req)
	})
	Register("HelmController.getValues", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmGetValues(ctx, c, req)
	})
	Register("HelmController.getManifest", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmGetManifest(ctx, c, req)
	})
	Register("HelmController.getNotes", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmGetNotes(ctx, c, req)
	})
	Register("HelmController.streamEvents", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmStreamEvents(ctx, c, req)
	})
	Register("HelmController.install", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmInstall(ctx, c, req)
	})
	Register("HelmController.uploadChart", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmUploadChart(ctx, c, req)
	})
	Register("HelmController.upgrade", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmUpgrade(ctx, c, req)
	})
	Register("HelmController.rollback", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmRollback(ctx, c, req)
	})
	Register("HelmController.uninstall", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmUninstall(ctx, c, req)
	})
	Register("HelmController.cancel", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmCancel(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 输出模型（对齐原版 Jackson NON_NULL 语义：null 字段不出现）
// ---------------------------------------------------------------------------

// helmReleaseSummaryOut 对应原 cn.kuboard.helm.model.HelmReleaseSummary。
//
// 原版所有字段都由 asString/asInt 赋值（null ⇒ ""），因此除 chartVersion 外
// 都是「必定出现」；chartVersion 只有 chart 里带版本号时才被赋值。
type helmReleaseSummaryOut struct {
	Name         string  `json:"name"`
	Namespace    string  `json:"namespace"`
	Revision     int     `json:"revision"`
	Status       string  `json:"status"`
	Chart        string  `json:"chart"`
	ChartName    string  `json:"chartName"`
	ChartVersion *string `json:"chartVersion,omitempty"`
	AppVersion   string  `json:"appVersion"`
	Updated      string  `json:"updated"`
}

// helmReleaseDetailOut 对应原 cn.kuboard.helm.model.HelmReleaseDetail。
//
// 原版的 HelmReleaseDetail 失败时是 `new HelmReleaseDetail()`：只有 revision
// 是原始 int（⇒ 必定出现，值为 0），其余字段都是 null（⇒ 不出现）。
type helmReleaseDetailOut struct {
	Name         *string `json:"name,omitempty"`
	Namespace    *string `json:"namespace,omitempty"`
	Revision     int     `json:"revision"`
	Status       *string `json:"status,omitempty"`
	Chart        *string `json:"chart,omitempty"`
	ChartName    *string `json:"chartName,omitempty"`
	ChartVersion *string `json:"chartVersion,omitempty"`
	AppVersion   *string `json:"appVersion,omitempty"`
	Updated      *string `json:"updated,omitempty"`
	Description  *string `json:"description,omitempty"`
}

// helmReleaseRevisionOut 对应原 cn.kuboard.helm.model.HelmReleaseRevision。
type helmReleaseRevisionOut struct {
	Revision    int    `json:"revision"`
	Updated     string `json:"updated"`
	Status      string `json:"status"`
	Chart       string `json:"chart"`
	Description string `json:"description"`
}

// helmResourceStatusOut 对应原 cn.kuboard.helm.model.HelmResourceStatus。
type helmResourceStatusOut struct {
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message,omitempty"`
	ReadyReplicas int    `json:"readyReplicas"`
	Replicas      int    `json:"replicas"`
}

// helmManagedResourceOut 对应原 cn.kuboard.helm.model.HelmManagedResource。
type helmManagedResourceOut struct {
	Kind              string `json:"kind"`
	Name              string `json:"name"`
	Namespace         string `json:"namespace"`
	Status            string `json:"status"`
	Message           string `json:"message,omitempty"`
	ReadyReplicas     int    `json:"readyReplicas"`
	Replicas          int    `json:"replicas"`
	CreationTimestamp string `json:"creationTimestamp,omitempty"`
	Missing           bool   `json:"missing"`
	APIGroupVersion   string `json:"apiGroupVersion"`
	Resource          string `json:"resource"`
}

// helmCancelResponseOut 对应原 cn.kuboard.helm.model.CancelResponse。
type helmCancelResponseOut struct {
	SessionID  string `json:"sessionId,omitempty"`
	Canceled   bool   `json:"canceled"`
	CanceledAt string `json:"canceledAt,omitempty"`
	ExitCode   int    `json:"exitCode"`
}

// helmChartUploadResultOut 对应原 HelmChartUploadService.UploadResult。
type helmChartUploadResultOut struct {
	ChartUploadID string `json:"chartUploadId"`
	ChartName     string `json:"chartName"`
	ChartVersion  string `json:"chartVersion"`
	AppVersion    string `json:"appVersion,omitempty"`
	Description   string `json:"description,omitempty"`
	TempPath      string `json:"tempPath"`
}

// ---------------------------------------------------------------------------
// 会话注册表（对应原 cn.kuboard.helm.config.HelmSessionRegistry）
// ---------------------------------------------------------------------------

// helmEvent 对应原 cn.kuboard.helm.model.KuboardHelmEvent。
type helmEvent struct {
	SessionID      string                  `json:"sessionId"`
	ReleaseName    string                  `json:"releaseName"`
	Namespace      string                  `json:"namespace"`
	Action         string                  `json:"action"`
	Type           string                  `json:"type"`
	ExitCode       int                     `json:"exitCode"`
	LogLine        string                  `json:"logLine"`
	Completed      bool                    `json:"completed"`
	Terminated     bool                    `json:"terminated"`
	ElapsedSeconds *int64                  `json:"elapsedSeconds,omitempty"`
	TimeoutSeconds *int64                  `json:"timeoutSeconds,omitempty"`
	Resources      []helmResourceStatusOut `json:"resources,omitempty"`
}

// helmSession 是一次异步 Helm 操作的会话。
type helmSession struct {
	mu         sync.Mutex
	sessionID  string
	userID     string
	clusterID  string
	release    string
	namespace  string
	action     string
	createdAt  time.Time
	events     []*helmEvent
	terminated bool
	// ctx 是本次操作的会话上下文：cancel 按钮通过取消它来真正中止在飞的
	// helm 操作（对齐原版 cancel 里 process.destroyForcibly 的语义）。
	ctx context.Context
	// cancel 取消上面的 ctx（由 registry.create 创建；takeCancelFunc 取走）。
	cancel context.CancelFunc
}

// helmSessionRegistry 是进程内的会话注册表（原版用 Caffeine，TTL 60 分钟）。
type helmSessionRegistry struct {
	mu       sync.Mutex
	sessions map[string]*helmSession
}

// helmSessions 是全局会话注册表。
var helmSessions = &helmSessionRegistry{sessions: map[string]*helmSession{}}

// create 新建一个会话。
func (r *helmSessionRegistry) create(userID, clusterID, release, namespace, action string) *helmSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &helmSession{
		sessionID: helmShortUID(),
		userID:    userID,
		clusterID: clusterID,
		release:   release,
		namespace: namespace,
		action:    action,
		createdAt: time.Now(),
	}
	// 会话上下文：cancel 按钮 / 会话失效时取消它，真正中止在飞操作。
	s.ctx, s.cancel = context.WithCancel(context.Background())
	r.sessions[s.sessionID] = s
	return s
}

// lookup 查会话；不存在或已过期返回 nil。
func (r *helmSessionRegistry) lookup(sessionID string) *helmSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[sessionID]
	if !ok {
		return nil
	}
	if time.Since(s.createdAt) > 60*time.Minute {
		delete(r.sessions, sessionID)
		s.cancelContext()
		return nil
	}
	return s
}

// push 追加一条事件。
func (r *helmSessionRegistry) push(sessionID string, ev *helmEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[sessionID]
	if !ok {
		return
	}
	// events/terminated 与 history()/isTerminated() 共用 s.mu：push 来自异步
	// goroutine、history 来自 SSE handler，若一个用 registry 锁一个用 session 锁
	// 就是 append vs copy 的数据竞争。
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminated {
		// 首个终态事件之后的事件一律丢弃：SSE 在首个 terminated 事件处即结束
		// （原版 pushEvent 在会话失效后同样丢弃，HelmSessionRegistry.java:57-58），
		// 这里把「超时/取消后迟到的收尾事件」也挡掉，保证会话只有一个终态。
		return
	}
	s.events = append(s.events, ev)
	if ev.Terminated {
		s.terminated = true
	}
}

// invalidate 删除会话并释放其上下文。
func (r *helmSessionRegistry) invalidate(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.sessions[sessionID]; ok {
		delete(r.sessions, sessionID)
		s.cancelContext()
	}
}

// cancelContext 幂等取消会话上下文（不取出 cancel，供失效/过期清理用）。
func (s *helmSession) cancelContext() {
	s.mu.Lock()
	f := s.cancel
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

// history 返回事件快照。
func (s *helmSession) history() []*helmEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*helmEvent, len(s.events))
	copy(out, s.events)
	return out
}

// isTerminated 报告会话是否已收到终态事件（s.mu 保护，供 cancel 判定用）。
func (s *helmSession) isTerminated() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminated
}

// takeCancelFunc 取出并清空取消回调。
func (s *helmSession) takeCancelFunc() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.cancel
	s.cancel = nil
	return f
}

// helmShortUID 生成 12 位小写短 ID（对齐原 KbUid.generateShortUid 的形态）。
func helmShortUID() string {
	const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("%012x", time.Now().UnixNano())
	}
	out := make([]byte, 12)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out)
}

// ---------------------------------------------------------------------------
// Helm SDK 接线
// ---------------------------------------------------------------------------

// errHelmClusterUnreachable 是「集群不可达」的标准错误。
//
// 对齐原版：helm CLI 连 Kuboard 的 /k8s-api/{clusterId} 代理，集群不存在时
// 代理返回 404，helm 报 "Kubernetes cluster unreachable: the server could not
// find the requested resource"。
var errHelmClusterUnreachable = errors.New("Kubernetes cluster unreachable: the server could not find the requested resource")

// helmRESTClientGetter 实现 genericclioptions.RESTClientGetter，
// 把 helm / client-go 的请求导向 Kuboard 自己的 /k8s-api/{clusterId} 代理，
// 并用当前用户的 JWT 作为 Bearer 令牌（保持用户维度的 RBAC）。
type helmRESTClientGetter struct {
	host      string
	token     string
	namespace string
	// ctx 非 nil 时，所有经由此配置发出的集群请求都绑定到它：
	// cancel 按钮 / 操作超时会直接中断在飞的 HTTP 请求（对齐原版
	// destroyForcibly 杀进程的效果——SDK 下等价物是掐断请求上下文）。
	ctx context.Context
}

// helmRoundTripperFunc 是 http.RoundTripper 的函数适配器。
type helmRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f helmRoundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func (g *helmRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	cfg := &rest.Config{
		Host:        g.host,
		BearerToken: g.token,
	}
	if g.ctx != nil {
		ctx := g.ctx
		cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
			if rt == nil {
				rt = http.DefaultTransport
			}
			return helmRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return rt.RoundTrip(req.WithContext(ctx))
			})
		}
	}
	return cfg, nil
}

func (g *helmRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	cfg, err := g.ToRESTConfig()
	if err != nil {
		return nil, err
	}
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return memory.NewMemCacheClient(dc), nil
}

func (g *helmRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	dc, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	groups, err := restmapper.GetAPIGroupResources(dc)
	if err != nil {
		return nil, err
	}
	return restmapper.NewDiscoveryRESTMapper(groups), nil
}

func (g *helmRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return clientcmd.NewDefaultClientConfig(clientcmdapi.Config{}, &clientcmd.ConfigOverrides{})
}

// helmProxyURL 返回 Kuboard 自己的 k8s-api 代理地址。
//
// 对应原版 HelmKubeconfigFactory：server = http://localhost:{SERVER_PORT}/k8s-api/{clusterId}。
func (s *Services) helmProxyURL(clusterID string) string {
	port := s.Cfg.Port
	if port <= 0 {
		port = 9090
	}
	return fmt.Sprintf("http://localhost:%d/k8s-api/%s", port, clusterID)
}

// helmActionConfig 构造 Helm SDK 的 action.Configuration。
//
// 集群不存在时返回 errHelmClusterUnreachable（原版的代理会返回 404）。
func (s *Services) helmActionConfig(clusterID, jwt, namespace string) (*action.Configuration, error) {
	return s.helmActionConfigCtx(context.Background(), clusterID, jwt, namespace, nil)
}

// helmActionConfigCtx 同 helmActionConfig，但：
//
//   - 把 ctx 绑进集群客户端（cancel/超时真正中止在飞请求）；
//   - logFn 非 nil 时，把 helm SDK 的内部日志逐行交给它（异步操作据此
//     推 LOG 事件，对齐原版 helm --debug 的 pushSessionLogEvent）。
func (s *Services) helmActionConfigCtx(ctx context.Context, clusterID, jwt, namespace string, logFn func(string)) (*action.Configuration, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, errHelmClusterUnreachable
	}

	getter := &helmRESTClientGetter{
		host:      s.helmProxyURL(clusterID),
		token:     jwt,
		namespace: namespace,
		ctx:       ctx,
	}
	cfg := &action.Configuration{}
	logger := func(format string, v ...any) {}
	if logFn != nil {
		logger = func(format string, v ...any) {
			logFn(fmt.Sprintf(format, v...))
		}
	}
	if err := cfg.Init(getter, namespace, "secret", logger); err != nil {
		return nil, err
	}
	return cfg, nil
}

// helmCLIError 按 helm CLI 的方式渲染错误（CLI 打印 "Error: <err>"）。
func helmCLIError(err error) string {
	if err == nil {
		return ""
	}
	return "Error: " + err.Error()
}

// helmReleaseReadError 渲染三读（getValues/getManifest/getNotes）失败时的 .data。
//
// 原版机制（HelmService.java:422-464 等三处）：shell-out helm，把
// **stdout+stderr 合并输出原样返回**，不检查退出码；只有
// InterruptedException|IOException（helm 二进制缺失/被中断）才 return ""。
//
// ⚠️ ISSUE-056 的「空串」结论**已被推翻**（2026-11-28 对拍台活体取证）：
// 当时的原版环境**没装 helm 二进制** ⇒ ProcessBuilder.start() 抛 IOException
// ⇒ 走 return "" 分支 ⇒ 把「环境缺 helm」误当成了原版语义。
// 给原版容器装上 helm v3.16.4 后复测（kb-orig@19080 vs 复刻@19090）：
//
//	集群不存在：原版 .data = "Error: Kubernetes cluster unreachable: the server
//	                        could not find the requested resource"
//	集群已登记但打不通：原版 .data = "Error: Kubernetes cluster unreachable: an
//	                        error on the server (\"{...502 原文...}\") has prevented
//	                        the request from succeeding"
//
// ⇒ 复刻对齐为「原样渲染 helm CLI 的 Error: 文案」：
//   - 集群不存在 ⇒ errHelmClusterUnreachable（其文案即原版 helm 对代理 404 的报错）
//     ⇒ helmCLIError 渲染成 "Error: Kubernetes cluster unreachable: ..."；
//   - 集群打不通 ⇒ helm SDK 拿到代理 502 的响应体（须代理那条 502 **不带
//     Content-Type**，否则 client-go 只会吐 "unknown"，见 response.FailNoContentType）。
func helmReleaseReadError(err error) string {
	if err == nil {
		return ""
	}
	return helmCLIError(err)
}

// ---------------------------------------------------------------------------
// 读接口
// ---------------------------------------------------------------------------

// helmListReleases 实现 GET /api/helm.kuboard.cn/v4/{clusterId}/namespaces/{ns}/releases。
//
// 对应原 HelmService.listReleases：helm list 失败 ⇒ 返回空数组。
func (s *Services) helmListReleases(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerListReleasesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	cfg, err := s.helmActionConfig(r.ClusterId, jwt, r.Ns)
	if err != nil {
		response.OK(c, []helmReleaseSummaryOut{})
		return
	}
	act := action.NewList(cfg)
	releases, err := act.Run()
	if err != nil {
		logx.Warn("helm list 失败", "cluster", r.ClusterId, "ns", r.Ns, "err", err)
		response.OK(c, []helmReleaseSummaryOut{})
		return
	}
	out := make([]helmReleaseSummaryOut, 0, len(releases))
	for _, rel := range releases {
		out = append(out, helmSummaryOf(rel))
	}
	response.OK(c, out)
}

// helmSummaryOf 把 SDK 的 release 转成原版的 HelmReleaseSummary。
func helmSummaryOf(rel *release.Release) helmReleaseSummaryOut {
	chart := helmChartLabel(rel)
	summary := helmReleaseSummaryOut{
		Name:       rel.Name,
		Namespace:  rel.Namespace,
		Revision:   rel.Version,
		Status:     rel.Info.Status.String(),
		Chart:      chart,
		AppVersion: helmChartAppVersion(rel),
		// ⚠ 列表 Summary.updated 用 helm list CLI 口径（Go time.String()）；
		// detail / revisions 仍用 RFC3339Nano（见 helmFormatTime 注释）。
		Updated: helmListUpdatedTime(rel.Info.LastDeployed.Time),
	}
	if chart != "" {
		if idx := strings.LastIndex(chart, "-"); idx > 0 {
			summary.ChartName = chart[:idx]
			version := chart[idx+1:]
			summary.ChartVersion = &version
		} else {
			summary.ChartName = chart
		}
	}
	return summary
}

// helmChartLabel 返回 "name-version" 形态的 chart 标识。
func helmChartLabel(rel *release.Release) string {
	if rel == nil || rel.Chart == nil || rel.Chart.Metadata == nil {
		return ""
	}
	name := rel.Chart.Metadata.Name
	if rel.Chart.Metadata.Version == "" {
		return name
	}
	return name + "-" + rel.Chart.Metadata.Version
}

// helmChartAppVersion 返回 chart 的 appVersion。
func helmChartAppVersion(rel *release.Release) string {
	if rel == nil || rel.Chart == nil || rel.Chart.Metadata == nil {
		return ""
	}
	return rel.Chart.Metadata.AppVersion
}

// helmFormatTime 按 helm status / helm history JSON 的时间格式渲染（RFC3339Nano）。
func helmFormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

// helmListUpdatedTime 按 helm list CLI（`-o json`）的 updated 文本渲染。
//
// 原版 HelmService.listReleases 调 `helm list --output json`，其 updated 字段来自
// helm cmd/helm/list.go 的 releaseElement：`LastDeployed.String()`（即 Go
// time.Time.String()，形如 `2026-12-15 18:02:44.890778 +0800 CST`；零值输出 "-"）。
// 复刻此前对列表/详情/历史统一用 RFC3339Nano ⇒ 列表 updated 与原版不同型；
// 原版前端用 dayjs 格式化这个 Go 时间串，与 RFC3339 的解析结果差 14 小时
// ⇒ 页面「更新时间」列也不一致（2026-12-15 43 非空态对拍发现）。
//
// ⚠ 只有列表 Summary 用本函数：detail（helm status JSON 的 info.last_deployed）与
// revisions（helm history JSON 的 updated）原版都是 RFC3339，保持 helmFormatTime。
func helmListUpdatedTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.String()
}

// helmGetRelease 实现 GET .../releases/{name}。
//
// 对应原 HelmService.getRelease：helm status 失败 ⇒ 返回空的 HelmReleaseDetail
// （只有 revision=0，其余字段不出现）。
func (s *Services) helmGetRelease(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerGetReleaseReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	cfg, err := s.helmActionConfig(r.ClusterId, jwt, r.Ns)
	if err != nil {
		response.OK(c, &helmReleaseDetailOut{})
		return
	}
	act := action.NewStatus(cfg)
	rel, err := act.Run(r.Name)
	if err != nil {
		logx.Warn("helm status 失败", "cluster", r.ClusterId, "ns", r.Ns, "name", r.Name, "err", err)
		response.OK(c, &helmReleaseDetailOut{})
		return
	}
	response.OK(c, helmDetailOf(rel))
}

// helmDetailOf 把 SDK 的 release 转成原版的 HelmReleaseDetail。
func helmDetailOf(rel *release.Release) *helmReleaseDetailOut {
	detail := &helmReleaseDetailOut{Revision: rel.Version}
	detail.Name = helmStrPtr(rel.Name)
	detail.Namespace = helmStrPtr(rel.Namespace)
	detail.Status = helmStrPtr(rel.Info.Status.String())
	detail.Updated = helmStrPtr(helmFormatTime(rel.Info.LastDeployed.Time))

	// ⚠ 不填 chart / chartName / chartVersion：原版 getRelease 读的是
	// `helm status --output json` 的顶层 chart（HelmService.java:314-324），而
	// helm 3.x 的 status JSON 顶层只有 info/manifest/name/namespace/version
	// （没有 chart 键）⇒ `asString(null)` 为空 ⇒ 原版详情响应里这三键不出现
	// （2026-12-15 43 非空态对拍实证：原版 detail 仅 6 键，复刻此前从 SDK 的
	// rel.Chart 多填了这 3 键）。revisions（helm history JSON 的 chart 是字符串）
	// 仍照常输出 chart。

	// 原版先取 info.description，再被 info.notes 覆盖（非空才写）。
	if desc := strings.TrimSpace(rel.Info.Description); desc != "" {
		detail.Description = helmStrPtr(desc)
	}
	if notes := strings.TrimSpace(rel.Info.Notes); notes != "" {
		detail.Description = helmStrPtr(notes)
	}
	return detail
}

// helmStrPtr 返回字符串指针（空串也返回非 nil，对齐原版 asString 的语义）。
func helmStrPtr(s string) *string {
	v := s
	return &v
}

// helmGetReleaseResources 实现 GET .../releases/{name}/resources。
//
// 对应原 HelmService.getReleaseResources（HelmWaitMonitor.pollResourceStatus）：
// 直接查集群的 pods / deployments，失败 ⇒ 空数组。
func (s *Services) helmGetReleaseResources(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerGetReleaseResourcesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	statuses := s.helmPollResourceStatus(r.ClusterId, r.Ns, r.Name)
	response.OK(c, statuses)
}

// helmPollResourceStatus 查询 release 关联的 Pod / Deployment 状态。
func (s *Services) helmPollResourceStatus(clusterID, namespace, releaseName string) []helmResourceStatusOut {
	out := []helmResourceStatusOut{}
	client, err := s.helmClusterClient(clusterID)
	if err != nil {
		return out
	}
	selector := "app.kubernetes.io/instance%3D" + releaseName

	// Pods 与 Deployments 两次查询互不依赖：并行发出（输出顺序仍保持 Pods → Deployments）。
	var podsBody, deployBody string
	var podsErr, deployErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		podsBody, podsErr = helmClusterGet(client, "/api/v1/namespaces/"+namespace+"/pods?labelSelector="+selector)
	}()
	go func() {
		defer wg.Done()
		deployBody, deployErr = helmClusterGet(client, "/apis/apps/v1/namespaces/"+namespace+"/deployments?labelSelector="+selector)
	}()
	wg.Wait()
	if podsErr == nil {
		out = append(out, helmParsePodStatuses(podsBody)...)
	}
	if deployErr == nil {
		out = append(out, helmParseDeploymentStatuses(deployBody)...)
	}
	return out
}

// helmClusterClient 构造集群 REST 客户端。
func (s *Services) helmClusterClient(clusterID string) (*cluster.Client, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, errHelmClusterUnreachable
	}
	return cluster.BuildClient(&row)
}

// helmClusterGet 发起一次集群 GET 请求。
func helmClusterGet(client *cluster.Client, path string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, client.Host+path, nil)
	if err != nil {
		return "", err
	}
	if client.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+client.BearerToken)
	}
	resp, err := client.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	buf := new(strings.Builder)
	if _, err := io.Copy(buf, resp.Body); err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("集群接口返回 %d", resp.StatusCode)
	}
	return buf.String(), nil
}

// helmParsePodStatuses 解析 Pod 列表（对应原 HelmWaitMonitor.parsePodStatuses）。
func helmParsePodStatuses(body string) []helmResourceStatusOut {
	out := []helmResourceStatusOut{}
	var root map[string]any
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		return out
	}
	items, ok := root["items"].([]any)
	if !ok {
		return out
	}
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		meta, _ := obj["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		status, _ := obj["status"].(map[string]any)
		phase, _ := status["phase"].(string)
		if phase == "" {
			phase = "Unknown"
		}
		reason, message := helmPodFailureReason(status)
		display := phase
		if reason != "" {
			display = reason
		}
		out = append(out, helmResourceStatusOut{
			Kind:    "Pod",
			Name:    name,
			Status:  display,
			Reason:  reason,
			Message: message,
		})
	}
	return out
}

// helmPodFailureReason 提取 Pod 容器状态的失败原因。
func helmPodFailureReason(status map[string]any) (string, string) {
	statuses, ok := status["containerStatuses"].([]any)
	if !ok {
		return "", ""
	}
	for _, item := range statuses {
		cs, ok := item.(map[string]any)
		if !ok {
			continue
		}
		state, _ := cs["state"].(map[string]any)
		for _, key := range []string{"waiting", "terminated"} {
			s, ok := state[key].(map[string]any)
			if !ok {
				continue
			}
			reason, _ := s["reason"].(string)
			if reason == "" {
				continue
			}
			message, _ := s["message"].(string)
			return reason, message
		}
	}
	return "", ""
}

// helmParseDeploymentStatuses 解析 Deployment 列表。
func helmParseDeploymentStatuses(body string) []helmResourceStatusOut {
	out := []helmResourceStatusOut{}
	var root map[string]any
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		return out
	}
	items, ok := root["items"].([]any)
	if !ok {
		return out
	}
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		meta, _ := obj["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		status, _ := obj["status"].(map[string]any)
		replicas := helmJSONInt(status["replicas"])
		ready := helmJSONInt(status["readyReplicas"])
		display := "Progressing"
		if ready >= replicas {
			display = "Ready"
		}
		out = append(out, helmResourceStatusOut{
			Kind:          "Deployment",
			Name:          name,
			Status:        display,
			ReadyReplicas: ready,
			Replicas:      replicas,
		})
	}
	return out
}

// helmJSONInt 取 JSON 数值。
func helmJSONInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}

// helmGetManagedResources 实现 GET .../releases/{name}/managed-resources。
//
// 对应原 HelmService.getManagedResources：解析 manifest 得到受管对象，
// 再逐个查集群里的实时状态；任何一步失败 ⇒ 空数组。
func (s *Services) helmGetManagedResources(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerGetManagedResourcesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	out := []helmManagedResourceOut{}
	client, err := s.helmClusterClient(r.ClusterId)
	if err != nil {
		response.OK(c, out)
		return
	}
	manifest, err := s.helmManifest(r.ClusterId, r.Ns, r.Name, 0, jwt)
	if err != nil || strings.TrimSpace(manifest) == "" {
		response.OK(c, out)
		return
	}
	refs := helmParseManifestObjects(manifest, r.Ns)
	out = fetchHelmManagedResources(refs, func(url string) (string, error) {
		return helmClusterGet(client, url)
	})
	response.OK(c, out)
}

// helmManagedResourceFetchConcurrency 是受管资源实时状态并发拉取上限。
const helmManagedResourceFetchConcurrency = 8

// fetchHelmManagedResources 并发拉取 manifest 里各对象的实时状态。
//
// 输出顺序与 refs 原序一致（url 为空的跳过），逐对象失败仍产出一条
// status="查询失败"（与原串行实现逐项等价）；仅把 N 次串行 RTT 降为有界并发。
func fetchHelmManagedResources(refs []helmManifestObject, get func(url string) (string, error)) []helmManagedResourceOut {
	type fetchItem struct {
		ref helmManifestObject
		url string
	}
	items := make([]fetchItem, 0, len(refs))
	for _, ref := range refs {
		if url := helmResourceURL(ref); url != "" {
			items = append(items, fetchItem{ref: ref, url: url})
		}
	}
	if len(items) == 0 {
		return []helmManagedResourceOut{}
	}
	results := make([]helmManagedResourceOut, len(items))
	workers := min(len(items), helmManagedResourceFetchConcurrency)
	jobs := make(chan int, len(items))
	for i := range items {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				item := items[idx]
				body, err := get(item.url)
				if err != nil {
					// 原版 fetchObject 失败时返回 null ⇒ status="查询失败"
					results[idx] = helmManagedResourceOut{
						Kind:            item.ref.kind,
						Name:            item.ref.name,
						Namespace:       item.ref.namespace,
						Status:          "查询失败",
						APIGroupVersion: item.ref.apiGroupVersion,
						Resource:        item.ref.resource,
					}
					continue
				}
				results[idx] = helmParseManagedResource(item.ref, body)
			}
		}()
	}
	wg.Wait()
	out := make([]helmManagedResourceOut, 0, len(results))
	return append(out, results...)
}

// helmManifestObject 是 manifest 里解析出来的一个 K8s 对象引用。
type helmManifestObject struct {
	kind            string
	name            string
	namespace       string
	apiGroupVersion string
	resource        string
	namespaced      bool
}

// helmKindPath 是 kind ⇒ (apiGroupVersion, resource, namespaced) 的映射，
// 对齐原 HelmService 的 KIND_PATHS 静态表。
type helmKindPath struct {
	apiGroupVersion string
	resource        string
	namespaced      bool
}

// helmKindPaths 是原版 KIND_PATHS 的 Go 形态。
var helmKindPaths = map[string]helmKindPath{
	"Pod":                      {"v1", "pods", true},
	"Service":                  {"v1", "services", true},
	"ConfigMap":                {"v1", "configmaps", true},
	"Secret":                   {"v1", "secrets", true},
	"PersistentVolumeClaim":    {"v1", "persistentvolumeclaims", true},
	"ServiceAccount":           {"v1", "serviceaccounts", true},
	"Endpoints":                {"v1", "endpoints", true},
	"PersistentVolume":         {"v1", "persistentvolumes", false},
	"Namespace":                {"v1", "namespaces", false},
	"Deployment":               {"apps/v1", "deployments", true},
	"StatefulSet":              {"apps/v1", "statefulsets", true},
	"DaemonSet":                {"apps/v1", "daemonsets", true},
	"ReplicaSet":               {"apps/v1", "replicasets", true},
	"Job":                      {"batch/v1", "jobs", true},
	"CronJob":                  {"batch/v1", "cronjobs", true},
	"Ingress":                  {"networking.k8s.io/v1", "ingresses", true},
	"NetworkPolicy":            {"networking.k8s.io/v1", "networkpolicies", true},
	"IngressClass":             {"networking.k8s.io/v1", "ingressclasses", false},
	"Role":                     {"rbac.authorization.k8s.io/v1", "roles", true},
	"RoleBinding":              {"rbac.authorization.k8s.io/v1", "rolebindings", true},
	"ClusterRole":              {"rbac.authorization.k8s.io/v1", "clusterroles", false},
	"ClusterRoleBinding":       {"rbac.authorization.k8s.io/v1", "clusterrolebindings", false},
	"StorageClass":             {"storage.k8s.io/v1", "storageclasses", false},
	"HorizontalPodAutoscaler":  {"autoscaling/v2", "horizontalpodautoscalers", true},
	"CustomResourceDefinition": {"apiextensions.k8s.io/v1", "customresourcedefinitions", false},
}

// helmParseManifestObjects 解析 manifest 里的 K8s 对象。
func helmParseManifestObjects(manifest, defaultNamespace string) []helmManifestObject {
	out := []helmManifestObject{}
	for _, doc := range helmSplitYAMLDocs(manifest) {
		var obj map[string]any
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			continue
		}
		kind, _ := obj["kind"].(string)
		if kind == "" {
			continue
		}
		meta, _ := obj["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		if name == "" {
			continue
		}
		kp, ok := helmKindPaths[kind]
		if !ok {
			continue
		}
		ns, _ := meta["namespace"].(string)
		if kp.namespaced {
			if ns == "" {
				ns = defaultNamespace
			}
		} else {
			ns = ""
		}
		out = append(out, helmManifestObject{
			kind:            kind,
			name:            name,
			namespace:       ns,
			apiGroupVersion: kp.apiGroupVersion,
			resource:        kp.resource,
			namespaced:      kp.namespaced,
		})
	}
	return out
}

// helmSplitYAMLDocs 按 "---" 拆分多文档 YAML。
func helmSplitYAMLDocs(manifest string) []string {
	raw := strings.Split(manifest, "\n---")
	out := make([]string, 0, len(raw))
	for _, doc := range raw {
		trimmed := strings.TrimSpace(doc)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

// helmResourceURL 拼出集群里某个对象的查询路径。
func helmResourceURL(ref helmManifestObject) string {
	if ref.namespaced {
		if ref.apiGroupVersion == "v1" {
			return "/api/v1/namespaces/" + ref.namespace + "/" + ref.resource + "/" + ref.name
		}
		return "/apis/" + ref.apiGroupVersion + "/namespaces/" + ref.namespace + "/" + ref.resource + "/" + ref.name
	}
	if ref.apiGroupVersion == "v1" {
		return "/api/v1/" + ref.resource + "/" + ref.name
	}
	return "/apis/" + ref.apiGroupVersion + "/" + ref.resource + "/" + ref.name
}

// helmParseManagedResource 把集群返回的对象转成 HelmManagedResource。
func helmParseManagedResource(ref helmManifestObject, body string) helmManagedResourceOut {
	res := helmManagedResourceOut{
		Kind:            ref.kind,
		Name:            ref.name,
		Namespace:       ref.namespace,
		APIGroupVersion: ref.apiGroupVersion,
		Resource:        ref.resource,
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		res.Status = "解析失败"
		return res
	}
	meta, _ := obj["metadata"].(map[string]any)
	created, _ := meta["creationTimestamp"].(string)
	res.CreationTimestamp = created
	status, _ := obj["status"].(map[string]any)

	switch ref.kind {
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet":
		res.Replicas = helmJSONInt(status["replicas"])
		res.ReadyReplicas = helmJSONInt(status["readyReplicas"])
		if res.Replicas > 0 && res.ReadyReplicas >= res.Replicas {
			res.Status = "Ready"
		} else {
			res.Status = "Progressing"
		}
	case "Pod":
		phase, _ := status["phase"].(string)
		if phase == "" {
			phase = "Unknown"
		}
		reason, _ := helmPodFailureReason(status)
		if reason != "" {
			res.Status = reason
		} else {
			res.Status = phase
		}
		res.Message = reason
	case "Job":
		succeeded := helmJSONInt(status["succeeded"])
		failed := helmJSONInt(status["failed"])
		active := helmJSONInt(status["active"])
		res.Replicas = succeeded + failed + active
		res.ReadyReplicas = succeeded
		switch {
		case failed > 0:
			res.Status = "Failed"
		case succeeded > 0 && active == 0:
			res.Status = "Succeeded"
		default:
			res.Status = "Running"
		}
	case "PersistentVolumeClaim":
		phase, _ := status["phase"].(string)
		if phase == "" {
			phase = "Pending"
		}
		res.Status = phase
	default:
		res.Status = "Ready"
	}
	return res
}

// helmListRevisions 实现 GET .../releases/{name}/revisions。
//
// 对应原 HelmService.listRevisions：helm history 失败 ⇒ 空数组。
func (s *Services) helmListRevisions(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerListRevisionsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	cfg, err := s.helmActionConfig(r.ClusterId, jwt, r.Ns)
	if err != nil {
		response.OK(c, []helmReleaseRevisionOut{})
		return
	}
	act := action.NewHistory(cfg)
	act.Max = 255
	revisions, err := act.Run(r.Name)
	if err != nil {
		logx.Warn("helm history 失败", "cluster", r.ClusterId, "ns", r.Ns, "name", r.Name, "err", err)
		response.OK(c, []helmReleaseRevisionOut{})
		return
	}
	out := make([]helmReleaseRevisionOut, 0, len(revisions))
	for _, rev := range revisions {
		out = append(out, helmReleaseRevisionOut{
			Revision:    rev.Version,
			Updated:     helmFormatTime(rev.Info.LastDeployed.Time),
			Status:      rev.Info.Status.String(),
			Chart:       helmChartLabel(rev),
			Description: rev.Info.Description,
		})
	}
	response.OK(c, out)
}

// helmGetValues 实现 GET .../revisions/{revision}/values。
//
// 对应原 HelmService.getValues：helm get values 的原始输出（失败时是 CLI 的
// "Error: ..." 文案），这里用 SDK 取值后按 YAML 渲染；
// 集群不存在 ⇒ 空串（对齐原版实测，见 helmReleaseReadError / ISSUE-056）。
func (s *Services) helmGetValues(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerGetValuesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	cfg, err := s.helmActionConfig(r.ClusterId, jwt, r.Ns)
	if err != nil {
		response.OK(c, helmReleaseReadError(err))
		return
	}
	act := action.NewGetValues(cfg)
	act.Version = int(r.Revision)
	values, err := act.Run(r.Name)
	if err != nil {
		response.OK(c, helmReleaseReadError(err))
		return
	}
	text, err := yaml.Marshal(values)
	if err != nil {
		response.OK(c, helmReleaseReadError(err))
		return
	}
	body := helmValuesTextWithHeader(len(values) > 0, strings.TrimRight(string(text), "\n"))
	response.OK(c, body)
}

// helmGetManifest 实现 GET .../revisions/{revision}/manifest。
func (s *Services) helmGetManifest(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerGetManifestReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	manifest, err := s.helmManifest(r.ClusterId, r.Ns, r.Name, int(r.Revision), jwt)
	if err != nil {
		response.OK(c, helmReleaseReadError(err))
		return
	}
	response.OK(c, manifest)
}

// helmManifest 取 release 的 manifest（revision<=0 表示最新版本）。
func (s *Services) helmManifest(clusterID, namespace, name string, revision int, jwt string) (string, error) {
	cfg, err := s.helmActionConfig(clusterID, jwt, namespace)
	if err != nil {
		return "", err
	}
	act := action.NewGet(cfg)
	act.Version = revision
	rel, err := act.Run(name)
	if err != nil {
		return "", err
	}
	return rel.Manifest, nil
}

// helmGetNotes 实现 GET .../revisions/{revision}/notes。
func (s *Services) helmGetNotes(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerGetNotesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)

	cfg, err := s.helmActionConfig(r.ClusterId, jwt, r.Ns)
	if err != nil {
		response.OK(c, helmReleaseReadError(err))
		return
	}
	act := action.NewGet(cfg)
	act.Version = int(r.Revision)
	rel, err := act.Run(r.Name)
	if err != nil {
		response.OK(c, helmReleaseReadError(err))
		return
	}
	response.OK(c, rel.Info.Notes)
}

// ---------------------------------------------------------------------------
// SSE 事件流
// ---------------------------------------------------------------------------

// helmAcceptsEventStream 判断 Accept 头是否接受 text/event-stream。
//
// 对齐 Spring 的内容协商：空、*/*、text/*、text/event-stream 均接受；
// 带 q=0 的类型视为拒绝。
func helmAcceptsEventStream(accept string) bool {
	accept = strings.TrimSpace(accept)
	if accept == "" {
		return true
	}
	for part := range strings.SplitSeq(accept, ",") {
		segments := strings.Split(part, ";")
		media := strings.TrimSpace(segments[0])
		acceptable := media == "*/*" || media == "text/*" || media == "text/event-stream"
		if !acceptable {
			continue
		}
		q := 1.0
		for _, seg := range segments[1:] {
			seg = strings.TrimSpace(seg)
			if strings.HasPrefix(seg, "q=") {
				if v, err := strconv.ParseFloat(strings.TrimSpace(seg[2:]), 64); err == nil {
					q = v
				}
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

// helmStreamEvents 实现 GET .../releases/{name}/events（SSE）。
//
// 对应原 HelmService.streamEvents：
//
//	· 先推 connected 事件
//	· sessionId 为空 ⇒ 立即结束
//	· session 不存在 ⇒ 推 error 事件后结束
//	· 否则回放历史事件并持续跟随
func (s *Services) helmStreamEvents(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerStreamEventsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// 原版 @GetMapping(produces = "text/event-stream")：Accept 头不接受该类型时
	// Spring 返回 406 Not Acceptable（RFC 7807）。
	if !helmAcceptsEventStream(string(c.GetHeader("Accept"))) {
		problem.Write(c, http.StatusNotAcceptable, "Not Acceptable",
			"Acceptable representations: [text/event-stream].")
		return
	}

	w := sse.NewWriter(c)
	c.Response.Header.SetContentType("text/event-stream")

	_ = w.WriteEvent("", "connected", []byte("SSE connected for "+r.Name))
	if r.SessionId == "" {
		return
	}

	session := helmSessions.lookup(r.SessionId)
	if session == nil {
		_ = w.WriteEvent("", "error", []byte("Session not found: "+r.SessionId))
		return
	}

	cursor := 0
	for {
		history := session.history()
		if cursor < len(history) {
			ev := history[cursor]
			cursor++
			data, err := json.Marshal(ev)
			if err != nil {
				return
			}
			eventType := ev.Type
			if eventType == "" {
				eventType = "message"
			}
			_ = w.WriteEvent("", eventType, data)
			if ev.Terminated {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		if err := w.WriteComment("heartbeat"); err != nil {
			// 写失败 = 客户端已断开。此前忽略错误 + ctx 永不取消（hertz handler
			// ctx 在链返回后才取消）⇒ goroutine 每秒空转（每次还全量拷贝事件
			// 切片），直到会话终态或 30min 写超时。
			logx.Warn("Helm SSE 心跳写失败，结束会话", "err", err)
			return
		}
		if helmSessions.lookup(r.SessionId) == nil && cursor >= len(session.history()) {
			return
		}
	}
}

// ---------------------------------------------------------------------------
// 写接口
// ---------------------------------------------------------------------------

// helmRequestToken 取当前请求的 Bearer 令牌（helm 用它访问集群代理）。
func helmRequestToken(c *app.RequestContext) string {
	return auth.BearerToken(string(c.GetHeader("Authorization")))
}

// helmCurrentUserID 取当前用户 ID（对齐原 SecurityContext.getName()）。
func helmCurrentUserID(ctx context.Context) string {
	u := auth.FromContext(ctx)
	if u == nil || u.Username == "" {
		return "anonymous"
	}
	return u.Username
}

// validateReleaseName 校验 release 名字（对应原 HelmService.validateReleaseName）。
func validateReleaseName(name string) error {
	if name == "" {
		return errors.New("releaseName 不能为空")
	}
	if len(name) > 63 || !helmRFC1123.MatchString(name) {
		return errors.New("releaseName 必须为 RFC 1123 label（小写字母/数字/中划线，最长 63 字符）")
	}
	return nil
}

// helmRFC1123 是 release 名的合法字符集。
var helmRFC1123 = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// helmSubmitResponse 输出「已提交」类响应。
//
// 对应原版：KuboardResponse.success(data) 后 setCode(202)+setMessage(...)，
// HTTP 状态码仍是 200。
func helmSubmitResponse(c *app.RequestContext, message string, sessionID, eventStreamURL string) {
	data := newOrderedMap().
		Put("sessionId", sessionID).
		Put("eventStreamUrl", eventStreamURL)
	msg := message
	c.JSON(http.StatusOK, response.Response{
		Code:      202,
		Message:   &msg,
		Data:      data,
		Timestamp: response.Now(),
	})
}

// helmEventStreamURL 拼出某个 release 的 SSE 地址。
func helmEventStreamURL(clusterID, namespace, name string) string {
	return "/api/helm.kuboard.cn/v4/" + clusterID + "/namespaces/" + namespace + "/releases/" + name + "/events"
}

// helmInstall 实现 POST .../releases。
func (s *Services) helmInstall(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerInstallReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if err := validateReleaseName(r.Name); err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	jwt := helmRequestToken(c)
	userID := helmCurrentUserID(ctx)

	if r.DryRun {
		// 原版 dryRun 只是做一次 helm template 校验，不建会话。
		if err := s.helmDryRun(r.ClusterId, r.Ns, r, jwt, userID, false); err != nil {
			helmDryRunFail(c, err)
			return
		}
		helmSubmitResponse(c, "Helm install 已提交，事件通过 SSE 推送", helmShortUID(), helmEventStreamURL(r.ClusterId, r.Ns, r.Name))
		return
	}

	session := helmSessions.create(userID, r.ClusterId, r.Name, r.Ns, "install")
	// 走带缓冲的 worker 池（原版 ThreadPoolExecutor(2,8,queue=100,AbortPolicy)）；
	// 池满 ⇒ 拒绝，对应原版 RejectedExecutionException ⇒ HTTP 500。
	if err := helmAsyncOps.Submit(func() { s.helmRunInstall(session, r, jwt) }); err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	helmSubmitResponse(c, "Helm install 已提交，事件通过 SSE 推送", session.sessionID, helmEventStreamURL(r.ClusterId, r.Ns, r.Name))
}

// helmUpgrade 实现 PUT .../releases/{name}。
func (s *Services) helmUpgrade(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerUpgradeReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if err := validateReleaseName(r.Name); err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	jwt := helmRequestToken(c)
	userID := helmCurrentUserID(ctx)

	if r.DryRun {
		if err := s.helmDryRun(r.ClusterId, r.Ns, &helm.HelmControllerInstallReq{
			ClusterId: r.ClusterId, Namespace: r.Ns, Name: r.Name, Chart: r.Chart,
			Version: r.Version, Values: r.Values, Timeout: r.Timeout, ChartUploadId: r.ChartUploadId,
		}, jwt, userID, true); err != nil {
			helmDryRunFail(c, err)
			return
		}
		helmSubmitResponse(c, "Helm upgrade 已提交，事件通过 SSE 推送", helmShortUID(), helmEventStreamURL(r.ClusterId, r.Ns, r.Name))
		return
	}

	session := helmSessions.create(userID, r.ClusterId, r.Name, r.Ns, "upgrade")
	if err := helmAsyncOps.Submit(func() { s.helmRunUpgrade(session, r, jwt) }); err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	helmSubmitResponse(c, "Helm upgrade 已提交，事件通过 SSE 推送", session.sessionID, helmEventStreamURL(r.ClusterId, r.Ns, r.Name))
}

// helmRollback 实现 POST .../releases/{name}/rollback。
func (s *Services) helmRollback(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerRollbackReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)
	userID := helmCurrentUserID(ctx)

	session := helmSessions.create(userID, r.ClusterId, r.Name, r.Ns, "rollback")
	if err := helmAsyncOps.Submit(func() { s.helmRunRollback(session, int(r.Revision), r.Wait, int(r.Timeout), jwt) }); err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	helmSubmitResponse(c, "Rollback 已提交", session.sessionID, helmEventStreamURL(r.ClusterId, r.Ns, r.Name))
}

// helmUninstall 实现 DELETE .../releases/{name}。
func (s *Services) helmUninstall(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerUninstallReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	jwt := helmRequestToken(c)
	userID := helmCurrentUserID(ctx)

	session := helmSessions.create(userID, r.ClusterId, r.Name, r.Ns, "uninstall")
	if err := helmAsyncOps.Submit(func() { s.helmRunUninstall(session, jwt) }); err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	helmSubmitResponse(c, "Uninstall 已提交", session.sessionID, helmEventStreamURL(r.ClusterId, r.Ns, r.Name))
}

// helmCancelRejection 是取消被拒的原因（对齐原版 cancel 的 40401/40901 分支）。
type helmCancelRejection struct {
	status  int
	code    int
	message string
	data    any
}

// helmCancelOperation 对齐原版 HelmService.cancel（HelmService.java:950-990）的核心语义：
//
//	· 会话不存在 ⇒ 40401
//	· 会话已结束 ⇒ 40901（带 currentStatus）
//	· 取消成功 ⇒ 真正中止在飞操作（原版 destroyForcibly 杀进程；Go：取消会话
//	  ctx ⇒ RunWithContext / 集群请求立即中断）→ 推 CANCELED 终态事件 →
//	  失效会话 → 落 helm_cancel 操作级审计。
//
// 关于「终态事件是否被丢弃」的原版考证：CANCELED 由 cancel 本身在 invalidate
// **之前**推送（:957-958），客户端能收到；而被杀操作收尾时 catch 里再推的
// FAILED 因会话已失效被 pushEvent 丢弃（HelmSessionRegistry.java:57-58
// "event dropped"）。这里按原版来：CANCELED 是唯一送达的终态事件。
func (s *Services) helmCancelOperation(userID, clusterID, namespace, name, sessionID string) (*helmCancelResponseOut, *helmCancelRejection) {
	session := helmSessions.lookup(sessionID)
	if session == nil {
		return nil, &helmCancelRejection{status: http.StatusNotFound, code: 40401,
			message: "session not found: " + sessionID}
	}
	history := session.history()
	current := "TERMINATED"
	for _, ev := range history {
		if ev.Terminated {
			current = ev.Type
		}
	}
	if session.isTerminated() || current != "TERMINATED" {
		return nil, &helmCancelRejection{status: http.StatusConflict, code: 40901,
			message: "session already ended, cannot cancel",
			data:    newOrderedMap().Put("currentStatus", current)}
	}

	// 真正中止：取消会话上下文，在飞的 helm 操作随之中断。
	if cancel := session.takeCancelFunc(); cancel != nil {
		cancel()
	}
	canceledAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	helmSessions.push(sessionID, &helmEvent{
		SessionID:   sessionID,
		ReleaseName: name,
		Namespace:   namespace,
		Action:      "cancel",
		Type:        "CANCELED",
		ExitCode:    137,
		LogLine:     "Operation canceled by user",
		Completed:   true,
		Terminated:  true,
	})
	helmSessions.invalidate(sessionID)
	s.helmAuditRecord(userID, clusterID, name, "helm_cancel")

	return &helmCancelResponseOut{
		SessionID:  sessionID,
		Canceled:   true,
		CanceledAt: canceledAt,
		ExitCode:   137,
	}, nil
}

// helmCancel 实现 POST .../releases/{name}/sessions/{sessionId}/cancel。
//
// 对应原 HelmService.cancel：
//
//	· 会话不存在 ⇒ 404 / code 40401
//	· 会话已结束 ⇒ 409 / code 40901
//	· 取消成功 ⇒ 202 / code 202
func (s *Services) helmCancel(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmControllerCancelReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	data, rejection := s.helmCancelOperation(helmCurrentUserID(ctx), r.ClusterId, r.Ns, r.Name, r.SessionId)
	if rejection != nil {
		helmFail(c, rejection.status, rejection.code, rejection.message, rejection.data)
		return
	}
	msg := "cancel accepted"
	c.JSON(http.StatusOK, response.Response{
		Code:      202,
		Message:   &msg,
		Data:      data,
		Timestamp: response.Now(),
	})
}

// helmFail 输出带业务 code 的错误响应（原版的 KuboardException 支持 code≠HTTP 状态）。
func helmFail(c *app.RequestContext, httpStatus, code int, message string, data any) {
	msg := message
	c.JSON(httpStatus, response.Response{
		Code:      code,
		Message:   &msg,
		Data:      data,
		Timestamp: response.Now(),
	})
}

// ---------------------------------------------------------------------------
// 异步 Helm 操作
// ---------------------------------------------------------------------------

// errHelmExecutorRejected 是 worker 池打满时的拒绝错误（对齐原版 AbortPolicy
// 抛 RejectedExecutionException ⇒ HTTP 500）。
var errHelmExecutorRejected = errors.New("helm executor rejected: pool saturated (core=2, max=8, queue=100)")

// helmAsyncPool 是异步 Helm 操作的 worker 池，对齐原版 HelmService 的
// ThreadPoolExecutor(2, 8, keepAlive=60s, queue=100, AbortPolicy)
// （HelmService.java:82-108）的提交语义：
//
//	线程数 < core(2) ⇒ 直接起线程跑；
//	否则先入队（上限 100）；
//	队满且线程数 < max(8) ⇒ 起新线程直接跑；
//	队满且线程数 = 8 ⇒ 拒绝。
//
// 与 Java 的差异：Go 线程（goroutine）在队列空时退出，空闲后线程数回到 0
// （Java 核心线程常驻、超核线程 60s 后回收）——提交/并发/拒绝的可观测语义一致。
type helmAsyncPool struct {
	mu       sync.Mutex
	cond     *sync.Cond
	threads  int
	queue    []func()
	core     int
	max      int
	queueCap int
}

// newHelmAsyncPool 构造一个池。
func newHelmAsyncPool(core, max, queueCap int) *helmAsyncPool {
	p := &helmAsyncPool{core: core, max: max, queueCap: queueCap}
	p.cond = sync.NewCond(&p.mu)
	return p
}

// helmAsyncOps 是进程级的 Helm 异步操作池。
var helmAsyncOps = newHelmAsyncPool(2, 8, 100)

// Submit 提交一个任务；池满返回 errHelmExecutorRejected。
func (p *helmAsyncPool) Submit(task func()) error {
	p.mu.Lock()
	if p.threads < p.core {
		p.threads++
		p.mu.Unlock()
		go p.run(task)
		return nil
	}
	if len(p.queue) < p.queueCap {
		p.queue = append(p.queue, task)
		p.cond.Broadcast()
		p.mu.Unlock()
		return nil
	}
	if p.threads < p.max {
		p.threads++
		p.mu.Unlock()
		go p.run(task)
		return nil
	}
	p.mu.Unlock()
	logx.Warn("helm executor rejected", "core", p.core, "max", p.max, "queueCap", p.queueCap)
	return errHelmExecutorRejected
}

// run 执行一个任务，随后按 FIFO 消费队列；队列空则线程退出。
func (p *helmAsyncPool) run(task func()) {
	for {
		p.exec(task)
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.threads--
			p.mu.Unlock()
			return
		}
		task = p.queue[0]
		p.queue = p.queue[1:]
		p.mu.Unlock()
	}
}

// exec 执行单个任务并吞掉 panic（对齐 Java：任务异常只打死该线程，池继续工作；
// Go 里不 recover 会直接带崩进程）。
func (p *helmAsyncPool) exec(task func()) {
	defer func() {
		if rec := recover(); rec != nil {
			logx.Error("helm async op panicked", "panic", rec)
		}
	}()
	task()
}

// helmOpDeadlineSecs 计算操作硬超时（对齐原版 executeAndGetOutput 的 timeout 参数：
// install/upgrade/rollback = max(timeout,120)+30s（:646/:769/:856）；uninstall = 120s（:913））。
func helmOpDeadlineSecs(actionName string, timeoutSec int) int {
	if actionName == "uninstall" {
		return 120
	}
	if timeoutSec < 120 {
		timeoutSec = 120
	}
	return timeoutSec + 30
}

// helmAwaitOp 在带硬超时的上下文下执行 fn。
//
// 对齐原版 HelmCLIRunner.waitFor(timeout) → destroyForcibly → 500
// "Helm command timed out after ..."（HelmCLIRunner.java:148-155）：
// 超时立即返回错误，不再等 fn；fn 稍后的收尾事件由会话的终态守卫挡掉。
// fn 若尊重 ctx（install/upgrade 的 RunWithContext、transport 级中断），会更快返回。
func helmAwaitOp(ctx context.Context, timeout time.Duration, fn func(context.Context) (string, error)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type helmOpResult struct {
		out string
		err error
	}
	done := make(chan helmOpResult, 1)
	// async.GoSafe：裸 goroutine 里 panic 会按 Go 语义终止整个进程。
	async.GoSafe(func() {
		out, err := fn(ctx)
		done <- helmOpResult{out: out, err: err}
	})
	select {
	case res := <-done:
		if errors.Is(res.err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Helm command timed out after %d seconds", int(timeout/time.Second))
		}
		return res.out, res.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("Helm command timed out after %d seconds", int(timeout/time.Second))
		}
		return "", ctx.Err()
	}
}

// helmHeartbeatInterval / helmResourcePollInterval 对应原版的 5s 固定调度
// （HelmService.java:1295 / HelmWaitMonitor.java:43）；测试可调短。
var (
	helmHeartbeatInterval    = 5 * time.Second
	helmResourcePollInterval = 5 * time.Second
)

// helmStartHeartbeat 每 5s 推一条 HEARTBEAT 事件（对齐原版 startHeartbeat
// HelmService.java:1279-1296：带 elapsed/timeout 与倒计时文案）。
// 返回停止函数。
func (s *Services) helmStartHeartbeat(session *helmSession, actionName string, timeoutSec int) func() {
	start := time.Now()
	stop := make(chan struct{})
	// 间隔在**调用方**线程取一次再进 goroutine。
	//
	// 为什么：helmHeartbeatInterval 是测试可调的包级旋钮，若留到 goroutine 里再读，
	// 「测试改值」与「goroutine 读值」之间没有 happens-before 边 ⇒ go test -race 直接
	// 报 DATA RACE（实测：TestHelmHeartbeatEventFields 改间隔时，被上一个用例
	// TestHelmRunInstallUploadPath 启动的心跳 goroutine 读到同一地址）。
	//
	// 语义不变：ticker 一旦建成，间隔就固定了，这两次读取的差别只在『建表前那一刻』
	// 取到的是调用时刻的值还是 goroutine 首次调度的值——后者更不确定。
	interval := helmHeartbeatInterval
	async.GoSafe(func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				elapsed := int64(time.Since(start) / time.Second)
				to := int64(timeoutSec)
				s.helmPushEvent(session, &helmEvent{
					SessionID:      session.sessionID,
					ReleaseName:    session.release,
					Namespace:      session.namespace,
					Action:         actionName,
					Type:           "HEARTBEAT",
					LogLine:        fmt.Sprintf("等待 Helm %s 完成... (%ds/%ds)", actionName, elapsed, timeoutSec),
					ElapsedSeconds: &elapsed,
					TimeoutSeconds: &to,
				})
			}
		}
	})
	return func() { close(stop) }
}

// helmStartResourceMonitor 每 5s 轮询资源状态并推 RESOURCE_STATUS（对齐原版
// startResourceMonitor + HelmWaitMonitor.startMonitoring，:1298-1312）。
// poll 由调用方注入（生产传 helmPollResourceStatus 的闭包）。返回停止函数。
func (s *Services) helmStartResourceMonitor(session *helmSession, actionName string, poll func() []helmResourceStatusOut) func() {
	stop := make(chan struct{})
	// 同 helmStartHeartbeat：间隔在调用方线程取一次，避免与测试改值构成 data race。
	interval := helmResourcePollInterval
	async.GoSafe(func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.helmPushResourceStatus(session, actionName, poll())
			}
		}
	})
	return func() { close(stop) }
}

// helmPushResourceStatus 推一条 RESOURCE_STATUS 事件；空快照不推
// （对齐原版 poll 非空才回调 / pushFinalResourceStatus 空则 return）。
func (s *Services) helmPushResourceStatus(session *helmSession, actionName string, statuses []helmResourceStatusOut) {
	if len(statuses) == 0 {
		return
	}
	s.helmPushEvent(session, &helmEvent{
		SessionID:   session.sessionID,
		ReleaseName: session.release,
		Namespace:   session.namespace,
		Action:      actionName,
		Type:        "RESOURCE_STATUS",
		Resources:   statuses,
	})
}

// helmPushFinalResourceStatus 推终态资源快照（对齐原版 pushFinalResourceStatus
// HelmService.java:1337-1359：查询失败/为空都不影响收尾）。
func (s *Services) helmPushFinalResourceStatus(session *helmSession, actionName string, poll func() []helmResourceStatusOut) {
	defer func() {
		if rec := recover(); rec != nil {
			logx.Warn("推送终态资源快照失败", "release", session.release, "panic", rec)
		}
	}()
	s.helmPushResourceStatus(session, actionName, poll())
}

// helmPushLogLine 推一条 LOG 事件（对齐原版 pushSessionLogEvent :1559-1562：
// "[" + stream + "] " + line；SDK 日志视作 stdout 流）。
func (s *Services) helmPushLogLine(session *helmSession, actionName, line string) {
	s.helmPushEvent(session, &helmEvent{
		SessionID:   session.sessionID,
		ReleaseName: session.release,
		Namespace:   session.namespace,
		Action:      actionName,
		Type:        "LOG",
		LogLine:     "[stdout] " + line,
	})
}

// helmAuditActions 对齐原版 AuditEventService.HELM_ACTION_TO_VERB
// （AuditEventService.java:49-68）。
var helmAuditActions = map[string]string{
	"install":      "create",
	"upgrade":      "create",
	"rollback":     "create",
	"uninstall":    "delete",
	"helm_cancel":  "delete",
	"create_repo":  "create",
	"update_repo":  "update",
	"delete_repo":  "delete",
	"refresh_repo": "update",
}

// helmAuditInsertHook 是操作级审计的写入口（默认 s.auditInsert；测试可替换观察）。
var helmAuditInsertHook func(s *Services, e *db.TableAuditEvent)

// helmAuditRecord 写一条 helm 操作级审计，对齐原版 HelmAuditRecorder.record →
// AuditEventService.recordAuditEvent（HelmService.java:640-675）：
// appName=helm、hostName=kuboard-server、apiGroup=helm.kuboard.cn、
// resource=releases、scopeType=namespace、status=200、duration=0；
// 未知 action 回退 verb=create 并告警。写失败仅记日志（原版 catch Exception）。
func (s *Services) helmAuditRecord(userID, clusterID, instance, action string) {
	verb, ok := helmAuditActions[action]
	if !ok {
		logx.Warn("Unknown helm audit action, fallback to verb=create", "action", action)
		verb = "create"
	}
	now := time.Now()
	status := http.StatusOK
	var duration int64
	e := &db.TableAuditEvent{
		ID:        authNextUid(),
		RequestID: response.NewRequestID(),
		AppName:   "helm",
		HostName:  strPtr("kuboard-server"),
		UserID:    strPtr(userID),
		ClusterID: strPtr(clusterID),
		Instance:  strPtr(instance),
		APIGroup:  strPtr("helm.kuboard.cn"),
		Resource:  strPtr("releases"),
		Verb:      strPtr(verb),
		ScopeType: strPtr("namespace"),
		Status:    &status,
		ReqTime:   &now,
		RespTime:  &now,
		Duration:  &duration,
	}
	if helmAuditInsertHook != nil {
		helmAuditInsertHook(s, e)
		return
	}
	if err := s.auditInsert(e); err != nil {
		logx.Warn("helm 操作审计写入失败", "action", action, "err", err)
	}
}

// helmPushEvent 往会话里追加一条事件。
func (s *Services) helmPushEvent(session *helmSession, ev *helmEvent) {
	helmSessions.push(session.sessionID, ev)
}

// helmRunInstall 异步执行 helm install。
//
// 对齐原版 HelmService.install(:560-697)：STARTED → 心跳/资源监控（--wait 时）→
// chart 解析（含 chartUploadId 归属校验）→ 带 deadline 执行 → 审计（成功/失败都记）→
// 终态资源快照 → COMPLETED/FAILED → finally 停调度器 + consume 上传文件。
func (s *Services) helmRunInstall(session *helmSession, r *helm.HelmControllerInstallReq, jwt string) {
	const actionName = "install"
	s.helmPushEvent(session, &helmEvent{
		SessionID: session.sessionID, ReleaseName: r.Name, Namespace: r.Ns,
		Action: actionName, Type: "STARTED", LogLine: "Helm install started",
	})

	deadline := time.Duration(helmOpDeadlineSecs(actionName, int(r.Timeout))) * time.Second
	// 原版心跳 timeoutSec = max(request.timeout, 30)（:600）。
	hbTimeout := max(int(r.Timeout), 30)
	stopHB := s.helmStartHeartbeat(session, actionName, hbTimeout)
	var stopMon func()
	if r.Wait {
		stopMon = s.helmStartResourceMonitor(session, actionName, func() []helmResourceStatusOut {
			return s.helmPollResourceStatus(session.clusterID, session.namespace, session.release)
		})
	}
	// 对齐原版 finally（:676-692）：停调度器、consume 上传文件、释放会话上下文。
	defer func() {
		if stopMon != nil {
			stopMon()
		}
		stopHB()
		helmChartUploads.Consume(r.ChartUploadId)
		session.cancelContext()
	}()

	opCtx, cancelOp := context.WithTimeout(session.ctx, deadline)
	defer cancelOp()

	fail := func(err error) {
		// 原版失败分支也落审计 + 推终态资源快照（:664-665）。
		s.helmAuditRecord(session.userID, session.clusterID, session.release, actionName)
		s.helmPushFinalResourceStatus(session, actionName, func() []helmResourceStatusOut {
			return s.helmPollResourceStatus(session.clusterID, session.namespace, session.release)
		})
		s.helmFailAction(session, actionName, err)
	}

	chartRef, _, err := helmResolveChartReference(r.Chart, r.ChartUploadId, session.userID)
	if err != nil {
		fail(err)
		return
	}
	chrt, err := helmLocateChart(chartRef, r.Version)
	if err != nil {
		fail(err)
		return
	}
	values, err := helmParseValues(r.Values)
	if err != nil {
		fail(err)
		return
	}
	logFn := func(line string) { s.helmPushLogLine(session, actionName, line) }
	cfg, err := s.helmActionConfigCtx(opCtx, r.ClusterId, jwt, r.Ns, logFn)
	if err != nil {
		fail(err)
		return
	}

	out, err := helmAwaitOp(opCtx, deadline, func(ctx context.Context) (string, error) {
		act := action.NewInstall(cfg)
		act.ReleaseName = r.Name
		act.Namespace = r.Ns
		act.CreateNamespace = r.CreateNamespace
		act.Wait = r.Wait
		act.Version = r.Version
		act.Timeout = time.Duration(r.Timeout) * time.Second
		rel, err := act.RunWithContext(ctx, chrt, values)
		if err != nil {
			return "", err
		}
		return rel.Info.Notes, nil
	})
	if err != nil {
		fail(err)
		return
	}
	s.helmAuditRecord(session.userID, session.clusterID, session.release, actionName)
	s.helmPushFinalResourceStatus(session, actionName, func() []helmResourceStatusOut {
		return s.helmPollResourceStatus(session.clusterID, session.namespace, session.release)
	})
	s.helmFinish(session, actionName, out)
}

// helmRunUpgrade 异步执行 helm upgrade。
//
// 事件/审计口径与 install 一致（对齐原版 :699-820：心跳、--wait 资源监控、
// 成功失败都落审计、终态资源快照、finally consume）。
func (s *Services) helmRunUpgrade(session *helmSession, r *helm.HelmControllerUpgradeReq, jwt string) {
	const actionName = "upgrade"
	s.helmPushEvent(session, &helmEvent{
		SessionID: session.sessionID, ReleaseName: r.Name, Namespace: r.Ns,
		Action: actionName, Type: "STARTED", LogLine: "Helm upgrade started",
	})

	deadline := time.Duration(helmOpDeadlineSecs(actionName, int(r.Timeout))) * time.Second
	hbTimeout := max(int(r.Timeout), 30)
	stopHB := s.helmStartHeartbeat(session, actionName, hbTimeout)
	var stopMon func()
	if r.Wait {
		stopMon = s.helmStartResourceMonitor(session, actionName, func() []helmResourceStatusOut {
			return s.helmPollResourceStatus(session.clusterID, session.namespace, session.release)
		})
	}
	defer func() {
		if stopMon != nil {
			stopMon()
		}
		stopHB()
		helmChartUploads.Consume(r.ChartUploadId)
		session.cancelContext()
	}()

	opCtx, cancelOp := context.WithTimeout(session.ctx, deadline)
	defer cancelOp()

	fail := func(err error) {
		s.helmAuditRecord(session.userID, session.clusterID, session.release, actionName)
		s.helmPushFinalResourceStatus(session, actionName, func() []helmResourceStatusOut {
			return s.helmPollResourceStatus(session.clusterID, session.namespace, session.release)
		})
		s.helmFailAction(session, actionName, err)
	}

	// 原版升级请求体不带 chart ⇒ chart 为空时从存量 release 推导（见 helmUpgradeChartRef）。
	chartRef, err := s.helmUpgradeChartRef(r.ClusterId, r.Ns, r, jwt, session.userID)
	if err != nil {
		fail(err)
		return
	}
	chrt, err := helmLocateChart(chartRef, r.Version)
	if err != nil {
		fail(err)
		return
	}
	values, err := helmParseValues(r.Values)
	if err != nil {
		fail(err)
		return
	}
	logFn := func(line string) { s.helmPushLogLine(session, actionName, line) }
	cfg, err := s.helmActionConfigCtx(opCtx, r.ClusterId, jwt, r.Ns, logFn)
	if err != nil {
		fail(err)
		return
	}

	out, err := helmAwaitOp(opCtx, deadline, func(ctx context.Context) (string, error) {
		act := action.NewUpgrade(cfg)
		act.Namespace = r.Ns
		act.Version = r.Version
		act.Wait = r.Wait
		act.Timeout = time.Duration(r.Timeout) * time.Second
		rel, err := act.RunWithContext(ctx, r.Name, chrt, values)
		if err != nil {
			return "", err
		}
		return rel.Info.Notes, nil
	})
	if err != nil {
		fail(err)
		return
	}
	s.helmAuditRecord(session.userID, session.clusterID, session.release, actionName)
	s.helmPushFinalResourceStatus(session, actionName, func() []helmResourceStatusOut {
		return s.helmPollResourceStatus(session.clusterID, session.namespace, session.release)
	})
	s.helmFinish(session, actionName, out)
}

// helmRunRollback 异步执行 helm rollback。
//
// 对齐原版 :822-889：无心跳/资源监控/终态快照；审计只在**成功**时落（:863）。
func (s *Services) helmRunRollback(session *helmSession, revision int, wait bool, timeout int, jwt string) {
	const actionName = "rollback"
	s.helmPushEvent(session, &helmEvent{
		SessionID: session.sessionID, ReleaseName: session.release, Namespace: session.namespace,
		Action: actionName, Type: "STARTED", LogLine: "Helm rollback started",
	})

	deadline := time.Duration(helmOpDeadlineSecs(actionName, timeout)) * time.Second
	defer session.cancelContext()
	opCtx, cancelOp := context.WithTimeout(session.ctx, deadline)
	defer cancelOp()

	logFn := func(line string) { s.helmPushLogLine(session, actionName, line) }
	cfg, err := s.helmActionConfigCtx(opCtx, session.clusterID, jwt, session.namespace, logFn)
	if err != nil {
		s.helmFailAction(session, actionName, err)
		return
	}
	_, err = helmAwaitOp(opCtx, deadline, func(ctx context.Context) (string, error) {
		act := action.NewRollback(cfg)
		act.Version = revision
		act.Wait = wait
		act.Timeout = time.Duration(timeout) * time.Second
		// SDK 的 Rollback 没有 ctx 变体；ctx 仍经 transport 生效（在飞请求可中断）。
		if err := act.Run(session.release); err != nil {
			return "", err
		}
		return "", nil
	})
	if err != nil {
		s.helmFailAction(session, actionName, err)
		return
	}
	s.helmAuditRecord(session.userID, session.clusterID, session.release, actionName)
	s.helmFinish(session, actionName, "")
}

// helmRunUninstall 异步执行 helm uninstall。
//
// 对齐原版 :891-948：硬超时 120s（:915）；无心跳/资源监控/终态快照；
// 审计只在**成功**时落（:922）。
func (s *Services) helmRunUninstall(session *helmSession, jwt string) {
	const actionName = "uninstall"
	s.helmPushEvent(session, &helmEvent{
		SessionID: session.sessionID, ReleaseName: session.release, Namespace: session.namespace,
		Action: actionName, Type: "STARTED", LogLine: "Helm uninstall started",
	})

	deadline := time.Duration(helmOpDeadlineSecs(actionName, 0)) * time.Second
	defer session.cancelContext()
	opCtx, cancelOp := context.WithTimeout(session.ctx, deadline)
	defer cancelOp()

	logFn := func(line string) { s.helmPushLogLine(session, actionName, line) }
	cfg, err := s.helmActionConfigCtx(opCtx, session.clusterID, jwt, session.namespace, logFn)
	if err != nil {
		s.helmFailAction(session, actionName, err)
		return
	}
	_, err = helmAwaitOp(opCtx, deadline, func(ctx context.Context) (string, error) {
		act := action.NewUninstall(cfg)
		act.Wait = false
		// SDK 的 Uninstall 没有 ctx 变体；ctx 仍经 transport 生效（在飞请求可中断）。
		if _, err := act.Run(session.release); err != nil {
			return "", err
		}
		return "", nil
	})
	if err != nil {
		s.helmFailAction(session, actionName, err)
		return
	}
	s.helmAuditRecord(session.userID, session.clusterID, session.release, actionName)
	s.helmFinish(session, actionName, "")
}

// helmFinish 结束一次异步操作并推送终态事件。
func (s *Services) helmFinish(session *helmSession, actionName string, logLine string) {
	if logLine == "" {
		logLine = actionName + " completed"
	}
	s.helmPushEvent(session, &helmEvent{
		SessionID: session.sessionID, ReleaseName: session.release, Namespace: session.namespace,
		Action: actionName, Type: "COMPLETED", LogLine: logLine,
		Completed: true, Terminated: true,
	})
}

// helmFailAction 结束一次失败的异步操作。
func (s *Services) helmFailAction(session *helmSession, actionName string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	s.helmPushEvent(session, &helmEvent{
		SessionID: session.sessionID, ReleaseName: session.release, Namespace: session.namespace,
		Action: actionName, Type: "FAILED", ExitCode: 1, LogLine: msg,
		Completed: true, Terminated: true,
	})
}

// helmParseValues 解析 values YAML。
// helmValuesSectionHeader 是 helm 展示 values 时的段落头。
//
// 原版 getValues 返回的文本首行就是它（见 helmGetValues），前端编辑器会把这一行
// 当作正文第 1 行显示、并**原样提交回来**（实测原版升级请求体的 values 就带段头）。
// 它作为 YAML 会被解析成一个顶层键 `USER-SUPPLIED VALUES` ⇒ 交给 helm 之前必须剥掉，
// 否则每升级一次就往 release values 里塞一个垃圾键（原版链路的产物里没有这个键，
// 说明原版后端同样剥掉了）。
const helmValuesSectionHeader = "USER-SUPPLIED VALUES:"

// helmValuesTextWithHeader 给 values 正文补上段头。
//
// 原版这一项返回 helm CLI 的 user-supplied 段落文本，**首行就是段头**——实测
// 10.10.10.20:30896 的 revisions/7/values，data 首行即该段头（前端 CodeMirror 把它
// 当第 1 行渲染、并以第 1 行的身份提交回来）。SDK 的 yaml.Marshal 只有正文 ⇒ 这里
// 补回段头，保证对外文本逐字一致。
//
// 没有任何用户覆盖（values 为空）时原版行为未取证 ⇒ 不补，维持纯正文。
func helmValuesTextWithHeader(hasUserValues bool, body string) string {
	if !hasUserValues {
		return body
	}
	return helmValuesSectionHeader + "\n" + body
}

// helmStripValuesSectionHeader 剥掉 values 文本开头的段落头。
//
// 只剥「首个非空行恰好是段头」这一种情形，正文其它位置不动（正文里可能真有一个
// 同名键，不该被误删）；容忍 CRLF 与前导空行。
func helmStripValuesSectionHeader(raw string) string {
	lines := strings.Split(raw, "\n")
	idx := 0
	for idx < len(lines) && strings.TrimSpace(lines[idx]) == "" {
		idx++
	}
	if idx < len(lines) && strings.TrimSpace(lines[idx]) == helmValuesSectionHeader {
		return strings.Join(lines[idx+1:], "\n")
	}
	return raw
}

func helmParseValues(raw string) (map[string]any, error) {
	var out map[string]any
	if err := yaml.Unmarshal([]byte(helmStripValuesSectionHeader(raw)), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// helmDryRunFail 输出 dry-run 失败响应：解析类错误（helmHTTPError）按原版
// KuboardException 的状态码原样上抛（400/404/403），其余统一 422（对齐原版
// dryRunCheck 的 UNPROCESSABLE_ENTITY 分支）。
func helmDryRunFail(c *app.RequestContext, err error) {
	if he, ok := errors.AsType[*helmHTTPError](err); ok {
		helmFail(c, he.status, he.status, he.message, nil)
		return
	}
	helmFail(c, http.StatusUnprocessableEntity, http.StatusUnprocessableEntity, err.Error(), nil)
}

// helmClusterGitVersion 取目标集群的 k8s gitVersion（对齐原版
// capabilityService.getClusterVersionString（HelmService.java:1048）；
// 取不到时返回 "" ⇒ 不带 --kube-version，与原版 fallback 一致）。
func (s *Services) helmClusterGitVersion(clusterID string) string {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return ""
	}
	if row.CacheK8sVersion == nil || *row.CacheK8sVersion == "" {
		return ""
	}
	var parsed struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal([]byte(*row.CacheK8sVersion), &parsed); err != nil {
		return ""
	}
	return parsed.GitVersion
}

// helmDryRunRetryWithoutKubeVersion 对齐原版 :1068-1071：helm 不认识
// --kube-version 时去掉该 flag 重试一次。
func helmDryRunRetryWithoutKubeVersion(err error, gitVersion string) bool {
	if err == nil || gitVersion == "" {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "unknown flag: --kube-version") || strings.Contains(msg, "unknown flag")
}

// helmDryRun 用 helm template 语义做一次干跑校验（对应原 HelmService.dryRunCheck
// :1043-1105）：
//
//   - chart 解析走 resolveChartReference（400/404/403 原样上抛）
//   - 按目标集群 gitVersion 设 --kube-version（SDK 等价物 act.KubeVersion；
//     它只在 client-only 模式生效 ⇒ DryRun 走 ClientOnly，与 helm template 一致）
//   - helm 不支持 --kube-version 时回退重试（原版 :1068-1081）
//   - 120s 硬超时（原版 executeAndGetOutput(cmd, 120s)，:1157）
func (s *Services) helmDryRun(clusterID, namespace string, r *helm.HelmControllerInstallReq, jwt, userID string, deriveFromRelease bool) error {
	// 对齐原版：resolveChartReference 在最前（:1045），解析错误直接以原状态码上抛 ——
	// 「解析错误先于查库错误」是既有语义（TestHelmDryRunChartUploadErrors 钉着它），
	// 所以只有「按 release 推导」这一支才需要提前拿集群配置。
	// 升级的 dry-run 传 deriveFromRelease=true：chart 为空时按存量 release 推导（原版
	// 升级请求体不带 chart）；安装不能推导（release 还不存在）。
	var (
		cfg      *action.Configuration
		chartRef string
	)
	if deriveFromRelease && strings.TrimSpace(r.Chart) == "" && strings.TrimSpace(r.ChartUploadId) == "" {
		c, cerr := s.helmActionConfig(clusterID, jwt, namespace)
		if cerr != nil {
			return errors.New("Chart dry-run failed: " + cerr.Error())
		}
		cfg = c
		ref, derr := helmDeriveChartRef(cfg, r.Name)
		if derr != nil {
			return derr
		}
		chartRef = ref
	} else {
		ref, _, rerr := helmResolveChartReference(r.Chart, r.ChartUploadId, userID)
		if rerr != nil {
			return rerr
		}
		chartRef = ref
	}
	if cfg == nil {
		c, cerr := s.helmActionConfig(clusterID, jwt, namespace)
		if cerr != nil {
			return errors.New("Chart " + chartRef + " dry-run failed: " + cerr.Error())
		}
		cfg = c
	}
	chrt, err := helmLocateChart(chartRef, r.Version)
	if err != nil {
		return errors.New("Chart " + chartRef + " dry-run failed: " + err.Error())
	}
	values, err := helmParseValues(r.Values)
	if err != nil {
		return errors.New("Chart " + chartRef + " dry-run failed: " + err.Error())
	}

	gitVersion := s.helmClusterGitVersion(clusterID)
	render := func(ctx context.Context, kubeVersion string) error {
		act := action.NewInstall(cfg)
		act.ReleaseName = r.Name
		act.Namespace = namespace
		act.ClientOnly = true // helm template 语义：不连集群
		act.DryRun = true
		act.Version = r.Version
		act.CreateNamespace = r.CreateNamespace
		if kubeVersion != "" {
			act.KubeVersion = &chartutil.KubeVersion{Version: kubeVersion}
		}
		_, err := act.RunWithContext(ctx, chrt, values)
		return err
	}

	const dryRunTimeout = 120 * time.Second
	_, err = helmAwaitOp(context.Background(), dryRunTimeout, func(ctx context.Context) (string, error) {
		return "", render(ctx, gitVersion)
	})
	if err != nil && helmDryRunRetryWithoutKubeVersion(err, gitVersion) {
		logx.Warn("helm 不支持 --kube-version，回退重试", "chart", chartRef, "err", err)
		_, err = helmAwaitOp(context.Background(), dryRunTimeout, func(ctx context.Context) (string, error) {
			return "", render(ctx, "")
		})
	}
	if err != nil {
		return errors.New("Chart " + chartRef + " is incompatible with the cluster: " + err.Error())
	}
	return nil
}

// helmLocateChart 定位并加载 Chart（对应 helm 的 --version / 仓库解析）。
func helmLocateChart(chartRef, version string) (*chart.Chart, error) {
	settings := helmSettings()
	cpo := action.ChartPathOptions{Version: version}
	path, err := cpo.LocateChart(chartRef, settings)
	if err != nil {
		return nil, err
	}
	return loader.Load(path)
}

// ---------------------------------------------------------------------------
// Chart 包上传
// ---------------------------------------------------------------------------

// helmMaxChartSize 是 Chart 包大小上限（对应原 HelmChartUploadService.MAX_FILE_SIZE）。
const helmMaxChartSize = 52428800

// helmUploadChart 实现 POST .../releases/chart-upload。
//
// 对应原 HelmChartUploadService.upload：
//
//	· 只接受 multipart/form-data（其它 Content-Type ⇒ 415）
//	· 缺 file part ⇒ 400
//	· 大小 > 50MB ⇒ 413
//	· 非 .tgz/.tar.gz ⇒ 400
//	· 不是 gzip ⇒ 400
func (s *Services) helmUploadChart(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*helm.HelmControllerUploadChartReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	contentType := string(c.GetHeader("Content-Type"))
	if !strings.HasPrefix(strings.ToLower(contentType), "multipart/form-data") {
		problem.Write(c, http.StatusUnsupportedMediaType, "Unsupported Media Type",
			"Content-Type '"+contentType+"' is not supported.")
		return
	}

	fileHeader, err := c.Request.FormFile("file")
	if err != nil || fileHeader == nil {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Required part 'file' is not present.")
		return
	}
	if fileHeader.Size > helmMaxChartSize {
		response.Fail(c, http.StatusRequestEntityTooLarge, "Chart 包大小超过限制（最大 50MB）")
		return
	}

	name := fileHeader.Filename
	if name == "" {
		name = "chart.tgz"
	}
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".tgz") && !strings.HasSuffix(lower, ".tar.gz") {
		response.Fail(c, http.StatusBadRequest, "仅支持 .tgz / .tar.gz 格式的 Helm Chart 包")
		return
	}

	file, err := fileHeader.Open()
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "读取上传文件失败: "+err.Error())
		return
	}
	defer func() { _ = file.Close() }()

	head := make([]byte, 2)
	n, err := file.Read(head)
	if err != nil || n < 2 || head[0] != 0x1f || head[1] != 0x8b {
		response.Fail(c, http.StatusBadRequest, "文件不是有效的 gzip 压缩包")
		return
	}

	uploadID := helmShortUID()
	stored, err := helmStoreUploadedChart(uploadID, file)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "保存上传文件失败: "+err.Error())
		return
	}

	meta, err := helmInspectChart(stored)
	if err != nil || meta == nil {
		_ = helmRemoveFile(stored)
		response.Fail(c, http.StatusBadRequest, "无法解析 Chart.yaml，文件可能不是合法的 Helm Chart 包")
		return
	}

	helmChartUploads.Store(uploadID, &helmUploadedChart{
		uploadID: uploadID,
		userID:   helmCurrentUserID(ctx),
		path:     stored,
		name:     meta.name,
		version:  meta.version,
	})

	response.OK(c, &helmChartUploadResultOut{
		ChartUploadID: uploadID,
		ChartName:     meta.name,
		ChartVersion:  meta.version,
		AppVersion:    meta.appVersion,
		Description:   meta.description,
		TempPath:      stored,
	})
}

// helmHTTPError 是携带 HTTP 状态的业务错误（对齐原版 KuboardException 的
// status+message；dry-run 同步路径按状态码原样上抛，异步路径作为 FAILED 文案）。
type helmHTTPError struct {
	status  int
	message string
}

func (e *helmHTTPError) Error() string { return e.message }

// helmResolveChartReference 对齐原版 HelmService.resolveChartReference
// （HelmService.java:1215-1238）+ HelmChartUploadService.resolve（:111-126）：
//
//   - chart 与 chartUploadId 同时提供 ⇒ 400
//   - chartUploadId 过期/不存在 ⇒ 404
//   - chartUploadId 属于其它用户 ⇒ 403（归属校验，不能用他人 uploadId）
//
// 返回 (chart 引用, 被使用的 uploadId, 错误)。
// helmChartRefFromRelease 从存量 release 推导 chart 引用。
//
// 原版升级请求体里**没有 chart 字段**（实测抓包：name / version / values /
// createNamespace / wait / timeout / dryRun）⇒ 原版后端按 release 自己的 chart
// 元数据推导出 helm 的 chart 引用。这里对齐同一行为。
func helmChartRefFromRelease(rel *release.Release) (string, error) {
	if rel == nil || rel.Chart == nil || rel.Chart.Metadata == nil ||
		strings.TrimSpace(rel.Chart.Metadata.Name) == "" {
		return "", &helmHTTPError{status: http.StatusNotFound,
			message: "release 缺少 chart 元数据，无法推导 Chart 引用"}
	}
	return rel.Chart.Metadata.Name, nil
}

// helmDeriveChartRef 取 release 的最近一版，并从它的 chart 元数据推导 chart 引用。
func helmDeriveChartRef(cfg *action.Configuration, releaseName string) (string, error) {
	if cfg == nil || cfg.Releases == nil {
		return "", &helmHTTPError{status: http.StatusInternalServerError,
			message: "helm 配置不可用，无法推导 Chart 引用"}
	}
	rel, err := cfg.Releases.Last(releaseName)
	if err != nil {
		return "", &helmHTTPError{status: http.StatusNotFound,
			message: "release " + releaseName + " 不存在: " + err.Error()}
	}
	return helmChartRefFromRelease(rel)
}

// helmUpgradeChartRef 解析升级要用的 chart 引用。
//
// 显式给了 chart / 上传包 ⇒ 照旧解析；两者都为空 ⇒ 从存量 release 推导（原版形状）。
func (s *Services) helmUpgradeChartRef(clusterID, namespace string, r *helm.HelmControllerUpgradeReq, jwt, userID string) (string, error) {
	if strings.TrimSpace(r.Chart) != "" || strings.TrimSpace(r.ChartUploadId) != "" {
		ref, _, err := helmResolveChartReference(r.Chart, r.ChartUploadId, userID)
		return ref, err
	}
	cfg, err := s.helmActionConfig(clusterID, jwt, namespace)
	if err != nil {
		return "", err
	}
	return helmDeriveChartRef(cfg, r.Name)
}

func helmResolveChartReference(chartRef, uploadID, userID string) (string, string, error) {
	hasUpload := uploadID != ""
	hasChart := chartRef != ""
	switch {
	case hasUpload && hasChart:
		return "", "", &helmHTTPError{status: http.StatusBadRequest,
			message: "chart 与 chartUploadId 不能同时提供，请选择其一"}
	case hasUpload:
		item, err := helmChartUploads.Resolve(uploadID, userID)
		if err != nil {
			return "", "", err
		}
		return item.path, uploadID, nil
	default:
		return chartRef, "", nil
	}
}

// helmUploadedChart 是一次上传的 Chart 包。
type helmUploadedChart struct {
	uploadID  string
	userID    string
	path      string
	name      string
	version   string
	createdAt time.Time
}

// helmChartUploadStore 保存上传的 Chart 包（原版用 Caffeine，TTL 60 分钟）。
type helmChartUploadStore struct {
	mu    sync.Mutex
	items map[string]*helmUploadedChart
}

// helmChartUploads 是全局上传缓存。
var helmChartUploads = &helmChartUploadStore{items: map[string]*helmUploadedChart{}}

const (
	// helmUploadTTL 是上传项的存活期（原版 Caffeine 同值）。
	helmUploadTTL = 60 * time.Minute
	// helmUploadSweepInterval 是后台清扫周期。
	helmUploadSweepInterval = 10 * time.Minute
)

// sweepExpired 删除超过 ttl 的上传项并删掉临时文件，返回清理条数。
//
// 为什么必须有后台清扫：Load/Resolve/Consume 都是**按 ID 访问**才触发过期
// 判定 ⇒ 用户上传 Chart 后放弃表单（不再引用该 uploadID）时，那 60min TTL
// 永不触发，/tmp 里的 kuboard-helm-upload-*.tgz（单个上限 50MB）会永久堆积。
func (s *helmChartUploadStore) sweepExpired(ttl time.Duration) int {
	type victim struct{ id, path string }
	s.mu.Lock()
	var vs []victim
	for id, item := range s.items {
		if time.Since(item.createdAt) > ttl {
			vs = append(vs, victim{id: id, path: item.path})
			delete(s.items, id)
		}
	}
	s.mu.Unlock()
	for _, v := range vs {
		if err := helmRemoveFile(v.path); err != nil && !os.IsNotExist(err) {
			logx.Warn("清理过期上传 Chart 失败", "path", v.path, "err", err)
		}
	}
	return len(vs)
}

// StartHelmUploadSweepWorker 启动上传临时文件的后台清扫（挂 workerWG，可停）。
func (s *Services) StartHelmUploadSweepWorker() {
	s.goWorker(func(ctx context.Context) {
		ticker := time.NewTicker(helmUploadSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n := helmChartUploads.sweepExpired(helmUploadTTL); n > 0 {
					logx.Info("清理过期上传 Chart", "count", n)
				}
			}
		}
	})
}

// Store 保存一个上传项。
func (s *helmChartUploadStore) Store(id string, item *helmUploadedChart) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item.createdAt = time.Now()
	s.items[id] = item
}

// Load 取一个上传项；不存在或过期返回 nil。
//
// 过期时连临时文件一起删（原版 Caffeine 只淘汰缓存项、不删文件，属其缺陷；
// 本仓按「操作终态后删临时文件」的口径把过期项也清掉，避免 /tmp 堆积）。
func (s *helmChartUploadStore) Load(id string) *helmUploadedChart {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok {
		return nil
	}
	if time.Since(item.createdAt) > helmUploadTTL {
		delete(s.items, id)
		if err := helmRemoveFile(item.path); err != nil && !os.IsNotExist(err) {
			logx.Warn("清理过期上传 Chart 失败", "path", item.path, "err", err)
		}
		return nil
	}
	return item
}

// Resolve 取上传项并做归属校验（对齐 HelmChartUploadService.resolve :111-126：
// 过期/不存在 ⇒ 404；不属于当前用户 ⇒ 403）。
func (s *helmChartUploadStore) Resolve(id, userID string) (*helmUploadedChart, error) {
	item := s.Load(id)
	if item == nil {
		return nil, &helmHTTPError{status: http.StatusNotFound,
			message: "Chart 上传引用已过期或不存在，请重新上传"}
	}
	if item.userID != userID {
		return nil, &helmHTTPError{status: http.StatusForbidden,
			message: "Chart 上传引用不属于当前用户"}
	}
	return item, nil
}

// Consume 删除上传项及其临时文件（对齐 HelmChartUploadService.consume
// :128-137；install/upgrade 收尾时调用）。
func (s *helmChartUploadStore) Consume(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	item, ok := s.items[id]
	if ok {
		delete(s.items, id)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	if err := helmRemoveFile(item.path); err != nil && !os.IsNotExist(err) {
		logx.Warn("删除上传 Chart 临时文件失败", "path", item.path, "err", err)
	}
}

// Remove 删除一个上传项（含临时文件）。
func (s *helmChartUploadStore) Remove(id string) {
	s.mu.Lock()
	item, ok := s.items[id]
	if ok {
		delete(s.items, id)
	}
	s.mu.Unlock()
	if ok {
		if err := helmRemoveFile(item.path); err != nil && !os.IsNotExist(err) {
			logx.Warn("删除上传 Chart 临时文件失败", "path", item.path, "err", err)
		}
	}
}

// helmChartMeta 是从 Chart.yaml 里解析出的元信息。
type helmChartMeta struct {
	name        string
	version     string
	appVersion  string
	description string
}

// helmStoreUploadedChart 把上传内容落盘到临时文件。
func helmStoreUploadedChart(uploadID string, src io.Reader) (string, error) {
	path := filepath.Join(os.TempDir(), "kuboard-helm-upload-"+uploadID+".tgz")
	out, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = out.Close() }()
	if _, err := io.Copy(out, src); err != nil {
		// 失败必须删掉半截文件：否则 /tmp 里留下不完整的 .tgz（最大 50MB/个），
		// 且它不在 helmChartUploads 表里 ⇒ 后台清理扫不到。
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// helmRemoveFile 删除文件。
func helmRemoveFile(path string) error {
	return os.Remove(path)
}

// helmLoadChartArchive 解析 Chart 压缩包（对应 helm 的 loader.LoadArchive）。
func helmLoadChartArchive(r io.Reader) (*chart.Chart, error) {
	return loader.LoadArchive(r)
}

// helmInspectChart 解析 Chart 包里的 Chart.yaml（对应原 inspectChart）。
func helmInspectChart(path string) (*helmChartMeta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	chrt, err := helmLoadChartArchive(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if chrt == nil || chrt.Metadata == nil {
		return nil, errors.New("无法解析 Chart.yaml")
	}
	return &helmChartMeta{
		name:        chrt.Metadata.Name,
		version:     chrt.Metadata.Version,
		appVersion:  chrt.Metadata.AppVersion,
		description: chrt.Metadata.Description,
	}, nil
}
