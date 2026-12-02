package service

// 诊断快照 platform 块补 3 个键的形状单测。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/model/KuboardDiagnosticsPlatform.java:6-24
//     （字段声明序：version、startedAt、uptimeSeconds、cacheProvider、
//     schedulerLeader、instanceId、leaderLeaseTtlSeconds、watchesHeld、database…）；
//   - cn/kuboard/diagnostics/DiagnosticsService.java:502-504
//     （instanceId = currentInstanceId()、leaderLeaseTtlSeconds =
//     SchedulerLeaderLease.leaseTtlSeconds()、watchesHeld =
//     incrementalSyncWatchRegistry.size()）。
//
// 上游这三个键**恒有值**（instanceId 两个实现都覆写、leaseTtlSeconds 是静态
// 常量、watch 注册表非空）⇒ 序列化后不能缺键。

import (
	"encoding/json"
	"testing"
)

// TestDiagnosticsPlatformHasUpstreamKeys 钉住三个新键的存在性与序列化序。
func TestDiagnosticsPlatformHasUpstreamKeys(t *testing.T) {
	raw, err := json.Marshal(&diagnosticsPlatformOut{})
	if err != nil {
		t.Fatalf("marshal 失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal 失败: %v", err)
	}
	for _, key := range []string{"instanceId", "leaderLeaseTtlSeconds", "watchesHeld"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("platform 块缺键 %q（实际 %s）", key, raw)
		}
	}
	// 键序 = 结构体字段序 = 上游声明序（前 8 个键）
	wantOrder := []string{
		"version", "startedAt", "uptimeSeconds", "cacheProvider",
		"schedulerLeader", "instanceId", "leaderLeaseTtlSeconds", "watchesHeld",
	}
	// 按 raw 里的出现顺序逐个核对
	pos := 0
	for _, key := range wantOrder {
		idx := indexOfJSONKey(string(raw), key, pos)
		if idx < 0 {
			t.Fatalf("platform JSON 里找不到键 %q 或顺序不对：%s", key, raw)
		}
		pos = idx
	}
}

// indexOfJSONKey 从 from 起找 "key": 的位置（-1 表示没找到）。
func indexOfJSONKey(s, key string, from int) int {
	if from > len(s) {
		return -1
	}
	needle := "\"" + key + "\":"
	for i := from; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

// TestRunningIncrementalCount 钉住在途增量同步计数（对齐上游 watch 注册表 size）。
func TestRunningIncrementalCount(t *testing.T) {
	if got := runningIncrementalCount(); got != 0 {
		t.Fatalf("无在途增量同步时 runningIncrementalCount() = %d, want 0", got)
	}
	runningIncremental.Lock()
	runningIncremental.keys["c1/pods"] = true
	runningIncremental.Unlock()
	if got := runningIncrementalCount(); got != 1 {
		t.Fatalf("runningIncrementalCount() = %d, want 1", got)
	}
	runningIncremental.Lock()
	delete(runningIncremental.keys, "c1/pods")
	runningIncremental.Unlock()
	if got := runningIncrementalCount(); got != 0 {
		t.Fatalf("清理后 runningIncrementalCount() = %d, want 0", got)
	}
}

// TestInstanceIDNilSafe 钉住未挂租约时不 panic（对齐上游接口默认返回 null）。
func TestInstanceIDNilSafe(t *testing.T) {
	s := &Services{}
	if got := s.instanceID(); got != "" {
		t.Fatalf("未挂租约时 instanceID() = %q, want 空串", got)
	}
}
