package service

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/logx"
)

// 容器文件传输自检（container-transfer-probe）。
//
// 逐条移植上游 `ContainerTransferProbeService.java`（kuboard v4.3.7.1）：
//
//	· 结论码集合、字段名、max attempts=5、尺寸 clamp(16KiB..8MiB，默认 256KiB) 全部一致；
//	· 「一次写完 ⇒ OK」「多次续传写完 ⇒ STREAM_UNSTABLE」「写不完 ⇒ STREAM_UNSTABLE(部分)」
//	  三条收尾分支与文案逐字一致；
//	· firstAttemptBytes 在「首次尝试就没失败」时保持 -1（上游也是 -1，前端原样显示）。
//
// ⚠️ 一处**有意偏离**：上游的上传靠 dd，所以它的预检查的是 dd；复刻的上传通道靠 cat
// （stdin 写入用 cat，续传拼偏移才用 dd，见 k8s_file_transfer.go 的实测注释）。因此：
//
//	· 「能否上传」由我们真正需要的工具决定 —— 复用 fileTransferProbeExec（检查 cat）；
//	· `ddAvailable` 字段按「容器内是否真有 dd」**如实上报**（单独探一次），
//	  避免 UI 一边显示「有 dd」一边报「缺 dd」。
//
// 缺 dd 时只能在 offset=0 上传，续传会失败并归类为 DD_MISSING —— 由 classify 兜住。
const (
	ctProbeMaxAttempts = 5
	ctProbeDefaultSize = 262144
	ctProbeMinSize     = 16384
	ctProbeMaxSize     = 8388608
	ctProbeFilePrefix  = ".kuboard-transfer-probe-"
	ctProbeResumeUnit  = 1024
)

// 结论码（前端按此换标签 / 文案 / 提示）。
const (
	ctVerdictOK             = "OK"
	ctVerdictStreamUnstable = "STREAM_UNSTABLE"
	ctVerdictDDMissing      = "DD_MISSING"
	ctVerdictNotWritable    = "NOT_WRITABLE"
	ctVerdictDiskFull       = "DISK_FULL"
	ctVerdictTargetNotFound = "TARGET_NOT_FOUND"
	ctVerdictUnknown        = "UNKNOWN"
)

// 失败原因码（对齐上游 K8sUploadFailureReason）。
const (
	ctReasonNone                  = "none"
	ctReasonDDMissing             = "DD_MISSING"
	ctReasonNotWritable           = "NOT_WRITABLE"
	ctReasonDiskFull              = "DISK_FULL"
	ctReasonExecStreamClosedEarly = "EXEC_STREAM_CLOSED_EARLY"
	ctReasonTimeout               = "TIMEOUT"
	ctReasonClientAborted         = "CLIENT_ABORTED"
	ctReasonUnknown               = "UNKNOWN"
	ctReasonTargetNotFound        = "TARGET_NOT_FOUND"
)

// ctProbeReport 是自检结论（字段名与顺序对齐上游 ProbeReport.toMap）。
type ctProbeReport struct {
	Verdict           string
	DDAvailable       bool
	BytesRequested    int64
	BytesWritten      int64
	Attempts          int
	FirstAttemptBytes int64
	ElapsedMs         int64
	Reason            string
	Detail            string
}

// ctClampSize 对齐上游 clampSize：默认 256KiB，夹在 16KiB..8MiB。
func ctClampSize(sizeBytes *int64) int64 {
	size := int64(ctProbeDefaultSize)
	if sizeBytes != nil {
		size = *sizeBytes
	}
	if size < ctProbeMinSize {
		return ctProbeMinSize
	}
	if size > ctProbeMaxSize {
		return ctProbeMaxSize
	}
	return size
}

// ctClassifyText 逐条移植上游 K8sUploadFailureReason.classifyText。
//
// 只加了一条复刻特有的标记：fileWriteMissingToolMark（容器内缺 cat）。
func ctClassifyText(message string) string {
	text := strings.ToLower(message)
	if text == "" {
		return ctReasonUnknown
	}
	switch {
	case strings.Contains(text, fileWriteMissingToolMark),
		// fileTransferProbeExec 把「缺 cat」包成了中文文案，这里按同一结论归类
		strings.Contains(text, "没有 cat"),
		strings.Contains(text, "executable file not found"),
		strings.Contains(text, "no such file or directory: dd"),
		strings.Contains(text, "\"dd\":"):
		return ctReasonDDMissing
	case strings.Contains(text, "no space left"), strings.Contains(text, "disk quota exceeded"):
		return ctReasonDiskFull
	case strings.Contains(text, "permission denied"),
		strings.Contains(text, "read-only file system"),
		strings.Contains(text, "operation not permitted"),
		strings.Contains(text, "is a directory"):
		return ctReasonNotWritable
	case strings.Contains(text, "broken pipe"),
		strings.Contains(text, "connection reset"),
		strings.Contains(text, "premature eof"),
		strings.Contains(text, "unexpected eof"),
		strings.Contains(text, "exec 连接异常"),
		strings.Contains(text, "socket closed"),
		strings.Contains(text, "connection closed"),
		strings.Contains(text, "goaway"):
		return ctReasonExecStreamClosedEarly
	default:
		return ctReasonUnknown
	}
}

