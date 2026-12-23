package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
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
