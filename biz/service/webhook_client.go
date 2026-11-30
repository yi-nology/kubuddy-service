package service

// ISSUE-005 webhook 用户源客户端（对齐原版 cn.kuboard.webhook.KuboardUserDetailsWebhook）。
//
// 协议（KuboardWebhookUserSpi，外部 jar 实现）：
//
//	POST {baseUrl}                          认证：{"username","password"} → KuboardWebhookResponse<Void>
//	GET  {baseUrl}?pageNum&pageSize&username 用户列表 → KuboardWebhookResponse<KuboardWebhookPage<...>>
//	GET  {baseUrl}?username=X                按 username 取用户（同页信封，取 list[0]）
//
// 共享密钥（ConfigLogin.webhookSharedSecret 非空时启用）：
//
//	请求头 X-Kuboard-Webhook-Signature: sha256=hex(HMAC-SHA256(body, secret))
//	响应头 X-Kuboard-Webhook-Response-Signature 校验：
//	  · 缺头 ⇒ warn + fail-open（向后兼容，原版同款）
//	  · 不匹配 ⇒ 502 WebhookError: response signature verification failed
//
// 错误映射（KuboardWebhookResponse.code，对齐 codeToException）：
//
//	0 = ok
//	1 = 500 "WebhookMsg: {message}    Details: {details}"（BadCredentialsException）
//	2 = 500 "Webhook: BadCredentials"（hideUserNotFoundExceptions）或
//	    500 "WebhookMsg: {message}    Details: {details}"（UsernameNotFoundException）
//	3 = 502 "WebhookError: POST {url}{message}   {details}"（注意 url 后无空格、details 前 3 空格）
//	HTTP 非 2xx / 解析失败 ⇒ 502 "WebhookError: {method} {url}{...}"（unexpectedException）
//
// HTTP 客户端：对齐原版 RestClient.create()——无超时（连接/读均无限）。

import (
	"context"
	"crypto"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/logx"
	"github.com/oekit/pkg/timex"
	"github.com/oekit/pkg/webhook"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// webhook 协议信封（KuboardWebhookResponse<T>）。
type webhookResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Details string          `json:"details"`
	Data    json.RawMessage `json:"data"`
}

// webhookUser 对应 KuboardWebhookUser。
type webhookUser struct {
	Username   string          `json:"username"`
	FullName   *string         `json:"fullName"`
	Email      *string         `json:"email"`
	Groups     []string        `json:"groups"`
	CreateTime json.RawMessage `json:"createTime"`
}

// webhookPage 对应 KuboardWebhookPage<T>。
type webhookPage struct {
	List     []webhookUser `json:"list"`
	PageNum  int64         `json:"pageNum"`
	PageSize int64         `json:"pageSize"`
	Total    int64         `json:"total"`
}

// webhookHTTPClient 对齐原版 RestClient.create()：无超时。
var webhookHTTPClient = &http.Client{}

// webhookHeaderRequestSignature / webhookHeaderResponseSignature 是协议签名头。
const (
	webhookHeaderRequestSignature  = "X-Kuboard-Webhook-Signature"
	webhookHeaderResponseSignature = "X-Kuboard-Webhook-Response-Signature"
)

// webhookConfig 读取 webhook 配置（ConfigLogin 三字段）。
func (s *Services) webhookConfig() (url, secret string, enabled bool) {
	cfg := s.Conf.LoadConfigLogin()
	return cfg.UserRepositoryWebhookURL, cfg.WebhookSharedSecret, cfg.EnableUserRepositoryWebhook
}

// webhookSign 生成请求签名（KbHmacSigner.signHex：HMAC-SHA256 小写 hex）。
//
// 前置条件：secret 必须非空——两个调用点均在 `if secret != ""` 守卫内；
// SignHMAC 对空 secret 是 fail-fast panic（比「空密钥签名」这种静默降级更安全）。
func webhookSign(data, secret string) string {
	return webhook.SignHMAC([]byte(secret), crypto.SHA256, []byte(data),
		webhook.WithSignaturePrefix("sha256="))
}

