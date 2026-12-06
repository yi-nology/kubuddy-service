// Package cluster 负责把 Kuboard 里登记的集群变成可用的 HTTP 客户端。
//
// 对应原实现的 cn.kuboard.cluster.client.ClusterClientFactory。
//
// 两种导入类型（原 ClusterController 的 Swagger 示例）：
//
//	kubeconfig：import_secret_info 是 JSON
//	           {"certificateAuthorityData":"<base64>","clientCertificateData":"<base64>","clientKeyData":"<base64>"}
//	token     ：import_secret_info 就是 token 字符串
//
// 共同参数：api_server_url（apiserver 地址）、api_server_skip_verify_hostname。
package cluster

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// KubeConfig 对应原 cn.kuboard.cluster.model.KubeConfig。
type KubeConfig struct {
	CertificateAuthorityData string `json:"certificateAuthorityData"`
	ClientCertificateData    string `json:"clientCertificateData"`
	ClientKeyData            string `json:"clientKeyData"`
	Token                    string `json:"token"`
}

// ImportType 取值。
const (
	ImportTypeKubeconfig = "kubeconfig"
	ImportTypeToken      = "token"
)

// Client 是访问集群 apiserver 的客户端。
type Client struct {
	// Host 是 apiserver 基地址（不含末尾斜杠）。
	Host string
	// BearerToken 非空时用 Authorization: Bearer 头。
	BearerToken string
	// HTTP 是实际使用的 HTTP 客户端（含 TLS 配置）。
	HTTP *http.Client
	// TLSConfig 是与 apiserver 通信的 TLS 配置（WebSocket 拨号复用；可为 nil）。
	TLSConfig *tls.Config
}

// clientCache 按集群配置指纹复用客户端（纯性能：共享连接池 ⇒ 免去每请求
// TCP+TLS 握手；原版 Java 也是共享 RestTemplate 连接池，响应语义不变）。
// 指纹包含全部影响出站行为的字段 ⇒ 集群配置变化会自然生成新客户端。
var clientCache sync.Map // fingerprint -> *Client

// Evict 删除指定集群的全部缓存客户端，返回删除条数。
//
// 为什么按前缀：指纹形态是 `clusterID \x00 host \x00 ...`（见 BuildClient），
// **以 row.ID 开头**且 \x00 是分隔符 ⇒ `clusterID+"\x00"` 前缀精确匹配该集群
// 的所有配置形态，不会误伤 ID 互为前缀的另一个集群（如 "abc" 与 "abcdef"）。
//
// 为什么需要它：改配置会生成新指纹、新客户端，**旧指纹的条目不会自动消失**；
// 集群删除同理。原版缓存以 uid 为键、由 ClusterBuilderCacheSupport 显式驱逐，
// 本仓等价物就是这里。跨实例的那份由 Redis 广播触发（cluster_evict_redis.go）。
func Evict(clusterID string) int {
	if clusterID == "" {
		return 0
	}
	prefix := clusterID + "\x00"
	n := 0
	clientCache.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, prefix) {
			clientCache.Delete(k)
			n++
		}
		return true
	})
	return n
}

// Cached 返回指定集群当前的缓存条目数（**不改动缓存**）。
//
// 存在的理由：驱逐是「按前缀删」，而断言「有没有被误删/漏删」需要一个
// 不带副作用的观测口——直接用 Evict 观测会把被测对象本身改掉。
// 同样按 clusterID+"\x00" 前缀匹配，口径与 Evict 严格一致。
func Cached(clusterID string) int {
	if clusterID == "" {
		return 0
	}
	prefix := clusterID + "\x00"
	n := 0
	clientCache.Range(func(k, _ any) bool {
		if key, ok := k.(string); ok && strings.HasPrefix(key, prefix) {
			n++
		}
		return true
	})
	return n
}

// RestConfig 依据集群登记信息构造 client-go 的 rest.Config。
//
// 存在的理由：exec/attach 这类流式接口要走 client-go 官方传输层（kubectl 的同一
// 实现），而 BuildClient 返回的是自建 *http.Client + tls.Config + token，client-go
// 用不了。证书类字段 client-go 只收 PEM 原文，所以这里把登记信息里的 base64
// 解回原始字节，口径与 BuildClient 完全一致。
func RestConfig(row *db.TableCluster) (*rest.Config, error) {
	host := strings.TrimSuffix(strings.TrimSpace(row.APIServerURL), "/")
	if host == "" {
		return nil, fmt.Errorf("集群 %s 未配置 apiServerUrl", row.Name)
	}
	cfg := &rest.Config{
		Host: host,
	}
	// TLSClientConfig 是 rest.Config 的匿名嵌入字段 ⇒ 直接写提升后的字段名。
	// （字面量里不能写成 TLSClientConfig: {...} 省略类型：嵌入字段的类型带包限定时
	//  go vet 判 missing type in composite literal。）
	cfg.Insecure = row.APIServerSkipVerifyHostname

	switch strings.ToLower(row.ImportType) {
	case ImportTypeToken:
		cfg.BearerToken = strings.TrimSpace(row.ImportSecretInfo)
		// 与 BuildClient 的 token 分支同一个口径：信任任意证书 + 跳过主机名校验。
		cfg.Insecure = true //nolint:gosec // 与原版 unsafe trust + unsafe hostname verifier 语义一致
	default:
		var kc KubeConfig
		if err := json.Unmarshal([]byte(row.ImportSecretInfo), &kc); err != nil {
			return nil, fmt.Errorf("解析集群 %s 的 kubeconfig 失败: %w", row.Name, err)
		}
		if kc.CertificateAuthorityData != "" {
			cfg.CAData = decodeBase64(kc.CertificateAuthorityData)
		}
		if kc.ClientCertificateData != "" && kc.ClientKeyData != "" {
			cfg.CertData = decodeBase64(kc.ClientCertificateData)
			cfg.KeyData = decodeBase64(kc.ClientKeyData)
		}
		if kc.Token != "" {
			cfg.BearerToken = kc.Token
		}
	}
	return cfg, nil
}

