package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
