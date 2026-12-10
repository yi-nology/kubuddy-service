package sysconf

// 回填迁移的行为判据（对应 2026-12-10 43 环境实测的「存量行 11 键 vs 默认 45 键」）。
//
// 三条硬约束，缺一条就会变成危险迁移：
//  1. 只补缺失键 —— 用户改过的值必须原样保留（这里用 threadCorePoolSize=42 钉住）；
//  2. cacheResources 元素级补齐 —— 只加 nodes，用户自己加的条目不能丢；
//  3. 幂等 —— 第二次执行必须检测不到缺键、不写库。

import (
	"encoding/json"
	"testing"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// buildStaleClusterSync 造一条「旧版默认值」行：去掉 4.3.5.0+ 新增的键与
// cacheResources.nodes，并把 threadCorePoolSize 改成 42（模拟用户改过）。
func buildStaleClusterSync(t *testing.T) string {
	t.Helper()
	var def map[string]any
	if err := json.Unmarshal([]byte(defaultConfigClusterSync), &def); err != nil {
		t.Fatalf("解析默认值失败: %v", err)
	}
	// 4.3.5.0 之后新增的键：全部删掉，模拟旧行。
	for _, k := range []string{
		"degradeEnabled", "degradeWindowMinutes", "degradeStableMinutes", "degradeEtaRatio",
		"degradeRetryBackoffSeconds", "degradeTodoEnabled", "degradeTodoMuteDays",
		"syncFailedTodoMuteDays", "degradeCooldownMinutes", "staleThresholdMinutes",
		"fsyncMaxPages", "fsyncNoProgressPageThreshold", "fsyncRestartOnNoProgressInMinutes",
		"fsyncPeriodicHealHours", "fsyncStripManagedFields", "fsyncSnapshotEtaThresholdSeconds",
		"fsyncWatchCacheWindowSeconds", "fsyncWatchResyncIdleSeconds",
		"fsyncWatchResyncGraceSeconds", "fsyncWatchResyncTimeoutSeconds",
		"fsyncWatchResyncPhaseMaxSeconds", "fsyncStaleCleanupMaxRowsPerRound",
		"isyncReconcileEnabled", "isyncReconcileEtaThresholdSeconds",
		"isyncWatchClientTimeoutInSeconds", "isyncResyncWatchTimeoutSeconds",
		"isyncReplayInitialPhaseMaxSeconds", "isyncWatchReconnectJitterSeconds",
		"isyncResumeBeforeFullSyncEnabled", "isyncResumeAttemptsBeforeFullSync",
		"isyncBookkeepMinIntervalMillis", "isyncBufferFlushIntervalMillis",
	} {
		delete(def, k)
	}
	def["threadCorePoolSize"] = 42 // 用户改过的值
	// cacheResources：删掉 nodes 一项（旧行的真实形态）。
	items, _ := def["cacheResources"].([]any)
	kept := make([]any, 0, len(items))
	for _, it := range items {
		m, _ := it.(map[string]any)
		if s, _ := m["resource"].(string); s == "nodes" {
			continue
		}
		kept = append(kept, it)
	}
	def["cacheResources"] = kept

	buf, err := json.Marshal(def)
	if err != nil {
		t.Fatalf("序列化存量行失败: %v", err)
	}
	return string(buf)
}

// seedConfigRow 写入一行 kb_system_config。
func seedConfigRow(t *testing.T, d *gorm.DB, id, name, value string) {
	t.Helper()
	row := db.TableSystemConfig{
		ID: id, Name: name, Value: value, IsCurrent: true, IsInject: true,
		TargetType: "cn.kuboard.systemconfig.config." + name, TargetService: "kuboard-server",
	}
	if err := d.Create(&row).Error; err != nil {
		t.Fatalf("写入配置行失败: %v", err)
	}
}

// readRowValue 读回行值。
func readRowValue(t *testing.T, d *gorm.DB, name string) string {
	t.Helper()
	var row db.TableSystemConfig
	if err := d.Where("name = ?", name).First(&row).Error; err != nil {
		t.Fatalf("读取配置行失败: %v", err)
	}
	return row.Value
}

func TestBackfillConfigDefaultsFillsOnlyMissingKeys(t *testing.T) {
	d := newSysconfTestDB(t)
	stale := buildStaleClusterSync(t)
	seedConfigRow(t, d, "00000000200", "ConfigClusterSync", stale)

	changes, err := BackfillConfigDefaults(d)
	if err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("期望 1 条变更，得到 %d 条: %+v", len(changes), changes)
	}
	if len(changes[0].AddedKeys) == 0 {
		t.Fatal("期望检测到缺失键，实际为空")
	}

	got := readRowValue(t, d, "ConfigClusterSync")
	var def, now map[string]any
	if err := json.Unmarshal([]byte(defaultConfigClusterSync), &def); err != nil {
		t.Fatalf("解析默认值失败: %v", err)
	}
	if err := json.Unmarshal([]byte(got), &now); err != nil {
		t.Fatalf("回填后的行不是合法 JSON: %v", err)
	}

	// 约束 1：默认值的每个键都必须出现（= 键集合与代码默认值一致）。
	for k := range def {
		if _, ok := now[k]; !ok {
			t.Errorf("回填后仍缺键 %q", k)
		}
	}
	// 约束 1：用户改过的值不能被覆盖。
	if v, _ := now["threadCorePoolSize"].(float64); v != 42 {
		t.Errorf("用户值 threadCorePoolSize 被改写为 %v，期望 42", now["threadCorePoolSize"])
	}
	// 约束 2：nodes 必须补回，且位置与默认清单一致（第 3 项）。
	items, _ := now["cacheResources"].([]any)
	if len(items) != 33 {
		t.Errorf("cacheResources 条目数 = %d，期望 33", len(items))
	}
	if len(items) >= 3 {
		if s, _ := items[2].(map[string]any)["resource"].(string); s != "nodes" {
			t.Errorf("第 3 项 = %v，期望 nodes（与默认清单顺序一致）", items[2])
		}
	}
}

