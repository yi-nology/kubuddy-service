package service

// 议题 2 的服务端单测：GET /api/auth.kuboard.cn/v4/authority-option 的**顶层键集**。
//
// 上游真相源：
//   - cn/kuboard/auth/AuthorityOptionController.java:63
//     `response.setWarnings(result.getWarnings());`
//     ⇒ 该端点的顶层**必须**有 warnings 键；
//   - cn/kuboard/auth/model/KuboardAuthorityOptionResult.java:9
//     `private List<String> warnings = new ArrayList<>();`
//     ⇒ 默认空数组 ⇒ 值为 []（键不能缺席）；
//   - 同一控制器的 catalog 端点（AuthorityOptionController.java:85 起）
//     只 `KuboardResponse.success(...)`、**没有** setWarnings
//     ⇒ **没有** warnings 键（Jackson NON_NULL）。
//
// ⚠️ 819 契约门比的就是顶层键集 ⇒ 「其它端点不多出 warnings 键」必须成立。

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// envelopeTopLevelKeys 取响应体顶层键集（排序后）。
func envelopeTopLevelKeys(t *testing.T, body []byte) []string {
	t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("解析信封失败: %v (body=%s)", err, body)
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestAuthorityOptionEnvelopeWarnings 钉住 authority-option 的顶层键集与 warnings 值。
func TestAuthorityOptionEnvelopeWarnings(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncData{})
	s := &Services{DB: d}

	c := newFixCtx(http.MethodGet, "/api/auth.kuboard.cn/v4/authority-option?type=kuboard")
	s.getAuthorityOptions(context.Background(), c, &auth.AuthorityOptionControllerGetAuthorityOptionsReq{Type: "kuboard"})

	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	keys := envelopeTopLevelKeys(t, c.Response.Body())
	want := []string{"code", "data", "timestamp", "warnings"}
	if len(keys) != len(want) {
		t.Fatalf("顶层键集 = %v, want %v (body=%s)", keys, want, c.Response.Body())
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("顶层键集 = %v, want %v (body=%s)", keys, want, c.Response.Body())
		}
	}
	// warnings 必须存在且是**空数组**（上游默认空 ArrayList）
	var env struct {
		Warnings *[]string `json:"warnings"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析信封失败: %v", err)
	}
	if env.Warnings == nil {
		t.Fatalf("warnings 键必须出现, body=%s", c.Response.Body())
	}
	if len(*env.Warnings) != 0 {
		t.Fatalf("warnings = %v, want 空数组", *env.Warnings)
	}
}

// TestOtherEndpointsHaveNoWarningsKey 钉住「只有显式 setWarnings 的端点才有该键」。
//
// 上游对照：AuthorityOptionController 的 catalog 端点没有 setWarnings ⇒ 无 warnings 键。
func TestOtherEndpointsHaveNoWarningsKey(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncData{})
	s := &Services{DB: d}

	c := newFixCtx(http.MethodGet, "/api/auth.kuboard.cn/v4/authority-option/catalog?type=kuboard")
	s.getAuthorityCatalog(context.Background(), c, &auth.AuthorityOptionControllerGetAuthorityCatalogReq{Type: "kuboard"})

	if got := c.Response.StatusCode(); got != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}
	for _, k := range envelopeTopLevelKeys(t, c.Response.Body()) {
		if k == "warnings" {
			t.Fatalf("未 setWarnings 的端点不得多出 warnings 键, body=%s", c.Response.Body())
		}
	}
}
