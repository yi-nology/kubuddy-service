package service

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

const workloadDeployments = `{"kind":"DeploymentList","metadata":{"resourceVersion":"10"},"items":[
{"metadata":{"namespace":"work","name":"web","uid":"dep1"}},
{"metadata":{"namespace":"work","name":"other","uid":"dep2"}}]}`

const workloadSets = `{"kind":"ReplicaSetList","metadata":{"resourceVersion":"11"},"items":[
{"metadata":{"namespace":"work","name":"web-1","uid":"rs1","creationTimestamp":"2026-12-24T01:00:00Z","ownerReferences":[{"kind":"Deployment","apiVersion":"apps/v1","name":"web","uid":"dep1","controller":true}]},"spec":{"replicas":2},"status":{"replicas":2,"readyReplicas":1,"availableReplicas":1}},
{"metadata":{"namespace":"work","name":"other-1","uid":"rs2","ownerReferences":[{"kind":"Deployment","apiVersion":"apps/v1","name":"other","uid":"dep2","controller":true}]},"spec":{"replicas":1},"status":{"replicas":1,"readyReplicas":1,"availableReplicas":1}},
{"metadata":{"namespace":"work","name":"web-old","uid":"rs3","deletionTimestamp":"2026-12-24T02:00:00Z","ownerReferences":[{"kind":"Deployment","apiVersion":"apps/v1","name":"web","uid":"dep1","controller":false}]},"spec":{"replicas":1}}]}`

const workloadPods = `{"kind":"PodList","metadata":{"resourceVersion":"12"},"items":[
{"metadata":{"namespace":"work","name":"web-1-abc","uid":"p1","labels":{"app":"web","tier":"backend"},"creationTimestamp":"2026-12-24T03:00:00Z","ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"web-1","uid":"rs1","controller":true}]},
"spec":{"nodeName":"node-a","containers":[{"name":"app","image":"demo:v1","env":[{"name":"private","value":"sensitive"}]},{"name":"sidecar","image":"sidecar:v1"}]},
"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"app","imageID":"demo@digest","ready":true,"restartCount":3}]}},
{"metadata":{"namespace":"work","name":"other-1-abc","uid":"p2","labels":{"tier":"backend"},"ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"other-1","uid":"rs2","controller":true}]}},
{"metadata":{"namespace":"work","name":"web-1-lookalike","uid":"p3","labels":{"app":"web-lookalike"},"ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"web-1","uid":"rs1","controller":false}]}}]}`

const workloadServices = `{"kind":"ServiceList","metadata":{"resourceVersion":"14"},"items":[
{"metadata":{"namespace":"work","name":"web","uid":"svc1","creationTimestamp":"2026-12-24T00:30:00Z"},"spec":{"type":"ClusterIP","selector":{"app":"web"},"ports":[{"name":"http","port":80,"protocol":"TCP","targetPort":8080}]}},
{"metadata":{"namespace":"work","name":"shared","uid":"svc2"},"spec":{"type":"ClusterIP","selector":{"tier":"backend"},"ports":[{"port":9090}]}},
{"metadata":{"namespace":"work","name":"unsel","uid":"svc3"},"spec":{"type":"ExternalName","selector":{},"ports":[]}},
{"metadata":{"namespace":"work","name":"other","uid":"svc4"},"spec":{"type":"ClusterIP","selector":{"app":"other"},"ports":[]}}]}`

const workloadEvents = `{"kind":"EventList","metadata":{"resourceVersion":"13"},"items":[
{"metadata":{"namespace":"work","name":"web-1-abc.backoff","uid":"e1"},"type":"Warning","reason":"BackOff","message":"restarting failed container","count":4,"lastTimestamp":"2026-12-24T04:00:00Z","involvedObject":{"kind":"Pod","namespace":"work","name":"web-1-abc","uid":"p1"}},
{"metadata":{"namespace":"work","name":"web.scale","uid":"e2"},"type":"Normal","reason":"ScalingReplicaSet","message":"scaled up","count":1,"lastTimestamp":"2026-12-24T03:30:00Z","involvedObject":{"kind":"Deployment","namespace":"work","name":"web","uid":"dep1"}},
{"metadata":{"namespace":"work","name":"other.backoff","uid":"e3"},"type":"Warning","reason":"BackOff","message":"foreign workload","count":1,"lastTimestamp":"2026-12-24T05:00:00Z","involvedObject":{"kind":"Deployment","namespace":"work","name":"other","uid":"dep2"}},
{"metadata":{"namespace":"work","name":"lookalike","uid":"e4"},"type":"Warning","reason":"BackOff","message":"not a controller","count":1,"lastTimestamp":"2026-12-24T06:00:00Z","involvedObject":{"kind":"Pod","namespace":"work","name":"web-1-lookalike","uid":"p3"}}]}`

