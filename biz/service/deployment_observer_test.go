package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

const observerRS = `{"kind":"PartialObjectMetadataList","metadata":{"resourceVersion":"83"},"items":[
{"metadata":{"namespace":"work","name":"web-1","uid":"rs1","ownerReferences":[{"kind":"Deployment","apiVersion":"apps/v1","name":"web","uid":"dep1","controller":true}]}},
{"metadata":{"namespace":"work","name":"web-old","uid":"rs2","ownerReferences":[{"kind":"Deployment","apiVersion":"apps/v1","name":"web","uid":"dep-old","controller":true}]}}]}`

const observerPods = `{"kind":"PodList","metadata":{"resourceVersion":"84"},"items":[
{"metadata":{"namespace":"work","name":"web-1-abc","uid":"p1","ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"web-1","uid":"rs1","controller":true}]},
"spec":{"containers":[{"name":"app","image":"demo:v1","env":[{"name":"private","value":"sensitive"}]}]},
"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"app","imageID":"demo@digest","ready":true,"restartCount":3}]}},
{"metadata":{"namespace":"work","name":"web-1-foreign","uid":"p2","ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"web-old","uid":"rs2","controller":true}]}},
{"metadata":{"namespace":"work","name":"web-1-lookalike","uid":"p3","ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"web-1","uid":"rs1","controller":false}]}}]}`

func TestObserveDeploymentsScopeAndOwnership(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("limit") == "" {
			t.Errorf("unbounded or non-read request: %s", r.Method)
		}
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/work/replicasets":
			if !strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList") {
				t.Error("expected metadata only")
			}
			_, _ = fmt.Fprint(w, observerRS)
		case "/api/v1/namespaces/work/pods":
			_, _ = fmt.Fprint(w, observerPods)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	kc, _ := json.Marshal(cluster.KubeConfig{CertificateAuthorityData: base64.StdEncoding.EncodeToString(ca)})
	d, err := sqlitedrv.Open(fmt.Sprintf("file:observer_%d?mode=memory&cache=shared", scopeDBSeq.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := d.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	if err = d.AutoMigrate(&db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{}); err != nil {
		t.Fatal(err)
	}
	svc := &Services{DB: d, Cfg: &config.Config{}}
	ready, success := "ready", "success"
	c := db.TableCluster{ID: "observer-cluster", Name: "dev", APIServerURL: upstream.URL, ImportType: "kubeconfig", ImportSecretInfo: string(kc), ImportStatus: &success, CacheHealthStatus: &ready}
	defer cluster.Evict(c.ID)
	if err = d.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	task := db.TableClusterSyncTask{ID: "t1", ClusterID: c.ID, K8sAPIGroup: "apps", K8sAPIVersion: "apps/v1", K8sKind: "Deployment", K8sResourceName: "deployments", FullSyncStatus: success, FullSyncEndTime: &now}
	if err = d.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	for i, pair := range [][2]string{{"work", "web"}, {"other", "web"}, {"work", "web-copy"}} {
		ns, name := pair[0], pair[1]
		raw := json.RawMessage(fmt.Sprintf(`{"metadata":{"uid":"dep%d","resourceVersion":"1","generation":5,"name":%q,"namespace":%q,"annotations":{"omit":"sensitive"}},"spec":{"replicas":1,"template":{"spec":{"containers":[{"name":"app","image":"demo:v1","env":[{"name":"value","value":"sensitive"}]},{"name":"sidecar","image":"sensitive"}]}}}}`, i+1, name, ns))
		var obj map[string]any
		if err = json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		if _, err = svc.saveSyncDataItemObj(raw, obj, &c, task.ID, "deployments", "apps/v1", "Deployment"); err != nil {
			t.Fatal(err)
		}
	}
	scope := DeploymentScope{ClusterID: c.ID, APIServer: upstream.URL, Namespace: "work", Targets: map[string]string{"web": "app"}}
	rows, err := svc.ObserveDeployments(t.Context(), scope)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	row := rows[0]
	if row.Data.Metadata.Name != "web" || row.Data.Metadata.Namespace != "work" || row.Rollout.SyncedAt != now.Unix() || row.Rollout.Schema != 1 ||
		len(row.Rollout.Pods) != 1 || !row.Rollout.Pods[0].Ready || row.Rollout.Pods[0].ImageID != "demo@digest" || row.Rollout.Pods[0].Restarts != 3 {
		t.Fatal("wrong owner, incomplete readiness, or invalid synchronization time")
	}
	buf, _ := json.Marshal(row)
	if strings.Contains(string(buf), "sensitive") || strings.Contains(string(buf), "web-copy") || strings.Contains(string(buf), "sidecar") {
		t.Fatal("unexpected data in scoped response")
	}
	if err = d.Model(&task).Update("sync_degraded", 1).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ObserveDeployments(t.Context(), scope); err == nil {
		t.Error("degraded task accepted")
	}
	if err = d.Model(&task).Update("sync_degraded", 0).Error; err != nil {
		t.Fatal(err)
	}
	scope.APIServer = "https://other.test"
	if _, err = svc.ObserveDeployments(t.Context(), scope); err == nil {
		t.Error("unbound endpoint accepted")
	}
}

func TestRuntimePageIntegrity(t *testing.T) {
	for _, test := range []string{"ok", "changed", "loop", "redirect", "wrong-namespace", "duplicate", "missing", "timeout"} {
		t.Run(test, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if test == "redirect" {
					http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
					return
				}
				if test == "missing" {
					_, _ = fmt.Fprint(w, `{"kind":"PodList","metadata":{"resourceVersion":"3"}}`)
					return
				}
				cursor, rv, ns, id := "", "3", "work", "1"
				if r.URL.Query().Get("continue") == "" || test == "loop" {
					cursor = "next/page"
				}
				if calls > 1 {
					if test == "changed" {
						rv = "4"
					}
					if test != "duplicate" {
						id = "2"
					}
					if test == "wrong-namespace" {
						ns = "elsewhere"
					}
				}
				_, _ = fmt.Fprintf(w, `{"kind":"PodList","metadata":{"resourceVersion":%q,"continue":%q},"items":[{"metadata":{"name":"api","namespace":%q,"uid":%q}}]}`, rv, cursor, ns, id)
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if test == "timeout" {
				cancel()
			}
			err := walkRuntime(ctx, &cluster.Client{Host: srv.URL, HTTP: srv.Client()}, "work", false, func(*runtimeItem) error { return nil })
			if (err == nil) != (test == "ok") || calls > 2 || (test == "redirect" && calls != 1) {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
		})
	}
}
