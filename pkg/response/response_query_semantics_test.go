package response

// 议题 2 的单测：信封的 warnings 键语义。
//
// 上游真相源：
//   - cn/kuboard/model/KuboardResponse.java:19 `private List<String> warnings;`
//     ⇒ Jackson 全局 NON_NULL ⇒ **没 setWarnings 的端点没有这个键**；
//   - cn/kuboard/auth/AuthorityOptionController.java:63 `response.setWarnings(result.getWarnings());`
//   - cn/kuboard/auth/model/KuboardAuthorityOptionResult.java:9
//     `private List<String> warnings = new ArrayList<>();`
//     ⇒ 该端点的 warnings 默认是**空数组** ⇒ 键必须出现且值为 []。
//
// ⚠️ Go 的 omitempty 对**空切片**会整个省略 ⇒ 必须用指针（*[]string）。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// TestResponseWarningsKeySemantics 表驱动钉住 warnings 键的三种形态。
func TestResponseWarningsKeySemantics(t *testing.T) {
	cases := []struct {
		name    string
		resp    Response
		wantHas bool
		wantVal string
	}{
		{
			name:    "普通成功响应 ⇒ 无 warnings 键",
			resp:    Success(map[string]any{"a": 1}),
			wantHas: false,
		},
		{
			name:    "带 warnings（nil ⇒ 空数组）⇒ 键出现且为 []",
			resp:    SuccessWithWarnings(map[string]any{"a": 1}, nil),
			wantHas: true,
			wantVal: `"warnings":[]`,
		},
		{
			name:    "带 warnings（非空）⇒ 键出现且为数组",
			resp:    SuccessWithWarnings(map[string]any{"a": 1}, []string{"模板集群不可达"}),
			wantHas: true,
			wantVal: `"warnings":["模板集群不可达"]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.resp)
			if err != nil {
				t.Fatalf("序列化失败: %v", err)
			}
			body := string(raw)
			has := strings.Contains(body, `"warnings"`)
			if has != tc.wantHas {
				t.Fatalf("warnings 键存在性 = %v, want %v (body=%s)", has, tc.wantHas, body)
			}
			if tc.wantHas && !strings.Contains(body, tc.wantVal) {
				t.Fatalf("body = %s, want 含 %s", body, tc.wantVal)
			}
		})
	}
}

// TestResponseWarningsKeyOrder 对齐 Jackson 的声明序：
// KuboardResponse 把 warnings 声明在 timestamp **之后** ⇒ 序列化序里 warnings 是最后一个键。
func TestResponseWarningsKeyOrder(t *testing.T) {
	raw, err := json.Marshal(SuccessWithWarnings(1, []string{"w"}))
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	body := string(raw)
	tsIdx := strings.Index(body, `"timestamp"`)
	warnIdx := strings.Index(body, `"warnings"`)
	if tsIdx < 0 || warnIdx < 0 {
		t.Fatalf("body = %s, want 同时含 timestamp 与 warnings", body)
	}
	if warnIdx < tsIdx {
		t.Fatalf("warnings 必须排在 timestamp 之后（Jackson 声明序），body = %s", body)
	}
}

// TestOKEnvelopeWarnings 钉住「写回 Hertz 上下文」这条真实路径：
// OK ⇒ 无 warnings 键；OKWithWarnings ⇒ 有 warnings 键（空数组也必须有）。
func TestOKEnvelopeWarnings(t *testing.T) {
	c := app.NewContext(0)
	OK(c, map[string]any{"a": 1})
	if body := string(c.Response.Body()); strings.Contains(body, `"warnings"`) {
		t.Fatalf("OK 不得吐 warnings 键, body=%s", body)
	}

	c2 := app.NewContext(0)
	OKWithWarnings(c2, map[string]any{"a": 1}, nil)
	body := string(c2.Response.Body())
	if !strings.Contains(body, `"warnings":[]`) {
		t.Fatalf("OKWithWarnings 必须吐 \"warnings\":[], body=%s", body)
	}
}