// webhookConstantTimeEqualsHex 对齐 KbHmacSigner.constantTimeEqualsHex
// （MessageDigest.isEqual 语义）。
func webhookConstantTimeEqualsHex(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}

// webhookParseTime 解析 createTime：Jackson 默认把 Date 序列化为 epoch millis
// 数字；兼容 ISO 字符串形态。
func webhookParseTime(raw json.RawMessage) *time.Time {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var millis int64
	if err := jsonUnmarshal(raw, &millis); err == nil {
		t := time.UnixMilli(millis)
		return &t
	}
	var s string
	if err := jsonUnmarshal(raw, &s); err == nil && s != "" {
		if t, ok := timex.ParseFirst(s, time.RFC3339, "2006-01-02 15:04:05"); ok {
			return &t
		}
	}
	return nil
}

// webhookQueryURL 用 net/url 编码 GET query（对齐原版 UriComponentsBuilder
// .queryParam(...).build() 的百分号编码；此前裸拼 fmt.Sprintf，username 带
// & / 空格 / 中文时会截断参数或发出非法请求行）。参数按 key 排序输出
// （url.Values.Encode 语义），与原版 pageNum,pageSize,username 的书写序一致。
func webhookQueryURL(base string, params map[string]string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// webhookUnexpectedException 对齐原版 unexpectedException：
//
//	502 "WebhookError: {method} {url}{err or 协议不合规文案}"
func webhookUnexpectedException(method, url, errMsg string) (int, string) {
	if errMsg == "" {
		errMsg = "Webhook Response doesnot comply with the KuboardWebhookUserSpi protocol"
	}
	return http.StatusBadGateway, "WebhookError: " + method + " " + url + errMsg
}

// webhookCodeToException 对齐原版 codeToException。
// 返回 (0, "") 表示成功。
func (s *Services) webhookCodeToException(username, baseUrl string, resp *webhookResp) (int, string) {
	switch resp.Code {
	case 0:
		return 0, ""
	case 1:
		// BadCredentialsException → 500
		return http.StatusInternalServerError,
			"WebhookMsg: " + resp.Message + "    Details: " + resp.Details
	case 2:
		cfg := s.Conf.LoadConfigLogin()
		if cfg.HideUserNotFoundExceptions {
			return http.StatusInternalServerError, "Webhook: BadCredentials"
		}
		return http.StatusInternalServerError,
			"WebhookMsg: " + resp.Message + "    Details: " + resp.Details
	case 3:
		// KuboardException(BAD_GATEWAY)："POST " + baseUrl + message + "   " + details
		// （baseUrl 后无空格，details 前 3 个空格）
		return http.StatusBadGateway,
			"WebhookError: POST " + baseUrl + resp.Message + "   " + resp.Details
	}
	return 0, ""
}

// webhookSerializeAuthRequest 序列化认证请求（对齐 new ObjectMapper() 声明序：
// username, password）。
func webhookSerializeAuthRequest(username, password string) string {
	data, _ := jsonMarshal(orderedmap.New().
		Put("username", username).
		Put("password", password))
	return string(data)
}

// webhookAuthenticate 对齐原版 authenticate(KuboardWebhookAuthenticateRequest)。
// 返回 (0, "") 表示认证成功，否则 (httpStatus, message)。
func (s *Services) webhookAuthenticate(username, password string) (int, string) {
	baseUrl, secret, _ := s.webhookConfig()

	body := webhookSerializeAuthRequest(username, password)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseUrl, strings.NewReader(body))
	if err != nil {
		return webhookUnexpectedException("POST", baseUrl, err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set(webhookHeaderRequestSignature, webhookSign(body, secret))
	}
	logx.Debug("post webhook", "url", baseUrl, "signed", secret != "")

	resp, err := webhookHTTPClient.Do(req)
	if err != nil {
		return webhookUnexpectedException("POST", baseUrl, err.Error())
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return webhookUnexpectedException("POST", baseUrl, err.Error())
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// HttpClientErrorException(status, body).getMessage() = "{statusCode} {body}"（orig 实测形态）
		msg := fmt.Sprintf("%d %s", resp.StatusCode, string(raw))
		return webhookUnexpectedException("POST", baseUrl, msg)
	}

	// 响应签名校验（共享密钥非空时）：缺头 fail-open；不匹配 ⇒ 502
	if secret != "" {
		sig := resp.Header.Get(webhookHeaderResponseSignature)
		if sig != "" {
			expected := webhookSign(string(raw), secret)
			if !webhookConstantTimeEqualsHex(expected, sig) {
				logx.Error("Webhook response signature verification failed", "expected", expected, "got", sig)
				return http.StatusBadGateway, "WebhookError: response signature verification failed"
			}
		} else {
			logx.Warn("Webhook sharedSecret configured, but response does not carry " +
				webhookHeaderResponseSignature + " header; response signature NOT verified (backwards-compatible fail-open)")
		}
	}

	var result webhookResp
	if err := jsonUnmarshal(raw, &result); err != nil {
		return webhookUnexpectedException("POST", baseUrl, err.Error())
	}
	return s.webhookCodeToException(username, baseUrl, &result)
}

// webhookFindByUsername 对齐原版 findByUsername。
// 成功返回用户；list 空 ⇒ 404 "Webhook user {username} not found"（KuboardException）。
func (s *Services) webhookFindByUsername(username string) (*webhookUser, int, string) {
	baseUrl, _, _ := s.webhookConfig()

	reqURL, err := webhookQueryURL(baseUrl, map[string]string{"username": username})
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, reqURL, nil)
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	logx.Debug("get webhook", "url", baseUrl)

	resp, err := webhookHTTPClient.Do(req)
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("%d %s", resp.StatusCode, string(raw))
		st, msg2 := webhookUnexpectedException("GET", baseUrl, msg)
		return nil, st, msg2
	}

	var result webhookResp
	if err := jsonUnmarshal(raw, &result); err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	if st, msg := s.webhookCodeToException(username, baseUrl, &result); st != 0 {
		return nil, st, msg
	}

	var page webhookPage
	if len(result.Data) > 0 && string(result.Data) != "null" {
		if err := jsonUnmarshal(result.Data, &page); err != nil {
			st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
			return nil, st, msg
		}
	}
	if len(page.List) == 0 {
		return nil, http.StatusNotFound, "Webhook user " + username + " not found"
	}
	wu := page.List[0]
	return &wu, 0, ""
}