// ctReasonResumable 对齐上游 isResumable()：只有 EXEC_STREAM_CLOSED_EARLY 可续传。
func ctReasonResumable(reason string) bool {
	return reason == ctReasonExecStreamClosedEarly
}

// ctIsTargetNotFound 判定「目标不存在」（上游：HTTP 404 或消息含 HTTP 404）。
//
// 复刻走 client-go 的 WebSocket exec，目标不存在时不一定带状态码，因此额外认
// “not found” 文案（pods/containers 不存在时的措辞）。
// ctErrorChainDetail 取错误链里最深的一句（最接近真实原因），链为空时用顶层文案。
//
// 预检等环节会把底层错误折叠成一句通用文案（如「检查容器内 cat 命令超时」），
// 结论里的 detail 要的是真实原因（如 pods "x" not found），不是那层折叠。
func ctErrorChainDetail(err error) string {
	if err == nil {
		return ""
	}
	detail := err.Error()
	for cur := errors.Unwrap(err); cur != nil; cur = errors.Unwrap(cur) {
		if msg := strings.TrimSpace(cur.Error()); msg != "" {
			detail = msg
		}
	}
	return detail
}

func ctIsTargetNotFound(err error) bool {
	if err == nil {
		return false
	}
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		var fe *fileTransferError
		if errors.As(cur, &fe) && fe.status == http.StatusNotFound {
			return true
		}
		msg := strings.ToLower(cur.Error())
		// 「命令找不到」不是「目标不存在」：缺 cat / dd 是镜像问题（DD_MISSING），
		// 不能因为字面含 not found 就报成 TARGET_NOT_FOUND。
		if strings.Contains(msg, "executable file not found") ||
			strings.Contains(msg, "command not found") ||
			strings.Contains(msg, "no such file or directory") {
			continue
		}
		if strings.Contains(msg, "http 404") || strings.Contains(msg, "notfound") {
			return true
		}
		// 裸 "not found" 只在**说的是 pod / container** 时才算目标不存在。
		if strings.Contains(msg, "not found") &&
			(strings.Contains(msg, "pod") || strings.Contains(msg, "container")) {
			return true
		}
	}
	return false
}

// ctVerdictOfReason 把不可续传的原因映射成结论码（对齐上游 switch）。
func ctVerdictOfReason(reason string) string {
	switch reason {
	case ctReasonNotWritable:
		return ctVerdictNotWritable
	case ctReasonDiskFull:
		return ctVerdictDiskFull
	case ctReasonDDMissing:
		return ctVerdictDDMissing
	default:
		return ctVerdictUnknown
	}
}

// ctStatQuiet 取文件字节数；取不到返回 -1（对齐上游 statSize 的 -1 语义）。
func (s *Services) ctStatQuiet(clusterID, namespace, pod, container, path string) int64 {
	if strings.TrimSpace(path) == "" {
		return -1
	}
	size, err := s.fileTransferStat(clusterID, namespace, pod, container, path)
	if err != nil {
		return -1
	}
	return size
}

// ctCleanup 删除探测文件（失败只记日志，对齐上游 cleanup）。
func (s *Services) ctCleanup(clusterID, namespace, pod, container, path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if err := s.fileTransferRun(clusterID, namespace, pod, container, []string{"rm", "-f", path}); err != nil {
		logx.Debug("删除探测文件失败（忽略）", "path", path, "err", err)
	}
}

// ctProbeDDAvailable 探「容器内是否有 dd」——只用于展示，不参与结论判定。
func (s *Services) ctProbeDDAvailable(clusterID, namespace, pod, container string) bool {
	var stdout bytes.Buffer
	_, err := s.fileTransferExec(clusterID, namespace, pod, container,
		[]string{"sh", "-c", "command -v dd >/dev/null 2>&1"},
		nil, &stdout, fileTransferStatTimeout)
	return err == nil
}

