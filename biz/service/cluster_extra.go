package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// ClusterController 的其余路由（导入 / 列表之外的 6 条）。
//
// 对应原 cn.kuboard.cluster.ClusterController：
//
//	updateCluster        PUT    /api/cluster.kuboard.cn/v4/cluster/{uid}
//	getClusterByUid      GET    /api/cluster.kuboard.cn/v4/cluster/{uid}
//	deleteClusterById    DELETE /api/cluster.kuboard.cn/v4/cluster
//	pingApiServer        POST   /api/cluster.kuboard.cn/v4/cluster/{uid}/ping-apiserver
//	restartFullSync      POST   /api/cluster.kuboard.cn/v4/cluster/{uid}/restart-full-sync
//	listSyncTaskLogs     GET    /api/cluster.kuboard.cn/v4/cluster/{uid}/sync-task-logs
func init() {
	Register("ClusterController.updateCluster", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateCluster(ctx, c, req)
	})
	Register("ClusterController.getClusterByUid", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getClusterByUid(ctx, c, req)
	})
	Register("ClusterController.deleteClusterById", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().deleteClusterById(ctx, c, req)
	})
	Register("ClusterController.pingApiServer", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().pingApiServer(ctx, c, req)
	})
	Register("ClusterController.restartFullSync", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().restartFullSync(ctx, c, req)
	})
	Register("ClusterController.listSyncTaskLogs", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().listSyncTaskLogs(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 共用常量（对齐原版字面量）
// ---------------------------------------------------------------------------

// 原版 KuboardClusterImportTypeEnum 只有两个取值。
const (
	importTypeKubeconfig = "kubeconfig"
	importTypeToken      = "token"
)

// 原版 ClusterService.SYNC_DATA_DELETE_BATCH_SIZE。
const syncDataDeleteBatchSize = 1000

// defaultClusterTimeZone 对应原 spring.jackson.time-zone（${TZ:Asia/Shanghai}）。
const defaultClusterTimeZone = "Asia/Shanghai"

// clusterNotFoundMessage 复刻原 KbAssert.Exists 的 404 文案：
//
//	apiVersion + "/" + kind + "/" + name + " is not found."
func clusterNotFoundMessage(name string) string {
	return "cluster.kuboard.cn/v4/Cluster/" + name + " is not found."
}

// ---------------------------------------------------------------------------
// 请求体解析（KuboardCluster）
// ---------------------------------------------------------------------------

// clusterSpecBody 是请求体中 spec 段的结构（对应原 KuboardClusterSpec）。
//
// ⚠️ 指针字段是为了区分「字段缺失」与「字段显式为 null」——原版两者都算
// @NotNull 校验失败。
type clusterSpecBody struct {
	Description                 *string `json:"description"`
	ImportType                  *string `json:"importType"`
	ImportSecretInfo            *string `json:"importSecretInfo"`
	APIServerURL                *string `json:"apiServerUrl"`
	APIServerSkipVerifyHostname *bool   `json:"apiServerSkipVerifyHostname"`
	ProxyURL                    *string `json:"proxyUrl"`
	TimeZone                    *string `json:"timeZone"`
}

// clusterMetadataBody 是请求体中 metadata 段的结构（对应原 KuboardMetadata）。
type clusterMetadataBody struct {
	Cluster         *string `json:"cluster"`
	Name            *string `json:"name"`
	UID             *string `json:"uid"`
	ResourceVersion *int64  `json:"resourceVersion"`
}

// readJSONObject 读取请求体并解析为 JSON 对象。
//
// ok=false ⇒ 请求体不可读（原版 HttpMessageNotReadableException）。
// 注意：原版 Jackson 关闭了 FAIL_ON_UNKNOWN_PROPERTIES，未知字段被忽略。
func readJSONObject(c *app.RequestContext) (map[string]json.RawMessage, bool) {
	raw := c.Request.Body()
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, false
	}
	if obj == nil {
		return nil, false
	}
	return obj, true
}

// decodeSpec 从 JSON 对象里取出 spec 段。
//
// 三种结果：
//   - spec 段缺失或为 null ⇒ (nil, false)：调用方（pingApiServer）按原版
//     AuditFilter 脱敏 `((Map) reqObj.get("spec")).put(...)` 的 NPE 走白标 500
//   - spec 段存在但不是对象 / 枚举值非法 ⇒ (nil, false)：原版 Jackson 读失败
//   - spec 段是对象 ⇒ (&spec, true)
func decodeSpec(obj map[string]json.RawMessage) (*clusterSpecBody, bool) {
	rawSpec, ok := obj["spec"]
	if !ok || string(rawSpec) == "null" {
		return nil, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(rawSpec, &probe); err != nil {
		return nil, false
	}
	var spec clusterSpecBody
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		return nil, false
	}
	// importType 是枚举；非法取值会让原版 Jackson 直接失败（HttpMessageNotReadable）。
	if spec.ImportType != nil {
		switch *spec.ImportType {
		case importTypeKubeconfig, importTypeToken:
		default:
			return nil, false
		}
	}
	return &spec, true
}

// specValid 判断 spec 是否满足原版 @NotNull 约束。
//
// 原版 KuboardClusterSpec 上标记 @NotNull 的是：
//
//	importType / importSecretInfo / apiServerUrl
//
// （apiServerSkipVerifyHostname 是原始 boolean，天然非 null。）
func specValid(spec *clusterSpecBody) bool {
	if spec == nil {
		return false
	}
	return spec.ImportType != nil && spec.ImportSecretInfo != nil && spec.APIServerURL != nil
}

// clusterSpecViolations 按原版 KuboardClusterSpec 的 @NotNull 收集 spec 违规
// （声明序 importType → importSecretInfo → apiServerUrl；apiServerSkipVerifyHostname
// 是原始 boolean 天然非 null）。spec 为 nil（键缺失 ⇒ Java 侧默认实例）同样出这 3 条。
func clusterSpecViolations(spec *clusterSpecBody) []authValidField {
	if spec == nil {
		spec = &clusterSpecBody{}
	}
	var errs []authValidField
	add := func(cond bool, field, javaType string) {
		if cond {
			errs = append(errs, authValidField{
				obj: "kuboardCluster", field: field, kind: authValidNotNull,
				javaType: javaType, rejected: "null",
			})
		}
	}
	add(spec.ImportType == nil, "spec.importType",
		"cn.kuboard.cluster.model.KuboardClusterImportTypeEnum")
	add(spec.ImportSecretInfo == nil, "spec.importSecretInfo", "java.lang.String")
	add(spec.APIServerURL == nil, "spec.apiServerUrl", "java.lang.String")
	return errs
}

// clusterMetadataNullField 是 metadata 显式 null 时的 @NotNull 违规。
func clusterMetadataNullField() authValidField {
	return authValidField{
		obj: "kuboardCluster", field: "metadata", kind: authValidNotNull,
		javaType: "cn.kuboard.model.KuboardMetadata", rejected: "null",
	}
}

// clusterSpecNullField 是 spec 显式 null 时的 @NotNull 违规。
func clusterSpecNullField() authValidField {
	return authValidField{
		obj: "kuboardCluster", field: "spec", kind: authValidNotNull,
		javaType: "cn.kuboard.cluster.model.KuboardClusterSpec", rejected: "null",
	}
}

// requireHTTPScheme 复刻原 ClusterService.requireHttpScheme。
func requireHTTPScheme(url *string, field string) (string, bool) {
	if url == nil || strings.TrimSpace(*url) == "" {
		return field + " 不能为空", false
	}
	trimmed := strings.TrimSpace(*url)
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		return field + " 必须以 http:// 或 https:// 开头", false
	}
	return "", true
}

// specParse 结局常量（clusterSpecParse 的返回值）。
const (
	specParseOK        = ""     // 解析成功
	specParseMissing   = "miss" // spec 键缺失或为 null
	specParseMalformed = "bad"  // 映射失败（原版 Jackson ⇒ HttpMessageNotReadableException）
)

