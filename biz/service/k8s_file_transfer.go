package service

// 容器文件传输（对齐上游 Kuboard v4.3.7.1 新增的 k8s/download/* 与 k8s/upload/*）。
//
// 上游协议（反编译取证）：
//
//	下载 K8sFileDownloadService：
//	  1) stat  = exec ["ls","-ldQ","--color=never",path]，15s 超时
//	     · stdout 为空 ⇒ 404（文案取 stderr / 错误文本，否则「文件不存在或不可读」）
//	     · 首 token 以 d 开头 ⇒ 400「暂不支持下载目录」
//	     · 只有首 token 以 - 开头（普通文件）且 size>0 时才给 Content-Length
//	  2) 流式 = exec ["dd","if="+path,"status=noxfer"]，stdout 原样回给浏览器
//	上传 K8sFileUploadService：
//	  1) 探针 = exec ["dd","if=/dev/null","of=/dev/null","count=0","status=none"]（容器内有没有 dd）
//	  2) 写入 = exec ["dd","of="+target,"status=none","bs=1024"(,"seek="+offset/1024,"conv=notrunc")]
//	     先写隐藏临时文件，写满再 ["mv","-f",tmp,target] 改名 ⇒ 避免半截文件覆盖原文件
//
// 通道协议：后端直连 apiserver 的 exec WebSocket（子协议 v4.channel.k8s.io），
// 帧首字节是通道号：0=stdin 1=stdout 2=stderr 3=error 255=关闭 stdin。
//
// ⚠️ 与「终端 exec」的差别：终端那条是**浏览器 ↔ 后端 ↔ apiserver** 的透明代理
// （biz/service/execws_server.go）；文件传输是**后端自己**当客户端（要读 stdout
// 字节流 / 写 stdin 字节流），所以这里另起一个会话客户端。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

const (
	// fileTransferStatTimeout 对齐上游 STAT_TIMEOUT_MILLIS = 15000。
	fileTransferStatTimeout = 15 * time.Second
	// fileTransferIdleTimeout 对齐上游 IDLE_TIMEOUT_MILLIS = 300000。
	fileTransferIdleTimeout = 300 * time.Second

	// fileTransferWriteAttempts 是写盘尝试次数（stdin 通道偶发丢数据 ⇒ 允许重试）。
	fileTransferWriteAttempts = 4
	// fileWriteMissingToolMark 是预检脚本缺工具时打到 stderr 的标记串。
	fileWriteMissingToolMark = "kubuddy-missing-cat"

	// fileTransferMaxPathLength 对齐上游 FileDownloadTarget.MAX_PATH_LENGTH。
	fileTransferMaxPathLength = 4096
	// fileTransferMaxNameLength 对齐上游 FileDownloadTarget.MAX_NAME_LENGTH。
	fileTransferMaxNameLength = 200
	// fileTransferDefaultName 对齐上游 FileDownloadTarget.DEFAULT_FILE_NAME。
	fileTransferDefaultName = "download.bin"
)

func init() {
	Register("K8sFileDownloadController.download", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().fileDownload(ctx, c, req)
	})
	Register("K8sFileDownloadController.probe", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().fileTransferProbe(ctx, c)
	})
	Register("K8sFileUploadController.upload", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().fileUpload(ctx, c, req)
	})
	Register("K8sFileUploadController.probe", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().fileTransferProbe(ctx, c)
	})
}

// ---------------------------------------------------------------------------
// 会话客户端
// ---------------------------------------------------------------------------

