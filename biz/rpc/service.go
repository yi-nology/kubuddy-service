// Package rpc 承载 kubuddy 的 Kitex RPC 面（issue #14 + #29）。
//
// 分层约定（对齐仓内既有约定）：
//
//	biz/rpc/**        —— RPC 面的胶水层（thrift ⇄ 业务核的转换 + 身份校验）
//	biz/service/**    —— 业务实现（REST 与 RPC 共用的只读核，见 biz/service/rpc_query.go）
//	kitex_gen/**      —— kitex 生成产物（契约 idl/rpc/kubuddy.thrift）
//	rpcx/**           —— 对外的客户端包（平台侧消费方引它）
//
// ⚠ 本版契约**只收只读面**（集群列表/详情、资源查询、变更计划状态）：写面
// （导入/删除集群、审批/回滚计划）需要独立的幂等与审计口径，按需再开。
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/yi-nology/kubuddy-service/biz/service"
	kubuddyrpc "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
)

// DiscoveryName 是 RPC 端点在 NNS 的注册名（与 HTTP 服务名分名注册）。
const DiscoveryName = rpcxDiscoveryName

// Service 是 kubuddy RPC 面的服务实现。
type Service struct {
	svc *service.Services
}

// New 构造 RPC 服务实现。
func New(svc *service.Services) *Service {
	return &Service{svc: svc}
}

// ListClusters 实现 RPC 面 ListClusters（集群列表）。
func (s *Service) ListClusters(ctx context.Context, req *kubuddyrpc.ListClustersReq) (*kubuddyrpc.ListClustersResp, error) {
	if _, err := s.authorizeClusterRead(ctx, authz.VerbList, ""); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, NewBizError(CodeInvalidArgument, "missing request")
	}
	res, err := s.svc.ListClustersCore(service.ClusterListQuery{
		UID:          req.GetUid(),
		Name:         req.GetName(),
		ImportType:   req.GetImportType(),
		ImportStatus: req.GetImportStatus(),
		HealthStatus: req.GetHealthStatus(),
		SortBy:       req.GetSortBy(),
		SortOrder:    req.GetSortOrder(),
		PageNum:      req.GetPageNum(),
		PageSize:     req.GetPageSize(),
	})
	if err != nil {
		return nil, NewBizError(CodeInternal, err.Error())
	}
	list := make([]*kubuddyrpc.KubuddyCluster, 0, len(res.List))
	for i := range res.List {
		item := &res.List[i]
		payload, err := marshalPayload(item.Payload)
		if err != nil {
			return nil, NewBizError(CodeInternal, err.Error())
		}
		list = append(list, &kubuddyrpc.KubuddyCluster{
			Uid:          item.UID,
			Name:         item.Name,
			ImportType:   item.ImportType,
			ImportStatus: item.ImportStatus,
			HealthStatus: item.HealthStatus,
			CreateTime:   item.CreateTime,
			UpdateTime:   item.UpdateTime,
			PayloadJson:  payload,
		})
	}
	return &kubuddyrpc.ListClustersResp{
		List:     list,
		Total:    res.Total,
		PageNum:  res.PageNum,
		PageSize: res.PageSize,
	}, nil
}

// GetCluster 实现 RPC 面 GetCluster（集群详情）。
func (s *Service) GetCluster(ctx context.Context, req *kubuddyrpc.GetClusterReq) (*kubuddyrpc.GetClusterResp, error) {
	uid := ""
	if req != nil {
		uid = req.GetUid()
	}
	if _, err := s.authorizeClusterRead(ctx, authz.VerbGet, uid); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, NewBizError(CodeInvalidArgument, "missing request")
	}
	item, err := s.svc.GetClusterCore(req.GetUid())
	if err != nil {
		if isClusterNotFound(err) {
			return nil, NewBizError(CodeNotFound, "cluster not found: "+req.GetUid())
		}
		return nil, NewBizError(CodeInternal, err.Error())
	}
	payload, err := marshalPayload(item.Payload)
	if err != nil {
		return nil, NewBizError(CodeInternal, err.Error())
	}
	return &kubuddyrpc.GetClusterResp{
		Cluster: &kubuddyrpc.KubuddyCluster{
			Uid:          item.UID,
			Name:         item.Name,
			ImportType:   item.ImportType,
			ImportStatus: item.ImportStatus,
			HealthStatus: item.HealthStatus,
			CreateTime:   item.CreateTime,
			UpdateTime:   item.UpdateTime,
			PayloadJson:  payload,
		},
	}, nil
}

