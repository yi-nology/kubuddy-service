package service

// Helm Chart 市场：仓库登记与 Chart 浏览（对应原版
// cn.kuboard.helm.market.controller.HelmMarketController）。
//
// 数据落在 kb_helm_chart_repo 表；Chart 的检索/详情走 Helm SDK
// （helm.sh/helm/v3/pkg/repo + downloader + chartutil）。
//
// ⚠️ 关于 repositories.yaml：
// 原版把仓库清单写在 /tmp/kuboard-helm-repos.yaml，并通过
// HELM_REPOSITORY_CONFIG 环境变量让 helm CLI 使用它。
// 这里用同一套约定：SDK 的 settings.RepositoryFile 指向同一个文件。

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/downloader"
	"helm.sh/helm/v3/pkg/getter"
	"helm.sh/helm/v3/pkg/repo"
	"sigs.k8s.io/yaml"

	"github.com/yi-nology/kubuddy-service/model/helm"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册 Helm Chart 市场相关路由。
func init() {
	Register("HelmMarketController.listRepos", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketListRepos(ctx, c, req)
	})
	Register("HelmMarketController.createRepo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketCreateRepo(ctx, c, req)
	})
	Register("HelmMarketController.updateRepo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketUpdateRepo(ctx, c, req)
	})
	Register("HelmMarketController.deleteRepo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketDeleteRepo(ctx, c, req)
	})
	Register("HelmMarketController.refreshRepo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketRefreshRepo(ctx, c, req)
	})
	Register("HelmMarketController.listCharts", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketListCharts(ctx, c, req)
	})
	Register("HelmMarketController.listVersions", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketListVersions(ctx, c, req)
	})
	Register("HelmMarketController.readMe", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketReadMe(ctx, c, req)
	})
	Register("HelmMarketController.values", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketValues(ctx, c, req)
	})
	Register("HelmMarketController.getValuesSchema", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketGetValuesSchema(ctx, c, req)
	})
	Register("HelmMarketController.chartInfo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().helmMarketChartInfo(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 输出模型
// ---------------------------------------------------------------------------

// helmChartRepoOut 对应原 cn.kuboard.helm.market.model.HelmChartRepo。
type helmChartRepoOut struct {
	ID                    string  `json:"id"`
	Name                  string  `json:"name"`
	URL                   string  `json:"url"`
	Username              *string `json:"username,omitempty"`
	Password              *string `json:"password,omitempty"`
	InsecureSkipTLSVerify *bool   `json:"insecureSkipTlsVerify,omitempty"`
	PassCredentialsAll    *bool   `json:"passCredentialsAll,omitempty"`
	Status                string  `json:"status"`
	LastUpdateTime        *string `json:"lastUpdateTime,omitempty"`
	LastError             *string `json:"lastError,omitempty"`
	ChartCount            *int    `json:"chartCount,omitempty"`
	CreateTime            *string `json:"createTime,omitempty"`
	ResourceVersion       *int64  `json:"resourceVersion,omitempty"`
}

// helmChartSummaryOut 对应原 cn.kuboard.helm.market.model.HelmChartSummary。
type helmChartSummaryOut struct {
	Name        string   `json:"name,omitempty"`
	Chart       string   `json:"chart,omitempty"`
	Version     string   `json:"version,omitempty"`
	AppVersion  string   `json:"appVersion,omitempty"`
	Description string   `json:"description,omitempty"`
	Repository  string   `json:"repository,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Home        string   `json:"home,omitempty"`
}

// helmChartVersionOut 对应原 cn.kuboard.helm.market.model.HelmChartVersion。
type helmChartVersionOut struct {
	Version     string `json:"version,omitempty"`
	AppVersion  string `json:"appVersion,omitempty"`
	Description string `json:"description,omitempty"`
	KubeVersion string `json:"kubeVersion,omitempty"`
}

// helmChartMaintainerOut 对应原 HelmChartMaintainer。
type helmChartMaintainerOut struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	URL   string `json:"url,omitempty"`
}

// helmChartDependencyOut 对应原 HelmChartDependency。
type helmChartDependencyOut struct {
	Name       string   `json:"name,omitempty"`
	Version    string   `json:"version,omitempty"`
	Repository string   `json:"repository,omitempty"`
	Condition  string   `json:"condition,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Enabled    *bool    `json:"enabled,omitempty"`
	Alias      string   `json:"alias,omitempty"`
}

// helmChartInfoOut 对应原 cn.kuboard.helm.market.model.HelmChartInfo。
type helmChartInfoOut struct {
	APIVersion   string                   `json:"apiVersion,omitempty"`
	Name         string                   `json:"name,omitempty"`
	Description  string                   `json:"description,omitempty"`
	Type         string                   `json:"type,omitempty"`
	Version      string                   `json:"version,omitempty"`
	AppVersion   string                   `json:"appVersion,omitempty"`
	KubeVersion  string                   `json:"kubeVersion,omitempty"`
	Home         string                   `json:"home,omitempty"`
	Icon         string                   `json:"icon,omitempty"`
	Sources      []string                 `json:"sources,omitempty"`
	Maintainers  []helmChartMaintainerOut `json:"maintainers,omitempty"`
	Dependencies []helmChartDependencyOut `json:"dependencies,omitempty"`
	Keywords     []string                 `json:"keywords,omitempty"`
	Deprecated   *bool                    `json:"deprecated,omitempty"`
	Annotations  map[string]string        `json:"annotations,omitempty"`
}

// ---------------------------------------------------------------------------
// 仓库管理
// ---------------------------------------------------------------------------

// helmHeaderValue 读取请求头（大小写不敏感）。
func helmHeaderValue(c *app.RequestContext, name string) string {
	if v := c.GetHeader(name); len(v) > 0 {
		return string(v)
	}
	return ""
}

// helmMarketListRepos 实现 GET /api/helm.kuboard.cn/v4/chart-repos。
//
// 对应原 HelmMarketController.listRepos：普通用户（X-User-Role: regular）
// 只能看到 status=ready 的仓库。
func (s *Services) helmMarketListRepos(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerListReposReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	userRole := helmHeaderValue(c, "X-User-Role")
	if userRole == "" {
		userRole = r.UserRole
	}

	var rows []db.TableHelmChartRepo
	if err := s.DB.Order("create_time ASC").Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询 Chart 仓库失败")
		return
	}

	out := make([]*helmChartRepoOut, 0, len(rows))
	for i := range rows {
		if userRole == "regular" && rows[i].Status != "ready" {
			continue
		}
		// ⚠️ 原版 listRepos 走的是自定义 @Select（SELECT *），
		// MyBatis 的驼峰自动映射把 create_time 映射到 createTime，
		// 而实体属性叫 createdAt ⇒ **createTime 永远是 null**。
		// 这里保持一致：列表里不输出 createTime。
		out = append(out, helmRepoToModel(&rows[i], helmRepoModelOpts{ResourceVersion: true}))
	}
	response.OK(c, out)
}

