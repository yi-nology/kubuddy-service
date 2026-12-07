package service

// 集群证书到期快照（对齐原 cn.kuboard.cluster.certificate.*，上游 v4.3.7.1 新增）。
//
// 上游语义（ClusterCertificateService）：
//
//   · 零特权采集：apiserver 服务端证书靠**一次 TLS 握手**读取；Kuboard 客户端
//     证书与集群 CA 由导入凭据（import_secret_info）本地解析。
//   · 快照缓存 6 小时；过期时**后台异步**刷新，首访返回空列表并置 refreshing=true。
//   · refresh 端点不阻塞：立即返回当前快照（refreshing=true），采完再读即可。
//   · 集群不存在 ⇒ 404 "<uid> not found."（KuboardException，不是别处的
//     "cluster.kuboard.cn/v4/Cluster/<name> is not found."——那文案属于别的路径）。

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// ---------------------------------------------------------------------------
// 常量（对齐上游字面量）
// ---------------------------------------------------------------------------

const (
	// certFreshTTL 对齐上游 ClusterCertificateService.FRESH_TTL = 6 小时。
	certFreshTTL = 6 * time.Hour

	// certExpiringThresholdDays 对齐 ClusterCertificateStatus.EXPIRING_THRESHOLD_DAYS。
	certExpiringThresholdDays = 30

	// 证书状态取值（对齐 ClusterCertificateStatus）。
	certStatusValid       = "valid"
	certStatusExpiring    = "expiring"
	certStatusExpired     = "expired"
	certStatusNotYetValid = "not-yet-valid"
	certStatusUnknown     = "unknown"

	// scope 取值。
	certScopeKuboardClient = "kuboard-client"
	certScopeCA            = "ca"
	certScopeAccessToken   = "access-token"
	certScopeAPIServer     = "apiserver"

	// source 取值。
	certSourceKubeconfigLocal = "kubeconfig-local"
	certSourceTokenLocal      = "token-local"
	certSourceAPIServerTLS    = "apiserver-tls"

	// warning code 取值。
	certWarnKubeconfigParseFailed = "kubeconfig-cert-parse-failed"
	certWarnAPIServerProbeFailed  = "apiserver-cert-probe-failed"
	certWarnAPIServerNotTLS       = "apiserver-not-tls"
	certWarnAPIServerHostMismatch = "apiserver-cert-host-mismatch"

	// certProbeTimeout 对齐上游 ApiserverTlsCertificateCollector.REQUEST_TIMEOUT = 5s。
	certProbeTimeout = 5 * time.Second
)

// ---------------------------------------------------------------------------
// 快照缓存（对齐上游 ConcurrentHashMap + inflight 两张表）
// ---------------------------------------------------------------------------

// certSnapshot 是采集完成的原始快照（尚未按「此刻」算状态）。
type certSnapshot struct {
	clusterID   string
	clusterName string
	importType  string
	collectedAt time.Time
	items       []*certItem
	warnings    []*certWarning
}

// certItem 是一张证书的原始信息（status / daysRemaining 在「视图」阶段算）。
type certItem struct {
	key       string
	scope     string
	subject   string
	issuer    string
	notBefore *time.Time
	notAfter  *time.Time
	ca        bool
	source    string
	message   string
}

// certWarning 是采集告警。
type certWarning struct {
	code   string
	detail string
}

var (
	certSnapshots sync.Map // clusterID -> *certSnapshot
	certInflight  sync.Map // clusterID -> struct{}（采集进行中标记）
)

// ---------------------------------------------------------------------------
// 路由注册
// ---------------------------------------------------------------------------