func TestBackfillConfigDefaultsIsIdempotent(t *testing.T) {
	d := newSysconfTestDB(t)
	seedConfigRow(t, d, "00000000200", "ConfigClusterSync", buildStaleClusterSync(t))

	if _, err := BackfillConfigDefaults(d); err != nil {
		t.Fatalf("首次回填失败: %v", err)
	}
	first := readRowValue(t, d, "ConfigClusterSync")

	changes, err := BackfillConfigDefaults(d)
	if err != nil {
		t.Fatalf("二次回填失败: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("二次回填应无变更，实际: %+v", changes)
	}
	if second := readRowValue(t, d, "ConfigClusterSync"); second != first {
		t.Fatal("二次回填改写了行值（应逐字节不变）")
	}
}

func TestBackfillConfigDefaultsKeepsUserCacheItems(t *testing.T) {
	d := newSysconfTestDB(t)
	// 用户自己加了一项 custom/x，且原本没有 nodes。
	stale := `{"cacheResources":[{"apiGroup":"","resource":"pods","syncType":"watch"},` +
		`{"apiGroup":"custom","resource":"x","syncType":"watch"}]}`
	seedConfigRow(t, d, "00000000200", "ConfigClusterSync", stale)

	if _, err := BackfillConfigDefaults(d); err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	var now struct {
		CacheResources []struct {
			APIGroup string `json:"apiGroup"`
			Resource string `json:"resource"`
		} `json:"cacheResources"`
	}
	if err := json.Unmarshal([]byte(readRowValue(t, d, "ConfigClusterSync")), &now); err != nil {
		t.Fatalf("回填后的行不是合法 JSON: %v", err)
	}
	var hasNodes, hasCustom bool
	for _, it := range now.CacheResources {
		if it.APIGroup == "" && it.Resource == "nodes" {
			hasNodes = true
		}
		if it.APIGroup == "custom" && it.Resource == "x" {
			hasCustom = true
		}
	}
	if !hasNodes {
		t.Error("nodes 未补回")
	}
	if !hasCustom {
		t.Error("用户自定义条目 custom/x 被覆盖丢失")
	}
}

func TestBackfillConfigDefaultsSkipsMissingRow(t *testing.T) {
	d := newSysconfTestDB(t)
	changes, err := BackfillConfigDefaults(d)
	if err != nil {
		t.Fatalf("空库回填不应报错: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("空库不应产生变更: %+v", changes)
	}
	var count int64
	if err := d.Model(&db.TableSystemConfig{}).Count(&count).Error; err != nil {
		t.Fatalf("统计行数失败: %v", err)
	}
	if count != 0 {
		t.Fatalf("空库回填后行数 = %d，期望 0（缺行由 GetOrCreate 负责）", count)
	}
}
