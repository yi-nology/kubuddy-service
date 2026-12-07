package service

// NodeShellController（3 条）与 PodDebugContainerController（1 条）的实现。
//
// 对应原实现的：
//
//	cn.kuboard.k8s.shell.NodeShellController
//	  start        POST   /api/cluster.kuboard.cn/v4/node-shell/start
//	  cleanup      DELETE /api/cluster.kuboard.cn/v4/node-shell/{podName}
//	  listActive   GET    /api/cluster.kuboard.cn/v4/node-shell
//	cn.kuboard.k8s.shell.PodDebugContainerController
//	  injectDebugContainer POST /api/cluster.kuboard.cn/v4/pods/ephemeral-containers
//
// ⚠️ **业务错误码**：NodeShellController 自带 @ExceptionHandler，会把
// "[NS_00x]" / "[DC_00x]" 形式的错误消息映射成**业务码**（40001/50001/…），
// 而 HTTP 状态码仍是异常本身的 status。PodDebugContainerController 没有自己的
// @ExceptionHandler ⇒ 走全局异常处理 ⇒ code == HTTP 状态码。
//
//	NodeShellController 的映射（原 NodeShellController.handleKuboardException）：
//	  [NS_001] [NS_002] ⇒ 40001
//	  [NS_003]         ⇒ 50001
//	  [NS_004]         ⇒ 50002
//	  [DC_001]         ⇒ 40400
//	  [DC_002]         ⇒ 40002
//	  [DC_003]         ⇒ 40900
//	  [DC_004]         ⇒ 40000

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func init() {
	Register("NodeShellController.start", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().nodeShellStart(ctx, c, req)
	})
	Register("NodeShellController.cleanup", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().nodeShellCleanup(ctx, c, req)
	})
	Register("NodeShellController.listActive", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().nodeShellListActive(ctx, c, req)
	})
	Register("PodDebugContainerController.injectDebugContainer", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().podDebugInjectContainer(ctx, c, req)
	})
}

// ---- 原版 NodeShellErrorCode ----

const (
	nsCode001 = "NS_001" // 节点不存在
	nsCode002 = "NS_002" // 节点状态 NotReady
	nsCode003 = "NS_003" // Pod 创建超时（30s）
	nsCode004 = "NS_004" // 镜像拉取失败（ImagePullBackOff）
	dcCode001 = "DC_001" // Pod 不存在
	dcCode002 = "DC_002" // Pod 已终止
	dcCode003 = "DC_003" // 同名的 ephemeral container 已存在
	dcCode004 = "DC_004" // K8s 版本过低，需要 ≥ v1.23
)

const (
	nodeShellDefaultImage      = "nicolaka/netshoot"
	nodeShellDefaultNamespace  = "kube-system"
	nodeShellPollTimeout       = 30 * time.Second
	nodeShellPollInterval      = 500 * time.Millisecond
	nodeShellSessionTTLMillis  = 3600000
	nodeShellDebugPollTimeout  = 60 * time.Second
	nodeShellDebugPollInterval = 2 * time.Second
)

// nodeShellSafeNamePattern 用于把节点名清洗成能进 Pod 名的字符集。
var nodeShellSafeNamePattern = regexp.MustCompile(`[^a-zA-Z0-9-]`)

// nodeShellBusinessCode 把 "[NS_00x]" / "[DC_00x]" 映射成原版的业务码。
func nodeShellBusinessCode(msg string) int {
	switch {
	case strings.Contains(msg, "["+nsCode001+"]"), strings.Contains(msg, "["+nsCode002+"]"):
		return 40001
	case strings.Contains(msg, "["+nsCode003+"]"):
		return 50001
	case strings.Contains(msg, "["+nsCode004+"]"):
		return 50002
	case strings.Contains(msg, "["+dcCode001+"]"):
		return 40400
	case strings.Contains(msg, "["+dcCode002+"]"):
		return 40002
	case strings.Contains(msg, "["+dcCode003+"]"):
		return 40900
	case strings.Contains(msg, "["+dcCode004+"]"):
		return 40000
	}
	return 0
}

// nodeShellFail 渲染 NodeShellController 的错误响应（业务码 + 原 HTTP 状态码）。
func nodeShellFail(c *app.RequestContext, status int, msg string) {
	code := nodeShellBusinessCode(msg)
	if code == 0 {
		code = status
	}
	emitErrorBody(c, status, code, msg)
}

