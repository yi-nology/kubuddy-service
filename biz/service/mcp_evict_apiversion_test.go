package service

// evict apiVersion 走 capability 门的钉测（台账：eviction body apiVersion 硬编码偏差）。
//
// 原版证据：NodeTools.java:243-246 detectApiVersion = 门 apiVersion(clusterId,
// "policy", "Eviction") 非空取值、空则 fallback policy/v1beta1；NodeTools.java:280
// evict URL 固定 /api/v1/namespaces/{ns}/pods/{pod}/eviction（apiVersion 只进
// body 不进 URL）；:141 drain_node 同样先 detectApiVersion 再逐 Pod 复用。
//
// 断言口径：门三态（policy/v1 / policy/v1beta1 / 空）→ 请求体 apiVersion 逐字、
// URL 逐字、summary/data 的 apiVersion 逐字；另钉 dryRun 也走门探测且不发请求。

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestMcpEvictApiVersionFromGate 钉住门三态 → eviction body/URL/summary。
func TestMcpEvictApiVersionFromGate(t *testing.T) {
	cases := []struct {
		name      string
		gateValue any // nil ⇒ 门 MISS（resolve 返回 nil）
		wantVer   string
	}{
		{name: "门返回policyv1", gateValue: "policy/v1", wantVer: "policy/v1"},
		{name: "门返回policyv1beta1", gateValue: "policy/v1beta1", wantVer: "policy/v1beta1"},
		{name: "门MISS空值fallback", gateValue: nil, wantVer: "policy/v1beta1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newPlanSecServices(t)
			if err := s.DB.AutoMigrate(
				&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
				&db.TableGroupRole{}, &db.TableUserGroup{},
			); err != nil {
				t.Fatalf("补建表失败: %v", err)
			}
			var gotURI, gotBody string
			fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				gotURI = r.URL.Path
				b, _ := io.ReadAll(r.Body)
				gotBody = string(b)
				w.WriteHeader(http.StatusCreated)
			})
			fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
			fixGrantScope(t, s.DB, "u1", "namespace", "c1", "default",
				"{\"rules\":[{\"apiGroup\":\"policy\",\"resource\":\"Eviction\",\"verbs\":[\"create\"]}]}")
			if tc.gateValue == nil {
				setGateResolve(t, func(*Services, string, string) *capabilityEntry { return nil })
			} else {
				v := tc.gateValue
				setGateResolve(t, func(*Services, string, string) *capabilityEntry {
					return &capabilityEntry{Name: "policy.eviction", Decision: "STATIC_TABLE", Value: v}
				})
			}

			user := secUser("u1")
			c := newFixCtx(http.MethodPost, "/mcp")
			out, err := mcpEvictPod(c, user, map[string]any{
				"clusterId": "c1", "namespace": "default", "podName": "nginx-1",
			})
			if err != nil {
				t.Fatalf("evict_pod error: %v", err)
			}
			text := mcpContentText(out)
			if !strings.Contains(text, "evicted (apiVersion "+tc.wantVer+")") {
				t.Errorf("summary apiVersion 不符: %s", text)
			}
			if !strings.Contains(text, "\"apiVersion\":\""+tc.wantVer+"\"") {
				t.Errorf("data apiVersion 不符: %s", text)
			}
			// URL 形态逐字对齐原版 NodeTools:280（apiVersion 不进 URL）
			if gotURI != "/api/v1/namespaces/default/pods/nginx-1/eviction" {
				t.Errorf("URL = %q, want /api/v1/namespaces/default/pods/nginx-1/eviction", gotURI)
			}
			// body 必须带 metadata（原版 NodeTools.evictPodInternal:266-270）：
			// 只带 apiVersion+kind 时对象归属丢失，审计里查不到是哪个 Pod。
			wantBody := "{\"apiVersion\":\"" + tc.wantVer + "\",\"kind\":\"Eviction\"," +
				"\"metadata\":{\"name\":\"nginx-1\",\"namespace\":\"default\"}}"
			if gotBody != wantBody {
				t.Errorf("eviction body = %q, want %q", gotBody, wantBody)
			}
		})
	}
}

// TestMcpEvictApiVersionDryRunProbesGate 钉住 dryRun：门要被问，**eviction 请求
// 也必须真打**（带 ?dryRun=All）。
//
// 早前 Go 侧 dryRun 在本地跳过请求 —— 那会让 PDB 拒绝、准入 webhook 拒绝全部
// 漏检，「预演」变成假绿。原版 NodeTools.evictPodInternal:281 是照发并挂
// ?dryRun=All，这里按原版钉住。
func TestMcpEvictApiVersionDryRunProbesGate(t *testing.T) {
	s := newPlanSecServices(t)
	if err := s.DB.AutoMigrate(
		&db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
		&db.TableGroupRole{}, &db.TableUserGroup{},
	); err != nil {
		t.Fatalf("补建表失败: %v", err)
	}
	reqs := 0
	var gotQuery string
	fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		reqs++
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusCreated)
	})
	fixInsertCluster(t, s.DB, "c1", "c1", fake.URL)
	fixGrantScope(t, s.DB, "u1", "namespace", "c1", "default",
		"{\"rules\":[{\"apiGroup\":\"policy\",\"resource\":\"Eviction\",\"verbs\":[\"create\"]}]}")
	setGateResolve(t, func(*Services, string, string) *capabilityEntry {
		return &capabilityEntry{Name: "policy.eviction", Decision: "STATIC_TABLE", Value: "policy/v1"}
	})

	out, err := mcpEvictPod(newFixCtx(http.MethodPost, "/mcp"), secUser("u1"), map[string]any{
		"clusterId": "c1", "namespace": "default", "podName": "nginx-1", "dryRun": true,
	})
	if err != nil {
		t.Fatalf("dryRun evict_pod error: %v", err)
	}
	text := mcpContentText(out)
	if !strings.Contains(text, "evicted (apiVersion policy/v1) (dryRun)") {
		t.Errorf("dryRun summary 应带门探测出的 apiVersion: %s", text)
	}
	if reqs != 1 {
		t.Errorf("dryRun 必须真发一次 eviction 请求, got %d", reqs)
	}
	if !strings.Contains(gotQuery, "dryRun=All") {
		t.Errorf("dryRun 请求必须带 ?dryRun=All, got %q", gotQuery)
	}
}