func init() {
	Register("ClusterController.getClusterCertificates", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getClusterCertificates(ctx, c, req)
	})
	Register("ClusterController.refreshClusterCertificates", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().refreshClusterCertificates(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 端点实现
// ---------------------------------------------------------------------------

// getClusterCertificates 实现 GET /api/cluster.kuboard.cn/v4/cluster/{uid}/certificates。
//
// 对齐上游 ClusterCertificateService.getReport：快照不新鲜 ⇒ 触发后台采集，
// 本次返回**当前**快照（可能为空列表）+ refreshing=true。
func (s *Services) getClusterCertificates(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerGetClusterCertificatesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	row, found := s.requireClusterByUID(r.UID)
	if !found {
		response.Fail(c, http.StatusNotFound, r.UID+" not found.")
		return
	}

	snapshot, _ := certSnapshots.Load(row.ID)
	fresh := certSnapshotFresh(snapshot)
	if !fresh {
		s.triggerCertCollect(row)
	}
	_, refreshing := certInflight.Load(row.ID)
	response.OK(c, certView(row, snapshot, refreshing))
}

// refreshClusterCertificates 实现 POST .../cluster/{uid}/certificates/refresh。
//
// 上游语义：不阻塞 —— 立即返回当前快照并置 refreshing=true，采集完成后再次
// 读取即可。
func (s *Services) refreshClusterCertificates(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerRefreshClusterCertificatesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	row, found := s.requireClusterByUID(r.UID)
	if !found {
		response.Fail(c, http.StatusNotFound, r.UID+" not found.")
		return
	}

	s.triggerCertCollect(row)
	snapshot, _ := certSnapshots.Load(row.ID)
	response.OK(c, certView(row, snapshot, true))
}

// requireClusterByUID 按 uid 取集群行（软删过滤由 gorm 软删插件处理）。
func (s *Services) requireClusterByUID(uid string) (*db.TableCluster, bool) {
	var row db.TableCluster
	if err := s.DB.Where("id = ?", uid).First(&row).Error; err != nil {
		return nil, false
	}
	return &row, true
}

// certSnapshotFresh 判断快照是否仍在 6 小时有效期内（对齐上游 isFresh）。
func certSnapshotFresh(v any) bool {
	snap, ok := v.(*certSnapshot)
	if !ok || snap == nil || snap.collectedAt.IsZero() {
		return false
	}
	age := time.Since(snap.collectedAt)
	return age >= 0 && age < certFreshTTL
}

// triggerCertCollect 触发后台采集（同一集群同时只跑一次，对齐上游 inflight 去重）。
func (s *Services) triggerCertCollect(row *db.TableCluster) {
	if _, loaded := certInflight.LoadOrStore(row.ID, struct{}{}); loaded {
		return
	}
	// async.GoSafe：采集在后台跑，panic 不得带崩整个进程。
	async.GoSafe(func() {
		defer certInflight.Delete(row.ID)
		snap := s.collectClusterCertificates(row)
		certSnapshots.Store(row.ID, snap)
	})
}

// certView 把快照渲染成对外视图（对齐上游 view + decorate）。
//
// 关键点：clusterId / clusterName / importType 取**当前集群实体**（不是快照里的
// 旧值），stale = 有快照但已过期，refreshing = 此刻是否有采集在跑。
func certView(row *db.TableCluster, snapshot any, refreshing bool) *cluster.KubuddyClusterCertificateReport {
	report := &cluster.KubuddyClusterCertificateReport{
		ClusterId:   row.ID,
		ClusterName: row.Name,
		ImportType:  row.ImportType,
		Items:       []*cluster.KubuddyClusterCertificate{},
		Warnings:    []*cluster.KubuddyClusterCertificateWarning{},
	}

	snap, _ := snapshot.(*certSnapshot)
	if snap == nil {
		report.Stale = false
		report.Refreshing = refreshing
		return report
	}

	report.CollectedAt = response.FormatTime(snap.collectedAt)
	report.Stale = !certSnapshotFresh(snap)
	report.Refreshing = refreshing

	now := time.Now()
	for _, it := range snap.items {
		report.Items = append(report.Items, certDecorate(it, now))
	}
	for _, w := range snap.warnings {
		report.Warnings = append(report.Warnings, &cluster.KubuddyClusterCertificateWarning{
			Code:   w.code,
			Detail: w.detail,
		})
	}
	return report
}

// certDecorate 补上 status 与 daysRemaining（对齐上游 decorate）。
func certDecorate(src *certItem, now time.Time) *cluster.KubuddyClusterCertificate {
	out := &cluster.KubuddyClusterCertificate{
		Key:     src.key,
		Scope:   src.scope,
		Subject: src.subject,
		Issuer:  src.issuer,
		Ca:      src.ca,
		Source:  src.source,
		Message: src.message,
		Status:  certResolveStatus(src.notBefore, src.notAfter, now),
	}
	if src.notBefore != nil {
		out.NotBefore = response.FormatTime(*src.notBefore)
	}
	if src.notAfter != nil {
		out.NotAfter = response.FormatTime(*src.notAfter)
		out.DaysRemaining = int32(certDaysRemaining(src.notAfter, now))
	}
	return out
}

// certDaysRemaining 对齐上游 daysRemaining：floor((notAfter-now)/1天)。
func certDaysRemaining(notAfter *time.Time, now time.Time) int {
	if notAfter == nil {
		return 0
	}
	diff := notAfter.Sub(now)
	return int(diff / (24 * time.Hour))
}

// certResolveStatus 对齐上游 ClusterCertificateStatus.resolve。
func certResolveStatus(notBefore, notAfter *time.Time, now time.Time) string {
	if notAfter == nil {
		return certStatusUnknown
	}
	if !notAfter.After(now) {
		return certStatusExpired
	}
	if notBefore != nil && notBefore.After(now) {
		return certStatusNotYetValid
	}
	if certDaysRemaining(notAfter, now) <= certExpiringThresholdDays {
		return certStatusExpiring
	}
	return certStatusValid
}

// ---------------------------------------------------------------------------
// 采集
// ---------------------------------------------------------------------------

// collectClusterCertificates 采集一份快照（对齐上游 collect）。
//
// 两个采集器各自 try/catch：失败只记 warning，不影响另一个。
func (s *Services) collectClusterCertificates(row *db.TableCluster) *certSnapshot {
	snap := &certSnapshot{
		clusterID:   row.ID,
		clusterName: row.Name,
		importType:  row.ImportType,
		collectedAt: time.Now(),
		items:       []*certItem{},
		warnings:    []*certWarning{},
	}

	if items, warns, err := collectKubeconfigCertificates(row); err != nil {
		snap.warnings = append(snap.warnings, &certWarning{
			code:   certWarnKubeconfigParseFailed,
			detail: err.Error(),
		})
	} else {
		snap.items = append(snap.items, items...)
		snap.warnings = append(snap.warnings, warns...)
	}

	if items, warns, err := collectAPIServerCertificates(row); err != nil {
		snap.warnings = append(snap.warnings, &certWarning{
			code:   certWarnAPIServerProbeFailed,
			detail: err.Error(),
		})
	} else {
		snap.items = append(snap.items, items...)
		snap.warnings = append(snap.warnings, warns...)
	}

	return snap
}

// collectKubeconfigCertificates 解析导入凭据里的客户端证书与集群 CA。
//
// 对齐上游 KubeconfigCertificateCollector：
//
//	kubeconfig 形态 ⇒ 客户端证书链（key=kuboard-client）+ CA 链（key=cluster-ca）
//	token 形态      ⇒ 解析 JWT exp ⇒ 一条 access-token 条目（不可解析 ⇒ 无条目）
func collectKubeconfigCertificates(row *db.TableCluster) ([]*certItem, []*certWarning, error) {
	warnings := []*certWarning{}
	switch strings.ToLower(row.ImportType) {
	case "kubeconfig":
		var kc struct {
			CertificateAuthorityData string `json:"certificateAuthorityData"`
			ClientCertificateData    string `json:"clientCertificateData"`
			ClientKeyData            string `json:"clientKeyData"`
			Token                    string `json:"token"`
		}
		if err := json.Unmarshal([]byte(row.ImportSecretInfo), &kc); err != nil {
			return nil, warnings, err
		}
		items := []*certItem{}
		clientItems, warns := certItemsFromBase64PEM(kc.ClientCertificateData, "kuboard-client", certScopeKuboardClient, certSourceKubeconfigLocal, warnings)
		items = append(items, clientItems...)
		caItems, warns2 := certItemsFromBase64PEM(kc.CertificateAuthorityData, "cluster-ca", certScopeCA, certSourceKubeconfigLocal, warnings)
		items = append(items, caItems...)
		warnings = append(warnings, warns...)
		warnings = append(warnings, warns2...)
		return items, warnings, nil
	case "token":
		exp, ok := certJWTExpiration(row.ImportSecretInfo)
		if !ok {
			return []*certItem{}, warnings, nil
		}
		return []*certItem{{
			key:      "access-token",
			scope:    certScopeAccessToken,
			source:   certSourceTokenLocal,
			ca:       false,
			notAfter: &exp,
		}}, warnings, nil
	default:
		return []*certItem{}, warnings, nil
	}
}

// certItemsFromBase64PEM 解析 base64 编码的 PEM 证书链。
//
// 对齐上游 toItems：第 0 张 key=baseKey，第 i 张 key=baseKey+"-chain-"+i；
// 解析失败 ⇒ warning（code=kubeconfig-cert-parse-failed）。
func certItemsFromBase64PEM(base64PEM, baseKey, scope, source string, warnings []*certWarning) ([]*certItem, []*certWarning) {
	if strings.TrimSpace(base64PEM) == "" {
		return []*certItem{}, warnings
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(base64PEM))
	if err != nil {
		// 容忍 URL 编码与缺失填充（上游用 MIME decoder，容错更宽）。
		raw, err = certDecodeBase64Loose(base64PEM)
		if err != nil {
			warnings = append(warnings, &certWarning{
				code:   certWarnKubeconfigParseFailed,
				detail: baseKey + ": " + err.Error(),
			})
			return []*certItem{}, warnings
		}
	}
	certs, err := certParsePEM(raw)
	if err != nil {
		warnings = append(warnings, &certWarning{
			code:   certWarnKubeconfigParseFailed,
			detail: baseKey + ": " + err.Error(),
		})
		return []*certItem{}, warnings
	}
	items := make([]*certItem, 0, len(certs))
	for i, c := range certs {
		key := baseKey
		if i > 0 {
			key = fmt.Sprintf("%s-chain-%d", baseKey, i)
		}
		items = append(items, &certItem{
			key:       key,
			scope:     scope,
			subject:   c.Subject.String(),
			issuer:    c.Issuer.String(),
			notBefore: certTimePtr(c.NotBefore),
			notAfter:  certTimePtr(c.NotAfter),
			ca:        c.IsCA,
			source:    source,
		})
	}
	return items, warnings
}

// certDecodeBase64Loose 宽容 base64 解码（标准 / URL / 缺填充）。
func certDecodeBase64Loose(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	encs := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	for _, enc := range encs {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	if m := len(s) % 4; m != 0 {
		if b, err := base64.StdEncoding.DecodeString(s + strings.Repeat("=", 4-m)); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("不是合法的 base64")
}

// certParsePEM 解析 PEM 里的全部 X509 证书（对齐上游 PemCertificateParser.parsePem）。
func certParsePEM(pemBytes []byte) ([]*x509.Certificate, error) {
	if len(pemBytes) == 0 {
		return nil, nil
	}
	certs := []*x509.Certificate{}
	rest := pemBytes
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, errors.New("PEM 里没有 X509 证书")
	}
	return certs, nil
}

// certJWTExpiration 解析 JWT 的 exp（对齐上游 parseJwtExpiration）。
//
// 非 JWT / 无 exp / 解析失败 ⇒ ok=false（上游返回 null ⇒ 不产出条目）。
func certJWTExpiration(token string) (time.Time, bool) {
	t := strings.TrimSpace(token)
	if t == "" {
		return time.Time{}, false
	}
	if trimmed, ok := strings.CutPrefix(t, "Bearer "); ok {
		t = strings.TrimSpace(trimmed)
	}
	parts := strings.Split(t, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return time.Time{}, false
		}
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, false
	}
	exp, ok := claims["exp"].(float64)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(int64(exp), 0), true
}

// collectAPIServerCertificates 用一次 TLS 握手读 apiserver 服务端证书链。
//
// 对齐上游 ApiserverTlsCertificateCollector：
//
//	· 地址不是 https ⇒ warning(apiserver-not-tls)
//	· 握手失败 / 无 TLS 会话 ⇒ warning(apiserver-cert-probe-failed)
//	· 主机名与证书 SAN 不匹配 ⇒ warning(apiserver-cert-host-mismatch)
func collectAPIServerCertificates(row *db.TableCluster) ([]*certItem, []*certWarning, error) {
	warnings := []*certWarning{}
	apiServerURL := strings.TrimSpace(row.APIServerURL)
	if apiServerURL == "" || !strings.HasPrefix(apiServerURL, "https://") {
		warnings = append(warnings, &certWarning{code: certWarnAPIServerNotTLS, detail: apiServerURL})
		return []*certItem{}, warnings, nil
	}

	u, err := url.Parse(apiServerURL)
	if err != nil {
		warnings = append(warnings, &certWarning{code: certWarnAPIServerProbeFailed, detail: err.Error()})
		return []*certItem{}, warnings, nil
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	}

	tlsCfg, err := certProbeTLSConfig(row)
	if err != nil {
		warnings = append(warnings, &certWarning{code: certWarnAPIServerProbeFailed, detail: err.Error()})
		return []*certItem{}, warnings, nil
	}
	if !tlsCfg.InsecureSkipVerify {
		tlsCfg.ServerName = host
	}

	dialer := &net.Dialer{Timeout: certProbeTimeout}
	conn, err := tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(host, port), tlsCfg)
	if err != nil {
		warnings = append(warnings, &certWarning{code: certWarnAPIServerProbeFailed, detail: err.Error()})
		return []*certItem{}, warnings, nil
	}
	defer func() { _ = conn.Close() }()

	chain := conn.ConnectionState().PeerCertificates
	if len(chain) == 0 {
		warnings = append(warnings, &certWarning{
			code:   certWarnAPIServerProbeFailed,
			detail: "no TLS session on response",
		})
		return []*certItem{}, warnings, nil
	}

	items := make([]*certItem, 0, len(chain))
	for i, c := range chain {
		key := "apiserver-serving"
		if i > 0 {
			key = fmt.Sprintf("apiserver-chain-%d", i)
		}
		items = append(items, &certItem{
			key:       key,
			scope:     certScopeAPIServer,
			subject:   c.Subject.String(),
			issuer:    c.Issuer.String(),
			notBefore: certTimePtr(c.NotBefore),
			notAfter:  certTimePtr(c.NotAfter),
			ca:        c.IsCA,
			source:    certSourceAPIServerTLS,
		})
	}

	if host != "" && !certSANMatches(host, chain[0]) {
		warnings = append(warnings, &certWarning{code: certWarnAPIServerHostMismatch, detail: host})
	}
	return items, warnings, nil
}

// certProbeTLSConfig 构造探测用 TLS 配置（复用集群凭据的信任口径）。
func certProbeTLSConfig(row *db.TableCluster) (*tls.Config, error) {
	cfg := &tls.Config{
		InsecureSkipVerify: row.APIServerSkipVerifyHostname, //nolint:gosec // 与原版 api_server_skip_verify_hostname 语义一致
		MinVersion:         tls.VersionTLS12,
	}
	switch strings.ToLower(row.ImportType) {
	case "token":
		// 与 pkg/cluster.BuildClient 的 token 分支一致：信任任意证书 + 跳过主机名校验。
		cfg.InsecureSkipVerify = true //nolint:gosec // 对齐原版 unsafe trust + unsafe hostname verifier
	default:
		var kc struct {
			CertificateAuthorityData string `json:"certificateAuthorityData"`
			ClientCertificateData    string `json:"clientCertificateData"`
			ClientKeyData            string `json:"clientKeyData"`
		}
		if err := json.Unmarshal([]byte(row.ImportSecretInfo), &kc); err != nil {
			return nil, fmt.Errorf("解析集群 %s 的 kubeconfig 失败: %w", row.Name, err)
		}
		if kc.CertificateAuthorityData != "" {
			raw, err := certDecodeBase64Loose(kc.CertificateAuthorityData)
			if err != nil {
				return nil, fmt.Errorf("解析集群 %s 的 CA 失败: %w", row.Name, err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(raw) {
				return nil, fmt.Errorf("解析集群 %s 的 CA 失败: CA 数据不是合法的 PEM", row.Name)
			}
			cfg.RootCAs = pool
		}
		if kc.ClientCertificateData != "" && kc.ClientKeyData != "" {
			certPEM, err := certDecodeBase64Loose(kc.ClientCertificateData)
			if err != nil {
				return nil, fmt.Errorf("解析集群 %s 的客户端证书失败: %w", row.Name, err)
			}
			keyPEM, err := certDecodeBase64Loose(kc.ClientKeyData)
			if err != nil {
				return nil, fmt.Errorf("解析集群 %s 的客户端证书失败: %w", row.Name, err)
			}
			pair, err := tls.X509KeyPair(certPEM, keyPEM)
			if err != nil {
				return nil, fmt.Errorf("解析集群 %s 的客户端证书失败: %w", row.Name, err)
			}
			cfg.Certificates = []tls.Certificate{pair}
		}
	}
	return cfg, nil
}

// certSANMatches 判断主机名是否落在证书 SAN 里（对齐上游 SubjectAltNames.matches）。
//
// 规则：无 SAN ⇒ 视为匹配（上游返回 true）；host 是 IP 字面量 ⇒ 只看 IP SAN；
// 否则只看 DNS SAN，且支持 "*.example.com" 通配（通配只匹配一级前缀）。
func certSANMatches(host string, cert *x509.Certificate) bool {
	if host == "" || cert == nil {
		return true
	}
	hostIsIP := net.ParseIP(host) != nil
	hostLower := strings.ToLower(host)

	hasSAN := len(cert.DNSNames) > 0 || len(cert.IPAddresses) > 0
	if !hasSAN {
		return true
	}
	if hostIsIP {
		for _, ip := range cert.IPAddresses {
			if ip.String() == host {
				return true
			}
		}
		return false
	}
	for _, dns := range cert.DNSNames {
		candidate := strings.ToLower(dns)
		if candidate == hostLower {
			return true
		}
		if certWildcardMatch(hostLower, candidate) {
			return true
		}
	}
	return false
}

// certTimePtr 取证书时间的指针（副本，避免共享同一个结构体字段）。
func certTimePtr(t time.Time) *time.Time {
	v := t
	return &v
}

// certWildcardMatch 对齐上游 matchesWildcard："*.x" 只匹配一级前缀。
func certWildcardMatch(host, pattern string) bool {
	if !strings.HasPrefix(pattern, "*.") {
		return false
	}
	suffix := pattern[1:]
	if !strings.HasSuffix(host, suffix) {
		return false
	}
	prefix := host[:len(host)-len(suffix)]
	return prefix != "" && !strings.Contains(prefix, ".")
}