// ListK8sObjects 实现 RPC 面 ListK8sObjects（集群缓存里的资源查询）。
func (s *Service) ListK8sObjects(ctx context.Context, req *kubuddyrpc.ListK8sObjectsReq) (*kubuddyrpc.ListK8sObjectsResp, error) {
	if isObserver(ctx) {
		return s.observeDeployments(ctx, req, loadObserverPolicy())
	}
	if _, err := s.authorizeClusterRead(ctx, authz.VerbList, ""); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, NewBizError(CodeInvalidArgument, "missing request")
	}
	res, err := s.svc.ListK8sObjectsCore(service.K8sObjectQuery{
		ApiGroup:  req.GetApiGroup(),
		Resource:  req.GetResource(),
		Name:      req.GetName(),
		ClusterID: req.GetClusterId(),
		AliveType: req.GetAliveType(),
		OrderBy:   req.GetOrderBy(),
		SortOrder: req.GetSortOrder(),
		PageNum:   req.GetPageNum(),
		PageSize:  req.GetPageSize(),
	})
	if err != nil {
		return nil, NewBizError(CodeInternal, err.Error())
	}
	list := make([]*kubuddyrpc.K8sCacheItem, 0, len(res.List))
	for i := range res.List {
		item := &res.List[i]
		payload, err := marshalPayload(item.Payload)
		if err != nil {
			return nil, NewBizError(CodeInternal, err.Error())
		}
		list = append(list, &kubuddyrpc.K8sCacheItem{
			Id:          item.ID,
			ClusterId:   item.ClusterID,
			ClusterName: item.ClusterName,
			DeleteTime:  item.DeleteTime,
			HealthValue: item.HealthValue,
			PayloadJson: payload,
		})
	}
	return &kubuddyrpc.ListK8sObjectsResp{
		List:     list,
		Total:    res.Total,
		PageNum:  res.PageNum,
		PageSize: res.PageSize,
	}, nil
}

// ListChangePlans 实现 RPC 面 ListChangePlans（变更计划列表）。
//
// 可见范围与 REST 面同口径：**只看凭据归属用户自己的计划**。
func (s *Service) ListChangePlans(ctx context.Context, req *kubuddyrpc.ListChangePlansReq) (*kubuddyrpc.ListChangePlansResp, error) {
	c, err := s.authorize(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, NewBizError(CodeInvalidArgument, "missing request")
	}
	res, err := s.svc.ListChangePlansCore(c.UserID, service.PlanListQuery{
		Status:     req.GetStatus(),
		PlanID:     req.GetPlanId(),
		ClientName: req.GetClientName(),
		PageNum:    req.GetPageNum(),
		PageSize:   req.GetPageSize(),
	})
	if err != nil {
		return nil, NewBizError(CodeInternal, err.Error())
	}
	list := make([]*kubuddyrpc.ChangePlan, 0, len(res.List))
	for i := range res.List {
		item := &res.List[i]
		payload, err := marshalPayload(item.Payload)
		if err != nil {
			return nil, NewBizError(CodeInternal, err.Error())
		}
		list = append(list, &kubuddyrpc.ChangePlan{
			PlanId:      item.PlanID,
			UserId:      item.UserID,
			ClientName:  item.ClientName,
			Status:      item.Status,
			DangerLevel: item.DangerLevel,
			CreatedAt:   item.CreatedAt,
			ExpiresAt:   item.ExpiresAt,
			ApprovedAt:  item.ApprovedAt,
			PayloadJson: payload,
		})
	}
	return &kubuddyrpc.ListChangePlansResp{
		List:     list,
		Total:    res.Total,
		PageNum:  res.PageNum,
		PageSize: res.PageSize,
	}, nil
}

