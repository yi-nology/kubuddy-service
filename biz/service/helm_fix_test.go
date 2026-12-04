package service

// 本文件钉住 Helm 面 6 项修复的具体行为（对应审计 ISSUE 清单）：
//
//  1. cancel 真正中止在飞操作（会话 ctx 取消）+ CANCELED 终态事件不被丢弃；
//  2. chartUploadId 可解析（400/404/403 归属校验）且操作终态后删临时文件；
//  3. 异步操作走 2/8/100 worker 池（拒绝语义）+ 每操作硬超时；
//  4. SSE 四类事件：HEARTBEAT / RESOURCE_STATUS / LOG / 终态资源快照；
//  5. helm 操作级审计（appName=helm、verb 映射）；
//  6. dry-run 按目标集群 gitVersion 设 --kube-version（含回退判定）。
//
// 断言口径：具体行为（状态码、事件字段、文件存在性、审计字段），不是「没报错」。

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/helm"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---------- 公共脚手架 ----------

// helmFixDBSeq 给每个用例一份独立的内存库。
var helmFixDBSeq atomic.Int64

// newHelmFixServices 起一套内存库上的 Services（建 helm 相关表）。
func newHelmFixServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:helmfix_%d?mode=memory&cache=shared", helmFixDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableCluster{}, &db.TableHelmChartRepo{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Cfg: &config.Config{}}
}

// newHelmFixCtx 造一个可直接喂给 handler 的 Hertz 请求上下文。
func newHelmFixCtx(method, uri string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.SetRequestURI(uri)
	return c
}

// helmFixAuditSink 把审计写入替换成内存收集，返回收集器与还原函数。
func helmFixAuditSink(t *testing.T) (*[]*db.TableAuditEvent, func()) {
	t.Helper()
	got := make([]*db.TableAuditEvent, 0, 8)
	prev := helmAuditInsertHook
	helmAuditInsertHook = func(_ *Services, e *db.TableAuditEvent) {
		got = append(got, e)
	}
	return &got, func() { helmAuditInsertHook = prev }
}

// helmFixWaitUntil 轮询等待条件成立。
func helmFixWaitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

// helmFixBuildChartTgz 打一个最小合法 chart 的 .tgz，返回绝对路径。
func helmFixBuildChartTgz(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "demo-0.1.0.tgz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建 tgz 失败: %v", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"demo/Chart.yaml":        "apiVersion: v2\nname: demo\nversion: 0.1.0\n",
		"demo/templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cfg\ndata:\n  k: v\n",
	}
	for name, body := range files {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("写 tgz 头失败: %v", err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatalf("写 tgz 内容失败: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("关闭 tar 失败: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("关闭 gzip 失败: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("关闭文件失败: %v", err)
	}
	return path
}

// helmFixWriteChartDir 写一个带 kubeVersion 约束的 chart 目录。
func helmFixWriteChartDir(t *testing.T, kubeVersion string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0o755); err != nil {
		t.Fatalf("建 chart 目录失败: %v", err)
	}
	chartYAML := "apiVersion: v2\nname: demo\nversion: 0.1.0\n"
	if kubeVersion != "" {
		// 值必须加引号：">=" 开头会被 YAML 当折叠块标量。
		chartYAML += "kubeVersion: \"" + kubeVersion + "\"" + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte(chartYAML), 0o644); err != nil {
		t.Fatalf("写 Chart.yaml 失败: %v", err)
	}
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-cfg\ndata:\n  k: v\n"
	if err := os.WriteFile(filepath.Join(dir, "templates", "cm.yaml"), []byte(cm), 0o644); err != nil {
		t.Fatalf("写模板失败: %v", err)
	}
	return dir
}

// ---------- 3. worker 池 + 硬超时 ----------

// TestHelmAsyncPoolRejectAndConcurrency 钉住 2/8/100 池的并发上限与拒绝语义。
func TestHelmAsyncPoolRejectAndConcurrency(t *testing.T) {
	p := newHelmAsyncPool(2, 8, 100)
	release := make(chan struct{})
	var mu sync.Mutex
	running, peak, executed := 0, 0, 0
	task := func() {
		mu.Lock()
		running++
		executed++
		if running > peak {
			peak = running
		}
		mu.Unlock()
		<-release
		mu.Lock()
		running--
		mu.Unlock()
	}

	// 8 个直接跑 + 100 个排队 = 108 个应被接受；第 109 个应被拒绝。
	for i := range 108 {
		if err := p.Submit(task); err != nil {
			t.Fatalf("第 %d 个任务应被接受，却返回: %v", i, err)
		}
	}
	if err := p.Submit(task); !errors.Is(err, errHelmExecutorRejected) {
		t.Fatalf("第 109 个任务应被池拒绝，却返回: %v", err)
	}

	// 峰值断言必须等 6 个扩容 goroutine 真正被调度起来：Submit 里
	// `go p.run(task)` 是异步的，高负载机器上立即读会拿到
	// 尚未调度的中间态（本断言曾因此假红 3/3）。池的真实回归仍会被
	// 下面的 wait 超时兜住。
	helmFixWaitUntil(t, "饱和并发达到 8", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return peak == 8
	})

	close(release)
	helmFixWaitUntil(t, "108 个任务全部执行完", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return executed == 108
	})
	mu.Lock()
	gotRunning := running
	mu.Unlock()
	if gotRunning != 0 {
		t.Fatalf("任务应全部结束，仍有 %d 个在跑", gotRunning)
	}
}