// helmMarketCreateRepo 实现 POST /api/helm.kuboard.cn/v4/chart-repos。
//
// 对应原 HelmMarketController.createRepo：同名仓库直接返回已有记录；
// 否则插入一条 status=pending 的记录，再执行 helm repo add/update。
func (s *Services) helmMarketCreateRepo(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerCreateRepoReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.URL) == "" {
		// @Valid HelmCreateRepoRequest：name/url @NotBlank（声明序 name → url）⇒
		// handleMethodArgumentNotValid ⇒ 400 KuboardResponse 信封 + Spring 校验 message。
		body := authRawBody(c)
		var errs []authValidField
		if strings.TrimSpace(r.Name) == "" {
			errs = append(errs, authValidField{
				obj: "helmCreateRepoRequest", field: "name", kind: authValidNotBlank,
				javaType: "java.lang.String", rejected: authValidRejected(body, "name"),
			})
		}
		if strings.TrimSpace(r.URL) == "" {
			errs = append(errs, authValidField{
				obj: "helmCreateRepoRequest", field: "url", kind: authValidNotBlank,
				javaType: "java.lang.String", rejected: authValidRejected(body, "url"),
			})
		}
		authValidationFail(c, authGenericHelmCreateRepo, 0, errs)
		return
	}

	var rows []db.TableHelmChartRepo
	if err := s.DB.Order("create_time ASC").Find(&rows).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询 Chart 仓库失败")
		return
	}
	userID := helmCurrentUserID(ctx)
	for i := range rows {
		if rows[i].Name == r.Name {
			// 同名 ⇒ 直接返回已有记录（不重复创建）
			s.helmAuditRecord(userID, "global", r.Name, "create_repo")
			helmMarketOK(c, http.StatusCreated, "Chart repo added",
				helmRepoToModel(&rows[i], helmRepoModelOpts{ResourceVersion: true}))
			return
		}
	}

	insecure := r.InsecureSkipTlsVerify
	passAll := r.PassCredentialsAll
	now := time.Now()
	row := db.TableHelmChartRepo{
		ID:                    helmShortUID(),
		Name:                  r.Name,
		URL:                   r.URL,
		Username:              helmOptionalStr(r.Username),
		Password:              helmOptionalStr(r.Password),
		InsecureSkipTLSVerify: insecure,
		PassCredentialsAll:    passAll,
		Status:                "pending",
		ChartCount:            0,
		CreateTime:            now,
	}
	if err := s.DB.Create(&row).Error; err != nil {
		response.Fail(c, http.StatusConflict, "Repo name already exists: "+r.Name)
		return
	}

	s.helmMarketFinalizeRepoAfterInsert(&row)
	// 对齐原 HelmMarketController.createRepo(:98)：成功落 create_repo 审计
	// （instance=仓库名、clusterId=global）。
	s.helmAuditRecord(helmCurrentUserID(ctx), "global", r.Name, "create_repo")
	helmMarketOK(c, http.StatusCreated, "Chart repo added",
		helmRepoToModel(&row, helmRepoModelOpts{CreateTime: true}))
}