// clusterSpecParse 解析 spec 段并区分结局。
//
// 与 decodeSpec 的差别：本函数区分「spec 缺失/null」与「映射失败」，
// 并做原版枚举校验——KuboardClusterImportTypeEnum（kubeconfig/token）遇到
// 非法枚举值时 Jackson 读失败，与字段类型错误同属映射失败：
//
//	⇒ 400 ProblemDetail "Failed to read request"
//
// （实测：importType:"bad-enum" ⇒ 400 "Failed to read request"，早于 @NotNull 校验。）
func clusterSpecParse(obj map[string]json.RawMessage) (*clusterSpecBody, string) {
	rawSpec, ok := obj["spec"]
	if !ok || string(rawSpec) == "null" {
		return nil, specParseMissing
	}
	var spec clusterSpecBody
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		return nil, specParseMalformed
	}
	if spec.ImportType != nil && *spec.ImportType != "kubeconfig" && *spec.ImportType != "token" {
		return nil, specParseMalformed
	}
	return &spec, specParseOK
}

// clusterVersionIOError 复刻原版 RestClientException 的消息形态（实测）：
//
//	I/O error on GET request for "<apiServerUrl>/version": null
//
// 末段是 cause message，实测显示为 null。
func clusterVersionIOError(apiServerURL string) string {
	return fmt.Sprintf(`I/O error on GET request for "%s/version": null`, strings.TrimRight(apiServerURL, "/"))
}

// clusterDisplayName 从请求体的 metadata 取集群名（错误消息用）。
// 原版把真实 KuboardCluster 对象传进客户端工厂（日志打真实集群），复刻端此前
// 硬编码 "test" ⇒ 报错出现「解析集群 test 的 kubeconfig 失败」，用户对不上是哪个集群。
func clusterDisplayName(meta clusterMetadataBody) string {
	if meta.Name != nil {
		return strings.TrimSpace(*meta.Name)
	}
	return ""
}

// clientBuildError 标记「测试客户端构造失败」（kubeconfig/CA/客户端证书解析等）。
// 此时请求根本没发出去，渲染成 /version 的 I/O 错误会把排查方向带偏到
// 网络/TLS/证书（kubuddy#10 实测：importSecretInfo 传完整 kubeconfig 文本时
// BuildClient 的解析错误被吞、统一渲染成不存在的 /version 探测失败）。
type clientBuildError struct{ err error }

func (e *clientBuildError) Error() string { return e.err.Error() }
func (e *clientBuildError) Unwrap() error { return e.err }

// clusterVersionFailure 分流 /version 探测失败的渲染（状态码 + 消息）：
//
//   - 构造阶段失败（clientBuildError）⇒ **400** + 透传真实根因。
//     依据原版 ClientBuilderUtils.getSslContext：kubeconfig 形态下解析失败抛
//     KuboardException(BAD_REQUEST, 真实消息) ⇒ HTTP 400（不是 500）。
//     此时请求根本没发出去，不是 I/O 错误。
//   - 请求阶段失败 ⇒ **500** + 保持原版 RestClientException 文案（复刻口径不动）。
func clusterVersionFailure(apiServerURL string, err error) (int, string) {
	if buildErr, ok := errors.AsType[*clientBuildError](err); ok {
		return http.StatusBadRequest, buildErr.err.Error()
	}
	return http.StatusInternalServerError, clusterVersionIOError(apiServerURL)
}

// ---------------------------------------------------------------------------
// updateCluster
// ---------------------------------------------------------------------------

// updateCluster 实现 PUT /api/cluster.kuboard.cn/v4/cluster/{uid}。
//
// 原版语义（逐条对齐）：
//  1. 请求体读不出来 ⇒ Spring 报 HttpMessageNotReadableException ⇒ 400 ProblemDetail
//     "Failed to read request"。
//  2. 请求体读得出来但 spec 不满足 @NotNull ⇒ MethodArgumentNotValidException
//     ⇒ 400 KuboardResponse 信封 + Spring 校验 message（handleMethodArgumentNotValid
//     覆写渲染；ProblemDetail 形态不对）。
//  3. 路径 uid 与 body.metadata.uid 不一致 ⇒ 400 KuboardResponse "输入参数 uid 不匹配"。
//  4. 之后才是真正的导入/更新 + 重启同步。
func (s *Services) updateCluster(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerUpdateClusterReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	obj, readable := readJSONObject(c)
	if !readable {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	spec, parseState := clusterSpecParse(obj)
	// 实测（PUT 侧）：
	//   spec 映射失败（字段类型/枚举非法）      ⇒ 400 "Failed to read request"（Jackson 层，不动）
	//   spec 缺失/null 或 @NotNull 字段缺失    ⇒ 400 KuboardResponse 信封 + Spring 校验 message
	if parseState == specParseMalformed {
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}
	if parseState == specParseMissing || !specValid(spec) {
		// 原版 @Valid 一次收集（声明序 metadata → spec）：
		//   spec 键缺失 ⇒ Java 默认实例 ⇒ 级联 importType/importSecretInfo/apiServerUrl 3 条；
		//   spec 显式 null ⇒ spec @NotNull 1 条；metadata 同时为 null 则并列在前。
		var errs []authValidField
		if rawMeta, has := obj["metadata"]; has && string(rawMeta) == "null" {
			errs = append(errs, clusterMetadataNullField())
		}
		if rawSpec, has := obj["spec"]; has && string(rawSpec) == "null" {
			errs = append(errs, clusterSpecNullField())
		} else {
			errs = append(errs, clusterSpecViolations(spec)...)
		}
		authValidationFail(c, authGenericUpdateCluster, 1, errs)
		return
	}

	// KbAssert.Equal(uid, cluster.getMetadata().getUid(), BAD_REQUEST, "输入参数 uid 不匹配")
	bodyUID := ""
	meta := clusterMetadataBody{}
	if rawMeta, has := obj["metadata"]; has {
		_ = json.Unmarshal(rawMeta, &meta)
	}
	if meta.UID != nil {
		bodyUID = *meta.UID
	}
	if bodyUID != r.UID {
		response.Fail(c, http.StatusBadRequest, "输入参数 uid 不匹配")
		return
	}

	// importOrUpdateCluster：先校验 URL，再连 apiserver 取版本。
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
		// 原版 importOrUpdateCluster 内 testRestClientForCluster(...).get("/version") 的
		// RestClientException 冒泡 ⇒ 500 KuboardResponse，消息形态实测为：
		//   I/O error on GET request for "<apiServerUrl>/version": null
		// （仅请求阶段失败；构造阶段失败 ⇒ 400 + 真实根因，见 clusterVersionFailure / kubuddy#10）
		status, msg := clusterVersionFailure(*spec.APIServerURL, err)
		response.Fail(c, status, msg)
		return
	}
	if version == "" {
		// 原版 versionStr == null ⇒ 502 "Cannot get K8S version"
		response.Fail(c, http.StatusBadGateway, "Cannot get K8S version")
		return
	}
	version = strings.ReplaceAll(version, "\n", "")

	uid, err := s.importOrUpdateCluster(r.UID, meta, spec, version)
	if err != nil {
		response.Fail(c, http.StatusConflict, err.Error())
		return
	}

	// 原版：importOrUpdateCluster 之后紧跟 restartSync(uid)
	s.restartSync(uid)

	response.OK(c, uid)
}

// clusterK8sVersion 连 apiserver 取 /version（对应 testRestClientForCluster）。
// 构造阶段的失败包成 clientBuildError，供调用方区分「请求没发出」与「请求失败」。
func (s *Services) clusterK8sVersion(spec *clusterSpecBody, name string) (string, error) {
	cli, err := s.buildTestClient(spec, name)
	if err != nil {
		return "", &clientBuildError{err: err}
	}
	body, err := cli.get("/version")
	if err != nil {
		return "", err
	}
	return body, nil
}

