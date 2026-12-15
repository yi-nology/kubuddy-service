package service

// ISSUE-099（2026-12-15 复测确认仍成立）：
//
// 原版 AuthorityOptionService 对 cluster / namespace 作用域会从集群 discovery
// （/api/v1、/apis/、/apis/{groupVersion}）动态拼 KuboardAuthorityOption 列表；
// 有 clusterIds 参数就用参数里的集群，否则从 cache_health_status='ready' 的集群里
// 按 update_time DESC, id ASC 选模板（最多试 3 个），全不可达返回空 + warnings，
// 全库无 ready 集群才回落 jar 内置 JSON 快照。
//
// 复刻此前 cluster / namespace 恒返回内置旧版 JSON ⇒ 线上缺 gateway / VAP / CRD 等
// 资源（实测原版 77/79 叶子 vs 复刻 17/25），授权树看不到「定制资源」整组。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

var authDiscSeq atomic.Int64

func newAuthDiscServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:authdisc_%d?mode=memory&cache=shared", authDiscSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d}
}

// newAuthDiscServer 起一个假集群 discovery 服务。
//   - /api/v1：nodes（cluster 级）/ pods（namespace 级）；nodes 的 verbs 故意乱序且含
//     watch/patch/deletecollection，用来钉 sortVerbs 的固定输出序；
//   - /apis/：apps / gateway.networking.k8s.io / flowcontrol.apiserver.k8s.io；
//   - apps/v1：deployments（namespace 级）；
//   - gateway.../v1：gatewayclasses（cluster 级，带 shortNames/categories/storageVersionHash）；
//   - flowcontrol.../v1beta2：flowschemas（namespace 级）。
func newAuthDiscServer(t *testing.T, fail bool) *httptest.Server {
	t.Helper()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "unreachable", http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/api/v1":
			write(w, map[string]any{
				"groupVersion": "v1",
				"resources": []any{
					map[string]any{"name": "nodes", "singularName": "node", "namespaced": false, "kind": "Node",
						"verbs":              []string{"watch", "patch", "delete", "deletecollection", "update", "create", "list", "get"},
						"storageVersionHash": "abc123=", "shortNames": []string{"no"}},
					map[string]any{"name": "pods", "singularName": "pod", "namespaced": true, "kind": "Pod",
						"verbs": []string{"list", "get"}, "shortNames": []string{"po"}, "categories": []string{"all"}},
				},
			})
		case "/apis/":
			write(w, map[string]any{
				"groups": []any{
					map[string]any{"name": "apps", "preferredVersion": map[string]any{"groupVersion": "apps/v1"}},
					map[string]any{"name": "gateway.networking.k8s.io", "preferredVersion": map[string]any{"groupVersion": "gateway.networking.k8s.io/v1"}},
					map[string]any{"name": "flowcontrol.apiserver.k8s.io", "preferredVersion": map[string]any{"groupVersion": "flowcontrol.apiserver.k8s.io/v1beta2"}},
				},
			})
		case "/apis/apps/v1":
			write(w, map[string]any{
				"groupVersion": "apps/v1",
				"resources": []any{
					map[string]any{"name": "deployments", "singularName": "deployment", "namespaced": true, "kind": "Deployment",
						"verbs": []string{"list", "get", "watch", "create", "update", "patch", "delete"}, "shortNames": []string{"deploy"}},
					map[string]any{"name": "controllerrevisions", "singularName": "controllerrevision", "namespaced": true, "kind": "ControllerRevision",
						"verbs": []string{"list", "get"}},
				},
			})
		case "/apis/gateway.networking.k8s.io/v1":
			write(w, map[string]any{
				"groupVersion": "gateway.networking.k8s.io/v1",
				"resources": []any{
					map[string]any{"name": "gatewayclasses", "singularName": "gatewayclass", "namespaced": false, "kind": "GatewayClass",
						"verbs":              []string{"list", "get", "create", "update", "delete", "patch"},
						"storageVersionHash": "YwVCumQdey0=", "shortNames": []string{"gc"}, "categories": []string{"gateway-api"}},
				},
			})
		case "/apis/flowcontrol.apiserver.k8s.io/v1beta2":
			write(w, map[string]any{
				"groupVersion": "flowcontrol.apiserver.k8s.io/v1beta2",
				"resources": []any{
					map[string]any{"name": "flowschemas", "singularName": "flowschema", "namespaced": true, "kind": "FlowSchema",
						"verbs": []string{"get", "list", "create", "update", "delete"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func seedAuthDiscCluster(t *testing.T, s *Services, id, name, url string, ready bool, upd time.Time, k8sVer string) {
	t.Helper()
	st := "unknown"
	if ready {
		st = "ready"
	}
	row := db.TableCluster{
		ID: id, Name: name, ImportType: "token", ImportSecretInfo: "tok",
		APIServerURL: url, APIServerSkipVerifyHostname: true,
		CacheHealthStatus: &st, UpdateTime: upd,
	}
	if k8sVer != "" {
		row.CacheK8sVersion = &k8sVer
	}
	if err := s.DB.Create(&row).Error; err != nil {
		t.Fatalf("写入集群 %s 失败: %v", id, err)
	}
}

func findAuthOption(opt []*authAuthorityOption, group string) *authAuthorityOption {
	for _, o := range opt {
		if o.Group == group {
			return o
		}
	}
	return nil
}

func TestAuthAuthorityOptionsDynamicDiscovery(t *testing.T) {
	s := newAuthDiscServices(t)
	srv := newAuthDiscServer(t, false)
	seedAuthDiscCluster(t, s, "disc-c1", "disc-c1", srv.URL, true, time.Now(), `{"gitVersion":"v1.32.5+k3s1"}`)

	// ---- cluster 作用域（显式 clusterIds）：只要非 namespaced 资源 ----
	opts, warns, err := s.authAuthorityOptions("cluster", true, []string{"disc-c1"})
	if err != nil {
		t.Fatalf("cluster options err: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("显式 clusterIds 不应有 warnings，得到 %v", warns)
	}
	apiOpt := findAuthOption(opts, "api")
	if apiOpt == nil || apiOpt.GroupVersion != "v1" || len(apiOpt.Resources) != 1 || apiOpt.Resources[0].Name != "nodes" {
		t.Fatalf("api 组应只剩 cluster 级 nodes：%+v", apiOpt)
	}
	nodes := apiOpt.Resources[0]
	if nodes.GroupName != "api" {
		t.Fatalf("nodes.groupName = %q, want api", nodes.GroupName)
	}
	// verbs 固定输出序：get,list,create,update,delete（watch/patch/deletecollection 折叠）
	if got := strings.Join(nodes.Verbs, ","); got != "get,list,create,update,delete" {
		t.Fatalf("nodes.verbs = %q, want get,list,create,update,delete", got)
	}
	if nodes.ShortNames == nil || len(nodes.ShortNames) != 1 || nodes.ShortNames[0] != "no" {
		t.Fatalf("nodes.shortNames = %v", nodes.ShortNames)
	}
	if findAuthOption(opts, "apps") != nil {
		t.Fatalf("apps 组只有 namespaced 资源，cluster 作用域不应出现")
	}
	gw := findAuthOption(opts, "gateway.networking.k8s.io")
	if gw == nil || len(gw.Resources) != 1 || gw.Resources[0].Name != "gatewayclasses" {
		t.Fatalf("gateway 组应包含 gatewayclasses：%+v", gw)
	}
	if gw.Resources[0].SingularName == nil || *gw.Resources[0].SingularName != "gatewayclass" {
		t.Fatalf("gatewayclasses.singularName = %v", gw.Resources[0].SingularName)
	}
	if gw.Resources[0].StorageVersionHash == nil || *gw.Resources[0].StorageVersionHash != "YwVCumQdey0=" {
		t.Fatalf("gatewayclasses.storageVersionHash = %v", gw.Resources[0].StorageVersionHash)
	}
	if len(gw.Resources[0].Categories) != 1 || gw.Resources[0].Categories[0] != "gateway-api" {
		t.Fatalf("gatewayclasses.categories = %v", gw.Resources[0].Categories)
	}

	// ---- namespace 作用域：只要 namespaced 资源 + 末尾追加 helm KUBOARD_NAMESPACED_RESOURCES ----
	nsOpts, _, err := s.authAuthorityOptions("namespace", true, []string{"disc-c1"})
	if err != nil {
		t.Fatalf("namespace options err: %v", err)
	}
	nsAPI := findAuthOption(nsOpts, "api")
	if nsAPI == nil || len(nsAPI.Resources) != 1 || nsAPI.Resources[0].Name != "pods" {
		t.Fatalf("api 组应只剩 namespaced pods：%+v", nsAPI)
	}
	apps := findAuthOption(nsOpts, "apps")
	if apps == nil || len(apps.Resources) != 2 || apps.Resources[0].Name != "deployments" {
		t.Fatalf("apps 组应包含 deployments/controllerrevisions：%+v", apps)
	}
	if got := strings.Join(apps.Resources[0].Verbs, ","); got != "get,list,create,update,delete" {
		t.Fatalf("deployments.verbs = %q, want get,list,create,update,delete", got)
	}
	if findAuthOption(nsOpts, "gateway.networking.k8s.io") != nil {
		t.Fatalf("gateway 组只有 cluster 级资源，namespace 作用域不应出现")
	}
	flow := findAuthOption(nsOpts, "flowcontrol.apiserver.k8s.io")
	if flow == nil || flow.GroupVersion != "flowcontrol.apiserver.k8s.io/v1beta2" {
		// 显式 clusterIds 分支：原版 versionCluster=null ⇒ 不做 flowcontrol 版本改写。
		t.Fatalf("显式 clusterIds 分支不应改写 flowcontrol groupVersion：%+v", flow)
	}
	last := nsOpts[len(nsOpts)-1]
	if last.Group != "helm.kuboard.cn" || len(last.Resources) == 0 || last.Resources[0].Name != "releases" {
		t.Fatalf("namespace 末尾应追加 helm.kuboard.cn 资源：%+v", last)
	}
}

func TestAuthAuthorityOptionsFlowcontrolVersionFilterUsesTemplateCluster(t *testing.T) {
	s := newAuthDiscServices(t)
	srv := newAuthDiscServer(t, false)
	seedAuthDiscCluster(t, s, "disc-fc", "disc-fc", srv.URL, true, time.Now(), `{"gitVersion":"v1.32.5+k3s1"}`)

	opts, _, err := s.authAuthorityOptions("namespace", true, nil)
	if err != nil {
		t.Fatalf("template options err: %v", err)
	}
	flow := findAuthOption(opts, "flowcontrol.apiserver.k8s.io")
	if flow == nil || flow.GroupVersion != "flowcontrol.apiserver.k8s.io/v1" {
		t.Fatalf("模板集群 gitVersion=v1.32.5+k3s1 ⇒ flowcontrol groupVersion 应升到 v1：%+v", flow)
	}

	// 老集群（< v1.30）：保持 discovery 原样 v1beta2。
	s2 := newAuthDiscServices(t)
	seedAuthDiscCluster(t, s2, "disc-fc-old", "disc-fc-old", srv.URL, true, time.Now(), `{"gitVersion":"v1.28.2"}`)
	opts2, _, err := s2.authAuthorityOptions("namespace", true, nil)
	if err != nil {
		t.Fatalf("template options old err: %v", err)
	}
	flow2 := findAuthOption(opts2, "flowcontrol.apiserver.k8s.io")
	if flow2 == nil || flow2.GroupVersion != "flowcontrol.apiserver.k8s.io/v1beta2" {
		t.Fatalf("v1.28 集群不应改写 flowcontrol groupVersion：%+v", flow2)
	}
}

func TestAuthAuthorityOptionsTemplateClusterFallback(t *testing.T) {
	s := newAuthDiscServices(t)
	bad := newAuthDiscServer(t, true)
	good := newAuthDiscServer(t, false)
	now := time.Now()
	// update_time 更新的是坏集群（模板顺序第一），好集群更旧 ⇒ 应回退到好集群并给 warning。
	seedAuthDiscCluster(t, s, "disc-bad", "disc-bad", bad.URL, true, now, "")
	seedAuthDiscCluster(t, s, "disc-good", "disc-good", good.URL, true, now.Add(-time.Minute), "")

	opts, warns, err := s.authAuthorityOptions("cluster", true, nil)
	if err != nil {
		t.Fatalf("template options err: %v", err)
	}
	if findAuthOption(opts, "gateway.networking.k8s.io") == nil {
		t.Fatalf("应回退到可用模板集群拿到 discovery 结果：%+v", opts)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "disc-bad") || !strings.Contains(warns[0], "disc-good") {
		t.Fatalf("应有一条「模板集群 disc-bad 不可达，已改用 disc-good」warning，得到 %v", warns)
	}
}

func TestAuthAuthorityOptionsStaticFallbackWithoutReadyClusters(t *testing.T) {
	s := newAuthDiscServices(t)
	// 只有 error 集群 ⇒ 没有模板集群 ⇒ 回落内置 JSON（原版 jar 快照口径）。
	seedAuthDiscCluster(t, s, "disc-err", "disc-err", "http://127.0.0.1:1", false, time.Now(), "")

	got, warns, err := s.authAuthorityOptions("cluster", true, nil)
	if err != nil {
		t.Fatalf("static fallback err: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("静态回落不应有 warnings：%v", warns)
	}
	var want []*authAuthorityOption
	if err := jsonUnmarshal([]byte(authAuthorityClusterJSON), &want); err != nil {
		t.Fatalf("解析内置 cluster JSON 失败: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("无 ready 集群时应回落内置 JSON（got %d 组 / want %d 组）", len(got), len(want))
	}
}
