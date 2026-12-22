package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/yi-nology/kubuddy-service/model/helm"
)

func runtimeTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	if os.Getenv("KB_TEST_REDIS_ADDR") == "" {
		t.Skip("KB_TEST_REDIS_ADDR 未配置")
	}
	rdb := testRedis(t)
	setMCPSharedRedis(rdb)
	t.Cleanup(func() { setMCPSharedRedis(nil) })
	return rdb
}

func requireExpiringKey(t *testing.T, rdb *redis.Client, key string, limit time.Duration) {
	t.Helper()
	ttl, err := rdb.PTTL(t.Context(), key).Result()
	if err != nil || ttl <= 0 || ttl > limit {
		t.Fatalf("无效的 TTL %v（上限 %v），err=%v", ttl, limit, err)
	}
}

func TestRuntimeStateLifetime(t *testing.T) {
	resetOidcStateStore(t)
	t.Cleanup(func() { resetOidcStateStore(t) })
	for i := range oidcStateLimit + 200 {
		oidcStoreState(fmt.Sprintf("state-%d", i), "n", "origin", "verifier")
	}
	if size := len(oidcStateEntries(t)); size != oidcStateLimit {
		t.Fatalf("OIDC states=%d", size)
	}
	if _, ok := oidcConsumeState("state-0"); ok {
		t.Fatal("旧 state 未被淘汰")
	}
	reg := &helmSessionRegistry{sessions: map[string]*helmSession{}}
	for range 100 {
		s := reg.create("u", "c", "demo", "default", "install")
		reg.push(s.sessionID, &helmEvent{Type: "COMPLETED", Terminated: true})
		s.createdAt = time.Now().Add(-2 * helmSessionTTL)
	}
	current := reg.create("u", "c", "demo", "default", "upgrade")
	defer reg.invalidate(current.sessionID)
	if len(reg.sessions) != 1 {
		t.Fatalf("仍有 %d 条过期会话", len(reg.sessions)-1)
	}
	for i := range helmEventLimit + 10 {
		reg.push(current.sessionID, &helmEvent{LogLine: strconv.Itoa(i)})
	}
	history, total, err := current.eventsSince(helmEventLimit + 9)
	if err != nil || total != helmEventLimit+10 || len(history) != 1 || history[0].LogLine != strconv.Itoa(total-1) {
		t.Fatal("事件历史滚动后丢失或重复了消息")
	}
	if len(current.history()) != helmEventLimit {
		t.Fatal("未限制单会话历史")
	}
}

func TestRuntimeRedisState(t *testing.T) {
	rdb := runtimeTestRedis(t)
	id := "test-" + helmShortUID()
	mcpStoreSession(&mcpSession{ID: id, UserID: id})
	mcpRecordClientInfo(id, map[string]any{"clientInfo": map[string]any{"name": "test"}})
	keys := []string{mcpRedisSessionPrefix + id, mcpRedisClientPrefix + id}
	t.Cleanup(func() { _ = rdb.Del(context.Background(), keys...).Err() })
	for _, key := range keys {
		requireExpiringKey(t, rdb, key, mcpSessionTTL)
	}
	if err := rdb.Del(t.Context(), keys...).Err(); err != nil {
		t.Fatal(err)
	}
	if mcpSessionExists(id) || mcpLastClient(id).name != "unknown" {
		t.Fatal("过期的 MCP 数据被内存副本恢复")
	}

	if !oidcStoreState(id, "nonce", "origin", "verifier") {
		t.Fatal("存储 OIDC 状态失败")
	}
	requireExpiringKey(t, rdb, oidcRedisStatePrefix+id, oidcStateTTL)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			entry, ok := oidcConsumeState(id)
			if ok {
				if entry.CodeVerifier != "verifier" {
					t.Error("OIDC 状态不完整")
				}
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("并发消费成功 %d 次", successes.Load())
	}
}