// importOrUpdateCluster 落库集群登记信息 + 初始化同步任务。
//
// 对应原 ClusterService.importOrUpdateCluster（MyBatis-Plus insertOrUpdate）。
func (s *Services) importOrUpdateCluster(uid string, meta clusterMetadataBody, spec *clusterSpecBody, version string) (string, error) {
	now := time.Now()
	name := uid
	if meta.Name != nil && *meta.Name != "" {
		name = *meta.Name
	}
	skipVerify := spec.APIServerSkipVerifyHostname != nil && *spec.APIServerSkipVerifyHostname

	var existing db.TableCluster
	found := s.DB.Where("id = ?", uid).First(&existing).Error == nil
	if found {
		upd := map[string]any{
			"name":                            name,
			"description":                     spec.Description,
			"import_type":                     *spec.ImportType,
			"import_secret_info":              *spec.ImportSecretInfo,
			"import_status":                   "importing",
			"cache_health_status":             "unknown",
			"api_server_url":                  *spec.APIServerURL,
			"proxy_url":                       spec.ProxyURL,
			"api_server_skip_verify_hostname": skipVerify,
			"cache_k8s_version":               version,
			"time_zone":                       spec.TimeZone,
			"update_time":                     now,
		}
		if meta.ResourceVersion != nil {
			upd["resource_version"] = *meta.ResourceVersion
		}
		if err := s.DB.Model(&db.TableCluster{}).Where("id = ?", uid).Updates(upd).Error; err != nil {
			return "", err
		}
	} else {
		row := db.TableCluster{
			ID:                          uid,
			Name:                        name,
			Description:                 spec.Description,
			ImportType:                  *spec.ImportType,
			ImportSecretInfo:            *spec.ImportSecretInfo,
			ImportStatus:                new("importing"),
			APIServerURL:                *spec.APIServerURL,
			ProxyURL:                    spec.ProxyURL,
			TimeZone:                    spec.TimeZone,
			CacheK8sVersion:             new(version),
			CacheHealthStatus:           new("unknown"),
			APIServerSkipVerifyHostname: skipVerify,
			CreateTime:                  now,
			UpdateTime:                  now,
		}
		if meta.ResourceVersion != nil {
			row.ResourceVer = *meta.ResourceVersion
		}
		if err := s.DB.Create(&row).Error; err != nil {
			return "", err
		}
	}

	// 集群配置已落库：先本地驱逐该集群的缓存客户端（改配置会生成新指纹，
	// 旧指纹条目不会自动消失），再（Redis 模式下）广播给其它实例。
	// 对齐原版 ClusterService 两处 clusterClientEvictPublisher.publish(uid)。
	s.evictClusterClient(uid)

	// 同步任务：id = uid（apiSyncTaskManger）
	var task db.TableClusterSyncTask
	taskFound := s.DB.Where("id = ?", uid).First(&task).Error == nil
	if taskFound {
		_ = s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", uid).Updates(map[string]any{
			"k8s_api_group":     "apiSyncTaskManger",
			"k8s_api_version":   "apiSyncTaskManger",
			"k8s_kind":          "ApiSyncTaskManger",
			"k8s_resource_name": "",
			"object_count":      0,
			"full_sync_status":  "created",
		}).Error
	} else {
		_ = s.DB.Create(&db.TableClusterSyncTask{
			ID:              uid,
			ClusterID:       uid,
			K8sAPIGroup:     "apiSyncTaskManger",
			K8sAPIVersion:   "apiSyncTaskManger",
			K8sKind:         "ApiSyncTaskManger",
			K8sResourceName: "",
			ObjectCount:     0,
			FullSyncStatus:  "created",
			CreateTime:      now,
		}).Error
	}
	return uid, nil
}

// ---------------------------------------------------------------------------
// getClusterByUid
// ---------------------------------------------------------------------------