// webhookList 对齐原版 list(pageNum, pageSize, username)。
// webhook 未启用 ⇒ 空页（原版同款，不是错误）。
func (s *Services) webhookList(pageNum, pageSize int64, username string) (*webhookPage, int, string) {
	if _, _, enabled := s.webhookConfig(); !enabled {
		return &webhookPage{}, 0, ""
	}
	baseUrl, _, _ := s.webhookConfig()
	reqUrl, err := webhookQueryURL(baseUrl, map[string]string{
		"pageNum":  strconv.FormatInt(pageNum, 10),
		"pageSize": strconv.FormatInt(pageSize, 10),
		"username": username,
	})
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, reqUrl, nil)
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	logx.Debug("get webhook", "url", baseUrl)

	resp, err := webhookHTTPClient.Do(req)
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("%d %s", resp.StatusCode, string(raw))
		st, msg2 := webhookUnexpectedException("GET", baseUrl, msg)
		return nil, st, msg2
	}

	var result webhookResp
	if err := jsonUnmarshal(raw, &result); err != nil {
		st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
		return nil, st, msg
	}
	if st, msg := s.webhookCodeToException(username, baseUrl, &result); st != 0 {
		return nil, st, msg
	}

	var page webhookPage
	if len(result.Data) > 0 && string(result.Data) != "null" {
		if err := jsonUnmarshal(result.Data, &page); err != nil {
			st, msg := webhookUnexpectedException("GET", baseUrl, err.Error())
			return nil, st, msg
		}
	}
	return &page, 0, ""
}

