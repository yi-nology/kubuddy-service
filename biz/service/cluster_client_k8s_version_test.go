package service

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---------------------------------------------------------------------------
// clusterClient 必须解析 cache_k8s_version（坏值 ⇒ 500）
//
// 上游真相源：
//   cn/kuboard/cluster/client/ClusterBuilderCacheSupport.java:105-140
//     populateKuboardCluster:113 无条件 KbObjectMapper.readObject(cacheK8sVersion)
//   cn/kuboard/utils/KbObjectMapper.java:29-37
//     解析异常 ⇒ KuboardException(INTERNAL_SERVER_ERROR, message)
//   cn/kuboard/cluster/client/ClusterClientFactory.java:30-31
//     buildClusterRestClient 第一步 = getClusterHttpClientBuilder ⇒ populateKuboardCluster
//
// 因此列值是坏 JSON 时，凡是走 buildClusterRestClient 的端点一律 500 ——
// 而不是「继续访问 apiserver 拿 200」。实测原版 0.0.0.0:19080 对
// clusterId=kubf003aaaa（cache_k8s_version = not-json）的
// metrics-server/nodes|pods|dashboard 均返回 500 + Jackson 文案。
// ---------------------------------------------------------------------------

var clusterClientDBSeq atomic.Int64

func newClusterClientServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:clusterclient_%d?mode=memory&cache=shared", clusterClientDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableCluster{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d}
}

// TestClusterClientRejectsBrokenCacheK8sVersion 钉住「坏 cache_k8s_version ⇒ 500」。
func TestClusterClientRejectsBrokenCacheK8sVersion(t *testing.T) {
	srcSuffix := "[Source: REDACTED (`StreamReadFeature.INCLUDE_SOURCE_IN_LOCATION` disabled); %s]"

	cases := []struct {
		name string
		raw  *string
		// wantErr 为空 ⇒ 期望建客户端成功。
		wantErr string
	}{
		{
			name: "列为 NULL",
			raw:  nil,
		},
		{
			name: "合法 JSON",
			raw:  strPtr(`{"gitVersion":"v1.29.0"}`),
		},
		{
			name: "字面量 null",
			raw:  strPtr("null"),
		},
		{
			name:    "坏 JSON",
			raw:     strPtr("not-json"),
			wantErr: "Unrecognized token 'not': was expecting (JSON String, Number, Array, Object or token 'null', 'true' or 'false')\n at " + fmt.Sprintf(srcSuffix, "line: 1, column: 1"),
		},
		{
			name:    "空串",
			raw:     strPtr(""),
			wantErr: "No content to map due to end-of-input\n at " + fmt.Sprintf(srcSuffix, "line: 1"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newClusterClientServices(t)
			row := &db.TableCluster{
				ID:               "c1",
				Name:             "fake-cluster",
				ImportType:       "token",
				ImportSecretInfo: "secret",
				APIServerURL:     "https://127.0.0.1:6443",
				CacheK8sVersion:  tc.raw,
			}
			if err := svc.DB.Create(row).Error; err != nil {
				t.Fatalf("写入集群失败: %v", err)
			}

			cli, err := svc.clusterClient("c1")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("期望成功，实得错误: %v", err)
				}
				if cli == nil {
					t.Fatal("期望非 nil 客户端")
				}
				return
			}
			if err == nil {
				t.Fatalf("期望失败，实得成功（client=%v）", cli)
			}
			if cli != nil {
				t.Fatalf("失败时不应返回客户端，实得 %v", cli)
			}
			var e *kbError
			if !errors.As(err, &e) {
				t.Fatalf("期望 *kbError，实得 %T", err)
			}
			if e.status != 500 {
				t.Fatalf("期望 500，实得 %d", e.status)
			}
			if e.message != tc.wantErr {
				t.Fatalf("错误文案不一致\nwant: %q\n got: %q", tc.wantErr, e.message)
			}
			// 文案里不能出现 Go 自己的错误包装痕迹。
			if strings.Contains(e.message, "invalid character") {
				t.Fatalf("文案泄漏了 Go 的 json 错误: %q", e.message)
			}
		})
	}
}

// TestClusterClientNotFoundStill404 钉住既有语义：集群不存在仍是 404，不被新校验影响。
func TestClusterClientNotFoundStill404(t *testing.T) {
	svc := newClusterClientServices(t)
	cli, err := svc.clusterClient("missing")
	if err == nil || cli != nil {
		t.Fatalf("期望失败且无客户端，实得 cli=%v err=%v", cli, err)
	}
	var e *kbError
	if !errors.As(err, &e) {
		t.Fatalf("期望 *kbError，实得 %T", err)
	}
	if e.status != 404 {
		t.Fatalf("期望 404，实得 %d", e.status)
	}
}