// helmMarketFinalizeRepoAfterInsert 对应原 HelmMarketService.finalizeRepoAfterInsert：
// 写 repositories.yaml → helm repo add → helm repo update → 统计 chart 数量。
func (s *Services) helmMarketFinalizeRepoAfterInsert(row *db.TableHelmChartRepo) {
	all := s.helmMarketAllRepos()
	s.helmMarketWriteReposYaml(all)

	if err := s.helmMarketAddRepo(row.Name, row.URL, row.Username, row.Password,
		row.InsecureSkipTLSVerify, row.PassCredentialsAll); err != nil {
		logx.Warn("helm repo add 失败（可能已存在）", "name", row.Name, "err", err)
	}

	if err := s.helmMarketUpdateRepoIndex(row.Name); err != nil {
		logx.Error("helm repo update 失败", "name", row.Name, "err", err)
		row.Status = "pending"
		msg := "Failed to update repo: " + err.Error()
		row.LastError = &msg
		s.helmMarketSaveRepo(row, false)
		return
	}
	row.Status = "ready"
	now := time.Now()
	row.LastUpdateTime = &now
	row.LastError = nil
	if count, err := s.helmMarketCountCharts(row.Name); err == nil {
		row.ChartCount = count
	}
	s.helmMarketSaveRepo(row, false)
}

// helmMarketUpdateRepo 实现 PUT /api/helm.kuboard.cn/v4/chart-repos/{id}。
func (s *Services) helmMarketUpdateRepo(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerUpdateRepoReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	row, err := s.helmMarketFindRepo(r.ID)
	if err != nil {
		helmFail(c, http.StatusNotFound, http.StatusNotFound, "Chart repo not found: "+r.ID, nil)
		return
	}

	if r.URL != "" {
		row.URL = r.URL
	}
	if r.Username != "" {
		row.Username = helmOptionalStr(r.Username)
	}
	if r.Password != "" {
		row.Password = helmOptionalStr(r.Password)
	}
	row.InsecureSkipTLSVerify = r.InsecureSkipTlsVerify
	row.PassCredentialsAll = r.PassCredentialsAll

	s.helmMarketSaveRepo(row, true)
	// 对齐原 HelmMarketController.updateRepo(:116)：成功落 update_repo 审计（instance=id）。
	s.helmAuditRecord(helmCurrentUserID(ctx), "global", r.ID, "update_repo")
	helmMarketOK(c, http.StatusOK, "Chart repo updated",
		helmRepoToModel(row, helmRepoModelOpts{CreateTime: true, ResourceVersion: true}))
}

// helmMarketDeleteRepo 实现 DELETE /api/helm.kuboard.cn/v4/chart-repos/{id}。
func (s *Services) helmMarketDeleteRepo(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerDeleteRepoReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	row, err := s.helmMarketFindRepo(r.ID)
	if err != nil {
		helmFail(c, http.StatusNotFound, http.StatusNotFound, "Chart repo not found: "+r.ID, nil)
		return
	}
	if err := s.DB.Where("id = ?", row.ID).Delete(&db.TableHelmChartRepo{}).Error; err != nil {
		response.Fail(c, http.StatusInternalServerError, "删除 Chart 仓库失败")
		return
	}
	helmRepoIndexCacheInvalidate(helmRepoIndexPath(row.Name))
	// 对齐原 HelmMarketController.deleteRepo(:134)：成功落 delete_repo 审计（instance=id）。
	s.helmAuditRecord(helmCurrentUserID(ctx), "global", r.ID, "delete_repo")
	helmMarketOK(c, http.StatusOK, "Chart repo deleted", map[string]any{})
}

// helmMarketRefreshRepo 实现 PUT /api/helm.kuboard.cn/v4/chart-repos/{id}/refresh。
//
// 对应原版：先置 status=refreshing 并落库，再异步 helm repo update。
func (s *Services) helmMarketRefreshRepo(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerRefreshRepoReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	row, err := s.helmMarketFindRepo(r.ID)
	if err != nil {
		helmFail(c, http.StatusNotFound, http.StatusNotFound, "Chart repo not found: "+r.ID, nil)
		return
	}
	row.Status = "refreshing"
	s.helmMarketSaveRepo(row, true)

	go s.helmMarketRefreshRepoAsync(row.ID)

	// 对齐原 HelmMarketController.refreshRepo(:152)：成功落 refresh_repo 审计（instance=id）。
	s.helmAuditRecord(helmCurrentUserID(ctx), "global", r.ID, "refresh_repo")
	helmMarketOK(c, http.StatusAccepted, "Chart repo refresh started",
		helmRepoToModel(row, helmRepoModelOpts{CreateTime: true, ResourceVersion: true}))
}

// helmMarketRefreshRepoAsync 异步刷新仓库索引。
func (s *Services) helmMarketRefreshRepoAsync(id string) {
	row, err := s.helmMarketFindRepo(id)
	if err != nil {
		return
	}
	if err := s.helmMarketUpdateRepoIndex(row.Name); err != nil {
		row.Status = "failed"
		msg := "Failed to update repo: " + err.Error()
		row.LastError = &msg
		s.helmMarketSaveRepo(row, false)
		return
	}
	row.Status = "ready"
	now := time.Now()
	row.LastUpdateTime = &now
	row.LastError = nil
	if count, err := s.helmMarketCountCharts(row.Name); err == nil {
		row.ChartCount = count
	}
	s.helmMarketSaveRepo(row, false)
}

// helmMarketRefreshInterval 对齐原 HelmMarketScheduledConfig.refreshAllRepos：
// @Scheduled(fixedRateString = "1800000")，每 30 分钟收敛一次仓库清单与索引。
const helmMarketRefreshInterval = 30 * time.Minute