func uploadDemoChart(t *testing.T) (string, []byte) {
	t.Helper()
	data, err := os.ReadFile(helmFixBuildChartTgz(t))
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	file, err := w.CreateFormFile("file", "demo.tgz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	c := newHelmFixCtx("POST", "/releases/chart-upload")
	c.Request.Header.Set("Content-Type", w.FormDataContentType())
	c.Request.SetBody(body.Bytes())
	defer c.Request.RemoveMultipartFormFiles()
	(&Services{}).helmUploadChart(t.Context(), c, &helm.HelmControllerUploadChartReq{})
	var envelope struct {
		Data helmChartUploadResultOut `json:"data"`
	}
	if err = json.Unmarshal(c.Response.Body(), &envelope); err != nil || envelope.Data.ChartName != "demo" || envelope.Data.ChartUploadID == "" {
		t.Fatalf("上传合法 Chart 失败: %s", c.Response.Body())
	}
	return envelope.Data.ChartUploadID, data
}

func TestHelmUploadPreservesArchive(t *testing.T) {
	id, data := uploadDemoChart(t)
	defer helmChartUploads.Consume(id)
	item, err := helmChartUploads.Resolve(id, "anonymous")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(item.path)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatalf("上传改变了归档内容: %v", err)
	}
}

// 两个测试进程只共享 Redis，不共享 Go 全局变量。执行实例仍存活时，另一个实例
// 必须能读取事件、真正中止执行、读取上传包并送出匹配订阅的资源变更。
func TestRuntimeReplica(t *testing.T) {
	rdb := runtimeTestRedis(t)
	if sid := os.Getenv("KB_TEST_REPLICA_SESSION"); sid != "" {
		verifyReplica(t, rdb, sid, os.Getenv("KB_TEST_REPLICA_UPLOAD"))
		return
	}
	s := helmSessions.create("alice", "c1", "demo", "ns", "upgrade")
	if s == nil {
		t.Fatal("创建共享会话失败")
	}
	sid := s.sessionID
	defer helmSessions.reject(s)
	helmSessions.push(sid, &helmEvent{SessionID: sid, Type: "STARTED"})
	requireExpiringKey(t, rdb, helmSessionPrefix+sid, helmSessionTTL)
	upload, _ := uploadDemoChart(t)
	defer helmChartUploads.Consume(upload)
	requireExpiringKey(t, rdb, helmUploadKey+upload, helmUploadTTL)
	if !oidcStoreState(sid, "test", "origin", "one-time") {
		t.Fatal("存储 OIDC state 失败")
	}

	uri := "k8s://" + sid + "/ns/Deployment"
	if ok, err := registerSharedSubscription(rdb, sid, sid, uri, 1); err != nil || !ok {
		t.Fatalf("登记失败 %v", err)
	}
	defer unregisterMcpSubscription(sid)
	requireExpiringKey(t, rdb, mcpSubscriptionKey+sid, mcpSseSubscriptionTTL)
	ps, err := openSharedSubscription(rdb, sid, uri)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ps.Close() }()
	messages := ps.Channel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRuntimeReplica$", "-test.timeout=20s")
	cmd.Env = append(os.Environ(), "KB_TEST_REPLICA_SESSION="+sid, "KB_TEST_REPLICA_UPLOAD="+upload)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("第二个实例失败: %v\n%s", err, out)
	}
	select {
	case <-s.ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("执行实例没有中止会话")
	}
	helmSessions.push(sid, &helmEvent{SessionID: sid, Type: "FAILED", Terminated: true})
	history := s.history()
	if len(history) != 2 || history[0].Type != "STARTED" || history[1].Type != "CANCELED" {
		t.Fatalf("取消后终态异常: %+v", history)
	}
	if _, ok := oidcConsumeState(sid); ok {
		t.Fatal("原副本重复消费 OIDC 状态")
	}
	if helmChartUploads.Load(upload) != nil {
		t.Fatal("原实例仍能读取已消费上传")
	}
	select {
	case msg := <-messages:
		if msg == nil || !strings.Contains(msg.Payload, uri+"/demo") {
			t.Fatalf("跨副本 MCP 事件错误: %v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到跨副本事件")
	}
	select {
	case msg := <-messages:
		if msg == nil || !strings.HasSuffix(msg.Channel, ":end:"+sid) {
			t.Fatalf("退订未生效或收到额外消息: %v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没有收到注销事件")
	}
	if mcpSSEIsOwner(sid, sid) {
		t.Fatal("另一实例退订后登记仍有效")
	}
	t.Log("实例 B 成功读取 Chart、回放 STARTED、取消实例 A 的操作并跨实例推送 MCP 事件")
}

func verifyReplica(t *testing.T, rdb *redis.Client, sid, upload string) {
	t.Helper()
	if state, ok := oidcConsumeState(sid); !ok || state.CodeVerifier != "one-time" {
		t.Fatal("未能跨实例消费 OIDC 状态")
	}
	var he *helmHTTPError
	if _, err := helmChartUploads.Resolve(upload, "other"); !errors.As(err, &he) || he.status != http.StatusForbidden {
		t.Fatal("不应允许其他用户读取上传包")
	}
	item, err := helmChartUploads.Resolve(upload, "anonymous")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := helmInspectChart(item.path)
	if err != nil || meta.name != "demo" || meta.version != "0.1.0" {
		t.Fatalf("Chart 归档损坏: %v", err)
	}
	helmChartUploads.Consume(upload)
	if _, err = os.Stat(item.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("临时文件未删除")
	}
	other := helmSessions.lookup(sid)
	if other == nil || other.cancel != nil || len(other.history()) != 1 || other.history()[0].Type != "STARTED" {
		t.Fatal("会话回放失败")
	}
	_, restore := helmFixAuditSink(t)
	defer restore()
	svc := &Services{}
	if _, rej := svc.helmCancelOperation("alice", "c2", "ns", "demo", sid); rej == nil || rej.status != http.StatusNotFound {
		t.Fatal("跨集群误取消")
	}
	if _, rej := svc.helmCancelOperation("bob", "c1", "ns", "demo", sid); rej == nil || rej.status != http.StatusNotFound {
		t.Fatal("跨用户误取消")
	}
	if _, rej := svc.helmCancelOperation("alice", "c1", "ns", "demo", sid); rej != nil {
		t.Fatalf("跨实例取消失败: %v", rej)
	}
	if _, rej := svc.helmCancelOperation("alice", "c1", "ns", "demo", sid); rej == nil || rej.status != http.StatusConflict {
		t.Fatal("重复取消应被拒绝")
	}
	if !mcpSSEIsOwner(sid, sid) || mcpSSEIsOwner(sid, "other") {
		t.Fatal("订阅归属异常")
	}
	uri := "k8s://" + sid + "/ns/Deployment"
	if ok, err := registerSharedSubscription(rdb, sid+"-extra", sid, uri, 1); err != nil || ok {
		t.Fatalf("跨副本配额异常: %v", err)
	}
	McpBroadcastResourceChange(uri+"Other/demo", "ADDED", nil)
	McpBroadcastResourceChange(uri+"/demo", "MODIFIED", json.RawMessage(`{"ok":true}`))
	if err := mcpUnsubscribe(sid, uri); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeLegacyMCPExpiry(t *testing.T) {
	rdb := runtimeTestRedis(t)
	ctx := t.Context()
	prefix := mcpRedisSessionPrefix + "test-" + helmShortUID() + ":"
	old, current, unrelated := prefix+"old", prefix+"new", prefix[:len(prefix)-1]+"other"
	t.Cleanup(func() { _ = rdb.Del(context.Background(), old, current, unrelated).Err() })
	for k, ttl := range map[string]time.Duration{old: 0, current: time.Minute, unrelated: 0} {
		if err := rdb.Set(ctx, k, "user", ttl).Err(); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := expireLegacyMCPKeys(ctx, rdb, prefix); err != nil {
			t.Fatal(err)
		}
		requireExpiringKey(t, rdb, old, mcpSessionTTL)
		requireExpiringKey(t, rdb, current, time.Minute)
		if ttl, err := rdb.PTTL(ctx, unrelated).Result(); err != nil || ttl != -1 {
			t.Fatalf("更新了其他前缀的键: %v %v", ttl, err)
		}
	}
}

type helmTestStream struct{ bytes.Buffer }

func (*helmTestStream) Flush() error    { return nil }
func (*helmTestStream) Finalize() error { return nil }

func TestRuntimeHelmTerminalStream(t *testing.T) {
	rdb := runtimeTestRedis(t)
	owner := &helmSessionRegistry{sessions: map[string]*helmSession{}}
	s := owner.create("anonymous", "c1", "demo", "ns", "install")
	if s == nil {
		t.Fatal("创建会话失败")
	}
	defer owner.reject(s)
	owner.push(s.sessionID, &helmEvent{Type: "STARTED", SessionID: s.sessionID})
	remote := lookupSharedHelmSession(rdb, s.sessionID)
	if remote == nil {
		t.Fatal("共享会话缺失")
	}
	var wg sync.WaitGroup
	var won atomic.Int32
	for i := range 24 {
		wg.Go(func() {
			action := []string{"COMPLETED", "FAILED", "CANCELED"}[i%3]
			source := []*helmSession{s, remote}[i%2]
			previous, err := source.appendEvent(&helmEvent{SessionID: s.sessionID, Type: action, Terminated: true, Completed: true})
			if err != nil {
				t.Error(err)
				return
			}
			if previous == "" {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	events := s.history()
	if won.Load() != 1 || len(events) != 2 || !events[1].Terminated {
		t.Fatalf("重复终态: won=%d events=%v", won.Load(), events)
	}
	stream := func(cluster string) string {
		c := newHelmFixCtx("GET", "/events")
		c.Request.Header.Set("Accept", "text/event-stream")
		var wire helmTestStream
		c.Response.HijackWriter(&wire)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		(&Services{}).helmStreamEvents(ctx, c, &helm.HelmControllerStreamEventsReq{ClusterId: cluster, Ns: "ns", Name: "demo", SessionId: s.sessionID})
		return wire.String()
	}
	ok, denied := stream("c1"), stream("c2")
	if !strings.Contains(ok, "STARTED") || !strings.Contains(ok, events[1].Type) || strings.Count(ok, `"terminated":true`) != 1 {
		t.Fatalf("终态没有通过 SSE 回放: %q", ok)
	}
	if !strings.Contains(denied, "Session not found") || strings.Contains(denied, "STARTED") {
		t.Fatalf("错误的集群可以查看会话: %q", denied)
	}
}

func TestRuntimeHelmEvictionIsNotCancellation(t *testing.T) {
	rdb := runtimeTestRedis(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	s := helmSession{sessionID: helmShortUID(), shared: rdb, ctx: ctx, cancel: cancel}
	s.watchCancellation()
	if ctx.Err() != nil {
		t.Fatalf("共享会话丢失中断了在途操作: %v", ctx.Err())
	}
}

func TestRuntimeUnavailableSharedStorage(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	_ = rdb.Close()
	setMCPSharedRedis(rdb)
	defer setMCPSharedRedis(nil)
	if oidcStoreState(helmShortUID(), "n", "origin", "v") {
		t.Fatal("无法跨副本取回的 state 不应发起登录")
	}
	reg := &helmSessionRegistry{sessions: map[string]*helmSession{}}
	if s := reg.create("alice", "c1", "demo", "ns", "install"); s != nil || len(reg.sessions) != 0 {
		t.Fatal("共享登记失败不能受理操作")
	}
}