// GetChangePlan 实现 RPC 面 GetChangePlan（变更计划详情）。
//
// 次序与 REST 面同口径：先查计划（不存在 ⇒ not found），再校验 owner（不匹配 ⇒ forbidden）。
func (s *Service) GetChangePlan(ctx context.Context, req *kubuddyrpc.GetChangePlanReq) (*kubuddyrpc.GetChangePlanResp, error) {
	c, err := s.authorize(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, NewBizError(CodeInvalidArgument, "missing request")
	}
	plan, err := s.svc.LoadChangePlan(req.GetPlanId())
	if err != nil {
		return nil, NewBizError(CodeNotFound, "plan not found: "+req.GetPlanId())
	}
	item, err := s.svc.GetChangePlanCore(c.UserID, plan)
	if err != nil {
		if isPlanForbidden(err) {
			return nil, NewBizError(CodeForbidden, "only the plan owner can operate on this plan")
		}
		return nil, NewBizError(CodeInternal, err.Error())
	}
	payload, err := marshalPayload(item.Payload)
	if err != nil {
		return nil, NewBizError(CodeInternal, err.Error())
	}
	return &kubuddyrpc.GetChangePlanResp{
		Plan: &kubuddyrpc.ChangePlan{
			PlanId:      item.PlanID,
			UserId:      item.UserID,
			ClientName:  item.ClientName,
			Status:      item.Status,
			DangerLevel: item.DangerLevel,
			CreatedAt:   item.CreatedAt,
			ExpiresAt:   item.ExpiresAt,
			ApprovedAt:  item.ApprovedAt,
			PayloadJson: payload,
		},
	}, nil
}

// authorize 解析调用方身份（机器凭据 → 用户）。
//
// 每次调用都校验（不缓存）：凭据可能过期/被停用 ⇒ 缓存会把失效凭据放行。
func (s *Service) authorize(ctx context.Context) (*caller, error) {
	if isObserver(ctx) {
		return nil, NewBizError(CodeForbidden, "deployment observer only permits the scoped resource query")
	}
	return resolveCaller(ctx, s.svc.DB)
}

// authorizeClusterRead 在 authorize（凭据 + 账号状态闸）之上按 REST apiRBACGate
// 同尺做 kuboard 作用域 RBAC 判定（#111）：
//
//	resource=cluster.kuboard.cn/cluster，verb=list/get，ScopeKubuddy。
//
// 未授权 ⇒ CodeForbidden（对应 REST 403）。
func (s *Service) authorizeClusterRead(ctx context.Context, verb authz.Verb, clusterID string) (*caller, error) {
	c, err := s.authorize(ctx)
	if err != nil {
		return nil, err
	}
	authority, err := auth.GetAuthority(s.svc.DB, c.Source, c.UserID)
	if err != nil {
		return nil, NewBizError(CodeInternal, "load authority: "+err.Error())
	}
	if !authority.Evaluate(&authz.ApiResource{
		ScopeType:  authz.ScopeKubuddy,
		Group:      "cluster.kuboard.cn",
		Resource:   "cluster",
		Verb:       verb,
		Cluster:    clusterID,
		Acceptable: true,
	}) {
		return nil, NewBizError(CodeForbidden, "forbidden")
	}
	return c, nil
}

// marshalPayload 把载荷序列化成 JSON 文本（REST 面原文形态）。
//
// ⚠ 必须用 json.Encoder + SetEscapeHTML(false)：json.Marshal 的 compact 步骤会把
// 自定义 MarshalJSON 的输出**重新**转义成 \u003c（& ⇒ \u0026）——orderedmap 的
// no-escape 链会在这里被毁掉；原版 Jackson 不做 HTML 转义 ⇒ 两面必须一致。
func marshalPayload(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}