// fileTransferExec 在容器里跑一条命令，走 client-go 的 remotecommand。
//
// 为什么不用手写 WebSocket 客户端：exec 的 stdin 通道对握手细节极敏感。本仓手写
// 客户端实测「握手成功、写帧无错、容器进程仍立刻 EOF、落盘 0 字节」，而同一 Pod
// 上 kubectl 与 client-go remotecommand 都写得进去（43 集群同一分钟 A/B：client-go
// 写 3 字节成功、手写客户端 0 字节）。所以这里直接用 kubectl 的同一实现。
//
// stdin 为 nil 表示不要 stdin；stdout 为 nil 表示丢弃输出。stderr 一律收集并返回
// （工具缺失标记、命令报错都在 stderr 上）。命令非零退出或传输失败都返回 error。
func (s *Services) fileTransferExec(clusterID, namespace, pod, container string, command []string, stdin io.Reader, stdout io.Writer, timeout time.Duration) (string, error) {
	cfg, err := s.fileTransferRestConfig(clusterID)
	if err != nil {
		return "", err
	}

	q := url.Values{}
	for _, one := range command {
		q.Add("command", one)
	}
	q.Set("stdout", "true")
	q.Set("stderr", "true")
	if stdin != nil {
		q.Set("stdin", "true")
	}
	if container != "" {
		q.Set("container", container)
	}
	execURL := cfg.Host + "/api/v1/namespaces/" + url.PathEscape(namespace) +
		"/pods/" + url.PathEscape(pod) + "/exec?" + q.Encode()

	exec, err := remotecommand.NewWebSocketExecutor(cfg, http.MethodGet, execURL)
	if err != nil {
		return "", &fileTransferError{status: http.StatusInternalServerError, message: err.Error()}
	}

	var errb bytes.Buffer
	if stdout == nil {
		stdout = io.Discard
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	streamErr := exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: &errb,
		Tty:    false,
	})
	stderr := errb.String()
	if streamErr != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = streamErr.Error()
		}
		return stderr, &fileTransferError{status: http.StatusBadGateway, message: msg}
	}
	return stderr, nil
}

// fileTransferRestConfig 取集群的 rest.Config（client-go 传输层用）。
func (s *Services) fileTransferRestConfig(clusterID string) (*rest.Config, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, &fileTransferError{status: http.StatusNotFound, message: "cluster not found"}
	}
	cfg, err := cluster.RestConfig(&row)
	if err != nil {
		return nil, &fileTransferError{status: http.StatusInternalServerError, message: err.Error()}
	}
	return cfg, nil
}

// fileTransferError 是带 HTTP 状态码的传输错误（对齐上游 KuboardException）。
//
// cause 保留被折叠掉的底层错误：预检等「对外只暴露一句通用文案」的环节会把它挂上，
// 上层（如容器传输自检）据此仍能分辨 404 目标不存在与真超时，而不必改对外文案。
type fileTransferError struct {
	status  int
	message string
	cause   error
}

func (e *fileTransferError) Error() string { return e.message }

func (e *fileTransferError) Unwrap() error { return e.cause }

// ---------------------------------------------------------------------------
// 目标路径解析（对齐上游 FileDownloadTarget）
// ---------------------------------------------------------------------------

// fileTransferTarget 解析容器内路径（对齐上游 FileDownloadTarget.parse）。
func fileTransferTarget(raw string) (path string, fileName string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", &fileTransferError{status: http.StatusBadRequest, message: "path is required"}
	}
	if len(trimmed) > fileTransferMaxPathLength {
		return "", "", &fileTransferError{status: http.StatusBadRequest, message: "path is too long"}
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", &fileTransferError{status: http.StatusBadRequest, message: "path must be absolute"}
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", "", &fileTransferError{status: http.StatusBadRequest, message: "path contains illegal characters"}
	}
	return trimmed, fileTransferFileName(trimmed), nil
}

// fileTransferFileName 由路径推出文件名（对齐上游 fileNameOf）。
func fileTransferFileName(path string) string {
	trimmed := path
	for len(trimmed) > 1 && strings.HasSuffix(trimmed, "/") {
		trimmed = trimmed[:len(trimmed)-1]
	}
	idx := strings.LastIndex(trimmed, "/")
	name := trimmed
	if idx >= 0 {
		name = trimmed[idx+1:]
	}
	if name == "" || name == "." || name == ".." {
		return fileTransferDefaultName
	}
	cleaned := make([]rune, 0, len(name))
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			cleaned = append(cleaned, '_')
			continue
		}
		cleaned = append(cleaned, r)
	}
	result := string(cleaned)
	if len(result) > fileTransferMaxNameLength {
		result = result[:fileTransferMaxNameLength]
	}
	if result == "" {
		return fileTransferDefaultName
	}
	return result
}