// TestHelmOpDeadlineSecs 钉住各操作的硬超时公式。
func TestHelmOpDeadlineSecs(t *testing.T) {
	cases := []struct {
		action  string
		timeout int
		want    int
	}{
		{"install", 0, 150},   // max(0,120)+30
		{"install", 300, 330}, // max(300,120)+30
		{"upgrade", 60, 150},
		{"upgrade", 600, 630},
		{"rollback", 0, 150},
		{"rollback", 200, 230},
		{"uninstall", 0, 120},    // 固定 120s
		{"uninstall", 9999, 120}, // 不随 timeout 变
	}
	for _, c := range cases {
		if got := helmOpDeadlineSecs(c.action, c.timeout); got != c.want {
			t.Errorf("helmOpDeadlineSecs(%s, %d) = %d，期望 %d", c.action, c.timeout, got, c.want)
		}
	}
}

// TestHelmAwaitOpHardTimeout 钉住：超时立即返回（不再等 fn），且文案对齐原版。
func TestHelmAwaitOpHardTimeout(t *testing.T) {
	// 形态一：fn 尊重 ctx（install/upgrade 的 RunWithContext）。
	start := time.Now()
	_, err := helmAwaitOp(context.Background(), 80*time.Millisecond, func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err == nil || !strings.Contains(err.Error(), "Helm command timed out after") {
		t.Fatalf("应返回超时错误，实际: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("超时应立即返回，耗时 %v", elapsed)
	}

	// 形态二：fn 不尊重 ctx（rollback/uninstall 的 SDK Run）也必须被硬超时截断。
	start = time.Now()
	_, err = helmAwaitOp(context.Background(), 80*time.Millisecond, func(context.Context) (string, error) {
		time.Sleep(600 * time.Millisecond)
		return "", nil
	})
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "Helm command timed out after") {
		t.Fatalf("应返回超时错误，实际: %v", err)
	}
	if elapsed > 400*time.Millisecond {
		t.Fatalf("硬超时应截断阻塞的 fn，耗时 %v", elapsed)
	}
}

// TestHelmAwaitOpCancel 钉住：外部 cancel 使 await 立即以 ctx.Err 返回。
func TestHelmAwaitOpCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := helmAwaitOp(ctx, 5*time.Second, func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应返回 context.Canceled，实际: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("取消后应立即返回，耗时 %v", elapsed)
	}
}

// ---------- 1. cancel 真正中止 + 终态事件 ----------

// TestHelmCancelOperationTrulyAborts 钉住 cancel 的完整副作用链。
func TestHelmCancelOperationTrulyAborts(t *testing.T) {
	s := &Services{}
	audits, restore := helmFixAuditSink(t)
	defer restore()

	session := helmSessions.create("alice", "c1", "rel1", "ns1", "install")
	aborted := make(chan struct{})
	go func() {
		<-session.ctx.Done()
		close(aborted)
	}()

	data, rej := s.helmCancelOperation("alice", "c1", "ns1", "rel1", session.sessionID)
	if rej != nil {
		t.Fatalf("取消应成功，却被拒: %+v", rej)
	}
	select {
	case <-aborted:
	case <-time.After(time.Second):
		t.Fatal("cancel 未中止在飞操作的会话上下文（假取消）")
	}
	if data == nil || !data.Canceled || data.ExitCode != 137 || data.SessionID != session.sessionID {
		t.Fatalf("响应字段不符: %+v", data)
	}

	// CANCELED 必须是可达的终态事件（invalidate 之前推送 ⇒ 不被丢弃）。
	history := session.history()
	var terminal *helmEvent
	for _, ev := range history {
		if ev.Terminated {
			terminal = ev
		}
	}
	if terminal == nil || terminal.Type != "CANCELED" || terminal.ExitCode != 137 ||
		terminal.LogLine != "Operation canceled by user" {
		t.Fatalf("终态事件应为 CANCELED(137)，实际: %+v", terminal)
	}
	if helmSessions.lookup(session.sessionID) != nil {
		t.Fatal("取消后会话应被失效")
	}

	// helm_cancel 操作级审计。
	if len(*audits) != 1 {
		t.Fatalf("应落 1 条审计，实际 %d", len(*audits))
	}
	e := (*audits)[0]
	if e.AppName != "helm" || derefStr(e.APIGroup) != "helm.kuboard.cn" ||
		derefStr(e.Resource) != "releases" || derefStr(e.Verb) != "delete" ||
		derefStr(e.ClusterID) != "c1" || derefStr(e.Instance) != "rel1" ||
		derefStr(e.UserID) != "alice" || derefStr(e.ScopeType) != "namespace" {
		t.Fatalf("审计字段不符: app=%q apiGroup=%q resource=%q verb=%q cluster=%q instance=%q user=%q scope=%q",
			e.AppName, derefStr(e.APIGroup), derefStr(e.Resource), derefStr(e.Verb),
			derefStr(e.ClusterID), derefStr(e.Instance), derefStr(e.UserID), derefStr(e.ScopeType))
	}
}

