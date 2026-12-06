package service

// ConfigCache → 运行期缓存实例的接线钉测（对齐上游 CaffeineConfig 的启动注册）。

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestConfigureMenuCacheReplacesInstance 钉住换实例语义：对齐上游
// registerCustomCache——重建即新实例，旧条目全丢。
func TestConfigureMenuCacheReplacesInstance(t *testing.T) {
	old := menuCachePtr.Load()
	t.Cleanup(func() { menuCachePtr.Store(old) })

	ctx := context.Background()
	_ = currentMenuCache().Set(ctx, menuCacheKey, &menuCacheValue{Trees: []*menuNodeOut{{Name: new("cached")}}})
	if v, _ := currentMenuCache().Get(ctx, menuCacheKey); v == nil {
		t.Fatal("写入后应命中")
	}
	ConfigureMenuCache(time.Minute, 3)
	if v, _ := currentMenuCache().Get(ctx, menuCacheKey); v != nil {
		t.Fatal("换实例后旧条目应丢失")
	}
}

// TestEvictKubuddyMenuCache 钉住 cache-evict("0000001") 路径。
func TestEvictKubuddyMenuCache(t *testing.T) {
	old := menuCachePtr.Load()
	t.Cleanup(func() { menuCachePtr.Store(old) })

	ctx := context.Background()
	_ = currentMenuCache().Set(ctx, menuCacheKey, &menuCacheValue{Trees: []*menuNodeOut{{Name: new("cached")}}})
	evictKubuddyMenuCache()
	if v, _ := currentMenuCache().Get(ctx, menuCacheKey); v != nil {
		t.Fatal("驱逐后不应命中")
	}
}

// TestApplyRuntimeCacheConfig 钉住 ConfigCache → 两个缓存的映射：
//   - 缺行 ⇒ canonical 默认（kuboardUserAuthority 30m/500）；
//   - 行存在 ⇒ 按行值生效（2m/7），且菜单缓存换新实例。
func TestApplyRuntimeCacheConfig(t *testing.T) {
	s := newLoginTestServices(t, &db.TableUser{})
	oldTTL, oldMax := auth.AuthorityCacheParams()
	oldMenu := menuCachePtr.Load()
	t.Cleanup(func() {
		auth.ConfigureAuthorityCache(oldTTL, oldMax)
		menuCachePtr.Store(oldMenu)
	})

	s.applyRuntimeCacheConfig()
	if ttl, max := auth.AuthorityCacheParams(); ttl != 30*time.Minute || max != 500 {
		t.Fatalf("缺行应取 canonical 默认: ttl=%v max=%d", ttl, max)
	}

	if err := s.Conf.Set("ConfigCache", "cn.kuboard.systemconfig.config.ConfigCache", "kuboard-server", map[string]any{
		"kuboardUserAuthority": map[string]any{"initialCapacity": 50, "maximumSize": 7, "expireAfterWrite": 2},
		"kuboardMenu":          map[string]any{"initialCapacity": 1, "maximumSize": 3, "expireAfterWrite": 1},
		"systemConfig":         map[string]any{"initialCapacity": 1, "maximumSize": 9, "expireAfterWrite": 4},
	}); err != nil {
		t.Fatalf("写入 ConfigCache: %v", err)
	}
	before := currentMenuCache()
	s.applyRuntimeCacheConfig()
	if ttl, max := auth.AuthorityCacheParams(); ttl != 2*time.Minute || max != 7 {
		t.Fatalf("行值未生效: ttl=%v max=%d, want 2m/7", ttl, max)
	}
	if currentMenuCache() == before {
		t.Fatal("菜单缓存应换新实例（对齐 registerCustomCache）")
	}
	if ttl, max := s.Conf.ReadCacheParams(); ttl != 4*time.Minute || max != 9 {
		t.Fatalf("SystemConfig 读缓存参数未生效: ttl=%v max=%d", ttl, max)
	}
}
