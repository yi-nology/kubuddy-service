package service

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/license"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册 License 相关路由。
func init() {
	Register("LicenseController.listLicenses", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listLicenses(ctx, c, req)
	})
	Register("LicenseController.getLicenseById", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getLicenseById(ctx, c, req)
	})
	Register("LicenseController.importLicense", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().importLicense(ctx, c)
	})
	Register("LicenseController.deleteLicenseById", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteLicenseById(ctx, c, req)
	})
}

// licensePublicKeyBase64 是原 LicenseService 内置的授权公钥（X509 SubjectPublicKeyInfo）。
const licensePublicKeyBase64 = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAwjv2erw1mEIE6BoNHRHx/6enrqOnW58MYsMvdyhGgXEJOaQVJKVvipe51LaA6S/bZ7FkEP1z+oXw21pTGbXWsZO4HsTyQOss2y4HX7CxLC2VocPSP+SMB0zPP7c/6zF8c234V2O0iBMKHbxrRyOZ4NtdjhBFPYIjMW8XuM/LCH0l9PTCN9Ry3OWtpvF3N+Lr+gXvflYtbz50wqEgeaxCl1Zd73r7cMH1aWhUg8u2i42BBHhtuHGExIA8o8U7xfmWtPQgdBNpBFzy2Ao0mNzFbhcfPmf6pNpzzO5unEOGajx0L93gDjOCul8pMTcLue/KUbu1tBpb4XLPW7cTu7dNVwIDAQAB"

// licensePublicKey 解析后的授权公钥。
var licensePublicKey = func() *rsa.PublicKey {
	raw, err := base64.StdEncoding.DecodeString(licensePublicKeyBase64)
	if err != nil {
		return nil
	}
	spec, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return nil
	}
	pub, _ := spec.(*rsa.PublicKey)
	return pub
}()

// licenseMetadataOut 是 License 的 metadata。
type licenseMetadataOut struct {
	Name            string `json:"name,omitempty"`
	UID             string `json:"uid,omitempty"`
	ResourceVersion int64  `json:"resourceVersion,omitempty"`
	CreateTime      string `json:"createTime,omitempty"`
	UpdateTime      string `json:"updateTime,omitempty"`
}

// licenseSpecOut 是 KuboardLicenseSpec。
type licenseSpecOut struct {
	Content  string `json:"content,omitempty"`
	SignData string `json:"signData,omitempty"`
}

// licenseContentOut 是 KuboardLicenseContent。
type licenseContentOut struct {
	ProductID             string         `json:"productId,omitempty"`
	OrderID               string         `json:"orderId,omitempty"`
	OrderItemID           string         `json:"orderItemId,omitempty"`
	CompanyName           string         `json:"companyName,omitempty"`
	ProductName           string         `json:"productName,omitempty"`
	Issuer                string         `json:"issuer,omitempty"`
	Features              []string       `json:"features,omitempty"`
	CompanyID             string         `json:"companyId,omitempty"`
	ProductVersion        string         `json:"productVersion,omitempty"`
	CompanyIcpCode        string         `json:"companyIcpCode,omitempty"`
	KubuddyAccessEndpoint string         `json:"kuboardAccessEndpoint,omitempty"`
	ValidUntil            string         `json:"validUntil,omitempty"`
	IssueDate             string         `json:"issueDate,omitempty"`
	LicenseID             string         `json:"licenseId,omitempty"`
	Metadata              map[string]any `json:"metadata,omitempty"`
}

// licenseStatusOut 是 KuboardLicenseStatus。
type licenseStatusOut struct {
	Status  string             `json:"status,omitempty"`
	Content *licenseContentOut `json:"content,omitempty"`
}

// licenseOut 是 KuboardLicense。
type licenseOut struct {
	Metadata   licenseMetadataOut `json:"metadata"`
	Spec       licenseSpecOut     `json:"spec"`
	Status     licenseStatusOut   `json:"status"`
	Kind       string             `json:"kind"`
	ApiVersion string             `json:"apiVersion"`
}