// TestHelmCancelOperationRejections 钉住 40401 / 40901 两个拒绝分支。
func TestHelmCancelOperationRejections(t *testing.T) {
	s := &Services{}

	// 会话不存在 ⇒ 404/40401。
	_, rej := s.helmCancelOperation("u", "c", "ns", "rel", "nope-nope-nope")
	if rej == nil || rej.status != 404 || rej.code != 40401 || !strings.Contains(rej.message, "session not found") {
		t.Fatalf("未知会话应 40401，实际: %+v", rej)
	}

	// 会话已终态 ⇒ 409/40901 且带 currentStatus。
	session := helmSessions.create("u", "c", "rel", "ns", "install")
	helmSessions.push(session.sessionID, &helmEvent{
		SessionID: session.sessionID, Type: "COMPLETED", Terminated: true, Completed: true,
	})
	_, rej = s.helmCancelOperation("u", "c", "ns", "rel", session.sessionID)
	if rej == nil || rej.status != 409 || rej.code != 40901 {
		t.Fatalf("已结束会话应 40901，实际: %+v", rej)
	}
	om, ok := rej.data.(interface {
		Get(string) (any, bool)
	})
	if !ok {
		t.Fatalf("data 应为有序 map，实际 %T", rej.data)
	}
	v, ok := om.Get("currentStatus")
	if !ok || v != "COMPLETED" {
		t.Fatalf("currentStatus 应为 COMPLETED，实际 %v (ok=%v)", v, ok)
	}
}

// TestHelmSessionTerminalEventGuard 钉住：首个终态之后的迟到事件被丢弃
// （超时/取消后 SDK goroutine 的收尾不再产生第二个终态）。
func TestHelmSessionTerminalEventGuard(t *testing.T) {
	s := &Services{}
	session := helmSessions.create("u", "c", "rel", "ns", "install")
	s.helmFinish(session, "install", "ok")
	before := len(session.history())

	s.helmFailAction(session, "install", errors.New("late failure"))
	s.helmPushLogLine(session, "install", "late line")
	helmSessions.push(session.sessionID, &helmEvent{
		SessionID: session.sessionID, Type: "HEARTBEAT", LogLine: "late heartbeat",
	})

	history := session.history()
	if len(history) != before {
		t.Fatalf("终态后的事件应全部丢弃，history %d → %d", before, len(history))
	}
	last := history[len(history)-1]
	if last.Type != "COMPLETED" || !last.Terminated {
		t.Fatalf("终态事件应保持 COMPLETED，实际 %+v", last)
	}
}

// ---------- 2. chartUploadId 解析与清理 ----------