// getClusterByUid 实现 GET /api/cluster.kuboard.cn/v4/cluster/{uid}。
//
// 对应原 ClusterService.getClusterByUid：查集群 + 附带同步任务列表。
func (s *Services) getClusterByUid(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerGetClusterByUidReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// 业务核在 rpc_query.go（REST 与 RPC 面共用同一实现，避免两份逻辑漂移）。
	item, err := s.GetClusterCore(r.UID)
	if err != nil {
		if errors.Is(err, ErrClusterNotFound) {
			response.Fail(c, http.StatusNotFound, clusterNotFoundMessage(r.UID))
			return
		}
		// 上游 populateKuboardCluster 不吞异常 ⇒ KuboardException(500, Jackson 文案)。
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	response.OK(c, item.Payload)
}

// ---------------------------------------------------------------------------
// deleteClusterById
// ---------------------------------------------------------------------------

// deleteClusterById 实现 DELETE /api/cluster.kuboard.cn/v4/cluster。
//
// 原版顺序（重要）：
//  1. 删同步日志 → 删同步任务 → 删缓存数据 → 删集群作用域的角色绑定
//  2. 再查集群并 evict 缓存 —— **集群不存在时原版有 null 守卫**
//     （ClusterService.java:500-503：
//     `if (clusterEntity != null) { this.clusterNameCache.evictClusterName2IdCache(clusterEntity.getName()); }`）
//     ⇒ 集群不存在 ⇒ 跳过驱逐 ⇒ **不抛异常**
//  3. 最后 deleteById 返回删除行数（集群不存在 ⇒ 影响 0 行 ⇒ 200 + data=0）。
//
// ⚠️ 2026-12-02 订正：此前复刻按「原版此处 clusterEntity.getName() ⇒ NPE ⇒ 500」
// 实现（那是 v4.3.7.1 之前旧版原版的行为）。上游 v4.3.7.1 的 deleteClusterById
// （cn/kuboard/cluster/ClusterService.java:482-506）**有 null 守卫** ⇒
// 集群不存在时返回 200，信封 data=0（实测原版 DELETE ?uid=nonexistent-uid → 200 / data=0）。
func (s *Services) deleteClusterById(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerDeleteClusterByIdReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	uid := r.UID

	// ISSUE-079：原版 deleteClusterById 带 @Transactional ⇒ 第 5 步抛 NPE 时
	// 前四步的写全部回滚。复刻此前没有事务边界 ⇒ 半截副作用留在库里
	// （实测：uid 为空串时，软删命中的正是 kuboard 作用域的角色绑定
	// scope_cluster 为空串 ⇒ admin 丢失 kuboard 作用域权限 ⇒ 全站 403）。
	// 这里把整个方法体放进一个事务：任何一步出错 ⇒ 回滚 ⇒ 再渲染错误响应
	// （顺序与原版一致：先回滚，后由全局异常处理器出 500）。
	var affected int64
	err := s.txRun(func(tx *gorm.DB) error {
		// 1) 同步日志：cluster_sync_task_id ∈ (该集群的同步任务)
		var taskIDs []string
		if err := tx.Model(&db.TableClusterSyncTask{}).Where("cluster_id = ?", uid).
			Pluck("id", &taskIDs).Error; err != nil {
			return err
		}
		if len(taskIDs) > 0 {
			if err := tx.Where("cluster_sync_task_id IN ?", taskIDs).
				Delete(&db.TableClusterSyncTaskLog{}).Error; err != nil {
				return err
			}
		}
		// 2) 同步任务
		if err := tx.Where("cluster_id = ?", uid).Delete(&db.TableClusterSyncTask{}).Error; err != nil {
			return err
		}
		// 3) 缓存数据（分批）
		if err := deleteSyncDataByClusterTx(tx, uid); err != nil {
			return err
		}
		// 4) 集群作用域的角色绑定
		//    原版 groupRoleMapper.delete(wrapper) ⇒ MyBatis-Plus 物理 DELETE
		//    （GroupRoleEntity 无 @TableLogic）⇒ 这里必须 Unscoped，
		//    否则软删行仍占 (kb_group_id, kb_role_id, scope_cluster, scope_namespace)
		//    唯一键 ⇒ 同作用域重建绑定失败（原版可重建）。
		if err := tx.Unscoped().Where("scope_cluster = ?", uid).
			Delete(&db.TableGroupRole{}).Error; err != nil {
			return err
		}

		// 5) 查集群（原版 ClusterService.java:500-503）：
		//    · 存在 ⇒ evictClusterName2IdCache(clusterEntity.getName())
		//      （复刻端没有集群名字缓存 ⇒ 无对应驱逐动作）；
		//    · **不存在 ⇒ 跳过**（原版的 null 守卫）⇒ 不报错，继续走物理删除。
		var row db.TableCluster
		// 查不到不是错误：原版有 null 守卫（ClusterService.java:501）。
		_ = tx.Where("id = ?", uid).First(&row).Error

		// 物理删除（对齐原版 clusterMapper.deleteById，MyBatis-Plus 无 @TableLogic）：
		// TableCluster.Deleted 带 gorm softDelete，普通 Delete 会被 GORM 改写成
		// UPDATE deleted=1；而 kb_cluster.name 上有唯一键 ⇒ 已删行仍占名字 ⇒
		// 同名再导入直接撞唯一键 500（原版同名再导入 200 新 uid）。Unscoped 跳过软删改写。
		res := tx.Unscoped().Where("id = ?", uid).Delete(&db.TableCluster{})
		if res.Error != nil {
			return res.Error
		}
		affected = res.RowsAffected
		return nil
	})
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// 集群已删：本地驱逐 + 广播（对齐原版 delete 路径的 publish(uid)）。
	s.evictClusterClient(uid)
	response.OK(c, int(affected))
}

// deleteSyncDataByClusterTx 分批删除某集群的缓存数据（可指定事务）。
func deleteSyncDataByClusterTx(tx *gorm.DB, clusterID string) error {
	for range 100000 {
		var ids []string
		if err := tx.Model(&db.TableClusterSyncData{}).
			Where("cluster_id = ?", clusterID).Limit(syncDataDeleteBatchSize).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := tx.Where("id IN ?", ids).Delete(&db.TableClusterSyncData{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// pingApiServer 实现 POST /api/cluster.kuboard.cn/v4/cluster/{uid}/ping-apiserver。
//
// ⚠️ 原版在进入 Controller **之前**的 AuditFilter 里会对 create 动词的
// cluster/ping-apiserver 请求做「spec.importSecretInfo 脱敏」，它直接
// `((Map) reqObj.get("spec")).put(...)`：
//
//   - 请求体不是 JSON 对象 ⇒ 过滤器解析失败 ⇒ 500 白标
//   - 请求体是 JSON 对象但 spec 不是对象 ⇒ spec 为 null ⇒ NPE ⇒ 500 白标
//
// 这两种情况都发生在 Controller 之前，因此**不是** 400。
func (s *Services) pingApiServer(ctx context.Context, c *app.RequestContext, req any) {
	pingReq, ok := req.(*cluster.ClusterControllerPingApiServerReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	obj, readable := readJSONObject(c)
	if !readable {
		// AuditFilter 解析请求体失败 ⇒ 白标 500
		auditFilterCrash(c)
		return
	}
	spec, specOK := decodeSpec(obj)
	if !specOK {
		// spec 不是对象 ⇒ AuditFilter NPE ⇒ 白标 500
		auditFilterCrash(c)
		return
	}
	if !specValid(spec) {
		// decodeSpec 已把 spec 缺失/null 分流到 AuditFilter NPE（白标 500），
		// 走到这里只剩「spec 是对象但 @NotNull 字段缺失」⇒ 400 信封
		authValidationFail(c, authGenericPingApiServer, 1, clusterSpecViolations(spec))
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

	// 错误消息里的集群标识用路径参数的 uid（ping 请求体里没有集群名）。
	cli, err := s.buildTestClient(spec, pingReq.UID)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}

	body, err := cli.postJSON("/apis/authorization.k8s.io/v1/selfsubjectrulesreviews",
		`{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectRulesReview","spec":{"namespace":"kube-system"}}`)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}

	var payload any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	response.OK(c, payload)
}

// auditFilterCrash 复刻原版 AuditFilter 抛 NPE 时的白标 500。
func auditFilterCrash(c *app.RequestContext) {
	response.WhiteLabel(c, http.StatusInternalServerError, "Internal Server Error",
		string(c.Request.URI().Path()), false, false, response.ModeChunked)
}

// ---------------------------------------------------------------------------
// restartFullSync
// ---------------------------------------------------------------------------

// restartFullSync 实现 POST /api/cluster.kuboard.cn/v4/cluster/{uid}/restart-full-sync。
//
// 对应原 ClusterController.restartFullSync（ClusterController.java:186-204）：按 **query
// 参数** scope 分派三条路径（两侧实测：scope / taskIds 是 query 参数，不是请求体字段）：
//
//	scope 缺省或空白 ⇒ retryFailed（默认）：只删除并重建**需要重试**的资源任务行，
//	                  全程不触碰 cluster 实体 ⇒ 集群不存在时也是 200 + nothingToDo；
//	scope=selected  ⇒ 必须给 taskIds，只重建显式指定的资源行（未知 id / API 发现伪
//	                  任务进 skippedReasons）；
//	scope=all       ⇒ 旧语义：删掉全部资源任务行并把集群置回「导入中」。
//
// scope 的规范化在 KuboardClusterRestartScopeEnum.parse 里：trim + 去掉 "-"/"_" +
// 小写后逐项比对（retry-failed / RETRY_FAILED / all 都认）；空白串走默认值，**非法值
// 的报错文案里带客户端原值**（不 trim）。
func (s *Services) restartFullSync(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerRestartFullSyncReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	// 原版 @Size(min = 3) ⇒ jakarta 校验异常 ⇒ 400 KuboardResponse
	if len(r.UID) < 3 {
		response.Fail(c, http.StatusBadRequest, "restartFullSync.uid: size must be between 3 and 2147483647")
		return
	}

	scopeRaw := clusterRestartScopeQuery(c, r)
	scope := clusterRestartScopeParse(scopeRaw)
	if scope == "" {
		response.Fail(c, http.StatusBadRequest,
			"不支持的 scope："+scopeRaw+"（可选 retryFailed / selected / all）")
		return
	}
	switch scope {
	case "all":
		s.clusterRestartAll(c, r.UID)
	case "selected":
		if clusterRestartAllBlank(clusterRestartTaskIDQuery(c, r)) {
			response.Fail(c, http.StatusBadRequest, "scope=selected 时必须提供 taskIds")
			return
		}
		s.clusterRestartSelected(c, r.UID, clusterRestartTaskIDQuery(c, r))
	default:
		s.clusterRestartFailed(c, r.UID)
	}
}

// ---------------------------------------------------------------------------
// restart-full-sync：scope 分派与三条路径
//
// 上游真相源：ClusterService.restartFailed / restartSelected / restartAll，
// task/SyncTaskRetrySelector.resolve，task/ClusterSyncTaskFactory.rebuild。
// ---------------------------------------------------------------------------

// clusterRestartNPEImportStatus / clusterRestartNPEFullSyncStatus 是上游 scope=all
// 在集群行或 apiSyncTaskManger 任务行缺失时抛出的 helpful-NPE 文案（JDK 逐字）。
const (
	clusterRestartNPEImportStatus   = "Cannot invoke \"cn.kuboard.cluster.entity.ClusterEntity.setImportStatus(cn.kuboard.cluster.model.KuboardClusterImportStatusEnum)\" because \"cluster\" is null"
	clusterRestartNPEFullSyncStatus = "Cannot invoke \"cn.kuboard.cluster.entity.ClusterSyncTaskEntity.setFullSyncStatus(cn.kuboard.cluster.model.KuboardClusterSyncTaskStatusEnum)\" because \"task\" is null"
)

// clusterRestartResult 是上游 KuboardClusterRestartResult 的输出投影。
//
// 初值取上游字段默认值（requestedCount=0、空列表、空 Map、nothingToDo=false）：
// Jackson 里这三个集合是**非 null** 的 ArrayList / LinkedHashMap ⇒ 空集合渲染成
// [] / {} 而不是 null，Go 侧必须显式初始化。
type clusterRestartResult struct {
	scope            string
	requestedCount   int
	retriedResources []string
	skippedResources []string
	retriedCount     int
	skippedCount     int
	skippedReasons   map[string]string
	nothingToDo      bool
}

func newClusterRestartResult(scope string) *clusterRestartResult {
	return &clusterRestartResult{
		scope:            scope,
		retriedResources: []string{},
		skippedResources: []string{},
		skippedReasons:   map[string]string{},
	}
}

// write 按上游字段**声明序**落响应，保证键序与 Jackson 逐字一致：
// scope, requestedCount, retriedResources, skippedResources, retriedCount,
// skippedCount, skippedReasons, nothingToDo。
func (r *clusterRestartResult) write(c *app.RequestContext) {
	response.OK(c, orderedmap.New().
		Put("scope", r.scope).
		Put("requestedCount", r.requestedCount).
		Put("retriedResources", r.retriedResources).
		Put("skippedResources", r.skippedResources).
		Put("retriedCount", r.retriedCount).
		Put("skippedCount", r.skippedCount).
		Put("skippedReasons", r.skippedReasons).
		Put("nothingToDo", r.nothingToDo))
}

// clusterRestartScopeQuery 取 scope；上游是 @RequestParam(value="scope",
// defaultValue="retryFailed") ⇒ 只认 query，不读请求体。
func clusterRestartScopeQuery(c *app.RequestContext, r *cluster.ClusterControllerRestartFullSyncReq) string {
	if v, ok := clusterRestartQueryValue(c, "scope"); ok {
		return v
	}
	return r.Scope
}

// clusterRestartTaskIDQuery 取 taskIds。
//
// 两种传法都要认（上游实测同效）：重复传参 ?taskIds=a&taskIds=b、逗号分隔 ?taskIds=a,b。
// Spring 对 List<String> 的单值按逗号拆，所以这里先按逗号拆再交给 normalize。
func clusterRestartTaskIDQuery(c *app.RequestContext, r *cluster.ClusterControllerRestartFullSyncReq) []string {
	if args := c.QueryArgs(); args != nil {
		if multi := args.PeekAll("taskIds"); len(multi) > 0 {
			vals := make([]string, 0, len(multi))
			for _, v := range multi {
				vals = append(vals, string(v))
			}
			return clusterRestartSplitTaskIDs(vals)
		}
	}
	if len(r.TaskIds) > 0 {
		return clusterRestartSplitTaskIDs(r.TaskIds)
	}
	return nil
}

// clusterRestartQueryValue 取 query 参数原文，并区分「没传」与「传了空串」。
func clusterRestartQueryValue(c *app.RequestContext, key string) (string, bool) {
	args := c.QueryArgs()
	if args == nil {
		return "", false
	}
	return args.PeekExists(key)
}

// clusterRestartSplitTaskIDs 复刻 Spring 对 List<String> 单值参数的逗号拆。
func clusterRestartSplitTaskIDs(vals []string) []string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		out = append(out, strings.Split(v, ",")...)
	}
	return out
}

// clusterRestartAllBlank 对齐上游 `taskIds.stream().allMatch(id -> id == null || id.isBlank())`
// （空集合的 allMatch 为 true ⇒ 与「没传」同路：400）。
func clusterRestartAllBlank(ids []string) bool {
	for _, v := range ids {
		if strings.TrimSpace(v) != "" {
			return false
		}
	}
	return true
}

// clusterRestartScopeParse 对齐上游 KuboardClusterRestartScopeEnum.parse：空白 ⇒
// 默认 retryFailed；否则 trim + 去 "-"/"_" + 小写后比对；非法返回空串（由调用方报 400）。
func clusterRestartScopeParse(v string) string {
	if strings.TrimSpace(v) == "" {
		return "retryFailed"
	}
	normalized := strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(strings.TrimSpace(v)))
	switch normalized {
	case "retryfailed":
		return "retryFailed"
	case "selected":
		return "selected"
	case "all":
		return "all"
	}
	return ""
}

// clusterRestartNormalizeTaskIDs 对齐上游 normalizeTaskIds：trim、丢掉空值、
// 按首次出现去重（保留客户端给的顺序）。
func clusterRestartNormalizeTaskIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		t := strings.TrimSpace(id)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

// clusterRestartFailed 对齐上游 ClusterService.restartFailed（scope=retryFailed）。
//
// 只读同步任务表、不碰 cluster 实体 ⇒ 集群不存在时自然得到 200 + nothingToDo。
func (s *Services) clusterRestartFailed(c *app.RequestContext, uid string) {
	now := time.Now()
	result := newClusterRestartResult("retryFailed")
	tasks, err := s.listResourceSyncTasks(uid)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询同步任务失败")
		return
	}
	notFinished := s.clusterSyncNotFinishedMinutes()
	targets := make([]db.TableClusterSyncTask, 0, len(tasks))
	for i := range tasks {
		if syncTaskPendingRetry(&tasks[i], notFinished, s.Conf.ClusterSyncFsyncRestartOnNoProgressInMinutes(), now) {
			targets = append(targets, tasks[i])
		} else {
			result.skippedResources = append(result.skippedResources, tasks[i].K8sResourceName)
		}
	}
	result.skippedCount = len(result.skippedResources)
	if len(targets) == 0 {
		result.nothingToDo = true
		result.write(c)
		return
	}
	if err := s.rebuildSyncTasks(uid, targets, now, result); err != nil {
		response.Fail(c, http.StatusInternalServerError, "重启同步失败")
		return
	}
	result.write(c)
}

// clusterRestartSelected 对齐上游 ClusterService.restartSelected（scope=selected）。
//
// 未命中的 taskId 记 notFound；命中但是 API 发现伪任务记 apiDiscovery（skippedResources
// 里放资源名，资源名为空时回落到 taskId）。
func (s *Services) clusterRestartSelected(c *app.RequestContext, uid string, raw []string) {
	now := time.Now()
	requested := clusterRestartNormalizeTaskIDs(raw)
	if len(requested) > 500 {
		response.Fail(c, http.StatusBadRequest,
			"一次最多按资源重启 500 个任务（收到 "+strconv.Itoa(len(requested))+" 个 taskId）")
		return
	}
	result := newClusterRestartResult("selected")
	result.requestedCount = len(requested)
	if len(requested) == 0 {
		result.nothingToDo = true
		result.write(c)
		return
	}

	all, err := s.listClusterSyncTasks(uid)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询同步任务失败")
		return
	}
	byID := make(map[string]db.TableClusterSyncTask, len(all))
	for i := range all {
		byID[all[i].ID] = all[i]
	}
	targets := make([]db.TableClusterSyncTask, 0, len(requested))
	for _, id := range requested {
		task, ok := byID[id]
		switch {
		case !ok:
			result.skippedReasons[id] = "notFound"
			result.skippedResources = append(result.skippedResources, id)
		case syncIsAPIDiscoveryTask(&task):
			result.skippedReasons[id] = "apiDiscovery"
			name := task.K8sResourceName
			if strings.TrimSpace(name) == "" {
				name = id
			}
			result.skippedResources = append(result.skippedResources, name)
		default:
			targets = append(targets, task)
		}
	}
	result.skippedCount = len(result.skippedResources)
	if len(targets) == 0 {
		result.nothingToDo = true
		result.write(c)
		return
	}
	if err := s.rebuildSyncTasks(uid, targets, now, result); err != nil {
		response.Fail(c, http.StatusInternalServerError, "重启同步失败")
		return
	}
	result.write(c)
}