// webhookEnsureUserRow 对齐 WebhookUserProvisioningService.ensureWebhookUserRow：
// 插入 webhook 用户行（source=webhook、password=NULL、status=enabled）；
// 唯一键冲突 ⇒ 回落 selectOne 并按需更新 full_name/email/username。
func (s *Services) webhookEnsureUserRow(username, fullName, email string) (db.TableUser, int, string) {
	// 原版 WebhookUserProvisioningService.ensureWebhookUserRow：insert 时
	// entity.setFullName(fullName)/setEmail(email) **无条件**赋值 ⇒ 空串存 ""
	// 而不是 NULL（WebhookUserProvisioningService.java:57-66）。
	entity := db.TableUser{
		ID:       authNextUid(),
		Username: &username,
		Source:   authSourceWebhook,
		FullName: &fullName,
		Email:    &email,
		Status:   UserStatusEnabled,
	}

	if err := s.DB.Create(&entity).Error; err != nil {
		// 唯一键 (source, username) 冲突 ⇒ 回落 selectOne + 更新
		var existing db.TableUser
		if err := s.DB.Where("username = ? AND source = ?", username, authSourceWebhook).
			First(&existing).Error; err != nil {
			logx.Warn("duplicate but selectOne returned null for webhook_username=" + username)
			return db.TableUser{}, http.StatusInternalServerError, err.Error()
		}

		// 原版条件是 `fullName != null && !fullName.equals(existing.getFullName())`
		// ——**取到字段就覆盖（含空串）**，此前 Go 多了 `!= ""` 前置，
		// 远端把 fullName 清空时影子行永远留着旧值（WebhookUserProvisioningService.java:75-82）。
		needsUpdate := false
		updates := map[string]any{}
		if fullName != derefStr(existing.FullName) {
			updates["full_name"] = fullName
			needsUpdate = true
		}
		if email != derefStr(existing.Email) {
			updates["email"] = email
			needsUpdate = true
		}
		if derefStr(existing.Username) == "" {
			updates["username"] = username
			needsUpdate = true
		}
		if needsUpdate {
			if err := s.DB.Model(&db.TableUser{}).Where("id = ?", existing.ID).
				Updates(updates).Error; err != nil {
				return db.TableUser{}, http.StatusInternalServerError, err.Error()
			}
			existing.FullName = &fullName
			existing.Email = &email
			if derefStr(existing.Username) == "" {
				existing.Username = &username
			}
		}
		logx.Info("ensured webhook user row username=" + username + " id=" + existing.ID + " (existing)")
		return existing, 0, ""
	}
	logx.Info("ensured webhook user row username=" + username + " id=" + entity.ID)
	return entity, 0, ""
}

// webhookResolveUsername 对齐 resolveWebhookUsername：
// 按 id 查用户行，username 非空 ⇒ username；否则 warn + 原始 userId。
func (s *Services) webhookResolveUsername(userID string) string {
	if userID == "" {
		return userID
	}
	var user db.TableUser
	if err := s.DB.Where("id = ?", userID).First(&user).Error; err == nil && derefStr(user.Username) != "" {
		return derefStr(user.Username)
	}
	logx.Warn("Failed to resolve webhook username from KbUid=" + userID + ", falling back to raw userId")
	return userID
}

// webhookFindEntityByUsername 对齐 findWebhookEntityByUsername：
// username={userId} AND source=webhook（原版把 KbUid 当 username 查——保留该语义）。
func (s *Services) webhookFindEntityByUsername(userID string) (*db.TableUser, error) {
	if userID == "" {
		return nil, nil
	}
	var user db.TableUser
	if err := s.DB.Where("username = ? AND source = ?", userID, authSourceWebhook).
		First(&user).Error; err != nil {
		return nil, nil
	}
	return &user, nil
}
