package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// importCluster 实现 POST /api/cluster.kuboard.cn/v4/cluster。
//
// 对应原 ClusterService.importCluster：生成短 uid → importOrUpdateCluster → 返回 uid。
// 原版 importCluster **不**调用 restartSync（与 updateCluster 不同）。
//
// 形态由原版逐条实测拟合：
//
//	body 解析失败（JSON 语法错/空体）          ⇒ 500 白标
//	spec 缺失或 null                          ⇒ 500 白标（原 AuditFilter 脱敏 NPE）
//	spec 映射失败（字段类型/枚举非法）          ⇒ 400 ProblemDetail "Failed to read request"
//	metadata:null（spec 可解析）或 spec 字段缺 ⇒ 400 KuboardResponse 信封 + Spring 校验 message
//	                                          （handleMethodArgumentNotValid 覆写渲染）
//	apiServerUrl/proxyUrl 不合法               ⇒ 400 KuboardResponse 对应文案
//	/version 探测 I/O 错误                    ⇒ 500 KuboardResponse "I/O error on GET request ..."
//	客户端构造失败（kubeconfig 解析等，请求未发出）⇒ 500 + 真实根因透传（kubuddy#10）
//	/version 响应为空                         ⇒ 502 "Cannot get K8S version"
//	成功                                       ⇒ 200 KuboardResponse<String> uid（12 位小写字母数字）
func (s *Services) importCluster(ctx context.Context, c *app.RequestContext) {
	white := func() {
		response.WhiteLabel(c, 500, "Internal Server Error",
			"/api/cluster.kuboard.cn/v4/cluster", false, false, response.ModeChunked)
	}

	obj, readable := readJSONObject(c)
	if !readable {
		white()
		return
	}
	spec, parseState := clusterSpecParse(obj)
	if parseState == specParseMissing {
		white()
		return
	}
	if parseState == specParseMalformed {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	var meta clusterMetadataBody
	metaNull := false
	if rawMeta, has := obj["metadata"]; has {
		if string(rawMeta) == "null" {
			metaNull = true
		} else if err := json.Unmarshal(rawMeta, &meta); err != nil {
			// metadata 不是对象 ⇒ Jackson 绑定失败（形态保持不动）
			problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
	}
	if metaNull || !specValid(spec) {
		// 原版 @Valid 一次收集全部违规（声明序 metadata → spec）⇒ 400 信封。
		// 注：spec 缺失/null 在 POST 侧已被上面的白标分支拦掉（AuditFilter NPE），
		// 走到这里 spec 一定是对象、只是 @NotNull 字段缺失。
		var errs []authValidField
		if metaNull {
			errs = append(errs, clusterMetadataNullField())
		}
		errs = append(errs, clusterSpecViolations(spec)...)
		authValidationFail(c, authGenericImportCluster, 0, errs)
		return
	}

	if msg, ok := requireHTTPScheme(spec.APIServerURL, "apiServerUrl"); !ok {
		response.Fail(c, http.StatusBadRequest, msg)
		return
	}
	if spec.ProxyURL != nil && strings.TrimSpace(*spec.ProxyURL) != "" {
		if msg, ok := requireHTTPScheme(spec.ProxyURL, "proxyUrl"); !ok {
			response.Fail(c, http.StatusBadRequest, msg)
			return
		}
	}

	version, err := s.clusterK8sVersion(spec, clusterDisplayName(meta))
	if err != nil {
		// 构造阶段失败（kubeconfig 解析等）⇒ 400 + 透传真实根因（原版 KuboardException.BAD_REQUEST）；
		// 请求阶段失败 ⇒ 500 + 原版 I/O 文案
		// （kubuddy#10：完整 kubeconfig 传入时根因曾被吞成不存在的 /version 探测失败）。
		status, msg := clusterVersionFailure(*spec.APIServerURL, err)
		response.Fail(c, status, msg)
		return
	}
	if version == "" {
		response.Fail(c, http.StatusBadGateway, "Cannot get K8S version")
		return
	}
	version = strings.ReplaceAll(version, "\n", "")

	// 原版：String uid = KbUid.generateShortUid(); cluster.getMetadata().setUid(uid);
	uid := authNextUid()
	if _, err := s.importOrUpdateCluster(uid, meta, spec, version); err != nil {
		white()
		return
	}
	response.OK(c, uid)
}

// listClusters 实现 GET /api/cluster.kuboard.cn/v4/cluster/。
//
// 对应原 ClusterController.listClusters：分页 + 按 uid/name/导入类型/导入状态/
// 健康状态过滤。
func (s *Services) listClusters(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerListClustersReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	pageNum, pageSize := int64(r.PageNum), int64(r.PageSize)
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}

	q := s.DB.Model(&db.TableCluster{})
	if r.UID != "" {
		q = q.Where("id = ?", r.UID)
	}
	if r.Name != "" {
		q = q.Where("name LIKE ?", "%"+r.Name+"%")
	}
	if r.ImportType != "" {
		q = q.Where("import_type = ?", r.ImportType)
	}
	if r.ImportStatus != "" {
		q = q.Where("import_status = ?", r.ImportStatus)
	}
	if r.HealthStatus != "" {
		q = q.Where("cache_health_status = ?", r.HealthStatus)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询集群数量失败")
		return
	}

	var rows []db.TableCluster
	// 原版：缺省 qw.orderByAsc("name")；带 sortBy/sortOrder 时按白名单（43 抓包口径）
	if err := listSortOrder(q, c.Query("sortBy"), c.Query("sortOrder"),
		"name ASC", clusterListSortableColumns).
		Offset(int((pageNum - 1) * pageSize)).Limit(int(pageSize)).
		Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询集群失败")
		return
	}

	// 原版 listClusters：逐行 populateKuboardCluster（**不带** synchronizeStatus）。
	// payload 用 orderedmap 对齐 Jackson NON_NULL（nil 字段不出现）。
	//
	// ⚠️ 上游逐行 populate **不吞异常** ⇒ 任一行的 cache_k8s_version 是坏数据
	// ⇒ 整个列表请求 500（实测 2026-12-02）。
	list := make([]any, 0, len(rows))
	for i := range rows {
		payload, err := s.kubuddyClusterPayload(&rows[i], nil, nil)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		list = append(list, payload)
	}

	response.OK(c, newOrderedMap().
		Put("list", list).
		Put("pageNum", pageNum).
		Put("pageSize", pageSize).
		Put("total", total))
}
