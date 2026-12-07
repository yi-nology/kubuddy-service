package sysconf

// 系统配置装载语义的逐条对拍（迁移 oekit/core/config FillDefaults 后的契约）。
//
// 三组判据：
//  1. Default*() 与首次启动写库的 canonical JSON 同键同值（配置项 × 字段逐条）；
//  2. 装载顺序 = 字段初始值 → 行值覆盖 → 指针/集合补齐（Jackson 语义）；
//  3. Store 装载路径（GetRaw + 缓存失效）与旧行为一致。

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	sqlitedrv "github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

var sysconfTestDBSeq atomic.Uint64

func newSysconfTestDB(t testing.TB) *gorm.DB {
	t.Helper()
	name := "file:sysconf_" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) +
		"_" + strconv.FormatUint(sysconfTestDBSeq.Add(1), 10) +
		"?mode=memory&cache=shared"
	d, err := sqlitedrv.Open(name)
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableSystemConfig{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return d
}

// TestDefaultsMatchCanonicalJSON 逐条对拍：default tag + postSeed 产出的默认值，
// 必须与首次启动写库的 canonical JSON（原样上游文本）同键同值。
//
// 例外逐条登记，不做「整体跳过」：
//   - ConfigBranding.favicon：上游由安装器写入 data URI，复刻端不预置（空串）。
func TestDefaultsMatchCanonicalJSON(t *testing.T) {
	cases := []struct {
		name      string
		canonical string
		def       func() any
		skip      map[string]string
	}{
		{"ConfigLogin", defaultConfigLogin, func() any { return DefaultConfigLogin() }, nil},
		{"ConfigMcp", defaultConfigMcp, func() any { return DefaultMcp() }, nil},
		{"ConfigAudit", defaultConfigAudit, func() any { return DefaultConfigAudit() }, nil},
		{"ConfigMenu", defaultConfigMenu, func() any { return DefaultConfigMenu() }, nil},
		{"ConfigBackup", defaultConfigBackup, func() any { return DefaultBackup() }, nil},
		{"ConfigCache", defaultConfigCache, func() any { return DefaultConfigCache() }, nil},
		{"ConfigBranding", defaultConfigBrandingValue(), func() any { return DefaultBranding() }, map[string]string{
			"favicon":   "上游由安装器写入 data URI，复刻端不预置图片（空串）",
			"paletteId": "写库默认值是项目品牌 kubuddy；运行期默认值按上游实测取 kuboard（见 DefaultBranding 注释）",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var want map[string]any
			if err := json.Unmarshal([]byte(tc.canonical), &want); err != nil {
				t.Fatalf("canonical JSON 解析失败: %v", err)
			}
			for k := range tc.skip {
				delete(want, k)
			}
			raw, err := json.Marshal(tc.def())
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			assertFields(t, tc.name, want, got)
		})
	}
}

func assertFields(t *testing.T, path string, want, got map[string]any) {
	t.Helper()
	want, got = dropNulls(want), dropNulls(got)
	for k, wv := range want {
		gv, ok := got[k]
		if !ok {
			t.Errorf("%s.%s 缺失", path, k)
			continue
		}
		assertValue(t, path+"."+k, wv, gv)
	}
}

// dropNulls 归一化 null 与「键缺失」：上游 Jackson 以 NON_NULL 落盘（规则行里的
// null 成员不出现），而 Go 结构体零值指针会序列化成 null ⇒ 比较前两侧都摘掉。
func dropNulls(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch t := v.(type) {
		case nil:
			continue
		case map[string]any:
			out[k] = dropNulls(t)
		case []any:
			arr := make([]any, 0, len(t))
			for _, item := range t {
				if item == nil {
					continue
				}
				if mm, ok := item.(map[string]any); ok {
					arr = append(arr, dropNulls(mm))
					continue
				}
				arr = append(arr, item)
			}
			out[k] = arr
		default:
			out[k] = v
		}
	}
	return out
}