// TestHelmResolveChartReference 钉住 400/404/403/正常解析四种分支。
func TestHelmResolveChartReference(t *testing.T) {
	path := filepath.Join(t.TempDir(), "up.tgz")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("写临时文件失败: %v", err)
	}
	helmChartUploads.Store("upl-fix-ok", &helmUploadedChart{
		uploadID: "upl-fix-ok", userID: "alice", path: path, name: "demo", version: "0.1.0",
	})
	defer helmChartUploads.Consume("upl-fix-ok")

	// 双提供 ⇒ 400。
	_, _, err := helmResolveChartReference("bitnami/redis", "upl-fix-ok", "alice")
	var he *helmHTTPError
	if !errors.As(err, &he) || he.status != 400 || he.message != "chart 与 chartUploadId 不能同时提供，请选择其一" {
		t.Fatalf("双提供应 400，实际: %#v", err)
	}

	// 过期/不存在 ⇒ 404。
	_, _, err = helmResolveChartReference("", "upl-fix-gone", "alice")
	if !errors.As(err, &he) || he.status != 404 || he.message != "Chart 上传引用已过期或不存在，请重新上传" {
		t.Fatalf("未知 uploadId 应 404，实际: %#v", err)
	}

	// 他人 uploadId ⇒ 403（归属校验）。
	_, _, err = helmResolveChartReference("", "upl-fix-ok", "bob")
	if !errors.As(err, &he) || he.status != 403 || he.message != "Chart 上传引用不属于当前用户" {
		t.Fatalf("越权使用他人 uploadId 应 403，实际: %#v", err)
	}

	// 正常解析 ⇒ 返回磁盘路径 + uploadId。
	ref, uploadID, err := helmResolveChartReference("", "upl-fix-ok", "alice")
	if err != nil || ref != path || uploadID != "upl-fix-ok" {
		t.Fatalf("正常解析失败: ref=%q uploadID=%q err=%v", ref, uploadID, err)
	}

	// 都没提供 ⇒ 原样返回 chart 引用。
	ref, uploadID, err = helmResolveChartReference("bitnami/redis", "", "alice")
	if err != nil || ref != "bitnami/redis" || uploadID != "" {
		t.Fatalf("无上传引用时应原样返回: ref=%q uploadID=%q err=%v", ref, uploadID, err)
	}
}

// TestHelmChartUploadConsumeDeletesTempFile 钉住 consume 删缓存 + 删临时文件。
func TestHelmChartUploadConsumeDeletesTempFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "consume.tgz")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("写临时文件失败: %v", err)
	}
	helmChartUploads.Store("upl-fix-consume", &helmUploadedChart{
		uploadID: "upl-fix-consume", userID: "u", path: path,
	})

	helmChartUploads.Consume("upl-fix-consume")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("consume 后临时文件应被删除，stat err=%v", err)
	}
	if helmChartUploads.Load("upl-fix-consume") != nil {
		t.Fatal("consume 后缓存项应被删除")
	}
	// 幂等：重复 consume 不 panic。
	helmChartUploads.Consume("upl-fix-consume")
	// 空 id 直接忽略。
	helmChartUploads.Consume("")
}

// TestHelmChartUploadExpiredDeletesTempFile 钉住过期项连文件一起清。
func TestHelmChartUploadExpiredDeletesTempFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "expire.tgz")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("写临时文件失败: %v", err)
	}
	helmChartUploads.Store("upl-fix-expire", &helmUploadedChart{
		uploadID: "upl-fix-expire", userID: "u", path: path,
	})
	// 直接把 createdAt 拨到 61 分钟前（同包可访问私有字段）。
	helmChartUploads.mu.Lock()
	helmChartUploads.items["upl-fix-expire"].createdAt = time.Now().Add(-61 * time.Minute)
	helmChartUploads.mu.Unlock()

	if got := helmChartUploads.Load("upl-fix-expire"); got != nil {
		t.Fatalf("过期项应返回 nil，实际 %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("过期后临时文件应被删除，stat err=%v", err)
	}
}

// TestHelmRunInstallUploadPath 钉住异步 install 使用 chartUploadId：
// 走上传路径（不再 "chart not found"）、终态后删文件、失败也落审计。
func TestHelmRunInstallUploadPath(t *testing.T) {
	s := newHelmFixServices(t)
	git := `{"gitVersion":"v1.27.0"}`
	if err := s.DB.Create(&db.TableCluster{
		ID: "c1", Name: "fix-cluster", ImportType: "kubeconfig",
		APIServerURL: "https://127.0.0.1:6443", CacheK8sVersion: &git,
	}).Error; err != nil {
		t.Fatalf("写集群行失败: %v", err)
	}
	audits, restore := helmFixAuditSink(t)
	defer restore()

	tgz := helmFixBuildChartTgz(t)
	helmChartUploads.Store("upl-fix-run", &helmUploadedChart{
		uploadID: "upl-fix-run", userID: "anonymous", path: tgz, name: "demo", version: "0.1.0",
	})

	session := helmSessions.create("anonymous", "c1", "demo", "default", "install")
	req := &helm.HelmControllerInstallReq{
		ClusterId: "c1", Ns: "default", Namespace: "default", Name: "demo",
		ChartUploadId: "upl-fix-run", Timeout: 30,
	}
	// 直接同步执行（worker 池语义另有用例）。
	s.helmRunInstall(session, req, "jwt")

	// 上传文件在操作终态后被删除。
	if _, err := os.Stat(tgz); !os.IsNotExist(err) {
		t.Fatalf("操作终态后上传的临时文件应被删除，stat err=%v", err)
	}
	if helmChartUploads.Load("upl-fix-run") != nil {
		t.Fatal("操作终态后上传缓存项应被删除")
	}

	// 事件序列：STARTED 打头、FAILED 收尾（集群不可达 ⇒ 失败是预期，钉的是链路）。
	history := session.history()
	if len(history) < 2 || history[0].Type != "STARTED" {
		t.Fatalf("首个事件应为 STARTED，实际: %+v", history)
	}
	last := history[len(history)-1]
	if last.Type != "FAILED" || !last.Terminated || last.ExitCode != 1 {
		t.Fatalf("终态事件应为 FAILED，实际: %+v", last)
	}

	// 失败分支也落审计（原版 :664）。
	if len(*audits) != 1 {
		t.Fatalf("应落 1 条 install 审计，实际 %d", len(*audits))
	}
	if e := (*audits)[0]; derefStr(e.Verb) != "create" || derefStr(e.Instance) != "demo" {
		t.Fatalf("install 审计 verb/instance 不符: verb=%q instance=%q", derefStr(e.Verb), derefStr(e.Instance))
	}
}

