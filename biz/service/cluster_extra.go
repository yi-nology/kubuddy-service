package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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

	version, err := s.clusterK8sVersion(spec)
	if err != nil {
		// 原版 importOrUpdateCluster 内 testRestClientForCluster(...).get("/version") 的
		// RestClientException 冒泡 ⇒ 500 KuboardResponse，消息形态实测为：
		//   I/O error on GET request for "<apiServerUrl>/version": null
		response.Fail(c, http.StatusInternalServerError, clusterVersionIOError(*spec.APIServerURL))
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
func (s *Services) clusterK8sVersion(spec *clusterSpecBody) (string, error) {
	cli, err := s.buildTestClient(spec)
	if err != nil {
		return "", err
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

	var row db.TableCluster
	if err := s.DB.Where("id = ?", r.UID).First(&row).Error; err != nil {
		response.Fail(c, http.StatusNotFound, clusterNotFoundMessage(r.UID))
		return
	}

	var tasks []db.TableClusterSyncTask
	_ = s.DB.Where("cluster_id = ?", row.ID).Order("create_time ASC").Find(&tasks).Error

	response.OK(c, s.kuboardClusterPayload(&row, tasks))
}

// ---------------------------------------------------------------------------
// deleteClusterById
// ---------------------------------------------------------------------------

// deleteClusterById 实现 DELETE /api/cluster.kuboard.cn/v4/cluster。
//
// 原版顺序（重要）：
//  1. 删同步日志 → 删同步任务 → 删缓存数据 → 删集群作用域的角色绑定
//  2. 再查集群并 evict 缓存 —— 集群不存在时这里抛 NPE
//     （"Cannot invoke ...ClusterEntity.getName() because \"clusterEntity\" is null"），
//     由全局异常处理器转成 500 KuboardResponse。
//  3. 最后 deleteById 返回删除行数。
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

		// 5) 原版此处 clusterEntity.getName() —— 集群不存在 ⇒ NPE ⇒ 500
		var row db.TableCluster
		if err := tx.Where("id = ?", uid).First(&row).Error; err != nil {
			return errClusterNotFound
		}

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
		if errors.Is(err, errClusterNotFound) {
			response.Fail(c, http.StatusInternalServerError,
				"Cannot invoke \"cn.kuboard.cluster.entity.ClusterEntity.getName()\" because \"clusterEntity\" is null")
			return
		}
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
	if _, ok := req.(*cluster.ClusterControllerPingApiServerReq); !ok {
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

	cli, err := s.buildTestClient(spec)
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
// 对应原 ClusterService.restartSync。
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

	// 1) 删除该集群下非 apiSyncTaskManger 的同步任务
	_ = s.DB.Where("cluster_id = ? AND k8s_api_version <> ?", r.UID, "apiSyncTaskManger").
		Delete(&db.TableClusterSyncTask{}).Error

	// 2) 原版 cluster.setImportStatus(...) —— 集群不存在 ⇒ NPE ⇒ 500
	var row db.TableCluster
	if err := s.DB.Where("id = ?", r.UID).First(&row).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError,
			"Cannot invoke \"cn.kuboard.cluster.entity.ClusterEntity.setImportStatus(cn.kuboard.cluster.model.KuboardClusterImportStatusEnum)\" because \"cluster\" is null")
		return
	}
	_ = s.DB.Model(&db.TableCluster{}).Where("id = ?", r.UID).
		Update("import_status", "importing").Error

	// 3) 重置 apiSyncTaskManger 任务（原版 selectById(uid) ⇒ 找不到时 NPE）
	var task db.TableClusterSyncTask
	if err := s.DB.Where("id = ?", r.UID).First(&task).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError,
			"Cannot invoke \"cn.kuboard.cluster.entity.ClusterSyncTaskEntity.setFullSyncStatus(cn.kuboard.cluster.model.KuboardClusterSyncTaskStatusEnum)\" because \"task\" is null")
		return
	}
	s.resetFullSyncTask(r.UID)

	response.OK(c, "success")
}