// clusterRestartAll 对齐上游 ClusterService.restartAll（scope=all，旧语义）。
//
// 顺序与上游一致：**先**取资源名列表（响应的 retriedResources），再删任务行，
// 之后才碰 cluster 实体（缺失 ⇒ 上游 NPE ⇒ 500，文案逐字复刻）与
// apiSyncTaskManger 伪任务（同样 NPE ⇒ 500）。
//
// 上游在删行前后还有三类内存态副作用（cancelWatchesForCluster /
// fullSyncRunRegistry.cancelCluster / degradeRecovery.releaseByCluster +
// syncRowCountService.evict）：
//   - #96：本仓已有 fullSyncRuns 登记簿与在跑增量循环 ⇒ 取消集群在途全量轮次
//     （cancelCluster）与增量循环，并推进集群同步代次（在途全量同步据此中止）；
//   - 降级标记随任务行一起被删除 ⇒ 无需单独清理。
func (s *Services) clusterRestartAll(c *app.RequestContext, uid string) {
	resources := []string{}
	if tasks, err := s.listResourceSyncTasks(uid); err == nil {
		for i := range tasks {
			resources = append(resources, tasks[i].K8sResourceName)
		}
	}

	// 0) 取消在途全量轮次 / 增量循环（#96），避免旧轮次重建刚删掉的任务行，
	// 或在响应返回后把 import_status 提前写回 success。
	s.cancelClusterSync(uid)

	// 1) 删除该集群下非 apiSyncTaskManger 的同步任务
	_ = s.DB.Where("cluster_id = ? AND k8s_api_version <> ?", uid, "apiSyncTaskManger").
		Delete(&db.TableClusterSyncTask{}).Error

	// 2) 原版 cluster.setImportStatus(...) —— 集群不存在 ⇒ NPE ⇒ 500
	var row db.TableCluster
	if err := s.DB.Where("id = ?", uid).First(&row).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, clusterRestartNPEImportStatus)
		return
	}
	_ = s.DB.Model(&db.TableCluster{}).Where("id = ?", uid).
		Update("import_status", "importing").Error

	// 3) 重置 apiSyncTaskManger 任务（原版 selectById(uid) ⇒ 找不到时 NPE）
	var task db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", uid).First(&task).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, clusterRestartNPEFullSyncStatus)
		return
	}
	s.resetFullSyncTask(uid)

	result := newClusterRestartResult("all")
	result.retriedResources = resources
	result.retriedCount = len(resources)
	result.write(c)
}

