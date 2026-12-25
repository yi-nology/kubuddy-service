package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"

	"github.com/yi-nology/kubuddy-service/biz/service"
	gen "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

func TestObserverScopeAndCredential(t *testing.T) {
	now := time.Now()
	token := "obs-" + strings.Repeat("a", 16) + "." + strings.Repeat("b", 64)
	sum := sha256.Sum256([]byte(token))
	grant := observerGrant{TokenSHA256: hex.EncodeToString(sum[:]), Expires: now.Add(time.Hour).Unix(),
		Scope: service.DeploymentScope{ClusterID: "c1", APIServer: "https://cluster.test", Namespace: "ns", Targets: map[string]string{"api": "app"}}}
	raw, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	if scope, err := observerScope(token, raw, now); err != nil || scope.ClusterID != "c1" {
		t.Fatal("valid observer rejected", err)
	}
	for _, tc := range []struct {
		credential string
		data       []byte
		at         time.Time
	}{
		{token, nil, now}, {token, raw, now.Add(time.Hour)}, {token + "x", raw, now},
		{strings.Replace(token, "b", "c", 1), raw, now}, {token, append(raw, '{'), now},
		{token, []byte(strings.Replace(string(raw), "https://", "http://", 1)), now},
		{token, []byte(strings.Replace(string(raw), `"api"`, `"*"`, 1)), now},
	} {
		_, err = observerScope(tc.credential, tc.data, tc.at)
		assertBizCode(t, err, CodeUnauthorized)
	}
	ctx := metainfo.WithPersistentValue(context.Background(), rpcx.AccessKeyMetaKey, token)
	svc := &Service{}
	_, err = svc.GetCluster(ctx, &gen.GetClusterReq{Uid: "c1"})
	assertBizCode(t, err, CodeForbidden)
	_, err = svc.ListClusters(ctx, &gen.ListClustersReq{})
	assertBizCode(t, err, CodeForbidden)
	_, err = svc.ListChangePlans(ctx, &gen.ListChangePlansReq{})
	assertBizCode(t, err, CodeForbidden)
	_, err = svc.GetChangePlan(ctx, &gen.GetChangePlanReq{})
	assertBizCode(t, err, CodeForbidden)
	for _, mutate := range []func(*gen.ListK8sObjectsReq){
		func(r *gen.ListK8sObjectsReq) { *r.ClusterId = "c2" },
		func(r *gen.ListK8sObjectsReq) { *r.Resource = "secrets" },
		func(r *gen.ListK8sObjectsReq) { *r.ApiGroup = "" },
		func(r *gen.ListK8sObjectsReq) { x := "api"; r.Name = &x },
		func(r *gen.ListK8sObjectsReq) { x := "dead"; r.AliveType = &x },
		func(r *gen.ListK8sObjectsReq) { *r.PageNum = 2 },
		func(r *gen.ListK8sObjectsReq) { *r.PageSize = 33 },
		func(r *gen.ListK8sObjectsReq) { *r.PageSize = 0 },
	} {
		id, group, res := "c1", "apps", "deployments"
		one, size := int64(1), int64(32)
		req := &gen.ListK8sObjectsReq{ClusterId: &id, ApiGroup: &group, Resource: &res, PageNum: &one, PageSize: &size}
		mutate(req)
		_, err = svc.observeDeployments(ctx, req, raw)
		assertBizCode(t, err, CodeForbidden)
	}
}