// ---------- 4. HEARTBEAT / RESOURCE_STATUS / LOG ----------

// TestHelmHeartbeatEventFields 钉住 HEARTBEAT 的字段与倒计时文案。
func TestHelmHeartbeatEventFields(t *testing.T) {
	prev := helmHeartbeatInterval
	helmHeartbeatInterval = 20 * time.Millisecond
	defer func() { helmHeartbeatInterval = prev }()

	s := &Services{}
	session := helmSessions.create("u", "c", "rel", "ns", "install")
	stop := s.helmStartHeartbeat(session, "install", 300)

	helmFixWaitUntil(t, "收到至少 2 条 HEARTBEAT", func() bool {
		n := 0
		for _, ev := range session.history() {
			if ev.Type == "HEARTBEAT" {
				n++
			}
		}
		return n >= 2
	})
	stop()
	history := session.history()

	pattern := regexp.MustCompile(`^等待 Helm install 完成... \(\d+s/300s\)$`)
	seen := 0
	for _, ev := range history {
		if ev.Type != "HEARTBEAT" {
			continue
		}
		seen++
		if ev.ElapsedSeconds == nil {
			t.Errorf("HEARTBEAT 必须带 elapsedSeconds: %+v", ev)
		}
		if ev.TimeoutSeconds == nil || *ev.TimeoutSeconds != 300 {
			t.Errorf("HEARTBEAT 的 timeoutSeconds 应为 300: %+v", ev)
		}
		if ev.Terminated || ev.Completed {
			t.Errorf("HEARTBEAT 不能是终态: %+v", ev)
		}
		if ev.Action != "install" || ev.SessionID != session.sessionID {
			t.Errorf("HEARTBEAT 的 action/sessionId 不符: %+v", ev)
		}
		if !pattern.MatchString(ev.LogLine) {
			t.Errorf("倒计时文案不符: %q", ev.LogLine)
		}
	}
	if seen < 2 {
		t.Fatalf("至少应有 2 条 HEARTBEAT，实际 %d", seen)
	}

	// 停止后不再新增。
	before := len(session.history())
	time.Sleep(60 * time.Millisecond)
	if got := len(session.history()); got != before {
		t.Fatalf("停止后不应再推事件: %d → %d", before, got)
	}
}

// TestHelmResourceStatusEvents 钉住 RESOURCE_STATUS 的推送与空快照跳过。
func TestHelmResourceStatusEvents(t *testing.T) {
	prev := helmResourcePollInterval
	helmResourcePollInterval = 20 * time.Millisecond
	defer func() { helmResourcePollInterval = prev }()

	s := &Services{}
	session := helmSessions.create("u", "c", "rel", "ns", "install")
	polls := 0
	stop := s.helmStartResourceMonitor(session, "install", func() []helmResourceStatusOut {
		polls++
		if polls <= 1 {
			return nil // 第一次轮询为空 ⇒ 不推
		}
		return []helmResourceStatusOut{{Kind: "Pod", Name: "p0", Status: "Running"}}
	})
	helmFixWaitUntil(t, "收到非空 RESOURCE_STATUS", func() bool {
		for _, ev := range session.history() {
			if ev.Type == "RESOURCE_STATUS" && len(ev.Resources) == 1 {
				return true
			}
		}
		return false
	})
	stop()

	var pushed *helmEvent
	for _, ev := range session.history() {
		if ev.Type == "RESOURCE_STATUS" {
			pushed = ev
		}
	}
	if pushed == nil || pushed.Resources[0].Kind != "Pod" || pushed.Resources[0].Name != "p0" ||
		pushed.Terminated || pushed.Completed || pushed.Action != "install" {
		t.Fatalf("RESOURCE_STATUS 字段不符: %+v", pushed)
	}

	// 空快照不推（终态快照同规则）。
	before := len(session.history())
	s.helmPushResourceStatus(session, "install", nil)
	s.helmPushFinalResourceStatus(session, "install", func() []helmResourceStatusOut { return nil })
	if got := len(session.history()); got != before {
		t.Fatalf("空快照不应推事件: %d → %d", before, got)
	}

	// 终态快照：非空时推一条带资源列表的 RESOURCE_STATUS。
	s.helmPushFinalResourceStatus(session, "install", func() []helmResourceStatusOut {
		return []helmResourceStatusOut{{Kind: "Deployment", Name: "d0", Status: "Ready", Replicas: 2, ReadyReplicas: 2}}
	})
	final := session.history()
	got := final[len(final)-1]
	if got.Type != "RESOURCE_STATUS" || len(got.Resources) != 1 || got.Resources[0].Name != "d0" {
		t.Fatalf("终态资源快照不符: %+v", got)
	}
}