func assertValue(t *testing.T, path string, want, got any) {
	t.Helper()
	if w, ok := want.(map[string]any); ok {
		g, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s 类型不同: want object, got %T", path, got)
			return
		}
		assertFields(t, path, w, g)
		return
	}
	// 隐藏清单是**集合**（Java HashSet）：写库文本按 HashMap 桶序、代码默认按
	// 手工清单序 ⇒ 判集合相等，不判顺序。
	if strings.HasSuffix(path, ".disabledResources") {
		w, wok := want.([]any)
		g, gok := got.([]any)
		if !wok || !gok {
			t.Errorf("%s 类型不同: %T vs %T", path, want, got)
			return
		}
		if !sameStringSet(w, g) {
			t.Errorf("%s 集合不等: got %v, want %v", path, got, want)
		}
		return
	}
	if !reflect.DeepEqual(want, got) {
		t.Errorf("%s = %#v, want %#v", path, got, want)
	}
}

func sameStringSet(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	count := make(map[string]int, len(a))
	for _, v := range a {
		s, ok := v.(string)
		if !ok {
			return false
		}
		count[s]++
	}
	for _, v := range b {
		s, ok := v.(string)
		if !ok {
			return false
		}
		count[s]--
		if count[s] < 0 {
			return false
		}
	}
	return true
}

// TestDecodeSemantics 逐条钉住装载顺序（与原版 Jackson 同形）。
func TestDecodeSemantics(t *testing.T) {
	t.Run("缺省键取字段初始值", func(t *testing.T) {
		c := &ConfigLogin{}
		if err := decodeSystemConfig([]byte(`{}`), c, loginPreseed, loginNullGuards); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if c.SessionTimeoutInMinutes != 30 || c.OidcDisplayName != "OIDC" || c.PasswordPolicy == nil {
			t.Fatalf("缺省键未按初始值补齐: %+v", c)
		}
	})
	t.Run("显式零值/false 覆盖初始值", func(t *testing.T) {
		c := &ConfigLogin{}
		if err := decodeSystemConfig([]byte(`{"sessionTimeoutInMinutes":0,"oidcTrustEmail":false}`), c, loginPreseed, loginNullGuards); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if c.SessionTimeoutInMinutes != 0 {
			t.Errorf("显式 0 被默认值覆盖: %d", c.SessionTimeoutInMinutes)
		}
		if c.OidcTrustEmail {
			t.Error("显式 false 被默认值覆盖")
		}
	})
	t.Run("未知键忽略", func(t *testing.T) {
		c := &ConfigLogin{}
		if err := decodeSystemConfig([]byte(`{"noSuchKey":1,"oidcDisplayName":"X"}`), c, loginPreseed, loginNullGuards); err != nil {
			t.Fatalf("unknown key 应被忽略（Jackson 默认）: %v", err)
		}
		if c.OidcDisplayName != "X" {
			t.Errorf("已知键未生效: %q", c.OidcDisplayName)
		}
	})
	t.Run("嵌套对象部分字段保留初始值", func(t *testing.T) {
		c := &ConfigLogin{}
		if err := decodeSystemConfig([]byte(`{"passwordPolicy":{"minLength":12}}`), c, loginPreseed, loginNullGuards); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if c.PasswordPolicy.MinLength != 12 || c.PasswordPolicy.MaxLength != 24 || c.PasswordPolicy.PasswordHistoryCount != 3 {
			t.Fatalf("嵌套默认值丢失: %+v", c.PasswordPolicy)
		}
	})
	t.Run("显式 null 嵌套对象复原默认", func(t *testing.T) {
		c := &ConfigLogin{}
		if err := decodeSystemConfig([]byte(`{"passwordPolicy":null}`), c, loginPreseed, loginNullGuards); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if c.PasswordPolicy == nil || c.PasswordPolicy.MinLength != 6 {
			t.Fatalf("null 未复原默认: %+v", c.PasswordPolicy)
		}
	})
	t.Run("MCP 嵌套部分覆盖", func(t *testing.T) {
		m := &ConfigMcp{}
		if err := decodeSystemConfig([]byte(`{"prometheus":{"enabled":false}}`), m, mcpPreseed, mcpNullGuards); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if m.Prometheus.Enabled || m.Prometheus.MaxSeriesPerQuery != 10000 {
			t.Fatalf("prometheus 默认值不对: %+v", m.Prometheus)
		}
		if m.PodExec == nil || m.PodExec.Policy != "APPROVAL" {
			t.Fatalf("podExec 默认值不对: %+v", m.PodExec)
		}
	})
}