// helmMarketRefreshing 是定时刷新的一轮 CAS 互斥位（对齐原 refreshing 标记）。
var helmMarketRefreshing atomic.Bool

// StartHelmMarketRefreshWorker 启动 Helm 市场定时刷新 worker（leader 门控、30min）：
//   - 按 DB 中 status=ready 的仓库回写 repositories.yaml（对齐 writeTempReposYaml(readyRepos)），
//     收敛 updateRepo / deleteRepo 只改 DB、不回写文件的滞后；
//   - 对每个 ready 仓库跑 helm repo update（对齐 updateRepoAsync 循环，索引保鲜）。
func (s *Services) StartHelmMarketRefreshWorker() {
	run := func() {
		async.RunSafe(s.helmMarketRefreshAllRepos)
	}
	run()
	s.goWorker(func(ctx context.Context) {
		tk := time.NewTicker(helmMarketRefreshInterval)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				run()
			}
		}
	})
}

// helmMarketRefreshAllRepos 执行一轮 Helm 市场收敛（ready 仓库回写 yaml + 刷新索引）。
func (s *Services) helmMarketRefreshAllRepos() {
	if !s.isLeader() {
		return
	}
	if !helmMarketRefreshing.CompareAndSwap(false, true) {
		return
	}
	defer helmMarketRefreshing.Store(false)
	var rows []db.TableHelmChartRepo
	if err := s.DB.Where("status = ?", "ready").Order("create_time ASC").Find(&rows).Error; err != nil {
		logx.Warn("helm 仓库定时刷新查询失败", "err", err)
		return
	}
	s.helmMarketWriteReposYaml(rows)
	for _, row := range rows {
		if err := s.helmMarketUpdateRepoIndex(row.Name); err != nil {
			logx.Warn("helm 仓库定时刷新索引失败", "name", row.Name, "err", err)
		}
	}
}

// helmMarketAllRepos 返回全部仓库（按 create_time 升序）。
func (s *Services) helmMarketAllRepos() []db.TableHelmChartRepo {
	var rows []db.TableHelmChartRepo
	if err := s.DB.Order("create_time ASC").Find(&rows).Error; err != nil {
		return nil
	}
	return rows
}