// TestHelmActionConfigLoggerPushesLogEvents 钉住 SDK 日志逐行推 LOG 事件。
func TestHelmActionConfigLoggerPushesLogEvents(t *testing.T) {
	s := newHelmFixServices(t)
	if err := s.DB.Create(&db.TableCluster{
		ID: "c-logger", Name: "logger-cluster", ImportType: "kubeconfig",
		APIServerURL: "https://127.0.0.1:6443",
	}).Error; err != nil {
		t.Fatalf("写集群行失败: %v", err)
	}
	session := helmSessions.create("u", "c-logger", "rel", "ns", "install")
	cfg, err := s.helmActionConfigCtx(context.Background(), "c-logger", "jwt", "default", func(line string) {
		s.helmPushLogLine(session, "install", line)
	})
	if err != nil {
		t.Fatalf("构造 action config 失败: %v", err)
	}
	cfg.Log("processing %s", "step-1")

	history := session.history()
	if len(history) != 1 {
		t.Fatalf("应恰好推 1 条事件，实际 %d", len(history))
	}
	ev := history[0]
	if ev.Type != "LOG" || ev.LogLine != "[stdout] processing step-1" || ev.Terminated || ev.Action != "install" {
		t.Fatalf("LOG 事件不符: %+v", ev)
	}
}

// ---------- 5. 操作级审计字段 ----------

// TestHelmAuditRecordFields 钉住字段口径与 verb 映射（含未知 action 回退）。
func TestHelmAuditRecordFields(t *testing.T) {
	audits, restore := helmFixAuditSink(t)
	defer restore()
	s := &Services{}

	s.helmAuditRecord("alice", "c1", "rel1", "install")
	s.helmAuditRecord("alice", "c1", "rel1", "upgrade")
	s.helmAuditRecord("alice", "c1", "rel1", "rollback")
	s.helmAuditRecord("alice", "c1", "rel1", "uninstall")
	s.helmAuditRecord("alice", "c1", "rel1", "helm_cancel")
	s.helmAuditRecord("alice", "global", "repo1", "create_repo")
	s.helmAuditRecord("alice", "global", "repo1", "update_repo")
	s.helmAuditRecord("alice", "global", "repo1", "delete_repo")
	s.helmAuditRecord("alice", "global", "repo1", "refresh_repo")
	s.helmAuditRecord("alice", "global", "repo1", "weird_action")

	wantVerbs := []string{"create", "create", "create", "delete", "delete",
		"create", "update", "delete", "update", "create" /* 未知回退 */}
	if len(*audits) != len(wantVerbs) {
		t.Fatalf("应有 %d 条审计，实际 %d", len(wantVerbs), len(*audits))
	}
	for i, wantVerb := range wantVerbs {
		e := (*audits)[i]
		if e.AppName != "helm" {
			t.Errorf("[%d] app_name 应为 helm，实际 %q", i, e.AppName)
		}
		if derefStr(e.HostName) != "kuboard-server" {
			t.Errorf("[%d] host_name 应为 kuboard-server，实际 %q", i, derefStr(e.HostName))
		}
		if derefStr(e.APIGroup) != "helm.kuboard.cn" || derefStr(e.Resource) != "releases" {
			t.Errorf("[%d] apiGroup/resource 不符: %q/%q", i, derefStr(e.APIGroup), derefStr(e.Resource))
		}
		if derefStr(e.ScopeType) != "namespace" {
			t.Errorf("[%d] scopeType 应为 namespace，实际 %q", i, derefStr(e.ScopeType))
		}
		if e.Status == nil || *e.Status != 200 {
			t.Errorf("[%d] status 应为 200，实际 %v", i, e.Status)
		}
		if e.Duration == nil || *e.Duration != 0 {
			t.Errorf("[%d] duration 应为 0，实际 %v", i, e.Duration)
		}
		if e.ReqTime == nil || e.RespTime == nil || e.ID == "" || e.RequestID == "" {
			t.Errorf("[%d] 时间戳/ID 缺失: %+v", i, e)
		}
		if got := derefStr(e.Verb); got != wantVerb {
			t.Errorf("[%d] verb 映射不符: got %q, want %q", i, got, wantVerb)
		}
	}
	// create_repo 用 global 集群口径。
	if got := derefStr((*audits)[5].ClusterID); got != "global" {
		t.Errorf("仓库审计 clusterId 应为 global，实际 %q", got)
	}
}