// nodeShellJSONString 把字符串转成 JSON 字符串字面量。
func nodeShellJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// nodeShellStringOrNull 取原始请求体里的字符串字段；缺失/null ⇒ "null"。
//
// Java 侧 @RequestBody 绑定后，缺失的字段是 **null**，
// 错误消息里会拼成 "null"（如 "Node [null] NotReady …"），
// 因此这里按原始 JSON 判断，避免 Go 的零值 "" 把消息改写掉。
func nodeShellStringOrNull(raw map[string]any, key string) string {
	v, ok := raw[key]
	if !ok || v == nil {
		return "null"
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// nodeShellShortUID 生成 12 位小写十六进制随机串（对齐 KbUid.generateShortUid 的长度）。
func nodeShellShortUID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "000000000000"
	}
	return hex.EncodeToString(b)
}

// nodeShellSafeName 把节点名清洗成能进 Pod 名的字符集。
func nodeShellSafeName(nodeName string) string {
	return nodeShellSafeNamePattern.ReplaceAllString(nodeName, "-")
}

// nodeShellClusterClient 取集群客户端；集群不存在时返回错误文案。
func (s *Services) nodeShellClusterClient(clusterID string) (*cluster.Client, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, fmt.Errorf("cluster.kuboard.cn/v4/Cluster/%s is not found.", clusterID)
	}
	cl, err := cluster.BuildClient(&row)
	if err != nil {
		return nil, err
	}
	return cl, nil
}

// nodeShellConfig 读取 ConfigNodeShell（镜像 / 命名空间）。
func (s *Services) nodeShellConfig() (image string, namespace string) {
	image = nodeShellDefaultImage
	namespace = nodeShellDefaultNamespace
	var cfg struct {
		Image     *string `json:"image"`
		Namespace *string `json:"namespace"`
	}
	if ok, err := s.Conf.Get("ConfigNodeShell", &cfg); err == nil && ok {
		if cfg.Image != nil && *cfg.Image != "" {
			image = *cfg.Image
		}
		if cfg.Namespace != nil && *cfg.Namespace != "" {
			namespace = *cfg.Namespace
		}
	}
	return image, namespace
}

// ---------------------------------------------------------------------------
// POST /api/cluster.kuboard.cn/v4/node-shell/start
// ---------------------------------------------------------------------------