// listClusterSyncTasks 对齐上游 listClusterTasks：该集群的**全部**任务行
// （含 apiSyncTaskManger 伪任务）。上游 selectList 无 ORDER BY ⇒ 这里也不排序。
func (s *Services) listClusterSyncTasks(uid string) ([]db.TableClusterSyncTask, error) {
	var rows []db.TableClusterSyncTask
	if err := s.DB.Where("cluster_id = ?", uid).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// listResourceSyncTasks 对齐上游 listResourceTasks：在全部任务行上滤掉 API 发现伪任务。
func (s *Services) listResourceSyncTasks(uid string) ([]db.TableClusterSyncTask, error) {
	rows, err := s.listClusterSyncTasks(uid)
	if err != nil {
		return nil, err
	}
	out := make([]db.TableClusterSyncTask, 0, len(rows))
	for i := range rows {
		if !syncIsAPIDiscoveryTask(&rows[i]) {
			out = append(out, rows[i])
		}
	}
	return out, nil
}

// rebuildSyncTasks 对齐上游 rebuildTasks：按 cluster+id 删掉目标行，再按
// ClusterSyncTaskFactory.rebuild 的口径重新插入（id = clusterId_apiVersion_resourceName、
// objectCount=0、fullSyncStatus=created、fullSyncStartTime=now，其余列置空）。
//
// 这条「删除重建」就是上游 detachTargets 在本仓的等价形态：上游 detach 取消 watch /
// 在途全量轮次并清降级标记，本仓这些状态都只活在行内（sync_degraded 系列列）⇒ 行被
// 重建即自然复位。
func (s *Services) rebuildSyncTasks(uid string, targets []db.TableClusterSyncTask,
	now time.Time, result *clusterRestartResult) error {
	ids := make([]string, 0, len(targets))
	for i := range targets {
		ids = append(ids, targets[i].ID)
		// #96：逐资源取消在途全量轮次与增量循环（对齐上游 detachTargets 的
		// fullSyncRunRegistry.cancel / incrementalSyncWatchRegistry.cancel）。
		cancelResourceSync(uid, targets[i].K8sAPIGroup, targets[i].K8sResourceName)
	}
	if err := s.DB.Where("cluster_id = ? AND id IN ?", uid, ids).
		Delete(&db.TableClusterSyncTask{}).Error; err != nil {
		return err
	}
	for i := range targets {
		t := targets[i]
		row := db.TableClusterSyncTask{
			ID:                t.ClusterID + "_" + t.K8sAPIVersion + "_" + t.K8sResourceName,
			ClusterID:         t.ClusterID,
			K8sAPIGroup:       t.K8sAPIGroup,
			K8sAPIVersion:     t.K8sAPIVersion,
			K8sKind:           t.K8sKind,
			K8sResourceName:   t.K8sResourceName,
			ObjectCount:       0,
			FullSyncStatus:    "created",
			FullSyncStartTime: &now,
			CreateTime:        now,
		}
		if err := s.DB.Create(&row).Error; err != nil {
			return err
		}
		result.retriedResources = append(result.retriedResources, t.K8sResourceName)
	}
	result.retriedCount = len(result.retriedResources)
	return nil
}

// restartSync 是 restartFullSync 的内部复用入口（原版 updateCluster 会调用它）。
func (s *Services) restartSync(uid string) {
	// #96：与 scope=all 同语义 —— 先取消在途全量轮次/增量循环再删任务行。
	s.cancelClusterSync(uid)
	_ = s.DB.Where("cluster_id = ? AND k8s_api_version <> ?", uid, "apiSyncTaskManger").
		Delete(&db.TableClusterSyncTask{}).Error
	_ = s.DB.Model(&db.TableCluster{}).Where("id = ?", uid).Update("import_status", "importing").Error
	s.resetFullSyncTask(uid)
}

// resetFullSyncTask 把 apiSyncTaskManger 任务的重置为「刚创建」。
func (s *Services) resetFullSyncTask(uid string) {
	epoch := time.UnixMilli(100000)
	now := time.Now()
	_ = s.DB.Model(&db.TableClusterSyncTask{}).Where("id = ?", uid).Updates(map[string]any{
		"full_sync_status":            "created",
		"full_sync_end_time":          epoch,
		"full_sync_start_time":        now,
		"incremental_sync_start_time": epoch,
		"incremental_sync_end_time":   epoch,
	}).Error
}

// ---------------------------------------------------------------------------
// listSyncTaskLogs
// ---------------------------------------------------------------------------

// listSyncTaskLogs 实现 GET /api/cluster.kuboard.cn/v4/cluster/{uid}/sync-task-logs。
//
// 对应原 ClusterService.listSyncTaskLogs。
func (s *Services) listSyncTaskLogs(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerListSyncTaskLogsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if len(r.UID) < 3 {
		response.Fail(c, http.StatusBadRequest, "listSyncTaskLogs.uid: size must be between 3 and 2147483647")
		return
	}
	if len(r.ClusterSyncTaskId) < 3 {
		response.Fail(c, http.StatusBadRequest,
			"listSyncTaskLogs.clusterSyncTaskId: size must be between 3 and 2147483647")
		return
	}

	// 同步任务必须属于该集群，否则返回空列表
	var task db.TableClusterSyncTask
	if err := s.DB.Where("id = ? AND cluster_id = ?", r.ClusterSyncTaskId, r.UID).
		First(&task).Error; err != nil {
		response.OK(c, []*cluster.KubuddyClusterSyncTaskLog{})
		return
	}

	limit := int(r.Limit)
	if limit <= 0 {
		limit = 20
	}
	var rows []db.TableClusterSyncTaskLog
	// ISSUE-25：排序补唯一 tiebreaker（id ASC）⇒ 全序。
	if err := orderStable(s.DB.Where("cluster_sync_task_id = ?", r.ClusterSyncTaskId),
		"create_time DESC").Limit(limit).Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询同步任务日志失败")
		return
	}

	withStack := r.Stack
	out := make([]*orderedmap.Map, 0, len(rows))
	for i := range rows {
		// 字段顺序对齐 KuboardClusterSyncTaskLog 的声明顺序；
		// 可空列 null ⇒ 字段不出现（对齐 Jackson NON_NULL）
		item := orderedmap.New().
			Put("id", rows[i].ID).
			Put("clusterSyncTaskId", rows[i].ClusterSyncTaskID).
			Put("syncType", rows[i].SyncType)
		putStr(item, "requestUrl", rows[i].RequestURL)
		if rows[i].ResponseCode != nil {
			item.Put("responseCode", *rows[i].ResponseCode)
		}
		putStr(item, "response", rows[i].Response)
		putStr(item, "exceptionMessage", rows[i].ExceptionMessage)
		if withStack {
			putStr(item, "exceptionStack", rows[i].ExceptionStack)
		}
		item.Put("createTime", clusterFormatTime(rows[i].CreateTime))
		out = append(out, item)
	}
	response.OK(c, out)
}

