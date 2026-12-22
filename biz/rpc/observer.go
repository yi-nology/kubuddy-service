package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/yi-nology/kubuddy-service/biz/service"
	rpc "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

// A reserved AK namespace keeps a deployment observer separate from a user's
// database key. No observer token can enter a general-purpose RPC handler.
// Only the fingerprint and its fixed read scope are mounted on the server.
const observerPolicyFile = "/var/run/secrets/kubuddy-observer/policy.json"

var observerToken = regexp.MustCompile(`^obs-[a-f0-9]{16}\.[a-f0-9]{64}$`)

type observerGrant struct {
	TokenSHA256 string                  `json:"tokenSHA256"`
	Expires     int64                   `json:"expires"`
	Scope       service.DeploymentScope `json:"scope"`
}

func isObserver(ctx context.Context) bool {
	return strings.HasPrefix(rpcx.CallerCredentialFromContext(ctx), "obs-")
}

func observerScope(token string, raw []byte, now time.Time) (*service.DeploymentScope, error) {
	deny := NewBizError(CodeUnauthorized, "deployment observer unavailable")
	if len(raw) == 0 || len(raw) > 8192 || !observerToken.MatchString(token) {
		return nil, deny
	}
	var grant observerGrant
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&grant) != nil || dec.Decode(new(any)) != io.EOF || grant.Expires <= now.Unix() || !grant.Scope.Valid() {
		return nil, deny
	}
	expected, err := hex.DecodeString(grant.TokenSHA256)
	actual := sha256.Sum256([]byte(token))
	if err != nil || subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
		return nil, deny
	}
	return &grant.Scope, nil
}

// Serve a single complete page. Do not reinterpret a fuzzy name filter, a
// deleted-object query, or a page boundary as permission to widen this scope.
func (s *Service) observeDeployments(ctx context.Context, req *rpc.ListK8sObjectsReq, policy []byte) (*rpc.ListK8sObjectsResp, error) {
	scope, err := observerScope(rpcx.CallerCredentialFromContext(ctx), policy, time.Now())
	if err != nil {
		return nil, err
	}
	if req == nil || req.GetClusterId() != scope.ClusterID || req.GetApiGroup() != "apps" ||
		req.GetResource() != "deployments" || req.GetName() != "" || req.GetAliveType() != "" ||
		req.GetOrderBy() != "" || req.GetSortOrder() != "" || req.GetPageNum() != 1 ||
		req.GetPageSize() < int64(len(scope.Targets)) || req.GetPageSize() > service.MaxObserverTargets {
		return nil, NewBizError(CodeForbidden, "outside deployment observer scope")
	}
	rows, err := s.svc.ObserveDeployments(ctx, *scope)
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

func loadObserverPolicy() []byte {
	// Reread the projected Secret on each call for revocation and rotation.
	raw, _ := os.ReadFile(observerPolicyFile)
	return raw
}
