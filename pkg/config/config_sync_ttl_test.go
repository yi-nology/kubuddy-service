package config

// kuboard.sync.deleted-data-ttl-days 配置面单测：默认值 / YAML 覆盖 /
// 环境变量覆盖，三层与原 Spring ${kuboard.sync.deleted-data-ttl-days:30} 对齐。

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSyncDeletedDataTTLDays(t *testing.T) {
	t.Run("缺省 30（与原版 @Value 默认一致）", func(t *testing.T) {
		c, err := Load("")
		if err != nil {
			t.Fatalf("Load 失败: %v", err)
		}
		if c.SyncDeletedDataTTLDays != 30 {
			t.Fatalf("got %d, want 30", c.SyncDeletedDataTTLDays)
		}
	})

	t.Run("YAML 覆盖", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		body := "kuboard:\n  sync:\n    deleted_data_ttl_days: 7\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("写配置失败: %v", err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatalf("Load 失败: %v", err)
		}
		if c.SyncDeletedDataTTLDays != 7 {
			t.Fatalf("got %d, want 7", c.SyncDeletedDataTTLDays)
		}
	})

	t.Run("环境变量覆盖 YAML", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		body := "kuboard:\n  sync:\n    deleted_data_ttl_days: 7\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("写配置失败: %v", err)
		}
		t.Setenv("KUBOARD_SYNC_DELETED_DATA_TTL_DAYS", "3")
		c, err := Load(path)
		if err != nil {
			t.Fatalf("Load 失败: %v", err)
		}
		if c.SyncDeletedDataTTLDays != 3 {
			t.Fatalf("got %d, want 3", c.SyncDeletedDataTTLDays)
		}
	})

	t.Run("非法值不阻断启动、保留默认", func(t *testing.T) {
		t.Setenv("KUBOARD_SYNC_DELETED_DATA_TTL_DAYS", "abc")
		c, err := Load("")
		if err != nil {
			t.Fatalf("非法环境变量不应阻断启动: %v", err)
		}
		if c.SyncDeletedDataTTLDays != 30 {
			t.Fatalf("got %d, want 30", c.SyncDeletedDataTTLDays)
		}
	})
}