// ctProbePath 生成探测文件路径（`<dir>/.kuboard-transfer-probe-<uid>`）。
func ctProbePath(dir string) (string, string) {
	base := strings.TrimSpace(dir)
	if base == "" {
		base = "/tmp"
	}
	name := ctProbeFilePrefix + authNextUid()
	raw := base + "/" + name
	if strings.HasSuffix(base, "/") {
		raw = base + name
	}
	if path, _, err := fileTransferTarget(raw); err == nil {
		return path, base
	}
	return raw, base
}

// containerTransferProbe 执行一次自检，返回结论（不写响应）。
func (s *Services) containerTransferProbe(clusterID, namespace, pod, container, dir string, sizeBytes *int64) ctProbeReport {
	path, baseDir := ctProbePath(dir)
	_ = baseDir
	requested := ctClampSize(sizeBytes)
	startedAt := time.Now()
	elapsed := func() int64 { return time.Since(startedAt).Milliseconds() }

	// ① 预检：能否在目标容器里执行（缺工具 / 目标不存在都在这一步暴露）
	if err := s.fileTransferProbeExec(clusterID, namespace, pod, container); err != nil {
		ddAvailable := false
		if ctIsTargetNotFound(err) {
			return ctProbeReport{
				Verdict: ctVerdictTargetNotFound, DDAvailable: ddAvailable,
				BytesRequested: requested, BytesWritten: 0, Attempts: 0,
				FirstAttemptBytes: 0, ElapsedMs: elapsed(),
				Reason: ctReasonTargetNotFound, Detail: ctErrorChainDetail(err),
			}
		}
		reason := ctClassifyText(err.Error())
		verdict := ctVerdictUnknown
		if reason == ctReasonDDMissing {
			verdict = ctVerdictDDMissing
		}
		return ctProbeReport{
			Verdict: verdict, DDAvailable: ddAvailable,
			BytesRequested: requested, BytesWritten: 0, Attempts: 0,
			FirstAttemptBytes: 0, ElapsedMs: elapsed(),
			Reason: reason, Detail: err.Error(),
		}
	}

	ddAvailable := s.ctProbeDDAvailable(clusterID, namespace, pod, container)

	var (
		offset            int64
		attempts          int
		firstAttemptBytes = int64(-1)
		lastReason        = ctReasonNone
		lastDetail        string
	)

	// ② 分段写入：每次会话写剩下的字节，失败就按 1KiB 对齐续写（对齐上游 while 循环）
	for offset < requested && attempts < ctProbeMaxAttempts {
		attempts++
		payload := make([]byte, requested-offset)
		_, err := s.fileTransferWriteOnce(clusterID, namespace, pod, container,
			path, offset, requested-offset, bytes.NewReader(payload))
		if err != nil {
			if ctIsTargetNotFound(err) {
				s.ctCleanup(clusterID, namespace, pod, container, path)
				return ctProbeReport{
					Verdict: ctVerdictTargetNotFound, DDAvailable: true,
					BytesRequested: requested, BytesWritten: 0, Attempts: attempts,
					FirstAttemptBytes: 0, ElapsedMs: elapsed(),
					Reason: ctReasonTargetNotFound, Detail: err.Error(),
				}
			}
			reason := ctClassifyText(err.Error())
			lastReason, lastDetail = reason, err.Error()
			written := s.ctStatQuiet(clusterID, namespace, pod, container, path)
			if firstAttemptBytes < 0 {
				if written < 0 {
					written = 0
				}
				firstAttemptBytes = written
			}
			if !ctReasonResumable(reason) {
				s.ctCleanup(clusterID, namespace, pod, container, path)
				return ctProbeReport{
					Verdict: ctVerdictOfReason(reason), DDAvailable: ddAvailable,
					BytesRequested: requested, BytesWritten: maxInt64(0, written), Attempts: attempts,
					FirstAttemptBytes: firstAttemptBytes, ElapsedMs: elapsed(),
					Reason: lastReason, Detail: lastDetail,
				}
			}
			if next := ctResumeFrom(written); next > offset {
				offset = next
			} else {
				break
			}
			continue
		}

		// 写入会话本身没报错：以落盘字节数为准（上游 doUpload 也是写完再核）
		written := s.ctStatQuiet(clusterID, namespace, pod, container, path)
		if written >= requested {
			// 写完了：offset 在循环外不再被读（③ 收尾对账会重新 stat），
			// 故不回写 offset —— 回写属于无效赋值（ineffassign）。
			break
		}
		lastReason = ctReasonExecStreamClosedEarly
		// 注：单次会话只写入部分字节的明细不再另存 lastDetail —— ③ 收尾对账的
		// Detail 已用 firstAttemptBytes / written 表述同一事实，存下来属无效赋值。
		if firstAttemptBytes < 0 {
			firstAttemptBytes = maxInt64(0, written)
		}
		if next := ctResumeFrom(written); next > offset {
			offset = next
		} else {
			break
		}
	}

	// ③ 收尾对账
	written := s.ctStatQuiet(clusterID, namespace, pod, container, path)
	s.ctCleanup(clusterID, namespace, pod, container, path)

	if written >= requested {
		if attempts <= 1 {
			return ctProbeReport{
				Verdict: ctVerdictOK, DDAvailable: ddAvailable,
				BytesRequested: requested, BytesWritten: written, Attempts: attempts,
				FirstAttemptBytes: firstAttemptBytes, ElapsedMs: elapsed(),
				Reason: ctReasonNone, Detail: "一次 exec 会话即写完探测文件",
			}
		}
		return ctProbeReport{
			Verdict: ctVerdictStreamUnstable, DDAvailable: ddAvailable,
			BytesRequested: requested, BytesWritten: written, Attempts: attempts,
			FirstAttemptBytes: firstAttemptBytes, ElapsedMs: elapsed(),
			Reason: lastReason,
			Detail: fmt.Sprintf("单次 exec 会话只能写入约 %d 字节，靠 %d 次续传完成；上传可成功但会很慢",
				maxInt64(0, firstAttemptBytes), attempts),
		}
	}
	return ctProbeReport{
		Verdict: ctVerdictStreamUnstable, DDAvailable: ddAvailable,
		BytesRequested: requested, BytesWritten: maxInt64(0, written), Attempts: attempts,
		FirstAttemptBytes: firstAttemptBytes, ElapsedMs: elapsed(),
		Reason: lastReason,
		Detail: fmt.Sprintf("探测文件只写入了 %d / %d 字节（%d 次尝试），集群 exec 通道无法完成本次传输",
			maxInt64(0, written), requested, attempts),
	}
}

