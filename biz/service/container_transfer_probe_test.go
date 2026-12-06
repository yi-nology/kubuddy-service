package service

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// 金标准来自 2026-12-04 对 43 环境原版实例（30895）的真实调用记录：
//   POST /api/health.kuboard.cn/v4/diagnostics/actions
//   {action:"container-transfer-probe", clusterId, namespace, pod, dir:"/tmp", sizeBytes:65536}
//   → {"success":true,"message":"容器可正常接收文件（一次 exec 会话写入 65536 字节）",
//      "data":{"verdict":"OK","ddAvailable":true,"bytesRequested":65536,"bytesWritten":65536,
//              "attempts":1,"firstAttemptBytes":-1,"elapsedMs":358,"reason":"none",
//              "detail":"一次 exec 会话即写完探测文件"}}
// 另外两条：不存在的 Pod ⇒ verdict TARGET_NOT_FOUND / success **true** / attempts 0；
// /proc/1 ⇒ verdict UNKNOWN / success false；sizeBytes 缺省 ⇒ bytesRequested 262144。

func TestCTClampSize(t *testing.T) {
	i := func(v int64) *int64 { return &v }
	cases := []struct {
		in   *int64
		want int64
	}{
		{nil, 262144},
		{i(1), 16384},
		{i(16384), 16384},
		{i(65536), 65536},
		{i(262144), 262144},
		{i(8388608), 8388608},
		{i(99999999), 8388608},
		{i(-5), 16384},
	}
	for _, c := range cases {
		if got := ctClampSize(c.in); got != c.want {
			t.Fatalf("ctClampSize(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestCTClassifyText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ctReasonUnknown},
		{"cat: can't create '/tmp/x': Permission denied", ctReasonNotWritable},
		{"dd: failed to open '/x': Read-only file system", ctReasonNotWritable},
		{"Operation not permitted", ctReasonNotWritable},
		{"target is a directory", ctReasonNotWritable},
		{"dd: writing: No space left on device", ctReasonDiskFull},
		{"disk quota exceeded", ctReasonDiskFull},
		{"exec: \"dd\": executable file not found in $PATH", ctReasonDDMissing},
		{"容器内没有 cat 命令，无法上传", ctReasonDDMissing},
		{"write |1: broken pipe", ctReasonExecStreamClosedEarly},
		{"connection reset by peer", ctReasonExecStreamClosedEarly},
		{"unexpected EOF", ctReasonExecStreamClosedEarly},
		{"socket closed", ctReasonExecStreamClosedEarly},
		{"command terminated with exit code 1", ctReasonUnknown},
	}
	for _, c := range cases {
		if got := ctClassifyText(c.in); got != c.want {
			t.Fatalf("ctClassifyText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCTReasonResumable(t *testing.T) {
	// 上游 isResumable() 只认 EXEC_STREAM_CLOSED_EARLY —— 其余一律不可续传。
	if !ctReasonResumable(ctReasonExecStreamClosedEarly) {
		t.Fatal("EXEC_STREAM_CLOSED_EARLY 必须可续传")
	}
	for _, r := range []string{ctReasonDDMissing, ctReasonNotWritable, ctReasonDiskFull,
		ctReasonTimeout, ctReasonClientAborted, ctReasonUnknown, ctReasonNone, ctReasonTargetNotFound} {
		if ctReasonResumable(r) {
			t.Fatalf("%s 不应可续传", r)
		}
	}
}

func TestCTVerdictOfReason(t *testing.T) {
	cases := map[string]string{
		ctReasonNotWritable:           ctVerdictNotWritable,
		ctReasonDiskFull:              ctVerdictDiskFull,
		ctReasonDDMissing:             ctVerdictDDMissing,
		ctReasonUnknown:               ctVerdictUnknown,
		ctReasonExecStreamClosedEarly: ctVerdictUnknown, // 可续传原因不作为终态结论
	}
	for reason, want := range cases {
		if got := ctVerdictOfReason(reason); got != want {
			t.Fatalf("ctVerdictOfReason(%s) = %s, want %s", reason, got, want)
		}
	}
}

func TestCTResumeFrom(t *testing.T) {
	cases := map[int64]int64{-1: -1, 0: 0, 1023: 0, 1024: 1024, 1500: 1024, 65535: 64512}
	for in, want := range cases {
		if got := ctResumeFrom(in); got != want {
			t.Fatalf("ctResumeFrom(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestCTIsTargetNotFound(t *testing.T) {
	if !ctIsTargetNotFound(&fileTransferError{status: http.StatusNotFound, message: "x"}) {
		t.Fatal("404 状态应判为目标不存在")
	}
	if !ctIsTargetNotFound(errors.New("K8s API server responded with HTTP 404 on exec: null")) {
		t.Fatal("HTTP 404 文案应判为目标不存在")
	}
	if !ctIsTargetNotFound(errors.New(`pods "no-such-pod" not found`)) {
		t.Fatal("pods not found 应判为目标不存在")
	}
	if ctIsTargetNotFound(errors.New("cat: can't create '/proc/1/x': No such file or directory")) {
		t.Fatal("普通的 No such file or directory 不应判为目标不存在")
	}

	// 真机回归（2026-12-04，43 复刻实例）：预检把 404 折叠成
	// 「检查容器内 cat 命令超时」，必须能沿 cause 链认回目标不存在——
	// 否则不存在的 Pod 会报 success:false / verdict=UNKNOWN，与上游
	// 的 success:true / TARGET_NOT_FOUND 相反。
	cause := errors.New(`unable to upgrade streaming request: pods "no-such-pod-xyz" not found`)
	wrapped := &fileTransferError{
		status:  http.StatusGatewayTimeout,
		message: "检查容器内 cat 命令超时",
		cause:   cause,
	}
	if !ctIsTargetNotFound(wrapped) {
		t.Fatal("预检折叠后的 404 原因应沿 cause 链判为目标不存在")
	}
	plainTimeout := &fileTransferError{status: http.StatusGatewayTimeout, message: "检查容器内 cat 命令超时"}
	if ctIsTargetNotFound(plainTimeout) {
		t.Fatal("没有 cause 的真超时不应判为目标不存在")
	}

	// 收紧：缺可执行文件的文案不许被当成目标不存在（否则镜像缺 cat / dd 会误报）。
	for _, txt := range []string{
		`exec: "cat": executable file not found in $PATH`,
		`sh: dd: not found`,
		`sh: cat: command not found`,
		`cat: can't create '/proc/1/x': No such file or directory`,
	} {
		if ctIsTargetNotFound(&fileTransferError{status: http.StatusBadGateway, message: txt, cause: errors.New(txt)}) {
			t.Fatalf("缺命令/普通写失败不应判为目标不存在: %q", txt)
		}
	}
	// 容器不存在仍然必须认出来。
	for _, txt := range []string{
		`container "nope" not found in pod "p"`,
		`pods "no-such-pod" not found`,
		"K8s API server responded with HTTP 404 on exec: null",
	} {
		if !ctIsTargetNotFound(errors.New(txt)) {
			t.Fatalf("目标不存在文案应被识别: %q", txt)
		}
	}

	// detail 要取链里最深的一句（真实原因），不是被折叠的通用文案。
	if got, want := ctErrorChainDetail(wrapped), cause.Error(); got != want {
		t.Fatalf("ctErrorChainDetail 取到折叠文案\n got=%q\nwant=%q", got, want)
	}
	if got, want := ctErrorChainDetail(plainTimeout), "检查容器内 cat 命令超时"; got != want {
		t.Fatalf("无 cause 时应回落到顶层文案\n got=%q\nwant=%q", got, want)
	}
}

func TestCTProbeMessageGolden(t *testing.T) {
	ok := ctProbeReport{Verdict: ctVerdictOK, BytesWritten: 65536}
	if got, want := ctProbeMessage(ok), "容器可正常接收文件（一次 exec 会话写入 65536 字节）"; got != want {
		t.Fatalf("OK 文案不符\n got=%q\nwant=%q", got, want)
	}
	dd := ctProbeReport{Verdict: ctVerdictDDMissing}
	if got, want := ctProbeMessage(dd), "容器镜像内没有 dd，无法通过文件浏览器上传；请更换镜像或使用 kubectl cp"; got != want {
		t.Fatalf("DD_MISSING 文案不符\n got=%q\nwant=%q", got, want)
	}
	nw := ctProbeReport{Verdict: ctVerdictNotWritable, Detail: "permission denied"}
	if got := ctProbeMessage(nw); got != "目标目录不可写：permission denied" {
		t.Fatalf("NOT_WRITABLE 文案不符: %q", got)
	}
	df := ctProbeReport{Verdict: ctVerdictDiskFull, Detail: "no space left"}
	if got := ctProbeMessage(df); got != "容器内磁盘空间不足：no space left" {
		t.Fatalf("DISK_FULL 文案不符: %q", got)
	}
	nf := ctProbeReport{Verdict: ctVerdictTargetNotFound, Detail: "HTTP 404"}
	if got := ctProbeMessage(nf); got != "找不到该容器组或容器（请确认集群 / 命名空间 / Pod / 容器名称）：HTTP 404" {
		t.Fatalf("TARGET_NOT_FOUND 文案不符: %q", got)
	}
	un := ctProbeReport{Verdict: ctVerdictStreamUnstable, FirstAttemptBytes: 4096, BytesRequested: 65536, Attempts: 3, BytesWritten: 65536}
	want := "集群 exec 通道不稳定：首次尝试仅写入 4096 字节（请求 65536），3 次尝试后写入 65536 字节。上传会变慢或失败，建议检查集群 kubelet / containerd"
	if got := ctProbeMessage(un); got != want {
		t.Fatalf("STREAM_UNSTABLE 文案不符\n got=%q\nwant=%q", got, want)
	}
	unk := ctProbeReport{Verdict: ctVerdictUnknown, Detail: "boom"}
	if got := ctProbeMessage(unk); got != "自检未完成：boom" {
		t.Fatalf("UNKNOWN 文案不符: %q", got)
	}
}

func TestCTParseSizeParam(t *testing.T) {
	if v, err := ctParseSizeParam(map[string]any{}); err != nil || v != nil {
		t.Fatalf("缺省应为 nil,nil，实际 %v,%v", v, err)
	}
	if v, err := ctParseSizeParam(map[string]any{"sizeBytes": nil}); err != nil || v != nil {
		t.Fatalf("null 应为 nil,nil，实际 %v,%v", v, err)
	}
	if v, err := ctParseSizeParam(map[string]any{"sizeBytes": float64(65536)}); err != nil || v == nil || *v != 65536 {
		t.Fatalf("65536 解析失败: %v,%v", v, err)
	}
	if _, err := ctParseSizeParam(map[string]any{"sizeBytes": "abc"}); err == nil {
		t.Fatal("非整数应报错")
	} else if !strings.Contains(err.Error(), "sizeBytes") {
		t.Fatalf("错误信息应点名参数: %v", err)
	}
}
