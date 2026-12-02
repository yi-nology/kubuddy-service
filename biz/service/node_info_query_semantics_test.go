package service

// 议题 5 的表驱动单测：GET /api/k8s.kuboard.cn/v4/list-nodes 的**次序与状态码**。
//
// 上游真相源：cn/kuboard/k8s/api/v1/node/NodeInfoController.java:40-85
//
//	KindToResourceNameItem kind = this.cacheService.mapResourceNameToKindByApiVersion(clusterId, apiGroup, resource); // :49
//	... 鉴权（:58-70；无权限 ⇒ 403）...
//	String url = "/api/v1/nodes";                                                        // :77
//	try {
//	    return (Map<String, Object>)this.clientFactory.buildClusterRestClient(clusterId)
//	        .get(url).header("TEST", new String[]{KbUid.generateShortUid()})
//	        .retrieve().body(Map.class);
//	} catch (Throwable var12) {
//	    throw new KuboardException(HttpStatus.BAD_GATEWAY, "调用集群 " + clusterId + "的接口失败 " + url, var12);
//	}                                                                                    // :79-83
//
// ⇒ 三段次序：**kind 解析 → 鉴权 → 构建客户端并读节点列表**；
// ⇒ 集群不存在 ⇒ 客户端构建失败被 catch(Throwable) 吞掉 ⇒ **502**（不是 404），
//   message 逐字「调用集群 <clusterId>的接口失败 /api/v1/nodes」；
// ⇒ kind 解析不出（resource 不在发现文档里）⇒ 400 + 逐字
//   「不能找到对应的 apiVersion 和 resource <apiGroup>/<resource>」
//   （cn/kuboard/cluster/cache/ClusterCacheService.java:1346-1349）。
//
// 实测原版（活体 19080）：clusterId=nonexistent-uid ⇒
// 502 {"message":"调用集群 nonexistent-uid的接口失败 /api/v1/nodes","code":502,...}

import (
	"context"
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/k8s"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestListNodesQuerySemantics 表驱动钉住 list-nodes 的三段次序产出的状态码与文案。
func TestListNodesQuerySemantics(t *testing.T) {
	const grantRules = `{"rules":[{"apiGroup":"apps","resource":"deployments","verbs":["get","list"]}]}`
	cases := []struct {
		name        string
		clusterID   string
		seedCluster bool
		grant       bool
		resource    string
		wantStatus  int
		wantMsg     string
	}{
		{
			name:        "集群不存在 ⇒ 502 + 调用集群 <id>的接口失败 /api/v1/nodes",
			clusterID:   "no-such-cluster",
			seedCluster: false,
			grant:       true,
			resource:    "deployments",
			wantStatus:  http.StatusBadGateway,
			wantMsg:     "调用集群 no-such-cluster的接口失败 /api/v1/nodes",
		},
		{
			name:        "集群存在但 resource 不在发现文档 ⇒ 400 + 逐字文案",
			clusterID:   "c1",
			seedCluster: true,
			grant:       true,
			resource:    "nodes",
			wantStatus:  http.StatusBadRequest,
			wantMsg:     "不能找到对应的 apiVersion 和 resource apps/nodes",
		},
		{
			name:        "无权限 ⇒ 403 + 逐字文案",
			clusterID:   "c1",
			seedCluster: true,
			grant:       false,
			resource:    "deployments",
			wantStatus:  http.StatusForbidden,
			wantMsg:     "当前用户 u1 没有权限查询集群 c1 的 v1/deployments",
		},
		{
			// 上游次序：kind 解析（:49）→ 鉴权（:58-70）→ 构建客户端（:79）。
			// 集群不存在时 kind 解析走 NOT_FOUND 哨兵（不报错）⇒ **鉴权先于**
			// 客户端构建 ⇒ 无权限 ⇒ 403（不是 502）。
			name:        "集群不存在且无权限 ⇒ 403（鉴权在客户端构建之前）",
			clusterID:   "no-such-cluster",
			seedCluster: false,
			grant:       false,
			resource:    "deployments",
			wantStatus:  http.StatusForbidden,
			wantMsg:     "当前用户 u1 没有权限查询集群 no-such-cluster 的 v1/deployments",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFixTestDB(t)
			fixMigrate(t, d, &db.TableCluster{}, &db.TableGroup{}, &db.TableRole{},
				&db.TableGroupRole{}, &db.TableUserGroup{})

			fake := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/apis/apps":
					_, _ = w.Write([]byte(`{"kind":"APIGroup","name":"apps","preferredVersion":{"groupVersion":"apps/v1"}}`))
				case "/apis/apps/v1/":
					// 发现文档里**没有** nodes ⇒ 落 resource-not-found 分支。
					_, _ = w.Write([]byte(`{"resources":[{"name":"deployments","namespaced":true,"kind":"Deployment"}]}`))
				case "/api/v1/nodes":
					_, _ = w.Write([]byte(`{"kind":"NodeList","items":[]}`))
				default:
					http.NotFound(w, r)
				}
			})
			if tc.seedCluster {
				fixInsertCluster(t, d, tc.clusterID, tc.clusterID, fake.URL)
			}
			if tc.grant {
				fixGrantScope(t, d, "u1", "cluster", tc.clusterID, "", grantRules)
			}

			s := &Services{DB: d}
			ctx := auth.WithUser(context.Background(), &auth.User{ID: "u1", Username: "u1"})
			c := newFixCtx(http.MethodGet,
				"/api/k8s.kuboard.cn/v4/list-nodes?clusterId="+tc.clusterID+
					"&namespace=default&resource="+tc.resource+"&resourceName=x1")
			s.nodeInfoListNodes(ctx, c, &k8s.NodeInfoControllerListNodesReq{
				ClusterId: tc.clusterID, Namespace: "default", Resource: tc.resource, ResourceName: "x1",
			})

			if got := c.Response.StatusCode(); got != tc.wantStatus {
				t.Fatalf("状态码 = %d, want %d (body=%s)", got, tc.wantStatus, c.Response.Body())
			}
			_, msg, _ := nicdEnvelope(t, c)
			if msg != tc.wantMsg {
				t.Fatalf("message = %q, want %q", msg, tc.wantMsg)
			}
		})
	}
}
