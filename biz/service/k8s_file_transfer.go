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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/gorilla/websocket"
	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

const (
	// fileTransferSubProtocol 是 k8s exec WebSocket 的子协议。
	fileTransferSubProtocol = "v4.channel.k8s.io"
	// 通道号（v4.channel.k8s.io）。
	fileChanStdin     = 0
	fileChanStdout    = 1
	fileChanStderr    = 2
	fileChanError     = 3
	fileChanStdinDone = 255

	// fileTransferStatTimeout 对齐上游 STAT_TIMEOUT_MILLIS = 15000。
	fileTransferStatTimeout = 15 * time.Second
	// fileTransferIdleTimeout 对齐上游 IDLE_TIMEOUT_MILLIS = 300000。
	fileTransferIdleTimeout = 300 * time.Second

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

// k8sFileExecSession 是后端直连 apiserver 的 exec 会话。
type k8sFileExecSession struct {
	ws     *websocket.Conn
	stdout io.Writer
	stderr bytes.Buffer
	done   chan struct{}

	mu     sync.Mutex
	err    error
	closed bool
}

// openK8sFileExec 打开一个 exec 会话（stdout 写入 out；withStdin 时允许写 stdin）。
func (s *Services) openK8sFileExec(clusterID, namespace, pod, container string, command []string, out io.Writer, withStdin bool) (*k8sFileExecSession, error) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&row).Error; err != nil {
		return nil, &fileTransferError{status: http.StatusNotFound, message: "cluster not found"}
	}
	cl, err := cluster.BuildClient(&row)
	if err != nil {
		return nil, &fileTransferError{status: http.StatusInternalServerError, message: err.Error()}
	}

	kq := url.Values{}
	for _, cmd := range command {
		kq.Add("command", cmd)
	}
	kq.Set("stdin", strconv.FormatBool(withStdin))
	kq.Set("stdout", "true")
	kq.Set("stderr", "true")
	kq.Set("tty", "false")
	if container != "" {
		kq.Set("container", container)
	}

	kubeHost := strings.Replace(strings.Replace(cl.Host, "https://", "wss://", 1), "http://", "ws://", 1)
	kubeURL := kubeHost + "/api/v1/namespaces/" + namespace + "/pods/" + pod + "/exec?" + kq.Encode()

	hdr := http.Header{}
	if cl.BearerToken != "" {
		hdr.Set("Authorization", "Bearer "+cl.BearerToken)
	}
	dialer := websocket.Dialer{
		TLSClientConfig:  cl.TLSConfig,
		HandshakeTimeout: 15 * time.Second,
		Subprotocols:     []string{fileTransferSubProtocol},
	}
	kws, resp, err := dialer.Dial(kubeURL, hdr)
	if err != nil {
		msg := err.Error()
		if resp != nil {
			msg = strings.TrimSpace(respStatusSummary(resp))
			if msg == "" {
				msg = err.Error()
			}
		}
		return nil, &fileTransferError{status: http.StatusBadGateway, message: msg}
	}

	sess := &k8sFileExecSession{ws: kws, stdout: out, done: make(chan struct{})}
	go sess.pump()
	return sess, nil
}

// pump 读 apiserver 帧：stdout 透传、stderr 收集、error 通道记错误。
func (s *k8sFileExecSession) pump() {
	defer close(s.done)
	for {
		_, data, err := s.ws.ReadMessage()
		if err != nil {
			if !s.isClosed() {
				s.setErr(err)
			}
			return
		}
		if len(data) == 0 {
			continue
		}
		switch data[0] {
		case fileChanStdout:
			if s.stdout != nil {
				_, _ = s.stdout.Write(data[1:])
			}
		case fileChanStderr:
			s.stderr.Write(data[1:])
		case fileChanError:
			var st k8sStatus
			msg := string(data[1:])
			if err := json.Unmarshal(data[1:], &st); err == nil && st.Message != "" {
				msg = st.Message
			}
			s.setErr(&fileTransferError{status: http.StatusBadGateway, message: msg})
			return
		default:
			// resize 等通道在文件传输里没有意义，忽略。
		}
	}
}

// writeStdin 往 stdin 通道写数据。
func (s *k8sFileExecSession) writeStdin(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	return s.ws.WriteMessage(websocket.BinaryMessage, append([]byte{fileChanStdin}, p...))
}

// closeStdin 发 v4 协议的 stdin 关闭帧（255）。
func (s *k8sFileExecSession) closeStdin() error {
	return s.ws.WriteMessage(websocket.BinaryMessage, []byte{fileChanStdinDone})
}

// wait 等待会话结束（带超时）。
func (s *k8sFileExecSession) wait(timeout time.Duration) error {
	select {
	case <-s.done:
		return s.getErr()
	case <-time.After(timeout):
		_ = s.ws.Close()
		return &fileTransferError{status: http.StatusGatewayTimeout, message: "等待容器进程退出超时"}
	}
}