// nodeShellStart 实现启动节点 Shell。
//
// 原版语义：先确认节点 Ready（否则 400 [NS_002]），再**异步**创建特权 Pod
// 并轮询至 Ready，接口**立即**返回 "Starting" 状态。
//
// 前置两道闸（对齐原 @RequestBody 绑定，顺序实测钉死）：
//  1. Content-Type 非 application/*+json ⇒ 415 ProblemDetail；
//     无 CT 且 body 空 ⇒ 400 "Failed to read request"，无 CT 且 body 非空 ⇒ 415。
//  2. body 为空 / null / 非 JSON 对象 ⇒ 400 "Failed to read request"。
//
// 字段取原始 body（Jackson 标量强转规则），不取 hz 绑定结果：
// application/*+json 系的 CT 原版放行，而 hz 胶水只绑 application/json。
func (s *Services) nodeShellStart(ctx context.Context, c *app.RequestContext, req any) {
	rawBytes := c.Request.Body()
	if !jsonRequestContentType(c, len(bytes.TrimSpace(rawBytes)) > 0) {
		return
	}
	raw, ok := jsonObjectBody(c)
	if !ok {
		emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	clusterID, ok1 := bodyStringField(raw, "clusterId")
	nodeName, ok2 := bodyStringField(raw, "nodeName")
	namespace, ok3 := bodyStringField(raw, "namespace")
	image, ok4 := bodyStringField(raw, "image")
	containerName, ok5 := bodyStringField(raw, "containerName")
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	nodeNameForMsg := nodeShellStringOrNull(raw, "nodeName")
	clusterIDForMsg := nodeShellStringOrNull(raw, "clusterId")

	if !s.nodeShellNodeReady(clusterID, nodeName) {
		msg := fmt.Sprintf("[%s] Node [%s] NotReady or not found in cluster [%s]",
			nsCode002, nodeNameForMsg, clusterIDForMsg)
		nodeShellFail(c, http.StatusBadRequest, msg)
		return
	}

	defaultImage, defaultNamespace := s.nodeShellConfig()
	if namespace == "" {
		namespace = defaultNamespace
	}
	if image == "" {
		image = defaultImage
	}
	if containerName == "" {
		containerName = "node-shell-" + nodeShellSafeName(nodeName) + "-" + nodeShellShortUID()[:6]
	}
	podName := "node-shell-" + nodeShellSafeName(nodeName) + "-" + nodeShellShortUID()[:6]
	now := time.Now().UnixMilli()

	// 原版 StartNodeShellResult 字段顺序：
	// podName / namespace / nodeName / image / status / containerReady / execUrl / expiresAt / createdAt / containerName
	out := newOrderedMap().
		Put("podName", podName).
		Put("namespace", namespace).
		Put("nodeName", nodeName).
		Put("image", image).
		Put("status", "Starting").
		Put("containerReady", false).
		Put("expiresAt", now+nodeShellSessionTTLMillis).
		Put("createdAt", now).
		Put("containerName", containerName)

	// 异步创建 Pod 并轮询（对齐原 asyncProvisionAndReady）。
	go s.nodeShellProvision(clusterID, namespace, containerName, image, nodeName, podName)

	response.OK(c, out)
}

// nodeShellNodeReady 判定节点是否 Ready（对齐原 checkNodeReady）。
func (s *Services) nodeShellNodeReady(clusterID, nodeName string) bool {
	cl, err := s.nodeShellClusterClient(clusterID)
	if err != nil {
		logx.Warn("节点 Shell 判定节点状态失败", "cluster", clusterID, "node", nodeName, "phase", "client", "err", err)
		return false
	}
	// ⚠️ 必须显式带集群凭据：pkg/cluster 的 http.Client 不带默认头，
	// token 形态集群匿名访问 apiserver 一律 401 ⇒ 节点永远判 NotReady。
	// 写法与本文件其余兄弟调用（nodeShellDeletePod / podDebugPut）一致。
	req, err := http.NewRequest(http.MethodGet, cl.Host+"/api/v1/nodes/"+nodeName, nil)
	if err != nil {
		logx.Warn("节点 Shell 判定节点状态失败", "cluster", clusterID, "node", nodeName, "phase", "request", "err", err)
		return false
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		logx.Warn("节点 Shell 判定节点状态失败", "cluster", clusterID, "node", nodeName, "phase", "request", "err", err)
		return false
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		logx.Warn("节点 Shell 判定节点状态失败", "cluster", clusterID, "node", nodeName, "phase", "read", "err", err)
		return false
	}
	if resp.StatusCode >= 400 {
		// 401（凭据不对）/ 404（节点不存在）与「节点真 NotReady」是三种不同故障，
		// 此前一律静默返回 false，运维只能看到「节点状态 NotReady」。
		logx.Warn("节点 Shell 判定节点状态失败", "cluster", clusterID, "node", nodeName,
			"phase", "upstream", "status", resp.StatusCode)
		return false
	}
	var node map[string]any
	if err := json.Unmarshal(raw, &node); err != nil {
		logx.Warn("节点 Shell 判定节点状态失败", "cluster", clusterID, "node", nodeName, "phase", "parse", "err", err)
		return false
	}
	status, ok := node["status"].(map[string]any)
	if !ok {
		return false
	}
	conditions, ok := status["conditions"].([]any)
	if !ok {
		return false
	}
	for _, cond := range conditions {
		cm, ok := cond.(map[string]any)
		if !ok {
			continue
		}
		if cm["type"] == "Ready" && cm["status"] == "True" {
			return true
		}
	}
	// 节点确实存在且可读，只是 Ready 条件不为 True ⇒ 正常业务态（Debug，不告警）。
	logx.Debug("节点 Shell 判定节点未就绪", "cluster", clusterID, "node", nodeName)
	return false
}

// nodeShellProvision 创建特权 Pod 并轮询至 Ready（对齐原 pollPodReady）。
func (s *Services) nodeShellProvision(clusterID, namespace, containerName, image, nodeName, podName string) {
	cl, err := s.nodeShellClusterClient(clusterID)
	if err != nil {
		logx.Error("节点 Shell Pod 创建失败", "cluster", clusterID, "namespace", namespace,
			"pod", podName, "node", nodeName, "phase", "client", "err", err)
		return
	}
	podSpec := nodeShellPodSpec(podName, namespace, containerName, image, nodeName)
	body, err := json.Marshal(podSpec)
	if err != nil {
		logx.Error("节点 Shell Pod 创建失败", "cluster", clusterID, "namespace", namespace,
			"pod", podName, "node", nodeName, "phase", "marshal", "err", err)
		return
	}
	req, err := http.NewRequest(http.MethodPost, cl.Host+"/api/v1/namespaces/"+namespace+"/pods", bytes.NewReader(body))
	if err != nil {
		logx.Error("节点 Shell Pod 创建失败", "cluster", clusterID, "namespace", namespace,
			"pod", podName, "node", nodeName, "phase", "request", "err", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		logx.Error("节点 Shell Pod 创建失败", "cluster", clusterID, "namespace", namespace,
			"pod", podName, "node", nodeName, "phase", "upstream", "err", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	deadline := time.Now().Add(nodeShellPollTimeout)
	for time.Now().Before(deadline) {
		time.Sleep(nodeShellPollInterval)
		pod, err := s.nodeShellFetchPod(cl, namespace, podName)
		if err != nil || pod == nil {
			continue
		}
		status, ok := pod["status"].(map[string]any)
		if !ok {
			continue
		}
		if conditions, ok := status["conditions"].([]any); ok {
			for _, cond := range conditions {
				cm, ok := cond.(map[string]any)
				if !ok {
					continue
				}
				reason, _ := cm["reason"].(string)
				if reason == "ImagePullBackOff" || reason == "ErrImagePull" {
					logx.Error("节点 Shell Pod 镜像拉取失败", "cluster", clusterID, "namespace", namespace,
						"pod", podName, "node", nodeName, "image", image, "reason", reason)
					return
				}
			}
		}
		if statuses, ok := status["containerStatuses"].([]any); ok {
			for _, cs := range statuses {
				cm, ok := cs.(map[string]any)
				if !ok {
					continue
				}
				if ready, _ := cm["ready"].(bool); ready && status["phase"] == "Running" {
					logx.Info("节点 Shell Pod 已就绪", "cluster", clusterID, "namespace", namespace,
						"pod", podName, "node", nodeName, "container", containerName)
					return
				}
			}
		}
	}
	logx.Warn("节点 Shell Pod 轮询超时未就绪", "cluster", clusterID, "namespace", namespace,
		"pod", podName, "node", nodeName, "timeout", nodeShellPollTimeout.String())
}

// nodeShellFetchPod 读 Pod 状态（不存在时返回 nil）。
func (s *Services) nodeShellFetchPod(cl *cluster.Client, namespace, podName string) (map[string]any, error) {
	// ⚠️ 显式带集群凭据（token 形态集群匿名访问一律 401 ⇒ 轮询永远拿不到 Pod）。
	req, err := http.NewRequest(http.MethodGet, cl.Host+"/api/v1/namespaces/"+namespace+"/pods/"+podName, nil)
	if err != nil {
		return nil, err
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, nil
	}
	var pod map[string]any
	if err := json.Unmarshal(raw, &pod); err != nil {
		return nil, err
	}
	return pod, nil
}

// nodeShellPodSpec 构造节点 Shell 的特权 Pod 规格（对齐原 buildNodeShellPodSpec）。
func nodeShellPodSpec(podName, namespace, containerName, image, nodeName string) map[string]any {
	container := map[string]any{
		"name":            containerName,
		"image":           image,
		"stdin":           true,
		"tty":             true,
		"command":         []any{"/bin/sh"},
		"securityContext": map[string]any{"privileged": true, "runAsUser": 0},
		"volumeMounts":    []any{map[string]any{"name": "host-root", "mountPath": "/host"}},
	}
	spec := map[string]any{
		"nodeName":      nodeName,
		"hostNetwork":   true,
		"hostPID":       true,
		"containers":    []any{container},
		"volumes":       []any{map[string]any{"name": "host-root", "hostPath": map[string]any{"path": "/"}}},
		"restartPolicy": "Never",
	}
	metadata := map[string]any{
		"name":      podName,
		"namespace": namespace,
		"labels": map[string]any{
			"kuboard.kuboard.cn/managed-by":  "kuboard",
			"kuboard.kuboard.cn/purpose":     "node-shell",
			"kuboard.kuboard.cn/target-node": nodeName,
		},
	}
	return map[string]any{
		"kind":       "Pod",
		"apiVersion": "v1",
		"metadata":   metadata,
		"spec":       spec,
	}
}

// ---------------------------------------------------------------------------
// DELETE /api/cluster.kuboard.cn/v4/node-shell/{podName}
// ---------------------------------------------------------------------------

// nodeShellCleanup 实现清理节点 Shell Pod。
func (s *Services) nodeShellCleanup(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*k8s.NodeShellControllerCleanupReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if err := s.nodeShellDeletePod(r.ClusterId, r.Namespace, r.PodName); err != nil {
		nodeShellFail(c, http.StatusInternalServerError,
			fmt.Sprintf("[%s] 删除 Pod 失败: %s", nsCode003, err.Error()))
		return
	}
	// 原版 Map.of("deleted", true, "podName", podName)
	data := newOrderedMap().
		Put("deleted", true).
		Put("podName", r.PodName)
	response.OK(c, data)
}

// nodeShellDeletePod 删 Pod；Pod 不存在（404）视为成功（对齐原 catch(NotFound)）。
func (s *Services) nodeShellDeletePod(clusterID, namespace, podName string) error {
	cl, err := s.nodeShellClusterClient(clusterID)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodDelete, cl.Host+"/api/v1/namespaces/"+namespace+"/pods/"+podName, nil)
	if err != nil {
		return err
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%d %s: %s", resp.StatusCode, http.StatusText(resp.StatusCode), string(raw))
	}
	return nil
}

// ---------------------------------------------------------------------------
// GET /api/cluster.kuboard.cn/v4/node-shell
// ---------------------------------------------------------------------------

// nodeShellListActive 实现列取活跃的 Node Shell session。
//
// 原版：任何异常都吞掉并返回空列表（⇒ 200 + data:[]）。
func (s *Services) nodeShellListActive(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*k8s.NodeShellControllerListActiveReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	items := []any{}
	if r.ClusterId != "" {
		if list, err := s.nodeShellFetchActive(r.ClusterId, r.Node); err == nil {
			items = list
		}
	}
	response.OK(c, items)
}

// nodeShellFetchActive 读集群里的 node-shell Pod 并转成列表项。
func (s *Services) nodeShellFetchActive(clusterID, node string) ([]any, error) {
	cl, err := s.nodeShellClusterClient(clusterID)
	if err != nil {
		return nil, err
	}
	url := cl.Host + "/api/v1/pods?labelSelector=kuboard.kuboard.cn%2Fpurpose%3Dnode-shell"
	if node != "" {
		url += "&fieldSelector=spec.nodeName%3D" + node
	}
	// ⚠️ 显式带集群凭据（token 形态集群匿名访问一律 401 ⇒ 列表恒空）。
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		logx.Warn("节点 Shell 会话列表上游请求失败", "cluster", clusterID, "node", node, "err", err)
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		logx.Warn("节点 Shell 会话列表上游读响应失败", "cluster", clusterID, "node", node, "err", err)
		return nil, err
	}
	if resp.StatusCode >= 400 {
		logx.Warn("节点 Shell 会话列表上游返回错误", "cluster", clusterID, "node", node, "status", resp.StatusCode)
		return nil, fmt.Errorf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	rawItems, ok := body["items"].([]any)
	if !ok {
		return []any{}, nil
	}
	out := []any{}
	for _, it := range rawItems {
		pod, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if item := nodeShellListItem(pod); item != nil {
			out = append(out, item)
		}
	}
	return out, nil
}

// nodeShellListItem 把 Pod 转成 NodeShellListItem（对齐原 parsePodToListItem）。
func nodeShellListItem(pod map[string]any) *orderedmap.Map {
	metadata, ok := pod["metadata"].(map[string]any)
	if !ok {
		return nil
	}
	spec, ok := pod["spec"].(map[string]any)
	if !ok {
		return nil
	}
	podName, _ := metadata["name"].(string)
	namespace, _ := metadata["namespace"].(string)
	nodeName, _ := spec["nodeName"].(string)
	if podName == "" || namespace == "" || nodeName == "" {
		return nil
	}
	image := ""
	containerName := ""
	if containers, ok := spec["containers"].([]any); ok && len(containers) > 0 {
		if first, ok := containers[0].(map[string]any); ok {
			image, _ = first["image"].(string)
			containerName, _ = first["name"].(string)
		}
	}
	phase := ""
	if status, ok := pod["status"].(map[string]any); ok {
		if p, ok := status["phase"].(string); ok {
			phase = p
		}
	}
	createdAt := int64(0)
	if ts, ok := metadata["creationTimestamp"].(string); ok {
		if t, err := time.Parse(time.RFC3339, ts); err == nil {
			createdAt = t.UnixMilli()
		} else {
			createdAt = time.Now().UnixMilli()
		}
	}
	// 原版 NodeShellListItem 字段顺序：
	// podName / namespace / nodeName / image / createdAt / lastActiveAt / createdBy / status / containerName
	return newOrderedMap().
		Put("podName", podName).
		Put("namespace", namespace).
		Put("nodeName", nodeName).
		Put("image", image).
		Put("createdAt", createdAt).
		Put("lastActiveAt", time.Now().UnixMilli()).
		Put("createdBy", "").
		Put("status", phase).
		Put("containerName", containerName)
}

// ---------------------------------------------------------------------------
// POST /api/cluster.kuboard.cn/v4/pods/ephemeral-containers
// ---------------------------------------------------------------------------

// podDebugInjectContainer 实现注入调试容器。
//
// 原版顺序：
//  0. @RequestBody 绑定（CT/body 两道闸，同 nodeShellStart）
//  1. 解析能力 pod.ephemeralContainer（clusterId 为 null ⇒ NPE ⇒ 500 无 message）
//  2. 不支持 ⇒ 400 [DC_004]
//  3. 检查 Pod 存活 ⇒ 404 [DC_001] / 400 [DC_002]
//  4. 注入 ephemeral container（冲突 ⇒ 409 [DC_003]）
//  5. 等待容器 Running（超时 ⇒ 408 [DC_002]）
func (s *Services) podDebugInjectContainer(ctx context.Context, c *app.RequestContext, req any) {
	rawBytes := c.Request.Body()
	if !jsonRequestContentType(c, len(bytes.TrimSpace(rawBytes)) > 0) {
		return
	}
	raw, ok := jsonObjectBody(c)
	if !ok {
		emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	clusterID, ok1 := bodyStringField(raw, "clusterId")
	namespace, ok2 := bodyStringField(raw, "namespace")
	podName, ok3 := bodyStringField(raw, "podName")
	containerName, ok4 := bodyStringField(raw, "containerName")
	image, ok5 := bodyStringField(raw, "image")
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	// 原版 command：null ⇒ List.of("/bin/sh")；给了（含空数组）就原样用。
	command := []any{"/bin/sh"}
	if v, exists := raw["command"]; exists && v != nil {
		list, good := v.([]any)
		if !good {
			emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		command = make([]any, 0, len(list))
		for _, item := range list {
			s, good := bodyScalarString(item)
			if !good {
				emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
				return
			}
			command = append(command, s)
		}
	}
	// 原版 securityContext：Map<String, Object>，null ⇒ 不放进 ephemeral container。
	securityContext := map[string]any(nil)
	if v, exists := raw["securityContext"]; exists && v != nil {
		m, good := v.(map[string]any)
		if !good {
			emitProblemDetail(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		securityContext = m
	}

	if v, exists := raw["clusterId"]; !exists || v == nil {
		// 原版稳态：resolveCapability(null, …) 在 capability entry 缓存里命中
		// （key = "null:pod.ephemeralContainer"）⇒ 跳过 getClusterVersion(null)，
		// 后面用 clusterId=null 继续 ⇒ 抛**无 message 的 NPE**
		// ⇒ 500 且响应体**没有 message 字段**（Jackson NON_NULL）。
		// ⚠️ 原版**刚重启后的第一次**请求会走到 getClusterVersion(null)
		//   （ConcurrentHashMap.get(null)）⇒ 那一次带 JVM 的 NPE 提示原文；
		//   属重启瞬态，非稳态语义。
		response.Emit(c, response.Shape{
			Status: http.StatusInternalServerError, CT: "application/json", Vary: "accept-encoding",
			Body: []byte(`{"code":500,"timestamp":"` + response.NowStamp() + `"}`),
			Mode: response.ModeChunked,
		})
		return
	}
	if !s.podDebugCapabilitySupported(clusterID) {
		response.Fail(c, http.StatusBadRequest,
			"["+dcCode004+"] K8s 版本过低，需要 ≥ v1.23 才能使用 Debug Container")
		return
	}

	cl, err := s.nodeShellClusterClient(clusterID)
	if err != nil {
		response.Fail(c, http.StatusNotFound,
			fmt.Sprintf("[%s] Pod 不存在: pod=%s ns=%s", dcCode001, podName, namespace))
		return
	}
	if err := s.podDebugCheckPodActive(cl, namespace, podName); err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if image == "" {
		image = nodeShellDefaultImage
	}
	ephemeral := map[string]any{
		"name":    containerName,
		"image":   image,
		"command": command,
		"stdin":   true,
		"tty":     true,
	}
	if securityContext != nil {
		ephemeral["securityContext"] = securityContext
	}

	current, _ := s.podDebugReadPod(cl, namespace, podName)
	existing := []any{}
	reused := false
	if current != nil {
		if spec, ok := current["spec"].(map[string]any); ok {
			if list, ok := spec["ephemeralContainers"].([]any); ok {
				for _, item := range list {
					ec, ok := item.(map[string]any)
					if !ok {
						continue
					}
					existing = append(existing, ec)
					if !reused && containerName != "" {
						if name, _ := ec["name"].(string); name == containerName {
							reused = true
						}
					}
				}
			}
		}
	}
	if !reused {
		existing = append(existing, ephemeral)
		pod := map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata":   map[string]any{"name": podName, "namespace": namespace},
			"spec":       map[string]any{"ephemeralContainers": existing},
		}
		if err := s.podDebugPut(cl, namespace, podName, pod); err != nil {
			response.Fail(c, http.StatusConflict,
				fmt.Sprintf("[%s] %s: container=%s pod=%s", dcCode003,
					"同名的 ephemeral container 已存在", containerName, podName))
			return
		}
	}

	if err := s.podDebugWaitRunning(cl, namespace, podName, containerName); err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	execURL := podDebugExecURL(clusterID, namespace, podName, containerName)
	data := newOrderedMap().
		Put("podName", podName).
		Put("containerName", containerName).
		Put("execUrl", execURL)
	response.OK(c, data)
}

// podDebugCapabilitySupported 判定集群是否支持 ephemeral container（≥ v1.23）。
//
// 对齐原 K8sCapabilityService：版本取自 kb_cluster.cache_k8s_version；
// 取不到版本时按 fallbackValue=false 处理。
func (s *Services) podDebugCapabilitySupported(clusterID string) bool {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return false
	}
	if row.CacheK8sVersion == nil || *row.CacheK8sVersion == "" {
		return false
	}
	var version struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal([]byte(*row.CacheK8sVersion), &version); err != nil {
		return false
	}
	return k8sVersionAtLeast(version.GitVersion, 1, 23)
}

// k8sVersionAtLeast 比较 "v1.23.4" 形式的版本号。
func k8sVersionAtLeast(gitVersion string, major, minor int) bool {
	v := strings.TrimPrefix(strings.TrimSpace(gitVersion), "v")
	if v == "" {
		return false
	}
	parts := strings.Split(v, ".")
	vmaj, vmin := 0, 0
	// 解析失败按 0 处理（与原实现忽略 Sscanf 错误的语义一致），但显式写出来。
	if len(parts) > 0 {
		if n, err := strconv.Atoi(parts[0]); err == nil {
			vmaj = n
		}
	}
	if len(parts) > 1 {
		if n, err := strconv.Atoi(parts[1]); err == nil {
			vmin = n
		}
	}
	if vmaj != major {
		return vmaj > major
	}
	return vmin >= minor
}

// podDebugCheckPodActive 检查 Pod 是否存活（对齐原 checkPodActive）。
func (s *Services) podDebugCheckPodActive(cl *cluster.Client, namespace, podName string) error {
	pod, err := s.podDebugReadPod(cl, namespace, podName)
	if err != nil {
		return fmt.Errorf("[%s] Pod [%s] 已终止或不存在，无法注入 ephemeral container", dcCode002, podName)
	}
	if pod == nil {
		return fmt.Errorf("[%s] Pod 不存在: pod=%s ns=%s", dcCode001, podName, namespace)
	}
	phase := ""
	if status, ok := pod["status"].(map[string]any); ok {
		if p, ok := status["phase"].(string); ok {
			phase = p
		}
	}
	if phase == "Succeeded" || phase == "Failed" {
		return fmt.Errorf("[%s] Pod [%s] 已终止或不存在，无法注入 ephemeral container", dcCode002, podName)
	}
	return nil
}

// podDebugReadPod 读 Pod；不存在时返回 (nil, nil)。
func (s *Services) podDebugReadPod(cl *cluster.Client, namespace, podName string) (map[string]any, error) {
	// ⚠️ 显式带集群凭据（token 形态集群匿名访问一律 401 ⇒ 注入链路全断）。
	req, err := http.NewRequest(http.MethodGet, cl.Host+"/api/v1/namespaces/"+namespace+"/pods/"+podName, nil)
	if err != nil {
		return nil, err
	}
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		logx.Warn("调试容器读 Pod 上游请求失败", "namespace", namespace, "pod", podName, "err", err)
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		logx.Warn("调试容器读 Pod 上游读响应失败", "namespace", namespace, "pod", podName, "err", err)
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var pod map[string]any
	if err := json.Unmarshal(raw, &pod); err != nil {
		return nil, err
	}
	return pod, nil
}

// podDebugPut 写 ephemeralcontainers 子资源。
func (s *Services) podDebugPut(cl *cluster.Client, namespace, podName string, pod map[string]any) error {
	body, err := json.Marshal(pod)
	if err != nil {
		return err
	}
	url := cl.Host + "/api/v1/namespaces/" + namespace + "/pods/" + podName + "/ephemeralcontainers"
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if cl.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return nil
}

// podDebugWaitRunning 等待 ephemeral container 进入 Running。
func (s *Services) podDebugWaitRunning(cl *cluster.Client, namespace, podName, containerName string) error {
	deadline := time.Now().Add(nodeShellDebugPollTimeout)
	for time.Now().Before(deadline) {
		pod, err := s.podDebugReadPod(cl, namespace, podName)
		if err != nil {
			return fmt.Errorf("[%s] Ephemeral container %s failed to start", dcCode002, containerName)
		}
		if pod == nil {
			break
		}
		if status, ok := pod["status"].(map[string]any); ok {
			if ecs, ok := status["ephemeralContainerStatuses"].([]any); ok {
				for _, item := range ecs {
					ec, ok := item.(map[string]any)
					if !ok {
						continue
					}
					name, _ := ec["name"].(string)
					if name != containerName {
						continue
					}
					state, ok := ec["state"].(map[string]any)
					if !ok {
						continue
					}
					if _, running := state["running"]; running {
						return nil
					}
					if waiting, ok := state["waiting"].(map[string]any); ok {
						reason, _ := waiting["reason"].(string)
						switch reason {
						case "ImagePullBackOff", "CrashLoopBackOff", "ErrImagePull", "ImageInspectError":
							return fmt.Errorf("[%s] Ephemeral container %s failed to start: %s", dcCode002, containerName, reason)
						}
					}
					if terminated, ok := state["terminated"].(map[string]any); ok {
						reason, _ := terminated["reason"].(string)
						exitCode := "unknown"
						if v, ok := terminated["exitCode"]; ok {
							exitCode = fmt.Sprint(v)
						}
						if reason == "" {
							reason = "Completed"
						}
						return fmt.Errorf("[%s] Ephemeral container %s exited (exitCode=%s, reason=%s) before exec could connect",
							dcCode002, containerName, exitCode, reason)
					}
				}
			}
		}
		time.Sleep(nodeShellDebugPollInterval)
	}
	return fmt.Errorf("[%s] Ephemeral container %s did not become Running within 60s", dcCode002, containerName)
}

// podDebugExecURL 构造 exec URL（对齐原 buildExecUrl）。
func podDebugExecURL(clusterID, namespace, podName, containerName string) string {
	return "/k8s/" + clusterID + "/api/v1/namespaces/" + namespace + "/pods/" + podName +
		"/exec?container=" + containerName +
		"&command=%2Fbin%2Fsh&stdin=true&stdout=true&stderr=true&tty=true"
}