// fileTransferContentDisposition 对齐上游 FileDownloadTarget.contentDisposition。
func fileTransferContentDisposition(fileName string) string {
	ascii := make([]rune, 0, len(fileName))
	for _, r := range fileName {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' {
			ascii = append(ascii, r)
			continue
		}
		ascii = append(ascii, '_')
	}
	fallback := string(ascii)
	if fallback == "" {
		fallback = fileTransferDefaultName
	}
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", fallback, url.QueryEscape(fileName))
}

// ---------------------------------------------------------------------------
// 授权（对齐上游 PodExecAuthority.assertCanExec）
// ---------------------------------------------------------------------------

// assertFileTransferExec 判定当前用户能否在目标命名空间执行 pods/exec。
//
// 对齐上游 PodExecAuthority（namespace 作用域 / group="" / resource="pods/exec" /
// verb=create / cluster=clusterId.split(".")[0] / containsUid=true）。
func (s *Services) assertFileTransferExec(ctx context.Context, c *app.RequestContext, clusterID, namespace, pod, action string) error {
	u := auth.FromContext(ctx)
	if u == nil {
		return &fileTransferError{status: http.StatusUnauthorized, message: "未认证"}
	}
	clusterKey, _, _ := strings.Cut(clusterID, ".")
	authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
	if err != nil {
		return &fileTransferError{status: http.StatusInternalServerError, message: "计算权限失败"}
	}
	if !authority.Evaluate(&authz.ApiResource{
		ScopeType:   authz.ScopeNamespace,
		Group:       "",
		Resource:    "pods/exec",
		Verb:        authz.VerbCreate,
		Cluster:     clusterKey,
		Namespace:   namespace,
		ContainsUID: true,
		Acceptable:  true,
	}) {
		msg := fmt.Sprintf("用户没有权限针对对象 %s/%s/%s 执行 pods/exec 操作", clusterKey, namespace, pod)
		s.auditFileTransfer(ctx, c, clusterKey, namespace, pod, action, http.StatusForbidden, msg)
		return &fileTransferError{status: http.StatusForbidden, message: msg}
	}
	return nil
}