// ---------- 6. dry-run --kube-version ----------

// TestHelmClusterGitVersion 钉住 gitVersion 的读取与回退空串。
func TestHelmClusterGitVersion(t *testing.T) {
	s := newHelmFixServices(t)
	git := `{"gitVersion":"v1.27.3","major":"1","minor":"27"}`
	if err := s.DB.Create(&db.TableCluster{
		ID: "c-ver", Name: "ver-cluster", ImportType: "kubeconfig",
		APIServerURL: "https://127.0.0.1:6443", CacheK8sVersion: &git,
	}).Error; err != nil {
		t.Fatalf("写集群行失败: %v", err)
	}
	if err := s.DB.Create(&db.TableCluster{
		ID: "c-nover", Name: "nover-cluster", ImportType: "kubeconfig",
		APIServerURL: "https://127.0.0.1:6443",
	}).Error; err != nil {
		t.Fatalf("写集群行失败: %v", err)
	}
	if got := s.helmClusterGitVersion("c-ver"); got != "v1.27.3" {
		t.Fatalf("gitVersion 应为 v1.27.3，实际 %q", got)
	}
	if got := s.helmClusterGitVersion("c-nover"); got != "" {
		t.Fatalf("无缓存版本应返回空串，实际 %q", got)
	}
	if got := s.helmClusterGitVersion("c-missing"); got != "" {
		t.Fatalf("未知集群应返回空串，实际 %q", got)
	}
}

// TestHelmDryRunRetryWithoutKubeVersion 钉住回退判定条件。
func TestHelmDryRunRetryWithoutKubeVersion(t *testing.T) {
	if !helmDryRunRetryWithoutKubeVersion(errors.New("unknown flag: --kube-version"), "v1.27.0") {
		t.Error("unknown flag: --kube-version 应触发回退")
	}
	if !helmDryRunRetryWithoutKubeVersion(errors.New("some unknown flag here"), "v1.27.0") {
		t.Error("含 unknown flag 应触发回退")
	}
	if helmDryRunRetryWithoutKubeVersion(errors.New("chart requires kubeVersion"), "v1.27.0") {
		t.Error("普通渲染错误不应触发回退")
	}
	if helmDryRunRetryWithoutKubeVersion(errors.New("unknown flag"), "") {
		t.Error("gitVersion 为空（本来就没带 flag）不应触发回退")
	}
	if helmDryRunRetryWithoutKubeVersion(nil, "v1.27.0") {
		t.Error("无错误不应触发回退")
	}
}

// TestHelmDryRunUsesClusterKubeVersion 端到端钉住：dry-run 按目标集群
// gitVersion 渲染（>=1.21 的 chart 在 v1.27 下通过、在默认 v1.20 下失败）。
func TestHelmDryRunUsesClusterKubeVersion(t *testing.T) {
	s := newHelmFixServices(t)
	git := `{"gitVersion":"v1.27.0"}`
	if err := s.DB.Create(&db.TableCluster{
		ID: "c-dry", Name: "dry-cluster", ImportType: "kubeconfig",
		APIServerURL: "https://127.0.0.1:6443", CacheK8sVersion: &git,
	}).Error; err != nil {
		t.Fatalf("写集群行失败: %v", err)
	}
	if err := s.DB.Create(&db.TableCluster{
		ID: "c-dry-nover", Name: "dry-nover-cluster", ImportType: "kubeconfig",
		APIServerURL: "https://127.0.0.1:6443",
	}).Error; err != nil {
		t.Fatalf("写集群行失败: %v", err)
	}
	chartDir := helmFixWriteChartDir(t, ">=1.21.0")

	// 集群 v1.27.0 ⇒ 通过。
	req := &helm.HelmControllerInstallReq{
		ClusterId: "c-dry", Ns: "default", Namespace: "default",
		Name: "demo", Chart: chartDir, Timeout: 30,
	}
	if err := s.helmDryRun("c-dry", "default", req, "jwt", "alice", false); err != nil {
		t.Fatalf("带 gitVersion 的 dry-run 应通过，实际: %v", err)
	}

	// 集群版本缺失 ⇒ 用 helm 默认能力（v1.20.0）⇒ kubeVersion 约束不满足。
	reqNoVer := *req
	reqNoVer.ClusterId = "c-dry-nover"
	err := s.helmDryRun("c-dry-nover", "default", &reqNoVer, "jwt", "alice", false)
	if err == nil || !strings.Contains(err.Error(), "incompatible with the cluster") ||
		!strings.Contains(err.Error(), "kubeVersion") {
		t.Fatalf("无 gitVersion 时应因 kubeVersion 约束失败，实际: %v", err)
	}
}

