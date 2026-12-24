package service

// Helm 读路径（helmClusterGet / helmGetReleaseResources）的 ctx 与入参校验回归（#108）。

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/model/helm"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestHelmClusterGetHonorsContext 钉住 #108：helmClusterGet 绑定调用方 ctx。
// 假 apiserver 接受连接但永不回包（挂死集群的典型形态）；ctx 到期必须返回，
// 修复前 http.NewRequest（不带 ctx）会让 client.Do 永久阻塞。
func TestHelmClusterGetHonorsContext(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)
	s := &Services{DB: d, Cfg: &config.Config{}}
	cl, err := s.helmClusterClient("c1")
	if err != nil {
		t.Fatalf("构造集群客户端失败: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = helmClusterGet(ctx, cl, "/api/v1")
	if err == nil {
		t.Fatal("上游挂死时 helmClusterGet 应返回错误")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("helmClusterGet 耗时 %s，未及时响应 ctx 取消", d)
	}
}

// TestHelmGetReleaseResourcesRejectsInvalidReleaseName 钉住 #108 的注入面：
// release 名直接拼进 labelSelector，非法名字（含 &watch=true 之类）必须在入口 400。
func TestHelmGetReleaseResourcesRejectsInvalidReleaseName(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"items\":[]}"))
	})
	fixInsertCluster(t, d, "c1", "cluster-one", srv.URL)

	s := &Services{DB: d, Cfg: &config.Config{}}
	c := newFixCtx(http.MethodGet, "/api/helm.kuboard.cn/v4/c1/namespaces/ns/releases/x%26watch=true/resources")
	s.helmGetReleaseResources(context.Background(), c,
		&helm.HelmControllerGetReleaseResourcesReq{ClusterId: "c1", Ns: "ns", Name: "x&watch=true"})
	if c.Response.StatusCode() != http.StatusBadRequest {
		t.Fatalf("非法 release 名状态码 = %d, want 400 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	if got := len(srv.recorded()); got != 0 {
		t.Fatalf("非法 release 名不应发出任何上游请求，实际发出 %d 次", got)
	}
}