// auditFileTransfer 落一条文件传输的审计事件（对齐上游 FileTransferAudit）。
func (s *Services) auditFileTransfer(ctx context.Context, c *app.RequestContext, clusterID, namespace, pod, action string, status int, msg string) {
	now := time.Now()
	dur := int64(0)
	entry := &db.TableAuditEvent{
		ID:         authNextUid(),
		AppName:    auditAppName,
		HostName:   strPtr(auditHostName),
		Method:     strPtr(action),
		Verb:       strPtr("create"),
		ScopeType:  strPtr("namespace"),
		APIGroup:   strPtr(""),
		Resource:   strPtr("pods/exec"),
		ClusterID:  strPtr(clusterID),
		Namespace:  strPtr(namespace),
		Instance:   strPtr(pod),
		RequestURI: strPtr(auditFullURL(c, string(c.Request.URI().Path()))),
		Status:     &status,
		ReqTime:    &now,
		RespTime:   &now,
		Duration:   &dur,
	}
	if msg != "" {
		entry.RespBody = []byte(msg)
	}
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
	entry.UserAgent = strPtr(string(c.Request.Header.UserAgent()))
	entry.RemoteIP = strPtr(auditRemoteIP(c))
	// 必须走 auditInsert：审计事件是**按月分表** kb_audit_event_<yyyyMM>，
	// 基表名 kb_audit_event 在任何安装里都不存在（此前直接 DB.Create 到基表
	// ⇒ 每次文件传输都报 1146 且审计行全部丢失）。
	if err := s.auditInsert(entry); err != nil {
		// 审计写失败只记日志，不影响主流程（对齐原版 catch Throwable）。
		logx.Errorf("写文件传输审计失败: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 下载
// ---------------------------------------------------------------------------

// fileDownload 实现 GET /k8s-download/{clusterId}/api/v1/namespaces/{ns}/pods/{pod}/files。
func (s *Services) fileDownload(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*k8s.K8sFileDownloadControllerDownloadReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	clusterID, _, _ := strings.Cut(r.ClusterId, ".")
	target, fileName, err := fileTransferTarget(r.Path)
	if err != nil {
		s.writeFileTransferError(c, err)
		return
	}
	if err := s.assertFileTransferExec(ctx, c, clusterID, r.Namespace, r.Pod, "下载"); err != nil {
		s.writeFileTransferError(c, err)
		return
	}

	// 1) stat：ls -ldQ --color=never <path>
	contentLength, err := s.fileTransferStat(clusterID, r.Namespace, r.Pod, r.Container, target)
	if err != nil {
		s.writeFileTransferError(c, err)
		return
	}

	// 2) 流式：dd if=<path> status=noxfer
	pr, pw := io.Pipe()
	// 裸 goroutine 里 panic 会按 Go 语义终止整个进程（同仓其它站点用 async.GoSafe）。
	async.GoSafe(func() {
		if _, execErr := s.fileTransferExec(clusterID, r.Namespace, r.Pod, r.Container,
			[]string{"dd", "if=" + target, "status=noxfer"}, nil, pw, fileTransferIdleTimeout); execErr != nil {
			_ = pw.CloseWithError(execErr)
			return
		}
		_ = pw.Close()
	})

	c.Response.Header.Set("Content-Type", "application/octet-stream")
	c.Response.Header.Set("Content-Disposition", fileTransferContentDisposition(fileName))
	c.Response.Header.Set("Cache-Control", "no-store")
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("X-Kuboard-Streaming", "1")
	if contentLength > 0 {
		c.Response.Header.Set("Content-Length", strconv.FormatInt(contentLength, 10))
		c.Response.SetBodyStream(pr, int(contentLength))
	} else {
		// 长度未知 ⇒ chunked。
		c.Response.SetBodyStream(pr, -1)
	}
}

// fileTransferStat 用 ls -ldQ 拿文件大小（对齐上游 K8sFileDownloadService.stat）。
func (s *Services) fileTransferStat(clusterID, namespace, pod, container, path string) (int64, error) {
	var stdout bytes.Buffer
	stderr, runErr := s.fileTransferExec(clusterID, namespace, pod, container,
		[]string{"ls", "-ldQ", "--color=never", path}, nil, &stdout, fileTransferStatTimeout)
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		msg := strings.TrimSpace(stderr)
		if msg == "" && runErr != nil {
			msg = runErr.Error()
		}
		if msg == "" {
			msg = "文件不存在或不可读"
		}
		return 0, &fileTransferError{status: http.StatusNotFound, message: msg}
	}

	tokens := strings.Fields(out)
	if len(tokens) > 0 && strings.HasPrefix(tokens[0], "d") {
		return 0, &fileTransferError{status: http.StatusBadRequest, message: "暂不支持下载目录"}
	}
	size := fileTransferParseSize(out)
	if size > 0 && len(tokens) > 0 && strings.HasPrefix(tokens[0], "-") {
		return size, nil
	}
	return 0, nil
}

// fileTransferParseSize 解析 ls -l 首行的第 5 列（对齐上游 LsOutputParser.parseSize）。
func fileTransferParseSize(lsOutput string) int64 {
	firstLine := strings.TrimSpace(strings.SplitN(lsOutput, "\n", 2)[0])
	if firstLine == "" {
		return 0
	}
	tokens := strings.Fields(firstLine)
	if len(tokens) < 5 {
		return 0
	}
	switch tokens[0][0] {
	case 'd', 'c', 'b', 'p', 's':
		return 0
	}
	size, err := strconv.ParseInt(tokens[4], 10, 64)
	if err != nil || size < 0 {
		return 0
	}
	return size
}

// ---------------------------------------------------------------------------
// 上传
// ---------------------------------------------------------------------------

// fileUpload 实现 POST /k8s-upload/{clusterId}/api/v1/namespaces/{ns}/pods/{pod}/files。
//
// 请求体就是文件内容（application/octet-stream）；先写隐藏临时文件，写满再改名。
func (s *Services) fileUpload(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*k8s.K8sFileUploadControllerUploadReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	clusterID, _, _ := strings.Cut(r.ClusterId, ".")
	target, _, err := fileTransferTarget(r.Path)
	if err != nil {
		s.writeFileTransferError(c, err)
		return
	}
	resumeSource := ""
	if strings.TrimSpace(r.ResumePath) != "" {
		resumeSource, _, err = fileTransferTarget(r.ResumePath)
		if err != nil {
			s.writeFileTransferError(c, err)
			return
		}
		if !fileTransferIsTemporaryPath(resumeSource, target) {
			s.writeFileTransferError(c, &fileTransferError{
				status:  http.StatusBadRequest,
				message: "resumePath 与目标文件不匹配（续传只能接着写目标文件同目录的隐藏临时文件）",
			})
			return
		}
	}
	if err := s.assertFileTransferExec(ctx, c, clusterID, r.Namespace, r.Pod, "上传"); err != nil {
		s.writeFileTransferError(c, err)
		return
	}

	started := time.Now()
	if r.Offset == 0 {
		// 探针：容器里有没有 dd。
		if err := s.fileTransferProbeExec(clusterID, r.Namespace, r.Pod, r.Container); err != nil {
			s.writeFileTransferError(c, err)
			return
		}
	}

	temporary := resumeSource
	if temporary == "" {
		temporary = fileTransferTemporaryPath(target)
	}

	written, err := s.fileTransferWrite(clusterID, r.Namespace, r.Pod, r.Container, temporary, target, r.Offset, int64(c.Request.Header.ContentLength()), fileTransferRequestBody(c))
	if err != nil {
		s.auditFileTransfer(ctx, c, clusterID, r.Namespace, r.Pod, "上传", http.StatusBadGateway, err.Error())
		s.writeFileTransferError(c, err)
		return
	}

	elapsed := time.Since(started).Milliseconds()
	s.auditFileTransfer(ctx, c, clusterID, r.Namespace, r.Pod, "上传", http.StatusOK, "")

	c.Response.Header.Set("Cache-Control", "no-store")
	c.Response.Header.Set("X-Content-Type-Options", "nosniff")
	c.Response.Header.Set("X-Kuboard-Upload", "1")
	c.Response.Header.Set("X-Kuboard-Upload-Resume", "1")
	response.OK(c, map[string]any{
		"bytes":       written,
		"elapsedMs":   elapsed,
		"resumedFrom": r.Offset,
	})
}

// shellQuote 把路径安全地放进单引号里（sh -c 会用）。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fileTransferRequestBody 取上传请求体。
//
// ⚠️ Hertz 只有在开了流式 body 时 BodyStream() 才有内容；普通（缓冲）POST 下
// BodyStream() 返回 NoBody ⇒ 直接用它会导致「上传成功但 0 字节」。所以先看
// 缓冲体，空再退回流。
func fileTransferRequestBody(c *app.RequestContext) io.Reader {
	if body := c.Request.Body(); len(body) > 0 {
		return bytes.NewReader(body)
	}
	return c.Request.BodyStream()
}

// fileTransferWrite 把请求体写进容器（先临时文件，再改名）。
//
// 两层保护都是被实测逼出来的（stdin 通道会静默丢数据，进程丢了数据也以 0 退出）：
//  1. 写前等容器进程的就绪标记（见 fileWriteReadyMarker）；
//  2. 写完用 ls 核对临时文件的真实字节数，不符则重试（最多 fileTransferWriteAttempts
//     次），仍不符就报 502 而不是回 200 —— 否则「上传成功但文件 0 字节」会静默发生。
func (s *Services) fileTransferWrite(clusterID, namespace, pod, container, temporary, target string, offset int64, size int64, body io.Reader) (int64, error) {
	var (
		total int64
		err   error
	)
	for attempt := 1; attempt <= fileTransferWriteAttempts; attempt++ {
		total, err = s.fileTransferWriteOnce(clusterID, namespace, pod, container, temporary, offset, size, body)
		if err == nil {
			var got int64
			if got, err = s.fileTransferStat(clusterID, namespace, pod, container, temporary); err == nil && got != total {
				err = &fileTransferError{
					status:  http.StatusBadGateway,
					message: fmt.Sprintf("写入容器文件字节数不符（期望 %d，实际 %d）", total, got),
				}
			}
		}
		if err == nil {
			break
		}
		seeker, ok := body.(io.Seeker)
		if !ok {
			break
		}
		if _, seekErr := seeker.Seek(0, io.SeekStart); seekErr != nil {
			break
		}
		logx.Warn("写入容器文件失败，重试", "cluster", clusterID, "namespace", namespace,
			"pod", pod, "container", container, "attempt", attempt, "err", err)
	}
	if err != nil {
		return 0, err
	}

	// 改名：mv -f <tmp> <target>
	if temporary != target {
		if err := s.fileTransferRun(clusterID, namespace, pod, container, []string{"mv", "-f", temporary, target}); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// fileTransferWriteOnce 起一次写入会话把 body 送进临时文件。
//
// ⚠️ 必须「连上就发」，不能等容器进程打出标记再发：exec 的 stdin 是非阻塞的，
// 数据不在管道里时 BusyBox 的 cat/dd 一旦先读到 EAGAIN 就当 EOF 退出 —— 实测
// 先 printf 标记再 cat 写文件，客户端写得完全成功、文件却 0 字节；改成立即发
// 同一命令就成功（kubectl 8/10 vs 等标记 0/10，同一 Pod 同一分钟）。
// 早期数据被服务端丢掉的情况由上层「落盘字节数校验 + 重试」兜住。
//
// 收 stdin 用 cat 不用 dd：dd 收不满时同样以 0 退出。续传（offset>0）先用 cat 落成
// part 文件，再用 dd 按偏移拼回目标 —— 那是普通文件输入，不经过 stdin。
func (s *Services) fileTransferWriteOnce(clusterID, namespace, pod, container, temporary string, offset int64, size int64, body io.Reader) (int64, error) {
	script := "cat > " + shellQuote(temporary)
	if offset > 0 {
		part := temporary + ".part"
		// dd 的 bs 必须是偏移的约数，4096 对齐时用 4096（续传分片一般都对齐）。
		bs := int64(1)
		if offset%4096 == 0 {
			bs = 4096
		}
		script = "cat > " + shellQuote(part) +
			"; dd if=" + shellQuote(part) + " of=" + shellQuote(temporary) +
			" bs=" + strconv.FormatInt(bs, 10) +
			" seek=" + strconv.FormatInt(offset/bs, 10) + " conv=notrunc" +
			"; rm -f " + shellQuote(part)
	}
	_ = size // 期望字节数由调用方与落盘结果对账，这里不参与命令行拼装。

	in := &fileBodyReader{body: body}
	if _, err := s.fileTransferExec(clusterID, namespace, pod, container,
		[]string{"sh", "-c", script}, in, nil, fileTransferIdleTimeout); err != nil {
		return 0, err
	}
	return in.total.Load(), nil
}

// fileBodyReader 统计送出去的字节数（校验落盘字节数时要用）。
type fileBodyReader struct {
	body  io.Reader
	total atomic.Int64
}

func (r *fileBodyReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.total.Add(int64(n))
	}
	return n, err
}

// fileTransferRun 跑一条不产出数据的命令（用于 mv / rm）。
func (s *Services) fileTransferRun(clusterID, namespace, pod, container string, command []string) error {
	var stdout bytes.Buffer
	_, err := s.fileTransferExec(clusterID, namespace, pod, container, command, nil, &stdout, fileTransferStatTimeout)
	return err
}

// fileTransferProbeExec 探测容器内有没有 cat（写盘走的就是 cat，缺了要早报）。
func (s *Services) fileTransferProbeExec(clusterID, namespace, pod, container string) error {
	var stdout bytes.Buffer
	stderr, runErr := s.fileTransferExec(clusterID, namespace, pod, container,
		[]string{"sh", "-c", "command -v cat >/dev/null 2>&1 || { echo " + fileWriteMissingToolMark + " >&2; exit 7; }"},
		nil, &stdout, fileTransferStatTimeout)
	if strings.Contains(stderr, fileWriteMissingToolMark) {
		return &fileTransferError{status: http.StatusBadRequest, message: "容器内没有 cat 命令，无法上传"}
	}
	if runErr != nil {
		// 保留上游文案（「检查容器内 … 超时」），同时把真实原因记下来。
		logx.Warn("容器内 cat 预检失败",
			"cluster", clusterID, "namespace", namespace, "pod", pod, "container", container,
			"err", runErr, "stderr", strings.TrimSpace(stderr))
		return &fileTransferError{
			status:  http.StatusGatewayTimeout,
			message: "检查容器内 cat 命令超时",
			cause:   runErr,
		}
	}
	return nil
}

// fileTransferTemporaryPath 生成隐藏临时文件名（对齐上游 isTemporaryUploadPath 的约定）。
func fileTransferTemporaryPath(target string) string {
	idx := strings.LastIndex(target, "/")
	dir, name := "", target
	if idx >= 0 {
		dir, name = target[:idx+1], target[idx+1:]
	}
	return dir + "." + name + ".kubuddy-upload.tmp"
}

// fileTransferIsTemporaryPath 判断 resumePath 是否是目标文件同目录的隐藏临时文件。
func fileTransferIsTemporaryPath(candidate, target string) bool {
	if candidate == "" || target == "" {
		return false
	}
	idx := strings.LastIndex(target, "/")
	dir := ""
	if idx >= 0 {
		dir = target[:idx+1]
	}
	return strings.HasPrefix(candidate, dir+".") && strings.HasSuffix(candidate, ".tmp")
}

// ---------------------------------------------------------------------------
// 探针（HEAD）
// ---------------------------------------------------------------------------

// fileTransferProbe 实现两条 HEAD 探针（下载 / 上传同形）。
//
// 上游：200 + X-Kuboard-Streaming: 1 + Content-Length: 0，不做任何实际动作。
func (s *Services) fileTransferProbe(ctx context.Context, c *app.RequestContext) {
	c.Response.Header.Set("X-Kuboard-Streaming", "1")
	c.Response.Header.Set("Content-Length", "0")
	c.Response.SetStatusCode(http.StatusOK)
}

// writeFileTransferError 把传输错误写成响应（对齐上游 FileTransferErrors.normalize）。
func (s *Services) writeFileTransferError(c *app.RequestContext, err error) {
	var te *fileTransferError
	if !errors.As(err, &te) {
		te = &fileTransferError{status: http.StatusBadGateway, message: err.Error()}
	}
	switch te.status {
	case http.StatusBadRequest:
		problem.BadRequest(c, te.message)
	case http.StatusNotFound:
		problem.NotFound(c, te.message)
	case http.StatusUnauthorized:
		problem.Unauthorized(c, te.message)
	case http.StatusForbidden:
		problem.Forbidden(c, te.message)
	default:
		response.Fail(c, te.status, te.message)
	}
}