// ctResumeFrom 续传偏移（对齐上游 resumeFromOf：按 1KiB 向下对齐，负值保持 -1）。
func ctResumeFrom(written int64) int64 {
	if written < 0 {
		return -1
	}
	return written / ctProbeResumeUnit * ctProbeResumeUnit
}

// ctProbeMessage 逐条移植上游 probeMessage（前端把这段显示在结论标签右侧）。
func ctProbeMessage(r ctProbeReport) string {
	switch r.Verdict {
	case ctVerdictOK:
		return fmt.Sprintf("容器可正常接收文件（一次 exec 会话写入 %d 字节）", r.BytesWritten)
	case ctVerdictDDMissing:
		return "容器镜像内没有 dd，无法通过文件浏览器上传；请更换镜像或使用 kubectl cp"
	case ctVerdictNotWritable:
		return "目标目录不可写：" + r.Detail
	case ctVerdictDiskFull:
		return "容器内磁盘空间不足：" + r.Detail
	case ctVerdictTargetNotFound:
		return "找不到该容器组或容器（请确认集群 / 命名空间 / Pod / 容器名称）：" + r.Detail
	case ctVerdictStreamUnstable:
		return fmt.Sprintf("集群 exec 通道不稳定：首次尝试仅写入 %d 字节（请求 %d），%d 次尝试后写入 %d 字节。上传会变慢或失败，建议检查集群 kubelet / containerd",
			r.FirstAttemptBytes, r.BytesRequested, r.Attempts, r.BytesWritten)
	default:
		return "自检未完成：" + r.Detail
	}
}

// ctParseSizeParam 解析 sizeBytes（对齐上游 longParamOrNull：非整数 ⇒ 400）。
func ctParseSizeParam(params map[string]any) (*int64, error) {
	raw, ok := params["sizeBytes"]
	if !ok || raw == nil {
		return nil, nil
	}
	text := strings.TrimSpace(fmt.Sprint(raw))
	if text == "" || text == "<nil>" {
		return nil, nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return nil, errors.New("参数 sizeBytes 必须是整数")
	}
	return &value, nil
}

// ctParamString 取字符串参数（缺省返回空串）。
func ctParamString(params map[string]any, key string) string {
	raw, ok := params[key]
	if !ok || raw == nil {
		return ""
	}
	text := fmt.Sprint(raw)
	if text == "<nil>" {
		return ""
	}
	return strings.TrimSpace(text)
}