// BuildClient 依据集群登记信息构造客户端（同配置集群复用同一客户端）。
func BuildClient(row *db.TableCluster) (*Client, error) {
	host := strings.TrimSuffix(strings.TrimSpace(row.APIServerURL), "/")
	if host == "" {
		return nil, fmt.Errorf("集群 %s 未配置 apiServerUrl", row.Name)
	}
	fp := strings.Join([]string{
		row.ID, host, strings.ToLower(row.ImportType),
		row.ImportSecretInfo, strconv.FormatBool(row.APIServerSkipVerifyHostname),
	}, "\x00")
	if v, ok := clientCache.Load(fp); ok {
		return v.(*Client), nil
	}

	c := &Client{Host: host}

	tlsCfg := &tls.Config{InsecureSkipVerify: row.APIServerSkipVerifyHostname} //nolint:gosec // 与原版 api_server_skip_verify_hostname 语义一致

	switch strings.ToLower(row.ImportType) {
	case ImportTypeToken:
		c.BearerToken = strings.TrimSpace(row.ImportSecretInfo)
		// 对齐原版 ClientBuilderUtils.getSslContext 的 token 分支（ClientBuilderUtils.java:90-96）：
		//   SSLFactory.builder().withUnsafeTrustMaterial().withUnsafeHostnameVerifier()
		// ⇒ 信任任意证书 + 跳过主机名校验（自签 CA 集群可直接导入，实测 43 集群 200+ready）。
		// Go 的 InsecureSkipVerify 一次覆盖这两件事（跳过证书链验证与主机名比对），
		// 等价于原版两个 unsafe 开关。注意：原版该分支根本不读
		// api_server_skip_verify_hostname —— 与本行无关，故强制 true、不看该列；
		// kubeconfig 分支保持既有行为不动（本条只修 token 形态）。
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // 与原版 unsafe trust + unsafe hostname verifier 语义一致
	default:
		var kc KubeConfig
		if err := json.Unmarshal([]byte(row.ImportSecretInfo), &kc); err != nil {
			return nil, fmt.Errorf("解析集群 %s 的 kubeconfig 失败: %w", row.Name, err)
		}
		if kc.CertificateAuthorityData != "" {
			pool, err := caPool(kc.CertificateAuthorityData)
			if err != nil {
				return nil, fmt.Errorf("解析集群 %s 的 CA 失败: %w", row.Name, err)
			}
			tlsCfg.RootCAs = pool
		}
		if kc.ClientCertificateData != "" && kc.ClientKeyData != "" {
			cert, err := tls.X509KeyPair(
				decodeBase64(kc.ClientCertificateData),
				decodeBase64(kc.ClientKeyData),
			)
			if err != nil {
				return nil, fmt.Errorf("解析集群 %s 的客户端证书失败: %w", row.Name, err)
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}
		if kc.Token != "" {
			c.BearerToken = kc.Token
		}
	}
	c.TLSConfig = tlsCfg
	// 对齐原版 ClientBuilderUtils.jdkHttpClientBuilder：
	// 仅 connectTimeout=10s、强制 HTTP/1.1，**没有**响应/读超时 ——
	// 大资源列表（pods/secrets 等）在慢链路上要拉几分钟，整体超时会把
	// 全量同步打成 failed 并触发数据洞（cache-data-count 归 0）。
	// http.Client.Timeout=0 即无总期限；连接建立由 Dialer 的 10s 把关。
	c.HTTP = &http.Client{
		// breakerTransport 对齐原版 RestTemplateInterceptorHealthGuard：
		// 该集群所有出站请求都经过健康熔断（打开时快速失败）。
		Transport: &breakerTransport{
			clusterID:    row.ID,
			apiServerURL: host,
			base: &http.Transport{
				TLSClientConfig: tlsCfg,
				DialContext: (&net.Dialer{
					Timeout: 10 * time.Second, // 原版 CONNECT_TIMEOUT_SECONDS = 10
				}).DialContext,
				ForceAttemptHTTP2:   false, // 原版强制 HTTP_1_1
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
	actual, _ := clientCache.LoadOrStore(fp, c)
	return actual.(*Client), nil
}

// decodeBase64 解 base64（容忍标准与 URL 两种编码、容忍缺失填充）。
func decodeBase64(s string) []byte {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b
		}
	}
	// 兜底：补齐填充再试一次
	if m := len(s) % 4; m != 0 {
		if b, err := base64.StdEncoding.DecodeString(s + strings.Repeat("=", 4-m)); err == nil {
			return b
		}
	}
	return []byte(s)
}

// caPool 构造只含指定 CA 的证书池。
func caPool(caData string) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(decodeBase64(caData)) {
		return nil, errors.New("CA 数据不是合法的 PEM")
	}
	return pool, nil
}
