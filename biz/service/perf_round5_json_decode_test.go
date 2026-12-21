package service

// 保序 JSON 解码性能钉测（2026-12-21 第五轮）：
//   - 新直接字节解析与旧 json.Decoder.Token 实现逐值差分（含尾随内容/转义/错误）
//   - 基准对比两者

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

func legacyDecodeJSONValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		m := orderedmap.New()
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, err
			}
			val, err := legacyDecodeJSONValue(dec)
			if err != nil {
				return nil, err
			}
			m.Put(key, val)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return m, nil
	case '[':
		arr := make([]any, 0, 8)
		for dec.More() {
			val, err := legacyDecodeJSONValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return arr, nil
	default:
		return nil, err
	}
}

func legacyDecodeJSONPreserveOrder(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	return legacyDecodeJSONValue(dec)
}

func TestDecodeJSONPreserveOrderMatchesLegacy(t *testing.T) {
	cases := []string{
		// 合法基础
		`{}`, `[]`, `null`, `true`, `false`, `0`, `-0`, `123`, `-12.5e+3`, `"str"`,
		` {"z":1,"a":2} `, `{"m":[{"y":1,"x":2},3.25,"s",true,null]}`,
		`{"big":12345678901234567890,"neg":-9223372036854775808}`,
		`{"nested":{"c":1,"b":{"z":9,"y":8},"a":[]}}`,
		`{"dup":1,"x":2,"dup":3}`,
		`{"esc":"a\"b\\c\n\t\r\b\f\/\u0000\u001f"}`,
		`{"cn":"中文","emoji":"\ud83d\ude00","ls":"\u2028\u2029"}`,
		`{"a":1} trailing ignored`,
		`[1,2] extra`,
		"{\"raw\":\"bad\xffbyte\"}",
		"{\"ctrl\":\"a\x01b\"}",
		// 坏 JSON（双方都应报错）
		``, `   `, `{`, `[`, `{"a":}`, `[1,]`, `{"a":1,}`,
		`01`, `1.`, `1e`, `-`, `"unterminated`,
		`{"a":1 "b":2}`, `{"a" 1}`, `nul`, `tru`, `fals`,
		`{"a":"\x"}`, `{"a":"\u12"}`, `{"a":"\ud83d"}`,
		`{"a":1}x{`, `[1 2]`, `{"a":01}`, `{"a":1.}`, `{"a":1e+}`,
	}
	for _, in := range cases {
		got, gotErr := decodeJSONPreserveOrder([]byte(in))
		want, wantErr := legacyDecodeJSONPreserveOrder([]byte(in))
		if (gotErr != nil) != (wantErr != nil) {
			t.Fatalf("输入 %q 错误不一致: newErr=%v legacyErr=%v", in, gotErr, wantErr)
		}
		if gotErr != nil {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(want)
			t.Fatalf("输入 %q 结果不一致: \n new=%s\nold=%s", in, gj, wj)
		}
	}
}

func BenchmarkDecodeJSONPreserveOrderPod(b *testing.B) {
	body := []byte(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"pod-0","namespace":"default","uid":"uid-0","resourceVersion":"12345","creationTimestamp":"2026-01-01T00:00:00Z","labels":{"app":"demo","pod-template-hash":"abc123"},"annotations":{"kubectl.kubernetes.io/restartedAt":"2026-01-01T00:00:00Z"}},"spec":{"containers":[{"name":"app","image":"nginx:1.27","ports":[{"containerPort":80}],"env":[{"name":"MODE","value":"prod"},{"name":"LOG_LEVEL","value":"info"}],"resources":{"limits":{"cpu":"500m","memory":"256Mi"}}},{"name":"sidecar","image":"envoy:1.30","ports":[{"containerPort":15001}]}],"nodeName":"node-1","restartPolicy":"Always"},"status":{"phase":"Running","podIP":"10.0.0.5","conditions":[{"type":"Ready","status":"True","lastTransitionTime":"2026-01-01T00:00:01Z"},{"type":"ContainersReady","status":"True","lastTransitionTime":"2026-01-01T00:00:01Z"}],"containerStatuses":[{"name":"app","ready":true,"restartCount":0,"state":{"running":{"startedAt":"2026-01-01T00:00:00Z"}}},{"name":"sidecar","ready":true,"restartCount":0,"state":{"running":{"startedAt":"2026-01-01T00:00:00Z"}}}]}}`)
	b.Run("legacy-token", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := legacyDecodeJSONPreserveOrder(body); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("direct-bytes", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := decodeJSONPreserveOrder(body); err != nil {
				b.Fatal(err)
			}
		}
	})
}