// close 关掉会话。
func (s *k8sFileExecSession) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	_ = s.ws.Close()
}

func (s *k8sFileExecSession) setErr(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *k8sFileExecSession) getErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *k8sFileExecSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// fileTransferError 是带 HTTP 状态码的传输错误（对齐上游 KuboardException）。
type fileTransferError struct {
	status  int
	message string
}

func (e *fileTransferError) Error() string { return e.message }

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
	if err := s.DB.Create(entry).Error; err != nil {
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
	sess, err := s.openK8sFileExec(clusterID, r.Namespace, r.Pod, r.Container,
		[]string{"dd", "if=" + target, "status=noxfer"}, pw, false)
	if err != nil {
		_ = pw.CloseWithError(err)
		s.writeFileTransferError(c, err)
		return
	}
	go func() {
		waitErr := sess.wait(fileTransferIdleTimeout)
		sess.close()
		if waitErr != nil {
			_ = pw.CloseWithError(waitErr)
			return
		}
		_ = pw.Close()
	}()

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
	sess, err := s.openK8sFileExec(clusterID, namespace, pod, container,
		[]string{"ls", "-ldQ", "--color=never", path}, &stdout, false)
	if err != nil {
		return 0, err
	}
	defer sess.close()

	waitErr := sess.wait(fileTransferStatTimeout)
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		msg := strings.TrimSpace(sess.stderr.String())
		if msg == "" {
			if waitErr != nil {
				msg = waitErr.Error()
			}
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

	written, err := s.fileTransferWrite(clusterID, r.Namespace, r.Pod, r.Container, temporary, target, r.Offset, c.Request.BodyStream())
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

// fileTransferWrite 把请求体写进容器（先临时文件，再改名）。
func (s *Services) fileTransferWrite(clusterID, namespace, pod, container, temporary, target string, offset int64, body io.Reader) (int64, error) {
	command := []string{"dd", "of=" + temporary, "status=none", "bs=1024"}
	if offset > 0 {
		command = append(command, "seek="+strconv.FormatInt(offset/1024, 10), "conv=notrunc")
	}
	sess, err := s.openK8sFileExec(clusterID, namespace, pod, container, command, io.Discard, true)
	if err != nil {
		return 0, err
	}
	defer sess.close()

	writeErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 32*1024)
		var total int64
		for {
			n, rerr := body.Read(buf)
			if n > 0 {
				if werr := sess.writeStdin(buf[:n]); werr != nil {
					writeErr <- werr
					return
				}
				total += int64(n)
			}
			if rerr != nil {
				if rerr == io.EOF {
					break
				}
				writeErr <- rerr
				return
			}
		}
		_ = sess.closeStdin()
		writeErr <- nil
		_ = total
	}()

	waitErr := sess.wait(fileTransferIdleTimeout)
	if err := <-writeErr; err != nil {
		return 0, &fileTransferError{status: http.StatusBadGateway, message: "写入容器文件失败: " + err.Error()}
	}
	if waitErr != nil {
		return 0, waitErr
	}

	// 改名：mv -f <tmp> <target>
	if temporary != target {
		if err := s.fileTransferRun(clusterID, namespace, pod, container, []string{"mv", "-f", temporary, target}); err != nil {
			return 0, err
		}
	}
	return 0, nil
}

// fileTransferRun 跑一条不产出数据的命令（用于 mv / rm）。
func (s *Services) fileTransferRun(clusterID, namespace, pod, container string, command []string) error {
	var stdout bytes.Buffer
	sess, err := s.openK8sFileExec(clusterID, namespace, pod, container, command, &stdout, false)
	if err != nil {
		return err
	}
	defer sess.close()
	if err := sess.wait(fileTransferStatTimeout); err != nil {
		return err
	}
	return nil
}

// fileTransferProbeExec 探测容器内有没有 dd（对齐上游 assertUploadAvailable）。
func (s *Services) fileTransferProbeExec(clusterID, namespace, pod, container string) error {
	var stdout bytes.Buffer
	sess, err := s.openK8sFileExec(clusterID, namespace, pod, container,
		[]string{"dd", "if=/dev/null", "of=/dev/null", "count=0", "status=none"}, &stdout, false)
	if err != nil {
		return err
	}
	defer sess.close()
	if err := sess.wait(fileTransferStatTimeout); err != nil {
		return &fileTransferError{status: http.StatusGatewayTimeout, message: "检查容器内 dd 命令超时"}
	}
	if msg := strings.TrimSpace(sess.stderr.String()); msg != "" && strings.Contains(msg, "not found") {
		return &fileTransferError{status: http.StatusBadRequest, message: "容器内没有 dd 命令，无法上传"}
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
