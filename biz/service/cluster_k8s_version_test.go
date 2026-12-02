package service

import (
	"fmt"
	"strings"
	"testing"
)

// 上游实测矩阵（原版实例 + 两侧同构假集群行，2026-12-02）。
//
// 真相源：
//   - cn/kuboard/utils/KbObjectMapper.java:27-38（readObject 的失败语义）
//   - cn/kuboard/cluster/ClusterService.java:472-474（populate 不吞异常 ⇒ 500）
//   - cn/kuboard/cluster/cache/SelectorService.java:186-198（parseGitVersion 吞异常 ⇒ 200）
//   - cn/kuboard/diagnostics/DiagnosticsService.java:791-803（gitVersionOf 吞异常 ⇒ null）
func TestSelectClusterVersionMatrix(t *testing.T) {
	cases := []struct {
		name    string
		raw     *string
		version string
		ok      bool
	}{
		{name: "NULL 列", raw: nil, ok: false},
		{name: "空串", raw: strPtr(""), ok: false},
		{name: "字面 null", raw: strPtr("null"), ok: false},
		{name: "非法 JSON", raw: strPtr("not-json"), ok: false},
		{name: "顶层数字", raw: strPtr("123"), ok: false},
		{name: "顶层字符串", raw: strPtr("\"abc\""), ok: false},
		{name: "顶层布尔", raw: strPtr("true"), ok: false},
		{name: "顶层数组", raw: strPtr("[1,2]"), ok: false},
		{name: "未知键", raw: strPtr("{\"unknownKey\":1}"), ok: false},
		{name: "无 gitVersion", raw: strPtr("{\"major\":1,\"minor\":2.5}"), ok: false},
		{name: "gitVersion 为 null", raw: strPtr("{\"gitVersion\":null}"), ok: false},
		{name: "gitVersion 是数组", raw: strPtr("{\"gitVersion\":[1,2]}"), ok: false},
		{name: "gitVersion 是对象", raw: strPtr("{\"gitVersion\":{\"a\":1}}"), ok: false},
		{name: "正常", raw: strPtr("{\"gitVersion\":\"v1.29.0\"}"), version: "v1.29.0", ok: true},
		{name: "空版本串", raw: strPtr("{\"gitVersion\":\"\"}"), version: "", ok: true},
		{name: "数值强转字符串", raw: strPtr("{\"gitVersion\":123}"), version: "123", ok: true},
		{name: "布尔强转字符串", raw: strPtr("{\"gitVersion\":true}"), version: "true", ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := selectClusterVersion(tc.raw)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (version=%q)", ok, tc.ok, got)
			}
			if ok && got != tc.version {
				t.Errorf("version = %q, want %q", got, tc.version)
			}
		})
	}
}

// TestSelectClusterVersionNeverFails 钉住「坏数据不让端点 500」：
// 上游 parseGitVersion catch 掉全部异常 ⇒ select-cluster 永远 200。
func TestSelectClusterVersionNeverFails(t *testing.T) {
	for _, raw := range []string{"not-json", "123", "\"abc\"", "true", "[1,2]", "null", "", "{\"gitVersion\":[1,2]}"} {
		v := raw
		if _, ok := selectClusterVersion(&v); ok {
			t.Errorf("%q 竟解析出了版本", raw)
		}
	}
}