// TestStoreLoadPath 钉住 Store 装载路径：缺行取默认、行值覆盖、Set 后缓存失效。
func TestStoreLoadPath(t *testing.T) {
	d := newSysconfTestDB(t)
	s := New(d)

	if got := s.LoadConfigLogin(); got.SessionTimeoutInMinutes != 30 || got.OidcDisplayName != "OIDC" {
		t.Fatalf("缺行应返回默认值: %+v", got)
	}

	if err := s.Set("ConfigLogin", "cn.kuboard.systemconfig.config.ConfigLogin", "kuboard-server",
		map[string]any{"sessionTimeoutInMinutes": 45}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got := s.LoadConfigLogin()
	if got.SessionTimeoutInMinutes != 45 {
		t.Fatalf("行值未覆盖: %d", got.SessionTimeoutInMinutes)
	}
	if got.OidcDisplayName != "OIDC" {
		t.Fatalf("缺省键未取初始值: %q", got.OidcDisplayName)
	}

	// Set 走 Invalidate ⇒ 下一次读必须看到新值（缓存不吞写）。
	if err := s.Set("ConfigLogin", "cn.kuboard.systemconfig.config.ConfigLogin", "kuboard-server",
		map[string]any{"sessionTimeoutInMinutes": 60}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := s.LoadConfigLogin(); got.SessionTimeoutInMinutes != 60 {
		t.Fatalf("Set 后缓存未失效: %d", got.SessionTimeoutInMinutes)
	}

	// 显式 false 覆盖默认 true（Jackson 语义，缓存路径也要一致）。
	if err := s.Set("ConfigBackup", "cn.kuboard.systemconfig.config.ConfigBackup", "kuboard-server",
		map[string]any{"enabled": false}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	b := s.LoadBackup()
	if b.Enabled || b.ReminderIntervalDays != 7 {
		t.Fatalf("备份默认值不对: %+v", b)
	}
}

// TestGetRawCacheSemantics 钉住 Store 读缓存的三条纪律（改由 oekit cache 承接后不变）：
// 行缺失不缓存、命中不再查库、Invalidate 之后重新查库。
// countSystemConfigQueries 统计对 kb_system_config 的 SELECT 次数（缓存命中不计）。
func countSystemConfigQueries(t *testing.T, d *gorm.DB) *atomic.Int32 {
	t.Helper()
	var queries atomic.Int32
	if err := d.Callback().Query().After("gorm:query").Register("sysconf:count", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "kb_system_config") {
			queries.Add(1)
		}
	}); err != nil {
		t.Fatalf("注册查询计数回调: %v", err)
	}
	return &queries
}

func TestGetRawCacheSemantics(t *testing.T) {
	d := newSysconfTestDB(t)
	s := New(d)
	queries := countSystemConfigQueries(t, d)

	// 1) 行缺失 ⇒ 不缓存：每次读都查库（GetOrCreate 的插入判定依赖它）。
	if _, ok, err := s.GetRaw("ConfigLogin"); err != nil || ok {
		t.Fatalf("缺行应返回 (false, nil), got ok=%v err=%v", ok, err)
	}
	_, _, _ = s.GetRaw("ConfigLogin")
	if got := queries.Load(); got != 2 {
		t.Fatalf("缺行应每次查库: queries=%d, want 2", got)
	}

	// 2) 行存在 ⇒ 第二次命中缓存。
	if err := s.Set("ConfigLogin", "t", "t", map[string]any{"sessionTimeoutInMinutes": 45}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	queries.Store(0)
	r1, ok1, err1 := s.GetRaw("ConfigLogin")
	r2, ok2, err2 := s.GetRaw("ConfigLogin")
	if err1 != nil || err2 != nil || !ok1 || !ok2 || string(r1) != string(r2) {
		t.Fatalf("读结果不一致: ok=%v/%v err=%v/%v r1=%s r2=%s", ok1, ok2, err1, err2, r1, r2)
	}
	if got := queries.Load(); got != 1 {
		t.Fatalf("第二次应命中缓存: queries=%d, want 1", got)
	}

	// 3) Invalidate ⇒ 重新查库。
	s.Invalidate("ConfigLogin")
	queries.Store(0)
	if _, ok, err := s.GetRaw("ConfigLogin"); err != nil || !ok {
		t.Fatalf("Invalidate 后仍应读到: ok=%v err=%v", ok, err)
	}
	if got := queries.Load(); got != 1 {
		t.Fatalf("Invalidate 后应重新查库: queries=%d, want 1", got)
	}
}

// TestReadCacheTTLAndRebuild 钉住读缓存的 SystemConfig 语义：
//   - expireAfterWrite 到期后重新查库（多副本改配置的跨实例兜底）；
//   - ConfigureReadCache 换新实例（对齐上游 registerCustomCache，旧条目全丢）；
//   - 非正参数回退默认（5 分钟 / 50）。
func TestReadCacheTTLAndRebuild(t *testing.T) {
	d := newSysconfTestDB(t)
	s := New(d)
	if err := s.Set("ConfigLogin", "t", "t", map[string]any{"sessionTimeoutInMinutes": 45}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	queries := countSystemConfigQueries(t, d)

	s.ConfigureReadCache(20*time.Millisecond, 50)
	queries.Store(0)
	_, _, _ = s.GetRaw("ConfigLogin")
	_, _, _ = s.GetRaw("ConfigLogin")
	if got := queries.Load(); got != 1 {
		t.Fatalf("TTL 内应命中: queries=%d, want 1", got)
	}
	time.Sleep(80 * time.Millisecond)
	_, _, _ = s.GetRaw("ConfigLogin")
	if got := queries.Load(); got != 2 {
		t.Fatalf("TTL 到期应重新查库: queries=%d, want 2", got)
	}

	s.ConfigureReadCache(time.Minute, 7)
	if ttl, max := s.ReadCacheParams(); ttl != time.Minute || max != 7 {
		t.Fatalf("参数未生效: ttl=%v max=%d", ttl, max)
	}
	queries.Store(0)
	_, _, _ = s.GetRaw("ConfigLogin")
	if got := queries.Load(); got != 1 {
		t.Fatalf("换实例后旧条目应丢失: queries=%d, want 1", got)
	}

	s.ConfigureReadCache(0, 0)
	if ttl, max := s.ReadCacheParams(); ttl != 5*time.Minute || max != 50 {
		t.Fatalf("非正参数应回退默认: ttl=%v max=%d", ttl, max)
	}
}

// TestLoadObjectCacheSemantics 钉住对象级缓存（对齐上游 @Cacheable 缓存对象）：
// 命中返回同一指针；Invalidate 与 TTL 到期都会重建（读到新值）。
func TestLoadObjectCacheSemantics(t *testing.T) {
	d := newSysconfTestDB(t)
	s := New(d)
	if err := s.Set("ConfigMcp", "t", "t", map[string]any{"rateLimitPerUser": 42}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	first := s.LoadMcp()
	if first.RateLimitPerUser != 42 {
		t.Fatalf("rateLimitPerUser=%d, want 42", first.RateLimitPerUser)
	}
	if again := s.LoadMcp(); again != first {
		t.Fatal("命中对象缓存应返回同一指针（不再重解码）")
	}

	// 写入即 Invalidate ⇒ 重建并读到新值。
	if err := s.Set("ConfigMcp", "t", "t", map[string]any{"rateLimitPerUser": 43}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	second := s.LoadMcp()
	if second == first || second.RateLimitPerUser != 43 {
		t.Fatalf("Invalidate 后应重建: same=%v value=%d", second == first, second.RateLimitPerUser)
	}

	// ConfigureReadCache 重建（对齐 registerCustomCache），旧对象全丢。
	s.ConfigureReadCache(20*time.Millisecond, 50)
	third := s.LoadMcp()
	if third == second {
		t.Fatal("换实例后对象缓存应重建")
	}
	// TTL 到期 ⇒ 重新装载。
	time.Sleep(80 * time.Millisecond)
	fourth := s.LoadMcp()
	if fourth == third {
		t.Fatal("TTL 到期后应重新装载对象")
	}
	if fourth.RateLimitPerUser != 43 {
		t.Fatalf("重载后值不对: %d", fourth.RateLimitPerUser)
	}
}
