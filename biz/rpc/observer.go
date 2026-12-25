package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"time"

	strictjson "sigs.k8s.io/json"

	"github.com/yi-nology/kubuddy-service/biz/service"
	rpc "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

// A reserved AK namespace keeps a deployment observer separate from a user's
// database key. No observer token can enter a general-purpose RPC handler.
// Only the fingerprint and its fixed read scope are mounted on the server.
const (
	observerPolicyFile     = "/var/run/secrets/kubuddy-observer/policy.json"
	maxObserverGrants      = 32
	maxObserverPolicyBytes = 128 << 10
)

var observerToken = regexp.MustCompile(`^obs-[a-f0-9]{16}\.[a-f0-9]{64}$`)

type observerGrant struct {
	TokenSHA256 string                  `json:"tokenSHA256"`
	Expires     int64                   `json:"expires"`
	Scope       service.DeploymentScope `json:"scope"`
}

func isObserver(ctx context.Context) bool {
	return strings.HasPrefix(rpcx.CallerCredentialFromContext(ctx), "obs-")
}

// The original single grant remains valid. An array assigns independent
// scopes to services and supports overlapping keys during a rotation. Never
// merge grants or select a scope using fields supplied by an RPC request.
func observerScope(token string, raw []byte, now time.Time) (*service.DeploymentScope, error) {
	deny := NewBizError(CodeUnauthorized, "deployment observer unavailable")
	if len(raw) == 0 || len(raw) > maxObserverPolicyBytes || !observerToken.MatchString(token) {
		return nil, deny
	}
	policy := bytes.TrimSpace(raw)
	var grants []observerGrant
	if len(policy) > 0 && policy[0] == '[' {
		if strict, err := strictjson.UnmarshalStrict(raw, &grants); err != nil || len(strict) != 0 ||
			len(grants) == 0 || len(grants) > maxObserverGrants {
			return nil, deny
		}
	} else {
		var grant observerGrant
		if len(raw) > 8192 {
			return nil, deny
		}
		if strict, err := strictjson.UnmarshalStrict(raw, &grant); err != nil || len(strict) != 0 {
			return nil, deny
		}
		grants = []observerGrant{grant}
	}

	actual := sha256.Sum256([]byte(token))
	seen := make(map[[sha256.Size]byte]bool, len(grants))
	var matched *service.DeploymentScope
	for i := range grants {
		grant := &grants[i]
		var expected [sha256.Size]byte
		if len(grant.TokenSHA256) != hex.EncodedLen(len(expected)) || grant.Expires <= 0 || !grant.Scope.Valid() {
			return nil, deny
		}
		if _, err := hex.Decode(expected[:], []byte(grant.TokenSHA256)); err != nil || seen[expected] {
			return nil, deny
		}
		seen[expected] = true
		if subtle.ConstantTimeCompare(expected[:], actual[:]) == 1 && grant.Expires > now.Unix() {
			matched = &grant.Scope
		}
	}
	if matched == nil {
		return nil, deny
	}
	return matched, nil
}