// restartSync 是 restartFullSync 的内部复用入口（原版 updateCluster 会调用它）。
func (s *Services) restartSync(uid string) {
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
		response.OK(c, []*cluster.KuboardClusterSyncTaskLog{})
		return
	}

	limit := int(r.Limit)
	if limit <= 0 {
		limit = 20
	}
	var rows []db.TableClusterSyncTaskLog
	if err := s.DB.Where("cluster_sync_task_id = ?", r.ClusterSyncTaskId).
		Order("create_time DESC").Limit(limit).Find(&rows).Error; err != nil {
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
func (s *Services) buildTestClient(spec *clusterSpecBody) (*testClusterClient, error) {
	skipVerify := spec.APIServerSkipVerifyHostname != nil && *spec.APIServerSkipVerifyHostname
	row := db.TableCluster{
		Name:                        "test",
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

// kuboardClusterPayload 构造 KuboardCluster 的 JSON 载荷。
//
// 字段顺序与 null 语义对齐原版 Jackson（NON_NULL）：
// metadata → spec → status → apiVersion → kind。
func (s *Services) kuboardClusterPayload(row *db.TableCluster, tasks []db.TableClusterSyncTask) *orderedmap.Map {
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
	// tasks == nil 即 listClusters 场景（见上方 synchronizeStatus 注释），此时恒 false。
	skipVerify := row.APIServerSkipVerifyHostname
	if tasks == nil {
		skipVerify = false
	}
	spec := orderedmap.New().
		Put("importType", row.ImportType).
		Put("apiServerUrl", row.APIServerURL).
		Put("apiServerSkipVerifyHostname", skipVerify)
	putStr(spec, "description", row.Description)
	putStr(spec, "proxyUrl", row.ProxyURL)
	// 原版：entity.getTimeZone() == null ? defaultTimeZone : entity.getTimeZone()
	if row.TimeZone == nil {
		spec.Put("timeZone", defaultClusterTimeZone)
	} else {
		spec.Put("timeZone", *row.TimeZone)
	}

	status := orderedmap.New()
	putStr(status, "status", row.CacheHealthStatus)
	putStr(status, "importStatus", row.ImportStatus)
	putAny(status, "k8sVersion", k8sVersionPayload(row.CacheK8sVersion))
	putAny(status, "cacheLastUpdateTime", clusterTimePtr(row.CacheLastUpdateTime))
	// 原版：populateKuboardCluster 不带 synchronizeStatus；仅 getClusterByUid 在
	// populate 之后 setSynchronizeStatus（空列表也输出 []）。
	// ⇒ tasks == nil 表示 listClusters 场景（字段不出现）。
	if tasks != nil {
		status.Put("synchronizeStatus", syncStatusPayload(tasks))
	}
	putStr(status, "healthStatusReason", row.CacheHealthStatusReason)
	putAny(status, "healthStatusLastCheckTime", clusterTimePtr(row.CacheHealthStatusLastCheckTime))

	return orderedmap.New().
		Put("metadata", meta).
		Put("spec", spec).
		Put("status", status).
		Put("apiVersion", "cluster.kuboard.cn/v4").
		Put("kind", "Cluster")
}

// k8sVersionPayload 解析 cache_k8s_version（对应 KuboardClusterCacheK8sVersion）。
//
// ⚠️ 原版把 JSON 反序列化成 POJO 再按 Jackson NON_NULL 回写：只有 JSON 里
// **实际存在且非 null** 的字段才出现（实测 p3/p4/p5 的 cache_k8s_version 只有
// {"gitVersion":"v1.29.3"} ⇒ 输出只含该 key），未知键被 FAIL_ON_UNKNOWN_PROPERTIES=false
// 丢弃，输出键序为 POJO 声明序。字面 "null" ⇒ setK8sVersion(null) ⇒ 字段不出现。
func k8sVersionPayload(raw *string) any {
	if raw == nil || *raw == "" {
		return nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(*raw), &parsed); err != nil {
		return nil
	}
	if parsed == nil {
		return nil
	}
	out := orderedmap.New()
	for _, key := range k8sVersionFieldOrder {
		if v, ok := parsed[key]; ok && v != nil {
			out.Put(key, v)
		}
	}
	return out
}

// k8sVersionFieldOrder 是 KuboardClusterCacheK8sVersion 的字段声明序（Jackson 序列化序）。
var k8sVersionFieldOrder = []string{
	"major", "minor", "gitVersion", "gitCommit", "gitTreeState",
	"buildDate", "goVersion", "compiler", "platform",
}

// syncStatusPayload 构造 status.synchronizeStatus 列表。
func syncStatusPayload(tasks []db.TableClusterSyncTask) []*orderedmap.Map {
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

// clusterFormatTime 把 DB 读出的时间按「本地摆钟」渲染。
//
// 原版 MySQL datetime 无时区，Jackson 按服务器时区（Asia/Shanghai）直通输出摆钟值。
//
// ⚠️ 本仓 DSN 带 loc=Asia/Shanghai&parseTime=true ⇒ 驱动读出的 time.Time **本地字段**
// 就是库里存的摆钟值（14:35:15）。此处若再取 t.UTC() 会把本地字段换成 UTC 字段
// （06:35:15）⇒ 整体偏 8 小时（UI 上表现为「创建时间 8 小时前」）。
// 与 diagnostics.dbInstant / auth.authDBTime 同一口径：直接用本地字段重贴时区。
func clusterFormatTime(t time.Time) string {
	lt := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(),
		t.Nanosecond(), response.Location)
	return response.FormatTime(lt)
}

// clusterTimePtr 格式化可空时间（nil ⇒ 返回 nil ⇒ 字段不出现）。
func clusterTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return clusterFormatTime(*t)
}