func TestObserveWorkloadTree(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Query().Get("limit") == "" {
			t.Errorf("unbounded or non-read request: %s", r.Method)
		}
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/work/deployments":
			_, _ = fmt.Fprint(w, workloadDeployments)
		case "/apis/apps/v1/namespaces/work/replicasets":
			_, _ = fmt.Fprint(w, workloadSets)
		case "/api/v1/namespaces/work/pods":
			_, _ = fmt.Fprint(w, workloadPods)
		case "/api/v1/namespaces/work/events":
			_, _ = fmt.Fprint(w, workloadEvents)
		case "/api/v1/namespaces/work/services":
			_, _ = fmt.Fprint(w, workloadServices)
		default:
			t.Errorf("unexpected request path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	kc, _ := json.Marshal(cluster.KubeConfig{CertificateAuthorityData: base64.StdEncoding.EncodeToString(ca)})
	d, err := sqlitedrv.Open(fmt.Sprintf("file:workload_%d?mode=memory&cache=shared", scopeDBSeq.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := d.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	if err = d.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatal(err)
	}
	svc := &Services{DB: d, Cfg: &config.Config{}}
	ready, success := "ready", "success"
	row := db.TableCluster{ID: "workload-cluster", Name: "dev", APIServerURL: upstream.URL, ImportType: "kubeconfig", ImportSecretInfo: string(kc), ImportStatus: &success, CacheHealthStatus: &ready}
	defer cluster.Evict(row.ID)
	if err = d.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	scope := DeploymentScope{ClusterID: row.ID, APIServer: upstream.URL, Namespace: "work",
		Targets:   map[string]string{"web": "app"},
		Resources: []string{"replicasets", "pods", "events", "services"}}

	sets, err := svc.ObserveReplicaSets(t.Context(), scope, "")
	if err != nil || len(sets) != 1 {
		t.Fatalf("sets=%d err=%v", len(sets), err)
	}
	set := sets[0]
	if set.Name != "web-1" || set.DeploymentName != "web" || set.UID != "rs1" || set.Replicas != 2 ||
		set.ReadyReplicas != 1 || set.AvailableReplicas != 1 || set.CreatedAt == nil || set.Deleting {
		t.Fatalf("wrong replica set view: %+v", set)
	}

	pods, err := svc.ObservePods(t.Context(), scope, "")
	if err != nil || len(pods) != 1 {
		t.Fatalf("pods=%d err=%v", len(pods), err)
	}
	pod := pods[0]
	if pod.Name != "web-1-abc" || pod.DeploymentName != "web" || pod.ReplicaSetName != "web-1" ||
		pod.Phase != "Running" || pod.NodeName != "node-a" || pod.Image != "demo:v1" || !pod.Ready ||
		pod.Restarts != 3 || pod.Deleting || pod.CreatedAt == nil {
		t.Fatalf("wrong pod view: %+v", pod)
	}

	events, err := svc.ObserveEvents(t.Context(), scope, "")
	if err != nil || len(events) != 2 {
		t.Fatalf("events=%d err=%v", len(events), err)
	}
	if events[0].InvolvedName != "web-1-abc" || events[0].Reason != "BackOff" || events[0].DeploymentName != "web" ||
		events[1].InvolvedName != "web" || events[1].InvolvedKind != "Deployment" {
		t.Fatalf("wrong event view: %+v", events)
	}

	for _, value := range []any{sets, pods, events} {
		raw, _ := json.Marshal(value)
		if strings.Contains(string(raw), "sensitive") || strings.Contains(string(raw), "sidecar") ||
			strings.Contains(string(raw), "other-1") || strings.Contains(string(raw), "lookalike") {
			t.Fatalf("leaked data in scoped response: %s", raw)
		}
	}
	if named, err := svc.ObservePods(t.Context(), scope, "web-1-abc"); err != nil || len(named) != 1 {
		t.Fatalf("pod name filter=%d err=%v", len(named), err)
	}
	if none, err := svc.ObservePods(t.Context(), scope, "other-1-abc"); err != nil || len(none) != 0 {
		t.Fatalf("foreign pod name filter=%d err=%v", len(none), err)
	}
	if named, err := svc.ObserveEvents(t.Context(), scope, "web"); err != nil || len(named) != 1 {
		t.Fatalf("event name filter=%d err=%v", len(named), err)
	}

	services, err := svc.ObserveServices(t.Context(), scope, "")
	if err != nil || len(services) != 1 {
		t.Fatalf("services=%d err=%v", len(services), err)
	}
	service := services[0]
	if service.Name != "web" || service.UID != "svc1" || service.Type != "ClusterIP" ||
		len(service.DeploymentNames) != 1 || service.DeploymentNames[0] != "web" ||
		len(service.Ports) != 1 || service.Ports[0].Name != "http" || service.Ports[0].Port != 80 ||
		service.Ports[0].Protocol != "TCP" || service.CreatedAt == nil || service.Deleting {
		t.Fatalf("wrong service view: %+v", service)
	}
	if raw, _ := json.Marshal(services); strings.Contains(string(raw), "targetPort") || strings.Contains(string(raw), "shared") {
		t.Fatalf("leaked service detail: %s", raw)
	}
	if named, err := svc.ObserveServices(t.Context(), scope, "web"); err != nil || len(named) != 1 {
		t.Fatalf("service name filter=%d err=%v", len(named), err)
	}
	if none, err := svc.ObserveServices(t.Context(), scope, "other"); err != nil || len(none) != 0 {
		t.Fatalf("foreign service name filter=%d err=%v", len(none), err)
	}

	// 未登记 resources 的旧策略保持 deployments-only。
	narrow := scope
	narrow.Resources = nil
	if _, err = svc.ObserveReplicaSets(t.Context(), narrow, ""); err == nil {
		t.Fatal("replica sets allowed without resources")
	}
	if _, err = svc.ObservePods(t.Context(), narrow, ""); err == nil {
		t.Fatal("pods allowed without resources")
	}
	if _, err = svc.ObserveEvents(t.Context(), narrow, ""); err == nil {
		t.Fatal("events allowed without resources")
	}
	if _, err = svc.ObserveServices(t.Context(), narrow, ""); err == nil {
		t.Fatal("services allowed without resources")
	}

	invalid := scope
	invalid.Resources = []string{"events", "events"}
	if invalid.Valid() {
		t.Fatal("duplicate resources accepted")
	}
	invalid.Resources = []string{"secrets"}
	if invalid.Valid() {
		t.Fatal("unknown resource accepted")
	}
}

func TestObservePodsPerDeploymentCap(t *testing.T) {
	items := make([]string, 0, MaxObserverPodsPerDeployment+1)
	for i := range MaxObserverPodsPerDeployment + 1 {
		items = append(items, fmt.Sprintf(`{"metadata":{"namespace":"work","name":"web-1-%03d","uid":"p%03d","ownerReferences":[{"kind":"ReplicaSet","apiVersion":"apps/v1","name":"web-1","uid":"rs1","controller":true}]}}`, i, i))
	}
	pods := `{"kind":"PodList","metadata":{"resourceVersion":"12"},"items":[` + strings.Join(items, ",") + `]}`
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis/apps/v1/namespaces/work/deployments":
			_, _ = fmt.Fprint(w, workloadDeployments)
		case "/apis/apps/v1/namespaces/work/replicasets":
			_, _ = fmt.Fprint(w, workloadSets)
		case "/api/v1/namespaces/work/pods":
			_, _ = fmt.Fprint(w, pods)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	kc, _ := json.Marshal(cluster.KubeConfig{CertificateAuthorityData: base64.StdEncoding.EncodeToString(ca)})
	d, err := sqlitedrv.Open(fmt.Sprintf("file:workload_cap_%d?mode=memory&cache=shared", scopeDBSeq.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := d.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	if err = d.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatal(err)
	}
	svc := &Services{DB: d, Cfg: &config.Config{}}
	success := "success"
	row := db.TableCluster{ID: "workload-cap", Name: "dev", APIServerURL: upstream.URL, ImportType: "kubeconfig", ImportSecretInfo: string(kc), ImportStatus: &success}
	defer cluster.Evict(row.ID)
	if err = d.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	scope := DeploymentScope{ClusterID: row.ID, APIServer: upstream.URL, Namespace: "work",
		Targets: map[string]string{"web": "app"}, Resources: []string{"pods"}}
	if _, err = svc.ObservePods(t.Context(), scope, ""); err == nil {
		t.Fatal("pod cap not enforced")
	}
}