// helmMarketFindRepo 按 ID 查仓库。
//
// ⚠️ 原版这里用 MyBatis-Plus 的 selectById（走实体 resultMap），
// 所以 createTime **有值**；与 listRepos 的行为不同。
func (s *Services) helmMarketFindRepo(id string) (*db.TableHelmChartRepo, error) {
	var row db.TableHelmChartRepo
	if err := s.DB.Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// helmMarketSaveRepo 落库。
//
// bumpVersion=true 时按原版 MyBatis-Plus 的乐观锁语义把 resource_version 自增 1
// （原版只有实体里带着版本号时 updateById 才会自增，新建后立即回写不自增）。
func (s *Services) helmMarketSaveRepo(row *db.TableHelmChartRepo, bumpVersion bool) {
	updates := map[string]any{
		"name":                     row.Name,
		"url":                      row.URL,
		"username":                 row.Username,
		"password":                 row.Password,
		"insecure_skip_tls_verify": row.InsecureSkipTLSVerify,
		"pass_credentials_all":     row.PassCredentialsAll,
		"status":                   row.Status,
		"last_update_time":         row.LastUpdateTime,
		"last_error":               row.LastError,
		"chart_count":              row.ChartCount,
	}
	if bumpVersion {
		updates["resource_version"] = gorm.Expr("resource_version + 1")
	}
	if err := s.DB.Model(&db.TableHelmChartRepo{}).Where("id = ?", row.ID).
		Updates(updates).Error; err != nil {
		logx.Warn("更新 Chart 仓库失败", "id", row.ID, "err", err)
		return
	}
	if bumpVersion {
		row.ResourceVer++
	}
}

// helmRepoModelOpts 控制输出模型里几个「原版字段有无」的细节。
type helmRepoModelOpts struct {
	// CreateTime 为 false 时不输出 createTime。
	//
	// ⚠️ 原版 listRepos 走自定义 @Select（SELECT *），MyBatis 的驼峰自动映射把
	// create_time 映射到 createTime，而实体属性叫 createdAt ⇒ createTime 永远为 null。
	// 而 selectById（updateRepo / refreshRepo）走实体 resultMap ⇒ createTime 有值。
	CreateTime bool
	// ResourceVersion 为 false 时不输出 resourceVersion。
	//
	// ⚠️ 原版新建仓库时实体里的 resourceVersion 是 null（没从库里读过），
	// 所以 createRepo 的响应里没有这个字段。
	ResourceVersion bool
}

// helmRepoToModel 把实体转成输出模型。
func helmRepoToModel(row *db.TableHelmChartRepo, opts helmRepoModelOpts) *helmChartRepoOut {
	insecure := row.InsecureSkipTLSVerify
	passAll := row.PassCredentialsAll
	out := &helmChartRepoOut{
		ID:                    row.ID,
		Name:                  row.Name,
		URL:                   row.URL,
		Username:              row.Username,
		Password:              row.Password,
		InsecureSkipTLSVerify: &insecure,
		PassCredentialsAll:    &passAll,
		Status:                row.Status,
		LastError:             row.LastError,
	}
	if opts.CreateTime {
		out.CreateTime = helmLocalTimePtr(row.CreateTime)
	}
	if row.LastUpdateTime != nil {
		v := helmLocalTime(*row.LastUpdateTime)
		out.LastUpdateTime = &v
	}
	count := row.ChartCount
	out.ChartCount = &count
	if opts.ResourceVersion {
		rv := row.ResourceVer
		out.ResourceVersion = &rv
	}
	return out
}

// helmLocalTime 渲染 LocalDateTime（对齐 Jackson 的 ISO-8601 本地时间格式）。
func helmLocalTime(t time.Time) string {
	return t.Format("2006-01-02T15:04:05.999999999")
}

// helmLocalTimePtr 渲染 LocalDateTime 指针。
func helmLocalTimePtr(t time.Time) *string {
	v := helmLocalTime(t)
	return &v
}

// helmOptionalStr 把空串视作 nil（对齐原版「null 字段不出现」）。
func helmOptionalStr(v string) *string {
	if v == "" {
		return nil
	}
	s := v
	return &s
}

// helmMarketOK 输出带业务 code 的成功响应（原版会 setCode(0)+setMessage(...)）。
func helmMarketOK(c *app.RequestContext, httpStatus int, message string, data any) {
	msg := message
	c.JSON(httpStatus, response.Response{
		Code:      0,
		Message:   &msg,
		Data:      data,
		Timestamp: response.Now(),
	})
}

// ---------------------------------------------------------------------------
// Chart 检索
// ---------------------------------------------------------------------------

// helmMarketListCharts 实现 GET /api/helm.kuboard.cn/v4/charts。
//
// 对应原 HelmMarketController.listCharts：没有 ready 仓库 ⇒ 空数组。
func (s *Services) helmMarketListCharts(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerListChartsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	out := []helmChartSummaryOut{}
	if r.RepoName != "" {
		out = s.helmMarketSearchSingleRepo(r.RepoName, r.Keyword)
	} else {
		for _, row := range s.helmMarketAllRepos() {
			if row.Status != "ready" {
				continue
			}
			out = append(out, s.helmMarketSearchSingleRepo(row.Name, r.Keyword)...)
		}
	}
	out = helmFilterChartsByKeyword(out, r.Keyword)
	response.OK(c, out)
}

// helmFilterChartsByKeyword 按关键字过滤（对应原 filterByKeyword）。
func helmFilterChartsByKeyword(charts []helmChartSummaryOut, keyword string) []helmChartSummaryOut {
	if keyword == "" || keyword == "*" {
		return charts
	}
	lower := strings.ToLower(keyword)
	out := make([]helmChartSummaryOut, 0, len(charts))
	for _, item := range charts {
		if strings.Contains(strings.ToLower(item.Name), lower) ||
			strings.Contains(strings.ToLower(item.Description), lower) {
			out = append(out, item)
		}
	}
	return out
}

// helmMarketListVersions 实现 GET /api/helm.kuboard.cn/v4/charts/{repo}/{name}/versions。
func (s *Services) helmMarketListVersions(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerListVersionsReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	out := []helmChartVersionOut{}
	index, err := s.helmMarketLoadRepoIndex(r.Repo)
	if err == nil {
		for _, cv := range index.Entries[r.Name] {
			if cv == nil || cv.Metadata == nil {
				continue
			}
			out = append(out, helmChartVersionOut{
				Version:     cv.Version,
				AppVersion:  cv.AppVersion,
				Description: cv.Description,
				KubeVersion: cv.KubeVersion,
			})
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	}
	response.OK(c, out)
}

// helmMarketReadMe 实现 GET /api/helm.kuboard.cn/v4/charts/{repo}/{name}/readme。
func (s *Services) helmMarketReadMe(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerReadMeReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	ch, err := s.helmMarketLoadChart(r.Repo, r.Name, r.Version)
	if err != nil {
		helmChartNotFound(c, r.Repo, r.Name)
		return
	}
	readme := ""
	for _, file := range ch.Files {
		if strings.EqualFold(file.Name, "README.md") {
			readme = string(file.Data)
			break
		}
	}
	response.OK(c, readme)
}

// helmMarketValues 实现 GET /api/helm.kuboard.cn/v4/charts/{repo}/{name}/values。
func (s *Services) helmMarketValues(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerValuesReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	ch, err := s.helmMarketLoadChart(r.Repo, r.Name, r.Version)
	if err != nil {
		helmChartNotFound(c, r.Repo, r.Name)
		return
	}
	text := ""
	if ch.Values != nil {
		if buf, err := yaml.Marshal(ch.Values); err == nil {
			text = strings.TrimRight(string(buf), "\n")
		}
	}
	response.OK(c, text)
}

// helmMarketGetValuesSchema 实现 GET .../{clusterId}/namespaces/{ns}/charts/{repo}/{name}/values-schema。
//
// 对应原版：拿不到合法 JSON Schema ⇒ code=0 + message="schema not provided by chart"。
func (s *Services) helmMarketGetValuesSchema(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerGetValuesSchemaReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	schema := s.helmMarketValuesSchema(r.Repo, r.Name, r.Version)
	msg := "success"
	// ⚠️ schema 为空时原版返回 data=null ⇒ Jackson NON_NULL ⇒ **data 键不出现**。
	// 这里必须用无类型 nil（带类型的 nil 指针会被序列化成 "data":null）。
	var data any
	if schema != "" {
		data = schema
		msg = "success"
	} else {
		msg = "schema not provided by chart"
	}
	c.JSON(http.StatusOK, response.Response{
		Code:      0,
		Message:   &msg,
		Data:      data,
		Timestamp: response.Now(),
	})
}

// helmMarketValuesSchema 取 chart 的 values.schema.json。
func (s *Services) helmMarketValuesSchema(repoName, chartName, version string) string {
	ch, err := s.helmMarketLoadChart(repoName, chartName, version)
	if err != nil || ch == nil {
		return ""
	}
	for _, file := range ch.Files {
		if strings.EqualFold(file.Name, "values.schema.json") {
			text := string(file.Data)
			if !helmLooksLikeJSONSchema(text) {
				return ""
			}
			return text
		}
	}
	return ""
}

// helmLooksLikeJSONSchema 判断是否是带 $schema 的 JSON Schema 对象。
func helmLooksLikeJSONSchema(text string) bool {
	var node map[string]any
	if err := jsonUnmarshal([]byte(text), &node); err != nil {
		return false
	}
	_, ok := node["$schema"]
	return ok
}

// helmMarketChartInfo 实现 GET /api/helm.kuboard.cn/v4/charts/{repo}/{name}/chart-info。
func (s *Services) helmMarketChartInfo(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*helm.HelmMarketControllerChartInfoReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	ch, err := s.helmMarketLoadChart(r.Repo, r.Name, r.Version)
	if err != nil {
		helmChartNotFound(c, r.Repo, r.Name)
		return
	}
	if ch.Metadata == nil {
		helmChartUnprocessable(c, "Failed to parse chart info: 缺少 Chart.yaml")
		return
	}
	meta := ch.Metadata
	info := &helmChartInfoOut{
		APIVersion:  meta.APIVersion,
		Name:        meta.Name,
		Description: meta.Description,
		Type:        meta.Type,
		Version:     meta.Version,
		AppVersion:  meta.AppVersion,
		KubeVersion: meta.KubeVersion,
		Home:        meta.Home,
		Icon:        meta.Icon,
		Sources:     meta.Sources,
		Keywords:    meta.Keywords,
	}
	for _, m := range meta.Maintainers {
		info.Maintainers = append(info.Maintainers, helmChartMaintainerOut{
			Name: m.Name, Email: m.Email, URL: m.URL,
		})
	}
	for _, d := range meta.Dependencies {
		info.Dependencies = append(info.Dependencies, helmChartDependencyOut{
			Name: d.Name, Version: d.Version, Repository: d.Repository,
			Condition: d.Condition, Tags: d.Tags, Alias: d.Alias,
		})
	}
	if meta.Deprecated {
		v := meta.Deprecated
		info.Deprecated = &v
	}
	if len(meta.Annotations) > 0 {
		info.Annotations = map[string]string{}
		maps.Copy(info.Annotations, meta.Annotations)
	}

	c.JSON(http.StatusOK, response.Response{
		Code:      0,
		Data:      info,
		Timestamp: response.Now(),
	})
}

// helmChartNotFound 输出「Chart 不存在」（对应原版 code=120102 / HTTP 404）。
func helmChartNotFound(c *app.RequestContext, repoName, chartName string) {
	msg := "Chart " + repoName + "/" + chartName + " not found"
	c.JSON(http.StatusNotFound, response.Response{
		Code:      120102,
		Message:   &msg,
		Timestamp: response.Now(),
	})
}

// helmChartUnprocessable 输出「Chart 解析失败」（对应原版 code=130101 / HTTP 422）。
func helmChartUnprocessable(c *app.RequestContext, message string) {
	msg := message
	c.JSON(http.StatusUnprocessableEntity, response.Response{
		Code:      130101,
		Message:   &msg,
		Timestamp: response.Now(),
	})
}

// ---------------------------------------------------------------------------
// Helm SDK：仓库与 Chart
// ---------------------------------------------------------------------------

// helmStateDirOverride 是 Helm 状态目录的配置覆盖值（etc/config.yaml 的
// helm.state_dir；环境变量 HELM_STATE_DIR 经 pkg/config 统一解析）。
var helmStateDirOverride atomic.Value

// SetHelmStateDir 由启动装配按配置设置 Helm 仓库清单与索引缓存根目录。
func SetHelmStateDir(dir string) { helmStateDirOverride.Store(dir) }

// helmStateDir 是 Helm 仓库清单与索引缓存的根目录。
//
// ⚠️ 默认值与原版一致（os.TempDir()），但**容器里 /tmp 不在 PVC 上** ⇒ 每次 Pod
// 重启都会丢仓库清单与索引，线上表现为「Helm 市场：暂无 Chart」，且刷新报
//
//	couldn't load repositories file (/tmp/kuboard-helm-repos.yaml): no such file or directory
//
// 部署时用 helm.state_dir（或旧环境变量 HELM_STATE_DIR）指到 PVC 目录即可持久化
// （43 环境：/app/helm-state）。
func helmStateDir() string {
	if dir, ok := helmStateDirOverride.Load().(string); ok && dir != "" {
		return dir
	}
	return os.TempDir()
}

// helmReposFilePath 是仓库清单文件（原版固定为 /tmp/kuboard-helm-repos.yaml）。
func helmReposFilePath() string {
	return filepath.Join(helmStateDir(), "kuboard-helm-repos.yaml")
}

// helmSettings 返回 Helm SDK 的运行环境配置。
func helmSettings() *cli.EnvSettings {
	settings := cli.New()
	settings.RepositoryConfig = helmReposFilePath()
	settings.RepositoryCache = filepath.Join(helmStateDir(), "kuboard-helm-cache", "repository")
	return settings
}

// helmMarketWriteReposYaml 写仓库清单（对应原 HelmRepoConfigFactoryImpl.writeTempReposYaml）。
func (s *Services) helmMarketWriteReposYaml(rows []db.TableHelmChartRepo) {
	var sb strings.Builder
	sb.WriteString("apiVersion: v1\n")
	sb.WriteString("generated: \"" + time.Now().Format(time.RFC3339) + "\"\n")
	sb.WriteString("repositories:\n")
	for _, row := range rows {
		sb.WriteString("  - name: " + helmYamlScalar(row.Name) + "\n")
		sb.WriteString("    url: " + helmYamlScalar(row.URL) + "\n")
		if row.Username != nil && *row.Username != "" {
			sb.WriteString("    username: " + helmYamlScalar(*row.Username) + "\n")
		}
		if row.Password != nil && *row.Password != "" {
			sb.WriteString("    password: " + helmYamlScalar(*row.Password) + "\n")
		}
		if row.InsecureSkipTLSVerify {
			sb.WriteString("    insecure_skip_tls_verify: true\n")
		}
		if row.PassCredentialsAll {
			sb.WriteString("    pass_credentials_all: true\n")
		}
	}
	if err := os.MkdirAll(filepath.Dir(helmReposFilePath()), 0o755); err != nil {
		logx.Warn("创建 helm 仓库目录失败", "err", err)
		return
	}
	if err := os.WriteFile(helmReposFilePath(), []byte(sb.String()), 0o644); err != nil {
		logx.Warn("写 helm 仓库清单失败", "err", err)
	}
}

// helmYamlScalar 把值渲染成 YAML 标量（对齐原 yamlScalar）。
func helmYamlScalar(value string) string {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(value, "\r", ""), "\n", "")
	var sb strings.Builder
	sb.WriteByte('"')
	for _, c := range cleaned {
		if c == '\\' || c == '"' {
			sb.WriteByte('\\')
		}
		sb.WriteRune(c)
	}
	sb.WriteByte('"')
	return sb.String()
}

// helmMarketAddRepo 执行 helm repo add（对应原 HelmMarketRunner.addRepo）。
func (s *Services) helmMarketAddRepo(name, url string, username, password *string, insecure, passAll bool) error {
	entry := &repo.Entry{
		Name:                  name,
		URL:                   url,
		Username:              derefStr(username),
		Password:              derefStr(password),
		InsecureSkipTLSverify: insecure,
		PassCredentialsAll:    passAll,
	}
	// helm repo add 只是「登记」仓库（仓库清单已由 helmMarketWriteReposYaml 写好），
	// 不下载索引 —— 索引由 helm repo update 下载。
	// 这里只校验仓库条目可用（URL 合法），与原版「add 失败仅告警」的效果一致。
	if _, err := repo.NewChartRepository(entry, getter.All(helmSettings())); err != nil {
		return err
	}
	return nil
}

// helmMarketUpdateRepo 执行 helm repo update（对应原 HelmMarketRunner.updateRepo）。
func (s *Services) helmMarketUpdateRepoIndex(name string) error {
	file, err := repo.LoadFile(helmReposFilePath())
	if err != nil {
		return err
	}
	entry := file.Get(name)
	if entry == nil {
		return errors.New("repo " + name + " not found")
	}
	chartRepo, err := repo.NewChartRepository(entry, getter.All(helmSettings()))
	if err != nil {
		return err
	}
	chartRepo.CachePath = helmSettings().RepositoryCache
	// 同上：索引下载失败不算失败（原版 helm repo update 退出码仍是 0）。
	_, _ = chartRepo.DownloadIndexFile()
	// 索引刷新后显式丢弃已解析缓存（防文件系统 mtime 粒度导致同指纹误命中）。
	helmRepoIndexCacheInvalidate(helmRepoIndexPath(name))
	return nil
}

// helmMarketRepoEntry 取仓库条目。
func (s *Services) helmMarketRepoEntry(name string) (*repo.Entry, error) {
	file, err := repo.LoadFile(helmReposFilePath())
	if err != nil {
		return nil, err
	}
	entry := file.Get(name)
	if entry == nil {
		return nil, errors.New("repo " + name + " not found")
	}
	return entry, nil
}

// helmMarketLoadRepoIndex 载入**本地缓存**里的仓库索引。
//
// 对应原版 `helm search repo`：它读的是 helm repo update 下载到缓存里的索引，
// 不会重新下载。索引没下载成功（缓存缺失）⇒ 与原版一样拿不到任何 Chart。
func (s *Services) helmMarketLoadRepoIndex(repoName string) (*repo.IndexFile, error) {
	if _, err := s.helmMarketRepoEntry(repoName); err != nil {
		return nil, err
	}
	return loadHelmRepoIndexCached(helmRepoIndexPath(repoName))
}

// helmRepoIndexCacheEntry 是以文件指纹（mtime + size）校验的索引缓存条目。
type helmRepoIndexCacheEntry struct {
	modTime time.Time
	size    int64
	index   *repo.IndexFile
}

var helmRepoIndexCache = struct {
	sync.Mutex
	entries map[string]helmRepoIndexCacheEntry
}{entries: map[string]helmRepoIndexCacheEntry{}}

// helmRepoIndexCacheInvalidate 丢弃某仓库索引文件的缓存条目（索引刷新/仓库删除时调用）。
func helmRepoIndexCacheInvalidate(indexPath string) {
	helmRepoIndexCache.Lock()
	delete(helmRepoIndexCache.entries, indexPath)
	helmRepoIndexCache.Unlock()
}

// loadHelmRepoIndexCached 解析仓库 index.yaml 并按文件指纹缓存。
//
// 为什么：Chart 市场列表/搜索每次请求都会对所有 ready 仓库逐个读盘并完整
// YAML 解析 index（bitnami 等索引可达数 MB）；仓库索引只有在 repo update /
// refresh 后才会变化 ⇒ 以 (path, mtime, size) 为指纹复用已解析的 IndexFile。
// 文件被替换/删除时指纹不匹配或 stat 失败 ⇒ 自然重载（并清掉旧条目）。
// ⚠ 返回的 *repo.IndexFile 由多个请求共享，调用方只读消费、不得修改。
func loadHelmRepoIndexCached(indexPath string) (*repo.IndexFile, error) {
	st, err := os.Stat(indexPath)
	if err != nil {
		helmRepoIndexCacheInvalidate(indexPath)
		return nil, err
	}
	helmRepoIndexCache.Lock()
	entry, ok := helmRepoIndexCache.entries[indexPath]
	helmRepoIndexCache.Unlock()
	if ok && entry.modTime.Equal(st.ModTime()) && entry.size == st.Size() {
		return entry.index, nil
	}
	index, err := repo.LoadIndexFile(indexPath)
	if err != nil {
		return nil, err
	}
	// 以读完后的文件状态作指纹：若加载期间文件被替换，下次调用会重新加载。
	if st2, err := os.Stat(indexPath); err == nil {
		helmRepoIndexCache.Lock()
		helmRepoIndexCache.entries[indexPath] = helmRepoIndexCacheEntry{
			modTime: st2.ModTime(), size: st2.Size(), index: index,
		}
		helmRepoIndexCache.Unlock()
	}
	return index, nil
}

// helmRepoIndexPath 返回本地缓存里的仓库索引文件路径。
//
// 与 helm 的缓存布局一致：<RepositoryCache>/<repo>-index.yaml。
func helmRepoIndexPath(repoName string) string {
	return filepath.Join(helmSettings().RepositoryCache, repoName+"-index.yaml")
}

// helmMarketSearchSingleRepo 在单个仓库里检索 Chart（对应原 searchSingleRepo）。
func (s *Services) helmMarketSearchSingleRepo(repoName, keyword string) []helmChartSummaryOut {
	out := []helmChartSummaryOut{}
	index, err := s.helmMarketLoadRepoIndex(repoName)
	if err != nil {
		return out
	}
	for name, versions := range index.Entries {
		if keyword != "" && keyword != "*" &&
			!strings.Contains(strings.ToLower(name), strings.ToLower(keyword)) {
			continue
		}
		if len(versions) == 0 {
			continue
		}
		latest := versions[0]
		out = append(out, helmChartSummaryOut{
			Name:        name,
			Version:     latest.Version,
			AppVersion:  "",
			Description: latest.Description,
			Repository:  repoName,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// helmMarketCountCharts 统计仓库里的 Chart 数量（对应原 finalizeRepoAfterInsert）。
func (s *Services) helmMarketCountCharts(repoName string) (int, error) {
	index, err := s.helmMarketLoadRepoIndex(repoName)
	if err != nil {
		return 0, err
	}
	return len(index.Entries), nil
}

// helmMarketLoadChart 下载并解析一个 Chart（对应原 helm show chart 的能力）。
func (s *Services) helmMarketLoadChart(repoName, chartName, version string) (*chart.Chart, error) {
	if _, err := s.helmMarketRepoEntry(repoName); err != nil {
		return nil, err
	}
	settings := helmSettings()
	dl := downloader.ChartDownloader{
		Out:              io.Discard,
		Verify:           downloader.VerifyNever,
		RepositoryConfig: settings.RepositoryConfig,
		RepositoryCache:  settings.RepositoryCache,
		Getters:          getter.All(settings),
	}
	chartRef := repoName + "/" + chartName
	saved, _, err := dl.DownloadTo(chartRef, version, os.TempDir())
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(saved) }()

	ch, err := loader.Load(saved)
	if err != nil {
		return nil, err
	}
	return ch, nil
}