// ---------------------------------------------------------------------------
// 集群 apiserver 客户端
// ---------------------------------------------------------------------------

// testClusterClient 是「用请求体里的连接信息」临时构造的 apiserver 客户端。
type testClusterClient struct {
	host   string
	token  string
	client *http.Client
}

// buildTestClient 对应原 ClusterClientFactory.testRestClientForCluster。
//
// name 只进错误消息（BuildClient 的报错带集群名），必须是**用户可见的真实标识**：
// 原版这里传的是真实 KuboardCluster 对象（日志打真实集群），此前复刻端硬编码
// "test" ⇒ 报错里出现「解析集群 test 的 kubeconfig 失败」，用户无法对上是哪个集群。
// name 为空时回退到 apiserver URL（仍是可定位的信息，不留占位符）。
func (s *Services) buildTestClient(spec *clusterSpecBody, name string) (*testClusterClient, error) {
	skipVerify := spec.APIServerSkipVerifyHostname != nil && *spec.APIServerSkipVerifyHostname
	if strings.TrimSpace(name) == "" {
		name = strings.TrimRight(*spec.APIServerURL, "/")
	}
	row := db.TableCluster{
		Name:                        name,
		ImportType:                  *spec.ImportType,
		ImportSecretInfo:            *spec.ImportSecretInfo,
		APIServerURL:                *spec.APIServerURL,
		APIServerSkipVerifyHostname: skipVerify,
	}
	cli, err := pkgcluster.BuildClient(&row)
	if err != nil {
		return nil, err
	}
	return &testClusterClient{host: cli.Host, token: cli.BearerToken, client: cli.HTTP}, nil
}

func (t *testClusterClient) get(path string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, t.host+path, nil)
	if err != nil {
		return "", err
	}
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.do(req)
}

func (t *testClusterClient) postJSON(path, body string) (string, error) {
	req, err := http.NewRequest(http.MethodPost, t.host+path, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.do(req)
}

func (t *testClusterClient) do(req *http.Request) (string, error) {
	resp, err := t.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", &apiServerError{status: resp.StatusCode, body: string(raw)}
	}
	return string(raw), nil
}

// ---------------------------------------------------------------------------
// KuboardCluster 载荷
// ---------------------------------------------------------------------------

// kubuddyClusterPayload 构造 KuboardCluster 的 JSON 载荷。
//
// 字段顺序与 null 语义对齐原版 Jackson（NON_NULL）：
// metadata → spec → status → kind → apiVersion。
//
// ⚠️ 末两键的次序是实测钉死的：原版 Jackson 把 **kind 排在 apiVersion 前**
//
//	（实测 2026-12-02：集群载荷 "kind":"Cluster","apiVersion":"cluster.kuboard.cn/v4"；
//	用户载荷同形 "kind":"User","apiVersion":"auth.kuboard.cn/v4" ⇒ 全局约定，
//	复刻端 auth 侧一直是这个序，只有集群载荷曾写反）。
//
// ⚠️ 返回 error 对齐上游 populateKuboardCluster **不吞异常**的语义：
// cache_k8s_version 是坏数据时上游抛 KuboardException(500) ⇒ 整个请求 500
// （实测 2026-12-02：not-json / 数字 / 字符串 / 布尔 / 空串 ⇒ 500 + Jackson 文案）。
func (s *Services) kubuddyClusterPayload(row *db.TableCluster, tasks []db.TableClusterSyncTask, syncCtx *syncStatusContext) (*orderedmap.Map, error) {
	meta := orderedmap.New().
		Put("name", row.Name).
		Put("uid", row.ID).
		Put("resourceVersion", row.ResourceVer).
		Put("createTime", clusterFormatTime(row.CreateTime)).
		Put("updateTime", clusterFormatTime(row.UpdateTime))

	// ⚠️ 原版 populateKuboardCluster **不**带 importSecretInfo（敏感字段不出现在 GET 响应里）。
	//
	// ⚠️ apiServerSkipVerifyHostname 的 listClusters quirk：原版 listClusters 的
	// qw.select(...) 列清单（ClusterService.listClusters）**漏了**
	// api_server_skip_verify_hostname（以及 import_secret_info/api_server_reverse_port/
	// resource_version）⇒ ClusterEntity 该 primitive boolean 未被赋值恒 false；
	// 而 getClusterByUid 走 selectById 全列 ⇒ 返回真实列值。
	// syncCtx == nil 即 listClusters 场景（见下方 synchronizeStatus 注释），此时恒 false。
	skipVerify := row.APIServerSkipVerifyHostname
	if syncCtx == nil {
		skipVerify = false
	}
	// ⚠️ 键序 = 上游 KuboardClusterSpec 的**声明序**（Jackson 序列化序）：
	//   description / importType / importSecretInfo / apiServerUrl /
	//   apiServerSkipVerifyHostname / proxyUrl / timeZone / serviceNodePortRange
	//   （importSecretInfo 不出现在响应里；可空列 nil ⇒ 字段不出现）
	spec := orderedmap.New()
	putStr(spec, "description", row.Description)
	spec.Put("importType", row.ImportType).
		Put("apiServerUrl", row.APIServerURL).
		Put("apiServerSkipVerifyHostname", skipVerify)
	putStr(spec, "proxyUrl", row.ProxyURL)
	// 原版：entity.getTimeZone() == null ? defaultTimeZone : entity.getTimeZone()
	if row.TimeZone == nil {
		spec.Put("timeZone", defaultClusterTimeZone)
	} else {
		spec.Put("timeZone", *row.TimeZone)
	}
	putStr(spec, "serviceNodePortRange", row.ServiceNodePortRange)

	status := orderedmap.New()
	putStr(status, "status", row.CacheHealthStatus)
	putStr(status, "importStatus", row.ImportStatus)
	// ⚠️ 上游 populateKuboardCluster 对 cache_k8s_version **不吞异常** ⇒ 坏值 ⇒ 500。
	k8sVersion, err := clusterK8sVersionPayload(row.CacheK8sVersion)
	if err != nil {
		return nil, err
	}
	putAny(status, "k8sVersion", k8sVersion)
	putAny(status, "cacheLastUpdateTime", clusterTimePtr(row.CacheLastUpdateTime))
	// 原版：populateKuboardCluster 不带 synchronizeStatus；仅 getClusterByUid 在
	// populate 之后 setSynchronizeStatus（空列表也输出 []）。
	// ⇒ syncCtx == nil 表示 listClusters 场景（字段不出现）。
	if syncCtx != nil {
		status.Put("synchronizeStatus", syncStatusPayload(tasks, syncCtx))
	}
	putStr(status, "healthStatusReason", row.CacheHealthStatusReason)
	putAny(status, "healthStatusLastCheckTime", clusterTimePtr(row.CacheHealthStatusLastCheckTime))
	// 上游 getClusterByUid:413：importFailureInfo ← pickImportFailureInfo(...)
	// （集群级「导入失败」详情；list 路径不设 ⇒ 字段不出现）。
	if syncCtx != nil && syncCtx.importFailureInfo != nil {
		status.Put("importFailureInfo", syncCtx.importFailureInfo)
	}
	// ⚠️ cachedRowsTotal(long) / staleThresholdMinutes(int) 在上游是 **primitive**
	//   ⇒ Jackson 的 NON_NULL 策略也**恒输出**。
	//   list 路径：上游 populateKuboardCluster **不设** ⇒ 恒 0 / 0；
	//   detail 路径：上游 getClusterByUid 显式 set（ClusterService.java:410-415）。
	if syncCtx == nil {
		status.Put("cachedRowsTotal", int64(0)).
			Put("staleThresholdMinutes", int32(0))
	} else {
		status.Put("failingResourceCount", syncCtx.failingResourceCount).
			Put("pendingRetryCount", syncCtx.pendingRetryCount).
			Put("cachedRowsTotal", syncCtx.cachedRowsTotal(tasks))
		putAny(status, "cachedRowsUpdatedAt", clusterTimePtr(syncCtx.cachedRowsUpdatedAt))
		status.Put("staleThresholdMinutes", syncCtx.staleThresholdMinutes)
	}

	return orderedmap.New().
		Put("metadata", meta).
		Put("spec", spec).
		Put("status", status).
		Put("kind", "Cluster").
		Put("apiVersion", "cluster.kuboard.cn/v4"), nil
}