// licensePageOut 是 KuboardPage<KuboardLicense>。
type licensePageOut struct {
	List     []*licenseOut `json:"list"`
	PageNum  int64         `json:"pageNum"`
	PageSize int64         `json:"pageSize"`
	Total    int64         `json:"total"`
}

// listLicenses 实现 GET /api/license.kuboard.cn/v4/license。
//
// 对应原 LicenseController.listLicenses → LicenseService.listLicenses。
//
// ⚠️ 原实现**没有**按 statuses 过滤（参数被接收但未使用），只按 valid_until 倒序。
func (s *Services) listLicenses(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*license.LicenseControllerListLicensesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// 原版：pageNum/pageSize 有 defaultValue（1 / 10），@Min(1)/@Max(100)。
	// 生成的模型无法区分「缺省」与「显式 0」⇒ 用原始 query 参数区分。
	pageNum, pageSize := 1, 10
	if c.Query("pageNum") != "" {
		pageNum = int(r.PageNum)
	}
	if c.Query("pageSize") != "" {
		pageSize = int(r.PageSize)
	}
	if pageNum < 1 {
		response.Fail(c, http.StatusBadRequest, "listLicenses.pageNum: must be greater than or equal to 1")
		return
	}
	if pageSize < 1 {
		response.Fail(c, http.StatusBadRequest, "listLicenses.pageSize: must be greater than or equal to 1")
		return
	}
	if pageSize > 100 {
		response.Fail(c, http.StatusBadRequest, "listLicenses.pageSize: must be less than or equal to 100")
		return
	}

	var total int64
	if err := s.DB.Model(&db.TableLicense{}).Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询授权失败: "+err.Error())
		return
	}
	var rows []db.TableLicense
	// 缺省仍按 valid_until DESC；带 sortBy/sortOrder 时走白名单（43 抓包口径）。
	if err := listSortOrder(s.DB, c.Query("sortBy"), c.Query("sortOrder"),
		"valid_until DESC", licenseListSortableColumns).
		Offset((pageNum - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询授权失败: "+err.Error())
		return
	}

	list := make([]*licenseOut, 0, len(rows))
	for i := range rows {
		list = append(list, s.licenseEntityToModel(&rows[i]))
	}
	response.OK(c, &licensePageOut{
		List:     list,
		PageNum:  int64(pageNum),
		PageSize: int64(pageSize),
		Total:    total,
	})
}

// getLicenseById 实现 GET /api/license.kuboard.cn/v4/license/{uid}。
//
// 对应原 LicenseController.getLicenseById。
func (s *Services) getLicenseById(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*license.LicenseControllerGetLicenseByIdReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	var row db.TableLicense
	if err := s.DB.Where("id = ?", r.UID).First(&row).Error; err != nil {
		response.Fail(c, http.StatusNotFound, "license.kuboard.cn/v4/KuboardLicense/"+r.UID+" is not found.")
		return
	}
	response.OK(c, s.licenseEntityToModel(&row))
}

// licenseEntityToModel 把授权记录转成输出结构。
//
// 对应原 LicenseService.entityToModel。
func (s *Services) licenseEntityToModel(row *db.TableLicense) *licenseOut {
	out := &licenseOut{
		Metadata: licenseMetadataOut{
			Name:            row.Name,
			UID:             row.ID,
			ResourceVersion: row.ResourceVer,
			CreateTime:      response.FormatTime(row.CreateTime),
			UpdateTime:      response.FormatTime(row.UpdateTime),
		},
		Spec: licenseSpecOut{
			Content:  row.Content,
			SignData: derefStr(row.SignData),
		},
		Kind:       "KuboardLicense",
		ApiVersion: "license.kuboard.cn/v4",
	}

	content := decodeLicenseContent(row.Content)
	out.Status.Content = content

	status := "invalid"
	if checkLicenseSignature(row.Content, derefStr(row.SignData)) {
		status = "valid"
	}
	if status == "valid" && content != nil {
		now := time.Now()
		validUntil := parseLicenseTime(content.ValidUntil)
		issueDate := parseLicenseTime(content.IssueDate)
		if (validUntil != nil && now.After(*validUntil)) || (issueDate != nil && now.Before(*issueDate)) {
			status = "expired"
		}
	}
	out.Status.Status = status
	return out
}