func TestObserverGrantsAreIsolatedAndRotatable(t *testing.T) {
	now := time.Unix(1800000000, 0)
	key := func(ch string) string { return "obs-" + strings.Repeat(ch, 16) + "." + strings.Repeat(ch, 64) }
	grant := func(token, cluster, namespace, name string) observerGrant {
		digest := sha256.Sum256([]byte(token))
		return observerGrant{
			TokenSHA256: hex.EncodeToString(digest[:]), Expires: now.Add(time.Hour).Unix(),
			Scope: service.DeploymentScope{
				ClusterID: cluster, APIServer: "https://cluster.test", Namespace: namespace,
				Targets: map[string]string{name: "app"},
			},
		}
	}
	policy := func(grants ...observerGrant) []byte {
		t.Helper()
		b, err := json.Marshal(grants)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first, second := grant(key("a"), "c1", "alpha", "web"), grant(key("b"), "c2", "beta", "worker")
	both := policy(first, second)
	check := func(token string, raw []byte, want *observerGrant) {
		t.Helper()
		scope, err := observerScope(token, raw, now)
		if want == nil {
			assertBizCode(t, err, CodeUnauthorized)
			if scope != nil || strings.Contains(err.Error(), token) {
				t.Fatal("invalid grant leaked scope or token")
			}
			return
		}
		if err != nil || scope == nil || !reflect.DeepEqual(*scope, want.Scope) {
			t.Fatal("wrong scope", err)
		}
	}
	check(key("a"), both, &first)
	check(key("b"), both, &second)
	check(key("c"), both, nil)
	check(key("a"), policy(second), nil)

	// A valid token cannot borrow another entry's cluster.
	ctx := metainfo.WithPersistentValue(t.Context(), rpcx.AccessKeyMetaKey, key("a"))
	id, group, resource, page, size := "c2", "apps", "deployments", int64(1), int64(32)
	_, err := (&Service{}).observeDeployments(ctx, &gen.ListK8sObjectsReq{
		ClusterId: &id, ApiGroup: &group, Resource: &resource, PageNum: &page, PageSize: &size,
	}, both)
	assertBizCode(t, err, CodeForbidden)

	next := grant(key("c"), "c1", "alpha", "web")
	check(key("c"), policy(first, next), &next)
	check(key("a"), policy(first, next), &first)
	first.Expires = now.Unix()
	check(key("a"), policy(first, next), nil)
	check(key("c"), policy(first, next), &next)
	check(key("b"), policy(first, second), &second)

	dup := first
	dup.TokenSHA256 = strings.ToUpper(second.TokenSHA256)
	bad := first
	bad.Scope.Targets = map[string]string{"*": "app"}
	for _, raw := range [][]byte{
		policy(second, dup), policy(second, second), policy(second, bad), policy(second, observerGrant{}),
		[]byte("[]"), []byte("[null]"), []byte("null"), []byte(" "), append(both, '1'),
		[]byte(strings.Replace(string(both), `"scope":`, `"scope":{},"scope":`, 1)),
		[]byte(strings.Replace(string(both), `"expires":`, `"unexpected":false,"expires":`, 1)),
		[]byte(strings.Replace(string(both), `"tokenSHA256":`, `"TokenSHA256":`, 1)),
		append(both, bytes.Repeat([]byte(" "), maxObserverPolicyBytes)...),
	} {
		check(key("b"), raw, nil)
	}

	var many []observerGrant
	for i := range maxObserverGrants + 1 {
		g := second
		digest := sha256.Sum256([]byte{byte(i)})
		g.TokenSHA256 = hex.EncodeToString(digest[:])
		many = append(many, g)
	}
	many[0] = second
	check(key("b"), policy(many[:maxObserverGrants]...), &second)
	check(key("b"), policy(many...), nil)
}

// TestObserverRelatedResourcesPolicy 锁定 #135 的策略面：resources 只能扩大
// 到登记过的只读资源，旧策略（无 resources）保持 deployments-only。
func TestObserverRelatedResourcesPolicy(t *testing.T) {
	now := time.Now()
	token := "obs-" + strings.Repeat("d", 16) + "." + strings.Repeat("e", 64)
	digest := sha256.Sum256([]byte(token))
	makePolicy := func(resources []string) []byte {
		raw, err := json.Marshal(observerGrant{TokenSHA256: hex.EncodeToString(digest[:]), Expires: now.Add(time.Hour).Unix(),
			Scope: service.DeploymentScope{ClusterID: "c1", APIServer: "https://cluster.test", Namespace: "ns",
				Targets: map[string]string{"api": "app"}, Resources: resources}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	ctx := metainfo.WithPersistentValue(t.Context(), rpcx.AccessKeyMetaKey, token)
	svc := &Service{}
	request := func(resource, group, name string, size int64) *gen.ListK8sObjectsReq {
		cluster, page := "c1", int64(1)
		req := &gen.ListK8sObjectsReq{ClusterId: &cluster, ApiGroup: &group, Resource: &resource, PageNum: &page, PageSize: &size}
		if name != "" {
			req.Name = &name
		}
		return req
	}

	for _, tc := range []struct {
		name string
		data []byte
		req  *gen.ListK8sObjectsReq
	}{
		{"legacy policy rejects pods", makePolicy(nil), request("pods", "", "", 10)},
		{"legacy policy rejects services", makePolicy(nil), request("services", "", "", 10)},
		{"policy without events rejects events", makePolicy([]string{"pods"}), request("events", "", "", 10)},
		{"pods require core group", makePolicy([]string{"pods"}), request("pods", "apps", "", 10)},
		{"replicasets require apps group", makePolicy([]string{"replicasets"}), request("replicasets", "", "", 10)},
		{"services require core group", makePolicy([]string{"services"}), request("services", "apps", "", 10)},
		{"page size above cap", makePolicy([]string{"pods"}), request("pods", "", "", service.MaxObserverRelatedItems+1)},
		{"zero page", makePolicy([]string{"pods"}), func() *gen.ListK8sObjectsReq {
			req := request("pods", "", "", 10)
			zero := int64(0)
			req.PageNum = &zero
			return req
		}()},
		{"fuzzy filters rejected", makePolicy([]string{"pods"}), func() *gen.ListK8sObjectsReq {
			req := request("pods", "", "", 10)
			order := "name"
			req.OrderBy = &order
			return req
		}()},
		{"oversized name rejected", makePolicy([]string{"pods"}), request("pods", "", strings.Repeat("a", 254), 10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.observeDeployments(ctx, tc.req, tc.data)
			assertBizCode(t, err, CodeForbidden)
		})
	}

	scope, err := observerScope(token, makePolicy([]string{"replicasets", "pods", "events", "services"}), now)
	if err != nil || !scope.AllowsResource("pods") || !scope.AllowsResource("events") ||
		!scope.AllowsResource("services") || scope.AllowsResource("secrets") {
		t.Fatalf("unexpected resource scope: %+v err=%v", scope, err)
	}
	if _, err = observerScope(token, makePolicy([]string{"deployments", "pods"}), now); err != nil {
		t.Fatal("explicit deployments entry rejected", err)
	}
	if _, err = observerScope(token, makePolicy([]string{"pods", "pods"}), now); err == nil {
		t.Fatal("duplicate resources accepted")
	}
}

func TestObserverPageWindow(t *testing.T) {
	rows := []int{1, 2, 3, 4, 5}
	key := func(v int) (string, string, string, any) { return strconv.Itoa(v), "c1", "dev", v }
	for _, tc := range []struct {
		page, size int64
		want       []string
	}{
		{1, 2, []string{"1", "2"}},
		{2, 2, []string{"3", "4"}},
		{3, 2, []string{"5"}},
		{4, 2, nil},
	} {
		list, err := observerPage(rows, tc.page, tc.size, key)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(list))
		for _, item := range list {
			got = append(got, item.Id)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("page %d size %d = %v, want %v", tc.page, tc.size, got, tc.want)
		}
	}
}
