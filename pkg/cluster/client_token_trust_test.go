package cluster

// ISSUE-054 缺陷 1 单测：token 形态导入必须做 unsafe trust（对齐原版）。
//
// 原版依据（逐行读过）：ClientBuilderUtils.getSslContext 的 token 分支
// （ClientBuilderUtils.java:90-96）：
//
//	if (KuboardClusterImportTypeEnum.token.equals(...)) {
//	   return SSLFactory.builder().withUnsafeTrustMaterial().withUnsafeHostnameVerifier().build().getSslContext();
//	}
//
// ⇒ 信任任意证书 + 跳过主机名比对，**且不读 api_server_skip_verify_hostname**。
// Go 侧等价物是 tls.Config.InsecureSkipVerify=true（一次覆盖证书链与主机名两件事）。
//
// 本文件钉两个方向：
//  1. token 分支对自签 CA 服务可通（修复前：x509: certificate signed by unknown authority）；
//  2. kubeconfig 分支行为**不变**（默认仍校验证书、skip_verify_hostname 仍生效）——
//     本条修复只针对 token 形态，不得顺手把 kubeconfig 分支也改成 trust-all。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// newSelfSignedTLSServer 起一个自签证书的假 apiserver，/version 返回最小 JSON。
func newSelfSignedTLSServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"29"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// doVersion 直接用 BuildClient 产出的 HTTP 客户端打 /version。
func doVersion(t *testing.T, cli *Client) error {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, cli.Host+"/version", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	resp, err := cli.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/version 状态码 = %d, want 200", resp.StatusCode)
	}
	return nil
}

// TestBuildClientTokenTrustsSelfSigned 钉住 token 分支的 unsafe trust：
// 自签 CA 服务必须可通，且 api_server_skip_verify_hostname=false 也要通
// （原版该分支不读这个字段）。
func TestBuildClientTokenTrustsSelfSigned(t *testing.T) {
	srv := newSelfSignedTLSServer(t)

	row := &db.TableCluster{
		ID:                          "w054-token",
		Name:                        "w054-token",
		APIServerURL:                srv.URL,
		ImportType:                  ImportTypeToken,
		ImportSecretInfo:            "my-token",
		APIServerSkipVerifyHostname: false, // 关键：原版 token 分支不看它，必须照样信任
	}
	cli, err := BuildClient(row)
	if err != nil {
		t.Fatalf("BuildClient 失败: %v", err)
	}
	if cli.BearerToken != "my-token" {
		t.Fatalf("BearerToken = %q, want my-token", cli.BearerToken)
	}
	if cli.TLSConfig == nil || !cli.TLSConfig.InsecureSkipVerify {
		t.Fatalf("token 分支必须 InsecureSkipVerify=true（原版 withUnsafeTrustMaterial+withUnsafeHostnameVerifier），got %+v", cli.TLSConfig)
	}
	if err := doVersion(t, cli); err != nil {
		t.Fatalf("自签 CA 集群 /version 探活失败（修复前形态 x509: certificate signed by unknown authority）: %v", err)
	}
}

// TestBuildClientKubeconfigBranchUnchanged 钉住 kubeconfig 分支**不被本修复波及**：
//   - skip=false：RootCAs 走系统池 ⇒ 自签必须被拒（没有被顺手改成 trust-all）；
//   - skip=true：既有 InsecureSkipVerify 生效（原 api_server_skip_verify_hostname 行为保留）。
func TestBuildClientKubeconfigBranchUnchanged(t *testing.T) {
	srv := newSelfSignedTLSServer(t)
	const kcJSON = `{"certificateAuthorityData":"","clientCertificateData":"","clientKeyData":"","token":"t"}`

	cases := []struct {
		name        string
		skip        bool
		wantUnsafe  bool
		wantX509Err bool
	}{
		{name: "kubeconfig 默认仍校验证书", skip: false, wantUnsafe: false, wantX509Err: true},
		{name: "kubeconfig skip_verify_hostname 仍生效", skip: true, wantUnsafe: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := &db.TableCluster{
				ID:                          "w054-kc-" + tc.name,
				Name:                        "w054-kc-" + tc.name,
				APIServerURL:                srv.URL,
				ImportType:                  ImportTypeKubeconfig,
				ImportSecretInfo:            kcJSON,
				APIServerSkipVerifyHostname: tc.skip,
			}
			cli, err := BuildClient(row)
			if err != nil {
				t.Fatalf("BuildClient 失败: %v", err)
			}
			if got := cli.TLSConfig.InsecureSkipVerify; got != tc.wantUnsafe {
				t.Fatalf("InsecureSkipVerify = %v, want %v（kubeconfig 分支行为不得改变）", got, tc.wantUnsafe)
			}
			if tc.wantX509Err {
				err := doVersion(t, cli)
				if err == nil || !strings.Contains(err.Error(), "certificate signed by unknown authority") {
					t.Fatalf("kubeconfig 默认分支必须拒绝自签证书，got err = %v", err)
				}
			} else if err := doVersion(t, cli); err != nil {
				t.Fatalf("skip_verify_hostname=true 时应可通，got: %v", err)
			}
		})
	}
}