// decodeLicenseContent 解析授权内容（Base64 → JSON）。
func decodeLicenseContent(content string) *licenseContentOut {
	raw, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return nil
	}
	var out licenseContentOut
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return &out
}

// parseLicenseTime 解析授权内容里的时间（ISO-8601）。
func parseLicenseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z07:00", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	return nil
}

// checkLicenseSignature 校验授权签名（对应原 LicenseService.checkSignature）。
//
// 签名算法：SHA1withRSA；signData 是 Base64(hex(RSA 签名))。
func checkLicenseSignature(content, signData string) bool {
	if licensePublicKey == nil {
		return false
	}
	contentRaw, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return false
	}
	signRaw, err := base64.StdEncoding.DecodeString(signData)
	if err != nil {
		return false
	}
	sign, err := hex.DecodeString(string(signRaw))
	if err != nil {
		return false
	}
	h := sha1.Sum(contentRaw)
	return rsa.VerifyPKCS1v15(licensePublicKey, crypto.SHA1, h[:], sign) == nil
}

// importLicense 实现 POST /api/license.kuboard.cn/v4/license。
//
// 对应原 LicenseController.importLicense → LicenseService.importLicense。
func (s *Services) importLicense(ctx context.Context, c *app.RequestContext) {
	var body struct {
		Spec struct {
			Content  string `json:"content"`
			SignData string `json:"signData"`
		} `json:"spec"`
	}
	raw := c.Request.Body()
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}

	content := body.Spec.Content
	signData := body.Spec.SignData
	if content == "" || signData == "" {
		// 原版 NPE：LicenseService.checkSignature(content, signData) 里
		//   Base64.getDecoder().decode(content)  ← content 为 null
		// ⇒ JDK 内部 `Base64.Decoder.decode(String src)` 的 src.getBytes(UTF_8) 抛 NPE，
		// helpful-NPE 文案里的参数名就是 **src**（JDK 内部局部变量名，逐字稳定）。
		// ⇒ 上游 v4.3.7.1 活体实测：
		//   Cannot invoke "String.getBytes(java.nio.charset.Charset)" because "src" is null
		// （ISSUE-058 早前据 2026-11-23 的旧原版实测记成 "<parameter1>"，本轮按
		//   上游 v4.3.7.1 的真实调用链订正为 "src"）。
		response.Fail(c, http.StatusInternalServerError,
			`Cannot invoke "String.getBytes(java.nio.charset.Charset)" because "src" is null`)
		return
	}

	if !checkLicenseSignature(content, signData) {
		response.Fail(c, http.StatusBadRequest, "授权文件不能通过校验")
		return
	}

	decoded := decodeLicenseContent(content)
	name := ""
	var validUntil *time.Time
	if decoded != nil {
		name = decoded.ProductID + "-" + decoded.LicenseID
		validUntil = parseLicenseTime(decoded.ValidUntil)
	}

	now := time.Now()
	row := db.TableLicense{
		ID:         newShortUID(),
		Name:       name,
		Content:    content,
		SignData:   &signData,
		ValidUntil: validUntil,
		CreateTime: now,
		UpdateTime: now,
	}
	if err := s.DB.Create(&row).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError,
			"授权文件 "+name+" 已存在，不能重复导入同一个授权文件")
		return
	}
	var saved db.TableLicense
	if err := s.DB.Where("id = ?", row.ID).First(&saved).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取授权失败: "+err.Error())
		return
	}
	response.OK(c, s.licenseEntityToModel(&saved))
}