// k8sVersionFieldOrder 是 KuboardClusterCacheK8sVersion 的字段声明序（Jackson 序列化序）。
var k8sVersionFieldOrder = []string{
	"major", "minor", "gitVersion", "gitCommit", "gitTreeState",
	"buildDate", "goVersion", "compiler", "platform",
}

// syncStatusPayload 构造 status.synchronizeStatus 列表。
//
// ⚠️ 上游声明序（KuboardClusterStatusSync.java:9-34）：
//
//	id / clusterId / k8sApiGroup / k8sApiVersion / k8sKind / k8sResourceName /
//	k8sResourceVersion / objectCount / fullSyncStatus / fullSyncStartTime /
//	fullSyncEndTime / incrementalSyncStatus / incrementalSyncStartTime /
//	incrementalSyncEndTime / incrementalSyncCycleCount / createTime /
//	resourceVersion / degradedInfo / failureInfo / cachedRows /
//	lastSuccessEndTime / lastDataUpdateTime / stale / progressObjectCount /
//	progressPageCount / progressUpdatedAt
//
// ⚠️ degradedInfo / failureInfo / importFailureInfo / progress* 已于本轮补齐
//
//	（对齐上游 KuboardSyncDegradedInfoAdvisor / SyncFailureAdvisor / SyncFailureEnricher /
//	SyncProgressEnricher，见 docs/ISSUES.md ISSUE-123）。
func syncStatusPayload(tasks []db.TableClusterSyncTask, ctx *syncStatusContext) []*orderedmap.Map {
	out := make([]*orderedmap.Map, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		// 字段顺序对齐 KuboardClusterStatusSync 的声明顺序
		item := orderedmap.New().
			Put("id", t.ID).
			Put("clusterId", t.ClusterID).
			Put("k8sApiGroup", t.K8sAPIGroup).
			Put("k8sApiVersion", t.K8sAPIVersion).
			Put("k8sKind", t.K8sKind).
			Put("k8sResourceName", t.K8sResourceName)
		// 可空列：null ⇒ 字段不出现（对齐 Jackson NON_NULL）
		putStr(item, "k8sResourceVersion", t.K8sResourceVersion)
		item.Put("objectCount", t.ObjectCount).
			Put("fullSyncStatus", t.FullSyncStatus)
		putAny(item, "fullSyncStartTime", clusterTimePtr(t.FullSyncStartTime))
		putAny(item, "fullSyncEndTime", clusterTimePtr(t.FullSyncEndTime))
		putStr(item, "incrementalSyncStatus", t.IncrementalSyncStatus)
		putAny(item, "incrementalSyncStartTime", clusterTimePtr(t.IncrementalSyncStartTime))
		putAny(item, "incrementalSyncEndTime", clusterTimePtr(t.IncrementalSyncEndTime))
		item.Put("incrementalSyncCycleCount", t.IncrementalSyncCycleCount).
			Put("createTime", clusterFormatTime(t.CreateTime)).
			Put("resourceVersion", t.ResourceVer)
		// 上游声明序：resourceVersion → degradedInfo → failureInfo → cachedRows。
		// degradedInfo ← KuboardSyncDegradedInfoAdvisor.of(task, cacheWindowSeconds)；
		// failureInfo ← SyncFailureEnricher.resolve（只有失败任务才有）。
		if degraded := syncDegradedInfoOf(t, ctx.cacheWindowSeconds); degraded != nil {
			item.Put("degradedInfo", degraded)
		}
		if failure := ctx.failureInfos[t.ID]; failure != nil {
			item.Put("failureInfo", failure)
		}
		// ⚠️ cachedRows(long) / stale(boolean) 在上游是 **primitive** ⇒ 恒输出。
		//   cachedRows ← SyncRowCountService（缓存行数）；stale ← SyncFreshness.isStale。
		item.Put("cachedRows", ctx.cachedRowsByTask[t.ID])
		ldu := syncLastDataUpdateTime(t, ctx.now)
		putAny(item, "lastSuccessEndTime", clusterTimePtr(syncLastSuccessEndTime(t)))
		putAny(item, "lastDataUpdateTime", clusterTimePtr(ldu))
		item.Put("stale", syncIsStale(ldu, ctx.staleThresholdMinutes, ctx.now))
		// 上游 SyncProgressEnricher.apply：全量同步在跑 ⇒ 输出进度三字段。
		if run := fullSyncRuns.find(t.ClusterID, t.K8sResourceName); run != nil && !run.isCancelled() {
			item.Put("progressObjectCount", run.processedCount()).
				Put("progressPageCount", run.pageCount()).
				Put("progressUpdatedAt", clusterFormatTime(run.lastProgressAt()))
		}
		out = append(out, item)
	}
	return out
}

// putStr 写入可空字符串列（nil ⇒ 字段不出现，对齐 Jackson NON_NULL）。
func putStr(m *orderedmap.Map, key string, p *string) *orderedmap.Map {
	if p == nil {
		return m
	}
	return m.Put(key, *p)
}

// putAny 写入可空值（nil ⇒ 字段不出现）。
func putAny(m *orderedmap.Map, key string, v any) *orderedmap.Map {
	if v == nil {
		return m
	}
	return m.Put(key, v)
}

// clusterFormatTime 把 DB 读出的时间按「瞬间」渲染到响应时区。
//
// #90：DSN 侧已保证驱动交回正确瞬间——MySQL 固定 loc=Asia/Shanghai，PG/openGauss
// 带 timezone（#86）⇒ time.Time 本身即真实瞬间。直接走 response.FormatTime
// （t.In(response.Location)）即可：
//   - response.Location=Asia/Shanghai（默认）⇒ 与旧「重贴摆钟」结果一致；
//   - response.Location=UTC 等非默认时区（server.timezone / TZ）⇒ 正确换算；
//     旧实现把摆钟字段重新贴成 UTC 标签，会让集群/同步时间整体偏 +8h。
func clusterFormatTime(t time.Time) string {
	return response.FormatTime(t)
}

// clusterTimePtr 格式化可空时间（nil ⇒ 返回 nil ⇒ 字段不出现）。
func clusterTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return clusterFormatTime(*t)
}