// TestClusterK8sVersionPayloadMatrix 钉住 cluster 列表/详情路径的
// populateKuboardCluster 语义（**不吞异常** ⇒ 500 + Jackson 文案）。
func TestClusterK8sVersionPayloadMatrix(t *testing.T) {
	cases := []struct {
		name      string
		raw       *string
		wantErr   bool
		wantKeys  []string
		wantValue map[string]string
	}{
		{name: "NULL 列 ⇒ 空对象", raw: nil, wantKeys: []string{}},
		{name: "字面 null ⇒ 键缺席", raw: strPtr("null")},
		{name: "空串 ⇒ 500", raw: strPtr(""), wantErr: true},
		{name: "非法 JSON ⇒ 500", raw: strPtr("not-json"), wantErr: true},
		{name: "顶层数字 ⇒ 500", raw: strPtr("123"), wantErr: true},
		{name: "顶层字符串 ⇒ 500", raw: strPtr("\"abc\""), wantErr: true},
		{name: "顶层布尔 ⇒ 500", raw: strPtr("true"), wantErr: true},
		{name: "顶层数组 ⇒ 500", raw: strPtr("[1,2]"), wantErr: true},
		{name: "未知键 ⇒ 空对象", raw: strPtr("{\"unknownKey\":1}"), wantKeys: []string{}},
		{name: "null 字段 ⇒ 空对象", raw: strPtr("{\"gitVersion\":null}"), wantKeys: []string{}},
		{
			name: "正常", raw: strPtr("{\"gitVersion\":\"v1.29.0\"}"),
			wantKeys:  []string{"gitVersion"},
			wantValue: map[string]string{"gitVersion": "v1.29.0"},
		},
		{
			name: "多键按声明序", raw: strPtr("{\"minor\":\"2.5\",\"major\":\"1\"}"),
			wantKeys:  []string{"major", "minor"},
			wantValue: map[string]string{"major": "1", "minor": "2.5"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := clusterK8sVersionPayload(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望 500，实际无错")
				}
				if !strings.Contains(err.Error(), "[Source: REDACTED") {
					t.Errorf("错误文案缺 Jackson 源码位置后缀: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("不该报错: %v", err)
			}
			if tc.raw != nil && *tc.raw == "null" {
				if payload != nil {
					t.Fatalf("字面 null ⇒ 键应缺席，实际 %v", payload)
				}
				return
			}
			m, ok := payload.(interface{ Len() int })
			if !ok {
				t.Fatalf("载荷类型异常: %T", payload)
			}
			if m.Len() != len(tc.wantKeys) {
				t.Errorf("键数 = %d, want %d", m.Len(), len(tc.wantKeys))
			}
			getter, ok := payload.(interface {
				Get(string) (any, bool)
			})
			if !ok {
				t.Fatalf("载荷类型异常: %T", payload)
			}
			for k, v := range tc.wantValue {
				got, _ := getter.Get(k)
				if got != v {
					t.Errorf("%s = %v, want %v", k, got, v)
				}
			}
		})
	}
}

// TestClusterK8sVersionPayloadJacksonMessages 钉住 500 时的 Jackson 文案
// （逐字对齐上游实测，2026-12-02）。
func TestClusterK8sVersionPayloadJacksonMessages(t *testing.T) {
	const src = "[Source: REDACTED (`StreamReadFeature.INCLUDE_SOURCE_IN_LOCATION` disabled); line: %d, column: %d]"
	cases := []struct {
		raw  string
		want string
	}{
		{
			raw:  "",
			want: "No content to map due to end-of-input\n at [Source: REDACTED (`StreamReadFeature.INCLUDE_SOURCE_IN_LOCATION` disabled); line: 1]",
		},
		{
			raw:  "not-json",
			want: "Unrecognized token 'not': was expecting (JSON String, Number, Array, Object or token 'null', 'true' or 'false')\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "  not-json",
			want: "Unrecognized token 'not': was expecting (JSON String, Number, Array, Object or token 'null', 'true' or 'false')\n at " + fmt.Sprintf(src, 1, 3),
		},
		{
			raw:  "123",
			want: "Cannot construct instance of `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` (although at least one Creator exists): no int/Int-argument constructor/factory method to deserialize from Number value (123)\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "3000000000",
			want: "Cannot construct instance of `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` (although at least one Creator exists): no long/Long-argument constructor/factory method to deserialize from Number value (3000000000)\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "12345678901234567890",
			want: "Cannot construct instance of `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` (although at least one Creator exists): no BigInteger-argument constructor/factory method to deserialize from Number value (12345678901234567890)\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "2.5",
			want: "Cannot construct instance of `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` (although at least one Creator exists): no double/Double-argument constructor/factory method to deserialize from Number value (2.5)\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "\"abc\"",
			want: "Cannot construct instance of `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` (although at least one Creator exists): no String-argument constructor/factory method to deserialize from String value ('abc')\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "true",
			want: "Cannot construct instance of `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` (although at least one Creator exists): no boolean/Boolean-argument constructor/factory method to deserialize from boolean value (true)\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "[1,2]",
			want: "Cannot deserialize value of type `cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion` from Array value (token `JsonToken.START_ARRAY`)\n at " + fmt.Sprintf(src, 1, 1),
		},
		{
			raw:  "{\"gitVersion\":[1,2]}",
			want: "Cannot deserialize value of type `java.lang.String` from Array value (token `JsonToken.START_ARRAY`)\n at " + fmt.Sprintf(src, 1, 15) + " (through reference chain: cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion[\"gitVersion\"])",
		},
		{
			raw:  "{\"gitVersion\":{\"a\":1}}",
			want: "Cannot deserialize value of type `java.lang.String` from Object value (token `JsonToken.START_OBJECT`)\n at " + fmt.Sprintf(src, 1, 15) + " (through reference chain: cn.kuboard.cluster.model.KuboardClusterCacheK8sVersion[\"gitVersion\"])",
		},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			raw := tc.raw
			_, err := clusterK8sVersionPayload(&raw)
			if err == nil {
				t.Fatalf("期望报错")
			}
			if err.Error() != tc.want {
				t.Errorf("文案不符:\n got  = %q\n want = %q", err.Error(), tc.want)
			}
		})
	}
}

// TestDiagnosticsGitVersionNeverFails 钉住 diagnostics 侧的吞异常语义。
func TestDiagnosticsGitVersionNeverFails(t *testing.T) {
	for _, raw := range []string{"not-json", "123", "null", "", "{\"gitVersion\":[1,2]}"} {
		v := raw
		if got := diagnosticsGitVersion(&v); got != nil {
			t.Errorf("%q ⇒ %v, want nil", raw, *got)
		}
	}
	good := "{\"gitVersion\":\"v1.29.0\"}"
	got := diagnosticsGitVersion(&good)
	if got == nil || *got != "v1.29.0" {
		t.Errorf("正常值解析错: %v", got)
	}
}