// deleteLicenseById 实现 DELETE /api/license.kuboard.cn/v4/license/{uid}。
//
// 对应原 LicenseController.deleteLicenseById（原实现不校验是否存在）。
func (s *Services) deleteLicenseById(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*license.LicenseControllerDeleteLicenseByIdReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if err := s.DB.Where("id = ?", r.UID).Delete(&db.TableLicense{}).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "删除授权失败: "+err.Error())
		return
	}
	// 原实现返回 KuboardResponse.success(null) ⇒ data 键不出现
	response.OK(c, nil)
}

// licenseCount 对应原 LicenseService.licenseCount()。
//
//	payload = {"licenseCountPerSite":{site:count},"clusters":[{"id","name"}]}
//	返回 base64(payload) + "::" + md5hex(payload + KbRequestId)
//
// ⚠️ 原实现的集群查询 limit 是**字符串拼接**："limit " + maxCount + "3"
//
//	（maxCount=0 ⇒ "limit 03" = 3 行、maxCount=1 ⇒ "limit 13" = 13 行）⇒ 等价 maxCount*10+3。
//
// ⚠️ 原实现 license 查询 qw.ge("valid_until", now) **无逻辑删除过滤**（kb_license 无 deleted 列）。
func (s *Services) licenseCount(requestID string) string {
	payload := s.licenseCountPayload()
	buf, _ := jsonMarshal(payload)
	sign := md5HexString(string(buf) + requestID)
	return base64Std(buf) + "::" + sign
}

// licenseCountPayload 组装 licenseCount 的 JSON 载荷。
//
// 键序对齐原 HashMap 实测序：licenseCountPerSite → clusters；
// licenseCountPerSite 是 TreeMap（按 key 升序）；ClusterNameVo 字段序 id,name。
func (s *Services) licenseCountPayload() *orderedmap.Map {
	counts, maxCount := s.licenseValidEndpointCounts()
	perSite := orderedmap.New()
	for _, k := range sortedStringKeys(counts) {
		perSite.Put(k, counts[k])
	}

	var rows []db.TableCluster
	limit := maxCount*10 + 3 // "limit " + maxCount + "3" 字符串拼接 quirk
	if err := s.DB.Select("id", "name").Order("name asc").Limit(limit).Find(&rows).Error; err != nil {
		rows = nil
	}
	clusters := make([]any, 0, len(rows))
	for _, row := range rows {
		clusters = append(clusters, newOrderedMap().
			Put("id", row.ID).
			Put("name", row.Name))
	}

	return newOrderedMap().
		Put("licenseCountPerSite", perSite).
		Put("clusters", clusters)
}

// licenseValidEndpointCounts 统计 valid 授权按 kuboardAccessEndpoint 的份数（TreeMap 语义 ⇒ 排序输出）。
//
// 对应原 licenseCount 的前半段：valid_until >= now 的行逐个 entityToModel，
// status == valid 才计数，key = content.kuboardAccessEndpoint。
// ⚠️ 原 TreeMap 对 null key 会 NPE（第二个 null endpoint 即炸）；Go 侧把缺失 endpoint
// 归一为空串 key（差分库无 license 行，此边角不可达）。
func (s *Services) licenseValidEndpointCounts() (map[string]int, int) {
	counts := map[string]int{}
	maxCount := 0
	var rows []db.TableLicense
	if err := s.DB.Where("valid_until >= ?", time.Now()).Find(&rows).Error; err != nil {
		return counts, maxCount
	}
	for i := range rows {
		lic := s.licenseEntityToModel(&rows[i])
		if lic.Status.Status != "valid" || lic.Status.Content == nil {
			continue
		}
		endpoint := lic.Status.Content.KubuddyAccessEndpoint
		counts[endpoint]++
		if counts[endpoint] > maxCount {
			maxCount = counts[endpoint]
		}
	}
	return counts, maxCount
}

// sortedStringKeys 返回 map 的升序 key（对齐 TreeMap 自然序）。
func sortedStringKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