// TestHelmDryRunChartUploadErrors 钉住 dry-run 同步路径的解析错误状态码。
func TestHelmDryRunChartUploadErrors(t *testing.T) {
	s := &Services{} // 解析在查库之前失败，无需 DB

	// 双提供 ⇒ 400。
	err := s.helmDryRun("c", "ns", &helm.HelmControllerInstallReq{
		Chart: "bitnami/redis", ChartUploadId: "upl-x",
	}, "jwt", "alice", false)
	var he *helmHTTPError
	if !errors.As(err, &he) || he.status != 400 {
		t.Fatalf("双提供应返回 400 错误，实际: %#v", err)
	}

	// 未知 uploadId ⇒ 404。
	err = s.helmDryRun("c", "ns", &helm.HelmControllerInstallReq{
		ChartUploadId: "upl-gone",
	}, "jwt", "alice", false)
	if !errors.As(err, &he) || he.status != 404 {
		t.Fatalf("未知 uploadId 应返回 404 错误，实际: %#v", err)
	}
}

// ---------- 市场仓库操作审计 ----------

// TestHelmMarketRepoMutationAudits 钉住 update/delete 仓库的审计落点。
func TestHelmMarketRepoMutationAudits(t *testing.T) {
	s := newHelmFixServices(t)
	audits, restore := helmFixAuditSink(t)
	defer restore()

	for _, row := range []db.TableHelmChartRepo{
		{ID: "repo-1", Name: "r1", URL: "https://example.invalid/r1", Status: "ready"},
		{ID: "repo-2", Name: "r2", URL: "https://example.invalid/r2", Status: "ready"},
	} {
		if err := s.DB.Create(&row).Error; err != nil {
			t.Fatalf("写仓库行失败: %v", err)
		}
	}

	// updateRepo ⇒ verb=update、instance=id、cluster=global。
	c1 := newHelmFixCtx("PUT", "/api/helm.kuboard.cn/v4/chart-repos/repo-1")
	s.helmMarketUpdateRepo(context.Background(), c1, &helm.HelmMarketControllerUpdateRepoReq{ID: "repo-1"})
	if c1.Response.StatusCode() != 200 {
		t.Fatalf("updateRepo 应 200，实际 %d", c1.Response.StatusCode())
	}

	// deleteRepo ⇒ verb=delete、instance=id、cluster=global。
	c2 := newHelmFixCtx("DELETE", "/api/helm.kuboard.cn/v4/chart-repos/repo-2")
	s.helmMarketDeleteRepo(context.Background(), c2, &helm.HelmMarketControllerDeleteRepoReq{ID: "repo-2"})
	if c2.Response.StatusCode() != 200 {
		t.Fatalf("deleteRepo 应 200，实际 %d", c2.Response.StatusCode())
	}
	var remaining int64
	s.DB.Model(&db.TableHelmChartRepo{}).Where("id = ?", "repo-2").Count(&remaining)
	if remaining != 0 {
		t.Fatalf("deleteRepo 后记录应消失，剩余 %d", remaining)
	}

	if len(*audits) != 2 {
		t.Fatalf("应落 2 条仓库审计，实际 %d", len(*audits))
	}
	upd, del := (*audits)[0], (*audits)[1]
	if upd.AppName != "helm" || derefStr(upd.Verb) != "update" ||
		derefStr(upd.Instance) != "repo-1" || derefStr(upd.ClusterID) != "global" {
		t.Fatalf("update_repo 审计不符: %+v", upd)
	}
	if del.AppName != "helm" || derefStr(del.Verb) != "delete" ||
		derefStr(del.Instance) != "repo-2" || derefStr(del.ClusterID) != "global" {
		t.Fatalf("delete_repo 审计不符: %+v", del)
	}
}