// Serve a single complete page. Do not reinterpret a fuzzy name filter, a
// deleted-object query, or a page boundary as permission to widen this scope.
func (s *Service) observeDeployments(ctx context.Context, req *rpc.ListK8sObjectsReq, policy []byte) (*rpc.ListK8sObjectsResp, error) {
	scope, err := observerScope(rpcx.CallerCredentialFromContext(ctx), policy, time.Now())
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
	switch req.GetResource() {
	case "deployments":
		return s.observeDeploymentList(ctx, req, *scope)
	case "replicasets", "pods", "events":
		return s.observeWorkloadResource(ctx, req, *scope)
	default:
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
}

func (s *Service) observeDeploymentList(ctx context.Context, req *rpc.ListK8sObjectsReq, scope service.DeploymentScope) (*rpc.ListK8sObjectsResp, error) {
	if req.GetClusterId() != scope.ClusterID || req.GetApiGroup() != "apps" ||
		req.GetResource() != "deployments" || req.GetName() != "" || req.GetAliveType() != "" ||
		req.GetOrderBy() != "" || req.GetSortOrder() != "" || req.GetPageNum() != 1 ||
		req.GetPageSize() < int64(len(scope.Targets)) || req.GetPageSize() > service.MaxObserverTargets {
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
	rows, err := s.svc.ObserveDeployments(ctx, scope)
	if err != nil {
		// Never include an apiserver error body, storage error or credentials.
		return nil, NewBizError(CodeInternal, "deployment observation unavailable")
	}
	response := &rpc.ListK8sObjectsResp{List: make([]*rpc.K8sCacheItem, 0, len(rows)), Total: int64(len(rows)), PageNum: 1, PageSize: req.GetPageSize()}
	for _, row := range rows {
		payload, err := marshalPayload(row)
		if err != nil {
			return nil, NewBizError(CodeInternal, "invalid deployment observation")
		}
		response.List = append(response.List, &rpc.K8sCacheItem{Id: row.ID, ClusterId: row.ClusterID, ClusterName: row.ClusterName, HealthValue: row.HealthValue, PayloadJson: payload})
	}
	return response, nil
}

// observeWorkloadResource 服务 #135 的资源树查询：只放行策略 resources 里
// 明确登记的资源，按 ownerReference/involvedObject 归属收敛到目标
// Deployment，Name 作为精确名过滤（events 按 involvedObject.name）。
func (s *Service) observeWorkloadResource(ctx context.Context, req *rpc.ListK8sObjectsReq, scope service.DeploymentScope) (*rpc.ListK8sObjectsResp, error) {
	resource := req.GetResource()
	if !scope.AllowsResource(resource) {
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
	apiGroup := ""
	if resource == "replicasets" {
		apiGroup = "apps"
	}
	pageNum, pageSize := req.GetPageNum(), req.GetPageSize()
	if req.GetClusterId() != scope.ClusterID || req.GetApiGroup() != apiGroup || req.GetAliveType() != "" ||
		req.GetOrderBy() != "" || req.GetSortOrder() != "" || pageNum < 1 || pageSize < 1 ||
		pageSize > service.MaxObserverRelatedItems || pageNum-1 > math.MaxInt64/pageSize {
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
	name := req.GetName()
	if len(name) > 253 {
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
	var list []*rpc.K8sCacheItem
	var total int64
	switch resource {
	case "replicasets":
		rows, err := s.svc.ObserveReplicaSets(ctx, scope)
		if err != nil {
			return nil, NewBizError(CodeInternal, "workload observation unavailable")
		}
		filtered := make([]*service.ReplicaSetObservation, 0, len(rows))
		for _, row := range rows {
			if name == "" || row.Name == name {
				filtered = append(filtered, row)
			}
		}
		total = int64(len(filtered))
		list, err = observerPage(filtered, pageNum, pageSize, func(row *service.ReplicaSetObservation) (string, string, string, any) {
			return row.UID, row.ClusterID, row.ClusterName, row
		})
		if err != nil {
			return nil, NewBizError(CodeInternal, "invalid workload observation")
		}
	case "pods":
		rows, err := s.svc.ObservePods(ctx, scope)
		if err != nil {
			return nil, NewBizError(CodeInternal, "workload observation unavailable")
		}
		filtered := make([]*service.PodObservation, 0, len(rows))
		for _, row := range rows {
			if name == "" || row.Name == name {
				filtered = append(filtered, row)
			}
		}
		total = int64(len(filtered))
		list, err = observerPage(filtered, pageNum, pageSize, func(row *service.PodObservation) (string, string, string, any) {
			return row.UID, row.ClusterID, row.ClusterName, row
		})
		if err != nil {
			return nil, NewBizError(CodeInternal, "invalid workload observation")
		}
	case "events":
		rows, err := s.svc.ObserveEvents(ctx, scope)
		if err != nil {
			return nil, NewBizError(CodeInternal, "workload observation unavailable")
		}
		filtered := make([]*service.EventObservation, 0, len(rows))
		for _, row := range rows {
			if name == "" || row.InvolvedName == name {
				filtered = append(filtered, row)
			}
		}
		total = int64(len(filtered))
		list, err = observerPage(filtered, pageNum, pageSize, func(row *service.EventObservation) (string, string, string, any) {
			return row.UID, row.ClusterID, row.ClusterName, row
		})
		if err != nil {
			return nil, NewBizError(CodeInternal, "invalid workload observation")
		}
	}
	if list == nil {
		list = make([]*rpc.K8sCacheItem, 0)
	}
	return &rpc.ListK8sObjectsResp{List: list, Total: total, PageNum: pageNum, PageSize: pageSize}, nil
}

// observerPage 按请求页窗口切分已过滤的完整结果，返回体保持
// len(list) == min(pageSize, total-(pageNum-1)*pageSize) 的 SDK 契约。
func observerPage[T any](rows []T, pageNum, pageSize int64, key func(T) (uid, clusterID, clusterName string, payload any)) ([]*rpc.K8sCacheItem, error) {
	offset := (pageNum - 1) * pageSize
	if offset >= int64(len(rows)) {
		return make([]*rpc.K8sCacheItem, 0), nil
	}
	end := min(offset+pageSize, int64(len(rows)))
	list := make([]*rpc.K8sCacheItem, 0, end-offset)
	for _, row := range rows[offset:end] {
		uid, clusterID, clusterName, payload := key(row)
		raw, err := marshalPayload(payload)
		if err != nil {
			return nil, err
		}
		list = append(list, &rpc.K8sCacheItem{Id: uid, ClusterId: clusterID, ClusterName: clusterName, PayloadJson: raw})
	}
	return list, nil
}

func loadObserverPolicy() []byte {
	// Reread the projected Secret on each call for revocation and rotation.
	f, err := os.Open(observerPolicyFile)
	if err != nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxObserverPolicyBytes+1))
	if closeErr := f.Close(); err != nil || closeErr != nil || len(raw) > maxObserverPolicyBytes {
		return nil
	}
	return raw
}
